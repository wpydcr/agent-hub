package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// When somebody looks goes by what has happened and by the clock, never by what a thing is called or how often it came up.

// did writes an action and what came of it into the record.
func (st *stage) did(tool string, input cxObject, out string) {
	id := fmt.Sprint("d", time.Now().UnixNano())
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": tool, "input": input}}}})
	st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": out}}}})
}

// Until what they said has been thought through nothing goes ahead but the host's own tools for looking. What a command or a
// connector does nobody can tell by its name.
func TestNoNameLetsAnythingThrough(t *testing.T) {
	// The current-step material is the same regardless of the host tool name.
	// This catches the old shortcut that treated a familiar connector as proof
	// that the step was on the user's path.
	events := []Event{{Kind: "user", Text: "Move the clinic, open by March"}}
	var want string
	for _, tool := range []string{"Bash", "mcp__desk__list_letters", "update_plan"} {
		current := append(events, Event{Kind: "run", Text: "inspect the lease", Note: tool})
		got, err := (Brief{Goal: &Goal{Job: "Move the clinic"}}).steered(`{"job":"Move the clinic","in_hand":[{"what":"Inspecting the lease","course":"against them","against":"open by March"}],"say":"Stop and return to the lease"}`, current)
		if err != nil || got.Next == "" || got.Off == nil {
			t.Fatalf("tool %q changed the current-step verdict: %#v %v", tool, got, err)
		}
		if want == "" {
			want = got.Next
		} else if got.Next != want {
			t.Fatalf("tool name changed the boundary material for %q", tool)
		}
	}
}

// They only ask something. What has to be looked up for that waits for the thought and is not refused; changing something is.

// What goes against something they set is found by what was done, whatever it was called. All of it since the last look is
// put before the outsider, and what it says to stop is stopped at the next action.

// Helpers report every few minutes, or the user has a word in the middle of it, and each time that is thought through. The look at what
// the session itself does comes all the same, and so does one at what it did before they spoke again.

func newsDoesNotPutTheLookOff(t *testing.T, who string) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief})
	st.call("news", Call{User: true, Text: "Move the clinic, open by March, lease first."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.did("Bash", cxObject{"command": "draw plan.svg"}, "ok")
	report := func(what string) {
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": who}, "message": cxObject{"content": what}})
		st.call("news", Call{User: who == "human", Text: what})
		st.write("a.md")
		st.busy.Wait()
	}
	if st.later(lookEvery - time.Second); who == "human" {
		st.call("batch", Call{})
	}
	report("Two movers have answered.")
	if in := st.asked.Load().(string); !strings.Contains(in, "Two movers have answered.") {
		t.Fatal("nobody thought about the report:", in)
	}
	st.later(2 * time.Second)
	st.write("b.md")
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.Contains(in, "draw plan.svg") || !strings.Contains(in, "It has not handed anything to the user.") {
		t.Errorf("it has been at it for ten minutes, and nobody looks at what it does because something has come in (%s): %s", who, in[strings.LastIndex(in, "Material:"):])
	}

	st.did("Bash", cxObject{"command": "order new-doors"}, "ok")
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "How far are you?"}})
	st.call("news", Call{User: true, Text: "How far are you?"})
	st.write("c.md")
	st.busy.Wait()
	st.call("stop", Call{Text: "The lease is being read."})
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.Contains(in, "order new-doors") || strings.Contains(in, "draw plan.svg") {
		t.Error("what it did before they spoke again is seen by nobody, or old things come up twice:", in[len(thinkPrompt):])
	}
}

// Whoever is in the middle of it does not notice that it no longer leads to what they want. That is all the outsider is asked
// when a session has been at it for a while, of each thing it is at: that one of them is right does not cover up for the next.
// The session reads the answer before it goes on, once, and it does not pass for their word.

// An answer that names nothing the session is at has not answered. And what only another session forbids is not held against it in
// their name.

// The outsider sees who is at work for the session, or it would send out the same again and could not have them called back.
func TestWhoIsStillAtWork(t *testing.T) {
	st := onStage(t)
	sent := func(id, what string) {
		st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": "Agent", "input": cxObject{"description": what, "prompt": what}}}}})
		st.line(cxObject{"type": "user", "timestamp": now(), "toolUseResult": cxObject{"status": "async_launched"}, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": "started"}}}})
	}
	sent("h1", "Ask the town about parking")
	sent("h2", "Find out what the X-ray machine weighs")
	st.line(cxObject{"type": "attachment", "timestamp": now(), "attachment": cxObject{"type": "queued_command", "origin": cxObject{"kind": "task-notification"}, "prompt": "<task-notification>\n<task-id>a7</task-id>\n<tool-use-id>h1</tool-use-id>\n<status>completed</status>\n</task-notification>"}})
	evs, _, _ := readClaude(st.path, 0)
	if out := section(Material{Events: evs}.text(atTimer), "Helpers that have not handed back yet"); !strings.Contains(out, "X-ray machine weighs") || strings.Contains(out, "parking") {
		t.Error("the outsider does not see who is at work now:", out)
	}
}
