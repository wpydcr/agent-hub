package main

import (
	"bytes"
	"cmp"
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

// Twenty helpers at work: what each hook writes down stays, nobody finds half of it, and nobody waits long.
func TestManyAtOnce(t *testing.T) {
	st := onStage(t)
	change("claude", "s1", func(s *State) { s.Brief.Want = strings.Repeat("The clinic. ", 2000) })
	os.WriteFile(statePath("claude", "s1")+".lock", nil, 0o600) // an older version died here
	var wg sync.WaitGroup
	began := time.Now()
	for range 25 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if _, err := change("claude", "s1", func(s *State) { s.Seq++; s.Brief.Want = strings.TrimPrefix(s.Brief.Want, "The clinic. ") }); err != nil {
					t.Error(err)
				}
				if s := st.state(); s.ID != "s1" || len(s.Brief.Want) != 12*(2000-s.Seq) {
					t.Error("read when it was half written:", s.ID, s.Seq, len(s.Brief.Want))
				}
			}
		}()
	}
	wg.Wait()
	if s := st.state(); s.Seq != 500 || len(s.Brief.Want) != 12*1500 {
		t.Errorf("%d of 500 are written down, %d", s.Seq, len(s.Brief.Want))
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Error("that took", took)
	}

	p := statePath("claude", "s1")
	whole, _ := os.ReadFile(p)
	half := bytes.Replace(whole, []byte("The clinic"), []byte("The garden"), 1) // in part from the time before
	os.WriteFile(p, half, 0o600)
	time.AfterFunc(100*time.Millisecond, func() { // in place, as the program does it: os.WriteFile empties the file first
		if f, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
			f.Write(whole)
			f.Close()
		}
	})
	if s := st.state(); !strings.HasPrefix(s.Brief.Want, "The clinic") {
		t.Error("nobody waits until it is whole:", head(s.Brief.Want, 40))
	}
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(p, half, 0o600)
	if s := st.state(); s.ID != "" {
		t.Error("nobody will ever finish it, and it counts:", head(s.Brief.Want, 40))
	}
	began = time.Now()
	os.WriteFile(p, nil, 0o600)
	if s := st.state(); s.ID != "" || time.Since(began) > 500*time.Millisecond {
		t.Error("one that nobody wrote anything in is no session, and nothing to wait for:", s.ID, time.Since(began))
	}

	var older struct { // reads all of the file as JSON, and what it does not make sense of counts as none and gets written over
		ID    string
		Brief struct{ Want string }
	}
	if err := json.Unmarshal(whole, &older); err != nil || older.ID != "s1" || !strings.HasPrefix(older.Brief.Want, "The clinic") {
		t.Error("an older version, still at work after an update, takes it for empty:", err)
	}
	b, _ := json.Marshal(older)
	os.WriteFile(p, b, 0o600)
	if s := st.state(); s.ID != "s1" || !strings.HasPrefix(s.Brief.Want, "The clinic") {
		t.Error("what an older version wrote does not count")
	}
}

// A session that was open while a new version took the place of an old one goes on with the hooks of the old one. Nothing looks
// after it, and that has to be seen: it once went on like that for a day.
func TestHooksOfAnOlderVersion(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	for _, c := range []struct {
		name, event string
		off, told   bool
	}{
		{"prompt-submit", "UserPromptSubmit", false, true},
		{"prompt-submit", "UserPromptSubmit", true, false},
		{"tool-batch", "PostToolBatch", false, false},
		{"stop", "Stop", false, false},
	} {
		t.Setenv("AGENT_HUB_OFF", map[bool]string{true: "1"}[c.off])
		out, errs, code := called(c.name, fmt.Appendf(nil, `{"session_id":"s1","hook_event_name":%q,"prompt":"Order the flour"}`, c.event))
		if strings.Contains(string(out), "/reload-plugins") != c.told || !c.told && len(out) > 0 || errs != "" || code != 0 {
			t.Errorf("%+v: %s %s %d", c, out, errs, code)
		}
	}
	if s := readState(statePath("claude", "s1")); s.ID != "" {
		t.Error("it is not looked after, and counts as a session that is:", s.ID)
	}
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
		kind: claudeKind, shows: claude.shows, draw: claude.draw, opens: claude.opens, ask: func(ctx context.Context, _ State, _, _, input string) (string, error) {
			if strings.HasPrefix(input, othersPrompt[:60]) { // the second half of a look that has been counted
				return `{"do":[]}`, nil
			}
			st.calls.Add(1)
			st.asked.Store(input)
			select {
			case <-time.After(st.delay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			if r := st.reply.Load().(string); r != "" && strings.HasPrefix(input, coursePrompt[:60]) {
				return onItsWay, nil
			} else if r != "" {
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

// later lets time pass: all that is written down about the session is that much older.
func (st *stage) later(d time.Duration) {
	change("claude", "s1", func(s *State) {
		for _, at := range []*time.Time{&s.Active, &s.Began, &s.Acted, &s.Ended, &s.Looked, &s.Saw, &s.At, &s.Woke, &s.Grew} {
			if !at.IsZero() {
				*at = at.Add(-d)
			}
		}
		for i := range s.Said {
			s.Said[i].At = s.Said[i].At.Add(-d)
		}
	})
}

const (
	moveBrief = `{"want":"The clinic open in the new building by March","bar":[{"must":"Open by March","quote":"open by March","there":"no"}],"size":"work","tell_them":"You want the clinic open by March.",
"holds":[{"rule":"No floor plan before the lease","quote":"lease first","until":"the lease is signed"}],
"do":[{"result":"Whether the lease allows a clinic","can_start":true,"who":"you"},{"result":"The floor plan","can_start":false,"who":"you"}]}`
)

const (
	onItsWay  = `{"job":"Move the clinic","in_hand":[{"what":"Reading the lease","without":"Whether they may move at all","course":"on its way"}],"say":"Fine, go on.","tell_them":"It is on its way."}`
	lostSight = `{"job":"Move the clinic into the new building","ends_in":"Patients in the new rooms","cause":"Nobody has rung the landlord",
"in_hand":[{"what":"Packing the archive","without":"The move","course":"on its way"},{"what":"Finding the fourteenth shade for the sign","without":"nothing","against":"lease first","course":"lost sight"}],
"open":"The lease, on a house that is not theirs yet","say":"Who cares about the sign? Where is the lease?","tell_them":"I told it to leave the sign and get the lease."}`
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

// What the user set is there when a helper begins, and what they say later gets to those that are at work, once.
func TestHelpersHearThem(t *testing.T) {
	st := onStage(t)
	change("claude", "s1", func(s *State) {
		s.Brief, _ = parseBrief(moveBrief, []Event{{Kind: "user", Text: "open by March, lease first"}})
		s.N, s.Given, s.Began, s.Looked = 1, 1, time.Now(), time.Now()
	})
	act := func(agent, tool, file string) Answer {
		return st.call("before", Call{Agent: agent, Tool: tool, Input: map[string]any{"file_path": file, "prompt": "Draw it"}})
	}
	if a := st.call("helper", Call{Agent: "a1"}); !strings.Contains(a.Tell, "No floor plan before the lease") {
		t.Error("a helper does not know what they set:", a.Tell)
	}
	if a := act("a1", "Agent", ""); !a.Allow || a.Deny != "" {
		t.Error("a helper that sends out another one has to ask:", a)
	}
	for _, agent := range []string{"a1", ""} {
		if a := act(agent, "mcp__rental__start_session", ""); a.Allow || a.Deny != "" {
			t.Errorf("somebody else's tool gets past the user's own rules by its name: %+v", a)
		}
	}
	st.reply.Store(moveBrief)
	time.Sleep(20 * time.Millisecond)
	st.call("news", Call{User: true, Text: "The dentist chair stays here."})
	st.busy.Wait()
	st.call("helper", Call{Agent: "a2"})
	for _, x := range []struct {
		agent, tool string
		told        bool
	}{{"a1", "Read", false}, {"a1", "Write", true}, {"a1", "Write", false}, {"a2", "Write", false}, {"old", "Write", false}, {"old", "Write", false}} {
		if a := act(x.agent, x.tool, "chairs.md"); strings.Contains(a.Deny, "> The dentist chair stays here.") != x.told || (a.Deny != "") != x.told {
			t.Errorf("%+v: %+v", x, a)
		}
	}
}

// A report or a letter is looked at before the session goes on. When it changes nothing, one small
// question is all it costs.
func TestRoutine(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	n := st.state().N
	st.calls.Store(0)
	st.reply.Store(`{"changes": false}`)
	st.call("news", Call{Text: "<task-notification> the painters are booked"})
	if a := st.write("todo.md"); a.Deny != "" || st.calls.Load() != 1 || st.state().N != n || strings.Contains(st.asked.Load().(string), "What they said") || !strings.Contains(st.asked.Load().(string), "the painters are booked") {
		t.Error("nothing new, yet it cost more than a small question:", a.Deny, st.calls.Load())
	}
	app := "<system-reminder>\nThe session \"Painters\" you started finished a turn.\n</system-reminder>\n<side-sessions-event>None is at work</side-sessions-event>"
	st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "host_synthetic", "message": cxObject{"content": app}})
	st.calls.Store(0)
	st.call("news", Call{User: true, Text: app}) // a hook cannot see that nobody typed it
	if a := st.write("todo.md"); a.Deny != "" || st.calls.Load() != 1 || strings.Contains(st.asked.Load().(string), "What they said") {
		t.Error("the app's own note costs as much as a word of the user's:", a.Deny, st.calls.Load())
	}
	st.reply.Store("I cannot say")
	st.calls.Store(0)
	st.call("news", Call{Text: "<task-notification> something about the lease"})
	st.busy.Wait()
	if st.write("todo.md"); !strings.Contains(st.asked.Load().(string), "What they said") {
		t.Error("no answer to the small question, and nobody asks the big one")
	}
	st.call("batch", Call{})
	answers := []string{`{"changes": true}`, strings.Replace(moveBrief, "by March\",\"bar", "in the old school by March\",\"bar", 1)}
	ask := st.h.ask
	st.h.ask = func(ctx context.Context, a State, b, c, in string) (string, error) {
		i := min(int(st.calls.Load()), 1)
		st.reply.Store(answers[i])
		return ask(ctx, a, b, c, in)
	}
	st.calls.Store(0)
	st.call("news", Call{Text: "<task-notification> the landlord does not allow a clinic"})
	st.busy.Wait()
	if a := st.write("todo.md"); a.Deny != "" || !strings.Contains(a.Tell, "What they want") || st.calls.Load() != 2 {
		t.Error("it changes everything, and the session does not hear of it:", a, st.calls.Load())
	}
}

func TestHelpers(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "<system-reminder>\nThe app made up a folder.\n</system-reminder>\nOpen by March, and nobody touches the X-ray machine."})
	st.write("todo.md")
	st.call("batch", Call{})
	if a := st.call("before", Call{Tool: "Agent", Input: map[string]any{"prompt": "Get three offers, into offers.md"}}); !a.Allow || a.Deny != "" {
		t.Errorf("%+v", a)
	}
	for _, depth := range []string{"a1", "a1/a2"} {
		if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: depth}); !strings.Contains(a.Tell, "nobody touches the X-ray machine") {
			t.Errorf("%s does not know what the user said: %+v", depth, a)
		} else if strings.Contains(a.Tell, "made up a folder") {
			t.Error("the app's words count as the user's:", a.Tell)
		}
	}
	for range 2 {
		if a := gate(st.h, Call{Event: "before", Session: "s1", Agent: "a1", Tool: "Write"}); a.Deny != "" {
			t.Error("a helper was held up")
		}
	}
	since := st.state().Active
	if gate(st.h, Call{Event: "before", Session: "s1", Agent: "a1", Tool: "Write"}); !st.state().Active.Equal(since) {
		t.Error("each action of each helper writes down that nothing has come")
	}
	for i := range 4 {
		st.call("news", Call{User: true, Text: fmt.Sprint(i, strings.Repeat(" and one more thing", 500))})
	}
	change("claude", "s1", func(s *State) { s.N, s.Given, s.Brief = 1, 1, Brief{Want: strings.Repeat("long ", 500)} })
	for _, room := range []int{0, 4500} {
		st.h.room = room
		if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: "a3"}); len([]rune(a.Tell)) > cmp.Or(room, roomMax) || !strings.Contains(a.Tell, "> 3 and") {
			t.Error("too long for the host, or the last words are missing:", len([]rune(a.Tell)))
		}
	}
}

// A helper goes out before the session has read its brief.
func TestSentOutEarly(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Lease first."})
	st.busy.Wait()
	if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: "a1"}); !strings.Contains(a.Tell, "No floor plan before the lease") {
		t.Error("it is not told what holds:", a.Tell)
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
	st.busy.Wait()
	st.grown.Store(0) // the map has heard of it already when it was sent back
	if a := st.call("stop", Call{Text: "Done."}); a.Wake != "" || st.grown.Load() != 1 {
		t.Error("a finished session was woken, or its result did not reach the tree", a.Wake)
	}
	change("claude", "s1", func(s *State) { s.N++ }) // a brief that came too late to be read
	if a := st.call("stop", Call{Text: "Done."}); a.Wake != "" {
		t.Error("woken with what was worked out before it was done:", a.Wake)
	}
	st.calls.Store(0)
	if a := st.call("stop", Call{Text: "As I said, done."}); a.Wake != "" || st.calls.Load() != 0 {
		t.Error("looked at again although nothing has happened since:", a.Wake, st.calls.Load())
	}
	st.reply.Store("I cannot say")
	st.call("news", Call{User: true, Text: "And the waiting room?"})
	st.busy.Wait()
	st.reply.Store(`{"leave": true}`)
	st.calls.Store(0)
	if st.call("stop", Call{Text: "It is upstairs."}); st.calls.Load() == 0 {
		t.Error("they spoke, nobody could think about it then, and nobody looks at the answer either")
	}
	st.reply.Store(moveBrief)
	stops := func(n int, does bool) int {
		change("claude", "s1", func(s *State) { s.Woken, s.Done = 0, false; s.acts() })
		for range n {
			if st.call("stop", Call{Text: "Done."}); does {
				time.Sleep(5 * time.Millisecond)
				change("claude", "s1", func(s *State) { s.acts() })
			}
		}
		return st.state().Woken
	}
	if n := stops(3, false); n != 1 {
		t.Errorf("woken %d times though it did nothing about it the first time", n)
	}
	if n := stops(roundsMax+2, true); n != roundsMax {
		t.Errorf("woken %d times without the user, at most %d", n, roundsMax)
	}
	if in := st.asked.Load().(string); !strings.Contains(in, fmt.Sprintf("sent back %d times", roundsMax-1)) {
		t.Error("the outsider does not know that it goes round in circles")
	}
}

// It was told what is missing, then handed the turn back without doing anything.
func TestStopAfterTheBrief(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	if a := st.call("stop", Call{Text: "There are two ways. Which one do you want?"}); !strings.Contains(a.Wake, "Whether the lease allows a clinic") {
		t.Errorf("%+v", a)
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
	a := st.call("stop", Call{Text: "Waiting for the offers.", Running: []Job{{What: "a build"}, {What: "three offers", File: file}}})
	<-done
	if !strings.Contains(a.Wake, "three offers") || time.Since(began) < 1500*time.Millisecond {
		t.Errorf("after %v: %+v", time.Since(began), a)
	}
	got := make(chan Answer)
	go func() {
		got <- st.call("stop", Call{Text: "Waiting.", Running: []Job{{What: "three offers", File: file}}})
	}()
	time.Sleep(150 * time.Millisecond)
	if !st.state().works() || st.calls.Load() != 0 {
		t.Error("a session that waits for its helper counts as idle, or as done")
	}
	select {
	case a := <-got:
		t.Fatal("woken twice for the same silence:", a.Wake)
	case <-time.After(2 * hangs):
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
	st.reply.Store(strings.Replace(st.reply.Load().(string), "It holds the machine", "It holds the machine, soon", 1))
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
	if a := st.write("todo.md"); !strings.Contains(a.Deny, `- Free Sundays — "Nothing on a Sunday"`) || !strings.Contains(a.Deny, "- No Sundays\n") || !strings.Contains(a.Deny, "> A, from user: Nothing on a Sunday") {
		t.Error("their note is forgotten by the next message:", a.Deny)
	}
	edit(t, st.root, "claude/11111111", Op{Do: "add", In: "A", Name: "The cellar"})
	for i := range 15 {
		edit(t, st.root, "user", Op{Do: "note", ID: "A1", Text: fmt.Sprintf("Box %d goes on the left", i)})
	}
	st.call("news", Call{User: true, Text: "And the crates?"})
	if st.busy.Wait(); !strings.Contains(st.asked.Load().(string), "Box 0 goes") {
		t.Error("they have written more there since, and the first of it is gone")
	}
}

// A question left on the part it works on changes nothing for the outsider. The session gets it all the same,
// once, also when it had stopped before that, and nothing it does is refused for it.
func TestLeftForIt(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`, "letter": `{"changes": false}`})
	edit(t, st.root, "claude/11111111", Op{Do: "add", ID: "m", Name: "The move"})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	change("claude", "s1", func(s *State) { s.Nodes = []string{"A"} })
	for i, stopped := range []bool{false, true} {
		if stopped {
			st.call("stop", Call{Text: "We are in."})
		}
		ask := fmt.Sprintf("Which movers did you take? (%d)", i)
		to := post(others(State{Root: st.root}), "codex/22222222", "A", ask)
		if st.busy.Wait(); (len(to) == 0) != stopped {
			t.Error("whoever asks is told the wrong thing about who gets it now:", to)
		}
		if stopped {
			st.call("news", Call{User: true, Text: "Go on."})
		}
		if a := st.write("todo.md"); !strings.Contains(a.Tell+a.Deny, ask) || (a.Deny != "") != stopped { // then they have spoken, and it comes with that
			t.Errorf("nobody told it, or it was held back for something that changes nothing: %v %+v", stopped, a)
		}
		st.call("batch", Call{})
		if a := st.write("todo.md"); a.Deny+a.Tell != "" {
			t.Error("told twice:", a)
		}
		st.call("batch", Call{})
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
	st.delay = 300 * time.Millisecond
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "We have to open by March"}})
	seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) { s.turn(true) })
	st.later(lookEvery - time.Minute)
	st.write("a.md")
	if st.calls.Load() != 0 {
		t.Error("too early")
	}
	st.later(2 * time.Minute)
	if a := st.write("a.md"); a.Deny != "" {
		t.Error("the look from time to time must not hold anything up")
	}
	await(st.h, st.state(), 3*time.Second, func(s State) bool { return s.N == 1 })
	if a := st.write("b.md"); !strings.Contains(a.Deny, `"open by March"`) {
		t.Errorf("%+v", a)
	}
}

// A new topic replaces the brief. The outsider still has the list of what was missing and ruled out, the
// session still reads it, and the limit is still enforced.
func TestOtherTopic(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. The lease first, then the plan."})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "We have to open by March. The lease first, then the plan."}})
	st.write("todo.md")
	st.call("batch", Call{})
	st.reply.Store(`{"want":"A sign over the door","bar":[{"must":"Blue","quote":"in blue","there":"no"}],"size":"small","tell_them":"A blue sign"}`)
	st.call("news", Call{User: true, Text: "Something else: a sign over the door, in blue."})
	a := st.write("sign.md")
	if in := st.asked.Load().(string); !strings.Contains(in, "1. owed since ") || !strings.Contains(in, ": Open by March") || !strings.Contains(a.Deny, "Still owed to them from before:\n- and also: Open by March\n") {
		t.Error("nobody remembers what they are still owed:", a.Deny)
	}
	if !strings.Contains(a.Deny, "- No floor plan before the lease (until the lease is signed)") {
		t.Error("what they have ruled out is forgotten once they speak of something else:", a.Deny)
	}
}

// The host may write the last reply down only after its hooks have run. The outsider judges just that reply.
func TestLastReply(t *testing.T) {
	st := onStage(t)
	ask := st.h.ask
	st.h.ask = func(ctx context.Context, a State, b, c, input string) (string, error) {
		if f, _ := os.ReadFile(statePath("claude", "s1")); strings.Contains(string(f), "Ab1Ab1") {
			t.Error("a key from the last reply or from a question is in a file of ours")
		}
		return ask(ctx, a, b, c, input)
	}
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "text", "text": "Let me see the lease first."}}}})
	st.reply.Store(`{"leave": true}`)
	st.write("todo.md")
	key := "sk-ant-api03-" + strings.Repeat("Ab1", 30)
	st.call("before", Call{Tool: "AskUserQuestion", Input: map[string]any{"questions": []any{map[string]any{"question": "Is " + key + " still in use?"}}}})
	st.call("stop", Call{Text: "The lease forbids a clinic, the key is " + key})
	if in := st.asked.Load().(string); strings.Count(in, "The lease forbids a clinic") != 1 {
		t.Error("the outsider did not get the reply it has to judge")
	}
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "text", "text": "The landlord has agreed after all."}}}})
	change("claude", "s1", func(s *State) { s.Done = false })
	if st.call("stop", Call{Text: "The landlord has agreed after all."}); strings.Count(st.asked.Load().(string), "The landlord has agreed after all.") != 1 {
		t.Error("it is there twice")
	}
}

// It asks them something it had to ask. They answer, and it hands back without having done a thing. That the
// question was fine does not mean that the work is done.
func TestAnsweredThenStops(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.reply.Store(`{"leave": true}`)
	if a := st.call("before", Call{Tool: "AskUserQuestion", Input: map[string]any{"questions": []any{map[string]any{"question": "Which of the two streets?"}}}}); a.Deny != "" {
		t.Fatal("a question it had to ask was held:", a.Deny)
	}
	if n := st.grown.Load(); n != 0 {
		t.Error("the tree was brought up to date in the middle of the work")
	}
	st.reply.Store(moveBrief)
	if a := st.call("stop", Call{Text: "Thank you, then it is Mill Street."}); !strings.Contains(a.Wake, "Whether the lease allows a clinic") {
		t.Errorf("nobody looked: %+v", a)
	}
}

// In the middle of the work they ask something else. The session answers and hands back. An answer is all
// that question needed, and the work is still owed. With nothing owed, nobody has to look at an answer.
func TestSideQuestion(t *testing.T) {
	for _, owed := range []bool{true, false} {
		st := onStage(t)
		st.reply.Store(moveBrief)
		st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
		st.write("todo.md")
		st.write("todo.md")
		st.reply.Store(map[bool]string{true: `{"want":"What the lease costs","size":"answer"}`, false: `{"want":"What the lease costs","size":"answer","done_with":[1]}`}[owed])
		st.call("news", Call{User: true, Text: "What does the lease cost, by the way?"})
		st.busy.Wait()
		if a := st.call("start", Call{}); strings.Contains(a.Tell, "Open by March") != owed {
			t.Error("after its memory was cut down, the work is", map[bool]string{true: "forgotten", false: "still there"}[owed])
		}
		st.reply.Store(moveBrief)
		st.calls.Store(0)
		a := st.call("stop", Call{Text: "1,200 a month."})
		if (a.Wake != "") != owed || (st.calls.Load() > 0) != owed {
			t.Errorf("owed: %v, looked: %d, woken: %q", owed, st.calls.Load(), a.Wake)
		}
	}
}
