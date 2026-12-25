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
	"strings"
	"time"
)

// Codex's side of the hooks.
var codex = host{
	name: "codex", call: codexCall, answer: codexAnswer, read: readCodex, origin: originCodex, ask: askCodex, kind: codexKind,
	exe: func() string {
		p, _ := exec.LookPath("codex")
		return firstOf(ancestor("codex"), p)
	},
	silent: true, delivered: cxDelivered, self: func() string { exe, _ := os.Executable(); return cxRun(exe) },
	hold: 25 * time.Second, // in code mode the model takes control back after about 30
	stop: 45 * time.Second, // the outsider needs 10 to 40; what the user types meanwhile has to queue
}

type cxObject = map[string]any

func codexCall(raw []byte) (Call, error) {
	var in struct {
		Event   string          `json:"hook_event_name"`
		Session string          `json:"session_id"`
		Agent   string          `json:"agent_id"`
		Dir     string          `json:"cwd"`
		Record  string          `json:"transcript_path"`
		Model   string          `json:"model"`
		Prompt  string          `json:"prompt"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"tool_input"`
		Last    string          `json:"last_assistant_message"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return Call{}, err
	}
	c := Call{Session: in.Session, Agent: in.Agent, Dir: in.Dir, Record: in.Record, Model: in.Model, Tool: in.Tool}
	json.Unmarshal(in.Input, &c.Input)
	switch in.Event {
	case "SessionStart":
		c.Event = "start"
	case "UserPromptSubmit":
		c.Event, c.Text, c.User, c.Order = "news", in.Prompt, !cxLetter.MatchString(in.Prompt), true
	case "PreToolUse":
		c.Event = "before"
	case "PostToolUse":
		c.Event = "after"
	case "SubagentStart":
		c.Event = "helper"
	case "Stop":
		c.Event, c.Text = "stop", in.Last
	case "Interrupt":
		c.Event = "interrupt"
	default:
		return c, errors.New("unknown hook event " + in.Event)
	}
	return c, nil
}

func codexAnswer(c Call, a Answer) (stdout []byte, stderr string, exit int) {
	out, spec := cxObject{}, cxObject{}
	if a.Show != "" {
		out["systemMessage"] = a.Show
	}
	if a.Tell != "" && c.Event != "stop" && c.Event != "interrupt" {
		spec["additionalContext"] = a.Tell
	}
	switch {
	case a.Wake != "":
		out["decision"], out["reason"] = "block", a.Wake
	case a.Deny != "":
		spec["permissionDecision"], spec["permissionDecisionReason"] = "deny", a.Deny
	}
	if len(spec) > 0 {
		spec["hookEventName"] = map[string]string{"start": "SessionStart", "news": "UserPromptSubmit", "before": "PreToolUse", "after": "PostToolUse", "helper": "SubagentStart"}[c.Event]
		out["hookSpecificOutput"] = spec
	}
	if len(out) == 0 {
		return nil, "", 0
	}
	stdout, _ = json.Marshal(out)
	return stdout, "", 0
}

var (
	cxSends = regexp.MustCompile(`(^|_)(collaboration)?(spawn_agent|create_thread)$`)
	cxReads = regexp.MustCompile(`(^|_)(collaboration)?(update_plan|wait|wait_agent|list_agents|close_agent|view_image|write_stdin|get_goal)$`)
	cxGoal  = regexp.MustCompile(`(^|_)(update|set)_goal`)
	cxAsks  = regexp.MustCompile(`request_user_input(_async)?$`) // the app has the second
)

func codexKind(c Call) (what, target string) {
	b, _ := json.Marshal(c.Input)
	var arg cxArgs
	json.Unmarshal(b, &arg)
	switch {
	case c.Tool == "Bash":
		if cmd := unwrap(arg.Command); readOnly(cmd) {
			return "read", cmd
		} else {
			return "change", cmd
		}
	case c.Tool == "apply_patch":
		var files []string
		for l := range strings.SplitSeq(arg.Command, "\n") {
			if f, ok := strings.CutPrefix(l, "*** "); ok && strings.Contains(f, " File: ") {
				files = append(files, f)
			}
		}
		return "change", strings.Join(files, "\n")
	case cxSends.MatchString(c.Tool):
		return "send", arg.said()
	case cxAsks.MatchString(c.Tool), cxGoal.MatchString(c.Tool) && bytes.Contains(b, []byte("blocked")):
		return "question", string(b) // reporting a goal as blocked hands the work back to the user, like a question
	case cxReads.MatchString(c.Tool), strings.HasPrefix(c.Tool, "mcp__") && mcpReads.MatchString(c.Tool[strings.LastIndex(c.Tool, "__")+2:]):
		return "read", c.Tool
	}
	return "change", firstOf(arg.said(), fields(c.Input), c.Tool)
}

// Keep the user's own provider: on an error the material is not sent anywhere else. The prompt goes
// through stdin only. Run outside the project so its rules, old sessions and our own hooks stay out.
func askCodex(ctx context.Context, exe, model, effort, prompt string) (string, error) {
	dir, err := os.MkdirTemp("", "agent-hub-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	args := []string{"exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--disable", "hooks", "--disable", "multi_agent", "--disable", "multi_agent_v2", "--disable", "apps", "--disable", "goals", "--disable", "shell_tool", "-c", "web_search=\"disabled\"", "-c", "mcp_servers={}", "-c", "approval_policy=\"never\"", "-c", "model_reasoning_effort=\"" + effort + "\"", "--output-last-message", "answer"}
	if model != "" {
		if strings.ContainsAny(model, " \r\n\t\"'&|<>^%!") || strings.HasPrefix(model, "-") {
			return "", errors.New("invalid model name")
		}
		args = append(args, "--model", model)
	}
	cmd := exec.CommandContext(ctx, firstOf(exe, "codex"), append(args, "-")...)
	cmd.Env = append(os.Environ(), "AGENT_HUB_OFF=1")
	cmd.Dir = dir
	quiet(cmd)
	cmd.Stdin = strings.NewReader("Work only from the text below. Do not use tools, contact anyone or delegate. Reply with the final answer only.\n\n" + prompt)
	cmd.WaitDelay = 2 * time.Second // arbitrary: do not wait for processes that inherited the pipe

	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// Do not echo stderr: it may hold the material or local settings.
		if e := new(exec.ExitError); errors.As(err, &e) {
			return "", fmt.Errorf("codex exec failed (%d): check provider, model and login", e.ExitCode())
		}
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(dir, "answer"))
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return "", errors.New("codex exec returned nothing")
	}
	return strings.TrimSpace(string(b)), nil
}
