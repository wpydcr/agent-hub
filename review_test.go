package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 结构取自真实记录。
// 命令与结果换成有意矛盾的样本，验证程序不按输出文字猜成功。
const reviewCommandResult = `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-review","command":["pwsh.exe","-Command","verify artifact.txt"],"status":"completed","aggregated_output":"ALL PASSED","exit_code":7}}}`

// 材料和另放的原始记录合起来看。
func readReview(file string) ([]byte, error) {
	main, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(strings.TrimSuffix(file, ".md") + ".records.md")
	return append(main, raw...), err
}

func scanBody(tool, tr, sid string) (string, string, error) {
	scan, err := reviewScan(tool, tr, sid)
	return scan.evidence + scan.records, scan.sources, err
}

func isolateReview(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "AGENT_HUB_HOME"} {
		t.Setenv(name, filepath.Join(home, name))
	}
	return home
}

func TestReviewNativeEvidence(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		t.Run(tool, func(t *testing.T) {
			home := isolateReview(t)
			rows := []string{codexCLIUser, reviewCommandResult, codexCorrection, codexCodeTool, reviewCommandResult, codexQuestionAccepted, `{"type":"response_item","payload":{"type":"reasoning","summary":[{"text":"PRIVATE_REASONING"}]}}`, `{"type":"event_msg","payload":{"type":"token_count","info":"PRIVATE_TOKEN_META"}}`}
			if tool == "claude" {
				rows = []string{`{"type":"user","message":{"content":"旧任务"}}`, `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"old.txt"}}]}}`, `{"type":"user","message":{"content":"请交付完整结果"}}`, `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"PRIVATE_REASONING"},{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"verify artifact.txt"}}]}}`, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c1","content":"ALL PASSED","is_error":true}]},"toolUseResult":{"stdout":"ALL PASSED"}}`}
			}
			tr := filepath.Join(home, "原生 records.jsonl")
			os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
			var out bytes.Buffer
			if err := run([]string{"review", "--claim", "done", "--tool", tool, "--session", "review-native", "--transcript", tr}, home, &out); err != nil {
				t.Fatalf("缺可用 review 入口：%v", err)
			}
			file := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "review-native.review.md")
			data, err := readReview(file)
			if err != nil {
				t.Fatal(err)
			}
			got := string(data)
			if strings.Contains(got, "PRIVATE_") {
				t.Error("工具事实混入 reasoning 或非工具事件")
			}
			for _, want := range []string{"生成时间", tr, "最近输入之后的原生范围：第 3–", "第 4 行", "artifact.txt", "ALL PASSED", "退出码：未知"} {
				if !strings.Contains(got, want) {
					t.Errorf("缺原生复核依据 %q：%s", want, got)
				}
			}
			if strings.Contains(strings.Split(got, "## 最近输入之后的原生记录")[1], "old.txt") {
				t.Fatal("本轮原生证据混入上一轮工具")
			}
			if tool == "codex" && (!strings.Contains(got, codexCodeTool) || !strings.Contains(got, "退出码：7")) {
				t.Fatal("代码模式调用或结构化退出码丢失")
			}
			for _, want := range []string{file, "独立", "停下复核"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("命令必须交回下一步派发动作，缺 %q：%s", want, &out)
				}
			}
		})
	}
}

// 复核命令只在停下时给，由宿主的 PowerShell 照抄运行：路径里的单引号要引对
func TestReviewHookEntryUsesNativeArguments(t *testing.T) {
	home := isolateReview(t)
	tr := filepath.Join(home, "原生 ' records.jsonl")
	for tool, rows := range map[string]string{
		"codex":  codexCorrection + "\n" + `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange"}}}` + "\n",
		"claude": `{"type":"user","message":{"content":"请交付结果"}}` + "\n" + sEdit + sRes + sDone,
	} {
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		goalKnown(t, "review-hook")
		os.WriteFile(tr, []byte(rows), 0o600)
		raw := jsonBody(map[string]string{"session_id": "review-hook", "transcript_path": tr, "cwd": home, "last_assistant_message": "做完了。"})
		var out bytes.Buffer
		if err := stopHook(tool, []byte(raw), "", &out); err != nil {
			t.Fatal(err)
		}
		var r struct{ Reason string }
		json.Unmarshal(out.Bytes(), &r)
		_, command, ok := strings.Cut(r.Reason, "在 PowerShell 运行 `")
		if command, _, _ = strings.Cut(command, "`"); !ok || !strings.Contains(command, "review --tool "+tool) || !strings.Contains(command, "原生 '' records.jsonl'") || !strings.HasSuffix(command, "--session 'review-hook' --claim done") {
			t.Fatalf("%s 缺可执行命令：%s", tool, r.Reason)
		}
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command)
		cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("宿主 PowerShell 执行提醒命令失败：%v，%s", err, output)
		}
		file := filepath.Join(hubHome(), "sessions", "review-hook.review.md")
		if !strings.Contains(readFile(t, file), "会话自己说：做成了。") {
			t.Error("材料没写会话自己的结论")
		}
	}
}

func TestReviewRejectsMissingEvidence(t *testing.T) {
	home := isolateReview(t)
	for _, rows := range []string{"", codexRules, "{broken"} {
		tr := filepath.Join(home, "missing.jsonl")
		os.WriteFile(tr, []byte(rows), 0o600)
		var out bytes.Buffer
		err := run([]string{"review", "--claim", "done", "--tool", "codex", "--session", "missing", "--transcript", tr}, home, &out)
		if err == nil {
			t.Fatal("无真实本轮输入时不能假称即时材料已生成")
		}
	}
}

func TestReviewClaudeUsesLastDeliveredUserBoundary(t *testing.T) {
	home := isolateReview(t)
	user := `{"type":"user","message":{"content":"继续"}}`
	oldTool := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"old","name":"Read","input":{"file_path":"old-round.txt"}}]}}`
	newTool := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"new","name":"Read","input":{"file_path":"new-round.txt"}}]}}`
	queue := `{"type":"queue-operation","operation":"enqueue","content":"后续尚未送入的委托"}`
	for _, rows := range [][]string{
		{user, oldTool, user, newTool},
		{user, oldTool, user, newTool, queue},
	} {
		tr := filepath.Join(home, "claude.jsonl")
		if err := os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := run([]string{"review", "--claim", "done", "--tool", "claude", "--session", "repeated-user", "--transcript", tr}, home, &out); err != nil {
			t.Fatal(err)
		}
		data, err := readReview(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "repeated-user.review.md"))
		if err != nil {
			t.Fatal(err)
		}
		got := string(data)
		if !strings.Contains(got, "最近输入之后的原生范围：第 3–") || !strings.Contains(got, "new-round.txt") || strings.Contains(got, "old-round.txt") {
			t.Fatalf("同文真实消息必须重置边界；仅排队消息不得重置：%s", got)
		}
		// 清单列本轮输入（A21b12），加上从没进过清单的最早那条输入（A21b12a）
		if !strings.Contains(got, "第 1、3 行。") || !strings.Contains(got, "- 第 N 行：已做｜证据") {
			t.Fatalf("清单应列本轮第 3 行和从没列过的第 1 行：%s", got)
		}
	}
}

// 字段和层级取自真实记录。
// 密文换成占位，任务名是编的；author、recipient、来源及可见标头保留。
const codexNativeDelegation = `{"type":"response_item","payload":{"type":"agent_message","author":"/root/parent","recipient":"/root/parent/child","content":[{"type":"input_text","text":"Message Type: NEW_TASK\nTask name: /root/parent/child\nSender: /root/parent\nPayload:\n"},{"type":"encrypted_content","encrypted_content":"PRIVATE_ENCRYPTED_BYTES"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"tool","namespace":"collaboration"}},{"provenance":{"type":"tool","namespace":"collaboration"}}]}}}`

func TestReviewCodexNativeDelegation(t *testing.T) {
	home := isolateReview(t)
	for _, delegation := range []string{codexNativeDelegation, strings.ReplaceAll(codexNativeDelegation, "NEW_TASK", "OTHER_VISIBLE_HEADER")} {
		tr := goalTranscript(t, codexRules, codexNativeDelegation, codexCodeTool, delegation, reviewCommandResult)
		var out bytes.Buffer
		if err := run([]string{"review", "--claim", "done", "--tool", "codex", "--session", "delegated", "--transcript", tr}, home, &out); err != nil {
			t.Fatalf("真实委派来源应能生成材料：%v", err)
		}
		data, err := readReview(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "delegated.review.md"))
		if err != nil {
			t.Fatal(err)
		}
		got := string(data)
		for _, want := range []string{"最近输入之后的原生范围：第 4–5 行", "## 原生委派来源", "第 4 行", "/root/parent/child", "正文加密不可读", "不当人类原话", "退出码：7"} {
			if !strings.Contains(got, want) {
				t.Errorf("缺委派来源或当前工具事实 %q：%s", want, got)
			}
		}
		if strings.Contains(got, "PRIVATE_ENCRYPTED_BYTES") || strings.Contains(got, codexCodeTool) {
			t.Fatal("复制密文或混入上一轮工具")
		}
	}
}

func TestReviewIndexesCheckerResultsAfterLatestInput(t *testing.T) {
	verdict := func(name, kind, msg string) string {
		content := "Message Type: " + kind + "\nTask name: /root\nSender: " + name + "\nPayload:\n" + msg
		raw, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": content}}}})
		return string(raw)
	}
	name := "/root/agent_hub_checker__scope"
	tr := codexTranscript(t, codexCorrection, verdict(name, "FINAL_ANSWER", "旧范围"), codexCorrection,
		verdict(name, "MESSAGE", "进度消息"), verdict("/root/worker", "FINAL_ANSWER", "执行者自评"),
		verdict(name, "FINAL_ANSWER", "交付\n- 目标：达到｜成品里看到了\n正常态有限交付，见 scope.md"), reviewCommandResult,
		verdict("/root/agent_hub_checker_stop__next", "FINAL_ANSWER", "继续\n核实后续变更"))
	body, sources, err := reviewEvidence("codex", tr)
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(body, "## 最近输入之后的原生记录")
	for _, want := range []string{"第 6 行", name, "正常态有限交付，见 scope.md", "第 8 行", "核实后续变更"} {
		if !strings.Contains(head, want) {
			t.Errorf("收尾核查缺少 %s", want)
		}
	}
	for _, bad := range []string{"旧范围", "执行者自评", "进度消息"} {
		if strings.Contains(head, bad) {
			t.Errorf("混入 %s", bad)
		}
	}
	if strings.Contains(sources, "scope.md") || !strings.Contains(body, "verify artifact.txt") {
		t.Error("检查者答复被当作委托，或丢失后续操作")
	}
}

func TestReviewCodexChildReturnIsNotDelegation(t *testing.T) {
	home := isolateReview(t)
	reverse := strings.ReplaceAll(codexNativeDelegation, `"author":"/root/parent","recipient":"/root/parent/child"`, `"author":"/root/parent/child","recipient":"/root/parent"`)
	for _, notDelegation := range []string{reverse, strings.ReplaceAll(codexNativeDelegation, `"namespace":"collaboration"`, `"namespace":"other"`)} {
		tr := goalTranscript(t, codexRules, notDelegation, reviewCommandResult)
		if err := run([]string{"review", "--claim", "done", "--tool", "codex", "--session", "returned", "--transcript", tr}, home, &bytes.Buffer{}); err == nil {
			t.Fatal("反向交回或非 collaboration 来源不能成为新工作委派")
		}
	}
	root := filepath.Join(home, "project")
	mustRun(t, root, "init")
	tr := goalTranscript(t, codexGoalQuestion, codexNativeDelegation)
	if err := run([]string{"confirm-goal", "--tool", "codex", "--transcript", tr, "--question-line", "1", "--reply-line", "2"}, root, &bytes.Buffer{}); err == nil {
		t.Fatal("代理委派不能冒充用户确认")
	}
	if _, err := os.Stat(goalConfirmationPath(root)); !os.IsNotExist(err) {
		t.Fatal("代理委派留下用户确认记录")
	}
	tr = goalTranscript(t, codexNativeDelegation)
	var imported strings.Builder
	_, _, count, _ := extract(tr, nil, &imported)
	if count != 0 || imported.Len() > 0 {
		t.Fatal("history 将代理委派当成人类原话")
	}
}

func TestCodexDigestDelegationKeepsHumanWindow(t *testing.T) {
	isolateReview(t)
	rows := []string{codexCLIUser}
	for range 7 {
		rows = append(rows, codexNativeDelegation)
	}
	got := codexDigest(goalTranscript(t, rows...), "")
	for _, want := range []string{"给库存表加一列", "## 原生委派来源", "第 2 行", "第 8 行"} {
		if !strings.Contains(got, want) {
			t.Errorf("委派不能挤掉人类原话或开场委派来源 %q", want)
		}
	}
	users, _, _ := strings.Cut(strings.Split(got, "## 用户最近的原话")[1], "## 原生委派来源")
	if strings.Contains(users, "Task name") {
		t.Fatal("委派来源混入人类原话")
	}
}

func TestUnassociatedLoadsNoProject(t *testing.T) {
	home := isolateReview(t)
	root, outside := filepath.Join(home, "project"), filepath.Join(home, "outside")
	mustRun(t, root, "init")
	os.WriteFile(filepath.Join(root, ".agent", "goal.md"), []byte("UNRELATED_GOAL_MUST_NOT_LOAD"), 0o600)
	os.MkdirAll(outside, 0o700)
	raw, _ := json.Marshal(map[string]string{"session_id": "not-associated", "transcript_path": filepath.Join(home, "native.jsonl"), "cwd": outside, "prompt": "接着做"})
	for _, tool := range []string{"codex", "claude"} {
		for _, event := range []string{"SessionStart", "UserPromptSubmit"} {
			var out bytes.Buffer
			var err error
			if tool == "codex" {
				err = codexHook(event, bytes.NewReader(raw), outside, &out)
			} else if event == "SessionStart" {
				err = sessionStartFor(bytes.NewReader(raw), outside, &out, tool)
			} else {
				err = promptSubmit(bytes.NewReader(raw), outside, &out)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := out.String(); !strings.Contains(got, "未关联项目") || strings.Contains(got, "UNRELATED_GOAL_MUST_NOT_LOAD") {
				t.Fatalf("首次接入前不关联别的项目：%s %s %s", tool, event, got)
			}
		}
	}
}

func TestCodexStopRoleRejectsOldDigest(t *testing.T) {
	isolateReview(t)
	repo, _ := os.Getwd()
	dir := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, codexParentID+".digest.md"), []byte("# 中途复查摘要\n旧材料"), 0o600)
	got, err := codexChildRoleAt(codexRoleTranscript(t, testStop), codexChildID, codexParentID, repo)
	if err == nil || got != "" || !strings.Contains(err.Error(), "review") {
		t.Fatalf("旧摘要不能冒充即时材料：%q，%v", got, err)
	}
}

func TestReviewSurvivesDueReflection(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		t.Run(tool, func(t *testing.T) {
			home := isolateReview(t)
			root := filepath.Join(home, "project")
			mustRun(t, root, "init")
			mustRun(t, root, "new", "-", "交付结果")
			mustRun(t, root, "set", "A", "--status", "进行中")
			row := codexCorrection
			if tool == "claude" {
				row = `{"type":"user","message":{"content":"继续交付结果"}}` + "\n" + strings.TrimSpace(changed)
			}
			tr := goalTranscript(t, row)
			var out bytes.Buffer
			if err := run([]string{"review", "--claim", "done", "--tool", tool, "--session", codexParentID, "--transcript", tr}, root, &out); err != nil {
				t.Fatal(err)
			}
			line, _, _ := strings.Cut(out.String(), "\n")
			file := strings.TrimPrefix(line, "即时材料：")
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if tool == "codex" {
				// 真实流程先记录宿主工作区，工具事件不能自行关联项目。
				nativeHook(t, root, "SessionStart", map[string]any{"session_id": codexParentID, "transcript_path": tr})
			}
			sessionDir := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions")
			if err := os.WriteFile(filepath.Join(sessionDir, codexParentID+".reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o600); err != nil {
				t.Fatal(err)
			}
			if tool == "codex" {
				context := nativeContext(nativeHook(t, root, "PostToolUse", map[string]any{"session_id": codexParentID, "transcript_path": tr}))
				if !strings.Contains(context, "定期反思") {
					t.Fatal("未触发真实到期 PostToolUse")
				}
				repo, _ := os.Getwd()
				stop, err := codexChildRoleAt(codexRoleTranscript(t, testStop), codexChildID, codexParentID, repo)
				if err != nil || !strings.Contains(stop, "材料文件："+file) {
					t.Errorf("review后到期反思不应使停下材料失效：%v", err)
				}
				mid, err := codexChildRoleAt(codexRoleTranscript(t, testMid), codexChildID, codexParentID, repo)
				if err != nil || !strings.Contains(mid, "材料文件："+filepath.Join(sessionDir, codexParentID+".digest.md")) {
					t.Errorf("中途角色应独立读取反思摘要：%v", err)
				}
			} else if !strings.Contains(reflection(codexParentID, tr), "定期反思") {
				t.Fatal("未触发 Claude 到期反思")
			}
			after, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(before, after) {
				t.Errorf("到期反思覆盖了即时材料：%v", err)
			}
		})
	}
}

func TestQuotedStuckHeading(t *testing.T) {
	for _, sample := range []string{"报告里的旧清单", "网页中的示例"} {
		tr := codexTranscript(t, codexCorrection, jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": stuckHead + "\n" + sample}}}}))
		if err := review([]string{"--claim", "done", "--tool", "codex", "--session", csParent, "--transcript", tr}, "", io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readFile(t, filepath.Join(hubHome(), "sessions", csParent+".review.md")), sample) {
			t.Fatal("复核材料漏了原文")
		}
		if got := lastStuck(csParent); got != "" {
			t.Errorf("正文成了未做清单：%s", got)
		}
	}
}

// 移动端发来的消息，排队记录没有正文。钩子运行时 user 记录还没写进会话记录，摘要漏了它（A21b5g）。
// checker 启动时这条消息已在记录里，摘要要按启动时的记录重写。
func TestCheckerStartRefreshesDigest(t *testing.T) {
	home := isolateReview(t)
	sid := "00000000-0000-4000-8000-000000000001"
	tr := filepath.Join(home, "根会话.jsonl")
	old := `{"type":"user","timestamp":"2026-12-09T15:50:00Z","message":{"content":"先核对库存表"}}` + "\n" +
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-10T19:42:00Z"}` + "\n"
	os.WriteFile(tr, []byte(old+changed), 0o600)
	dg := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", sid+".digest.md")
	os.MkdirAll(filepath.Dir(dg), 0o777)
	gaps := map[int][]string{1: strings.Fields("说明不全 仍缺出处 缺第二章 缺第三章 未核数值 未核日期 图表缺失 仍缺结论")}
	reviewFile := filepath.Join(filepath.Dir(dg), sid+".review.md")
	writeFile(reviewFile, []byte(listFormat+stuckText([]int{1}, map[int]string{1: "未做｜仍缺结论"}, gaps, nil)))
	writeFile(filepath.Join(filepath.Dir(dg), sid+".reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)))
	if reflection(sid, tr) == "" || !strings.Contains(readFile(t, dg), "缺第三章 → 未核数值") {
		t.Fatal("中途复查没有收到缺口")
	}
	os.WriteFile(tr, []byte(old+`{"type":"user","timestamp":"2026-12-10T19:42:00Z","message":{"content":"再加一列备注"},"origin":{"kind":"human"}}`+"\n"), 0o600)
	in := `{"session_id":"` + sid + `","transcript_path":` + strconv.Quote(tr) + `,"agent_type":"agent-hub:checker","hook_event_name":"SubagentStart"}`
	if err := checkerStart(strings.NewReader(in), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dg); !strings.Contains(got, "缺第三章 → 未核数值") || !strings.Contains(got, "再加一列备注") {
		t.Errorf("checker 启动后丢失历次缺口或触发消息：%s", got)
	}
}

// Claude 开工检查拿用户本人的记录（A21b16）。输入字段取自 claude 2.1.331 的真实 SubagentStart 输入：
// session_id、transcript_path（根会话）、cwd、agent_id、agent_type、hook_event_name。
func TestCheckerStartSendsUserRecord(t *testing.T) {
	var cfg struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Args []string }
		}
	}
	if err := json.Unmarshal([]byte(readFile(t, "hooks/hooks.json")), &cfg); err != nil {
		t.Fatal(err)
	}
	if e := cfg.Hooks["SubagentStart"]; len(e) != 1 || e[0].Matcher != "agent-hub:checker" || strings.Join(e[0].Hooks[0].Args, " ") != "hook checker-start" {
		t.Fatalf("hooks.json 没把 agent-hub:checker 的启动接到 hook checker-start：%+v", e)
	}
	cross := `{"type":"user","isMeta":true,"message":{"content":"Another Claude session sent a message:\n<cross-session-message from=\"x\">\n用户定的第三稿保留\n</cross-session-message>"},"origin":{"kind":"peer"}}`
	for _, c := range []struct {
		name string
		rows []string
		want string
		not  string
	}{
		{"人打的字", []string{`{"type":"user","message":{"content":"把库存表按仓库分组"}}`, cross}, "## 用户原话", "本会话没有人类原话出处"},
		{"只有委派方", []string{cross}, "本会话没有人类原话出处", "## 用户原话"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := isolateReview(t)
			tr := filepath.Join(home, "根会话.jsonl")
			os.WriteFile(tr, []byte(strings.Join(c.rows, "\n")+"\n"), 0o600)
			in := `{"session_id":"00000000-0000-4000-8000-000000000001","transcript_path":` + strconv.Quote(tr) + `,"agent_id":"a0000000000000001","agent_type":"agent-hub:checker","hook_event_name":"SubagentStart"}`
			var out bytes.Buffer
			if err := checkerStart(strings.NewReader(in), &out); err != nil {
				t.Fatal(err)
			}
			var o struct {
				H struct{ HookEventName, AdditionalContext string } `json:"hookSpecificOutput"`
			}
			if json.Unmarshal(out.Bytes(), &o) != nil || o.H.HookEventName != "SubagentStart" {
				t.Fatalf("输出不是 SubagentStart 的 additionalContext：%s", &out)
			}
			index := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "00000000-0000-4000-8000-000000000001.start.sources.md")
			for _, want := range []string{tr, index} {
				if !strings.Contains(o.H.AdditionalContext, want) {
					t.Errorf("注入缺 %q：%s", want, o.H.AdditionalContext)
				}
			}
			got := readFile(t, index)
			if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
				t.Errorf("来源索引要有 %q、不能有 %q：%s", c.want, c.not, got)
			}
		})
	}
	var out bytes.Buffer
	if err := checkerStart(strings.NewReader(`{"agent_type":"agent-hub:checker"}`), &out); err != nil || !strings.Contains(out.String(), "无出处") {
		t.Fatalf("没有父会话记录时也要说明无出处，不能让检查失败：%v %s", err, &out)
	}
}

// 目标写过以后他补的要求，中间没派过复核，头一份清单也要列；目标以前早已答完的旧话不列
func TestReviewListsSinceGoal(t *testing.T) {
	isolateReview(t)
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	const goal = "🎯🎯 本会话目标：一张班表。对吗？"
	rows := goalLines(goalUser("排一张班表"), goalSays("排好了。"), goalUser("上个月的不用管"), goalSays("好。"), goalUser("加上周六"), goalUser("晚班两个人"), goalSays(goal),
		goalUser("对。老王周三不上"), goalSays("记下了。"), goalUser("现在几个人？"), goalSays("九个。"), goalUser("排吧")) + sEdit + sRes
	for text, want := range map[string]string{rows: "第 1、5、6、8、10、12 行", strings.Replace(rows, "🎯🎯 本会话目标", "先说下", 1): "第 1、12 行"} {
		os.WriteFile(tr, []byte(text), 0o600)
		body, _, err := scanBody("claude", tr, "since-goal")
		list, _, _ := strings.Cut(body, "交回时第一行只写判词")
		if err != nil || !strings.Contains(list, "\n\n"+want+"。") {
			t.Errorf("清单应为 %s：%v %s", want, err, list)
		}
	}
}

// A20e：只收过主会话转话的 Codex 子会话，review 曾报"未找到输入起点"。
// 去掉 review.go 里认转话的分支 → "只收转话的子会话应能生成材料"红。
func TestReviewCodexRelayedOnly(t *testing.T) {
	home := isolateReview(t)
	sender := ">>> SENDER USER MESSAGES START\nuser: 只做库存表\nassistant: 好\n>>> SENDER USER MESSAGES END"
	tr := goalTranscript(t, codexRules, codexRelay("response_item", "create_thread", "主会话写的委托", sender), codexCodeTool, reviewCommandResult)
	var out bytes.Buffer
	if err := run([]string{"review", "--claim", "done", "--tool", "codex", "--session", "relayed", "--transcript", tr}, home, &out); err != nil {
		t.Fatalf("只收转话的子会话应能生成材料：%v", err)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "relayed.review.sources.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{"别的会话转话，含投递时抓取的用户原话", "create_thread", "会话 main-session 发来，转述，不是用户原话：\n主会话写的委托", "从发送方会话 main-session 抓取的用户原话，不晚于 2026-12-11T11:52:00.000Z 说的", "不是本线程里人打的字；投递之后的指令和变更可能缺失）：\n- 只做库存表"} {
		if !strings.Contains(got, want) {
			t.Errorf("材料缺 %q：%s", want, got)
		}
	}
	if words := readFile(t, wordsFile("relayed")); !strings.Contains(words, "只做库存表") || strings.Contains(words, "主会话写的委托") {
		t.Errorf("原话文件只收转话里抓取的用户原话：%s", words)
	}
	if main, _ := os.ReadFile(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "relayed.review.md")); strings.Contains(string(main), "本会话没有人类原话出处") {
		t.Errorf("转话里带了用户原话，不该说没有人类原话出处：%s", main)
	}
}

// A21b5g2：同一句用户原话随每次投递再抓一次，材料里曾列多遍，还标成"从主会话抓取"。
// 同一句只在首次投递处列，后面写"不再列"；标来源会话。去掉去重 → "同一句列了"红；去掉来源 → "没标来源"红。
func TestReviewCodexRelayedDedup(t *testing.T) {
	home := isolateReview(t)
	// 宿主接在后面的提示每次条数不同，不能让同一句话算成两句。用户自己写的 Host 行要留着
	said := func(hints int) string {
		return ">>> SENDER USER MESSAGES START\nassistant: 子会话汇报\nuser: 每章都要写够三页。\nHost: books.example\n" +
			strings.Repeat("Host: A sender user message is unavailable within the evidence budget. Do not infer permission from missing evidence.\n", hints) + ">>> SENDER USER MESSAGES END"
	}
	tr := goalTranscript(t, codexRules, codexRelay("response_item", "send_message_to_thread", "汇报一", said(1)),
		codexRelay("response_item", "send_message_to_thread", "汇报二", said(3)), codexCodeTool, reviewCommandResult)
	var out bytes.Buffer
	if err := run([]string{"review", "--claim", "done", "--tool", "codex", "--session", "dedup", "--transcript", tr}, home, &out); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "dedup.review.sources.md"))
	got := string(data)
	if n := strings.Count(got, "每章都要写够三页"); n != 1 {
		t.Errorf("同一句列了 %d 次：%s", n, got)
	}
	words := readFile(t, wordsFile("dedup"))
	if strings.Count(words, "每章都要写够三页。\nHost: books.example") != 1 || strings.Contains(words, "汇报") || strings.Contains(words, "evidence budget") {
		t.Errorf("原话文件要只有他的话、只列一遍：%s", words)
	}
	if !strings.Contains(got, "汇报二") || !strings.Contains(got, "与前面投递已列的相同，不再列。") {
		t.Errorf("第二次投递应列出转述、注明原话不再列：%s", got)
	}
	if strings.Contains(got, "主会话") || !strings.Contains(got, "会话 main-session 发来") {
		t.Errorf("没标来源会话，或仍写主会话：%s", got)
	}
}

// 原生 Node 工具把 [退出码, 标准输出] 写进 McpToolCall.result。
// 同一份回信既要影响本轮 Stop，又要在下一轮材料中移除已做项。
func TestWrappedCodexReview(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var output bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &output); err != nil {
		t.Fatal(err)
	}
	task := reviewTask(t, output.String())
	name := "/root/" + task
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	quoted := "[\n  0,\n  '" + lines[0] + "\\n' +\n    '" + lines[1] + "\\n',\n  ''\n]"
	code := "agent-hub review --tool codex --transcript log --session " + sid
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	wrapped := func(script, result string, failed bool) string {
		return event(map[string]any{"type": "McpToolCall", "server": "node_repl", "tool": "js", "status": "completed",
			"arguments": map[string]string{"code": script}, "result": map[string]any{"isError": failed, "content": []any{map[string]string{"type": "text", "text": result}}}})
	}
	activity := func(kind string) string {
		return event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": kind, "agent_thread_id": "c1"})
	}
	reply := func(verdict string) string {
		msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n" + verdict
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		return activity("started") + activity("completed") + string(b) + "\n"
	}
	before := codexCorrection + "\n" + event(map[string]any{"type": "FileChange"}) + event(map[string]any{"type": "SubAgentActivity", "kind": "completed", "agent_path": "/root/run"})
	valid := wrapped(code, quoted, false)
	done := reply("交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜结果")
	edit := event(map[string]any{"type": "FileChange"})
	for _, tc := range []struct {
		name, rows string
		allow      bool
	}{
		{"confirmed", valid + done, true},
		{"missing final", valid + activity("started") + activity("completed"), false},
		{"after edit", valid + done + edit, false},
		{"tool failed", wrapped(code, quoted, true) + done, false},
		{"nonzero", wrapped(code, strings.Replace(quoted, "0,", "1,", 1), false) + done, false},
		{"quoted", wrapped(code+quoted, quoted, false) + done, false},
		{"wrong argument", wrapped("review --tool codex --transcript "+sid+".jsonl --session other", quoted, false) + done, false},
		{"other session", wrapped(code, strings.ReplaceAll(quoted, sid, "another"), false) + done, false},
		{"reused", valid + done + edit + valid + done, false},
	} {
		if err := os.WriteFile(tr, []byte(before+tc.rows), 0600); err != nil {
			t.Fatal(err)
		}
		turn, _ := codexStopTurn(tr, sid, "")
		allow := !turn.acted && turn.work == "" && turn.check.reason() == "" && turn.list == ""
		if allow != tc.allow {
			t.Errorf("%s allowed=%v, work=%q, review=%q", tc.name, allow, turn.work, turn.check.reason())
		}
	}
	rows := before + valid + done + codexCorrection + "\n"
	if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	scan, err := reviewScan("codex", tr, sid)
	must := scan.must
	if err != nil || len(must) != 1 || must[0] == 1 {
		t.Fatalf("重复追问已完成项 %v %v", must, err)
	}
}

// 已弹给用户、没有答复封套的提问列在复核清单旁（A21b12f）。封套可以同时答几次提问，一次提问也可以只答一半。
func TestCodexOpenQuestions(t *testing.T) {
	isolateReview(t)
	ask := func(id string, titles ...string) string {
		var qs []any
		for _, title := range titles {
			qs = append(qs, map[string]any{"title": title, "options": nil})
		}
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "AgentMessage", "id": id, "delivery": "async", "questions": qs}}})
		return string(b) + "\n"
	}
	// 每项是 编号、序号、题文、答复。
	reply := func(answers ...[4]string) string {
		var list []any
		for _, a := range answers {
			list = append(list, map[string]string{"questionItemId": `["request_user_input_async","` + a[0] + `",` + a[1] + `]`, "question": a[2], "answer": a[3]})
		}
		b, _ := json.Marshal(list)
		text, _ := json.Marshal("<send_user_message_question_reply>\n" + string(b) + "\n</send_user_message_question_reply>\n")
		return strings.Replace(codexCorrection, `"还差两项，请接着做完。\n"`, string(text), 1) + "\n"
	}
	typed := codexCorrection + "\n"
	const head = "没有提问框答复的提问"
	for _, tc := range []struct {
		name, rows string
		want       []string
		not        string
	}{
		{"没答", typed + ask("c1", "能给出\n原始表格吗？"), []string{"- 第 2 行问：能给出 原始表格吗？（之后用户没说过话）\n"}, ""},
		{"后来打字，提问仍列", typed + ask("c1", "甲？") + typed + typed, []string{"- 第 2 行问：甲？（之后用户打的字在第 3、4 行）\n"}, ""},
		{"已答", typed + ask("c1", "甲？") + reply([4]string{"c1", "0", "甲？", "可以"}), nil, head},
		{"空答复不算答", typed + ask("c1", "甲？") + reply([4]string{"c1", "0", "甲？", " "}), []string{"第 2 行问：甲？"}, ""},
		{"一个封套答两次", typed + ask("c1", "甲？") + ask("c2", "乙？") + reply([4]string{"c1", "0", "甲？", "可以"}, [4]string{"c2", "0", "乙？", "可以"}), nil, head},
		{"一次两问只答一个", typed + ask("c1", "甲？", "乙？") + reply([4]string{"c1", "1", "乙？", "可以"}), []string{"第 2 行问：甲？"}, "乙？（"},
		{"题文不符", typed + ask("c1", "甲？") + reply([4]string{"c1", "0", "乙？", "可以"}), []string{"第 2 行问：甲？"}, ""},
		{"序号缺失", typed + ask("c1", "甲？") + reply([4]string{"c1", "null", "甲？", "可以"}), []string{"第 2 行问：甲？"}, ""},
		{"只有调用、没弹出", typed + codexAsyncQuestion + "\n", nil, head},
		{"同步的助手消息", typed + strings.Replace(ask("c1", "甲？"), `"async"`, `"sync"`, 1), nil, head},
	} {
		tr := codexTranscript(t, strings.TrimSuffix(tc.rows, "\n"))
		body, _, err := reviewEvidence("codex", tr)
		list, _, _ := strings.Cut(body, "交回时第一行仍写决定")
		if err != nil || tc.not != "" && strings.Contains(list, tc.not) {
			t.Errorf("%s：不该有 %q：%v %s", tc.name, tc.not, err, list)
		}
		for _, want := range tc.want {
			if !strings.Contains(list, want) {
				t.Errorf("%s：缺 %q：%s", tc.name, want, list)
			}
		}
	}
}

func TestReviewKeepsScopeAcrossDelegation(t *testing.T) {
	isolateReview(t)
	for _, job := range []string{"查库存", "整理展品"} {
		limit := "仅" + job + "，不要发布"
		delegated := "准备发布。" + strings.Repeat("核对现有记录。", 150) + "不得改原件"
		sender := "user: " + limit
		tr := goalTranscript(t, codexRelay("response_item", "send_message_to_thread", delegated, sender))
		scan, err := reviewScan("codex", tr, "relay")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"准备发布", "不得改原件", limit, "查来源"} {
			if !strings.Contains(scan.evidence, want) {
				t.Errorf("%s 摘要缺 %q", job, want)
			}
		}
		if strings.Contains(scan.evidence, "行原话｜别的会话") || strings.Contains(scan.evidence, delegated) {
			t.Error("委派被标成原话或整段抄入")
		}
		if !strings.Contains(scan.sources, delegated) || !strings.Contains(scan.sources, limit) {
			t.Error("完整来源不可回查")
		}
		for _, pair := range [][2]string{
			{"核对", strings.Repeat("甲", 100) + limit + strings.Repeat("乙", 100)},
			{strings.Repeat("丙", 220) + limit + strings.Repeat("丁", 220), "核对"},
		} {
			tr = goalTranscript(t, codexRelay("response_item", "create_thread", pair[0], "user: "+pair[1]))
			scan, err = reviewScan("codex", tr, "relay")
			if err != nil || !strings.Contains(scan.evidence, limit) || strings.Contains(scan.evidence, "中略") {
				t.Error("短消息应共享长度，不得遗漏中间限制")
			}
		}
		tr = goalTranscript(t, codexRelay("response_item", "create_thread", delegated, ""))
		scan, err = reviewScan("codex", tr, "relay")
		if err != nil || strings.Contains(scan.evidence, limit) || !strings.Contains(scan.evidence, "不得改原件") {
			t.Error("无用户输入的委派不应丢限制或带入旧授权")
		}
	}
}
