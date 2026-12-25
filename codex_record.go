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
		Sealed                                                 string `json:"encrypted_content"`
		Call                                                   string `json:"call_id"`
		Turn                                                   string `json:"turn_id"`
		Attribution                                            struct {
			Initiator string `json:"initiating_agent_path"`
		} `json:"turn_attribution"`
		Content, Output json.RawMessage
		Error           struct{ Message string }
		Meta            struct {
			Turn  string                                       `json:"turn_id"`
			Items []struct{ Provenance struct{ Type string } } `json:"content_item_metadata"`
		} `json:"internal_chat_message_metadata_passthrough"`
		Item struct {
			Type, ID, Status, Kind, Query, Server, Tool string
			Command, Changes                            json.RawMessage
			Arguments                                   json.RawMessage
			Exit                                        *int   `json:"exit_code"`
			Output                                      string `json:"aggregated_output"`
			Result                                      struct{ Content json.RawMessage }
		}
		Base struct {
			ID  string `json:"thread_id"`
			End int64  `json:"end_byte_offset"`
		} `json:"history_base"`
	}
}
type cxPart struct{ Type, Text string }
type cxArgs struct {
	Cmd, Command, Message, Prompt, Input, Patch, Title, ThreadID string
	Task                                                         string `json:"task_name"`
	Thread                                                       string `json:"thread_id"`
}

func (a cxArgs) said() string { return firstOf(a.Message, a.Prompt, a.Input) }

// A new host version may change the shape of one field. Lose that field, not the whole line:
// a dropped line makes an action and its result vanish without a trace.
func cxDecode(line []byte, r *cxRow) bool {
	var shape *json.UnmarshalTypeError
	err := json.Unmarshal(line, r)
	return err == nil || errors.As(err, &shape)
}

// A command is a string, or [shell, flag, script]. The script is what we want.
func cxScript(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var a []string
	json.Unmarshal(raw, &a)
	if len(a) == 3 && strings.HasPrefix(a[1], "-") {
		return a[2]
	}
	return strings.Join(a, " ")
}

// Changes are keyed by path, or a list of objects with a path.
func cxPaths(raw json.RawMessage) (paths []string) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		return slices.Sorted(maps.Keys(m))
	}
	var a []struct{ Path string }
	json.Unmarshal(raw, &a)
	for _, x := range a {
		paths = append(paths, x.Path)
	}
	return paths
}

// Words from another thread arrive in a fixed envelope that names the sender.
var cxLetter = regexp.MustCompile(`(?s)^\s*<codex_delegation>\s*<source_thread_id>([^<]+)</source_thread_id>.*?<input>(.*)</input>`)

func cxDelegated(raw json.RawMessage) (from, text string, ok bool) {
	m := cxLetter.FindStringSubmatch(cxText(raw))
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
		e.Kind, e.Text = "run", unwrap(firstOf(arg.Cmd, arg.Command))
	case "spawn_agent", "followup_task", "create_thread", "send_message_to_thread", "send_message":
		e.Kind, e.Text, e.Note, e.To = "dispatch", arg.said(), firstOf(arg.Title, arg.Task), firstOf(arg.ThreadID, arg.Thread)
		if p.Sealed != "" { // the host encrypted the brief; the record only has ciphertext
			e.Text = ""
		}
	case "apply_patch":
		// Only the file headers of the patch format; the body is not used to guess anything.
		patch := p.Input
		if patch == "" {
			patch = arg.Patch
		}
		if patch == "" {
			patch = arg.Input
		}
		var edits []Event
		for line := range strings.SplitSeq(patch, "\n") {
			for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
				if path, ok := strings.CutPrefix(line, prefix); ok {
					a := e
					a.Kind = "edit"
					a.Text = strings.TrimSuffix(path, "\r")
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

// The results of all actions the model decided on together are written down when it has written out the
// last of them, just before it reads them.
func cxDelivered(path string, from int64) (yes bool) {
	eachLine(path, from, func(b []byte) { yes = yes || bytes.Contains(b, []byte(`_call_output"`)) })
	return yes
}

func readCodex(path string, from int64) (evs []Event, next int64, err error) {
	calls := map[string][]int{}
	seen := map[string]bool{}
	spawns := map[string]bool{}
	var initiator, turn string
	var plan list
	addCalls := func(id string, actions []Event) {
		if id != "" && len(calls[id]) > 0 {
			return
		}
		for _, e := range actions {
			if id != "" {
				calls[id] = append(calls[id], len(evs))
			}
			evs = append(evs, e)
		}
	}
	row := func(line []byte) {
		var r cxRow
		if !cxDecode(line, &r) {
			return
		}
		p := r.Payload
		e := Event{ID: p.ID, At: r.Timestamp}
		switch r.Type {
		case "compacted":
			e.Kind = "compact"
			evs = append(evs, e)
		case "event_msg":
			switch p.Type {
			case "task_started":
				initiator, turn = p.Attribution.Initiator, p.Turn
			case "task_complete":
				if e.Kind, e.ID, e.Text = "error", p.Turn, p.Error.Message; e.Text != "" {
					evs = append(evs, e)
				}
			case "turn_aborted":
				if p.Reason == "interrupted" {
					e.Kind = "stop"
					e.ID = p.Turn
					evs = append(evs, e)
				}
			case "item_completed":
				it := p.Item
				if it.ID == "" {
					return
				}
				e.ID = it.ID
				switch it.Type {
				case "CommandExecution":
					e.Kind, e.Text = "run", unwrap(cxScript(it.Command))
					addCalls(it.ID, []Event{e})
				case "FileChange":
					var edits []Event
					for _, path := range cxPaths(it.Changes) {
						e.Kind, e.Text = "edit", path
						edits = append(edits, e)
					}
					addCalls(it.ID, edits)
				case "McpToolCall":
					var in map[string]any
					var arg cxArgs
					json.Unmarshal(it.Arguments, &in)
					json.Unmarshal(it.Arguments, &arg)
					it.Output = cxText(it.Result.Content)
					if e.Kind, e.Text = "tool", it.Tool; it.Tool == "create_thread" || it.Tool == "send_message_to_thread" {
						e.Kind, e.Text, e.Note, e.To = "dispatch", arg.said(), arg.Title, firstOf(arg.ThreadID, arg.Thread)
					} else if !cxReads.MatchString(it.Tool) && !mcpReads.MatchString(it.Tool) {
						e.Kind, e.Text, e.Note = "use", fields(in), it.Tool
					}
					addCalls(it.ID, []Event{e})
				case "Extension":
					e.Kind, e.Text, e.Note = "tool", it.Kind, it.Query
					addCalls(it.ID, []Event{e})
				default:
					return
				}
				for _, j := range calls[it.ID] {
					if it.Output != "" {
						evs[j].Out = tail(it.Output, outMax)
					}
					switch it.Status {
					case "completed", "failed", "declined":
						ok := it.Status == "completed" && (it.Exit == nil || *it.Exit == 0)
						evs[j].OK = &ok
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
						if c.Type == "input_text" && p.Meta.Items[i].Provenance.Type == "user" {
							texts = append(texts, c.Text)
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
					} else {
						e.Kind = "user"
						evs = append(evs, cxInput(e)...)
					}
				}
			case "agent_message": // from a helper of this session; other threads send a letter instead
				e.Kind = "report"
				e.From = p.Author
				e.Text = cxText(p.Content)
				evs = append(evs, e)
			case "function_call", "custom_tool_call":
				var in map[string]any
				json.Unmarshal([]byte(p.Arguments), &in)
				if open, ok := plan.update(in); ok && p.Name == "update_plan" {
					evs = append(evs, Event{ID: p.Call, At: r.Timestamp, Kind: "plan", Text: open})
					return
				}
				spawns[p.Call] = p.Name == "spawn_agent"
				addCalls(p.Call, cxAction(r))
			case "function_call_output", "custom_tool_call_output":
				if p.Call == "" { // nobody called: the app has put it there
					if who, text, ok := cxDelegated(p.Output); ok {
						e.Kind, e.From, e.Text = "peer", who, text
						evs = append(evs, e)
					} else if m := cxTimer.FindStringSubmatch(cxText(p.Output)); m != nil {
						e.Kind, e.From, e.Text = "timer", "a timer", strings.TrimSpace(m[1]+m[2])
						if from == 0 && !slices.ContainsFunc(evs, Event.arrived) {
							e.Kind = "peer" // it opened the session, so this is the task
						}
						evs = append(evs, e)
					}
					return
				}
				out := tail(cxText(p.Output), outMax)
				if spawns[p.Call] { // a name when the helper has begun, otherwise a sentence that says why not
					ok := json.Valid([]byte(cxText(p.Output)))
					for _, j := range calls[p.Call] {
						evs[j].OK = &ok
					}
				}
				if len(calls[p.Call]) == 0 && from > 0 {
					evs = append(evs, Event{ID: p.Call, Kind: "result", At: r.Timestamp, Out: out})
				}
				for _, j := range calls[p.Call] {
					if out != "" {
						evs[j].Out = out
					}
				}
			}
		}
	}
	if from == 0 {
		cxEarlier(path, nil, row)
	}
	if filepath.Ext(path) == ".zst" { // the session that sent this one out; nobody goes on reading there
		for line := range cxLines(path, math.MaxInt64) {
			row(line)
		}
		return
	}
	next, err = eachLine(path, from, row)
	return
}

// When the user goes back in a session, or forks it, the host goes on in a new file. The first row of that names
// the file before it and how much of it still counts: what comes after was taken back.
func cxEarlier(path string, done []string, row func([]byte)) {
	var r cxRow
	for line := range cxLines(path, math.MaxInt64) {
		cxDecode(line, &r)
		break
	}
	base := r.Payload.Base
	files := cxFiles(path, base.ID)
	i := slices.IndexFunc(files, func(f string) bool { return strings.Contains(f, base.ID+".jsonl") })
	if done = append(done, filepath.Base(path)); i < 0 || slices.Contains(done, filepath.Base(files[i])) {
		return
	}
	cxEarlier(files[i], done, row)
	for line := range cxLines(files[i], base.End) {
		row(line)
	}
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
		r := bufio.NewReaderSize(io.LimitReader(src, end), 1<<20)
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
	i := slices.IndexFunc(evs, Event.arrived)
	if i < 0 || evs[i].Kind != "peer" {
		return nil, ""
	}
	return nil, codexTranscript(path, evs[i].From)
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
