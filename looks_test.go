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
	change("claude", "s1", func(s *State) { s.Work.Worked = d })
}

// What a session does because it was sent back must not get it looked at again and again. The next stop is looked at when it did
// anything at all. When it has only read and is sent back all the same, that was the last time.
func TestOwnDoingsBuyNoLook(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Plan the garden party. The guest list goes into guests.txt.")
		st.reply.Store(lacks("The guest list goes into guests.txt.", "There is no guest list.", "Write it."))
		st.write("menu.txt")
		if a := st.stop("The menu is done."); !strings.Contains(a.Wake, "no guest list") {
			t.Fatalf("not sent back: %+v", a)
		}
		for i := range 6 {
			st.call("before", Call{Tool: map[bool]string{true: "view_image", false: "Read"}[st.h.wait != ""], Input: map[string]any{"file_path": filepath.Join(st.root, "menu.txt")}})
			st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "text", "text": fmt.Sprint("Read it again ", i)}}}})
			if a := st.stop("I read it again."); (a.Wake != "") != (i == 0) {
				t.Fatalf("stop %d after it was sent back: %q", i, a.Wake)
			}
		}
		if n := st.asks(); n != 2 {
			t.Errorf("asked %d times about one message", n)
		}
		st.types("And the music?")
		st.write("music.txt")
		st.stop("Here is the music.")
		if n := st.asks(); n != 3 {
			t.Errorf("they spoke again and nobody looked: %d", n)
		}
	})
}

// The longer it goes on about one message, the more it needs somebody to look: the pace stays. Only what it did is news, not the time.
func TestLooksKeepTheirPace(t *testing.T) {
	st := onStage(t)
	st.types("Translate the cookbook")
	const want = lookAfter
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
	}
	change("claude", "s1", func(s *State) { s.Work.Worked = 5 * lookAfter })
	st.call("before", Call{Tool: "Read", Input: map[string]any{"file_path": filepath.Join(st.root, "b.txt")}})
	if n := st.asks(); n != 8 {
		t.Errorf("it did nothing since the last look, and somebody looked again: %d", n)
	}
	st.types("Leave out the desserts")
	st.busyFor(lookAfter + time.Second)
	st.write("c.txt")
	if n := st.asks(); n != 9 {
		t.Errorf("a new word of theirs is looked at soon: %d", n)
	}
	began := strings.Count(logged(), "s1 work:")
	st.call("interrupt", Call{})
	st.busyFor(lookAfter + time.Second)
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
	st.busyFor(lookAfter + time.Second)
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

// It was sent back, did something about it and stops: somebody looks whether it is there now, however little time that took, and learns
// what it was sent back for and what it said each time. So whoever goes on round after round is not kept at the same thing for nothing.
func TestSentBackIsFollowedUp(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Repair the pump and write down what was wrong")
		st.reply.Store(lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down."))
		st.write("pump.txt")
		if st.stop("It runs.").Wake == "" {
			t.Fatal("not sent back")
		}
		for i := range 5 {
			n := st.asks()
			st.reply.Store([]string{lacks("Repair the pump", "The pump drips.", "Mend it."), lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down.")}[i%2])
			st.write("pump.txt")
			if a := st.stop("It runs better."); a.Wake == "" || st.asks() != n+1 {
				t.Fatalf("it did something and stopped without it, and nobody sent it back a time %d", i+2)
			}
			if in := section(st.asked.Load().(string), "What it was sent back for"); !strings.Contains(in, "Nothing says what was wrong.") || i > 0 && !strings.Contains(in, "The pump drips.") {
				t.Fatalf("whoever looks does not learn what it was sent back for: %q", in)
			}
		}
		st.reply.Store(letGo)
		st.write("notes.txt")
		if st.stop("The seal was worn. It is in notes.txt."); st.state().Owes {
			t.Error("it was let go, and still counts as sent back")
		}
		n := st.asks()
		st.write("notes.txt")
		if st.stop("A comma was missing."); st.asks() != n {
			t.Error("it was let go, did a little by itself and somebody looked")
		}
		if !strings.Contains(logged(), "not looked at, after ") {
			t.Error("it did something and stopped, nobody looked, and nothing says so")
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
					change(st.h.name, "s1", func(s *State) {
						s.Ended, s.Active, s.Stop.Worked = time.Time{}, time.Now().Add(-lookAfter-time.Second), 0
					})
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

// Once all is there, what it does by itself brings the next look after a while: a timer may wake it every few minutes for days. When
// nobody could look, that stop counts for nothing.
func TestShortWorkBringsNoLookAtTheStop(t *testing.T) {
	for reply, looks := range map[string][]int{letGo: {2, 2, 2, 3, 3, 3}, "": {2, 3, 4, 5, 6, 7}} {
		t.Run(reply, func(t *testing.T) {
			st := onStage(t)
			st.types("Repair the pump and write down what was wrong")
			st.reply.Store(lacks("write down what was wrong", "Nothing says what was wrong.", "Write it down."))
			st.write("pump.txt")
			st.stop("It runs.")
			st.reply.Store(reply)
			for i, want := range looks {
				st.write("notes.txt")
				change("claude", "s1", func(s *State) { s.Stop.Worked += lookAfter/3 + time.Second })
				st.stop("The seal was worn. It is in notes.txt.")
				if n := st.asks(); n != want {
					t.Errorf("%d times a third of the time: %d looks and not %d", i+1, n, want)
				}
			}
		})
	}
}

// Whoever looks at a stop sees all that somebody who looks at the work would. So the next look at work is due a while after that, and one
// that is still going when the session stops is called off: else two would be paid for the same thing.
func TestStopStandsForTheLookAtWork(t *testing.T) {
	st := onStage(t)
	st.types("Make the garden gate close by itself")
	st.busyFor(lookAfter - time.Second)
	st.write("gate.txt")
	st.stop("It closes.")
	n := st.asks()
	change("claude", "s1", func(s *State) { s.Work.Worked += 2 * time.Second })
	st.write("gate.txt")
	if got := st.asks(); got != n {
		t.Errorf("two seconds of work since the last look, and %d more", got-n)
	}
	st.course.Store(forHelper)
	st.delay = 300 * time.Millisecond
	st.works("gate.txt")
	st.types("And the lock?")
	st.busy.Wait()
	st.works("lock.txt")
	st.delay = 0
	time.Sleep(20 * time.Millisecond) // it has begun
	st.stop("The lock is in.")
	st.busy.Wait()
	if a := st.write("lock.txt"); strings.Contains(a.Tell, "lease") {
		t.Errorf("a look that the stop has taken over still speaks: %q", a.Tell)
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
	st.course.Store(forHelper)
	st.write("first.txt")
	st.works("a.txt")
	st.asks()
	if a := st.write("b.txt"); !strings.Contains(a.Tell, "three leases") {
		t.Fatalf("not told: %q", a.Tell)
	}
	if a := st.write("c.txt"); a.Tell != "" {
		t.Errorf("told twice: %q", a.Tell)
	}
	st.course.Store(strings.Replace(forHelper, "three", "four", 1))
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

// Letters of others give no work, though what has come with them is looked at. Those of the session that launched this one do.
func TestOnlyOneGivesWork(t *testing.T) {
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
	if n := st.asks(); n != 2 || strings.Contains(given(st.asked.Load().(string)), "I counted the doors") {
		t.Errorf("%d looks, and a letter from somebody else gives it work: %s", n, given(st.asked.Load().(string)))
	}
	st.letter("boss", "Now the balcony")
	st.write("balcony.txt")
	st.stop("40 more.")
	if n := st.asks(); n != 3 || !strings.Contains(given(st.asked.Load().(string)), "Now the balcony") {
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
	const last = "The hall is swept. The **gate** is still open."
	const record = "[1, user] Sweep the hall and lock the gate\n[2, it said] The lamps come next.\n\n# The last reply\n" + last
	given := []Event{{Kind: "user", Text: "Sweep the hall and lock the gate"}}
	gap := func(change cxObject) cxObject {
		g := cxObject{"what": "The gate is open.", "quote": "lock the gate", "line": "The gate is still open", "next": "Lock it.", "outside": false}
		for k, v := range change {
			g[k] = v
		}
		return g
	}
	sure := func(push any, change cxObject) string {
		return asJSON(cxObject{"push": push, "open": []any{gap(change)}})
	}
	with := func(change cxObject) string { return sure(80, change) }
	both := func(a, b cxObject) string { return openAre(gap(a), gap(b)) }
	for name, c := range map[string]struct {
		raw  string
		back int
		bad  bool
	}{
		"shown":                 {with(nil), 1, false},
		"just as likely":        {sure(50, nil), 1, false},
		"as a word":             {sure(" 80 ", nil), 1, false},
		"not likely":            {sure(49, nil), 0, false},
		"not likely, not shown": {sure(20, cxObject{"line": "The gate has rusted"}), 0, false},
		"nothing open":          {`{"push":100,"open":[]}`, 0, false},
		"not how sure":          {asJSON(cxObject{"open": []any{}}), 0, true},
		"sure in words":         {sure("very", nil), 0, true},
		"more than sure":        {sure(101, nil), 0, true},
		"less than not":         {sure(-1, nil), 0, true},
		"no number at all":      {sure("NaN", nil), 0, true},
		"no list":               {`{"push":80}`, 0, true},
		"nothing":               {`{}`, 0, true},
		"not their words":       {with(cxObject{"quote": "paint the gate"}), 0, false},
		"the reply's words":     {with(cxObject{"quote": "the gate is still open"}), 1, false},
		"the same, not likely":  {sure(49, cxObject{"quote": "The **gate** is still open."}), 0, false},
		"the same, outside":     {with(cxObject{"quote": "The **gate** is still open.", "outside": true}), 0, false},
		"the same, not said":    {with(cxObject{"quote": "The **gate** is still open.", "outside": nil}), 0, false},
		"the same, not shown":   {with(cxObject{"quote": "The **gate** is still open.", "line": "The gate has rusted"}), 0, false},
		"what it said before":   {with(cxObject{"quote": "The lamps come next."}), 0, false},
		"no words at all":       {with(cxObject{"quote": " "}), 0, false},
		"nor in the record":     {with(cxObject{"quote": "paint the gate", "line": "The gate has rusted"}), 0, false},
		"one is theirs":         {both(cxObject{"quote": "paint the gate"}, nil), 1, false},
		"theirs, not shown":     {both(cxObject{"quote": "paint the gate"}, cxObject{"line": "The gate has rusted"}), 0, true},
		"not in the record":     {with(cxObject{"line": "The gate has rusted"}), 0, true},
		"without a line":        {with(cxObject{"line": "**"}), 0, true},
		"without a step":        {with(cxObject{"next": ""}), 0, true},
		"without what is there": {with(cxObject{"what": " "}), 0, true},
	} {
		var v verdict
		if err := v.read(c.raw, given, record, last); (err != nil) != c.bad || len(v.Open) != c.back {
			t.Errorf("%s: %v, %+v", name, err, v)
		}
	}
	var v verdict
	v.read(with(nil), given, record, last)
	if err := v.read(`{"open":[]}`, given, record, last); err == nil {
		t.Error("how sure it is comes from the answer before")
	}
}

// A session that stops with the next step in its own words, or asks for a yes to it, knew the answer: it goes on by those words, and reads
// that they are its own. A step that it has to ask for, or one they would hardly push for, is let go, and so is what neither of them
// speaks of. They are not told then that the look failed. An answer that cannot be read has failed, and they are told.
func TestNobodyAskedForIt(t *testing.T) {
	for asked, x := range map[string][2]string{
		"Cut the trailer to one minute":    {"I would take the crowd scene out. Shall I?", "The trailer is still too long."},
		"Pack the kitchen for the move":    {"Next I wrap the glasses.", "The glasses are not wrapped."},
		"Work out the rates for the ferry": {"My advice is to round them to ten cents. You decide.", "The rates are not rounded."},
	} {
		own, what := x[0], x[1]
		gap := func(quote string, outside bool) cxObject {
			return cxObject{"what": what, "quote": quote, "line": own, "next": "Do it.", "outside": outside}
		}
		for name, c := range map[string]struct {
			says string
			sent string // how what it reads begins
			fail bool
		}{
			"its own words":              {openAre(gap(own, false)), "agent-hub: you wrote “" + own, false},
			"its own, and it has to ask": {openAre(gap(own, true)), "", false},
			"its own, hardly a push":     {asJSON(cxObject{"push": 30, "open": []any{gap(own, false)}}), "", false},
			"nobody's words":             {openAre(gap("It has to be perfect.", false)), "", false},
			"their words":                {openAre(gap(asked, false)), "agent-hub: “" + asked, false},
			"no answer":                  {"I would let it go.", "", true},
			"not how sure":               {`{"push":"rather","open":[]}`, "", true},
		} {
			t.Run(asked+"/"+name, func(t *testing.T) {
				onHosts(t, func(t *testing.T, st *stage) {
					st.types(asked)
					st.write("plan.md")
					st.reply.Store(c.says)
					a := st.stop("It is done so far. " + own)
					s, log := st.state(), logged()
					if (a.Wake != "") != (c.sent != "") || !strings.HasPrefix(a.Wake, c.sent) || (s.Fails != 0) != c.fail || strings.Contains(a.Show+s.unchecked(), "could not check") != c.fail {
						t.Errorf("%+v, failed %d times: %q", a, s.Fails, s.Why)
					}
					if strings.Contains(log, "let go, as no words of theirs ask for this: "+what) != (c.sent == "" && !c.fail) || s.Unmet != "" {
						t.Errorf("kept %q as open, and the log says: %s", s.Unmet, log)
					}
				})
			})
		}
	}
}

// What others see or what cannot be undone is not ordered from outside, whatever the outsider says. If it does not say, neither.
func TestStepsBeyondTheSessionAreAsked(t *testing.T) {
	for who, s := range map[string]State{"user": {}, "parent": {Boss: "planner"}} { // nobody else talks to a session that was launched
		v := verdict{Open: []gap{{What: "The notice is not up.", Quote: "Put it up", Next: "Post it.", Outside: true}}}
		if w := v.sendBack(claude, s); !strings.Contains(w, "ask the "+who+" first: Post it.") {
			t.Errorf("%s: %s", who, w)
		}
	}
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Write the notice for the tenants and clear the old notices away")
		st.write("notice.txt")
		away := open("clear the old notices away", "The old notices are still there.", "Delete them.")
		away["outside"] = true
		unsure := open("clear the old notices away", "The archive is full.", "Empty it.")
		delete(unsure, "outside")
		st.reply.Store(openAre(open("Write the notice", "The notice has no date.", "Add it."), away, unsure))
		w := st.stop("The notice is written.").Wake
		if strings.Count(w, "ask the user first") != 2 || !strings.Contains(w, "ask the user first: Delete them.") || !strings.Contains(w, "ask the user first: Empty it.") || !strings.Contains(w, "The notice has no date. Add it.") {
			t.Error(w)
		}
	})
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
			st.line(cxObject{"type": "response_item", "timestamp": time.Now().Add(-lookAfter), "payload": cxObject{"type": "function_call_output", "name": "create_thread",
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

// Whoever launched a session gets what it was asked for, and is told of nothing in the name of the user.
func TestStopOfAChild(t *testing.T) {
	for _, c := range []struct{ said, reply string }{
		{"Cut the harbour scene to two minutes", "It is three minutes long. Do you want it shorter?"},
		{"Bring the footnotes in order", "Chapter 2 is still open. Which edition does it quote?"},
	} {
		for _, kid := range []bool{true, false} {
			t.Run(fmt.Sprint(c.said, ", child: ", kid), func(t *testing.T) {
				onHosts(t, func(t *testing.T, st *stage) {
					if !kid {
						st.types(c.said)
					} else if os.WriteFile(st.path, nil, 0o600); st.h.wait != "" {
						st.line(cxObject{"type": "session_meta", "payload": cxObject{"id": "s1"}})
						st.letter("the-planner", c.said)
					} else {
						st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "peer", "from": "the-planner"}, "message": cxObject{"content": c.said}})
					}
					st.write("work.txt")
					line, _, _ := strings.Cut(c.reply, ".")
					st.reply.Store(lacks(c.said, line, "Go on with it."))
					w := st.stop(c.reply).Wake
					if s := st.state(); s.child() != kid {
						t.Fatalf("not the sample it should be, given work by %q", s.Boss)
					}
					if !strings.Contains(w, "Go on with it.") {
						t.Errorf("what is missing no longer counts: %q", w)
					}
					if kid && strings.Contains(w, "user") {
						t.Error("the words of the session that launched it pass for the user's:", w)
					}
				})
			})
		}
	}
}

// However much there is to say, what it may do stands at the end of it.
func TestPermissionsAreNotCutOff(t *testing.T) {
	st := onStage(t)
	st.inApp(true)
	st.types("Move the clinic")
	st.write("first.txt")
	long := strings.Repeat("The lease has to be signed by the owner. ", 400)
	var gaps []any
	for range 9 {
		gaps = append(gaps, open("Move the clinic", long, long))
	}
	st.reply.Store(openAre(gaps...))
	if w := st.stop("It is not signed.").Wake; len([]rune(w)) > tellMax || !strings.HasSuffix(w, "repeat the previous reply.") {
		t.Errorf("%d characters: %s", len([]rune(w)), w)
	}
	time.Sleep(2 * time.Millisecond)
	st.worked("Move the clinic")
	for _, g := range gaps {
		g.(cxObject)["rounds"] = long
	}
	st.reply.Store(openAre(gaps...))
	if w := st.stop("It is not signed.").Wake; len([]rune(w)) > tellMax || !strings.Contains(w, handedOver) || !strings.Contains(w, "something is missing.\nStay within") || !strings.HasSuffix(w, "repeat the previous reply.") {
		t.Errorf("with a part to hand over, %d characters: %s", len([]rune(w)), w)
	}
}
