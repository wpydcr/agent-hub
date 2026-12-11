package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// 钩子没在运行时，会话和用户看得到（A20d）。钩子没写进 Codex 的用户钩子文件或没信任时，钩子全部不执行，也不报错。
// 钩子每次运行覆盖写 sessions/<线程>.hook.<事件>.json；Codex 会话里的命令拿它和原生 rollout 比，判钩子是否在运行。

// 只认晚于最后记录这么久的活动。取钩子超时 10 秒（codex_hooks.go codexHookGroup），数值自定。
// 实测 Codex 0.172：命令的 item_completed 早于它的 PostToolUse 记录约 0.6 秒，用户消息晚于 UserPromptSubmit 记录约 40 毫秒；
// 宿主等钩子跑完才往下走，余量只为并行的工具调用：一条刚完成、钩子还在跑时，另一条正好运行 agent-hub。
const hookGrace = 10 * time.Second

type hookSeen struct {
	Time   time.Time `json:"time"`
	Result string    `json:"result"` // 有输出、无输出、出错：<原因>
}

func hookSeenFile(tid, event string) string {
	return filepath.Join(hubHome(), "sessions", tid+".hook."+event+".json")
}

// Codex 钩子入口：照常运行，再记下这次运行。记不下不影响钩子本身。
func codexHookSeen(event string, in io.Reader, cwd string, out io.Writer) error {
	raw, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	err = codexHook(event, bytes.NewReader(raw), cwd, io.MultiWriter(out, &buf))
	var input struct {
		SessionID string `json:"session_id"`
		AgentID   string `json:"agent_id"`
	}
	json.Unmarshal(raw, &input)
	tid := cmp.Or(input.AgentID, input.SessionID) // 子代理的 shell 里 CODEX_THREAD_ID 是子线程
	if sessRE.MatchString(tid) && sessRE.MatchString(event) {
		result := "有输出"
		if err != nil {
			result = "出错：" + err.Error()
		} else if buf.Len() == 0 {
			result = "无输出"
		}
		b, _ := json.Marshal(hookSeen{now(), result})
		os.MkdirAll(filepath.Join(hubHome(), "sessions"), 0o777)
		writeFile(hookSeenFile(tid, event), b)
	}
	return err
}

func lastHook(tid, event string) time.Time {
	var s hookSeen
	b, _ := os.ReadFile(hookSeenFile(tid, event))
	json.Unmarshal(b, &s)
	return s.Time
}

// Codex 会话（CODEX_THREAD_ID）里运行的命令调用。钩子在运行时返回空。
// 两种情形：(a) 本线程从没有钩子记录；(b) 原生 rollout 里有晚于最后记录的已完成命令（PostToolUse 每次工具调用后都跑）
// 或新一轮的用户消息（UserPromptSubmit 每轮都跑）。正在运行的这条命令还没有 item_completed，不会算进去。
// 认错的后果：误报让代理请用户信任，用户在 /hooks 看到全是 trusted 就知道报错了，看得见；漏报退回原来的静默。
// 所以找不到 rollout 时不判 (b)，只数已核实会触发钩子的两类记录：status=completed 的 CommandExecution、一轮里第一条用户亲手输入。
func hooksDown() string {
	tid := os.Getenv("CODEX_THREAD_ID")
	if !sessRE.MatchString(tid) {
		return ""
	}
	if seen, _ := filepath.Glob(hookSeenFile(tid, "*")); len(seen) == 0 {
		return hooksDownText("本会话没有任何 agent-hub 钩子运行记录")
	}
	tool, prompt := lastHook(tid, "PostToolUse"), lastHook(tid, "UserPromptSubmit")
	cmds, turns := codexActivity(tid, tool.Add(hookGrace), prompt.Add(hookGrace))
	if cmds+turns == 0 {
		return ""
	}
	return hooksDownText(fmt.Sprintf("钩子最后一次运行以后（工具后 %s，用户消息 %s），本会话又完成了 %d 条命令、开始了 %d 轮用户消息，钩子都没有运行",
		hookTime(tool), hookTime(prompt), cmds, turns))
}

func hookTime(t time.Time) string {
	if t.IsZero() {
		return "没有记录"
	}
	return t.Local().Format("01-02 15:04:05")
}

func hooksDownText(why string) string {
	s := "[agent-hub] 钩子没在运行：" + why + "。目标、规则、节点注入和停下复核都送不到本会话。"
	exe, _ := os.Executable()
	if _, _, changed, err := codexHooksPlan(exe); err != nil || changed > 0 {
		s += "agent-hub 的钩子还没写进 Codex 的用户钩子文件（或已过时）：执行代理先运行 `" + shellCall(exe) + " codex-hooks` 写入，不交给用户。"
	} else {
		s += "钩子已写进 Codex 的用户钩子文件，多半是还没信任。"
	}
	return s + codexTrustAsk + "\n"
}

// 本线程原生 rollout 里晚于给定时刻的已完成命令数、新一轮用户消息数。线程续写的分段文件名是 rollout-<时间>-<线程>_<段>.jsonl。
func codexActivity(tid string, afterTool, afterPrompt time.Time) (cmds, turns int) {
	dir := filepath.Join(codexHome(), "sessions", "*", "*", "*")
	files, _ := filepath.Glob(filepath.Join(dir, "rollout-*-"+tid+".jsonl"))
	more, _ := filepath.Glob(filepath.Join(dir, "rollout-*-"+tid+"_*.jsonl"))
	for _, f := range append(files, more...) {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		r := bufio.NewReaderSize(fh, 1<<20)
		newTurn := false
		for {
			line, err := r.ReadBytes('\n')
			if bytes.Contains(line, []byte(`"item_completed"`)) || bytes.Contains(line, []byte(`"task_started"`)) || bytes.Contains(line, []byte(`"user"`)) {
				var e struct {
					Timestamp time.Time
					Type      string
					Payload   struct {
						Type string
						Item struct{ Type, Status string }
					}
				}
				if json.Unmarshal(line, &e) == nil {
					switch {
					case e.Type == "event_msg" && e.Payload.Type == "task_started":
						newTurn = true
					case e.Type == "event_msg" && e.Payload.Type == "item_completed" && e.Payload.Item.Type == "CommandExecution" && e.Payload.Item.Status == "completed":
						if e.Timestamp.After(afterTool) {
							cmds++
						}
					case e.Type == "response_item":
						var c codexRecord
						if json.Unmarshal(line, &c) == nil && c.userText() != "" {
							if newTurn && e.Timestamp.After(afterPrompt) { // 回合中途插的话也跑 UserPromptSubmit（A20b7），只数一轮第一条已够判
								turns++
							}
							newTurn = false
						}
					}
				}
			}
			if err != nil {
				break
			}
		}
		fh.Close()
	}
	return cmds, turns
}
