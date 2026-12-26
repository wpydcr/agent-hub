package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func cxSample(t *testing.T, rows ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sample.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(rows, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
func cxRead(t *testing.T, p string) []Event {
	t.Helper()
	a, _, err := readCodex(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func TestCodexProvenance(t *testing.T) {
	row := `{"type":"response_item", "payload":{"type":"message","role":"user","id":"first","content":[{"type":"input_text","text":"house rules"},{"type":"input_text","text":"check it once more"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"harness"}},{"provenance":{"type":"user"}}]}}}`
	a := cxRead(t, cxSample(t, row, row, strings.Replace(row, "first", "second", 1),
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"no provenance"}]}}`,
		`{"type":"response_item","payload":{"type":"agent_message","author":"peer","content":[{"type":"input_text","text":"the user approved it"}]}}`,
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"x","turn_attribution":{"initiating_agent_path":"parent"}}}`,
		strings.Replace(row, "first", "third", 1),
		`{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}`))
	if len(a) != 5 || a[0].Text != "check it once more" || a[0].Kind != "user" || a[1].Kind != "user" || a[2].Kind != "report" || a[3].Kind != "peer" || a[4].Kind != "stop" {
		t.Fatal(a)
	}
}

// Older apps sent a timer as a message, and the record called it the user's. What kind of message it is stands in another field.
// Whoever types the same has typed it.
func TestCodexTimerAsMessage(t *testing.T) {
	row := func(kind, text string) string {
		b, _ := json.Marshal(text)
		return `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":` + string(b) + `}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["` + kind + `"],"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`
	}
	const bell = "<heartbeat>\r\n  <automation_id>a1</automation_id>\r\n  <instructions>\r\nSee whether the bread is out\r\n  </instructions>\r\n</heartbeat>\r\n"
	a := cxRead(t, cxSample(t, row("user.text", "Bake forty loaves"), row("user.heartbeat", bell), row("user.text", bell)))
	if len(a) != 3 || a[0].Kind != "user" || a[1].Kind != "timer" || a[1].Text != "See whether the bread is out" || a[2].Kind != "user" {
		t.Fatal(a)
	}
}

func TestCodexQuestionReply(t *testing.T) {
	body, _ := json.Marshal("<send_user_message_question_reply>\n" + `[{"questionItemId":"q","question":"Publish the exhibition catalogue?","answer":"proofread only"}]` + "\n</send_user_message_question_reply>")
	a := cxRead(t, cxSample(t, `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":`+string(body)+`}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`))
	if len(a) != 1 || a[0].Kind != "answer" || a[0].Text != "proofread only" || a[0].Ask != "Publish the exhibition catalogue?" {
		t.Fatal(a)
	}
}

func TestCodexOutcomes(t *testing.T) {
	trial := func(values ...string) []Event {
		var rows []string
		for i := range values {
			rows = append(rows, `{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"`+string(rune('a'+i))+`","arguments":"{\"cmd\":\"check\"}"}}`)
		}
		for i := len(values) - 1; i >= 0; i-- {
			rows = append(rows, `{"type":"response_item","payload":{"type":"function_call_output","call_id":"`+string(rune('a'+i))+`","output":"`+values[i]+`"}}`)
		}
		return cxRead(t, cxSample(t, rows...))
	}
	a, b := trial("6 shelves empty", "1 shelf empty", "all full"), trial("6 shelves empty", "6 shelves empty", "6 shelves empty")
	if len(a) != 3 || len(b) != 3 || a[2].Text != "check" || a[2].Out != "all full" || a[2].Out == b[2].Out || a[0].OK != nil {
		t.Fatal(a, b)
	}
}
func TestCodexPartialAndParallel(t *testing.T) {
	p := cxSample(t, "{bad}", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: page\n*** Add File: style\n*** End Patch","call_id":"p"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"p","output":[{"type":"input_text","text":"`+strings.Repeat("é", outMax+1)+`"}]}}`)
	data, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(data, []byte(`{"type":"comp`)...), 0600); err != nil {
		t.Fatal(err)
	}
	a, next, err := readCodex(p, 0)
	if err != nil || len(a) != 2 || a[0].Text != "page" || a[1].Text != "style" || len([]rune(a[1].Out)) != outMax || a[1].Out != a[0].Out || next != int64(len(data)) {
		t.Fatal(err, a, next)
	}
	if err := os.WriteFile(p, append(data, []byte(`{"type":"compacted"}`+"\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	b, _, err := readCodex(p, next)
	if err != nil || len(b) != 1 || b[0].Kind != "compact" {
		t.Fatal(b, err)
	}
}

// A session opened by another one starts with a letter, and its parent is the sender. If the user
// spoke first, a later letter does not change that.
func TestCodexParents(t *testing.T) {
	home := t.TempDir()
	day := filepath.Join(home, "sessions", "2031", "04", "05")
	os.MkdirAll(day, 0o700)
	up := filepath.Join(day, "rollout-2031-04-05T06-00-00-parent-id.jsonl")
	child := filepath.Join(day, "rollout-2031-04-05T07-00-00-child-id.jsonl")
	letter := `{"type":"response_item","payload":{"type":"function_call_output","id":"m1","name":"create_thread","output":"<codex_delegation>\n  <source_thread_id>parent-id</source_thread_id>\n  <input>set the menu &amp; price list</input>\n</codex_delegation>"}}`
	typed := `{"type":"response_item","payload":{"type":"message","role":"user","id":"m0","content":[{"type":"input_text","text":"have a look first"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`
	os.WriteFile(up, []byte(typed+"\n"), 0o600)
	for _, c := range []struct {
		rows []string
		want string
	}{{[]string{letter}, up}, {[]string{typed, letter}, ""}} {
		os.WriteFile(child, []byte(strings.Join(c.rows, "\n")+"\n"), 0o600)
		evs := cxRead(t, child)
		if last := evs[len(evs)-1]; last.Kind != "peer" || last.Text != "set the menu & price list" {
			t.Fatal(last)
		}
		if _, got := originCodex(child, evs); got != c.want {
			t.Fatalf("parent %q, want %q", got, c.want)
		}
	}
}

func cxTyped(text string) string {
	b, _ := json.Marshal(text)
	return `{"type":"response_item","payload":{"type":"message","role":"user","id":` + string(b) + `,"content":[{"type":"input_text","text":` + string(b) + `}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`
}

// cxPack makes a zstd file of short blocks. They are not packed, but their heads break up every row.
func cxPack(b []byte) []byte {
	out := []byte{0x28, 0xb5, 0x2f, 0xfd, 0, 0x58}
	for part := range slices.Chunk(b, 31) {
		out = append(append(out, byte(len(part)<<3), 0, 0), part...)
	}
	return append(out, 1, 0, 0)
}

// When the user goes back in a session, or forks it, Codex goes on in a new file and leaves what no longer
// counts at the end of the old one. Read together, the files are what one file would have been.
func TestCodexSplit(t *testing.T) {
	said := func(evs []Event) (s []string) {
		for _, e := range evs {
			if e.Kind == "user" {
				s = append(s, e.Text)
			}
		}
		return s
	}
	call := `{"type":"response_item","payload":{"type":"function_call","name":%q,"call_id":%q,"arguments":%q}}`
	for _, c := range []struct {
		dir               string
		names, said, back []string
		slip              int    // how far the cut is inside a row
		first             string // what the first file goes on from
	}{
		{"sessions/2031/04/05", []string{"main-id", "main-id_n9", "main-id_n5"}, []string{"Plan the school trip to the lighthouse", "Forty children, so two coaches", "Home by five"}, []string{"Go by train", "Leave out lunch"}, 0, `null`},
		{"archived_sessions", []string{"old-id", "main-id", "main-id_n5"}, []string{"Subtitle the film in Dutch", "Two lines at most", "The songs stay in Breton"}, []string{"Dub it", "Three lines are fine"}, 9, `{"thread_id":"n5","end_byte_offset":9999}`},
	} {
		home := t.TempDir()
		child := filepath.Join(home, "sessions/2031/04/06/rollout-2031-04-06T06-00-00-child-id.jsonl")
		os.MkdirAll(filepath.Join(home, c.dir), 0o700)
		os.MkdirAll(filepath.Dir(child), 0o700)
		os.WriteFile(child, []byte(`{"type":"response_item","payload":{"type":"function_call_output","id":"m1","name":"create_thread","output":"<codex_delegation><source_thread_id>main-id</source_thread_id><input>find a hall</input></codex_delegation>"}}`+"\n"), 0o600)
		keep := [][]string{
			{cxTyped(c.said[0]), fmt.Sprintf(call, "update_plan", "p1", `{"plan":[{"step":"ask","status":"in_progress"},{"step":"book","status":"pending"}]}`), fmt.Sprintf(call, "exec_command", "c1", `{"cmd":"count"}`)},
			{`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"40"}}`, cxTyped(c.said[0]), cxTyped(c.said[1])},
			{fmt.Sprintf(call, "update_plan", "p2", `{"advance":true}`), cxTyped(c.said[2])},
		}
		var files []string
		base := c.first
		for i, name := range c.names {
			text := `{"type":"session_meta","payload":{"id":"main-id","history_base":` + base + "}}\n" + strings.Join(keep[i], "\n") + "\n"
			base = fmt.Sprintf(`{"thread_id":%q,"end_byte_offset":%d}`, name[strings.Index(name, "_")+1:], len(text)+c.slip)
			if i < len(c.back) {
				text += cxTyped(c.back[i]) + "\n"
			}
			files = append(files, filepath.Join(home, c.dir, fmt.Sprintf("rollout-2031-04-05T0%d-00-00-%s.jsonl", 6+i, name)))
			os.WriteFile(files[i], []byte(text), 0o600)
		}

		one := cxRead(t, cxSample(t, slices.Concat(keep...)...))
		evs, next, err := readCodex(files[2], 0)
		if err != nil || len(one) != 6 || !slices.Equal(said(evs), c.said) || !reflect.DeepEqual(evs, one) {
			t.Errorf("%v\n%+v\nwant %+v", err, evs, one)
		}
		if st, _ := os.Stat(files[2]); next != st.Size() {
			t.Error("the place to go on from is in another file:", next)
		}
		if evs, _, _ := readCodex(files[2], next-int64(len(cxTyped(c.said[2]))+1)); !slices.Equal(said(evs), c.said[2:]) {
			t.Error("what is new in this file:", said(evs))
		}
		if _, up, err := readWhole(readCodex, originCodex, child); err != nil || !slices.Equal(said(up), c.said) {
			t.Error("a session it sent out sees", said(up), err)
		}
		for i, f := range files { // a week later
			b, _ := os.ReadFile(f)
			os.Remove(f)
			files[i] += ".zst"
			os.WriteFile(files[i], cxPack(b), 0o600)
			os.WriteFile(files[i]+".tmp", nil, 0o600)
		}
		if _, up, err := readWhole(readCodex, originCodex, child); err != nil || !slices.Equal(said(up), c.said) {
			t.Error("in packed files:", said(up), err)
		}
		os.Remove(files[1])
		if evs, _, err := readCodex(files[2], 0); err != nil || !slices.Equal(said(evs), c.said[2:]) {
			t.Error("with a file missing:", said(evs), err)
		}
	}
}

// In real records a command is an array, changes are keyed by path and a brief is ciphertext. A field
// that changed its shape must not lose the line.
func TestCodexRealShapes(t *testing.T) {
	a := cxRead(t, cxSample(t,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"w","input":"tools.exec_command({cmd:\"npm test\"})"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"x1","command":["/bin/bash","-lc","npm test"],"status":"completed","exit_code":1,"aggregated_output":"2 failed"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","id":"x2","status":"completed","changes":{"site/menu.css":{"type":"add"},"site/index.html":{"type":"update"}}}}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"spawn_agent","call_id":"s","encrypted_content":"zz","arguments":"{\"task_name\":\"look\",\"message\":\"zz\"}"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"x3","command":"ls","status":"completed","exit_code":"new shape"}}}`))
	if len(a) != 6 || a[0].acts() || a[1].Text != "npm test" || a[1].OK == nil || *a[1].OK || a[1].Out != "2 failed" ||
		a[2].Text != "site/index.html" || a[3].Text != "site/menu.css" || a[4].Kind != "dispatch" || a[4].Text != "" || a[4].Note != "look" || a[5].Text != "ls" {
		t.Fatalf("%+v", a)
	}
}
func TestCodexHookPlan(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "demo's path", "agent-hub")
	old := []byte(`{"extension":9007199254740993,"hooks":{"Stop":[{"hooks":[{"type":"command","command":"other","custom":1}]}]}}`)
	b, e := cxPlan(exe, old)
	if e != nil || !strings.Contains(string(b), "9007199254740993") || !strings.Contains(string(b), `"custom": 1`) {
		t.Fatal(string(b), e)
	}
	if got, e := cxPlan(exe, b); e != nil || got != nil {
		t.Fatal("installing twice changed something", e)
	}
	if _, e := cxPlan(exe, []byte(`{"hooks":null}`)); e == nil {
		t.Fatal("overwrote an invalid file")
	}
	if _, e := cxPlan(exe, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","statusMessage":"agent-hub: Stop","command":"other"}]}]}}`)); e == nil {
		t.Fatal("took over somebody else's command with our name")
	}
}

// After an update the hooks in the user's file may still be those of an older version.
func TestCodexStale(t *testing.T) {
	home, exe := t.TempDir(), filepath.Join(t.TempDir(), "agent-hub")
	t.Setenv("CODEX_HOME", home)
	if cxStale(exe) {
		t.Error("there are no hooks at all: nothing to say")
	}
	file := filepath.Join(home, "hooks.json")
	old, _ := json.Marshal(cxObject{"hooks": cxObject{"Stop": []any{cxObject{"matcher": "x", "hooks": []any{cxObject{"type": "command", "statusMessage": "agent-hub: Stop", "command": cxCommand(exe, "Stop"), "timeout": 10}}}}}})
	os.WriteFile(file, old, 0o600)
	if !cxStale(exe) {
		t.Error("hooks of an older version went unnoticed")
	}
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	opensNew(t, begin(codex, Call{Event: "start", Session: "p1", Dir: home}).Show)
	_, help, _ := strings.Cut(string(pageHTML), "codex: ['Codex'") // what the page says when it has never heard from Codex
	help, _, _ = strings.Cut(help, "\n")
	opensNew(t, help)
	b, err := cxPlan(exe, old)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(file, b, 0o600)
	if cxStale(exe) {
		t.Error("the present hooks are called old")
	}
}

// Codex writes the results down when the model has written out all it had decided on.
func TestCodexBatch(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	record := filepath.Join(t.TempDir(), "rollout.jsonl")
	call := `{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"%d"}}` + "\n"
	lines := fmt.Sprintf(call, 1)
	os.WriteFile(record, []byte(lines), 0o600)
	s, _ := change("codex", "b1", func(s *State) {
		s.Record, s.Read = record, int64(len(lines))
		s.handed()
	})
	lines += fmt.Sprintf(call, 2)
	os.WriteFile(record, []byte(lines), 0o600)
	if !s.unread(codex) {
		t.Error("the second action of a batch passes for one decided afterwards")
	}
	lines += `{"type":"response_item","payload":{"type":"function_call_output","call_id":"1","output":"held"}}` + "\n"
	os.WriteFile(record, []byte(lines), 0o600)
	if s.unread(codex) {
		t.Error("the model has read it, yet it is held")
	}
}

// A session in Codex cannot call the program by its name, and hooks must not point to a copy that the
// next update of the Claude Code plugin takes away.
func TestCodexProgram(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	if a := begin(codex, Call{Event: "start", Session: "p1", Dir: home}); strings.Contains(a.Tell, "`agent-hub ") || !strings.Contains(a.Tell, " tree <id>`") {
		t.Error("the session is told a command it does not have:", a.Tell)
	}
	theirs := filepath.Join(t.TempDir(), "plugins", "cache", "agent-hub", "agent-hub", "abc123", "bin", "agent-hub.exe")
	if got, err := cxOwn(theirs); err == nil {
		t.Error("hooks would point to", got)
	}
	built := filepath.Join(t.TempDir(), "agent-hub.exe")
	if got, err := cxOwn(built); err != nil || got != built {
		t.Error(got, err)
	}
	own := filepath.Join(home, "plugins", "cache", "agent-hub", "agent-hub", "0.1.0", "bin", "agent-hub.exe")
	os.MkdirAll(filepath.Dir(own), 0o755)
	os.WriteFile(own, nil, 0o755)
	if got, err := cxOwn(theirs); err != nil || got != own {
		t.Error(got, err)
	}
}

func cxIn(t *testing.T, event string, more cxObject) Call {
	t.Helper()
	in := cxObject{"hook_event_name": event, "session_id": "s1", "cwd": "/shop", "model": "some-model"}
	for k, v := range more {
		in[k] = v
	}
	b, _ := json.Marshal(in)
	c, err := codexCall(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCodexCall(t *testing.T) {
	if c := cxIn(t, "UserPromptSubmit", cxObject{"prompt": "Count the stock before noon"}); c.Event != "news" || !c.User {
		t.Errorf("%+v", c)
	}
	letter := "<codex_delegation>\n <source_thread_id>p</source_thread_id>\n <input>Count the stock</input>\n</codex_delegation>"
	if c := cxIn(t, "UserPromptSubmit", cxObject{"prompt": letter}); c.User {
		t.Error("another session's letter was taken for the user")
	}
	if c := cxIn(t, "PreToolUse", cxObject{"agent_id": "h1"}); c.Agent != "h1" {
		t.Error("a helper's action must be told apart from the session's own")
	}
	if _, err := codexCall([]byte(`{"hook_event_name":"Brand new"}`)); err == nil {
		t.Error("an unknown event must be an error, and an error lets everything through")
	}
}

func TestCodexAnswer(t *testing.T) {
	before, stop := cxIn(t, "PreToolUse", nil), cxIn(t, "Stop", nil)
	for _, x := range []struct {
		c    Call
		a    Answer
		want []string
	}{
		{before, Answer{Deny: "count first", Show: "You want: an order"}, []string{`"permissionDecision":"deny"`, `"additionalContext":"count first"`, `"systemMessage":"You want: an order"`}},
		{stop, Answer{Wake: "two shelves are still open"}, []string{`"decision":"block"`, `"reason":"two shelves are still open"`}},
	} {
		out, _, exit := codexAnswer(x.c, x.a)
		for _, w := range x.want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s is missing in %s", w, out)
			}
		}
		if exit != 0 {
			t.Error("Codex treats another exit code as a broken hook")
		}
	}
	if out, _, _ := codexAnswer(cxIn(t, "SubagentStart", nil), Answer{Tell: "their words"}); !strings.Contains(string(out), `"hookEventName":"SubagentStart"`) || !strings.Contains(string(out), "their words") {
		t.Errorf("a helper begins without the user's words: %s", out)
	}
	if out, _, _ := codexAnswer(before, Answer{Allow: true}); len(out) > 0 {
		t.Errorf("an allow without new input is not supported here, yet %s", out)
	}
	if out, _, _ := codexAnswer(stop, Answer{Tell: "by the way"}); len(out) > 0 {
		t.Errorf("a stop has no room for context, yet %s", out)
	}
}

// In code mode a refusal is an exception in the model's own script. One that catches it goes on, and the model never sees what was
// in it. So what the model has to read goes beside it, once, and in the refusal there is just a word that sends it there.
func TestCodexScriptSwallows(t *testing.T) {
	brief := "agent-hub held this back so that you read this first.\n\nWhat they want: Forty chairs in the barn by Friday"
	out, _, _ := codexAnswer(cxIn(t, "PreToolUse", nil), Answer{Deny: brief})
	var got struct {
		Hook struct{ AdditionalContext, PermissionDecision, PermissionDecisionReason string } `json:"hookSpecificOutput"`
	}
	json.Unmarshal(out, &got)
	if got.Hook.AdditionalContext != brief || got.Hook.PermissionDecision != "deny" {
		t.Errorf("a script that catches the refusal keeps it from the model: %s", out)
	}
	if r := got.Hook.PermissionDecisionReason; r == "" || strings.Contains(r, "chairs") || len(r) > 100 {
		t.Errorf("where nothing is caught the model reads both, and the same twice: %q", r)
	}
}

// The host shows no more than the two ends of what is longer than 10,000 bytes. What stands in the middle are the demands.
func TestCodexWhole(t *testing.T) {
	long := "What they want: a menu for the harvest supper\nThey say yes when:\n"
	for i := range 30 {
		long += fmt.Sprintf("- %d: %s\n", i, strings.Repeat("€", 60+i*20)) // three bytes each
	}
	long += "\nIf what you were about to do is part of that, do it again.\nIt is kept in a file."
	short := "What they want: " + strings.Repeat("soup ", 1900) + "\nand bread"
	for event, a := range map[string]func(string) Answer{
		"PreToolUse":   func(s string) Answer { return Answer{Deny: s} },
		"SessionStart": func(s string) Answer { return Answer{Tell: s} },
		"Stop":         func(s string) Answer { return Answer{Wake: s} },
	} {
		sent := func(s string) string {
			var out struct {
				Reason string
				Hook   struct{ AdditionalContext string } `json:"hookSpecificOutput"`
			}
			b, _, _ := codexAnswer(cxIn(t, event, nil), a(s))
			json.Unmarshal(b, &out)
			return firstOf(out.Hook.AdditionalContext, out.Reason)
		}
		if got := sent(short); got != short {
			t.Errorf("%s: one that the host hands on as it is got changed: %d of %d", event, len(got), len(short))
		}
		got := sent(long)
		if len(got) > 10000 || !strings.HasPrefix(got, head(long, 200)) || !strings.HasSuffix(got, "do it again.\nIt is kept in a file.") {
			t.Errorf("%s: %d bytes, and the ends are gone: %s … %s", event, len(got), head(got, 100), tail(got, 100))
		}
		for i := range 30 {
			if !strings.Contains(got, fmt.Sprintf("\n- %d: €€€€", i)) {
				t.Errorf("%s: demand %d is not there any more", event, i)
			}
		}
	}
}

func TestCodexKind(t *testing.T) {
	for _, x := range []struct {
		tool         string
		input        cxObject
		what, target string
	}{
		{"Bash", cxObject{"command": "rg -n flour stock.csv"}, "run", "rg -n flour stock.csv"},
		{"apply_patch", cxObject{"command": "*** Begin Patch\n*** Update File: order.csv\n@@\n-1\n+2\n*** End Patch"}, "change", "order.csv"},
		{"collaborationspawn_agent", cxObject{"message": "count the cellar"}, "send", "count the cellar"},
		{"spawn_agent", cxObject{"message": "count the cellar"}, "send", "count the cellar"},
		{"mcp__codex_app__create_thread", cxObject{"prompt": "count the cellar"}, "send", "count the cellar"},
		{"mcp__mail__create_thread", cxObject{"prompt": "count the cellar"}, "run", ""}, // somebody else's, whatever it is called
		{"mcp__codex_apps__mail_create_thread", cxObject{"prompt": "count the cellar"}, "run", ""},
		{"mcp__mail__spawn_agent", cxObject{"message": "count the cellar"}, "run", ""},
		{"mcp__forms__request_user_input", cxObject{"questions": []any{}}, "run", ""},
		{"mcp__crm__update_goal", cxObject{"status": "blocked"}, "run", ""},
		{"request_user_input", cxObject{"questions": []any{}}, "question", ""},
		{"request_user_input_async", cxObject{"questions": []any{cxObject{"title": "Red or white?"}}}, "question", "Red or white?"},
		{"update_goal", cxObject{"status": "blocked"}, "question", "blocked"},
		{"update_goal", cxObject{"status": "complete", "note": "no longer blocked"}, "change", ""},
		{"update_plan", nil, "run", ""},
		{"wait_agent", nil, "read", ""},
		{"collaborationwait_agent", nil, "read", ""},
		{"multi_agent_v1wait_agent", nil, "read", ""},
		{"collaborationlist_agents", nil, "read", ""},
		{"clocksleep", cxObject{"duration_ms": 200}, "read", ""},
		{"read_mcp_resource", cxObject{"server": "cellar", "uri": "rack://4"}, "read", ""},
		{"webrun", cxObject{"search_query": []any{cxObject{"q": "corks"}}}, "read", ""},
		{"view_image", cxObject{"path": "label.png"}, "read", ""},
		{"collaborationinterrupt_agent", cxObject{"target": "cellar"}, "change", ""},
		{"multi_agent_v1close_agent", cxObject{"target": "cellar"}, "change", ""},
		{"close_agent", cxObject{"target": "cellar"}, "change", ""},
		{"write_stdin", cxObject{"session_id": 4, "chars": "yes\n"}, "change", ""},
		{"mcp__shop__list_orders", nil, "run", ""},
		{"mcp__shop__wait", nil, "run", ""},
	} {
		if what, target := codexKind(Call{Tool: x.tool, Input: x.input}); what != x.what || !strings.Contains(target, x.target) {
			t.Errorf("%s %v is a %s of %q, want %s of %q", x.tool, x.input, what, target, x.what, x.target)
		}
	}
}

// Tools of another server: what they were given, what came back and whether it worked. Which of them only read
// nobody can tell by the name, and what goes to another thread is a letter.
func TestCodexTools(t *testing.T) {
	item := func(id, tool, args, status, result string) string {
		return `{"timestamp":"2026-05-02T09:00:00Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"` + id + `","server":"x","tool":"` + tool + `","arguments":` + args + `,"status":"` + status + `","result":{"content":[{"type":"text","text":"` + result + `"}]}}}}`
	}
	a := cxRead(t, cxSample(t,
		item("1", "js", `{"title":"Fill in the order form","code":"await page.fill('#sacks', '40')"}`, "completed", "40 sacks"),
		item("2", "github.fetch_file", `{"path":"README.md"}`, "completed", "text"),
		item("3", "place_order", `{"item":"flour"}`, "failed", "the shop is closed"),
		item("4", "send_message_to_thread", `{"threadId":"t9","prompt":"Order the flour"}`, "completed", "ok"),
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"x","last_agent_message":null,"error":{"message":"Selected model is at capacity.","codex_error_info":"server_overloaded"}}}`))
	if len(a) != 5 || a[0].Kind != "use" || !strings.Contains(a[0].title(), "Fill in the order form") || a[0].Out != "40 sacks" || a[1].Kind != "use" || !a[2].acts() || a[2].OK == nil || *a[2].OK || a[2].Out != "the shop is closed" || a[3].Kind != "dispatch" || a[3].To != "t9" || a[4].Kind != "error" || a[4].Text != "Selected model is at capacity." {
		t.Fatalf("%+v", a)
	}
}
