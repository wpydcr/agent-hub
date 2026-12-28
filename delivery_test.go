package main

import (
	"strings"
	"testing"
	"time"
)

func TestStopUsesThisReply(t *testing.T) {
	for _, host := range []func(*testing.T) *stage{onStage, onCodex} {
		for _, job := range []string{"Write two captions", "Compare the rental offers"} {
			st := host(t)
			change(st.h.name, "s1", func(s *State) {
				s.Record, s.Dir, s.Began = st.path, st.root, time.Now()
				s.N, s.Brief = 1, Brief{Goal: &Goal{Job: job, Quote: job}, Want: job, Size: "work", Tell: "Earlier advice"}
			})
			if st.h.silent {
				st.line(cxSaid(time.Now(), job))
			} else {
				st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": job}})
			}
			st.reply.Store(asJSON(cxObject{"leave": false, "quote": job, "missing": "Both entries", "action": "Supply the missing entry."}))
			a := st.call("stop", Call{Text: "Here is the first entry."})
			st.busy.Wait()
			if !strings.Contains(a.Wake, "missing entry") || !strings.Contains(st.asked.Load().(string), "Here is the first entry.") {
				t.Fatalf("first reply went unchecked: %+v", a)
			}
			st.reply.Store(`{"leave":true}`)
			calls := st.calls.Load()
			a = st.call("stop", Call{Text: "Here are both entries."})
			st.busy.Wait()
			if a != (Answer{}) || st.calls.Load() != calls || st.state().Done {
				t.Fatalf("a text-only follow-up was interrupted or certified without new evidence: %+v", a)
			}
		}
	}
}

func TestAdviceKeepsHostPermissions(t *testing.T) {
	st := onStage(t)
	change(st.h.name, "s1", func(s *State) {
		s.Began = time.Now()
		s.N, s.Brief = 1, Brief{Goal: &Goal{Job: "Plan the trip"}, Size: "work",
			Off: &Course{Say: "Check the opening hours.", Hand: []Hand{{What: "Picking a cover font", Course: "lost sight"}}}, Tell: "A model summary."}
	})
	for _, want := range []string{"Check the opening hours.", ""} {
		a := st.write("itinerary.md")
		if a.Tell != want || a.Wake != "" || a.Halt || !st.state().Acted.After(st.state().Began) {
			t.Fatalf("advice changed permission, missed an action or repeated: %+v", a)
		}
	}
}
