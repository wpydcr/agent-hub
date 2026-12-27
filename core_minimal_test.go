package main

import (
	"strings"
	"testing"
)

func TestCoreMinimalKeepsSessionGoal(t *testing.T) {
	first := Brief{Goal: &Goal{Job: "Make the sample report", Quote: "make the sample report"}}
	next, err := parseBrief(`{"goal":{"job":"Book a venue","quote":"book a venue"},"bar":[{"must":"the report exists","quote":"the report exists","there":"no"}]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := next.settle(first.Goal, nil)
	if got.Goal == nil || got.Goal.Job != first.Goal.Job {
		t.Fatalf("later look changed the fixed goal: %#v", got.Goal)
	}
}

func TestCoreMinimalMaterialHasNoOldDebtOrSideWork(t *testing.T) {
	m := Material{
		Goal:   &Goal{Job: "Make the sample report"},
		Brief:  "old debt that must not be carried",
		Stands: []string{"old limit"},
		Events: []Event{{Kind: "user", Text: "Make the sample report"}},
	}
	got := m.minimalText(atStop)
	if strings.Contains(got, "old debt") || strings.Contains(got, "old limit") || strings.Contains(got, "What you worked out last time") {
		t.Fatalf("material carried old state: %s", got)
	}
	if !strings.Contains(got, "The fixed goal") || !strings.Contains(got, "User words") {
		t.Fatalf("material omitted the fixed goal or user words: %s", got)
	}
}

func TestCoreMinimalPromptHasSingleStopQuestion(t *testing.T) {
	if strings.Count(stopPrompt, "satisf") < 1 {
		t.Fatal("stop prompt does not ask whether the delivered result satisfies the goal")
	}
	if strings.Contains(startPrompt, "retry") || strings.Contains(arrivedPrompt, "priority") || strings.Contains(coursePrompt, "helper plans") {
		t.Fatal("boundary prompt retained side-work or retry mechanisms")
	}
}

func TestCoreMinimalBoundariesHaveSeparateQuestions(t *testing.T) {
	if startPrompt == arrivedPrompt || startPrompt == stopPrompt || startPrompt == coursePrompt || arrivedPrompt == stopPrompt || arrivedPrompt == coursePrompt || stopPrompt == coursePrompt {
		t.Fatal("boundary prompts were merged")
	}
	if strings.Contains(stopPrompt, "second") || strings.Contains(coursePrompt, "retry") {
		t.Fatal("boundary prompt retained a repeat mechanism")
	}
}

func TestCoreMinimalMaterialKeepsBoundarySpecificFacts(t *testing.T) {
	events := []Event{
		{Kind: "user", Text: "Make the sample report"},
		{Kind: "run", Text: "build report", Out: "ready"},
		{Kind: "say", Text: "The report is ready."},
	}
	stop := (Material{Goal: &Goal{Job: "Make the sample report"}, Events: events, Writable: true, OpenedBy: "helper"}).minimalText(atStop)
	if !strings.Contains(stop, "Make the sample report") || !strings.Contains(stop, "The report is ready.") || !strings.Contains(stop, "write permission: true") || !strings.Contains(stop, "OpenedBy: helper") {
		t.Fatalf("stop material omitted required facts: %s", stop)
	}
	course := (Material{Goal: &Goal{Job: "Make the sample report"}, Events: events, Writable: true, OpenedBy: "helper"}).minimalText(atTimer)
	if strings.Contains(course, "Last reply") || strings.Contains(course, "Program facts") {
		t.Fatalf("course material carried stop-only facts: %s", course)
	}
}

func TestCoreMinimalKeepsEveryUserSentence(t *testing.T) {
	events := []Event{
		{Kind: "user", Text: "Write a museum guide with sources."},
		{Kind: "say", Text: "I am checking the exhibits."},
		{Kind: "user", Text: "Keep the guide to one page and include opening hours."},
	}
	got := (Material{Goal: &Goal{Job: "Write a museum guide"}, Events: events}).minimalText(atStop)
	for _, want := range []string{"Write a museum guide with sources.", "Keep the guide to one page and include opening hours."} {
		if !strings.Contains(got, want) {
			t.Fatalf("raw user sentence was lost: %q in %s", want, got)
		}
	}
	if strings.Index(got, "Write a museum guide with sources.") > strings.Index(got, "Keep the guide to one page") {
		t.Fatal("user sentences changed order")
	}
}

func TestCoreMinimalCourseHasSilentAndShareContract(t *testing.T) {
	if !strings.Contains(coursePrompt, "empty `say` and `share`") || !strings.Contains(coursePrompt, "large independent piece") {
		t.Fatal("course prompt does not preserve normal silence and large-piece dispatch")
	}
	if !strings.Contains(coursePrompt, "Short steps\nstay in this session") {
		t.Fatal("course prompt dispatches short work")
	}
}

func TestCoreMinimalActionAdviceDoesNotBlock(t *testing.T) {
	st := onStage(t)
	a := st.call("before", Call{Tool: "Read", Input: map[string]any{"file_path": "notes.md"}})
	if a.Deny != "" {
		t.Fatalf("advisory boundary blocked the action: %+v", a)
	}
}

func TestCoreMinimalActionAdviceAllowsAfterThought(t *testing.T) {
	st := onStage(t)
	change("claude", "s1", func(s *State) {
		s.N, s.Given = 1, 0
		s.Brief.Tell = "The action is on the fixed goal."
	})
	a, ok := handOver(st.h, Call{Session: "s1", Event: "before"}, "change")
	if !ok || a.Allow || a.Deny != "" || a.Tell != "The action is on the fixed goal." {
		t.Fatalf("advice did not allow the action: ok=%t answer=%+v", ok, a)
	}
}

func TestCoreMinimalGoalChangeStartsWithoutOldGoal(t *testing.T) {
	newSession := State{}
	newSession.inherit([]string{"old session goal"}, "old project")
	if newSession.Brief.Goal != nil || newSession.Brief.Want != "" {
		t.Fatalf("new session inherited old goal: %#v", newSession.Brief)
	}
}
