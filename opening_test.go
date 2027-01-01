package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// Claude Code writes the record of a new session down only after the hooks for its beginning and for the first message have run. Whose
// session it is shows nowhere before that. So each hears how to go about the work once the record is there, once, and only its own part.
func TestOpeningWaitsForTheRecord(t *testing.T) {
	letter := func(text string) string {
		return `{"type":"user","timestamp":"` + now() + `","turnOrigin":"host_synthetic","message":{"content":"` + text + `"}}`
	}
	typed := func(text string) string {
		return `{"type":"user","timestamp":"` + now() + `","origin":{"kind":"human"},"message":{"content":"` + text + `"}}`
	}
	codexRow := func(source string) string {
		return `{"type":"session_meta","payload":{"id":"s1","source":"vscode","thread_source":"` + source + `"}}`
	}
	for name, x := range map[string]struct {
		on    func(*testing.T) *stage
		row   string
		child bool
	}{
		"launched, a tour":     {onStage, letter("Measure the ramps of six museums"), true},
		"launched, a cookbook": {onStage, letter("Check the weights in the soup recipes"), true},
		"theirs":               {onStage, typed("Plan a day at the museum for forty children"), false},
		"launched on Codex":    {onCodex, codexRow("agent_created_thread"), true},
		"theirs on Codex":      {onCodex, codexRow("user"), false},
	} {
		t.Run(name, func(t *testing.T) {
			st := x.on(t)
			os.Remove(st.path)
			said := st.call("start", Call{}).Tell + st.call("news", Call{Text: "the first message"}).Tell
			os.WriteFile(st.path, []byte(x.row+"\n"), 0o600)
			for range 3 {
				said += st.write("notes.md").Tell
			}
			mine, other := putIt, childIt
			if x.child {
				mine, other = childIt, putIt
			}
			if strings.Count(said, mine) != 1 || strings.Contains(said, other) {
				t.Errorf("it reads:\n%s", said)
			}
			said = st.call("start", Call{Fresh: true}).Tell + st.write("notes.md").Tell // its memory was cut down
			if strings.Count(said, mine) != 1 || strings.Contains(said, other) {
				t.Errorf("after its memory was cut down it reads:\n%s", said)
			}
		})
	}
}

// Whose last reply gets to the one that launched it is told to put the result there. In the Codex app nobody gets that reply: the
// session has to write to the one that launched it. A command line has no tool for that and reads the reply.
func TestResultGetsToWhoeverLaunchedIt(t *testing.T) {
	const write = "send_message_to_thread"
	meta := func(app, source string) string {
		return `{"type":"session_meta","payload":{"id":"s1","originator":"` + app + `","source":"vscode","thread_source":"` + source + `"}}`
	}
	letter := asJSON(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "name": "create_thread", "output": "<codex_delegation>\n  <source_thread_id>planner</source_thread_id>\n  <input>Find a band for the fair</input>\n</codex_delegation>"}})
	for name, x := range map[string]struct {
		on    func(*testing.T) *stage
		rows  []string
		reads string // the one that it gets: write, "final reply" or "Keep corrections here"
	}{
		"Codex app, launched":          {onCodex, []string{meta("Codex Desktop", "agent_created_thread"), letter}, write},
		"Codex app, launched, no kind": {onCodex, []string{meta("Codex Desktop", "user"), letter}, write},
		"Codex app, theirs":            {onCodex, []string{meta("Codex Desktop", "user"), asJSON(cxSaid(time.Now(), "Find a band for the fair"))}, "Keep corrections here"},
		"Codex command line, launched": {onCodex, []string{meta("codex_exec", "agent_created_thread"), letter}, "final reply"},
		"Codex command line, theirs":   {onCodex, []string{meta("codex_cli_rs", "user"), asJSON(cxSaid(time.Now(), "Sort the seeds"))}, "Keep corrections here"},
		"Claude Code, launched":        {onStage, []string{`{"type":"user","timestamp":"` + now() + `","turnOrigin":"host_synthetic","message":{"content":"Measure the ramps"}}`}, "final reply"},
		"Claude Code, theirs":          {onStage, []string{ccTyped("u1", "Measure the ramps", 0)}, "Keep corrections here"},
	} {
		t.Run(name, func(t *testing.T) {
			st := x.on(t)
			os.WriteFile(st.path, []byte(strings.Join(x.rows, "\n")+"\n"), 0o600)
			said := st.write("notes.md").Tell + st.write("notes.md").Tell
			for _, part := range []string{write, "in your final reply", "Keep corrections here"} {
				if want := strings.Contains(part, x.reads); strings.Count(said, part) != map[bool]int{true: 1}[want] {
					t.Errorf("%q, wanted %t: %s", part, want, said)
				}
			}
			if want := !strings.HasSuffix(name, "theirs"); strings.Contains(said, "Never ask the user") != want { // they do not talk to it
				t.Errorf("it reads whom to ask, wanted %t: %s", want, said)
			}
		})
	}
}
