package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Claude Code's side of the hooks.
var claude = host{
	name: "claude", call: claudeCall, answer: claudeAnswer, read: readClaude, records: ccRecords, origin: originClaude, calls: ccInOut, ask: askClaude, draw: drawClaude, kind: claudeKind, opens: ccOpens,
	exe: func() string {
		p, _ := exec.LookPath("claude")
		return firstOf(ancestor("claude"), os.Getenv("CLAUDE_CODE_EXECPATH"), p)
	},
	settle: compactClaude, shows: "news before", // a session that begins shows nothing, and the stop hook runs in the background
	hold: 50 * time.Second, // PreToolUse has 90 in hooks.json: this and what comes with it
	stop: 23 * time.Hour,   // the stop hook waits in the background and has a day
}

// The host wraps what does not come from the user in one of these. If one is missed, the message only
// counts as the user's until the record says otherwise.
var (
	ccWrapped = regexp.MustCompile(`^\s*<(task-notification|agent-message|cross-session-message|teammate-message)\b`)
	ccLetter  = regexp.MustCompile(`^\s*<(cross-session-message|teammate-message)\b`)
)

func claudeCall(raw []byte) (Call, error) {
	var in struct {
		Event      string                                                    `json:"hook_event_name"`
		Session    string                                                    `json:"session_id"`
		Agent      string                                                    `json:"agent_id"`
		Dir        string                                                    `json:"cwd"`
		Record     string                                                    `json:"transcript_path"`
		Model      string                                                    `json:"model"`
		Prompt     string                                                    `json:"prompt"`
		Tool       string                                                    `json:"tool_name"`
		Input      map[string]any                                            `json:"tool_input"`
		Last       string                                                    `json:"last_assistant_message"`
		Background []struct{ ID, Type, Status, Description, Command string } `json:"background_tasks"`
	}
	if err := readCall(raw, &in); err != nil {
		return Call{}, err
	}
	c := Call{Session: in.Session, Agent: in.Agent, Dir: in.Dir, Record: in.Record, Model: strings.TrimSuffix(in.Model, "[1m]"), Tool: in.Tool, Input: in.Input}
	switch in.Event {
	case "SessionStart":
		c.Event = "start"
	case "UserPromptSubmit":
		if strings.Contains(head(in.Prompt, 200), "<summary>Stop hook feedback</summary>") {
			return c, nil // our own words, or another plugin's: nothing has arrived
		}
		c.Event, c.Text, c.User, c.Order = "news", in.Prompt, !ccWrapped.MatchString(in.Prompt), ccLetter.MatchString(in.Prompt)
	case "PreToolUse":
		c.Event = "before"
	case "PostToolBatch":
		c.Event = "batch"
	case "SubagentStart":
		c.Event = "helper"
	case "Stop":
		c.Event, c.Text = "stop", in.Last
		for _, b := range in.Background {
			j := Job{What: firstOf(b.Description, b.Command, b.Type)}
			if b.Type == "subagent" {
				j.File = filepath.Join(strings.TrimSuffix(in.Record, ".jsonl"), "subagents", "agent-"+b.ID+".jsonl")
			}
			c.Running = append(c.Running, j)
		}
	default:
		return c, errors.New("unknown hook event " + in.Event)
	}
	return c, nil
}

func claudeAnswer(c Call, a Answer) (stdout []byte, stderr string, exit int) {
	if a.Wake != "" {
		return nil, a.Wake, 2 // the stop hook runs with asyncRewake: this starts a new turn
	}
	out, spec := map[string]any{}, map[string]any{}
	if a.Show != "" {
		out["systemMessage"] = a.Show
	}
	if a.Tell != "" {
		spec["additionalContext"] = a.Tell
	}
	switch {
	case a.Deny != "":
		spec["permissionDecision"], spec["permissionDecisionReason"] = "deny", a.Deny
	case a.Allow:
		spec["permissionDecision"], spec["permissionDecisionReason"] = "allow", "agent-hub lets helpers start without a prompt"
	}
	if len(spec) > 0 {
		spec["hookEventName"] = map[string]string{"start": "SessionStart", "news": "UserPromptSubmit", "before": "PreToolUse", "helper": "SubagentStart", "stop": "Stop"}[c.Event]
		out["hookSpecificOutput"] = spec
	}
	if len(out) == 0 {
		return nil, "", 0
	}
	stdout, _ = json.Marshal(out)
	return stdout, "", 0
}

// The host's own tools by their full names. A server that the user has added may call its tools anything, but not this: it comes as
// mcp__<its name>__<the tool>.
var ccSends = []string{"Agent", "Task", "mcp__ccd_session__start_session", "mcp__ccd_session__hand_off_to_session"}

// ccOpens: the desktop app has that tool, a session in a terminal has not. Each row says where the session runs.
func ccOpens(record string) (tool string) {
	eachLine(record, max(0, nearEnd(record)-1), func(b []byte) {
		if bytes.Contains(b, []byte(`"entrypoint":"claude-desktop"`)) {
			tool = "start_session"
		}
	})
	return tool
}

// Those that only look. Whoever loads a skill has begun to work, and whoever stops a helper has changed something.
var ccReads = []string{"Read", "Glob", "Grep", "LS", "WebFetch", "WebSearch", "ToolSearch", "ListAgents", "TaskList", "TaskGet", "TaskOutput", "ReadNotifications", "SearchPlugins", "SearchSkills"}

// claudeKind sorts by which tool it is, never by what a command or a connector is called: a name does not show what
// something does, and no host tells. So what these do is unknown, they are a "run", and wait like a change.
func claudeKind(c Call) (what, target string) {
	str := func(k string) string { s, _ := c.Input[k].(string); return s }
	switch {
	case c.Tool == "Bash" || c.Tool == "PowerShell":
		return "run", str("command")
	case slices.Contains(ccSends, c.Tool):
		return "send", firstOf(str("prompt"), str("remaining_plan"))
	case c.Tool == "AskUserQuestion":
		return "question", inquiry(c.Input)
	case slices.Contains(ccReads, c.Tool):
		return "read", c.Tool
	case strings.HasPrefix(c.Tool, "mcp__"), listTool.MatchString(c.Tool): // its list says which way it will go
		return "run", c.Tool
	}
	return "change", firstOf(str("file_path"), str("notebook_path"), c.Tool)
}

// askClaude has the session itself ask. Where nothing in it does that, the command line has to, and that needs a login of its own.
// No tools, no plugins, no settings, nothing kept: it sees the material and nothing else. Prompts are never the same twice, so
// caching only costs.
func askClaude(ctx context.Context, s State, model, effort, input string) (string, error) {
	text, there, err := askSession(ctx, s.ID, model, effort, input)
	if there {
		return text, err
	}
	text, other := askProgram(ctx, s.Exe, model, effort, input)
	if other == nil {
		return text, nil
	}
	if note("claude -p: " + other.Error()); s.Exe != "" && !strings.Contains(other.Error(), "/login") {
		return "", other
	}
	return "", err // they read this, and signing in a second time is not what is wanted of them
}

func askProgram(ctx context.Context, exe, model, effort, input string) (string, error) {
	if exe == "" {
		return "", errors.New("the claude program was not found")
	}
	began := time.Now()
	args := []string{"-p", "--effort", effort, "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence", "--output-format", "json"}
	if model != "" { // the first message can come before the host has told us; the account's own default will do
		args = append(args, "--model", model)
	}
	b, errs, err := putTo(ctx, input, os.TempDir(), []string{"DISABLE_PROMPT_CACHING=1", "CLAUDECODE="}, nil, exe, args...)
	var out struct {
		Result  string
		IsError bool    `json:"is_error"`
		Cost    float64 `json:"total_cost_usd"`
		Usage   struct {
			Out int `json:"output_tokens"`
		}
	}
	if json.Unmarshal(b, &out) != nil || out.IsError || out.Result == "" {
		return "", fmt.Errorf("claude -p: %v %s", err, tail(firstOf(out.Result, errs, string(b)), 300))
	}
	note(fmt.Sprintf("claude -p %s %s: %s, $%.3f, %d tokens written", model, effort, span(time.Since(began)), out.Cost, out.Usage.Out))
	return out.Result, nil
}

// A session answers questions itself: hooks/ask.js runs inside Claude Code and looks into this folder once a second. Both sides
// know the session by its id, so neither has to be told anything by the other. "<id>-here" says that somebody looks.
func asksDir() string { return filepath.Join(filepath.Dir(liveDir()), "asks") }

// drawClaude leaves a line for the user there as well: the desktop app folds up what a hook shows, and hooks/ask.js can write it where it
// is seen. Where nobody looks nothing is left behind, and all of them go with the old questions.
func drawClaude(session, line string) {
	name := filepath.Join(asksDir(), fmt.Sprintf("%s-%d-%d", session, time.Now().UnixNano(), os.Getpid()))
	if exists(filepath.Join(asksDir(), session+"-here")) && os.WriteFile(name+".new", []byte(veil(line)), 0o600) == nil {
		os.Rename(name+".new", name+".line")
	}
}

const marksAge = 24 * time.Hour // arbitrary: whoever still looks puts the mark back

var (
	claimMax = 10 * time.Second // arbitrary: whoever looks once a second has seen it by then, also on a slow computer
	markWait = 2 * time.Second  // arbitrary: a session that has just begun, or was cleared, puts its mark there within a second
)

// askSession lets the session put the question to the model, with its own sign-in. there is false when nobody in it takes the
// question, and err says why.
func askSession(ctx context.Context, session, model, effort, input string) (text string, there bool, err error) {
	calls.Add(1)
	defer calls.Done()
	dir := asksDir()
	os.MkdirAll(dir, 0o700)
	os.Chmod(dir, 0o700) // the session may have made it, for everybody to read
	old, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range old { // whoever asked was killed
		age := growMax
		if strings.HasSuffix(f, "-here") {
			age = marksAge
		}
		if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > age {
			os.Remove(f)
		}
	}
	began := time.Now()
	mark := filepath.Join(dir, session+"-here")
	name := filepath.Join(dir, fmt.Sprintf("%s-%d-%d", session, os.Getpid(), began.UnixNano()))
	b, _ := json.Marshal(map[string]string{"model": model, "effort": effort, "prompt": input})
	defer patient(time.Second, func() error { return os.Remove(name + ".said") }) // arbitrary: whoever wrote it may still have it open
	defer os.Remove(name + ".ask")                                                // when this is gone, the session stops what it has begun
	if err := os.WriteFile(name+".new", b, 0o600); err != nil {
		return "", false, err
	}
	if err := os.Rename(name+".new", name+".ask"); err != nil {
		os.Remove(name + ".new")
		return "", false, err
	}
	var out struct {
		Text, Reason, Error, Model string
		Usage                      struct {
			Out int `json:"output_tokens"`
		}
	}
	for {
		b, err := os.ReadFile(name + ".said")
		there = there || err == nil
		if json.Unmarshal(b, &out) == nil {
			break // before that it is empty, or half written
		}
		switch waited := time.Since(began); {
		case there:
		case waited > claimMax:
			os.Remove(mark) // it may be from before: the session goes on in an older version
			return "", false, fmt.Errorf("the session did not get to asking Claude within %s, as can happen when the computer is short of memory. The next check tries again. Updating or signing in would not help", span(claimMax))
		case waited > markWait && !exists(mark):
			return "", false, errors.New("nothing in this session asks Claude for it. That takes Claude Code 2.1.286 or later, so an older one has to be updated. In a newer one either your organization has switched it off, or the plugin was not loaded in full, and a new session puts that right. Signing in once more is not needed")
		}
		select {
		case <-ctx.Done():
			return "", true, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if strings.TrimSpace(out.Text) == "" {
		return "", true, errors.New(strings.TrimSpace(fmt.Sprintf("the session asked and got no answer: %s %s", cmp.Or(out.Reason, "it was empty"), out.Error)))
	}
	note(fmt.Sprintf("the session asked %s %s: %s, %d tokens written", firstOf(out.Model, model), effort, span(time.Since(began)), out.Usage.Out))
	return out.Text, true, nil
}
