package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const codexDirectParentID = "01a24b97-37e6-7cf2-9ceb-ebba54ef6a45"

// 身份结构取自 native-hook-error-fields/leaf-session-meta.jsonl。
// 只保留身份字段，替换任务名；共享根、直接父和当前子始终分开。
func codexDeepTranscript(t *testing.T, task string) string {
	t.Helper()
	meta := map[string]any{"type": "session_meta", "payload": map[string]any{
		"id": codexChildID, "session_id": codexParentID, "parent_thread_id": codexDirectParentID,
		"source": map[string]any{"subagent": map[string]any{"thread_spawn": map[string]any{
			"parent_thread_id": codexDirectParentID, "depth": 2, "agent_path": "/root/parent/" + task,
		}}},
	}}
	b, _ := json.Marshal(meta)
	p := filepath.Join(t.TempDir(), "leaf.jsonl")
	if err := os.WriteFile(p, append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCodexDeepIdentityOwnReviewAndParentMaterials(t *testing.T) {
	isolateReview(t)
	repo, _ := os.Getwd()
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	for _, tc := range []struct{ task, suffix, material string }{
		{testMid, ".digest.md", "DIRECT_PARENT_DIGEST"},
		{testStop, ".review.md", reviewHead + "DIRECT_PARENT_REVIEW"},
	} {
		t.Run(tc.task, func(t *testing.T) {
			os.WriteFile(filepath.Join(dir, codexParentID+tc.suffix), []byte(reviewHead+"WRONG_ROOT_MATERIAL"), 0600)
			os.WriteFile(filepath.Join(dir, codexDirectParentID+tc.suffix), []byte(tc.material), 0600)
			got, err := codexChildRoleAt(codexDeepTranscript(t, tc.task), codexChildID, codexParentID, repo)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, "材料文件："+filepath.Join(dir, codexDirectParentID+tc.suffix)) || strings.Contains(got, tc.material) || strings.Contains(got, codexParentID+tc.suffix) || strings.Contains(got, "[agent-hub 交付前复核]") {
				t.Fatal(got)
			}
		})
	}
}

func TestCodexDeepProjectUsesDirectParent(t *testing.T) {
	home := isolateReview(t)
	cwd := t.TempDir()
	rootProject, parentProject, childProject := filepath.Join(home, "root"), filepath.Join(home, "parent"), filepath.Join(home, "child")
	for _, p := range []string{rootProject, parentProject, childProject} {
		mustRun(t, p, "init")
	}
	saveBinding(codexParentID, projectBinding{Workspace: cwd, Root: rootProject})
	saveBinding(codexDirectParentID, projectBinding{Workspace: cwd, Root: parentProject})
	raw, _ := json.Marshal(map[string]string{"cwd": cwd, "session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexDeepTranscript(t, "ordinary_leaf")})
	var out bytes.Buffer
	if err := codexHook("SubagentStart", bytes.NewReader(raw), cwd, &out); err != nil {
		t.Error(err)
	}
	b, err := readBinding(codexChildID)
	if err != nil || b.Root != parentProject {
		t.Fatalf("直接父项目未继承：%+v %v", b, err)
	}
	mustRun(t, cwd, "use", "--session", codexChildID, childProject)
	if err := codexHook("SubagentStart", bytes.NewReader(raw), cwd, &out); err != nil {
		t.Error(err)
	}
	for id, want := range map[string]string{codexParentID: rootProject, codexDirectParentID: parentProject, codexChildID: childProject} {
		b, err := readBinding(id)
		if err != nil || b.Root != want {
			t.Fatalf("%s: %+v %v", id, b, err)
		}
	}
}

func TestCodexInvalidIdentityDoesNotRegisterChild(t *testing.T) {
	isolateReview(t)
	tr := codexDeepTranscript(t, "ordinary_leaf")
	raw, _ := json.Marshal(map[string]string{"cwd": t.TempDir(), "session_id": "wrong-root", "agent_id": codexChildID, "transcript_path": tr})
	if err := codexHook("SubagentStart", bytes.NewReader(raw), "", &bytes.Buffer{}); err == nil {
		t.Fatal("错误共享根未拒绝")
	}
	if _, err := os.Stat(bindingFile(codexChildID)); !os.IsNotExist(err) {
		t.Fatal("身份不可信仍登记子工作区", err)
	}
	b := readFile(t, filepath.Join(hubHome(), "sessions", codexChildID+".hook-error.json"))
	var failure map[string]string
	json.Unmarshal([]byte(b), &failure)
	if failure["session_id"] != "wrong-root" || failure["agent_id"] != codexChildID || failure["transcript_path"] != tr {
		t.Fatal(failure)
	}
}

func TestCodexIgnoredChildEventsDoNotWriteState(t *testing.T) {
	for _, event := range []string{"UserPromptSubmit", "PostToolUse"} {
		t.Run(event, func(t *testing.T) {
			isolateReview(t)
			raw, _ := json.Marshal(map[string]string{"cwd": t.TempDir(), "session_id": codexParentID, "agent_id": codexChildID})
			var out bytes.Buffer
			if err := codexHook(event, bytes.NewReader(raw), "", &out); err != nil || out.Len() != 0 {
				t.Fatalf("%v %s", err, &out)
			}
			if _, err := os.Stat(filepath.Join(hubHome(), "sessions")); !os.IsNotExist(err) {
				t.Fatal("忽略事件仍写状态", err)
			}
		})
	}
}

func TestCodexDeepIdentityRejectsMissingAndSelfParent(t *testing.T) {
	for _, tc := range []struct{ field, value string }{
		{"session_id", ""}, {"id", "wrong-child"}, {"parent_thread_id", ""},
		{"parent_thread_id", "../invalid"}, {"parent_thread_id", codexChildID},
	} {
		t.Run(tc.field+tc.value, func(t *testing.T) {
			isolateReview(t)
			tr := codexDeepTranscript(t, "ordinary_leaf")
			var meta map[string]any
			json.Unmarshal([]byte(readFile(t, tr)), &meta)
			payload := meta["payload"].(map[string]any)
			payload[tc.field] = tc.value
			b, _ := json.Marshal(meta)
			os.WriteFile(tr, append(b, '\n'), 0600)
			got, err := codexChildRoleAt(tr, codexChildID, codexParentID, t.TempDir())
			if err == nil || got != "" {
				t.Fatalf("不可信身份生成入口：%s %v", got, err)
			}
		})
	}
}

func TestCodexDeepRoleDoesNotUseRootWhenParentMaterialMissing(t *testing.T) {
	isolateReview(t)
	repo, _ := os.Getwd()
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	for _, tc := range []struct{ task, suffix string }{{testMid, ".digest.md"}, {testStop, ".review.md"}} {
		os.WriteFile(filepath.Join(dir, codexParentID+tc.suffix), []byte(reviewHead+"ROOT_ONLY"), 0600)
		got, err := codexChildRoleAt(codexDeepTranscript(t, tc.task), codexChildID, codexParentID, repo)
		if err == nil || got != "" {
			t.Fatalf("直接父材料缺失仍取根材料：%s %v", got, err)
		}
	}
}

func TestCodexDeepUnassociatedParentDoesNotInheritRoot(t *testing.T) {
	home := isolateReview(t)
	cwd, rootProject := t.TempDir(), filepath.Join(home, "root")
	mustRun(t, rootProject, "init")
	saveBinding(codexParentID, projectBinding{Workspace: cwd, Root: rootProject})
	saveBinding(codexDirectParentID, projectBinding{Workspace: cwd})
	raw, _ := json.Marshal(map[string]string{"cwd": cwd, "session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexDeepTranscript(t, "ordinary_leaf")})
	var out bytes.Buffer
	if err := codexHook("SubagentStart", bytes.NewReader(raw), cwd, &out); err != nil {
		t.Fatal(err)
	}
	b, err := readBinding(codexChildID)
	if err != nil || b.Root != "" {
		t.Fatalf("未关联直接父被共享根替代：%+v %v", b, err)
	}
	if !strings.Contains(out.String(), "未关联项目") || !strings.Contains(out.String(), "use --session '"+codexChildID+"'") {
		t.Fatal(out.String())
	}
}

func TestCodexChildSessionStartRoleReviewRouting(t *testing.T) {
	for _, associated := range []bool{false, true} {
		for _, task := range []string{"ordinary_leaf", "agent_hub_mounter", "agent_hub_checker", "agent_hub_curator", "agent_hub_reviewer", testMid, testStop} {
			t.Run(fmt.Sprintf("%t/%s", associated, task), func(t *testing.T) {
				home := isolateReview(t)
				cwd := t.TempDir()
				if associated {
					cwd = filepath.Join(home, "project")
					mustRun(t, cwd, "init")
				}
				raw, _ := json.Marshal(map[string]string{"cwd": cwd, "session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexDeepTranscript(t, task)})
				var out bytes.Buffer
				if err := codexHook("SessionStart", bytes.NewReader(raw), cwd, &out); err != nil {
					t.Fatal(err)
				}
				// 子代理不另给复核入口，与 Claude 一致（A19c 第 12 条）。
				if strings.Contains(out.String(), "[agent-hub 交付前复核]") {
					t.Fatal("子代理收到复核提醒")
				}
				if !associated && !strings.Contains(out.String(), "use --session '"+codexChildID+"'") {
					t.Fatal("未关联子入口没有使用自身ID")
				}
			})
		}
	}
}
