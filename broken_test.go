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

func logged() string {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
	return string(b)
}

// Nothing can be written down: the disk is full, or a program sits on the file. They have to see that at once, and nobody may say that
// the reply had been looked at before.
func TestCannotWriteItDown(t *testing.T) {
	long := patience
	defer func() { patience = long }()
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		for _, broken := range []bool{true, false} {
			st := on(t)
			if patience = long; broken {
				patience = 20 * time.Millisecond              // nobody else holds it, so there is nothing to wait for
				os.MkdirAll(statePath("claude", "s1"), 0o755) // no file can be there
			}
			said := st.call("news", Call{User: true, Text: "Order the flour for Friday"})
			acts := st.write("order.md")
			st.call("stop", Call{Text: "The flour is ordered."})
			st.busy.Wait()
			for what, a := range map[string]Answer{"they speak": said, "it acts": acts} {
				if strings.Contains(a.Show, "could not write") != broken || a.Deny != "" {
					t.Errorf("%s, broken %v, %s: %+v", name, broken, what, a)
				}
			}
			if broken && strings.Contains(logged(), "it was done before") {
				t.Errorf("%s: the log says what is not so: %s", name, logged())
			}
		}
	}
}

// The host has changed what one field looks like. That one is lost and nothing else, least of all what they said.
func TestOneFieldIsDifferent(t *testing.T) {
	for name, call := range map[string]func([]byte) (Call, error){"claude": claudeCall, "codex": codexCall} {
		for _, field := range []string{"", "model", "cwd", "agent_id", "tool_name", "tool_input", "last_assistant_message", "background_tasks"} {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			in := cxObject{"hook_event_name": "UserPromptSubmit", "model": "some-model", "cwd": "/bakery", field: []any{cxObject{"id": 7}, 7}, "session_id": "s1", "transcript_path": "/r/s1.jsonl", "prompt": "Order the flour"}
			raw, _ := json.Marshal(in)
			c, err := call(raw)
			if err != nil || c.Event != "news" || !c.User || c.Text != "Order the flour" || c.Session != "s1" || c.Record != "/r/s1.jsonl" || (c.Model == "some-model") != (field != "model") || (c.Dir == "/bakery") != (field != "cwd") {
				t.Errorf("%s, %q: %+v %v", name, field, c, err)
			}
			if n := strings.Count(logged(), "\n"); (field == "model" || field == "cwd") && n != 1 || field == "" && n != 0 || strings.Contains(logged(), "flour") {
				t.Errorf("%s, %q, the log: %q", name, field, logged())
			}
		}
		if _, err := call([]byte(`{"hook_event_name":"UserPromptSubmit","prompt":"Order`)); err == nil {
			t.Error(name, "takes half a call for a whole one")
		}
	}
}

// What came of the work could not be put on the map. It is tried again, but not at every look.
func TestGrowsAgainLater(t *testing.T) {
	st, asked := onStage(t), 0
	change("claude", "s1", func(s *State) { s.Root, s.Record, s.Acted = st.root, st.path, time.Now() })
	reply, broke := "", errors.New("out of quota")
	st.h.ask = func(context.Context, State, string, string, string) (string, error) { asked++; return reply, broke }
	for range 3 {
		growNow(st.h, "s1")
	}
	if asked != 1 {
		t.Errorf("asked %d times in a row", asked)
	}
	change("claude", "s1", func(s *State) { s.Grows = s.Grows.Add(-2 * growMax) })
	reply, broke = `{"ops":[]}`, nil
	if growNow(st.h, "s1"); asked != 2 {
		t.Errorf("never tried again: %d", asked)
	}
	change("claude", "s1", func(s *State) { s.Acted = time.Now() })
	if growNow(st.h, "s1"); asked != 3 {
		t.Errorf("after one that went well the next has to wait: %d", asked)
	}
}

// A question is held back. They hear of the question and of what the outsider has to tell them; the session hears how it gets through.
func TestBothLinesAtAQuestion(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	asks := Call{Tool: "AskUserQuestion", Input: cxObject{"questions": []any{cxObject{"question": "Blue or green doors?"}}}}
	change("claude", "s1", func(s *State) { s.Began, s.Looked, s.Saw = time.Now(), time.Now(), time.Now() })
	a := st.call("before", asks)
	if !strings.Contains(a.Show, "Blue or green doors?") || !strings.Contains(a.Show, "You want the clinic open by March.") {
		t.Errorf("they see: %q", a.Show)
	}
	if !strings.Contains(a.Deny, "ask again") {
		t.Errorf("it does not know that it may: %q", a.Deny)
	}
	if a = st.call("before", asks); a.Deny != "" {
		t.Error("and it is not so:", a.Deny)
	}
}

// What was known about a session is gone and it is begun afresh. That leaves a line, and a session that is new leaves none.
func TestBrokenStateIsLogged(t *testing.T) {
	st := onStage(t)
	const says = "s1: what was written down about it"
	change("claude", "s1", func(s *State) { s.Seq = 4 })
	change("claude", "s1", func(s *State) {})
	if strings.Contains(logged(), says) {
		t.Error("nothing was broken:", logged())
	}
	os.WriteFile(statePath("claude", "s1"), []byte(`{"Sum":"00000000","ID":"s1","Seq":4}`+"\n"), 0o600)
	for range 2 {
		change("claude", "s1", func(s *State) {})
	}
	if n := strings.Count(logged(), says); n != 1 || st.state().ID != "s1" {
		t.Errorf("%d lines about it: %q", n, logged())
	}
}

// Whether a word names a file is on the disk and not in how it ends. Words of a sentence and addresses on the web name none.
func TestAnyFileTheyName(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "old.d"), 0o755)
	for _, name := range []string{"plan.py", "plan.log", "menu.v2.md", "license", "bakery"} {
		os.WriteFile(filepath.Join(dir, name), []byte("in "+name+": forty sacks"), 0o644)
	}
	for said, file := range map[string]string{
		"Run plan.py, please":                   "plan.py",
		"Why does it say that in plan.log?":     "plan.log",
		"把plan.py改成3.5版":                        "plan.py",
		"plan.py,v2.0 and no other":             "plan.py",
		"Print menu.v2.md":                      "menu.v2.md",
		"The bakery needs a license, e.g. ours": "",
		"Look in old.d at 3.5 or so":            "",
		"See https://example.org/plan.py":       "",
	} {
		lines := strings.Join(handed([]Event{{Kind: "user", Text: said}}, dir), "\n")
		if (file == "") != (lines == "") || !strings.Contains(lines, "in "+file) && file != "" {
			t.Errorf("%q: %q", said, lines)
		}
	}
	for _, no := range []string{"//example.org/plan.py", `\\nplan.stock\\nplan.py`} { // Windows would go and look for a computer of that name
		if p := at(dir, no); p != "" {
			t.Error("that counts as a file:", p)
		}
	}
	if share := `\\cellar\stock\plan.py`; !strings.HasSuffix(at(dir, share), share) {
		t.Error("a real one does not:", at(dir, share))
	}
	began := time.Now()
	handed([]Event{{Kind: "user", Text: strings.Repeat("oven.bake(", 20000)}}, dir)
	if took := time.Since(began); took > 5*time.Second {
		t.Error("something long without a space in it takes", took)
	}
}

// The file can be read, and nothing can be written into it. An action that was refused once would be refused for ever.
func TestRefusesNothingItCannotWriteDown(t *testing.T) {
	st := onStage(t)
	change("claude", "s1", func(s *State) { s.N, s.Brief = 1, Brief{Want: "Flour for Friday", Size: "work"} })
	real := put
	defer func() { put = real }()
	put = func(*os.File, []byte) error { return errors.New("the disk is full") }
	for range 2 {
		if a, ok := handOver(st.h, Call{Event: "before", Session: "s1", Tool: "Write"}, "change"); ok || a.Deny != "" {
			t.Error("held back, and nobody knows of it the next time:", a)
		}
	}
	change("claude", "s1", func(s *State) { s.Given = 1 })
	other := project(t)
	edit(t, other, "claude/2", Op{Do: "add", ID: "a", Name: "The other bakery"})
	turn := func() Answer {
		return st.call("before", Call{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(other, "a.md")}})
	}
	for range 2 {
		if a := turn(); a.Deny != "" {
			t.Error("held back for the other project, and nobody knows of it the next time:", a)
		}
	}
	put = real
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "No nuts"}})
	change("claude", "s1", func(s *State) {
		s.Told = map[string]time.Time{"a1": time.Now().Add(-time.Hour)}
		s.Said = []Words{{At: time.Now(), Text: "No nuts"}}
	})
	helper := func() Answer {
		return st.call("before", Call{Agent: "a1", Tool: "Write", Input: map[string]any{"file_path": filepath.Join(st.root, "a.md")}})
	}
	put = func(*os.File, []byte) error { return errors.New("the disk is full") }
	for range 2 {
		if a := helper(); a.Deny != "" {
			t.Error("a helper is held back for ever:", a)
		}
	}
	put = real
	if a := helper(); !strings.Contains(a.Deny, "No nuts") {
		t.Error("a helper does not hear what they have said since:", a)
	}
	if a := turn(); !strings.Contains(a.Deny, "The other bakery") {
		t.Error("it turns to another project and hears nothing of that:", a)
	}
	change("claude", "s1", func(s *State) { s.Given = 0 })
	if _, ok := handOver(st.h, Call{Event: "before", Session: "s1", Tool: "Write"}, "change"); !ok {
		t.Error("and now it never hears of it")
	}
}
