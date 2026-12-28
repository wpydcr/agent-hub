package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// inSession stands in for hooks/ask.js in session s1: it takes the questions of that one and lets answer write what comes of it.
func inSession(t *testing.T, answer func(q map[string]string, said string)) (dir string) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	dir = asksDir()
	os.MkdirAll(dir, 0o700)
	if answer == nil {
		return dir
	}
	os.WriteFile(filepath.Join(dir, "s1-here"), nil, 0o600)
	over := make(chan bool)
	t.Cleanup(func() { close(over) })
	go func() {
		for seen := map[string]bool{}; ; time.Sleep(10 * time.Millisecond) {
			select {
			case <-over:
				return
			default:
			}
			asks, _ := filepath.Glob(filepath.Join(dir, "s1-*.ask"))
			for _, f := range asks {
				var q map[string]string
				if b, _ := os.ReadFile(f); !seen[f] && json.Unmarshal(b, &q) == nil {
					seen[f] = true
					answer(q, strings.TrimSuffix(f, "ask")+"said")
				}
			}
		}
	}()
	return dir
}

// left counts what still stands there of the questions.
func left(dir string) (n int) {
	all, _ := os.ReadDir(dir)
	for _, f := range all {
		if !strings.HasSuffix(f.Name(), "-here") {
			n++
		}
	}
	return n
}

// The session puts the question to the model. No other program is started for it, and nothing of it stays on the disk.
func TestSessionAsks(t *testing.T) {
	for work, x := range map[string]struct{ writes, text, err string }{
		"a menu without nuts":  {`{"isAnswered":true,"text":"{\"leave\": true}","model":"some-model","usage":{"output_tokens":7}}`, `{"leave": true}`, ""},
		"subtitles for a film": {`{"isAnswered":false,"reason":"api-error","status":429,"error":"rate_limit"}`, "", "rate_limit"},
		"a move to the coast":  {`{"isAnswered":false,"reason":"api-error","status":null,"error":"unknown"}`, "", "api-error"},
		"a script for backups": {`{"isAnswered":true,"text":" "}`, "", "empty"},
	} {
		var got map[string]string
		dir := inSession(t, func(q map[string]string, said string) {
			got = q
			os.WriteFile(said, nil, 0o600) // it is taken; then half of it is there, then all
			time.Sleep(250 * time.Millisecond)
			os.WriteFile(said, []byte(x.writes[:len(x.writes)/2]), 0o600)
			time.Sleep(250 * time.Millisecond)
			os.WriteFile(said, []byte(x.writes), 0o600)
		})
		text, err := askClaude(t.Context(), State{ID: "s1"}, "some-model", "medium", "What do they want?\n\nMaterial:\n\n", work)
		if text != x.text || (err == nil) != (x.err == "") || err != nil && (!strings.Contains(err.Error(), x.err) || strings.Contains(err.Error(), "2.1.286")) {
			t.Errorf("%s: %q %v", work, text, err)
		}
		if got["model"] != "some-model" || got["effort"] != "medium" || got["material"] != work || got["system"] != apart("What do they want?") {
			t.Errorf("%s: the session was asked %v", work, got)
		}
		if got["prompt"] != "What do they want?\n\nMaterial:\n\n"+work {
			t.Errorf("%s: an ask.js from before, which knows nothing else, is asked %q", work, got["prompt"])
		}
		if n := left(dir); n != 0 {
			files, _ := os.ReadDir(dir)
			t.Errorf("%s: %d files are left: %v", work, n, files)
		}
	}
}

// It takes long, and by then something new has overtaken the question. The session has to see that nobody waits, or they pay for the answer.
func TestSessionAsksNoLonger(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	closed := make(chan struct{})
	dir := inSession(t, func(_ map[string]string, said string) {
		defer close(closed)
		f, err := os.Open(strings.TrimSuffix(said, "said") + "ask")
		if err != nil {
			t.Error(err)
			stop()
			return
		}
		defer f.Close()
		os.WriteFile(said, nil, 0o600)
		stop()
		time.Sleep(100 * time.Millisecond) // the session is still reading when cancellation arrives
	})
	if _, err := askClaude(ctx, State{ID: "s1"}, "m", "low", "Answer in a word.", "Paint the boat?"); err == nil {
		t.Error("an answer from nowhere")
	}
	<-closed
	if calls.Wait(); left(dir) != 0 {
		t.Error("the question still stands there")
	}
}

// Nobody in the session takes the question, and the command line is not signed in either. They read why, and are not sent to update
// or to sign in for nothing. What else keeps the command line from answering is told as it is.
func TestNobodyToAsk(t *testing.T) {
	defer func(a, b time.Duration) { claimMax, markWait = a, b }(claimMax, markWait)
	claimMax, markWait = 1500*time.Millisecond, 300*time.Millisecond
	self, _ := os.Executable()
	for name, x := range map[string]struct {
		here       bool
		exe, plays string
		says, not  string
	}{
		"an older version, a wedding":         {false, "", "", "older one has to be updated", "short of memory"},
		"it is slow, a tax form":              {true, "", "", "short of memory", "2.1.286"},
		"no login there, a garden":            {false, self, "Not logged in · Please run /login", "Signing in once more is not needed", "/login"},
		"slow and no login there, a timeline": {true, self, "Not logged in · Please run /login", "would not help", "/login"},
		"used up there, a novel":              {false, self, "You have reached your limit", "reached your limit", "2.1.286"},
	} {
		dir := inSession(t, nil)
		mark := filepath.Join(dir, "s1-here")
		if x.here {
			os.WriteFile(mark, nil, 0o600)
		}
		t.Setenv("AGENT_HUB_PLAY", "no claude")
		t.Setenv("AGENT_HUB_SAYS", x.plays)
		began := time.Now()
		askNobody(t)
		if took := time.Since(began); x.here != (took > claimMax) {
			t.Errorf("%s: it waited %s", name, took)
		}
		if exists(mark) {
			t.Errorf("%s: the next question waits as long for nobody", name)
		}
		if x.here {
			os.WriteFile(mark, nil, 0o600)
		}
		if _, err := askClaude(t.Context(), State{ID: "s1", Exe: x.exe}, "m", "low", "Answer in a word.", "Book the hall?"); err == nil || !strings.Contains(err.Error(), x.says) || strings.Contains(err.Error(), x.not) || left(dir) != 0 {
			t.Errorf("%s: %v, %d files left", name, err, left(dir))
		}
	}
}

func askNobody(t *testing.T) {
	if _, there, err := askSession(t.Context(), "s1", "m", "low", "Answer in a word.", "Book the hall?"); there || err == nil {
		t.Error("somebody took it")
	}
}

// A session that is still opening takes what already waits for it. No hook has to have been told of it before.
func TestSessionComesLater(t *testing.T) {
	dir := inSession(t, nil)
	time.AfterFunc(time.Second, func() {
		os.WriteFile(filepath.Join(dir, "s1-here"), nil, 0o600)
		time.Sleep(3 * time.Second) // and it is slow to look
		for _, f := range must(filepath.Glob(filepath.Join(dir, "s1-*.ask"))) {
			os.WriteFile(strings.TrimSuffix(f, "ask")+"said", []byte(`{"isAnswered":true,"text":"two boats"}`), 0o600)
		}
	})
	if text, err := askClaude(t.Context(), State{ID: "s1"}, "m", "low", "Answer in a word.", "How many boats?"); text != "two boats" {
		t.Error(text, err)
	}
}

func must[T any](v T, _ error) T { return v }

// Tests and made-up command lines often run inside a session. Whatever that one has handed down to them, no question of theirs gets
// to it: they have a session and a folder of their own.
func TestStaysOutOfTheirSession(t *testing.T) {
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(asksDir(), filepath.Join(home, ".agent-hub")) {
		t.Fatal("the tests ask in the real folder:", asksDir())
	}
	defer func(d time.Duration) { markWait = d }(markWait)
	markWait = 300 * time.Millisecond
	dir := inSession(t, func(_ map[string]string, said string) {
		os.WriteFile(said, []byte(`{"isAnswered":true,"text":"at their cost"}`), 0o600)
	})
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	t.Setenv("AGENT_HUB_ASKS", filepath.Join(dir, "s1-")) // what version 26p handed down
	for _, id := range []string{"", "s2", "s"} {
		if text, err := askClaude(t.Context(), State{ID: id}, "m", "low", "Answer in a word.", "Which school?"); err == nil {
			t.Errorf("session %q got %q from another one", id, text)
		}
	}
}

// What somebody who was killed has left there goes, and what is being asked now stays. So do the marks, longer.

// The module and this program meet in a folder and in how the files are called.
func TestModuleKnowsThePlace(t *testing.T) {
	js, _ := os.ReadFile("hooks/ask.js")
	hooks, _ := os.ReadFile("hooks/hooks.json")
	for in, all := range map[string][]string{string(js): {"'AGENT_HUB_HOME'", "/.agent-hub`", "/" + filepath.Base(asksDir()) + "/", "-here`", "'.ask'", "'said'", "'.line'"}, string(hooks): {`"modules": ["./ask.js"]`}} {
		for _, s := range all {
			if !strings.Contains(in, s) {
				t.Error("nothing says", s)
			}
		}
	}
}

// Nobody can think, message after message and reply after reply. They read why once, and once more when it had worked in between.
func TestToldOnceThatNobodyThinks(t *testing.T) {
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		for _, acts := range []bool{true, false} { // or it only answers
			st := on(t)
			for _, day := range []string{"on the first day", "after it had worked again"} {
				n := 0
				st.reply.Store("")
				for _, row := range []string{"one", "two", "three"} {
					said := st.call("news", Call{User: true, Text: "Water the orchard, row " + row}).Show
					if acts {
						said += st.write(row + ".md").Show
					}
					n += strings.Count(said+st.call("stop", Call{Text: "Done."}).Show, "could not")
					st.busy.Wait()
				}
				st.reply.Store(`{"leave": true}`)
				n += strings.Count(st.call("news", Call{User: true, Text: "And the hedge"}).Show, "could not")
				if st.busy.Wait(); n != 1 {
					t.Errorf("%s, acts %v, %s they are told %d times", name, acts, day, n)
				}
			}
		}
	}
}

// The desktop app folds up what a hook shows, so each line for them is left for the module as well: once, at once, also by a hook that
// cannot show them anything, and without what is secret.

// Whoever writes the answer may still have the file open when it is read. It goes all the same.
func TestAnswerStillOpen(t *testing.T) {
	dir := inSession(t, func(_ map[string]string, said string) {
		f := must(os.Create(said))
		f.WriteString(`{"isAnswered":true,"text":"The hall is free."}`)
		time.Sleep(600 * time.Millisecond)
		f.Close()
	})
	if text, err := askClaude(t.Context(), State{ID: "s1"}, "some-model", "low", "Answer in a word.", "Is the hall free?"); text != "The hall is free." || err != nil {
		t.Fatal(text, err)
	}
	if n := left(dir); n != 0 {
		t.Error("what was said stays on the disk")
	}
}
