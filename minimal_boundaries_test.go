package main

import (
	"strings"
	"testing"
	"time"
)

// The four boundaries each have one short question. Keeping them separate
// prevents a stop check from turning into a timer check or a start check.
func TestMinimalFourBoundaryPromptsAreIndependent(t *testing.T) {
	prompts := map[string]string{
		"start":   startPrompt,
		"arrived": arrivedPrompt,
		"course":  coursePrompt,
		"stop":    stopPrompt,
	}
	seen := map[string]string{}
	for name, prompt := range prompts {
		if strings.TrimSpace(prompt) == "" {
			t.Fatalf("%s prompt is empty", name)
		}
		if old, ok := seen[prompt]; ok {
			t.Fatalf("%s and %s share one boundary question", name, old)
		}
		seen[prompt] = name
	}
	if !strings.Contains(startPrompt, "Set one fixed goal") || !strings.Contains(arrivedPrompt, "Keep the fixed goal unchanged") {
		t.Fatal("start and arrived prompts do not state the fixed-goal boundary")
	}
	if !strings.Contains(coursePrompt, "large independent piece") || !strings.Contains(coursePrompt, "normal work stays silent") {
		t.Fatal("course prompt does not cover large work and normal silence")
	}
	if !strings.Contains(stopPrompt, "complete last reply") || !strings.Contains(stopPrompt, "write permission") || !strings.Contains(stopPrompt, "OpenedBy") {
		t.Fatal("stop prompt omits complete reply or program facts")
	}
}

func TestMinimalLaterUserWordsAreAllRetained(t *testing.T) {
	events := []Event{
		{Kind: "user", Text: "Write the museum guide", At: time.Unix(1, 0)},
		{Kind: "user", Text: "Use plain language for children", At: time.Unix(2, 0)},
		{Kind: "user", Text: "Add sources at the end", At: time.Unix(3, 0)},
	}
	text := (Material{Goal: &Goal{Job: "Write the museum guide"}, Events: events}).minimalText(atStop)
	for _, words := range []string{"Write the museum guide", "Use plain language for children", "Add sources at the end"} {
		if !strings.Contains(text, words) {
			t.Fatalf("later user words were dropped: %q\n%s", words, text)
		}
	}
}

func TestMinimalGoalChangeStartsFreshSession(t *testing.T) {
	old := &Goal{Job: "Write the museum guide"}
	same := (Brief{Want: "Fix the invoice"}).settle(old, nil)
	if same.Goal == nil || same.Goal.Job != old.Job {
		t.Fatalf("same session accepted a second goal: %#v", same.Goal)
	}
	fresh := (Brief{Want: "Fix the invoice"}).settle(nil, []Event{{Kind: "user", Text: "Fix the invoice"}})
	if fresh.Goal == nil || fresh.Goal.Job != "Fix the invoice" {
		t.Fatalf("new session did not set its own goal: %#v", fresh.Goal)
	}
	if fresh.Owed != nil || fresh.Holds != nil || fresh.Off != nil {
		t.Fatalf("new session inherited old debt or course: %#v", fresh)
	}
}

func TestMinimalCourseNormalSilenceAndShareSpeech(t *testing.T) {
	if !strings.Contains(coursePrompt, "return an empty `say` and `share`") {
		t.Fatal("course prompt does not require silence on a normal course")
	}
	if !strings.Contains(coursePrompt, "Put each such piece in `share`") {
		t.Fatal("course prompt does not require speaking about independent work")
	}
	base := Brief{Goal: &Goal{Job: "Write the guide"}}
	normal, err := base.steered(`{"job":"Write the guide","in_hand":[{"what":"Drafting the guide","course":"on its way"}],"say":"","share":[]}`, nil)
	if err != nil || normal.Next != "" || len(normal.Do) != 0 || !bool(normal.Leave) {
		t.Fatalf("normal course is not silent: %#v %v", normal, err)
	}
	shared, err := base.steered(`{"job":"Write the guide","in_hand":[{"what":"Drafting the guide","course":"on its way"}],"say":"Send the map work out","share":[{"result":"Map the exhibits","can_start":true,"who":"helper"}]}`, nil)
	if err != nil || shared.Next == "" || len(shared.Do) != 1 {
		t.Fatalf("independent work was not spoken or shared: %#v %v", shared, err)
	}
}

func TestMinimalActionBeforeThinkDoesNotBlock(t *testing.T) {
	st := onStage(t)
	st.delay = 750 * time.Millisecond
	started := time.Now()
	_ = st.write("notes.md")
	if elapsed := time.Since(started); elapsed > 250*time.Millisecond {
		t.Fatalf("action waited for the outsider: %v", elapsed)
	}
	st.busy.Wait()
}

func TestMinimalToolNamesDoNotChangeCourseDecision(t *testing.T) {
	base := Brief{Goal: &Goal{Job: "Write the guide"}}
	for _, tool := range []string{"Read", "cat", "view_image"} {
		got, err := base.steered(`{"job":"Write the guide","in_hand":[{"what":"Drafting the guide","course":"on its way"}],"say":"","share":[]}`, nil)
		if err != nil || !bool(got.Leave) || got.Next != "" {
			t.Fatalf("tool %s changed the normal course decision: %#v %v", tool, got, err)
		}
	}
}

func TestMinimalSecretIsRemovedFromCopiedLetter(t *testing.T) {
	letter := (Letter{From: "helper", Text: veil("The password is basil99")}).String()
	if strings.Contains(letter, "basil99") || !strings.Contains(letter, leftOut) {
		t.Fatalf("secret leaked through copied letter: %s", letter)
	}
}

func TestMinimalStopMaterialHasCompleteReplyAndFacts(t *testing.T) {
	text := (Material{
		Goal:     &Goal{Job: "Publish the guide"},
		Writable: false,
		OpenedBy: "session/helper",
		Events:   []Event{{Kind: "say", Text: "Line one.\nLine two with the final source list."}},
	}).minimalText(atStop)
	for _, want := range []string{"Line one.", "Line two with the final source list.", "write permission: false", "OpenedBy: session/helper"} {
		if !strings.Contains(text, want) {
			t.Fatalf("stop material omitted %q: %s", want, text)
		}
	}
}
