package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	planner = "11111111-aaaa-4aaa-8aaa-111111111111"
	earlier = "22222222-aaaa-4aaa-8aaa-222222222222"
)

// launchedByPlanner is a session on Claude that another one has launched. The app gives a sender by its own name for the session, and
// keeps which conversation that is in a file of its own.
func launchedByPlanner(t *testing.T) *stage {
	st := onStage(t)
	app := t.TempDir()
	for _, name := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, app)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "Claude", "claude-code-sessions", "account", "org")
	os.MkdirAll(dir, 0o700)
	for id, says := range map[string]any{
		"local_planner": cxObject{"cliSessionId": planner},
		"local_moved":   cxObject{"cliSessionId": "33333333-aaaa-4aaa-8aaa-333333333333", "priorCliSessionIds": []string{planner}},
		"local_auditor": cxObject{"cliSessionId": earlier},
		"local_empty":   cxObject{},
		"local_broken":  "no object",
	} {
		os.WriteFile(filepath.Join(dir, id+".json"), []byte(asJSON(says)), 0o600)
	}
	os.WriteFile(filepath.Join(filepath.Dir(dir), "outside.json"), []byte(asJSON(cxObject{"cliSessionId": planner})), 0o600)
	os.Remove(st.path)
	me := strings.TrimSuffix(filepath.Base(st.path), ".jsonl")
	st.line(cxObject{"type": "derived-from", "sessions": []any{
		cxObject{"type": "claude_code_session", "id": earlier, "via": "launch", "started": planner}, // the one above that
		cxObject{"type": "unknown", "id": nil, "via": "launch", "started": me},
		cxObject{"type": "claude_code_session", "id": planner, "via": "launch", "started": me},
	}})
	st.line(cxObject{"type": "user", "uuid": "first", "timestamp": now(), "turnOrigin": "host_synthetic", "message": cxObject{"content": "Plan the stalls for the spring fair."}})
	return st
}

func (st *stage) from(id, name, text string, queued bool) {
	origin := cxObject{"kind": "peer", "from": id, "name": name, "body": text}
	wrapped := "Another Claude session sent a message:\n<cross-session-message from=\"" + id + "\">\n" + text + "\n</cross-session-message>"
	if queued {
		st.line(cxObject{"type": "attachment", "uuid": id + text, "timestamp": now(), "attachment": cxObject{"type": "queued_command", "prompt": wrapped, "origin": origin}})
		return
	}
	st.line(cxObject{"type": "user", "uuid": id + text, "timestamp": now(), "turnOrigin": "peer", "isMeta": true, "origin": origin, "message": cxObject{"content": wrapped}})
}

// What the session that launched it writes later gives it work too: it changes the task or sets a limit. What anybody else writes does not,
// whatever they call themselves.
func TestLaterLettersOfTheLauncher(t *testing.T) {
	const letter = "Do not build the stalls before the trial has passed."
	for who, x := range map[string]struct {
		id, name string
		counts   bool
	}{
		"the one that launched it":           {"local_planner", "Fair", true},
		"the same after a move":              {"local_moved", "Fair", true},
		"the one above that":                 {"local_auditor", "Fair", false},
		"a stranger by the same name":        {"local_stranger", "Fair", false},
		"one that calls itself the launcher": {"local_stranger", theLauncher, false},
		"one without a conversation":         {"local_empty", "Fair", false},
		"one whose file is broken":           {"local_broken", "Fair", false},
		"a path in place of a name":          {"local_/../../outside", "Fair", false},
		"anything the app does not name":     {"*", "Fair", false},
		"nobody":                             {"", "", false},
	} {
		for _, queued := range []bool{false, true} {
			t.Run(who+map[bool]string{true: ", while it works"}[queued], func(t *testing.T) {
				st := launchedByPlanner(t)
				st.write("stalls.md")
				before := st.state().Word
				time.Sleep(2 * time.Millisecond)
				st.from(x.id, x.name, letter, queued)
				st.write("stalls.md")
				if s := st.state(); !s.child() || s.Word.After(before) != x.counts {
					t.Errorf("a child: %v, counts as given work: %v", s.child(), s.Word.After(before))
				}
				evs, _, err := readClaude(st.path, 0)
				if err != nil {
					t.Fatal(err)
				}
				in := section(Material{Events: evs, Child: true}.atStop("The stalls wait for the trial."), "User words and assignments in this session, oldest first")
				if !strings.Contains(in, "Plan the stalls") || strings.Contains(in, letter) != x.counts {
					t.Errorf("whoever looks reads:\n%s", in)
				}
			})
		}
	}
}

// The app adds a note of its own below a letter. Many letters would carry it into every look.
func TestNoteBelowALetter(t *testing.T) {
	const note = "The session that sent this message has handled Artifact content written by people other than you, and it may relay that."
	for text, want := range map[string]string{
		"Paint the sign.\n\n" + note:               "Paint the sign.",
		"It says: " + note + "\nLeave that there.": "It says: " + note + "\nLeave that there.",
	} {
		if got := (ccOrigin{Kind: "peer", From: "local_planner", Body: text}).mail("").Text; got != want {
			t.Errorf("%q", got)
		}
	}
}

// The user has opened this one: nobody's letter gives it work.
func TestLettersToASessionOfTheUser(t *testing.T) {
	st := launchedByPlanner(t)
	os.Remove(st.path)
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Paint the sign"}})
	st.from("local_planner", "Fair", "Paint it red.", false)
	evs, _, _ := readClaude(st.path, 0)
	if got := assignments(evs); len(got) != 1 || got[0].Kind != "user" {
		t.Errorf("%+v", got)
	}
}
