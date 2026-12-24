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
	"strings"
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
// 认错的后果：误报让代理重跑 codex-hooks，它输出钩子都已写入、都已信任，看得见；漏报退回原来的静默。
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
	exe, _ := os.Executable()
	return "[agent-hub] 钩子没在运行：" + why + "。目标、规则、节点注入和停下复核都送不到本会话。执行代理运行 `" + shellCall(exe) +
		" codex-hooks`，不交给用户：它把 agent-hub 的钩子写进 Codex 的用户钩子文件，并替用户确认信任。" + codexRestart + "\n"
}

// 一次钩子要多次查看同组会话。只共享本次调用的文件名，进度仍按需读取。
var rolloutPaths = func() []string {
	files, _ := filepath.Glob(filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*.jsonl"))
	return files
}

// 续写分段以线程编号加下划线开头。调用方会排序，返回独立切片。
func codexRollouts(tid string) []string {
	var first, more []string
	suffix, part := "-"+tid+".jsonl", "-"+tid+"_"
	for _, f := range rolloutPaths() {
		name := filepath.Base(f)
		if strings.HasSuffix(name, suffix) {
			first = append(first, f)
		} else if strings.Contains(name, part) {
			more = append(more, f)
		}
	}
	return append(first, more...)
}

// 线程已归档（A20e）：rollout 移到 archived_sessions/（扁平目录，zstd 压缩成 .jsonl.zst）。只看文件名，不读内容：标准库没有 zstd。
var archivedPaths = func() []string {
	files, _ := filepath.Glob(filepath.Join(codexHome(), "archived_sessions", "rollout-*.jsonl*"))
	return files
}

func codexArchived(tid string) bool {
	key := "-"+tid+".jsonl"
	for _, f := range archivedPaths() {
		if strings.Contains(filepath.Base(f), key) {
			return true
		}
	}
	return false
}

// 本线程原生 rollout 里晚于给定时刻的已完成命令数、新一轮用户消息数。
func codexActivity(tid string, afterTool, afterPrompt time.Time) (cmds, turns int) {
	for _, f := range codexRollouts(tid) {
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
