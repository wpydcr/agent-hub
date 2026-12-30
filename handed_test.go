package main

import (
	"strings"
	"testing"
	"time"
)

// reports is how word of a session it launched reaches this one, on either host.
func (st *stage) reports(text string) {
	if st.h.wait != "" {
		st.letter("the-roofer", text)
	} else {
		st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "host_synthetic", "message": cxObject{"content": `<system-reminder>The session "Roof" finished a turn. It reported: "` + text + `"</system-reminder><side-sessions-event>None is working now.</side-sessions-event>`}})
	}
}

// kid puts down how the session stands that this one has launched.
func kid(f func(s *State)) {
	change("claude", "the-roofer", func(s *State) {
		*s = State{Host: "claude", ID: "the-roofer", Up: "/records/s1.jsonl", Boss: "s1", About: "Roof", Active: time.Now(), Ended: time.Now()}
		f(s)
	})
}

// waitsForRoof: it gave the roof away, was looked at once, and has done nothing since.
func waitsForRoof(st *stage) {
	st.types("Get the barn dry before the harvest")
	st.write("plan.md")
	if a := st.stop("The roofer is at it."); a.Wake != "" || st.asks() != 1 {
		st.t.Fatalf("%+v, asked %d times", a, st.asks())
	}
	st.reply.Store(lacks("Get the barn dry before the harvest", "It still rains in.", "Let the roofer up on the roof."))
	time.Sleep(2 * time.Millisecond)
}

// A session it launched stops short of what it was given and can do no more. Whoever launched it passes that on in a line, does nothing
// and stops: then nobody is at it any longer.
func TestHandedBackShort(t *testing.T) {
	for name, x := range map[string]struct {
		kid   func(s *State)
		wrote bool
		looks bool
	}{
		"it can do no more":         {func(s *State) { s.Unmet = "It still rains in." }, true, true},
		"all of it is there":        {func(s *State) {}, true, false},
		"it goes on":                {func(s *State) { s.Unmet, s.Ended = "It still rains in.", time.Time{} }, true, false},
		"it waits for its helpers":  {func(s *State) { s.Unmet, s.Waits = "It still rains in.", true }, true, false},
		"they stopped it":           {func(s *State) { s.Unmet, s.Cut = "It still rains in.", true }, true, false},
		"that was known before":     {func(s *State) { s.Unmet, s.Ended = "It still rains in.", s.Ended.Add(-time.Hour) }, true, false},
		"somebody else launched it": {func(s *State) { s.Unmet, s.Up = "It still rains in.", "/records/s2.jsonl" }, true, false},
		"nothing has moved here":    {func(s *State) { s.Unmet = "It still rains in." }, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				waitsForRoof(st)
				kid(x.kid)
				if x.wrote {
					st.reports("Two leaks are left. I may not go up without the owner's word.")
				}
				a := st.stop("The roofer has two leaks left. The ladder is back.")
				if looks := st.asks() == 2; looks != x.looks || (a.Wake != "") != x.looks {
					t.Errorf("looked at: %v, sent back with %q", looks, a.Wake)
				}
				if !x.looks {
					return
				}
				if in := st.asked.Load().(string); !strings.Contains(in, "missing when it stopped: It still rains in.") {
					t.Error("whoever looks does not learn what the other one left open")
				}
				st.stop("The roofer has two leaks left.")
				if st.asks() != 2 {
					t.Error("asked again though nothing has come since")
				}
			})
		})
	}
}

// The other one stops a moment before, and somebody is still looking at that. What comes of it decides whether this one is looked at.
func TestWaitsForTheLookAtTheOther(t *testing.T) {
	for name, x := range map[string]struct {
		then  func(s *State)
		looks int32
	}{
		"it is sent back": {func(s *State) { s.Looked, s.Ended = s.Asked, time.Time{} }, 1},
		"it is let go":    {func(s *State) { s.Looked, s.Unmet = s.Asked, "It still rains in." }, 2},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				waitsForRoof(st)
				kid(func(s *State) { s.Asked = s.Ended.Add(time.Millisecond) })
				st.reports("Two leaks are left.")
				go func() {
					time.Sleep(300 * time.Millisecond)
					change("claude", "the-roofer", x.then)
				}()
				if st.stop("Two leaks left."); int32(st.asks()) != x.looks {
					t.Errorf("asked %d times", st.asks())
				}
			})
		})
	}
}

// Whoever looked at the other one may have died over it. This one does not wait for that for ever, nor each time it stops.
func TestNobodyLooksAtTheOther(t *testing.T) {
	old := judgeMax
	judgeMax = 500 * time.Millisecond
	t.Cleanup(func() { judgeMax = old })
	onHosts(t, func(t *testing.T, st *stage) {
		waitsForRoof(st)
		kid(func(s *State) { s.Asked = s.Ended.Add(time.Millisecond) })
		for i := range 2 {
			st.reports("Two leaks are left.")
			began := time.Now()
			if st.stop("Two leaks left."); st.asks() != 1 {
				t.Errorf("asked %d times", st.asks())
			}
			if waited := time.Since(began); (waited > judgeMax/2) != (i == 0) || waited > 6*judgeMax {
				t.Errorf("stop %d waited %s", i+1, waited)
			}
		}
	})
}

// What is open and not its own to do is no reason to send a session back, and must not be forgotten either.
func TestLeftOpenIsKept(t *testing.T) {
	for turn, want := range map[string]string{"nobody": "It still rains in.", "user": "It still rains in.", "others": ""} {
		for line, there := range map[string]bool{"Get the barn dry before the harvest": true, "The roof has blown away": false} {
			t.Run(turn+" "+line, func(t *testing.T) {
				onHosts(t, func(t *testing.T, st *stage) {
					st.types("Get the barn dry before the harvest")
					st.write("plan.md")
					g := open("Get the barn dry before the harvest", "It still rains in.", "")
					g["turn"], g["line"] = turn, line
					st.reply.Store(asJSON(cxObject{"open": []any{g}}))
					want := want
					if !there {
						want = "" // nothing in the record shows it
					}
					if a := st.stop("Two leaks are left."); a.Wake != "" || st.state().Unmet != want {
						t.Errorf("sent back with %q, kept %q", a.Wake, st.state().Unmet)
					}
					s := State{Unmet: "It still rains in.", Ended: time.Now()}
					if s.takes(Event{Kind: "user", Text: "Paint the door", At: time.Now()}); s.Unmet != "" {
						t.Error("it was given new work, and still counts as having left something")
					}
					change("claude", "s1", func(s *State) { s.Unmet = "It still rains in." })
					if st.write("ladder.md"); st.state().Unmet != "" {
						t.Error("it is at work again, and still counts as having left something")
					}
				})
			})
		}
	}
}
