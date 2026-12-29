package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// row writes down a row of Codex's as if it had come up just now.
func (st *stage) row(r string) {
	st.line(json.RawMessage(regexp.MustCompile(`2031-04-05T09:0\d:00Z`).ReplaceAllString(r, now())))
}

// typed is what happens when something is sent in the app of Codex: the hook gets it with what the app has put around it.
func (st *stage) typed(prompt string) Answer {
	return st.call("news", cxIn(st.t, "UserPromptSubmit", cxObject{"prompt": prompt}))
}

func replyTag(answers ...any) string {
	return "<send_user_message_question_reply>\n" + asJSON(answers) + "\n</send_user_message_question_reply>"
}

const keepsGoing = "<codex_internal_context source=\"user_goal\">\nContinue working toward the active thread goal.\n</codex_internal_context>"

// What the app writes to get a session going again is not the user's, and neither is what it puts above their words. It gets nobody to
// look, and it does not undo that they have pressed stop... but the session is at work again.
func TestAppGetsItGoing(t *testing.T) {
	st := onCodex(t)
	st.line(cxSaid(time.Now(), "# Context from my IDE setup:\n\n## Open tabs:\n- seating.md: party/seating.md\n\n## My request:\nNo nuts, in anything"))
	st.write("menu.md")
	before := st.state()
	if len(before.Said) != 1 || before.Said[0].Text != "No nuts, in anything" {
		t.Errorf("their own words are: %v", before.Said)
	}
	st.call("interrupt", Call{})
	st.typed(keepsGoing)
	st.put("goal_objective", "It is in tune")
	st.write("menu.md")
	if s := st.state(); len(s.Said) != 1 || !s.Word.Equal(before.Word) || s.Cut {
		t.Errorf("nobody has said a word: %v, stopped by them: %v", s.Said, s.Cut)
	}
}

// Two messages in a row that begin alike are two, each there once and in the order they were sent, however many hooks come upon them.
func TestTurnRapidCorrectionFromRecord(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		list := strings.Repeat("Frames, canvas, paint. ", 25)
		was := len(st.state().Said)
		for _, end := range []string{"Buy these.", "Only compare prices."} {
			st.types(list + end)
			time.Sleep(2 * time.Millisecond)
		}
		for range 3 {
			st.write("list.md")
		}
		said := st.state().Said[was:]
		if len(said) == 3 { // the morning greeting of the stage
			said = said[1:]
		}
		if len(said) != 2 || !strings.HasSuffix(said[0].Text, "Buy these.") || !strings.HasSuffix(said[1].Text, "Only compare prices.") {
			t.Errorf("expected one copy of each message, got %v", said)
		}
	})
}

// sent writes down that a session on Codex has sent somebody out so long ago, back that they have handed over.
func (st *stage) sent(who string, ago time.Duration) {
	at := time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)
	st.line(cxObject{"type": "response_item", "timestamp": at, "payload": cxObject{"type": "function_call", "name": "spawn_agent", "call_id": who, "arguments": `{"task_name":"` + who + `","message":"sealed"}`}})
	st.line(cxObject{"type": "event_msg", "timestamp": at, "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "SubAgentActivity", "id": who, "kind": "started", "agent_path": "/root/" + who}}})
}

func (st *stage) back(who string) {
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "agent_message", "author": "/root/" + who, "content": []any{cxObject{"type": "input_text", "text": "Message Type: FINAL_ANSWER\nTask name: /root\nSender: /root/" + who + "\nPayload:\nDone."}}}})
}

// Codex wakes no session that has stopped when a helper is done. So it does not stop while some are out: it is told once for each batch.
// One that is out for too long has died, and one that has handed back is not waited for. Claude goes on by itself.
func TestWaitsForItsHelpers(t *testing.T) {
	st := onCodex(t)
	st.worked("Seat the guests")
	stop := func() string { return st.call("stop", Call{Text: "The others are at it."}).Wake }
	st.sent("lost", 2*backMax)
	st.sent("fast", time.Minute)
	st.back("fast")
	if w := stop(); w != "" {
		t.Error("nobody is out:", w)
	}
	st.sent("chairs", 0)
	if w := stop(); !strings.Contains(w, "chairs") || !strings.Contains(w, "`wait_agent`") || strings.Contains(w, "lost") || strings.Contains(w, "fast") {
		t.Error("its result would reach nobody:", w)
	}
	if w := stop(); w != "" {
		t.Error("told twice:", w)
	}
	time.Sleep(2 * time.Millisecond)
	st.sent("tables", 0)
	if w := stop(); !strings.Contains(w, "tables") {
		t.Error("it has sent out more:", w)
	}
	st = onStage(t)
	st.worked("Seat the guests")
	n := st.calls.Load()
	if a := st.call("stop", Call{Text: "The others are at it.", Running: []Job{{What: "chairs", File: "h1"}}}); a.Wake != "" || st.calls.Load() != n {
		t.Error("the host gets it going again, and somebody steps in:", a.Wake)
	}
}

// Somebody pastes a long list and says below it what they want. A helper needs that line more than the list.
func TestHelperGetsTheEnd(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types(strings.Repeat("Third row in the east, two tables, one socket.\n", 140) + "Go by this list, and give hall B to the potters")
		st.call("before", Call{Tool: "Agent"}) // that sends it out
		if a := st.call("helper", Call{Agent: "a1"}); !strings.Contains(a.Tell, "Third row") || !strings.Contains(a.Tell, "give hall B to the potters") || a.Wake != "" {
			t.Error("it knows the list and not what for:", tail(a.Tell, 300))
		}
	})
}

// A helper gets what they have said and nothing else, within bounds: no password, no map of the project, nothing of what was found.
func TestHelperKeepsLimitsWithinBudget(t *testing.T) {
	const limit = "Plan the move. Do not sign the lease."
	s := State{Advice: "Upload it", Missing: "Tickets", Left: []string{"Old travel plan"}, Said: []Words{{Text: limit}, {Text: "Check the attic. Password: basil99"}}}
	got := helperContext(s)
	if strings.Index(got, limit) < 0 || strings.Index(got, limit) > strings.Index(got, "Check the attic") || strings.Contains(got, "basil99") || !strings.Contains(got, "no permission") {
		t.Fatalf("wrong scope: %q", got)
	}
	for _, no := range []string{"Upload", "Tickets", "travel"} {
		if strings.Contains(got, no) {
			t.Errorf("leaked %q: %s", no, got)
		}
	}
	for _, n := range []int{1, 100, 500, 5000} {
		s.Said = []Words{{Text: strings.Repeat("Old. ", n)}, {Text: strings.Repeat("箱", n) + "禁止外运。"}}
		if got := helperContext(s); !utf8.ValidString(got) || utf8.RuneCountInString(got) > helperMax || !strings.HasSuffix(got, "禁止外运。") {
			t.Errorf("%d of them: %d characters, %q", n, utf8.RuneCountInString(got), tail(got, 40))
		}
	}
	if got := helperContext(State{}); got != "" {
		t.Errorf("nobody has said anything: %q", got)
	}
}

// What they say after a helper was sent out reaches it at its next change, once. One that is sent out later has it already.
func TestHelperGetsLaterWords(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.worked("Plan the crossing without buying tickets.")
		st.call("helper", Call{Agent: "navigator"})
		do := func(agent, tool string) string {
			time.Sleep(2 * time.Millisecond)
			return st.call("before", Call{Agent: agent, Tool: tool, Input: cxObject{"file_path": "b.md"}}).Tell
		}
		if s := do("navigator", "Write"); s != "" {
			t.Errorf("nothing has come since: %q", s)
		}
		st.types("Take the ferry. Password: basil99")
		st.call("helper", Call{Agent: "reader"})
		if s := do("navigator", map[bool]string{true: "view_image", false: "Read"}[st.h.wait != ""]); s != "" {
			t.Errorf("it only looks at something: %q", s)
		}
		if s := do("navigator", "Write"); !strings.Contains(s, "Take the ferry") || strings.Contains(s, "without buying") || strings.Contains(s, "basil99") {
			t.Errorf("it hears: %q", s)
		}
		if s := do("navigator", "Write"); s != "" {
			t.Errorf("told twice: %q", s)
		}
	})
}
