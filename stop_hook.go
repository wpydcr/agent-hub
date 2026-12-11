package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 结束拦截（A21b2c1）：代理结束本轮时，下面两类各拦一次，只要求跑交付前复核，不判答复内容。
// 甲：本轮最后一次运行 agent-hub review 之后（本轮没跑过就从本轮起点算）还改了文件或跑了命令。
// 乙：结尾向用户提了问题。Claude 看收尾工具（wrap_up）的 ask，没有收尾工具时看正文最后一段有没有问号；Codex 看 last_assistant_message 最后一段。
// 本轮从最后一条开启一轮的消息算起（真实用户消息或委派方的话），与 review 材料的起点同一判据。每轮提问类、甲类各最多拦一次。
// 拦过几次记在 hubHome/sessions/<会话>.stop.json，只归程序管。
// 起点是 9392b80^ 的旧 Stop。删了"目标核对"一行：它把答复挤成一行（用户 12-05）。删了"本轮已复核过就放行"：它正好放过跑了复核仍问的情形。
// 放行：续跑（stop_hook_active）、子代理、后台任务没交回（只 Claude）。没接入项目的会话也拦（A21b2c1a）。

// 后台任务启动或续跑超过它还没交回，不再算在等，认错只多出看得见的拦截。
// 自定，无出处；参考：旧 Stop 实测最长的正常任务 51 分钟（cdb3989e a0f44，A21b5d）。
const stopWaitMax = time.Hour

// Claude 动手的工具：改文件、跑命令。只读工具（Read、Grep、Glob）和派子代理不算。
var claudeActs = map[string]bool{"Bash": true, "PowerShell": true, "Edit": true, "Write": true, "NotebookEdit": true}

const (
	stopAskText = "这一轮你在结尾向用户提了问题。先不等用户回答。"
	stopActText = "这一轮你改了文件或跑了命令，之后没有跑交付前复核。"
	stopDoText  = "现在在 %s 运行 `%s`，按输出派停下复核（材料里有本轮记录和你的问句）。按复核结论做：自己能定的就接着做，复核判该问才问，并附上依据。最后照常给用户完整答复，不以一行核对代替。"
)

type stopTurn struct {
	round   int // 本轮起点在会话记录里的行号；0 表示没找到起点
	ask     bool
	acted   bool
	waiting bool
}

// 本会话的 review：命令参数里有 review --tool 和本会话 ID。在别的会话记录上跑的 review（测试、回放）不算（a14b3501 第 6174 行）。
// ponytail: 按命令参数认，命令里只是提到它（如 grep）也算跑过；真遇到再改认 review 的输出
func isReview(cmd, sid string) bool {
	return sid != "" && strings.Contains(cmd, "review --tool") && strings.Contains(cmd, sid)
}

// 返回拦截理由；空表示放行。没记下次数就不拦，免得每次停都拦。
func stopReason(tool, sid, transcript string, t stopTurn) string {
	if t.round == 0 || t.waiting || !t.ask && !t.acted || !sessRE.MatchString(sid) {
		return ""
	}
	f := filepath.Join(hubHome(), "sessions", sid+".stop.json")
	var s struct {
		Round    int
		Ask, Act bool
	}
	if b, err := os.ReadFile(f); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.Round != t.round {
		s.Round, s.Ask, s.Act = t.round, false, false
	}
	text := ""
	if t.ask && !s.Ask {
		s.Ask, text = true, text+stopAskText
	}
	if t.acted && !s.Act {
		s.Act, text = true, text+stopActText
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
	tasks := map[string]time.Time{} // 后台任务 → 启动或最近续跑的时间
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
					AgentID          string `json:"agentId"`
					BackgroundTaskID string `json:"backgroundTaskId"`
					ResumedAgentID   string `json:"resumedAgentId"`
				}
				if json.Unmarshal(e.ToolUseResult, &bg) == nil {
					ids := []string{bg.BackgroundTaskID, bg.ResumedAgentID}
					if bg.IsAsync {
						ids = append(ids, bg.AgentID)
					}
					for _, id := range ids {
						if id != "" {
							tasks[id] = at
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
						if claudeActs[p.Name] {
							t.acted = !isReview(p.Input.Command, sid)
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
	for _, started := range tasks {
		if at.Sub(started) < stopWaitMax {
			t.waiting = true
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

// 读 Codex 原生记录。动手按 item_completed 的 CommandExecution、FileChange 认；本轮起点按 workOpener。
// 提问只看 last_assistant_message：request_user_input 已由 PreToolUse 拦。没有后台等待判断（Codex 侧未核实原生记录）。
// child：首条 session_meta 带 parent_thread_id，是子代理的会话。
func codexStopTurn(transcript, sid, last string) (t stopTurn, child bool) {
	fh, err := os.Open(transcript)
	if err != nil {
		return t, false
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		var e struct {
			Type    string
			Payload struct {
				Type     string
				ParentID string `json:"parent_thread_id"`
				Item     struct {
					Type    string
					Command json.RawMessage // 本机记录是字符串数组；按原文认 review，不依赖形状
				}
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
					if s, _ := c.workOpener(); s != "" {
						t.round, t.acted = n, false
					}
				}
			case e.Type == "event_msg" && e.Payload.Type == "item_completed":
				switch e.Payload.Item.Type {
				case "CommandExecution":
					t.acted = !isReview(string(e.Payload.Item.Command), sid)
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
	return t, child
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
	if !input.Active && input.AgentID == "" {
		if tool == "claude" {
			reason = stopReason(tool, input.SessionID, input.Transcript, claudeStopTurn(input.Transcript, input.SessionID, input.Last))
		} else if t, child := codexStopTurn(input.Transcript, input.SessionID, input.Last); !child {
			reason = stopReason(tool, input.SessionID, input.Transcript, t)
		}
	}
	if reason == "" {
		return json.NewEncoder(out).Encode(map[string]any{})
	}
	return json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": reason})
}

var (
	codeOrURL = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`|https?://\\S+")
	blankLine = regexp.MustCompile(`\n\s*\n`)
)

// 最后一段：去掉代码和网址后，最后一个空行之后的非空文字。前面段落里引用的问句不算提问。
// 不按短语猜（A21b2a 删短语表）：不以问号结尾的问句判不出，是已知上限。
func lastPara(s string) string {
	ps := blankLine.Split(codeOrURL.ReplaceAllString(s, ""), -1)
	for i := len(ps) - 1; i >= 0; i-- {
		if p := strings.TrimSpace(ps[i]); p != "" {
			return p
		}
	}
	return ""
}
