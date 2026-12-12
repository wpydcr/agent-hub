package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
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
	for _, name := range []string{"runtime_child", "checker", "curator", "checker_mid", "my_agent_hub_checker"} {
		got, err := codexChildRoleAt(codexRoleTranscript(t, name), codexChildID, codexParentID, t.TempDir())
		if err != nil || !strings.Contains(got, "节点输入") || !strings.Contains(got, "用户原话") || strings.Contains(got, "[agent-hub 原生 Goal]") {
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

// A21a11：执行会话给专职子代理改名（Codex 同一路径只能派一次，再派报 already exists）。另一台电脑一个真实会话 41 个开工检查里，
// 25 个带 "__" 非 base32 后缀，15 个直接在名字后接词，只有 1 个用正名。名字以四个角色名开头就认；
// 中途、停下核查先比（前缀更长），不论后缀是否合规都认成各自模式，不落进 checker 变成没有模式。名字取自那台电脑的 agent_path。
func TestCodexSuffixedRoleNames(t *testing.T) {
	for name, want := range map[string][2]string{
		"agent_hub_mounter__health_probe":                    {"mounter", ""},
		"agent_hub_checker__a2e1_input":                      {"checker", ""},
		"agent_hub_checker__recovery_20261212":               {"checker", ""},
		"agent_hub_curator__A2e1":                            {"curator", ""},
		"agent_hub_reviewer__candidates_2":                   {"reviewer", ""},
		"agent_hub_checker_float_output_actual":              {"checker", ""},
		"agent_hub_checker_owner_api_input_v1":               {"checker", ""},
		"agent_hub_mounter_probe":                            {"mounter", ""},
		"agent_hub_checker_mid__7k5gdn7fv6mcg2nboeqc4rtfu4":  {"checker", "中途复查"},
		"agent_hub_checker_stop__m6zytqouhwwp2job3idbqslkd5": {"checker", "停下复核"},
		"agent_hub_checker_mid__probe":                       {"checker", "中途复查"},
		"agent_hub_checker_stop__short":                      {"checker", "停下复核"},
		"agent_hub_checker_mid":                              {"checker", "中途复查"},
		"agent_hub_checker_stop_report":                      {"checker", "停下复核"},
		"ordinary__health_probe":                             {"", ""},
		"runtime_child":                                      {"", ""},
		"my_agent_hub_checker":                               {"", ""},
	} {
		if role, mode := codexRole("/root/" + name); role != want[0] || mode != want[1] {
			t.Errorf("%s：得到 %q %q，想要 %q %q", name, role, mode, want[0], want[1])
		}
	}
}

// A21a11：专职角色的 SubagentStart 只给角色原文和项目内容（目标、树、命令入口），
// 普通子代理只拿执行指引，不给项目树和协调工作。走真实进程，角色原文按 exe 所在仓库读。
func TestCodexRoleStartHasNoExecutorUsage(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	mustRun(t, root, "init")
	os.WriteFile(filepath.Join(root, ".agent", "goal.md"), []byte("# 目标\n\nGOAL-A21a11\n"), 0o666)
	mustRun(t, root, "new", "-", "保存结果")
	mustRun(t, root, "set", "A", "--status", "进行中", "--summary", "无关节点旧结论")
	repo, _ := os.Getwd()
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin", filepath.Base(os.Args[0]))
	os.MkdirAll(filepath.Dir(exe), 0o777)
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(exe, b, 0o777)
	os.CopyFS(filepath.Join(dir, "agents"), os.DirFS(filepath.Join(repo, "agents")))
	roles := map[string]string{"agent_hub_mounter__health_probe": "mounter", "agent_hub_checker_float_output_actual": "checker", "runtime_child": ""}
	usage := []string{"agent-hub new <上级编号>", "[agent-hub 原生 Goal]", "工作角色用 spawn_agent", setupAsk}
	for name, role := range roles {
		raw, _ := json.Marshal(map[string]any{"cwd": root, "session_id": codexParentID, "agent_id": codexChildID, "turn_id": "t", "hook_event_name": "SubagentStart", "transcript_path": codexRoleTranscript(t, name)})
		cmd := exec.Command(exe, "hook", "codex", "SubagentStart")
		cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
		cmd.Stdin = bytes.NewReader(raw)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		var result map[string]any
		json.Unmarshal(out, &result)
		got := nativeContext(result)
		if !strings.Contains(got, "GOAL-A21a11") || strings.Contains(got, "A [进行中]") != (role != "") || !strings.Contains(got, exe) {
			t.Errorf("%s 缺目标、树或命令入口：%s", name, got)
		}
		for _, u := range usage {
			if strings.Contains(got, u) {
				t.Errorf("%s：含 %q 为 %t", name, u, strings.Contains(got, u))
			}
		}
		if role == "" && (strings.Contains(got, "无关节点旧结论") || !strings.Contains(got, "用户原话") || !strings.Contains(got, "--summary")) {
			t.Errorf("派活入口错误：%s", got)
		}
		if role != "" && !strings.Contains(got, readFile(t, filepath.Join(repo, "agents", role+".md"))) {
			t.Errorf("%s：没送达 %s.md 原文", name, role)
		}
	}
}

func TestOrdinaryWorkerUnbound(t *testing.T) {
	csHome(t)
	for _, event := range []string{"SubagentStart", "SessionStart"} {
		got := nativeContext(nativeHook(t, t.TempDir(), event, map[string]any{"session_id": codexParentID, "agent_id": codexChildID, "transcript_path": codexRoleTranscript(t, "ordinary_leaf")}))
		if !strings.Contains(got, "未关联项目") || !strings.Contains(got, codexChildID) || !strings.Contains(got, "节点输入") || strings.Contains(got, "agent_hub_checker") || strings.Contains(got, setupAsk) || strings.Contains(got, "[agent-hub 原生 Goal]") {
			t.Errorf("%s 未关联项目应保留子会话入口，省去协调流程：%s", event, got)
		}
	}
}
