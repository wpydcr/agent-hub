package main

import (
	"strings"
	"testing"
	"time"
)

func TestRoleAdviceNeedsProjectEvidence(t *testing.T) {
	const record = "The existing press accepts A4 only"
	const reply = `{"basis":"accepts A4 only","look_first":"Check A4 proofs"}`
	for _, project := range []string{"", "A3 paper is available", record} {
		b, err := parseBrief(reply, []Event{{Kind: "user", Text: record}}, project)
		if err != nil {
			t.Fatal(err)
		}
		b.Goal = &Goal{Job: "Print a poster"}
		got := assignmentAdvice(host{}, State{Brief: b})
		if project == record {
			if !strings.Contains(got, "Check A4 proofs") || !strings.Contains(got, "accepts A4 only") || !strings.Contains(got, "no permission") {
				t.Error(got)
			}
		} else if got != "" {
			t.Error(got)
		}
	}
}

func TestRoleAdviceForFirstAndAddedWork(t *testing.T) {
	events := []Event{
		{Kind: "user", Text: "Prepare the exhibit", At: time.Unix(1, 0)},
		{Kind: "user", Text: "Add the audio guide", At: time.Unix(2, 0)},
	}
	var goal *Goal
	h := host{opens: func(string) string { return "open_child" }}
	for i, raw := range []string{
		`{"goal":{"quote":"Prepare the exhibit"},"parts":["A1"],"do":[{"result":"Verify object labels","good":"Catalogue references","who":"helper","can_start":true}]}`,
		`{"switch":"","do":[{"result":"Produce the audio guide","good":"Playback check","who":"own session","with":"fake","can_start":true}]}`,
	} {
		b, err := parseBrief(raw, events[:i+1])
		if err != nil {
			t.Fatal(err)
		}
		b = b.settle(goal, events[:i+1]).at(atNews, true)
		if len(b.Do) != 1 || b.Goal == nil || b.Goal.Job != events[0].Text {
			t.Fatalf("lost the assignment at step %d: %+v", i, b)
		}
		goal = b.Goal
		text := assignmentAdvice(h, State{Brief: b})
		if strings.Contains(text, "fake") {
			t.Fatal("accepted a tool name from the reviewer")
		}
		if !strings.Contains(text, "without chat history") || !strings.Contains(text, "permitted") || !strings.Contains(text, "confirmed launches") {
			t.Errorf("lost the context or permission boundary: %q", text)
		}
		if i == 1 && (!strings.Contains(text, "through the host") || !strings.Contains(text, "extra turn")) {
			t.Errorf("missing guidance to collect the child result: %q", text)
		}
		for _, want := range []string{b.Do[0].Result, b.Do[0].Good, []string{"subagent", "open_child"}[i]} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in %q", want, text)
			}
		}
	}
}

func TestRoleAdviceOnlySpeaksAboutAProblem(t *testing.T) {
	b := Brief{Goal: &Goal{Job: "Deliver printed menus"}}
	for _, tc := range []struct{ reply, want string }{
		{`{"in_hand":[{"what":"Proofreading","course":"on its way"}],"say":"Everything looks fine."}`, ""},
		{`{"in_hand":[{"what":"Booking musicians","course":"against them","against":"No musicians"}],"say":"Drop the band."}`, ""},
		{`{"in_hand":[{"what":"Sending files to a closed printer","course":"lost sight"}],"say":"The printer is closed.\nFind another printer."}`, "The printer is closed. / Find another printer."},
	} {
		got, err := b.steered(tc.reply, nil)
		if err != nil {
			t.Fatal(err)
		}
		if text := assignmentAdvice(host{}, State{Brief: got}); text != tc.want {
			t.Errorf("got %q, want %q", text, tc.want)
		}
	}
}

func TestRoleAdviceFiltersUnavailableAndDuplicateWork(t *testing.T) {
	b := Brief{Goal: &Goal{Job: "Move the bakery"}}
	b, err := b.steered(`{"in_hand":[{"what":"Plan the move","course":"on its way"}],"share":[
		{"result":"Arrange the ovens","who":"own session","can_start":true,"with":"fake"},
		{"result":"Arrange the ovens","who":"helper","can_start":true},
		{"result":"Blocked","who":"helper","can_start":false},
		{"result":"Decision","who":"you","can_start":true},
		{"result":"Unknown","who":"vendor","can_start":true},
		{"result":" ","who":"helper","can_start":true}
	]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := assignmentAdvice(host{}, State{Brief: b})
	if len(b.Do) != 1 || strings.Count(text, "Arrange the ovens") != 1 || strings.Contains(text, "fake") || !strings.Contains(text, "locally") {
		t.Fatalf("expected one suggestion with a local fallback, got %+v, %q", b.Do, text)
	}
	for _, quiet := range []Brief{
		{Do: b.Do},
		{Goal: b.Goal, Do: b.Do, Size: "answer"},
		{Goal: b.Goal, Do: b.Do, Switch: "Design a kite"},
		{Goal: b.Goal, Off: &Course{Hand: []Hand{{Course: "on its way"}}}},
	} {
		if got := assignmentAdvice(host{}, State{Brief: quiet}); got != "" {
			t.Errorf("unexpected advice %q", got)
		}
	}
}

func TestRoleAdviceDeliveredOnceAtEachBoundary(t *testing.T) {
	st := onStage(t)
	st.h.opens = func(string) string { return "new_session" }
	st.says(map[string]string{
		"news":   `{"goal":{"quote":"Make the film"},"do":[{"result":"Check locations","can_start":true,"who":"helper"}]}`,
		"letter": `{"switch":"","do":[{"result":"Produce the trailer","can_start":true,"who":"own session"}]}`,
		"course": `{"in_hand":[{"what":"Review cuts","course":"on its way"}],"share":[{"result":"Verify captions","can_start":true,"who":"helper"}]}`,
	})
	check := func(result, role string) {
		t.Helper()
		st.busy.Wait()
		got := st.call("before", Call{Tool: "Read"})
		if got.Wake != "" || strings.Count(got.Tell, result) != 1 || !strings.Contains(got.Tell, role) {
			t.Errorf("expected one suggestion for %q: %+v", result, got)
		}
		if again := st.write("credits.txt"); again.Wake != "" || strings.Contains(again.Tell, result) {
			t.Errorf("repeated or blocked: %+v", again)
		}
	}
	st.types("Make the film")
	check("Check locations", "subagent")
	st.types("Include a trailer")
	check("Produce the trailer", "new_session")
	change(st.h.name, "s1", func(s *State) { s.news("timer", "") })
	thinker(st.h, "s1")
	check("Verify captions", "subagent")
}
