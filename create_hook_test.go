package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 会话记录样本（testdata/create-claude-*.jsonl）截到第 n 行，写成会话记录。样本保留真实记录的结构和行号（_line），文字换成了中性占位。
func cutTranscript(t *testing.T, name string, n int) string {
	t.Helper()
	var b bytes.Buffer
	sc := bufio.NewScanner(strings.NewReader(readFile(t, "testdata/"+name)))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l struct{ Line int `json:"_line"` }
		json.Unmarshal(sc.Bytes(), &l)
		if l.Line <= n {
			b.Write(sc.Bytes())
			b.WriteByte('\n')
		}
	}
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, b.Bytes(), 0o666); err != nil {
		t.Fatal(err)
	}
	return p
}

func preTool(t *testing.T, input map[string]any) string {
	t.Helper()
	input["hook_event_name"] = "PreToolUse"
	raw, _ := json.Marshal(input)
	var out bytes.Buffer
	if err := askHook(bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		return ""
	}
	var o struct {
		HookSpecificOutput struct{ PermissionDecision, PermissionDecisionReason string }
	}
	json.Unmarshal(out.Bytes(), &o)
	if o.HookSpecificOutput.PermissionDecision != "deny" {
		t.Fatalf("输出不是 deny：%s", out.String())
	}
	return o.HookSpecificOutput.PermissionDecisionReason
}

// 隔离 HOME：宿主目录按它算。
func isolateHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	return home
}

func writeInput(transcript, file string) map[string]any {
	return map[string]any{"session_id": "s", "transcript_path": transcript, "tool_name": "Write", "tool_input": map[string]any{"file_path": file, "content": "x"}}
}

// 答案表 1–6 开跑前固定。回放时 file_path 换成不存在的同名路径。
func TestCreateHookClaude(t *testing.T) {
	home := isolateHome(t)
	gone := func(name string) string { return filepath.Join(t.TempDir(), "gone", name) }
	a151 := cutTranscript(t, "create-claude-a.jsonl", 151)

	// 1. 样本 b 截第 1–5528 行，第 5529 行 Write export.py。此前只有 ToolSearch（第 886、915、4105、4578 行），不是联网查询。
	r := preTool(t, writeInput(cutTranscript(t, "create-claude-b.jsonl", 5528), gone("export.py")))
	if !strings.Contains(r, "export.py") || !strings.Contains(r, "本会话没有联网查询") || strings.Contains(r, "select:") {
		t.Errorf("1 样本 b 该拦，列 0 条查询：%q", r)
	}

	// 2. 样本 a 截第 1–151 行，第 152 行 Write unit_cost.py。只列第 148 行一条查询，第 145 行 ToolSearch 不列。
	r = preTool(t, writeInput(a151, gone("unit_cost.py")))
	if !strings.Contains(r, "unit_cost.py") || strings.Count(r, "\n- ") != 1 || !strings.Contains(r, "\n- https://example.com/docs/pricing\n") {
		t.Errorf("2 样本 a 该拦，恰好列 1 条查询：%q", r)
	}

	// 3. 同轮第二个新文件：截第 1–165 行，第 166 行 Write build_deck.js；第 154 行 create 在同一轮。
	if r := preTool(t, writeInput(cutTranscript(t, "create-claude-a.jsonl", 165), gone("build_deck.js"))); r != "" {
		t.Errorf("3 同轮第二个新文件该放：%q", r)
	}
	// 同轮被本钩子拒过一次，再试也放。
	denied := cutTranscript(t, "create-claude-a.jsonl", 151)
	f, _ := os.OpenFile(denied, os.O_APPEND|os.O_WRONLY, 0)
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "x"}}}, "toolUseResult": "Error: PreToolUse:Write hook error: " + createReason("unit_cost.py", nil)})
	f.Write(append(line, '\n'))
	f.Close()
	if r := preTool(t, writeInput(denied, gone("unit_cost.py"))); r != "" {
		t.Errorf("3 被拒过后重试该放：%q", r)
	}

	// 4. 宿主目录：截第 1–64 行，第 65 行 Write 记忆文件。同一截点写项目里的新文件要拦，证明放行来自宿主目录判据。
	a64 := cutTranscript(t, "create-claude-a.jsonl", 64)
	if r := preTool(t, writeInput(a64, filepath.Join(home, ".claude", "projects", "C--work-project", "memory", "project.md"))); r != "" {
		t.Errorf("4 宿主目录该放：%q", r)
	}
	if r := preTool(t, writeInput(a64, gone("a.md"))); r == "" {
		t.Error("4 对照：同一截点写项目文件该拦")
	}

	// 5. 子代理的 Write 带 agent_id。用会被拦的截点。
	in := writeInput(a151, gone("notes.md"))
	in["agent_id"], in["agent_type"] = "ad999ba047b903fab", "general-purpose"
	if r := preTool(t, in); r != "" {
		t.Errorf("5 子代理该放：%q", r)
	}

	// 6. Write 已存在的文件、Edit：放行。
	exist := filepath.Join(t.TempDir(), "unit_cost.py")
	os.WriteFile(exist, []byte("x"), 0o666)
	if r := preTool(t, writeInput(a151, exist)); r != "" {
		t.Errorf("6 已存在的文件该放：%q", r)
	}
	edit := writeInput(a151, gone("unit_cost.py"))
	edit["tool_name"] = "Edit"
	if r := preTool(t, edit); r != "" {
		t.Errorf("6 Edit 该放：%q", r)
	}
}

// Codex 一侧：rollout 取自临时 CODEX_HOME 里 codex exec 0.172 的真实记录（本地假模型，钩子未信任没运行）。
// 钩子输入的形状（tool_name=apply_patch，tool_input.command 是补丁全文）是二手来源，没抓到真实输入：答案表 7 不计分。
func TestCreateHookCodex(t *testing.T) {
	isolateHome(t)
	in := func(transcript, patch string) map[string]any {
		return map[string]any{"session_id": "s", "transcript_path": transcript, "cwd": t.TempDir(), "tool_name": "apply_patch", "tool_input": map[string]any{"command": patch}}
	}
	add := "*** Begin Patch\n*** Add File: hello.txt\n+hi\n*** End Patch\n"
	update := "*** Begin Patch\n*** Update File: keep.txt\n@@\n-old\n+new\n*** End Patch\n"
	lines := strings.SplitAfter(readFile(t, "testdata/create-codex-fixture.jsonl"), "\n")
	before := filepath.Join(t.TempDir(), "before.jsonl") // 只留用户消息和调用：FileChange 还没完成
	os.WriteFile(before, []byte(lines[0]+lines[1]), 0o666)
	if r := preTool(t, in(before, add)); !strings.Contains(r, "hello.txt") || !strings.Contains(r, "本会话没有联网查询") {
		t.Errorf("Add File 该拦：%q", r)
	}
	if r := preTool(t, in(before, update)); r != "" {
		t.Errorf("Update File 该放：%q", r)
	}
	// 被拒的记录形状没在真实 Codex 上核过：rollout 里认不出拒绝时，同一轮重试也要放行，不然 Codex 这一轮建不了文件
	if r := preTool(t, in(before, add)); r != "" {
		t.Errorf("同轮拒过一次，重试该放：%q", r)
	}
	// A20e：只收主会话转话的子会话，本轮起点是转话那行。去掉 opensRound 里的 relayed → 红。
	// 上一轮已新建过文件，主会话再转来一条，是新一轮，新建要再拦一次。
	relayed := filepath.Join(t.TempDir(), "relayed.jsonl")
	relay := func(s string) string { return codexRelay("response_item", "send_message_to_thread", s, "user: "+s) + "\n" }
	os.WriteFile(relayed, []byte(relay("第一件")+strings.Join(lines[1:], "")+relay("第二件")+lines[1]), 0o666)
	rin := in(relayed, strings.Replace(add, "hello.txt", "third.txt", 1))
	rin["session_id"] = "relayed"
	if r := preTool(t, rin); !strings.Contains(r, "third.txt") {
		t.Errorf("主会话转来新一轮后 Add File 该拦：%q", r)
	}
	after := filepath.Join(t.TempDir(), "after.jsonl")
	os.WriteFile(after, []byte(readFile(t, "testdata/create-codex-fixture.jsonl")), 0o666)
	if r := preTool(t, in(after, strings.Replace(add, "hello.txt", "second.txt", 1))); r != "" {
		t.Errorf("同轮已新建过，该放：%q", r)
	}
}
