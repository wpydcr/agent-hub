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
	for _, prompt := range []string{"用插件 **`agent-hub@agent-hub`** 记一下库存表的改动。", "引用：接着改 agent-hub 项目。今天先不改。", "别关联 agent-hub"} {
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
	// 明确选择以会话 id 为准（A20a3c1）：子代理在别的目录也按父会话继承，父换 cwd（哪怕进了另一个项目）也不清掉。
	if got, err := bindingHook(t, t.TempDir(), "parent", "other-child", ""); err != nil || got != b {
		t.Fatalf("别的目录的子代理没继承: %s %v", got, err)
	}
	if got, err := bindingHook(t, a, "parent", "", ""); err != nil || got != b {
		t.Fatalf("换进另一个项目丢了明确选择: %s %v", got, err)
	}
	// 没 use 过的会话仍按 cwd 最近的 .agent/（A20a3）。
	if got, err := bindingHook(t, a, "never-used", "", ""); err != nil || got != a {
		t.Fatalf("未选择的会话: %s %v", got, err)
	}
	if got, err := bindingHook(t, outside, "never-used", "", ""); err == nil || got != "" {
		t.Fatalf("未选择的会话离开项目仍关联: %s %v", got, err)
	}
}

// A20a3c1：Codex Desktop 会改同一线程的 cwd。用户 use 过的项目在之后的生命周期事件、新开的子代理里都还在。
// 主线程用 codexDirectParentID：codexDeepTranscript 的子代理以它为直接父。
func TestCodexExplicitProjectSurvivesWorkspaceChange(t *testing.T) {
	home := isolateReview(t)
	main := codexDirectParentID
	first, second, selected, other := filepath.Join(home, "first"), filepath.Join(home, "second"), filepath.Join(home, "selected"), filepath.Join(home, "other")
	os.MkdirAll(first, 0o777)
	os.MkdirAll(second, 0o777)
	for _, p := range []string{selected, other} { // 目标首行带标记，每条消息提醒里也认得出是哪个项目
		mustRun(t, p, "init")
		os.WriteFile(filepath.Join(p, ".agent", "goal.md"), []byte("GOAL-"+filepath.Base(p)+"\n"), 0o666)
	}
	hook := func(event, cwd string) string {
		in := map[string]string{"cwd": cwd, "session_id": main}
		if event == "SubagentStart" {
			os.Remove(bindingFile(codexChildID)) // 每次都是新派的子代理
			in = map[string]string{"cwd": cwd, "session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexDeepTranscript(t, "ordinary_leaf")}
		}
		var out bytes.Buffer
		if err := codexHook(event, strings.NewReader(jsonBody(in)), cwd, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	hook("SessionStart", first)
	mustRun(t, first, "use", "--session", main, selected)
	for _, step := range [][2]string{
		{"UserPromptSubmit", second}, {"SessionStart", second}, {"SubagentStart", t.TempDir()},
		{"UserPromptSubmit", other}, {"SubagentStart", other}, // 进了另一个项目：明确选择优先
	} {
		if got := hook(step[0], step[1]); !strings.Contains(got, "GOAL-selected") || strings.Contains(got, "GOAL-other") {
			t.Fatalf("%s cwd=%s 丢了明确选择：%s", step[0], step[1], got)
		}
	}
	// 父没有明确选择时，子代理按自己的 cwd（A20a3 原规则）。
	saveBinding(main, projectBinding{Workspace: second})
	if got := hook("SubagentStart", other); !strings.Contains(got, "GOAL-other") {
		t.Fatalf("父未选择时子代理不按自己的 cwd：%s", got)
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
			if tc.lifecycle { // 换工作区不清明确选择（A20a3c1）
				want, wantFresh = projectBinding{Workspace: other, Root: selected}, projectBinding{Workspace: other}
			}
			if err != nil || owner != want || fresh != wantFresh {
				t.Fatalf("记录的工作区：owner=%+v fresh=%+v %v，应为 %+v、%+v", owner, fresh, err, want, wantFresh)
			}
		})
	}
}
