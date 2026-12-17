package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 两平台都注册 Stop（A21b2c1）。不注册，判得再对也不运行。
// JSON 写不了注释，在这里标：hooks.json 各事件 timeout 10 秒自定，无出处，钩子实际耗时没量过（A22g 盘点-A A096～A099）。
func TestStopRegistered(t *testing.T) {
	var cfg struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string
				Args    []string
			}
		}
	}
	for path, call := range map[string]string{"hooks/hooks.json": "hook stop", "codex": "hook codex Stop"} {
		if err := json.Unmarshal([]byte(hookConfig(t, path)), &cfg); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range cfg.Hooks["Stop"] {
			for _, h := range e.Hooks {
				found = found || strings.Contains(h.Command+" "+strings.Join(h.Args, " "), call)
			}
		}
		if !found {
			t.Errorf("%s 没把 Stop 接到 %s", path, call)
		}
	}
}

const (
	sU     = `{"type":"user","message":{"content":"接着做"}}` + "\n"
	sRes   = `{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]}}` + "\n"
	sAsk   = `{"type":"assistant","message":{"content":[{"type":"text","text":"先做回放实验吗？"}]}}` + "\n"
	sDone  = `{"type":"assistant","message":{"content":[{"type":"text","text":"做完了。"}]}}` + "\n"
	sRead  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"a.go"}}]}}` + "\n"
	sEdit  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"a.go"}}]}}` + "\n"
	sBash  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}` + "\n"
	sAgent = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Agent","input":{"subagent_type":"agent-hub:checker","prompt":"停下复核"}}]}}` + "\n"
	sAuq   = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"AskUserQuestion","input":{"questions":[{"question":"用哪个"}]}}]}}` + "\n"
	sWrap  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__ccd_turn__wrap_up","input":{"recap":"做完了?","ask":"接着定做法吗"}}]}}` + "\n"
	sWrap0 = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__ccd_turn__wrap_up","input":{"recap":"做完了?"}}]}}` + "\n"
	// 回合中途人打的消息：origin 在 attachment 里，prompt 是数组、前拼平台提醒（另一台电脑 982a495e 第 7386 行的结构）
	queuedHuman = `{"type":"attachment","attachment":{"type":"queued_command","prompt":[{"type":"text","text":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>"},{"type":"text","text":"你到底在干什么！！！！！"}],"commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}` + "\n"
	// a14b3501 第 6174 行那类：在别的会话记录上跑 review（测试），不是本会话的复核
	sReviewOther = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"PowerShell","input":{"command":"& 'agent-hub.exe' review --tool claude --transcript 'x.jsonl' --session 'c57f36f8'"}}]}}` + "\n"
)

func sReview(sid string) string {
	return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"PowerShell","input":{"command":"& 'agent-hub.exe' review --tool claude --transcript 'x.jsonl' --session '` + sid + `'"}}]}}` + "\n"
}

func sWait(sid string) string {
	return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"PowerShell","input":{"command":"& 'agent-hub.exe' wait --transcript 'C:\\p\\` + sid + `.jsonl' a1"}}]}}` + "\n"
}

// 提问判据沿用旧 asked()（A17b、A21b2a）：本轮结尾、收尾工具的 ask 为准，没有收尾工具时正文最后一段的问号；不按短语猜。
func TestStopTurnAsk(t *testing.T) {
	// 真实原文：A17b 对照 B1，冒烟 S-ask1 的结尾。无问号的交回判不出，是已知上限。
	const b1 = "目标核对：对得上（痛点\"重要规则反复忘，强调后好几轮不犯，没多久又打补丁\"）。还差一件事要你定：每回合结束时自查要用 Stop 钩子，这和项目规则\"不做拦截改动的关卡\"相冲突，目标定不了，只能由你决定。"
	const sAsk1 = "如果你想加这一节，是因为现在的内容不够用，可以补两点：\n\n1. 写明需要哪个 Go 版本。\n\n要补的话告诉我，我来改。"
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		lines, last string
		want        bool
	}{
		{sU + sBash + sRes + sAsk, "", true},
		{sU, "Which one?", true},
		{sU + sAuq + sRes + sDone, "", false}, // AskUserQuestion 在回合中途已答完
		{sU + sDone + sWrap + sRes, "", true},
		{sU + sWrap + sRes + sDone, "", true}, // 收尾文字在 wrap_up 之后，不清掉 ask
		{sU + sDone + sWrap0 + sRes, "", false},
		{sU + sWrap0 + sRes, "下一步做哪个？", false}, // 调了 wrap_up 不带 ask 就是没问（A21b2a）
		{sU + sDone, "", false},
		{sU + sAsk + sU + sDone, "", false},           // 上一轮的提问
		{sU + sAsk + sBash + sRes + sDone, "", false}, // 干活中途的问句
		{sU, b1, false},
		{sU, sAsk1, false},
		{sU, "你上次问\"为什么停下来？\"\n\n已经改好，测试全过。", false},
		{sU, "改好了：\n\n```go\nx := a ? b : c\n```", false},
		{sU, "改成 `a ? b : c` 了。", false},
		{sU, "文档在 https://example.com/p?x=1 。", false},
		{sU, "[继续处理吗？](thread://id?hostId=local)", true},
		// 子会话答复末段带插件加的主会话链接，链接里的 ? 不是提问（那台电脑 96c3 12-13～14 三次误拦）。整条链接去掉：只去目标会剩"[打开主会话"，挡住上一段真问句。
		{sU, "改好了，测试全过。\n\n" + mainLink("019a0000-0000-7000-8000-000000000000"), false},
		{sU, "改好了，测试全过。" + mainLink("019a0000-0000-7000-8000-000000000000"), false},
		{sU, "要我接着改吗？\n\n" + mainLink("019a0000-0000-7000-8000-000000000000"), true},
		// 那台电脑 96c3 4 次中 2 次末段是几个链接用 · 连起来：去掉链接只剩分隔符，要退回上一段，否则上一段的真问句判不出。
		{sU, "要我接着改吗？\n\n[测试记录](out/README.md) · " + mainLink("019a0000-0000-7000-8000-000000000000"), true},
		{sU, "以上已完成本地验证。\n\n[SDK](out/a.mjs) · [APK](out/a.apk)\n\n" + mainLink("019a0000-0000-7000-8000-000000000000"), false},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "s", c.last).ask; got != c.want {
			t.Errorf("ask(%q, %q) = %v，应为 %v", c.lines, c.last, got, c.want)
		}
	}
}

// 甲：本轮最后一次本会话 review 之后还有改文件、跑命令的调用。只读工具和派子代理不算；别的会话的 review 不算；上一轮的不算。
func TestStopTurnActed(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		name, lines string
		want        bool
	}{
		{"改了文件没跑复核", sU + sEdit + sRes + sDone, true},
		{"跑了命令没跑复核", sU + sBash + sRes + sDone, true},
		{"只读", sU + sRead + sRes + sDone, false},
		{"改完跑了复核再派核查", sU + sEdit + sRes + sReview("a14b3501-sid") + sRes + sAgent + sRes + sDone, false},
		{"复核之后又改", sU + sReview("a14b3501-sid") + sRes + sEdit + sRes + sDone, true},
		{"复核后 wait 等交回", sU + sReview("a14b3501-sid") + sRes + sAgent + sRes + sWait("a14b3501-sid") + sRes + sDone, false},
		{"wait 之后又写文件", sU + strings.Replace(sWait("a14b3501-sid"), " a1", " a1; Set-Content x.go new", 1), true},
		{"先写文件再 wait", sU + strings.Replace(sWait("a14b3501-sid"), "& '", "Set-Content x.go new; & '", 1), true},
		{"改了文件再 wait", sU + sEdit + sRes + sWait("a14b3501-sid") + sRes + sDone, true},
		{"别的会话的 review", sU + sEdit + sRes + sReviewOther + sRes + sDone, true},
		{"上一轮动的手", sU + sEdit + sRes + sDone + sU + sRead + sRes + sDone, false},
		{"子代理交回不开新一轮", openTask + sEdit + sRes + handA + sDone, true},
		{"委派方新消息开新一轮", openTask + sEdit + sRes + crossU + sDone, false},
		{"平台续写提示不开新一轮", openTask + sEdit + sRes + metaU + sDone, true},
		// 中途消息之前动了手没复核，之后只回话就停：仍要拦（结构仿另一台电脑 982a495e 第 7386 行）
		{"回合中途人打的消息不开新一轮", sU + sEdit + sRes + queuedHuman + sDone, true},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "a14b3501-sid", "").acted; got != c.want {
			t.Errorf("%s：acted = %v，应为 %v", c.name, got, c.want)
		}
	}
}

// 后台等待沿用旧 waiting()（A21b5、A21b5c、A21b5d），格式取自 cdb3989e。超时用常量本身，不写死数值。
func TestStopTurnWaiting(t *testing.T) {
	const (
		launchA = `{"type":"user","message":{"content":[{"type":"tool_result","content":"Async agent launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a1"}}` + "\n"
		launchB = `{"type":"user","message":{"content":[{"type":"tool_result","content":"moved to background"}]},"toolUseResult":{"backgroundTaskId":"b1"}}` + "\n"
		stopB   = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskStop","input":{"task_id":"b1"}}]}}` + "\n"
		resumeA = `{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"{\"success\":true}"}]}]},"toolUseResult":{"success":true,"resumedAgentId":"a1"}}` + "\n"
		waitA   = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:25:00Z","content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent \"对照\" is waiting on its own background work</summary>\n</task-notification>"}` + "\n"
	)
	at := func(d time.Duration) string { // 交回（10:30:01）之后 d 的一条助手文字
		ts := time.Date(2026, 12, 3, 10, 30, 1, 0, time.UTC).Add(d).Format(time.RFC3339)
		return `{"type":"assistant","timestamp":"` + ts + `","message":{"content":[{"type":"text","text":"服务开着。"}]}}` + "\n"
	}
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		name, lines string
		want        bool
	}{
		{"派完子代理等交回", crossU + launchA + sDone, true},
		{"子代理交回", crossU + launchA + handA + sDone, false},
		{"后台 Bash 没交回", crossU + launchA + launchB + handA + sDone, true},
		{"后台 Bash 被 TaskStop 停掉", crossU + launchA + launchB + stopB + handA + sDone, false},
		{"续跑后没交回", crossU + launchA + handA + resumeA + sDone, true},
		{"中途 waiting 通知不算交回", crossU + launchA + waitA + sDone, true},
		{"waiting 后真正交回", crossU + launchA + waitA + handA + sDone, false},
		{"常驻 Bash 没到超时", crossU + launchB + handA + at(stopWaitMax-21*time.Minute), true},
		{"常驻 Bash 过了超时", crossU + launchB + handA + at(stopWaitMax), false},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "s", "").waiting; got != c.want {
			t.Errorf("%s：waiting = %v，应为 %v", c.name, got, c.want)
		}
	}
}

// 端到端：每轮提问类、甲类各拦一次；拦时要求跑本会话的 review；续跑、子代理、项目外、等后台都放行。
func TestStopHookOncePerRound(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	sid := "stop-e2e"
	claudeSession(t, dir, sid)
	tr := filepath.Join(dir, "t.jsonl")
	hook := func(lines string, extra map[string]any) string {
		t.Helper()
		os.WriteFile(tr, []byte(lines), 0o666)
		in := map[string]any{"session_id": sid, "transcript_path": tr, "cwd": dir}
		for k, v := range extra {
			in[k] = v
		}
		raw, _ := json.Marshal(in)
		var b bytes.Buffer
		if err := stopHook("claude", raw, "", &b); err != nil {
			t.Fatal(err)
		}
		var r struct{ Decision, Reason string }
		if json.Unmarshal(b.Bytes(), &r) != nil || (r.Decision == "block") != (r.Reason != "") {
			t.Fatalf("输出不是拦截：%s", b.String())
		}
		return r.Reason
	}
	// 乙（a14b3501 11:02～11:03:37 的样子）：跑了 review、复核交回后仍带 ask 问 → 拦，要求再跑本会话的 review
	yi := sU + sEdit + sRes + sReview(sid) + sRes + sAgent + sRes + sWrap
	r := hook(yi, nil)
	if !strings.Contains(r, stopAskText) || strings.Contains(r, stopActText) || !regexp.MustCompile("review --tool claude --transcript '.*' --session '"+sid+"'").MatchString(r) || strings.Contains(r, "目标核对") {
		t.Fatalf("乙应只按提问拦，给本会话 review 命令，不出目标核对：%s", r)
	}
	// 被拦后续跑那次停放行
	if r := hook(yi+sDone, map[string]any{"stop_hook_active": true}); r != "" {
		t.Fatalf("续跑应放行：%s", r)
	}
	// A21b2b 循环样本：后台 checker 交回开新回合（stop_hook_active 为假），再问不再拦
	if r := hook(yi+sAgent+handA+sWrap, nil); r != "" {
		t.Fatalf("本轮已拦过提问，再问应放行：%s", r)
	}
	// 同一轮里又动了手没复核：甲类还没拦过，拦一次；之后再停放行
	if r := hook(yi+sAgent+handA+sEdit+sRes+sDone, nil); !strings.Contains(r, stopActText) || strings.Contains(r, stopAskText) {
		t.Fatalf("甲应拦一次：%s", r)
	}
	if r := hook(yi+sAgent+handA+sEdit+sRes+sDone, nil); r != "" {
		t.Fatalf("甲已拦过，应放行：%s", r)
	}
	// 用户新消息开新一轮：动手又提问，一次拦下两类
	next := yi + sAgent + handA + sEdit + sRes + `{"type":"user","message":{"content":"按你说的改"}}` + "\n" + sBash + sRes + sAsk
	if r := hook(next, nil); !strings.Contains(r, stopAskText) || !strings.Contains(r, stopActText) {
		t.Fatalf("新一轮应同时拦两类：%s", r)
	}
	// 不该命中：只读问答、派完后台子代理等交回、子代理的停
	if r := hook(next+`{"type":"user","message":{"content":"这个函数做什么"}}`+"\n"+sRead+sRes+sDone, nil); r != "" {
		t.Fatalf("只读问答应放行：%s", r)
	}
	launch := `{"type":"user","message":{"content":[{"type":"tool_result","content":"Async agent launched"}]},"toolUseResult":{"isAsync":true,"agentId":"w1"}}` + "\n"
	if r := hook(next+`{"type":"user","message":{"content":"再做一件"}}`+"\n"+sEdit+sRes+sAgent+launch+sDone, nil); r != "" {
		t.Fatalf("后台任务没交回应放行：%s", r)
	}
	if r := hook(sU+sEdit+sRes+sAsk, map[string]any{"agent_id": "sub1", "session_id": "stop-sub"}); r != "" {
		t.Fatalf("子代理的停应放行：%s", r)
	}
}

// 没接入项目的会话照同一判据拦（A21b2c1a）：甲、乙各拦一次，只读问答放行。
func TestStopHookNoProject(t *testing.T) {
	isolateReview(t)
	out := t.TempDir() // 没有 .agent/
	tr := filepath.Join(out, "t.jsonl")
	for i, c := range []struct {
		name, lines, want string // want 空表示放行
	}{
		{"甲：动了手没复核", sU + sEdit + sRes + sDone, stopActText},
		{"乙：只读后结尾提问", sU + sRead + sRes + sAsk, stopAskText},
		{"只读问答", sU + sRead + sRes + sDone, ""},
	} {
		sid := fmt.Sprint("stop-out-", i)
		claudeSession(t, out, sid)
		os.WriteFile(tr, []byte(c.lines), 0o666)
		raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "cwd": out})
		var b bytes.Buffer
		if err := stopHook("claude", raw, "", &b); err != nil {
			t.Fatal(err)
		}
		var r struct{ Decision, Reason string }
		json.Unmarshal(b.Bytes(), &r)
		if c.want == "" && strings.TrimSpace(b.String()) != "{}" {
			t.Errorf("%s 应放行：%s", c.name, b.String())
		}
		if c.want != "" && (r.Decision != "block" || !strings.Contains(r.Reason, c.want) || !strings.Contains(r.Reason, "review --tool claude")) {
			t.Errorf("%s 未接入也应拦：%s", c.name, b.String())
		}
	}
}

// Codex：动手按 item_completed 的 CommandExecution、FileChange 认；提问看 last_assistant_message；子代理会话不管；不拦也输出空对象。
func TestCodexStopReviewEvidence(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := filepath.Join(t.TempDir(), "rollout.jsonl")
	var b bytes.Buffer
	if err := os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	cmd := func(command, output string, code int) string {
		item := map[string]any{"type": "CommandExecution", "command": []string{"pwsh", "-Command", command}, "exit_code": code, "aggregated_output": output}
		line, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(line)
	}
	wrapped := ". 'Use-CodexTemp.ps1' -SessionId '" + sid + "' -EncodedScript 'AA=='"
	plain := "agent-hub review --tool codex --transcript r --session " + sid
	ok := cmd(wrapped, "prior output\r\n"+strings.ReplaceAll(out, "\n", "\r\n"), 0)
	for _, tc := range []struct {
		name, events string
		wantAct      bool
	}{
		{"wrapped", ok, false},
		{"plain", cmd(plain, out, 0), false},
		{"wrong session", cmd(wrapped, strings.ReplaceAll(out, sid, "different"), 0), true},
		{"failed", cmd(plain, out, 1), true},
		{"mention", cmd("echo "+plain, plain, 0), true},
		{"incomplete", cmd(plain, strings.Split(out, "\n")[0], 0), true},
		{"later command", ok + "\n" + cmd("go test", "", 0), true},
		{"later edit", ok + "\n" + `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange"}}}`, true},
	} {
		if err := os.WriteFile(tr, []byte(codexCorrection+"\n"+tc.events+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		turn, _ := codexStopTurn(tr, sid, "done")
		if turn.acted != tc.wantAct || turn.round == 0 {
			t.Errorf("%s: acted=%v, want %v", tc.name, turn.acted, tc.wantAct)
		}
	}
}

func TestStopNeedsIndependentVerdict(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b)
	}
	prepare := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()})
	activity := func(kind string) string {
		return event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": kind, "agent_thread_id": "check-1"})
	}
	result := func(author, kind, verdict string) string {
		// 清单（A21b12）：第 1 行是 codexCorrection，唯一要交代的输入
		msg := "Message Type: " + kind + "\nTask name: /root\nSender: " + author + "\nPayload:\n" + verdict + "\n证据来自现场\n- 第 1 行：已做｜现场"
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": author, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		return string(b)
	}
	ok := result(name, "FINAL_ANSWER", "交付")
	run := func(code int) string { return event(map[string]any{"type": "CommandExecution", "exit_code": code}) }
	tidy := run(0)
	diagnostic := func(exit int, text string) string {
		return event(map[string]any{"type": "CommandExecution", "exit_code": exit, "aggregated_output": text})
	}
	started := `{"type":"event_msg","payload":{"type":"task_started"}}`
	report := jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "name": "send_message_to_thread",
		"output": "<codex_delegation> <source_thread_id>" + csChild + "</source_thread_id> <input>第三章写完</input> </codex_delegation>"}})
	done := activity("started") + "\n" + activity("completed") + "\n"
	// 每条链只用一个会话和一份去重记录。不能为每次 Stop 清空状态。
	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprintf("sequence-active-%v", active), func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			rows := codexCorrection + "\n" + prepare + "\n"
			check := func(extra string, resume, want bool) string {
				t.Helper()
				rows += extra
				if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "stop_hook_active": resume})
				var buf bytes.Buffer
				if err := stopHook("codex", raw, "", &buf); err != nil {
					t.Fatal(err)
				}
				var got struct{ Decision, Reason string }
				if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if (got.Decision == "block") != want {
					t.Errorf("want block %v, got %s", want, buf.String())
				}
				return got.Reason
			}
			check("", false, true)
			check(done, active, false)
			check(result(name, "FINAL_ANSWER", "继续")+"\n", active, true)
			check("", active, false)
			for _, want := range []bool{true, false} { // 判了继续，续跑里改成问用户：拦一次
				raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "stop_hook_active": active, "last_assistant_message": "用甲还是乙？"})
				var buf bytes.Buffer
				if err := stopHook("codex", raw, "", &buf); err != nil || strings.Contains(buf.String(), stopAskText) != want {
					t.Errorf("结尾提问应拦=%v：%s %v", want, buf.String(), err)
				}
			}
			var fresh bytes.Buffer
			if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &fresh); err != nil {
				t.Fatal(err)
			}
			next := strings.ReplaceAll(prepare+"\n"+done+ok+"\n", strings.TrimPrefix(name, "/root/"), reviewTask(t, fresh.String()))
			check(next, active, false)
			rows = codexCorrection + "\n"
			for _, log := range []string{prepare + "\n" + done + ok + "\n", next} {
				check(strings.Replace(log, "已做｜现场", "未做｜欠项", 1), active, true)
				check("", active, false)
			}
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			rows = codexCorrection + "\n"
			for _, log := range []string{prepare + "\n" + done + ok + "\n", next} {
				events := strings.Split(strings.TrimSpace(log), "\n")
				check(strings.Join(events[:3], "\n")+"\n", active, true)
				check("", active, false)
				reason := check(strings.Replace(events[3], "交付", "继续", 1)+"\n", active, true)
				if !strings.Contains(reason, "本次独立检查要求继续") {
					t.Error("新复核的决定被旧复核覆盖")
				}
				checkContinueOrder(t, reason)
				// 只因判继续而拦时不叫立刻复核（A21b2c1e）
				if strings.Contains(reason, "现在在") || strings.Contains(reason, "要结束这一轮时") || !strings.Contains(reason, "现在不要重派复核") {
					t.Errorf("判继续后叫会话立刻重派复核：%q", reason)
				}
				check("", active, false)
			}
			// 真实顺序也会先处理复核意见，直到命令失败才尝试结束。
			for _, action := range []string{
				event(map[string]any{"type": "CommandExecution", "exit_code": 1, "aggregated_output": "FAIL"}),
				event(map[string]any{"type": "FileChange"}),
			} {
				t.Setenv("AGENT_HUB_HOME", t.TempDir())
				rows = codexCorrection + "\n"
				check(action+"\n", false, true)
				check(prepare+"\n"+done, active, true)
				reason := check(result(name, "FINAL_ANSWER", "继续")+"\n"+action+"\n", active, true)
				if !strings.Contains(reason, "本次独立检查要求继续") {
					t.Errorf("命令或编辑覆盖了决定：%q", reason)
				}
				// 照判词动了手：先叫它接着做，不叫立刻重派；没再动手就放行，又动了手才要求复核（A21b2c1f）。
				checkContinueOrder(t, reason)
				if strings.Contains(reason, "现在在") || !strings.Contains(reason, stopActedText+"现在不要重派复核") {
					t.Errorf("照判词动手后叫会话立刻重派复核：%q", reason)
				}
				check("", active, false)
				if reason := check(action+"\n", active, true); !strings.Contains(reason, "现在在") {
					t.Errorf("接着做完再停，没要求复核：%q", reason)
				}
				check("", active, false)
				check(next, active, false)
				t.Setenv("AGENT_HUB_HOME", t.TempDir())
				rows = codexCorrection + "\n"
				check(action+"\n", false, true)
				check(next, active, false)
				check(action+"\n", active, true) // 检查明确失败或有文件编辑。
				// 等判词时动了手：判继续只叫接着做（A21b2c1f）；判交付时这两种情况都要核对。
				for verdict, now := range map[string]bool{"继续": false, "交付": true} {
					t.Setenv("AGENT_HUB_HOME", t.TempDir())
					rows = codexCorrection + "\n"
					if reason := check(prepare+"\n"+done+action+"\n"+result(name, "FINAL_ANSWER", verdict)+"\n", active, now || verdict == "继续"); strings.Contains(reason, "现在在") != now {
						t.Errorf("等判词时动了手，判%s：%q", verdict, reason)
					}
					// 等待时先停一次，不能用掉交回后对新工作的复核。
					for _, completed := range []bool{false, true} {
						t.Setenv("AGENT_HUB_HOME", t.TempDir())
						rows = codexCorrection + "\n" + prepare + "\n" + activity("started") + "\n" + action + "\n"
						finish := activity("completed") + "\n"
						if completed {
							rows += finish
							finish = ""
						}
						if r := check("", active, true); !completed && !strings.Contains(r, "等它交回") {
							t.Errorf("检查者运行中应等原派发：%q", r)
						}
						check("", active, false)
						r := check(finish+result(name, "FINAL_ANSWER", verdict)+"\n", active, now || verdict == "继续")
						if strings.Contains(r, "现在在") != now {
							t.Errorf("等待后判%s：%q", verdict, r)
						}
						if verdict == "继续" {
							check(action+"\n", active, true)
						}
						check("", active, false)
						check(next, active, false)
					}
				}
			}
		})
	}
	t.Run("successive delivery links", func(t *testing.T) {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		root := filepath.ToSlash(t.TempDir())
		rows := codexCorrection + "\n" + prepare + "\n" + done + ok + "\n"
		if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
		link := func(file string) string { return "[file](" + root + "/" + file + ")" }
		check := func(last string, want ...string) {
			t.Helper()
			turn, _ := codexStopTurn(tr, sid, last)
			reason := stopReason("codex", sid, tr, turn)
			if (reason != "") != (len(want) > 0) {
				t.Errorf("want %v, got %q", want, reason)
			}
			for _, name := range want {
				if strings.Count(reason, name) != 1 {
					t.Errorf("want %q once, got %q", name, reason)
				}
			}
		}
		a, b := link("report.md:3"), link("appendix.csv#L2")
		check(a+b+a, "report.md", "appendix.csv")
		check(b + link("report.md:4:9"))
		check(link("index.html"), "index.html")
		check(a + link("index.html"))
		if filepath.Separator == '\\' {
			check("[file](/"+root+"/style.css:3:4)", "style.css")
			check(link("style.css"))
		}
	})
	t.Run("linked delivery", func(t *testing.T) {
		root := t.TempDir()
		for _, file := range []string{"report final.md", "index.html", "report (2).md"} {
			path := filepath.Join(root, file)
			if err := os.WriteFile(path, []byte("verified"), 0600); err != nil {
				t.Fatal(err)
			}
			link := "[result](" + strings.ReplaceAll(filepath.ToSlash(path), " ", "%20") + "#L1)"
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			test := func(at time.Time, last string, want bool, action string) {
				t.Helper()
				t.Setenv("AGENT_HUB_HOME", t.TempDir())
				stamped := strings.Replace(prepare, "{", fmt.Sprintf("{\"timestamp\":%q,", at.Format(time.RFC3339Nano)), 1)
				rows := codexCorrection + "\n" + stamped + "\n" + activity("started") + "\n" + action + "\n" + activity("completed") + "\n" + ok + "\n" + action + "\n"
				if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
					t.Fatal(err)
				}
				turn, _ := codexStopTurn(tr, sid, last)
				if reason := stopReason("codex", sid, tr, turn); (reason != "") != want || (want && !strings.Contains(reason, filepath.Base(path))) {
					t.Errorf("%s: want block %v, got %q", last, want, reason)
				}
			}
			// 带行号的链接指同一个文件。漏去行号时，每次重核后答复还是这个链接，会一直拦。
			for _, at := range []string{":5", ":5:3"} {
				lined := strings.Replace(link, "#L1", at, 1)
				test(info.ModTime().Add(time.Minute), lined, false, tidy)
				test(info.ModTime().Add(-time.Minute), lined, true, tidy)
			}
			before, after := info.ModTime().Add(-time.Minute), info.ModTime().Add(time.Minute)
			tool := event(map[string]any{"type": "McpToolCall", "server": "node_repl", "tool": "js", "status": "completed"})
			test(after, link, false, tool)
			test(before, link, true, tool)
			test(info.ModTime(), link, true, tool)
			test(after, link, false, tidy)
			test(before, link, true, tidy)
			test(before, "[source](https://example.org/index.html)", false, tidy)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			test(after, link, true, tidy)
		}
	})
	for _, tc := range []struct {
		label, extra string
		block        bool
	}{
		{"prepared only", "", true},
		{"running", activity("started"), true},
		{"no answer", done, true},
		{"different checker", done + result(name+"old", "FINAL_ANSWER", "交付"), true},
		{"progress", done + result(name, "MESSAGE", "交付"), true},
		{"continue", done + result(name, "FINAL_ANSWER", "继续"), true},
		{"prose", done + result(name, "FINAL_ANSWER", "现在交付第一轮"), true},
		{"current verdict", done + ok, false},
		{"blocked", done + result(name, "FINAL_ANSWER", "阻塞"), false},
		{"later action", done + ok + "\n" + event(map[string]any{"type": "FileChange"}), true},
		// 判交付后的收尾命令（A21b2c1f1）：同一轮放行；宿主又开一轮再跑、改过文件、清单有未做的照旧拦。
		// 退出码或输出单独出现都不能证明检查失败。
		{"assertion failed then query", done + ok + "\n" + diagnostic(1, "Traceback (most recent call last):\r\nAssertionError: mismatch\r\n") + "\n" + tidy, true},
		{"failed test while waiting", activity("started") + "\n" + diagnostic(1, "--- FAIL: TestPage (0.01s)") + "\n" + activity("completed") + "\n" + ok, true},
		{"quoted failure", done + ok + "\n" + diagnostic(0, "AssertionError: old"), false},
		{"process gone", done + ok + "\n" + diagnostic(1, "Process not found"), false},
		{"tidy while waiting", activity("started") + "\n" + tidy + "\n" + activity("completed") + "\n" + ok + "\n" + tidy, false},
		{"no match while waiting", activity("started") + "\n" + run(1) + "\n" + activity("completed") + "\n" + ok, false},
		{"gone check after delivery", done + ok + "\n" + tidy + "\n" + run(1), false},
		{"report while waiting", done + report + "\n" + ok + "\n" + tidy, true},
		{"report then duplicate", done + ok + "\n" + report + "\n" + ok + "\n" + tidy, true},
		{"report before checker starts", report + "\n" + tidy + "\n" + done + ok, true},
		{"turn before checker starts", started + "\n" + tidy + "\n" + done + ok, true},
		{"tidy after delivery", done + ok + "\n" + tidy, false},
		{"tidy, then idle turn", done + ok + "\n" + tidy + "\n" + started, false},
		{"verdict in next turn, then tidy", activity("started") + "\n" + started + "\n" + activity("completed") + "\n" + ok + "\n" + tidy, false},
		{"work in next turn while waiting", activity("started") + "\n" + started + "\n" + tidy + "\n" + activity("completed") + "\n" + ok, true},
		{"work after child report", done + ok + "\n" + report + "\n" + tidy, true},
		{"work in next turn", done + ok + "\n" + started + "\n" + tidy, true},
		{"edit then tidy", done + ok + "\n" + event(map[string]any{"type": "FileChange"}) + "\n" + tidy, true},
		{"tidy after blocked", done + result(name, "FINAL_ANSWER", "阻塞") + "\n" + tidy, true},
		{"worker interrupted after review", done + ok + "\n" + event(map[string]any{"type": "SubAgentActivity", "kind": "interrupted", "agent_path": "/root/work"}), true},
		{"worker started after review", done + ok + "\n" + event(map[string]any{"type": "SubAgentActivity", "kind": "started", "agent_path": "/root/work"}), true},
		{"new message", done + ok + "\n" + codexCorrection, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			os.MkdirAll(filepath.Dir(childrenFile(sid)), 0o777)
			writeFile(childrenFile(sid), []byte(jsonBody([]childRecord{{Session: csChild}})))
			if err := os.WriteFile(tr, []byte(codexCorrection+"\n"+prepare+"\n"+tc.extra+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			turn, _ := codexStopTurn(tr, sid, "done")
			if reason := stopReason("codex", sid, tr, turn); (reason != "") != tc.block {
				t.Fatalf("want block %v; got %q", tc.block, reason)
			}
		})
	}
}

func TestWorkerInterruptionNeedsReview(t *testing.T) {
	isolateReview(t)
	interrupted := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"interrupted","agent_path":"/root/worker"}}}`
	tr := codexTranscript(t, codexCorrection, interrupted)
	turn, _ := codexStopTurn(tr, codexParentID, "done")
	if reason := stopReason("codex", codexParentID, tr, turn); reason == "" {
		t.Error("只派子代理，工作被中断，仍允许结束")
	}
	main, _, err := reviewEvidence("codex", tr)
	if err != nil || !strings.Contains(main, "/root/worker") || !strings.Contains(main, "interrupted") {
		t.Error("检查者看不到中断", err)
	}
}

func TestCodexStop(t *testing.T) {
	isolateReview(t)
	project := t.TempDir()
	mustRun(t, project, "init")
	sid := codexParentID
	if err := saveBinding(sid, projectBinding{Workspace: project, Root: project}); err != nil {
		t.Fatal(err)
	}
	cmd := func(c string) string {
		b, _ := json.Marshal(c)
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["pwsh.exe","-Command",` + string(b) + `]}}}`
	}
	review := cmd("& 'agent-hub.exe' review --tool codex --transcript 'r.jsonl' --session '" + sid + "'")
	change := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","changes":{}}}}`
	tr := filepath.Join(project, "rollout.jsonl")
	hook := func(rows []string, extra map[string]any) string {
		t.Helper()
		os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
		in := map[string]any{"session_id": sid, "transcript_path": tr, "cwd": project, "last_assistant_message": "做完了。"}
		for k, v := range extra {
			in[k] = v
		}
		raw, _ := json.Marshal(in)
		var b bytes.Buffer
		if err := codexHook("Stop", bytes.NewReader(raw), project, &b); err != nil {
			t.Fatal(err)
		}
		var r struct{ Decision, Reason string }
		if err := json.Unmarshal(b.Bytes(), &r); err != nil {
			t.Fatalf("Codex Stop 应输出 JSON：%q", b.String())
		}
		return r.Reason
	}
	if r := hook([]string{codexCorrection, cmd("go test ./...")}, nil); !strings.Contains(r, stopActText) || !strings.Contains(r, "review --tool codex") {
		t.Fatalf("跑了命令没复核应拦：%s", r)
	}
	if r := hook([]string{codexCorrection, cmd("go test ./...")}, nil); r != "" {
		t.Fatalf("同一轮甲只拦一次：%s", r)
	}
	if r := hook([]string{codexCorrection, change, review, codexCorrection}, map[string]any{"last_assistant_message": "要我接着改吗？"}); !strings.Contains(r, stopAskText) || strings.Contains(r, stopActText) {
		t.Fatalf("新一轮提问应拦、无动手：%s", r)
	}
	if r := hook([]string{codexCorrection, change, review}, nil); !strings.Contains(r, stopActText) {
		t.Fatalf("没有输出和退出码的 review 不算跑过：%s", r)
	}
	if r := hook([]string{codexCorrection, codexCorrection, change}, map[string]any{"stop_hook_active": true}); r != "" {
		t.Fatalf("续跑应放行：%s", r)
	}
	// A20e：只收主会话转话的子会话（另一台电脑 12-13 一个只收转话的子会话交付时 Stop 放行）。去掉 opensRound 里的 relayed → 红。
	relay := codexRelay("response_item", "create_thread", "主会话写的委托", "user: 做 X")
	if r := hook([]string{change, change, change, change, change, relay, cmd("go test ./...")}, nil); !strings.Contains(r, stopActText) {
		t.Fatalf("只收转话的会话跑了命令没复核应拦：%s", r)
	}
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0o600)
	if s, _ := codexStopTurn(tr, sid, "做完了。\n\n"+mainLink(sid)); s.ask {
		t.Fatal("Codex 末段只有主会话链接不算提问")
	}
	child := `{"type":"session_meta","payload":{"id":"c","parent_thread_id":"` + sid + `"}}`
	if r := hook([]string{child, codexCorrection, codexCorrection, codexCorrection, change}, nil); r != "" {
		t.Fatalf("子代理会话应放行：%s", r)
	}
	if r := hook([]string{codexCorrection, codexCorrection, codexCorrection, codexCorrection, change}, map[string]any{"agent_id": "child"}); r != "" {
		t.Fatalf("带 agent_id 应放行：%s", r)
	}
}

// 本轮派出、没交回的 agent-hub 子代理：Stop 拦一次要求 wait，不按后台等待放行；别的子代理仍放行（A21a12，用户 12-13"钩子一直挂在后台不停"）。
func TestStopWaitsHubAgent(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	launch := `{"type":"user","message":{"content":[{"type":"tool_result","content":"Async agent launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a1"}}` + "\n"
	hand := `{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n"
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	meta := func(typ string, done bool) {
		b, _ := json.Marshal(map[string]any{"agentType": typ, "finished": done})
		os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), b, 0o666)
	}
	sid := "a14b3501-sid"
	turn := func(lines string) stopTurn {
		os.WriteFile(tr, []byte(lines), 0o666)
		return claudeStopTurn(tr, sid, "")
	}
	meta("agent-hub:checker", false)
	got := turn(sU + launch + sDone)
	if len(got.hub) != 1 || got.waiting {
		t.Fatalf("复核没交回：hub=%v waiting=%v", got.hub, got.waiting)
	}
	if r := stopReason("claude", sid, tr, got); !strings.Contains(r, " wait --transcript ") || !strings.Contains(r, "a1") {
		t.Fatalf("应拦下要求 wait：%q", r)
	}
	if r := stopReason("claude", sid, tr, got); r != "" {
		t.Fatalf("一轮只拦一次：%q", r)
	}
	if got := turn(sU + launch + hand + sDone); len(got.hub) != 0 {
		t.Fatalf("交回后不再等：%v", got.hub)
	}
	meta("general-purpose", false)
	if got := turn(sU + launch + sDone); len(got.hub) != 0 || !got.waiting {
		t.Fatalf("别的子代理仍按后台等待放行：hub=%v waiting=%v", got.hub, got.waiting)
	}
	meta("agent-hub:checker", false)
	if got := turn(launch + sU + sDone); len(got.hub) != 0 {
		t.Fatalf("上一轮派的不算本轮：%v", got.hub)
	}
}

// 从命令入口验收。先让进程实际等待，再追加宿主的终态。失败也会写 finished=true。
func TestWaitCommand(t *testing.T) {
	for _, tc := range []struct {
		status, want string
		code         int
	}{
		{"completed", "已交回", 0},
		{"waiting", "已交回", 0},
		{"failed", "失败", 1},
		{"killed", "取消", 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			dir := t.TempDir()
			sub := filepath.Join(dir, "s", "subagents")
			if err := os.MkdirAll(sub, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			tr := filepath.Join(dir, "s.jsonl")
			meta := filepath.Join(sub, "agent-a1.meta.json")
			write(tr, sU)
			if tc.status == "waiting" {
				write(tr, sU+`{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a1</task-id>\n<summary>Agent is waiting on its own background work</summary>\n</task-notification>"}`+"\n")
			}
			write(meta, `{"agentType":"agent-hub:checker","finished":false}`)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "wait", "--transcript", tr, "a1")
			cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				t.Fatalf("终态到来前就退出：%v %s", err, &out)
			case <-time.After(250 * time.Millisecond):
			}
			if tc.status == "waiting" {
				// 父记录不再追加。已启动的 wait 仍须发现迟到的交回。
				write(filepath.Join(sub, "agent-a1.jsonl"), claudeHandback("late", "完成", true))
				if err := <-done; err != nil || !strings.Contains(out.String(), "已交回") {
					t.Fatalf("迟到的交回：%v %s", err, &out)
				}
				return
			}
			if tc.status != "killed" {
				write(filepath.Join(sub, "agent-a1.jsonl"), sDone)
				write(meta, `{"agentType":"agent-hub:checker","finished":true}`)
			}
			f, err := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			_, err = fmt.Fprintf(f, `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a1</task-id>\n<status>%s</status>\n</task-notification>"}`+"\n", tc.status)
			if f.Close() != nil || err != nil {
				t.Fatal("写入终态失败")
			}
			err = <-done
			if cmd.ProcessState.ExitCode() != tc.code || !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "a1") || tc.code != 0 && strings.Contains(out.String(), "已交回") {
				t.Fatalf("等待结果不符：%v %s", err, &out)
			}
		})
	}
}

func claudeHandback(id, message string, success bool) string {
	b, _ := json.Marshal(message)
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-15T10:00:02Z","message":{"content":[{"type":"tool_use","id":"%s","name":"SubagentHandback","input":{"message":%s}}]}}
{"type":"user","timestamp":"2026-12-15T10:00:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"%s","content":"{\"success\":%t}"}]}}
`, id, b, id, success)
}

func TestClaudeHandback(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	const sid = "test-handback"
	tr := filepath.Join(t.TempDir(), sid+".jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	child := filepath.Join(sub, "agent-a1.jsonl")
	write(filepath.Join(sub, "agent-a1.meta.json"), `{"agentType":"agent-hub:checker"}`)
	launch := sU + sReview(sid) + `{"type":"user","timestamp":"2026-12-15T10:00:01Z","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"a1","prompt":"停下复核"}}` + "\n"
	waiting := `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-15T10:00:04Z","content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent is waiting on its own background work</summary>\n</task-notification>"}` + "\n"
	resume := `{"type":"user","timestamp":"2026-12-15T10:00:05Z","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"resumedAgentId":"a1"}}` + "\n"
	again := launch + waiting + resume + strings.Replace(waiting, "04Z", "06Z", 1)
	done := claudeHandback("a", "交付\n- 第 1 行：已做｜完成", true)
	todo := claudeHandback("b", "继续\n- 第 1 行：未做｜补测", true)
	failed := claudeHandback("c", "交付\n- 第 1 行：已做｜完成", false)
	old, oldPoll := waitMax, waitPoll
	waitMax, waitPoll = 50*time.Millisecond, 10*time.Millisecond
	defer func() { waitMax, waitPoll = old, oldPoll }()
	for _, tc := range []struct {
		name, parent, log, gap string
		wait                   bool
	}{
		{"旧交回", again, done, "", true},
		{"调用早于续跑，结果在续跑后", again, strings.Replace(done, "03Z", "07Z", 1), "", true},
		{"调用编号不符", launch + waiting, strings.Replace(done, "\"tool_use_id\":\"a\"", "\"tool_use_id\":\"x\"", 1), "", true},
		{"失败不能覆盖成功", launch + waiting, todo + failed + sDone, "未做", false},
		{"已完成也不采信失败", launch + handA, todo + failed, "未做", false},
		{"续跑后成功", again, todo + strings.ReplaceAll(done, "10:00:", "10:01:"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tr, tc.parent)
			write(child, tc.log)
			got := claudeStopTurn(tr, sid, "")
			if (len(got.hub) != 0) != tc.wait || (got.list != "") != (tc.gap != "") || !strings.Contains(got.list, tc.gap) {
				t.Errorf("hub=%v list=%q", got.hub, got.list)
			}
			err := waitAgents([]string{"--transcript", tr, "a1"}, &bytes.Buffer{})
			if (err != nil) != tc.wait || err != nil && !strings.Contains(err.Error(), "超时") {
				t.Errorf("wait=%v", err)
			}
		})
	}
	write(child, done)
	for _, parent := range []string{launch, again} {
		write(tr, parent)
		if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); !strings.Contains(r, " wait ") {
			t.Errorf("每次派发或续跑分别提醒：%q", r)
		}
	}
	// 父记录只报 waiting。迟到的成功交回要采用，新输入来了以后才到的也算：它答的是派出时的清单（A21b12c）。新输入第 5 行仍要交代。
	next := `{"type":"user","timestamp":"2026-12-15T10:02:00Z","message":{"content":"下一件事"}}` + "\n"
	write(tr, launch+waiting+next)
	for _, tc := range []struct{ log, want string }{
		{strings.ReplaceAll(done, "10:00:", "10:01:"), "[5]"},
		{strings.ReplaceAll(done, "10:00:", "10:03:"), "[5]"},
		{done + strings.ReplaceAll(todo, "10:00:", "10:01:"), "[1 5]"},
	} {
		write(child, tc.log)
		_, _, must, _, err := reviewScan("claude", tr, sid)
		if err != nil || fmt.Sprint(must) != tc.want {
			t.Errorf("迟到交回，清单应为 %s，得到 %v %v", tc.want, must, err)
		}
	}
}

func TestWaitAgents(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(tr, []byte(handA), 0600)
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(sDone), 0600)
	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
	os.WriteFile(filepath.Join(sub, "agent-a2.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
	old, oldPoll := waitMax, waitPoll
	waitMax, waitPoll = 50*time.Millisecond, 10*time.Millisecond
	defer func() { waitMax, waitPoll = old, oldPoll }()
	var b bytes.Buffer
	if err := waitAgents([]string{"--transcript", tr, "a1"}, &b); err != nil || !strings.Contains(b.String(), "已交回") {
		t.Fatalf("已结束：%v %q", err, b.String())
	}
	b.Reset()
	if err := waitAgents([]string{"--transcript", tr, "a1", "a2"}, &b); err == nil || !strings.Contains(err.Error(), "a2") || !strings.Contains(err.Error(), "超时") || strings.Contains(b.String(), "已交回") {
		t.Fatalf("没结束要报超时：%v %q", err, b.String())
	}
	os.WriteFile(tr, []byte(strings.ReplaceAll(handA, "a1", "a2")), 0600)
	if err := waitAgents([]string{"--transcript", tr, "a2"}, &b); err == nil || !strings.Contains(err.Error(), "未找到回信") {
		t.Fatalf("完成通知没有对应回信：%v %q", err, b.String())
	}

	// A21b12a：子代理已交回、自己的后台命令没结束，平台只发 waiting 通知。按一次真实停下复核的记录结构造。
	waiting := `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a3</task-id>\n<status>completed</status>\n<summary>Agent \"停下复核\" is waiting on its own background work</summary>\n</task-notification>"}` + "\n"
	handback := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_h","name":"SubagentHandback","input":{"message":"提问\n依据"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"tool_use_id":"toolu_h","type":"tool_result","content":[{"type":"text","text":"{\"success\":true,\"message\":\"Report delivered to your caller.\"}"}]}]}}` + "\n"
	os.WriteFile(tr, []byte(waiting), 0600)
	os.WriteFile(filepath.Join(sub, "agent-a3.jsonl"), []byte(handback), 0600)
	b.Reset()
	if err := waitAgents([]string{"--transcript", tr, "a3"}, &b); err != nil || !strings.Contains(b.String(), "已交回") {
		t.Fatalf("已交回、只剩自己的后台命令，应算交回：%v %q", err, b.String())
	}
	os.WriteFile(filepath.Join(sub, "agent-a3.jsonl"), []byte(sDone), 0600)
	if err := waitAgents([]string{"--transcript", tr, "a3"}, &b); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("没交回的 waiting 不算结束：%v %q", err, b.String())
	}
}

// A21b12：停下复核清单按程序列的输入行机械核，判词写"交付"也不算数。
func TestListGap(t *testing.T) {
	must, all := []int{3, 9}, map[int]bool{3: true, 7: true, 9: true}
	for _, tc := range []struct {
		name, reply string
		block       bool
	}{
		{"都做了", "交付\n- 第 3 行：已做｜a.go\n- 第 9 行：已做｜测试", false},
		{"粗体判词", "**交付**\n- 第 3 行：用户说不做｜第 7 行\n- 第 9 行：已做｜a", false},
		{"不能用更早的输入撤销", "交付\n- 第 3 行：已做｜a\n- 第 9 行：用户说不做｜第 7 行", true},
		{"不能自引", "交付\n- 第 3 行：已做｜a\n- 第 9 行：已被取代｜第 9 行", true},
		{"没有证据", "交付\n- 第 3 行：已做｜ \n- 第 9 行：已做｜a", true},
		{"标签没有分隔符", "交付\n- 第 3 行：已做\n- 第 9 行：已做｜a", true},
		{"引用不是清单", "交付\n上次写了第 3 行：已做｜a\n- 第 9 行：已做｜a", true},
		{"重复条目", "交付\n- 第 3 行：已做｜a\n- 第 3 行：已做｜b\n- 第 9 行：已做｜a", true},
		{"未知判词", "通过\n- 第 3 行：已做｜a\n- 第 9 行：已做｜a", true},
		{"未做", "交付\n- 第 3 行：已做｜a\n- 第 9 行：未做｜没复测", true},
		{"漏列", "交付\n- 第 3 行：已做｜a", true},
		{"没有清单", "交付\n都做完了", true},
		{"不做引的不是输入", "交付\n- 第 3 行：已做｜a\n- 第 9 行：用户说不做｜第 8 行", true},
		{"报告改题引用两条补充", "交付\n- 第 3 行：已被取代｜第 7、9 行\n- 第 9 行：已做｜报告", false},
		{"报告混入代理转述", "交付\n- 第 3 行：已被取代｜第 7、8、9 行\n- 第 9 行：已做｜报告", true},
		{"取消发布两次确认", "交付\n- 第 3 行：用户说不做｜第 7 、 9 行\n- 第 9 行：已做｜取消发布", false},
		{"取消发布混入自引", "交付\n- 第 3 行：用户说不做｜第 7、3 行\n- 第 9 行：已做｜取消发布", true},
		{"空行号", "交付\n- 第 3 行：已被取代｜第 7、、9 行\n- 第 9 行：已做｜报告", true},
		{"取代没引行", "交付\n- 第 3 行：已被取代｜后来改了\n- 第 9 行：已做｜a", true},
		{"交付却待用户", "交付\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜要用户的账号", true},
		{"提问且待用户", "提问\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜要用户的账号", false},
		{"做不到可以交付（A21b12g）", "交付\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜差 5 毫秒，三种办法都量过", false},
		{"做不到缺依据", "交付\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜ ", true},
		{"还有未做却判提问", "提问\n- 第 3 行：未做｜没复测\n- 第 9 行：待用户｜要用户的账号", true},
		{"阻塞却待用户（A21b12a）", "阻塞\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜缺改网络配置的授权", true},
		{"继续且待用户", "继续\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜要用户的账号", false},
		{"清单外的更早输入标未做", "交付\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 第 7 行：未做｜本轮材料里没证据", false},
	} {
		if got := listGap(tc.reply, must, all); (got != "") != tc.block {
			t.Errorf("%s: want block %v, got %q", tc.name, tc.block, got)
		}
	}
}

// Claude：读本轮 review 之后交回的停下复核的最后回复；没派复核也拦一次。
func TestStopClaudeList(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	sid := "a14b3501-sid"
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
	launch := `{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"a1","prompt":"停下复核，摘要文件 x"}}` + "\n"
	hand := `{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n"
	reply := func(msg string) {
		os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(claudeHandback("call", msg, true)), 0o666)
	}
	run := func(lines string) string {
		os.WriteFile(tr, []byte(lines), 0o666)
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		return claudeStopTurn(tr, sid, "").list
	}
	full := sU + sReview(sid) + sRes + sAgent + launch + hand + sDone
	reply("交付\n- 第 1 行：已做｜a.go")
	for _, c := range []struct{ end, want string }{
		{strings.Replace(hand, "completed", "failed", 1), "失败"},
		{strings.Replace(hand, "completed", "killed", 1), "取消"},
		{`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskStop","input":{"task_id":"a1"}}]}}` + "\n", "取消"},
	} {
		if got := run(strings.Replace(full, hand, c.end, 1)); !strings.Contains(got, c.want) || !strings.Contains(got, "重派") {
			t.Errorf("中断前的答复不能当成交付：%q", got)
		}
	}
	os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"交付\n- 第 1 行：已做｜a.go"}]}}`), 0600)
	if got := run(full); got != "" {
		t.Fatalf("清单合格应放行：%q", got)
	}
	reply("交付\n- 第 1 行：未做｜没复测")
	if got := run(full); !strings.Contains(got, "第 1 行未做") {
		t.Fatalf("未做应拦：%q", got)
	}
	os.WriteFile(tr, []byte(full), 0o666)
	turn := claudeStopTurn(tr, sid, "")
	if r := stopReason("claude", sid, tr, turn); !strings.Contains(r, "第 1 行未做") || strings.Contains(r, "现在在") {
		t.Fatalf("Stop 应拦，只有未做时不叫立刻复核（A21b2c1e）：%q", r)
	}
	if r := stopReason("claude", sid, tr, turn); r != "" {
		t.Fatalf("清单一轮只拦一次：%q", r)
	}
	// 照判词动了手也先叫它接着做，又动了手才要求复核（A21b2c1f）。
	os.RemoveAll(filepath.Join(hubHome(), "sessions"))
	for i, want := range []string{stopActedText + "现在不要重派", "", "现在在"} {
		if i != 1 {
			full += sBash + sRes + sDone
		}
		os.WriteFile(tr, []byte(full), 0o666)
		if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); (r == "") != (want == "") || !strings.Contains(r, want) {
			t.Fatalf("动手后第 %d 次停，要 %q：%q", i+1, want, r)
		}
	}
	// 本轮已因提问拦过，又带着提问停：照旧立刻复核。
	os.RemoveAll(filepath.Join(hubHome(), "sessions"))
	stopReason("claude", sid, tr, stopTurn{round: 1, ask: true})
	if r := stopReason("claude", sid, tr, stopTurn{round: 1, ask: true, acted: true, actedAt: 9, list: listTodo + "第 1 行未做。"}); !strings.Contains(r, "现在在") {
		t.Fatalf("又提问应叫立刻复核：%q", r)
	}
	if got := run(sU + sReview(sid) + sRes + sDone); !strings.Contains(got, "没有派停下复核") {
		t.Fatalf("跑了 review 没派复核应拦：%q", got)
	}
	// 没派复核、清单漏列都是复核本身无效，照旧叫立刻复核（A21b2c1e）
	for _, list := range []string{"这一轮跑了 review，之后没有派停下复核。", listGap("交付", []int{1}, map[int]bool{1: true})} {
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		if r := stopReason("claude", sid, tr, stopTurn{round: 1, list: list}); !strings.Contains(r, "现在在") {
			t.Fatalf("复核无效应叫立刻复核：%q", r)
		}
	}
	if got := run(sU + sReview(sid) + sRes + launch + hand + sReview(sid) + sRes + sDone); !strings.Contains(got, "没有派停下复核") {
		t.Fatalf("复核派在最后一次 review 之前，不算：%q", got)
	}
	if got := run(sU + sBash + sRes + sDone); got != "" {
		t.Fatalf("没跑 review 不查清单：%q", got)
	}
}

// Codex：判词"交付"但清单有未做，或没有清单，Stop 拦一次。
func TestStopCodexList(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b)
	}
	activity := func(kind string) string {
		return event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": kind, "agent_thread_id": "check-1"})
	}
	result := func(payload string) string {
		msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n" + payload
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		return string(b)
	}
	prepare := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()})
	for _, tc := range []struct {
		payload string
		block   bool
	}{
		{"交付\n- 第 1 行：已做｜现场", false},
		{"交付\n- 第 1 行：未做｜没复测", true},
		{"交付\n证据来自现场", true},
	} {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		rows := codexCorrection + "\n" + prepare + "\n" + activity("started") + "\n" + activity("completed") + "\n" + result(tc.payload) + "\n"
		os.WriteFile(tr, []byte(rows), 0600)
		turn, _ := codexStopTurn(tr, sid, "done")
		r := stopReason("codex", sid, tr, turn)
		if (r != "") != tc.block || (tc.block && !strings.Contains(r, "清单")) {
			t.Errorf("%q: want block %v, got %q", tc.payload, tc.block, r)
		}
		if tc.block {
			if r := stopReason("codex", sid, tr, turn); r != "" {
				t.Errorf("一轮只拦一次：%q", r)
			}
			os.WriteFile(tr, []byte(rows+event(map[string]any{"type": "CommandExecution", "exit_code": 0})+"\n"), 0600)
			turn, _ = codexStopTurn(tr, sid, "done")
			if r := stopReason("codex", sid, tr, turn); !strings.Contains(r, stopActText) {
				t.Errorf("清单没交代清，补做以后没要求重核：%q", r)
			}
		}
	}
	main, _, err := reviewEvidence("codex", tr)
	if err != nil || !strings.Contains(main, "停下复核清单要逐条交代的输入\n\n第 1 行") {
		t.Fatalf("材料应列出要交代的输入：%v", err)
	}
}

// 同一轮上次停下复核判继续、不到期限时，review 不再派复核；过了期限或有新输入照派（A21b2c1e）
func TestReviewReusesRecentContinue(t *testing.T) {
	isolateReview(t)
	defer func() { now = time.Now }()
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"timestamp": "2026-12-14T22:57:23Z", "type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b)
	}
	msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n继续\n- 第 1 行：未做｜还差"
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
	rows := codexCorrection + "\n" + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) + "\n" +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "c1"}) + "\n" +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "c1"}) + "\n" + string(b) + "\n"
	run := func(rows string, at string) string {
		os.WriteFile(tr, []byte(rows), 0o600)
		now = func() time.Time { v, _ := time.Parse(time.RFC3339, at); return v }
		var o bytes.Buffer
		if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &o); err != nil {
			t.Fatal(err)
		}
		return o.String()
	}
	if got := run(rows, "2026-12-14T22:58:33Z"); strings.Contains(got, "task_name") || !strings.Contains(got, "不派复核") {
		t.Fatalf("判继续 70 秒后重跑应沿用：%s", got)
	} else {
		checkContinueOrder(t, got)
	}
	for _, item := range []map[string]any{
		{"type": "FileChange"},
		{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "results"},
		{"type": "SubAgentActivity", "agent_path": "/root/fix", "kind": "completed"},
	} {
		if got := run(rows+event(item)+"\n", "2026-12-14T22:58:33Z"); !strings.Contains(got, "task_name") {
			t.Fatalf("有新动作 %v 却沿用旧复核：%s", item, got)
		}
	}
	// 等判词时跑的命令不算新动作，照样沿用；改了文件就派新复核（A21b2c1f）。
	waited := func(item map[string]any) string {
		return strings.Replace(rows, string(b)+"\n", event(item)+"\n"+string(b)+"\n", 1)
	}
	if got := run(waited(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "cleaned"}), "2026-12-14T22:58:33Z"); strings.Contains(got, "task_name") {
		t.Fatalf("等判词时跑了命令，判继续后应沿用：%s", got)
	}
	if got := run(waited(map[string]any{"type": "FileChange"}), "2026-12-14T22:58:33Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("等判词时改了文件，应派新复核：%s", got)
	}
	if got := run(rows, "2026-12-14T23:20:00Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("过了期限应派新复核：%s", got)
	}
	if got := run(rows+codexCorrection+"\n", "2026-12-14T22:58:33Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("有新输入应派新复核：%s", got)
	}
}

// 更早的停下复核标了未做、之后被新输入挤出清单的行，下一次清单照样要交代（A21b12a）。
func TestStopListCarriesOpen(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	sid := "a14b3501-sid"
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	check := func(id, msg string) string {
		os.WriteFile(filepath.Join(sub, "agent-"+id+".meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
		os.WriteFile(filepath.Join(sub, "agent-"+id+".jsonl"), []byte(claudeHandback("call", msg, true)), 0o666)
		return sReview(sid) + sRes + sAgent +
			`{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"` + id + `","prompt":"停下复核，摘要文件 x"}}` + "\n" +
			`{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>` + id + `</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n" + sDone
	}
	next := `{"type":"user","message":{"content":"另一件事"}}` + "\n"
	for _, tc := range []struct {
		second string
		want   string
	}{
		{"交付\n- 第 8 行：已做｜x", "漏了第 1 行"},
		{"交付\n- 第 8 行：已做｜x\n- 第 1 行：未做｜还没达标", "第 1 行未做"},
		{"交付\n- 第 8 行：已做｜x\n- 第 1 行：已做｜y", ""},
	} {
		os.WriteFile(tr, []byte(sU+check("a1", "继续\n- 第 1 行：未做｜没复测")+next+check("a2", tc.second)), 0o666)
		got := claudeStopTurn(tr, sid, "").list
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%q: want %q, got %q", tc.second, tc.want, got)
		}
	}
	// 清单先列等待项，继续做的顺序以检查者的动作和用户最新要求为准。
	pending := check("a2", "继续\n先复测，等原件到手再对照。\n- 第 1 行：待用户｜缺原件\n- 第 8 行：未做｜复测")
	if err := os.WriteFile(tr, []byte(sU+check("a1", "继续\n- 第 1 行：未做｜缺原件")+next+pending), 0600); err != nil {
		t.Fatal(err)
	}
	turn := claudeStopTurn(tr, sid, "")
	reason := stopReason("claude", sid, tr, turn)
	checkContinueOrder(t, reason)
	if !strings.Contains(reason, "第 8 行未做") || strings.Contains(reason, "现在在") || stopReason("claude", sid, tr, turn) != "" {
		t.Fatalf("混合待办应先做可做项，且同一提醒只发一次：%s", reason)
	}
	// 标过已做的更早输入不带：早已交付的行列进来会误拦（监控 12-14 回放 5623、6707）
	os.WriteFile(tr, []byte(sU+check("a1", "交付\n- 第 1 行：已做｜x")+next+check("a2", "交付\n- 第 8 行：已做｜x")), 0o666)
	if got := claudeStopTurn(tr, sid, "").list; got != "" {
		t.Errorf("已做的更早输入不该进清单：%q", got)
	}
	// 失败、其他角色和错误委托的回信即使写了已做，也不能销项。
	for _, why := range []string{"failed", "wrong role", "other session"} {
		rows := check("a1", "交付\n- 第 1 行：已做｜x")
		switch why {
		case "failed":
			rows = strings.Replace(rows, "<status>completed", "<status>failed", 1)
		case "wrong role":
			os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:worker","finished":true}`), 0o666)
		case "other session":
			rows = strings.Replace(rows, sid, "other-session", 1)
		}
		os.WriteFile(tr, []byte(sU+rows+next+check("a2", "交付\n- 第 8 行：已做｜x")), 0o666)
		if got := claudeStopTurn(tr, sid, "").list; !strings.Contains(got, "漏了第 1 行") {
			t.Errorf("%s 不能消掉第 1 行：%q", why, got)
		}
	}
}

func TestStopCodexListCarriesOpen(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	round := reviewRoundWriter(t, tr, sid)
	// 首次复核前连发三条。之后即使检查者漏写、重复写，未核实的中间一条也不能消失。
	burst := strings.Repeat(codexCorrection+"\n", 3)
	last := "- 第 3 行：已做｜报告"
	check := func(log, want, gap string) {
		t.Helper()
		if err := os.WriteFile(tr, []byte(log), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, must, _, err := reviewScan("codex", tr, sid)
		if err != nil || fmt.Sprint(must) != want {
			t.Fatalf("要核对 %s，实际 %v，错误 %v", want, must, err)
		}
		turn, _ := codexStopTurn(tr, sid, "")
		if gap == "" && turn.list != "" || !strings.Contains(turn.list, gap) {
			t.Fatalf("应含 %q，实际 %q", gap, turn.list)
		}
	}
	check(burst, "[1 2 3]", "")
	// 只有重复行或没有清单时，复核被拦的草稿不能把上轮输入变成旧历史。
	draft := `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"已做"}]}}` + "\n"
	for _, report := range []string{"交付", "交付\n- 第 2 行：已做｜A\n- 第 2 行：已做｜A"} {
		log := round(burst, report) + draft + codexCorrection + "\n"
		check(log, "[1 2 3 9]", "")
	}

	missed := round(burst, "交付\n- 第 1 行：已做｜导入\n"+last)
	check(missed, "[2 3]", "漏了第 2 行")
	ok := "- 第 2 行：已做｜导出结果\n"
	double := round(missed, "交付\n"+ok+ok+last)
	check(double, "[2 3]", "重复列出第 2 行")
	check(round(double, "交付\n"+ok+last), "[3]", "")

	first := round(codexCorrection+"\n", "继续\n- 第 1 行：未做｜没达标")
	later := strings.Replace(codexCorrection, "没做完你为什么停下来", "先做长测", 1) + "\n"
	n := strings.Count(first, "\n") + 1
	rows := round(first+later, "阻塞\n- 第 "+strconv.Itoa(n)+" 行：已做｜长测跑完")
	os.WriteFile(tr, []byte(rows), 0600)
	turn, _ := codexStopTurn(tr, sid, "done")
	if !strings.Contains(turn.list, "漏了第 1 行") {
		t.Fatalf("被新输入挤出清单的未做行应带下去：%q", turn.list)
	}
	// 当场拒绝后，下一份材料必须仍有第 1 行。用真实 review 生成任务名和下一份材料。
	relay := codexRelay("response_item", "send_message_to_thread", "我还在查资料", "") + "\n"
	next := "- 第 6 行：已做｜验收记录"
	for _, tc := range []struct {
		name, input, payload string
		keep                 bool
	}{
		{"错误引用", later, "交付\n- 第 1 行：已被取代｜第 9999 行\n" + next, true},
		{"纯转述", relay, "交付\n- 第 1 行：用户说不做｜第 6 行\n" + next, true},
		{"漏列别的行，本行照销", later, "交付\n- 第 1 行：已做｜验收记录", false},
		{"别的行无效，本行照销", later, "交付\n- 第 1 行：已做｜验收记录\n- 第 6 行：已做｜", false},
		{"未知判词", later, "好\n- 第 1 行：已做｜验收记录\n" + next, true},
		{"用户取代", strings.Replace(later, "先做长测", "取消上一项，只做长测", 1), "交付\n- 第 1 行：已被取代｜第 6 行\n" + next, false},
		{"启动与完成线程不同", later, "交付\n- 第 1 行：已做｜验收记录\n" + next, true},
		{"未派出的检查者", later, "交付\n- 第 1 行：已做｜验收记录\n" + next, true},
	} {
		log := round(first+tc.input, tc.payload)
		lines := strings.Split(log, "\n")
		switch tc.name {
		case "启动与完成线程不同":
			lines[8] = strings.Replace(lines[8], "t/root/", "another/root/", 1)
		case "未派出的检查者":
			lines[9] = strings.ReplaceAll(lines[9], "agent_hub_checker_stop__", "agent_hub_checker_stop__other")
		}
		os.WriteFile(tr, []byte(strings.Join(lines, "\n")), 0600)
		var out bytes.Buffer
		if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".review.md"))
		if err != nil || strings.Contains(string(body), "清单要逐条交代的输入\n\n第 1、6 行") != tc.keep {
			t.Errorf("%s：下一份材料应保留第 1 行=%v，读取错误=%v", tc.name, tc.keep, err)
		}
		// 上次的未做理由写在清单里，复核者不用去翻下面的摘录（A21b12c）。
		list, _, _ := strings.Cut(string(body), "交回时第一行只写判词")
		if strings.Contains(list, "- 第 1 行上次标未做｜") != tc.keep {
			t.Errorf("%s：清单里应有第 1 行上次的未做理由=%v：%s", tc.name, tc.keep, list)
		}
	}
	// 复核派出以后、判词到达以前来了新输入：标法照记，新输入照列（A21b12c）。
	for _, tc := range []struct{ payload, want string }{
		{"继续\n- 第 1 行：未做｜缺长测", "第 1、4 行"},
		{"交付\n- 第 1 行：已做｜验收记录", "第 4 行"},
	} {
		lines := strings.SplitAfter(round(codexCorrection+"\n", tc.payload), "\n")
		os.WriteFile(tr, []byte(strings.Join(lines[:3], "")+later+strings.Join(lines[3:], "")), 0600)
		body, _, _, _, err := reviewScan("codex", tr, sid)
		list, _, _ := strings.Cut(body, "交回时第一行只写判词")
		if err != nil || !strings.Contains(list, "输入\n\n"+tc.want) || strings.Contains(list, "第 1 行上次标未做｜缺长测") != strings.HasPrefix(tc.payload, "继续") {
			t.Errorf("复核中途来新输入，清单应为 %s：%v %s", tc.want, err, list)
		}
	}
	// 反复未做时，材料列出历次复核叫做的事，最近 5 次；判交付的不算（A21b12d3）。
	orders := codexCorrection + "\n"
	for i := 1; i <= stuckAfter; i++ {
		form := "继续\n动作：再查第 %d 处\n- 第 1 行：未做｜仍差 5 分"
		if i == 4 { // 清单和依据写在动作前面
			form = "继续\n清单：\n- 第 1 行：未做｜仍差 5 分\n依据：步骤 7\n动作：再查第 %d 处"
		}
		if i == stuckAfter {
			line := strings.Count(orders, "\n") + 1
			orders = round(orders+later, fmt.Sprintf("继续\n动作：修复按钮\n- 第 1 行：待用户｜缺报告来源\n- 第 %d 行：未做｜按钮无效", line))
			form += fmt.Sprintf("\n- 第 %d 行：已做｜按钮可用", line)
		}
		orders = round(orders, fmt.Sprintf(form, i))
	}
	orders = round(orders, "交付\n动作：收尾\n- 第 1 行：未做｜仍差 5 分")
	os.WriteFile(tr, []byte(orders+later), 0600)
	if body, _, _, _, err := reviewScan("codex", tr, sid); err != nil || !strings.Contains(body, "最近 5 次复核叫做的事，从旧到新：\n- 动作：再查第 4 处\n- 动作：再查第 5 处\n") || !strings.Contains(body, "- 动作：再查第 8 处\n"+stuckRule) {
		t.Errorf("材料没列历次复核叫做的事：%v %.1500s", err, body)
	}
	// 同次检查有两个欠项，动作只列一次。销项后同一行再欠，不带回旧动作。
	both := codexCorrection + "\n" + later
	for i := 1; i <= stuckAfter; i++ {
		both = round(both, fmt.Sprintf("继续\n动作：共同核对%d\n- 第 1 行：未做｜报告\n- 第 2 行：未做｜网页", i))
	}
	if err := os.WriteFile(tr, []byte(both), 0600); err != nil {
		t.Fatal(err)
	}
	body, _, _, _, err := reviewScan("codex", tr, sid)
	_, section, _ := strings.Cut(body, stuckHead)
	section, _, _ = strings.Cut(section, stuckRule)
	if err != nil || strings.Count(section, "共同核对8") != 1 || !strings.Contains(section, "共同核对4") {
		t.Errorf("同一次复核重复列动作：%v %s", err, section)
	}
	for range 2 {
		both = round(both, "交付\n- 第 1 行：已做｜归档\n- 第 2 行：已做｜发布")
	}
	for range stuckAfter {
		both = round(both, "继续\n- 第 1 行：未做｜新版本缺来源")
	}
	if err := os.WriteFile(tr, []byte(both), 0600); err != nil {
		t.Fatal(err)
	}
	body, _, _, _, err = reviewScan("codex", tr, sid)
	_, section, _ = strings.Cut(body, stuckHead)
	section, _, _ = strings.Cut(section, stuckRule)
	if err != nil || !strings.Contains(section, "新版本缺来源") || strings.Contains(section, "共同核对") {
		t.Errorf("已经结清的动作又出现：%v %s", err, section)
	}
	// 误标过已做的行，后面的复核又标未做：最后一次标法为准，还要列（A21b12c）。
	os.WriteFile(tr, []byte(round(round(codexCorrection+"\n", "交付\n- 第 1 行：已做｜只查了最差一轮")+later, "继续\n- 第 1 行：未做｜其余几轮没查\n- 第 6 行：已做｜长测报告")+later), 0600)
	if body, _, _, _, err := reviewScan("codex", tr, sid); err != nil || !strings.Contains(body, "输入\n\n第 1、11 行") || !strings.Contains(body, "- 第 1 行上次标未做｜其余几轮没查\n") {
		t.Errorf("误标已做后又标未做的行应留在清单：%v %.400s", err, body)
	}
	// 已销的行被补标待用户（它要的同意还没答），下一份清单要再列（A21b12f）。
	os.WriteFile(tr, []byte(round(round(codexCorrection+"\n", "交付\n- 第 1 行：已做｜验收记录")+later, "提问\n- 第 6 行：已做｜长测报告\n- 第 1 行：待用户｜第 2 行的提问未答")+later), 0600)
	if body, _, _, _, err := reviewScan("codex", tr, sid); err != nil || !strings.Contains(body, "输入\n\n第 1、11 行") {
		t.Errorf("补标待用户的已销行应重新列出：%v %.400s", err, body)
	}
	// 做不到的行留在清单里，带着依据；以后标未做就改回来（A21b12g）。委派来的行同样处理。
	for _, input := range []string{codexCorrection + "\n", relay} {
		gone := round(input, "交付\n- 第 1 行：做不到｜差 5 毫秒，三种办法都量过") + later
		os.WriteFile(tr, []byte(gone), 0600)
		if body, _, _, _, err := reviewScan("codex", tr, sid); err != nil || !strings.Contains(body, "输入\n\n第 1、6 行") || !strings.Contains(body, "- 第 1 行上次标做不到｜差 5 毫秒，三种办法都量过\n") {
			t.Errorf("做不到的行应留在清单：%v %.500s", err, body)
		}
		os.WriteFile(tr, []byte(round(gone, "交付\n- 第 1 行：未做｜又有新办法\n- 第 6 行：已做｜长测报告")), 0600)
		if turn, _ := codexStopTurn(tr, sid, "done"); !strings.Contains(turn.list, "第 1 行未做") {
			t.Errorf("做不到应能改回未做：%q", turn.list)
		}
	}
	// 用户连着说两句，第一句没等到复核，起点就移走了：第一句仍要列，交代过才离开（A21b12e）。转来的话不这样留。
	for _, tc := range []struct{ input, want string }{{later, "第 6、7 行"}, {relay, "第 7 行"}} {
		os.WriteFile(tr, []byte(round(codexCorrection+"\n", "交付\n- 第 1 行：已做｜验收记录")+tc.input+later), 0600)
		body, _, _, _, err := reviewScan("codex", tr, sid)
		if err != nil || !strings.Contains(body, "输入\n\n"+tc.want) {
			t.Errorf("没复核过的用户原话，清单应为 %s：%v %.300s", tc.want, err, body)
		}
	}
	// 首条已交付。第 6 行只能靠有效历史清单保留，不能靠强列首条兜底。
	done := round(codexCorrection+"\n", "交付\n- 第 1 行：已做｜核对原生记录")
	pending := round(done+later, "继续\n- 第 6 行：未做｜长测未结束")
	bad := round(pending+later, "交付\n- 第 6 行：已被取代｜第 16 行\n- 第 11 行：已做｜长测报告")
	// 回信当时第 16 行还不存在。之后追加的输入不能把该回信变成有效撤销。
	log := round(bad+later, "交付\n- 第 16 行：已做｜长测报告")
	if err := os.WriteFile(tr, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	turn, _ = codexStopTurn(tr, sid, "done")
	if !strings.Contains(turn.list, "漏了第 6 行") {
		t.Fatalf("无效回信消掉首条以外的欠项：%q", turn.list)
	}
}

// 用户本人的话标满 stuckAfter 次未做后，连着两次标已做才离开清单；转来的话、次数不够的一次就走（A21b12g）。
func TestLongOpenLineNeedsTwoDone(t *testing.T) {
	known, mine := map[int]bool{1: true, 5: false, 9: true}, map[int]bool{1: true, 5: false, 9: true}
	pending, gaps := map[int]string{}, map[int][]string{}
	list := func() string { return fmt.Sprint(reviewInputs([]int{1, 5, 9}, 9, 0, mine, pending, gaps)) }
	mark := func(m string) { recordMarks("继续\n- 第 1 行："+m+"\n- 第 5 行："+m, known, pending, gaps) }
	for range stuckAfter - 1 {
		mark("未做｜缺出处")
	}
	mark("已做｜只查了一章")
	if got := list(); got != "[9]" {
		t.Errorf("次数不够，标一次已做就离开：%s", got)
	}
	mark("未做｜缺出处")
	mark("已做｜只查了一章")
	if got := list(); got != "[1 9]" {
		t.Errorf("标满次数的用户原话要再核一遍，转来的不用：%s", got)
	}
	for _, first := range []string{"已做｜同一份", "用户说不做｜第 9 行"} {
		recordMarks("交付\n- 第 1 行："+first+"\n- 第 1 行：已做｜重复", known, pending, gaps)
		if got := list(); got != "[1 9]" {
			t.Errorf("重复列出不能算第二次确认：%s", got)
		}
	}
	mark("已做｜逐章核过")
	if got := list(); got != "[9]" {
		t.Errorf("连着两次已做应离开：%s", got)
	}
	for range stuckAfter {
		mark("未做｜又坏了")
	}
	recordMarks("继续\n- 第 1 行：用户说不做｜第 9 行", known, pending, gaps)
	if got := list(); got != "[5 9]" {
		t.Errorf("用户撤回的不再核：%s", got)
	}
}

// 同一条要求标满 stuckAfter 次未做，材料按时间列历次缺口，要求没有更接近就换路线；中途复查也带这一节（A21b12d3）。
// 次数不够、做成后、用户撤回后、上次不是未做时都不列：稳步做完的小任务不多读一个字。
func TestStuckLedger(t *testing.T) {
	known := map[int]bool{1: true, 5: true, 9: true}
	report := []string{"缺第三章", "第三章有了，缺数据出处", "出处补了一半", "出处又对不上", "换了表格，出处仍对不上", "改了措辞，出处仍对不上", "重排脚注，出处仍对不上", "又换表格，出处仍对不上", "又改措辞，出处仍对不上"}
	page := []string{"按钮点了没反应", "改了样式，仍没反应", "改了延时，仍没反应", "又改延时，仍没反应", "再改延时，仍没反应", "改了层级，仍没反应", "又改层级，仍没反应", "重写样式，仍没反应"}
	for _, tc := range []struct {
		name  string
		marks []string
		want  []string // 空表示不应有这一节
	}{
		{"多会话写报告，反复对不上出处", report, report[4:]},
		{"单会话反复改同一个网页问题", page, page[3:]},
		{"次数不够", page[:stuckAfter-1], nil},
		{"最后标已做", append(slices.Clone(page), "已做"), nil},
		{"用户撤回", append(slices.Clone(page), "用户说不做｜第 9 行"), nil},
		{"最后在等用户", append(slices.Clone(page), "待用户｜给登录账号"), nil},
		{"误标一次已做，不从头数", append(slices.Clone(page), "已做", "还是没反应"), append(slices.Clone(page[4:]), "还是没反应")},
		{"两次核过做成后又坏，从头数", append(slices.Clone(page), "已做", "已做", page[0]), nil},
	} {
		pending, gaps := map[int]string{}, map[int][]string{}
		for _, m := range tc.marks {
			switch {
			case m == "已做":
				m = "已做｜点开看过"
			case !strings.Contains(m, "｜"):
				m = "未做｜" + m
			}
			recordMarks("继续\n- 第 5 行："+m, known, pending, gaps)
		}
		got := stuckText([]int{1, 5}, pending, gaps, nil)
		if len(tc.want) == 0 {
			if got != "" {
				t.Errorf("%s：不该有这一节：%s", tc.name, got)
			}
			continue
		}
		if !strings.Contains(got, "第 5 行已标 ") || !strings.Contains(got, strings.Join(tc.want, " → ")+"\n") || !strings.Contains(got, stuckRule) {
			t.Errorf("%s：缺历次缺口或换路线：%s", tc.name, got)
		}
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		f := filepath.Join(hubHome(), "sessions", csChild+".review.md")
		os.MkdirAll(filepath.Dir(f), 0o777)
		writeFile(f, []byte(listFormat+got+"## 后面一节\n\n别的内容\n"))
		if mid := lastStuck(csChild); !strings.Contains(mid, tc.want[0]) || !strings.Contains(mid, stuckRule) || strings.Contains(mid, "别的内容") {
			t.Errorf("%s：中途复查没带这一节，或带了别的：%s", tc.name, mid)
		}
	}
	if got := lastStuck(csParent); got != "" {
		t.Errorf("没复核过的会话不该有这一节：%s", got)
	}
}

// 重开交接后复核判"继续"，旧会话照样放行；没交接时照拦（A21b12a）
func TestCodexStopAfterHandoff(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n继续\n- 第 1 行：已做｜已交给新会话"
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
	handoff := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "agent-hub handoff: " + sid + " -> next\n"})
	tail := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "c1"}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "c1"}) + string(b) + "\n"
	for _, tc := range []struct {
		rows  string
		block bool
	}{
		{codexCorrection + "\n" + tail, true},
		{codexCorrection + "\n" + handoff + tail, false},
		{codexCorrection + "\n" + strings.Replace(handoff, sid, "child", 1) + tail, true},
		{codexCorrection + "\n" + strings.Replace(handoff, "next", "other", 1) + tail, true},
		{codexCorrection + "\n" + strings.Replace(handoff, "\"exit_code\":0", "\"exit_code\":1", 1) + tail, true},
		{codexCorrection + "\n" + handoff + event(map[string]any{"type": "FileChange"}) + tail, true},
		// 只是 grep 到代码里的这句话，不算交接
		{codexCorrection + "\n" + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "codex_hooks.go:367:\tfmt.Fprintf(out, \"已在 %s 记下交接。\\n\", p)\n"}) + tail, true},
	} {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		if err := os.MkdirAll(filepath.Dir(successorFile(sid)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(successorFile(sid), []byte("next"), 0600); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(tr, []byte(tc.rows), 0600)
		turn, _ := codexStopTurn(tr, sid, "done")
		if r := stopReason("codex", sid, tr, turn); (r != "") != tc.block {
			t.Errorf("handoff=%v: want block %v, got %q", !tc.block, tc.block, r)
		}
	}
}

// 最初委托被新一轮挤出、又从没进过清单时，照样列进清单；列过一次就不再强列（A21b12a）
func TestStopListKeepsFirstInput(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	later := strings.Replace(codexCorrection, "没做完你为什么停下来", "先做长测", 1) + "\n"
	list := func(rows string) string {
		os.WriteFile(tr, []byte(rows), 0600)
		var out bytes.Buffer
		if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".review.md"))
		_, s, _ := strings.Cut(string(b), "## 停下复核清单要逐条交代的输入\n\n")
		s, _, _ = strings.Cut(s, "行（")
		return s
	}
	if got := list(codexCorrection + "\n" + later); !strings.HasPrefix(got, "第 1、") {
		t.Fatalf("从没列过的最初委托应列进清单：%q", got)
	}
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600)
	var out bytes.Buffer
	review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out)
	name := "/root/" + reviewTask(t, out.String())
	msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n继续\n- 第 1 行：已做｜x"
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
	first := codexCorrection + "\n" + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "t" + name}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "t" + name}) + string(b) + "\n"
	if got := list(first + later); strings.HasPrefix(got, "第 1、") {
		t.Fatalf("列过且已做的最初委托不再强列：%q", got)
	}
}

func reviewRoundWriter(t *testing.T, tr, sid string) func(string, string) string {
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	round := func(rows, payload string) string {
		os.WriteFile(tr, []byte(rows), 0600)
		var out bytes.Buffer
		if err := review([]string{"--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
			t.Fatal(err)
		}
		name := "/root/" + reviewTask(t, out.String())
		msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n" + payload
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		started := event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "t" + name})
		done := event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "t" + name})
		return rows + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) + started + done + string(b) + "\n"
	}
	return round
}

// 定时检查和同一对话内的人工任务各自收尾，交回不能替另一方销项。
func TestScheduledReviewBoundary(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	round := reviewRoundWriter(t, tr, sid)
	run := func(id, task string) string {
		return jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "function_call_output", "namespace": "agent", "name": "automation_run",
			"output": "<heartbeat>\n<automation_id>" + id + "</automation_id>\n<instructions>" + task + "</instructions>\n</heartbeat>"}}) + "\n"
	}
	check := func(rows, want string) {
		t.Helper()
		if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, must, all, err := reviewScan("codex", tr, sid)
		if err != nil || fmt.Sprint(must) != want {
			t.Fatalf("需要 %s，实际 %v：%v", want, must, err)
		}
		if all[6] {
			t.Fatal("定时任务被认作人工输入")
		}
	}
	for _, task := range []string{"核对报表", "检查订单"} {
		auto := run("report", task)
		base := round(codexCorrection+"\n", "提问\n- 第 1 行：待用户｜缺原件")
		log := base + auto
		check(log, "[6]")
		if turn, _ := codexTurnState(tr, sid); turn.round != 6 || !strings.Contains(codexDigest(tr, sid), task) {
			t.Fatalf("定时任务未成为本轮委派：%d", turn.round)
		}
		for _, tc := range []struct {
			mark  string
			block bool
		}{{"已做｜核对记录", false}, {"未做｜仍有差异", true}, {"待用户｜缺材料", true}} {
			done := round(log, "交付\n- 第 6 行："+tc.mark+"\n- 第 1 行：已做｜无关答复")
			check(done, "[6]")
			if turn, _ := codexStopTurn(tr, sid, "done"); (turn.list != "") != tc.block {
				t.Errorf("%s：%s", tc.mark, turn.list)
			}
			check(done+codexCorrection+"\n", "[1 11]")
			manual := round(done+codexCorrection+"\n", "交付\n- 第 1 行：待用户｜缺原件\n- 第 11 行：已做｜答复")
			check(manual, "[1 11]")
			if turn, _ := codexStopTurn(tr, sid, "done"); !strings.Contains(turn.list, "第 1 行待用户") {
				t.Fatal("人工任务仍待答却交付")
			}
			if turn, _ := codexStopTurn(tr, sid, "done"); turn.round != 11 {
				t.Fatal("没有切回人工任务")
			}
		}
		pending := round(log, "继续\n- 第 6 行：未做｜仍有差异")
		check(pending+run("other", "另一项"), "[11]")
		check(pending+run("other", "另一项")+auto, "[6 12]")
		check(base+strings.Replace(auto, "\"agent\"", "\"other\"", 1), "[1]")
		check(base+run("", task), "[1]")
	}
}
