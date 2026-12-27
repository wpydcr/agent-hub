package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// child puts down a session that the one on stage has launched. f says how it is doing.
func (st *stage) child(id, about string, f func(*State)) string {
	file := filepath.Join(st.root, id+".jsonl")
	os.WriteFile(file, nil, 0o600)
	change("claude", id, func(s *State) {
		s.Up, s.Record, s.Began, s.Active, s.Looked, s.N, s.Brief = st.path, file, time.Now(), time.Now(), time.Now(), 1, Brief{Want: about}
		if f != nil {
			f(s)
		}
		if s.ID != "" {
			os.Chtimes(file, s.Active, s.Active)
		}
	})
	return file
}

// leads is a session whose record is named after it, so that the others can say that it launched them.
func leads(t *testing.T, codexApp bool) *stage {
	st := onStage(t)
	if codexApp {
		st = onCodex(t)
		t.Setenv("CODEX_HOME", t.TempDir())
	}
	st.path = filepath.Join(st.root, "s1.jsonl")
	if codexApp {
		os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"id":"s1","originator":"Codex Desktop"}}`+"\n"), 0o600)
	}
	return st
}

// Claude Code: the app tells of a session that stops once none is at work any more. Whoever hangs, breaks off or stops beside others is
// told of by the hook that stands by, once. What is fine, what the user has in hand and what waits for something of its own is not.
func TestNobodySpeaks(t *testing.T) {
	old := hangs
	hangs = 400 * time.Millisecond
	defer func() { hangs = old }()
	for name, c := range map[string]struct {
		f    func(*State) // while the other one waits
		says string
	}{
		"hangs over the wedding cake": {func(s *State) {}, "no sign of it"},
		"stops beside another":        {func(s *State) { s.Ended = time.Now() }, "stopped"},
		"the user has stopped it":     {func(s *State) { s.Ended, s.Cut = time.Now(), true }, ""},
		"the user spoke, and it hung": {func(s *State) { s.Said = []Words{{time.Now(), "Three tiers"}} }, "no sign of it"},
		"the user talks to it": {func(s *State) { // until the other one waits no longer
			s.Said, s.Ended, s.Active = []Words{{time.Now(), "Three tiers"}}, time.Now(), time.Now().Add(2*time.Second)
		}, ""},
		"waits for the oven": {func(s *State) { s.Ended, s.Open = time.Now(), []string{"bake --slow"} }, ""},
	} {
		st := leads(t, false)
		st.h.stop = 1500 * time.Millisecond
		st.child("cake", "The wedding cake", nil)
		time.AfterFunc(100*time.Millisecond, func() { change("claude", "cake", c.f) })
		a := st.call("stop", Call{Text: "They are at it."})
		if (c.says == "") != (a.Wake == "") || !strings.Contains(a.Wake, c.says) || c.says != "" && !strings.Contains(a.Wake, "The wedding cake") {
			t.Errorf("%s: %q", name, a.Wake)
		}
		if c.says == "no sign of it" {
			if a := st.call("stop", Call{Text: "I have looked."}); a.Wake != "" {
				t.Errorf("%s: told twice: %q", name, a.Wake)
			}
		}
	}
	// One in the middle of a long command is fine too.
	st := leads(t, false)
	st.h.stop = 1500 * time.Millisecond
	os.WriteFile(st.child("kiln", "Forty glazed bowls", nil), []byte(`{"type":"user","message":{"content":"Fire the bowls"}}`+"\n"+`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"fire-kiln --hours 9"}}]}}`+"\n"), 0o600)
	if a := st.call("stop", Call{Text: "The kiln is on."}); a.Wake != "" {
		t.Error("it waits for a command, and somebody is woken:", a.Wake)
	}
	// One that keeps writing is fine, however long it takes.
	st = leads(t, false)
	st.h.stop = 1500 * time.Millisecond
	file := st.child("tiles", "New tiles for the kitchen", nil)
	stop, over := make(chan bool), make(chan bool)
	go func() {
		defer close(over)
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				os.WriteFile(file, []byte(now()+"\n"), 0o600)
			}
		}
	}()
	if a := st.call("stop", Call{Text: "The tiler is at it."}); a.Wake != "" {
		t.Error("all is well, and it is woken:", a.Wake)
	}
	close(stop)
	<-over
	// Nobody of its own is out: it does not stand by.
	st = leads(t, false)
	began := time.Now()
	if a := st.call("stop", Call{Text: "Done."}); a.Wake != "" || time.Since(began) > time.Second {
		t.Error("it stands by for nobody:", a.Wake, time.Since(began))
	}
}

// Claude Code: the computer sleeps while the hook stands by. Whoever goes on after that is fine, whoever does not is told of, but not
// before it has had the whole time again.
func TestSleepIsNoSilence(t *testing.T) {
	old := hangs
	hangs = 600 * time.Millisecond
	defer func() { hangs = old }()
	for about, dead := range map[string]bool{"The wedding cake": false, "Forty glazed bowls": true} {
		st := leads(t, false)
		st.h.stop = 2500 * time.Millisecond
		file := st.child("other", about, nil)
		var woke time.Time
		stop, over := make(chan bool), make(chan bool)
		go func() {
			defer close(over)
			time.Sleep(hangs / 4)
			hold(statePath("claude", "s1"), func(*os.File) error { time.Sleep(2 * hangs); woke = time.Now(); return nil }) // the hook gets no further
			for !dead {
				select {
				case <-stop:
					return
				case <-time.After(hangs / 6):
					os.WriteFile(file, []byte(now()+"\n"), 0o600)
				}
			}
		}()
		a := st.call("stop", Call{Text: "They are at it."})
		told := time.Now()
		close(stop)
		<-over
		if dead != strings.Contains(a.Wake, about) || dead && told.Sub(woke) < hangs {
			t.Errorf("%s, dead %v, %v after the computer woke: %q", about, dead, told.Sub(woke), a.Wake)
		}
	}
}

// Codex: nobody stands by, but the timer rings every hour. When the record of the session has a longer gap than that, the computer was
// asleep, and whoever fell silent then is told of at the next ring.
func TestRingsAfterSleep(t *testing.T) {
	for name, c := range map[string]struct {
		lines  []time.Duration // how long ago the session that launched it wrote something
		silent time.Duration
		told   bool
	}{
		"it has just woken":             {[]time.Duration{8 * time.Hour}, 8*time.Hour - time.Minute, false},
		"it woke an hour ago":           {[]time.Duration{9 * time.Hour, time.Hour}, 9*time.Hour - time.Minute, true},
		"it did not sleep":              {[]time.Duration{2 * time.Hour, time.Hour}, 50 * time.Minute, true},
		"they set it to every other":    {[]time.Duration{4 * time.Hour, 2 * time.Hour}, 4*time.Hour - time.Minute, true},
		"it slept, and one had stopped": {[]time.Duration{8 * time.Hour}, 0, true},
	} {
		st := leads(t, true)
		for _, ago := range c.lines {
			st.line(cxObject{"type": "response_item", "timestamp": time.Now().Add(-ago).UTC().Format(time.RFC3339Nano), "payload": cxObject{"type": "message", "role": "assistant", "content": []any{cxObject{"type": "output_text", "text": "DONT_NOTIFY"}}}})
		}
		change("claude", "s1", func(s *State) { s.Ended = time.Now().Add(-time.Hour) })
		st.child("survey", "What the guests eat", func(s *State) {
			if s.Active = time.Now().Add(-c.silent); c.silent == 0 {
				s.Active = time.Now().Add(-7 * time.Hour)
				s.Ended = s.Active
			}
			s.Looked = s.Active
		})
		if w := st.ring(); c.told != strings.Contains(w, "What the guests eat") || !c.told && w != "" {
			t.Errorf("%s: %q", name, w)
		}
	}
}

// Whoever waits for a call writes nothing, and that is no sign that it is stuck. It is one when the result has come and nothing follows,
// when the call is left over from a turn that broke off, and when it has been out for longer than any has ever taken.
func TestWaitsForCall(t *testing.T) {
	cc := func(kind, block string) string {
		return `{"type":"` + kind + `","timestamp":"` + now() + `","message":{"content":[` + block + `]}}` + "\n"
	}
	cx := func(kind, payload string) string {
		return `{"timestamp":"` + now() + `","type":"` + kind + `","payload":{"type":` + payload + `}}` + "\n"
	}
	rows := map[string]map[string]string{
		"claude": {
			"begins":     cc("user", `{"type":"text","text":"Weigh the flour"}`),
			"call":       cc("assistant", `{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"scales --all"}}`),
			"other":      cc("assistant", `{"type":"tool_use","id":"c2","name":"Read","input":{"file_path":"list.md"}}`),
			"back":       cc("user", `{"type":"tool_result","tool_use_id":"c1","content":"40 kg"}`),
			"other back": cc("user", `{"type":"tool_result","tool_use_id":"c2","content":"rye, wheat"}`),
		},
		"codex": {
			"begins":     cx("event_msg", `"task_started","turn_id":"t2"`),
			"call":       cx("response_item", `"custom_tool_call","call_id":"c1","name":"exec","input":"count the pews"`),
			"other":      cx("response_item", `"function_call","name":"wait","arguments":"{}","call_id":"c2"`),
			"back":       cx("response_item", `"custom_tool_call_output","call_id":"c1","output":"32"`),
			"other back": cx("response_item", `"function_call_output","call_id":"c2","output":"done"`),
		},
	}
	for host, row := range rows {
		for _, c := range []struct {
			rows  string
			since time.Duration
			waits bool
		}{
			{"begins,call", time.Hour, true},
			{"begins,call,other,other back", time.Hour, true},
			{"begins,call,back", time.Hour, false},
			{"begins,call,other,back,other back", time.Hour, false},
			{"begins,call,begins", time.Hour, false},
			{"begins", time.Hour, false},
			{"begins,call", callMax + time.Hour, false},
		} {
			file, text := filepath.Join(t.TempDir(), "r.jsonl"), ""
			for _, r := range strings.Split(c.rows, ",") {
				text += row[r]
			}
			at := time.Now().Add(-c.since)
			os.WriteFile(file, []byte(text), 0o600)
			os.Chtimes(file, at, at)
			quiet, how := State{Host: host, ID: "1", Record: file, Began: at, Active: at, Brief: Brief{Want: "The harvest supper"}}.stands(3)
			if quiet.IsZero() != c.waits || strings.Contains(how, "no sign of it") == c.waits {
				t.Errorf("%s, %s, silent for %v: %s", host, c.rows, c.since, how)
			}
		}
	}
}

func setTimer(t *testing.T, id, status, prompt string) {
	dir := filepath.Join(os.Getenv("CODEX_HOME"), "automations", "a1")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "automation.toml"), fmt.Appendf(nil, "version = 1\nkind = \"heartbeat\"\nprompt = %q\nstatus = %q\nrrule = \"FREQ=MINUTELY;INTERVAL=60\"\ntarget_thread_id = %q\n", prompt, status, id), 0o600)
}

// Codex: only a timer gets it going again. A session does not stop while others are out without one: it is sent back once, and again
// when it has launched more.
func TestStopsWithoutTimer(t *testing.T) {
	st := leads(t, true)
	stop := func() string { return st.call("stop", Call{Text: "The others are at it."}).Wake }
	if w := stop(); w != "" {
		t.Error("it has launched nobody:", w)
	}
	st.child("survey", "What the guests eat", nil)
	if w := stop(); !strings.Contains(w, "`automation_update`") || !strings.Contains(w, forThem) || !strings.Contains(w, "60 minutes") {
		t.Fatal("nothing would get it going again:", w)
	}
	if w := stop(); w != "" {
		t.Error("told twice:", w)
	}
	st.child("hall", "A hall for eighty", nil)
	for _, bad := range [][3]string{{"s1", "PAUSED", forThem}, {"s2", "ACTIVE", forThem}, {"s1", "ACTIVE", "Water the plants"}} {
		change("claude", "s1", func(s *State) { s.Hung = nil })
		if setTimer(t, bad[0], bad[1], bad[2]); stop() == "" {
			t.Error("that is no timer for it:", bad)
		}
	}
	change("claude", "s1", func(s *State) { s.Hung = nil })
	setTimer(t, "s1", "ACTIVE", forThem)
	if w := stop(); w != "" {
		t.Error("it has one:", w)
	}
	setTimer(t, "s1", "PAUSED", forThem)
	os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"id":"s1","originator":"codex_exec"}}`+"\n"), 0o600)
	if w := stop(); w != "" {
		t.Error("there are no timers in a terminal:", w)
	}
	st = leads(t, true)
	st.child("survey", "What the guests eat", nil)
	st.call("interrupt", Call{})
	if w := stop(); w != "" {
		t.Error("they have pressed stop:", w)
	}
}

func (st *stage) ring() string {
	st.put("automation_run", "<heartbeat>\n  <automation_id>a1</automation_id>\n  <current_time_iso>2031-04-05T06:00:00Z</current_time_iso>\n  <instructions>\n"+forThem+"\n  </instructions>\n</heartbeat>\n")
	return st.call("stop", Call{Text: "DONT_NOTIFY"}).Wake
}

// The timer rings. All is well: not a word, and nobody is asked. One has died without a word: it hears that once. All have reported: the
// timer goes.
func TestTimerRings(t *testing.T) {
	st := leads(t, true)
	st.reply.Store(goalBrief("Open the bakery", "Open the bakery"))
	st.call("news", Call{User: true, Text: "Open the bakery"})
	st.write("plan.md")
	st.busy.Wait() // The opening look is separate from the timer.
	setTimer(t, "s1", "ACTIVE", forThem)
	st.child("oven", "An oven that fits", nil)
	st.child("rent", "The lease of the shop", nil)
	st.later(time.Hour)
	st.calls.Store(0)
	if st.ring(); st.calls.Load() != 1 {
		t.Error("the timer rang while it was at work for them, and nobody looks at what it says:", st.calls.Load())
	}
	st.reply.Store(`{"leave": true}`)
	st.call("stop", Call{Text: "The oven is asked for."})
	st.calls.Store(0)
	for range 3 {
		if w := st.ring(); w != "" || st.calls.Load() != 0 {
			t.Fatalf("all is well, and it hears %q; %d looks", w, st.calls.Load())
		}
	}
	st.child("oven", "An oven that fits", func(s *State) { s.Active, s.Looked = time.Now().Add(-time.Hour), time.Now().Add(-time.Hour) })
	if w := st.ring(); !strings.Contains(w, "An oven that fits") || !strings.Contains(w, "no sign of it") || strings.Contains(w, "The lease") || strings.Contains(w, "delete the timer") {
		t.Fatal("one has died, and it hears:", w)
	}
	if w := st.ring(); w != "" {
		t.Error("told twice:", w)
	}
	done := func(s *State) {
		s.Began, s.Active, s.Ended = time.Now().Add(-time.Hour), time.Now().Add(-50*time.Minute), time.Now().Add(-50*time.Minute)
	}
	st.child("rent", "The lease of the shop", done)
	if w := st.ring(); !strings.Contains(w, "The lease of the shop") || !strings.Contains(w, "delete the timer") {
		t.Error("one has stopped and told nobody:", w)
	}
	change("claude", "s1", func(s *State) { s.Hung = nil })
	st.child("oven", "An oven that fits", done)
	for _, from := range []string{"rent", "oven"} {
		st.put("send_message_to_thread", "<codex_delegation>\n  <source_thread_id>"+from+"</source_thread_id>\n  <input>It is there</input>\n</codex_delegation>")
	}
	st.write("plan.md")
	st.write("plan.md")
	st.call("stop", Call{Text: "Both are there."})
	if w := st.ring(); !strings.Contains(w, "delete the timer") || strings.Contains(w, "The lease") {
		t.Error("all have reported:", w)
	}
}

// Codex: they have spoken in one that it launched. While that one works, and as long as they may still be answering it, the timer stays and
// nobody steps in. Once it has died or stopped and they have gone, the one that launched it hears that, once, and only then the timer goes.
func TestTheySpokeInIt(t *testing.T) {
	for name, c := range map[string]struct {
		said, active, ended time.Duration // how long ago; ended 0: it has not stopped
		cut, told, gone     bool
	}{
		"it bakes on by itself":           {said: 105 * time.Minute, active: time.Minute},
		"they are talking":                {said: 5 * time.Minute, active: 3 * time.Minute, ended: 3 * time.Minute},
		"it has died":                     {said: 105 * time.Minute, active: 50 * time.Minute, told: true, gone: true},
		"it stopped, and they are gone":   {said: 105 * time.Minute, active: 20 * time.Minute, ended: 20 * time.Minute, told: true, gone: true},
		"they have just pressed stop":     {said: 9 * time.Minute, active: time.Minute, ended: time.Minute, cut: true},
		"they pressed stop, and are gone": {said: 105 * time.Minute, active: 50 * time.Minute, ended: 50 * time.Minute, cut: true, gone: true},
	} {
		st := leads(t, true)
		change("claude", "s1", func(s *State) { s.Ended = time.Now().Add(-time.Hour) })
		st.child("cake", "The wedding cake", func(s *State) {
			s.Began = time.Now().Add(-c.said)
			s.Said, s.Active, s.Looked, s.Cut = []Words{{s.Began, "Three tiers, and bake it now"}}, time.Now().Add(-c.active), time.Now().Add(-c.active), c.cut
			if c.ended > 0 {
				s.Ended = time.Now().Add(-c.ended)
			}
		})
		w := st.ring()
		if c.told != strings.Contains(w, "The wedding cake") || c.gone != strings.Contains(w, "delete the timer") || !c.told && !c.gone && w != "" {
			t.Errorf("%s: %q", name, w)
		}
		if w := st.ring(); strings.Contains(w, "The wedding cake") {
			t.Errorf("%s: told twice: %q", name, w)
		}
	}
}

// Codex: what a session says when it stops reaches nobody who has launched it. It writes to that one before it stops, once for each letter.
func TestReportsBack(t *testing.T) {
	sends := func(st *stage) {
		st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call", "name": "send_message_to_thread", "call_id": fmt.Sprint("m", time.Now().UnixNano()), "arguments": `{"threadId":"head-chef","prompt":"The soup is ready"}`}})
	}
	stop := func(st *stage) string { return st.call("stop", Call{Text: "The soup is ready."}).Wake }
	for _, task := range []string{"Cook the soup for the fair", "Count the chairs in the church"} {
		st := leads(t, true)
		st.letter(task)
		st.ran("look around", "all there")
		if w := stop(st); !strings.Contains(w, "`send_message_to_thread`") {
			t.Error("nobody hears of it:", w)
		}
		if w := stop(st); w != "" {
			t.Error("told twice:", w)
		}
		st.letter("And how many are cracked?")
		if stop(st) == "" {
			t.Error("another letter, and no answer")
		}
		st.letter("Thank you. One more look, please")
		if sends(st); stop(st) != "" {
			t.Error("it has written")
		}
		st.letter("Go on")
		st.timer()
		if w := stop(st); w != "" {
			t.Error("a timer of its own has rung, and that is nothing to tell:", w)
		}
	}
	st := leads(t, true)
	st.letter("Cook the soup for the fair")
	st.typed("What is in it?")
	if w := stop(st); strings.Contains(w, "sees nothing of your reply") {
		t.Error("they talk to it themselves:", w)
	}
	st = leads(t, true)
	st.typed("Cook the soup for the fair")
	if w := stop(st); w != "" {
		t.Error("nobody has launched it:", w)
	}
	st = leads(t, true)
	st.letter("Cook the soup for the fair")
	st.ran("look around", "all there")
	st.h.leaves = func(string) func() bool { return func() bool { return true } }
	if w := stop(st); w != "" {
		t.Error("they have put it away while it stopped:", w)
	}
}
