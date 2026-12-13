package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 这里只验开工输出协议。原生 Goal 是否续跑由独立运行验收。
func TestNativeGoalStartsAfterSuccessfulNodeSet(t *testing.T) {
	isolateReview(t)
	t.Setenv("CODEX_THREAD_ID", "codex-thread")
	root := t.TempDir()
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "保存结果")
	mustRun(t, root, "new", "-", "其他工作")
	for _, tc := range []struct {
		name string
		args []string
		want bool
		fail bool
	}{
		{"开工", []string{"set", "A", "--status", "进行中"}, true, false},
		{"仅改摘要", []string{"set", "A", "--summary", "已经开工"}, false, false},
		{"节点完成不完成原生Goal", []string{"set", "A", "--status", "已完成"}, false, false},
		{"不存在", []string{"set", "Z", "--status", "进行中"}, false, true},
		{"非法状态", []string{"set", "A", "--status", "开始"}, false, true},
		{"同次改挂", []string{"set", "A", "--parent", "B", "--status", "进行中"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(tc.args, root, &out)
			if (err != nil) != tc.fail {
				t.Fatalf("err=%v，输出=%s", err, &out)
			}
			got := out.String()
			if strings.Contains(got, "[agent-hub 原生 Goal]") != tc.want {
				t.Fatalf("Goal接入输出=%t，想要%t：%s", !tc.want, tc.want, got)
			}
			if tc.want {
				for _, want := range []string{root, "本次 set 节点：A", "get_goal", "create_goal", "输入", "完成标准", "用户或系统/开发者指令已明确要求", "没有 Goal 或旧 Goal 已 complete", "其他委托的 unfinished Goal 不覆盖"} {
					if !strings.Contains(got, want) {
						t.Errorf("缺少 %q：%s", want, got)
					}
				}
				if strings.Contains(got, "本 Codex 开发者指令明确要求") {
					t.Error("set 的普通工具输出不能自称开发者授权")
				}
			}
			if tc.name == "同次改挂" && (!strings.HasPrefix(got, "A → B1\n") || strings.Index(got, "A → B1") > strings.Index(got, "[agent-hub 原生 Goal]")) {
				t.Fatalf("原有改挂对照必须在开工说明前：%s", got)
			}
		})
	}
	// Claude 会话没有原生 Goal 工具：开工不打印 Goal 用法（A19c 第 11 条）。
	t.Setenv("CODEX_THREAD_ID", "")
	var claude bytes.Buffer
	if err := run([]string{"set", "B1", "--status", "进行中"}, root, &claude); err != nil || strings.Contains(claude.String(), "原生 Goal") {
		t.Fatalf("Claude 会话收到 Goal 用法：err=%v，输出=%s", err, &claude)
	}
	t.Setenv("CODEX_THREAD_ID", "codex-thread")
	// 写入失败时不能输出已经进入原生执行的动作。
	os.WriteFile(filepath.Join(root, ".agent", "nodes", "B-其他工作", "README.md"), []byte("损坏正文"), 0600)
	var out bytes.Buffer
	if err := run([]string{"set", "B", "--status", "进行中"}, root, &out); err == nil || strings.Contains(out.String(), "[agent-hub 原生 Goal]") {
		t.Fatalf("写入失败仍发Goal接入：err=%v，输出=%s", err, &out)
	}
}

func TestNativeGoalStartupAndRoleBoundaries(t *testing.T) {
	isolateReview(t)
	root := t.TempDir()
	mustRun(t, root, "init")
	for _, source := range []string{"startup", "resume", "compact"} {
		got := nativeContext(nativeHook(t, root, "SessionStart", map[string]any{"source": source}))
		if !strings.Contains(got, "本 Codex 开发者指令明确要求") {
			t.Errorf("%s 缺少实际执行节点的明确开发者指令", source)
		}
		if !strings.Contains(got, "没有 Goal 或旧 Goal 已 complete") {
			t.Errorf("%s 漏掉旧 Goal 已 complete 后的新委托接入", source)
		}
		if !strings.Contains(got, "[agent-hub 原生 Goal]") || strings.Index(got, "[agent-hub 原生 Goal]") > strings.Index(got, "# 节点树") {
			t.Errorf("%s 没在树前送达Goal接入：%s", source, got)
		}
	}
	repo, _ := os.Getwd()
	for _, task := range []string{"ordinary_worker", "agent_hub_checker", "agent_hub_mounter"} {
		got, err := codexChildRoleAt(codexRoleTranscript(t, task), codexChildID, codexParentID, repo)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "[agent-hub 原生 Goal]") {
			t.Errorf("%s 的Goal接入边界错误：%s", task, got)
		}
		if strings.Contains(got, "本 Codex 开发者指令明确要求") {
			t.Errorf("%s 的开发者接入指令边界错误", task)
		}
		if task == "ordinary_worker" && (!strings.Contains(got, "只做分派的一步") || !strings.Contains(got, "用户原话") || !strings.Contains(got, "--summary")) {
			t.Errorf("子步骤要能自己查委托来源和记录进度：%s", got)
		}
	}
	var claude bytes.Buffer
	if err := sessionStartFor(strings.NewReader(jsonBody(map[string]string{"cwd": root, "session_id": "claude-goal-boundary"})), root, &claude, "claude"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(claude.String(), "[agent-hub 原生 Goal]") {
		t.Fatal("Claude启动被当成Codex原生Goal接入")
	}
}

// A21b2f1：原生 Goal 建后代理改不了 objective（create_goal 遇未完成 Goal 报错，update_goal 只改状态），
// 所以建时只写用户原话要的结果，代理自定的门槛、时长、做法留在节点 README。开工输出和启动注入用同一段用法。
func TestNativeGoalObjectiveKeepsOnlyUserResult(t *testing.T) {
	for _, want := range []string{"引用户原话", "不写代理自定的门槛、时长、做法", "标\"自定\"", "update_goal 只改状态"} {
		if !strings.Contains(codexGoalUsage, want) {
			t.Errorf("Goal 用法缺 %q：%s", want, codexGoalUsage)
		}
	}
	// 真实会话：代理从自己写的完成标准出发，把"自定先取30分钟"抄进了 objective。
	if strings.Contains(codexGoalUsage, "目的和完成标准") || !strings.Contains(codexGoalUsage, "对不上的不写") {
		t.Error("Goal 用法仍让代理从完成标准出发，或没要求每句对得上用户原话")
	}
	if strings.Contains(codexGoalUsage, "只有用户能用 /goal edit") {
		t.Error("Goal 用法仍让桌面用户去打 /goal edit（A21b2f1a 梳理）")
	}
	if strings.Contains(codexGoalUsage, "objective 写当前完整授权委托要得到的结果") {
		t.Error("仍按旧写法让代理把委托结果（含自定门槛）整段写进 objective")
	}
}

// A21a5c：会话前提已错时重开干净的会话，不发纠正让旧会话续跑，也不改旧 Goal、不问用户。
func TestRestartWhenPremiseWrong(t *testing.T) {
	checker := readFile(t, filepath.Join("agents", "checker.md"))
	mid := checker[strings.Index(checker, "## 中途复查"):strings.Index(checker, "## 停下复核")]
	for _, want := range []string{"5. 摘要的\"原生 Goal\"一节或本会话的委托里", "\"重开\"、\"停下报告\"或\"继续\"", "第 4 项或第 5 项成立，写\"重开\"", "写\"重开\"时，列出新会话第一条消息要带的内容", "别的会话转来的用户原话"} {
		if !strings.Contains(mid, want) {
			t.Errorf("checker 中途复查缺 %q", want)
		}
	}
	for _, want := range []string{"判为重开时", "agent-hub handoff <节点> <新会话id>", "没有开新会话的授权时：先用原生 update_goal 把本会话的 Goal 设为 paused，再运行 agent-hub handoff <节点> -，程序通知开它的会话；向用户报告前提已错，给出新会话第一条消息的原文", "先用原生 update_goal 把本会话的 Goal 设为 paused（会话运行时程序写不了它）", "不给前提已错的会话发纠正"} {
		if !strings.Contains(reflectText, want) {
			t.Errorf("定期反思缺 %q", want)
		}
	}
	if strings.Contains(codexGoalUsage, "问用户一次") || !strings.Contains(codexGoalUsage, "agent-hub handoff <节点> <新会话id> --thread <旧会话id>") {
		t.Errorf("Goal 用法仍让代理问用户改 Goal，或没写换新会话：%s", codexGoalUsage)
	}
	rules := readFile(t, filepath.Join("rules", "通用规则.md"))
	if !strings.Contains(rules, "会话的前提已错时，暂停旧会话的 Goal，开新会话接手") {
		t.Error("通用规则缺暂停旧 Goal 和重开要求")
	}
	if !strings.Contains(usage, "agent-hub handoff <节点> <新会话id> [--thread <旧会话id>]") {
		t.Error("命令一览缺 handoff")
	}
}

func TestRestartKeepsPreviousConversationVisible(t *testing.T) {
	request := restartRecord{Session: "previous", Root: t.TempDir(), Node: "A"}
	for source, instruction := range map[string]string{
		"通用规则":    readFile(t, filepath.Join("rules", "通用规则.md")),
		"Goal 用法": codexGoalUsage,
		"定期反思":    reflectText,
		"重开提醒":    request.notice(),
	} {
		for _, want := range []string{"核实接任者已实际接手", "保留旧会话供用户回看", "只有用户明确要求时才归档"} {
			if !strings.Contains(instruction, want) {
				t.Errorf("%s 缺 %q", source, want)
			}
		}
		for _, unwanted := range []string{"接手，归档旧会话", "然后归档", "set_thread_archived", "%!"} {
			if strings.Contains(instruction, unwanted) {
				t.Errorf("%s 仍包含 %q", source, unwanted)
			}
		}
	}
}
