package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

const (
	pianoBrief = `{"want":"The piano upstairs by Friday","bar":[{"must":"The piano stands upstairs","there":"no"}],"size":"work","tell_them":"You want the piano upstairs."}`
	pianoLeft  = `{"leave":true,"next":"Fine","bar":[{"must":"A tuner is booked","there":"no"},{"must":"The stairs are measured","there":"claimed"},{"must":"The movers are paid","there":"seen"}]}`
)

// calm is a stage where a session stands still for half a second at most, with what the user was told meanwhile.
type calm struct {
	*stage
	calls []string
}

// still puts a session to work on what they asked for. first is what the outsider makes of their words, then what it says from now on.
func still(t *testing.T, first, then string) *calm {
	old := hangs
	hangs = 3 * time.Second // a look at the clock every tenth of a second
	t.Cleanup(func() { hangs = old })
	st := &calm{stage: onStage(t)}
	st.h.idle, st.h.stop = 500*time.Millisecond, 1500*time.Millisecond
	st.h.notify = func(_, text string) { st.calls = append(st.calls, text) }
	st.reply.Store(first)
	st.call("news", Call{User: true, Text: "Get the piano upstairs by Friday"})
	st.busy.Wait()
	st.write("movers.md")
	st.call("batch", Call{})
	st.write("movers.md")
	st.reply.Store(then)
	return st
}

const asks = "The movers come on Thursday.\n\n**May I book the tuner for 90 euros?**"

// It stands still. When it could go on without them it is woken, when it waits for them they are told, and in any other case nobody hears
// anything. Never both.
func TestStandsStill(t *testing.T) {
	seen := strings.ReplaceAll(pianoLeft, `"no"`, `"seen"`)
	for name, c := range map[string]struct {
		first, then string
		stop        Call
		who         string
	}{
		"it waits for their yes":     {pianoBrief, pianoLeft, Call{}, "user"},
		"beside an endless watch":    {pianoBrief, pianoLeft, Call{Running: []Job{{What: "comments on the page", Watch: true}}}, "user"},
		"it was sent back in vain":   {pianoBrief, pianoBrief, Call{}, "session"},
		"in vain, with a watch out":  {pianoBrief, pianoBrief, Call{Running: []Job{{What: "comments on the page", Watch: true}}}, ""},
		"all is there":               {pianoBrief, seen, Call{}, ""},
		"all is handed over":         {pianoBrief, strings.ReplaceAll(pianoLeft, `"no"`, `"claimed"`), Call{}, ""},
		"they only asked":            {`{"want":"How heavy a piano is","size":"answer"}`, pianoLeft, Call{}, ""},
		"something is still going":   {pianoBrief, pianoLeft, Call{Running: []Job{{What: "scan of the staircase"}}}, ""},
		"it has set itself a timer":  {pianoBrief, pianoLeft, Call{Timer: true}, ""},
		"nobody could look at it":    {pianoBrief, "", Call{}, ""},
		"it was sent back too often": {pianoBrief, pianoBrief, Call{}, ""},
	} {
		st := still(t, c.first, c.then)
		c.stop.Text = asks
		if c.then == pianoBrief {
			if a := st.call("stop", c.stop); !strings.Contains(a.Wake, "it is not done yet") {
				t.Fatalf("%s: it was not sent back: %q", name, a.Wake)
			}
			if name == "it was sent back too often" {
				change("claude", "s1", func(s *State) { s.Woken = roundsMax })
			}
		}
		began := time.Now()
		a := st.call("stop", c.stop)
		took := time.Since(began)
		if (c.who == "session") != (a.Wake != "") || (c.who == "user") != (len(st.calls) == 1) || len(st.calls) > 1 || took < st.h.idle {
			t.Errorf("%s: after %v the session hears %q and the user %q", name, took, a.Wake, st.calls)
		}
		if a.Wake != "" && !strings.Contains(a.Wake, "The piano stands upstairs") {
			t.Errorf("%s: it does not hear what is missing: %q", name, a.Wake)
		}
		if len(st.calls) > 0 && st.calls[0] != "May I book the tuner for 90 euros?" {
			t.Errorf("%s: they hear %q", name, st.calls[0])
		}
		st.busy.Wait()
	}
}

// Woken once, it stays stopped, whatever its helpers bring, until they or another session give it work again.
func TestWokenOnceForStandingStill(t *testing.T) {
	st := still(t, pianoBrief, pianoBrief)
	st.call("stop", Call{Text: "The movers come on Thursday."}) // sent back for what is missing
	if a := st.call("stop", Call{Text: "The movers come on Thursday."}); !strings.Contains(a.Wake, "nothing has come since") {
		t.Fatal("it stands still and nobody wakes it:", a.Wake)
	}
	if !st.state().works() {
		t.Error("it was woken, and counts as stopped")
	}
	if a := st.call("stop", Call{Text: "They come on Thursday."}); a.Wake != "" {
		t.Error("woken a second time:", a.Wake)
	}
	st.call("news", Call{Text: "<task-notification> The scan is done."})
	st.busy.Wait()
	st.call("stop", Call{Text: "The staircase is scanned."}) // sent back once more, for something has reached it
	if a := st.call("stop", Call{Text: "The staircase is scanned."}); strings.Contains(a.Wake, "nothing has come since") {
		t.Error("woken a second time after a report:", a.Wake)
	}
	st.call("news", Call{Order: true, Text: "Take the second mover"})
	st.busy.Wait()
	st.call("stop", Call{Text: "I will ring him."})
	if a := st.call("stop", Call{Text: "I will ring him."}); !strings.Contains(a.Wake, "nothing has come since") {
		t.Error("it got new work, stands still again, and nobody wakes it:", a.Wake)
	}
}

// They are told once that it waits for them, whatever else reaches it, until they have spoken.
func TestToldOnceThatItWaits(t *testing.T) {
	st := still(t, pianoBrief, pianoLeft)
	st.call("stop", Call{Text: asks})
	st.call("news", Call{Order: true, Text: "How far are you?"})
	st.busy.Wait()
	st.write("tuner.md")
	st.call("stop", Call{Text: "I still wait for a yes to the tuner."})
	if len(st.calls) != 1 {
		t.Errorf("they were told %d times: %q", len(st.calls), st.calls)
	}
	st.call("news", Call{User: true, Text: "Yes, book him"})
	st.busy.Wait()
	st.write("tuner.md")
	st.call("stop", Call{Text: "Which key shall he bring?"})
	if len(st.calls) != 2 || st.calls[1] != "Which key shall he bring?" {
		t.Errorf("it waits for something new: %q", st.calls)
	}
}

// They have spoken or pressed stop, or somebody it launched is at work.
func TestStandsStillForAReason(t *testing.T) {
	for name, f := range map[string]func(st *calm){
		"they speak":        func(st *calm) { st.call("news", Call{User: true, Text: "Wait, which movers?"}) },
		"they pressed stop": func(st *calm) { change("claude", "s1", func(s *State) { s.Cut = true }) },
	} {
		st := still(t, pianoBrief, pianoLeft)
		time.AfterFunc(200*time.Millisecond, func() { f(st) })
		if a := st.call("stop", Call{Text: asks}); a.Wake != "" || len(st.calls) > 0 {
			t.Errorf("%s: %q %q", name, a.Wake, st.calls)
		}
		st.busy.Wait()
	}
	st := still(t, pianoBrief, pianoLeft)
	b, _ := os.ReadFile(st.path)
	st.path = strings.Replace(st.path, "record.jsonl", "s1.jsonl", 1)
	os.WriteFile(st.path, b, 0o600)
	st.child("tuner", "Find a tuner", nil)
	if a := st.call("stop", Call{Text: "Somebody looks for a tuner."}); a.Wake != "" || len(st.calls) > 0 {
		t.Error("a session that it launched is at work:", a.Wake, st.calls)
	}
}

// While the computer sleeps nobody stands still.
func TestSleepIsNoStandingStill(t *testing.T) {
	st := still(t, pianoBrief, pianoLeft)
	st.h.stop = 3 * time.Second
	var woke time.Time
	time.AfterFunc(350*time.Millisecond, func() { // half written, so the hook waits and does not get to look at the clock
		path := statePath("claude", "s1")
		b, _ := os.ReadFile(path)
		os.WriteFile(path, b[:len(b)/2], 0o600)
		time.Sleep(800 * time.Millisecond)
		os.WriteFile(path, b, 0o600)
		woke = time.Now()
	})
	st.h.notify = func(string, string) {
		if st.calls = append(st.calls, "x"); time.Since(woke) < st.h.idle {
			t.Errorf("they were told %v after the computer woke", time.Since(woke))
		}
	}
	if st.call("stop", Call{Text: asks}); len(st.calls) != 1 {
		t.Errorf("they were told %d times", len(st.calls))
	}
}

// A turn that breaks off with an error runs no hook. Whoever stood by at the stop before it notices, once until somebody gives it work again.
func TestBreaksOff(t *testing.T) {
	says := func(text string, broke bool) cxObject {
		return cxObject{"type": "assistant", "isApiErrorMessage": broke, "message": cxObject{"content": []any{cxObject{"type": "text", "text": text}}}}
	}
	for name, c := range map[string]struct {
		row   cxObject
		quiet time.Duration
		by    Call
		wakes bool
	}{
		"the line broke":       {says("API Error: Connection dropped", true), time.Hour, Call{User: true, Text: "And a tuner, please"}, true},
		"it broke just now":    {says("API Error: Connection dropped", true), -time.Hour, Call{User: true, Text: "And a tuner, please"}, false},
		"it thinks for longer": {says("I ring the tuner.", false), time.Hour, Call{User: true, Text: "And a tuner, please"}, false},
		"it was woken before":  {says("API Error: Connection dropped", true), time.Hour, Call{Text: "<task-notification> The scan is done."}, false},
	} {
		st := still(t, pianoBrief, `{"leave":true}`)
		change("claude", "s1", func(s *State) { s.hung(map[string]time.Time{"idle": time.Now()}) })
		time.AfterFunc(200*time.Millisecond, func() {
			st.call("news", c.by)
			st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": c.by.Text}})
			c.row["timestamp"] = now()
			st.line(c.row)
			at := time.Now().Add(-c.quiet)
			os.Chtimes(st.path, at, at)
		})
		a := st.call("stop", Call{Text: "The piano is upstairs."})
		if c.wakes != strings.Contains(a.Wake, "Connection dropped") || !c.wakes && a.Wake != "" {
			t.Errorf("%s: %q", name, a.Wake)
		}
		st.busy.Wait()
	}
}
