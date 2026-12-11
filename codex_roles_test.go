package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// review 或提醒生成的核查实例名（codexCheckName 的格式）。旧固定名不再绑定角色。
const testMid, testStop = "agent_hub_checker_mid__abcdefghijklmnopqrstuvwxyz", "agent_hub_checker_stop__abcdefghijklmnopqrstuvwxyz"

// 原始字段来自 work/codex-hook-runtime-evidence/child-meta-at-subagent-start.jsonl:1。
// 测试只改变契约规定的任务名；父子身份与结构保留真实值。
const codexChildMeta = `{"type":"session_meta","payload":{"session_id":"01a24108-59bc-7f43-a50d-32f56a364123","id":"01a24108-5d93-7033-8608-ee13ff27d98b","parent_thread_id":"01a24108-59bc-7f43-a50d-32f56a364123","source":{"subagent":{"thread_spawn":{"parent_thread_id":"01a24108-59bc-7f43-a50d-32f56a364123","depth":1,"agent_path":"/root/` + testMid + `","agent_nickname":"Zeno","agent_role":null}}}}}`
const codexChildID = "01a24108-5d93-7033-8608-ee13ff27d98b"
const codexParentID = "01a24108-59bc-7f43-a50d-32f56a364123"

func codexRoleTranscript(t *testing.T, name string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "child.jsonl")
	meta := strings.Replace(codexChildMeta, "/root/"+testMid, "/root/"+name, 1)
	if err := os.WriteFile(f, []byte(meta+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// 测试用：按指定仓库读角色原文，不依赖运行中 exe 的位置。
func codexChildRoleAt(transcript, agentID, sessionID, repo string) (string, error) {
	identity, err := codexChildIdentity(transcript, agentID, sessionID)
	if err != nil {
		return "", err
	}
	return codexChildRoleText(identity, transcript, repo)
}

func TestCodexChildReservedRoles(t *testing.T) {
	repo, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	hub := t.TempDir()
	t.Setenv("AGENT_HUB_HOME", hub)
	if err := os.MkdirAll(filepath.Join(hub, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	digest := "# 中途复查摘要\n\n距用户上一条消息：-1 分钟\n\n## 用户最近的原话\n\n- \n\n## 助手最近说的话\n\n- \n"
	if err := os.WriteFile(filepath.Join(hub, "sessions", codexParentID+".digest.md"), []byte(digest), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ task, role string }{
		{"agent_hub_mounter", "mounter"},
		{"agent_hub_checker", "checker"},
		{"agent_hub_curator", "curator"},
		{"agent_hub_reviewer", "reviewer"},
		{testMid, "checker"},
		{testStop, "checker"},
	} {
		t.Run(tc.task, func(t *testing.T) {
			parentDigest := digest
			if tc.task == testStop {
				tr := filepath.Join(t.TempDir(), "parent.jsonl")
				os.WriteFile(tr, []byte(codexCorrection+"\n"), 0o600)
				mustRun(t, repo, "review", "--tool", "codex", "--session", codexParentID, "--transcript", tr)
				data, err := os.ReadFile(filepath.Join(hub, "sessions", codexParentID+".review.md"))
				if err != nil {
					t.Fatal(err)
				}
				parentDigest = string(data)
			}
			role, err := os.ReadFile(filepath.Join(repo, "agents", tc.role+".md"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := codexChildRoleAt(codexRoleTranscript(t, tc.task), codexChildID, codexParentID, repo)
			if err != nil {
				t.Fatal(err)
			}
			want := string(role)
			switch tc.task {
			case testMid:
				want = "本次执行中途复查，按角色原文的“中途复查”一节执行。材料文件：" + filepath.Join(hub, "sessions", codexParentID+".digest.md") + "\n\n" + want
			case testStop:
				want = "本次执行停下复核，按角色原文的“停下复核”一节执行。材料文件：" + filepath.Join(hub, "sessions", codexParentID+".review.md") + "\n\n" + want
			}
			if got != want {
				t.Fatalf("必须逐字送达同源角色与材料路径；收到 %d 字节，想要 %d 字节", len(got), len(want))
			}
			if tc.role == "checker" && strings.Contains(got, parentDigest) {
				t.Fatal("不嵌整份父材料：宿主会截断（A19c 第 22 条）")
			}
			if strings.Contains(got, "[agent-hub 交付前复核]") {
				t.Fatal("专职角色不应收到复核提醒")
			}
		})
	}
}

func TestCodexChildOrdinaryNamesDoNotBindRole(t *testing.T) {
	for _, name := range []string{"runtime_child", "checker", "curator", "checker_mid", "agent_hub_checker_copy", "agent_hub_checker_mid", "agent_hub_checker_stop"} {
		got, err := codexChildRoleAt(codexRoleTranscript(t, name), codexChildID, codexParentID, t.TempDir())
		if err != nil || got != codexGoalStart {
			t.Fatalf("普通名称 %s 不绑定角色，也不另给复核入口：%q，%v", name, got, err)
		}
	}
}

func TestCodexChildRoleErrors(t *testing.T) {
	repo, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	for _, tc := range []struct{ name, task, id, repo string }{
		{"子代理ID不匹配", "agent_hub_checker", codexParentID, repo},
		{"角色原文缺失", "agent_hub_checker", codexChildID, t.TempDir()},
		{"中途摘要缺失", testMid, codexChildID, repo},
		{"停下摘要缺失", testStop, codexChildID, repo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := codexChildRoleAt(codexRoleTranscript(t, tc.task), tc.id, codexParentID, tc.repo)
			if err == nil || got != "" {
				t.Fatalf("不能伪称原文已送达：%q，%v", got, err)
			}
		})
	}
}

func TestCodexChildRootIdentity(t *testing.T) {
	repo, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err := codexChildRoleAt(codexRoleTranscript(t, "agent_hub_checker"), codexChildID, codexChildID, repo)
	if err == nil || got != "" {
		t.Fatalf("共享根会话 ID 不匹配时不能送达：%d 字节，%v", len(got), err)
	}
}

func TestCodexChildWithoutTranscript(t *testing.T) {
	got, err := codexChildRoleAt("", codexChildID, codexParentID, t.TempDir())
	if err == nil || got != "" {
		t.Fatalf("未提供原生记录时应显式报错，不能猜测子代理身份：%q，%v", got, err)
	}
}
