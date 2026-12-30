package main

import (
	"os"
	"strings"
	"testing"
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
