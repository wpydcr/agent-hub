package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 用真实进程的 stdin 走运行入口，避免只测未注册的内部函数。
func nativeHook(t *testing.T, root, event string, extra map[string]any) map[string]any {
	t.Helper()
	input := map[string]any{"cwd": root, "session_id": "codex-lifecycle", "turn_id": "turn-one", "hook_event_name": event}
	for key, value := range extra {
		input[key] = value
	}
	raw, _ := json.Marshal(input)
	cmd := exec.Command(os.Args[0], "hook", "codex", event)
	cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
	cmd.Stdin = bytes.NewReader(raw)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", event, err, output)
	}
	if len(bytes.TrimSpace(output)) == 0 {
		return nil
	}
	var result map[string]any
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("%s 输出不是 JSON: %s", event, output)
	}
	return result
}

func nativeContext(result map[string]any) string {
	if hook, ok := result["hookSpecificOutput"].(map[string]any); ok {
		value, _ := hook["additionalContext"].(string)
		return value
	}
	return ""
}

// 本会话的节点已经交付，别的会话的节点仍在做。收尾时不应再派中途检查。
func TestCodexMidwayUsesCurrentGoalNode(t *testing.T) {
	root := t.TempDir()
	tr := codexTranscript(t, codexCorrection)
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "本次任务")
	mustRun(t, root, "new", "-", "其他会话")
	mustRun(t, root, "set", "A", "--status", "已完成")
	mustRun(t, root, "set", "B", "--status", "进行中")
	file := func(name string) string { return filepath.Join(nodesDir(root), name, "README.md") }
	node := file("A-本次任务")
	old := codexGoal
	defer func() { codexGoal = old }()
	for _, tc := range []struct {
		label, goal string
		want        bool
	}{
		{"active", "状态：active\n\n完成 " + node + " 所属任务", false},
		{"paused", "状态：paused\n\n" + filepath.ToSlash(node), false},
		{"doing", "状态：active\n\n" + file("B-其他会话"), true},
		{"multiple", "状态：active\n\n" + node + " " + file("B-其他会话"), true},
		{"unknown", "取不到：服务不可用", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			codexGoal = func(string) string { return tc.goal }
			for _, event := range []string{"PostToolUse", "UserPromptSubmit"} {
				sid := "mid-" + tc.label + event
				if err := saveBinding(sid, projectBinding{Root: root, Workspace: root}); err != nil {
					t.Fatal(err)
				}
				clock := filepath.Join(hubHome(), "sessions", sid+".reflect")
				due := now().Add(-reflectEvery - time.Minute).Format(time.RFC3339)
				if err := os.WriteFile(clock, []byte(due), 0600); err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(map[string]string{"session_id": sid, "cwd": root, "transcript_path": tr})
				var out bytes.Buffer
				if err := codexHook(event, bytes.NewReader(raw), root, &out); err != nil {
					t.Fatal(err)
				}
				want := tc.want && event == "PostToolUse" // 用户消息到达时不反思（A21b5g1）
				if strings.Contains(out.String(), "agent_hub_checker_mid__") != want {
					t.Errorf("%s: 中途复查派发与预期不符，want=%v", event, want)
				}
				// 没送出话的不算复查过：最多推迟几分钟再看
				if at, _ := time.Parse(time.RFC3339, readFile(t, clock)); !want && now().Sub(at) < reflectEvery-reflectRetry-time.Second {
					t.Error("跳过收尾不能消耗下一次复查")
				}
				if event == "UserPromptSubmit" && !strings.Contains(out.String(), reviewShort) {
					t.Error("交付复核提醒丢失")
				}
			}
		})
	}
}

func TestCodexNativeLifecycle(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "把用户的工作结果保存下来")
	mustRun(t, root, "set", "A", "--status", "进行中")
	os.WriteFile(filepath.Join(root, ".agent", "goal-confirmed.md"), []byte("用户确认目标"), 0o666)
	tr := goalTranscript(t, codexGoalQuestion, codexGoalReply)
	mustRun(t, root, "confirm-goal", "--tool", "codex", "--transcript", tr, "--question-line", "1", "--reply-line", "2")
	for _, event := range []string{"SessionStart", "SubagentStart"} {
		var input map[string]any
		if event == "SubagentStart" {
			input = map[string]any{"session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexRoleTranscript(t, "runtime_child")}
		}
		context := nativeContext(nativeHook(t, root, event, input))
		exe, _ := os.Executable()
		if !strings.Contains(context, exe) {
			t.Fatalf("%s 缺少本机命令入口", event)
		}
		if event == "SubagentStart" {
			if strings.Contains(context, "agent_hub_mounter") || strings.Contains(context, "A [进行中]") || !strings.Contains(context, "节点输入") {
				t.Errorf("普通子代理应只收到执行指引和项目入口：%s", context)
			}
			continue
		}
		for _, want := range []string{"agent_hub_mounter", "agent_hub_checker", "agent-hub:setup", "agent-hub:import", "fork_turns=none", "用户原话", "新开"} {
			if !strings.Contains(context, want) {
				t.Fatalf("%s 未从插件自身送达运行入口或角色约定 %q：%s", event, want, context)
			}
		}
		if strings.Contains(context, "用户级 AGENTS.md 启动说明") {
			t.Fatal("原生启动仍依赖用户级路径说明")
		}
		if !strings.Contains(context, "A [进行中]") || strings.Contains(context, "PATH 上。写 agent-hub 即可") || strings.HasPrefix(context, "警告") {
			t.Fatalf("%s 未按 Codex 方式送达项目树：%s", event, context)
		}
	}
	prompt := nativeContext(nativeHook(t, root, "UserPromptSubmit", map[string]any{"prompt": "继续保存工作结果"}))
	if !strings.Contains(prompt, "[agent-hub 提醒]") || !strings.Contains(prompt, "这条消息若在纠正你") {
		t.Fatal(prompt)
	}
	if nativeContext(nativeHook(t, root, "PostToolUse", nil)) != "" {
		t.Fatal("未到时间也反思")
	}
}

func TestCodexTimedReflection(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "整理工作结果")
	mustRun(t, root, "set", "A", "--status", "进行中")
	transcript := filepath.Join(home, "rollout.jsonl")
	// 结构照 Codex 真实的 response_item 写。provenance 区分用户原话与平台注入。
	raw := `{"type":"response_item","timestamp":"2026-12-04T12:00:00Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"先整理工作结果"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}` + "\n"
	os.WriteFile(transcript, []byte(raw), 0o666)
	nativeHook(t, root, "UserPromptSubmit", map[string]any{"transcript_path": transcript})
	clockFile := filepath.Join(home, "hub", "sessions", "codex-lifecycle.reflect")
	os.WriteFile(clockFile, []byte(time.Now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o666)
	// 子代理不消耗父会话的到期时间。
	if nativeContext(nativeHook(t, root, "PostToolUse", map[string]any{"agent_id": "child", "transcript_path": transcript})) != "" {
		t.Fatal("子代理触发父反思")
	}
	result := nativeHook(t, root, "PostToolUse", map[string]any{"transcript_path": transcript})
	if !strings.Contains(nativeContext(result), "[agent-hub 定期反思]") {
		t.Fatal(result)
	}
	if !strings.Contains(nativeContext(result), "agent_hub_checker_mid") {
		t.Fatal(result)
	}
	if !strings.Contains(nativeContext(result), "先直接答复用户，不调 wait_agent 或 sleep 等它") { // A21a5e
		t.Fatal("反思没叫会话先答用户再等复查：", result)
	}
	if nativeContext(nativeHook(t, root, "PostToolUse", map[string]any{"transcript_path": transcript})) != "" {
		t.Fatal("同一到期提醒重复触发")
	}
	summary := readFile(t, filepath.Join(home, "hub", "sessions", "codex-lifecycle.digest.md"))
	if !strings.Contains(summary, "先整理工作结果") {
		t.Fatal(summary)
	}
}

func TestCodexHistoryDoesNotRestoreProjectGuess(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	root := filepath.Join(t.TempDir(), "recovered-project")
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "保存结果")
	mustRun(t, root, "set", "A", "--status", "进行中")
	transcript := filepath.Join(home, "outside.jsonl")
	user := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"接着做 recovered-project"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}` + "\n"
	os.WriteFile(transcript, []byte(user), 0o666)
	outside := t.TempDir()
	got := nativeContext(nativeHook(t, outside, "SessionStart", map[string]any{"transcript_path": transcript}))
	if !strings.Contains(got, "未关联项目") || strings.Contains(got, root) || strings.Contains(got, "A [进行中]") {
		t.Fatal(got)
	}
	// 旧错误映射和历史中的真实用户文字也不能复活猜测。
	os.WriteFile(filepath.Join(home, "hub", "sessions", "codex-lifecycle"), []byte(root), 0666)
	got = nativeContext(nativeHook(t, outside, "SessionStart", map[string]any{"transcript_path": transcript}))
	if strings.Contains(got, root) {
		t.Fatal("旧映射复活：", got)
	}
	// 平台规则注入同样不能选择项目。
	os.WriteFile(transcript, []byte(strings.ReplaceAll(user, `"type":"user"`, `"type":"agents_md"`)), 0o666)
	got = nativeContext(nativeHook(t, outside, "SessionStart", map[string]any{"transcript_path": transcript}))
	if strings.Contains(got, "A [进行中]") {
		t.Fatal("把规则注入误当用户请求：", got)
	}
}

// 用户消息到达时正好到点：钩子比消息写进 rollout 早，在那一刻生成的摘要漏掉它，复查看不到用户的纠正。
// 反思改到 PostToolUse，那时消息已写进 rollout。会红的地方：UserPromptSubmit 恢复反思 → 摘要漏"先对齐标题"（A21b5g1）。
func TestCodexReflectionIncludesTriggeringPrompt(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "整理工作结果")
	mustRun(t, root, "set", "A", "--status", "进行中")
	transcript := filepath.Join(home, "rollout.jsonl")
	user := func(at time.Time, text string) string {
		return `{"type":"response_item","timestamp":"` + at.UTC().Format(time.RFC3339) + `","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}` + "\n"
	}
	os.WriteFile(transcript, []byte(user(time.Now().Add(-13*time.Hour), "合计是这样算的吗")), 0o666)
	nativeHook(t, root, "UserPromptSubmit", map[string]any{"transcript_path": transcript})
	os.WriteFile(filepath.Join(home, "hub", "sessions", "codex-lifecycle.reflect"), []byte(time.Now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o666)
	// 新消息到达：钩子先跑，这时 rollout 里还没有它。
	if r := nativeContext(nativeHook(t, root, "UserPromptSubmit", map[string]any{"transcript_path": transcript})); strings.Contains(r, "[agent-hub 定期反思]") {
		t.Fatal("用户消息到达那一刻就反思了，摘要会漏这条消息")
	}
	f, _ := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o666)
	f.WriteString(user(time.Now(), "不对，先对齐标题！"))
	f.Close()
	if r := nativeContext(nativeHook(t, root, "PostToolUse", map[string]any{"transcript_path": transcript})); !strings.Contains(r, "[agent-hub 定期反思]") {
		t.Fatal("消息写进 rollout 后第一次调工具没反思：" + r)
	}
	summary := readFile(t, filepath.Join(home, "hub", "sessions", "codex-lifecycle.digest.md"))
	if !strings.Contains(summary, "先对齐标题") || !strings.Contains(summary, "距用户上一条消息：0 分钟") {
		t.Fatal("摘要漏了触发复查的用户消息：\n" + summary)
	}
}
