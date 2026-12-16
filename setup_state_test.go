package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupTestPreset(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "预设.md")
	if err := os.WriteFile(p, []byte("# 预设\n规则\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	read := setupPreset
	setupPreset = func() ([]byte, error) { return os.ReadFile(p) }
	t.Cleanup(func() { setupPreset = read })
	return p
}

func TestSetupStatePerTool(t *testing.T) {
	presetPath := setupTestPreset(t)
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	paths := globalPaths()
	put := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"setup-state", "--record"}, home, &out); err == nil {
		t.Fatal("记录审计必须指明工具")
	}
	if err := run([]string{"setup-state", "--record", "claude"}, home, &out); err != nil {
		t.Fatal(err)
	}
	if !setupAudited("claude") || setupAudited("codex") {
		t.Fatal("空规则只记录指定工具")
	}
	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
		t.Fatal("不为审计状态创建规则文件")
	}
	put(paths[0], "# 用户规则\n拒绝新增预设，也可以完成审计。\n")
	if err := setupState("claude", &out); err != nil {
		t.Fatal(err)
	}
	if !setupAudited("claude") || setupAudited("codex") {
		t.Fatal("单端审计状态错误")
	}
	put(paths[1], "# 用户规则\n<!-- agent-hub 预设规则 -->\n另一端的标记不能证明本端已审。\n")
	if setupAudited("codex") {
		t.Fatal("后装工具未审计却被标为完成")
	}
	if err := setupState("codex", &out); err != nil {
		t.Fatal(err)
	}
	if !setupAudited("codex") {
		t.Fatal("审计未保存")
	}
	put(paths[0], "# 用户规则\n改动需要重新审计。\n")
	if setupAudited("claude") || !setupAudited("codex") {
		t.Fatal("一端变更影响另一端")
	}
	before, _ := os.ReadFile(paths[1])
	put(paths[1], string(before)+"\n"+codexHead+"\n自动生成的入口。\n")
	if !setupAudited("codex") {
		t.Fatal("自动生成段不属于通用规则审计")
	}
	after, _ := os.ReadFile(paths[1])
	if !bytes.HasPrefix(after, bytes.TrimRight(before, "\r\n")) {
		t.Fatal("用户原文被改")
	}
	put(paths[1], string(before)+"\n"+codexHead+"\n更新后的自动入口。\n")
	if !setupAudited("codex") {
		t.Fatal("重复安装不应让审计失效")
	}
	preset, _ := os.ReadFile(presetPath)
	put(presetPath, string(preset)+"\n新增预设")
	if setupAudited("codex") {
		t.Fatal("预设改变仍沿用旧审计")
	}
	put(presetPath, string(preset))
	if !setupAudited("codex") {
		t.Fatal("对照预设还原后应仍有效")
	}
	if err := os.Remove(presetPath); err != nil {
		t.Fatal(err)
	}
	if setupAudited("codex") {
		t.Fatal("缺少预设不能当已审计")
	}
	if err := setupState("codex", &out); err == nil {
		t.Fatal("缺少预设不能记录审计")
	}
	put(presetPath, string(preset))
	put(filepath.Join(hubHome(), "setup.json"), "{损坏")
	if setupAudited("codex") {
		t.Fatal("损坏状态不能静默当已审")
	}
	out.Reset()
	if err := setupState("", &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "需审计") != 2 {
		t.Fatal(out.String())
	}
}

func TestSetupHookUsesOwnTool(t *testing.T) {
	setupTestPreset(t)
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	paths := globalPaths()
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# 规则\n已审内容\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	for _, tool := range []string{"claude", "codex"} {
		if err := setupState(tool, &out); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(paths[0], []byte("# Claude改动\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	for _, project := range []bool{false, true} {
		dir := t.TempDir()
		if project {
			mustRun(t, dir, "init")
		}
		raw := jsonBody(map[string]string{"cwd": dir, "session_id": "test"})
		out.Reset()
		if err := sessionStart(strings.NewReader(raw), dir, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), setupNotice) || strings.Contains(out.String(), setupAsk) {
			t.Fatal("Claude 审计过、规则变了，应只提示用户")
		}
		out.Reset()
		compact := jsonBody(map[string]string{"cwd": dir, "session_id": "test", "source": "compact"})
		if err := sessionStart(strings.NewReader(compact), dir, &out); err != nil || strings.Contains(out.String(), setupNotice) {
			t.Fatal("压缩上下文后不该再提示一次：", err)
		}
		out.Reset()
		if err := run([]string{"hook", "session-start", "claude"}, dir, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), setupNotice) {
			t.Fatal("手动Claude入口必须查询Claude审计")
		}
		out.Reset()
		if err := run([]string{"hook", "session-start", "codex"}, dir, &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), setupAsk) || strings.Contains(out.String(), setupNotice) {
			t.Fatal("手动Codex入口不受Claude审计影响")
		}
		out.Reset()
		if err := codexHook("SessionStart", strings.NewReader(raw), dir, &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), setupAsk) || strings.Contains(out.String(), setupNotice) {
			t.Fatal("Codex 不应受Claude变更影响")
		}
	}
}

// 审计过、预设变了：两端会话开始只提示用户，不叫会话开审；没有记录时仍要求先审计（A22b2）。
func TestSetupNoticeAfterPresetChange(t *testing.T) {
	presetPath := setupTestPreset(t)
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	for _, p := range globalPaths() {
		os.MkdirAll(filepath.Dir(p), 0o777)
		os.WriteFile(p, []byte("# 规则\n已审内容\n"), 0o666)
	}
	dir := t.TempDir()
	mustRun(t, dir, "init")
	raw := jsonBody(map[string]string{"cwd": dir, "session_id": "test"})
	starts := func() map[string]string {
		got := map[string]string{}
		var b bytes.Buffer
		if err := sessionStart(strings.NewReader(raw), dir, &b); err != nil {
			t.Fatal(err)
		}
		got["claude"] = b.String()
		b.Reset()
		if err := codexHook("SessionStart", strings.NewReader(raw), dir, &b); err != nil {
			t.Fatal(err)
		}
		got["codex"] = b.String()
		return got
	}
	check := func(when, want string) {
		t.Helper()
		for tool, s := range starts() {
			ask, notice := strings.Contains(s, setupAsk), strings.Contains(s, setupNotice)
			if ask != (want == "ask") || notice != (want == "notice") {
				t.Fatalf("%s，%s：要 %s，得到 ask=%v notice=%v", when, tool, want, ask, notice)
			}
		}
	}
	check("从没审计", "ask")
	var out bytes.Buffer
	for _, tool := range []string{"claude", "codex"} {
		if err := setupState(tool, &out); err != nil {
			t.Fatal(err)
		}
	}
	check("已审计", "none")
	os.WriteFile(presetPath, []byte("# 预设\n规则\n新规则\n"), 0o666)
	event := func(sid, source string) string {
		return jsonBody(map[string]string{"cwd": dir, "session_id": sid, "source": source})
	}
	raw = event("test", "startup")
	check("审计后预设变了", "notice")
	raw = event("test", "resume")
	check("恢复同一会话不重复提醒", "none")
	if err := os.WriteFile(presetPath, []byte("# 再次变更\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	raw = event("test", "compact")
	check("压缩时不打断", "none")
	raw = event("test", "resume")
	check("压缩未消费新的变化", "notice")
	check("再次恢复不重复提醒", "none")
	raw = event("another", "resume")
	check("其他会话仍提醒", "notice")
}

func TestManualStartPlatformInjection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	project := t.TempDir()
	mustRun(t, project, "init")
	if err := os.WriteFile(filepath.Join(project, ".agent", "goal.md"), []byte(strings.Repeat("目标", injectMax)), 0o666); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"claude", "codex"} {
		var out bytes.Buffer
		if err := run([]string{"hook", "session-start", tool}, project, &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "警告：本次输出") != (tool == "claude") {
			t.Fatalf("手动%s注入协议错误", tool)
		}
	}
}
