package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// 删除失败记录、记录整包输入、吞掉主错误或用未校验 ID 拼路径时，此测试失败。
func TestCodexSubagentStartFailureDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, agentID, filename string
		transcript, blocked     bool
	}{
		{"真实输入与原错误", codexChildID, codexChildID, true, false},
		{"缺少代理ID", "", "invalid-agent", false, false},
		{"非法代理ID", "../outside", "invalid-agent", false, false},
		{"记录失败保留主错误", codexChildID, codexChildID, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, cwd := t.TempDir(), t.TempDir()
			hub := filepath.Join(home, "hub")
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
			t.Setenv("AGENT_HUB_HOME", hub)
			transcript := ""
			wantErr := "Codex 子代理缺少原生会话路径；不能生成角色或自身复核入口"
			if tc.transcript {
				transcript = codexRoleTranscript(t, "runtime_child")
				wantErr = `Codex 共享根会话 ID 不匹配：元数据 "` + codexParentID + `"，钩子输入 "other-parent"`
			}
			diagnostic := filepath.Join(hub, "sessions", tc.filename+".hook-error.json")
			if tc.blocked {
				if err := os.MkdirAll(diagnostic, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := json.Marshal(map[string]any{
				"cwd": cwd, "session_id": "other-parent", "agent_id": tc.agentID,
				"transcript_path": transcript, "prompt": "不能保存的用户正文",
				"tool_input": map[string]string{"secret": "不能保存的工具参数"}, "auth": "不能保存的凭据",
			})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "hook", "codex", "SubagentStart")
			cmd.Dir, cmd.Stdin = cwd, bytes.NewReader(raw)
			cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err = cmd.Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || stdout.Len() != 0 || stderr.String() != "agent-hub: "+wantErr+"\n" {
				t.Fatalf("主失败行为改变：err=%v，stdout=%q，stderr=%q", err, stdout.String(), stderr.String())
			}
			if tc.blocked {
				return
			}
			data, err := os.ReadFile(diagnostic)
			if err != nil {
				t.Fatalf("失败输入没有保存：%v", err)
			}
			var got map[string]string
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"event": "SubagentStart", "status": "failed", "session_id": "other-parent",
				"agent_id": tc.agentID, "transcript_path": transcript, "error": wantErr,
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("诊断字段与白名单调用输入不符：got=%v，want=%v", got, want)
			}
			if _, err := os.Stat(filepath.Join(hub, "outside.hook-error.json")); !os.IsNotExist(err) {
				t.Fatalf("非法 ID 写出 sessions 目录：%v", err)
			}
		})
	}
}

func TestCodexHookSuccessDoesNotWriteFailureDiagnostic(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	hub := filepath.Join(home, "hub")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("AGENT_HUB_HOME", hub)
	for _, event := range []string{"SessionStart", "SubagentStart", "UserPromptSubmit", "PostToolUse"} {
		nativeHook(t, cwd, event, map[string]any{
			"session_id": codexParentID, "agent_id": codexChildID,
			"transcript_path": codexRoleTranscript(t, "runtime_child"),
		})
	}
	files, err := filepath.Glob(filepath.Join(hub, "sessions", "*.hook-error.json"))
	if err != nil || len(files) != 0 {
		t.Fatalf("成功事件生成了失败记录：%v，%v", files, err)
	}
}
