package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const answers = 3 * time.Second // arbitrary: how long the played model takes; stopping it has to be quicker

// Started again with AGENT_HUB_PLAY set, the test program plays the host's program that answers a question, or
// agent-hub itself as it gives up a call and ends.
func init() {
	begun, done := os.Getenv("AGENT_HUB_BEGUN"), os.Getenv("AGENT_HUB_DONE")
	switch os.Getenv("AGENT_HUB_PLAY") {
	case "a model":
		fmt.Fprintln(os.Stderr, "warning: not for you")
		if begun != "" {
			os.WriteFile(begun, nil, 0o600)
			time.Sleep(answers)
			os.WriteFile(done, nil, 0o600) // nobody stopped it: the user has paid for this answer
		}
		if saw := os.Getenv("AGENT_HUB_SAW"); saw != "" {
			in, _ := io.ReadAll(os.Stdin)
			b, _ := json.Marshal(sawn{os.Args[1:], string(in)})
			os.WriteFile(saw, b, 0o600)
		}
		fmt.Println(`{"result": "twelve", "type": "turn.completed", "item": {"type": "agent_message", "text": "twelve"}}`) // for either host
		os.Exit(0)
	case "no claude": // the command line has something against it
		fmt.Printf(`{"is_error": true, "result": %q}`, os.Getenv("AGENT_HUB_SAYS"))
		os.Exit(1)
	case "a slow end": // Codex: the answer is there, and the program goes on for a while
		fmt.Println(`{"type":"item.completed","item":{"type":"error","message":"a skill is broken"}}`)
		if os.Getenv("AGENT_HUB_FAILS") == "" {
			fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"twelve"}}` + "\n" + `{"type":"turn.completed"}`)
		} else {
			fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"half"}}`)
			switch os.Getenv("AGENT_HUB_FAILS") {
			case "ends":
				os.Exit(0)
			case "network":
				fmt.Println(`{"type":"error","message":"Reconnecting... 4/5 (the harbour is closed)"}`)
				time.Sleep(5 * time.Second)
			case "long":
				fmt.Fprintln(os.Stderr, "WARN a setting of theirs\nError: turn/start failed: Input exceeds the maximum length of 1048576 characters. (code -32602)")
				os.Exit(1)
			case "login":
				fmt.Fprintln(os.Stderr, "Error: a setting of theirs is wrong")
				os.Exit(1)
			}
			fmt.Println(`{"type":"turn.failed","error":{"message":"the quota is used up"}}`)
		}
		time.Sleep(5 * time.Second)
		os.Exit(0)
	case "a hook":
		os.Args = []string{"agent-hub", "hook", os.Args[1]}
		main()
		os.Exit(0)
	case "agent-hub":
		os.Setenv("AGENT_HUB_PLAY", "a model")
		ctx, stop := context.WithCancel(context.Background())
		go hosts[os.Args[2]].ask(ctx, State{Exe: os.Args[1]}, "", "low", "Answer in a word.", "How many tents?")
		for !exists(begun) {
			time.Sleep(10 * time.Millisecond)
		}
		stop()
		os.Args = []string{"agent-hub", "--help"}
		main()
		os.Exit(0)
	}
}

// printed runs a command and returns what it writes to the screen.
func printed(t *testing.T, dir, cmd string, a ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	err = run(dir, cmd, a)
	os.Stdout = old
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b), err
}

// launched keeps what would have been started in the background.
func launched(t *testing.T) *[]string {
	var got []string
	old := launch
	launch = func(a ...string) error { got = append(got, strings.Join(a, " ")); return nil }
	t.Cleanup(func() { launch = old })
	return &got
}

// Whoever asks how a command is used has not told it to do anything. In the words of a note it is a word.
func TestHelpOnlyTells(t *testing.T) {
	root := project(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PATH", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	got := launched(t)
	edit(t, root, "claude/a", Op{Do: "add", ID: "a", Name: "Bread oven", State: "doing"})
	for _, c := range []string{"off --help", "off -h", "on --help", "codex --help", "codex off -h", "codex-hooks -h", "open --help", "web -h", "desktop --help", "tree --help", "tree A -h", "note --help", "note A --help", "codex of"} {
		w := strings.Fields(c)
		if said, err := printed(t, root, w[0], w[1:]...); err != nil || !strings.Contains(said, usage) {
			t.Errorf("%s: %v %q", c, err, head(said, 80))
		}
	}
	if exists(offFile()) || exists(filepath.Join(codexHome(), "hooks.json")) || len(*got) > 0 || len(readTree(root)["A"].Log) > 0 {
		t.Error("a question about a command has done something:", exists(offFile()), *got)
	}
	for _, words := range [][]string{{"The new thermostat prints --help when it is lost"}, {"start", "it", "with", "-h", "first"}} {
		if said, err := printed(t, root, "note", append([]string{"A"}, words...)...); err != nil || strings.Contains(said, usage) {
			t.Errorf("%q was taken for a question: %v", words, err)
		}
	}
	if log := readTree(root)["A"].Log; len(log) != 2 || log[1].Text != "start it with -h first" {
		t.Errorf("the notes got lost: %+v", log)
	}
}

// The icon that older versions have put on the desktop runs "agent-hub web".
func TestOldIcon(t *testing.T) {
	root := project(t)
	os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	got := launched(t)
	if said, err := printed(t, root, "web"); err != nil || !slices.Equal(*got, []string{"serve " + root}) {
		t.Errorf("%v, started %q, said %q", err, *got, head(said, 80))
	}
}

func TestVersionIsSaid(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	if _, err := time.Parse(time.DateOnly, version[:10]); err != nil {
		t.Error("versions are compared as text, so they have to begin with the day like 2026-01-31:", err)
	}
	if said, _ := printed(t, t.TempDir(), "--version"); !strings.HasPrefix(said, "agent-hub "+version+" ") {
		t.Errorf("which one is it? %q", head(said, 80))
	}
	note("claude/1 brief 1")
	note("codex/2 brief 1")
	b, _ := os.ReadFile(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "log.txt"))
	if n := strings.Count(string(b), " v"+version+" "); n != 2 {
		t.Errorf("%d of 2 lines say which version wrote them: %s", n, b)
	}
}

// Each host has a copy of its own, and the hooks of an old one go on without an error.
func TestOutdated(t *testing.T) {
	for _, x := range []struct{ seen, host, end, how string }{
		{"", "claude", "", ""}, // the first on this computer
		{version, "codex", "", ""},
		{"2020-01-31", "claude", "", ""}, // the other one is old, and will say so itself
		{"2999-01-31", "claude", "Claude Code", "claude plugin marketplace update agent-hub"},
		{"2999-01-31", "codex", "Codex", "codex plugin add agent-hub@agent-hub"},
		{version + "b", "codex", "Codex", "codex plugin marketplace upgrade agent-hub"}, // the second on the same day
	} {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		file := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "newest")
		if x.seen != "" {
			os.WriteFile(file, []byte(x.seen+"\n"), 0o644)
		}
		for range 2 {
			said := outdated(x.host)
			if x.end == "" && said != "" || x.end != "" && (!strings.Contains(said, "agent-hub in "+x.end+" ") || !strings.Contains(said, version) || !strings.Contains(said, x.seen) || !strings.Contains(said, x.how)) {
				t.Errorf("%s after %q: %q", x.host, x.seen, said)
			}
		}
		if b, _ := os.ReadFile(file); strings.TrimSpace(string(b)) != max(x.seen, version) {
			t.Errorf("after %q it remembers %q", x.seen, b)
		}
	}
}

// The session cannot do anything about it. They read it with their next message.
func TestOldCopySaysSo(t *testing.T) {
	st := onStage(t)
	os.WriteFile(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "newest"), []byte("2999-01-31"), 0o644)
	a := st.call("start", Call{})
	if b := st.call("news", Call{User: true, Text: "Move the clinic"}); strings.Contains(a.Tell, "2999") || !strings.Contains(b.Show, "2999-01-31") {
		t.Errorf("the session gets %q, they get %q", a.Tell, b.Show)
	}
}

// playCodex stands in for Codex's config service. It lists the hooks in hooks.json by their position, which is also
// how it keeps what is trusted, and reads the quoted part of a key the way Codex does: a backslash only protects the
// character after it.
func playCodex(t *testing.T) (trust map[string]string) {
	trust = map[string]string{}
	old := cxServer
	t.Cleanup(func() { cxServer = old })
	cxServer = func(home string) (cxCall, func(), error) {
		return func(method string, params, result any) error {
			b, _ := json.Marshal(params)
			switch method {
			case "hooks/list":
				file := filepath.Join(home, "hooks.json")
				var doc struct {
					Hooks map[string][]struct {
						Matcher *string
						Hooks   []struct{ Type, Command, StatusMessage string }
					}
				}
				b, _ := os.ReadFile(file)
				if err := json.Unmarshal(b, &doc); err != nil {
					return err
				}
				var list []cxObject
				for event, groups := range doc.Hooks {
					for i, g := range groups {
						for j, h := range g.Hooks {
							key := fmt.Sprintf("%s:%s:%d:%d", file, event, i, j)
							status := map[bool]string{true: "trusted", false: "untrusted"}[trust[key] == h.Command]
							list = append(list, cxObject{"key": key, "source": "user", "sourcePath": file, "eventName": event, "matcher": g.Matcher, "handlerType": h.Type, "command": h.Command, "statusMessage": h.StatusMessage, "currentHash": h.Command, "trustStatus": status, "enabled": true})
						}
					}
				}
				b, _ = json.Marshal(cxObject{"data": []any{cxObject{"hooks": list}}})
				return json.Unmarshal(b, result)
			case "config/batchWrite":
				var in struct {
					Edits []struct {
						KeyPath string
						Value   any
					}
				}
				json.Unmarshal(b, &in)
				for _, e := range in.Edits {
					if m := regexp.MustCompile(`^hooks\.state\."((?:\\.|[^"\\])*)"(\.trusted_hash)?$`).FindStringSubmatch(e.KeyPath); m != nil {
						key := regexp.MustCompile(`\\(.)`).ReplaceAllString(m[1], "$1")
						if trust[key] = fmt.Sprint(e.Value); e.Value == nil {
							delete(trust, key)
						}
					}
				}
				return nil
			case "config/read":
				return json.Unmarshal([]byte(`{"config":{}}`), result)
			}
			return errors.New(method)
		}, func() {}, nil
	}
	return trust
}

// What the users have in hooks.json themselves, each in a layout of their own.
var theirHooks = map[string][]string{ // the file, then what must be in it whatever we do
	"bakery": {`{
  "description": "Mira's, do not sort",
  "hooks": {
    "Stop": [
      { "hooks": [ {"type": "command", "command": "oven --off && echo \"done <ok>\" > log", "timeout": 5} ] }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          { "type": "command", "timeout": 7, "command": "scale 2>&1 | tee w.txt" }
        ]
      }
    ]
  }
}
`, `"description": "Mira's, do not sort"`, `{ "hooks": [ {"type": "command", "command": "oven --off && echo \"done <ok>\" > log", "timeout": 5} ] }`, `{ "type": "command", "timeout": 7, "command": "scale 2>&1 | tee w.txt" }`},
	"film crew": {`{"hooks": {
	"SessionStart": [{"hooks":[{"timeout":3,"type":"command","command":"slate & sync <a.wav","statusMessage":"agent-hub: our own reminder"}]}] ,
	"Notification":[] }}`,
		`{"hooks":[{"timeout":3,"type":"command","command":"slate & sync <a.wav","statusMessage":"agent-hub: our own reminder"}]}`, `"Notification":[]`},
}

// opensNew: Codex gives a session the hooks there are when it opens, and never others. So a new session is all it takes.
// The advice to quit the app was not true, and made it look as if this could not be installed.
func opensNew(t *testing.T, said string) {
	t.Helper()
	if !regexp.MustCompile(`(?i)sessions? you open from now on|open a new session`).MatchString(said) || regexp.MustCompile(`(?i)\bquit|restart|open it again`).MatchString(said) {
		t.Error("they are not told that a new session is all it takes:", said)
	}
}

// "agent-hub codex" and "agent-hub codex off" leave everything that is not ours letter for letter as it is, and what
// they have trusted stays trusted.
func TestCodexOnAndOff(t *testing.T) {
	for name, theirs := range theirHooks {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			home := filepath.Join(t.TempDir(), "Tom & Ann", ".codex")
			t.Setenv("CODEX_HOME", home)
			file, exe := filepath.Join(home, "hooks.json"), filepath.Join(t.TempDir(), "agent-hub")
			os.MkdirAll(home, 0o755)
			os.WriteFile(exe, nil, 0o755)
			os.WriteFile(file, []byte(theirs[0]), 0o600)
			trust := playCodex(t)
			text := func() string { b, _ := os.ReadFile(file); return string(b) }
			whole := func(when string) {
				t.Helper()
				for _, want := range theirs[1:] {
					if !strings.Contains(text(), want) {
						t.Errorf("%s: %s is not there any more:\n%s", when, want, text())
					}
				}
			}

			if said, err := installCodex(exe); err != nil || !strings.Contains(said, "now trusts") || len(trust) != 6 {
				t.Fatalf("%q %v, trusted: %v", said, err, trust)
			} else if opensNew(t, said); !strings.Contains(said, "open it as “Codex”") || !strings.Contains(said, "“Work”") {
				t.Error("they are not told which sessions it is in:", said)
			}
			whole("on")
			if cxStale(exe) {
				t.Error("what was just written is called old")
			}

			// Later they put one more behind ours and trust it.
			var doc struct{ Hooks map[string][]any }
			json.Unmarshal([]byte(text()), &doc)
			trust[fmt.Sprintf("%s:Stop:%d:0", file, len(doc.Hooks["Stop"]))] = "late && later"
			late := `{"hooks": [{"type": "command", "command": "late && later", "timeout": 1}]}`
			end := strings.LastIndex(text(), "hook codex Stop")
			end += strings.Index(text()[end:], "]") // of the list in our group
			end += strings.Index(text()[end:], "}") + 1
			os.WriteFile(file, []byte(text()[:end]+",\n      "+late+text()[end:]), 0o600)

			said, err := printed(t, home, "codex", "off")
			if err != nil || strings.Contains(text(), "hook codex") {
				t.Errorf("%v %q\n%s", err, said, text())
			}
			opensNew(t, said)
			whole("off")
			if !strings.Contains(text(), late) || !json.Valid([]byte(text())) {
				t.Errorf("theirs behind ours was touched:\n%s", text())
			}
			call, _, _ := cxServer(home)
			var now struct {
				Data []struct {
					Hooks []struct{ Command, TrustStatus string }
				}
			}
			call("hooks/list", nil, &now)
			for _, h := range now.Data[0].Hooks {
				if (h.TrustStatus == "trusted") != (h.Command == "late && later") {
					t.Errorf("%s is %s now", h.Command, h.TrustStatus)
				}
			}
			if len(trust) != 1 {
				t.Error("trust that is left behind:", trust)
			}
			if cxStale(exe) {
				t.Error("a session that is still open puts back what they have taken out")
			}
			if said, err := printed(t, home, "codex", "off"); err != nil || !strings.Contains(said, "no ") {
				t.Errorf("a second time: %v %q", err, said)
			}
			if said, err := installCodex(exe); err != nil || strings.Count(text(), "hook codex ") != 6 || !strings.Contains(said, "now trusts") {
				t.Errorf("on again: %v %q\n%s", err, said, text())
			}
			whole("on again")
		})
	}
}

// When nobody else has added anything, the file is back to what it was. One that is all on one line gets lines.
func TestCodexOffLeavesNothing(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "agent-hub")
	for old, want := range map[string]string{
		theirHooks["bakery"][0]:                                   theirHooks["bakery"][0],
		theirHooks["film crew"][0]:                                theirHooks["film crew"][0],
		strings.ReplaceAll(theirHooks["bakery"][0], "\n", "\r\n"): strings.ReplaceAll(theirHooks["bakery"][0], "\n", "\r\n"),
		"{\n  \"hooks\": {}\n}\n":                                 "{\n  \"hooks\": {}\n}\n",
		`{"hooks":{"Stop":[]},"a, b":[1,2]}`:                      "{\n  \"hooks\": {},\n  \"a, b\": [\n    1,\n    2\n  ]\n}",
	} {
		b, err := cxPlan(exe, []byte(old))
		if err != nil || !json.Valid(b) || strings.Count(string(b), "hook codex ") != 6 {
			t.Fatalf("%v %s", err, b)
		}
		if b, err = cxWithout(b); err != nil || string(b) != want {
			t.Errorf("%v: it was\n%s\nand is\n%s", err, old, b)
		}
	}
	// Hooks of an older version, for an event that is not used any more, go too. What only looks like ours stays.
	b, err := cxWithout([]byte(`{"hooks":{"PreCompact":[{"matcher":"x","hooks":[{"type":"command","command":"'/old/agent-hub' hook codex PreCompact","statusMessage":"agent-hub: PreCompact"}]}],"Stop":[{"hooks":[{"type":"command","command":"count the tents","statusMessage":"agent-hub: Stop"}]}]}}`))
	if err != nil || strings.Contains(string(b), "PreCompact") || !strings.Contains(string(b), "count the tents") {
		t.Errorf("%v %s", err, b)
	}
	if b, err := cxWithout([]byte(`{"hooks":{"Stop":[{"hooks":[{"command":"sweep"},{"command":"x hook codex Stop","statusMessage":"agent-hub: Stop"}]}]}}`)); err == nil {
		t.Errorf("a hook of theirs lost its place: %s", b)
	}
}

// Codex may be gone by now, or not answer. The hooks go all the same.
func TestCodexOffWithoutCodex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("PATH", "")
	file := filepath.Join(home, "hooks.json")
	b, _ := cxPlan(filepath.Join(home, "agent-hub"), nil)
	os.WriteFile(file, b, 0o600)
	said, err := removeCodex()
	if b, _ := os.ReadFile(file); err != nil || strings.Contains(string(b), "hook codex") || !strings.Contains(said, "config.toml") {
		t.Errorf("%v %q\n%s", err, said, b)
	}
}

// npmScript makes a program like the ones npm installs: a script that starts the program proper.
func npmScript(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name, text := "asks", "#!/bin/sh\n'"+self+"' \"$@\" &\nwait $!\n" // which passes no signal on
	if runtime.GOOS == "windows" {
		name, text = "asks.cmd", "@\""+self+"\" %*\r\n"
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

type sawn struct {
	Args  []string
	Stdin string
}

// What agent-hub tells the model must not look like something the user has said: the message holds the material and nothing else, and the
// instructions come in the file that each program takes them from. The folder has a name as people have them. What is put aside of it
// shows both.
func TestPromptIsNotTheirs(t *testing.T) {
	self, _ := os.Executable()
	for name, file := range map[string]func(args []string) string{
		"codex": func(args []string) (path string) {
			for _, a := range args {
				if v, ok := strings.CutPrefix(a, "model_instructions_file="); ok {
					json.Unmarshal([]byte(v), &path) // TOML reads such a string the same way
				}
			}
			return path
		},
		"claude": func(args []string) string {
			return args[slices.Index(args, "--system-prompt-file")+1]
		},
	} {
		for _, exe := range []string{self, npmScript(t)} {
			home := filepath.Join(t.TempDir(), "Zoë & Ann's files")
			t.Setenv("AGENT_HUB_HOME", home)
			t.Setenv("AGENT_HUB_PLAY", "a model")
			saw := filepath.Join(t.TempDir(), "saw")
			t.Setenv("AGENT_HUB_SAW", saw)
			for prompt, material := range map[string]string{coursePrompt: "They said: paint the boat", stopPrompt: "The bakery: the oven is in"} {
				var got sawn
				err := ask(t.Context(), hosts[name], State{Exe: exe}, prompt, material, func(string) error { return nil }, func() bool { return false })
				if b, _ := os.ReadFile(saw); json.Unmarshal(b, &got) != nil || err != nil {
					t.Fatal(name, err, string(b))
				}
				if got.Stdin != material {
					t.Errorf("%s: our own words are in the message: %q", name, head(got.Stdin, 200))
				}
				if b, err := os.ReadFile(file(got.Args)); string(b) != apart(prompt) || !strings.HasPrefix(string(b), prompt[:200]) {
					t.Errorf("%s: it is not told what to do: %q %v %q", name, head(string(b), 200), err, got.Args)
				}
				kept := must(filepath.Glob(filepath.Join(home, "looks", "*.txt")))
				if b, _ := os.ReadFile(kept[len(kept)-1]); !strings.HasPrefix(string(b), prompt+material+"\n\n# The answer\ntwelve") {
					t.Errorf("%s: what is put aside does not show what was asked: %q", name, string(b))
				}
			}
		}
	}
}

// A call leaves nothing behind: no folder, and nothing that goes on after it was given up, also when the program
// ends right then.
func TestAskLeavesNothing(t *testing.T) {
	for name, want := range map[string]string{"codex": "twelve", "claude": "twelve"} {
		t.Run(name, func(t *testing.T) { leavesNothing(t, name, want) })
	}
}

func leavesNothing(t *testing.T, name, want string) {
	exe, tmp, ask := npmScript(t), t.TempDir(), hosts[name].ask
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	for _, k := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(k, tmp)
	}
	empty := func(when string) {
		t.Helper()
		if left, _ := os.ReadDir(tmp); len(left) > 0 {
			t.Errorf("%s: %s is still there", when, left[0].Name())
		}
	}
	t.Setenv("AGENT_HUB_PLAY", "a model")
	if s, err := ask(t.Context(), State{Exe: exe}, "", "low", "Answer in a word.", "How many tents?"); err != nil || s != want {
		t.Errorf("%q %v", s, err)
	}
	empty("answered")

	marks := t.TempDir()
	begin := func(name string) (begun, done string) {
		begun, done = filepath.Join(marks, name+" begun"), filepath.Join(marks, name+" done")
		t.Setenv("AGENT_HUB_BEGUN", begun)
		t.Setenv("AGENT_HUB_DONE", done)
		return begun, done
	}
	begun, first := begin("given up")
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		for !exists(begun) {
			time.Sleep(10 * time.Millisecond)
		}
		stop()
	}()
	if s, err := ask(ctx, State{Exe: exe}, "", "low", "Answer in a word.", "How many tents?"); err == nil {
		t.Errorf("%q %v", s, err)
	}
	empty("given up")

	_, second := begin("ended")
	t.Setenv("AGENT_HUB_PLAY", "agent-hub")
	self, _ := os.Executable()
	if b, err := exec.Command(self, exe, name).CombinedOutput(); err != nil {
		t.Errorf("%v %s", err, b)
	}
	empty("ended")
	time.Sleep(answers + time.Second/2)
	if exists(first) || exists(second) {
		t.Errorf("a call that nobody waits for went on to its end: given up %v, program ended %v", exists(first), exists(second))
	}
}

// Where no program has been built for the system, the session goes on and the user learns why nothing happens.
func TestNoProgramForThisSystem(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh here")
	}
	script, err := os.ReadFile("bin/agent-hub")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "agent-hub"), script, 0o755)
	os.WriteFile(filepath.Join(dir, "agent-hub-darwin-arm64"), []byte("#!/bin/sh\necho \"built: $*\"\nexit 3\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "uname"), []byte("#!/bin/sh\nif [ \"$1\" = -m ]; then echo \"$ARCH\"; else echo \"$SYSTEM\"; fi\n"), 0o755)
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	const build = "docs/build.md"
	for _, x := range []struct {
		system, arch, stdin string
		args                []string
		code                int
		out, errs           string
	}{
		{"Darwin", "x86_64", `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"Order the flour"}`, []string{"hook", "claude"}, 0, build, ""},
		{"Linux", "aarch64", `{"hook_event_name": "UserPromptSubmit", "prompt": "Book the hall"}`, []string{"hook", "claude"}, 0, build, ""},
		{"Linux", "aarch64", `{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"content":"\"hook_event_name\":\"UserPromptSubmit\""}}`, []string{"hook", "claude"}, 0, "", ""},
		{"Darwin", "x86_64", `{"hook_event_name":"Stop"}`, []string{"hook", "claude"}, 0, "", ""},
		{"Darwin", "x86_64", "", []string{"codex"}, 1, "", build},
		{"Darwin", "arm64", "", []string{"note", "A1", "two words"}, 3, "built: note A1 two words", ""},
	} {
		c := exec.Command(sh, filepath.ToSlash(filepath.Join(dir, "agent-hub")))
		c.Args = append(c.Args, x.args...)
		c.Env = append(os.Environ(), "SYSTEM="+x.system, "ARCH="+x.arch)
		var out, errs bytes.Buffer
		c.Stdin, c.Stdout, c.Stderr = strings.NewReader(x.stdin), &out, &errs
		c.Run()
		if c.ProcessState.ExitCode() != x.code || (out.Len() > 0) != (x.out != "") || !strings.Contains(out.String(), x.out) || (errs.Len() > 0) != (x.errs != "") || !strings.Contains(errs.String(), x.errs) {
			t.Errorf("%s %s %v: %d %q %q", x.system, x.arch, x.args, c.ProcessState.ExitCode(), out.String(), errs.String())
		}
		var said struct{ SystemMessage string }
		if x.out == build && (json.Unmarshal(out.Bytes(), &said) != nil || !strings.Contains(said.SystemMessage, x.system)) {
			t.Errorf("the user does not get to see %q", out.String())
		}
	}
}

// Anybody can check that the published programs are built from this source: the commands in docs/build.md give the
// same bytes in every folder, at every commit and whatever git does to line ends there.
func TestRebuild(t *testing.T) {
	for _, p := range []string{"git", "go"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("no ", p, " here")
		}
	}
	doc, _ := os.ReadFile("docs/build.md")
	commands := regexp.MustCompile(`(?m)^(.*)go (build .+) -o (bin/\S+) \.$`).FindAllStringSubmatch(string(doc), -1)
	shared := regexp.MustCompile(`(?m)^export (.+)$`).FindStringSubmatch(string(doc))
	if len(commands) != 3 {
		t.Fatal("docs/build.md does not build three programs:", commands)
	}
	do := func(t *testing.T, dir string, env []string, name string, a ...string) {
		t.Helper()
		c := exec.Command(name, a...)
		c.Dir, c.Env = dir, append(os.Environ(), env...)
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatal(name, a, err, string(b))
		}
	}
	me := []string{"-c", "user.name=x", "-c", "user.email=x@example.org", "-c", "commit.gpgsign=false"}
	one, two := filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "somewhere else", "two")
	os.MkdirAll(filepath.Join(one, "prompts"), 0o755)
	for _, g := range []string{"*.go", "go.mod", "page.html", "prompts/*", ".gitattributes"} {
		files, _ := filepath.Glob(g)
		for _, f := range files {
			if b, _ := os.ReadFile(f); !strings.HasSuffix(f, "_test.go") {
				os.WriteFile(filepath.Join(one, f), bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), 0o644)
			}
		}
	}
	do(t, one, nil, "git", "init", "-q")
	do(t, one, nil, "git", append(me, "-c", "core.autocrlf=false", "add", "-A")...)
	do(t, one, nil, "git", append(me, "commit", "-q", "-m", "a")...)
	do(t, one, nil, "git", "-c", "core.autocrlf=true", "clone", "-q", one, two)
	do(t, two, nil, "git", append(me, "commit", "-q", "--allow-empty", "-m", "b")...)
	for _, m := range commands {
		t.Run(m[3], func(t *testing.T) {
			t.Parallel()
			env := strings.Fields(m[1])
			if shared != nil {
				env = append(env, strings.Fields(shared[1])...)
			}
			env = append(env, "GOTOOLCHAIN=local") // which Go it is makes no difference here, and a test fetches nothing
			var args []string
			for _, a := range regexp.MustCompile(`"[^"]*"|\S+`).FindAllString(m[2], -1) {
				args = append(args, strings.Trim(a, `"`))
			}
			sum := map[string]string{}
			for _, dir := range []string{one, two} {
				do(t, dir, env, "go", append(args, "-o", m[3], ".")...)
				b, _ := os.ReadFile(filepath.Join(dir, m[3]))
				sum[dir] = fmt.Sprintf("%x", sha256.Sum256(b))
			}
			if sum[one] != sum[two] {
				t.Errorf("%s in one folder, %s in the other", sum[one], sum[two])
			}
		})
	}
}

// What is built from a copy with other line ends is not what others get from the same source.
func TestLineEnds(t *testing.T) {
	for _, g := range []string{"*.go", "go.mod", "page.html", "prompts/*"} {
		files, _ := filepath.Glob(g)
		for _, f := range files {
			if b, _ := os.ReadFile(f); bytes.Contains(b, []byte("\r\n")) {
				t.Fatalf("%s has Windows line ends: this copy was checked out before .gitattributes took care of that. Build the programs in a fresh one.", f)
			}
		}
	}
}
