package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A late review belongs to a reply the user already has.
func late(t *testing.T, on func(*testing.T) *stage) *stage {
	st := on(t)
	st.says(map[string]string{"news": dinnerBrief, "stop": dinnerBrief, "letter": `{"changes": false}`})
	st.call("news", Call{User: true, Order: true, Text: "The dinner: no nuts, in anything"})
	st.busy.Wait()
	st.write("menu.md")
	st.delay, st.h.stop = 500*time.Millisecond, 100*time.Millisecond
	if a := st.call("stop", Call{Text: "The dinner is as good as ready."}); a.Wake != "" {
		t.Fatal("somebody has read it in time, so this tries nothing:", a.Wake)
	}
	st.busy.Wait()
	return st
}

func TestExpiredReviewCannotReopenWork(t *testing.T) {
	for _, on := range []func(*testing.T) *stage{onStage, onCodex} {
		st := late(t, on)
		st.says(map[string]string{"letter": `{"size":"answer"}`})
		a := st.call("news", Call{User: true, Text: "What time does the hall close?"})
		if strings.Contains(a.Tell, "No nuts anywhere") || st.state().Woken != 0 {
			t.Errorf("a late review got through: %+v", a)
		}
		st.busy.Wait()
	}
}

// They only ask something, and nothing is owed: there is nothing it has to hear.
func TestNothingLate(t *testing.T) {
	st := onCodex(t)
	st.says(map[string]string{"news": `{"want":"When the hall opens","size":"answer"}`})
	st.call("news", Call{User: true, Order: true, Text: "When does the hall open?"})
	st.busy.Wait()
	if a := st.call("news", Call{User: true, Order: true, Text: "And on Sunday?"}); a.Tell != "" {
		t.Error("told what it has answered already:", a.Tell)
	}
	st.busy.Wait()
}

// A timer or a letter gets it going, and no hook tells of that on Codex. It says a word and stops: now it hears what was found the last
// time, at once, and nobody pays for another look before it has.

// What has just come in may have settled what was missing. So a letter that nobody has thought about yet goes first, and where the stop
// hook can wait as long as it takes, the reply is read.

// An app that was open while a new version came goes on with the hooks of the one before, and those hold next to nothing back. So it reads
// what there is with the result of its next action, and the user hears how to mend that. Where a hook can hold it back, that one does.

// To suggest what they may type next, the app opens a thread that it does not keep. All hooks run there too, and there is no record to
// read. Nobody works in it: nothing is written down, nobody thinks and nobody waits. One that is kept goes through the same calls.
func TestThreadThatIsNotKept(t *testing.T) {
	for _, kept := range []bool{true, false} {
		st := onCodex(t)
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

// Codex needs up to ten seconds to end after it has answered. The first action of the session waits for the answer, not for that.
