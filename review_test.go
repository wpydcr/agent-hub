package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func reviewStage(t *testing.T) *stage {
	st := onCodex(t)
	const job = "Deliver a seating chart"
	st.reply.Store(goalBrief(job, job))
	st.line(cxSaid(time.Now(), job))
	st.call("news", Call{Text: job, User: true})
	st.busy.Wait()
	st.reply.Store(`{"leave":false,"quote":"Deliver a seating chart","missing":"The seating chart","action":"Attach the chart."}`)
	return st
}

func TestStopRequiresNewEvidenceAndANewGap(t *testing.T) {
	st := reviewStage(t)
	const labels = "Include the table labels"
	st.reply.Store(`{"switch":""}`)
	st.line(cxSaid(time.Now(), labels))
	st.call("news", Call{Text: labels, User: true})
	st.busy.Wait()
	st.reply.Store(`{"leave":false,"quote":"Deliver a seating chart","missing":"The seating chart","action":"Attach the chart."}`)
	a := st.call("stop", Call{Text: "I will prepare it."})
	if !strings.Contains(a.Wake, "Deliver a seating chart") {
		t.Errorf("missing the user's own words: %+v", a)
	}
	calls := st.calls.Load()
	st.ran("export chart", "printer offline")
	st.reply.Store(`{"leave":false,"quote":"seating chart","missing":"Chart file","action":"Provide a chart."}`)
	if a := st.call("stop", Call{Text: "The printer is offline."}); a.Wake != "" || st.calls.Load() != calls+1 {
		t.Errorf("a new result warrants review, a rephrased gap does not warrant another interruption: %+v", a)
	}
	st.reply.Store(`{"leave":false,"quote":"Include the table labels","missing":"Table labels","action":"Add the labels."}`)
	if a := st.call("stop", Call{Text: "No change."}); a.Wake != "" || st.calls.Load() != calls+1 {
		t.Errorf("repeated review without evidence: %+v", a)
	}
	st.ran("export chart", "chart exported without labels")
	if a := st.call("stop", Call{Text: "Chart attached."}); !strings.Contains(a.Wake, labels) || st.calls.Load() != calls+2 {
		t.Fatalf("missed an independent omission after a new result: %+v", a)
	}
	st.ran("export chart --labels", "labeled chart exported")
	st.reply.Store(`{"leave":true}`)
	if a := st.call("stop", Call{Text: "Attached with labels."}); a.Wake != "" || !st.state().Done || st.calls.Load() != calls+3 {
		t.Fatalf("did not recognize delivery after new evidence: %+v", a)
	}
}

func TestPauseIsNotCompletion(t *testing.T) {
	st := reviewStage(t)
	st.reply.Store(`{"leave":true,"paused":true}`)
	const reply = "Which layout should I use?"
	if a := st.call("stop", Call{Text: reply}); a.Wake != "" || st.state().Done || strings.Contains(logged(), "stop: accepted") {
		t.Fatalf("a pause became completion: %+v", a)
	}
	calls := st.calls.Load()
	if a := st.call("stop", Call{Text: reply}); a != (Answer{}) || st.calls.Load() != calls {
		t.Fatalf("reviewed a pause again: %+v", a)
	}
}

func TestNewQuoteCannotRepeatTheSameGap(t *testing.T) {
	st := reviewStage(t)
	const more = "Attach the drawing"
	st.reply.Store(`{"switch":""}`)
	st.line(cxSaid(time.Now(), more))
	st.call("news", Call{Text: more, User: true})
	st.busy.Wait()
	st.reply.Store(`{"leave":false,"quote":"Deliver a seating chart","missing":"The seating chart","action":"Attach the chart."}`)
	if a := st.call("stop", Call{Text: "Later."}); a.Wake == "" {
		t.Fatal("no initial correction")
	}
	st.ran("export chart", "offline")
	st.reply.Store(`{"leave":false,"quote":"Attach the drawing","missing":"The seating chart","action":"Please attach it."}`)
	if a := st.call("stop", Call{Text: "Printer is offline."}); a.Wake != "" {
		t.Errorf("a new quote repeated the same missing result: %+v", a)
	}
}

func TestStopRecognizesFeedbackFromAnOlderVersion(t *testing.T) {
	st := reviewStage(t)
	change(st.h.name, "s1", func(s *State) {
		s.Lacks = []Demand{{Must: "Chart", Quote: "Deliver a seating chart", There: "no"}}
		s.woken()
	})
	calls := st.calls.Load()
	if a := st.call("stop", Call{Text: "Printer unavailable."}); a.Wake != "" || st.calls.Load() != calls {
		t.Fatalf("an update repeated old feedback: %+v", a)
	}
	st.ran("export chart", "failed")
	if a := st.call("stop", Call{Text: "Export failed."}); a.Wake != "" || st.calls.Load() != calls+1 {
		t.Fatalf("lost the earlier correction: %+v", a)
	}
}

func TestStopReadsReportsWithoutTakingOrdersFromThem(t *testing.T) {
	st := reviewStage(t)
	st.sent("planner", 0)
	if a := st.call("stop", Call{Text: "Later."}); a.Wake == "" {
		t.Fatal("no initial correction")
	}
	const report = "Book a larger hall"
	calls := st.calls.Load()
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "agent_message", "author": "/root/planner", "content": []any{cxObject{"type": "input_text", "text": report}}}})
	st.reply.Store(`{"leave":false,"quote":"Book a larger hall","missing":"A hall","action":"Reserve one."}`)
	a := st.call("stop", Call{Text: "The planner replied."})
	st.busy.Wait()
	if a.Wake != "" || st.calls.Load() != calls+1 || !strings.Contains(st.asked.Load().(string), report) {
		t.Errorf("a report must be seen but cannot give orders: %+v", a)
	}
}

func TestStopCannotReuseAnEarlierReply(t *testing.T) {
	st := reviewStage(t)
	const old = "Previous chart attached."
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "message", "role": "assistant", "content": []any{cxObject{"type": "output_text", "text": old}}}})
	st.ran("export chart", "failed")
	if a := st.call("stop", Call{}); a.Wake == "" || !strings.Contains(st.asked.Load().(string), "# Last reply (complete)\n(none in the record)") {
		t.Errorf("empty stop reused an earlier answer: %+v", a)
	}
}

func TestFailedStopReviewStaysWithThatReply(t *testing.T) {
	st := reviewStage(t)
	verdict := st.reply.Load().(string)
	st.reply.Store(`{}`)
	calls := st.calls.Load()
	for _, text := range []string{"I will do it.", "No change."} {
		if a := st.call("stop", Call{Text: text}); a != (Answer{}) || st.calls.Load() != calls+1 {
			t.Errorf("failed review retried or surfaced later: %+v", a)
		}
	}
	if s := st.state(); s.Fails != 0 || s.Why != "" || s.Done {
		t.Errorf("stop changed the assignment review: failures %d, reason %q, done %v", s.Fails, s.Why, s.Done)
	}
	st.reply.Store(verdict)
	st.ran("export chart", "ready")
	if a := st.call("stop", Call{Text: "The drawing is ready to attach."}); a.Wake == "" || st.calls.Load() != calls+2 {
		t.Errorf("failed review prevented a fresh look at a new result: %+v", a)
	}
}

func TestStopVerdictCannotOutliveItsTurn(t *testing.T) {
	for _, why := range []string{"interrupted", "superseded", "timeout"} {
		t.Run(why, func(t *testing.T) {
			st := reviewStage(t)
			st.h.ask = func(ctx context.Context, _ State, _, _, _, _ string) (string, error) {
				st.calls.Add(1)
				switch why {
				case "interrupted":
					st.call("interrupt", Call{})
				case "superseded":
					st.write("chart")
				case "timeout":
					<-ctx.Done()
				}
				return st.reply.Load().(string), nil
			}
			st.h.stop = 100 * time.Millisecond
			calls := st.calls.Load()
			if a := st.call("stop", Call{Text: "Later."}); a.Wake != "" || st.state().Woken != 0 || st.state().Done || st.calls.Load() != calls+1 {
				t.Fatalf("failed to discard stale verdict: %+v", a)
			}
			if a := st.write("labels"); a.Tell != "" {
				t.Fatalf("a late verdict reached the next action: %+v", a)
			}
			st.h.ask = func(context.Context, State, string, string, string, string) (string, error) {
				st.calls.Add(1)
				return st.reply.Load().(string), nil
			}
			if a := st.call("stop", Call{Text: "Later."}); a.Wake != "" || st.calls.Load() != calls+1 {
				t.Fatalf("retried an obsolete review: %+v", a)
			}
		})
	}
}
