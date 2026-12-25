package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Event is one entry read from either host's raw session record. Copy only, no judgement here.
// Who said something comes from the host's own origin fields, never from the wording: one wrong
// guess puts words in the user's mouth.
type Event struct {
	ID   string // the host's own id; dedup and matching results to calls rely on it
	At   time.Time
	Kind string // user answer reject stop peer report timer say edit run use dispatch read plan tool error compact
	Text string // user, answer, reject, peer, report, timer, say, error: exact words; edit, read: file path; run: command; use: what the tool was given; dispatch: brief; plan: the open items; tool: tool name
	Ask  string // answer only: the question and options the session wrote. Not the user's words
	Note string // run and dispatch: the short label the session gave this step; use: the tool
	From string // peer, report: the session or helper that sent it
	To   string // dispatch: the session it was sent to, when there was one already
	OK   *bool  // nil when the host recorded no outcome
	Out  string // the end of the raw result; read: its beginning

	Barred bool // refused by the host's own check and not by the user; Out is all the host said
}

func (e Event) human() bool { return e.Kind == "user" || e.Kind == "answer" || e.Kind == "reject" }

func (e Event) arrived() bool {
	return e.human() || e.Kind == "peer" || e.Kind == "report" || e.Kind == "timer"
}

// task is the message a session was launched with, when it was not the user who opened it.
func task(evs []Event) *Event {
	if i := slices.IndexFunc(evs, Event.arrived); i >= 0 && evs[i].Kind == "peer" {
		return &evs[i]
	}
	return nil
}

// Events that do something: edit, run, use, dispatch. Reading and searching do not count.
func (e Event) acts() bool {
	return e.Kind == "edit" || e.Kind == "run" || e.Kind == "use" || e.Kind == "dispatch"
}

// fields is what a tool was given, on one line. The short ones come first: they say whom and what it is about.
func fields(in map[string]any) string {
	var p []string
	for k, v := range in {
		s, ok := v.(string)
		if !ok {
			b, _ := json.Marshal(v)
			s = string(b)
		}
		if s = short(s, 200, 60); s != "" && s != "null" {
			p = append(p, k+": "+s)
		}
	}
	slices.SortFunc(p, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) })
	return strings.Join(p, "; ")
}

const (
	outMax  = 400  // arbitrary: conclusions and errors tend to sit at the end of a result
	readMax = 3000 // arbitrary: a file the user handed over says what it is about at the top
)

func tail(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[max(0, len(r)-n):])
}

func head(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(n, len(r))])
}

// eachLine reads whole lines from byte offset from and returns the offset for next time.
// A half line at the end is still being written by the host and is left for later.
func eachLine(path string, from int64, f func([]byte)) (int64, error) {
	fh, err := os.Open(path)
	if err != nil {
		return from, err
	}
	defer fh.Close()
	if _, err := fh.Seek(from, io.SeekStart); err != nil {
		return from, err
	}
	r := bufio.NewReaderSize(fh, 1<<20)
	for {
		b, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return from, nil
		}
		if err != nil {
			return from, err
		}
		from += int64(len(b))
		f(b)
	}
}

type ccOrigin struct {
	Kind, From, Name   string
	Body               string // without what the host wraps around it
	Handback           bool
	HandbackReportText string
}

// What an agent or another session sent. A helper's final report is kept apart: it is the result of
// work this session handed out.
func (o ccOrigin) mail(text string) Event {
	if o.Handback {
		return Event{Kind: "report", From: firstOf(o.Name, o.From), Text: firstOf(o.HandbackReportText, text)}
	}
	return Event{Kind: "peer", From: firstOf(o.Name, o.From), Text: firstOf(ccClean(o.Body), text)}
}

type ccLine struct {
	Type, UUID, TurnOrigin, RowSource, ToolDenialKind string
	Timestamp                                         time.Time
	IsSidechain, IsMeta, IsCompactSummary             bool
	Origin                                            ccOrigin
	Message                                           struct{ Content json.RawMessage }
	Attachment                                        struct {
		Type   string
		Prompt json.RawMessage
		Origin ccOrigin
	}
	ToolUseResult json.RawMessage
}

type ccBlock struct {
	Type, Text, ID, Name string
	Input                map[string]any
	ToolUseID            string `json:"tool_use_id"`
	IsError              bool   `json:"is_error"`
	Content              json.RawMessage
}

// Content is either one string or a list of blocks.
func ccBlocks(raw json.RawMessage) []ccBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []ccBlock{{Type: "text", Text: s}}
	}
	var bs []ccBlock
	json.Unmarshal(raw, &bs)
	return bs
}

func ccText(raw json.RawMessage) string {
	var p []string
	for _, b := range ccBlocks(raw) {
		if b.Type == "text" {
			p = append(p, b.Text)
		}
	}
	return strings.Join(p, "\n")
}

var (
	ccNoise   = regexp.MustCompile(`(?s)<system-reminder[^>]*>.*?</system-reminder[^>]*>\s*|<artifact-content-authored-by-others/>\s*|\[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT\]\s*`)
	ccCommand = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	ccArgs    = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	ccTags    = regexp.MustCompile(`</?(?:system-reminder|side-sessions-event)[^>]*>`)
)

// Strip what the host wraps into a user message; turn a slash command back into what was typed.
func ccClean(t string) string {
	t = ccNoise.ReplaceAllString(t, "")
	if m := ccCommand.FindStringSubmatch(t); m != nil {
		a := ccArgs.FindStringSubmatch(t)
		t = m[1]
		if a != nil {
			t += " " + a[1]
		}
	}
	return strings.TrimSpace(t)
}

// Tools that hand work or words to another agent or session. A mail program has a send_message too.
var ccDispatch = regexp.MustCompile(`^(Agent|Task|SendMessage|mcp__\w*session\w*__(start_session|hand_off_to_session|send_message))$`)

func ccCall(b ccBlock, at time.Time) Event {
	str := func(k ...string) string {
		for _, x := range k {
			if s, ok := b.Input[x].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	e := Event{ID: b.ID, At: at, Kind: "tool", Text: b.Name}
	switch {
	case b.Name == "Edit" || b.Name == "Write" || b.Name == "MultiEdit" || b.Name == "NotebookEdit":
		e.Kind, e.Text = "edit", str("file_path", "notebook_path")
	case b.Name == "Bash" || b.Name == "PowerShell":
		e.Kind, e.Text, e.Note = "run", unwrap(str("command")), str("description")
	case b.Name == "Read":
		e.Kind, e.Text = "read", str("file_path")
	case ccDispatch.MatchString(b.Name):
		e.Kind, e.Text, e.Note = "dispatch", str("prompt", "message", "content", "remaining_plan"), str("description", "title", "summary")
	default:
		if what, _ := claudeKind(Call{Tool: b.Name, Input: b.Input}); what == "change" {
			e.Kind, e.Text, e.Note = "use", fields(b.Input), b.Name[strings.LastIndex(b.Name, "__")+1:]
		}
	}
	return e
}

func readClaude(path string, from int64) (evs []Event, next int64, err error) {
	calls := map[string]int{} // call id -> index in evs
	var plan list
	next, err = eachLine(path, from, func(line []byte) {
		// cheap filter first: most bytes in a record belong to other entry types
		if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"assistant"`)) && !bytes.Contains(line, []byte(`"queued_command"`)) {
			return
		}
		var l ccLine
		if json.Unmarshal(line, &l) != nil || l.IsSidechain {
			return
		}
		add := func(kind, text string) *Event {
			evs = append(evs, Event{ID: l.UUID, At: l.Timestamp, Kind: kind, Text: text})
			return &evs[len(evs)-1]
		}
		switch l.Type {
		case "attachment": // words that arrived while the session was working
			if t := ccClean(ccText(l.Attachment.Prompt)); l.Attachment.Type == "queued_command" && t != "" {
				if o := l.Attachment.Origin; o.Kind == "human" {
					add("user", t)
				} else if o.Kind == "peer" {
					m := o.mail(t)
					add(m.Kind, m.Text).From = m.From
				}
			}
		case "assistant":
			for _, b := range ccBlocks(l.Message.Content) {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					add("say", strings.TrimSpace(b.Text))
				} else if b.Type == "tool_use" {
					if listTool.MatchString(b.Name) {
						if open, ok := plan.update(b.Input); ok {
							add("plan", open)
							continue
						}
					}
					calls[b.ID] = len(evs)
					evs = append(evs, ccCall(b, l.Timestamp))
				}
			}
		case "user":
			if l.IsCompactSummary {
				add("compact", "")
				return
			}
			results := false
			for _, b := range ccBlocks(l.Message.Content) {
				if b.Type != "tool_result" {
					continue
				}
				results = true
				out := ccText(b.Content)
				if i, ok := calls[b.ToolUseID]; ok && !ccBackground(l.ToolUseResult) {
					ok := !b.IsError
					evs[i].OK, evs[i].Out = &ok, tail(out, outMax)
					// a hook's refusal has the second kind too, but not the host's words
					evs[i].Barred = l.ToolDenialKind == "automode-blocked" || l.ToolDenialKind == "permission-rule" && strings.HasPrefix(out, "Permission for this ")
					if evs[i].Kind == "read" || evs[i].Barred {
						evs[i].Out = head(out, readMax)
					}
				}
				if l.ToolDenialKind == "user-rejected" {
					_, said, _ := strings.Cut(out, "the user said:")
					add("reject", strings.TrimSpace(said))
				}
			}
			if results {
				ccAnswers(l, add)
				return
			}
			raw := ccText(l.Message.Content)
			t := ccClean(raw)
			switch {
			case t == "" || l.IsMeta && l.Origin.Kind != "peer" && l.Origin.Kind != "auto-continuation" && l.TurnOrigin != "scheduled":
			case l.RowSource == "harness" && strings.HasPrefix(t, "[Request interrupted"):
				add("stop", "")
			case l.Origin.Kind == "human", l.Origin.Kind == "" && l.TurnOrigin == "human":
				add("user", t)
			case l.Origin.Kind == "peer":
				m := l.Origin.mail(t)
				add(m.Kind, m.Text).From = m.From
			case l.Origin.Kind == "auto-continuation": // they have allowed what the host's own check had refused
				add("report", t).From = "the app"
			case l.Origin.Kind != "" || l.TurnOrigin == "":
			case l.TurnOrigin == "sdk", from == 0 && !slices.ContainsFunc(evs, Event.arrived):
				add("peer", t).From = "whoever launched this session"
			default: // nobody typed it: the app passes on what the sessions it started have reported
				add("report", strings.TrimSpace(ccTags.ReplaceAllString(raw, ""))).From = "the app"
			}
		}
	})
	return evs, next, err
}

// sameEnds cuts off what most results end with, a wrapper's or a host's standing remark: it says nothing
// about any of them, and it hides what does.
func sameEnds(evs []Event) {
	last := func(s string) (before, line string) {
		s = strings.TrimSpace(s)
		i := strings.LastIndexByte(s, '\n') + 1
		return s[:i], strings.TrimSpace(s[i:])
	}
	for range 3 {
		count, n := map[string]int{}, 0
		for _, e := range evs {
			if e.Kind == "run" && strings.Contains(strings.TrimSpace(e.Out), "\n") {
				_, l := last(e.Out)
				count[l]++
				n++
			}
		}
		cut := false
		for i := range evs {
			if before, l := last(evs[i].Out); evs[i].Kind == "run" && n > 3 && count[l] > n/2 { // arbitrary
				evs[i].Out, cut = strings.TrimSpace(before), true
			}
		}
		if !cut {
			return
		}
	}
}

// Only these change the list. Other tools have fields with the same names.
var listTool = regexp.MustCompile(`(^|_)(TodoWrite|TaskCreate|TaskUpdate|update_plan)$`)

// list is the session's own task list. Hosts write it whole ({items|todos|plan: [...]}) and may then
// only move through it ({advance}, {done, start}), or piece by piece (TaskCreate, TaskUpdate).
type list struct{ What, State []string }

// update takes a tool call and returns the open items, if the call was about the list.
func (l *list) update(in map[string]any) (open string, ok bool) {
	for _, k := range []string{"items", "todos", "plan"} {
		rows, is := in[k].([]any)
		if !is || len(rows) == 0 {
			continue
		}
		var n list
		for _, r := range rows {
			m, _ := r.(map[string]any)
			st, _ := m["status"].(string)
			if st == "" {
				return "", false
			}
			for _, name := range []string{"content", "step", "subject"} {
				if s, _ := m[name].(string); s != "" {
					n.What, n.State = append(n.What, s), append(n.State, st)
				}
			}
		}
		*l = n
		return l.open(), len(n.What) > 0
	}
	at := func(v any) int { f, _ := v.(float64); return int(f) - 1 }
	set := func(i int, st string) {
		if i >= 0 && i < len(l.State) {
			l.State[i] = st
		}
	}
	done, isDone := in["done"].([]any)
	_, isStart := in["start"].(float64)
	name, _ := in["subject"].(string)
	id, _ := in["taskId"].(string)
	state, _ := in["status"].(string)
	switch {
	case name != "" && in["description"] != nil:
		l.What, l.State = append(l.What, name), append(l.State, "pending")
	case id != "" && state != "":
		n, _ := strconv.Atoi(id)
		set(n-1, state)
	case in["advance"] == true:
		if i := slices.Index(l.State, "in_progress"); i >= 0 {
			l.State[i] = "completed"
		}
		set(slices.Index(l.State, "pending"), "in_progress")
	case len(l.What) > 0 && (isDone || isStart):
		for _, d := range done {
			set(at(d), "completed")
		}
		set(at(in["start"]), "in_progress")
	default:
		return "", false
	}
	return l.open(), true
}

func (l list) open() string { return strings.Join(l.left(), "; ") }

func (l list) left() (p []string) {
	for i, w := range l.What {
		switch l.State[i] {
		case "in_progress":
			p = append(p, w+" (on it)")
		case "completed", "cancelled", "deleted":
		default:
			p = append(p, w)
		}
	}
	return p
}

// A command or agent sent to the background only returns "started", which is not a result.
func ccBackground(raw json.RawMessage) bool {
	var r struct{ BackgroundTaskID, Status string }
	return json.Unmarshal(raw, &r) == nil && (r.BackgroundTaskID != "" || r.Status == "async_launched")
}

// Question dialog: the session wrote the question and the options; only the answer is the user's.
func ccAnswers(l ccLine, add func(string, string) *Event) {
	var r struct {
		Questions []struct {
			Question string
			Options  []struct{ Label string }
		}
		Answers     map[string]any
		Annotations map[string]struct{ Notes string } // what they wrote beside the option they picked
	}
	if json.Unmarshal(l.ToolUseResult, &r) != nil {
		return
	}
	for _, q := range r.Questions {
		if a, ok := r.Answers[q.Question]; ok {
			ask := q.Question
			for _, o := range q.Options {
				ask += "\x1f" + o.Label
			}
			add("answer", strings.TrimSpace(fmt.Sprint(a)+"\n"+r.Annotations[q.Question].Notes)).Ask = ask
		}
	}
}

// originClaude reads the lineage the host writes near the top: earlier records of the same
// conversation, oldest first, and the session that launched this one.
// A conversation the user cleared is not joined: they wanted a fresh start.
func originClaude(path string, _ []Event) (earlier []string, parent string) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer fh.Close()
	me := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	r := bufio.NewReaderSize(fh, 1<<20)
	for range 60 { // arbitrary: the lineage sits in the first few lines
		b, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		var l struct {
			Type     string
			Sessions []struct{ ID, Via, Started string }
		}
		if !bytes.Contains(b, []byte(`derived-from`)) || json.Unmarshal(b, &l) != nil || l.Type != "derived-from" {
			continue
		}
		earlier, parent = nil, ""
		for _, s := range l.Sessions {
			f := claudeTranscript(path, s.ID)
			switch {
			case f == "" || s.ID == me:
			case s.Via == "fork" || s.Via == "compact":
				if !slices.Contains(earlier, f) {
					earlier = append(earlier, f)
				}
			case (s.Via == "launch" || s.Via == "subprocess") && s.Started == me && parent == "":
				parent = f
			}
		}
	}
	if slices.Contains(earlier, parent) {
		parent = ""
	}
	return earlier, parent
}

// Records live at <projects>/<folder>/<session id>.jsonl.
func claudeTranscript(sibling, id string) string {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return ""
	}
	root := filepath.Dir(filepath.Dir(sibling))
	dirs, _ := os.ReadDir(root)
	for _, d := range dirs {
		f := filepath.Join(root, d.Name(), id+".jsonl")
		if _, err := os.Stat(f); err == nil {
			return f
		}
	}
	return ""
}

type reader func(path string, from int64) ([]Event, int64, error)

// readWhole returns every event of a conversation, earlier records of it first.
// parent holds the events of the session that launched it, if any.
func readWhole(from reader, origin func(string, []Event) ([]string, string), path string) (evs, parent []Event, err error) {
	read := func(path string, at int64) ([]Event, int64, error) {
		evs, next, err := from(path, at)
		hide(evs)
		sameEnds(evs)
		return evs, next, err
	}
	evs, _, err = read(path, 0)
	if err != nil {
		return nil, nil, err
	}
	earlier, up := origin(path, evs)
	if up != "" {
		parent, _, _ = read(up, 0)
	}
	if len(earlier) == 0 {
		return evs, parent, nil
	}
	start := time.Now()
	if len(evs) > 0 {
		start = evs[0].At
	}
	// A fork copies old entries with their ids. Merge only the same block of the same entry.
	// Without an id keep both: a user who says "go on" twice said it twice.
	type key struct{ id, kind, text, ask string }
	seen := map[key]bool{}
	var all []Event
	keep := func(e Event) {
		if e.ID != "" {
			k := key{e.ID, e.Kind, e.Text, e.Ask}
			if seen[k] {
				return
			}
			seen[k] = true
		}
		all = append(all, e)
	}
	for _, f := range earlier {
		es, _, _ := read(f, 0)
		for _, e := range es {
			if e.At.Before(start) {
				keep(e)
			}
		}
	}
	slices.SortStableFunc(all, func(a, b Event) int { return a.At.Compare(b.At) })
	for _, e := range evs {
		keep(e)
	}
	return all, parent, nil
}
