package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 会话记录样本（testdata/create-claude-*.jsonl）截到第 n 行，写成会话记录。样本保留真实记录的结构，行号（_line）、编号、时间和文字都是编的。
func cutTranscript(t *testing.T, name string, n int) string {
	t.Helper()
	var b bytes.Buffer
	sc := bufio.NewScanner(strings.NewReader(readFile(t, "testdata/"+name)))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l struct {
			Line int `json:"_line"`
		}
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
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, ".agent-hub"))
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	return home
}

func writeInput(transcript, file string) map[string]any {
	return map[string]any{"session_id": "s", "transcript_path": transcript, "tool_name": "Write", "tool_input": map[string]any{"file_path": file, "content": "x"}}
}

// 答案表 1–6 开跑前固定。file_path 用不存在的路径。
func TestCreateHookClaude(t *testing.T) {
	home := isolateHome(t)
	gone := func(name string) string { return filepath.Join(t.TempDir(), "gone", name) }
	a77 := cutTranscript(t, "create-claude-a.jsonl", 77)

	// 1. 样本 b 全部 1522 行，接着 Write stock.py。此前只有 4 次 ToolSearch，不是联网查询。
	r := preTool(t, writeInput(cutTranscript(t, "create-claude-b.jsonl", 1522), gone("stock.py")))
	if !strings.Contains(r, "stock.py") || !strings.Contains(r, "主会话没有联网查询") || strings.Contains(r, "select:") {
		t.Errorf("1 样本 b 该拦，列 0 条查询：%q", r)
	}

	// 2. 样本 a 截第 1–77 行，接着 Write monthly.py。只列第 75 行一条查询，第 73 行 ToolSearch 不列。
	r = preTool(t, writeInput(a77, gone("monthly.py")))
	if !strings.Contains(r, "monthly.py") || strings.Count(r, "\n- ") != 1 || !strings.Contains(r, "\n- https://example.com/docs/pricing\n") {
		t.Errorf("2 样本 a 该拦，恰好列 1 条查询：%q", r)
	}

	// 3. 同轮第二个新文件：样本 a 全部 88 行，接着 Write menu.js；第 80 行 create 在同一轮。
	if r := preTool(t, writeInput(cutTranscript(t, "create-claude-a.jsonl", 88), gone("menu.js"))); r != "" {
		t.Errorf("3 同轮第二个新文件该放：%q", r)
	}
	// 同轮被拒过：什么都没说就重试，再拦一次；说过、查过或拦过两次就放。
	// 说过、查过就放，是有意的：拒绝文字自己写着"先在答复里写出……再写文件"。照做仍拦，会话就写不成文件。
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "x"}}}, "toolUseResult": "Error: PreToolUse:Write hook error: " + createReason("claude", "monthly.py", nil)})
	refused := string(line) + "\n"
	said := `{"type":"assistant","message":{"content":[{"type":"text","text":"给仓库看的盘点表"}]}}` + "\n"
	aside := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"给仓库看的盘点表","signature":"` + base64.StdEncoding.EncodeToString([]byte("\x42\x09narration\x12\x01\x01")) + `"}]}}` + "\n"
	thought := strings.Replace(aside, base64.StdEncoding.EncodeToString([]byte("\x42\x09narration\x12\x01\x01")), "Eq==", 1)
	searched := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"WebSearch","input":{"query":"stock table template"}}]}}` + "\n"
	// 派过调查代理：交回了才放
	const scout = "ab12cd34ef56ab78c"
	sent := `{"type":"user","timestamp":"2026-01-05T10:00:00Z","message":{"content":[{"type":"tool_result","content":"ok"}]},"toolUseResult":{"isAsync":true,"agentId":"` + scout + `","prompt":"做盘点表"}}` + "\n"
	back := `{"type":"user","timestamp":"2026-01-05T10:02:00Z","message":{"content":"<task-notification>\n<task-id>` + scout + `</task-id>\n<status>completed</status>\n</task-notification>"},"origin":{"kind":"task-notification"}}` + "\n"
	for _, c := range []struct {
		name, after string
		blocked     bool
	}{
		{"没说没查就重试", refused, true},
		{"拦过两次", refused + refused, false},
		{"说了再试", refused + said, false},
		{"说完接着做事，宿主存成短句", refused + aside, false},
		{"只在心里想过", refused + thought, true},
		{"查了再试", refused + searched, false},
		{"调查代理还没交回", sent, true},
		{"调查代理交回了", sent + back, false},
	} {
		tr := cutTranscript(t, "create-claude-a.jsonl", 77)
		sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
		os.MkdirAll(sub, 0o777)
		os.WriteFile(filepath.Join(sub, "agent-"+scout+".meta.json"), []byte(`{"agentType":"agent-hub:mounter"}`), 0o666)
		os.WriteFile(filepath.Join(sub, "agent-"+scout+".jsonl"), []byte(`{"type":"assistant","timestamp":"2026-01-05T10:01:00Z","message":{"content":[{"type":"text","text":"做成一页表"}]}}`+"\n"), 0o666)
		f, _ := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString(c.after)
		f.Close()
		if r := preTool(t, writeInput(tr, gone("monthly.py"))); (r != "") != c.blocked {
			t.Errorf("3 %s：拦=%v，应为 %v", c.name, r != "", c.blocked)
		}
	}

	// 4. 宿主目录：截第 1–20 行，接着 Write 记忆文件。同一截点写项目里的新文件要拦，证明放行来自宿主目录判据。
	a20 := cutTranscript(t, "create-claude-a.jsonl", 20)
	if r := preTool(t, writeInput(a20, filepath.Join(home, ".claude", "projects", "C--work-project", "memory", "project.md"))); r != "" {
		t.Errorf("4 宿主目录该放：%q", r)
	}
	if r := preTool(t, writeInput(a20, gone("a.md"))); r == "" {
		t.Error("4 对照：同一截点写项目文件该拦")
	}

	// 5. 子代理的 Write 带 agent_id。用会被拦的截点。
	in := writeInput(a77, gone("notes.md"))
	in["agent_id"], in["agent_type"] = "a0000000000000002", "general-purpose"
	if r := preTool(t, in); r != "" {
		t.Errorf("5 子代理该放：%q", r)
	}

	// 6. Write 已存在的文件、Edit：放行。
	exist := filepath.Join(t.TempDir(), "monthly.py")
	os.WriteFile(exist, []byte("x"), 0o666)
	if r := preTool(t, writeInput(a77, exist)); r != "" {
		t.Errorf("6 已存在的文件该放：%q", r)
	}
	edit := writeInput(a77, gone("monthly.py"))
	edit["tool_name"] = "Edit"
	if r := preTool(t, edit); r != "" {
		t.Errorf("6 Edit 该放：%q", r)
	}
}

// Codex 一侧：rollout 照 codex exec 0.172 的真实记录写（本地假模型，钩子未信任没运行），编号和时间是编的。
// 钩子输入的形状（tool_name=apply_patch，tool_input.command 是补丁全文）是二手来源，没抓到真实输入，这一项不计分。
func TestCreateHookCodex(t *testing.T) {
	isolateHome(t)
	in := func(transcript, patch string) map[string]any {
		return map[string]any{"session_id": "s", "transcript_path": transcript, "cwd": t.TempDir(), "tool_name": "apply_patch", "tool_input": map[string]any{"command": patch}}
	}
	add := "*** Begin Patch\n*** Add File: hello.txt\n+hi\n*** End Patch\n"
	update := "*** Begin Patch\n*** Update File: keep.txt\n@@\n-old\n+new\n*** End Patch\n"
	lines := strings.SplitAfter(readFile(t, "testdata/create-codex-fixture.jsonl"), "\n")
	before := filepath.Join(t.TempDir(), "before.jsonl") // 只留用户消息和调用：FileChange 还没完成
	// 截取样本缺 session_meta。补回命令行来源，不沿用其他测试的目标确认状态。
	meta := `{"type":"session_meta","payload":{"originator":"codex_exec"}}` + "\n"
	os.WriteFile(before, []byte(meta+lines[0]+lines[1]), 0o666)
	if r := preTool(t, in(before, add)); !strings.Contains(r, "hello.txt") || !strings.Contains(r, "主会话没有联网查询") || !strings.Contains(r, "再联网查") || strings.Contains(r, "先派") {
		t.Errorf("Add File 该拦，并直接叫它联网查：%q", r)
	}
	if r := preTool(t, in(before, update)); r != "" {
		t.Errorf("Update File 该放：%q", r)
	}
	// 被拒的记录形状没在真实 Codex 上核过：rollout 里认不出拒绝时，同一轮重试也要放行，不然 Codex 这一轮建不了文件
	// 只拦一次是有意的：改成等调查代理交回才放行，联网查过的、代理失败或中断的都写不了文件
	if r := preTool(t, in(before, add)); r != "" {
		t.Errorf("同轮拒过一次，重试该放：%q", r)
	}
	// A20e：只收主会话转话的子会话，本轮起点是转话那行。去掉 opensRound 里的 relayed → 红。
	// 上一轮已新建过文件，主会话再转来一条，是新一轮，新建要再拦一次。
	relayed := filepath.Join(t.TempDir(), "relayed.jsonl")
	relay := func(s string) string {
		return codexRelay("response_item", "send_message_to_thread", s, "user: "+s) + "\n"
	}
	os.WriteFile(relayed, []byte(meta+relay("第一件")+strings.Join(lines[1:], "")+relay("第二件")+lines[1]), 0o666)
	rin := in(relayed, strings.Replace(add, "hello.txt", "third.txt", 1))
	rin["session_id"] = "relayed"
	if r := preTool(t, rin); !strings.Contains(r, "third.txt") {
		t.Errorf("主会话转来新一轮后 Add File 该拦：%q", r)
	}
	after := filepath.Join(t.TempDir(), "after.jsonl")
	os.WriteFile(after, []byte(meta+readFile(t, "testdata/create-codex-fixture.jsonl")), 0o666)
	if r := preTool(t, in(after, strings.Replace(add, "hello.txt", "second.txt", 1))); r != "" {
		t.Errorf("同轮已新建过，该放：%q", r)
	}
}

// 会话自己的临时文件不拦，写过它也不顶替成品那一次。
func TestCreateHookIgnoresScratch(t *testing.T) {
	isolateHome(t)
	tmp := t.TempDir() // 在系统临时目录里
	cwd := filepath.Join(tmp, "shop")
	os.MkdirAll(cwd, 0o777)
	ask := goalLines(goalUser("做一张开业海报"), goalSays("本会话目标：做一张开业海报。对吗？"), goalUser("对"))
	note := filepath.Join(tmp, "scratch", "note.md")
	wrote, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]string{"type": "tool_result", "content": "ok"}}}, "toolUseResult": map[string]string{"type": "create", "filePath": note}})
	tr := filepath.Join(tmp, "t.jsonl")
	os.WriteFile(tr, []byte(ask+string(wrote)+"\n"), 0o666)
	for file, want := range map[string]bool{filepath.Join(tmp, "scratch", "sum.md"): false, filepath.Join(cwd, "poster.html"): true} {
		in := writeInput(tr, file)
		in["cwd"] = cwd
		if got := preTool(t, in); (got != "") != want || want && !strings.HasPrefix(got, createMark) {
			t.Errorf("%s：应拦=%v，实际 %q", file, want, got)
		}
	}
}

// 命令行用 cat 写出的新文件同样先拦一次；草稿、已有文件、程序输出和算不出路径的不拦。
func TestCreateHookShell(t *testing.T) {
	isolateHome(t)
	tmp := t.TempDir()
	cwd, scratch := filepath.Join(tmp, "shop"), filepath.ToSlash(filepath.Join(tmp, "scratch"))
	os.MkdirAll(filepath.Join(cwd, "src"), 0o777)
	os.WriteFile(filepath.Join(cwd, "menu.md"), []byte("x"), 0o666)
	tr := filepath.Join(tmp, "t.jsonl")
	os.WriteFile(tr, []byte(goalLines(goalUser("做一个点单页"), goalSays("本会话目标：做一个点单页。对吗？"), goalUser("对"))), 0o666)
	run := func(cmd string) string {
		return preTool(t, map[string]any{"session_id": "s", "transcript_path": tr, "cwd": cwd, "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
	}
	for cmd, want := range map[string]string{
		"cat <<'DOC'\ncat > example.sh\nDOC":                                                 "",
		"cat > menu.md <<'DOC'\ncat > recipe.txt\nDOC":                                       "",
		"cat <<-EOF\n\tcd src\n\tEOF\ncat > menu.md":                                         "",
		"cat <<\"DOC\"\ncat > example.sh\nDOC\ncat > install.sh":                             "install.sh",
		"cat <<'DOC' > guide.md\ncat > sample.txt\nDOC":                                      "guide.md",
		"cat <<'DOC' | sh\ncat > install.sh\nDOC":                                            "install.sh",
		"cat <<'DOC'|bash\ncat > lecture.md\nDOC":                                            "lecture.md",
		"sh <<'DOC'\ncat > install.sh\nDOC":                                                  "install.sh",
		"cat > order.html <<'EOF'\n<html>\nEOF":                                              "order.html",
		"cat <<EOF > order.html\n<html>\nEOF":                                                "order.html",
		"cd src && cat > 'order page.js' <<EOF\nx\nEOF":                                      filepath.Join("src", "order page.js"),
		"S=" + scratch + "; cat $S/a.js \"$S/b.js\" > order.js":                              "order.js",
		"S=" + scratch + "\ncat > $S/a.py <<EOF\nS=sys.argv[1]\nEOF\ncat > lease.md <<EOF\n": "lease.md",
		"S=" + scratch + "; cat > $S/a.py <<'E'\nS=sys.argv[1]\nE\ncat > $S/b.py <<'E'\nE":   "",
		"cd " + scratch + " && cat > a.py <<EOF\nx\nEOF":                                     "",
		"cat > menu.md <<EOF\nx\nEOF":                                                        "",
		"cat >> log.md <<EOF\nx\nEOF":                                                        "",
		"cat menu.md 2>/dev/null; cat a.txt > /dev/null":                                     "",
		"python - <<EOF > out.txt\nprint(1)\nEOF":                                            "",
		"cat > $OUT/a.md <<EOF\nx\nEOF":                                                      "",
		"cat > \"$(pwd)/a.md\" <<EOF\nx\nEOF":                                                "",
		"git cat-file -p HEAD:a.txt > old.txt; grep cat a.txt > found.txt":                   "",
		"python run.py $(cat args.txt) > result.txt":                                         "",
		"git commit -m '写明 cat > 文件 这种写法'":                                                   "",
		"node -e \"cats.forEach(cat => console.log(cat))\"":                                  "",
		"cat > menu.md <<EOF\n<td class=\"cat\">Drinks</td>\nEOF":                            "",
		"if true; then cat a.txt > sum.md; fi":                                               "sum.md",
		"grep -n 'x' menu.md > found.txt":                                                    "",
	} {
		got := run(cmd)
		if (got != "") != (want != "") || want != "" && (!strings.HasPrefix(got, createMark) || !strings.Contains(got, want)) {
			t.Errorf("%q：应拦 %q，得到 %q", cmd, want, got)
		}
	}
}
