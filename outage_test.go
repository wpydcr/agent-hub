package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// noNetwork: whoever is asked gives no answer the first times. Then says is the answer.
func (st *stage) noNetwork(times int, says string) {
	st.h.ask = func(context.Context, State, string, string, string, string) (string, error) {
		if int(st.calls.Add(1)) <= times {
			return "", errors.New("the network is unreachable")
		}
		return says, nil
	}
}

func askAgainAfter(t *testing.T, d time.Duration) {
	old := askAgain
	askAgain = d
	t.Cleanup(func() { askAgain = old })
}

// It stopped while there was no network, and no hook comes again. Once somebody answers, that same stop gets its verdict.
func TestStopGetsItsVerdictAfterAnOutage(t *testing.T) {
	askAgainAfter(t, 20*time.Millisecond)
	for job, missing := range map[string]string{"Book the ferry and print the tickets": "The tickets are not printed.", "Cut the trailer to one minute": "It runs for two.", "Translate the menu": ""} {
		t.Run(job, func(t *testing.T) {
			st := onStage(t)
			st.worked(job)
			says := letGo
			if missing != "" {
				says = lacks(job, missing, "Do it.")
			}
			st.calls.Store(0)
			st.noNetwork(3, says)
			a := st.stop("Done.")
			if n := st.calls.Load(); n != 4 || (a.Wake != "") != (missing != "") || !strings.Contains(a.Wake, missing) {
				t.Errorf("asked %d times: %+v", n, a)
			}
			if kept, _ := filepath.Glob(filepath.Join(filepath.Dir(liveDir()), "looks", "*")); len(kept) != 1 {
				t.Errorf("%d looks are kept, and one was answered", len(kept))
			}
			if s := st.state(); s.Why != "" || s.Fails != 0 || s.Stop.At.IsZero() || s.Missing != missing {
				t.Errorf("after the verdict: why %q, %d failed, looked at %v, missing %q", s.Why, s.Fails, s.Stop.At, s.Missing)
			}
		})
	}
}

// Whoever waits for the network waits no longer than the session stands there, and they hear that nobody could look.
func TestWaitingForTheNetworkEnds(t *testing.T) {
	askAgainAfter(t, 200*time.Millisecond)
	for why, during := range map[string]func(*stage) Answer{
		"they write":   func(st *stage) Answer { st.types("And a map of the harbour"); return st.write("map.svg") },
		"it goes on":   func(st *stage) Answer { return st.write("ferry.md") },
		"interrupted":  func(st *stage) Answer { return st.call("interrupt", Call{}) },
		"switched off": func(st *stage) Answer { os.WriteFile(offFile(), nil, 0o600); return Answer{} },
	} {
		t.Run(why, func(t *testing.T) {
			st := onStage(t)
			st.worked("Book the ferry")
			st.calls.Store(0)
			st.h.stop = time.Minute
			st.noNetwork(1000, "")
			done := make(chan Answer)
			go func() { done <- st.stop("Done.") }()
			for st.state().Fails == 0 {
				time.Sleep(5 * time.Millisecond)
			}
			said := during(st).Show
			select {
			case a := <-done:
				if a.Wake != "" {
					t.Errorf("%+v", a)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("it still waits")
			}
			if n := st.calls.Load(); n > 3 {
				t.Errorf("asked %d times", n)
			}
			if strings.Contains(said, "could not check this turn: the network is unreachable") != (why == "they write" || why == "it goes on") {
				t.Errorf("they read %q", said)
			}
		})
	}
}

// Where the hook cannot wait for so long, the next stop is looked at, however little it did in between: nobody has seen that work. An
// answer that makes no sense was paid for, and brings no other look.
func TestUnansweredStopIsNotALook(t *testing.T) {
	for reply, again := range map[string]bool{"": true, "I cannot say.": false} {
		onHosts(t, func(t *testing.T, st *stage) {
			st.worked("Repair the pump and write down what was wrong")
			st.calls.Store(0)
			st.reply.Store(reply)
			st.stop("It runs.")
			if readState(statePath(st.h.name, "s1")).Fails == 0 {
				t.Errorf("%q: nobody learns that it was not checked", reply)
			}
			st.reply.Store(lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down."))
			if a := st.stop("It runs."); a.Wake != "" || st.calls.Load() != 1 {
				t.Errorf("%q: another hook of the same stop asked as well: %d times, %+v", reply, st.calls.Load(), a)
			}
			st.write("pump.txt")
			if a := st.stop("It still runs."); (a.Wake != "") != again {
				t.Errorf("%q: the next stop: %+v", reply, a)
			}
		})
	}
}

// Without a network a look at the work is not made at every action, but again after as much work as before.
func TestUnansweredLookAtWork(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Move the clinic")
		st.reply.Store("")
		st.busyFor(lookAfter + time.Second)
		for range 10 {
			st.write("lease.md")
			st.busy.Wait()
		}
		if n := st.calls.Load(); n != 1 {
			t.Errorf("ten actions and %d questions", n)
		}
		at := func() time.Time { return readState(statePath(st.h.name, "s1")).Work.At }
		if !at().IsZero() {
			t.Error("nobody answered, and it counts as a look")
		}
		st.reply.Store(letGo)
		st.course.Store(lostSight)
		st.busyFor(lookAfter + time.Second)
		st.write("sign.svg")
		st.busy.Wait()
		if a := st.write("sign.svg"); st.calls.Load() != 2 || !strings.Contains(a.Tell, "The lease is still not signed.") {
			t.Errorf("after more work, asked %d times: %+v", st.calls.Load(), a)
		}
		was := at()
		st.course.Store("I cannot say.")
		st.busyFor(lookAfter + time.Second)
		st.write("sign.svg")
		if st.busy.Wait(); !at().After(was) {
			t.Error("an answer that makes no sense was paid for, and it does not count as a look")
		}
	})
}

// An error of the API ends a turn as well, and then another hook runs than at a stop. What is missing gets the session going again.
func TestTurnThatAnErrorEnded(t *testing.T) {
	b, _ := os.ReadFile("hooks/hooks.json")
	var file struct{ Hooks map[string]any }
	json.Unmarshal(b, &file)
	if file.Hooks["StopFailure"] == nil || asJSON(file.Hooks["StopFailure"]) != asJSON(file.Hooks["Stop"]) {
		t.Errorf("the two hooks differ: %s", asJSON(file.Hooks["StopFailure"]))
	}
	for _, sent := range []bool{true, false} {
		st := onStage(t)
		st.worked("Seat the choir and write the programme")
		st.reply.Store(letGo)
		if sent {
			st.reply.Store(lacks("write the programme", "There is no programme.", "Write it."))
		}
		raw, _ := json.Marshal(cxObject{"hook_event_name": "StopFailure", "session_id": "s1", "cwd": st.root, "transcript_path": st.path, "error": "server_error", "last_assistant_message": "API Error: the connection was closed"})
		c, err := claudeCall(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, errs, exit := claudeAnswer(c, gate(st.h, c)); (exit == 2) != sent || strings.Contains(errs, "There is no programme.") != sent {
			t.Errorf("missing %v: exit %d, %q", sent, exit, errs)
		}
		if a := gate(st.h, c); a.Wake != "" {
			t.Errorf("it ended with an error again and did nothing in between: %+v", a)
		}
	}
}

// The app writes its own words where the reply would be when an error has ended the turn. They are none of the session's: it has asked
// nobody for anything with them. What it said before that is its own, and so is a reply that speaks of an error.
func TestWordsOfAnErrorAreNoReply(t *testing.T) {
	for _, tc := range []struct{ event, job, before, words, want string }{
		{"StopFailure", "Seat the choir", "The altos sit on the left.", "API Error: Connection dropped. Check the cable, then try again.", "(an error ended the turn before it could reply)"},
		{"StopFailure", "Book the ferry for the move", "", "You have hit your weekly limit. Buy more to go on.", "(an error ended the turn before it could reply)"},
		{"Stop", "Repair the till", "I have read its log.", "The till shows API Error: 400. Check the cable, then try again.", "The till shows API Error: 400. Check the cable, then try again."},
		{"Stop", "Paint the gate", "The first coat is on.", "", "(it stopped without a word)"},
	} {
		st := onStage(t)
		st.worked(tc.job)
		if tc.before != "" {
			st.said(tc.before)
		}
		asks := []any{} // not even an outsider that takes them for the session's gets it told that it has asked for that
		if tc.words != "" {
			asks = append(asks, cxObject{"ask": tc.words, "whose": "session", "quote": "", "next": "Look at the cable."})
		}
		st.reply.Store(asJSON(cxObject{"open": []any{open(tc.job, "It is not done.", "Do the rest.")}, "asks": asks}))
		if tc.event == "StopFailure" { // the host may have written it down by then
			st.line(cxObject{"type": "assistant", "timestamp": now(), "isApiErrorMessage": true, "message": cxObject{"content": []any{cxObject{"type": "text", "text": tc.words}}}})
		}
		raw, _ := json.Marshal(cxObject{"hook_event_name": tc.event, "session_id": "s1", "cwd": st.root, "transcript_path": st.path, "last_assistant_message": tc.words})
		c, err := claudeCall(raw)
		if err != nil {
			t.Fatal(err)
		}
		a := gate(st.h, c)
		if st.calls.Load() != 1 || !strings.Contains(a.Wake, "It is not done.") {
			t.Errorf("%s: asked %d times: %+v", tc.job, st.calls.Load(), a)
		}
		if own := tc.event == "Stop" && tc.words != ""; strings.Contains(a.Wake, tc.words) != own && tc.words != "" {
			t.Errorf("%s: it is told of its own request: %v, %q", tc.job, !own, a.Wake)
		}
		in := st.asked.Load().(string)
		if got := strings.TrimSpace(strings.TrimPrefix(section(in, "The last reply"), "The last reply")); got != tc.want {
			t.Errorf("%s: the last reply is %q", tc.job, got)
		}
		if tc.event == "StopFailure" && strings.Contains(in, tc.words) {
			t.Errorf("%s: the words of the app are in there", tc.job)
		}
		if !strings.Contains(in, tc.before) {
			t.Errorf("%s: what it said on the way is gone", tc.job)
		}
	}
}

// Whoever gave up on a slow answer may have paid for it. So each time it waits twice as long before it asks again, up to an hour.
func TestAsksLessAndLessOften(t *testing.T) {
	askAgainAfter(t, 30*time.Millisecond)
	st := onStage(t)
	st.worked("Repair the harbour light")
	var asked []time.Time
	st.h.ask = func(context.Context, State, string, string, string, string) (string, error) {
		if asked = append(asked, time.Now()); len(asked) < 5 {
			return "", errors.New("no answer in time")
		}
		return letGo, nil
	}
	st.stop("It shines.")
	if len(asked) != 5 {
		t.Fatalf("asked %d times", len(asked))
	}
	for i, wait := 1, askAgain; i < len(asked); i, wait = i+1, 2*wait {
		if d := asked[i].Sub(asked[i-1]); d < wait {
			t.Errorf("question %d came after %v and not after %v", i+1, d, wait)
		}
	}
	askAgain = 5 * time.Minute
	n, all := 0, time.Duration(0)
	for wait := askAgain; all < claude.stop; wait = longer(wait) {
		if n, all = n+1, all+wait; wait > time.Hour {
			t.Fatalf("it waits %v", wait)
		}
	}
	if n > 16 {
		t.Errorf("a night without an answer has %d questions", n)
	}
}
