// history：从本机 Claude Code、Codex 的会话记录里，提取与项目有关的会话中用户打的字，供 agent-hub:import 技能接入已开工的项目。
// 会话记录有 GB 级，Agent 读不了原文件；产品不依赖 Python，所以用 Go 做（A16）。
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 不是用户打的字：环境与命令消息（< 开头）、续接摘要、技能展开、子代理交回、系统通知、Codex 注入的 AGENTS.md、Stop 钩子的拦截理由。
// 只给没有结构化字段的旧记录和排队记录兜底（userTyped），不再往里加词。
var notTyped = []string{"<", "This session is being continued", "Base directory for this skill", "Another Claude session sent a message", "Caveat:", "[SYSTEM NOTIFICATION", "# AGENTS.md instructions", "Stop hook feedback"}

const (
	ctxMax = 400  // 附带的助手前一条文字上限（字）。自定，无出处（A22g 盘点-A A021）
	msgMax = 2000 // 用户消息上限（字）；粘贴的长文截断，原文按行号去会话记录里找。数值自定，无出处（A22g 盘点-A A022）
	// 中途复查摘要留用户最近几条原话、助手最近几段文字（Claude 与 Codex 共用）。自定，无出处（A22g 盘点-A A007、A008、A032～A034）
	digestUsers = 5
	digestSays  = 10
)

type record struct {
	Type        string `json:"type"`
	Timestamp   string `json:"timestamp"`
	Cwd         string `json:"cwd"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"` // 平台注入的 user 记录：续写提示、定时自查、/loop 唤醒，也有跨会话消息（A21b5a）
	// 续接摘要带 isCompactSummary；origin.kind 是 human（用户输入，含斜杠命令、粘贴）、peer（跨会话消息、交回）、task-notification（A19c 第 10 条，本机记录实查）
	IsCompactSummary bool `json:"isCompactSummary"`
	Origin           struct {
		Kind     string `json:"kind"`
		Handback bool   `json:"handback"`
		Name     string `json:"name"`
		Report   string `json:"handbackReportText"`
	} `json:"origin"`
	Operation string          `json:"operation"`
	Content   json.RawMessage `json:"content"` // Claude 的 queue-operation：用户在助手干活时插进来的消息
	// 工具结果的结构化记录。提问框（AskUserQuestion）的回答在这里：questions、answers。其他工具可能是字符串，所以不直接解成结构体。
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Message       struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Payload struct { // Codex
		Type    string          `json:"type"`
		Role    string          `json:"role"`
		Cwd     string          `json:"cwd"`
		Content json.RawMessage `json:"content"`
	} `json:"payload"`
	Queued bool `json:"-"` // 回合中途人打的消息，见 UnmarshalJSON
}

// 回合中途人打的消息记成 attachment queued_command，origin 在 attachment 里（attachment.origin.kind=human）。
// 解码时把它改写成 user 记录，正文去掉前面拼的 <system-reminder>，所有取消息的地方共用；Queued 标出它不是回合开头。
// 只认 attachment.origin.kind=human：同一形态也装通知、跨会话消息、子代理交回，没有 origin 的平台通知不收（A21b5f）。
// 它的排队记录（enqueue）可能为空，也可能带同样的正文，按正文去重。
func (e *record) UnmarshalJSON(b []byte) error {
	type plain record
	var v struct {
		plain
		Attachment struct {
			Type   string          `json:"type"`
			Prompt json.RawMessage `json:"prompt"`
			Origin struct {
				Kind string `json:"kind"`
			} `json:"origin"`
		} `json:"attachment"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*e = record(v.plain)
	// 回合中途送到的跨会话消息也改写：它是委派方的话，Origin 留 peer，opener 按委派方收，不当用户原话。
	// 只收这一样，同形态的子代理交回（agent-message）、通知不收（12-14 本会话一条监控消息漏进不了清单，A21b12）。
	a := v.Attachment
	peer := a.Origin.Kind == "peer" && strings.HasPrefix(strings.TrimSpace(textRaw(a.Prompt)), "<cross-session-message")
	if e.Type == "attachment" && a.Type == "queued_command" && (a.Origin.Kind == "human" || peer) {
		s := strings.TrimSpace(textRaw(a.Prompt))
		for strings.HasPrefix(s, "<system-reminder>") {
			_, rest, ok := strings.Cut(s, "</system-reminder>")
			if !ok {
				break
			}
			s = strings.TrimSpace(rest)
		}
		e.Type, e.Queued, e.Origin.Kind = "user", true, a.Origin.Kind
		e.Message.Content, _ = json.Marshal(s)
	}
	return nil
}

// 每个与项目有关的会话写一个文件到 <项目根>/.agent/import/，打印文件和消息数。
// 有关：工作目录在项目里，或助手的文字、动作里用到项目路径（在主目录开的会话）。只认助手一侧：会话开始钩子在主目录列出全部已登记项目的路径，
// Codex 全局说明也写着 agent-hub 的路径，按全文匹配会混进无关会话。old 是项目以前的路径（搬过家、从别的电脑拷来的记录）。
func history(root string, old []string, out io.Writer) error {
	var keys [][]byte
	for _, p := range append([]string{root}, old...) {
		p = strings.ToLower(filepath.Clean(p))
		// JSON 里的写法、正斜杠写法、cwd 字段解码后的写法
		keys = append(keys, []byte(strings.ReplaceAll(p, `\`, `\\`)), []byte(strings.ReplaceAll(p, `\`, "/")), []byte(p))
	}
	home, _ := os.UserHomeDir()
	files, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", "*.jsonl"))
	codex, _ := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "*.jsonl"))
	dir := filepath.Join(root, ".agent", "import")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	n := 0
	for _, f := range append(files, codex...) {
		if !mentions(f, keys) { // 先按全文粗筛，免得逐行解析 GB 级的无关记录
			continue
		}
		var b strings.Builder
		date, cwd, count, related := extract(f, keys, &b)
		if count == 0 || !related {
			continue
		}
		name := filepath.Join(dir, date+"-"+strings.TrimSuffix(filepath.Base(f), ".jsonl")+".md")
		head := fmt.Sprintf("# 会话 %s\n\n工作目录：%s\n\n", f, cwd)
		if err := os.WriteFile(name, []byte(head+b.String()), 0o666); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s：%d 条\n", name, count)
		n++
	}
	fmt.Fprintf(out, "共 %d 个会话。\n", n)
	return nil
}

func mentions(f string, keys [][]byte) bool {
	fh, err := os.Open(f)
	if err != nil {
		return false
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	for {
		line, err := r.ReadBytes('\n') // 一行可达几十 MB（图片），不用 Scanner
		if mentions1(line, keys) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// 路径后面紧跟字母、数字、_、- 时不算：D:\a 不匹配兄弟目录 D:\a-test（A16 在本项目上扫出 298 个会话，多是 agent-hub-test-*）
func mentions1(line []byte, keys [][]byte) bool {
	low := bytes.ToLower(line)
	for _, k := range keys {
		for i := 0; ; {
			j := bytes.Index(low[i:], k)
			if j < 0 {
				break
			}
			end := i + j + len(k)
			if r, _ := utf8.DecodeRune(low[end:]); end == len(low) || !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
				return true
			}
			i += j + 1
		}
	}
	return false
}

// 提取用户打的字，每条附助手前一条文字。返回第一条记录的日期、工作目录、消息数，以及会话是否与项目有关。
func extract(f string, keys [][]byte, w *strings.Builder) (date, cwd string, count int, related bool) {
	fh, err := os.Open(f)
	if err != nil {
		return
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	last, seen, meta := "", map[string]bool{}, metaSet(f)
	for i := 1; ; i++ {
		line, err := r.ReadBytes('\n')
		var e record
		if json.Unmarshal(line, &e) == nil && !e.IsSidechain {
			if date == "" && len(e.Timestamp) >= 10 {
				date = e.Timestamp[:10]
			}
			if cwd == "" {
				cwd = e.Cwd + e.Payload.Cwd
			}
			assistant := e.Type == "assistant" || e.Type == "response_item" && e.Payload.Role != "user" && e.Payload.Role != "developer"
			if !related && (mentions1([]byte(e.Cwd+e.Payload.Cwd), keys) || assistant && mentions1(line, keys)) {
				related = true
			}
			var msg string
			confirmed, legacy := false, false
			switch {
			case e.Type == "assistant":
				if t := text(e.Message.Content); t != "" {
					last = t
				}
			case e.Type == "response_item" && e.Payload.Type == "message" && e.Payload.Role == "assistant":
				if t := text(e.Payload.Content); t != "" {
					last = t
				}
			case e.Type == "user":
				msg = e.said()
			case e.Type == "queue-operation" && e.Operation == "enqueue":
				msg = text(e.Content)
			case e.Type == "response_item" && e.Payload.Type == "message" && e.Payload.Role == "user":
				var c codexRecord
				if json.Unmarshal(line, &c) == nil {
					legacy = len(c.Payload.Metadata.Items) == 0
					if legacy {
						msg = text(e.Payload.Content)
					} else {
						msg, confirmed = c.userText(), true
					}
				}
			}
			// Codex 已有结构化来源时，不再用 Claude 的正文筛选或去重改判。
			if !confirmed {
				if !e.userTyped(msg, meta) || seen[msg] {
					msg = ""
				} else {
					seen[msg] = true
				}
			}
			if msg != "" {
				count++
				fmt.Fprintf(w, "## 第 %d 行 %s", i, e.Timestamp)
				if legacy {
					fmt.Fprint(w, "（旧格式，来源未经结构化确认）")
				}
				fmt.Fprint(w, "\n\n")
				if last != "" {
					fmt.Fprintf(w, "> 助手前一条：%s\n\n", strings.Join(strings.Fields(cut(last, ctxMax)), " "))
				}
				fmt.Fprintf(w, "%s\n\n", cut(msg, msgMax))
				last = ""
			}
		}
		if err != nil {
			return
		}
	}
}

// 内容是字符串，或 [{type, text}] 数组；数组里有工具结果时整条不算用户打的字。
func text(raw json.RawMessage) string {
	return strings.TrimSpace(textRaw(raw))
}

func textRaw(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct{ Type, Text string }
	json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "tool_result" {
			return ""
		}
		b.WriteString(p.Text)
	}
	return b.String()
}

// Claude 用户记录里用户说的话：打的字，或在提问框里的回答。回答存为工具结果，text 不收；
// 按 toolUseResult 的 questions、answers 认，不看 content 的英文套话（别的版本可能不同）。没回答的问题不输出。
func (e record) said() string {
	if t := text(e.Message.Content); t != "" {
		return t
	}
	var r struct {
		Questions []struct{ Question string }
		Answers   map[string]string
	}
	json.Unmarshal(e.ToolUseResult, &r)
	var b strings.Builder
	for _, q := range r.Questions {
		if a, ok := r.Answers[q.Question]; ok {
			fmt.Fprintf(&b, "提问框：%s\n回答：%s\n\n", q.Question, a)
		}
	}
	return strings.TrimSpace(b.String())
}

// 带 isMeta 的 user 记录的正文（A21b5a）。同一条消息的排队记录不带 isMeta，按正文相同认出。
// ponytail: 钩子运行时触发它的排队记录可能还没有 user 记录，这一条会漏；真遇到再改
func metaSet(transcript string) map[string]bool {
	fh, err := os.Open(transcript)
	if err != nil {
		return map[string]bool{}
	}
	defer fh.Close()
	return metaSetReader(fh)
}

func metaSetReader(input io.Reader) map[string]bool {
	m := map[string]bool{}
	r := bufio.NewReaderSize(input, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		var e record
		if json.Unmarshal(line, &e) == nil && e.Type == "user" && e.IsMeta {
			m[e.said()] = true
		}
		if err != nil {
			return m
		}
	}
}

// Claude 记录的正文 msg 是不是用户打的字（A19c 第 10 条）。history、review、confirm-goal、反思摘要共用这一个判据。
// 先看结构化字段：isMeta、isCompactSummary、origin；都没有时（旧记录、排队记录）才用前缀表。排队记录另按正文与 isMeta 记录相同认出（meta）。
func (e record) userTyped(msg string, meta map[string]bool) bool {
	switch {
	case msg == "", e.IsMeta, e.IsCompactSummary, meta[msg]:
		return false
	case e.Origin.Kind != "":
		return e.Origin.Kind == "human"
	}
	return typed(msg)
}

func typed(msg string) bool {
	if msg == "" {
		return false
	}
	for _, p := range notTyped {
		if strings.HasPrefix(msg, p) {
			return false
		}
	}
	return true
}

// 开启一轮的消息（A21b5）：用户打的字，或委派方的话——跨会话消息、开场任务（另一个会话开本会话时给的背景和任务）。
// 子代理交回（同以"Another Claude session sent a message"开头，第二行是 agent-message）、task-notification、系统通知不开新一轮。
// 返回委派方的话时只留正文，from 为真；不开启一轮时返回空。同一条跨会话消息记两次：排队记录带 hop-chain 属性，
// 用户记录多"Another Claude session sent a message"前缀、标签后还附平台提示，只有正文相同，摘要靠它去重。
// 真实使用是委派式的（会话 cdb3989e 用户亲手打的字 0 条），只认 typed() 时委派会话的摘要没有原话、停下复核拦过一次后整个会话不再清零。
// meta 是平台注入的正文（metaSet），不算用户打的字；跨会话消息也带 isMeta，按委派方认，不受它影响。
func opener(e record, msg string, meta map[string]bool) (s string, from bool) {
	if e.userTyped(msg, meta) {
		return msg, false
	}
	s = strings.TrimPrefix(msg, "Another Claude session sent a message:\n")
	if strings.HasPrefix(s, "<cross-session-message") {
		_, s, _ = strings.Cut(s, "\n")
		s, _, _ = strings.Cut(s, "</cross-session-message>")
		return strings.TrimSpace(s), true
	}
	if _, b, ok := strings.Cut(s, "</system-reminder>\n\n"); ok && strings.HasPrefix(s, "<system-reminder>") && strings.HasPrefix(b, "Background (from the session that started this one)") {
		return b, true
	}
	return "", false
}

// 第 1 条加最后 n 条：最初的请求不被后来的消息挤出窗口。
func firstLast(s []string, n int) []string {
	if len(s) <= n+1 {
		return s
	}
	return append([]string{s[0]}, s[len(s)-n:]...)
}

// 定期反思用的摘要（A21a5）：从会话记录取用户最近 5 条原话、助手最近 10 段文字，和距用户上一条消息的分钟数。
// 由钩子直接从会话记录生成，checker 读它，不经正在做事的会话转述。
// 开启一轮的消息按 opener() 收（A21b5）：人打的字进"用户最近的原话"，委派方的话另成"原生委派来源"一节（第 1 条加最近 5 条），
// 与 Codex 摘要同结构，读的一方不会把委派方的话当成用户的；子代理交回、task-notification 不收。
func digest(transcript string) string {
	fh, err := os.Open(transcript)
	if err != nil {
		return ""
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	var users, delegated, says []string
	seen := map[string]bool{} // 同一条消息会同时记成 user 和 queue-operation
	meta := metaSet(transcript)
	var lastUser time.Time
	for {
		line, err := r.ReadBytes('\n')
		var e record
		if json.Unmarshal(line, &e) == nil && !e.IsSidechain {
			switch {
			case e.Type == "assistant":
				if t := text(e.Message.Content); t != "" {
					says = append(says, e.Timestamp+" "+strings.Join(strings.Fields(cut(t, 300)), " ")) // 截 300 字：自定，无出处（A22g 盘点-A A030）
				}
			case e.Type == "user" || e.Type == "queue-operation" && e.Operation == "enqueue":
				msg := e.said()
				if e.Type != "user" {
					msg = text(e.Content)
				}
				if s, from := opener(e, msg, meta); s != "" && !seen[s] {
					seen[s] = true
					s = e.Timestamp + " " + cut(s, 500) // 截 500 字：自定，无出处（A22g 盘点-A A031）
					if from {
						delegated = append(delegated, s)
					} else {
						users = append(users, s)
						lastUser, _ = time.Parse(time.RFC3339, e.Timestamp) // 只算人打的字：委派方的话不是用户的，与 Codex 摘要一致
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				return ""
			}
			break
		}
	}
	mins := -1
	if !lastUser.IsZero() {
		mins = int(now().Sub(lastUser).Minutes())
	}
	tail := func(s []string, n int) []string { return s[max(0, len(s)-n):] }
	section := ""
	if len(delegated) > 0 { // 第 1 条是开场任务或最早的委派：委派式会话的总任务
		section = "\n\n## 原生委派来源\n\n别的会话或父代理发来的话，不是用户本人打的字。\n\n- " + strings.Join(firstLast(delegated, digestUsers), "\n- ")
	}
	return "# 中途复查摘要\n\n距用户上一条消息：" + strconv.Itoa(mins) + " 分钟\n\n## 用户最近的原话\n\n- " + strings.Join(tail(users, digestUsers), "\n- ") + section +
		"\n\n## 助手最近说的话\n\n- " + strings.Join(tail(says, digestSays), "\n- ") + "\n"
}
