package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
func TestReplyInTheApp(t *testing.T) {
	st := onCodex(t)
	defer func(d time.Duration) { markMax = d }(markMax)
	markMax = time.Second
	const title, day = "We said the old shop only. Bake for the new one too?", "Which day for the oven?"
	st.row(cxCalls("request_user_input_async", "c1", `{"questions":[{"title":"`+title+`","options":["Bake for both","No"]},{"title":"`+day+`"}]}`))
	st.row(cxBack("c1", `{"accepted":true}`))
	st.reply.Store(`{"want":"Bread in both shops","bar":[{"must":"Bread in both","there":"no"}],"holds":[{"rule":"The old shop only","quote":"the old shop only"}],"size":"work","tell_them":"x"}`)
	answers := []any{cxTo("c1", 0, title, "Bake for both"), cxTo("c1", 1, day, "")}
	time.AfterFunc(200*time.Millisecond, func() { st.row(cxReply(answers...)) })
	st.typed(replyTag(answers...))
	said := section(st.asked.Load().(string), "What they said (")
	if strings.Count(said, "Bake for both") != 1 || !strings.Contains(said, "picked an option the session wrote: Bake for both") || strings.Contains(said, "questionItemId") {
		t.Error("the whole reply counts as typed by them:", said)
	}
	if h := st.state().Brief.Holds; len(h) != 0 {
		t.Error("the session's own words have become a limit of theirs:", h)
	}
	st.write("bread.md")
	st.write("bread.md")
	if s := st.state(); st.calls.Load() != 1 || len(s.Said) != 1 || s.Said[0].Text != "(asked: "+title+") Bake for both" || !s.fresh() {
		t.Errorf("one reply, looked at %d times: %v", st.calls.Load(), s.Said)
	}
	// Two questions in one dialog get the same answer at the same moment. No hook tells about these.
	st.row(cxCalls("request_user_input", "c2", `{"questions":[{"id":"a","question":"Rye on Monday?"},{"id":"b","question":"Rye on Friday?"}]}`))
	st.row(cxBack("c2", `{"answers":{"a":{"answers":["Yes"]},"b":{"answers":["Yes, my pin is hidden, the password is tulip7"]}}}`))
	st.write("bread.md")
	if s := fmt.Sprint(st.state().Said); !strings.Contains(s, "Monday?) Yes") || !strings.Contains(s, "Friday?) Yes") || strings.Contains(s, "tulip7") {
		t.Error("both are theirs, and no password gets into a file of ours:", s)
	}
}

// A dialog comes up. What it asks is in front of the outsider once, whether the record has it already or not.
func TestAskedOnce(t *testing.T) {
	asks := cxObject{"questions": []any{cxObject{"id": "hall", "question": "Which hall for the <potters>?", "options": []any{cxObject{"label": "By the river", "description": "it has a sink"}, cxObject{"label": "In the attic", "description": ""}}},
		cxObject{"id": "day", "question": "Friday or Saturday?"}}}
	for _, inRecord := range []bool{false, true} {
		for _, codex := range []bool{false, true} {
			st, tool := onStage(t), "AskUserQuestion"
			if codex {
				st, tool = onCodex(t), "request_user_input"
			}
			call := func(id string) {
				if codex {
					st.row(cxCalls(tool, id, asJSON(asks)))
				} else {
					st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": tool, "input": asks}}}})
				}
			}
			if call("q1"); codex { // held back once already
				st.row(cxBack("q1", "held back"))
			} else {
				st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "q1", "is_error": true, "content": "held back"}}}})
			}
			if inRecord {
				call("q2")
			}
			st.call("before", Call{Tool: tool, Input: asks})
			in := st.asked.Load().(string)
			if asked := section(in, "What it asked them"); strings.Count(in, "for the <potters>?") != 1 || strings.Count(in, "Friday or Saturday?") != 1 || !strings.Contains(asked, "By the river: it has a sink") || !strings.Contains(asked, "no answer yet") || strings.Contains(asked, "never saw") {
				t.Errorf("Codex %v, in the record %v: %s", codex, inRecord, asked)
			}
			if !strings.Contains(section(in, "Now"), "about to ask them what stands last") {
				t.Error("nobody knows what this is about:", section(in, "Now"))
			}
			st.busy.Wait()
		}
	}
	// They have answered while somebody was still reading the question. Later on it asks the same again.
	yes, at := true, time.Now()
	evs := []Event{{Kind: "ask", Text: "Rye or buns?", At: at, OK: &yes}, {Kind: "answer", Text: "Rye", Ask: "Rye or buns?", At: at.Add(9 * time.Second)}}
	for again, after := range map[bool]time.Duration{false: time.Second, true: time.Minute} {
		in := Material{Events: withNews(evs, []News{{Kind: "ask", Text: "Rye or buns?", At: at.Add(after)}}), Asks: true}.text(atStop)
		if strings.Contains(section(in, "What it asked them"), "no answer yet: Rye or buns?") != again {
			t.Errorf("asked again %v: %s", again, in)
		}
	}
}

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
func TestGoalInFront(t *testing.T) {
	evs := []Event{{Kind: "goal", Text: "Paint every fence on the farm"}, {Kind: "user", Text: "Only the gate"}, {Kind: "run", Text: "stir the paint"}}
	for _, moment := range []string{atNews, atTimer, atStop} {
		if in := (Material{Events: evs}.text(moment)); !strings.Contains(section(in, "The goal the session has set itself"), "Paint every fence") || !strings.Contains(in, "out of date") {
			t.Errorf("%s: nobody sees what drives it on: %s", moment, in)
		}
	}
	set := append(slices.Clone(evs), Event{Kind: "goal", Text: "The gate in green, no other paint.", From: "user"})
	if in := (Material{Events: set}.text(atStop)); !strings.Contains(section(in, "The goal they have set in the app"), "The gate in green") || strings.Contains(in, "Paint every fence") {
		t.Error("the one they have set themselves counts:", in)
	}
	if in := (Material{Events: append(set, Event{Kind: "goal", From: "user"})}.text(atStop)); strings.Contains(in, "# The goal") {
		t.Error("they have taken it back:", in)
	}
	const brief = `{"want":"A painted gate","bar":[{"must":"Green","there":"no"}],"holds":[{"rule":"a","quote":"no other paint"},{"rule":"b","quote":"every fence on the farm"}],"size":"work","tell_them":"x"}`
	if b, err := parseBrief(brief, set); err != nil || len(b.Holds) != 1 || b.Holds[0].Rule != "a" || b.Holds[0].By != "" {
		t.Errorf("only what they wrote themselves binds in their name: %+v %v", b.Holds, err)
	}
	set[3].Text = "The gate in green. The password for the shed is tulip7"
	if hide(set); strings.Contains(set[3].Text, "tulip7") {
		t.Error("a password in a goal:", set[3].Text)
	}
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

// Codex wakes no session that has stopped when a helper is done. So it does not stop while some are out: once for each batch.
func TestStopsWithHelpersOut(t *testing.T) {
	st := onCodex(t)
	st.says(map[string]string{"news": dinnerBrief, "stop": `{"leave": true}`, "letter": `{"changes": false}`})
	st.typed("The dinner: no nuts, in anything")
	st.write("menu.md")
	st.ran("ls", "menu.md")
	st.sent("old", 50*time.Minute) // it must have died
	stop := func() (string, int) {
		st.write("menu.md")
		st.calls.Store(0)
		change("claude", "s1", func(s *State) { s.Began, s.Done = time.Now(), false }) // they spoke before that
		a := st.call("stop", Call{Text: "The others are at it."})
		st.busy.Wait()
		return a.Wake, int(st.calls.Load())
	}
	if wake, looks := stop(); wake != "" || looks != 1 {
		t.Errorf("one that will not come back holds it up: %q, %d looks", wake, looks)
	}
	st.sent("baker", 5*time.Minute)
	st.sent("florist", time.Minute)
	wake, looks := stop()
	if !strings.Contains(wake, "/root/baker, /root/florist") || !strings.Contains(wake, "`wait_agent`") || strings.Contains(wake, "/root/old") || looks != 0 {
		t.Errorf("what they bring reaches nobody: %q, %d looks", wake, looks)
	}
	if s := st.state(); !s.works() || s.Woken != 0 {
		t.Errorf("it is at work, and this was no round about something that is missing: %+v", s)
	}
	if wake, looks := stop(); wake != "" || looks != 1 {
		t.Errorf("sent back twice for one batch, or nobody looks: %q, %d looks", wake, looks)
	}
	st.back("baker")
	st.sent("cellar", 0)
	if wake, _ := stop(); !strings.Contains(wake, "/root/florist, /root/cellar") || strings.Contains(wake, "baker") {
		t.Errorf("somebody else is out now: %q", wake)
	}
	st.back("florist")
	st.back("cellar")
	if wake, _ := stop(); wake != "" {
		t.Errorf("all are back: %q", wake)
	}
	// They have just spoken and read what it says now. So that is looked at all the same.
	st.sent("driver", 0)
	st.typed("And the cars?")
	st.write("cars.md")
	st.ran("ls", "cars.md")
	st.write("cars.md")
	st.calls.Store(0)
	if a := st.call("stop", Call{Text: "The driver is asked."}); !strings.Contains(a.Wake, "/root/driver") || st.calls.Load() != 1 {
		t.Errorf("they read this reply now: %q, %d looks", a.Wake, st.calls.Load())
	}
	// They have pressed stop.
	st.sent("singer", 0)
	st.call("interrupt", Call{})
	if a := st.call("stop", Call{Text: "Stopped."}); a.Wake != "" {
		t.Errorf("they wanted it to stop: %q", a.Wake)
	}
}

// Claude goes on by itself when a helper is done.
func TestClaudeNeedNotWait(t *testing.T) {
	st := onStage(t)
	st.h.wait = claude.wait
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": "h1", "name": "Agent", "input": cxObject{"description": "Ask the town about parking"}}}}})
	st.line(cxObject{"type": "user", "timestamp": now(), "toolUseResult": cxObject{"status": "async_launched"}, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "h1", "content": "started"}}}})
	st.write("todo.md")
	if a := st.call("stop", Call{Text: "The town is asked."}); a.Wake != "" {
		t.Error(a.Wake)
	}
}

// One helper has handed over and the session stops with the result. Another one never ends, or has left no record. So nobody would look
// at what is there: after a while somebody does, once.
func TestStopBesideOneThatNeverEnds(t *testing.T) {
	old := hangs
	hangs = 300 * time.Millisecond
	defer func() { hangs = old }()
	for _, gone := range []bool{false, true} {
		for _, missing := range []bool{false, true} {
			st := onStage(t)
			st.h.stop = 1500 * time.Millisecond
			st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`})
			if missing {
				st.says(map[string]string{"news": moveBrief, "stop": moveBrief})
			}
			st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
			st.write("todo.md")
			st.call("batch", Call{})
			st.write("todo.md")
			change("claude", "s1", func(s *State) { s.Began = time.Now() }) // a helper has reported since
			file := filepath.Join(st.root, "agent-a1.jsonl")
			if !gone {
				stop, over := make(chan bool), make(chan bool)
				go func() {
					defer close(over)
					for {
						os.WriteFile(file, []byte(now()), 0o600)
						select {
						case <-stop:
							return
						case <-time.After(50 * time.Millisecond):
						}
					}
				}()
				defer func() { close(stop); <-over }()
			}
			st.calls.Store(0)
			began := time.Now()
			a := st.call("stop", Call{Text: "The rooms are drawn.", Running: []Job{{What: "npm run preview"}, {What: "Keep an eye on the orders", File: file}}})
			switch took := time.Since(began); {
			case st.calls.Load() != 1 || took < hangs:
				t.Errorf("gone %v, missing %v: looked at %d times, after %v", gone, missing, st.calls.Load(), took)
			case missing != strings.Contains(a.Wake, "Whether the lease allows"):
				t.Errorf("gone %v, missing %v: %q", gone, missing, a.Wake)
			case !missing && gone != strings.Contains(a.Wake, "Keep an eye on the orders"):
				t.Errorf("gone %v: %q", gone, a.Wake)
			}
			st.busy.Wait()
		}
	}
}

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
func TestLetGoIsNotDone(t *testing.T) {
	for name, c := range map[string]struct {
		reply    string
		has, not string
	}{
		"half a move":   {`{"leave": true, "bar": [{"must": "A new lease", "there": "seen"}, {"must": "The movers are booked", "there": "no"}]}`, "The movers are booked", "nothing missing"},
		"a full pantry": {`{"leave": true, "bar": [{"must": "Rice for forty", "there": "seen"}]}`, "nothing missing", "Rice"},
		"no list":       {`{"leave": true}`, "nothing missing", "not seen"},
	} {
		st := onStage(t)
		st.reply.Store(goalBrief("Get it all ready", "ready"))
		st.types("Get it all ready")
		st.write("list.md")
		st.busy.Wait()
		st.write("list.md")
		st.reply.Store(c.reply)
		if a := st.call("stop", Call{Text: "That is as far as I get."}); a.Wake != "" {
			t.Fatalf("%s: not let go: %s", name, a.Wake)
		}
		if _, how := st.state().stands(3); !strings.Contains(how, c.has) || strings.Contains(how, c.not) {
			t.Errorf("%s: %s", name, how)
		}
	}
}

// The one that looks after the move hands over to another, and that one to a third. What the first has launched stops with nothing
// there. Whoever looks after it now has to be looked at again when it stops, and the outsider has to see the one that stopped. A
// session that was launched by one still at work leaves the others to that one.
func TestTakenOver(t *testing.T) {
	st := onStage(t)
	file := func(id string) string { return filepath.Join(st.root, id+".jsonl") }
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	st.h.origin = func(string, []Event) ([]string, string) { return nil, file("second") }
	put := func(id, up string, ended time.Time, lacks ...Demand) {
		change("claude", id, func(s *State) {
			s.Record, s.Active, s.Ended, s.N, s.Brief = file(id), ago(time.Minute), ended, 1, Brief{Want: "The part of " + id}
			if s.Done, s.Lacks = !ended.IsZero(), lacks; up != "" {
				s.Up = file(up)
			}
		})
	}
	put("first", "", ago(3*time.Hour))
	put("second", "first", ago(2*time.Hour))
	put("lamps", "first", ago(time.Hour), Demand{Must: "Every room is lit", There: "no"})
	put("walls", "first", ago(time.Hour))
	st.reply.Store(moveBrief)
	st.call("news", Call{Text: "Take over from me"})
	st.busy.Wait()
	in := section(st.asked.Load().(string), "The session that launched it")
	if !strings.Contains(in, "The one before that: ") || !strings.Contains(in, "Every room is lit") || strings.Contains(in, "The part of walls") {
		t.Error("it does not see what nobody looks after any more:", in)
	}
	s := st.state()
	if _, quiet := s.above(); quiet.IsZero() {
		t.Error("one of those has stopped, and that is no news for whoever looks after it now")
	}
	put("second", "first", time.Time{})
	if lines, quiet := s.above(); !quiet.IsZero() || strings.Contains(strings.Join(lines, "\n"), "Every room is lit") {
		t.Error("the one that launched it is at work and looks after them itself:", lines)
	}
}
