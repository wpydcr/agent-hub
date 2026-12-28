package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A review can ask for the missing result. It cannot start a conversation with itself.
func TestStopFeedbackDoesNotLoop(t *testing.T) {
	for _, host := range []func(*testing.T) *stage{onStage, onCodex} {
		st := host(t)
		const job = "Deliver the poster"
		if st.h.silent {
			st.line(cxSaid(time.Now(), job))
		} else {
			st.types(job)
			st.busy.Wait()
		}
		change(st.h.name, "s1", func(s *State) {
			s.Record, s.Dir, s.Began = st.path, st.root, time.Now()
			s.N, s.Brief = 1, Brief{Goal: &Goal{Job: job, Quote: job, By: "user"}, Size: "work"}
		})
		st.reply.Store(`{"leave":false,"quote":"Deliver the poster","missing":"Poster","action":"Attach the poster."}`)
		if a := st.call("stop", Call{Text: "I'll attach it later."}); a.Wake == "" {
			t.Fatal("missed a deliverable")
		}
		calls := st.calls.Load()
		for _, reply := range []string{"The upload service is offline.", "It still cannot accept uploads."} {
			if a := st.call("stop", Call{Text: reply}); a.Wake != "" || a.Show != "" || a.Tell != "" || st.calls.Load() != calls {
				t.Errorf("repeated review: %+v", a)
			}
			if a := st.write("poster"); a.Tell != "" {
				t.Errorf("stale feedback on next action: %+v", a)
			}
		}
		st.reply.Store(`{"switch":""}`)
		// The user can repeat the same request verbatim.
		st.call("news", Call{Text: job, User: true})
		st.busy.Wait()
		st.reply.Store(`{"leave":false,"quote":"Deliver the poster","missing":"Poster","action":"Upload the poster."}`)
		if a := st.call("stop", Call{Text: "I can do that."}); a.Wake == "" {
			t.Error("missed a fresh request")
		}
	}
}

func TestDeliveredReplyStaysLast(t *testing.T) {
	st := onCodex(t)
	st.sent("painter", time.Minute)
	change(st.h.name, "s1", func(s *State) {
		s.Record, s.Dir, s.Began = st.path, st.root, time.Now()
		s.N, s.Brief = 1, Brief{Goal: &Goal{Job: "Name the painting", By: "user"}, Size: "work"}
	})
	st.reply.Store(`{"leave":true}`)
	st.call("news", Call{Text: "Name the painting", User: true})
	st.busy.Wait()
	if a := st.call("stop", Call{Text: "Sunset."}); a.Wake != "" || !st.state().Done {
		t.Fatalf("delivered reply displaced: %+v", a)
	}
}

func TestQuestionDoesNotReopenPreviousWork(t *testing.T) {
	st := onStage(t)
	const job = "Repair the piano"
	st.reply.Store(goalBrief(job, job))
	st.types(job)
	st.busy.Wait()
	st.reply.Store(`{"size":"answer"}`)
	st.types("What is a damper?")
	st.busy.Wait()
	n := st.calls.Load()
	st.reply.Store(`{"leave":false,"quote":"Repair the piano","missing":"Damper","action":"Fix the piano."}`)
	a := st.call("stop", Call{Text: "It stops a string vibrating."})
	if a.Wake != "" || st.calls.Load() != n+1 || st.state().Done {
		t.Fatalf("an explanation reopened the repair: %+v", a)
	}
	st.reply.Store(`{"size":"answer"}`)
	st.types("What about a pedal?")
	st.busy.Wait()
	st.reply.Store(`{"leave":true}`)
	if a := st.call("stop", Call{Text: "It changes how the piano sounds."}); a.Wake != "" || st.state().Done || len(st.state().Lacks) != 0 {
		t.Fatalf("an accepted answer changed the repair: %+v", a)
	}
	st.reply.Store(`{"switch":""}`)
	st.types("Now finish the repair")
	st.busy.Wait()
	if b := st.state().Brief; b.Goal == nil || b.Goal.Job != job || b.idle() {
		t.Fatalf("the original job was lost: %+v", b)
	}
	st.reply.Store(`{"leave":false,"quote":"Repair the piano","missing":"Damper","action":"Replace the damper."}`)
	if a := st.call("stop", Call{Text: "I'll fix it."}); a.Wake == "" {
		t.Fatal("skipped the resumed task")
	}
}

func TestQuestionExposesMissingWork(t *testing.T) {
	for _, tc := range []struct {
		quote, admission string
		wake             bool
	}{
		{"Check both routes", "I skipped the ferry", true},
		{"Did you check both?", "I skipped the ferry", false},
		{"Check both routes", "I skipped the bus", false},
		{"Check both routes", "", false},
	} {
		st := onStage(t)
		st.reply.Store(goalBrief("Check both routes", "Check both routes"))
		st.types("Check both routes")
		st.busy.Wait()
		st.reply.Store(`{"leave":true}`)
		st.call("stop", Call{Text: "All checked."})
		st.reply.Store(`{"size":"answer"}`)
		st.types("Did you check both?")
		st.busy.Wait()
		st.reply.Store(`{"leave":false,"quote":"` + tc.quote + `","admission":"` + tc.admission + `","missing":"Ferry","action":"Check it."}`)
		n := st.calls.Load()
		a := st.call("stop", Call{Text: "No. I skipped the ferry."})
		if (a.Wake != "") != tc.wake || st.calls.Load() != n+1 {
			t.Errorf("%+v: unexpected review: %+v", tc, a)
		}
		if b := st.call("stop", Call{Text: "No. I skipped the ferry."}); b.Wake != "" || st.calls.Load() != n+1 {
			t.Error("the same admission started another review")
		}
	}
}

func TestOpeningClassificationCannotVetoEvidence(t *testing.T) {
	const job = "Compare both routes and show both fares"
	const miss = `{"leave":false,"quote":"Compare both routes","missing":"Second fare","action":"Give the second fare."}`
	st := onStage(t)
	st.says(map[string]string{"news": `{"size":"answer"}`, "stop": miss})
	st.types(job)
	st.busy.Wait()
	if a := st.call("stop", Call{Text: "The first costs five."}); a.Wake == "" {
		t.Error("opening classification suppressed the actual delivery check")
	}
	n := st.calls.Load()
	if a := st.call("stop", Call{Text: "The other costs seven."}); a.Wake != "" || st.calls.Load() != n {
		t.Error("checked a reply twice without new evidence")
	}
}

func TestTimerReconsidersAQuestionOnceWorkIsUnderway(t *testing.T) {
	for _, quote := range []string{"Compare both routes", "Buy both tickets"} {
		st := onStage(t)
		st.says(map[string]string{"news": `{"size":"answer"}`, "course": `{"assignment":"` + quote + `","in_hand":[{"what":"Redrawing the map","course":"lost sight"}],"say":"Compare fares."}`})
		st.types("Compare both routes and show both fares")
		st.busy.Wait()
		s, _ := change(st.h.name, "s1", func(s *State) { s.Busy = lookEvery + time.Minute; s.due() })
		think(s)
		st.busy.Wait()
		b := st.state()
		if b.Busy != 0 || !strings.HasPrefix(st.asked.Load().(string), coursePrompt) {
			t.Error("repeated the opening question instead of examining progress")
		}
		if got := b.passOn(st.h); strings.Contains(got, "Compare fares") != (quote == "Compare both routes") {
			t.Errorf("wrong advice for %q: %q", quote, got)
		}
	}
}

func TestAnInterveningQuestionDoesNotDisableProgressChecks(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{
		"news":   goalBrief("Repair the gate", "Repair the gate"),
		"letter": `{"size":"answer"}`,
		"course": `{"in_hand":[{"what":"Choosing paint","course":"lost sight"}],"say":"Check the hinge."}`,
	})
	st.types("Repair the gate")
	st.busy.Wait()
	st.types("What is a latch?")
	st.busy.Wait()
	s, _ := change(st.h.name, "s1", func(s *State) { s.Busy = lookEvery + time.Minute; s.due() })
	think(s)
	st.busy.Wait()
	b := st.state()
	if !strings.HasPrefix(st.asked.Load().(string), coursePrompt) || !strings.Contains(b.passOn(st.h), "Check the hinge.") {
		t.Error("the previous question hid the work")
	}
}

func TestProposalIsReferenceOnly(t *testing.T) {
	done := true
	evs := []Event{
		{Kind: "user", Text: "Plan an exhibition"},
		{Kind: "say", Text: "Draft in progress"},
		{Kind: "say", Text: "Check the doors before opening.", OK: &done},
		{Kind: "user", Text: "Do that."},
		{Kind: "say", Text: "Ready."},
	}
	m := Material{Events: evs}
	got := m.minimalText(atStop)
	if !strings.Contains(got, "Before request 2") || !strings.Contains(got, evs[2].Text) ||
		strings.Contains(got, "Draft in progress") || instruction(assignments(evs), evs[2].Text) != "" {
		t.Error(got)
	}
}

func TestQuestionQuotesFormattedAnswer(t *testing.T) {
	if !admits("**Missing.** Next row.", "Missing.Next row.") || admits("A -3% return", "A 3% return") {
		t.Fatal("ignore presentation spacing, preserve signs")
	}
	st := reviewStage(t)
	st.reply.Store(`{"size":"answer"}`)
	st.line(cxSaid(time.Now(), "Were all the chairs included?"))
	st.call("news", Call{Text: "Were all the chairs included?", User: true})
	st.busy.Wait()
	st.reply.Store(`{"leave":false,"quote":"Deliver a seating chart","admission":"No. I skipped a row.","missing":"One row","action":"Add it."}`)
	if a := st.call("stop", Call{Text: "**No.** I skipped a row."}); a.Wake == "" {
		t.Error("the formatted admission was lost")
	}
}

func TestReferenceBeforeTurnClosed(t *testing.T) {
	st := onCodex(t)
	st.line(cxSaid(time.Now(), "Plan the crossing"))
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "message", "role": "assistant", "phase": "final_answer", "content": []any{cxObject{"type": "output_text", "text": "Verify the tides."}}}})
	st.line(cxSaid(time.Now(), "Do that."))
	evs, err := readHere(st.h, st.path)
	if err != nil || !strings.Contains(replyContext(evs, assignments(evs)), "Verify the tides.") {
		t.Error("lost the proposal when the user replied before turn completion", err)
	}
}

func TestNewRequestIncludesItsNamedDocument(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "route.md"), []byte("Compare the ferry and railway."), 0600); err != nil {
		t.Fatal(err)
	}
	m := Material{Dir: dir, Goal: &Goal{Job: "Assess the route"}, Events: []Event{{Kind: "user", Text: "Proceed with route.md"}}}
	for _, moment := range []string{atNews, atTimer} {
		if !strings.Contains(m.minimalText(moment), "Compare the ferry and railway.") {
			t.Error(moment, "lost the current attachment")
		}
	}
	m.Events = append(m.Events, Event{Kind: "user", Text: "What does a transfer mean?"})
	if strings.Contains(m.minimalText(atNews), "Compare the ferry and railway.") {
		t.Error("unrelated question reopened an old file")
	}
}

func TestStopCanSeeDirectChildAcrossProjects(t *testing.T) {
	st := reviewStage(t)
	for _, tc := range []struct{ id, status, message string }{
		{"one", "completed", "Check the blue ink."},
		{"two", "failed", "Change to red ink."},
	} {
		st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{
			"type": "McpToolCall", "server": "codex_app", "id": tc.id, "tool": "send_message_to_thread", "status": tc.status,
			"arguments": cxObject{"threadId": "direct", "prompt": tc.message},
		}}})
	}
	for _, id := range []string{"direct", "unrelated"} {
		change(st.h.name, id, func(s *State) {
			s.Up, s.Root, s.Active = st.path, t.TempDir(), time.Now()
			s.Brief.Want = "Private child assignment"
			if id == "unrelated" {
				s.Up = filepath.Join(s.Root, filepath.Base(st.path))
				s.Cut = true
			}
		})
	}
	st.reply.Store(`{"leave":true,"paused":true}`)
	st.call("stop", Call{Text: "The printer is working."})
	got := st.asked.Load().(string)
	if !strings.Contains(got, "active just now") || strings.Contains(got, "interrupted") || strings.Contains(got, "Private child assignment") {
		t.Error("show activity for the actual child only")
	}
	if !strings.Contains(got, "Check the blue ink.") || strings.Contains(got, "Change to red ink.") {
		t.Error("the parent must see its own last successful instructions beside the activity")
	}
}

func TestReportsAreEvidenceNotAssignments(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Move the piano", "Move the piano"))
	st.types("Move the piano")
	st.busy.Wait()
	n := st.calls.Load()
	st.call("news", Call{Text: "The mover has arrived."})
	st.busy.Wait()
	if st.calls.Load() != n {
		t.Fatal("a helper report triggered another goal review")
	}
}

func TestDelegatedResultReachesParent(t *testing.T) {
	st := leads(t, true)
	st.letter("Count the chairs")
	if a := st.call("start", Call{}); !strings.Contains(a.Tell, "final reply") || !strings.Contains(a.Tell, "blocker") || strings.Contains(a.Tell, "send_message_to_thread") {
		t.Errorf("missing final reply guidance: %+v", a)
	}
	st.reply.Store(goalBrief("Count the chairs", "Count the chairs"))
	st.call("before", Call{Tool: "view_image"})
	st.busy.Wait()
	if g := st.state().Brief.Goal; g == nil || g.By != "peer" {
		t.Fatalf("missing assignment: %+v", g)
	}
	st.reply.Store(`{"leave":false,"quote":"Count the chairs","missing":"Count","action":"Finish counting."}`)
	if a := st.call("stop", Call{Text: "I started."}); !strings.Contains(a.Wake, "Finish counting") {
		t.Fatalf("unfinished work escaped review: %+v", a)
	}
	st.ran("count", "six")
	const result = "Six chairs, counted in the hall."
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "message", "role": "assistant", "content": []any{cxObject{"type": "output_text", "text": result}}}})
	st.reply.Store(`{"leave":true}`)
	for range 2 {
		if a := st.call("stop", Call{Text: result}); a != (Answer{}) || !st.state().Done {
			t.Errorf("child was interrupted after delivery: %+v", a)
		}
	}
	evs, err := readHere(st.h, st.path)
	if err != nil || len(evs) == 0 || evs[len(evs)-1].Text != result {
		t.Errorf("the final reply is unavailable to the parent: %v, %+v", err, evs)
	}
}
