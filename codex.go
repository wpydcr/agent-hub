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
	name: "codex", call: codexCall, answer: codexAnswer, read: readCodex, records: cxRecords, origin: originCodex, calls: cxInOut, ask: askCodex, kind: codexKind, opens: cxOpens,
	exe: func() string {
		p, _ := exec.LookPath("codex")
		return firstOf(ancestor("codex"), p)
	},
	silent: true, wait: "wait_agent", reports: "send_message_to_thread", alarm: cxAlarm, delivered: cxDelivered, self: func() string { exe, _ := os.Executable(); return cxRun(exe) }, shows: "news before stop",
	room: 4500,             // arbitrary: it puts what is longer than about 2,500 tokens into a file and shows the ends
	hold: 25 * time.Second, // in code mode the model takes control back after about 30
	stop: 52 * time.Second, // leave room for startup and the reply inside the 60 second hook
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

// cxAlarm: only a timer of the app gets a thread going again. An hour, because those it launched report by themselves and this is for one
// that cannot: of 479 rings of a timer of 15 minutes that an older version asked for, 15 led to a word to one of them. The app keeps each
// timer in a file of its own.
func cxAlarm(s State) string {
	if cxOpens(s.Record) == "" {
		return ""
	}
	files, _ := filepath.Glob(filepath.Join(codexHome(), "automations", "*", "automation.toml"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if t := string(b); strings.Contains(t, s.ID) && strings.Contains(t, `status = "ACTIVE"`) && strings.Contains(t, forThem) {
			return ""
		}
	}
	return "Set a timer with `automation_update`: a heartbeat on this thread, every 60 minutes, with this prompt, word for word and nothing else: " + forThem + "\nThey report to you themselves, so do not look in on them. Then stop. There is nothing to tell the user about this."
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
	said, why, over := "", "", false
	last := func(line []byte) bool {
		var row struct {
			Type  string
			Item  struct{ Type, Text string }
			Error struct{ Message string }
		}
		json.Unmarshal(line, &row)
		if row.Item.Type == "agent_message" {
			said = row.Item.Text
		}
		if row.Type == "turn.failed" {
			said, why = "", head(oneLine(row.Error.Message), 200)
		}
		over = over || row.Type == "turn.completed" || row.Type == "turn.failed"
		return over
	}
	_, errs, err := putTo(ctx, material, liveDir(), nil, last, firstOf(s.Exe, "codex"), append(args, "-")...)
	if err != nil {
		if ctx.Err() != nil {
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
