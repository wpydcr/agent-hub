package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// On a bad connection an answer takes a minute or two. The host has to wait for the gate, the gate for the answer, and nobody may
// start a second look meanwhile.
func TestThereIsTimeForASlowAnswer(t *testing.T) {
	const slow = 2 * time.Minute
	b, err := cxPlan(filepath.Join(t.TempDir(), "agent-hub"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string
				Timeout int
			}
		}
	}
	json.Unmarshal(b, &file)
	stop := file.Hooks["Stop"][0].Hooks[0]
	_, args, _ := strings.Cut(stop.Command, " hook ")
	given := codex.within(strings.Fields(args)).stop
	if given < slow || given > time.Duration(stop.Timeout-5)*time.Second {
		t.Errorf("Codex waits %d s for the hook, and the gate %v for the answer", stop.Timeout, given)
	}
	// A session that was open before still has the hook of an older version, which is killed after 60 seconds.
	if old := codex.within([]string{"codex", "Stop"}).stop; old > 55*time.Second {
		t.Errorf("a hook of an older version waits %v", old)
	}

	file.Hooks = nil
	b, _ = os.ReadFile("hooks/hooks.json")
	json.Unmarshal(b, &file)
	if stop := file.Hooks["Stop"][0].Hooks[0]; claude.stop < slow || claude.stop > time.Duration(stop.Timeout-5)*time.Second {
		t.Errorf("Claude Code waits %d s for the hook, and the gate %v for the answer", stop.Timeout, claude.stop)
	}
	if answerMax < slow || lookingMax <= answerMax {
		t.Errorf("an answer has %v, and after %v somebody else looks", answerMax, lookingMax)
	}
}

// Nobody waits for an answer to what is over, or pays for it.
func TestOvertakenLookIsGivenUp(t *testing.T) {
	for why, during := range map[string]func(*stage){
		"they spoke":  func(st *stage) { st.types("What time does the hall close?") },
		"interrupted": func(st *stage) { st.call("interrupt", Call{}) },
		"nothing":     func(*stage) {},
	} {
		t.Run(why, func(t *testing.T) {
			st := onCodex(t)
			st.worked("Deliver a seating chart")
			st.h.stop = 20 * time.Second
			gaveUp := false
			st.h.ask = func(ctx context.Context, _ State, _, _, _, _ string) (string, error) {
				during(st)
				select {
				case <-ctx.Done():
					gaveUp = true
					return "", ctx.Err()
				case <-time.After(2500 * time.Millisecond):
					return letGo, nil
				}
			}
			if st.call("stop", Call{Text: "Later."}); gaveUp != (why != "nothing") {
				t.Errorf("given up: %v", gaveUp)
			}
		})
	}
}

// A session that has stopped may never have a next action, so the user reads at once that nobody has looked, and why, where the host
// shows it. They read it once.
func TestUserHearsAtOnceThatNobodyLooked(t *testing.T) {
	st := onCodex(t)
	st.worked("Book the ferry")
	st.h.stop = time.Second
	st.h.ask = func(ctx context.Context, _ State, _, _, _, _ string) (string, error) {
		t.Setenv("AGENT_HUB_PLAY", "a slow end")
		t.Setenv("AGENT_HUB_FAILS", "network")
		return askCodex(ctx, State{Exe: npmScript(t)}, "", "low", "Answer in a word.", "How many tents?")
	}
	if a := st.call("stop", Call{Text: "The timetable is there."}); !strings.Contains(a.Show, "could not check this turn: no answer in time: Reconnecting... 4/5 (the harbour is closed)") || a.Wake != "" {
		t.Errorf("%+v", a)
	}
	if a := st.write("ferry.md"); strings.Contains(a.Show, "could not check") {
		t.Errorf("they read it again: %s", a.Show)
	}
}

// The hook for a stop says how long it may take. That of an older version is written anew, not beside it, and either goes when they
// take the hooks out.
func TestStopHookOfAnOlderVersion(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "agent-hub")
	now, err := cxPlan(exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(strings.Replace(string(now), " hook codex Stop 200", " hook codex Stop", 1), `"timeout": 200`, `"timeout": 60`, 1)
	if old == string(now) {
		t.Fatal(old)
	}
	if b, err := cxPlan(exe, []byte(old)); err != nil || strings.Count(string(b), "hook codex Stop") != 1 || !strings.Contains(string(b), "hook codex Stop 200") {
		t.Errorf("%v\n%s", err, b)
	}
	for _, in := range []string{old, string(now)} {
		if b, err := cxWithout([]byte(in)); err != nil || b == nil || strings.Contains(string(b), "hook codex") {
			t.Errorf("%v\n%s", err, b)
		}
	}
}
