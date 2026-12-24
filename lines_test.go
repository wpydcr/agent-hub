package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// 行比缓冲长、跳过的行、没有换行的末行，行号都要对。
func TestLines(t *testing.T) {
	big := strings.Repeat("长", 1<<20)
	read := func(r io.Reader) (got []string, err error) {
		for n, line := range lines(r, func(b []byte) bool { return bytes.HasPrefix(b, []byte("跳")) }, &err) {
			got = append(got, fmt.Sprint(n, " ", len(line), " ", string(line[:1])))
		}
		return got, err
	}
	got, err := read(strings.NewReader("a\n" + big + "\n跳" + big + "\n跳\n\nb"))
	if want := fmt.Sprint([]string{"1 2 a", fmt.Sprint("2 ", len(big)+1, " ", big[:1]), "5 1 \n", "6 1 b"}); err != nil || fmt.Sprint(got) != want {
		t.Fatalf("得到 %q %v，应为 %q", got, err, want)
	}
	broken := errors.New("断了")
	if got, err := read(io.MultiReader(strings.NewReader("a\n"), iotest.ErrReader(broken))); err != broken || len(got) != 1 {
		t.Fatalf("读到一半出错没报：%q %v", got, err)
	}
}

// 整行前面多一个空格，行首就认不出，全部照旧解析。跳行和不跳行的结论要一字不差。
func sameWithoutSkip(t *testing.T, tr, rows string, out func() string) string {
	t.Helper()
	volatile := regexp.MustCompile(`(?m)^ +|生成时间：.*`)
	run := func(rows string) string {
		if err := os.WriteFile(tr, []byte(rows), 0o600); err != nil {
			t.Fatal(err)
		}
		return volatile.ReplaceAllString(out(), "")
	}
	full := run(" " + strings.ReplaceAll(strings.TrimSuffix(rows, "\n"), "\n", "\n ") + "\n")
	fast := run(rows)
	if fast != full {
		a, b := strings.Split(fast, "\n"), strings.Split(full, "\n")
		for i := range min(len(a), len(b)) {
			if a[i] != b[i] {
				t.Fatalf("跳行后不一样，第 %d 行：\n%s\n应为：\n%s", i+1, a[i], b[i])
			}
		}
		t.Fatalf("跳行后不一样：%d 行，应为 %d 行", len(a), len(b))
	}
	return fast
}

func TestCodexSkipKeepsResults(t *testing.T) {
	csHome(t)
	sid := csTop
	cwd := t.TempDir()
	m := 0
	row := func(typ string, payload map[string]any) string {
		m++
		b := jsonBody(payload)
		// 真实记录里 type 在最前，后面是会话号、轮次、条目
		head := fmt.Sprintf(`{"timestamp":"2026-12-01T09:%02d:00.000Z","ordinal":%d,"type":%q,"payload":{`, m, m, typ)
		if kind, ok := payload["type"]; ok {
			head += fmt.Sprintf(`"type":%q,`, kind)
		}
		if item, ok := payload["item"].(map[string]any); ok {
			return head + fmt.Sprintf(`"thread_id":"x","turn_id":"t","item":{"type":%q,`, item["type"]) + jsonBody(item)[1:] + "}}\n"
		}
		return head + b[1:] + "}\n"
	}
	item := func(kind string, more map[string]any) string {
		more["type"] = kind
		return row("event_msg", map[string]any{"type": "item_completed", "item": more})
	}
	user := func(s string) string {
		return row("response_item", map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": s}},
			"internal_chat_message_metadata_passthrough": map[string]any{"content_item_metadata": []any{map[string]any{"provenance": map[string]any{"type": "user"}}}}})
	}
	says := func(phase, s string) string {
		return row("response_item", map[string]any{"type": "message", "role": "assistant", "phase": phase, "content": []any{map[string]any{"type": "output_text", "text": s}}})
	}
	output := func(name, s string) string {
		return row("response_item", map[string]any{"type": "function_call_output", "namespace": "agent", "name": name, "output": s})
	}
	review := "agent-hub review --tool codex --transcript x --session " + sid
	stop := codexCheckName("agent_hub_checker_stop")
	file := filepath.Join(hubHome(), "sessions", sid+".review.md")
	rows := row("session_meta", map[string]any{"id": sid, "originator": "Codex Desktop", "cwd": cwd}) +
		row("event_msg", map[string]any{"type": "task_started", "turn_id": "t0"}) +
		user("把库存表核一遍") + says("commentary", "🎯 本会话目标：一张核对过的库存表。对吗？") +
		row("compacted", map[string]any{"message": "", "replacement_history": []any{map[string]any{"type": "message", "role": "user", "content": `"send_message_to_thread" "SubAgentActivity"`}}}) +
		row("response_item", map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": "[agent-hub 定期反思] 派中途复查"}}}) +
		output("create_thread", "<codex_delegation><source_thread_id>"+csParent+"</source_thread_id><input>只核上架的</input></codex_delegation>") +
		output("exec", `别处提到 "send_message_to_thread" 不算转话`) +
		row("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": "c", "output": "拦下：" + createMark}) +
		row("response_item", map[string]any{"type": "function_call", "name": "exec", "arguments": `{"cmd":"rg 库存"}`}) +
		row("response_item", map[string]any{"type": "reasoning", "encrypted_content": "gAAAA"}) +
		row("event_msg", map[string]any{"type": "token_count", "info": "x"}) + row("world_state", map[string]any{"s": "x"}) +
		item("AgentMessage", map[string]any{"id": "q", "delivery": "async", "questions": []any{map[string]any{"title": "盘点表留多久？"}}}) +
		item("Extension", map[string]any{"kind": "web.search", "query": "库存盘点表"}) +
		item("McpToolCall", map[string]any{"id": "m1", "server": "web", "tool": "web_search", "arguments": map[string]any{"query": "价目表排版"}, "status": "completed"}) +
		item("McpToolCall", map[string]any{"id": "m2", "server": "node_repl", "tool": "js", "arguments": map[string]any{"code": "ls"}, "status": "completed", "result": map[string]any{"content": "x"}}) +
		item("CommandExecution", map[string]any{"command": []string{"pwsh", "-Command", "python 核对.py"}, "exit_code": 0, "aggregated_output": "改了三行"}) +
		item("FileChange", map[string]any{"changes": map[string]any{filepath.Join(cwd, "库存表.csv"): map[string]any{"type": "update"}}}) +
		item("SubAgentActivity", map[string]any{"kind": "started", "agent_path": "/root/worker"}) +
		item("McpToolCall", map[string]any{"id": "m3", "server": "node_repl", "tool": "js", "arguments": map[string]any{"code": "run('" + review + "')"}, "status": "completed",
			"result": map[string]any{"isError": false, "content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("[ 0, '即时材料：%s\\n' + '%s\\n' ]", strings.ReplaceAll(file, `\`, `\\`), codexStopDispatch+stop+"，材料文件 "+strings.ReplaceAll(file, `\`, `\\`))}}}}) +
		item("SubAgentActivity", map[string]any{"kind": "started", "agent_path": "/root/" + stop, "agent_thread_id": csChild}) +
		row("response_item", map[string]any{"type": "agent_message", "author": "/root/" + stop, "recipient": "/root", "content": []any{map[string]any{"type": "input_text", "text": "Message Type: FINAL_ANSWER\nTask name: /root\nSender: x\nPayload:\n继续\n第 3 行：未做｜还差两行"}}}) +
		item("SubAgentActivity", map[string]any{"kind": "completed", "agent_path": "/root/" + stop, "agent_thread_id": csChild}) +
		says("final_answer", "核完了，差两行。") + row("event_msg", map[string]any{"type": "task_complete", "turn_id": "t0", "last_agent_message": "核完了，差两行。"})
	next := row("event_msg", map[string]any{"type": "turn_aborted", "turn_id": "t0"}) + row("event_msg", map[string]any{"type": "task_started", "turn_id": "t1"}) + user("差的两行补上")
	daily := row("event_msg", map[string]any{"type": "task_started", "turn_id": "t1"}) + output("automation_run", "<heartbeat><automation_id>daily</automation_id><instructions>每天看一眼价目表</instructions></heartbeat>")
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	out := func() string {
		turn, child := codexTurnState(tr, sid)
		seen, pending, checking := codexReflectSeen(tr, true)
		created, sub, queries, round, ok := codexCreateSeen(tr, cwd)
		scan, err := reviewScan("codex", tr, sid)
		return fmt.Sprintf("%+v %v\n%v %v %v\n%v %v %v %v %v\n%+v %v\n%s\n%s", turn, child, seen, pending, checking, created, sub, queries, round, ok,
			scan, err, readGoal("codex", tr, nil).section(sid), codexDigest(tr, sid))
	}
	got := sameWithoutSkip(t, tr, rows, out) + sameWithoutSkip(t, tr, rows+next, out) + sameWithoutSkip(t, tr, rows+daily, out) +
		sameWithoutSkip(t, tr, strings.Replace(rows, "Codex Desktop", `codex_exec","parent_thread_id":"x`, 1), out)
	for _, want := range []string{"把库存表核一遍", "只核上架的", "每天看一眼价目表", "盘点表留多久？", "价目表排版", "库存盘点表", "一张核对过的库存表", "还差两行", "差的两行补上"} {
		if !strings.Contains(got, want) {
			t.Errorf("材料里没有 %q，样本没测到它", want)
		}
	}
	// 没有读者的大行要真跳过，不然记录一长又送不到
	for _, l := range strings.Split(rows, "\n") {
		for _, kind := range []string{`"compacted"`, `"token_count"`, `"world_state"`, `"id":"m2"`, `"name":"exec","namespace"`} {
			if strings.Contains(l, kind) && !codexSkip()([]byte(l)) {
				t.Errorf("没跳过：%s", l)
			}
		}
	}
}

func TestClaudeSkipKeepsResults(t *testing.T) {
	home := isolateReview(t)
	cwd := filepath.Join(home, "shop")
	m := 0
	row := func(typ, more string) string {
		m++
		return fmt.Sprintf(`{"parentUuid":"p","isSidechain":false,"type":%q,"timestamp":"2026-12-01T09:%02d:00Z","cwd":%q,%s}`, typ, m, cwd, more) + "\n"
	}
	user := func(s string) string { return row("user", `"message":{"content":`+jsonBody(s)+`}`) }
	tool := func(id, name, input, result string) string {
		return row("assistant", `"message":{"id":"m`+id+`","content":[{"type":"text","text":"先做第`+id+`步"},{"type":"tool_use","id":"`+id+`","name":"`+name+`","input":`+input+`}]}`) +
			row("user", `"message":{"content":[{"type":"tool_result","tool_use_id":"`+id+`","content":"x"}]},"toolUseResult":`+result)
	}
	snapshot := `{"type":"file-history-snapshot","snapshot":{"note":"` + strings.Repeat("价目表", 400) + `"}}` + "\n"
	hook := `{"parentUuid":"p","isSidechain":false,"attachment":{"type":"hook_success","content":"` + strings.Repeat("提醒", 400) + `"},"type":"attachment"}` + "\n"
	queued := `{"parentUuid":"p","isSidechain":false,"attachment":{"type":"queued_command","prompt":"先别打印","origin":{"kind":"human"}},"type":"attachment","timestamp":"2026-12-01T09:30:00Z"}` + "\n"
	rows := snapshot + user("把价目表排好") + hook +
		row("assistant", `"message":{"content":[{"type":"text","text":"🎯 本会话目标：一页价目表。对吗？"}]}`) + user("对") +
		tool("1", "WebSearch", `{"query":"价目表排版"}`, `{"query":"价目表排版"}`) + tool("2", "Write", `{"file_path":`+jsonBody(filepath.Join(cwd, "价目表.md"))+`}`, `{"type":"create","filePath":`+jsonBody(filepath.Join(cwd, "价目表.md"))+`}`) +
		queued + hook + snapshot +
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-01T09:31:00Z","content":"字再大一点"}` + "\n" +
		row("user", `"isMeta":true,"message":{"content":"定时自查"}`) + `{"type":"queue-operation","operation":"enqueue","content":"定时自查"}` + "\n" +
		tool("3", "Agent", `{"subagent_type":"general-purpose"}`, `{"isAsync":true,"agentId":"a1","prompt":"排版"}`) +
		tool("4", "Bash", `{"command":"python 打印.py"}`, `{"stdout":"好了"}`)
	tr := filepath.Join(home, "t.jsonl")
	got := sameWithoutSkip(t, tr, rows, func() string {
		d, working, checked := digest(tr)
		seen, queries, ok := claudeCreateSeen(tr, cwd)
		scan, err := reviewScan("claude", tr, "s")
		return fmt.Sprintf("%+v\n%v %v %v\n%v %v\n%+v %v\n%s\n%s", claudeStopTurn(tr, "s", ""), seen, queries, ok, working, checked, scan, err, readGoal("claude", tr, nil).section("s"), d)
	})
	for _, want := range []string{"把价目表排好", "一页价目表", "先别打印", "字再大一点", "价目表排版"} {
		if !strings.Contains(got, want) {
			t.Errorf("材料里没有 %q，样本没测到它", want)
		}
	}
	for _, l := range []string{snapshot, hook} {
		if !claudeSkip([]byte(l)) {
			t.Errorf("没跳过：%.80s", l)
		}
	}
}

// 到点那次没送到（读得太久被宿主砍掉），过几分钟再试；送到了才隔满半小时。Codex 以记录里看得到提醒为送到。
func TestReflectClockFillsAfterSend(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	defer func(old func() time.Time) { now = old }(now)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	at := func(m int) { now = func() time.Time { return start.Add(time.Duration(m) * time.Minute) } }
	stamp := func(m int) string { return start.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	codex := csRollout(t, csTop, false, "")
	arrive := func(m int) {
		f, err := os.OpenFile(codex, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		fmt.Fprintf(f, `{"type":"response_item","timestamp":%q,"payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"[agent-hub 定期反思] x"}]}}`+"\n"+
			`{"type":"response_item","timestamp":%q,"payload":{"type":"function_call","name":"spawn_agent","call_id":"c"}}`+"\n", stamp(m), stamp(m))
	}
	claude := filepath.Join(dir, "t.jsonl")
	claudeSession(t, dir, "claude-clock")
	os.WriteFile(claude, []byte(`{"type":"user","timestamp":"`+stamp(0)+`","message":{"content":"把价目表排好"}}`+"\n"+changed), 0o600)
	for _, c := range []struct {
		sid  string
		hook func() string
	}{
		{csTop, func() string { return csHook(t, "PostToolUse", csTop, codex, dir) }},
		{"claude-clock", func() string {
			var out bytes.Buffer
			if err := toolBatch(strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": "claude-clock", "transcript_path": claude})), dir, &out); err != nil {
				t.Fatal(err)
			}
			return out.String()
		}},
	} {
		at(0)
		setReflect(c.sid, now().Add(-reflectEvery))
		if !reflectDue(c.sid) { // 到点了，话没送出就被砍
			t.Fatal(c.sid, "没到点")
		}
		at(4)
		if s := c.hook(); strings.Contains(s, "定期反思") {
			t.Fatal(c.sid, "刚被砍，又整份重读：", s)
		}
		at(6)
		if s := c.hook(); !strings.Contains(s, "定期反思") {
			t.Fatal(c.sid, "被砍的那次没补上：", s)
		}
		if c.sid == csTop {
			at(12)
			if s := c.hook(); !strings.Contains(s, "定期反思") {
				t.Fatal("记录里看不到提醒，没补送：", s)
			}
			arrive(6)
		}
		for _, m := range []int{12, 35} {
			at(m)
			if s := c.hook(); strings.Contains(s, "定期反思") {
				t.Fatal(c.sid, "送出后不到半小时又送：", m, s)
			}
		}
		at(37)
		if s := c.hook(); !strings.Contains(s, "定期反思") {
			t.Fatal(c.sid, "送出满半小时没再送：", s)
		}
	}
}

// Claude：中途复查还在跑不叠派，交回满半小时才催下一次。Codex 的见 TestCodexReflectionNoStackDuringExec。
func TestReflectCountsFromCheckReturn(t *testing.T) {
	home := isolateReview(t)
	os.MkdirAll(filepath.Join(hubHome(), "sessions"), 0o777)
	defer func(old func() time.Time) { now = old }(now)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	stamp := func(m int) string { return start.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	launch := func(m int, prompt string, async bool) string {
		return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":%v,"agentId":"c1","prompt":%q}}`, stamp(m), async, prompt) + "\n"
	}
	back := func(m int, status string) string {
		return fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","timestamp":%q,"content":"<task-notification>\n<task-id>c1</task-id>\n<status>%s</status>"}`, stamp(m), status) + "\n"
	}
	const mid = "中途复查，摘要文件 x"
	first := `{"type":"user","timestamp":"` + stamp(0) + `","message":{"content":"把价目表排好"}}` + "\n" + changed
	for _, c := range []struct {
		name, rows string
		at         int
		want       bool
	}{
		{"还在跑", launch(31, mid, true), 62, false},
		{"跑了两小时没交回", launch(31, mid, true), 31 + int(checkerStall.Minutes()), true},
		{"交回八分钟", launch(31, mid, true) + back(54, "completed"), 62, false},
		{"交回满半小时", launch(31, mid, true) + back(54, "completed"), 84, true},
		{"被停掉，从派出算", launch(31, mid, true) + back(40, "killed"), 62, true},
		{"前台跑完八分钟", launch(54, mid, false), 62, false},
		{"别的代理交回不算", launch(31, "排版", true) + back(54, "completed"), 62, true},
	} {
		now = func() time.Time { return start.Add(time.Duration(c.at) * time.Minute) }
		sid := fmt.Sprint("back-", len(c.rows), "-", c.at)
		tr := filepath.Join(home, sid+".jsonl")
		os.WriteFile(tr, []byte(first+c.rows), 0o600)
		setReflect(sid, now().Add(-reflectEvery))
		if got := reflection(sid, tr) != ""; got != c.want {
			t.Errorf("%s：催=%v，应为 %v", c.name, got, c.want)
		}
	}
}

// 里层类型不在最前就认不出：照常解析，不当成没人读的行
func TestCodexSkipUnknown(t *testing.T) {
	for line, want := range map[string]bool{
		`{"timestamp":"x","type":"event_msg","payload":{"turn_id":"t","type":"task_started"}}`: false,
		`{"timestamp":"x","type":"event_msg","payload":{"type":"token_count"}}`:                true,
		`{"timestamp":"x","type":"compacted","payload":{"message":"x"}}`:                       true,
	} {
		if codexSkip()([]byte(line)) != want {
			t.Errorf("跳过应为 %v：%s", want, line)
		}
	}
}

// 时间没拨成就不算到点，不然每用一次工具都催
func TestReflectNotDueWhenNotSaved(t *testing.T) {
	isolateReview(t)
	os.MkdirAll(filepath.Join(hubHome(), "sessions"), 0o777)
	setReflect("locked", now().Add(-reflectEvery))
	os.Chmod(reflectFile("locked"), 0o444) // Windows 上改名盖不掉只读文件；别的系统盖得掉，照常只到点一次
	defer os.Chmod(reflectFile("locked"), 0o666)
	n := 0
	for range 3 {
		if reflectDue("locked") {
			n++
		}
	}
	if n > 1 {
		t.Errorf("催了 %d 次", n)
	}
}
