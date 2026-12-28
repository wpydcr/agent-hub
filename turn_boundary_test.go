package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTurnExpiresAdviceBeforeReview(t *testing.T) {
	const job = "Prepare the concert"
	const request = "Use the smaller stage"
	goal := Goal{Job: job, Quote: job, By: "user", Ends: "The hall is ready", Set: time.Now()}
	old := goal
	old.Tell = "Call the orchestra"
	s := State{
		N: 4, Given: 2, Unread: true, Quiet: true,
		Brief: Brief{Goal: &old, Want: "Old interpretation", Tell: old.Tell, Size: "answer",
			Bar: []Demand{{Must: "Reserve seats"}}, Parts: []string{"B"},
			Do: []Piece{{Result: "Rent speakers"}}, Off: &Course{Say: "Change the venue"}},
		Past: []string{"Old advice"}, Hands: []string{"Old verdict"},
		Nodes: []string{"A"}, Grew: goal.Set, Left: []string{"Hall booked"},
		Said:  []Words{{At: goal.Set, Text: job}},
		Woken: 1, Reviewed: "previous", Feedback: []string{job}, Lacks: []Demand{{Must: "Seats"}},
	}
	s.speaks(request, request)
	if s.N != 4 || s.Given != s.N || s.Unread || s.Quiet || len(s.Past)+len(s.Hands) != 0 {
		t.Error("old advice is still pending")
	}
	if !reflect.DeepEqual(s.Brief, Brief{Goal: &goal, Want: job}) {
		t.Errorf("unexpected brief before review: %+v", s.Brief)
	}
	if !reflect.DeepEqual(s.Nodes, []string{"A"}) || !s.Grew.Equal(goal.Set) || !reflect.DeepEqual(s.Left, []string{"Hall booked"}) {
		t.Error("project results or validated node lost")
	}
	if len(s.Said) != 2 || s.Said[0].Text != job || s.Said[1].Text != request || !s.waiting("user") {
		t.Error("user words lost")
	}
	s.gaveUp("review unavailable")
	if s.Woken != 1 || s.Reviewed != "previous" || len(s.Feedback) != 1 || len(s.Lacks) != 1 {
		t.Error("failed review granted another correction")
	}
}

func TestTurnOnlyDialogRepliesCount(t *testing.T) {
	s := State{N: 1, Brief: Brief{Want: "Bake the bread", Tell: "Start the oven"}}
	for _, kind := range []string{"report", "timer", "peer"} {
		s.answers(Event{Kind: kind, Text: "Continue"})
	}
	if s.Given != 0 || len(s.Said)+len(s.News) != 0 {
		t.Error("a system event was recorded as a user reply")
	}
	s.answers(Event{Kind: "answer", Ask: "Which flour?", Text: "Rye"})
	if s.Given != 1 || !reflect.DeepEqual(s.Brief, Brief{}) || len(s.Said) != 1 || len(s.News) != 1 || s.News[0].Text != "Rye" {
		t.Error("a real answer did not supersede ungrounded advice")
	}
}

func TestTurnRapidCorrectionFromRecord(t *testing.T) {
	st := onCodex(t)
	context := "# Context from my IDE setup:\n\n## Open tabs:\n- art.md\n\n## My request:\n"
	const request = "Prepare the poster"
	const correction = "Leave the date blank"
	st.typed(context + request)
	at := st.state().Began
	st.line(cxSaid(at, request))
	st.line(cxSaid(at.Add(time.Second), correction))
	st.call("before", Call{Tool: "view_image"})
	st.busy.Wait()
	if words := st.state().Said; len(words) != 2 || words[0].Text != request || words[1].Text != correction {
		t.Fatalf("expected one copy of each message, got %v", words)
	}
}

func TestTurnQueuedMessages(t *testing.T) {
	list := strings.Repeat("Frames, canvas, paint. ", 25)
	s := State{}
	s.speaks(list+"Buy these.", list+"Buy these.")
	e := Event{Kind: "user", At: s.Began.Add(time.Minute), Text: list + "Buy these."}
	if !s.heard(e) {
		t.Error("delayed copy of the hook message counted twice")
	}
	e.Text = list + "Only compare prices."
	if s.heard(e) {
		t.Error("two requests with the same opening were merged")
	}
}

func TestTurnHelperSkipsSeparateRequest(t *testing.T) {
	st := onStage(t)
	const job = "Prepare a concert"
	const limit = "Do not hire musicians."
	const separate = "Check the train timetable"
	const resume = "Use the smaller stage."
	st.reply.Store(goalBrief(job, job))
	st.types(job)
	st.busy.Wait()
	st.call("helper", Call{Agent: "planner"})
	st.reply.Store(`{"switch":""}`)
	st.types(limit)
	st.busy.Wait()
	st.reply.Store(`{"switch":"Check the train","tell_them":"New session."}`)
	st.types(separate)
	st.busy.Wait()
	if st.state().Brief.Switch == "" {
		t.Fatal("expected an independent request")
	}
	act := func() string {
		return st.call("before", Call{Agent: "planner", Tool: "Write"}).Tell
	}
	if update := act(); update != "" {
		t.Fatalf("unexpected update during handoff: %s", update)
	}
	st.reply.Store(`{"switch":""}`)
	st.types(resume)
	st.busy.Wait()
	if update := act(); !strings.Contains(update, limit) || !strings.Contains(update, resume) || strings.Contains(update, separate) {
		t.Errorf("wrong updates after returning to the original goal: %s", update)
	}
	if words := st.state().Said; len(words) < 4 || words[len(words)-2].Text != separate || act() != "" {
		t.Error("lost user history or delivered an update twice")
	}
}
