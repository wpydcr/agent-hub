package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// These hold down the one rule that keeps the program from setting itself off: only somebody who gives work pays for looks.

func (st *stage) asks() int { st.busy.Wait(); return int(st.calls.Load()) }

func (st *stage) stop(text string) Answer { return st.call("stop", Call{Text: text}) }

// busyFor says how long it has been at it since somebody looked.
func (st *stage) busyFor(d time.Duration) {
	st.write("before.txt") // what they last said is read at an action, and the time counts from there
	change("claude", "s1", func(s *State) { s.Busy = d })
}

// What a session does because it was sent back must not get it looked at again, however often it stops.
func TestOwnDoingsBuyNoLook(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Plan the garden party. The guest list goes into guests.txt.")
		st.reply.Store(lacks("The guest list goes into guests.txt.", "There is no guest list.", "Write it."))
		st.write("menu.txt")
		if a := st.stop("The menu is done."); !strings.Contains(a.Wake, "no guest list") {
			t.Fatalf("not sent back: %+v", a)
		}
		for i := range 6 {
			st.call("before", Call{Tool: "Read", Input: map[string]any{"file_path": filepath.Join(st.root, "menu.txt")}})
			st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "text", "text": fmt.Sprint("Read it again ", i)}}}})
			if a := st.stop("I read it again."); a.Wake != "" {
				t.Fatalf("stop %d: sent back once more: %s", i, a.Wake)
			}
		}
		if n := st.asks(); n != 1 {
			t.Errorf("asked %d times about one message", n)
		}
		st.types("And the music?")
		st.write("music.txt")
		st.stop("Here is the music.")
		if n := st.asks(); n != 2 {
			t.Errorf("they spoke again and nobody looked: %d", n)
		}
	})
}

// The longer it goes on about one message, the more it needs somebody to look: the pace stays. Only what it did is news, not the time.
func TestLooksKeepTheirPace(t *testing.T) {
	st := onStage(t)
	st.types("Translate the cookbook")
	want := lookFirst
	for i := range 8 {
		st.busyFor(want - 10*time.Second)
		st.write("a.txt")
		if n := st.asks(); n != i {
			t.Fatalf("look %d came before %v of work", i, want)
		}
		st.busyFor(want + time.Second)
		st.write("b.txt")
		if n := st.asks(); n != i+1 {
			t.Fatalf("no look %d after %v of work", i, want)
		}
		want = lookAgain
	}
	change("claude", "s1", func(s *State) { s.Busy = 5 * lookAgain })
	st.call("before", Call{Tool: "Read", Input: map[string]any{"file_path": filepath.Join(st.root, "b.txt")}})
	if n := st.asks(); n != 8 {
		t.Errorf("it did nothing since the last look, and somebody looked again: %d", n)
	}
	st.types("Leave out the desserts")
	st.busyFor(lookFirst + time.Second)
	st.write("c.txt")
	if n := st.asks(); n != 9 {
		t.Errorf("a new word of theirs is looked at soon: %d", n)
	}
	began := strings.Count(logged(), "s1 work:")
	st.call("interrupt", Call{})
	st.busyFor(lookAgain + time.Second)
	st.write("d.txt")
	st.busy.Wait()
	if n := st.asks(); n != 9 || strings.Count(logged(), "s1 work:") != began {
		t.Errorf("they had stopped it, and somebody looked: %d\n%s", n, logged())
	}
}

func TestHooksAtOnceAskOnce(t *testing.T) {
	st := onStage(t)
	st.types("Sort the photographs by year")
	st.busyFor(time.Hour)
	all := func(f func()) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f()
			}()
		}
		wg.Wait()
	}
	all(func() { st.write("a.txt") })
	if n := st.asks(); n != 1 {
		t.Errorf("%d looks at once", n)
	}
	st.delay = 100 * time.Millisecond
	all(func() { st.stop("Sorted.") })
	if n := st.asks(); n != 2 {
		t.Errorf("%d looks at one stop", n-1)
	}
}

func TestFailedLookCounts(t *testing.T) {
	st := onStage(t)
	st.types("Book the ferry")
	st.reply.Store("")
	st.busyFor(lookFirst + time.Second)
	st.write("a.txt")
	st.asks()
	st.write("b.txt")
	for range 3 {
		if a := st.stop("Booked."); a.Wake != "" {
			t.Errorf("sent back without a verdict: %s", a.Wake)
		}
	}
	if n := st.asks(); n != 2 {
		t.Errorf("asked %d times, one look at work and one at the stop were due", n)
	}
}

// Only what it did since it was sent back can send it back again. Neither stopping again nor reading nor a word that asks for nothing
// new does. But the span stays the same: whoever goes on round after round has something new to show each time. What it was sent back
// for before stands there, so that it is not kept at the same thing for nothing.
func TestSentBackAgainOnlyAfterMoreWork(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Repair the pump and write down what was wrong")
		st.reply.Store(lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down."))
		st.write("pump.txt")
		if st.stop("It runs.").Wake == "" {
			t.Fatal("not sent back")
		}
		since := func(d time.Duration) { // it has changed something that long after the last look at a stop, and nobody looked meanwhile
			change(st.h.name, "s1", func(s *State) { s.Ended, s.Active, s.Since, s.Busy = time.Time{}, time.Now().Add(-d), 0, -2*lookAgain })
			st.write("pump.txt")
		}
		for i := range 7 {
			n := st.asks()
			since(lookFirst - 5*time.Second)
			if a := st.stop("It runs well."); a.Wake != "" || st.asks() != n {
				t.Fatalf("back %d came too early: %+v", i+2, a)
			}
			if b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt")); !strings.Contains(string(b), "not looked at") {
				t.Fatal("it did something and stopped, nobody looked, and nothing says so")
			}
			since(lookFirst + time.Second)
			if i%2 == 0 { // which of their words the reviewer quotes makes no difference
				st.reply.Store(lacks("Repair the pump", "The pump drips.", "Mend it."))
			} else {
				st.reply.Store(lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down."))
			}
			if a := st.stop("It runs better."); a.Wake == "" || st.asks() != n+1 {
				t.Fatalf("it went on and stopped without it, and nobody sent it back a time %d", i+2)
			}
			if before := section(st.asked.Load().(string), "What it was sent back for"); !strings.Contains(before, "Nothing says what was wrong.") || i > 0 && !strings.Contains(before, "The pump drips.") {
				t.Fatalf("whoever looks does not learn what it was sent back for: %q", before)
			}
		}
		n := st.asks()
		st.ran("cat pump.txt", "It runs better.")
		change(st.h.name, "s1", func(s *State) { s.Since, s.Acted, s.Busy = 2*time.Hour, s.Looked.Add(-time.Hour), 0 })
		if a := st.stop("I read it for two hours."); a.Wake != "" || st.asks() != n {
			t.Errorf("reading alone brought another look: %+v", a)
		}
		st.types("Now paint it")
		since(4 * time.Minute)
		if st.stop("Painted."); strings.Contains(st.asked.Load().(string), "What it was sent back for") {
			t.Error("they spoke, and what was missing before still counts")
		}
	})
}

// They write again, the session only answers, and what they asked for before is still not there. Whether that counts is for whoever has
// looked to say. What it did since an earlier look says nothing about it: that one may have let it go, and it had seconds to answer in.
func TestTheirNextWordCanSendItBackForAnEarlierOne(t *testing.T) {
	missing := lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down.")
	for name, before := range map[string][]string{"sent back": {missing}, "sent back, then let go": {missing, letGo}} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.types("Repair the pump and write down what was wrong")
				for _, reply := range before {
					change(st.h.name, "s1", func(s *State) { s.Ended, s.Active, s.Since = time.Time{}, time.Now().Add(-lookFirst-time.Second), 0 })
					st.write("pump.txt")
					st.reply.Store(reply)
					if a := st.stop("It runs."); (a.Wake != "") != (reply == missing) {
						t.Fatalf("this is not the case to try: %+v", a)
					}
				}
				for _, word := range []string{"What are you doing?", "Is that the old pump?"} {
					st.types(word)
					st.reply.Store(missing)
					if a := st.stop("I got lost. Nobody knows yet what was wrong."); !strings.Contains(a.Wake, "Write it down.") {
						t.Errorf("%s: whoever looked said that it has to go on, and it was let go: %+v", word, a)
					}
					n := st.asks()
					if a := st.stop("I got lost."); a.Wake != "" || st.asks() != n {
						t.Errorf("%s: it did nothing about it and was asked for it twice", word)
					}
					st.types(word + " Tell me.")
					st.reply.Store(letGo)
					if a := st.stop("The new one."); a.Wake != "" {
						t.Errorf("nothing was missing by whoever looked, and it was sent back: %s", a.Wake)
					}
				}
			})
		})
	}
}

// Once all is there a few seconds of work bring no other look. Three minutes do. When nobody could look, that stop counts for nothing.
func TestShortWorkBringsNoLookAtTheStop(t *testing.T) {
	for reply, looks := range map[string][]int{letGo: {1, 1, 2, 2, 2, 3}, "": {1, 1, 2, 3, 4, 5}} {
		t.Run(reply, func(t *testing.T) {
			st := onStage(t)
			st.types("Repair the pump and write down what was wrong")
			st.reply.Store(lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down."))
			st.write("pump.txt")
			st.stop("It runs.")
			st.reply.Store(reply)
			for i, want := range looks {
				st.write("notes.txt")
				change("claude", "s1", func(s *State) { s.Since, s.Busy = s.Since+70*time.Second, 0 })
				st.stop("The seal was worn. It is in notes.txt.")
				if n := st.asks(); n != want {
					t.Errorf("%d times 70 seconds on: %d looks and not %d", i+1, n, want)
				}
			}
		})
	}
}

// One that stops again and again is also asked where its work leads: a stop only shows what is missing.
func TestStopsDoNotPutOffTheLookAtWork(t *testing.T) {
	st := onStage(t)
	st.types("Make the garden gate close by itself")
	st.reply.Store(lacks("close by itself", "It stays open.", "Mend it."))
	for i := range 3 {
		st.write("gate.txt")
		change("claude", "s1", func(s *State) { s.Since, s.Busy = lookAgain+time.Second, s.Busy+61*time.Second })
		if a := st.stop("It nearly closes."); a.Wake == "" {
			t.Fatalf("stop %d: not sent back", i)
		}
	}
	n := st.asks()
	st.write("gate.txt")
	if got := st.asks(); got != n+1 {
		t.Errorf("three minutes of work and %d looks at it", got-n)
	}
}

func TestVerdictNeedsTheirWords(t *testing.T) {
	st := onStage(t)
	st.types("Draw a map of the island")
	st.reply.Store(lacks("Draw it in three colours", "There is one colour.", "Add two."))
	st.write("map.txt")
	if a := st.stop("Drawn."); a.Wake != "" {
		t.Errorf("sent back for something they never said: %s", a.Wake)
	}
}

// A verdict on a stop that is over reaches nobody.
func TestLateVerdictIsDropped(t *testing.T) {
	for name, then := range map[string]func(*stage){
		"they spoke":    func(st *stage) { st.types("Never mind the shed") },
		"interrupted":   func(st *stage) { st.call("interrupt", Call{}) },
		"it went on":    func(st *stage) { st.write("more.txt") },
		"nothing moved": func(*stage) {},
	} {
		t.Run(name, func(t *testing.T) {
			st := onStage(t)
			st.types("Paint the shed")
			st.write("shed.txt")
			ask := st.h.ask
			h := st.h
			h.ask = func(ctx context.Context, s State, a, b, c, d string) (string, error) {
				then(st)
				return ask(ctx, s, a, b, c, d)
			}
			st.reply.Store(lacks("Paint the shed", "It is not painted.", "Paint it."))
			a := gate(h, Call{Event: "stop", Session: "s1", Dir: st.root, Record: st.path, Text: "Half done."})
			if got, want := a.Wake != "", name == "nothing moved"; got != want {
				t.Errorf("sent back: %v", got)
			}
			if name != "nothing moved" && len(st.state().Gaps) != 0 {
				t.Error("it counts as told and nobody was")
			}
		})
	}
}

func TestAdviceComesOnceAndNotTooLate(t *testing.T) {
	st := onStage(t)
	st.types("Move the clinic")
	st.course.Store(lostSight)
	st.write("first.txt")
	st.works("a.txt")
	st.asks()
	if a := st.write("b.txt"); !strings.Contains(a.Tell, "lease is still not signed") {
		t.Fatalf("not told: %q", a.Tell)
	}
	if a := st.write("c.txt"); a.Tell != "" {
		t.Errorf("told twice: %q", a.Tell)
	}
	st.course.Store(strings.Replace(lostSight, "still not signed", "lost", 1))
	st.works("d.txt")
	st.asks()
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "The sign is what I want first"}}) // typed while it works: no hook tells of it
	if a := st.write("e.txt"); strings.Contains(a.Tell, "lease") {
		t.Errorf("advice from before they spoke: %q", a.Tell)
	}
}

func TestTalkIsNotLookedAt(t *testing.T) {
	st := onStage(t)
	st.types("What is a good name for a goat?")
	st.stop("Clover.")
	if n := st.asks(); n != 0 {
		t.Errorf("asked %d times about an answer that took no work", n)
	}
}

func TestSessionGetsLittleToRead(t *testing.T) {
	st := onStage(t)
	st.types("Move the clinic")
	st.write("first.txt")
	long := strings.Repeat("The lease has to be signed by the owner. ", 400)
	change("claude", "s1", func(s *State) { s.Advice, s.Left = long, []string{long, long} })
	if n := len([]rune(st.write("a.txt").Tell)); n == 0 || n > tellMax+1 {
		t.Errorf("%d characters at once", n)
	}
	st.reply.Store(lacks("Move the clinic", long, long))
	if a := st.stop("Moved."); a.Wake == "" || len([]rune(a.Wake)) > tellMax+1 {
		t.Errorf("%d characters to send it back", len([]rune(a.Wake)))
	}
}

// Opened again it still has the map. Only when its memory was cut down does it get it again.
func TestMapComesOnce(t *testing.T) {
	st := onStage(t)
	if a := st.call("start", Call{}); a.Tell != "" {
		t.Errorf("there is no map and it reads: %q", a.Tell)
	}
	if _, err := editTree(st.root, "claude/x", []Op{{Do: "add", ID: "A", Name: "The clinic", Why: "It has to move"}}); err != nil {
		t.Fatal(err)
	}
	change("claude", "s1", func(s *State) { s.Maps = nil })
	first := st.call("start", Call{}).Tell
	if !strings.Contains(first, "The clinic") {
		t.Fatalf("no map: %q", first)
	}
	if again := st.call("start", Call{}).Tell; again != "" {
		t.Errorf("the map again: %q", again)
	}
	if cut := st.call("start", Call{Fresh: true}).Tell; cut != first {
		t.Errorf("its memory was cut down and it got %q", cut)
	}
}

// Letters of others give no work. Those of the session that launched this one do.
func TestOnlyWhoGivesWorkPays(t *testing.T) {
	st := onCodex(t)
	st.letter("boss", "Count the seats in the hall")
	st.write("seats.txt")
	st.stop("212 seats.")
	if n := st.asks(); n != 1 {
		t.Fatalf("its task was looked at %d times", n)
	}
	st.letter("neighbour", "I counted the doors")
	st.write("doors.txt")
	st.stop("Noted.")
	if n := st.asks(); n != 1 {
		t.Errorf("a letter from somebody else set off a look: %d", n)
	}
	st.letter("boss", "Now the balcony")
	st.write("balcony.txt")
	st.stop("40 more.")
	if n := st.asks(); n != 2 {
		t.Errorf("more work from the same one and no look: %d", n)
	}
}

// What an older version has left behind neither breaks the state nor lets it ask at once.
func TestStateOfAnOlderVersion(t *testing.T) {
	st := onStage(t)
	st.types("Sort the seeds")
	path := statePath("claude", "s1")
	os.WriteFile(path, []byte(`{"Host":"claude","ID":"s1","Record":`+asJSON(st.path)+`,"Began":"2020-01-01T00:00:00Z","Busy":60000000000,"N":7,"Given":7,"Seq":9,"News":[{"N":9,"Kind":"user","Text":"Sort the seeds"}],"Brief":{"goal":{"job":"Sort the seeds"},"owed":[{"must":"Sort"}]},"Said":[{"At":"2020-01-01T00:00:00Z","Text":"Sort the seeds"}],"Woken":2,"Lacks":[{"must":"x"}],"Put":true}`), 0o600)
	if a := st.write("a.txt"); a.Tell != "" || a.Wake != "" {
		t.Errorf("%+v", a)
	}
	if s := st.state(); !s.Put || s.ID != "s1" || s.Active.IsZero() {
		t.Errorf("not taken over: %+v", s)
	}
	if n := st.asks(); n != 0 {
		t.Errorf("asked %d times right after the update", n)
	}
}

// Helpers that are out and would wake nobody: it is told once to wait, whatever else, and nobody is asked for that.
func TestHelpersOutCostNoLook(t *testing.T) {
	st := onCodex(t)
	st.types("Compare the three moving firms")
	st.write("firms.txt")
	st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "SubAgentActivity", "id": "a1", "kind": "started", "agent_thread_id": "t1", "agent_path": "/root/firm_one"}}})
	if evs, _ := readHere(st.h, st.path); len(stillOut(evs)) != 1 {
		t.Fatalf("the sample does not send out a helper: %+v", evs)
	}
	var wg sync.WaitGroup
	told := make(chan string, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			told <- st.stop("I sent somebody.").Wake
		}()
	}
	wg.Wait()
	close(told)
	n := 0
	for w := range told {
		if strings.Contains(w, "wait_agent") {
			n++
		} else if w != "" {
			t.Errorf("sent back for something else: %s", w)
		}
	}
	if st.stop("Still waiting.").Wake != "" || n != 1 {
		t.Errorf("told %d times", n)
	}
	if n := st.asks(); n != 0 {
		t.Errorf("asked %d times while a helper is out", n)
	}
}

// They wrote again before the hook of the last stop got to run: that reply says nothing about what they want now.
func TestReplyFromBeforeTheySpoke(t *testing.T) {
	st := onStage(t)
	st.types("Water the plants")
	st.write("plants.txt")
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"stop_reason": "end_turn", "content": []any{cxObject{"type": "text", "text": "All watered."}}}})
	st.types("And feed the cat")
	st.stop("All watered.")
	if n := st.asks(); n != 0 {
		t.Errorf("their new message was judged by the reply before it")
	}
	st.write("cat.txt")
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"stop_reason": "end_turn", "content": []any{cxObject{"type": "text", "text": "Fed."}}}})
	st.stop("Fed.")
	if n := st.asks(); n != 1 {
		t.Errorf("its own reply was looked at %d times", n)
	}
}

// Whether it is sent back follows from what the outsider shows, never from what it thinks of that.
func TestVerdictNeedsBothPassages(t *testing.T) {
	const record = "[1, user] Sweep the hall and lock the gate\n\n# The last reply\nThe hall is swept. The **gate** is still open."
	given := []Event{{Kind: "user", Text: "Sweep the hall and lock the gate"}}
	with := func(change cxObject) string {
		g := cxObject{"what": "The gate is open.", "quote": "lock the gate", "line": "The gate is still open", "turn": "session", "next": "Lock it.", "outside": false}
		for k, v := range change {
			g[k] = v
		}
		return asJSON(cxObject{"open": []any{g}})
	}
	for name, c := range map[string]struct {
		raw  string
		back int
		bad  bool
	}{
		"shown":                 {with(nil), 1, false},
		"nothing open":          {`{"job":"Lock up","open":[]}`, 0, false},
		"theirs":                {with(cxObject{"turn": "user"}), 0, false},
		"somebody is at it":     {with(cxObject{"turn": "others"}), 0, false},
		"tried":                 {with(cxObject{"turn": "nobody"}), 0, false},
		"no list":               {`{"leave":false}`, 0, true},
		"nothing":               {`{}`, 0, true},
		"not their words":       {with(cxObject{"quote": "paint the gate"}), 0, true},
		"not in the record":     {with(cxObject{"line": "The gate has rusted"}), 0, true},
		"without a line":        {with(cxObject{"line": "**"}), 0, true},
		"without a step":        {with(cxObject{"next": ""}), 0, true},
		"without what is there": {with(cxObject{"what": " "}), 0, true},
	} {
		var v verdict
		if err := v.read(c.raw, given, record, ""); (err != nil) != c.bad || len(v.Open) != c.back {
			t.Errorf("%s: %v, %+v", name, err, v)
		}
	}
}

// What others see or what cannot be undone is not ordered from outside, whatever the outsider says. If it does not say, neither.
func TestStepsBeyondTheSessionAreAsked(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Write the notice for the tenants and clear the old notices away")
		st.write("notice.txt")
		away := open("clear the old notices away", "The old notices are still there.", "Delete them.")
		away["outside"] = true
		unsure := open("clear the old notices away", "The archive is full.", "Empty it.")
		delete(unsure, "outside")
		st.reply.Store(asJSON(cxObject{"open": []any{open("Write the notice", "The notice has no date.", "Add it."), away, unsure}}))
		w := st.stop("The notice is written.").Wake
		if strings.Count(w, "ask the user first") != 2 || !strings.Contains(w, "ask the user first: Delete them.") || !strings.Contains(w, "ask the user first: Empty it.") || !strings.Contains(w, "The notice has no date. Add it.") {
			t.Error(w)
		}
	})
}

// It has only just begun: that is no failure, and nothing may be said about it.
func TestNothingInHandYet(t *testing.T) {
	said := []Event{{Kind: "user", Text: "Mend the fence"}}
	var c Course
	if err := c.read(`{"job":"Mend the fence","in_hand":[],"say":"Hurry up","tell_them":"x"}`, said); err != nil || c.Say != "" || c.Tell != "" {
		t.Errorf("%v, %+v", err, c)
	}
	if err := (&Course{}).read(`{"in_hand":[]}`, said); err == nil {
		t.Error("an answer about nothing passes for a look")
	}
}

// A check whose beginning was cut away looks like one that was not made. While there is room it is shown whole; with a lot of
// actions each keeps its end, and the whole does not grow.
func TestResultsWhileThereIsRoom(t *testing.T) {
	ok, listing := true, "price list: from wool.csv\n"+strings.Repeat("a skein of blue wool, 4 euros\n", 30)+"total 120"
	of := func(n int) string {
		evs := []Event{{Kind: "user", Text: "Add up the wool"}}
		for i := range n {
			evs = append(evs, Event{Kind: "run", Text: fmt.Sprint("sum part ", i), OK: &ok, Out: listing})
		}
		return section(Material{Events: evs}.atStop(""), itsActions)
	}
	if few := of(2); strings.Count(few, "from wool.csv") != 2 || strings.Count(few, "total 120") != 2 {
		t.Errorf("there was room for all of it:\n%s", few)
	}
	if many := of(150); strings.Count(many, "total 120") != 150 || strings.Contains(many, "from wool.csv") || !strings.Contains(many, "…") || len([]rune(many)) > lookMaxActs*3/2 {
		t.Errorf("%d characters, %d results", len([]rune(many)), strings.Count(many, "total 120"))
	}
}

// A new version may come in the middle of a turn. What the one before has written down (testdata/older: written by 2026-12-28b in made-up
// sessions, only paths, ids and the day are changed) says what they asked for, but not in the words of this version, and what it has read
// is not read again. It must not take them to say something again until somebody looks.
func TestUpdateInTheMiddleOfATurn(t *testing.T) {
	asked := "Write the price list for the cafe."
	for name, x := range map[string]struct {
		on    func(*testing.T) *stage
		given func(*stage)
	}{
		"claude": {onStage, func(st *stage) {
			st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": asked}})
		}},
		"codex": {onCodex, func(st *stage) { st.line(cxSaid(time.Now(), asked)) }},
		"child": {onCodex, func(st *stage) {
			st.line(cxObject{"type": "response_item", "timestamp": time.Now().Add(-lookAgain), "payload": cxObject{"type": "function_call_output", "name": "create_thread",
				"output": "<codex_delegation>\n  <source_thread_id>the-owner</source_thread_id>\n  <input>" + asked + "</input>\n</codex_delegation>"}})
			st.ran("cat prices.csv", strings.Repeat("bread 3\n", 1<<18)) // more than is read of a record that is new to us
		}},
	} {
		for _, acts := range []bool{true, false} { // it may stop without doing another thing
			t.Run(fmt.Sprint(name, " acts ", acts), func(t *testing.T) {
				st := x.on(t)
				x.given(st)
				st.reply.Store(lacks(asked, "The price list is not there.", "Write it."))
				b, err := os.ReadFile(filepath.Join("testdata", "older", name+".json"))
				if err != nil {
					t.Fatal(err)
				}
				size, _ := os.Stat(st.path)
				old := strings.NewReplacer(`"RECORD"`, asJSON(st.path), `"ROOT"`, asJSON(st.root)).Replace(string(b))
				old = regexp.MustCompile(`"Read":\d+`).ReplaceAllString(old, fmt.Sprint(`"Read":`, size.Size()))
				os.MkdirAll(liveDir(), 0o755)
				os.WriteFile(statePath("claude", "s1"), []byte(old), 0o600)
				looks := 0
				if acts {
					st.works("menu.md")
					if looks = st.asks(); looks != 1 {
						t.Errorf("an hour of work and %d looks", looks)
					}
				}
				if a := st.stop("The menu is written."); !strings.Contains(a.Wake, "price list") || st.asks() != looks+1 {
					t.Errorf("it stopped and nobody looked: %+v, %d", a, st.asks())
				}
			})
		}
	}
}

// What they send with a picture can be longer than what is read of a record that is new to us.
func TestFirstWordsWithALargePicture(t *testing.T) {
	for name, picture := range map[string]int{"small": 1 << 10, "large": 3 << 20} {
		t.Run(name, func(t *testing.T) {
			st := onCodex(t)
			row := cxSaid(time.Now(), "Paint the gate like this").(cxObject)
			p := row["payload"].(cxObject)
			p["content"] = append(p["content"].([]any), cxObject{"type": "input_image", "image_url": "data:image/png;base64," + strings.Repeat("A", picture)})
			from := p["internal_chat_message_metadata_passthrough"].(cxObject)
			from["content_item_metadata"] = append(from["content_item_metadata"].([]any), cxObject{"provenance": cxObject{"type": "user"}})
			st.line(row)
			st.reply.Store(lacks("Paint the gate like this", "The gate is bare.", "Paint it."))
			st.write("gate.md")
			if a := st.stop("The brushes are clean."); a.Wake == "" {
				t.Errorf("nobody looked: %+v", st.state())
			}
		})
	}
}

// Whom nobody is known to have given work is not looked at. That must not go without a trace: it may be a mistake.
func TestStopWithoutWorkFromAnybodyLeavesATrace(t *testing.T) {
	for _, spoke := range []bool{true, false} {
		st := onCodex(t)
		if spoke {
			st.types("Count the chairs")
		}
		st.write("chairs.md")
		st.stop("40.")
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
		if strings.Contains(string(b), "not looked at") == spoke {
			t.Errorf("spoke %v: %s", spoke, b)
		}
		if n := st.asks(); (n == 1) != spoke {
			t.Errorf("spoke %v, asked %d times", spoke, n)
		}
	}
}

// The user stopped a session. A letter from just anybody does not undo that, new work from the one that launched it does.
func TestWorkAfterTheUserStoppedIt(t *testing.T) {
	letter := func(from, text string) any {
		return cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "name": "create_thread",
			"output": "<codex_delegation>\n  <source_thread_id>" + from + "</source_thread_id>\n  <input>" + text + "</input>\n</codex_delegation>"}}
	}
	for from, want := range map[string]bool{"the-owner": true, "a-stranger": false, "the-owner before that": false} {
		t.Run(from, func(t *testing.T) {
			st := onCodex(t)
			st.line(letter("the-owner", "Write the price list for the cafe."))
			st.write("menu.md")
			owner, early := strings.CutSuffix(from, " before that")
			again := letter(owner, "Write the list of drinks.")
			time.Sleep(5 * time.Millisecond)
			st.call("interrupt", Call{})
			if !early { // else the host had not written it down yet
				time.Sleep(5 * time.Millisecond)
				again = letter(owner, "Write the list of drinks.")
			}
			st.line(again)
			st.reply.Store(lacks("Write the list of drinks.", "There is no list of drinks.", "Write it."))
			st.write("notes.md")
			a := st.stop("The notes are there.")
			if got := a.Wake != ""; got != want {
				t.Errorf("sent back: %v", got)
			}
			b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
			if strings.Contains(string(b), "the user had stopped it") == want {
				t.Errorf("the log says: %s", b)
			}
		})
	}
}
