package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// The host can send a reply or question before it appears in the transcript.
func TestRepeatedSecretInHook(t *testing.T) {
	for _, makeStage := range []func(*testing.T) *stage{onStage, onCodex} {
		for _, job := range []string{"Publish the menu.", "Send the rental application."} {
			st := makeStage(t)
			text := job + " Password: basil99"
			if st.h.silent {
				st.line(cxSaid(time.Now(), text))
			} else {
				st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
			}
			change(st.h.name, "s1", func(s *State) {
				s.Record, s.Dir, s.Began = st.path, st.root, time.Now()
				s.N, s.Brief = 1, Brief{Goal: &Goal{Job: job, Quote: job}, Want: job, Size: "work"}
			})
			var saved, sent string
			st.h.ask = func(_ context.Context, s State, _, _, _, input string) (string, error) {
				b, err := os.ReadFile(statePath(s.Host, s.ID))
				if err != nil {
					t.Error(err)
				}
				saved, sent = string(b), input
				return `{"leave":true}`, nil
			}
			const reply = "I tried basil99 for order A3941."
			st.call("stop", Call{Text: reply})
			st.busy.Wait()
			for where, got := range map[string]string{"state": saved, "review": sent} {
				if strings.Contains(got, "basil99") || where == "review" && (!strings.Contains(got, "I tried") || !strings.Contains(got, "order A3941")) || where == "state" && strings.Contains(got, "I tried") {
					t.Errorf("Codex=%t %s %s: leaked=%t, kept reply=%t", st.h.silent, job, where, strings.Contains(got, "basil99"), strings.Contains(got, "I tried"))
				}
			}
		}
	}
}
