package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// What the outsider has written is of use only when the session gets to read it. On Codex the stop hook has to go before an answer may
// be there, nothing wakes the session after that, and only what the user types runs a hook.

const dinnerDue = "A menu without nuts" // what the look at the stop finds

// late is a session that said a word and stopped. Its reply was read when the stop hook had gone already.
func late(t *testing.T, on func(*testing.T) *stage) *stage {
	st := on(t)
	st.says(map[string]string{"news": dinnerBrief, "stop": dinnerBrief, "letter": `{"changes": false}`})
	st.call("news", Call{User: true, Order: true, Text: "The dinner: no nuts, in anything"})
	st.busy.Wait()
	st.delay, st.h.stop = 500*time.Millisecond, 100*time.Millisecond
	if a := st.call("stop", Call{Text: "The dinner is as good as ready."}); a.Wake != "" {
		t.Fatal("somebody has read it in time, so this tries nothing:", a.Wake)
	}
	st.busy.Wait()
	return st
}

// It comes with whatever they type next, and once.
func TestLateWithTheirNextWords(t *testing.T) {
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		t.Run(name, func(t *testing.T) {
			st := late(t, on)
			st.says(map[string]string{"news": `{"leave": true}`, "stop": `{"leave": true}`})
			a := st.call("news", Call{User: true, Order: true, Text: "Thanks. And how is the hall?"})
			if !strings.Contains(a.Tell, dinnerDue) || !strings.Contains(a.Tell, "No nuts anywhere") || a.Deny != "" {
				t.Errorf("it does not hear what was found after it had stopped: %+v", a)
			}
			if !strings.Contains(a.Show, "Dinner without nuts") && !strings.Contains(strings.Join(st.state().Lines, ""), "Dinner without nuts") {
				t.Error("and they do not see how they are understood:", a.Show)
			}
			st.busy.Wait()
			if a := st.write("hall.md"); a.Deny != "" {
				t.Error("held back for what it has read already:", a.Deny)
			}
			if a := st.call("news", Call{User: true, Order: true, Text: "And the band?"}); a.Tell != "" {
				t.Error("told twice:", a.Tell)
			}
			st.busy.Wait()
			change("claude", "s1", func(s *State) {
				s.N, s.Brief.Off = s.N+1, &Course{Hand: many[Hand]{{What: "Folding the four hundredth napkin", Course: "lost sight"}}}
			})
			if a := st.call("news", Call{User: true, Order: true, Text: "And the cake?"}); !strings.Contains(a.Tell, "four hundredth napkin") {
				t.Error("it had come off what they want, and never hears of it:", a.Tell)
			}
			st.busy.Wait()
		})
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
