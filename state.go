package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// The program's own state lives in ~/.agent-hub/live, one file per session. Nobody reads it by hand
// and it never goes into the project.
func liveDir() string {
	h := os.Getenv("AGENT_HUB_HOME")
	if h == "" {
		u, _ := os.UserHomeDir()
		h = filepath.Join(u, ".agent-hub")
	}
	return filepath.Join(h, "live")
}

// hold opens a file and is the only one to change it until f is done. Several hook processes and several sessions change the
// same files at once. The system keeps the lock, and lets go of it when a process dies. Whoever only reads does not wait.
func hold(path string, f func(*os.File) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var fh *os.File
	defer func() { fh.Close() }()
	if err := patient(patience, func() (err error) {
		if fh == nil {
			if fh, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600); err != nil {
				return err
			}
		}
		if err = tryLock(fh); err != nil {
			err = &os.PathError{Op: "lock", Path: path, Err: err}
		}
		return err
	}); err != nil {
		return err
	}
	return f(fh)
}

// locked is for files that get replaced, which cannot be locked themselves: the lock is on an empty one beside them.
func locked(lock string, f func() error) error {
	return hold(lock, func(*os.File) error { return f() })
}

var patience = 5 * time.Second // arbitrary

// patient tries again for a moment. On Windows a file that somebody is reading cannot be replaced, and one
// that is being replaced cannot be read.
func patient(limit time.Duration, f func() error) (err error) {
	for end := time.Now().Add(limit); ; time.Sleep(5 * time.Millisecond) {
		if err = f(); err == nil || os.IsNotExist(err) || time.Now().After(end) {
			return err
		}
	}
}

// slurp reads a file of ours. No file is an empty one. One that cannot be read now is an error: whoever took
// that for an empty one would write over what is in it.
func slurp(path string) (b []byte, err error) {
	err = patient(patience, func() (err error) { b, err = os.ReadFile(path); return err })
	if os.IsNotExist(err) {
		return nil, nil
	}
	return b, err
}

// Write aside, then rename: another process sees the old file or the new one, never half of one.
func replaceFile(path string, b []byte) error {
	tmp, mode := fmt.Sprintf("%s.%d.tmp", path, os.Getpid()), os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	if mode&0o200 == 0 {
		return fmt.Errorf("%s is read-only", path)
	}
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	if err := patient(patience, func() error { return os.Rename(tmp, path) }); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// State is where one session stands: what the hooks saw and what the outsider made of it. Hooks and
// the thinker talk through it and through nothing else. Other sessions learn from it what this one does.
type State struct {
	Host, ID string // claude or codex; the host's session id
	Dir      string // where it was opened
	Root     string // the project this session works on
	Record   string // raw session record
	Up       string // that of the session which launched this one
	Model    string
	Exe      string // the host program, to call the outsider with

	Active time.Time // last tool call
	Began  time.Time // the user last spoke, or something else got it going again
	Acted  time.Time // last change or dispatch by the session itself
	Ended  time.Time // when it stopped; zero while it works
	Waits  bool      // it stopped to wait for its helpers
	Open   []string  // commands that were still going when it stopped
	Cut    bool      // the user pressed stop
	Said   []Words   // the last things they typed, as they typed them; a dialog counts
	Read   int64     // how far the record was searched for what no hook tells about
	Beat   time.Time // the thinker is alive
	Looked time.Time // the outsider last had its say
	Saw    time.Time // it last looked at what the session does, and not only at what had come in
	Done   bool      // it found nothing missing when the session stopped, and nobody has wanted anything else since

	News []News // arrived and not thought about yet
	Seq  int    // number of the last one

	Brief  Brief                // in force
	N      int                  // its number; every new brief gets the next one
	Given  int                  // number of the last one handed to the session
	Unread bool                 // it was handed something while it was still writing out other actions
	At     time.Time            // when that was
	Mark   int64                // how far the record went then
	Told   map[string]time.Time // when each helper last got what they said
	Woken  int                  // times it was sent back since anybody gave it work, or it was found to be fine
	Woke   time.Time            // the last time
	Waited time.Time            // when it was last sent back to wait for its helpers
	Hung   map[string]time.Time // when it was told that a helper writes nothing any more
	Asked  time.Time            // when a question to the user was last held back
	Kept   int                  // how often that was, since they last spoke
	Busy   time.Duration        // how long it has been at work since somebody last looked at what it does
	List   list                 // its own task list
	Past   []string             // what came of the last looks, one line each: the outsider has no memory of its own

	Nodes []string  // tree nodes it works on, the latest last
	Maps  []string  // the projects whose map it was given since its memory was last cut down
	Grew  time.Time // up to when its results are on the tree
	Grows time.Time // since when somebody is putting them there
	Left  []string  // what others have put on its nodes and it has not read yet
	Fails int       // calls to the outsider that failed in a row
	Why   string    // why the last one failed
	Lines []string  // for the user, from hooks that cannot show anything

	Shown map[string]int `json:"ShownAt"` // nodes it was given since its memory was last cut down, with the number of entries each had; older versions have a list under Shown

	died string // the error that its last turn ended with, when it has been silent since; others fills it in
}

type Words struct {
	At   time.Time
	Text string
}

// News is anything that makes the outsider think again.
type News struct {
	N    int
	At   time.Time
	Kind string // user other timer stop ask
	Text string
	From string // set when the record does not show it: who left the note
}

// The signature the program puts on everything this session writes. It is the end of the id: Codex ids
// begin with the time, so sessions opened within a minute of each other begin alike.
func (s State) name() string { return s.Host + "/" + s.ID[max(0, len(s.ID)-8):] }

// on notes that it works on a node.
func (s *State) on(id string) {
	s.Nodes = append(slices.DeleteFunc(s.Nodes, func(x string) bool { return x == id }), id)
	s.Nodes = s.Nodes[max(0, len(s.Nodes)-5):] // arbitrary
}

// known is what the map says about the parts the brief is about: what was tried there, who is at it and what
// somebody left for whoever comes next. A session gets each part once, and one that there is no room for the next time.
func (s *State) known(room int) (text string) {
	t, all := readTree(s.Root), others(*s)
	for _, id := range s.Brief.Parts {
		n, key := t[canon(id)], s.Root+" "+canon(id)               // projects number their nodes alike
		if _, has := s.Shown[key]; n == nil || has || room < 600 { // arbitrary: less of a part says nothing
			continue
		}
		if text == "" {
			text = "\nFrom the project's map:\n"
			room -= len(text)
		}
		c := t.card(id, all, min(cardMax, room)) + "\n"
		if room -= len([]rune(c)); s.Shown == nil {
			s.Shown = map[string]int{}
		}
		text, s.Shown[key] = text+c, len(n.Log)
	}
	return text
}

// since is what others have found out about the nodes that it was given, after that. Notes and what the user writes get to it anyway.
func (s *State) since(t Tree) (list []string) {
	for _, id := range s.Nodes {
		n, key := t[id], s.Root+" "+id
		if had, has := s.Shown[key]; has && n != nil {
			for _, e := range n.Log[min(had, len(n.Log)):] {
				if e.Kind == "edit" && n.Now != "" {
					e.Text += "; now: " + n.Now
				}
				if e.Kind != "" && e.Kind != "note" && e.By != "user" && e.By != s.name() {
					list = append(list, id+", from "+e.By+": "+e.Text)
				}
			}
			s.Shown[key] = len(n.Log)
		}
	}
	return list
}

// turnsTo gives it the map of a project that it turns to, once. It may have been opened somewhere else.
func (s *State) turnsTo(root string) string {
	if root == "" || !canHost(root) || slices.ContainsFunc(s.Maps, func(m string) bool { return samePath(m, root) }) {
		return ""
	}
	s.Maps = append(s.Maps, root)
	t, rules := readTree(root), s.rules(root)
	if len(t) == 0 {
		return rules
	}
	s.Root = root
	title := firstOf(rules, "\n# The project\n")
	return title + t.overview(append(others(*s), *s), 3000-len([]rune(title))) // arbitrary
}

// rules is the title over a project that has rules of its own, for a session that was opened somewhere else: no host has read
// them out to it.
func (s State) rules(root string) string {
	own := slices.DeleteFunc([]string{"AGENTS.md", "CLAUDE.md"}, func(f string) bool { return !exists(filepath.Join(root, f)) })
	if len(own) == 0 || samePath(firstOf(projectRoot(s.Dir), s.Dir), root) {
		return ""
	}
	return "\n# " + root + ": read its " + strings.Join(own, " and ") + " first\n"
}

// recall adds what they had said before anybody listened: the program may have come in when the work was half done.
func (s *State) recall(evs []Event) {
	var old []Words
	for _, e := range evs {
		w := Words{e.At, typed(e.Text)}
		if e.Kind != "user" {
			w.Text = e.reply()
		}
		if e.human() && e.Text != "" && time.Since(e.At) < saidAge && (len(s.Said) == 0 || e.At.Before(s.Said[0].At)) &&
			!slices.ContainsFunc(s.Said, func(x Words) bool { return x.Text == w.Text }) {
			old = append(old, w)
		}
	}
	s.Said = append(old, s.Said...)
	s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
}

// speaks notes what the user has said.
func (s *State) speaks(text, said string) {
	s.Began, s.Kept = time.Now(), 0
	s.news("user", text)
	s.Said = append(s.Said, Words{s.Began, said})
	s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
}

// answers notes what they said to a question. When they let it pass there is nothing to note.
func (s *State) answers(e Event) {
	if e.Text != "" {
		s.speaks(veil(e.Text), veil(e.reply()))
	}
}

func (s State) works() bool { return s.Ended.IsZero() || s.Waits }

// turn notes that something has reached the session. An order is what somebody gives it to do: the user,
// another session, a timer.
func (s *State) turn(order bool) {
	if s.Began.IsZero() || !s.Ended.IsZero() {
		s.Began = time.Now()
	}
	if s.Ended, s.Waits = (time.Time{}), false; order {
		s.Cut = false
	}
}

func (s *State) acts() {
	s.Acted = time.Now()
	s.Done = s.Done && !s.fresh() // what was all there was what they had wanted before
}

// fresh tells whether the user has spoken in this turn.
func (s State) fresh() bool { return len(s.Said) > 0 && !s.Said[len(s.Said)-1].At.Before(s.Began) }

// due notes that it has been at it for long and nobody has looked at what it does. Neither what comes in nor a stop puts that off:
// who leads many helpers gets a report every few minutes, and says a word and stops.
func (s *State) due() {
	if s.Busy > lookEvery && len(s.News) == 0 {
		s.news("timer", "")
	}
}

// heard says whether a message in the record is one that a hook has told about. The host may write down more or
// less than the hook got to see, and one that had to wait in line it writes down later.
func (s *State) heard(e Event) bool {
	start := func(t string) string { return head(squeeze(typed(t)), 300) }
	return slices.ContainsFunc(s.Said, func(w Words) bool {
		near := w.At.Sub(e.At).Abs() < 10*time.Second // arbitrary
		if e.Kind != "user" {                         // one dialog can bring several answers, and no hook tells about most of them
			return near && w.Text == veil(e.reply())
		}
		return near || start(w.Text) == start(e.Text)
	})
}

// gaveUp notes that nobody could think about what is new. The session goes on without, and it is tried again
// later. The user is told once, not every minute.
func (s *State) gaveUp(why string) {
	if s.Fails++; s.Fails == 1 {
		s.Why = why
	}
	s.Looked, s.Busy = time.Now(), lookEvery-min(lookEvery, againAfter<<min(s.Fails-1, 8))
	if s.waiting("user") { // so nobody can say yet that it is done, or that it was sent back for this
		s.Done, s.Woken = false, 0
	}
}

// handed notes that the session was given something to read.
func (s *State) handed() { s.Unread, s.At, s.Mark = true, time.Now(), s.Read }

func (s State) unread(h host) bool {
	return s.Unread && time.Since(s.At) < batchMax && (h.delivered == nil || !h.delivered(s.Record, s.Mark))
}

// told notes that a helper has everything the user has said so far.
func (s *State) told(agent string) {
	if s.Told == nil {
		s.Told = map[string]time.Time{}
	}
	s.Told[agent] = time.Now()
}

func (s *State) woken() {
	now := time.Now()
	s.Woken, s.Woke, s.Began, s.Ended, s.Waits = s.Woken+1, now, now, time.Time{}, false
}

// left is what others have written for it on the map and it has not read yet.
func (s *State) left() (text string) {
	if len(s.Left) > 0 {
		text = "\nLeft for you on the project's map (`agent-hub note <id> <text>` answers it):\n> " + strings.Join(s.Left, "\n> ") + "\n"
	}
	s.Left = nil
	return text
}

func (s State) waiting(kinds ...string) bool { return s.waitingUpTo(s.Seq, kinds...) }

// waitingUpTo leaves out what came after number n.
func (s State) waitingUpTo(n int, kinds ...string) bool {
	return slices.ContainsFunc(s.News, func(x News) bool { return x.N <= n && slices.Contains(kinds, x.Kind) })
}

func (s *State) news(kind, text string) int {
	s.Seq++
	s.News = append(s.News, News{N: s.Seq, At: time.Now(), Kind: kind, Text: text})
	return s.Seq
}

func statePath(host, id string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' {
			return r
		}
		return '_'
	}, id)
	return filepath.Join(liveDir(), host+"-"+safe+".json")
}

func readState(path string) (s State) {
	patient(time.Second, func() error { // arbitrary: whoever writes it is done long before
		b, err := os.ReadFile(path)
		if err == nil {
			err = s.parse(b)
		}
		return err
	})
	return s
}

// A state begins with a sum over the rest of it, so that whoever reads it while it is written finds out. It looks like one more
// field: versions from before it, still at work after an update or on the other host, can read the file as well.
var summed = regexp.MustCompile(`^\{"Sum":"([0-9a-f]{8})",`)

func sum(b []byte) string { return fmt.Sprintf("%08x", crc32.ChecksumIEEE(b)) }

func (s *State) parse(b []byte) error {
	b, _, _ = bytes.Cut(b, []byte("\n"))
	if len(b) == 0 {
		return nil // somebody has just made it, or died there
	}
	if m := summed.FindSubmatch(b); m != nil && string(m[1]) != sum(b[len(m[0]):]) {
		return errors.New("half written")
	}
	return json.Unmarshal(b, s)
}

// change reads, edits and writes a state and returns the result. It is written in place. Every new file gets looked at by a
// virus scanner, and one that replaces another waits for all who read that: with twenty helpers at work it took a second,
// and the others gave up waiting. A file that makes no sense counts as none, the record still has everything.
func change(host, id string, f func(*State)) (s State, err error) {
	err = hold(statePath(host, id), func(fh *os.File) error {
		b, err := io.ReadAll(fh)
		if err != nil {
			return err
		}
		s.parse(b)
		s.Host, s.ID = host, id
		f(&s)
		if b, err = json.Marshal(s); err != nil {
			return err
		}
		b = fmt.Appendf(nil, "{\"Sum\":%q,%s\n", sum(b[1:]), b[1:])
		if _, err = fh.WriteAt(b, 0); err != nil {
			return err
		}
		return fh.Truncate(int64(len(b)))
	})
	return s, err
}

const month = 30 * 24 * time.Hour // arbitrary

// recent returns the sessions that were active in the last three days.
func recent() []State { return sessions(saidAge) }

func sessions(age time.Duration) (list []State) {
	fs, _ := filepath.Glob(filepath.Join(liveDir(), "*.json"))
	for _, f := range fs {
		if st, err := os.Stat(f); err != nil || time.Since(st.ModTime()) > age {
			continue
		}
		if s := readState(f); s.ID != "" {
			list = append(list, s)
		}
	}
	return list
}

// others returns those of the same project.
func others(me State) []State {
	list := slices.DeleteFunc(recent(), func(s State) bool { return s.ID == me.ID || s.Root == "" || !samePath(s.Root, me.Root) })
	for i, s := range list {
		if silent := time.Since(s.Active); s.works() && silent > hangs && silent < atWorkMax {
			_, list[i].died = s.errors()
		}
	}
	return list
}

// around is what they typed lately in other sessions that have to do with this one: on the same project, by the
// same launcher, or one that wrote to it. They do not say it again in here. What they typed in the one right
// above is not in it, all of that record is read. A conversation that they cleared is over.
func (s State) around(evs []Event) (lines []string) {
	type words struct {
		Words
		in State
	}
	var all []words
	gone := cleared(ccSources(s.Record))
	for _, c := range recent() {
		if c.ID == s.ID || s.Up != "" && c.Record == s.Up || slices.Contains(gone, c.ID) || !(c.Root != "" && samePath(c.Root, s.Root) || s.Up != "" && c.Up == s.Up ||
			slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == "peer" && e.From == c.ID })) {
			continue
		}
		for _, w := range c.Said {
			if time.Since(w.At) < saidAge {
				all = append(all, words{w, c})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b words) int { return a.At.Compare(b.At) })
	named := map[string]bool{}
	for _, w := range all {
		who := w.in.name()
		if want := w.in.Brief.Want; want != "" && !named[who] {
			named[who] = true
			who += " (" + want + ")"
		}
		lines = append(lines, clock(w.At)+" in "+who+": "+short(w.Text, 250, 50))
	}
	return fit(lines, 3000, 0, 3) // arbitrary
}

func (s State) launched(c State) bool {
	return s.ID != "" && strings.Contains(filepath.Base(c.Up), s.ID)
}

// below tells how the sessions it launched are doing, and when one of them last stopped or went silent. Most
// hosts tell nobody, and a session that has died says nothing itself.
func (s State) below() (lines []string, quiet time.Time) {
	all := family()
	for _, c := range all {
		if !s.launched(c) || time.Since(c.Active) > saidAge && (c.Done || len(c.Brief.open()) == 0) {
			continue
		}
		at, how := c.stands(3) // arbitrary
		if at.After(quiet) {
			quiet = at
		}
		busy := 0
		for _, g := range all {
			if c.launched(g) && g.works() && time.Since(g.Active) < hangs {
				busy++
			}
		}
		if busy > 0 && !at.IsZero() {
			how += "; still at work under it: " + plural(busy, "session")
		}
		if lines = append(lines, how); len(lines) == 12 { // arbitrary
			break
		}
	}
	return lines, quiet
}

// above tells how the session that launched it is doing, with all that is not there yet: this one may have to go on for it.
// And which others that one has launched and that are not done: somebody may have been at the same piece of work before it,
// or be at it now.
func (s State) above() (lines []string) {
	if s.Up == "" {
		return nil
	}
	for _, c := range family() {
		if c.ID == s.ID {
			continue
		}
		if c.launched(s) {
			c.Record = s.Up // the host may have put it away since
			_, how := c.stands(owedMax)
			lines = append([]string{"The one that launched it: " + how}, lines...)
		} else if c.Up != "" && samePath(c.Up, s.Up) && !c.Done && len(lines) < 6 { // arbitrary
			_, how := c.stands(3) // arbitrary
			lines = append(lines, "Launched by that one too: "+how)
		}
	}
	return lines
}

// family is every session that may have launched another or been launched, the last active first.
func family() []State {
	all := sessions(month)
	for i, c := range all {
		if h := hosts[c.Host]; c.Up == "" && c.Looked.IsZero() && h.read != nil { // it may have died before anybody looked
			evs, _, _ := h.read(c.Record, 0)
			_, all[i].Up = h.origin(c.Record, evs)
		}
	}
	slices.SortStableFunc(all, func(a, b State) int { return b.Active.Compare(a.Active) })
	return all
}

// inherit takes over what stood for the sessions before this one: all of it when it goes on where another left
// off, what they had set when another one launched it.
func (s *State) inherit(earlier []string, up string) {
	all := sessions(month)
	from := func(path string) (b Brief) {
		for _, c := range all {
			if c.ID != s.ID && c.N > 0 && strings.Contains(filepath.Base(path), c.ID) {
				b.Owed, b.Holds = c.Brief.open(), slices.DeleteFunc(c.Brief.Holds, func(h Hold) bool { return h.By != "" })
			}
		}
		return b
	}
	before := cxForked(s.Record)
	if len(earlier) > 0 {
		before = earlier[len(earlier)-1]
	}
	b := from(before)
	for _, h := range from(up).Holds {
		if !slices.Contains(b.Holds, h) { // the one before it has launched it, or has them from there too
			b.Holds = append(b.Holds, h)
		}
	}
	s.Brief.Owed, s.Brief.Holds = b.Owed, b.Holds
}

// stands says how a session is doing, seen from outside, with the first few of the things that are not there yet. quiet is
// zero while it is at work.
func (s State) stands(few int) (quiet time.Time, how string) {
	var last, did, broke Event
	about, from := s.Brief.Want, int64(1)
	if st, err := os.Stat(s.Record); err == nil {
		from = max(from, st.Size()-1<<18) // arbitrary
		if st.ModTime().After(s.Active) { // it may think for long, or write
			s.Active = st.ModTime()
		}
	}
	if about == "" { // what it was told stands at the very beginning
		from = 0
	}
	evs, _, _ := hosts[s.Host].read(s.Record, from)
	if about == "" {
		about = "nobody has looked at it yet"
		if t := task(evs); t != nil {
			about += "; it was told: " + short(veil(t.Text), 200, 0)
		}
	}
	for _, e := range evs {
		if e.acts() {
			did = e
		}
		switch {
		case e.Kind == "say":
			last = e
		case e.Kind == "error":
			broke = e
		case e.arrived() || e.acts():
			broke = Event{}
		}
	}
	switch {
	case broke.Text != "":
		quiet, how = broke.At, "its last turn ended with an error "+ago(broke.At)+": "+short(broke.Text, 200, 0)
	case s.Cut:
		quiet, how = s.Ended, "the user stopped it "+ago(s.Ended)
	case s.Waits && time.Since(s.Active) < 2*hangs: // whoever stands by for it shows a sign of life
		how = "waits for its helpers"
	case !s.Ended.IsZero() && !s.Waits:
		quiet, how = s.Ended, "stopped "+ago(s.Ended)
	case time.Since(s.Active) > hangs:
		quiet, how = s.Active.Add(hangs), "no sign of it for "+span(time.Since(s.Active))+", and it has not said that it stopped"
	default:
		how = "at work"
	}
	if how = s.name() + " (" + about + "): " + how; did.Kind != "" {
		how += "; its last step: " + did.Kind + " " + short(veil(did.title()), 100, 40)
	}
	if open := s.Brief.open(); s.Done {
		how += "; nothing missing when it stopped"
	} else if len(open) > 0 {
		how += "; not there yet: "
		for i, d := range open[:min(few, len(open))] {
			how += map[bool]string{true: "", false: "; "}[i == 0] + d.Must
		}
		if n := len(open) - few; n > 0 {
			how += fmt.Sprintf("; and %d more", n)
		}
	}
	if last.Text != "" && !quiet.IsZero() {
		how += `; its last words: "` + short(last.Text, 300, 200) + `"`
	}
	return quiet, how
}

// ponytail: compares case-insensitively everywhere; two Linux projects that differ only in case would merge.
func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// projectRoot is the nearest folder upwards that has .agent-hub, otherwise the root of the git repository.
// Every copy of a repository shares one tree: a linked git worktree counts as the main one, and a clone that has no tree goes
// by that of another clone. The search ends at the home folder: the .agent-hub in there is the program's own.
// ponytail: that tree goes when its folder is deleted. Two clones that each have a tree keep them apart, nobody merges them;
// once one of the two .agent-hub folders is put away, both go by the other.
func projectRoot(dir string) string {
	repo := ""
	for d := filepath.Clean(dir); canHost(d); d = filepath.Dir(d) {
		git := filepath.Join(d, ".git")
		if b, err := os.ReadFile(git); err == nil && repo == "" { // in a worktree .git is a file that names the main copy
			if _, at, ok := strings.Cut(strings.TrimSpace(string(b)), "gitdir: "); ok {
				if i := strings.LastIndex(filepath.ToSlash(at), "/.git/worktrees/"); i > 0 {
					return projectRoot(filepath.FromSlash(at[:i]))
				}
			}
		}
		if repo == "" && exists(git) {
			repo = d
		}
		if exists(filepath.Join(d, ".agent-hub")) {
			return d
		}
	}
	if from := remote(repo); repo != "" && from != "" {
		for _, r := range projects() {
			in := []string{r}
			if !exists(filepath.Join(r, ".git")) { // the other clone lies in there, beside other things
				in, _ = filepath.Glob(filepath.Join(r, "*"))
			}
			if slices.ContainsFunc(in, func(d string) bool { return strings.EqualFold(remote(d), from) }) {
				return r
			}
		}
	}
	return repo
}

// An address is written https://host/path, ssh://host/path or host:path. Who asks, the port and .git at the end do not make
// it another place.
var (
	origin  = regexp.MustCompile(`(?m)^\[remote "origin"\][^\[]*?^\s*url\s*=\s*"?([^"\r\n]+)`)
	address = regexp.MustCompile(`^(?:[^/:]+://(?:[^/]*@)?([^/:]+)(?::\d+)?|(?:[^/:]*@)?([^/:]{2,}):)/*(.+?)(?:\.git)?/*$`)
)

// remote is where the repository in a folder was cloned from, in one spelling. A password can stand in there: this is for
// comparing, and nobody writes it down.
func remote(repo string) string {
	b, _ := os.ReadFile(filepath.Join(repo, ".git", "config"))
	m := origin.FindStringSubmatch(string(b))
	if m == nil {
		return ""
	}
	at := strings.ReplaceAll(strings.TrimSpace(m[1]), `\\`, "/") // git doubles a backslash
	if !address.MatchString(at) && !filepath.IsAbs(at) {
		return "" // ../book.git is another one for every folder
	}
	return address.ReplaceAllString(at, "$1$2/$3")
}

// canHost says whether a tree may be created here on its own. Home, desktop, downloads and temp are
// not projects, nor is the folder the Claude app makes up for a session without one and deletes with it.
func canHost(dir string) bool {
	u, _ := os.UserHomeDir()
	for _, no := range []string{u, filepath.Join(u, "Desktop"), filepath.Join(u, "Documents"), filepath.Join(u, "Downloads"), os.TempDir()} {
		if samePath(dir, no) {
			return false
		}
	}
	return dir != "" && dir != filepath.Dir(dir) && !strings.Contains(filepath.ToSlash(dir), "/scratch-workspaces/")
}
