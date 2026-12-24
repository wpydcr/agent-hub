package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type codexRecord struct {
	Type, Timestamp string
	Line            int `json:"-"`
	Meta            struct {
		Sender struct{ Text string } `json:"sender_user_messages"`
	} `json:"metadata"`
	Payload struct {
		Type, Role, Author, Recipient, Name, Phase string
		Namespace, Status                          string
		Arguments, Input                           string // 工具调用的参数：function_call 用 arguments，custom_tool_call 用 input
		TurnID                                     string `json:"turn_id"`
		LastAgentMessage                           string `json:"last_agent_message"`
		Error                                      json.RawMessage
		Item                                       struct {
			Type, Status, Kind string
			AgentPath          string `json:"agent_path"`
			AgentThread        string `json:"agent_thread_id"`
			ExitCode           *int   `json:"exit_code"`
			Command            json.RawMessage
			Changes            map[string]struct{ Type string }
		}
		Output   json.RawMessage
		Content  []struct{ Type, Text string }
		Metadata struct {
			TurnID string          `json:"turn_id"`
			Items  json.RawMessage `json:"content_item_metadata"`
		} `json:"internal_chat_message_metadata_passthrough"`
	}
}

func (e codexRecord) assistantText() string {
	if e.Payload.Type != "message" || e.Payload.Role != "assistant" {
		return ""
	}
	var parts []string
	for _, p := range e.Payload.Content {
		if p.Type == "output_text" {
			parts = append(parts, p.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// 续写分段按文件名中的启动时间排序。Windows 上追加写时文件修改时间可能不变。
// 每个子会话只读最新一段末尾 256 KiB（自定）。
func codexChildTail(sid string) []byte {
	if !sessRE.MatchString(sid) {
		return nil
	}
	files := codexRollouts(sid)
	if len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	return fileTail(files[len(files)-1])
}

// 末尾 256 KiB 里的整行。读不了时为空。
func fileTail(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil || size == 0 {
		return nil
	}
	tail := make([]byte, min(size, 256<<10))
	offset := size - int64(len(tail))
	if _, err := f.ReadAt(tail, offset); err != nil {
		return nil
	}
	if offset > 0 {
		_, tail, _ = bytes.Cut(tail, []byte{'\n'}) // 首行可能从工具输出中间开始。
	}
	return tail
}

type childReply struct {
	text     string
	progress string // 本轮已发出的进度。只供协调，不算答复或停工。
	running  bool   // 只认本轮开始或进度。没有可转发的答复不代表仍在运行。
	event    string // 原生结束事件的签名。没有结束事件时为空。
	at       time.Time
	assigned bool // 已指定接任者，等接手确认
}

func (e codexRecord) stoppedReply(text string) childReply {
	at, _ := time.Parse(time.RFC3339, e.Timestamp)
	// 旧记录可能缺 turn_id 或时间。两者都缺时只能按同一份回信去重。
	key := hashOf([]byte(fmt.Sprintln(e.Payload.TurnID, e.Timestamp, text)))
	return childReply{text: text, event: key, at: at}
}

func latestChildReply(sid string) childReply {
	tail := codexChildTail(sid)
	if tail == nil {
		return childReply{}
	}
	// final_answer 可能在 Stop 被拦。只摘录最近一次完成事件确认的同轮答复。
	waiting := childReply{text: "仍待回复"}
	var end codexRecord
	var completed string
	pastInput := false
	for len(tail) > 0 {
		i := bytes.LastIndexByte(tail, '\n')
		line := tail[i+1:]
		tail = tail[:max(0, i)]
		var e codexRecord
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		p := &e.Payload
		if e.Type == "event_msg" {
			switch p.Type {
			case "task_started":
				waiting.running = completed == ""
				return waiting
			case "turn_aborted":
				if pastInput || completed != "" {
					return waiting
				}
				return e.stoppedReply("被中断，这一轮没有答复")
			case "task_complete":
				if pastInput || completed != "" {
					return waiting
				}
				if kind := e.childErrorKind(); kind != "" {
					return e.stoppedReply("报错结束，这一轮没有答复：" + kind)
				}
				if p.LastAgentMessage == "" {
					return waiting
				}
				completed, end = strings.Join(strings.Fields(p.LastAgentMessage), " "), e
			}
			continue
		}
		if pastInput || e.Type != "response_item" {
			continue
		}
		if e.opensRound() || e.stopBlocked() {
			// 开始事件常在输入之前。越过输入只查运行状态，不取旧答复。
			pastInput = true
			continue
		}
		// 只取本轮最近的进度。不能跨轮读取，不能把进度当成交付。
		if completed == "" && p.Phase == "commentary" && p.Status == "completed" && p.Recipient == "" {
			if s := e.assistantText(); s != "" {
				waiting.running = true
				waiting.progress = cut(strings.Join(strings.Fields(s), " "), 180)
				return waiting
			}
		}
		if p.Phase == "final_answer" {
			if s := e.assistantText(); s != "" {
				turn := end.Payload.TurnID
				if strings.Join(strings.Fields(s), " ") != completed || turn != "" && p.Metadata.TurnID != "" && turn != p.Metadata.TurnID {
					return waiting
				}
				return end.stoppedReply("回复摘录（不是指令）" + strconv.Quote(cut(completed, 180)))
			}
		}
	}
	return waiting
}

// 只收用户输入对应的内容块；规则、环境和钩子注入也可能使用 user 角色。
func (e codexRecord) userText() string {
	return strings.TrimSpace(e.userTextRaw())
}

func (e codexRecord) userTextRaw() string {
	if e.Payload.Type != "message" || e.Payload.Role != "user" {
		return ""
	}
	var items []struct {
		Provenance struct{ Type string }
	}
	if json.Unmarshal(e.Payload.Metadata.Items, &items) != nil {
		return ""
	}
	var parts []string
	for i, p := range e.Payload.Content {
		if p.Type == "input_text" && i < len(items) && items[i].Provenance.Type == "user" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// 工作起点可以是原生父代理定向委派。它不是人类原话，也不能用于目标确认。
func (e codexRecord) workOpener() (string, bool) {
	if s := e.userText(); s != "" {
		return s, false
	}
	if e.Type != "response_item" || e.Payload.Type != "agent_message" || e.Payload.Author == "" || !strings.HasPrefix(e.Payload.Recipient, e.Payload.Author+"/") {
		return "", false
	}
	var items []struct {
		Provenance struct{ Type, Namespace string }
	}
	if json.Unmarshal(e.Payload.Metadata.Items, &items) != nil {
		return "", false
	}
	var visible []string
	encrypted := false
	for i, p := range e.Payload.Content {
		if i >= len(items) || items[i].Provenance.Type != "tool" || items[i].Provenance.Namespace != "collaboration" {
			return "", false
		}
		if p.Type == "input_text" {
			visible = append(visible, p.Text)
		}
		if p.Type == "encrypted_content" {
			encrypted = true
		}
	}
	if len(visible) == 0 || !encrypted {
		return "", false
	}
	return fmt.Sprintf("第 %d 行 %s\nauthor：%s\nrecipient：%s\n可见文本：\n%s\n正文加密不可读，须从已确认 goal、相关节点或原始委派上下文补核；不当人类原话，不表示用户同意。加密块未复制。", e.Line, e.Timestamp, e.Payload.Author, e.Payload.Recipient, strings.Join(visible, "\n")), true
}

// 平台调度是独立委托，不是本会话里的人打了字。只认原生工具和调度编号。
func (e codexRecord) scheduled() (string, string) {
	p := &e.Payload
	var raw string
	if e.Type != "response_item" || p.Type != "function_call_output" || p.Namespace != "agent" || p.Name != "automation_run" || json.Unmarshal(p.Output, &raw) != nil {
		return "", ""
	}
	raw = strings.TrimSpace(raw)
	_, rest, _ := strings.Cut(raw, "<automation_id>")
	id, rest, ok := strings.Cut(rest, "</automation_id>")
	id = strings.TrimSpace(id)
	_, body, _ := strings.Cut(rest, "<instructions>")
	task, _, closed := strings.Cut(body, "</instructions>")
	task = strings.TrimSpace(task)
	if !ok || !closed || !strings.HasPrefix(raw, "<heartbeat>") || !strings.HasSuffix(raw, "</heartbeat>") || !sessRE.MatchString(id) || task == "" {
		return "", ""
	}
	return id, task
}

// 子会话的汇报和主会话自己的兜底提醒：都为原来的要求服务，不是新要求，不开新一轮（A20e6）。
// ponytail: 同一会话另有别的定时任务、那一轮结束后再来汇报时，复核范围仍停在那个定时任务；真遇到再切回。
func (e codexRecord) followUp(children map[string]bool) bool {
	_, task := e.scheduled()
	return supervisionTimer(task) || e.Payload.Type == "function_call_output" && e.Payload.Name == "send_message_to_thread" && children[e.relaySource()]
}

// 带前置说明的提醒仍保留整段转述和行号，不把它认作人打的新要求。
func (e codexRecord) timerNote(task string) string {
	return fmt.Sprintf("第 %d 行 %s 定时任务\n%s", e.Line, e.Timestamp, task)
}

// 本轮起点：本地输入、原生委派、主会话转话或定时任务。
// 只收转话的子会话原先认不出起点：Stop 放行、review 没材料。
func (e codexRecord) opensRound() bool {
	if s, _ := e.workOpener(); s != "" {
		return true
	}
	input, users := e.relayed()
	id, _ := e.scheduled()
	return id != "" || input != "" || len(users) > 0
}

// 宿主另起一行接在用户的话后面的提示。条数每次不同，不去掉，同一句话就去不了重。
var hostHint = regexp.MustCompile(`^(?:Host: A sender user message is unavailable|Host notice: some original assistant context is unavailable)`)

// 主会话用 create_thread、send_message_to_thread 转来的消息（A21a5c）。返回主会话写的 <input> 转述，
// 和桌面版转达那一刻从发送方线程抓下的用户原话（metadata.sender_user_messages.text 里 "user: " 开头的行，续行并入；"assistant: " 的不收）。
func (e codexRecord) relayed() (input string, users []string) {
	var out string
	if e.Payload.Type != "function_call_output" || e.Payload.Name != "create_thread" && e.Payload.Name != "send_message_to_thread" || json.Unmarshal(e.Payload.Output, &out) != nil {
		return "", nil
	}
	if _, rest, ok := strings.Cut(out, "<input>"); ok {
		input, _, _ = strings.Cut(rest, "</input>")
		input = strings.TrimSpace(input)
	}
	user, inject := false, false
	for _, l := range strings.Split(e.Meta.Sender.Text, "\n") {
		switch {
		// 平台注入（如 Goal 状态变更）也挂在 "user: " 下，不是用户打的字（实测，A20e）。
		// ponytail: 注入块不闭合时其后全跳过；真实样本都闭合，见到不闭合的再按下一行 "user: " 截断。
		case inject || strings.HasPrefix(strings.TrimPrefix(l, "user: "), "<codex_internal_context"):
			inject, user = !strings.Contains(l, "</codex_internal_context>"), false
		case strings.HasPrefix(l, "user: "):
			users, user = append(users, strings.TrimPrefix(l, "user: ")), true
		case strings.HasPrefix(l, "assistant: "), strings.HasPrefix(l, ">>>"), hostHint.MatchString(l):
			user = false
		case user:
			users[len(users)-1] += "\n" + l
		}
	}
	return input, users
}

// 用户引用别的会话时，平台在原话前包一段说明和会话编号。不去掉，它先占掉截断的字数，用户的话反被截掉（A21a5b1）。
func myRequest(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n")
	if _, rest, ok := strings.Cut(s, "\n## My request:\n"); ok && strings.HasPrefix(s, "## Referenced chats with Codex:") {
		return strings.TrimSpace(rest)
	}
	return s
}

// 投递来源线程，平台写在 output 的 <source_thread_id> 里。子会话的汇报发进协调会话也是这个形式（A21b5g2）。
func (e codexRecord) relaySource() string {
	var out string
	json.Unmarshal(e.Payload.Output, &out)
	_, rest, _ := strings.Cut(out, "<source_thread_id>")
	if id, _, _ := strings.Cut(rest, "</source_thread_id>"); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return "来源不明"
}

var childHTTPStatus = regexp.MustCompile(`(?i)(?:^|\b(?:status(?: code)?|http|error)[: =]+)([45][0-9]{2})\b`)

// 报错正文也可能回显调用参数。只反馈类别，请求编号变化不代表故障变化。
func (e codexRecord) childErrorKind() string {
	var fail struct {
		Message string
		Info    json.RawMessage `json:"codex_error_info"`
	}
	if e.Payload.LastAgentMessage != "" || json.Unmarshal(e.Payload.Error, &fail) != nil || fail.Message == "" {
		return ""
	}
	if m := childHTTPStatus.FindStringSubmatch(fail.Message); m != nil {
		return "HTTP " + m[1]
	}
	var kind string
	json.Unmarshal(fail.Info, &kind)
	switch kind {
	case "invalid_request", "context_window_exceeded", "usage_limit_exceeded", "server_overloaded", "unauthorized", "internal_server_error":
		return kind
	}
	return "其他错误"
}

// 子会话的第一条任务（人打的字或主会话转来的 <input>），给协调清单认子会话用。
// 清单里只有会话 id 时，用户用任务名指某个子会话，主会话认不出是哪个（A20e）。
// 线程标题不可靠：create_thread 传的 title 没写进 state。只读开头 200 行：自定，无出处，首条任务在开头几十行。
func childTask(sid string) string {
	files := codexRollouts(sid)
	if len(files) == 0 {
		return ""
	}
	sort.Strings(files)
	f, err := os.Open(files[0])
	if err != nil {
		return ""
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for range 200 {
		line, err := r.ReadBytes('\n')
		var e codexRecord
		if json.Unmarshal(line, &e) == nil && e.Type == "response_item" {
			s := e.userText()
			if s == "" {
				s, _ = e.relayed()
			}
			if s != "" {
				return strings.Join(strings.Fields(s), " ")
			}
		}
		if err != nil {
			return ""
		}
	}
	return ""
}

// item_completed 只收操作事件，跳过重复的助手文字。
// 同一段委托群发给几个子会话时，开头可能一字不差，分工那句在 80 字以后。
// 和别的子会话共同的开头超过 60 字时，从分岔前 10 字起截，前面标"…"。截 80 字、60、10：自定，无出处。
func taskLabel(task string, all []string) string {
	rs, common := []rune(task), 0
	for _, o := range all {
		if o == task {
			continue
		}
		n, ro := 0, []rune(o)
		for n < len(rs) && n < len(ro) && rs[n] == ro[n] {
			n++
		}
		common = max(common, n)
	}
	if common > 60 {
		return "…" + cut(string(rs[common-10:]), 80)
	}
	return cut(task, 80)
}

var codexLineHead = regexp.MustCompile(`^\{"timestamp":"[^"]*",(?:"ordinal":\d+,)?"type":"(\w+)","payload":\{(?:"type":"(\w+)"(?:,"thread_id":"[^"]*","turn_id":"[^"]*","item":\{"type":"(\w+)")?)?`)

// 最外层和最里层的类型。认不出时都为空。
func codexKind(line []byte) (top, kind string) {
	m := codexLineHead.FindSubmatch(line[:min(len(line), 400)])
	if m == nil || string(m[1]) == "event_msg" && len(m[2]) == 0 {
		return "", ""
	}
	return string(m[1]), cmp.Or(string(m[3]), string(m[2]), string(m[1]))
}

// Codex 记录里没有读者的行：压缩快照、用量、插件工具结果、普通工具输出。类型写在行首，认不出时照常解析。
// more 是这一处另外要读的类型。字符串里的引号都带反斜杠，搜到带引号的名字一定是结构。
func codexSkip(more ...string) func([]byte) bool {
	return func(line []byte) bool {
		has := func(s string) bool { return bytes.Contains(line, []byte(s)) }
		top, kind := codexKind(line)
		switch {
		case kind == "":
			return false
		case slices.Contains(more, kind):
			return false
		case kind == "function_call_output" || kind == "custom_tool_call_output": // 转话和定时任务也记成工具输出
			return !has(`_thread"`) && !has(`"automation_run"`)
		case kind == "McpToolCall": // 里面跑的 review
			return !has("review --tool codex")
		}
		return top != "response_item" && !slices.Contains([]string{"session_meta", "task_started", "task_complete", "turn_aborted",
			"item_completed", "CommandExecution", "FileChange", "SubAgentActivity"}, kind)
	}
}

func readCodex(transcript string, visit func(codexRecord)) bool {
	f, err := os.Open(transcript)
	if err != nil {
		return false
	}
	defer f.Close()
	for n, line := range lines(f, codexSkip(), &err) {
		var e codexRecord
		if json.Unmarshal(line, &e) == nil && (e.Type == "response_item" ||
			e.Type == "event_msg" && (e.Payload.Type == "task_started" || e.Payload.Type == "task_complete" || e.Payload.Type == "turn_aborted") ||
			e.Type == "event_msg" && e.Payload.Type == "item_completed" &&
				(e.Payload.Item.Type == "CommandExecution" || e.Payload.Item.Type == "FileChange" || e.Payload.Item.Type == "SubAgentActivity")) {
			e.Line = n
			visit(e)
		}
	}
	return err == nil
}

// 最后一条定期反思注入之后，模型第一次发出条目（developer、user 消息和 *_output 以外的 response_item）的时间；
// pending 表示还没发出。exec 内部的调用只记成 event_msg，不算（A21a5d）。
// 读不出记录、找不到计时起点时照常注入；未知的新条目类型也算发出，不会让反思静默停掉。
// checking 是所有未结束核查中最近一次进展的时间。缺少进展时用启动时间。
// workOnly：两轮之间停着的时间不算，seen 往后推。每小时醒几分钟的检查会话，否则一醒就到点（A21a5g）。
func codexReflectSeen(transcript string, workOnly bool) (seen time.Time, pending bool, checking time.Time) {
	var last, stopped time.Time
	type run struct {
		at     time.Time
		thread string
	}
	running := map[string]run{}
	readCodex(transcript, func(e codexRecord) {
		if at, err := time.Parse(time.RFC3339, e.Timestamp); workOnly && err == nil {
			if e.Type == "event_msg" {
				switch e.Payload.Type {
				case "task_complete", "turn_aborted":
					// 停下后可能还有子代理交回，用户消息也可能先于下一轮开始。
					stopped = at
				case "task_started":
					if seen.IsZero() && !pending {
						// 首次提醒前也要累计工作时间。每次从原生记录重算，不把上次推迟后的时间再推一次。
						seen = at
					} else if !seen.IsZero() {
						end := stopped
						if end.IsZero() {
							end = last
						} // 旧记录缺少结束事件
						if !end.IsZero() && at.After(end) && !end.Before(seen) {
							seen = seen.Add(at.Sub(end))
						}
					}
					stopped = time.Time{}
				}
			}
			last = at
		}
		if it := e.Payload.Item; e.Type == "event_msg" && it.Type == "SubAgentActivity" {
			if role, _ := codexRole(it.AgentPath); role == "checker" {
				if it.Kind == "started" {
					t, _ := time.Parse(time.RFC3339, e.Timestamp)
					running[it.AgentPath] = run{t, it.AgentThread}
				} else if it.Kind == "completed" || it.Kind == "interrupted" {
					delete(running, it.AgentPath)
				}
			}
		}
		switch {
		case e.Type != "response_item" || strings.HasSuffix(e.Payload.Type, "_output") || e.Payload.Role == "user":
		case e.Payload.Role == "developer":
			for _, c := range e.Payload.Content { // 重开提醒等可能排在前面，不只看开头
				if strings.Contains(c.Text, "[agent-hub 定期反思]") {
					seen, pending = time.Time{}, true
				}
			}
		case pending:
			seen, _ = time.Parse(time.RFC3339, e.Timestamp)
			pending = false
		}
	})
	for _, r := range running {
		if at := checkerProgress(r.thread, r.at); at.After(checking) {
			checking = at
		}
	}
	return
}

// 父会话可能漏记结束。倒查核查自己的记录，完成（含报错）或中断返回零值。
// final_answer 仍可能被 Stop 拦截。只有模型和工具的实际进展能延长等待，token_count 不能。
func checkerProgress(thread string, started time.Time) time.Time {
	tail := codexChildTail(thread)
	for len(tail) > 0 {
		i := bytes.LastIndexByte(tail, '\n')
		line := tail[i+1:]
		tail = tail[:max(0, i)]
		var e codexRecord
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		at, err := time.Parse(time.RFC3339, e.Timestamp)
		if err == nil && at.Before(started) {
			break
		}
		p := &e.Payload
		switch {
		case e.Type == "event_msg" && (p.Type == "task_complete" || p.Type == "turn_aborted"):
			return time.Time{}
		case e.Type == "event_msg" && (p.Type == "task_started" || p.Type == "item_completed"),
			e.Type == "response_item" && (p.Role == "assistant" || p.Type == "reasoning" ||
				strings.HasSuffix(p.Type, "_call") || strings.HasSuffix(p.Type, "_output")):
			if err != nil {
				return started
			}
			return at
		}
	}
	return started
}

func codexDigest(transcript, sid string) string {
	children := reportingThreads(sid)
	var users, delegated, says, relayed []string
	var userLines, delegateLines []int
	var commands, files []string
	seen := map[string]bool{}
	var lastUser time.Time
	var scheduled string
	var all course
	var goal sessionGoal
	if !readCodex(transcript, func(e codexRecord) {
		goal.codex(e)
		// 自定窗口分开保留，避免连续命令挤掉文件记录。命令正文、输出和补丁按行号回查。
		if e.Type == "event_msg" {
			item := e.Payload.Item
			switch item.Type {
			case "CommandExecution":
				if !readOnly(codexStopItem{Command: item.Command}.script()) {
					all.row(e.Line, e.Timestamp).acts++
				}
				code := "未知"
				if item.ExitCode != nil {
					code = " " + strconv.Itoa(*item.ExitCode)
				}
				commands = append(commands[max(0, len(commands)-7):], fmt.Sprintf("第 %d 行 命令 退出码%s %s", e.Line, code, cut(item.Status, 20)))
			case "FileChange":
				all.row(e.Line, e.Timestamp).acts++
				var paths []string
				for path, change := range item.Changes {
					paths = append(paths, fmt.Sprintf("%s %q", cut(change.Type, 12), cut(path, 120)))
				}
				sort.Strings(paths)
				entry := fmt.Sprintf("第 %d 行 文件 %s 共 %d 项 %s", e.Line, cut(item.Status, 20), len(paths), strings.Join(paths[:min(3, len(paths))], "、"))
				files = append(files[max(0, len(files)-3):], entry)
			}
			return
		}
		if id, task := e.scheduled(); id != "" {
			if !strings.HasPrefix(task, timerMark) {
				scheduled = e.timerNote(task)
			}
		} else if e.followUp(children) {
			return // 子会话的进度另列在子会话清单里
		} else if scheduled != "" && e.opensRound() {
			scheduled = ""
		}
		if s := e.userText(); s != "" {
			userLines = append(userLines, e.Line)
			all.open(e.Line, e.Timestamp, "用户："+myRequest(s))
			users = append(users, e.Timestamp+" "+cut(myRequest(s), 500)) // 截 500 字：自定，无出处（A22g 盘点-A A004）
			lastUser, _ = time.Parse(time.RFC3339, e.Timestamp)
		}
		if s, from := e.workOpener(); from {
			delegateLines = append(delegateLines, e.Line)
			delegated = append(delegated, s)
			all.open(e.Line, e.Timestamp, "委派方："+s)
		}
		input, us := e.relayed()
		if input != "" || len(us) > 0 {
			delegateLines = append(delegateLines, e.Line)
		}
		if input != "" {
			all.open(e.Line, e.Timestamp, "委派方："+input)
			delegated = append(delegated, fmt.Sprintf("第 %d 行 %s %s\n会话 %s 发来，转述，不是用户原话：\n%s", e.Line, e.Timestamp, e.Payload.Name, e.relaySource(), input))
		}
		for _, u := range us { // 每次转达都抓近期消息，同一句会反复出现：按正文去重
			if u = myRequest(u); u != "" && !seen[u] {
				seen[u] = true
				relayed = append(relayed, cut(u, 500)+"（会话 "+e.relaySource()+"，不晚于 "+e.Timestamp+"）") // 截 500 字：同"用户最近的原话"，自定，无出处（A22g 盘点-A A004）
			}
		}
		if s := e.assistantText(); s != "" {
			all.row(e.Line, e.Timestamp).last = s
			says = append(says, e.Timestamp+" "+strings.Join(strings.Fields(cut(s, 300)), " ")) // 截 300 字：自定，无出处（A22g 盘点-A A005）
		}
	}) {
		return ""
	}
	mins := -1
	if !lastUser.IsZero() {
		mins = int(now().Sub(lastUser).Minutes())
	}
	section := ""
	if len(relayed) > 0 { // 这些是用户原话，但不是本线程里人打的字，不算进"距用户上一条消息"
		// 平台每次投递都抓发送方最近的用户原话、不带时间；发送方用户不再说话时，同一句每次都在（A21b5g2）。只留首次，标来源和首次投递时刻。
		section = "\n\n## 别的会话转来的用户原话（括号里是来源会话和首次投递时刻，话不晚于这时说的）\n\n- " + strings.Join(firstLast(relayed, digestUsers), "\n- ")
	}
	if scheduled != "" {
		delegated = append(delegated, scheduled)
	}
	if len(delegated) > 0 { // 第 1 条加最后 5 条：自定，无出处（A22g 盘点-A A006）
		section += "\n\n## 原生委派来源\n\n" + strings.Join(firstLast(delegated, 5), "\n\n")
	}
	// 窗口外和截断处也可能有仍有效的限制。只列原生行号，不把完整对话放进摘要。
	if len(userLines)+len(delegateLines) > 0 {
		section += "\n\n## 输入来源（按下方原生记录回查）\n"
		if len(userLines) > 0 {
			section += "\n本会话用户：第 " + lineList(userLines) + " 行"
		}
		if len(delegateLines) > 0 {
			section += "\n委派或转话：第 " + lineList(delegateLines) + " 行"
		}
	}
	section += "\n\n## 最近操作（按原生记录行号回查）\n\n" + transcript
	for _, group := range [][]string{commands, files} {
		if len(group) > 0 {
			section += "\n\n- " + strings.Join(group, "\n- ")
		}
	}
	// 留第一条，方便直接对照最初的请求。
	return "# 中途复查摘要\n\n距用户上一条消息：" + strconv.Itoa(mins) + " 分钟\n\n" + goal.section(sid) + "## 用户最近的原话\n\n- " + strings.Join(firstLast(users, digestUsers), "\n- ") + section + all.text() +
		"\n\n## 助手最近说的话\n\n- " + strings.Join(says[max(0, len(says)-digestSays):], "\n- ") + "\n"
}
