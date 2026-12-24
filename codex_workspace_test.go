package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

// 子会话启动只能登记当前子 ID，不能把工具目录写进共享根或直接父的绑定。
func TestCodexWorkspaceChildDoesNotWriteParent(t *testing.T) {
	for _, task := range []string{"ordinary_leaf", "agent_hub_checker"} {
		t.Run(task, func(t *testing.T) {
			isolateReview(t)
			host, sharedProject, parentProject := t.TempDir(), t.TempDir(), t.TempDir()
			mustRun(t, sharedProject, "init")
			mustRun(t, parentProject, "init")
			shared := projectBinding{Workspace: host, Root: sharedProject}
			parent := projectBinding{Workspace: host, Root: parentProject}
			if err := saveBinding(codexParentID, shared); err != nil {
				t.Fatal(err)
			}
			if err := saveBinding(codexDirectParentID, parent); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(map[string]string{"cwd": host, "session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexDeepTranscript(t, task)})
			if err := codexHook("SessionStart", bytes.NewReader(raw), host, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			for sid, want := range map[string]projectBinding{codexParentID: shared, codexDirectParentID: parent, codexChildID: parent} {
				if got, err := readBinding(sid); err != nil || got != want {
					t.Fatalf("%s: %+v %v，want %+v", sid, got, err, want)
				}
			}
		})
	}
}

// 没注册的事件不是宿主生命周期；Stop 也不是（A21b2c1），不能按它的 cwd 改写工作区（A19c 审查 C2）。
func TestCodexUnknownEventKeepsWorkspace(t *testing.T) {
	isolateReview(t)
	host, project, other := t.TempDir(), t.TempDir(), t.TempDir()
	mustRun(t, project, "init")
	want := projectBinding{Workspace: host, Root: project}
	if err := saveBinding(codexParentID, want); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"cwd": other, "session_id": codexParentID})
	if err := codexHook("PreCompact", bytes.NewReader(raw), other, &bytes.Buffer{}); err == nil {
		t.Fatal("未知事件应报错")
	}
	if err := codexHook("Stop", bytes.NewReader(raw), other, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got, err := readBinding(codexParentID); err != nil || got != want {
		t.Fatalf("工作区被改写：%+v %v，want %+v", got, err, want)
	}
}
