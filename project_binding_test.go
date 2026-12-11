package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func bindingHook(t *testing.T, cwd, sid, child, prompt string) (string, error) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"cwd": cwd, "session_id": sid, "agent_id": child, "prompt": prompt})
	root, _, err := hookRoot(bytes.NewReader(raw), "", true)
	return root, err
}

func TestProjectBindingIgnoresChatAndLegacyMap(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "agent-hub")
	mustRun(t, root, "init")
	outside := t.TempDir()
	os.MkdirAll(filepath.Join(hubHome(), "sessions"), 0777)
	os.WriteFile(filepath.Join(hubHome(), "sessions", "chat"), []byte(root), 0666)
	for _, prompt := range []string{"使用插件 **`agent-hub@agent-hub`** 管理本项目。", "引用：继续做 agent-hub 项目。现在不要做它。", "不要关联 agent-hub"} {
		if got, err := bindingHook(t, outside, "chat", "", prompt); err == nil || got != "" {
			t.Fatalf("聊天文字或旧映射误关联：%q %v", got, err)
		}
		var out strings.Builder
		raw, _ := json.Marshal(map[string]string{"cwd": outside, "session_id": "chat", "prompt": prompt})
		if err := promptSubmitFor(bytes.NewReader(raw), outside, &out, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "未关联项目") || strings.Contains(out.String(), root) || !strings.Contains(out.String(), "use --session 'chat'") {
			t.Fatal(out.String())
		}
	}
}

func TestProjectBindingExplicitUseAndWorkspace(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	t.Setenv("CODEX_THREAD_ID", "parent")
	a, b, outside := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b"), t.TempDir()
	mustRun(t, a, "init")
	mustRun(t, b, "init")
	for _, tc := range [][2]string{{a, a}, {filepath.Join(a, "sub"), a}, {b, b}} {
		if got, err := bindingHook(t, tc[0], "local", "", ""); err != nil || got != tc[1] {
			t.Fatalf("cwd %s: %s %v", tc[0], got, err)
		}
	}
	bindingHook(t, outside, "parent", "", "")
	// exec 的 workdir 不能改变宿主记录的工作区。
	out := mustRun(t, a, "use", b)
	if !strings.Contains(out, b) {
		t.Fatal(out)
	}
	if got, err := bindingHook(t, outside, "parent", "", ""); err != nil || got != b {
		t.Fatalf("恢复选择: %s %v", got, err)
	}
	if got, err := bindingHook(t, outside, "parent", "child", ""); err != nil || got != b {
		t.Fatalf("子代理继承: %s %v", got, err)
	}
	mustRun(t, a, "use", "--session", "child", a)
	if got, _ := bindingHook(t, outside, "parent", "child", ""); got != a {
		t.Fatal(got)
	}
	if got, _ := bindingHook(t, outside, "parent", "", ""); got != b {
		t.Fatal("子代理污染父关联", got)
	}
	if got, err := bindingHook(t, t.TempDir(), "parent", "foreign-child", ""); err == nil || got != "" {
		t.Fatalf("跨工作区继承: %s %v", got, err)
	}
	if got, err := bindingHook(t, a, "parent", "", ""); err != nil || got != a {
		t.Fatalf("换cwd仍沿用选择: %s %v", got, err)
	}
	if got, err := bindingHook(t, outside, "parent", "", ""); err == nil || got != "" {
		t.Fatalf("旧选择复活: %s %v", got, err)
	}
}

func TestBindingStorageErrorsVisible(t *testing.T) {
	for _, mode := range []string{"malformed", "unwritable"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			outside := t.TempDir()
			if mode == "malformed" {
				os.MkdirAll(filepath.Dir(bindingFile("broken")), 0777)
				os.WriteFile(bindingFile("broken"), []byte("{"), 0666)
			} else {
				os.WriteFile(filepath.Join(hubHome(), "sessions"), []byte("not a directory"), 0666)
			}
			raw, _ := json.Marshal(map[string]string{"session_id": "broken", "cwd": outside})
			for _, hook := range []func(io.Reader, string, io.Writer) error{sessionStart, promptSubmit, toolBatch} {
				if err := hook(bytes.NewReader(raw), outside, io.Discard); err == nil {
					t.Fatal("关联状态错误被吞掉")
				}
			}
			for _, event := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse"} {
				if err := codexHook(event, bytes.NewReader(raw), outside, io.Discard); err == nil {
					t.Fatalf("%s吞掉状态错误", event)
				}
			}
		})
	}
}

func TestBindingNearestProjectNotStoredAsExplicitSelection(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	root := t.TempDir()
	mustRun(t, root, "init")
	nested := filepath.Join(root, "nested")
	os.MkdirAll(nested, 0777)
	if got, _ := bindingHook(t, nested, "nearest", "", ""); got != root {
		t.Fatal(got)
	}
	mustRun(t, nested, "init")
	if got, _ := bindingHook(t, nested, "nearest", "", ""); got != nested {
		t.Fatal("新近项目被旧自动关联盖住", got)
	}
}

func TestProjectUseRejectsAmbiguousAndMissingHost(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	t.Setenv("CODEX_THREAD_ID", "session")
	a, b, outside := filepath.Join(t.TempDir(), "same"), filepath.Join(t.TempDir(), "same"), t.TempDir()
	mustRun(t, a, "init")
	mustRun(t, b, "init")
	if err := run([]string{"use", a}, outside, io.Discard); err == nil {
		t.Fatal("没有宿主工作区却写了关联")
	}
	bindingHook(t, outside, "session", "", "")
	if err := run([]string{"use", "same"}, outside, io.Discard); err == nil || !strings.Contains(err.Error(), "歧义") {
		t.Fatal(err)
	}
	mustRun(t, outside, "use", a)
	os.RemoveAll(filepath.Join(a, ".agent"))
	if got, err := bindingHook(t, outside, "session", "", ""); err == nil || got != "" {
		t.Fatalf("失效root仍加载: %s %v", got, err)
	}
}

// 只有宿主生命周期事件按 cwd 记录或改写工作区（A24c、A19c 第 9 条）。工具事件和 Claude 的用户消息带的 cwd
// 可能是工具临时目录或 cd 后的目录：不改记录、不清明确选择；没有记录时不登记、不从 cwd 发现项目。
func TestProjectRootOnlyLifecycleChangesWorkspace(t *testing.T) {
	codex := func(event string) func(io.Reader, string, io.Writer) error {
		return func(in io.Reader, cwd string, out io.Writer) error { return codexHook(event, in, cwd, out) }
	}
	for _, tc := range []struct {
		name      string
		hook      func(io.Reader, string, io.Writer) error
		lifecycle bool
	}{
		{"Claude 会话开始", sessionStart, true},
		{"Claude 用户消息", promptSubmit, false},
		{"Claude 工具批", toolBatch, false},
		{"Codex SessionStart", codex("SessionStart"), true},
		{"Codex UserPromptSubmit", codex("UserPromptSubmit"), true},
		{"Codex PostToolUse", codex("PostToolUse"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := isolateReview(t)
			host, selected, other := filepath.Join(home, "host"), filepath.Join(home, "selected"), filepath.Join(home, "other")
			os.MkdirAll(host, 0o777)
			mustRun(t, selected, "init")
			mustRun(t, other, "init")
			if err := saveBinding("owner", projectBinding{Workspace: host, Root: selected}); err != nil {
				t.Fatal(err)
			}
			for _, sid := range []string{"owner", "fresh"} {
				if err := tc.hook(strings.NewReader(jsonBody(map[string]string{"cwd": other, "session_id": sid})), other, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			owner, err := readBinding("owner")
			fresh, _ := readBinding("fresh")
			want, wantFresh := projectBinding{Workspace: host, Root: selected}, projectBinding{}
			if tc.lifecycle {
				want, wantFresh = projectBinding{Workspace: other}, projectBinding{Workspace: other}
			}
			if err != nil || owner != want || fresh != wantFresh {
				t.Fatalf("记录的工作区：owner=%+v fresh=%+v %v，应为 %+v、%+v", owner, fresh, err, want, wantFresh)
			}
		})
	}
}
