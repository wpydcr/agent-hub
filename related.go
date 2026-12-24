package main

import (
	"cmp"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// 用户说到什么，就从树上找出别的会话在这件事上留下的节点（A20b2b）。
// 会话开始送的树几小时后就被冲淡，中途碰到新问题时没有东西叫它回头查。
// 汉字按相邻两字切，不用分词库；英文数字按词。用 BM25 排，标题的词算三遍。
// ponytail: 只按字面找，换了说法就找不到；真漏得多再加同义词
var wordRE = regexp.MustCompile(`[a-z0-9][a-z0-9_.-]+|\p{Han}+`)

// 含这些字的两字组不算：它们在哪句话里都有
const emptyChars = "的了是个一这那我你他它不没有在和就都也要会能到把给为以之其吗呢吧啊上下很好再让想先被用"

// 英文同理
var emptyWords = regexp.MustCompile(`^(?:an?|and|are|as|at|be|by|can|did|do|does|for|from|has|have|how|i|in|is|it|its|let|make|me|my|not|of|on|or|our|so|that|the|then|there|this|to|us|use|was|we|what|when|why|will|with|you|your)$`)

func words(s string) (ws []string) {
	for _, w := range wordRE.FindAllString(strings.ToLower(s), -1) {
		if r := []rune(w); unicode.Is(unicode.Han, r[0]) {
			for i := range len(r) - 1 {
				if !strings.ContainsAny(string(r[i:i+2]), emptyChars) {
					ws = append(ws, string(r[i:i+2]))
				} else {
					ws = append(ws, "") // 占位：断开前后的词
				}
			}
			w = ""
		}
		if emptyWords.MatchString(w) {
			w = ""
		}
		ws = append(ws, w)
	}
	return ws
}

// 每个会话记一份：上次送出节点清单的时间；那一分钟以后已送出的节点各自的内容；按内容找到、送过的节点。
// updated 只记到分钟。同一分钟里送出之后又改的节点内容变了，照列；没变的不再列（A20b2a 真实宿主实测）。
type sentState struct {
	Time  time.Time
	Shown map[string]string
	Told  map[string]bool `json:",omitempty"`
}

func sentFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".sent.json") }

func readSent(sid string) sentState {
	st := sentState{Time: now()} // 没有记录：从现在起算
	if b, err := os.ReadFile(sentFile(sid)); sessRE.MatchString(sid) && err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

func (st sentState) write(sid string) {
	if sessRE.MatchString(sid) {
		b, _ := json.Marshal(st)
		os.MkdirAll(filepath.Dir(sentFile(sid)), 0o777)
		os.WriteFile(sentFile(sid), b, 0o666)
	}
}

func nodeSeen(m map[string]string) string { return m["status"] + "|" + m["title"] + "|" + m["summary"] }

// 本会话自己改的节点当场记成已送出：实测"新建或更新"里多数是会话自己刚改的。
func ownChange(root, id string) {
	sid := cmp.Or(os.Getenv("CODEX_THREAD_ID"), os.Getenv("CLAUDE_CODE_SESSION_ID"))
	names, _ := listNodes(root)
	for _, name := range names {
		if strings.EqualFold(idOf(name), id) {
			m, _ := readMeta(filepath.Join(nodesDir(root), name, "README.md"))
			st := readSent(sid)
			if st.Shown == nil {
				st.Shown = map[string]string{}
			}
			st.Shown[idOf(name)] = nodeSeen(m)
			st.write(sid)
		}
	}
}

// 和这条消息说的是同一件事的节点，最多三个，同一个每会话只送一次。
func relatedText(root, sid, said string) string {
	if strings.Contains(said, "<task-notification>") || strings.Contains(said, "<agent-message") {
		return "" // 后台通知和子代理交回：字很多，不是用户在说一件事
	}
	st, text := readSent(sid), ""
	for _, f := range related(root, said) {
		if st.Told[f.id] {
			continue
		}
		if st.Told == nil {
			st.Told = map[string]bool{}
		}
		st.Told[f.id] = true
		text += "- " + cut(f.text, relatedWidth) + "\n"
	}
	if text == "" {
		return ""
	}
	st.write(sid)
	return "树上说过这件事的节点，先看它的 README 再动手：\n" + text
}

const (
	relatedMax   = 3
	relatedHits  = 3   // 至少命中几个互不重叠的词。只看分数不行：一个少见的词就能让不相干的节点排第一。自定
	relatedScore = 3.5 // 相当于命中几个只此一处的词，大树小树同一把尺。自定：实测低于它的多半不相干；宁可漏，漏的由开工前的调查代理按意思找
	relatedWidth = 160 // 每个节点的字数。自定
	relatedBody  = 400 // 输入一节参与检索的字数：用户原话多半在这里。自定
)

type found struct {
	id, text string
	score    float64
}

func related(root, said string) []found {
	names, _ := listNodes(root)
	type doc struct {
		id, text string
		n        int
		tf       map[string]int
	}
	var docs []doc
	df, total := map[string]int{}, 0
	for _, name := range names {
		file := filepath.Join(nodesDir(root), name, "README.md")
		m, _ := readMeta(file)
		b, _ := os.ReadFile(file)
		_, body, _ := strings.Cut(string(b), "## 输入")
		d := doc{id: idOf(name), tf: map[string]int{}}
		d.text = d.id + "（" + m["status"] + "）" + m["title"]
		if m["summary"] != "" {
			d.text += " — " + m["summary"]
		}
		for _, w := range words(strings.Repeat(m["title"]+" ", 3) + m["summary"] + " " + cut(body, relatedBody)) {
			if w != "" {
				d.tf[w]++
				d.n++
			}
		}
		for w := range d.tf {
			df[w]++
		}
		total += d.n
		docs = append(docs, d)
	}
	var out []found
	asked := words(said)
	rare := math.Log(1 + (float64(len(docs))-0.5)/1.5)
	for _, d := range docs {
		score, hits, last := 0.0, 0, -2
		seen := map[string]bool{}
		for i, w := range asked {
			tf := float64(d.tf[w])
			if tf == 0 || seen[w] {
				continue
			}
			seen[w] = true
			if i > last+1 || !unicode.Is(unicode.Han, []rune(w)[0]) {
				hits, last = hits+1, i
			}
			idf := math.Log(1 + (float64(len(docs)-df[w])+0.5)/(float64(df[w])+0.5))
			score += idf * tf * 2.2 / (tf + 1.2*(0.25+0.75*float64(d.n)*float64(len(docs))/float64(total)))
		}
		if hits >= relatedHits && score >= relatedScore*rare {
			out = append(out, found{d.id, d.text, score})
		}
	}
	slices.SortStableFunc(out, func(a, b found) int { return cmp.Compare(b.score, a.score) })
	return out[:min(len(out), relatedMax)]
}
