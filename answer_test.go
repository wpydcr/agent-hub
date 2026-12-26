package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// onLines puts events on lines that can be compared: kind, + or - for how it went, text, what was asked, from, to.
func onLines(evs []Event) (lines []string) {
	for _, e := range evs {
		l := e.Kind
		if e.OK != nil {
			l += map[bool]string{true: "+", false: "-"}[*e.OK]
		}
		l += " " + e.Text
		if e.Ask != "" {
			l += " {" + strings.ReplaceAll(e.Ask, "\x1f", "|") + "}"
		}
		if e.From != "" {
			l += " <" + e.From
		}
		if e.To != "" {
			l += " >" + e.To
		}
		lines = append(lines, l)
	}
	return lines
}

func sameLines(t *testing.T, what string, evs []Event, want ...string) {
	t.Helper()
	if got := onLines(evs); !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Rows as Codex writes them: a call, and what came back.
func cxCalls(name, id, args string) string {
	return `{"timestamp":"2031-04-05T09:00:00Z","type":"response_item","payload":{"type":"function_call","name":"` + name + `","call_id":"` + id + `","arguments":` + asJSON(args) + `}}`
}

func cxBack(id, out string) string {
	return `{"timestamp":"2031-04-05T09:01:00Z","type":"response_item","payload":{"type":"function_call_output","call_id":"` + id + `","output":` + asJSON(out) + `}}`
}

// A message of the user's in several pieces, each with a mark of who has put it there.
func cxPieces(pieces ...string) string {
	var text, from []any
	for i := 0; i < len(pieces); i += 2 {
		from = append(from, cxObject{"provenance": cxObject{"type": pieces[i]}})
		text = append(text, cxObject{"type": "input_text", "text": pieces[i+1]})
	}
	return `{"timestamp":"2031-04-05T09:02:00Z","type":"response_item","payload":{"type":"message","role":"user","content":` + asJSON(text) + `,"internal_chat_message_metadata_passthrough":{"content_item_metadata":` + asJSON(from) + `}}}`
}

func cxReply(answers ...any) string {
	return cxPieces("user", "<send_user_message_question_reply>\n"+asJSON(answers)+"\n</send_user_message_question_reply>")
}

func cxTo(call string, n int, question, answer string) any {
	return cxObject{"questionItemId": asJSON([]any{"request_user_input_async", call, n}), "question": question, "answer": answer}
}

// On the command line of Codex what the user picks and writes in a dialog comes back as the result of the tool.
func TestCodexDialog(t *testing.T) {
	ask := cxCalls("request_user_input", "c1", `{"questions":[{"id":"tiles","header":"Tiles","question":"Which tiles?","options":[{"label":"Slate","description":"lasts longest"},{"label":"Tin","description":"half the price"}]},{"id":"gutter","header":"Gutter","question":"New gutters too?","options":[{"label":"Yes","description":""},{"label":"No","description":""}]}]}`)
	tiles, gutter := "Which tiles?\n- Slate: lasts longest\n- Tin: half the price {Which tiles?|Slate|Tin}", "New gutters too?\n- Yes\n- No {New gutters too?|Yes|No}"
	sameLines(t, "one answered, one passed over", cxRead(t, cxSample(t, ask, cxBack("c1", `{"answers":{"tiles":{"answers":["Slate","user_note: only the north side"]},"gutter":{"answers":[]}}}`))),
		"ask+ "+tiles, "ask- "+gutter, "answer Slate\nonly the north side {Which tiles?|Slate|Tin}")
	sameLines(t, "nobody has answered yet", cxRead(t, cxSample(t, ask)), "ask "+tiles, "ask "+gutter)
	sameLines(t, "closed", cxRead(t, cxSample(t, ask, cxBack("c1", "request_user_input was cancelled before receiving a response"))), "ask- "+tiles, "ask- "+gutter)
	sameLines(t, "a form somebody else has filled in", cxRead(t, cxSample(t, cxCalls("read_form", "c2", `{}`), cxBack("c2", `{"answers":{"tiles":{"answers":["Slate"]}}}`))), "tool read_form")
}

// In the app a question stands beside the work, and the answer is a message that names the call. The options are only in the call.
func TestCodexAppQuestion(t *testing.T) {
	ask := cxCalls("request_user_input_async", "c7", `{"questions":[{"title":"Move the piano or sell it?","options":["Move it","Sell it"]},{"title":"Which day suits you?"}]}`)
	piano, day := "Move the piano or sell it?\n- Move it\n- Sell it {Move the piano or sell it?|Move it|Sell it}", "Which day suits you? {Which day suits you?}"
	shown := cxBack("c7", `{"accepted":true}`)
	sameLines(t, "open", cxRead(t, cxSample(t, ask, shown)), "ask "+piano, "ask "+day)
	sameLines(t, "picked", cxRead(t, cxSample(t, ask, shown, cxReply(cxTo("c7", 0, "Move the piano or sell it?", "Sell it")))),
		"ask+ "+piano, "ask "+day, "answer Sell it {Move the piano or sell it?|Move it|Sell it}")
	sameLines(t, "in their own words, the second one first", cxRead(t, cxSample(t, ask, shown, cxReply(cxTo("c7", 1, "Which day suits you?", "Friday, after ten"), cxTo("c7", 0, "Move the piano or sell it?", "Give it to the school")))),
		"ask+ "+piano, "ask+ "+day, "answer Friday, after ten {Which day suits you?}", "answer Give it to the school {Move the piano or sell it?|Move it|Sell it}")
	sameLines(t, "never shown", cxRead(t, cxSample(t, ask, cxBack("c7", "failed to parse function arguments: unknown field `header`"))), "ask- "+piano, "ask- "+day)
	for _, other := range []any{cxTo("c9", 0, "Red or white?", "Red"), cxTo("c7", 5, "Red or white?", "Red"), cxTo("c7", -1, "Red or white?", "Red")} { // asked in a part of the thread that is not here
		sameLines(t, "a question from elsewhere", cxRead(t, cxSample(t, ask, shown, cxReply(other))), "ask "+piano, "ask "+day, "answer Red {Red or white?}")
	}
}

// Claude shows a dialog and waits. What it asked is in the call, the answer in the result.
func TestClaudeDialog(t *testing.T) {
	questions := `[{"question":"Which bread for the fair?","header":"Bread","multiSelect":false,"options":[{"label":"Rye","description":"keeps for a week"},{"label":"Buns","description":""}]},{"question":"Open on Sunday?","header":"Sunday","options":[{"label":"Yes"},{"label":"No"}]}]`
	ask := `{"type":"assistant","uuid":"u1","timestamp":"2031-04-05T09:00:00Z","message":{"content":[{"type":"tool_use","id":"t1","name":"AskUserQuestion","input":{"questions":` + questions + `}}]}}`
	back := func(more string, failed bool) string {
		return `{"type":"user","uuid":"u2","timestamp":"2031-04-05T09:05:00Z",` + more + `,"message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":` + asJSON(failed) + `,"content":"what came of it"}]}}`
	}
	bread, sunday := "Which bread for the fair?\n- Rye: keeps for a week\n- Buns {Which bread for the fair?|Rye|Buns}", "Open on Sunday?\n- Yes\n- No {Open on Sunday?|Yes|No}"
	for _, c := range []struct {
		what string
		rows []string
		want []string
	}{
		{"open", []string{ask}, []string{"ask " + bread, "ask " + sunday}},
		{"one answered", []string{ask, back(`"toolUseResult":{"questions":`+questions+`,"answers":{"Which bread for the fair?":"Buns"},"annotations":{"Which bread for the fair?":{"notes":"with seeds"}}}`, false)},
			[]string{"ask+ " + bread, "ask- " + sunday, "answer Buns\nwith seeds {Which bread for the fair?|Rye|Buns}"}},
		{"closed", []string{ask, back(`"toolUseResult":"Error: closed","toolDenialKind":"user-rejected"`, true)}, []string{"ask- " + bread, "ask- " + sunday, "reject "}},
		{"held by a hook", []string{ask, back(`"toolUseResult":"Error: held"`, true)}, []string{"ask- " + bread, "ask- " + sunday}},
	} {
		evs, _, err := readClaude(cxSample(t, c.rows...), 0)
		if err != nil {
			t.Fatal(err)
		}
		sameLines(t, c.what, evs, c.want...)
	}
}

// What the app itself puts into a message is not the user's, whatever mark it has.
func TestCodexAppText(t *testing.T) {
	const own = "<codex_internal_context source=\"user_goal\">\nUser set goal status: \"active\".\n</codex_internal_context>"
	sameLines(t, "nothing but the app's", cxRead(t, cxSample(t, cxPieces("user", own))))
	sameLines(t, "beside their words", cxRead(t, cxSample(t, cxPieces("user", own, "user", "Paint the hall first"))), "user Paint the hall first")
	for _, asks := range []string{
		"What is <codex_internal_context> in my record?",
		"Each round I see " + own + "\nWho writes that?",
		own + "\nWho writes that?",
	} {
		sameLines(t, "they ask about it", cxRead(t, cxSample(t, cxPieces("user", asks))), "user "+asks)
	}
}

// Above their words the app says what they had open and which chats they linked.
func TestCodexWrapped(t *testing.T) {
	chats := "## Referenced chats with Codex:\nThese are live references, not contents.\n[{\"hostId\":\"local\",\"threadId\":\"t1\"}]\n\n"
	for _, c := range []struct{ text, want string }{
		{chats + "## My request:\nGive hall B to the potters", "Give hall B to the potters"},
		{chats + "## My request for Codex:\nGive hall B to the potters", "Give hall B to the potters"},
		{"# Context from my IDE setup:\n\n## Active file: rota.md\n\n## Open tabs:\n- rota.md: clinic/rota.md\n- fees.md: clinic/fees.md\n\n## My request:\nWho is on duty on Monday?\n", "Who is on duty on Monday?"},
		{chats + "## My request:\nTurn this into a letter:\n## My request:\nA later train", "Turn this into a letter:\n## My request:\nA later train"},
		// what they handed over, and what they wrote themselves
		{"# Files mentioned by the user:\n\n## fees.pdf: C:/clinic/fees.pdf\n\n## My request:\nRaise them by a tenth", ""},
		{"# Response annotations:\nToo stiff\n## My request:\nWrite it again", ""},
		{"# Plan for the fair\nTwo ovens\n## My request:\nCheck the plan", ""},
		{"Is this right?\n" + chats + "## My request:\nGive hall B to the potters", ""},
	} {
		sameLines(t, "message", cxRead(t, cxSample(t, cxPieces("user", c.text))), "user "+firstOf(c.want, c.text))
	}
}

// The goal the app drives a session with: who set it, and only when it changes.
func TestCodexGoal(t *testing.T) {
	set := func(text, status string) string {
		return `{"type":"event_msg","payload":{"type":"thread_goal_updated","threadId":"t","goal":{"objective":` + asJSON(text) + `,"status":"` + status + `"}}}`
	}
	tell := func(text string) string { // the app writes it for the model whenever it is another one
		return `{"type":"response_item","payload":{"type":"function_call_output","id":` + asJSON("g"+text) + `,"name":"goal_objective","namespace":"agent","output":` + asJSON(text) + `}}`
	}
	app := func(text string) string {
		return cxPieces("harness", "<codex_internal_context source=\"user_goal\">\n"+text+"\n</codex_internal_context>")
	}
	a := cxRead(t, cxSample(t,
		set("All three halls ready", "active"), app(`User set the goal: "All three halls ready"`), tell("All three halls ready"), app("Continue working toward the active thread goal."),
		set("All three halls ready", "paused"),
		tell("Hall one ready, then stop"), app("Continue working toward the active thread goal."),
		app("User cleared the goal."),
		tell("Bake for the fair"), tell("Bake for the fair"),
		cxPieces("user", "It says\nUser cleared the goal.\nin here. Who was that?")))
	sameLines(t, "goals", a, "goal All three halls ready <user", "goal Hall one ready, then stop", "goal  <user", "goal Bake for the fair", "user It says\nUser cleared the goal.\nin here. Who was that?")
}

// A turn of Claude's that ends because the service refuses is no reply of the session's.
func TestClaudeApiError(t *testing.T) {
	evs, _, _ := readClaude(cxSample(t,
		`{"type":"assistant","uuid":"u1","isApiErrorMessage":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error: 400 This model takes no audio."}]}}`,
		`{"type":"assistant","uuid":"u2","isApiErrorMessage":false,"message":{"content":[{"type":"text","text":"The till shows API Error: 400. I have called the shop."}]}}`), 0)
	sameLines(t, "errors", evs, "error API Error: 400 This model takes no audio.", "say The till shows API Error: 400. I have called the shop.")
}

// Looking at a picture is a tool call in older versions and a row of its own in newer ones.
func TestCodexLooksAtPicture(t *testing.T) {
	sameLines(t, "pictures", cxRead(t, cxSample(t,
		cxCalls("view_image", "c1", `{"path":"shop/front.png"}`), cxBack("c1", "attached"),
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"ImageView","id":"exec-1","path":"clinic/scan.png"}}}`,
		cxCalls("list_images", "c2", `{"path":"shop"}`))),
		"read shop/front.png", "read clinic/scan.png", "tool list_images")
}

// Which helpers have not handed back. What they write in between comes sealed and says nothing, and it does not hand anything back.
func TestCodexHelpersOut(t *testing.T) {
	reached := func(id, kind, who string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","id":"` + id + `","kind":"` + kind + `","agent_path":"` + who + `"}}}`
	}
	letter := func(kind, from, text string) string {
		return `{"type":"response_item","payload":{"type":"agent_message","author":"` + from + `","recipient":"/root","content":[{"type":"input_text","text":` + asJSON("Message Type: "+kind+"\nTask name: /root\nSender: "+from+"\nPayload:\n"+text) + `}]}}`
	}
	var rows []string
	for _, step := range []struct {
		what string
		rows []string
		want []string // the helpers that are out after it
	}{
		{"two set out", []string{
			cxCalls("spawn_agent", "a", `{"task_name":"baker","message":"sealed"}`), reached("a", "started", "/root/baker"), cxBack("a", `{"task_name":"/root/baker"}`),
			cxCalls("spawn_agent", "b", `{"task_name":"florist","message":"sealed"}`), reached("b", "started", "/root/florist"), cxBack("b", `{"task_name":"/root/florist"}`)}, []string{"/root/baker", "/root/florist"}},
		{"one was not let in", []string{cxCalls("spawn_agent", "c", `{"task_name":"waiter","message":"sealed"}`), cxBack("c", "agent thread limit reached")}, []string{"/root/baker", "/root/florist"}},
		{"a sealed word in between", []string{letter("MESSAGE", "/root/baker", "")}, []string{"/root/baker", "/root/florist"}},
		{"one that can be read", []string{letter("MESSAGE", "/root/florist", "White roses or red ones?")}, []string{"/root/baker", "/root/florist"}},
		{"one is back", []string{letter("FINAL_ANSWER", "/root/baker", "Two hundred rolls ordered.")}, []string{"/root/florist"}},
		{"a remark asks for nothing", []string{cxCalls("send_message", "d", `{"target":"baker","message":"sealed"}`), reached("d", "interacted", "/root/baker"), cxBack("d", "")}, []string{"/root/florist"}},
		{"it gets more to do", []string{cxCalls("followup_task", "e", `{"target":"baker","message":"sealed"}`), reached("e", "interacted", "/root/baker"), cxBack("e", "")}, []string{"/root/florist", "/root/baker"}},
		{"so does one that is still out", []string{cxCalls("followup_task", "i", `{"target":"florist","message":"sealed"}`), reached("i", "interacted", "/root/florist"), cxBack("i", "")}, []string{"/root/baker", "/root/florist"}},
		{"nobody has that name", []string{cxCalls("interrupt_agent", "f", `{"target":"flor"}`), cxBack("f", "agent not found")}, []string{"/root/baker", "/root/florist"}},
		{"one is stopped", []string{cxCalls("interrupt_agent", "g", `{"target":"florist"}`), reached("g", "interrupted", "/root/florist"), cxBack("g", `{"previous_status":"running"}`)}, []string{"/root/baker"}},
		{"another session gets a letter", []string{cxCalls("send_message_to_thread", "h", `{"threadId":"t9","prompt":"Book the hall"}`), cxBack("h", "ok")}, []string{"/root/baker"}},
		{"the user stops everything", []string{`{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}`}, nil},
	} {
		rows = append(rows, step.rows...)
		evs := cxRead(t, cxSample(t, rows...))
		var out []string
		for _, e := range stillOut(evs) {
			out = append(out, e.To)
		}
		if !slices.Equal(out, step.want) {
			t.Errorf("%s: out are %v, want %v", step.what, out, step.want)
		}
		if n := slices.IndexFunc(evs, func(e Event) bool { return e.Kind == "report" }); n >= 0 && (evs[n].Text != "Two hundred rolls ordered." || evs[n].From != "/root/baker") {
			t.Errorf("%s: the report reads %+v", step.what, evs[n])
		}
		if slices.ContainsFunc(evs, func(e Event) bool { return e.arrived() && e.Text == "" }) {
			t.Errorf("%s: something has come in that says nothing", step.what)
		}
	}
}

// Most of a long record is of no use here. It is passed over by its beginning, and nothing that counts goes with it.
func TestCodexPassesOver(t *testing.T) {
	row := func(typ, payload string) string {
		return `{"timestamp":"2031-04-05T09:00:00Z","type":"` + typ + `","payload":{` + payload + `}}`
	}
	rows := []string{
		row("session_meta", `"id":"t","cwd":"/mill"`),
		row("response_item", `"type":"custom_tool_call","name":"exec","call_id":"x1","input":"await tools.exec_command({cmd: 'cat stock.csv'})"`),
		row("response_item", `"type":"custom_tool_call_output","id":"o1","call_id":"x1","output":[{"type":"input_text","text":"40 sacks"}]`),
		row("event_msg", `"type":"item_completed","turn_id":"u","item":{"type":"CommandExecution","id":"x2","command":"cat stock.csv","status":"completed","exit_code":0,"aggregated_output":"40 sacks"}`),
		row("event_msg", `"type":"item_completed","turn_id":"u","item":{"type":"AgentMessage","id":"m2","content":[{"type":"Text","text":"Forty sacks."}]}`),
		row("response_item", `"type":"reasoning","id":"r1","encrypted_content":"sealed"`),
		row("response_item", `"type":"message","id":"m1","role":"developer","content":[{"type":"input_text","text":"Be brief"}]`),
		row("event_msg", `"type":"token_count","info":{"total":1}`),
		row("world_state", `"files":"stock.csv"`),
		row("compacted", `"message":"","replacement_history":[{"type":"message","role":"user"}]`),
		cxPieces("user", `Why does it say "role":"developer" and "payload":{"type":"reasoning" there?`),
		cxCalls("exec_command", "x3", `{"cmd":"wc -l stock.csv"}`), cxBack("x3", "40 stock.csv"),
		cxCalls("wait_agent", "x4", `{}`), cxBack("x4", `{"timed_out":true}`),
		row("response_item", `"type":"message","id":"m3","role":"assistant","content":[{"type":"output_text","text":"Forty sacks."}]`),
	}
	want := []string{"tool exec", "run+ cat stock.csv", "compact ", `user Why does it say "role":"developer" and "payload":{"type":"reasoning" there?`, "run wc -l stock.csv", "tool wait_agent", "say Forty sacks."}
	evs := cxRead(t, cxSample(t, rows...))
	sameLines(t, "what is left", evs, want...)
	if evs[0].Out != "" || evs[1].Out != "40 sacks" || evs[2].At.IsZero() || evs[4].Out != "40 stock.csv" {
		t.Errorf("what exec returned has rows of its own and is not read again, all else is: %+v", evs)
	}
	// written in another order the same rows say the same
	for i, r := range rows {
		var v any
		json.Unmarshal([]byte(r), &v)
		rows[i] = asJSON(v)
	}
	sameLines(t, "in another order", cxRead(t, cxSample(t, rows...)), want...)
}
