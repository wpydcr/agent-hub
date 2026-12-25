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
	if c.Event != "stop" || len(c.Running) != 1 || c.Running[0].What != "check hotel lifts" {
		t.Errorf("%+v", c)
	}
}

func TestClaudeAnswer(t *testing.T) {
	c := ccIn(t, "PreToolUse", cxObject{"tool_name": "Write"})
	out, _, exit := claudeAnswer(c, Answer{Deny: "book nothing yet", Show: "You want: a trip without stairs"})
	for _, want := range []string{`"permissionDecision":"deny"`, `"permissionDecisionReason":"book nothing yet"`, `"systemMessage":"You want: a trip without stairs"`, `"hookEventName":"PreToolUse"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%s is missing in %s", want, out)
		}
	}
	if exit != 0 {
		t.Error("a deny is an answer, not a failure")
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
		{"Bash", cxObject{"command": "cd /trip && grep -n lift hotels.csv | head -5 2>/dev/null"}, "read"},
		{"Bash", cxObject{"command": "grep lift hotels.csv > short.csv"}, "change"},
		{"Bash", cxObject{"command": "git -C /trip log --oneline -3; git push"}, "change"},
		{"Bash", cxObject{"command": "curl -s https://example.org/lifts"}, "read"},
		{"Bash", cxObject{"command": "python book.py"}, "change"},
		{"Agent", cxObject{"prompt": "find hotels with a lift"}, "send"},
		{"mcp__app__start_session", cxObject{"prompt": "find hotels with a lift"}, "send"},
		{"AskUserQuestion", cxObject{"questions": []any{cxObject{"question": "Which hotel?"}}}, "question"},
		{"mcp__mail__list_drafts", nil, "read"},
		{"mcp__mail__send_message", nil, "change"},
	} {
		if what, _ := claudeKind(Call{Tool: x.tool, Input: x.input}); what != x.what {
			t.Errorf("%s %v is a %s, want %s", x.tool, x.input, what, x.what)
		}
	}
	if _, target := claudeKind(Call{Tool: "mcp__mail__send_message", Input: cxObject{"to": "rivera@hotel.example", "body": "Is there a lift?"}}); !strings.Contains(target, "rivera@hotel.example") {
		t.Error("a limit about whom to write to cannot be noticed:", target)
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
	s, err := askClaude(ctx, claude.exe(), "haiku", "low", "Reply with the single word: outsider")
	t.Log(claude.exe(), time.Since(start).Round(100*time.Millisecond), s, err)
	if err != nil || !strings.Contains(strings.ToLower(s), "outsider") {
		t.Fail()
	}
}

// Looking around never waits, and nothing that changes something passes for looking.
func TestReadOnly(t *testing.T) {
	for _, c := range []string{
		`grep -n 'salt\|pepper; rm > 3' recipes.txt | head -5`,
		`for f in menu.txt prices.txt; do echo "== $f: $(wc -l < "$f") > $(grep -c 'soup' "$f")"; head -c 64 "$f" | od -c; done`,
		"# what's on the list\nls; timeout 20 find . -name '*.md'",
		`curl -s -o /dev/null -w '%{http_code} > ok' https://example.org 2>&1`,
		`if [ -f menu.txt ]; then cat menu.txt; else echo "none; > yet"; fi`,
		`cd "$HOME/kitchen" && awk '$3 > 5 {print $1}' prices.txt | tr 'a-z' 'A-Z'`,
		`Get-ChildItem 'D:\kitchen' | Where-Object { $_.Length -gt 5 } | Sort-Object Name`,
	} {
		if !readOnly(c) {
			t.Error("has to wait:", c)
		}
	}
	for _, c := range []string{
		`for f in *.tmp; do rm "$f"; done`,
		`if [ -f menu.txt ]; then bash send.sh; fi`,
		`cd "$HOME"; sort prices.txt > "$HOME/sorted.txt"; cd "$HOME"`,
		`echo "$(rm menu.txt)"`,
		"echo \"`rm menu.txt`\"",
		`echo "soup" && echo "it's`,
		`timeout 30 python order.py "salt"`,
		`curl -s -o menu.txt https://example.org`,
		`"/usr/bin/rm" menu.txt`,
	} {
		if readOnly(c) {
			t.Error("passes for looking:", c)
		}
	}
}
