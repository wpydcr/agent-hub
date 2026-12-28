package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestSessionOpeningKeepsAssignmentsSeparate(t *testing.T) {
	for _, child := range []bool{true, false} {
		st := onCodex(t)
		if child {
			if err := os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"thread_source":"agent_created_thread"}}`+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		edit(t, st.root, "user", Op{Do: "add", Name: "Music festival"}, Op{Do: "note", ID: "A", Text: "Old itinerary"})
		a := st.call("start", Call{})
		if strings.Contains(a.Tell, "Music festival") == child || strings.Contains(a.Tell, "Old itinerary") || !strings.Contains(a.Tell, "tree <id>") {
			t.Errorf("opening for child=%t: %s", child, a.Tell)
		}
	}
}

func TestTimerCannotDisplaceCurrentReply(t *testing.T) {
	st := onCodex(t)
	const job = "Arrange the recital"
	st.line(cxSaid(time.Now(), job))
	st.reply.Store(goalBrief(job, job))
	st.call("news", Call{User: true, Text: job})
	st.busy.Wait()
	change(st.h.name, "s1", func(s *State) { s.Rang = time.Now() })
	st.reply.Store(`{"leave":false,"quote":"Arrange the recital","missing":"Programme","action":"Finish the programme."}`)
	if a := st.call("stop", Call{Text: "I have only started."}); !strings.Contains(a.Wake, "programme") {
		t.Errorf("a timer displaced the review: %+v", a)
	}
}

func TestImmediateCoordination(t *testing.T) {
	for _, on := range []func(*testing.T) *stage{onStage, onCodex} {
		st := on(t)
		a := st.call("news", Call{User: true, Text: "Prepare the fair and compare tents"})
		for _, part := range []string{"one line", "child session", "subagent", "verify", "permissions", "fresh chat before work", "Keep corrections here"} {
			if !strings.Contains(a.Tell, part) {
				t.Errorf("missing %q at first request: %s", part, a.Tell)
			}
		}
		st.busy.Wait()
		if a := st.call("news", Call{User: true, Text: "Use blue tents"}); a.Tell != "" {
			t.Errorf("repeated on a correction: %s", a.Tell)
		}
		st.busy.Wait()
	}
}

func TestAdviceExpiresBeforeNewWords(t *testing.T) {
	for _, c := range []Call{{User: true, Text: "Only compare the prices"}, {Replies: []Event{{Kind: "answer", Text: "Just prices"}}}} {
		st := onStage(t)
		change(st.h.name, "s1", func(s *State) {
			s.N, s.Put = 1, true
			s.Brief = Brief{Goal: &Goal{Job: "Select a supplier"}, Do: []Piece{{Result: "Contact the florist", Start: true, Who: "helper"}}, Tell: "Contact the florist"}
		})
		a := st.call("news", c)
		st.busy.Wait()
		for _, reply := range []Answer{a, st.call("start", Call{}), st.write("prices.txt")} {
			if strings.Contains(reply.Tell+reply.Show, "florist") {
				t.Errorf("old assignment after new words: %+v", reply)
			}
		}
	}
}

func TestSwitchLeavesHelpersOnTheirOwnAssignment(t *testing.T) {
	st := onStage(t)
	st.call("helper", Call{Agent: "catalogue"})
	st.types("Find a ferry")
	st.busy.Wait()
	change(st.h.name, "s1", func(s *State) {
		s.N++
		s.Brief = Brief{Switch: "Find a ferry", Goal: &Goal{Job: "Organize a gallery"}}
		s.Left = []string{"Use the west wall"}
	})
	if a := st.call("before", Call{Agent: "catalogue", Tool: "Write"}); a.Tell != "" {
		t.Errorf("old helper assigned to new work: %q", a.Tell)
	}
	if a := st.write("routes.md"); !strings.Contains(a.Tell, "Find a ferry") || strings.Contains(a.Tell, "west wall") || strings.Contains(a.Tell, "gallery") {
		t.Errorf("handoff did not isolate the new request: %q", a.Tell)
	}
}

func TestHelperStartsDuringHandoff(t *testing.T) {
	const original = "Draft a catalogue. Never publish it."
	const limit = "Keep names private."
	const other = "Book a ferry."
	for _, pending := range []bool{false, true} {
		st := onStage(t)
		change(st.h.name, "s1", func(s *State) {
			s.Brief.Goal = &Goal{Job: "Draft a catalogue", By: "user", Quote: "Draft a catalogue"}
			s.speaks(original, original)
			s.speaks(limit, limit)
			s.News = nil
			s.told("old")
			s.Told["old"] = s.Told["old"].Add(-time.Second)
			s.speaks(other, other)
			if !pending {
				s.Brief.Switch, s.News = other, nil
			}
		})
		a := st.call("helper", Call{Agent: "new"})
		if strings.Contains(a.Tell, other) || !strings.Contains(a.Tell, original) || !strings.Contains(a.Tell, limit) || a.Wake != "" || a.Halt {
			t.Errorf("pending=%v, incorrect scope: %+v", pending, a)
		}
		act := func(agent string) Answer {
			return st.call("before", Call{Agent: agent, Tool: "Write"})
		}
		for _, agent := range []string{"old", "new"} {
			if a := act(agent); strings.Contains(a.Tell, other) || a.Wake != "" || a.Halt {
				t.Errorf("pending=%v, exposed or blocked work: %+v", pending, a)
			}
		}
		if pending {
			change(st.h.name, "s1", func(s *State) { s.News = nil })
			for _, agent := range []string{"old", "new"} {
				if a := act(agent); !strings.Contains(a.Tell, other) || act(agent).Tell != "" {
					t.Errorf("update missing or repeated after review for %s: %+v", agent, a)
				}
			}
		}
		if len(st.state().Said) != 3 {
			t.Error("changed the user record")
		}
	}
}

func TestHelperStartsDuringInitialReview(t *testing.T) {
	st := onStage(t)
	const job = "Plan the crossing without buying tickets."
	change(st.h.name, "s1", func(s *State) { s.speaks(job, job) })
	a := st.call("helper", Call{Agent: "navigator"})
	if !strings.Contains(a.Tell, job) || a.Wake != "" || a.Halt || st.state().updates("navigator") != "" {
		t.Errorf("initial assignment withheld or repeated: %+v", a)
	}
}

func TestOpeningPreservesWholeHandoff(t *testing.T) {
	st := onStage(t)
	const job = "Draft a guide. Never publish it."
	st.types(job)
	st.busy.Wait()
	s, _ := change(st.h.name, "s1", func(s *State) {
		s.N++
		s.Brief.Switch = job
	})
	want := handoffAdvice(st.h, s)
	st.h.room = len([]rune(want))
	if a := st.call("start", Call{}); !strings.HasSuffix(a.Tell, job) || a.Tell != want {
		t.Errorf("lost part of the original message: %q", a.Tell)
	}
}

func TestOneAssignmentAcrossHookBoundaries(t *testing.T) {
	for _, first := range []string{"start", "before", "after"} {
		st := onCodex(t)
		change(st.h.name, "s1", func(s *State) {
			s.Began = time.Now()
			s.N = 1
			s.Brief = Brief{Goal: &Goal{Job: "Prepare the concert"}, Do: []Piece{{Result: "Compare halls", Start: true, Who: "helper"}}}
		})
		var all string
		for _, event := range []string{first, "before", "after", "start", "before"} {
			all += st.call(event, Call{Tool: "Read"}).Tell
		}
		if strings.Count(all, "Compare halls") != 1 || !strings.Contains(all, "subagent") {
			t.Errorf("first hook %s, assignment missing or repeated: %s", first, all)
		}
	}
}
