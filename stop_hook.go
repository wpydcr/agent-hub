package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 结束拦截（A21b2c1）：按轮去重。Codex 的复核决定和后续操作按本次检查者去重。
// 甲：本轮最后一次运行 agent-hub review 之后（本轮没跑过就从本轮起点算）还改了文件或跑了命令。
// 乙：结尾向用户提了问题。Claude 看收尾工具（wrap_up）的 ask，没有收尾工具时看正文最后一段有没有问号；Codex 看 last_assistant_message 最后一段。
// 本轮从最后一条开启一轮的消息算起（真实用户消息或委派方的话），与 review 材料的起点同一判据。
// 拦过几次记在 hubHome/sessions/<会话>.stop.json，只归程序管。
// 起点是 9392b80^ 的旧 Stop。删了"目标核对"一行：它把答复挤成一行（用户 12-05）。删了"本轮已复核过就放行"：它正好放过跑了复核仍问的情形。
// 续跑跳过复核前的动手和提问。Codex 仍核对复核决定、后续工作和交接。子代理和 Claude 后台等待放行。

// 后台任务启动或续跑超过它还没交回，不再算在等，认错只多出看得见的拦截。
// 自定，无出处；参考：旧 Stop 实测最长的正常任务 51 分钟（cdb3989e a0f44，A21b5d）。
const stopWaitMax = time.Hour

// Claude 动手的工具：改文件、跑命令。只读工具（Read、Grep、Glob）和派子代理不算。
var claudeActs = map[string]bool{"Bash": true, "PowerShell": true, "Edit": true, "Write": true, "NotebookEdit": true}

const (
	stopAskText = "这一轮你在结尾向用户提了问题。先不等用户回答。"
	stopActText = "这一轮你改了文件或跑了命令，之后没有跑交付前复核。"
	// 只剩"继续做"的理由（复核判继续、清单有未做）时不叫立刻复核：96c3 被拦 3 秒后没做事就重派了一次（A21b2c1e）
	stopLaterText = "现在不要重派复核，按缺项接着做：写节点、报阶段结论都不算做成。那件事做成了，再在 %s 运行 `%s` 复核；确实做不下去，写明卡点和缺什么再结束。"
	listTodo      = "停下复核的清单标了未做：" // 只有未做时用它开头；漏列、引错行、待用户判交付或阻塞是复核本身无效，要立刻重做
	stopDoText    = "现在在 %s 运行 `%s`，按输出派停下复核（材料里有本轮记录和你的问句）。按复核结论做：自己能定的就接着做，复核判该问才问，并附上依据。最后照常给用户完整答复，不以一行核对代替。"
)

type stopTurn struct {
	round   int // 本轮起点在会话记录里的行号；0 表示没找到起点
	ask     bool
	acted   bool
	waiting bool
	hub     []string // Claude：本轮派出、还没交回的 agent-hub 子代理（A21a12）
	check   stopCheck
	work    string
	list    string // 停下复核清单没交代清的地方；空表示清单合格或本轮不查（A21b12）
	handoff bool   // Codex：本轮成功跑过 agent-hub handoff，委托已整个交给新会话
}

// 本会话的 review：命令参数里有 review --tool 和本会话 ID。在别的会话记录上跑的 review（测试、回放）不算（a14b3501 第 6174 行）。
// ponytail: 按命令参数认，命令里只是提到它（如 grep）也算跑过；真遇到再改认 review 的输出
func isReview(cmd, sid string) bool {
	return sid != "" && strings.Contains(cmd, "review --tool") && strings.Contains(cmd, sid)
}

// 本会话的 wait：命令带 wait --transcript 和本会话 ID（原生记录文件名就是会话 ID）。
func isWait(cmd, sid string) bool {
	return sid != "" && strings.Contains(cmd, " wait --transcript ") && strings.Contains(cmd, sid)
}

// 返回拦截理由；空表示放行。没记下次数就不拦，免得每次停都拦。
func stopReason(tool, sid, transcript string, t stopTurn) string {
	// 重开交接后旧会话不再按结果接着做：复核判"继续"也放行，否则两个会话盯同一件事（那台电脑一次重开，12-14 监控报）
	if t.round == 0 || t.handoff || (t.waiting && len(t.hub) == 0) || !sessRE.MatchString(sid) {
		return ""
	}
	var restart string
	if tool == "codex" {
		restart = pendingRestart(sid)
	}
	reason := t.check.reason()
	if !t.ask && !t.acted && reason == "" && t.work == "" && restart == "" && len(t.hub) == 0 && t.list == "" {
		return ""
	}
	f := filepath.Join(hubHome(), "sessions", sid+".stop.json")
	type stopState struct {
		Round                      int
		Review                     string
		Ask, Act, Work, Restart    bool
		Pending, Invalid, Continue bool
		Hub, List                  bool
	}
	var s stopState
	if b, err := os.ReadFile(f); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.Round != t.round {
		s = stopState{Round: t.round}
	}
	// 派发名由每次 review 独立生成。新检查不能沿用上次的提醒记录。
	if s.Review != t.check.path {
		s = stopState{Round: t.round, Review: t.check.path, Ask: s.Ask, Restart: s.Restart, List: s.List}
	}
	// 宿主只给后台子代理：不等就结束本轮，答复后复核还挂在后台，交回又把会话叫起来（用户 12-13"钩子一直挂在后台不停"，A21a12）。
	if len(t.hub) > 0 {
		if s.Hub {
			return ""
		}
		s.Hub = true
		exe, err := os.Executable()
		b, _ := json.Marshal(s)
		if err != nil || os.MkdirAll(filepath.Dir(f), 0o777) != nil || writeFile(f, b) != nil {
			return ""
		}
		return "[agent-hub 等交回] 本轮派出的 agent-hub 子代理还没交回：" + strings.Join(t.hub, "、") + "。不要结束本轮。现在在 " + shellName + " 运行 `" + waitCommand(exe, transcript, t.hub...) + "`（工具超时设 600000，默认 120 秒会把它转到后台），交回内容随命令结果送到；按结论做完，再给用户完整答复。"
	}
	text, now := "", false // now：有要立刻复核的理由
	// 等待回信不能用掉随后“继续”的提醒。
	if reason != "" {
		seen := &s.Invalid
		if !t.check.completed || t.check.verdict == "" {
			seen = &s.Pending
		} else if t.check.verdict == "继续" {
			seen = &s.Continue
		}
		if !*seen {
			*seen, text, now = true, reason, seen != &s.Continue
		}
	}
	if t.work != "" && !s.Work {
		s.Work, text, now = true, text+t.work, true
	}
	if restart != "" && !s.Restart {
		s.Restart, text, now = true, text+restart, true
	}
	// 清单每轮只拦一次：旧角色的复核不交清单，不限次会一直拦（A21b12）
	if t.list != "" && !s.List {
		s.List, text, now = true, text+t.list, now || !strings.HasPrefix(t.list, listTodo)
	}
	if t.ask && !s.Ask {
		s.Ask, text, now = true, text+stopAskText, true
	}
	if t.acted && !s.Act {
		s.Act, text, now = true, text+stopActText, true
	}
	if text == "" {
		return ""
	}
	command, err := reviewCommand(tool, sid, transcript)
	if err != nil {
		return ""
	}
	b, _ := json.Marshal(s)
	if os.MkdirAll(filepath.Dir(f), 0o777) != nil || writeFile(f, b) != nil {
		return ""
	}
	if !now {
		return "[agent-hub 停下复核] " + text + fmt.Sprintf(stopLaterText, shellName, command)
	}
	return "[agent-hub 停下复核] " + text + fmt.Sprintf(stopDoText, shellName, command)
}

// 读 Claude 会话记录。结尾：最后一个干活的工具调用之后的文字和收尾调用（A21b2a）。不认 AskUserQuestion 为提问：它在回合中途就被答完。
// last 是钩子输入的 last_assistant_message：非空时它就是结尾文字，免得会话记录还没写完最后一条。
// 后台等待沿用旧 waiting()（A21b5、A21b5c、A21b5d）：后台启动的 Agent、Bash 减去 task-notification 和 TaskStop；
// 时间取会话记录里的 timestamp，不用 time.Now()，回放才对得上。
func claudeStopTurn(transcript, sid, last string) stopTurn {
	var t stopTurn
	fh, err := os.Open(transcript)
	if err != nil {
		return t
	}
	defer fh.Close()
	meta := metaSet(transcript)
	r := bufio.NewReaderSize(fh, 1<<20)
	var say, ask string
	wrapped := false
	launched := map[string]int{}            // 后台任务 → 启动所在行，比本轮起点认"本轮派的"
	reviewed, stopAgent, stopAt := 0, "", 0 // 本会话最后一次 review 的行；其后最后派出的停下复核和它的行（A21b12）
	tasks := map[string]time.Time{}         // 后台任务 → 启动或最近续跑的时间
	var at time.Time
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		var e record
		if json.Unmarshal(line, &e) == nil && !e.IsSidechain {
			if ts, err := time.Parse(time.RFC3339, e.Timestamp); err == nil {
				at = ts
			}
			msg := ""
			switch e.Type {
			case "user":
				msg = text(e.Message.Content)
				// 回合中途人打的消息（Queued）不开新一轮：清了 acted，中途消息前动手没复核、之后只回话就停，会漏拦（A21b5f）
				if open, _ := opener(e, e.said(), meta); open != "" && !e.Queued {
					t.round, t.acted, say, ask, wrapped = n, false, "", "", false
				}
				var bg struct {
					IsAsync          bool
					Prompt           string
					AgentID          string `json:"agentId"`
					BackgroundTaskID string `json:"backgroundTaskId"`
					ResumedAgentID   string `json:"resumedAgentId"`
				}
				if json.Unmarshal(e.ToolUseResult, &bg) == nil {
					ids := []string{bg.BackgroundTaskID, bg.ResumedAgentID}
					if bg.IsAsync {
						ids = append(ids, bg.AgentID)
						if strings.Contains(bg.Prompt, "停下复核") {
							stopAgent, stopAt = bg.AgentID, n
						}
					}
					for _, id := range ids {
						if id != "" {
							tasks[id], launched[id] = at, n
						}
					}
				}
			case "queue-operation":
				if e.Operation == "enqueue" {
					msg = text(e.Content)
				}
			case "assistant":
				var parts []struct {
					Type, Text, Name string
					Input            struct {
						Ask, Command string
						TaskID       string `json:"task_id"`
					}
				}
				json.Unmarshal(e.Message.Content, &parts)
				for _, p := range parts {
					switch {
					case p.Type == "text" && strings.TrimSpace(p.Text) != "":
						say = p.Text // 收尾工具在收尾文字之前调用，不清 ask
					case p.Type != "tool_use":
					case strings.HasSuffix(p.Name, "wrap_up"):
						ask, wrapped = p.Input.Ask, true
					default: // 之后还在干活，前面的文字不是结尾
						say, ask, wrapped = "", "", false
						if p.Name == "TaskStop" {
							delete(tasks, p.Input.TaskID)
						}
						// 等本会话复核交回的 wait 不算动手，否则每轮"review、派复核、wait"后都多拦一次（A21a12）
						if claudeActs[p.Name] && !isWait(p.Input.Command, sid) {
							t.acted = !isReview(p.Input.Command, sid)
							if !t.acted {
								reviewed = n
							}
						}
					}
				}
			}
			// 子代理自己还有后台工作时先发一条 "is waiting on its own background work" 的通知，不算交回
			if rest, ok := strings.CutPrefix(msg, "<task-notification>\n<task-id>"); ok && !strings.Contains(rest, " is waiting on its own background work</summary>") {
				id, _, _ := strings.Cut(rest, "</task-id>")
				delete(tasks, id)
			}
		}
		if err != nil {
			break
		}
	}
	for id, started := range tasks {
		switch {
		case at.Sub(started) >= stopWaitMax:
		case launched[id] > t.round && hubAgent(transcript, id):
			t.hub = append(t.hub, id)
		default:
			t.waiting = true
		}
	}
	if reviewed > t.round {
		t.list = claudeList(transcript, stopAgent, stopAt > reviewed)
	}
	if last != "" {
		say = last
	}
	if wrapped {
		t.ask = strings.TrimSpace(ask) != ""
	} else {
		t.ask = strings.ContainsAny(lastPara(say), "？?")
	}
	return t
}

// PowerShell 包装后 command 可能只有编码参数。review 写完两份材料才输出路径和派活说明。
// 核对同一次命令的退出码和相邻两行，不能把命令里提到 review、别的会话或失败当成成功。
type codexStopItem struct {
	Type        string
	Kind        string
	AgentPath   string `json:"agent_path"`
	AgentThread string `json:"agent_thread_id"`
	Command     json.RawMessage
	ExitCode    *int    `json:"exit_code"`
	Output      *string `json:"aggregated_output"`
}

func (item codexStopItem) reviewResult(sid string) (bool, string) {
	if item.Output == nil && item.ExitCode == nil { // 只有命令的旧记录
		return isReview(string(item.Command), sid), ""
	}
	if sid == "" || item.ExitCode == nil || *item.ExitCode != 0 || item.Output == nil {
		return false, ""
	}
	var file string
	for line := range strings.Lines(*item.Output) {
		line = strings.TrimSpace(line)
		if file != "" && strings.HasPrefix(line, codexStopDispatch+"agent_hub_checker_stop__") && strings.Contains(line, file) {
			if name, _, ok := strings.Cut(strings.TrimPrefix(line, codexStopDispatch), "，"); ok && sessRE.MatchString(name) {
				return true, "/root/" + name
			}
		}
		file = ""
		if p, ok := strings.CutPrefix(line, reviewFileLabel); ok && filepath.Base(p) == sid+".review.md" {
			file = p
		}
	}
	return false, ""
}

// 只信本次随机任务名、原生启动和完成事件及相同来源的最终回信。引用、普通消息和旧复核都不算。
type stopCheck struct {
	path, thread, verdict, reply string
	completed                    bool
	at                           time.Time // 检查者完成的时间（原生记录 timestamp）
}

func (c *stopCheck) receive(e codexRecord) {
	if c.path == "" || e.Payload.Author != c.path || c.thread == "" {
		return
	}
	if msg := e.finalReplyToRoot(); msg != "" {
		line, _, _ := strings.Cut(msg, "\n")
		c.verdict, c.reply = strings.TrimSpace(line), msg
	}
}

func (e codexRecord) finalReplyToRoot() string {
	p := e.Payload
	if p.Type != "agent_message" || p.Recipient != "/root" {
		return ""
	}
	for _, part := range p.Content {
		if part.Type != "input_text" {
			continue
		}
		body := strings.ReplaceAll(part.Text, "\r\n", "\n")
		if !strings.HasPrefix(body, "Message Type: FINAL_ANSWER\n") {
			continue
		}
		if _, msg, ok := strings.Cut(body, "\nPayload:\n"); ok {
			return strings.TrimSpace(msg)
		}
	}
	return ""
}

func (c stopCheck) reason() string {
	if c.path == "" {
		return ""
	}
	if !c.completed || c.verdict == "" {
		return "本次只生成了材料或检查者还没交回最终决定。先核对 " + c.path + " 的进度，仍在运行就等它。不要提前结束 Goal。缺少有效复核时再运行下列命令。"
	}
	switch c.verdict {
	case "交付", "阻塞", "提问":
		return ""
	case "继续":
		return "本次独立检查要求继续。按 " + c.path + " 交回的缺项继续执行，再复核。不要只重复派检查。"
	default:
		return "本次独立检查没有给出可核对的决定。按原始委托逐项核实后再交付。"
	}
}

// 读 Codex 原生记录。动手按 item_completed 的 CommandExecution、FileChange 认；本轮起点按 opensRound（人打的字、spawn_agent 委派、主会话转话）。
// 提问只看 last_assistant_message：request_user_input 已由 PreToolUse 拦。没有后台等待判断（Codex 侧未核实原生记录）。
// child：首条 session_meta 带 parent_thread_id，是子代理的会话。
func codexStopTurn(transcript, sid, last string) (t stopTurn, child bool) {
	var check stopCheck
	var work string
	fh, err := os.Open(transcript)
	if err != nil {
		return t, false
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		var e struct {
			Type, Timestamp string
			Payload         struct {
				Type     string
				ParentID string `json:"parent_thread_id"`
				Item     codexStopItem
			}
		}
		if json.Unmarshal(line, &e) == nil {
			switch {
			case e.Type == "session_meta" && e.Payload.ParentID != "":
				child = true
			case e.Type == "response_item":
				var c codexRecord
				if json.Unmarshal(line, &c) == nil {
					c.Line = n
					if c.opensRound() {
						t.round, t.acted, t.handoff = n, false, false
						check = stopCheck{}
						work = ""
					}
					check.receive(c)
				}
			case e.Type == "event_msg" && e.Payload.Type == "item_completed":
				switch e.Payload.Item.Type {
				case "CommandExecution":
					item := e.Payload.Item
					// 按 handoff 自己的输出行认，不按命令文字：那台电脑常用包装调用跑命令，命令里不一定有 handoff
					if item.ExitCode != nil && *item.ExitCode == 0 && item.Output != nil && handoffDone.MatchString(*item.Output) {
						t.handoff = true
					}
					reviewed, path := item.reviewResult(sid)
					t.acted = !reviewed
					// 命令和编辑会使放行失效，但不能撤销检查者要求的工作。
					// 只有新的有效复核才能替换上次决定及待核对的执行记录。
					if reviewed {
						check = stopCheck{path: path}
						work = ""
					}
				case "SubAgentActivity":
					item := e.Payload.Item
					if role, _ := codexRole(item.AgentPath); role == "" && item.AgentPath != "" {
						switch item.Kind {
						case "started", "completed", "interacted", "interrupted":
							work = "代理 " + item.AgentPath + " 有尚未复核的工作（" + item.Kind + "）。核对节点和实际交回。中断或前提错误且任务未完时换新执行者。"
						}
					}
					if check.path == "" || item.AgentPath != check.path || item.AgentThread == "" {
						break
					}
					switch item.Kind {
					case "started":
						check = stopCheck{path: check.path, thread: item.AgentThread}
					case "completed":
						check.completed = check.thread == item.AgentThread
						check.at, _ = time.Parse(time.RFC3339, e.Timestamp)
					}
				case "FileChange":
					t.acted = true
				}
			}
		}
		if err != nil {
			break
		}
	}
	t.ask = strings.ContainsAny(lastPara(last), "？?")
	t.check, t.work = check, work
	if check.path != "" && check.completed && check.reason() == "" {
		if _, _, must, all, err := reviewScan("codex", transcript); err == nil {
			t.list = listGap(check.reply, must, all)
		}
	}
	return t, child
}

// Claude：本轮 review 之后派出的停下复核。还没交回时由等交回那一拦管；没派过按缺清单拦。
func claudeList(transcript, id string, after bool) string {
	if !after {
		return "这一轮跑了 review，之后没有派停下复核。"
	}
	if m, ok := agentMeta(transcript, id); !ok || !m.Finished || !strings.HasPrefix(m.AgentType, "agent-hub:") {
		return ""
	}
	_, _, must, all, err := reviewScan("claude", transcript)
	if err != nil {
		return ""
	}
	return listGap(agentReply(transcript, id), must, all)
}

// 子代理最后交回的正文：SubagentHandback 的 message；没有就取最后一段文字。
func agentReply(transcript, id string) string {
	b, err := os.ReadFile(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".jsonl"))
	if err != nil {
		return ""
	}
	reply := ""
	for _, line := range strings.Split(string(b), "\n") {
		var e record
		if json.Unmarshal([]byte(line), &e) != nil || e.Type != "assistant" {
			continue
		}
		var parts []struct {
			Type, Text, Name string
			Input            struct{ Message string }
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
				reply = p.Text
			} else if p.Name == "SubagentHandback" && p.Input.Message != "" {
				reply = p.Input.Message
			}
		}
	}
	return reply
}

var (
	listRE = regexp.MustCompile(`第\s*(\d+)\s*行\s*[：:]\s*(已做|未做|用户说不做|已被取代|待用户)([^\n]*)`)
	lineRE = regexp.MustCompile(`第\s*(\d+)\s*行`)
	// handoff 成功时打印的那一行（codex_hooks.go handoff）。grep 到代码或文档里的这句话，行首不是"已在"，不算
	handoffDone = regexp.MustCompile(`(?m)^已在 .+README\.md 记下交接。\r?$`)
)

// 本会话历次停下复核最后标的还是"未做"或"待用户"的输入行（A21b12a）；标已做、用户说不做、已被取代后不再带。
// Codex 认作者是本程序起的 agent_hub_checker_stop__ 任务、发给 /root 的最终回信；
// Claude 认主会话派出的、派活说明带"停下复核"的后台 agent-hub 子代理交回的正文。
func stopOpen(tool, transcript string) map[int]bool {
	open := map[int]bool{}
	fh, err := os.Open(transcript)
	if err != nil {
		return open
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		reply := ""
		if tool == "codex" {
			var c codexRecord
			if json.Unmarshal(line, &c) == nil && strings.HasPrefix(c.Payload.Author, "/root/agent_hub_checker_stop__") {
				reply = c.finalReplyToRoot()
			}
		} else {
			var e record
			var bg struct {
				IsAsync bool
				Prompt  string
				AgentID string `json:"agentId"`
			}
			if json.Unmarshal(line, &e) == nil && !e.IsSidechain && e.Type == "user" && json.Unmarshal(e.ToolUseResult, &bg) == nil && bg.IsAsync && strings.Contains(bg.Prompt, "停下复核") {
				if m, ok := agentMeta(transcript, bg.AgentID); ok && m.Finished && strings.HasPrefix(m.AgentType, "agent-hub:") {
					reply = agentReply(transcript, bg.AgentID)
				}
			}
		}
		for _, m := range listRE.FindAllStringSubmatch(reply, -1) {
			n, _ := strconv.Atoi(m[1])
			open[n] = m[2] == "未做" || m[2] == "待用户"
		}
		if err != nil {
			return open
		}
	}
}

// 机械核停下复核的清单（A21b12）：判词怎么写都不管，只看每条要交代的输入标了什么。
// 有"未做"、漏列、"用户说不做""已被取代"引的不是真实输入行、有"待用户"却判"交付"或"阻塞"，都返回拦截理由。
func listGap(reply string, must []int, all map[int]bool) string {
	verdict, _, _ := strings.Cut(strings.TrimSpace(reply), "\n")
	verdict = strings.Trim(verdict, " *#")
	got, want := map[int]bool{}, map[int]bool{}
	for _, n := range must {
		want[n] = true
	}
	var gaps []string
	todo := 0
	for _, m := range listRE.FindAllStringSubmatch(reply, -1) {
		n, _ := strconv.Atoi(m[1])
		got[n] = true
		switch m[2] {
		case "未做": // 只认清单列的行；没列的更早输入本轮材料里没有它的交付证据
			if want[n] {
				gaps, todo = append(gaps, "第 "+m[1]+" 行未做"), todo+1
			}
		case "待用户": // 清单格式写明待用户只配"提问"：判阻塞也放行，就不问用户直接收工（A21b12a）
			if verdict == "交付" || verdict == "阻塞" {
				gaps = append(gaps, "第 "+m[1]+" 行待用户，判词却是"+verdict+"，应写提问并向用户问清")
			}
		case "用户说不做", "已被取代":
			ref, n := lineRE.FindStringSubmatch(m[3]), 0
			if ref != nil {
				n, _ = strconv.Atoi(ref[1])
			}
			if !all[n] {
				gaps = append(gaps, "第 "+m[1]+" 行标"+m[2]+"，引的不是真实输入行")
			}
		}
	}
	var missing []string
	for _, n := range must {
		if !got[n] {
			missing = append(missing, strconv.Itoa(n))
		}
	}
	if len(missing) > 0 {
		gaps = append(gaps, "清单漏了第 "+strings.Join(missing, "、")+" 行")
	}
	if len(gaps) == 0 {
		return ""
	}
	if todo == len(gaps) {
		return listTodo + strings.Join(gaps, "；") + "。"
	}
	return "停下复核的清单显示用户要的还没做完：" + strings.Join(gaps, "；") + "。按清单把未做的做完，漏列的补上，再复核。"
}

// 两平台的 Stop 钩子。不拦时输出空对象（沿用 9392b80^ 的 Codex Stop；Claude 也接受）。
// 输入解析失败：Codex 报错；Claude 照旧放行，钩子报错会打断用户会话。
// 不看项目关联：没接入 agent-hub 项目的会话也拦（A21b2c1a；独立会话也受系统规程约束，goal.md 第 12 行）。
func stopHook(tool string, raw []byte, _ string, out io.Writer) error {
	var input struct {
		Active     bool   `json:"stop_hook_active"`
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Transcript string `json:"transcript_path"`
		Last       string `json:"last_assistant_message"`
	}
	if err := json.Unmarshal(raw, &input); err != nil && tool == "codex" {
		return fmt.Errorf("Codex 钩子输入：%w", err)
	}
	reason := ""
	if input.AgentID == "" && (!input.Active || tool == "codex") {
		if tool == "claude" {
			reason = stopReason(tool, input.SessionID, input.Transcript, claudeStopTurn(input.Transcript, input.SessionID, input.Last))
		} else if t, child := codexStopTurn(input.Transcript, input.SessionID, input.Last); !child {
			if input.Active {
				t.ask = false
				if t.check.path == "" {
					t.acted = false
				}
			}
			reason = stopReason(tool, input.SessionID, input.Transcript, t)
		}
	}
	if reason == "" {
		return json.NewEncoder(out).Encode(map[string]any{})
	}
	return json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": reason})
}

var (
	// markdown 链接整条去掉：Codex 子会话答复末段的 [打开主会话](thread://…?hostId=local) 不是提问（A21b2c1d）。
	codeOrURL = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`|\\[[^\\]\n]*\\]\\([^)\\s]*\\)|https?://\\S+")
	blankLine = regexp.MustCompile(`\n\s*\n`)
)

// 最后一段：去掉代码、网址和 markdown 链接后，最后一个空行之后的非空文字。前面段落里引用的问句不算提问。
// 不按短语猜（A21b2a 删短语表）：不以问号结尾的问句判不出，是已知上限。
func lastPara(s string) string {
	ps := blankLine.Split(codeOrURL.ReplaceAllString(s, ""), -1)
	for i := len(ps) - 1; i >= 0; i-- {
		// 没有字母、数字的段不算：几个链接用 · 连成的一行去掉链接后只剩分隔符，要退回上一段（A21b2c1d，那台电脑 96c3 4 次中 2 次）。
		if p := strings.TrimSpace(ps[i]); strings.IndexFunc(p, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			return p
		}
	}
	return ""
}

// 子代理的 meta.json 在原生记录旁的 <会话>/subagents 下，agentType 是派发时的类型。
func agentMeta(transcript, id string) (m struct {
	AgentType string
	Finished  bool
}, ok bool) {
	b, err := os.ReadFile(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".meta.json"))
	return m, err == nil && json.Unmarshal(b, &m) == nil
}

func hubAgent(transcript, id string) bool {
	m, ok := agentMeta(transcript, id)
	return ok && strings.HasPrefix(m.AgentType, "agent-hub:")
}

func waitCommand(exe, transcript string, ids ...string) string {
	return shellCall(exe) + " wait --transcript " + shellQuote(transcript) + " " + strings.Join(ids, " ")
}

// 宿主不给前台子代理：在本轮内等它们交回，交回和完成通知随命令结果送到，答复后不再被叫起（A21a12 实测）。
// 被 TaskStop 停掉的子代理不写 finished，所以按 id 等，不扫目录。
func waitAgents(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	transcript := fs.String("transcript", "", "Claude 原生会话记录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ids := fs.Args()
	if *transcript == "" || len(ids) == 0 {
		return fmt.Errorf("用法：agent-hub wait --transcript <原生jsonl> <agentId>...")
	}
	deadline := time.Now().Add(waitMax)
	for {
		var left []string
		for _, id := range ids {
			if m, _ := agentMeta(*transcript, id); !m.Finished {
				left = append(left, id)
			}
		}
		if len(left) == 0 {
			fmt.Fprintln(out, "已交回："+strings.Join(ids, "、"))
			return nil
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(out, "等了 "+waitMax.String()+" 还没交回："+strings.Join(left, "、")+"。再运行同一条命令接着等，或看它在做什么。")
			return nil
		}
		time.Sleep(waitPoll)
	}
}

// 自定，无出处：Bash 工具单次上限 10 分钟，留 1 分钟余量。
var waitMax, waitPoll = 9 * time.Minute, 2 * time.Second

// Claude 派发文字里的等待说明。
func claudeWaitText(transcript string) string {
	exe, _ := os.Executable()
	return "派出后拿到 agentId，同一轮运行 `" + waitCommand(exe, transcript, "<agentId>") + "`（工具超时设 600000：默认 120 秒会把它转到后台，本轮照样结束）等它交回再往下做：宿主只给后台子代理，不等就结束本轮，答复后它还挂在后台，交回又把会话叫起来。"
}
