package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReviewContextSeparatesSources(t *testing.T) {
	events := []Event{
		{Kind: "peer", From: "curator", Text: "Prepare the catalogue"},
		{Kind: "user", Text: "Keep both languages"},
		{Kind: "dispatch", To: "/editor", Text: "Check the translation", Work: "helper"},
		{Kind: "report", From: "/editor", Text: "Labels checked"},
		{Kind: "run", Text: "Print proof"},
	}
	const reference = "# Project records (reference only)\nPlan the next exhibition"
	for _, moment := range []string{atNews, atTimer, atStop} {
		got := (Material{Events: events, Project: reference}).minimalText(moment)
		for _, want := range []string{"Child session", "assignment from launching session", events[0].Text, events[1].Text, events[3].Text, reference} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q in %s", moment, want, got)
			}
		}
		words := section(got, "User words")
		if strings.Contains(words, events[3].Text) || strings.Contains(words, "Plan the next exhibition") {
			t.Errorf("background became an assignment: %s", got)
		}
		if strings.Count(got, events[2].Text) != 1 || moment != atNews && !strings.Contains(got, events[4].Text) {
			t.Errorf("duplicate dispatch or missing action: %s", got)
		}
	}
}

func TestAddedWorkSurvivesReview(t *testing.T) {
	st := onStage(t)
	st.h.opens = func(string) string { return "" }
	edit(t, st.root, "codex/builder", Op{Do: "add", Name: "Floor plan"})
	st.reply.Store(goalBrief("Move the bakery", "Move the bakery"))
	st.types("Move the bakery")
	st.busy.Wait()
	if !strings.Contains(st.asked.Load().(string), "Floor plan") {
		t.Fatal("the initial review missed the project")
	}
	change(st.h.name, "s1", func(s *State) {
		s.Woken, s.Reviewed, s.Feedback, s.Lacks = 1, "old", []string{"oven"}, []Demand{{Must: "Lease"}}
	})
	st.reply.Store(`{"switch":"","size":"work","basis":"Floor plan","look_first":"Check the vent position","do":[{"result":"Check ventilation","who":"own session","can_start":true}]}`)
	st.types("Include the new ovens")
	st.busy.Wait()
	s := st.state()
	if s.Brief.Basis != "Floor plan" {
		t.Error("the reviewer could not cite the project record it read")
	}
	if len(s.Brief.Do) != 1 || s.Brief.Do[0].Who != "own session" || s.Given == s.N {
		t.Errorf("lost the child session assignment: %+v", s.Brief)
	}
	if s.Woken != 0 || s.Reviewed != "" || len(s.Feedback)+len(s.Lacks) != 0 {
		t.Error("feedback from an earlier request carried over")
	}
}

func TestDifferentAdviceOnSameGoal(t *testing.T) {
	st := onStage(t)
	st.reply.Store(`{"goal":{"quote":"Publish the book"},"tell_them":"Check the printer"}`)
	st.types("Publish the book")
	st.busy.Wait()
	change(st.h.name, "s1", func(s *State) { s.Given = s.N })
	st.reply.Store(`{"switch":"","tell_them":"Check the binding"}`)
	st.types("Also review the binding")
	st.busy.Wait()
	if s := st.state(); s.Given == s.N || s.Brief.Tell != "Check the binding" {
		t.Fatal("a different correction was marked as read")
	}
}

func TestAssignmentDuringTimer(t *testing.T) {
	for _, by := range []string{"user", "peer", "record"} {
		t.Run(by, func(t *testing.T) {
			st := onCodex(t)
			const job = "Prepare the menu"
			if by == "peer" {
				st.letter(job)
			} else {
				st.line(cxSaid(time.Now(), job))
			}
			st.reply.Store(goalBrief(job, job))
			st.call("before", Call{Tool: "view_image"})
			st.busy.Wait()
			change(st.h.name, "s1", func(s *State) { s.news("timer", "") })
			const update = "Include the desserts"
			var sawUpdate bool
			st.h.ask = func(_ context.Context, _ State, _, _, prompt, in string) (string, error) {
				if prompt == coursePrompt {
					if by == "peer" {
						st.letter(update)
						st.call("before", Call{Tool: "view_image"})
					} else {
						st.line(cxSaid(time.Now(), update))
						if by == "record" {
							st.call("before", Call{Tool: "view_image"})
						} else {
							st.call("news", Call{User: true, Text: update})
						}
					}
					return lostSight, nil
				}
				sawUpdate = prompt == arrivedPrompt && strings.Contains(in, update)
				return `{"switch":""}`, nil
			}
			thinker(st.h, "s1")
			if s := st.state(); !sawUpdate || s.Brief.Off != nil || len(s.News) != 0 {
				t.Fatalf("the timer displaced the new assignment: saw update %t, course %v, pending %v", sawUpdate, s.Brief.Off, s.News)
			}
		})
	}
}

func TestReportDuringTimer(t *testing.T) {
	st := onCodex(t)
	st.letter("Check the rigging")
	st.reply.Store(goalBrief("Check the rigging", "Check the rigging"))
	st.call("before", Call{Tool: "view_image"})
	st.busy.Wait()
	change(st.h.name, "s1", func(s *State) { s.news("timer", "") })
	calls := 0
	st.h.ask = func(_ context.Context, _ State, _, _, prompt, in string) (string, error) {
		calls++
		if calls == 1 {
			change(st.h.name, "s1", func(s *State) { s.news("other", "The sails are ready") })
		}
		return onItsWay, nil
	}
	thinker(st.h, "s1")
	if calls != 1 {
		t.Fatalf("a helper report restarted the timer review: %d calls", calls)
	}
}

// The prompt hook arrives first. During the review a second hook reads the
// same assignment from the transcript, sometimes followed by a new one.
func TestAssignmentInFlight(t *testing.T) {
	const job = "Draw the harbour"
	for _, tc := range []struct {
		name, extra string
		want        int
	}{
		{"exec", "", 1},
		{"parent", "", 1},
		{"new instruction", "Label the pier", 2},
		{"same words again", job, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := onCodex(t)
			if tc.name == "exec" {
				if err := os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"id":"s1","source":"exec"}}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				st.line(cxSaid(time.Now(), job))
			} else {
				st.letter(job)
			}
			var inputs []string
			st.h.ask = func(_ context.Context, _ State, _, _, _, in string) (string, error) {
				inputs = append(inputs, in)
				if len(inputs) == 1 {
					if tc.extra != "" {
						st.letter(tc.extra)
					}
					st.call("before", Call{Tool: "view_image"})
				}
				return goalBrief(job, job), nil
			}
			st.call("news", Call{User: true, Text: job})
			st.busy.Wait()
			s := st.state()
			if len(inputs) != tc.want || s.N != 1 || s.Brief.Goal == nil || s.Brief.Goal.By != "peer" || len(s.News) != 0 {
				t.Fatalf("got %d reviews, %d briefs, goal %+v, pending %v", len(inputs), s.N, s.Brief.Goal, s.News)
			}
			if tc.extra != "" && (!strings.Contains(inputs[1], tc.extra) || inputs[0] == inputs[1]) {
				t.Fatal("the second assignment went missing")
			}
		})
	}
}
