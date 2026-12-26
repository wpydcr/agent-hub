package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// row writes down a row of Codex's as if it had come up just now.
func (st *stage) row(r string) {
	st.line(json.RawMessage(regexp.MustCompile(`2031-04-05T09:0\d:00Z`).ReplaceAllString(r, now())))
}

// typed is what the hook gets when something is sent in the app of Codex.
func (st *stage) typed(prompt string) {
	st.call("news", cxIn(st.t, "UserPromptSubmit", cxObject{"prompt": prompt}))
	st.busy.Wait()
}

func replyTag(answers ...any) string {
	return "<send_user_message_question_reply>\n" + asJSON(answers) + "\n</send_user_message_question_reply>"
}

const keepsGoing = "<codex_internal_context source=\"user_goal\">\nContinue working toward the active thread goal.\n</codex_internal_context>"

// What the app writes to get a session going again is not the user's, and neither is what it puts above their words.
func TestAppGetsItGoing(t *testing.T) {
	st := onCodex(t)
	st.reply.Store(dinnerBrief)
	st.call("interrupt", Call{})
	st.typed(keepsGoing)
	if s := st.state(); st.calls.Load() != 0 || len(s.Said) != 0 || len(s.News) != 0 {
		t.Errorf("nobody has said a word, and it was looked at %d times: %v %v", st.calls.Load(), s.Said, s.News)
	}
	if st.state().Cut {
		t.Error("it is at work again, and still counts as stopped by the user")
	}
	st.typed("# Context from my IDE setup:\n\n## Open tabs:\n- seating.md: party/seating.md\n\n## My request:\nNo nuts, in anything")
	if s := st.state(); len(s.Said) != 1 || s.Said[0].Text != "No nuts, in anything" || st.calls.Load() != 1 {
		t.Errorf("their own words are: %v", s.Said)
	}
	if st.typed(""); len(st.state().Said) != 2 { // a picture and not a word
		t.Error("they have sent something, and nobody hears of it")
	}
}

// They answer a question in the app: a hook brings the reply, and a moment later the record has it. What the session wrote into the
// question is not theirs, and nobody thinks about one reply twice.

// A dialog comes up. What it asks is in front of the outsider once, whether the record has it already or not.

// It has asked, and goes on or stops. The outsider sees what they were asked and did not answer. Where they did, it stands with their words.
func TestAskedWithoutAnswer(t *testing.T) {
	yes, no := true, false
	bread := Event{Kind: "ask", Text: "Rye or buns?\n- Rye\n- Buns", OK: &yes}
	evs := []Event{{Kind: "user", Text: "Get the stall ready for the fair"}, bread, {Kind: "answer", Text: "Rye", Ask: "Rye or buns?\x1fRye\x1fBuns"}, {Kind: "run", Text: "price list"}, {Kind: "say", Text: "The prices are in."}}
	for _, moment := range []string{atNews, atTimer, atStop} {
		if in := (Material{Events: evs}.text(moment)); strings.Contains(in, "What it asked them") || strings.Count(in, "Rye or buns?") != 1 {
			t.Errorf("%s: nothing is open: %s", moment, in)
		}
		more := append(slices.Clone(evs), Event{Kind: "ask", Text: "Open on Sunday?\n- Yes\n- No"}, Event{Kind: "ask", Text: "Who pays for the awning?", OK: &no})
		asked := section(Material{Events: more}.text(moment), "What it asked them")
		if !strings.Contains(asked, "no answer yet: Open on Sunday? / - Yes") || !strings.Contains(asked, "never saw it or let it pass: Who pays for the awning?") || strings.Contains(asked, "Rye") {
			t.Errorf("%s: %s", moment, asked)
		}
	}
	for range 40 { // nobody reads what it asks
		evs = append(evs, Event{Kind: "ask", Text: fmt.Sprint("May the tent stand at place ", len(evs), "? ", strings.Repeat("It is dry there. ", 5))})
	}
	if asked := section(Material{Events: evs}.text(atStop), "What it asked them"); len(asked) > 2500 || !strings.Contains(asked, "older lines left out") || !strings.Contains(asked, fmt.Sprint("place ", len(evs)-1)) {
		t.Errorf("%d characters: %s", len(asked), asked)
	}
}

// The goal that drives a session of Codex: whose it is makes all the difference.

// sent writes down that a session on Codex has sent somebody out so long ago, back that they have handed over.
func (st *stage) sent(who string, ago time.Duration) {
	at := time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)
	st.line(cxObject{"type": "response_item", "timestamp": at, "payload": cxObject{"type": "function_call", "name": "spawn_agent", "call_id": who, "arguments": `{"task_name":"` + who + `","message":"sealed"}`}})
	st.line(cxObject{"type": "event_msg", "timestamp": at, "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "SubAgentActivity", "id": who, "kind": "started", "agent_path": "/root/" + who}}})
}

func (st *stage) back(who string) {
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "agent_message", "author": "/root/" + who, "content": []any{cxObject{"type": "input_text", "text": "Message Type: FINAL_ANSWER\nTask name: /root\nSender: /root/" + who + "\nPayload:\nDone."}}}})
}

// Codex wakes no session that has stopped when a helper is done. So it does not stop while some are out: once for each batch.

// Claude goes on by itself when a helper is done.

// One helper has handed over and the session stops with the result. Another one never ends, or has left no record. So nobody would look
// at what is there: after a while somebody does, once.

// Somebody pastes a long list and says below it what they want. A helper needs that line more than the list.
func TestHelperGetsTheEnd(t *testing.T) {
	for _, on := range []func(*testing.T) *stage{onStage, onCodex} {
		st := on(t)
		st.call("news", Call{User: true, Text: strings.Repeat("Third row in the east, two tables, one socket.\n", 140) + "Go by this list, and give hall B to the potters"})
		if a := st.call("helper", Call{Agent: "a1"}); !strings.Contains(a.Tell, "Third row") || !strings.Contains(a.Tell, "give hall B to the potters") {
			t.Error("it knows the list and not what for:", tail(a.Tell, 300))
		}
		st.busy.Wait()
	}
}

// They told it to stop half way, or it cannot get on without them. It is let go, and whoever looks after it must not read that
// all is there.

// The one that looks after the move hands over to another, and that one to a third. What the first has launched stops with nothing
// there. Whoever looks after it now has to be looked at again when it stops, and the outsider has to see the one that stopped. A
// session that was launched by one still at work leaves the others to that one.
