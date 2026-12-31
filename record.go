package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/base64"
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
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Event is one entry read from either host's raw session record. Copy only, no judgement here.
// Who said something comes from the host's own origin fields, never from the wording: one wrong
// guess puts words in the user's mouth.
type Event struct {
	ID   string // the host's own id; dedup and matching results to calls rely on it
	At   time.Time
	Kind string // user answer reject stop peer report back timer say ask edit run use dispatch read plan goal tool error compact rules
	Text string // user, answer, reject, peer, report, timer, say, error: exact words; ask: the question and what it offers, a line each; edit, read: file path; run: command; use: what the tool was given; dispatch: brief; plan: the open items; goal: what it is, empty once it is taken back; tool: tool name; rules: all of a file that the host gives to every session, as it was then
	Ask  string // ask, answer: the question and options the session wrote. Not the user's words
	Note string // run and dispatch: the short label the session gave this step; use: the tool; tool: what it was given; ask: what the tool calls the question; peer, report: the name of who sent it; rules: the file
	From string // peer, report: the id of the session or helper that sent it; goal: "user" when they set it in the app
	To   string // dispatch: the session it was sent to, when there was one already, or the helper that got the work; tool: the helper it stopped
	Work string // helper, session, follow-up, message or interrupt, from the host tool; card: a session that the user may start or not, false once it is taken back
	OK   *bool  // nil when the host recorded no outcome; ask: nil while it is open, false when they never saw it or let it pass; say: true when it ended a turn
	Out  string // the end of the raw result; read: its beginning; report: how the turn of that session ended, as the app says
	Diff string // edit: the lines that have gone, each with a - in front, and those that have come, with a +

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

// reply is what they typed into a dialog, with what they were asked: a bare "yes" says nothing to a helper.
func (e Event) reply() string {
	if q, _, _ := strings.Cut(e.Ask, "\x1f"); q != "" {
		return "(asked: " + short(q, 200, 0) + ") " + typed(e.Text)
	}
	return "(while refusing an action) " + typed(e.Text)
}

// stillOut is the work that helpers have got and not handed back, oldest first. Codex does not
// wake a session that has stopped when one of them is done. One that died stays in here, so whoever waits for these needs a
// limit: of 11,000 that came back in real records, 99 in 100 did so within 45 minutes.
func stillOut(evs []Event) (out []Event) {
	for _, e := range evs {
		switch e.Kind {
		case "stop": // they stop with the session, and nothing comes back from them
			out = nil
		case "report", "tool", "dispatch": // back, stopped by the session, or sent out again
			if e.Work == "message" || e.OK != nil && !*e.OK {
				continue
			}
			who := e.To + e.From // it has one of them
			out = slices.DeleteFunc(out, func(x Event) bool { return x.To == who })
			if e.Kind == "dispatch" && strings.HasPrefix(who, "/") { // a session has no slash in its name, and owes nothing
				out = append(out, e)
			}
		}
	}
	return out
}

// Events that do something: edit, run, use, dispatch. Reading and searching do not count.
func (e Event) acts() bool {
	return e.Kind == "edit" || e.Kind == "run" || e.Kind == "use" || e.Kind == "dispatch"
}

// fields is what a tool was given. The short ones come first: they say whom and what it is about.
func fields(in map[string]any) string {
	var p []string
	for k, v := range in {
		s, ok := v.(string)
		if !ok {
			b, _ := json.Marshal(v)
			s = string(b)
		}
		if s = head(s, actsMax); s != "" && s != "null" {
			p = append(p, k+": "+s)
		}
	}
	slices.SortFunc(p, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) })
	return strings.Join(p, "; ")
}

// signed puts a mark before each line of a text: - for what has gone out of a file, + for what has come.
func signed(mark, text string) string {
	if text = strings.TrimRight(strings.ReplaceAll(text, "\r", ""), "\n"); text == "" {
		return ""
	}
	return mark + strings.ReplaceAll(text, "\n", "\n"+mark) + "\n"
}

// changed leaves only the lines of a patch that have gone and come.
func changed(patch []string) string {
	return strings.Join(slices.DeleteFunc(patch, func(l string) bool { return !strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "+") }), "\n")
}

// choice is what a question offers. In the newer tool of Codex it is only a text.
type choice struct{ Label, Description string }

func (c *choice) UnmarshalJSON(b []byte) error {
	type parts choice
	if json.Unmarshal(b, &c.Label) == nil {
		return nil
	}
	return json.Unmarshal(b, (*parts)(c))
}

// inquiries makes an event of each question in a dialog. Both hosts give their tools the same things.
func inquiries(e Event, input []byte) (evs []Event) {
	var in struct {
		Questions []struct {
			ID, Question, Title string
			Options             []choice
		}
	}
	json.Unmarshal(input, &in)
	for _, q := range in.Questions {
		e.Kind, e.Note, e.Text = "ask", q.ID, firstOf(q.Question, q.Title)
		e.Ask = e.Text
		for _, o := range q.Options {
			e.Ask += "\x1f" + o.Label
			if e.Text += "\n- " + o.Label; o.Description != "" {
				e.Text += ": " + o.Description
			}
		}
		evs = append(evs, e)
	}
	return evs
}

// inquiry is all of a dialog in one text, the way the record's events have it.
func inquiry(input map[string]any) string {
	b, _ := json.Marshal(input)
	var all []string
	for _, e := range inquiries(Event{}, b) {
		all = append(all, e.Text)
	}
	return strings.Join(all, "\n")
}

const (
	outMax  = 2000 // arbitrary: conclusions and errors tend to sit at the end of a result
	readMax = 3000 // arbitrary: a file the user handed over says what it is about at the top
)

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	from := len(s)
	for ; n > 0 && from > 0; n-- { // from the end: the results of commands can be long
		_, size := utf8.DecodeLastRuneInString(s[:from])
		from -= size
	}
	return string([]rune(s[from:]))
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

// inTurn takes the rows of a record apart on a few processors at once, and hands them on one by one in the order they stand in. Of the
// time that a long record takes, nearly all goes into taking its rows apart. Little of it is held at a time: several sessions may be
// read at once, and with more or larger pieces it is hardly faster and takes half as much memory again.
func inTurn[T any](rows func(line func([]byte)), apart func([]byte) (T, bool), use func(T)) {
	turn, through := make(chan chan []T, 4), make(chan bool) // arbitrary
	go func() {
		for c := range turn {
			for _, r := range <-c {
				use(r)
			}
		}
		close(through)
	}()
	var lines [][]byte
	size := 0
	pass := func() {
		c, some := make(chan []T, 1), lines
		turn <- c
		go func() {
			var out []T
			for _, l := range some {
				if r, ok := apart(l); ok {
					out = append(out, r)
				}
			}
			c <- out
		}()
		lines, size = nil, 0
	}
	rows(func(l []byte) {
		if lines = append(lines, l); size+len(l) > 1<<16 { // arbitrary
			pass()
		} else {
			size += len(l)
		}
	})
	pass()
	close(turn)
	<-through
}

type ccOrigin struct {
	Kind, From, Name   string
	Body               string // without what the host wraps around it
	Handback           bool
	HandbackReportText string
	SenderTaskID       string // the helper that hands its report over
	FromSession        string // From is an address of the computer then
	VerifiedLocal      bool   // the host has made sure of that
}

// theLauncher stands for the session that launched this one: the first message of a record does not say who that was.
const theLauncher = "whoever launched this session"

// theApp signs what reached a session of Claude's and nobody wrote: a clock, or a word of the app's own. It is no news of anybody's work.
const theApp = "the app"

// What an agent or another session sent. A helper's final report is kept apart: it is the result of
// work this session handed out.
func (o ccOrigin) mail(text string) Event {
	if o.Handback {
		return Event{Kind: "report", From: firstOf(o.Name, o.From), Text: firstOf(o.HandbackReportText, text)}
	}
	from := o.From
	if o.VerifiedLocal {
		from = firstOf(o.FromSession, from)
	}
	return Event{Kind: "peer", From: from, Note: o.Name, Text: firstOf(ccClean(o.Body), text)}
}

// ccNames turns the names that the app has for sessions into the ids of their conversations, by which everything else here knows them. It
// is asked wherever a record names a session, so that one that was opened, written to, or heard of is the same one each time. The app keeps
// in a file which conversations belong to a name, also those that the session has left behind. Where there is no such file the name stays.
type ccNames struct {
	path  string // the record that names them
	known map[string]string
}

func (n ccNames) of(name string) string {
	if !ccSender.MatchString(name) {
		return name
	}
	if id, ok := n.known[name]; ok {
		return id
	}
	id, me := name, strings.TrimSuffix(filepath.Base(n.path), ".jsonl")
	dir, err := os.UserConfigDir()
	files, _ := filepath.Glob(filepath.Join(dir, "Claude", "claude-code-sessions", "*", "*", name+".json"))
	for _, f := range files {
		var app struct {
			CliSessionID       string
			PriorCliSessionIDs []string
		}
		if err != nil || json.Unmarshal(contents(f), &app) != nil || app.CliSessionID == "" {
			continue
		}
		id = app.CliSessionID
		if slices.ContainsFunc(ccSources(n.path), func(s ccSource) bool {
			return s.Via == "launch" && s.Started == me && s.ID != "" && (s.ID == id || slices.Contains(app.PriorCliSessionIDs, s.ID))
		}) {
			id = theLauncher
			break
		}
	}
	n.known[name] = id
	return id
}

func contents(file string) []byte {
	b, _ := os.ReadFile(file)
	return b
}

// What the app says about sessions that this one has opened, in its own words. Only there is it said which session a card has become.
var (
	ccOpened  = regexp.MustCompile(`\(session_id: (local_[\w-]+)`)
	ccCard    = regexp.MustCompile(`\(task_id: (task_\w+)`)
	ccTaken   = regexp.MustCompile(`^Task (task_\w+) withdrawn`)
	ccClicked = regexp.MustCompile(`The user started your proposal (task_\w+) \("([^\n]*?)"\) as session (local_[\w-]+)`)
	ccStopped = regexp.MustCompile(`The session "([^\n]*?)" you started \((local_[\w-]+)\) ([^.\n]+)\.(?:[^"\n]{0,200}? It reported \([^)\n]*\): "([^"]*)")?`)
)

const brokeOff = "ended its turn with an error"

var ccSender = regexp.MustCompile(`^local_[\w-]+$`)

type ccLine struct {
	Type, UUID, TurnOrigin, RowSource, ToolDenialKind string
	Timestamp                                         time.Time
	IsSidechain, IsMeta, IsCompactSummary             bool
	IsApiErrorMessage                                 bool // the host's words: the service gave no reply, and the turn ended there
	Origin                                            ccOrigin
	Message                                           struct{ Content json.RawMessage }
	Attachment                                        struct {
		Type   string
		Prompt json.RawMessage
		Origin ccOrigin
		Files  []struct{ Type, Path, Content string } // of the standing rules
	}
	ToolUseResult json.RawMessage

	blocks []ccBlock // of Message
	over   bool      // the row says no more than that a turn has ended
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
	ccNoise   = regexp.MustCompile(`(?s)<system-reminder[^>]*>.*?</system-reminder[^>]*>\s*|<artifact-content-authored-by-others/>\s*|\[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT\]\s*|\s*The session that sent this message has handled Artifact content written by [^\n]*\z`)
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

func ccCall(b ccBlock, at time.Time) []Event {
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
		e.Kind, e.Text, e.Diff = "edit", str("file_path", "notebook_path"), signed("-", str("old_string"))+signed("+", str("new_string", "content", "new_source"))
	case b.Name == "Bash" || b.Name == "PowerShell":
		e.Kind, e.Text, e.Note = "run", unpacked(str("command")), str("description")
	case b.Name == "Read":
		e.Kind, e.Text = "read", str("file_path")
	case slices.Contains(ccSends, b.Name), slices.Contains(ccWrites, b.Name): // work or words for another agent or session
		e.Kind, e.Text, e.Note = "dispatch", str("prompt", "message", "content", "remaining_plan"), str("description", "title", "summary")
		switch {
		case slices.Contains(ccWrites, b.Name):
			e.Work, e.To = "message", str("to", "recipient", "session_id")
		case b.Name == "Agent" || b.Name == "Task":
			e.Work = "helper"
		default:
			e.Work = "session"
		}
	case b.Name == "AskUserQuestion":
		in, _ := json.Marshal(b.Input)
		return inquiries(e, in)
	default:
		if what, _ := claudeKind(Call{Tool: b.Name, Input: b.Input}); what == "change" || what == "run" {
			e.Kind, e.Text, e.Note = "use", fields(b.Input), b.Name[strings.LastIndex(b.Name, "__")+1:]
		} else {
			e.Note = fields(b.Input)
		}
	}
	return []Event{e}
}

// PowerShell takes a script in base64 after -EncodedCommand, two bytes for each character, and so do programs that hand scripts on to it.
// Then this is all the record has: whoever reads it sees no command at all, and a key by the looks of it.
// shortcut: scripts packed in other ways stay as they are; add one when it hides much of what sessions do.
// Only after the names that say it is a script: a password can be packed the same way.
var packed = regexp.MustCompile(`((?:^|\s)-(?i:e(?:c|n(?:c(?:oded?(?:command|script)?)?)?)?)[\s:'"]+)([A-Za-z0-9+/]{8,}={0,2})`)

// unpacked puts such a script in front of the command that it was handed to, which is there in brief.
func unpacked(cmd string) string {
	var in []string
	by := packed.ReplaceAllStringFunc(cmd, func(s string) string {
		m := packed.FindStringSubmatch(s)
		b, err := base64.StdEncoding.DecodeString(m[2])
		if err != nil || len(b)%2 != 0 {
			return s
		}
		var text []uint16
		plain := 0
		for i := 0; i < len(b); i += 2 {
			c := uint16(b[i]) | uint16(b[i+1])<<8
			if text = append(text, c); c == '\n' || c >= ' ' && c <= '~' {
				plain++
			}
		}
		if 4*plain < len(text) { // arbitrary: in a script there is more, in a key or a picture hardly any
			return s
		}
		in = append(in, unpacked(strings.TrimPrefix(string(utf16.Decode(text)), "\ufeff"))) // one can be in another
		return m[1] + "…"
	})
	if in == nil {
		return cmd
	}
	for _, l := range strings.Split(chained.ReplaceAllString(by, "$1\n"), "\n") {
		if strings.Contains(l, "…") { // what it was handed to is the same each time; what stands beside it is not
			l = strings.Join(strings.Fields(trim(l, 80)), " ")
		}
		in = append(in, l)
	}
	return strings.Join(in, "\n")
}

// ended notes that a turn is over: what the session said last is its reply. What it says on its way an app folds up, and they
// may never see it.
func ended(evs []Event) {
	if i := len(evs) - 1; i >= 0 && evs[i].Kind == "say" {
		yes := true
		evs[i].OK = &yes
	}
}

// The app's word that something in the background has ended.
var ccBack = regexp.MustCompile(`(?s)<tool-use-id>([^<]+)</tool-use-id>.*?<status>([^<]+)</status>`)
var ccResult = regexp.MustCompile(`(?s)<result>(.*?)</result>`)

func readClaude(path string, from int64) (evs []Event, next int64, err error) {
	calls := map[string][]int{} // call id -> places in evs
	names := ccNames{path, map[string]string{}}
	cards, helpers := map[string]int{}, map[string]int{}         // proposal, helper -> its place in evs
	started, reports := map[string]string{}, map[string]string{} // call id -> the proposal that it starts; helper -> what it has handed over
	handed := func(helper string) {
		if i, ok := helpers[helper]; ok && reports[helper] != "" {
			yes := true
			evs[i].OK, evs[i].Out, evs[i].To = &yes, reports[helper], ""
		}
	}
	mail := func(o ccOrigin, text string) Event {
		m := o.mail(text)
		m.From = names.of(m.From)
		if o.Handback && o.SenderTaskID != "" {
			reports[o.SenderTaskID] = m.Text
			handed(o.SenderTaskID)
		}
		return m
	}
	opened := func(i int, name string) {
		yes := true
		evs[i].Work, evs[i].To, evs[i].OK = "session", names.of(name), &yes
	}
	// news is what the app says about sessions that this one has opened, before what they typed or by itself.
	news := func(text string, at time.Time) (any bool) {
		for _, m := range ccClicked.FindAllStringSubmatch(text, -1) {
			i, ok := cards[m[1]]
			if any = true; !ok {
				i, evs = len(evs), append(evs, Event{At: at, Kind: "dispatch", Note: m[2]})
			}
			opened(i, m[3])
		}
		for _, m := range ccStopped.FindAllStringSubmatch(text, -1) {
			e := Event{At: at, Kind: "report", From: names.of(m[2]), Note: m[1], Out: m[3], Text: m[4]}
			if any = true; e.Out == brokeOff { // these words are the app's
				e.Text = ""
			}
			evs = append(evs, e)
		}
		return any
	}
	back := func(o ccOrigin, text string, at time.Time) {
		if m := ccBack.FindStringSubmatch(text); m != nil && o.Kind == "task-notification" {
			if ccResult.MatchString(text) { // a helper's: a command has none
				evs = append(evs, Event{At: at, Kind: "back"})
			}
			for _, i := range calls[m[1]] {
				ok := m[2] == "completed"
				evs[i].OK = &ok
				if evs[i].Kind == "dispatch" {
					evs[i].To = ""
					if r := ccResult.FindStringSubmatch(text); ok && r != nil && evs[i].Out == "" { // else its report has come, and this only points there
						evs[i].Out = r[1]
					}
				}
			}
		}
	}
	var plan list
	apart := func(line []byte) (l ccLine, ok bool) {
		// cheap filter first: most bytes in a record belong to other entry types
		if bytes.Contains(line, []byte(`"subtype":"stop_hook_summary"`)) || bytes.Contains(line, []byte(`"subtype":"turn_duration"`)) {
			return ccLine{over: true}, true
		}
		if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"assistant"`)) && !bytes.Contains(line, []byte(`"queued_command"`)) && !bytes.Contains(line, []byte(`"type":"instructions"`)) {
			return l, false
		}
		if json.Unmarshal(line, &l) != nil || l.IsSidechain {
			return l, false
		}
		l.blocks = ccBlocks(l.Message.Content)
		return l, true
	}
	inTurn(func(line func([]byte)) { next, err = eachLine(path, from, line) }, apart, func(l ccLine) {
		if l.over {
			ended(evs)
			return
		}
		add := func(kind, text string) *Event {
			evs = append(evs, Event{ID: l.UUID, At: l.Timestamp, Kind: kind, Text: text})
			return &evs[len(evs)-1]
		}
		switch l.Type {
		case "attachment": // words that arrived while the session was working
			for _, f := range l.Attachment.Files {
				if l.Attachment.Type == "instructions" && f.Type != "AutoMem" && strings.TrimSpace(f.Content) != "" { // that one the session writes itself
					add("rules", f.Content).Note = f.Path
				}
			}
			raw := ccText(l.Attachment.Prompt)
			back(l.Attachment.Origin, raw, l.Timestamp)
			if l.Attachment.Type == "queued_command" && l.Attachment.Origin.Kind != "peer" {
				news(raw, l.Timestamp)
			}
			if t := ccClean(raw); l.Attachment.Type == "queued_command" && t != "" {
				if o := l.Attachment.Origin; o.Kind == "human" {
					add("user", t)
				} else if o.Kind == "peer" {
					m := mail(o, t)
					e := add(m.Kind, m.Text)
					e.From, e.Note = m.From, m.Note
				}
			}
		case "assistant":
			said := "say"
			if l.IsApiErrorMessage {
				said = "error"
			}
			for _, b := range l.blocks {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					add(said, strings.TrimSpace(b.Text))
				} else if b.Type == "tool_use" {
					if listTool.MatchString(b.Name) {
						if open, ok := plan.update(b.Input); ok {
							add("plan", open)
							continue
						}
					}
					if p, ok := b.Input["proposal_id"].(string); ok {
						started[b.ID] = p
					}
					for _, e := range ccCall(b, l.Timestamp) {
						if e.Work == "message" {
							e.To = names.of(e.To)
						}
						calls[b.ID] = append(calls[b.ID], len(evs))
						evs = append(evs, e)
					}
				}
			}
		case "user":
			if l.IsCompactSummary {
				add("compact", "")
				return
			}
			results, given := false, ccAnswers(l)
			for _, b := range l.blocks {
				if b.Type != "tool_result" {
					continue
				}
				results = true
				out := ccText(b.Content)
				for _, i := range calls[b.ToolUseID] {
					if !b.IsError && ccBackground(l.ToolUseResult) {
						if evs[i].Kind == "dispatch" {
							evs[i].To = "/" + b.ToolUseID // out until the app says that it has ended
						}
						if id := ccHelper(l.ToolUseResult); id != "" && evs[i].Work == "helper" {
							helpers[id] = i
						}
						break
					}
					ok := !b.IsError
					if evs[i].Kind == "ask" {
						ok = slices.ContainsFunc(given, func(a Event) bool { return a.Ask == evs[i].Ask })
					}
					evs[i].OK, evs[i].Out = &ok, tail(out, outMax)
					if evs[i].Work == "helper" && ok {
						// A launch receipt includes private host metadata. Only a structured
						// result or a later task notification carries the helper's answer.
						var result struct {
							Status  string
							Content json.RawMessage
						}
						evs[i].Out = ""
						if json.Unmarshal(l.ToolUseResult, &result) == nil && result.Status == "completed" {
							evs[i].Out = ccText(result.Content)
						}
						if id := ccHelper(l.ToolUseResult); id != "" {
							helpers[id] = i
							handed(id)
						}
					}
					if evs[i].Work == "session" && ok {
						if m, c := ccOpened.FindStringSubmatch(out), ccCard.FindStringSubmatch(out); m != nil {
							if j, ok := cards[started[b.ToolUseID]]; ok { // they said to start it: this is that one
								evs[i].Text, evs[i].Note, evs[j].OK = evs[j].Text, evs[j].Note, new(bool)
							}
							opened(i, m[1])
						} else if c != nil {
							evs[i].Work, cards[c[1]] = "card", i
						} else { // the app has not said that anybody is at it
							evs[i].OK = nil
						}
					}
					if m := ccTaken.FindStringSubmatch(out); m != nil && evs[i].Kind == "use" && evs[i].Note == "_dismiss_task" {
						if j, ok := cards[m[1]]; ok && evs[j].Work == "card" {
							evs[j].OK = new(bool)
						}
					}
					// a hook's refusal has the second kind too, but not the host's words
					evs[i].Barred = l.ToolDenialKind == "automode-blocked" || l.ToolDenialKind == "permission-rule" && strings.HasPrefix(out, "Permission for this ")
					if evs[i].Kind == "read" || evs[i].Barred {
						evs[i].Out = head(out, readMax)
					}
					if evs[i].Kind == "edit" && !strings.HasPrefix(evs[i].Diff, "-") { // a whole file: only the host says what was there before
						evs[i].Diff = firstOf(ccPatch(l.ToolUseResult), evs[i].Diff)
					}
				}
				if l.ToolDenialKind == "user-rejected" {
					_, said, _ := strings.Cut(out, "the user said:")
					add("reject", strings.TrimSpace(said))
				}
			}
			if results {
				evs = append(evs, given...)
				return
			}
			raw := ccText(l.Message.Content)
			back(l.Origin, raw, l.Timestamp)
			if l.Origin.Kind != "peer" && news(raw, l.Timestamp) && l.Origin.Kind != "human" && l.TurnOrigin != "human" {
				return
			}
			t := ccClean(raw)
			switch {
			case t == "" || l.IsMeta && l.Origin.Kind != "peer" && l.Origin.Kind != "auto-continuation" && l.TurnOrigin != "scheduled":
			case l.RowSource == "harness" && strings.HasPrefix(t, "[Request interrupted"):
				add("stop", "")
			case l.Origin.Kind == "human", l.Origin.Kind == "" && l.TurnOrigin == "human":
				add("user", t)
			case l.Origin.Kind == "peer":
				m := mail(l.Origin, t)
				e := add(m.Kind, m.Text)
				e.From, e.Note = m.From, m.Note
			case l.Origin.Kind == "auto-continuation": // they have allowed what the host's own check had refused
				add("report", t).From = theApp
			case l.Origin.Kind != "" || l.TurnOrigin == "":
			case l.TurnOrigin == "sdk", (from == 0 || from == ccOwn(path)) && !slices.ContainsFunc(evs, Event.arrived):
				add("peer", t).From = theLauncher
			default: // nobody typed it: the app passes on what the sessions it started have reported
				add("report", strings.TrimSpace(ccTags.ReplaceAllString(raw, ""))).From = theApp
			}
		}
	})
	return evs, next, err
}

// sameEnds cuts off what most results end with, a wrapper's or a host's standing remark: it says nothing
// about any of them, and it hides what does. A tool of the host's has its own.
func sameEnds(evs []Event) {
	from := map[string][]*Event{}
	for i := range evs {
		switch e := &evs[i]; e.Kind {
		case "run":
			from[""] = append(from[""], e)
		case "tool":
			from[e.Text] = append(from[e.Text], e)
		}
	}
	last := func(s string) (before, line string) {
		s = strings.TrimSpace(s)
		i := strings.LastIndexByte(s, '\n') + 1
		return s[:i], strings.TrimSpace(s[i:])
	}
	for _, same := range from {
		for cut, round := true, 0; cut && round < 3; round++ {
			count, n := map[string]int{}, 0
			for _, e := range same {
				if strings.Contains(strings.TrimSpace(e.Out), "\n") {
					_, l := last(e.Out)
					count[l]++
					n++
				}
			}
			cut = false
			for _, e := range same {
				if before, l := last(e.Out); n > 3 && count[l] > n/2 { // arbitrary
					e.Out, cut = strings.TrimSpace(before), true
				}
			}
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

// ccHelper is the id that the host has given a helper. It signs its report with that, and not with the call that sent it out.
func ccHelper(raw json.RawMessage) string {
	var r struct{ AgentID string }
	json.Unmarshal(raw, &r)
	return r.AgentID
}

// ccPatch is what writing over a file has changed in it; empty when there was none before.
func ccPatch(raw json.RawMessage) string {
	var r struct {
		StructuredPatch []struct{ Lines []string }
	}
	json.Unmarshal(raw, &r)
	var all []string
	for _, h := range r.StructuredPatch {
		all = append(all, h.Lines...)
	}
	return changed(all)
}

// Question dialog: the session wrote the question and the options; only the answer is the user's.
func ccAnswers(l ccLine) (evs []Event) {
	var r struct {
		Answers     map[string]any
		Annotations map[string]struct{ Notes string } // what they wrote beside the option they picked
	}
	if json.Unmarshal(l.ToolUseResult, &r) != nil || len(r.Answers) == 0 {
		return nil
	}
	for _, e := range inquiries(Event{ID: l.UUID, At: l.Timestamp}, l.ToolUseResult) {
		q, _, _ := strings.Cut(e.Ask, "\x1f")
		if a, ok := r.Answers[q]; ok {
			e.Kind, e.Text = "answer", strings.TrimSpace(fmt.Sprint(a)+"\n"+r.Annotations[q].Notes)
			evs = append(evs, e)
		}
	}
	return evs
}

// ccSource is a session that another one comes from, and how: fork, compact, clear, launch.
type ccSource struct{ ID, Via, Started string }

type ccPlace struct {
	fork  string // last fork named in a derived-from row
	start int64  // first byte after the copy
	next  int64
	from  []ccSource
}

var ccPlaces sync.Map // record -> how far it was searched, and what was found: all of a long one takes seconds

// ccSources is what the host has written down about where a session comes from. It writes all of it again when there is
// more, and a copy of another session begins with the rows of that one: the last row counts.
func ccSources(path string) []ccSource {
	v, _ := ccPlaces.Load(path)
	p, _ := v.(ccPlace)
	at := p.next
	p.next, _ = eachLine(path, p.next, func(b []byte) {
		at += int64(len(b))
		var l struct {
			Type     string
			Sessions []ccSource
		}
		if bytes.Contains(b, []byte(`derived-from`)) && json.Unmarshal(b, &l) == nil && l.Type == "derived-from" {
			p.from = l.Sessions
			for _, source := range slices.Backward(l.Sessions) {
				if source.Via == "fork" {
					if p.fork != source.ID {
						p.fork, p.start = source.ID, at
					}
					break
				}
			}
		}
	})
	ccPlaces.Store(path, p)
	return p.from
}

// ccOwn is where a record that begins with a copy of another one goes on by itself, once ccSources has been through it.
func ccOwn(path string) int64 {
	v, _ := ccPlaces.Load(path)
	p, _ := v.(ccPlace)
	return p.start
}

// cleared are the conversations that the user has put away to begin afresh. One that was copied into this one, or that
// launched it, goes on in here, whatever became of it.
func cleared(from []ccSource) (ids []string) {
	for _, s := range from {
		if s.Via == "clear" && !slices.ContainsFunc(from, func(x ccSource) bool { return x.ID == s.ID && (x.Via == "fork" || x.Via == "launch") }) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// originClaude tells the earlier records of the same conversation, oldest first, and the session that launched this one.
// That is one of them when it has handed its work on with a copy of itself.
// A conversation the user cleared is not joined, nor what that one had come from: they wanted a fresh start.
func originClaude(path string, _ []Event) (earlier []string, parent string) {
	me, from := strings.TrimSuffix(filepath.Base(path), ".jsonl"), ccSources(path)
	gone := cleared(from)
	for _, s := range from {
		f := claudeTranscript(path, s.ID)
		switch {
		case slices.Contains(gone, s.ID):
			earlier = nil
		case f == "" || s.ID == me:
		case s.Via == "fork" || s.Via == "compact":
			if !slices.Contains(earlier, f) {
				earlier = append(earlier, f)
			}
		case (s.Via == "launch" || s.Via == "subprocess") && s.Started == me:
			if n := len(earlier); parent == "" || n > 0 && f == earlier[n-1] { // the nearest is not always the first
				parent = f
			}
		}
	}
	return earlier, parent
}

// ccTitle is what the app's own list calls a session: what the user has named it, or else the app. It is written down again
// and again, so it stands near the end.
func ccTitle(s State) string {
	var t struct{ CustomTitle, AITitle string }
	eachLine(s.Record, nearEnd(s.Record)-1, func(b []byte) { // not without the first row of a short one
		if bytes.Contains(b, []byte(`Title":`)) {
			json.Unmarshal(b, &t)
		}
	})
	return firstOf(t.CustomTitle, t.AITitle)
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

func ccRecords() []string {
	files, _ := filepath.Glob(filepath.Join(claudeHome(), "projects", "*", "*.jsonl"))
	return files
}

// ccModel is the model that a session runs on, by the end of its record. The name in a request is one that the service takes. Older
// versions of the host write down the answers only.
func ccModel(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	var asked, answered string
	eachLine(path, max(0, st.Size()-1<<20), func(b []byte) { // arbitrary: as far back as any request is likely to be
		var r struct {
			IsSidechain     bool // a helper's
			Params, Message struct{ Model string }
		}
		if bytes.Contains(b, []byte(`"model":"`)) && json.Unmarshal(b, &r) == nil && !r.IsSidechain && r.Message.Model != "<synthetic>" { // the host's own words
			asked, answered = firstOf(r.Params.Model, asked), firstOf(r.Message.Model, answered)
		}
	})
	return firstOf(asked, answered)
}

const highest = 5 // arbitrary: so many sessions above one are looked at

type reader func(path string, from int64) ([]Event, int64, error)

// readHere reads only this session, including earlier files from compaction.
// The project tree can use the full lineage. It cannot assign this job.
func readHere(h host, path string, replies ...*string) ([]Event, error) {
	current := func(file string, _ int64) ([]Event, int64, error) {
		return h.read(file, ccOwn(file))
	}
	previous := func(file string, evs []Event) ([]string, string) {
		earlier, _ := h.origin(file, evs)
		if len(earlier) == 0 {
			return nil, ""
		}
		var compact []string
		for _, source := range ccSources(file) {
			switch source.Via {
			case "fork":
				compact = nil
			case "compact":
				part := claudeTranscript(file, source.ID)
				if slices.Contains(earlier, part) {
					ccSources(part)
					compact = append(compact, part)
				}
			}
		}
		return compact, ""
	}
	evs, _, err := lineage(current, previous, path, highest, replies...)
	return evs, err
}

// readWhole returns every event of a conversation, earlier records of it first.
// parent holds the events of the session that launched it, if any, and before these what the user said to those
// that launched that one: work gets handed on from session to session, and they say a thing once.
func readWhole(from reader, origin func(string, []Event) ([]string, string), path string) (evs, parent []Event, err error) {
	return lineage(from, origin, path, highest)
}

func lineage(from reader, origin func(string, []Event) ([]string, string), path string, high int, replies ...*string) (evs, parent []Event, err error) {
	read := func(path string, at int64) ([]Event, int64, error) {
		evs, next, err := from(path, at)
		if high < highest { // of those above only what was said counts, to them and by them
			evs = slices.DeleteFunc(evs, func(e Event) bool { return !e.arrived() && e.Kind != "goal" })
		}
		hide(evs, replies...)
		sameEnds(evs)
		return evs, next, err
	}
	earlier, up := origin(path, nil)
	var both sync.WaitGroup
	if up != "" && high > 0 && !slices.Contains(earlier, up) {
		both.Add(1)
		go func() { // the one above may be as long as this one
			defer both.Done()
			var above []Event
			parent, above, _ = lineage(from, origin, up, high-1)
			parent = append(slices.DeleteFunc(above, func(e Event) bool { return !e.human() }), parent...)
		}()
	}
	evs, _, err = read(path, 0)
	if both.Wait(); err != nil {
		return nil, nil, err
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
		if f == up { // this record has a copy of it. What is not in that was said and done there since
			parent = es
		}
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
	return all, slices.DeleteFunc(parent, func(e Event) bool { return seen[key{e.ID, e.Kind, e.Text, e.Ask}] }), nil
}
