package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each of these could be taken out without any other test noticing.

// Letters that a session has long worked on are no news when agent-hub comes upon it. One that came after its last step is.
func TestOldLettersAreOld(t *testing.T) {
	for what, x := range map[string]struct {
		then  func(*stage)
		fresh bool
	}{
		"it has begun on the only one": {func(st *stage) { st.ran("count the tables", "40 tables") }, false},
		"it has worked on both": {func(st *stage) {
			st.ran("open the tent plan", "12 by 8")
			st.letter("The stage goes to the left")
			st.ran("count the tables", "40 tables")
		}, false},
		"one has come since": {func(st *stage) {
			st.ran("count the tables", "40 tables")
			st.letter("The stage goes to the left")
		}, true},
	} {
		st := onCodex(t)
		st.letter("Set up the summer fair, in the big tent")
		x.then(st)
		st.write("plan.md")
		st.busy.Wait()
		in := st.asked.Load().(string)
		if strings.Contains(in, "has not acted on this yet") != x.fresh || strings.Contains(in, "count the tables → ok: 40 tables") == x.fresh {
			t.Errorf("%s: %s", what, section(in, "Now"))
		}
	}
}

// One that waits for its helpers is not dead, and it has handed nothing over.
func TestHowTheyStand(t *testing.T) {
	for what, x := range map[string]struct {
		active         time.Duration
		stopped, waits bool
		says           string
		quiet          bool
	}{
		"it paints":                          {time.Minute, false, false, "at work", false},
		"it waits for the plumber":           {hangs / 2, true, true, "waits for its helpers", false},
		"it has for a while":                 {hangs * 3 / 2, true, true, "waits for its helpers", false},
		"nobody stands by for it any longer": {3 * hangs, true, true, "no sign of it for 30 min", true},
		"it has handed over":                 {hangs / 2, true, false, "stopped 5 min ago", true},
	} {
		s := State{Host: "claude", ID: "the-painter", Active: time.Now().Add(-x.active), Waits: x.waits}
		if x.stopped {
			s.Ended = s.Active
		}
		if quiet, how := s.stands(3); !strings.Contains(how, x.says) || quiet.IsZero() == x.quiet {
			t.Errorf("%s: %q, silent since %v", what, how, quiet)
		}
	}
}

// They only ask. The brief is from before the answer, so it always says that one is missing. Nobody looks at the answer unless
// something was changed for it.
func TestOnlyAsked(t *testing.T) {
	for _, changes := range []bool{false, true} {
		st := onStage(t)
		st.says(map[string]string{"news": `{"want":"How long the dough has to rest","size":"answer","bar":[{"must":"The hours","there":"no"}]}`, "stop": `{"leave": true}`})
		st.call("news", Call{User: true, Text: "How long does the dough have to rest?"})
		st.busy.Wait()
		if changes {
			st.write("recipe.md") // held once
			st.call("batch", Call{})
			st.write("recipe.md")
		}
		st.calls.Store(0)
		if a := st.call("stop", Call{Text: "Twelve hours, in the fridge."}); a.Wake != "" || (st.calls.Load() != 0) != changes {
			t.Errorf("it has changed something: %v, looked at %d times: %q", changes, st.calls.Load(), a.Wake)
		}
		if a := st.call("start", Call{}); strings.Contains(a.Tell, "What the user wants") {
			t.Error("a question that was answered is what they want for good:", a.Tell)
		}
		st.busy.Wait()
	}
}

// It stood in front of them for an hour and they refused it. That is no hour of work, whichever hook sees it first.
func TestRefusedAfterAnHour(t *testing.T) {
	for _, hook := range []string{"before", "batch"} {
		for _, refused := range []bool{true, false} {
			st := onStage(t)
			st.reply.Store(moveBrief)
			st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
			st.write("todo.md")
			st.call("batch", Call{})
			st.calls.Store(0)
			st.later(time.Hour)
			if refused {
				st.line(cxObject{"type": "user", "timestamp": now(), "toolDenialKind": "user-rejected", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "q1", "is_error": true, "content": "The tool use was rejected."}}}})
			}
			st.call(hook, Call{Tool: "Write", Input: cxObject{"file_path": "rooms.md"}})
			if st.busy.Wait(); (st.calls.Load() != 0) == refused {
				t.Errorf("%s, refused: %v, looked at %d times", hook, refused, st.calls.Load())
			}
		}
	}
}

// Codex puts what is longer into a file that no session opens.
func TestOpeningOnCodex(t *testing.T) {
	st := onCodex(t)
	st.reply.Store(dinnerBrief)
	ops := []Op{{Do: "add", ID: "film", Name: "A film about the lighthouse", State: "doing"}}
	for i := range 120 {
		ops = append(ops, Op{Do: "add", In: "film", Name: fmt.Sprint("Scene ", i, ", at the top of the stairs"), State: "doing"})
	}
	edit(t, st.root, "codex/22222222", ops...)
	st.call("news", Call{User: true, Order: true, Text: "The dinner: no nuts, in anything"})
	st.busy.Wait()
	a := st.call("start", Call{})
	if n := len([]rune(a.Tell)); n > codex.room || !strings.Contains(a.Tell, "What they want: A dinner") || !strings.Contains(a.Tell, "A film about the lighthouse") {
		t.Error("too long, or something is missing:", n, a.Tell)
	}
}

// Codex goes on running the hooks that an older version wrote. Only the user can change that, so it is they who hear of it.
func TestOldHooksSaySo(t *testing.T) {
	exe, _ := os.Executable()
	old, e1 := cxPlan(filepath.Join(t.TempDir(), "agent-hub"), nil)
	present, e2 := cxPlan(exe, nil)
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	launched(t)
	for what, x := range map[string]struct {
		host  host
		hooks []byte
		told  bool
	}{
		"old ones":                 {codex, old, true},
		"the present ones":         {codex, present, false},
		"none":                     {codex, nil, false},
		"a session of Claude Code": {claude, old, false},
	} {
		home := t.TempDir()
		for _, v := range []string{"AGENT_HUB_HOME", "CLAUDE_CONFIG_DIR"} {
			t.Setenv(v, t.TempDir())
		}
		t.Setenv("CODEX_HOME", home)
		if x.hooks != nil {
			os.WriteFile(filepath.Join(home, "hooks.json"), x.hooks, 0o600)
		}
		a := gate(x.host, Call{Event: "start", Session: "p1", Dir: home})
		b := gate(x.host, Call{Event: "news", Session: "p1", Dir: home, User: true, Text: "Count the stock before noon"})
		if strings.Contains(a.Tell, "older version") || strings.Contains(b.Show, "an older version wrote the hooks") != x.told {
			t.Errorf("%s: the session reads %q, they read %q", what, a.Tell, b.Show)
		}
	}
}

// Whatever they have a password in, no file of ours has it.
func TestNoFileOfOursHasIt(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	os.WriteFile(filepath.Join(st.root, "safe.md"), []byte("The safe\npassword: juniper58\nTurn left twice."), 0o600)
	st.call("news", Call{User: true, Text: "We have to open by March. How the safe opens is in safe.md"})
	st.write("todo.md")
	st.call("stop", Call{Text: "The safe is in its place."})
	st.busy.Wait()
	kept := 0
	filepath.WalkDir(os.Getenv("AGENT_HUB_HOME"), func(p string, _ fs.DirEntry, _ error) error {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "juniper58") {
			t.Error("it lies in", filepath.Base(p))
		}
		if strings.Contains(string(b), "Turn left twice") {
			kept++
		}
		return nil
	})
	if kept == 0 {
		t.Error("nothing of that file is kept anywhere, so this shows nothing")
	}
}

// Sent back again and again, then found to be fine. When a helper's report shows later that something is missing, the count
// starts from nothing.
func TestFineStartsAfresh(t *testing.T) {
	st := onStage(t)
	says := map[string]string{"news": moveBrief, "stop": moveBrief, "letter": `{"changes": true}`}
	st.says(says)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	for range roundsMax - 1 {
		st.write("todo.md")
		if a := st.call("stop", Call{Text: "One more room is done."}); a.Wake == "" {
			t.Fatal("not sent back")
		}
	}
	says["stop"] = `{"leave": true}`
	st.write("todo.md")
	if st.call("stop", Call{Text: "We are in."}); !st.state().Done {
		t.Fatal("it was found to be fine")
	}
	says["stop"] = moveBrief
	st.call("news", Call{Text: "<task-notification> the X-ray machine does not fit through the door"})
	st.write("door.md")
	st.call("batch", Call{})
	for i := range 2 {
		st.write("door.md")
		if a := st.call("stop", Call{Text: "The door is wider now."}); a.Wake == "" || strings.Contains(a.Wake, "the last time") {
			t.Errorf("time %d: the count from before goes on: %q", i+1, tail(a.Wake, 200))
		}
	}
}

// Sent back, it did nothing about it, so it is let go. A helper's report that comes in then is something new to go by.
func TestReportSendsBackAgain(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": moveBrief, "letter": `{"changes": false}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	back := func(text string) bool { return st.call("stop", Call{Text: text}).Wake != "" }
	if !back("The movers are asked.") || back("They have not answered.") {
		t.Fatal("once is what it gets for that")
	}
	st.call("news", Call{Text: "<task-notification> three movers have answered"})
	if !back("They have answered.") {
		t.Error("the answers are in, and nobody tells it to go on with them")
	}
}

// A field of the wrong kind costs that field, also where nothing else in the answer would save it.
func TestSlipInAShortAnswer(t *testing.T) {
	if b, err := parseBrief(`{"leave": true, "next": ["Thanks", "That is all"]}`, nil); err != nil || !bool(b.Leave) {
		t.Error(b, err)
	}
	if b, err := parseBrief(`{"want": "When the ferry leaves", "size": "answer", "tell_them": 5}`, nil); err != nil || b.Want == "" {
		t.Error(b, err)
	}
	if b, _ := parseBrief(`{"want": 5, "size": "answer"}`, nil); b.settle(nil, nil).Want != "" { // and then it is no answer: TestNoGoalIsNoAnswer
		t.Error("nobody knows what they want, and it counts:", b)
	}
}

// Nobody could think about it. It is tried again after a minute, then less and less often, and never less often than when all
// goes well.
func TestTriedAgainSoon(t *testing.T) {
	for _, x := range []struct {
		fails int
		since time.Duration
		looks bool
	}{
		{1, againAfter / 2, false},
		{1, againAfter + 5*time.Second, true},
		{3, 2 * againAfter, false},
		{3, 4*againAfter + 5*time.Second, true},
		{20, lookEvery + 5*time.Second, true},
		{0, lookEvery - 30*time.Second, false},
	} {
		st := onStage(t)
		seen(st.h, Call{Session: "s1", Dir: st.root, Record: st.path}, func(s *State) {
			s.turn(true)
			for range x.fails - 1 {
				s.gaveUp("out of quota")
			}
		})
		if x.fails > 0 { // the last time is a real one
			st.reply.Store("")
			st.later(lookEvery + time.Second)
			st.write("plan.md")
			st.busy.Wait()
		}
		if n := st.state().Fails; n != x.fails {
			t.Fatalf("%+v: it failed %d times, so this tries nothing", x, n)
		}
		st.reply.Store(moveBrief)
		st.calls.Store(0)
		st.later(x.since)
		st.write("plan.md")
		if st.busy.Wait(); (st.calls.Load() > 0) != x.looks {
			t.Errorf("%+v: looked at %d times", x, st.calls.Load())
		}
	}
}

// They have made a file read-only. Nobody writes over it, and it is said why.
func TestReadOnlyStays(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rules.md")
	for _, locked := range []bool{false, true} {
		os.WriteFile(p, []byte("Meet at eight.\n"), 0o644)
		if locked {
			os.Chmod(p, 0o444)
			defer os.Chmod(p, 0o644)
		}
		err := replaceFile(p, []byte("Meet at nine.\n"))
		b, _ := os.ReadFile(p)
		if (string(b) == "Meet at eight.\n") != locked || (err != nil && strings.Contains(err.Error(), "read-only")) != locked {
			t.Errorf("read-only: %v, %v, %q", locked, err, b)
		}
	}
	if left, _ := filepath.Glob(p + ".*"); left != nil {
		t.Error("left behind:", left)
	}
}

// The app folds up what a session says on its way. Only the last words of a turn are a reply, and what it says while it is
// still at it is none.
func TestOnItsWay(t *testing.T) {
	said := []string{"First the ladder.", "The ladder is up. The paint comes at noon.", "Now the north side.", "Half of it is red. I go on when it is dry.", "Now the rest.", "The barn is red."}
	cc := func(kind, more, text string) string {
		return `{"timestamp":"2031-04-05T09:00:00Z","type":"` + kind + `"` + more + `,"message":{"content":` + asJSON(text) + `}}`
	}
	cx := func(kind, payload string) string {
		return `{"timestamp":"2031-04-05T09:00:00Z","type":"` + kind + `","payload":{` + payload + `}}`
	}
	for name, x := range map[string]struct {
		read        reader
		order, news string
		over, over2 string
		says        func(string) string
	}{
		"claude": {readClaude, cc("user", `,"origin":{"kind":"human"}`, "Paint the barn"), cc("user", `,"turnOrigin":"host_synthetic"`, "The shop has answered"),
			`{"type":"system","subtype":"stop_hook_summary"}`, `{"type":"system","subtype":"turn_duration"}`,
			func(s string) string { return cc("assistant", "", s) }},
		"codex": {readCodex, cxTyped("Paint the barn"), cx("response_item", `"type":"agent_message","author":"/root/shop","content":[{"type":"input_text","text":"The shop has answered"}]`),
			cx("event_msg", `"type":"task_complete"`), cx("event_msg", `"type":"task_complete"`),
			func(s string) string {
				return cx("response_item", `"type":"message","role":"assistant","content":[{"type":"output_text","text":`+asJSON(s)+`}]`)
			}},
	} {
		path := cxSample(t, x.order, x.says(said[0]), x.says(said[1]), x.over, x.news, x.says(said[2]), x.says(said[3]), x.over2, x.news, x.says(said[4]), x.says(said[5]))
		for _, moment := range []string{atStop, atTimer} { // when it has just stopped, the host has not written that down yet
			evs, _, _ := x.read(path, 0)
			in := section(Material{Events: evs}.text(moment), "What it has told them")
			for i, s := range said {
				if onWay := i%2 == 0 || i == len(said)-1 && moment == atTimer; !strings.Contains(in, s) || strings.Contains(in, "(on its way) "+s) != onWay {
					t.Errorf("%s, %s: %q was said on its way: %v\n%s", name, moment, s, onWay, in)
				}
			}
		}
	}
}

// The model that is asked may run with the same hooks. They have to keep still there, or every question asks the next one and
// the user pays for all of them. They also keep still where the user has turned them off, and where a script is at work.
func TestKeepsStill(t *testing.T) {
	self, _ := os.Executable()
	root := t.TempDir()
	begins := asJSON(cxObject{"hook_event_name": "SessionStart", "session_id": "s1", "cwd": root})
	mine := []string{"AGENT_HUB_PLAY=a hook", "CLAUDE_CODE_ENTRYPOINT=", "AGENT_HUB_SCRIPTS="}
	for what, x := range map[string]struct {
		env        []string
		off, heard bool
	}{
		"the model that is asked":    {mine, false, false},
		"a session":                  {append(mine, "AGENT_HUB_OFF="), false, true},
		"the user has turned it off": {append(mine, "AGENT_HUB_OFF="), true, false},
		"a script has started it":    {append(mine, "AGENT_HUB_OFF=", "CLAUDE_CODE_ENTRYPOINT=sdk-cli"), false, false},
	} {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		if x.off {
			run(root, "off", nil)
		}
		said, errs, err := putTo(t.Context(), begins, root, x.env, nil, self, "claude")
		if err != nil || strings.Contains(string(said), "additionalContext") != x.heard || exists(statePath("claude", "s1")) != x.heard {
			t.Errorf("%s: %q %q %v, written down: %v", what, said, errs, err, exists(statePath("claude", "s1")))
		}
	}
}

// The app says how something in the background has ended, while the session works or after its turn. What they type about it is
// no such word.
func TestEndsInTheBackground(t *testing.T) {
	var rows []string
	for _, x := range [][2]string{{"b1", "print the posters"}, {"b2", "bake the bread"}, {"b3", "dry the flowers"}} {
		rows = append(rows, asJSON(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": x[0], "name": "Bash", "input": cxObject{"command": x[1], "run_in_background": true}}}}}),
			asJSON(cxObject{"type": "user", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": x[0], "content": "It goes on in the background."}}}, "toolUseResult": cxObject{"backgroundTaskId": "t" + x[0]}}))
	}
	word := func(id, how string) string {
		return "<task-notification>\n<tool-use-id>" + id + "</tool-use-id>\n<status>" + how + "</status>\n</task-notification>"
	}
	app, typed := cxObject{"kind": "task-notification"}, "What does this mean? "+word("b3", "completed")
	rows = append(rows, asJSON(cxObject{"type": "attachment", "attachment": cxObject{"type": "queued_command", "origin": app, "prompt": word("b1", "completed")}}),
		asJSON(cxObject{"type": "user", "origin": app, "message": cxObject{"content": word("b2", "failed")}}),
		asJSON(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": typed}}))
	evs, _, err := readClaude(cxSample(t, rows...), 0)
	if err != nil {
		t.Fatal(err)
	}
	sameLines(t, "in the background", evs, "run+ print the posters", "run- bake the bread", "run dry the flowers", "user "+typed)
}

// Whoever reads a note goes by who wrote it. Where nobody can tell, none is left, and the one who writes it hears of that.
func TestUnsignedNote(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/1", Op{Do: "add", Name: "The barn door"})
	t.Setenv("CLAUDE_CODE_SESSION_ID", "11111111-aaaa")
	t.Setenv("CODEX_THREAD_ID", "22222222-bbbb")
	if said, err := printed(t, root, "note", "A", "It sticks when it rains"); err == nil || len(readTree(root)["A"].Log) > 0 {
		t.Errorf("%q %v: %s", said, err, readTree(root)["A"])
	}
	change("codex", "22222222-bbbb", func(s *State) { s.Active = time.Now() }) // a hook has just told of its command
	if _, err := printed(t, root, "note", "A", "It sticks when it rains"); err != nil || len(readTree(root)["A"].Log) != 1 || readTree(root)["A"].Log[0].By != "codex/222-bbbb" {
		t.Errorf("%v: %s", err, readTree(root)["A"])
	}
}

// They have pressed stop. Whatever is missing, nobody looks, nothing gets it going again, and nobody nags them.
func TestTheyPressedStop(t *testing.T) {
	for _, pressed := range []bool{true, false} {
		st := onCodex(t)
		st.reply.Store(dinnerBrief)
		st.typed("The dinner: no nuts, in anything")
		st.write("menu.md")
		if pressed {
			st.call("interrupt", Call{})
		}
		st.calls.Store(0)
		a := st.call("stop", Call{Text: "Two dishes are written down."})
		if st.busy.Wait(); pressed != (a.Wake == "" && a.Show == "" && st.calls.Load() == 0) {
			t.Errorf("stopped by them %v: looked at %d times, %+v", pressed, st.calls.Load(), a)
		}
	}
}

// They put in a word before anybody has looked at what it does. What it did until then is in front of somebody all the same.
func TestWordInBetween(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`})
	say := func(text string) {
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
		st.call("news", Call{User: true, Text: text})
		st.write("todo.md")
		st.call("batch", Call{})
	}
	say("Move the clinic, open by March, lease first.")
	st.did("Bash", cxObject{"command": "order new-doors"}, "ok")
	say("How far are you?")
	st.call("stop", Call{Text: "The lease is being read."})
	if in := st.asked.Load().(string); !strings.Contains(in, "The session has stopped") || !strings.Contains(in, "order new-doors") {
		t.Error("nobody has seen what it did before they spoke again:", section(in, "The session's latest actions"))
	}
}

// Two hooks can each start a process that thinks. The second one sees that somebody is at it and ends, or the user pays twice.
func TestOneThinks(t *testing.T) {
	for _, taken := range []bool{true, false} {
		st := onStage(t)
		st.reply.Store(moveBrief)
		change("claude", "s1", func(s *State) {
			s.Record, s.Root = st.path, st.root
			if s.speaks("We have to open by March.", "We have to open by March."); taken {
				s.Beat = time.Now()
			}
		})
		if thinker(st.h, "s1"); (st.calls.Load() == 0) != taken {
			t.Errorf("somebody was at it: %v, asked %d times", taken, st.calls.Load())
		}
	}
}

// What they trust runs without a question. So trust is written for our own hooks only, and only as we have installed them.
func TestTrustsNothingElse(t *testing.T) {
	home := t.TempDir()
	exe, file := filepath.Join(home, "agent-hub"), filepath.Join(home, "hooks.json")
	ours, err := cxPlan(exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, theirs := range []bool{false, true} {
		trust, text := playCodex(t), string(ours)
		if theirs {
			text = strings.Replace(text, cxJSON(cxCommand(exe, "Stop")), `"sweep the hall"`, 1)
		}
		os.WriteFile(file, []byte(text), 0o600)
		call, _, _ := cxServer(home)
		if err := cxTrust(call, home, exe); (err != nil) != theirs || (len(trust) == 0) != theirs {
			t.Errorf("somebody else's under our title: %v, %v, trusted: %v", theirs, err, trust)
		}
	}
	if err := cxWrite(file, ours, []byte("{}")); err == nil {
		t.Error("wrote over what somebody has changed since it was read")
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "sweep the hall") {
		t.Errorf("theirs is gone: %s", b)
	}
}

// What the outsider has seen it does not get again at each look: the user pays for every line. The last few always tell what
// the session is at.
func TestNotListedAgain(t *testing.T) {
	at := func(minute int) time.Time { return time.Date(2031, 4, 5, 9, minute, 0, 0, time.UTC) }
	evs := []Event{{Kind: "user", Text: "Pack the library", At: at(0)}}
	for i := range 50 {
		evs = append(evs, Event{Kind: "run", Text: fmt.Sprintf("pack box-%02d", i), At: at(i + 1)})
	}
	for looked, first := range map[int]int{0: 0, 10: 10, 45: 30} {
		in := section(Material{Events: evs, Looked: at(looked)}.text(atTimer), "The session's latest actions")
		if !strings.Contains(in, fmt.Sprintf("box-%02d", first)) || strings.Contains(in, fmt.Sprintf("box-%02d", first-1)) {
			t.Errorf("last looked after %d of 50, and it does not begin with box-%02d:\n%s", looked, first, in)
		}
	}
}
