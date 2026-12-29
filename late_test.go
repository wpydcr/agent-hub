package main

import (
	"encoding/json"
	"testing"
	"time"
)

// To suggest what they may type next, the app opens a thread that it does not keep. All hooks run there too, and there is no record to
// read. Nobody works in it: nothing is written down, nobody thinks and nobody waits. One that is kept goes through the same calls.
func TestThreadThatIsNotKept(t *testing.T) {
	for _, kept := range []bool{true, false} {
		st := onCodex(t)
		st.line(cxSaid(time.Now(), "Plan the harvest"))
		for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "Interrupt"} {
			in := cxObject{"hook_event_name": event, "session_id": "s1", "cwd": st.root, "transcript_path": nil,
				"prompt": "Three things they may ask next about the harvest", "tool_name": "Bash", "tool_input": cxObject{"command": "ls"}, "last_assistant_message": "1. When do the pickers come?"}
			if kept {
				in["transcript_path"] = st.path
			}
			raw, _ := json.Marshal(in)
			c, err := codexCall(raw)
			if err != nil {
				t.Fatal(err)
			}
			if out, _, _ := codexAnswer(c, gate(st.h, c)); !kept && len(out) > 0 {
				t.Errorf("%s says something in a thread that nobody sees: %s", event, out)
			}
		}
		st.busy.Wait()
		if exists(statePath("claude", "s1")) != kept || st.calls.Load() > 0 != kept {
			t.Errorf("a thread that is kept %v: written down %v, and the outsider was asked %d times", kept, exists(statePath("claude", "s1")), st.calls.Load())
		}
	}
}
