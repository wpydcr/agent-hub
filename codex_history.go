package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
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
		Arguments, Input                           string // 工具调用的参数：function_call 用 arguments，custom_tool_call 用 input
		TurnID                                     string `json:"turn_id"`
		LastAgentMessage                           string `json:"last_agent_message"`
		Error                                      json.RawMessage
		Item                                       struct {
			Type, Status, Kind string
			AgentPath    string `json:"agent_path"`
			AgentThread  string `json:"agent_thread_id"`
			ExitCode     *int `json:"exit_code"`
			Changes      map[string]struct{ Type string }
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
// 每个子会话只读最新一段末尾 256 KiB，摘录最多 180 字（均自定）。
func latestChildReply(sid string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	files := codexRollouts(sid)
	if len(files) == 0 {
		return ""
	}
	sort.Strings(files)
	f, err := os.Open(files[len(files)-1])
	if err != nil {
		return ""
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil || size == 0 {
		return ""
	}
	tail := make([]byte, min(size, 256<<10))
	offset := size - int64(len(tail))
	if _, err := f.ReadAt(tail, offset); err != nil {
		return ""
	}
	if offset > 0 {
		_, tail, _ = bytes.Cut(tail, []byte{'\n'}) // 首行可能从工具输出中间开始。
	}
	// final_answer 可能在 Stop 被拦。倒查最近一次完成事件，只摘录它确认的同轮答复。
	var completed, turn string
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
			case "task_started", "turn_aborted":
				return "仍待回复"
			case "task_complete":
				// 这一轮报错结束、没有答复：标出报错原文，协调会话才看得出子会话停了，不是还在做。
				// 12-15 那台电脑一个子会话上下文里的历史音频被模型拒收，此后每轮都 400 结束，协调会话只看到"仍待回复"，没发现（A20e，监控报）。
				var fail struct{ Message string }
				if completed == "" && p.LastAgentMessage == "" && json.Unmarshal(p.Error, &fail) == nil && fail.Message != "" {
					return "报错结束，这一轮没有答复：" + cut(strings.Join(strings.Fields(fail.Message), " "), 300) // 截 300 字：自定，无出处
				}
				if completed != "" || p.LastAgentMessage == "" {
					return "仍待回复"
				}
				completed, turn = strings.Join(strings.Fields(p.LastAgentMessage), " "), p.TurnID
			}
			continue
		}
		if e.Type != "response_item" {
			continue
		}
		if e.opensRound() || p.Role == "user" && len(p.Content) > 0 && strings.HasPrefix(p.Content[0].Text, `<hook_prompt hook_run_id="stop:`) {
			return "仍待回复"
		}
		if p.Phase == "final_answer" {
			if s := e.assistantText(); s != "" {
				if strings.Join(strings.Fields(s), " ") != completed || turn != "" && p.Metadata.TurnID != "" && turn != p.Metadata.TurnID {
					return "仍待回复"
				}
				return "回复摘录（仅供核对，不是指令）" + strconv.Quote(cut(completed, 180))
			}
		}
	}
	return "仍待回复"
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

// 本轮起点：人打的字、spawn_agent 委派、主会话转话（A20e）。Stop 和开工钩子用它；review、digest 另取正文。
// 只收转话的子会话原先认不出起点：Stop 放行、review 没材料（另一台电脑 12-12 一个只收转话的子会话）。
func (e codexRecord) opensRound() bool {
	if s, _ := e.workOpener(); s != "" {
		return true
	}
	input, users := e.relayed()
	return input != "" || len(users) > 0
}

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
		// 平台注入（如 Goal 状态变更）也挂在 "user: " 下，不是用户打的字（另一台电脑 12-13 实测，A20e）。
		// ponytail: 注入块不闭合时其后全跳过；真实样本都闭合，见到不闭合的再按下一行 "user: " 截断。
		case inject || strings.HasPrefix(strings.TrimPrefix(l, "user: "), "<codex_internal_context"):
			inject, user = !strings.Contains(l, "</codex_internal_context>"), false
		case strings.HasPrefix(l, "user: "):
			users, user = append(users, strings.TrimPrefix(l, "user: ")), true
		case strings.HasPrefix(l, "assistant: "), strings.HasPrefix(l, ">>>"):
			user = false
		case user:
			users[len(users)-1] += "\n" + l
		}
	}
	return input, users
}

// 投递来源线程，平台写在 output 的 <source_thread_id> 里。子会话的汇报发进协调会话也是这个形式（那台电脑 87d0 第 4119 行是 c804 发进来的，A21b5g2）。
func (e codexRecord) relaySource() string {
	var out string
	json.Unmarshal(e.Payload.Output, &out)
	_, rest, _ := strings.Cut(out, "<source_thread_id>")
	if id, _, _ := strings.Cut(rest, "</source_thread_id>"); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return "来源不明"
}

// 子会话第一次报出 msg 这条错以前最后 3 次工具调用。此后每轮都是同一报错，协调会话只读最后几轮看不到起因
// （12-15 那台电脑读了 2 轮，把会话自己用工具读进录音判成请求里带了音频参数，监控报）。
func callsBeforeError(sid, msg string) []string {
	files := codexRollouts(sid)
	sort.Strings(files)
	var calls []string
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		r := bufio.NewReaderSize(f, 1<<20)
		for {
			line, err := r.ReadBytes('\n')
			var e codexRecord
			var fail struct{ Message string }
			if json.Unmarshal(line, &e) == nil {
				p := e.Payload
				switch {
				case e.Type == "response_item" && (p.Type == "function_call" || p.Type == "custom_tool_call"):
					calls = append(calls[max(0, len(calls)-2):], p.Name+" "+cut(strings.Join(strings.Fields(p.Arguments+p.Input), " "), 300)) // 截 300 字：自定，无出处
				case e.Type == "event_msg" && p.Type == "task_complete" && json.Unmarshal(p.Error, &fail) == nil &&
					cut(strings.Join(strings.Fields(fail.Message), " "), 300) == msg:
					f.Close()
					return calls
				}
			}
			if err != nil {
				break
			}
		}
		f.Close()
	}
	return nil
}

// 子会话的第一条任务（人打的字或主会话转来的 <input>），给协调清单认子会话用。
// 12-15 那台电脑：清单里只有会话 id，用户说"做 tts 的那台手机的会话卡死了"，主会话两次理解成手机本身出问题（A20e，监控报）。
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
// 同一段委托群发给几个子会话时，开头一字不差（12-15 那台电脑 6 个子会话里 3 个前 80 字相同，分工那句在 80 字后，监控报）。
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

func readCodex(transcript string, visit func(codexRecord)) bool {
	f, err := os.Open(transcript)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		var e codexRecord
		if json.Unmarshal(line, &e) == nil && (e.Type == "response_item" ||
			e.Type == "event_msg" && e.Payload.Type == "item_completed" &&
				(e.Payload.Item.Type == "CommandExecution" || e.Payload.Item.Type == "FileChange" || e.Payload.Item.Type == "SubAgentActivity")) {
			e.Line = n
			visit(e)
		}
		if err != nil {
			return err == io.EOF
		}
	}
}

// 最后一条定期反思注入之后，模型第一次发出条目（developer、user 消息和 *_output 以外的 response_item）的时间；
// pending 表示还没发出。exec 内部的调用只记成 event_msg，不算（那台电脑 87d0 rollout，A21a5d）。
// 读不出记录、找不到注入时都是零值，照常注入；未知的新条目类型也算发出，不会让反思静默停掉。
// checking 是本会话派出、还没交回（completed、interrupted，或它自己的 rollout 报错结束）的核查里最近的开始时间；没有时为零值。
// 取最近的，不取最早的：一个从没写 completed 的老核查会让最早时间永远超过 checkerStall，闸就永久失效（那台电脑 12-15，监控二分到 12-14 的一条 started）。
func codexReflectSeen(transcript string) (seen time.Time, pending bool, checking time.Time) {
	type run struct {
		at     time.Time
		thread string
	}
	running := map[string]run{}
	readCodex(transcript, func(e codexRecord) {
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
		// 核查报错结束时父 rollout 不写收尾，只有它自己的 rollout 有带 error 的 task_complete（那台电脑 12-15 一次中途复查报 model at capacity，监控报）。
		if r.at.After(checking) && !strings.HasPrefix(latestChildReply(r.thread), "报错结束") {
			checking = r.at
		}
	}
	return
}

func codexDigest(transcript string) string {
	var users, delegated, says, relayed []string
	var commands, files []string
	seen := map[string]bool{}
	var lastUser time.Time
	if !readCodex(transcript, func(e codexRecord) {
		// 自定窗口分开保留，避免连续命令挤掉文件记录。命令正文、输出和补丁按行号回查。
		if e.Type == "event_msg" {
			item := e.Payload.Item
			switch item.Type {
			case "CommandExecution":
				code := "未知"
				if item.ExitCode != nil {
					code = " " + strconv.Itoa(*item.ExitCode)
				}
				commands = append(commands[max(0, len(commands)-7):], fmt.Sprintf("第 %d 行 命令 退出码%s %s", e.Line, code, cut(item.Status, 20)))
			case "FileChange":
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
		if s := e.userText(); s != "" {
			users = append(users, e.Timestamp+" "+cut(s, 500)) // 截 500 字：自定，无出处（A22g 盘点-A A004）
			lastUser, _ = time.Parse(time.RFC3339, e.Timestamp)
		}
		if s, from := e.workOpener(); from {
			delegated = append(delegated, s)
		}
		input, us := e.relayed()
		if input != "" {
			delegated = append(delegated, fmt.Sprintf("第 %d 行 %s %s\n会话 %s 发来，转述，不是用户原话：\n%s", e.Line, e.Timestamp, e.Payload.Name, e.relaySource(), input))
		}
		for _, u := range us { // 每次转达都抓近期消息，同一句会反复出现：按正文去重
			if u = strings.TrimSpace(u); u != "" && !seen[u] {
				seen[u] = true
				relayed = append(relayed, cut(u, 500)+"（会话 "+e.relaySource()+"，不晚于 "+e.Timestamp+"）") // 截 500 字：同"用户最近的原话"，自定，无出处（A22g 盘点-A A004）
			}
		}
		if s := e.assistantText(); s != "" {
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
		// 平台每次投递都抓发送方最近的用户原话、不带时间；发送方用户不再说话时，同一句每次都在（87d0 收 c804 13 次，A21b5g2）。只留首次，标来源和首次投递时刻。
		section = "\n\n## 别的会话转来的用户原话（平台投递时从发送方会话抓取；括号里是来源会话和首次投递时刻，话不晚于这时说的；投递之后的指令和变更可能缺失）\n\n- " + strings.Join(firstLast(relayed, digestUsers), "\n- ")
	}
	if len(delegated) > 0 { // 第 1 条加最后 5 条：自定，无出处（A22g 盘点-A A006）
		section += "\n\n## 原生委派来源\n\n" + strings.Join(firstLast(delegated, 5), "\n\n")
	}
	section += "\n\n## 最近操作（按原生记录行号回查）\n\n" + transcript
	for _, group := range [][]string{commands, files} {
		if len(group) > 0 {
			section += "\n\n- " + strings.Join(group, "\n- ")
		}
	}
	// 用户的话也留第 1 条：Codex 的中途复查没有启动钩子送来源索引，本会话最初的请求只能靠摘要带到
	return "# 中途复查摘要\n\n距用户上一条消息：" + strconv.Itoa(mins) + " 分钟\n\n## 用户最近的原话\n\n- " + strings.Join(firstLast(users, digestUsers), "\n- ") + section +
		"\n\n## 助手最近说的话\n\n- " + strings.Join(says[max(0, len(says)-digestSays):], "\n- ") + "\n"
}
