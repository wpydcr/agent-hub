package main

import (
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

// Codex's side of the hooks.
var codex = host{
	child: cxChild,
	name:  "codex", call: codexCall, answer: codexAnswer, read: readCodex, records: cxRecords, origin: originCodex, ask: askCodex, kind: codexKind, opens: cxOpens, hands: cxHands,
	exe: func() string {
		p, _ := exec.LookPath("codex")
		return firstOf(ancestor("codex"), p)
	},
	wait: "wait_agent", self: func() string { exe, _ := os.Executable(); return cxRun(exe) }, shows: "news before stop",
	stop: 52 * time.Second, // inside 60 seconds, for hooks of a version that did not say how long they may take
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
		Source  string          `json:"source"`
	}
	if err := readCall(raw, &in); err != nil {
		return Call{}, err
	}
	c := Call{Session: in.Session, Agent: in.Agent, Dir: in.Dir, Record: in.Record, Model: in.Model, Tool: in.Tool}
	json.Unmarshal(in.Input, &c.Input)
	if in.Record == "" { // a thread that is not kept: the app opens one to suggest what they may type next. Nobody works in it
		c.Session = ""
	}
	switch in.Event {
	case "SessionStart":
		c.Event, c.Fresh = "start", in.Source == "compact" || in.Source == "clear"
	case "UserPromptSubmit":
		c.Event, c.Text, c.Order = "news", cxClean(in.Prompt), true
	case "PreToolUse":
		c.Event = "before"
	case "PostToolUse": // hooks of an older version, still in use in a session that was open when this one came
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
	if text := a.Tell; text != "" && c.Event != "stop" && c.Event != "interrupt" {
		spec["additionalContext"] = text
	}
	if a.Wake != "" {
		out["decision"], out["reason"] = "block", a.Wake
	}
	if len(spec) > 0 {
		spec["hookEventName"] = map[string]string{"start": "SessionStart", "news": "UserPromptSubmit", "before": "PreToolUse", "helper": "SubagentStart"}[c.Event]
		out["hookSpecificOutput"] = spec
	}
	if len(out) == 0 {
		return nil, "", 0
	}
	stdout, _ = json.Marshal(out)
	return stdout, "", 0
}

var (
	cxSends   = regexp.MustCompile(`(^|_)(collaboration)?(spawn_agent|create_thread)$`)
	cxGoal    = regexp.MustCompile(`(^|_)(update|set)_goal`)
	cxTooLong = regexp.MustCompile(`Input exceeds the maximum length of \d+ characters`)
	cxAsks    = regexp.MustCompile(`request_user_input(_async)?$`) // the app has the second
)

// cxOpens: only the desktop app can open a thread. The first row says what has opened this one.
func cxOpens(record string) string {
	f, err := os.Open(record)
	if err != nil {
		return ""
	}
	defer f.Close()
	var row struct{ Payload struct{ Originator string } }
	if json.NewDecoder(f).Decode(&row) != nil || row.Payload.Originator != "Codex Desktop" {
		return ""
	}
	return "create_thread"
}

// cxHands: the app gives the last reply of a thread to nobody. Whoever launched it hears of it only by a message, and each one makes that
// one read all it has again: so one, at the end.
func cxHands(record string) string {
	if cxOpens(record) == "" { // no such tool there, and whoever launched it reads the reply
		return childIt
	}
	return alone + "use `send_message_to_thread`, and go on with the rest meanwhile. Before your final reply, send it a verifiable result once the same way."
}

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
	server, added := strings.CutPrefix(c.Tool, "mcp__") // one that the user has added may call its tools anything; codex_app is the app itself
	added = added && !strings.HasPrefix(server, "codex_app__")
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
	case !added && cxSends.MatchString(c.Tool):
		return "send", arg.said()
	case !added && cxAsks.MatchString(c.Tool), !added && cxGoal.MatchString(c.Tool) && c.Input["status"] == "blocked":
		return "question", firstOf(inquiry(c.Input), string(b)) // reporting a goal as blocked hands the work back to the user, like a question
	case strings.HasPrefix(c.Tool, "mcp__"), listTool.MatchString(c.Tool):
		return "run", c.Tool
	case slices.Contains(cxReads, c.Tool):
		return "read", c.Tool
	}
	return "change", c.Tool
}

// Keep the user's own provider: on an error the material is not sent anywhere else. It goes through stdin only, and the prompt takes the
// place of Codex's own instructions. Run outside the project so its rules, old sessions and our own hooks stay out, and so do the rules the user
// has for all sessions: those are for whoever does the work.
func askCodex(ctx context.Context, s State, model, effort, prompt, material string) (string, error) {
	file, err := apartFile(prompt)
	if err != nil {
		return "", err
	}
	path, _ := json.Marshal(filepath.ToSlash(file)) // which TOML reads the same way
	args := []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--disable", "hooks", "--disable", "multi_agent", "--disable", "multi_agent_v2", "--disable", "apps", "--disable", "goals", "--disable", "shell_tool", "--disable", "plugins", "-c", "project_doc_max_bytes=0", "-c", "web_search=\"disabled\"", "-c", "mcp_servers={}", "-c", "approval_policy=\"never\"", "-c", "model_reasoning_effort=\"" + effort + "\"", "-c", "model_instructions_file=" + string(path)}
	if model != "" {
		if strings.ContainsAny(model, " \r\n\t\"'&|<>^%!") || strings.HasPrefix(model, "-") {
			return "", errors.New("invalid model name")
		}
		args = append(args, "--model", model)
	}
	os.MkdirAll(liveDir(), 0o755)
	// Not in a folder made for the call: Windows deletes none that a program still runs in.
	said, why, over, began := "", "", false, time.Now()
	last := func(line []byte) bool {
		var row struct {
			Type, Message string
			Item          struct{ Type, Text string }
			Error         struct{ Message string }
			Usage         struct {
				In     int `json:"input_tokens"`
				Cached int `json:"cached_input_tokens"`
				Out    int `json:"output_tokens"`
			}
		}
		json.Unmarshal(line, &row)
		if row.Item.Type == "agent_message" {
			said = row.Item.Text
		}
		if row.Type == "error" { // it connects again by itself. Only when no answer comes does it matter why
			why = head(oneLine(row.Message), 200)
		}
		if row.Type == "turn.failed" {
			said, why = "", head(oneLine(row.Error.Message), 200)
		}
		if u := row.Usage; u.In > 0 {
			note(fmt.Sprintf("codex exec %s %s: %s, %d tokens read (%d of them cached), %d written", model, effort, span(time.Since(began)), u.In, u.Cached, u.Out))
		}
		over = over || row.Type == "turn.completed" || row.Type == "turn.failed"
		return over
	}
	_, errs, err := putTo(ctx, material, liveDir(), nil, last, firstOf(s.Exe, "codex"), append(args, "-")...)
	if err != nil {
		if ctx.Err() != nil {
			if why != "" {
				return "", fmt.Errorf("%w: %s", ctx.Err(), cxErrorSummary(why))
			}
			return "", ctx.Err()
		}
		return "", cxExecError(err, errs)
	}
	if said = strings.TrimSpace(said); said == "" || !over {
		msg := "codex exec returned nothing"
		if why != "" {
			msg += ": " + cxErrorSummary(why)
		}
		if summary := cxErrorSummary(errs); summary != "" && !strings.Contains(msg, summary) {
			msg += "; stderr: " + summary
		}
		return "", errors.New(msg)
	}
	return said, nil
}

// cxErrorSummary keeps a useful, bounded line from a failed Codex process while applying the
// same secret covering used for all material sent to an outsider or written to logs.
func cxErrorSummary(stderr string) string {
	stderr = veil(oneLine(stderr))
	return head(stderr, 240)
}

func cxExecError(err error, stderr string) error {
	if long := cxTooLong.FindString(stderr); long != "" {
		return errors.New("codex exec did not take the question: " + long)
	}
	if e := new(exec.ExitError); errors.As(err, &e) {
		msg := fmt.Sprintf("codex exec failed (%d)", e.ExitCode())
		if summary := cxErrorSummary(stderr); summary != "" {
			msg += ": " + summary
		}
		return errors.New(msg)
	}
	msg := ""
	if err != nil {
		msg = cxErrorSummary(err.Error())
	}
	if summary := cxErrorSummary(stderr); summary != "" && !strings.Contains(msg, summary) {
		msg += "; stderr: " + summary
	}
	if msg == "" {
		msg = "process failed"
	}
	return errors.New("codex exec failed: " + msg)
}
