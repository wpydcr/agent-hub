package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// No test may write to a real folder.
func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "agent-hub-test")
	os.Setenv("AGENT_HUB_HOME", dir)
	markMax = 0 // most records here do not show who sent what
	if os.Getenv("AGENT_HUB_LIVE") == "" {
		os.Setenv("CLAUDE_CONFIG_DIR", dir)
		os.Setenv("CODEX_HOME", dir)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// A session on a made-up host. The outsider's answers come from reply; what it was asked is kept.
type stage struct {
	t     *testing.T
	h     host
	path  string
	root  string
	reply atomic.Value // string
	asked atomic.Value // string
	calls atomic.Int32
	delay time.Duration
	grown atomic.Int32
	busy  sync.WaitGroup
}

func onStage(t *testing.T) *stage {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	st := &stage{t: t, root: t.TempDir()}
	os.MkdirAll(filepath.Join(st.root, ".git"), 0o755)
	st.path = filepath.Join(st.root, "record.jsonl")
	st.h = host{name: "claude", read: readClaude, origin: func(string, []Event) ([]string, string) { return nil, "" }, exe: func() string { return "x" }, hold: 3 * time.Second, stop: 3 * time.Second,
		kind: claudeKind, ask: func(ctx context.Context, _, _, _, input string) (string, error) {
			st.calls.Add(1)
			st.asked.Store(input)
			select {
			case <-time.After(st.delay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			if r := st.reply.Load().(string); r != "" {
				return r, nil
			}
			return "", errors.New("out of quota")
		}}
	st.asked.Store("")
	st.reply.Store(`{"leave": true}`)
	old := launch
	launch = func(args ...string) error {
		if args[0] == "think" {
			st.busy.Add(1)
			go func() {
				defer st.busy.Done()
				thinker(st.h, args[2])
			}()
		} else {
			st.grown.Add(1)
		}
		return nil
	}
	t.Cleanup(func() {
		st.busy.Wait()
		launch = old
	})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Good morning"}})
	return st
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (st *stage) line(v any) {
	b, _ := json.Marshal(v)
	f, _ := os.OpenFile(st.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	f.Write(append(b, '\n'))
	f.Close()
}

func (st *stage) state() State { return readState(statePath("claude", "s1")) }

func (st *stage) call(event string, more Call) Answer {
	more.Event, more.Session, more.Dir, more.Record = event, "s1", st.root, st.path
	return gate(st.h, more)
}

func (st *stage) write(file string) Answer {
	return st.call("before", Call{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(st.root, file)}})
}

const (
	moveBrief = `{"want":"The clinic open in the new building by March","bar":[{"must":"Open by March","quote":"open by March","there":"no"}],"size":"work","tell_them":"You want the clinic open by March.",
"holds":[{"rule":"No floor plan before the lease","quote":"lease first","until":"the lease is signed","looks_like":["plan.svg"]}],
"do":[{"result":"Whether the lease allows a clinic","can_start":true,"who":"you"},{"result":"The floor plan","can_start":false,"who":"you"}]}`
)

// The first change after the user spoke waits for the brief, is refused once with it, and goes through
// the second time. Looking around is not held up.
func TestThinkBeforeDoing(t *testing.T) {
	st := onStage(t)
	st.delay = 400 * time.Millisecond
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic, lease first."})
	if a := st.call("before", Call{Tool: "Read"}); a.Deny != "" {
		t.Error("reading was held up while nobody had thought yet")
	}
	a := st.write("todo.md")
	if !strings.Contains(a.Deny, `"open by March"`) || !strings.Contains(a.Deny, "until the lease is signed") || strings.Contains(a.Deny, "Whether the lease allows") || a.Show != "You want the clinic open by March." {
		t.Fatalf("%+v", a)
	}
	if !strings.Contains(st.asked.Load().(string), "Move the clinic, lease first.") {
		t.Error("the outsider did not get the message, which the record does not show yet")
	}
	for _, f := range []string{"b.md", "c.md", "d.md"} { // the model writes these out before it can read what came with the first
		if a := st.write(f); !strings.Contains(a.Deny, "together") {
			t.Error("an action decided at the same moment went through:", f)
		}
		time.Sleep(20 * time.Millisecond)
	}
	st.call("batch", Call{})
	if a := st.write("todo.md"); a.Deny != "" {
		t.Error("held up twice by one brief:", a.Deny)
	}
}

func TestNothingToChange(t *testing.T) {
	st := onStage(t)
	st.reply.Store(`{"leave": true}`)
	st.call("news", Call{Text: "<task-notification> the painters can come on Monday"})
	if a := st.write("todo.md"); a.Deny != "" || a.Show != "" {
		t.Errorf("%+v", a)
	}
}

// When the outsider cannot be reached the session goes on, and the user is told once.
func TestOutOfQuota(t *testing.T) {
	st := onStage(t)
	st.reply.Store("")
	st.call("news", Call{User: true, Text: "Move the clinic."})
	if a := st.write("todo.md"); a.Deny != "" || !strings.Contains(a.Show, "out of quota") {
		t.Errorf("%+v", a)
	}
	if a := st.write("todo.md"); a.Show != "" {
		t.Error("told twice")
	}
	if n := st.calls.Load(); n != 2 {
		t.Errorf("asked %d times, want 2", n)
	}
}

// What they say while somebody is still thinking makes that thought worthless.
func TestSpokeAgain(t *testing.T) {
	st := onStage(t)
	st.delay = 700 * time.Millisecond
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "Move the clinic."})
	time.Sleep(200 * time.Millisecond)
	st.call("news", Call{User: true, Text: "Stop, sell the clinic instead."})
	if a := st.write("todo.md"); a.Deny == "" || !strings.Contains(st.asked.Load().(string), "sell the clinic instead") {
		t.Errorf("%+v", a)
	}
	if s := st.state(); s.N != 1 {
		t.Errorf("%d briefs were made, the first should have been dropped", s.N)
	}
}

// What the user set is looked at when an action bears its signs, and refused when it really breaks it.
func TestLimit(t *testing.T) {
	st := onStage(t)
	change("claude", "s1", func(s *State) {
		s.Brief, _ = parseBrief(moveBrief, []Event{{Kind: "user", Text: "open by March, lease first"}})
		s.N, s.Given, s.Began, s.Looked = 1, 1, time.Now(), time.Now()
	})
	st.reply.Store(`{"breaks": true, "why": "The floor plan waits for the lease."}`)
	for range heldMax {
		if a := st.write("plan.svg"); !strings.Contains(a.Deny, "waits for the lease") || !strings.Contains(a.Deny, `"lease first"`) {
			t.Fatalf("%+v", a)
		}
	}
	if a := st.write("lease.md"); a.Deny != "" || st.calls.Load() != heldMax {
		t.Error("an action that has nothing to do with it was looked at", a.Deny)
	}
	if a := st.write("plan.svg"); a.Deny != "" {
		t.Error("the outsider can be wrong, yet the session never gets past it")
	}
	change("claude", "s1", func(s *State) { s.Refused = 0 })
	st.reply.Store(`{"breaks": false, "why": ""}`)
	st.write("plan.svg")
	if st.write("plan.svg"); st.calls.Load() != heldMax+1 {
		t.Error("what was let through is asked about again")
	}
	for i := range 2 * passedMax {
		st.write(fmt.Sprintf("%d/plan.svg", i))
	}
	if n := st.calls.Load(); n != heldMax+passedMax {
		t.Errorf("asked %d times about signs that mean nothing", n)
	}
}

func TestHelpers(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "Open by March, and nobody touches the X-ray machine."})
	list := func(names ...string) {
		var rows []any
		for _, n := range names {
			rows = append(rows, map[string]any{"content": n, "status": "pending"})
		}
		st.call("before", Call{Tool: "TodoWrite", Input: map[string]any{"todos": rows}})
	}
	st.write("todo.md")
	st.call("batch", Call{})
	list("Read the lease", "Tell the staff")
	if a := st.write("todo.md"); a.Deny != "" {
		t.Error("held up over a short list:", a.Deny)
	}
	list("Read the lease", "Three offers from movers", "Tell the staff")
	if a := st.write("todo.md"); !strings.Contains(a.Deny, "Read the lease; Three offers from movers; Tell the staff") {
		t.Fatalf("the session goes down its list alone: %+v", a)
	}
	if a := st.write("staff.md"); a.Deny == "" {
		t.Error("the next piece went through before the session could look at its list")
	}
	st.call("batch", Call{})
	if a := st.write("todo.md"); a.Deny != "" {
		t.Error("asked about its list twice")
	}
	change("claude", "s1", func(s *State) { s.Held = false })
	if a := st.call("before", Call{Tool: "Agent", Input: map[string]any{"prompt": "Get three offers, into offers.md"}}); !a.Allow || a.Deny != "" {
		t.Errorf("%+v", a)
	}
	st.call("news", Call{User: true, Text: "And hurry."}) // the list is there already: one refusal tells both
	if a := st.write("todo.md"); !strings.Contains(a.Deny, "They say yes when") || !strings.Contains(a.Deny, "Three offers from movers") {
		t.Error("held twice in a row for what could be said at once:", a.Deny)
	}
	st.call("batch", Call{})
	if a := st.write("todo.md"); a.Deny != "" {
		t.Error("held twice in a row:", a.Deny)
	}
	for _, depth := range []string{"a1", "a1/a2"} {
		if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: depth}); !strings.Contains(a.Tell, "nobody touches the X-ray machine") {
			t.Errorf("%s does not know what the user said: %+v", depth, a)
		}
	}
	if a := st.write("todo.md"); a.Deny != "" {
		t.Error("the helper is on its way, yet", a.Deny)
	}
	if a := gate(st.h, Call{Event: "before", Session: "s1", Agent: "a1", Tool: "Write"}); a.Deny != "" {
		t.Error("a helper was held up")
	}
	for i := range 4 {
		st.call("news", Call{User: true, Text: fmt.Sprint(i, strings.Repeat(" and one more thing", 500))})
	}
	change("claude", "s1", func(s *State) { s.N, s.Given, s.Brief = 1, 1, Brief{Want: strings.Repeat("long ", 500)} })
	if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: "a3"}); len([]rune(a.Tell)) >= 10000 || !strings.Contains(a.Tell, "> 3 and") {
		t.Error("too long for the host, or the last words are missing:", len([]rune(a.Tell)))
	}
}

func TestStop(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	if a := st.call("stop", Call{Text: "Shall I go on?"}); a.Wake != "" || st.calls.Load() != 0 {
		t.Error("a session that only answered was held")
	}
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	if a := st.call("stop", Call{Text: "Here is how one moves a clinic."}); !strings.Contains(a.Wake, "Whether the lease allows a clinic") {
		t.Errorf("they wanted more than an answer: %+v", a)
	}
	change("claude", "s1", func(s *State) { s.Woken = 0 })
	st.calls.Store(0)
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.Began, s.Acted = time.Now().Add(-time.Minute), time.Now() })
	if a := st.call("stop", Call{Text: "The painters are booked. Shall I go on?", Running: []Job{{What: "the web server"}}}); !strings.Contains(a.Wake, "Whether the lease allows a clinic") {
		t.Fatalf("a command that never ends keeps anybody from looking: %+v", a)
	}
	if !strings.Contains(st.asked.Load().(string), "when one of them ends: the web server") {
		t.Error("the outsider does not know that something is still going")
	}
	if a := st.write("todo.md"); a.Deny != "" {
		t.Error("woken, but the first step is held:", a.Deny)
	}
	st.reply.Store(`{"leave": true}`)
	if a := st.call("stop", Call{Text: "Done."}); a.Wake != "" || st.grown.Load() != 1 {
		t.Error("a finished session was woken, or its result did not reach the tree", a.Wake)
	}
	change("claude", "s1", func(s *State) { s.N++ }) // a brief that came too late to be read
	if a := st.call("stop", Call{Text: "Done."}); a.Wake != "" {
		t.Error("woken with what was worked out before it was done:", a.Wake)
	}
	st.reply.Store(moveBrief)
	for range wokenMax + 2 {
		st.call("stop", Call{Text: "Done."})
	}
	if s := st.state(); s.Woken != wokenMax {
		t.Errorf("woken %d times without the user, at most %d", s.Woken, wokenMax)
	}
}

// A helper that has written nothing for long wakes the session that waits for it; one at work does not.
func TestHangs(t *testing.T) {
	old := hangs
	hangs = 600 * time.Millisecond
	defer func() { hangs = old }()
	st := onStage(t)
	file := filepath.Join(st.root, "helper.jsonl")
	os.WriteFile(file, []byte("Asked the first mover"), 0o644)
	done := make(chan bool)
	go func() {
		for range 12 {
			time.Sleep(100 * time.Millisecond)
			now := time.Now()
			os.Chtimes(file, now, now)
		}
		close(done)
	}()
	began := time.Now()
	a := st.call("stop", Call{Text: "Waiting for the offers.", Running: []Job{{"a build", ""}, {"three offers", file}}})
	<-done
	if !strings.Contains(a.Wake, "three offers") || time.Since(began) < 1500*time.Millisecond {
		t.Errorf("after %v: %+v", time.Since(began), a)
	}
	got := make(chan Answer)
	go func() { got <- st.call("stop", Call{Text: "Waiting.", Running: []Job{{"three offers", file}}}) }()
	time.Sleep(150 * time.Millisecond)
	if !st.state().works() || st.calls.Load() != 0 {
		t.Error("a session that waits for its helper counts as idle, or as done")
	}
	st.call("news", Call{User: true, Text: "Forget the offers."})
	if a := <-got; a.Wake != "" {
		t.Error("woken over the user's head")
	}
}

// A note from another session is something new, and the outsider gets to read it.
func TestNote(t *testing.T) {
	st := onStage(t)
	st.reply.Store(`{"leave": true}`)
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.Nodes = []string{"A1"} })
	by := State{Host: "codex", ID: "019a0000-0001-7000-8000-00000000000a"}.name()
	if by == (State{Host: "codex", ID: "019a0000-0002-7000-8000-00000000000b"}).name() {
		t.Error("two sessions opened in the same minute go by one name, so one would not hear the other")
	}
	post([]State{st.state()}, by, "a1", "The movers want the keys on Friday")
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.Contains(in, "The movers want the keys on Friday") || !strings.Contains(in, by) {
		t.Error("the note got lost on the way:", tail(in, 500))
	}
}

// What was tried on a part, and what somebody left there, reaches the session before it can touch it.
func TestKnown(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "codex/22222222", Op{Do: "add", ID: "m", Name: "The move"}, Op{Do: "add", ID: "x", In: "m", Name: "X-ray room", State: "broken", Now: "floor too weak"},
		Op{Do: "tried", ID: "x", What: "second floor", Result: "cracks", Why: "the machine weighs two tons"}, Op{Do: "note", ID: "x", Text: "The landlord wants to see the plan first"}, Op{Do: "add", ID: "y", In: "m", Name: "Waiting room"})
	st.reply.Store(`{"want":"The X-ray room","bar":[{"must":"It holds the machine","there":"no"}],"size":"work","tell_them":"x","parts":["A1","Z9"],"again":true}`)
	st.call("news", Call{User: true, Text: "Now the X-ray room."})
	a := st.write("plan.svg")
	if !strings.Contains(a.Deny, "the machine weighs two tons") || !strings.Contains(a.Deny, "The landlord wants to see") || strings.Contains(a.Deny, "Waiting room") {
		t.Fatalf("it is about to try again what failed: %s", a.Deny)
	}
	st.call("batch", Call{})
	if s := st.state(); len(s.Nodes) != 1 || s.Nodes[0] != "A1" {
		t.Error("nobody sees what it is at work on:", s.Nodes)
	}
	if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: "a1"}); !strings.Contains(a.Tell, "the machine weighs two tons") {
		t.Error("the helper is about to try again what failed")
	}
	st.call("news", Call{User: true, Text: "And hurry."})
	if a := st.write("plan.svg"); a.Deny == "" || strings.Contains(a.Deny, "two tons") {
		t.Error("told twice:", a.Deny)
	}
	if b, _ := os.ReadFile(tallyFile()); string(b) != "11" {
		t.Errorf("%q", b)
	}
	if a := st.call("start", Call{}); !strings.Contains(a.Tell, "two tons") { // its memory was cut down
		t.Error("gone with the memory")
	}
}

// What the user writes on the map is their word, now and later.
func TestUserOnMap(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "claude/11111111", Op{Do: "add", ID: "m", Name: "The move"})
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.Nodes = []string{"A"} })
	edit(t, st.root, "user", Op{Do: "note", ID: "A", Text: "Nothing on a Sunday"})
	post(others(State{Root: st.root}), "user", "A", "Nothing on a Sunday")
	st.busy.Wait()
	in := st.asked.Load().(string)
	if i := strings.Index(in, "# What they said"); i < 0 || !strings.Contains(in[i:i+strings.Index(in[i:], "\n\n")], "Nothing on a Sunday") {
		t.Error("their note does not count as theirs:", in)
	}
	st.reply.Store(`{"want":"The move","size":"work","bar":[{"must":"Free Sundays","quote":"Nothing on a Sunday","there":"no"}],"holds":[{"rule":"No Sundays","quote":"nothing on a sunday"}]}`)
	st.call("news", Call{User: true, Text: "Book the movers."})
	if a := st.write("todo.md"); !strings.Contains(a.Deny, `No Sundays — "nothing on a sunday"`) {
		t.Error("their note is forgotten by the next message:", a.Deny)
	}
}

// The user speaks while the stop is still being thought about: their word starts the next turn, not ours.
func TestStopOvertaken(t *testing.T) {
	st := onStage(t)
	st.delay = 600 * time.Millisecond
	st.reply.Store(moveBrief)
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.Began, s.Acted = time.Now().Add(-time.Minute), time.Now() })
	got := make(chan Answer)
	go func() { got <- st.call("stop", Call{Text: "Done."}) }()
	time.Sleep(200 * time.Millisecond)
	st.call("news", Call{User: true, Text: "Thanks, that is all."})
	change("claude", "s1", func(s *State) { s.N, s.Brief = s.N+1, Brief{Want: "a brief that is ready at that very moment"} })
	if a := <-got; a.Wake != "" {
		t.Error("woken over the user's head")
	}
}

func TestLooksEveryTenMinutes(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "We have to open by March"}})
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.Began = time.Now().Add(-lookEvery + time.Minute) })
	st.write("a.md")
	if st.calls.Load() != 0 {
		t.Error("too early")
	}
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.Began = time.Now().Add(-lookEvery - time.Minute) })
	if a := st.write("a.md"); a.Deny != "" {
		t.Error("the look from time to time must not hold anything up")
	}
	await(st.h, st.state(), 3*time.Second, func(s State) bool { return s.N == 1 })
	if a := st.write("b.md"); !strings.Contains(a.Deny, `"open by March"`) {
		t.Errorf("%+v", a)
	}
}
