package main

import (
	"bufio"
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"html"
	"io"
	"iter"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Only the fields we need. UserMessage items are for display and may hold hook text or briefs;
// who said what is recorded per block, in the provenance.
type cxRow struct {
	Type      string
	Timestamp time.Time
	Payload   struct {
		Type, ID, Role, Name, Author, Input, Reason, Arguments string
		Phase                                                  string
		Namespace                                              string
		Sealed                                                 string `json:"encrypted_content"`
		Call                                                   string `json:"call_id"`
		Turn                                                   string `json:"turn_id"`
		Attribution                                            struct {
			Initiator string `json:"initiating_agent_path"`
		} `json:"turn_attribution"`
		Content, Output json.RawMessage
		Error           struct{ Message string }
		Goal            struct{ Objective string }
		Meta            struct {
			Turn  string                                       `json:"turn_id"`
			Items []struct{ Provenance struct{ Type string } } `json:"content_item_metadata"`
			Kinds []string                                     `json:"content_item_kinds"`
		} `json:"internal_chat_message_metadata_passthrough"`
		Item struct {
			Type, ID, Status, Kind, Query, Tool, Path string
			Server                                    string
			Command, Changes                          json.RawMessage
			Arguments                                 json.RawMessage
			Exit                                      *int   `json:"exit_code"`
			Process                                   string `json:"process_id"`
			Output                                    string `json:"aggregated_output"`
			Helper                                    string `json:"agent_path"`
			Saved                                     string `json:"savedPath"`
			Result                                    struct {
				Content json.RawMessage
				IsError bool
			}
		}
		State struct {
			Commands struct {
				Sessions map[string]struct{ Status string }
			} `json:"command_sessions"`
			Rules struct{ Text string } `json:"agents_md"`
		}
		Base struct {
			ID  string `json:"thread_id"`
			End int64  `json:"end_byte_offset"`
		} `json:"history_base"`
		Forked       string          `json:"forked_from_id"`
		ThreadSource string          `json:"thread_source"`
		Source       json.RawMessage // who opened it
	}

	of, said string // the call that this is the result of, by the beginning of the row, and the text of Output
}
type cxPart struct{ Type, Text string }
type cxArgs struct {
	Cmd, Command, Message, Prompt, Input, Patch, Title, ThreadID, Path string
	Task                                                               string `json:"task_name"`
	Thread                                                             string `json:"thread_id"`
}

// byProgram stands where a command line gave the work: nobody can be written to there, it reads the last reply.
const byProgram = "a program"

func (a cxArgs) said() string { return firstOf(a.Message, a.Prompt, a.Input) }

// A new host version may change the shape of one field. Lose that field, not the whole line:
// a dropped line makes an action and its result vanish without a trace.
func cxDecode(line []byte, r *cxRow) bool {
	var shape *json.UnmarshalTypeError
	err := json.Unmarshal(line, r)
	return err == nil || errors.As(err, &shape)
}

// cxSkips tells by the beginning of a row that there is nothing in it for us: what the model thought, counts, copies. A row that does
// not begin the way the host writes it is taken apart like any other. of is the call that a row has the result of.
func cxSkips(line []byte) (skip bool, of string) {
	whole := line
	line = line[:min(len(line), 500)] // arbitrary: in real rows all of it is in the first 400
	after := func(key string) string {
		_, v, _ := bytes.Cut(line, []byte(key))
		v, _, _ = bytes.Cut(v, []byte(`"`))
		return string(v)
	}
	switch after(`"payload":{"type":"`) {
	case "":
		what := after(`"type":"`)
		if what == "world_state" { // the others hold the tools, up to 100 KB
			return !bytes.Contains(line, []byte(`"command_sessions"`)) && !bytes.Contains(whole, []byte(`"agents_md":{`)), ""
		}
		return slices.Contains([]string{"session_meta", "turn_context", "token_usage_record"}, what), ""
	case "reasoning", "token_count", "additional_tools", "thread_settings_applied":
		return true, ""
	case "message":
		return bytes.Contains(line, []byte(`"role":"developer"`)), ""
	case "item_completed":
		return slices.Contains([]string{"Reasoning", "AgentMessage", "UserMessage"}, after(`"item":{"type":"`)), "" // copies for display
	case "function_call_output", "custom_tool_call_output":
		return false, after(`"call_id":"`)
	}
	return false, ""
}

// A command is a string, or [shell, flag, script]. The script is what we want.
func cxScript(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var a []string
	json.Unmarshal(raw, &a)
	all := strings.Join(a, " ")
	if len(a) == 3 && strings.HasPrefix(a[1], "-") && !packed.MatchString(all) { // there the flag says that it is one
		return a[2]
	}
	return all
}

// cxEdits makes an event of each file in a change. They are keyed by path, or a list of objects with a path.
func cxEdits(e Event, raw json.RawMessage) (evs []Event) {
	type change struct {
		Path, Type, Content string
		Diff                string `json:"unified_diff"`
		Moved               string `json:"move_path"`
	}
	var all []change
	var by map[string]change
	json.Unmarshal(raw, &all)
	json.Unmarshal(raw, &by)
	for _, p := range slices.Sorted(maps.Keys(by)) {
		c := by[p]
		c.Path = p
		all = append(all, c)
	}
	for _, c := range all {
		e.Kind, e.Text, e.Diff = "edit", c.Path, changed(strings.Split(c.Diff, "\n"))
		if c.Type == "add" {
			e.Diff = signed("+", c.Content)
		}
		if c.Type == "delete" {
			e.Diff = cxGone
		}
		if c.Moved != "" {
			e.Diff = "(moved to " + c.Moved + ")\n" + e.Diff
		}
		evs = append(evs, e)
	}
	return evs
}

const cxGone = "(deleted)"

const notOver = "(had not ended when the call came back)"

// Words from another thread arrive in a fixed envelope that names the sender.
var cxLetter = regexp.MustCompile(`(?s)^\s*<codex_delegation>\s*<source_thread_id>([^<]+)</source_thread_id>.*?<input>(.*)</input>`)

func cxDelegated(raw string) (from, text string, ok bool) {
	m := cxLetter.FindStringSubmatch(raw)
	if m == nil {
		return "", "", false
	}
	return m[1], strings.TrimSpace(html.UnescapeString(m[2])), true
}

// A timer the session or the user has set in the app.
var cxTimer = regexp.MustCompile(`(?s)^\s*(?:<heartbeat>.*?<instructions>(.*)</instructions>|Automation: (.*))`)

func cxText(data json.RawMessage) string {
	var s string
	if json.Unmarshal(data, &s) == nil {
		return s
	}
	var parts []cxPart
	if json.Unmarshal(data, &parts) != nil {
		return ""
	}
	var text []string
	for _, p := range parts {
		if p.Type == "input_text" || p.Type == "output_text" || p.Type == "text" {
			text = append(text, p.Text)
		}
	}
	return strings.Join(text, "\n")
}

// What the app writes into a message of the user's: a piece about its own goal, and what stands above their words when they had
// files open or linked a chat. Files they handed over and notes they made on an answer stand there too. Those are theirs and stay.
var cxApp = regexp.MustCompile(`(?s)^\s*(?:<codex_internal_context\b[^>]*>.*</codex_internal_context>\s*$|(?:# Context from my IDE setup|# Chrome tabs|## Referenced chats with Codex|## Referenced ChatGPT conversation):\r?\n.*?\n## My request(?: for Codex)?:)`)

// cxClean leaves what the user has written themselves, or nothing.
func cxClean(t string) string {
	if at := cxApp.FindStringIndex(t); at != nil {
		return strings.TrimSpace(t[at[1]:])
	}
	return t
}

const cxCleared = "\nUser cleared the goal.\n" // in the piece about its goal; no other row says so

// What a helper writes to the session that sent it out. Only the final answer hands the work back; the rest is sealed.
var cxMail = regexp.MustCompile(`(?s)^\s*Message Type: (\w+)\n.*?\nPayload:\n(.*)`)

// A question reply carries both the question the model wrote and the person's answer.
// Only the answer may be quoted as theirs.
func cxInput(e Event) []Event {
	const open, closeTag = "<send_user_message_question_reply>", "</send_user_message_question_reply>"
	body := strings.TrimSpace(e.Text)
	if strings.HasPrefix(body, open) && strings.HasSuffix(body, closeTag) {
		var a []struct{ QuestionItemID, Question, Answer string }
		if json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(body, open), closeTag)), &a) == nil && len(a) > 0 {
			var out []Event
			for _, v := range a {
				if v.QuestionItemID == "" {
					return nil
				}
				r := e
				r.Kind = "answer"
				r.Ask = v.Question
				r.Text = v.Answer
				r.ID = e.ID + "/" + v.QuestionItemID
				out = append(out, r)
			}
			return out
		}
	}
	return []Event{e}
}

func cxAction(r cxRow) []Event {
	p := r.Payload
	e := Event{ID: p.Call, At: r.Timestamp, Kind: "tool", Text: p.Name}
	var arg cxArgs
	json.Unmarshal([]byte(p.Arguments), &arg)
	switch p.Name {
	case "exec_command", "shell_command":
		e.Kind, e.Text = "run", unpacked(firstOf(arg.Cmd, arg.Command))
	case "view_image":
		e.Kind, e.Text = "read", arg.Path
	case "request_user_input", "request_user_input_async":
		return inquiries(e, []byte(p.Arguments))
	case "spawn_agent", "followup_task", "send_message":
		if p.Namespace == "" || p.Namespace == "collaboration" {
			e.Kind, e.Text, e.Note = "dispatch", arg.said(), arg.Task
			e.Work = map[string]string{"spawn_agent": "helper", "followup_task": "follow-up", "send_message": "message"}[p.Name]
			if p.Sealed != "" { // Only the task name is readable.
				e.Text = ""
			}
		}
	case "create_thread", "send_message_to_thread":
		if p.Namespace == "" || p.Namespace == "mcp__codex_app" {
			e = cxThreadCall(e, p.Name, arg)
			if p.Sealed != "" {
				e.Text = ""
			}
		}
	case "apply_patch":
		patch := p.Input
		if patch == "" {
			patch = arg.Patch
		}
		if patch == "" {
			patch = arg.Input
		}
		var edits []Event
		for line := range strings.SplitSeq(patch, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if n := len(edits); n > 0 && changed([]string{line}) != "" {
				edits[n-1].Diff += line + "\n"
			}
			for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
				if path, ok := strings.CutPrefix(line, prefix); ok {
					a := e
					a.Kind = "edit"
					a.Text = path
					if strings.Contains(prefix, "Delete") {
						a.Diff = cxGone
					}
					edits = append(edits, a)
				}
			}
		}
		if len(edits) > 0 {
			return edits
		}
	}
	return []Event{e}
}

func cxThreadCall(e Event, name string, arg cxArgs) Event {
	e.Kind, e.Text, e.Note = "dispatch", arg.said(), arg.Title
	if name == "create_thread" {
		e.Work = "session"
	} else {
		e.Work, e.To = "message", firstOf(arg.ThreadID, arg.Thread)
	}
	return e
}

// A successful launch returns the host's address. Other JSON can describe an error.
func cxReceipt(e *Event, text string) {
	if e.Work != "session" && e.Work != "helper" {
		return
	}
	var result cxArgs
	json.Unmarshal([]byte(text), &result)
	to := firstOf(result.ThreadID, result.Thread)
	if e.Work == "helper" {
		to = result.Task
	}
	ok := to != ""
	if ok {
		e.To = to
	}
	if e.OK == nil {
		e.OK = &ok
	}
}

func readCodex(path string, from int64) (evs []Event, next int64, err error) {
	all, row := cxMakes(path, from)
	inTurn(func(line func([]byte)) {
		if from == 0 {
			for l := range cxEarlier(path) {
				line(l)
			}
		}
		if filepath.Ext(path) == ".zst" { // the session that sent this one out; nobody goes on reading there
			for l := range cxLines(path, math.MaxInt64) {
				line(l)
			}
			return
		}
		next, err = eachLine(path, from, line)
	}, cxApart, row)
	return all(), next, err
}

// cxApart takes one row apart, if there may be something in it for us.
func cxApart(line []byte) (r cxRow, ok bool) {
	skip, of := cxSkips(line)
	if skip {
		return r, false
	}
	const cut = `"type":"compacted"` // behind it stands all that the model gets to see from then on, up to 2 MB: it is in the record already
	if b, _, ok := bytes.Cut(line[:min(len(line), 200)], []byte(cut+`,"payload":{`)); ok {
		line = append(slices.Clone(b), cut+"}"...)
	}
	ok = cxDecode(line, &r)
	p := &r.Payload
	if r.of, r.said = of, cxText(p.Output); p.Item.Type == "McpToolCall" {
		p.Item.Output = cxText(p.Item.Result.Content)
	}
	return r, ok
}

// cxMakes makes events of the rows that it is given one after the other.
func cxMakes(path string, from int64) (all func() []Event, row func(cxRow)) {
	var evs []Event
	calls := map[string][]int{}
	seen := map[string]bool{}
	names := map[string]string{} // call id -> tool
	var initiator, turn, aim string
	var script, gave string   // what it last had run, and what came back of that
	going := map[string]int{} // commands that were not over then, by the host's number
	meta := cxFirst(path)
	program := string(meta.Payload.Source) == `"exec"` // the host calls its command line typed by the user
	var plan list
	addCalls := func(id string, actions []Event) {
		if at := calls[id]; id != "" && len(at) > 0 {
			// The host may write a call down twice: its name when it is made, and what it was given once it is through.
			if old := evs[at[0]]; len(at) == 1 && len(actions) == 1 && old.Kind == "tool" {
				evs[at[0]] = actions[0]
				evs[at[0]].At, evs[at[0]].OK, evs[at[0]].Out = old.At, old.OK, old.Out
			}
			return
		}
		for _, e := range actions {
			if id != "" {
				calls[id] = append(calls[id], len(evs))
			}
			evs = append(evs, e)
		}
	}
	// answered notes what they said to a question and how the session had put it.
	answered := func(a Event, call string, n int) {
		if c := calls[call]; n >= 0 && n < len(c) && evs[c[n]].Kind == "ask" { // else it was asked in a part of the thread that is not here
			ok := a.Text != ""
			evs[c[n]].OK, a.Ask = &ok, evs[c[n]].Ask
		}
		if a.Text != "" {
			evs = append(evs, a)
		}
	}
	rang := func(e Event, text string) { // a timer
		if m := cxTimer.FindStringSubmatch(text); m != nil {
			e.Kind, e.From, e.Text = "timer", "a timer", strings.TrimSpace(m[1]+m[2])
			if from == 0 && !slices.ContainsFunc(evs, Event.arrived) {
				e.Kind = "peer" // it opened the session, so this is the task
			}
			evs = append(evs, e)
		}
	}
	idle := func(call string) bool { c := calls[call]; return len(c) > 0 && evs[c[0]].Kind == "tool" }
	return func() []Event { return evs }, func(r cxRow) {
		if meta.Payload.Forked != "" && !r.Timestamp.IsZero() && r.Timestamp.Before(meta.Timestamp) {
			return // copied from the thread that was forked
		}
		if t := names[firstOf(r.of, r.Payload.Call)]; r.said != "" && (t == "exec" || t == "wait") {
			gave = r.said
		}
		if idle(r.of) { // the result of a call that is nothing by itself
			return
		}
		p := r.Payload
		e := Event{ID: p.ID, At: r.Timestamp}
		goal := func(text, from string) { // the app says it again and again
			if text = strings.TrimSpace(text); text != aim {
				aim = text
				evs = append(evs, Event{At: r.Timestamp, Kind: "goal", Text: text, From: from})
			}
		}
		switch r.Type {
		case "compacted":
			e.Kind = "compact"
			evs = append(evs, e)
		case "world_state":
			if t := p.State.Rules.Text; strings.TrimSpace(t) != "" {
				evs = append(evs, Event{At: r.Timestamp, Kind: "rules", Text: t, Note: "AGENTS.md"})
			}
			// A command gets its row when it is over. Until then only this tells of it, and what it was is in the call that began it. That
			// it is still going cannot be said: the host may leave the number of a dead one standing.
			for _, n := range slices.Sorted(maps.Keys(p.State.Commands.Sessions)) {
				if _, known := going[n]; known || p.State.Commands.Sessions[n].Status != "Running" {
					continue
				}
				going[n] = len(evs)
				evs = append(evs, Event{At: r.Timestamp, Kind: "run", Text: strings.TrimSpace(script), Note: notOver, Out: tail(gave, outMax)})
			}
		case "event_msg":
			switch p.Type {
			case "task_started":
				initiator, turn = p.Attribution.Initiator, p.Turn
			case "task_complete":
				ended(evs)
				if e.Kind, e.ID, e.Text = "error", p.Turn, p.Error.Message; e.Text != "" {
					evs = append(evs, e)
				}
			case "turn_aborted":
				if p.Reason == "interrupted" {
					e.Kind = "stop"
					e.ID = p.Turn
					evs = append(evs, e)
				}
			case "thread_goal_updated": // only the user's hand in the app does that
				goal(p.Goal.Objective, "user")
			case "item_completed":
				it := p.Item
				if it.ID == "" {
					return
				}
				e.ID = it.ID
				switch it.Type {
				case "CommandExecution":
					if i, ok := going[it.Process]; ok { // now it stands here with all that came of it
						evs[i] = Event{At: evs[i].At, Kind: "tool", Text: "exec"}
					}
					e.Kind, e.Text = "run", unpacked(cxScript(it.Command))
					addCalls(it.ID, []Event{e})
				case "FileChange":
					addCalls(it.ID, cxEdits(e, it.Changes))
				case "McpToolCall":
					var in map[string]any
					var arg cxArgs
					json.Unmarshal(it.Arguments, &in)
					json.Unmarshal(it.Arguments, &arg)
					if (it.Server == "codex_app" || it.Server == "") && (it.Tool == "create_thread" || it.Tool == "send_message_to_thread") {
						e = cxThreadCall(e, it.Tool, arg)
					} else {
						e.Kind, e.Text, e.Note = "use", fields(in), it.Tool
					}
					addCalls(it.ID, []Event{e})
				case "Extension":
					if e.Kind, e.Text, e.Note = "tool", it.Kind, it.Query; it.Saved != "" { // a picture it has had made
						e.Kind, e.Text, e.Note = "use", it.Saved, it.Kind
					}
					addCalls(it.ID, []Event{e})
				case "ImageView":
					e.Kind, e.Text = "read", it.Path
					addCalls(it.ID, []Event{e})
				case "SubAgentActivity": // the call has reached a helper
					if it.Helper == "" {
						return
					}
					if it.Kind == "started" && len(calls[it.ID]) == 0 {
						e.Kind, e.Work, e.Note = "dispatch", "helper", filepath.Base(it.Helper)
						addCalls(it.ID, []Event{e})
					}
					for _, j := range calls[it.ID] {
						a := &evs[j]
						switch it.Kind {
						case "started", "interacted":
							if a.Kind != "dispatch" {
								continue
							}
						case "interrupted":
							a.Work = "interrupt"
						default:
							continue
						}
						ok := true
						a.To, a.OK = it.Helper, &ok
					}
				default:
					return
				}
				for _, j := range calls[it.ID] {
					if it.Output != "" {
						evs[j].Out = tail(it.Output, outMax)
					}
					switch it.Status {
					case "completed", "failed", "declined", "cancelled":
						ok := it.Status == "completed" && !it.Result.IsError && (it.Exit == nil || *it.Exit == 0)
						evs[j].OK = &ok
					}
					if it.Type == "McpToolCall" && it.Output != "" {
						cxReceipt(&evs[j], it.Output)
					}
				}
			}
		case "response_item":
			if p.ID != "" && seen[p.ID] {
				return
			}
			if p.ID != "" {
				seen[p.ID] = true
			}
			switch p.Type {
			case "message":
				if p.Role == "assistant" {
					e.Kind = "say"
					e.Text = cxText(p.Content)
					if p.Phase == "final_answer" {
						final := true // the user may reply before task_complete
						e.OK = &final
					}
					if e.Text != "" {
						evs = append(evs, e)
					}
				} else if p.Role == "user" {
					var parts []cxPart
					if json.Unmarshal(p.Content, &parts) != nil || len(parts) != len(p.Meta.Items) {
						return
					}
					var texts []string
					for i, c := range parts {
						if i < len(p.Meta.Kinds) && p.Meta.Kinds[i] == "user.heartbeat" { // older apps sent a timer as a message of the user's
							rang(e, c.Text)
							continue
						}
						own := cxClean(c.Text)
						if own == "" && strings.Contains(c.Text, cxCleared) {
							goal("", "user")
						}
						if c.Type == "input_text" && p.Meta.Items[i].Provenance.Type == "user" && own != "" {
							texts = append(texts, own)
						}
					}
					if len(texts) == 0 {
						return
					}
					e.Text = strings.Join(texts, "\n")
					if initiator != "" && (turn == p.Meta.Turn || p.Meta.Turn == "") {
						e.Kind = "peer"
						e.From = initiator
						evs = append(evs, e)
						initiator = ""
					} else if program {
						e.Kind, e.From = "peer", byProgram
						evs = append(evs, e)
					} else {
						e.Kind = "user"
						for _, a := range cxInput(e) {
							if a.Kind != "answer" {
								evs = append(evs, a)
								continue
							}
							var at [3]any // the tool, the call, which of its questions
							json.Unmarshal([]byte(strings.TrimPrefix(a.ID, e.ID+"/")), &at)
							call, _ := at[1].(string)
							n, _ := at[2].(float64)
							answered(a, call, int(n))
						}
					}
				}
			case "agent_message": // from a helper of this session; other threads send a letter instead
				e.Kind, e.From, e.Text = "report", p.Author, cxText(p.Content)
				if m := cxMail.FindStringSubmatch(e.Text); m != nil {
					if e.Text = m[2]; m[1] != "FINAL_ANSWER" {
						e.Kind = "peer"
					}
				}
				if strings.TrimSpace(e.Text) != "" {
					evs = append(evs, e)
				}
			case "function_call", "custom_tool_call":
				var in map[string]any
				json.Unmarshal([]byte(p.Arguments), &in)
				if open, ok := plan.update(in); ok && p.Name == "update_plan" {
					evs = append(evs, Event{ID: p.Call, At: r.Timestamp, Kind: "plan", Text: open})
					return
				}
				if names[p.Call] = p.Name; p.Name == "exec" {
					script, gave = p.Input, ""
				}
				addCalls(p.Call, cxAction(r))
			case "function_call_output", "custom_tool_call_output":
				if p.Call == "" { // nobody called: the app has put it there
					if p.Name == "goal_objective" {
						goal(r.said, "")
					} else if who, text, ok := cxDelegated(r.said); ok {
						e.Kind, e.From, e.Text = "peer", who, text
						evs = append(evs, e)
					} else {
						rang(e, r.said)
					}
					return
				}
				text := r.said
				switch names[p.Call] {
				case "spawn_agent", "create_thread":
					for _, j := range calls[p.Call] {
						cxReceipt(&evs[j], text)
					}
				case "followup_task", "send_message":
					for _, j := range calls[p.Call] {
						if evs[j].OK == nil && text != "" {
							ok := false // host returns no text on delivery
							evs[j].OK = &ok
						}
					}
				case "request_user_input", "request_user_input_async": // a sentence when they never saw it
					var back struct {
						Accepted bool // the answer comes later, as a message
						Answers  map[string]struct{ Answers []string }
					}
					json.Unmarshal([]byte(text), &back)
					for n, j := range calls[p.Call] {
						if said := back.Answers[evs[j].Note].Answers; !back.Accepted {
							for i := range said { // what they typed themselves has this in front
								said[i] = strings.TrimPrefix(said[i], "user_note: ")
							}
							answered(Event{ID: p.Call + "/" + evs[j].Note, At: r.Timestamp, Kind: "answer", Text: strings.Join(said, "\n")}, p.Call, n)
						}
					}
					return
				}
				out := tail(text, outMax)
				for _, j := range calls[p.Call] {
					if out != "" && evs[j].Work != "helper" {
						evs[j].Out = out
					}
				}
			}
		}
	}
}

// When the user goes back in a session, or forks it, the host goes on in a new file. The first row of that names
// the file before it and how much of it still counts: what comes after was taken back.
func cxEarlier(path string) iter.Seq[[]byte] {
	var before []iter.Seq[[]byte]
	for done := []string(nil); ; {
		meta := cxFirst(path).Payload
		base := meta.Base
		if meta.Forked != "" && meta.Forked == base.ID {
			break
		}
		files := cxFiles(path, base.ID)
		i := slices.IndexFunc(files, func(f string) bool { return strings.Contains(f, base.ID+".jsonl") })
		if done = append(done, filepath.Base(path)); i < 0 || slices.Contains(done, filepath.Base(files[i])) {
			break
		}
		path = files[i]
		before = append(before, cxLines(path, base.End))
	}
	return func(yield func([]byte) bool) {
		for _, lines := range slices.Backward(before) {
			for l := range lines {
				if !yield(l) {
					return
				}
			}
		}
	}
}

// cxBegins reads a record up to the first thing that has reached the session.
func cxBegins(path string) []Event {
	all, row := cxMakes(path, 0)
	for _, lines := range []iter.Seq[[]byte]{cxEarlier(path), cxLines(path, math.MaxInt64)} {
		for l := range lines {
			if r, ok := cxApart(l); ok {
				if row(r); slices.ContainsFunc(all(), Event.arrived) {
					return all()
				}
			}
		}
	}
	return nil
}

// The app can start its hooks before it records the assignment.
func cxChild(path string) bool {
	if cxFirst(path).Payload.ThreadSource == "agent_created_thread" {
		return true
	}
	given := task(cxBegins(path))
	return given != nil && given.From != byProgram && given.From != "a timer"
}

// cxFirst is the row that says what a file is.
func cxFirst(path string) (r cxRow) {
	for line := range cxLines(path, math.MaxInt64) {
		cxDecode(line, &r)
		break
	}
	return r
}

// cxLines goes through a file up to a place in it. If that is inside a line, the half line is no JSON and
// nobody can take it for a whole one.
func cxLines(path string, end int64) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		fh, err := os.Open(path)
		if err != nil {
			return
		}
		defer fh.Close()
		var src io.Reader = fh
		if filepath.Ext(path) == ".zst" {
			src = cxUnpack(fh)
		}
		r := bufio.NewReaderSize(io.LimitReader(src, end), 1<<16) // often only the first row is wanted, of thousands of files
		for err == nil {
			var line []byte
			if line, err = r.ReadBytes('\n'); !yield(line) {
				return
			}
		}
	}
}

// Codex packs a file that it has not written to for a week. The standard library can read zstd, but only
// does it for the packed sections of an ELF file. So the file gets the headers of one, until there is a
// public package.
func cxUnpack(file io.ReaderAt) io.Reader {
	p := cxPacked{file: file}
	for _, h := range []any{
		elf.Header64{Ident: [16]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)}, Version: uint32(elf.EV_CURRENT), Shoff: 64, Shentsize: 64, Shnum: 1},
		elf.Section64{Type: uint32(elf.SHT_PROGBITS), Flags: uint64(elf.SHF_COMPRESSED), Off: 128, Size: 1 << 62},
		elf.Chdr64{Type: uint32(elf.COMPRESS_ZSTD)},
	} {
		p.head, _ = binary.Append(p.head, binary.LittleEndian, h)
	}
	f, err := elf.NewFile(p)
	if err != nil {
		return strings.NewReader("")
	}
	return f.Sections[0].Open()
}

type cxPacked struct {
	head []byte
	file io.ReaderAt
}

func (p cxPacked) ReadAt(b []byte, at int64) (int, error) {
	if n := int64(len(p.head)); at >= n {
		return p.file.ReadAt(b, at-n)
	}
	return copy(b, p.head[at:]), nil // each header is asked for by itself
}

// A thread opened by another thread starts with a letter that names the sender. If the user spoke
// first, nobody else opened it. Forked history is part of this record.
func originCodex(path string, evs []Event) (earlier []string, parent string) {
	if evs == nil {
		evs = cxBegins(path)
	}
	i := slices.IndexFunc(evs, Event.arrived)
	if i < 0 || evs[i].Kind != "peer" {
		return nil, ""
	}
	return nil, codexTranscript(path, evs[i].From)
}

// cxTitle is what the app's own list calls a thread. It keeps these in a file of their own, the newest last.
func cxTitle(s State) (title string) {
	eachLine(filepath.Join(codexHome(), "session_index.jsonl"), 0, func(b []byte) {
		var t struct {
			ID   string
			Name string `json:"thread_name"`
		}
		if bytes.Contains(b, []byte(s.ID)) && json.Unmarshal(b, &t) == nil && t.ID == s.ID {
			title = t.Name
		}
	})
	return title
}

func codexTranscript(sibling, id string) string {
	if files := cxFiles(sibling, id); len(files) > 0 {
		return files[len(files)-1]
	}
	return ""
}

// cxFiles finds the files of a thread, the newest last, or the one file with that number. Records live at
// <home>/sessions/yyyy/mm/dd/rollout-<time>-<thread id>.jsonl, archived ones in <home>/archived_sessions/.
// All but the first file of a thread have _<number of the file> after its id. Packed ones end in .zst.
func cxFiles(sibling, id string) (files []string) {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return nil
	}
	home := filepath.Dir(sibling[:max(0, strings.LastIndex(sibling, "sessions"))]) // the sibling may be archived
	for _, dir := range []string{"sessions/*/*/*", "archived_sessions"} {
		m, _ := filepath.Glob(filepath.Join(home, dir, "rollout-*"+id+"*.jsonl*"))
		files = append(files, m...)
	}
	files = slices.DeleteFunc(files, func(f string) bool { e := filepath.Ext(f); return e != ".jsonl" && e != ".zst" })
	slices.SortFunc(files, func(a, b string) int { return strings.Compare(filepath.Base(a), filepath.Base(b)) })
	return files
}

// cxRecords has the last file of each thread: it goes on from the ones before it, without what was taken back in there.
func cxRecords() (files []string) {
	last := map[string]string{}
	for _, dir := range []string{"sessions/*/*/*", "archived_sessions"} {
		all, _ := filepath.Glob(filepath.Join(codexHome(), dir, "rollout-*.jsonl*"))
		for _, f := range all {
			id := cxThread.FindString(filepath.Base(f))
			if e := filepath.Ext(f); id != "" && (e == ".jsonl" || e == ".zst") && filepath.Base(f) > filepath.Base(last[id]) {
				last[id] = f
			}
		}
	}
	return slices.Collect(maps.Values(last))
}

var cxThread = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
