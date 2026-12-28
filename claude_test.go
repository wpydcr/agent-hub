package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func ccIn(t *testing.T, event string, more cxObject) Call {
	t.Helper()
	in := cxObject{"hook_event_name": event, "session_id": "s1", "cwd": "/trip", "transcript_path": "/r/s1.jsonl"}
	for k, v := range more {
		in[k] = v
	}
	b, _ := json.Marshal(in)
	c, err := claudeCall(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClaudeCall(t *testing.T) {
	if c := ccIn(t, "UserPromptSubmit", cxObject{"prompt": "Plan four days in Lisbon with my parents"}); c.Event != "news" || !c.User {
		t.Errorf("%+v", c)
	}
	if c := ccIn(t, "UserPromptSubmit", cxObject{"prompt": "<task-notification>\n<task-id>a1</task-id>"}); c.User {
		t.Error("a helper's report was taken for the user")
	}
	if c := ccIn(t, "PostToolBatch", nil); c.Event != "batch" {
		t.Errorf("%+v", c)
	}
	c := ccIn(t, "Stop", cxObject{"last_assistant_message": "The hotels are being checked.", "background_tasks": []any{cxObject{"type": "subagent", "description": "check hotel lifts"}}})
	if c, err := claudeCall([]byte(`{"hook_event_name":"UserPromptSubmit","prompt":"<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\nagent-hub read what"}`)); err != nil || c.Event != "" {
		t.Error("waking a session is no news", c, err)
	}
	if c.Event != "stop" || len(c.Running) != 1 || c.Running[0].What != "check hotel lifts" || c.Running[0].Watch || c.Timer {
		t.Errorf("%+v", c)
	}
	if c := ccIn(t, "Stop", cxObject{"session_crons": []any{cxObject{"id": "c1", "schedule": "0 9 * * *", "prompt": "Look at the fares"}}}); !c.Timer {
		t.Error("it has set itself a timer, and nobody knows")
	}
	if c := ccIn(t, "Stop", cxObject{"background_tasks": []any{cxObject{"type": "monitor", "description": "comments on the page"}}}); !c.Running[0].Watch {
		t.Error("it only looks out for something, and counts as work")
	}
}

func TestClaudeAnswer(t *testing.T) {
	c := ccIn(t, "PreToolUse", cxObject{"tool_name": "Write"})
	out, _, exit := claudeAnswer(c, Answer{Tell: "book nothing yet", Show: "You want: a trip without stairs"})
	for _, want := range []string{`"additionalContext":"book nothing yet"`, `"systemMessage":"You want: a trip without stairs"`, `"hookEventName":"PreToolUse"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%s is missing in %s", want, out)
		}
	}
	if exit != 0 || strings.Contains(string(out), "permissionDecision") {
		t.Error("advice changed permissions")
	}
	if out, _, _ := claudeAnswer(c, Answer{}); len(out) > 0 {
		t.Errorf("nothing to say, yet %s", out)
	}
	if _, stderr, exit := claudeAnswer(ccIn(t, "Stop", nil), Answer{Wake: "the third day is still empty"}); exit != 2 || stderr != "the third day is still empty" {
		t.Error("a stopped session wakes on exit code 2 and reads stderr")
	}
}

func TestClaudeKind(t *testing.T) {
	for _, x := range []struct {
		tool  string
		input cxObject
		what  string
	}{
		{"Read", cxObject{"file_path": "/trip/notes.md"}, "read"},
		{"Write", cxObject{"file_path": "/trip/plan.md"}, "change"},
		{"Bash", cxObject{"command": "grep -n lift hotels.csv"}, "run"},
		{"PowerShell", cxObject{"command": "python book.py"}, "run"},
		{"Agent", cxObject{"prompt": "find hotels with a lift"}, "send"},
		{"mcp__ccd_session__start_session", cxObject{"prompt": "find hotels with a lift"}, "send"},
		{"mcp__ccd_session__hand_off_to_session", cxObject{"remaining_plan": "find hotels with a lift"}, "send"},
		{"mcp__rental__start_session", cxObject{"prompt": "a car for four days"}, "run"},
		{"mcp__rental__hand_off_to_session", cxObject{"remaining_plan": "a car for four days"}, "run"},
		{"AskUserQuestion", cxObject{"questions": []any{cxObject{"question": "Which hotel?"}}}, "question"},
		{"mcp__mail__list_drafts", nil, "run"},
		{"mcp__mail__mark_sent", nil, "run"},
		{"mcp__app__update_plan", nil, "run"},
		{"TodoWrite", nil, "run"},
		{"TaskUpdate", cxObject{"taskId": "2", "status": "completed"}, "run"},
		{"Skill", cxObject{"skill": "city-guide"}, "change"},
		{"TaskStop", cxObject{"task_id": "a1"}, "change"},
		{"EnterPlanMode", nil, "change"},
		{"SuggestSkills", cxObject{"keywords": []any{"travel"}}, "change"}, // it puts a card in front of them
		{"Grep", cxObject{"pattern": "lift"}, "read"},
		{"WebSearch", cxObject{"query": "hotels with a lift"}, "read"},
		{"ToolSearch", cxObject{"query": "maps"}, "read"},
		{"TaskOutput", cxObject{"task_id": "a1"}, "read"},
		{"ReadNotifications", nil, "read"},
		{"SomethingNew", nil, "change"},
	} {
		if what, _ := claudeKind(Call{Tool: x.tool, Input: x.input}); what != x.what {
			t.Errorf("%s %v is a %s, want %s", x.tool, x.input, what, x.what)
		}
		if e := ccCall(ccBlock{Name: x.tool, Input: x.input}, time.Time{}); (e[0].Kind == "dispatch") != (x.what == "send") {
			t.Errorf("%s is a %s in the record and a %s at the gate", x.tool, e[0].Kind, x.what)
		}
	}
}

// Costs a real call: AGENT_HUB_LIVE=1 go test -run TestClaudeLive
func TestClaudeLive(t *testing.T) {
	if os.Getenv("AGENT_HUB_LIVE") == "" {
		t.Skip()
	}
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Second)
	defer stop()
	start := time.Now()
	s, err := askClaude(ctx, State{Exe: claude.exe()}, "haiku", "low", "Reply with the last word of the material and nothing else.", "Whoever looks in from outside is an outsider")
	t.Log(claude.exe(), time.Since(start).Round(100*time.Millisecond), s, err)
	if err != nil || !strings.Contains(strings.ToLower(s), "outsider") {
		t.Fail()
	}
}
