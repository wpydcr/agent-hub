package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func reviewTask(t *testing.T, text string) string {
	t.Helper()
	match := regexp.MustCompile(`task_name 为 ([a-z0-9_]+)`).FindStringSubmatch(text)
	if len(match) != 2 || !strings.Contains(text, "fork_turns 为 none") {
		t.Fatalf("没有隔离的新核查入口：%s", text)
	}
	return match[1]
}

func TestCodexReviewUsesFreshNativeInstances(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		name := reviewTask(t, reviewDispatch("codex", "current.review.md", ""))
		if seen[name] || !strings.HasPrefix(name, "agent_hub_checker_stop__") {
			t.Fatal("本次复核复用了旧原生路径：", name)
		}
		seen[name] = true
		if role, mode := codexRole("/root/" + name); role != "checker" || mode != "停下复核" {
			t.Fatalf("新实例没有绑定同源角色：%s %s", role, mode)
		}
	}
}

// 判继续后中途不重跑复核：旧句让会话每个阶段结论后都重派（A21b2c1e）
func TestReviewContinueDoesNotRerunMidway(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		text := reviewDispatch(tool, "current.review.md", "current.jsonl")
		checkContinueOrder(t, text)
		if !strings.Contains(text, "中途不重跑复核") || strings.Contains(text, "重新复核") {
			t.Fatalf("%s 判继续后会让会话每步重跑复核：%s", tool, text)
		}
	}
}

func checkContinueOrder(t *testing.T, text string) {
	t.Helper()
	for _, step := range []string{"最新要求", "排第一", "已有人接手", "等待外部条件", "其余可推进"} {
		if !strings.Contains(text, step) {
			t.Errorf("续做提示缺少 %s：%s", step, text)
		}
	}
}

func TestCodexReviewCarriesCurrentRoleSource(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	text := reviewDispatch("codex", "current.review.md", "")
	role := filepath.Join(filepath.Dir(filepath.Dir(exe)), "agents", "checker.md")
	if !strings.Contains(text, role) || !strings.Contains(text, "先读取角色文件") || !strings.Contains(text, "current.review.md") {
		t.Fatalf("标准派活没有自带可执行的角色加载步骤：%s", text)
	}
}

func TestCodexReflectionUsesFreshNativeInstances(t *testing.T) {
	isolateReview(t)
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600)
	seen := map[string]bool{}
	for range 2 {
		os.WriteFile(filepath.Join(dir, "fresh-mid.reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0600)
		name := reviewTask(t, codexReflection("", "fresh-mid", tr))
		if seen[name] || !strings.HasPrefix(name, "agent_hub_checker_mid__") {
			t.Fatal("中途核查复用了旧路径：", name)
		}
		seen[name] = true
		if b, _ := os.ReadFile(filepath.Join(dir, "fresh-mid.digest.md")); !strings.Contains(string(b), "## 原生 Goal\n\n测试替身 Goal") {
			t.Fatalf("中途复查摘要没带本线程 Goal 原文（A21b2f1a）：%s", b)
		}
		if role, mode := codexRole("/root/" + name); role != "checker" || mode != "中途复查" {
			t.Fatalf("%s %s", role, mode)
		}
	}
}

func TestCodexFreshCheckNamesHaveExactGrammar(t *testing.T) {
	token := strings.Repeat("a", 26)
	for _, name := range []string{
		"agent_hub_checker_stop__" + token,
		"agent_hub_checker_mid__" + token,
	} {
		if role, _ := codexRole("/root/" + name); role != "checker" {
			t.Fatal(name)
		}
	}
	// 以角色名开头的名字都认出（A21a11），见 TestCodexSuffixedRoleNames。
	for _, name := range []string{"ordinary__" + token} {
		if role, _ := codexRole("/root/" + name); role != "" {
			t.Fatal("普通或格式错误的任务被绑定角色：", name)
		}
	}
}

func TestCodexFreshStopGetsDirectParentAndNoRecursion(t *testing.T) {
	isolateReview(t)
	repo, _ := os.Getwd()
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, codexDirectParentID+".review.md"), []byte(reviewHead+"DIRECT_PARENT_CURRENT"), 0600)
	os.WriteFile(filepath.Join(dir, codexParentID+".review.md"), []byte(reviewHead+"WRONG_SHARED_ROOT"), 0600)
	name := "agent_hub_checker_stop__" + strings.Repeat("a", 26)
	got, err := codexChildRoleAt(codexDeepTranscript(t, name), codexChildID, codexParentID, repo)
	if err != nil || !strings.Contains(got, "材料文件："+filepath.Join(dir, codexDirectParentID+".review.md")) || strings.Contains(got, "DIRECT_PARENT_CURRENT") || strings.Contains(got, codexParentID+".review.md") || strings.Contains(got, "[agent-hub 交付前复核]") {
		t.Fatalf("%v %s", err, got)
	}
}

// 那台电脑 87d0（12-13）：exec 长等时注入叠加，返回后一次派多个复查（A21a5d）。
// 去掉 pending 判断 → 第 52 分钟又注入，红；去掉"从模型看到时起算" → 第 83 分钟又注入，红。
func TestCodexReflectionNoStackDuringExec(t *testing.T) {
	isolateReview(t)
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	base := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	before := now
	t.Cleanup(func() { now = before })
	at := func(m int) { now = func() time.Time { return base.Add(time.Duration(m) * time.Minute) } }
	ts := func(m int) string { return base.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	rows := []string{codexCorrection}
	add := func(rs ...string) {
		rows = append(rows, rs...)
		os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0600)
	}
	digest := filepath.Join(dir, "stack.digest.md")
	add()
	at(20)
	os.WriteFile(filepath.Join(dir, "stack.reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0600)
	if codexReflection("", "stack", tr) == "" {
		t.Fatal("没有上一条注入时应照常注入")
	}
	// 真实形态：注入是 developer 消息；exec 内部调用只有 event_msg。
	add(`{"type":"response_item","timestamp":"`+ts(20)+`","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"[agent-hub 定期反思] 距上次反思已过 30 分钟。"}]}}`,
		`{"type":"event_msg","timestamp":"`+ts(50)+`","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"exec-1"}}}`)
	os.Remove(digest)
	at(52)
	if r := codexReflection("", "stack", tr); r != "" {
		t.Fatal("模型还没看到上一条，又注入了：", r)
	}
	if _, err := os.Stat(digest); err != nil {
		t.Fatal("跳过时没刷新中途复查摘要：", err)
	}
	// exec 返回（*_output 不算模型条目），模型第 81 分钟采样派复查。
	add(`{"type":"response_item","timestamp":"`+ts(80)+`","payload":{"type":"custom_tool_call_output","call_id":"c1"}}`,
		`{"type":"response_item","timestamp":"`+ts(81)+`","payload":{"type":"function_call","name":"spawn_agent","call_id":"c2"}}`)
	for _, m := range []int{83, 110} {
		at(m)
		if r := codexReflection("", "stack", tr); r != "" {
			t.Fatalf("第 %d 分钟：模型看到上一条不满 30 分钟又注入了：%s", m, r)
		}
	}
	at(112)
	if codexReflection("", "stack", tr) == "" {
		t.Fatal("模型看到上一条满 30 分钟后反思停了")
	}
	// 上一个核查还没交回时不再派；交回后照常；挂死满 checkerStall 后照常（那台电脑 12-15）。
	activity := func(m int, name, kind string) string {
		return `{"type":"event_msg","timestamp":"` + ts(m) + `","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"` + kind + `","agent_path":"/root/` + name + `"}}}`
	}
	add(`{"type":"response_item","timestamp":"`+ts(112)+`","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"[agent-hub 定期反思] 距上次反思已过 30 分钟。"}]}}`,
		`{"type":"response_item","timestamp":"`+ts(113)+`","payload":{"type":"function_call","name":"spawn_agent","call_id":"c3"}}`,
		activity(0, "agent_hub_checker_mid__old", "started"), // 从没交回的老核查不能让闸失效（那台电脑 12-15）
		activity(113, "agent_hub_checker_mid__a", "started"),
		activity(114, "worker", "started")) // 普通子代理不挡
	at(150)
	if r := codexReflection("", "stack", tr); r != "" {
		t.Fatal("上一个核查没交回又派了：", r)
	}
	add(activity(151, "agent_hub_checker_mid__a", "completed"))
	if codexReflection("", "stack", tr) == "" {
		t.Fatal("核查交回后反思停了")
	}
	add(`{"type":"response_item","timestamp":"`+ts(150)+`","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"[agent-hub 定期反思] 距上次反思已过 30 分钟。"}]}}`,
		`{"type":"response_item","timestamp":"`+ts(151)+`","payload":{"type":"function_call","name":"spawn_agent","call_id":"c4"}}`,
		activity(151, "agent_hub_checker_stop__b", "started"))
	at(151 + int((checkerStall - time.Minute).Minutes()))
	if r := codexReflection("", "stack", tr); r != "" {
		t.Fatal("停下复核没交回又派了中途复查：", r)
	}
	at(151 + int((checkerStall + time.Minute).Minutes()))
	if codexReflection("", "stack", tr) == "" {
		t.Fatal("核查挂死满 checkerStall 后反思没恢复")
	}
	// 核查报错结束：父 rollout 只有 started，它自己的 rollout 最后是带 error 的 task_complete（那台电脑 12-15）。
	const errThread = "00000000-0000-0000-0000-00000000e77c"
	stall := 151 + int((checkerStall + time.Minute).Minutes())
	add(`{"type":"response_item","timestamp":"`+ts(stall)+`","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"[agent-hub 定期反思] 距上次反思已过 30 分钟。"}]}}`,
		`{"type":"response_item","timestamp":"`+ts(stall+1)+`","payload":{"type":"function_call","name":"spawn_agent","call_id":"c5"}}`,
		`{"type":"event_msg","timestamp":"`+ts(stall+2)+`","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"started","agent_path":"/root/agent_hub_checker_mid__c","agent_thread_id":"`+errThread+`"}}}`)
	at(stall + 40)
	if r := codexReflection("", "stack", tr); r != "" {
		t.Fatal("核查刚开始还没交回又派了：", r)
	}
	sub := filepath.Join(codexHome(), "sessions", "2026", "12", "13")
	os.MkdirAll(sub, 0700)
	os.WriteFile(filepath.Join(sub, "rollout-2026-12-13T05-00-00-"+errThread+".jsonl"),
		[]byte(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":null,"error":{"message":"Selected model is at capacity. Please try a different model.","codex_error_info":"server_overloaded"}}}`+"\n"), 0600)
	if codexReflection("", "stack", tr) == "" {
		t.Fatal("核查报错结束后反思仍被挡住")
	}
}

// 每小时醒来干 4 分钟的检查会话：停着的时间不算进 30 分钟（A21a5g）。
// 去掉扣除 → 第 60 分钟就注入，红；主会话也扣 → 最后一段红。
func TestCodexReflectionSkipsIdleGaps(t *testing.T) {
	isolateReview(t)
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	base := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	before := now
	t.Cleanup(func() { now = before })
	at := func(m int) { now = func() time.Time { return base.Add(time.Duration(m) * time.Minute) } }
	ts := func(m int) string { return base.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	say := func(m int) string {
		return `{"type":"response_item","timestamp":"` + ts(m) + `","payload":{"type":"function_call","name":"exec"}}`
	}
	start := func(m int) string {
		return `{"type":"event_msg","timestamp":"` + ts(m) + `","payload":{"type":"task_started"}}`
	}
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	rows := []string{codexCorrection, start(0),
		`{"type":"response_item","timestamp":"` + ts(0) + `","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"[agent-hub 定期反思] 距上次反思已过 30 分钟。"}]}}`,
		say(0), say(4)}
	check := func(sid string, m int) bool {
		at(m)
		os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0600)
		return codexReflection("", sid, tr) != ""
	}
	os.WriteFile(filepath.Join(dir, "idle.reflect"), []byte(ts(0)), 0600)
	for m := 60; m <= 360; m += 60 { // 每小时一轮，每轮 4 分钟：到这里一共干了 28 分钟
		rows = append(rows, start(m), say(m))
		if check("idle", m+1) {
			t.Fatalf("第 %d 分钟：刚醒来就要求中途复查", m)
		}
		rows = append(rows, say(m+4))
	}
	rows = append(rows, start(420), say(420))
	if !check("idle", 423) {
		t.Fatal("干活累计满 30 分钟，没要求中途复查")
	}
	rows = rows[:7] // 第 60 分钟醒来
	os.WriteFile(filepath.Join(dir, csParent+".reflect"), []byte(ts(0)), 0600)
	os.WriteFile(childrenFile(csParent), []byte(`[{"session":"`+csChild+`"}]`), 0600)
	if !check(csParent, 61) {
		t.Fatal("有子会话的主会话停着时，子会话还在干活，应照挂钟算")
	}
	// 子会话都停了，只有兜底提醒定时叫醒主会话：照干活时间算。
	csRollout(t, csChild, true, csParent)
	f, _ := os.OpenFile(codexRollouts(csChild)[0], os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"response_item","timestamp":"` + ts(1) + `","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"等恢复"}]}}` + "\n")
	f.WriteString(`{"type":"event_msg","timestamp":"` + ts(1) + `","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"等恢复"}}` + "\n")
	f.Close()
	os.WriteFile(filepath.Join(dir, csParent+".reflect"), []byte(ts(0)), 0600)
	if check(csParent, 61) {
		t.Fatal("子会话都停了，主会话刚醒来就要求中途复查")
	}
	// 中间层停着，下一层仍在跑。主会话仍要按时复查。
	csRollout(t, csChild2, true, csChild)
	if err := os.WriteFile(childrenFile(csChild), []byte(`[{"session":"`+csChild2+`"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, csParent+".reflect"), []byte(ts(0)), 0600)
	if !check(csParent, 61) {
		t.Error("间接下级在跑，漏掉到期复查")
	}
}

// 父会话只收到 started。用子会话本轮的终态或最后进展判断能否再派。
func TestCodexReflectionCheckerProgress(t *testing.T) {
	isolateReview(t)
	const child = "00000000-0000-0000-0000-00000000e77a"
	sub := filepath.Join(codexHome(), "sessions", "2026", "12", "15")
	dir := filepath.Join(hubHome(), "sessions")
	for _, d := range []string{sub, dir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string) {
		if err := os.WriteFile(path, []byte(data+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tr := filepath.Join(dir, "native.jsonl")
	ts := func(age time.Duration) string { return now().Add(-age).Format(time.RFC3339) }
	event := func(age time.Duration, payload string) string {
		return `{"type":"event_msg","timestamp":"` + ts(age) + `","payload":` + payload + `}`
	}
	recent := 5 * time.Minute
	aborted := event(recent, `{"type":"turn_aborted"}`)
	progress := `{"type":"response_item","timestamp":"` + ts(recent) + `","payload":{"type":"function_call","name":"exec"}}`
	for _, tc := range []struct {
		name string
		age  time.Duration
		rows string
		want bool
	}{
		{"aborted", 40 * time.Minute, aborted, true},
		{"complete", 40 * time.Minute, event(recent, `{"type":"task_complete","last_agent_message":"继续"}`), true},
		{"draft", 40 * time.Minute, `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer"}}`, false},
		{"resumed", 40 * time.Minute, aborted + "\n" + event(time.Minute, `{"type":"task_started"}`), false},
		{"old abort", 40 * time.Minute, event(time.Hour, `{"type":"turn_aborted"}`), false},
		{"active", 3 * time.Hour, progress, false},
		{"stalled", 3 * time.Hour, event(checkerStall+time.Minute, `{"type":"item_completed","item":{"type":"CommandExecution"}}`) + "\n" + event(recent, `{"type":"token_count"}`), true},
	} {
		write(tr, codexCorrection+"\n"+event(tc.age, `{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"started","agent_path":"/root/agent_hub_checker_mid__a","agent_thread_id":"`+child+`"}}`))
		write(filepath.Join(sub, "rollout-2026-12-15T00-00-00-"+child+".jsonl"), tc.rows)
		write(filepath.Join(dir, "progress.reflect"), ts(reflectEvery+time.Minute))
		if got := codexReflection("", "progress", tr) != ""; got != tc.want {
			t.Errorf("%s: want inject %v, got %v", tc.name, tc.want, got)
		}
	}
}

// 本轮交接过的旧会话不再注入中途复查；人在旧会话亲手打字后照常（A21b12a）
func TestCodexReflectionSkipsAfterHandoff(t *testing.T) {
	isolateReview(t)
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	if err := os.WriteFile(successorFile("ho"), []byte("next"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "agent-hub handoff: ho -> next\n"}}})
	for _, tc := range []struct {
		rows string
		want bool
	}{
		{codexCorrection + "\n" + string(b) + "\n", false},
		{codexCorrection + "\n" + strings.Replace(string(b), "handoff: ho ", "handoff: child ", 1) + "\n", true},
		{codexCorrection + "\n" + string(b) + "\n" + codexCorrection + "\n", true},
	} {
		os.WriteFile(tr, []byte(tc.rows), 0600)
		os.WriteFile(filepath.Join(dir, "ho.reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0600)
		if got := codexReflection("", "ho", tr) != ""; got != tc.want {
			t.Errorf("want inject %v, got %v", tc.want, got)
		}
	}
}

// 人回旧会话打字后反思恢复，暂停的旧 Goal 标"已暂停"，复查不拿它判重开（A21b12a）
func TestCodexReflectionMarksPausedGoal(t *testing.T) {
	isolateReview(t)
	old := codexGoal
	t.Cleanup(func() { codexGoal = old })
	codexGoal = func(string) string { return "状态：paused\n\n用 A 机当计算端" }
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600)
	os.WriteFile(filepath.Join(dir, "pz.reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0600)
	codexReflection("", "pz", tr)
	if b, _ := os.ReadFile(filepath.Join(dir, "pz.digest.md")); !strings.Contains(string(b), "## 原生 Goal\n\n已暂停") {
		t.Fatalf("暂停的 Goal 没标已暂停：%s", b)
	}
}

// 首次还没有反思注入。按真实的回合结束算，晚到的代理回信和先到的用户输入都不延长工作。
func TestCodexReflectionIdleBoundary(t *testing.T) {
	isolateReview(t)
	base := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	before := now
	t.Cleanup(func() { now = before })
	for _, tc := range []struct {
		sid, task, end string
		prior, late    bool
	}{
		{"first", "整理报告", "task_complete", false, false},
		{"reply", "修复网页", "task_complete", true, true},
		{"aborted", "整理报告", "turn_aborted", true, true},
		{"early", "修复网页", "task_complete", true, false},
	} {
		t.Run(tc.sid, func(t *testing.T) {
			tr := filepath.Join(t.TempDir(), "native.jsonl")
			rows := []string{codexCorrection}
			add := func(m int, typ string, payload map[string]any) {
				rows = append(rows, jsonBody(map[string]any{"type": typ, "timestamp": base.Add(time.Duration(m) * time.Minute).Format(time.RFC3339), "payload": payload}))
			}
			call := func(m int) { add(m, "response_item", map[string]any{"type": "function_call", "name": "exec"}) }
			turn := func(m int, kind string) { add(m, "event_msg", map[string]any{"type": kind}) }
			check := func(m int, want bool) {
				t.Helper()
				now = func() time.Time { return base.Add(time.Duration(m) * time.Minute) }
				if err := os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(codexReflection("", tc.sid, tr), "agent_hub_checker_mid__"); got != want {
					t.Errorf("minute %d: sent=%t want=%t", m, got, want)
				}
			}
			turn(0, "task_started")
			if tc.prior {
				add(0, "response_item", map[string]any{"type": "message", "role": "developer", "content": []any{map[string]string{"type": "input_text", "text": "[agent-hub 定期反思]"}}})
			}
			call(0)
			check(0, false)
			call(4)
			turn(4, tc.end)
			if tc.late {
				add(59, "event_msg", map[string]any{"type": "item_completed", "item": map[string]string{"type": "SubAgentActivity", "kind": "completed", "agent_path": "/root/worker"}})
			} else if tc.prior {
				add(59, "response_item", map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": tc.task}}})
			}
			turn(60, "task_started")
			call(61)
			check(61, false)
			call(64)
			turn(64, "task_complete")
			turn(120, "task_started")
			call(121)
			check(121, false)
			call(141)
			check(141, false)
			call(142)
			check(142, true)
			check(143, false)
		})
	}
}
