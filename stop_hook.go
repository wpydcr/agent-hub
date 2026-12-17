package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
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
	"unicode/utf16"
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
	// 接在 stopLaterText 前面：复核派出以后动过手，可能已经做完，也可能只做了一件（A21b2c1f）
	stopActedText = "复核派出以后你动过手。未做的都已做完，就现在运行下面的 review 命令复核；还有没做的，"
	// 只剩"继续做"的理由（复核判继续、清单有未做）时不叫立刻复核：96c3 被拦 3 秒后没做事就重派了一次（A21b2c1e）
	stopLaterText   = "现在不要重派复核。" + continueOrder + "写节点、报阶段结论都不算做成。未做项处理完后，再在 %s 运行 `%s` 复核；确实做不下去，写明卡点和缺什么再结束。"
	stopWatchedText = "先做完本会话能做的。只剩等子会话时，Goal 照原生规则标 blocked，结束本轮：兜底提醒会叫醒你，等的时候不用再复核。"
	listTodo        = "停下复核的清单标了未做：" // 只有未做时用它开头；漏列、引错行、待用户判交付或阻塞是复核本身无效，要立刻重做
	stopDoText      = "现在在 %s 运行 `%s`，按输出派停下复核（材料里有本轮记录和你的问句）。按复核结论做：自己能定的就接着做，复核判该问才问，并附上依据。最后照常给用户完整答复，不以一行核对代替。"
)

type stopTurn struct {
	round   int // 本轮起点在会话记录里的行号；0 表示没找到起点
	ask     bool
	acted   bool
	recheck bool // 复核派出后有不能豁免的命令
	edited  bool // 上次复核派出后出现过文件改动，随后查询不能覆盖
	actedAt int  // 最后一次动手的行号
	waiting bool
	hub     []string // Claude：本轮派出、还没交回的 agent-hub 子代理（A21a12）
	check   stopCheck
	work    string
	list    string // 停下复核清单没交代清的地方；空表示清单合格或本轮不查（A21b12）
	handoff bool   // 本会话已交出任务、接任者已开工，且交接后无新工作
}

// 本会话的 review：命令参数里有 review --tool 和本会话 ID。在别的会话记录上跑的 review（测试、回放）不算（a14b3501 第 6174 行）。
// ponytail: 按命令参数认，命令里只是提到它（如 grep）也算跑过；真遇到再改认 review 的输出
func isReview(cmd, sid string) bool {
	return sid != "" && strings.Contains(cmd, "review --tool") && strings.Contains(cmd, sid)
}

// 只豁免单独的 wait。命令前后还有操作时，仍须复核。兼容 shellCall 生成的路径和直接调用。
var waitOnly = regexp.MustCompile(`^(?:&[ \t]+)?('[^'\r\n]+'|[\w.:/\\-]+)[ \t]+wait[ \t]+--transcript[ \t]+('[^'\r\n]+'|[\w.:/\\-]+)(?:[ \t]+[\w-]+)+$`)

func isWait(cmd, sid string) bool {
	m := waitOnly.FindStringSubmatch(strings.TrimSpace(cmd))
	if sid == "" || m == nil {
		return false
	}
	base := func(s string) string {
		return filepath.Base(strings.ReplaceAll(strings.Trim(s, "'"), `\`, "/"))
	}
	exe := base(m[1])
	return (exe == "agent-hub" || exe == "agent-hub.exe") && base(m[2]) == sid+".jsonl"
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
	var reason string
	if tool == "codex" {
		reason = t.check.reason()
	}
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
		Later                      int // 只叫继续做时，已动手到的行号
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
		s = stopState{Round: t.round, Review: t.check.path, Ask: s.Ask, Restart: s.Restart}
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
	// 等待回信不能用掉随后对决定和新工作的提醒。完成事件可能早于最终回信。
	pending := tool == "codex" && t.check.path != "" && (!t.check.completed || t.check.verdict == "")
	if reason != "" {
		seen := &s.Invalid
		if pending {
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
	// 每份清单只提醒一次。新检查者的结论单独核验。
	if t.list != "" && !s.List {
		s.List, text, now = true, text+t.list, now || !strings.HasPrefix(t.list, listTodo)
	}
	if t.ask && !s.Ask {
		s.Ask, text, now = true, text+stopAskText, true
	}
	// 子会话在跑、兜底提醒也开着：判"继续"只拦一次，不因查过进度又叫它复核。真实主会话被反复拦，
	// 只好在同一轮里等，提醒就进不来（A20e6）。子会话都停了，照旧要复核，交付前的检查没有省。
	watched := s.Continue && !t.edited && childrenRunning(sid, stopWaitMax) && hasTimer(sid)
	if t.acted && !pending && !s.Act && t.actedAt > s.Later && !watched {
		// 照"继续"的判词做事必然动手。并进来就一律叫它立刻重派，越照做越空转。
		// 没做完就接着做，做完了才复核；之后又动了手，再停时照旧要求复核（A21b2c1f）。
		if text != "" && !now && !t.ask {
			s.Later, text = t.actedAt, text+stopActedText
		} else {
			s.Act, text, now = true, text+stopActText, true
		}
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
	if pending && !t.check.completed && t.work == "" && restart == "" {
		return "[agent-hub 停下复核] 已生成本次材料。按原派发指令启动 " + t.check.path + "。已经启动就等它交回。不要重复生成材料。"
	}
	if watched && !now {
		return "[agent-hub 停下复核] " + text + stopWatchedText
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
	tasks := claudeTasks{}
	reviewed, stopAgent, stopAt := 0, "", 0
	var at time.Time
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		var e record
		if json.Unmarshal(line, &e) == nil && !e.IsSidechain {
			if ts, err := time.Parse(time.RFC3339, e.Timestamp); err == nil {
				at = ts
			}
			switch e.Type {
			case "user":
				// 回合中途人打的消息（Queued）不开新一轮：清了 acted，中途消息前动手没复核、之后只回话就停，会漏拦（A21b5f）
				if open, _ := opener(e, e.said(), meta); open != "" && !e.Queued {
					t.round, t.acted, say, ask, wrapped = n, false, "", "", false
				}
			case "assistant":
				var parts []struct {
					Type, Text, Name string
					Input            struct{ Ask, Command string }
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
						// 等本会话复核交回的 wait 不算动手，否则每轮"review、派复核、wait"后都多拦一次（A21a12）
						if claudeActs[p.Name] && !isWait(p.Input.Command, sid) {
							t.acted, t.actedAt = !isReview(p.Input.Command, sid), n
							if !t.acted {
								reviewed = n
							}
						}
					}
				}
			}
			if id, review := tasks.update(e, n, at); review {
				stopAgent, stopAt = id, n
			}
		}
		if err != nil {
			break
		}
	}
	var status, reply string
	for id, run := range tasks {
		if run.line == 0 {
			continue // 只有通知，没见过派发
		}
		state := run.status
		if state == "waiting" || id == stopAgent {
			var body string
			state, body = run.result(transcript, id, time.Time{})
			if id == stopAgent {
				status, reply = state, body
			}
		}
		switch {
		case state != "":
		case at.Sub(run.at) >= stopWaitMax:
			if id == stopAgent {
				status = "timeout"
			}
		case run.line > t.round && (id == stopAgent || hubAgent(transcript, id)):
			t.hub = append(t.hub, id)
		default:
			t.waiting = true
		}
	}
	if reviewed > t.round {
		if stopAt > reviewed && stopAgent != "" {
			// 同轮续跑也要重新等，不能沿用上次提醒。
			t.check.path = stopAgent + ":" + strconv.Itoa(tasks[stopAgent].line)
			t.list = claudeList(transcript, sid, stopAgent, status, reply)
		} else {
			t.list = "这一轮跑了 review，之后没有派停下复核。"
		}
		if t.list != "" {
			t.waiting = false // 别的后台任务不能掩盖已中断或未通过的复核。
		}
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
	Server, Tool, Status       string
	Arguments, Result, Command json.RawMessage
	Type                       string
	Kind                       string
	AgentPath                  string  `json:"agent_path"`
	AgentThread                string  `json:"agent_thread_id"`
	ExitCode                   *int    `json:"exit_code"`
	Output                     *string `json:"aggregated_output"`
}

// Node 的工具事件没有 CommandExecution。只读原生成功结果中的 [退出码, stdout]，
// 还要核对同一次调用的会话、材料和随机派发名。不能把查看旧记录当作新复核。
var nodeReviewSession = regexp.MustCompile(`\breview --tool codex\b[^\r\n;]*? --session [\\'"]*([\w-]+)`)
var nodeReviewOutput = regexp.MustCompile(`\[\s*0,\s*'即时材料：([^'\r\n]+\.review\.md)\\n'\s*\+\s*'([^'\r\n]+)\\n'`)

func (item codexStopItem) nodeReview(sid string) (bool, string) {
	if item.Server != "node_repl" || item.Tool != "js" || item.Status != "completed" || sid == "" {
		return false, ""
	}
	var args struct{ Code string }
	var result struct {
		IsError *bool
		Content []struct{ Type, Text string }
	}
	if json.Unmarshal(item.Arguments, &args) != nil {
		return false, ""
	}
	match := nodeReviewSession.FindStringSubmatch(args.Code)
	if match == nil || match[1] != sid ||
		json.Unmarshal(item.Result, &result) != nil || result.IsError == nil || *result.IsError {
		return false, ""
	}
	for _, part := range result.Content {
		if part.Type != "text" {
			continue
		}
		m := nodeReviewOutput.FindStringSubmatch(part.Text)
		if m == nil {
			continue
		}
		output := reviewFileLabel + m[1] + "\n" + m[2]
		zero := 0
		ok, path := (codexStopItem{ExitCode: &zero, Output: &output}).reviewResult(sid)
		if ok && !strings.Contains(args.Code, strings.TrimPrefix(path, "/root/")) {
			return true, path
		}
	}
	return false, ""
}

// 一次派发只认一次。后续重放工具输出不得撤销新的操作或未做项。
type reviewPaths map[string]bool

func (seen reviewPaths) accept(item codexStopItem, sid string) (bool, string) {
	var ok bool
	var path string
	if item.Type == "McpToolCall" {
		ok, path = item.nodeReview(sid)
	} else {
		ok, path = item.reviewResult(sid)
	}
	if !ok || seen[path] {
		return false, ""
	}
	if path != "" {
		seen[path] = true
	}
	return true, path
}

func (item codexStopItem) reviewResult(sid string) (bool, string) {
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

// 退出成功不等于只读。命令写文件不一定有 FileChange。
// 只豁免能识别的查询和临时目录清理。看不清内容时保留复核。
var tidyRead = regexp.MustCompile(`(?i)^(?:pwd|ls|cat|head|tail|wc|git status|Get-(?:Item|ChildItem|Location|Content|FileHash)|Test-Path)(?:[ \t]+[-\pL\pN_./:\\*'", ]+)?$`)
var tempScript = regexp.MustCompile(`(?i)^[.&] +'(?:[^']*[\\/])?Use-CodexTemp\.ps1' +-SessionId +'[\w-]+' +-EncodedScript +'?([A-Za-z0-9+/=]+)'?(?:; *exit +\$global:CodexStorageExitCode)?$`)

func (item codexStopItem) tidy() bool {
	if item.ExitCode == nil || *item.ExitCode != 0 || item.Status != "completed" {
		return false
	}
	var argv []string
	if json.Unmarshal(item.Command, &argv) != nil || len(argv) == 0 {
		return false
	}
	cmd := strings.Join(argv, " ")
	if len(argv) == 3 {
		switch strings.ToLower(filepath.Base(strings.ReplaceAll(argv[0], "\\", "/"))) {
		case "sh", "bash", "zsh":
			if argv[1] == "-c" || argv[1] == "-lc" {
				cmd = argv[2]
			}
		case "pwsh", "pwsh.exe", "powershell", "powershell.exe":
			if !strings.EqualFold(argv[1], "-Command") {
				return false
			}
			cmd = strings.TrimSpace(argv[2])
			// 只解码完整的宿主包装。不能跳过附加的命令。
			if m := tempScript.FindStringSubmatch(cmd); m != nil {
				data, err := base64.StdEncoding.DecodeString(m[1])
				if err != nil || len(data)%2 != 0 {
					return false
				}
				units := make([]uint16, len(data)/2)
				if _, err = binary.Decode(data, binary.LittleEndian, units); err != nil {
					return false
				}
				cmd = strings.TrimSpace(string(utf16.Decode(units)))
			}
			if tidyCleanup(cmd) {
				return true
			}
		}
	}
	return tidyRead.MatchString(strings.TrimSpace(cmd))
}

// 清理脚本常带进程、路径查询。只认清理和查询用到的词，混有其他操作时重核。
var cleanupLiteral = regexp.MustCompile(`(?i)\. +'(?:[^']*[\\/])?Temp-Lifecycle\.ps1'|'[^']*'|"(?:[^"()]|\$\(Test-Path +-LiteralPath +\$\w+\))*"|\$[\w.:]+|\s-\w+`)

// 查询参数（进程名、输出列名）不是命令。匹配不得越过分隔符。
var cleanupQuery = regexp.MustCompile(`(?i)\b(?:Get-Process[ \t]+-Name[ \t]+[\w.-]+|Select-Object[ \t]+\w+(?:[ \t]*,[ \t]*\w+)*)`)
var cleanupWord = regexp.MustCompile(`[\pL\pN_-]+`)

func tidyCleanup(cmd string) bool {
	if !strings.Contains(cmd, "Remove-CodexTemporaryJob") && !strings.Contains(cmd, "Clear-CodexTemporaryJobs") {
		return false
	}
	plain := cleanupQuery.ReplaceAllString(cmd, " ")
	plain = cleanupLiteral.ReplaceAllString(plain, " ")
	if strings.Contains(cmd, "::") || strings.ContainsAny(plain, "\">&`") {
		return false
	}
	found := false
	for _, word := range cleanupWord.FindAllString(plain, -1) {
		switch word {
		case "Remove-CodexTemporaryJob", "Clear-CodexTemporaryJobs":
			found = true
		case "if", "else", "-not", "foreach", "in", "Get-ChildItem", "Get-Content", "Get-Process", "Test-Path",
			"Split-Path", "Join-Path", "Write-Output", "Where-Object", "Measure-Object", "Select-Object", "ForEach-Object",
			"ConvertFrom-Json", "SilentlyContinue", "FullName":
		default:
			return false
		}
	}
	return found
}

// 只信本次随机任务名、原生启动和完成事件及相同来源的最终回信。引用、普通消息和旧复核都不算。
type stopCheck struct {
	path, thread, verdict, reply string
	completed                    bool
	at                           time.Time // 检查者完成的时间（原生记录 timestamp）
}

func (c *stopCheck) activity(item codexStopItem, timestamp string) {
	if c.path == "" || item.AgentPath != c.path || item.AgentThread == "" {
		return
	}
	switch item.Kind {
	case "started":
		*c = stopCheck{path: c.path, thread: item.AgentThread}
	case "completed":
		c.completed = c.thread == item.AgentThread
		c.at, _ = time.Parse(time.RFC3339, timestamp)
	}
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
		return "本次独立检查要求继续。按 " + c.path + " 交回的未完项核对进展。"
	default:
		return "本次独立检查没有给出可核对的决定。按原始委托逐项核实后再交付。"
	}
}

// 读 Codex 原生记录。动手按 item_completed 的 CommandExecution、FileChange 认；本轮起点按 opensRound（人打的字、spawn_agent 委派、主会话转话）。
// 提问只看 last_assistant_message：request_user_input 已由 PreToolUse 拦。没有后台等待判断（Codex 侧未核实原生记录）。
// child：首条 session_meta 带 parent_thread_id，是子代理的会话。
func codexTurnState(transcript, sid string) (t stopTurn, child bool) {
	var check stopCheck
	var nextTurn, followUp bool
	seen := reviewPaths{}
	var work string
	children := reportingThreads(sid)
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
					if c.followUp(children) {
						followUp = true
					} else if c.opensRound() {
						t.round, t.acted, t.handoff = n, false, false
						check = stopCheck{}
						work, t.edited = "", false
						nextTurn, followUp, t.recheck = false, false, false
					}
					first := check.verdict == ""
					check.receive(c)
					// 首次回信可以在新一轮到达，但不能抹掉派出后收到的汇报和已做的事。
					if first && check.verdict != "" {
						nextTurn = false
					}
					// 等判词时跑的命令（记笔记、清临时文件）不算照判词做的事：判"继续"本来就没做完，
					// 算进去就会被叫去重派、review 也不沿用刚到的判词（A21b2c1f）。判交付的看完清单再定，见 codexStopTurn。
					if first && check.verdict == "继续" && !t.edited {
						t.acted = false
					}
				}
			case e.Type == "event_msg" && e.Payload.Type == "task_started":
				nextTurn = true
			case e.Type == "event_msg" && e.Payload.Type == "item_completed":
				switch e.Payload.Item.Type {
				case "CommandExecution", "McpToolCall":
					item := e.Payload.Item
					reviewed, path := seen.accept(item, sid)
					if item.Type == "McpToolCall" && !reviewed {
						break
					}
					if !reviewed {
						if check.completed && item.ExitCode != nil && *item.ExitCode == 0 && item.Output != nil && strings.HasPrefix(strings.TrimSpace(*item.Output), fmt.Sprintf(reviewReusePrefix, check.path)) {
							break
						}
						t.handoff = item.ownHandoff(sid)
						if check.path != "" && !t.recheck && (nextTurn || followUp || !item.tidy()) {
							t.recheck = true
						}
					}
					t.acted, t.actedAt = !reviewed, n
					// 命令和编辑会使放行失效，但不能撤销检查者要求的工作。
					// 只有新的有效复核才能替换上次决定及待核对的执行记录。
					if reviewed {
						check = stopCheck{path: path}
						work, t.edited = "", false
						nextTurn, followUp, t.recheck = false, false, false
					}
				case "SubAgentActivity":
					item := e.Payload.Item
					if role, _ := codexRole(item.AgentPath); role == "" && item.AgentPath != "" {
						switch item.Kind {
						case "started", "completed", "interacted", "interrupted":
							t.handoff = false
							work = "代理 " + item.AgentPath + " 有尚未复核的工作（" + item.Kind + "）。核对节点和实际交回。中断或前提错误且任务未完时换新执行者。"
						}
					}
					check.activity(item, e.Timestamp)
				case "FileChange":
					t.handoff = false
					t.acted, t.actedAt, t.edited = true, n, true
				}
			}
		}
		if err != nil {
			break
		}
	}
	t.check, t.work = check, work
	return t, child
}

func codexStopTurn(transcript, sid, last string) (stopTurn, bool) {
	t, child := codexTurnState(transcript, sid)
	t.ask = strings.ContainsAny(lastPara(last), "？?")
	check := t.check
	if check.path != "" && check.completed && check.reason() == "" {
		if _, _, must, all, err := reviewScan("codex", transcript, sid); err == nil {
			t.list = listGap(check.reply, must, all)
		} else {
			t.list = "无法核对本轮输入，请重新复核。" + err.Error()
		}
		// 只为清单完整的交付免除重复检查。后续查询不能覆盖先前的失败、编辑或新工作。
		if t.list == "" && check.verdict == "交付" && !t.recheck && !t.edited {
			t.acted = false
		}
	}
	return t, child
}

// 同一编号续跑后，旧通知和旧交回同时失效。Stop、wait 和历史清单共用这个边界。
type claudeTask struct {
	line      int
	at, start time.Time // at 沿用父记录最近的时间算超时，start 只认本次派发时间
	resumed   bool
	status    string
}

type claudeTasks map[string]claudeTask

func (tasks claudeTasks) update(e record, line int, at time.Time) (id string, review bool) {
	if e.Type == "user" {
		var bg struct {
			IsAsync                                           bool
			Prompt, AgentID, BackgroundTaskID, ResumedAgentID string
		}
		if json.Unmarshal(e.ToolUseResult, &bg) == nil {
			switch {
			case bg.ResumedAgentID != "":
				id = bg.ResumedAgentID
			case bg.IsAsync && bg.AgentID != "":
				id, review = bg.AgentID, strings.Contains(bg.Prompt, "停下复核")
			default:
				id = bg.BackgroundTaskID
			}
			if id != "" {
				start, _ := time.Parse(time.RFC3339, e.Timestamp)
				tasks[id] = claudeTask{line: line, at: at, start: start, resumed: bg.ResumedAgentID != ""}
				return id, review
			}
		}
	}
	id, state := claudeTaskStatus(e)
	if id != "" {
		run := tasks[id]
		if run.status == "" || run.status == "waiting" || state == "failed" || state == "killed" {
			run.status = state
			tasks[id] = run
		}
	}
	return id, false
}

// waiting 只证明子代理自己的后台工作未完。只有它交回成功才当成完成。
// 历史清单用下一次输入或复核的时刻作上界，防止读到后来续跑的回信。
func (run claudeTask) result(transcript, id string, until time.Time) (string, string) {
	if run.status != "waiting" && run.status != "completed" {
		return run.status, ""
	}
	var reply, plain string
	calls := map[string]string{}
	b, _ := os.ReadFile(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".jsonl"))
	for line := range bytes.SplitSeq(b, []byte("\n")) {
		var e record
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" && e.Type != "user" {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, e.Timestamp)
		if ts.Before(run.start) || run.resumed && run.start.IsZero() || !until.IsZero() && !ts.Before(until) {
			continue
		}
		var parts []struct {
			Type, ID, Name, Text string
			Input                struct{ Message string }
			ToolUseID            string `json:"tool_use_id"`
			IsError              bool   `json:"is_error"`
			Content              json.RawMessage
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			switch {
			case e.Type == "assistant" && p.Type == "text" && strings.TrimSpace(p.Text) != "":
				plain = p.Text
			case e.Type == "assistant" && p.Type == "tool_use" && p.Name == "SubagentHandback":
				calls[p.ID] = p.Input.Message
			case e.Type == "user" && p.Type == "tool_result" && p.ToolUseID != "" && !p.IsError:
				var r struct{ Success bool }
				if msg, ok := calls[p.ToolUseID]; ok && json.Unmarshal([]byte(textRaw(p.Content)), &r) == nil && r.Success {
					reply = msg
				}
			}
		}
	}
	if run.status == "waiting" && strings.TrimSpace(reply) == "" {
		return "", ""
	}
	if len(calls) == 0 {
		reply = plain // 旧式正常结束，没有用交回工具
	}
	return "completed", reply
}

// Claude 失败时也会写 finished=true，取消时可能根本不写。Stop 和 wait 均以父会话通知为准。
func claudeTaskStatus(e record) (id, status string) {
	var msg string
	switch {
	case e.Type == "assistant" && bytes.Contains(e.Message.Content, []byte("TaskStop")):
		var parts []struct {
			Type, Name string
			Input      struct {
				TaskID string `json:"task_id"`
			}
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "tool_use" && p.Name == "TaskStop" {
				return p.Input.TaskID, "killed"
			}
		}
	case e.Type == "queue-operation" && e.Operation == "enqueue":
		msg = text(e.Content)
	case e.Type == "user" && (e.Origin.Kind == "task-notification" || e.IsMeta && e.Origin.Kind == ""):
		msg = text(e.Message.Content)
	}
	rest, ok := strings.CutPrefix(msg, "<task-notification>\n<task-id>")
	if !ok {
		return "", ""
	}
	id, rest, _ = strings.Cut(rest, "</task-id>")
	if strings.Contains(rest, " is waiting on its own background work</summary>") {
		return id, "waiting"
	}
	_, rest, _ = strings.Cut(rest, "<status>")
	status, _, ok = strings.Cut(rest, "</status>")
	if ok && (status == "completed" || status == "failed" || status == "killed") {
		return id, status
	}
	return "", ""
}

func taskProblem(id, status string) string {
	switch status {
	case "failed":
		return id + " 执行失败"
	case "killed":
		return id + " 已取消"
	case "timeout":
		return id + " 等待超时"
	}
	return ""
}

// 本轮 review 后派出的停下复核。运行中由等交回拦截，失败和取消不采信中断前的文字。
func claudeList(transcript, sid, id, status, reply string) string {
	if status == "" {
		return ""
	}
	if problem := taskProblem(id, status); problem != "" {
		return "停下复核 " + problem + "，请重派检查者。"
	}
	if !claudeChecker(transcript, id) {
		return "无法确认停下复核 " + id + " 的身份，请重派检查者。"
	}
	verdict, _, _ := strings.Cut(strings.TrimSpace(reply), "\n")
	verdict = strings.Trim(verdict, " *#\r")
	switch verdict {
	case "交付", "提问", "阻塞", "继续":
	default:
		return "停下复核 " + id + " 没有交回有效决定，请重派检查者。"
	}
	_, _, must, all, err := reviewScan("claude", transcript, sid)
	if err != nil {
		return "无法核对停下复核清单：" + err.Error() + "。"
	}
	if gap := listGap(reply, must, all); gap != "" {
		return gap
	}
	if verdict == "继续" {
		return listTodo + "检查者要求继续，按回信完成剩余工作。"
	}
	return ""
}

// 历史清单只认本会话 review 后的停下复核。
type claudeReview struct {
	tasks claudeTasks
	agent string
}

// waiting 之后可能只有子记录更新。到下一次输入、复核或快照末尾再核对。
func (c claudeReview) reply(transcript, until string) string {
	if c.agent == "" || !claudeChecker(transcript, c.agent) {
		return ""
	}
	at, _ := time.Parse(time.RFC3339, until)
	_, reply := c.tasks[c.agent].result(transcript, c.agent, at)
	return reply
}

func (c *claudeReview) receive(e record, transcript, sid string) (reply string, reviewed bool) {
	if e.Type == "assistant" && bytes.Contains(e.Message.Content, []byte("review --tool")) {
		var parts []struct {
			Type, Name string
			Input      struct{ Command string }
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "tool_use" && claudeActs[p.Name] && isReview(p.Input.Command, sid) {
				reply := c.reply(transcript, e.Timestamp)
				*c = claudeReview{tasks: claudeTasks{}}
				return reply, true
			}
		}
	}
	if c.tasks != nil {
		id, review := c.tasks.update(e, 0, time.Time{})
		if review {
			reply := c.reply(transcript, e.Timestamp)
			c.agent = id
			return reply, false
		}
	}
	return "", false
}

// 最早的委托和用户本人说的每一句，在被清单交代过以前始终保留（A21b12a、A21b12e）。
// 只列本轮的不够：用户连着发话，起点一直后移，前面几句从没被复核过。
// 只从 ledger 以后算：旧会话里清单出现以前的话全列，本机会一次多出 80 到 180 行，其中多是早已交付的。
// 用户本人的话标满 stuckAfter 次未做的，头一次标已做后再列一次，独立核过两遍才离开（A21b12g）：反复没做成的最容易被误标。
func reviewInputs(inputs []int, start, ledger int, all map[int]bool, pending map[int]string, gaps map[int][]string) []int {
	var must []int
	for i, n := range inputs {
		last, listed := pending[n]
		if n >= start || last != "" || (i == 0 || all[n] && n > ledger) && !listed || all[n] && len(gaps[n]) >= stuckAfter {
			must = append(must, n)
		}
	}
	return must
}

var (
	listRE = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]*)?第[ \t]*(\d+)[ \t]*行[ \t]*[：:][ \t]*(已做|未做|做不到|用户说不做|已被取代|待用户)[ \t]*[｜|]([^\n]*)`)
	lineRE = regexp.MustCompile(`^第([\d、\s]+)行`)
)

// 一行标法哪里不合格。未做、待用户不在这里判。
func markGap(m []string, all map[int]bool) string {
	n, _ := strconv.Atoi(m[1])
	evidence := strings.TrimSpace(m[3])
	switch m[2] {
	case "已做", "做不到":
		if evidence == "" {
			return "第 " + m[1] + " 行" + m[2] + "但缺证据"
		}
	case "用户说不做", "已被取代":
		gap := "第 " + m[1] + " 行标" + m[2] + "，须引这条要求之后用户本人的输入行"
		ref := lineRE.FindStringSubmatch(evidence)
		if ref == nil {
			return gap
		}
		for part := range strings.SplitSeq(ref[1], "、") {
			later, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || later <= n || !all[later] {
				return gap
			}
		}
	}
	return ""
}

func listVerdict(reply string) string {
	verdict, _, _ := strings.Cut(strings.TrimSpace(reply), "\n")
	switch verdict = strings.Trim(verdict, " *#\r"); verdict {
	case "交付", "提问", "阻塞", "继续":
		return verdict
	}
	return ""
}

// 历史按行记，最后一次有效标法为准（A21b12c）。放行才要求整份清单有效（listGap）。
// 按整份记时，旧清单少列一行，之后每次的已做都不算；只认当时该列的行时，误标过已做的行再也改不回未做。
// known 是当时已有的输入行，pending 的空值表示交代过、已销。
// gaps 按时间记每次标未做时写的缺口；撤回、取代或连着两次标已做才清空：误标一次已做就从头数，打转的行永远数不满。
// 做不到的行留在清单里，以后能改回未做（A21b12g）。
func recordMarks(reply string, known map[int]bool, pending map[int]string, gaps map[int][]string) map[int]string {
	marks := map[int]string{}
	// Stop 先更新历史再查整份清单。重复行不能先销项。
	counts := map[int]int{}
	lines := listRE.FindAllStringSubmatch(reply, -1)
	for _, m := range lines {
		n, _ := strconv.Atoi(m[1])
		counts[n]++
	}
	for _, m := range lines {
		n, _ := strconv.Atoi(m[1])
		if _, ok := known[n]; !ok {
			continue
		}
		if m[2] == "未做" || m[2] == "待用户" || m[2] == "做不到" && markGap(m, known) == "" {
			if !strings.HasPrefix(marks[n], "未做") {
				marks[n] = m[2] + "｜" + strings.TrimSpace(m[3])
			}
		} else if counts[n] == 1 && listVerdict(reply) != "" && markGap(m, known) == "" {
			marks[n] = ""
			if last, listed := pending[n]; m[2] != "已做" || listed && last == "" {
				delete(gaps, n)
			}
		}
	}
	for n, mark := range marks {
		pending[n] = mark
		if gap, ok := strings.CutPrefix(mark, "未做｜"); ok {
			gaps[n] = append(gaps[n], cut(gap, 120))
		}
	}
	return marks
}

// 放行校验：整份清单都要有效。
func listGap(reply string, must []int, all map[int]bool) string {
	verdict := listVerdict(reply)
	got, want := map[int]bool{}, map[int]bool{}
	for _, n := range must {
		want[n] = true
	}
	var gaps []string
	if verdict == "" {
		gaps = append(gaps, "未给出有效决定")
	}
	todo := 0
	for _, m := range listRE.FindAllStringSubmatch(reply, -1) {
		n, _ := strconv.Atoi(m[1])
		if !want[n] {
			continue
		}
		if got[n] {
			gaps = append(gaps, "重复列出第 "+m[1]+" 行")
		}
		got[n] = true
		switch gap := markGap(m, all); {
		case gap != "":
			gaps = append(gaps, gap)
		case m[2] == "未做":
			gaps, todo = append(gaps, "第 "+m[1]+" 行未做"), todo+1
		case m[2] == "待用户" && (verdict == "交付" || verdict == "阻塞"):
			gaps = append(gaps, "第 "+m[1]+" 行待用户，判词却是"+verdict+"，应写提问并向用户问清")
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
	if input.AgentID == "" {
		if tool == "claude" {
			reason = stopReason(tool, input.SessionID, input.Transcript, claudeStopTurn(input.Transcript, input.SessionID, input.Last))
		} else if t, child := codexStopTurn(input.Transcript, input.SessionID, input.Last); !child {
			if input.Active {
				t.ask = t.ask && t.check.verdict == "继续" // 等子会话时只拦一次，续跑里改成问用户也要拦；同一份复核只拦一次提问
				if t.check.path == "" {
					t.acted = false
				}
			}
			reason = stopReason(tool, input.SessionID, input.Transcript, t)
			// 并到别的拦截理由后面，不只在没别的理由时才查：协调会话几乎每轮都被停下复核拦，
			// 只在空理由时查就一直触发不了（12-15 那台电脑 f1d19ac 验收，监控报）。
			reason = strings.TrimSpace(reason + "\n\n" + childErrorStop(input.SessionID) + "\n\n" + timerOnce(input.SessionID, "Stop"))
		}
	}
	if reason == "" {
		return json.NewEncoder(out).Encode(map[string]any{})
	}
	return json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": reason})
}

var (
	linkLabel = regexp.MustCompile(`\[([^\]\n]*[?？][^\]\n]*)\]\([^)\s]*\)`)
	codeOrURL = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`|\\[[^\\]\n]*\\]\\([^)\\s]*\\)|https?://\\S+")
	blankLine = regexp.MustCompile(`\n\s*\n`)
)

// 最后一段：去掉代码、网址和 markdown 链接后，最后一个空行之后的非空文字。前面段落里引用的问句不算提问。
// 不按短语猜（A21b2a 删短语表）：不以问号结尾的问句判不出，是已知上限。
func lastPara(s string) string {
	ps := blankLine.Split(codeOrURL.ReplaceAllString(linkLabel.ReplaceAllString(s, "$1"), ""), -1)
	for i := len(ps) - 1; i >= 0; i-- {
		// 没有字母、数字的段不算：几个链接用 · 连成的一行去掉链接后只剩分隔符，要退回上一段（A21b2c1d，那台电脑 96c3 4 次中 2 次）。
		if p := strings.TrimSpace(ps[i]); strings.IndexFunc(p, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			return p
		}
	}
	return ""
}

// 子代理的 meta.json 在原生记录旁的 <会话>/subagents 下，agentType 是派发时的类型。
func claudeAgentType(transcript, id string) string {
	var m struct{ AgentType string }
	b, err := os.ReadFile(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".meta.json"))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.AgentType
}

func hubAgent(transcript, id string) bool {
	return strings.HasPrefix(claudeAgentType(transcript, id), "agent-hub:")
}

func claudeChecker(transcript, id string) bool {
	return claudeAgentType(transcript, id) == "agent-hub:checker"
}

func waitCommand(exe, transcript string, ids ...string) string {
	return shellCall(exe) + " wait --transcript " + shellQuote(transcript) + " " + strings.Join(ids, " ")
}

// 第一次读已有通知，再只读追加的记录。续跑同一 ID 时，旧通知失效。
func readTaskUpdates(r *bufio.Reader, states claudeTasks, tail *[]byte) error {
	for {
		line, err := r.ReadBytes('\n')
		if len(*tail) != 0 {
			line = append(*tail, line...)
			*tail = nil
		}
		if err == io.EOF && !json.Valid(line) {
			*tail = line
			return nil
		}
		if err != nil && err != io.EOF {
			return err
		}
		if !bytes.Contains(line, []byte("task-notification")) && !bytes.Contains(line, []byte("TaskStop")) && !bytes.Contains(line, []byte("toolUseResult")) {
			continue
		}
		var e record
		if json.Unmarshal(line, &e) != nil || e.IsSidechain {
			continue
		}
		states.update(e, 0, time.Time{})
	}
}

// 宿主不给前台子代理：在本轮内等它们交回。收齐完成通知和回信才返回成功。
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
	for _, id := range ids {
		if !sessRE.MatchString(id) {
			return fmt.Errorf("无效的 agentId：%s", id)
		}
	}
	f, err := os.Open(*transcript)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	states := claudeTasks{}
	var tail []byte
	deadline := time.Now().Add(waitMax)
	for {
		if err := readTaskUpdates(r, states, &tail); err != nil {
			return err
		}
		var left, problems []string
		for _, id := range ids {
			// waiting 后父会话可能不再写通知，每次轮询重查子记录。
			status, reply := states[id].result(*transcript, id, time.Time{})
			if problem := taskProblem(id, status); problem != "" {
				problems = append(problems, problem)
			} else if status != "completed" {
				left = append(left, id)
			} else if strings.TrimSpace(reply) == "" {
				problems = append(problems, id+" 已结束，但未找到回信")
			}
		}
		if len(problems) != 0 {
			msg := strings.Join(problems, "；") + "。仍需完成的任务请重派。"
			if len(left) != 0 {
				msg += "还在等待：" + strings.Join(left, "、") + "。"
			}
			return fmt.Errorf("%s", msg)
		}
		if len(left) == 0 {
			fmt.Fprintln(out, "已交回："+strings.Join(ids, "、"))
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待超时（%s），还没交回：%s。再运行同一条命令接着等，或看它在做什么。", waitMax, strings.Join(left, "、"))
		}
		time.Sleep(min(waitPoll, time.Until(deadline)))
	}
}

// 自定，无出处：Bash 工具单次上限 10 分钟，留 1 分钟余量。
var waitMax, waitPoll = 9 * time.Minute, 2 * time.Second

// Claude 派发文字里的等待说明。
func claudeWaitText(transcript string) string {
	exe, _ := os.Executable()
	return "派出后拿到 agentId，同一轮运行 `" + waitCommand(exe, transcript, "<agentId>") + "`（工具超时设 600000：默认 120 秒会把它转到后台，本轮照样结束）等它交回再往下做：宿主只给后台子代理，不等就结束本轮，答复后它还挂在后台，交回又把会话叫起来。"
}
