package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Something at the stop, such as /goal, sends a session back that waits for them and has nothing to do. It has to stay stopped. One that
// has work to do goes on, however often it is sent back.
func TestStaysStopped(t *testing.T) {
	left := `{"leave":true,"next":"Book it","bar":[{"must":"The hall is booked","there":"no"}]}`
	wants := `{"leave":false,"goal":{"quote":"Plan our wedding for sixty","ends_in":"The hall is booked"},"bar":[{"must":"The hall is booked","there":"no"}],"size":"work","tell_them":"You want a wedding for sixty."}`
	scan := []Job{{What: "copy of the photos"}}
	for name, c := range map[string]struct {
		says   string // the outsider, when it has stopped
		at     Call   // that stop
		then   func(st *stage)
		again  Call
		halted bool
	}{
		"it waits for them":           {left, Call{}, nil, Call{Again: true}, true},
		"nobody has sent it back":     {left, Call{}, nil, Call{}, false},
		"it is not let go":            {wants, Call{}, nil, Call{Again: true}, false},
		"nobody could look at it":     {"", Call{}, nil, Call{Again: true}, false},
		"it has gone on with it":      {left, Call{}, func(st *stage) { st.write("menu.md"); st.call("batch", Call{}) }, Call{Again: true}, false},
		"it has looked something up":  {left, Call{}, func(st *stage) { st.call("batch", Call{}) }, Call{Again: true}, false},
		"the copy is still going":     {left, Call{Running: scan}, nil, Call{Again: true, Running: scan}, true},
		"the copy is over":            {left, Call{Running: scan}, nil, Call{Again: true}, false},
		"they have said something":    {left, Call{}, func(st *stage) { st.delay = time.Second; st.call("news", Call{User: true, Text: "Take the barn"}) }, Call{Again: true}, false},
		"another session has written": {left, Call{}, func(st *stage) { st.delay = time.Second; st.call("news", Call{Order: true, Text: "The barn is free"}) }, Call{Again: true}, false},
		"what is known is unreadable": {left, Call{}, func(st *stage) { os.WriteFile(statePath("claude", "s1"), []byte("{"), 0o600) }, Call{Again: true}, false},
	} {
		st := onStage(t)
		st.reply.Store(wants)
		st.call("news", Call{User: true, Text: "Plan our wedding for sixty"})
		st.busy.Wait()
		st.write("guests.md")
		st.call("batch", Call{})
		st.reply.Store(c.says)
		stop := func(more Call) bool {
			more.Event, more.Session, more.Dir, more.Record, more.Text = "stop", "s1", st.root, st.path, "May I book the hall?"
			return halts(st.h, more)
		}
		if stop(c.at) {
			t.Errorf("%s: halted at its first stop", name)
		}
		c.at.Text = "May I book the hall?"
		st.call("stop", c.at)
		if c.then != nil {
			c.then(st)
		}
		if stop(c.again) != c.halted {
			t.Errorf("%s: halted: %v", name, !c.halted)
		}
		st.busy.Wait()
	}
}

// Sent back, it does something, and is let go again: that round goes on, and the next one, in which it does nothing, ends it.
func TestStaysStoppedAfterWork(t *testing.T) {
	st := onStage(t)
	st.call("news", Call{User: true, Text: "How far is the harbour?"})
	st.busy.Wait()
	var got []bool
	for _, looks := range []bool{false, true, false, false} {
		if looks {
			st.call("batch", Call{})
		}
		got = append(got, halts(st.h, Call{Event: "stop", Session: "s1", Dir: st.root, Record: st.path, Text: "Four miles.", Again: len(got) > 0}))
		st.call("stop", Call{Text: "Four miles."})
	}
	if got[0] || got[1] || !got[2] || !got[3] {
		t.Error("halted at its stops:", got)
	}
}

// When its state can not be written down nobody knows whether it did something, and it goes on, soon.
func TestStateIsHeld(t *testing.T) {
	st := onStage(t)
	st.call("news", Call{User: true, Text: "How far is the harbour?"})
	st.busy.Wait()
	// Both hooks run at the first stop. The next call repeats that same turn.
	if halts(st.h, Call{Event: "stop", Session: "s1", Dir: st.root, Record: st.path, Text: "Four miles."}) {
		t.Fatal("first stop halted")
	}
	st.call("stop", Call{Text: "Four miles."})
	old := patience
	patience = 100 * time.Millisecond
	defer func() { patience = old }()
	c := Call{Event: "stop", Session: "s1", Dir: st.root, Record: st.path, Text: "Four miles.", Again: true}
	hold(statePath("claude", "s1"), func(*os.File) error {
		if halts(st.h, c) {
			t.Error("halted")
		}
		return nil
	})
	if !halts(st.h, c) {
		t.Error("it is not halted anyway, so this shows nothing")
	}
}

// The host waits for one of the two hooks at a stop and not for the other. Codex has none of this.
func TestHookForTheStop(t *testing.T) {
	var file struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Args        []string
				Timeout     int
				AsyncRewake bool
			}
		}
	}
	b, _ := os.ReadFile("hooks/hooks.json")
	json.Unmarshal(b, &file)
	waits := 0
	for _, h := range file.Hooks["Stop"][0].Hooks {
		if at := strings.Join(h.Args, " "); (at == "hook claude stop") != !h.AsyncRewake || !h.AsyncRewake && h.Timeout > 10 {
			t.Error("not as it should be:", h)
		} else if !h.AsyncRewake {
			waits++
		}
	}
	if waits != 1 {
		t.Error("the host waits for", waits, "of our hooks")
	}
	st := onStage(t)
	st.call("news", Call{User: true, Text: "How far is the harbour?"})
	st.busy.Wait()
	for _, again := range []bool{false, true} {
		in, _ := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": "s1", "transcript_path": st.path, "cwd": st.root, "last_assistant_message": "Four miles.", "stop_hook_active": again})
		t.Setenv("CLAUDE_CODE_ENTRYPOINT", "claude-desktop")
		out, errs, code := called("claude", in, "stop")
		var said struct{ Continue *bool }
		json.Unmarshal(out, &said)
		if (said.Continue != nil && !*said.Continue) != again || errs != "" || code != 0 || !again && len(out) > 0 {
			t.Errorf("sent back: %v, it answers %q %q %d", again, out, errs, code)
		}
	}
}
