package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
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
	silent: true, wait: "wait_agent", delivered: cxDelivered, self: func() string { exe, _ := os.Executable(); return cxRun(exe) }, shows: "news before stop",
	room: 4500,             // arbitrary: it puts what is longer than about 2,500 tokens into a file and shows the ends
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
	if in.Record == "" { // a thread that is not kept: the app opens one to suggest what they may type next. Nobody works in it
		c.Session = ""
	}
	switch in.Event {
	case "SessionStart":
		c.Event = "start"
	case "UserPromptSubmit":
		c.Event, c.Text, c.Order = "news", cxClean(in.Prompt), true
		// When the app gets it going again nothing is left of the text. A picture alone comes without any.
		c.User = !cxLetter.MatchString(c.Text) && (c.Text != "" || in.Prompt == "")
		if e := cxInput(Event{Kind: "user", Text: c.Text}); len(e) == 0 || e[0].Kind == "answer" {
			c.Text, c.User, c.Replies = "", false, e
		}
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

// In code mode a refusal is an exception in a script that the model has written, and in real records one script in seven catches it.
// So what the model has to read goes beside it, where no script gets to it, and the refusal only says that it is there.
func codexAnswer(c Call, a Answer) (stdout []byte, stderr string, exit int) {
	out, spec := cxObject{}, cxObject{}
	if a.Show != "" {
		out["systemMessage"] = a.Show
	}
	if text := a.Deny + a.Tell; text != "" && c.Event != "stop" && c.Event != "interrupt" {
		spec["additionalContext"] = cxWhole(text)
	}
	switch {
	case a.Wake != "":
		out["decision"], out["reason"] = "block", cxWhole(a.Wake)
	case a.Deny != "":
		spec["permissionDecision"], spec["permissionDecisionReason"] = "deny", "agent-hub held this back: read its message first"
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

const cxMost = 9900 // bytes. Measured on 0.172 and 0.180: of a text above 10,000 the model gets the two ends and the name of a file

// cxWhole brings a text down to what the host hands on as it is. The longest lines give way, and each of them stays in part: what
// stands in the middle of a brief is what the user has set.
func cxWhole(text string) string {
	lines := strings.Split(text, "\n")
	for room := cxMost; len(text) > cxMost && room > cxMost/8; room -= room / 10 { // in characters, of one to four bytes
		text = strings.Join(fit(lines, room, len(lines), 3), "\n") // the last ones say what to do now
	}
	return text
}

var (
	cxSends = regexp.MustCompile(`(^|_)(collaboration)?(spawn_agent|create_thread)$`)
	cxGoal  = regexp.MustCompile(`(^|_)(update|set)_goal`)
	cxAsks  = regexp.MustCompile(`request_user_input(_async)?$`) // the app has the second
)

// The host's own tools that only look, as a hook is told of them: the name space and the name, with nothing in between. Read off the
// hooks of 0.167, 0.172, 0.179 and 0.180, but webrun, which needs a login, in the source. No hook runs for write_stdin or wait.
// Nobody has seen wait_agent and list_agents without a name space; older versions may have them so.
var cxReads = []string{"view_image", "webrun", "tool_search", "get_goal", "get_context_remaining", "clocksleep", "clockcurr_time",
	"multi_agent_v1wait_agent", "collaborationwait_agent", "collaborationlist_agents", "wait_agent", "list_agents", "list_agent_models",
	"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"}

func codexKind(c Call) (what, target string) {
	b, _ := json.Marshal(c.Input)
	var arg cxArgs
	json.Unmarshal(b, &arg)
	switch {
	case c.Tool == "Bash":
		return "run", arg.Command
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
	case cxAsks.MatchString(c.Tool), cxGoal.MatchString(c.Tool) && c.Input["status"] == "blocked":
		return "question", firstOf(inquiry(c.Input), string(b)) // reporting a goal as blocked hands the work back to the user, like a question
	case strings.HasPrefix(c.Tool, "mcp__"), listTool.MatchString(c.Tool):
		return "run", c.Tool
	case slices.Contains(cxReads, c.Tool):
		return "read", c.Tool
	}
	return "change", c.Tool
}

// Keep the user's own provider: on an error the material is not sent anywhere else. The prompt goes
// through stdin only. Run outside the project so its rules, old sessions and our own hooks stay out.
func askCodex(ctx context.Context, exe, model, effort, prompt string) (string, error) {
	args := []string{"exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--disable", "hooks", "--disable", "multi_agent", "--disable", "multi_agent_v2", "--disable", "apps", "--disable", "goals", "--disable", "shell_tool", "-c", "web_search=\"disabled\"", "-c", "mcp_servers={}", "-c", "approval_policy=\"never\"", "-c", "model_reasoning_effort=\"" + effort + "\""}
	if model != "" {
		if strings.ContainsAny(model, " \r\n\t\"'&|<>^%!") || strings.HasPrefix(model, "-") {
			return "", errors.New("invalid model name")
		}
		args = append(args, "--model", model)
	}
	os.MkdirAll(liveDir(), 0o755)
	// Not in a folder made for the call: Windows deletes none that a program still runs in.
	b, _, err := putTo(ctx, "Work only from the text below. Do not use tools, contact anyone or delegate. Reply with the final answer only.\n\n"+prompt,
		liveDir(), nil, firstOf(exe, "codex"), append(args, "-")...)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// Do not echo stderr: it may hold the material or local settings.
		if e := new(exec.ExitError); errors.As(err, &e) {
			return "", fmt.Errorf("codex exec failed (%d): check provider, model and login", e.ExitCode())
		}
		return "", err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return "", errors.New("codex exec returned nothing")
	}
	return strings.TrimSpace(string(b)), nil
}
