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
	name: "claude", call: claudeCall, answer: claudeAnswer, read: readClaude, records: ccRecords, origin: originClaude, calls: ccInOut, ask: askClaude, draw: drawClaude, notify: notifyClaude, kind: claudeKind, opens: ccOpens, alone: ccAlone, leaves: ccLeaves,
	exe: func() string {
		p, _ := exec.LookPath("claude")
		return firstOf(ancestor("claude"), os.Getenv("CLAUDE_CODE_EXECPATH"), p)
	},
	settle: compactClaude, shows: "news before", // a session that begins shows nothing, and the stop hook runs in the background
	hold: 50 * time.Second, // PreToolUse has 90 in hooks.json: this and what comes with it
	stop: 23 * time.Hour,   // the stop hook waits in the background and has a day
	idle: 20 * time.Minute, // in a month of real records 19 stops that should not have been lasted longer, most of them for hours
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
		Mode       string                                                    `json:"permission_mode"`
		Batch      []struct {
			Tool  string          `json:"tool_name"`
			Input map[string]any  `json:"tool_input"`
			Back  json.RawMessage `json:"tool_response"`
		} `json:"tool_calls"`
		Timers []any `json:"session_crons"`
		Again  bool  `json:"stop_hook_active"`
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
		c.Event, c.Shut = "batch", ccShut(in.Mode, in.Dir)
		for _, b := range in.Batch {
			if !slices.Contains(ccWrites, b.Tool) || !bytes.Contains(b.Back, []byte("(delivery: queued;")) { // else that one has it already
				continue
			}
			to, _ := b.Input["to"].(string)
			id, _ := b.Input["session_id"].(string)
			text, _ := b.Input["message"].(string)
			c.Sent = append(c.Sent, Letter{From: ccTitle(State{Record: in.Record}), To: ccHosted(firstOf(to, id)), Text: text})
		}
	case "SubagentStart":
		c.Event = "helper"
	case "Interrupt":
		c.Event = "interrupt"
	case "Stop":
		c.Event, c.Text, c.Timer, c.Again = "stop", in.Last, len(in.Timers) > 0, in.Again
		for _, b := range in.Background {
			j := Job{What: firstOf(b.Description, b.Command, b.Type), Watch: b.Type == "monitor"}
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
	if a.Halt {
		out["continue"], out["stopReason"] = false, "agent-hub: nothing more to do until you write"
	}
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
		spec["hookEventName"] = map[string]string{"start": "SessionStart", "news": "UserPromptSubmit", "before": "PreToolUse", "batch": "PostToolBatch", "helper": "SubagentStart", "stop": "Stop"}[c.Event]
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

// ccWrites are the tools that write to another session. To one that is at work the app hands a letter only when that has stopped.
var ccWrites = []string{"SendMessage", "mcp__ccd_session_mgmt__send_message"}

// ccHosted finds a session by the number that the desktop app has for it. Claude Code keeps a file for each one that is open, with both
// numbers in it. When these do not agree on one, it is nobody.
func ccHosted(number string) (id string) {
	files, _ := filepath.Glob(filepath.Join(claudeHome(), "sessions", "*.json"))
	for _, f := range files {
		var s struct{ SessionID, HostSessionID string }
		if b, _ := os.ReadFile(f); number == "" || json.Unmarshal(b, &s) != nil || s.HostSessionID != number || s.SessionID == id {
			continue
		}
		if id != "" {
			return ""
		}
		id = s.SessionID
	}
	return id
}

// ccAlone: what a session of the desktop app starts on a command line counts as one of the app's, with somebody there. But the app has no
// number for it.
func ccAlone(session string) bool {
	if os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "claude-desktop" {
		return os.Getenv("CLAUDE_CODE_SESSION_ATTENDED") == "0"
	}
	files, _ := filepath.Glob(filepath.Join(claudeHome(), "sessions", "*.json"))
	return slices.ContainsFunc(files, func(f string) bool {
		var s struct{ SessionID, HostSessionID string }
		b, _ := os.ReadFile(f)
		return json.Unmarshal(b, &s) == nil && s.SessionID == session && s.HostSessionID == ""
	})
}

// ccLeaves goes by the file that each running Claude Code keeps, with the conversation it has open. After /clear or /resume there is
// another one in it at once. When it ends, the file goes, but only after it has waited 30 seconds for the hooks that still run, and
// nothing tells these. One that is just being written says nothing.
func ccLeaves(session string) (left func() bool) {
	has := func(f string) bool {
		var s struct{ SessionID string }
		err := patient(100*time.Millisecond, func() error { // arbitrary
			b, err := os.ReadFile(f)
			return cmp.Or(err, json.Unmarshal(b, &s))
		})
		return s.SessionID == session || err != nil && !os.IsNotExist(err)
	}
	files, _ := filepath.Glob(filepath.Join(claudeHome(), "sessions", "*.json"))
	files = slices.DeleteFunc(files, func(f string) bool { return !has(f) })
	return func() bool { return len(files) > 0 && !slices.ContainsFunc(files, has) }
}

// ccShut says whether Claude Code may keep a letter of another session from this one: where nothing asks for permission it shows it to
// the user first, and a setting can shut all of them out. That is theirs to decide, so such a session gets its letters from the host only.
func ccShut(mode, dir string) bool {
	if !slices.Contains([]string{"default", "acceptEdits", "auto", "dontAsk"}, mode) {
		return true
	}
	files := []string{filepath.Join(claudeHome(), "settings.json"), filepath.Join(claudeHome(), "remote-settings.json"), "/etc/claude-code/managed-settings.json", "/Library/Application Support/ClaudeCode/managed-settings.json",
		filepath.Join(firstOf(os.Getenv("ProgramFiles"), "/"), "ClaudeCode", "managed-settings.json")}
	for _, d := range []string{dir, projectRoot(dir)} {
		files = append(files, filepath.Join(d, ".claude", "settings.json"), filepath.Join(d, ".claude", "settings.local.json"))
	}
	return slices.ContainsFunc(files, func(f string) bool {
		b, _ := os.ReadFile(f)
		return bytes.Contains(b, []byte(`"crossSessionInbound"`))
	})
}

// What the host puts around a letter, and behind one whose sender has read what others wrote.
var (
	ccLetters = regexp.MustCompile(`(?s)<cross-session-message\b[^>]*>(.*?)</cross-session-message>`)
	ccRemark  = regexp.MustCompile(`(?s)\s*(<artifact-content-authored-by-others/>\s*)?The session that sent this message has handled Artifact content.*$`)
)

// bodies are the letters in a text, or all of it, in the form in which two of them can be compared.
func bodies(text string) (list []string) {
	for _, m := range ccLetters.FindAllStringSubmatch(text, -1) {
		list = append(list, m[1])
	}
	if list == nil {
		list = []string{text}
	}
	for i, l := range list {
		list[i] = squeeze(veil(ccRemark.ReplaceAllString(l, "")))
	}
	return list
}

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
func askClaude(ctx context.Context, s State, model, effort, prompt, material string) (string, error) {
	text, there, err := askSession(ctx, s.ID, model, effort, prompt, material)
	if there {
		return text, err
	}
	text, other := askProgram(ctx, s.Exe, model, effort, prompt, material)
	if other == nil {
		return text, nil
	}
	if note("claude -p: " + other.Error()); s.Exe != "" && !strings.Contains(other.Error(), "/login") {
		return "", other
	}
	return "", err // they read this, and signing in a second time is not what is wanted of them
}

func askProgram(ctx context.Context, exe, model, effort, prompt, material string) (string, error) {
	if exe == "" {
		return "", errors.New("the claude program was not found")
	}
	file, err := apartFile(prompt)
	if err != nil {
		return "", err
	}
	began := time.Now()
	args := []string{"-p", "--system-prompt-file", file, "--effort", effort, "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence", "--output-format", "json"}
	if model != "" { // the first message can come before the host has told us; the account's own default will do
		args = append(args, "--model", model)
	}
	b, errs, err := putTo(ctx, material, os.TempDir(), []string{"DISABLE_PROMPT_CACHING=1", "CLAUDECODE="}, nil, exe, args...)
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
func drawClaude(session, line string) { leave(session, line, ".line") }

// notifyClaude has the desktop app show it outside of its window. A terminal would do that at once, whoever sits there: nobody takes it up.
func notifyClaude(session, text string) { leave(session, text, ".notify") }

func leave(session, line, kind string) {
	name := filepath.Join(asksDir(), fmt.Sprintf("%s-%d-%d", session, time.Now().UnixNano(), os.Getpid()))
	if exists(filepath.Join(asksDir(), session+"-here")) && os.WriteFile(name+".new", []byte(veil(line)), 0o600) == nil {
		os.Rename(name+".new", name+kind)
	}
}

const marksAge = 24 * time.Hour // arbitrary: whoever still looks puts the mark back

var (
	claimMax = 10 * time.Second // arbitrary: whoever looks once a second has seen it by then, also on a slow computer
	markWait = 2 * time.Second  // arbitrary: a session that has just begun, or was cleared, puts its mark there within a second
)

// askSession lets the session put the question to the model, with its own sign-in. there is false when nobody in it takes the
// question, and err says why.
func askSession(ctx context.Context, session, model, effort, prompt, material string) (text string, there bool, err error) {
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
	// The session may still run an ask.js from before, which knows the prompt only: that has everything in it.
	b, _ := json.Marshal(map[string]string{"model": model, "effort": effort, "system": apart(prompt), "material": material, "prompt": prompt + material})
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
