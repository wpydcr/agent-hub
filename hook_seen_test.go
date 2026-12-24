package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 合成的 rollout 行照 Codex 0.174 真实记录的形状写（task_started、provenance=user 的消息、item_completed CommandExecution）。
func TestHooksDown(t *testing.T) {
	codex, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", codex)
	tid := "019a0000-0000-7000-8000-000000000001"
	t.Setenv("CODEX_THREAD_ID", tid)
	day := filepath.Join(codex, "sessions", "2026", "12", "11")
	os.MkdirAll(day, 0o777)
	old := now
	t.Cleanup(func() { now = old })
	base := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	at := func(m int) string { return base.Add(time.Duration(m) * time.Minute).Format("2006-01-02T15:04:05.000Z") }
	turn := func(m int) string {
		return fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"task_started","turn_id":"t%d"}}`+"\n"+
			`{"timestamp":"%s","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"继续"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`+"\n", at(m), m, at(m))
	}
	steer := func(m int) string { // 回合中途插的话：前面没有 task_started
		return fmt.Sprintf(`{"timestamp":"%s","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"插一句"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`+"\n", at(m))
	}
	cmd := func(m int) string {
		return fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","source":"unified_exec_startup","status":"completed","exit_code":0}}}`+"\n", at(m))
	}
	running := func(m int) string { // 正在运行的这条 agent-hub 命令：有调用，还没有完成记录
		return fmt.Sprintf(`{"timestamp":"%s","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c%d","input":"agent-hub tree"}}`+"\n", at(m), m)
	}
	rollout := func(lines ...string) {
		os.WriteFile(filepath.Join(day, "rollout-2026-12-11T06-00-00-"+tid+".jsonl"), []byte(`{"type":"session_meta","payload":{"id":"`+tid+`"}}`+"\n"+strings.Join(lines, "")), 0o666)
	}
	hook := func(event string, m int) {
		t.Helper()
		now = func() time.Time { return base.Add(time.Duration(m) * time.Minute) }
		raw, _ := json.Marshal(map[string]string{"session_id": tid, "cwd": cwd, "hook_event_name": event, "transcript_path": ""})
		if err := codexHookSeen(event, bytes.NewReader(raw), cwd, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name, want string) {
		t.Helper()
		got := hooksDown()
		if want == "" && got != "" || want != "" && (!strings.Contains(got, want) || !strings.Contains(got, "codex-hooks") || !strings.Contains(got, "替用户确认信任") || !strings.Contains(got, "桌面版要完全退出再重开")) {
			t.Fatalf("%s：%q", name, got)
		}
	}

	// (a) 从没信任过：本线程没有任何钩子记录
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	rollout(turn(0), cmd(1), running(2))
	check("从没运行过", "没有任何 agent-hub 钩子运行记录")

	// 钩子在运行：每条命令、每轮都有记录；正在运行的这条命令不算
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	hook("SessionStart", 0)
	hook("UserPromptSubmit", 0)
	hook("PostToolUse", 1)
	hook("PostToolUse", 2)
	hook("UserPromptSubmit", 3)
	trusted := []string{turn(0), cmd(1), cmd(2), turn(3), steer(4), running(5)}
	rollout(trusted...)
	check("信任状态", "")
	if s := lastHook(tid, "PostToolUse"); !s.Equal(base.Add(2 * time.Minute)) {
		t.Fatalf("PostToolUse 记录没覆盖成最后一次：%v", s)
	}
	b, _ := os.ReadFile(hookSeenFile(tid, "PostToolUse"))
	if !strings.Contains(string(b), "无输出") {
		t.Fatalf("记录缺运行结果：%s", b)
	}

	// (b) 中途信任失效：还在跑命令，钩子不再记录
	rollout(append(trusted[:5:5], cmd(10), cmd(11), running(12))...)
	check("中途失效：命令", "2 条命令")
	// (b) 中途信任失效：新一轮用户消息没跑 UserPromptSubmit
	rollout(append(trusted[:5:5], turn(10), running(10))...)
	check("中途失效：新一轮", "1 轮用户消息")

	// 不在 Codex 会话里不判
	t.Setenv("CODEX_THREAD_ID", "")
	check("非 Codex", "")
}

// 同一进程只跑一次钩子。下次调用必须看到新增分段和归档变化。
func TestHookSessionFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	active := filepath.Join(home, "sessions", "2025", "01", "02")
	archive := filepath.Join(home, "archived_sessions")
	put := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "rollout-2025-01-02T00-00-00-"+name)
		if err := os.WriteFile(file, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	scan, archived := rolloutPaths, archivedPaths
	t.Cleanup(func() { rolloutPaths, archivedPaths = scan, archived })
	for _, id := range []string{"museum", "store"} {
		first := put(active, id+".jsonl")
		put(active, id+"2.jsonl")
		put(archive, id+"2.jsonl.zst")
		reads, checks := 0, 0
		rolloutPaths = func() []string { reads++; return scan() }
		archivedPaths = func() []string { checks++; return archived() }
		cacheHookPaths()
		for range 3 {
			files := codexRollouts(id)
			if len(files) != 1 || files[0] != first || codexArchived(id) {
				t.Fatalf("混入其他会话 %v", files)
			}
			files[0] = ""
		}
		if reads != 1 || checks != 1 {
			t.Fatalf("重复枚举目录 %d %d", reads, checks)
		}
		next := put(active, id+"_part.jsonl")
		put(archive, id+".jsonl.zst")
		rolloutPaths, archivedPaths = scan, archived
		cacheHookPaths()
		if f := codexRollouts(id); len(f) != 2 || f[1] != next || !codexArchived(id) {
			t.Fatalf("下次调用遗漏分段或归档 %v", f)
		}
	}
}
