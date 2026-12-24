package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const reviewHead = "# 停下复核即时摘要\n"
const reviewFileLabel = "即时材料："
const codexStopDispatch = "下一步必须用 spawn_agent 新建独立子代理，task_name 为 "

func (t stopTurn) newWork(sid string) bool {
	if t.work != "" || t.reported || t.acted {
		return true
	}
	// review 拿不到停下时的答复。沿用同一次复核记录的文件提醒，不要求另有命令事件。
	s := readStop(sid)
	return s.Review == t.check.path && len(s.Links) > 0
}

// 停下前会话自己比过的结论。写进材料：说做成的看成品，说做不下去的找没试过的做法。
var claims = map[string]string{"done": "做成了", "stuck": "没做成：做不下去、在等外面的条件，或要用户定"}

const reviewSettled = "本轮复核过，之后没改文件、没派代理，不派第二份。最后的答复写完整，没做成的写明缺什么、等什么、条件来了谁接着做，然后结束。"

// 刚判过可以停，之后没做什么又来：再核一遍还是同样的话。实测这样的第二份多在一两分钟内派出。
// 判继续的不沿用：说还有能做的，就先做。刚叫它去找新做法的也不沿用：找过没有要有人看。
// 判了交付或阻塞、又因提问被拦的不沿用：该不该问没人核过。
func (t stopTurn) settled(sid, claim string) bool {
	s := readStop(sid)
	if !t.check.completed || t.list != "" || t.edited || t.sent || t.work != "" || s.Sought == t.check.path || now().Sub(t.check.at) >= reviewReuse {
		return false
	}
	v := t.check.verdict
	stop := v == "提问" || !s.Ask && (v == "交付" || v == "阻塞")
	return stop && (claim == "stuck" || v == "交付" && !t.acted)
}

// 只准备材料。独立派发和收到结论后的实际动作仍由执行代理完成。
func review(args []string, cwd string, out io.Writer) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tool := fs.String("tool", "", "")
	transcript := fs.String("transcript", "", "")
	sid := fs.String("session", "", "")
	claim := fs.String("claim", "", "")
	if fs.Parse(args) != nil || fs.NArg() != 0 || (*tool != "codex" && *tool != "claude") || *transcript == "" || !sessRE.MatchString(*sid) || *claim != "" && claims[*claim] == "" {
		return errors.New("用法：agent-hub review --tool codex|claude --transcript <原生jsonl> --session <原生会话ID> [--claim done|stuck]")
	}
	p := *transcript
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	t := stopTurn{}
	if *tool == "claude" {
		t = claudeStopTurn(p, *sid, "")
	} else {
		t, _ = codexStopTurn(p, *sid, "")
	}
	if t.settled(*sid, *claim) {
		fmt.Fprintln(out, reviewSettled)
		return nil
	}
	if *claim == "" { // 还没自己比过
		command, err := reviewCommand(*tool, *sid, p)
		if err == nil {
			fmt.Fprintln(out, compareText(*sid, command, t.quick()))
		}
		return err
	}
	// 判继续以后，动过手或子会话有汇报、又要结束被拦过，才派新的。只看动手，每做完一小步就复核一次；只看被拦，什么都没做也能一直重派（A21b2c1e）。只剩等用户的，重查状态不算动手（onlyUser）。
	if *tool == "codex" && t.check.completed && t.check.verdict == "继续" && !(t.check.blocked && t.newWork(*sid)) && !t.check.at.IsZero() && now().Sub(t.check.at) < reviewReuse {
		fmt.Fprintf(out, reviewReuseText, t.check.path, t.check.at.Local().Format("15:04"), int(reviewReuse.Minutes()))
		return nil
	}
	scan, err := reviewScan(*tool, p, *sid)
	if err != nil {
		return err
	}
	dir := filepath.Join(hubHome(), "sessions")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	file := filepath.Join(dir, *sid+".review.md")
	sourceFile := filepath.Join(dir, *sid+".review.sources.md")
	if err := os.WriteFile(sourceFile, []byte(scan.sources), 0o666); err != nil {
		return err
	}
	// 原始记录另放：它占材料的九成多，和要判的东西放在一起时，复核先花几轮翻文件才找到原话。
	recordFile := filepath.Join(dir, *sid+".review.records.md")
	if err := os.WriteFile(recordFile, []byte(scan.records), 0o666); err != nil {
		return err
	}
	words := scan.words
	if *tool == "codex" {
		words += groupSaid(*sid, p)
	}
	if err := os.WriteFile(wordsFile(*sid), []byte(words), 0o666); err != nil {
		return err
	}
	material := reviewHead + "\n会话自己说：" + claims[*claim] + "。\n\n本份够判就直接判。上下文不够时，按行号查：\n完整输入来源索引：" + sourceFile + "\n本轮原始记录：" + recordFile + "\n\n" + readGoal(*tool, p, nil).section(*sid) + scan.evidence + "\n生成时间：" + now().Format(time.RFC3339Nano) + "\n原生会话：" + p + "\n平台：" + *tool + "\n"
	if *tool == "codex" {
		material += groupSaid(*sid, p)
		if kids := childrenText(*sid); kids != "" {
			material += "\n## 协调复核\n本会话是主会话。只核本次委托相关的子会话：对照实际反馈，看主会话能否统一答复、说明未完项及由谁跟进。动作只写协调动作：向用户报什么，让哪一路或接任者做什么，派谁核。登记、提醒、节点进度不能证明已协调。\n" + coordinatorDuty + kids
		}
	}
	if err := os.WriteFile(file, []byte(material), 0o666); err != nil {
		return err
	}
	fmt.Fprintln(out, reviewFileLabel+file)
	fmt.Fprintln(out, reviewDispatch(*tool, file, p))
	return nil
}

// 沿用原生用户来源和 Claude opener。工具字段不裁字数，保留参数、关联 ID、结果和产物路径。
func reviewEvidence(tool, transcript string) (string, string, error) {
	scan, err := reviewScan(tool, transcript, "")
	return scan.evidence + scan.records, scan.sources, err
}

// must：停下复核清单要逐条交代的输入行（A21b12），列本轮起点以后的输入，再加上更早的停下复核最后标"未做""做不到"或"待用户"的输入（A21b12a、A21b12g），和用户说过、还没在清单里交代过的话（A21b12e，从首次带清单的复核所覆盖的这批输入算）。
// 更早的输入不全列：列进来时本轮材料里没有它的交付证据，复核就把早已交付的判成"未做"，误拦。
// 标过未做的要带上：不带时，别的委托一到它就被挤出清单，以后的复核只在正文提它，最后放行。
// 起点总是一条输入：本轮没有新输入（Goal、插件续跑）时停在最近一条输入上，清单不会空。all 的值标明该行是否为本会话的用户原话。
// listFormat：清单格式随材料走（A21b12）。Claude 会话只在开始时加载角色，插件升级前开的会话拿到的是没有清单格式的旧角色，
// 复核不交清单，Stop 每轮多拦一次。
// 四个词写在派活说明里（reviewDispatch），不写在这里：材料长，复核只读末尾时看不到（A21b2c1g）。
// 不叫复核写具体操作：它没看现场，会话又照做，会碰坏正在用的东西（A21b33）。
// lastStuck 靠 listHead 和格式后的第一个空行找后面那一节，所以 listHead 不改字，格式中间不留空行：
// 原先拿整段格式去切，改了格式的字，升级前写的材料就切不开，"反复未做的要求"整节丢掉，也不报错（A21b12d3）。
const listHead = "交回时第一行只写判词，"
const listFormat = listHead + "第二行起写先补哪个缺口、看到什么算补上，不写怎么操作，最后写清单，先写目标一行，再给上面每行写一行：\n" +
	"- 目标：达到｜在哪个成品里看到什么\n- 目标：没达到｜差什么\n" +
	"- 第 N 行：已做｜证据（文件路径、命令结果或原生行号）\n- 第 N 行：未做｜缺什么\n- 第 N 行：做不到｜差什么｜接着做也不行的依据，写不出就标未做\n- 第 N 行：用户说不做｜第 M 行\n- 第 N 行：已被取代｜第 M 行\n- 第 N 行：待用户｜只有用户能提供的事实或材料，或要用户确认的超范围、不可逆动作\n- 第 a、b 行：已做｜几行标法和证据相同时合写一行\n" +
	"- 其他没达到的：无\n- 其他没达到的：未做｜用户原话，差什么\n" +
	"“其他”逐项收上面没列、用户在本会话打字要的，只标无、未做、做不到、待用户。正文写了没达到、未证明、不能宣称的都要列；后来改掉、已交给别的会话的不列。\n" +
	"判要的结果做成没有，不判回没回话。没全部达到就不写已做。代理自己能做的，不写待用户。目标没达到，判词不写交付。有未做的行，判词写继续。第 M 行是用户本人后来在本会话撤回或改掉它的话。做不到的以后仍会列出；头一次写它，动作写现在告诉用户。\n\n"

// stuckAfter：同一条要求标满几次未做，就把历次缺口按时间列给复核和中途复查，没有更接近就换路线（A21b12d3）。
// 8 自定：比见过的正常做完的次数多（A21b12d）。程序只列记录，不判"近了没有"：次数分不出在变好还是没变，也分不出是在等交回。
const stuckAfter = 8
const stuckHead = "## 反复未做的要求\n"

// 只叫换做法时，复核每次现想一个，明知补不上差距也照派，会话很快就能证伪（A21b12d3）。
// 逐项填，不只给原则：只写"没有更近就换路线"时，复核把"换一段接着查"叫作换路线，三样都没写（A21b12d3）。
const stuckRule = "写成：- 第 N 行：未做｜缺什么｜试过几次、留下几次、近了多少｜换什么做法、最多能补多少、怎么比。换一处接着查不算换。没试过的做法合起来也补不上差距，就标做不到。稳步接近、用户指定或只在等交回的，写不换的理由。已分派的让该路换。"

type reviewOrder struct {
	seq  int
	text string
}

// orders 是历次复核叫做的事。没有它，复核每次都当第一次叫：反复叫"再查一处"，也不写试过几次（A21b12d3）。
func stuckText(must []int, pending map[int]string, gaps map[int][]string, orders map[int][]reviewOrder) string {
	s := ""
	selected := map[int]string{}
	for _, n := range must {
		if g := gaps[n]; len(g) >= stuckAfter && strings.HasPrefix(pending[n], "未做") {
			for _, order := range orders[n] {
				selected[order.seq] = order.text
			}
			s += fmt.Sprintf("- 第 %d 行已标 %d 次未做。最近 5 次的缺口，从旧到新：%s\n", n, len(g), strings.Join(g[len(g)-5:], " → "))
		}
	}
	if s == "" {
		return ""
	}
	seq := slices.Sorted(maps.Keys(selected))
	if len(seq) > 0 {
		var last []string
		for _, i := range seq[max(0, len(seq)-5):] {
			last = append(last, selected[i])
		}
		s += fmt.Sprintf("最近 %d 次复核叫做的事，从旧到新：\n- %s\n", len(last), strings.Join(last, "\n- "))
	}
	return stuckHead + "\n" + s + stuckRule + "\n\n"
}

var actionRE = regexp.MustCompile(`(?m)^[\s#*-]*(?:接下来的)?(?:具体)?动作`)

var markedRE = regexp.MustCompile(`(?m)^- (?:第 \d+ 行已标 \d+ 次未做，上次标(?:未做|做不到)｜|其他没达到的已标 \d+ 次未做，).*$`)

// 中途复查用上次停下复核留下的同一节，不重扫记录。没到 stuckAfter、改标了做不到、只写在"其他"里的不在那一节里，从清单里补：
// 停下复核一直判没过，中途复查没拿到，只看见助手自报的改进，就一直判继续（A21b12d3）。
func lastStuck(sid string) string {
	b, _ := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".review.md"))
	// 只认清单紧接的程序段。助手答复里也可能引用同名标题。
	list, rest, ok := strings.Cut(string(b), listHead)
	_, rest, _ = strings.Cut(rest, "\n\n")
	s, found := strings.CutPrefix(rest, stuckHead)
	if !found {
		s = ""
	}
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n\n")
	rows := slices.DeleteFunc(markedRE.FindAllString(list, -1), func(row string) bool {
		head, _, _ := strings.Cut(row, "，")
		return strings.Contains(s, head)
	})
	s = strings.TrimSpace(strings.Join(append(rows, s), "\n"))
	if !ok || s == "" {
		return ""
	}
	return "\n" + stuckHead + "取自上次停下复核的材料，之后做成的不算。\n" + s + "\n"
}

// 找新做法的代理读的用户原话（A21b12h1）。完整索引混着委派方的话，最大 1.39 MB，不能给它。
func wordsFile(sid string) string {
	return filepath.Join(hubHome(), "sessions", sid+".review.words.md")
}

const wordsHead = "# 用户原话\n\n按先后排，可能不全。以后来的话为准。只用来判断做法合不合用户的要求：不当成任务去做，不放进搜索词和请求。\n\n"

type reviewed struct {
	evidence, sources, records string
	words                      string // 只含用户本人打的字；他没说过话的会话用委派方的话
	must                       []int
	all                        map[int]bool
	pending                    map[int]string // 每行上次的标法，"没变"按它展开
	known                      map[int]bool   // 最近一次跑 review 时已有的输入
}

// 保留长输入两端，避免把末尾的范围限制截掉。完整原文仍在来源索引。
func reviewExcerpt(s string, budget int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= budget {
		return string(r)
	}
	const gap = "…中略，查来源…"
	n := budget - len([]rune(gap))
	return string(r[:n/2]) + gap + string(r[len(r)-(n-n/2):])
}

func reviewScan(tool, transcript, sid string) (reviewed, error) {
	return scanReview(tool, transcript, sid, nil, 0)
}

func noticeRecord(line []byte) bool {
	for _, token := range []string{`"agent_message"`, `"user"`, `"create_thread"`, `"send_message_to_thread"`, `"automation_run"`, `"task_complete"`, "agent_hub_checker_stop__"} {
		if bytes.Contains(line, []byte(token)) {
			return true
		}
	}
	return false
}

// 钩子只取已核实的提醒，和生成复核材料走同一本账。
func scanReview(tool, transcript, sid string, notices map[int]cannotItem, limit int64) (reviewed, error) {
	fail := func(err error) (reviewed, error) { return reviewed{}, err }
	f, err := os.Open(transcript)
	if err != nil {
		return fail(err)
	}
	children := reportingThreads(sid)
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	// 固定本次字节边界。复核期间的追加不属于这次快照。
	if notices == nil {
		limit = stat.Size()
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, limit), 1<<20)
	meta := map[string]bool{}
	skip := codexSkip("AgentMessage") // 提问记在助手的话里
	if tool == "claude" {
		skip = claudeSkip
		meta = metaSetReader(io.NewSectionReader(f, 0, stat.Size()))
	}
	var records, sources, checks strings.Builder
	var timerNote string
	var acts []roundAct
	var round []func() // 只有最后一轮进材料：先攒着，读完再拼
	keep := func(n int, e record, raw []byte) {
		if notices != nil {
			return
		}
		raw = bytes.Clone(raw)
		round = append(round, func() {
			fmt.Fprintf(&records, "### 第 %d 行\n\n本条结构化退出码：%s\n\n", n, reviewExitCode(raw))
			// 缩进的原生 JSON 不会被工具输出中的 Markdown 围栏截断。
			fmt.Fprintf(&records, "    %s\n\n", bytes.TrimRight(raw, "\r\n"))
			acts = roundActs(acts, tool, n, e, raw)
		})
	}
	said := map[int]string{}   // 每条输入的原话
	full := map[int]string{}   // 同上，不截断
	mine := map[int]bool{}     // 含用户打的字，也含转话时平台抓取的
	answer, prior := "", ""    // 最后一段可见答复；上一份复核回信
	asked, priorAt := 0, 0     // 最近一次、上一份复核派出的行
	start, src, end := 0, 0, 0 // start：本轮起点；src：来源索引当前一段的起点
	lastInput, lastKind := "", ""
	previousAnswer, replyTo := 0, 0
	human := false
	var inputs []int
	// 同一对话会穿插多个定时任务。原话仍进来源索引，清单和销项按委托隔离。
	var scope, checkScope string
	owner := map[int]string{}
	all, pending, gaps := map[int]bool{}, map[int]string{}, map[int][]string{}
	orders := map[int][]reviewOrder{}
	// 清单行都已做，没做成的主目标只写在"其他"一行里时，按行号的账记不到，中途复查也看不到（A21b12d3）。
	others := map[string][]string{}
	seq := 0
	var check stopCheck
	seen := reviewPaths{}
	var claude claudeReview
	// known 是生成那份材料时已有的输入。复核进行中来的新输入不清掉在跑的复核，也不能倒过来当撤回依据
	// （A21b12c：复核常在中途遇到新输入，标法会全丢）。
	// 用首次带清单的复核前、这批输入之前的答复划分旧历史。
	// 取最后一条输入作界线会漏掉首次复核前连发的中间几句。
	ledger, knownFloor := -1, 0
	// final_answer 可能被 Stop 拦下。只有完成事件能让旧答复成为历史分界。
	completed, floor := 0, 0
	// 头一次把目标写给他的那一轮。从那一轮起他说的每一句都要交代过一次：简单一问不派复核，
	// 只从第一份清单算，那以前补的要求就从没进过清单。
	goalFloor := -1
	var known map[int]bool
	ask := func(line int) {
		known, knownFloor, checkScope = maps.Clone(all), floor, scope
		asked = line
		maps.DeleteFunc(known, func(n int, _ bool) bool { return owner[n] != scope })
	}
	var offset int64
	applyReply := func(reply string) {
		if reply == "" {
			return
		}
		prior, priorAt = reply, asked
		reply = expandSame(reply, pending)
		marks := recordMarks(reply, known, pending, gaps)
		if notices != nil {
			applyCannot(notices, marks, gaps, offset)
			return
		}
		var left []string
		for _, m := range otherRE.FindAllStringSubmatch(reply, -1) {
			switch m[1] {
			case "未做": // 不数做不到：交付过的以后仍会列出，每次复核都会加一
				left = append(left, strings.TrimSpace(m[2]))
			case "无", "没有":
				delete(others, checkScope)
			}
		}
		if len(left) > 0 {
			others[checkScope] = append(others[checkScope], cut(strings.Join(left, "；"), 120))
		}
		for n := range marks {
			if len(gaps[n]) == 0 {
				delete(orders, n)
			}
		}
		if _, rest, _ := strings.Cut(strings.TrimSpace(reply), "\n"); listVerdict(reply) == "继续" {
			// 复核不总按顺序写：有的先写清单，有的先写依据。去掉清单行，从写"动作"处取，没有就取开头。
			rest = listRE.ReplaceAllString(rest, "")
			if at := actionRE.FindStringIndex(rest); at != nil {
				rest = rest[at[0]:]
			}
			if s := strings.Join(strings.Fields(rest), " "); s != "" {
				seq++
				order := reviewOrder{seq, cut(s, 120)}
				for n, mark := range marks {
					if strings.HasPrefix(mark, "未做｜") {
						old := orders[n]
						orders[n] = append(old[max(0, len(old)-4):], order)
					}
				}
			}
		}
		if checkScope == "" && ledger < 0 && listRE.MatchString(reply) {
			ledger = knownFloor
		}
	}
	// Codex 桌面已弹给用户、没有答复封套的提问（A21b12f）。不随新输入清空。
	type openAsk struct {
		id    string
		index int
		line  int
		title string
	}
	var asks []openAsk
	relaySeen := map[string]bool{} // 同一句每次投递都被抓，只在首次列（A21b5g2）
	writeSource := func(lastLine int) {
		// 历次调度经常重复同一段委托。只收当前调度和仍有欠项的旧调度。
		if src == 0 || owner[src] != "" && lastLine < end && pending[src] == "" {
			return
		}
		fmt.Fprintf(&sources, "## %s\n\n输入源行：第 %d 行\n", lastKind, src)
		if replyTo > 0 && owner[src] == "" {
			fmt.Fprintf(&sources, "此前助手答复：第 %d 行。用户承接这条答复时回查原文，区分已指出的问题和代理建议。\n", replyTo)
		}
		if src < lastLine {
			fmt.Fprintf(&sources, "后续原生记录：第 %d–%d 行\n", src+1, lastLine)
		} else {
			fmt.Fprintln(&sources, "后续原生记录：无")
		}
		fmt.Fprintf(&sources, "\n%s\n\n", lastInput)
	}
	for n := 1; ; n++ {
		line, readErr := r.ReadBytes('\n')
		if len(line) > 0 {
			end = n
		}
		offset += int64(len(line))
		// 提醒只需输入、复核派发与交回、结束事件。跳过长工具输出，候选仍按原生结构核验。
		if readErr == nil && (skip(line) || notices != nil && !noticeRecord(line)) {
			// 普通工具输出只进材料，不用解析
			if _, kind := codexKind(line); start > 0 && tool == "codex" && strings.HasSuffix(kind, "_output") {
				keep(n, record{}, line)
			}
			continue
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var e record
			if err := e.UnmarshalJSON(line); err != nil {
				return fail(fmt.Errorf("原生会话第 %d 行无效：%w", n, err))
			}
			if !e.IsSidechain {
				open, preview := "", ""
				direct := false
				job := ""
				var quoted *string // 转话里头一次抓到的用户原话
				kind := "用户原话"
				if tool == "codex" && e.Type == "response_item" {
					var c codexRecord
					if err := json.Unmarshal(line, &c); err != nil {
						return fail(err)
					}
					c.Line = n
					check.receive(c)
					// 单独给出检查者的回信和出处，不当作用户输入或本次放行决定。
					if msg := c.finalReplyToRoot(); msg != "" {
						if role, _ := codexRole(c.Payload.Author); role == "checker" {
							fmt.Fprintf(&checks, "- 第 %d 行 %s：%s\n", n, c.Payload.Author, cut(strings.Join(strings.Fields(msg), " "), 500))
						}
					}
					if e.Payload.Type == "message" && e.Payload.Role == "user" || e.Payload.Type == "agent_message" {
						var delegated bool
						open, delegated = c.workOpener()
						kind = "人类原话"
						if delegated {
							kind = "父代理委派来源（正文加密不可读）"
						} else if open != "" {
							direct = true
							open = c.userTextRaw()
							for _, a := range codexAnswers(open) {
								asks = slices.DeleteFunc(asks, func(q openAsk) bool { return a.matches(q.id, q.index, q.title) })
							}
						}
					} else if e.Payload.Type == "function_call_output" {
						// 主会话用 create_thread、send_message_to_thread 转来的消息（A20e）：只收这类转话的子会话原先找不到起点。
						// 带抓取的原话时 human 为真，kind 里没有"委派"二字，不出"本会话没有人类原话出处"。
						if c.followUp(children) {
							// 不列进清单，本轮仍从最近一条要求算起。
							if id, task := c.scheduled(); id != "" && !strings.HasPrefix(task, timerMark) {
								job = id // 正文进来源索引，不再作为工具输出重复列出。
								timerNote = c.timerNote(task)
							}
						} else if job, open = c.scheduled(); job != "" {
							kind = "定时任务（委派来源）"
						} else if input, users := c.relayed(); input != "" || len(users) > 0 {
							from := c.relaySource()
							// 委派和用户各留位置。两者不能用同一个截断点。
							preview = "委派（" + from + "）："
							open = fmt.Sprintf("第 %d 行 %s %s\n会话 %s 发来，转述，不是用户原话：\n%s", n, c.Timestamp, c.Payload.Name, from, input)
							kind = "别的会话转话（委派来源）"
							var fresh []string
							for _, u := range users {
								if !relaySeen[u] {
									relaySeen[u], fresh = true, append(fresh, u)
								}
							}
							if len(fresh) == 0 {
								preview += reviewExcerpt(input, 560)
								if len(users) > 0 {
									preview += "｜用户原话同前，查来源"
								}
							} else {
								const total = 570
								quotes := strings.Join(fresh, " / ")
								// 短的一边留出位置给另一边，两边都很长时仍保留来源和末尾。
								size := min(max(400, total-len([]rune(quotes))), len([]rune(input)))
								preview += reviewExcerpt(input, size) + "｜转来用户摘录：" + reviewExcerpt(quotes, total-size)
							}
							if len(users) > 0 {
								q := strings.Join(fresh, "\n\n")
								quoted = &q
								kind = "别的会话转话，含投递时抓取的用户原话"
								list := "：\n- " + strings.Join(fresh, "\n- ")
								if len(fresh) == 0 {
									list = "：与前面投递已列的相同，不再列。"
								}
								open += fmt.Sprintf("\n\n平台投递时从发送方会话 %s 抓取的用户原话，不晚于 %s 说的（不是本线程里人打的字；投递之后的指令和变更可能缺失）", from, c.Timestamp) + list
							}
						}
					}
				} else if tool == "codex" && e.Type == "event_msg" && e.Payload.Type == "task_complete" {
					if notices != nil {
						finishCannot(notices)
					}
					var end codexRecord
					if scope == "" && json.Unmarshal(line, &end) == nil && end.Payload.LastAgentMessage != "" && end.childErrorKind() == "" {
						completed = n
					}
				} else if tool == "codex" && e.Type == "event_msg" && e.Payload.Type == "item_completed" {
					var shown struct {
						Payload struct {
							Item struct {
								Type, ID, Delivery string
								Questions          []struct{ Title string }
							}
						}
					}
					json.Unmarshal(line, &shown)
					if item := shown.Payload.Item; item.Type == "AgentMessage" && item.Delivery == "async" {
						for i, q := range item.Questions {
							owner[n] = scope
							asks = append(asks, openAsk{item.ID, i, n, q.Title})
						}
					}
				} else if tool == "claude" && e.Type == "user" {
					// 已送入的真实消息才开始本轮。同文消息也各自开启一轮，排队不代表已送入。
					var delegated bool
					open, delegated = opener(e, e.said(), meta)
					direct = !delegated
					if delegated {
						kind = "委派方 opener 原文"
					} else if open != "" && text(e.Message.Content) != "" {
						open = textRaw(e.Message.Content)
					}
					if e.Queued && !delegated {
						kind = "用户原话（回合中途送入）"
					} else if e.Queued {
						kind = "委派方 opener 原文（回合中途送入）"
					}
				}
				if open != "" {
					timerNote = ""
					human = human || !strings.Contains(kind, "委派")
					scope, owner[n] = job, job
					inputs = append(inputs, n)
					all[n] = direct
					if preview == "" {
						preview = kind + "：" + reviewExcerpt(open, 600)
					}
					said[n] = preview
					full[n], mine[n] = trimReminder(open), !strings.Contains(kind, "委派")
					if quoted != nil { // 只要他的话。信的正文是会话写的，来往一多就有几十万字
						full[n], mine[n] = *quoted, *quoted != ""
					}
					writeSource(n - 1)
					src = n
					lastInput, lastKind = open, kind
					// 回合中途的消息只进来源索引，不清主材料：清了会丢掉它之前动手的记录（A21b5f）
					if !e.Queued || start == 0 {
						replyTo, floor = previousAnswer, completed
						start = n
						checks.Reset()
						round, answer = nil, ""
					}
				}
				if visible := reviewVisibleText(tool, e); start > 0 && strings.TrimSpace(visible) != "" {
					if tool == "codex" {
						var msg struct{ Payload struct{ Phase string } }
						if json.Unmarshal(line, &msg) == nil && msg.Payload.Phase == "final_answer" {
							previousAnswer = n
						}
					} else if tool == "claude" && e.Type == "assistant" && claude.agent == "" {
						// Claude 复核派出后的正文也可能是被拦的草稿。
						completed = n
					}
					if goalFloor < 0 && goalText(visible) != "" {
						goalFloor = floor
					}
					answer = visible
					round = append(round, func() { fmt.Fprintf(&records, "### 第 %d 行：助手可见原文\n\n%s\n\n", n, visible) })
				}
				if said := e.claudeProgress(); start > 0 && said != "" {
					round = append(round, func() { fmt.Fprintf(&records, "### 第 %d 行：助手进度（宿主改写）\n\n%s\n\n", n, said) })
				}
				path := check.path
				selected := reviewToolRecord(tool, e, line, sid, &check, seen)
				if check.path != path {
					ask(n)
				}
				if start > 0 && len(selected) > 0 && job == "" {
					keep(n, e, selected)
				}
				reply, reviewed := "", false
				if tool == "claude" {
					reply, reviewed = claude.receive(e, transcript, sid)
				} else if check.completed && check.reply != "" {
					if check.verdict == "继续" || check.reason() == "" {
						reply = check.reply
					}
					check = stopCheck{}
				}
				applyReply(reply)
				if reviewed {
					ask(n)
				}
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return fail(readErr)
			}
			break
		}
	}
	if notices != nil {
		return reviewed{}, nil
	}
	if start == 0 {
		return fail(errors.New("未找到真实用户或已有 opener 确定的输入起点；未生成即时材料"))
	}
	for _, add := range round {
		add()
	}
	applyReply(claude.reply(transcript, ""))
	if ledger < 0 {
		ledger = floor
	}
	if goalFloor >= 0 {
		ledger = min(ledger, goalFloor)
	}
	inputs = slices.DeleteFunc(inputs, func(n int) bool {
		return owner[n] != scope || scope != "" && n < start && pending[n] == ""
	})
	maps.DeleteFunc(all, func(n int, _ bool) bool { return owner[n] != scope })
	must := reviewInputs(inputs, start, ledger, all, pending, gaps)
	writeSource(end)
	if timerNote != "" {
		fmt.Fprintf(&sources, "## 定时任务（委派来源）\n\n%s\n\n", timerNote)
	}
	boundary := fmt.Sprintf("快照末行：第 %d 行，后面的不算已核。\n", end)
	checkIndex := ""
	if checks.Len() > 0 {
		checkIndex = "\n## 最近输入后的检查者回信摘录（仅作证据线索）\n\n" + checks.String() + "\n"
	}
	noHuman := ""
	if !human {
		noHuman = "本会话没有人类原话出处：输入都来自委派方。归给用户的说法判无出处，往上游追。\n"
	}
	sourceIndex := "# 完整输入来源\n\n原生会话：" + transcript + "\n" + boundary + noHuman + "\n以下是全部真实用户/opener 输入的原文和源行。按本次委托补核相关前段原生记录。\n\n" + sources.String()
	latest := ""
	if strings.HasPrefix(lastKind, "父代理委派来源") {
		latest = "\n## 原生委派来源\n\n" + lastInput + "\n"
	}
	carried := ""
	if len(must) > 0 && must[0] < start {
		carried = "早于本轮起点的行，是没交代过或上次没做成的；按来源索引和原生记录核它现在做成没有。\n\n"
	}
	last := ""
	canReuse := false
	for _, n := range must {
		if pending[n] != "" {
			canReuse = true
			times := ""
			if len(gaps[n]) > 1 {
				times = fmt.Sprintf("已标 %d 次未做，", len(gaps[n]))
			}
			last += fmt.Sprintf("- 第 %d 行%s上次标%s\n", n, times, pending[n])
		} else if len(gaps[n]) >= stuckAfter {
			last += fmt.Sprintf("- 第 %d 行标过 %d 次未做，上次标已做。对着原话重新核\n", n, len(gaps[n]))
		}
	}
	if canReuse {
		last += "仅上次标未做、待用户、做不到且无新动作或证据的行可写“没变”。\n"
	}
	if o := others[scope]; len(o) > 1 {
		last += fmt.Sprintf("- 其他没达到的已标 %d 次未做，各次不一定是同一件，从旧到新：%s\n", len(o), strings.Join(o[max(0, len(o)-3):], " → "))
	}
	if last != "" {
		last += "上次没做成、这次改标已做或做不到的，写出补上它的新证据；没有就仍标未做。\n\n"
	}
	// 提问原来只埋在长记录里，复核没看到，把还等用户答复的要求标成已做（A21b12f）。
	// 只说没有封套，不说用户没答：用户常另外打字答。
	open := ""
	for _, q := range asks {
		if owner[q.line] != scope {
			continue
		}
		var later []int
		for _, n := range inputs {
			if n > q.line && all[n] {
				later = append(later, n)
			}
		}
		said := "之后用户没说过话"
		if len(later) > 0 {
			said = "之后用户打的字在第 " + lineList(later) + " 行"
		}
		open += fmt.Sprintf("- 第 %d 行问：%s（%s）\n", q.line, strings.Join(strings.Fields(q.title), " "), said)
	}
	if open != "" {
		open = "已弹给用户、没有提问框答复的提问：\n" + open + "用户在那之后打字答过的，按那句核。没答又确实要用户同意或提供的，它管到的输入标待用户。\n\n"
	}
	list := "## 停下复核清单要逐条交代的输入\n\n第 " + lineList(must) + " 行。\n\n"
	for _, n := range must {
		list += fmt.Sprintf("- 第 %d 行｜%s\n", n, said[n])
	}
	list += "\n" + carried + last + open + listFormat
	again := ""
	if prior != "" && priorAt > start {
		again = fmt.Sprintf("## 本轮已在第 %d 行复核过\n\n它的回信：\n\n%s\n\n", priorAt, prior)
	}
	tail := "## 助手最后的答复\n\n" + answer + "\n\n"
	words := wordsHead
	for _, n := range inputs {
		if mine[n] || !human {
			words += fmt.Sprintf("## 第 %d 行\n\n%s\n\n", n, full[n])
		}
	}
	evidence := boundary + list + stuckText(must, pending, gaps, orders) + again + actIndex(acts, start, end) + tail + checkIndex + latest
	raw := fmt.Sprintf("最近输入之后的原生范围：第 %d–%d 行。成败不按输出关键词推断；退出码只代表该命令。\n\n## 最近输入之后的原生记录\n\n%s", start, end, &records)
	return reviewed{evidence, sourceIndex, raw, words, must, all, pending, known}, nil
}

// 本轮动作的索引：一个工具调用一行，带行号。复核按它挑要细看的，不用先把原始记录翻一遍。
type roundAct struct {
	line                int
	id, name, what, out string
	files               []string
}

// 命令正文；不是命令的为空。
func (a roundAct) command() string {
	if len(a.files) > 0 {
		return ""
	}
	return a.what
}

func roundActs(acts []roundAct, tool string, n int, e record, line []byte) []roundAct {
	if tool == "codex" {
		var native struct {
			Payload struct {
				Type, Name, Arguments, Input string
				Item                         struct {
					codexStopItem
					Changes map[string]json.RawMessage
				}
			}
		}
		if json.Unmarshal(line, &native) != nil || strings.HasSuffix(native.Payload.Type, "_output") {
			return acts
		}
		if e.Type == "response_item" {
			return append(acts, roundAct{line: n, name: native.Payload.Name, what: native.Payload.Arguments + native.Payload.Input})
		}
		it := native.Payload.Item
		act := roundAct{line: n, name: it.Type, what: it.script(), files: slices.Sorted(maps.Keys(it.Changes))}
		if act.what == "" {
			act.what = string(it.Command) + it.AgentPath + " " + it.Kind
		}
		if it.Output != nil {
			act.out = *it.Output
		}
		if it.ExitCode != nil {
			act.out = fmt.Sprintf("退出码 %d %s", *it.ExitCode, act.out)
		}
		return append(acts, act)
	}
	var parts []struct {
		Type, Name, ID string
		ToolUseID      string          `json:"tool_use_id"`
		IsError        bool            `json:"is_error"`
		Content        json.RawMessage // 结果是字符串或文字块
		Input          struct {
			Command, Description, Query, Pattern, Prompt string
			Path                                         string `json:"file_path"`
		}
	}
	json.Unmarshal(e.Message.Content, &parts)
	for _, p := range parts {
		switch {
		case p.Type == "tool_use":
			in, act := p.Input, roundAct{line: n, id: p.ID, name: p.Name}
			if in.Path != "" && p.Name != "Read" {
				act.files = []string{in.Path}
			}
			act.what = cmp.Or(in.Command, in.Path, in.Query, in.Pattern, strings.TrimSpace(in.Description+" "+in.Prompt))
			acts = append(acts, act)
		case p.Type == "tool_result":
			for i := len(acts) - 1; i >= 0; i-- {
				if a := &acts[i]; a.id == p.ToolUseID {
					if p.IsError || a.name == "Bash" || a.name == "PowerShell" {
						a.out = text(p.Content)
					}
					break
				}
			}
		}
	}
	return acts
}

// 自定：长的一轮有上千次调用，只列最近这些，前面的在原始记录里。
const actRows = 80

func actIndex(acts []roundAct, start, end int) string {
	files := map[string]bool{}
	for _, a := range acts {
		for _, f := range a.files {
			files[f] = true
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## 本轮动作：第 %d–%d 行\n\n", start, end)
	if len(files) > 0 {
		fmt.Fprintf(&b, "用编辑工具改过的文件（命令改的不在内）：\n- %s\n\n", strings.Join(slices.Sorted(maps.Keys(files)), "\n- "))
	}
	if n := len(acts) - actRows; n > 0 {
		fmt.Fprintf(&b, "前面还有 %d 步，见原始记录。\n", n)
		acts = acts[n:]
	}
	for _, a := range acts {
		fmt.Fprintf(&b, "- 第 %d 行 %s：%s\n", a.line, a.name, cut(strings.Join(strings.Fields(a.what), " "), 200))
		if out := strings.Join(strings.Fields(a.out), " "); out != "" {
			fmt.Fprintf(&b, "  结果：%s\n", cut(out, 200))
		}
	}
	return b.String() + "\n"
}

func lineList(lines []int) string {
	return strings.ReplaceAll(strings.Trim(fmt.Sprint(lines), "[]"), " ", "、")
}

// Claude SubagentStart，只注册给 agent-hub:checker（hooks.json 的 matcher）。
// 实测 2.1.331：输入的 transcript_path 是根会话的记录，子代理再派 checker 时也是根会话；输入里没有派活说明。
// 开工检查据此核派活说明里归给用户的说法，不只读父代理的转述（A21b16）。
func checkerStart(in io.Reader, out io.Writer) error {
	var h struct {
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
	}
	raw, _ := io.ReadAll(in)
	json.Unmarshal(raw, &h)
	text := "[agent-hub 用户本人的记录] 钩子没拿到父会话记录。派活说明里归给用户的说法无出处可核，往上游追。\n"
	if sessRE.MatchString(h.SessionID) && h.Transcript != "" {
		text = "[agent-hub 用户本人的记录] 原生会话记录：" + h.Transcript + "\n"
		_, sources, err := reviewEvidence("claude", h.Transcript)
		file := filepath.Join(hubHome(), "sessions", h.SessionID+".start.sources.md")
		if err == nil {
			err = os.MkdirAll(filepath.Dir(file), 0o777)
		}
		if err == nil {
			err = os.WriteFile(file, []byte(sources), 0o666)
		}
		if err != nil {
			text += "来源索引没生成：" + err.Error() + "。直接读原生记录核；找不到用户本人的动作，判无出处，往上游追。\n"
		} else {
			text += "来源索引：" + file + "\n"
		}
		// 从移动端发来的消息，排队记录没有正文，提示钩子运行时它还没写进记录，摘要会漏（A21b5g）。checker 启动时按现在的记录重写。
		dg := filepath.Join(hubHome(), "sessions", h.SessionID+".digest.md")
		if _, err := os.Stat(dg); err == nil {
			if d, _, _ := digest(h.Transcript); d != "" {
				writeDigest(h.SessionID, d)
			}
		}
	}
	return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SubagentStart", "additionalContext": text}})
}

// 只取助手可见文字，不复制 reasoning、thinking 或其他私有内容。
func reviewVisibleText(tool string, e record) string {
	raw := e.Message.Content
	want := "text"
	if tool == "codex" {
		if e.Type != "response_item" || e.Payload.Type != "message" || e.Payload.Role != "assistant" {
			return ""
		}
		raw, want = e.Payload.Content, "output_text"
	} else if e.Type != "assistant" {
		return ""
	}
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain
	}
	var parts []struct{ Type, Text string }
	json.Unmarshal(raw, &parts)
	var visible []string
	for _, p := range parts {
		if p.Type == want {
			visible = append(visible, p.Text)
		}
	}
	return strings.Join(visible, "\n")
}

func reviewToolRecord(tool string, e record, line []byte, sid string, check *stopCheck, seen reviewPaths) []byte {
	if tool == "codex" {
		if e.Type == "response_item" {
			switch e.Payload.Type {
			case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
				return line
			}
		}
		if e.Type == "event_msg" && e.Payload.Type == "item_completed" {
			var native struct {
				Payload struct{ Item codexStopItem }
			}
			json.Unmarshal(line, &native)
			item := native.Payload.Item
			switch item.Type {
			case "CommandExecution", "McpToolCall":
				if reviewed, path := seen.accept(item, sid); reviewed {
					*check = stopCheck{path: path}
				} else if item.Type == "McpToolCall" {
					return nil
				}
			case "SubAgentActivity":
				check.activity(item, e.Timestamp)
			default:
				if item.Type != "FileChange" {
					return nil
				}
			}
			return line
		}
		return nil
	}
	if e.Type != "assistant" && e.Type != "user" {
		return nil
	}
	var parts []json.RawMessage
	json.Unmarshal(e.Message.Content, &parts)
	var selected []json.RawMessage
	for _, part := range parts {
		var block struct{ Type string }
		json.Unmarshal(part, &block)
		if block.Type == "tool_use" || block.Type == "tool_result" {
			selected = append(selected, part)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	native := map[string]any{"type": e.Type, "timestamp": e.Timestamp, "message": map[string]any{"content": selected}}
	if len(e.ToolUseResult) > 0 {
		native["toolUseResult"] = e.ToolUseResult
	}
	data, _ := json.Marshal(native)
	return data
}

// 只读取已观察到的原生结构。不在 stdout、命令正文或任意嵌套 JSON 中搜退出码。
func reviewExitCode(line []byte) string {
	var e struct {
		Type    string
		Payload struct {
			Type   string
			Output json.RawMessage
			Item   struct {
				Type     string
				ExitCode *int `json:"exit_code"`
			}
		}
	}
	json.Unmarshal(line, &e)
	if e.Type == "event_msg" && e.Payload.Type == "item_completed" && e.Payload.Item.Type == "CommandExecution" && e.Payload.Item.ExitCode != nil {
		return fmt.Sprint(*e.Payload.Item.ExitCode)
	}
	if e.Type == "response_item" && e.Payload.Type == "function_call_output" {
		var output string
		if json.Unmarshal(e.Payload.Output, &output) == nil {
			var result struct {
				ExitCode *int `json:"exit_code"`
			}
			if json.Unmarshal([]byte(output), &result) == nil && result.ExitCode != nil {
				return fmt.Sprint(*result.ExitCode)
			}
		}
	}
	return "未知（核对原记录）"
}

// 判继续后的动作说明：旧句"先完成缺项，重新复核"让 Codex 会话每出一个阶段结论就重跑复核（A21b2c1e）。
// 自定，无出处：钩子没在跑时等不到"被拦过"，过了这个时间照派。比中途复查的间隔长，中途的方向由中途复查管。
const reviewReuse = time.Hour
const reviewReusePrefix = "本轮 %s 的检查仍有效。"
const replyOrder = "判提问才问用户，附上依据。最后照常完整答复用户；前面说做成了、其实没有的，开头先更正。"
const continueOrder = "判为继续时，先核对最新要求，再补复核排第一的缺口。怎么补由你定：复核没看现场，它写的做法只供参考。已完成、有证据做不到、已有人接手或需等待外部条件时，先做其余可推进的事。"
const reviewReuseText = reviewReusePrefix + "%s 判了继续，不派新复核。" + continueOrder + "都做完了就直接结束，被拦下后再运行才派新的；否则沿用 %d 分钟。\n"

// 角色文件里也写着，但开着的会话要重启才认；不写明就跟着会话走，会话拉满时一次复核要十几分钟
const checkerEffort = "effort 填 high"

// 复核按要求排出先后，这里原来只说"接着做清单里标未做的事"：判词先指最大的一段，会话先做了后面的（A21b12d1）。
func reviewDispatch(tool, file, transcript string) string {
	if tool == "codex" {
		return codexStopDispatch + codexCheckName("agent_hub_checker_stop") + "，fork_turns 为 none。用本次生成的名字，不用 followup_task 复用旧核查。派活说明写：" + codexCheckerPrompt("停下复核", file) + "。本命令没有派发。等该检查者最终交回。" + continueOrder + "中途不重跑复核，写节点、报阶段结论不算做完。判交付且结果核实后才完成 Goal。" + replyOrder
	}
	return "下一步必须派独立的 agent-hub:checker（" + checkerEffort + "），派活说明写：停下复核，摘要文件 " + file + "；交回的第一行只写交付、提问、阻塞、继续中的一个词。本命令没有派发。" + claudeWaitText(transcript) + continueOrder + "中途不重跑复核。" + replyOrder
}

// 启动协议自带同源角色入口。宿主漏送 SubagentStart 时，仍按当前规范执行。
func codexCheckerPrompt(mode, file string) string {
	exe, err := os.Executable()
	if err != nil {
		return "角色入口不可用：" + err.Error()
	}
	role := filepath.Join(filepath.Dir(filepath.Dir(exe)), "agents", "checker.md")
	return "执行独立核查任务。先读取角色文件 " + role + "，按其中“" + mode + "”一节执行；再读取本次即时材料 " + file
}

// 本会话的 review 命令（按运行平台的 shell 写）。结束拦截（stop_hook.go）也用它。
func reviewCommand(tool, sid, transcript string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return shellCall(exe) + " review --tool " + tool + " --transcript " + shellQuote(transcript) + " --session " + shellQuote(sid), nil
}

// 程序给代理的命令按运行平台写：Windows 上代理用 PowerShell，其他系统用 sh 一类的 shell。
var shellName = map[bool]string{true: "PowerShell", false: "shell"}[runtime.GOOS == "windows"]

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// PowerShell 要 & 才把引号里的路径当命令运行；sh 直接写引号里的路径。
func shellCall(path string) string {
	if runtime.GOOS == "windows" {
		return "& " + shellQuote(path)
	}
	return shellQuote(path)
}
