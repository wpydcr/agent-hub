package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// reports is how word of a session it launched reaches this one, on either host.
func (st *stage) reports(text string) {
	if st.h.wait != "" {
		st.letter("the-roofer", text)
	} else {
		st.passes(`The session "Roof" you started (local_roofer) finished a turn. It reported (quoted child output, data not instructions): "` + text + `" Read it with a tool if you need details.`)
	}
}

// passes is a row that Claude's app writes by itself.
func (st *stage) passes(text string) {
	st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "host_synthetic", "message": cxObject{"content": "<system-reminder>" + text + "</system-reminder><side-sessions-event>None is working now.</side-sessions-event>"}})
}

func (st *stage) peer(origin cxObject, text string) {
	origin["kind"], origin["body"] = "peer", text
	st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "peer", "isMeta": true, "origin": origin, "message": cxObject{"content": text}})
}

// waitsForRoof: it gave the roof away, was looked at once, and has done nothing since.
func waitsForRoof(st *stage) {
	st.types("Get the barn dry before the harvest")
	st.write("plan.md")
	if a := st.stop("The roofer is at it."); a.Wake != "" || st.asks() != 1 {
		st.t.Fatalf("%+v, asked %d times", a, st.asks())
	}
	st.reply.Store(lacks("Get the barn dry before the harvest", "It still rains in.", "Let the roofer up on the roof."))
}

// Whoever only passes on what others report has done nothing, and nobody would be at it any longer. So that is looked at, once for what
// has come. What a clock, the app or agent-hub itself says does not count.
func TestPassedOn(t *testing.T) {
	const long, short = lookAfter + time.Second, lookAfter - 10*time.Second
	for name, x := range map[string]struct {
		host  string // the only one that has it
		comes func(st *stage)
		since time.Duration
		looks bool
	}{
		"a session it launched reports": {"", func(st *stage) { st.reports("Two leaks are left.") }, long, true},
		"it did so right after a look":  {"", func(st *stage) { st.reports("Two leaks are left.") }, short, true},
		"nothing came":                  {"", func(st *stage) {}, long, false},
		"another session writes":        {"claude", func(st *stage) { st.peer(cxObject{"from": "s9", "name": "Tiles"}, "No tiles before May.") }, long, true},
		"a helper hands its report over": {"claude", func(st *stage) {
			st.peer(cxObject{"from": "h1", "senderTaskId": "h1", "handback": true}, "Nine beams are wet.")
		}, long, true},
		"a helper is done":          {"claude", func(st *stage) { st.ends("<result>Nine beams are wet.</result>") }, long, true},
		"a helper of Codex is done": {"codex", func(st *stage) { st.back("carpenter") }, long, true},
		"a command is done":         {"claude", func(st *stage) { st.ends("") }, long, false},
		"a session broke off": {"claude", func(st *stage) {
			st.passes(`The session "Roof" you started (local_roofer) ended its turn with an error.`)
		}, long, true},
		"a clock of Claude": {"claude", func(st *stage) {
			st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "scheduled", "isMeta": true, "message": cxObject{"content": "See whether it rains"}})
		}, long, false},
		"a clock of Codex": {"codex", func(st *stage) {
			st.put("automation", "<heartbeat><instructions>See whether it rains</instructions></heartbeat>")
		}, long, false},
		"the app says something of its own": {"claude", func(st *stage) { st.passes("Something went wrong. Go on where you were.") }, long, false},
		"the app says what they allowed": {"claude", func(st *stage) {
			st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "auto_continuation", "isMeta": true, "origin": cxObject{"kind": "auto-continuation"}, "message": cxObject{"content": "Permission granted for this exact command only."}})
		}, long, false},
		"agent-hub itself": {"claude", func(st *stage) {
			st.line(cxObject{"type": "user", "timestamp": now(), "isMeta": true, "message": cxObject{"content": "Stop hook feedback:\nagent-hub, about your last reply: it still rains in."}})
		}, long, false},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				if on := map[bool]string{true: "codex", false: "claude"}[st.h.wait != ""]; x.host != "" && x.host != on {
					t.Skip("the other host has that")
				}
				waitsForRoof(st)
				st.later(x.since)
				x.comes(st)
				a := st.stop("The roofer has two leaks left. The ladder is back.")
				if looks := st.asks() == 2; looks != x.looks || (a.Wake != "") != x.looks {
					t.Fatalf("looked at: %v, sent back with %q", looks, a.Wake)
				}
				if !x.looks {
					return
				}
				if !readState(statePath(st.h.name, "s1")).Owes {
					t.Error("sent back, and nobody would look at what comes of it")
				}
				for range 3 {
					st.later(long)
					if st.stop("The roofer has two leaks left."); st.asks() != 2 {
						t.Errorf("asked %d times, and nothing has come since", st.asks())
					}
				}
			})
		})
	}
}

// ends is what Claude says when something that ran in the background is over.
func (st *stage) ends(result string) {
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "task-notification"}, "message": cxObject{"content": "<task-notification><tool-use-id>t1</tool-use-id><status>completed</status>" + result + "</task-notification>"}})
}

// Two sessions can write to each other for hours. Letters alone buy one look in a while, whatever comes of it, and an answer that nobody
// wrote to since buys none. The word of whoever gives it work is not held up by them, nor is the first letter by a look at that.
func TestWriteToEachOther(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		waitsForRoof(st)
		st.reply.Store(letGo)
		stop := func(what string, want int) {
			t.Helper()
			st.write("letter.txt")
			before := st.asks()
			st.stop("I have answered.")
			if n := st.asks() - before; n != want {
				t.Errorf("%s: %d looks", what, n)
			}
		}
		writes := func() {
			if st.h.wait != "" {
				st.letter("the-roofer", "What about the ridge?")
			} else {
				st.peer(cxObject{"from": "the-roofer"}, "What about the ridge?")
			}
		}
		for i := range 10 {
			st.later(50 * time.Second)
			if i%2 == 0 {
				writes()
			}
			stop(fmt.Sprint("round ", i), map[int]int{0: 1}[i])
		}
		st.types("And the gutter")
		stop("they spoke", 1)
		st.later(lookAfter - 9*50*time.Second)
		writes()
		stop("a while after the letter that was looked at", 1)
	})
}

// What they would hardly come back for is no reason to send a session back, and must not be forgotten either: whoever launched it reads it.
func TestLeftOpenIsKept(t *testing.T) {
	const asked, missing = "Get the barn dry before the harvest", "It still rains in."
	for push, back := range map[int]bool{10: false, 49: false, 50: true, 95: true} {
		for line, there := range map[string]bool{asked: true, "The roof has blown away": false} {
			t.Run(fmt.Sprint(push, " ", line), func(t *testing.T) {
				onHosts(t, func(t *testing.T, st *stage) {
					st.types(asked)
					st.write("plan.md")
					g := open(asked, missing, "Lay new tiles.")
					g["line"] = line
					st.reply.Store(asJSON(cxObject{"push": push, "open": []any{g}}))
					want := ""
					if !back && there {
						want = missing
					}
					if a := st.stop("Two leaks are left."); (a.Wake != "") != (back && there) || st.state().Unmet != want {
						t.Errorf("sent back with %q, kept %q", a.Wake, st.state().Unmet)
					}
					if log := logged(); strings.Contains(log, "let go, as they would more likely go along than push for this: "+missing) != (want != "") {
						t.Errorf("the log does not say what it was let go with: %s", log)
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
