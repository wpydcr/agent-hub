package main

import (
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
	if a.Wake != "" || st.calls.Load() != n {
		t.Fatalf("an explanation reopened the repair: %+v", a)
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
