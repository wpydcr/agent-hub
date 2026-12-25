package main

import (
	"bytes"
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
	name: "claude", call: claudeCall, answer: claudeAnswer, read: readClaude, origin: originClaude, ask: askClaude, kind: claudeKind,
	exe: func() string {
		p, _ := exec.LookPath("claude")
		return firstOf(ancestor("claude"), os.Getenv("CLAUDE_CODE_EXECPATH"), p)
	},
	settle: compactClaude,
	hold:   50 * time.Second, // PreToolUse has 90 in hooks.json: this and a glance
	stop:   23 * time.Hour,   // the stop hook waits in the background and has a day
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
	if err := json.Unmarshal(raw, &in); err != nil {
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

var ccReads = []string{"Read", "Glob", "Grep", "LS", "WebFetch", "WebSearch", "ToolSearch", "Skill", "TodoWrite", "ListAgents", "TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TaskOutput", "TaskStop", "Monitor", "ExitPlanMode", "EnterPlanMode", "MarkChapter", "ReadNotifications", "SearchPlugins", "SearchSkills", "SuggestSkills"}

// An MCP tool that says it reads. Anything else waits for the brief like a change does, which costs a
// few seconds and never blocks for good.
var mcpReads = regexp.MustCompile(`(?i)(^|[_.])(read|get|fetch|list|search|find|query|show|screenshot|status|wait|update_plan|update_running_summary|wrap_up|mark)`)

func claudeKind(c Call) (what, target string) {
	str := func(k string) string { s, _ := c.Input[k].(string); return s }
	switch {
	case c.Tool == "Bash" || c.Tool == "PowerShell":
		if cmd := unwrap(str("command")); readOnly(cmd) {
			return "read", cmd
		} else if says := str("description"); says != "" { // names the thing in plain words, where the command has the name of some script
			return "change", cmd + "\n# " + says
		} else {
			return "change", cmd
		}
	case c.Tool == "Agent" || c.Tool == "Task" || strings.HasSuffix(c.Tool, "__start_session") || strings.HasSuffix(c.Tool, "__hand_off_to_session"):
		return "send", firstOf(str("prompt"), str("remaining_plan"))
	case c.Tool == "AskUserQuestion":
		var q struct {
			Questions []struct {
				Question string
				Options  []struct{ Label, Description string }
			}
		}
		b, _ := json.Marshal(c.Input)
		json.Unmarshal(b, &q)
		var s strings.Builder
		for _, x := range q.Questions {
			s.WriteString(x.Question + "\n")
			for _, o := range x.Options {
				s.WriteString("- " + o.Label + ": " + o.Description + "\n")
			}
		}
		return "question", s.String()
	case slices.Contains(ccReads, c.Tool), strings.HasPrefix(c.Tool, "mcp__") && mcpReads.MatchString(c.Tool[strings.LastIndex(c.Tool, "__")+2:]):
		return "read", c.Tool
	}
	return "change", firstOf(str("file_path"), str("notebook_path"), str("message"), fields(c.Input), c.Tool)
}

// askClaude calls the outsider with the user's own login. No tools, no plugins, no settings, nothing
// kept: it sees the material and nothing else. Prompts are never the same twice, so caching only costs.
func askClaude(ctx context.Context, exe, model, effort, input string) (string, error) {
	if exe == "" {
		return "", errors.New("the claude program was not found")
	}
	began := time.Now()
	args := []string{"-p", "--effort", effort, "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence", "--output-format", "json"}
	if model != "" { // the first message can come before the host has told us; the account's own default will do
		args = append(args, "--model", model)
	}
	c := exec.CommandContext(ctx, exe, args...)
	c.Env = append(os.Environ(), "AGENT_HUB_OFF=1", "DISABLE_PROMPT_CACHING=1", "CLAUDECODE=")
	c.Dir, c.Stdin = os.TempDir(), strings.NewReader(input)
	c.WaitDelay = 2 * time.Second
	quiet(c)
	var errs bytes.Buffer
	c.Stderr = &errs
	b, err := c.Output()
	var out struct {
		Result  string
		IsError bool    `json:"is_error"`
		Cost    float64 `json:"total_cost_usd"`
		Usage   struct {
			Out int `json:"output_tokens"`
		}
	}
	if json.Unmarshal(b, &out) != nil || out.IsError || out.Result == "" {
		return "", fmt.Errorf("claude -p: %v %s", err, tail(firstOf(out.Result, errs.String(), string(b)), 300))
	}
	note(fmt.Sprintf("claude -p %s %s: %s, $%.3f, %d tokens written", model, effort, span(time.Since(began)), out.Cost, out.Usage.Out))
	return out.Result, nil
}
