package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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

	Active   time.Time   // last tool call
	Began    time.Time   // the user last spoke, or something else got it going again
	Acted    time.Time   // last change or dispatch by the session itself
	Used     time.Time   // last use of any tool, also of one that only looks
	Stood    time.Time   // latest turn or tool activity at the preceding stop
	Ended    time.Time   // when it stopped; zero while it works
	Waits    bool        // it stopped to wait for its helpers
	Open     []string    // commands that were still going when it stopped
	Cut      bool        // the user pressed stop
	Said     []Words     // the last things they typed, as they typed them; a dialog counts
	Read     int64       // how far the record was searched for what no hook tells about
	Beat     time.Time   // the thinker is alive
	Looked   time.Time   // the outsider last had its say
	Saw      time.Time   // it last looked at what the session does, and not only at what had come in
	Done     bool        // it let the session go when that had stopped, and it has not gone on since with what was open
	Lacks    []Demand    // what was not there when it did: they had told it to stop, or it cannot get on without them
	Reviewed string      `json:",omitempty"` // evidence considered at the last stop
	Feedback []string    `json:",omitempty"` // instructions and omissions already returned for correction
	Separate []time.Time `json:",omitempty"` // messages for a different job, kept in Said but not sent to helpers

	Mail []Letter // what other sessions have written to it while it was at work, until the host brings that too
	News []News   // arrived and not thought about yet
	Seq  int      // number of the last one

	Brief  Brief                // in force
	N      int                  // its number; every new brief gets the next one
	Given  int                  // number of the last one handed to the session
	Put    bool                 // it has been asked to tell them how it understands the job
	Quiet  bool                 // it came of a letter or a report and stops nothing: it goes beside the next action, which is not refused for it
	Unread bool                 // it was handed something while it was still writing out other actions
	At     time.Time            // when that was
	Mark   int64                // how far the record went then
	Told   map[string]time.Time // when each helper last got what they said
	Woken  int                  // times it was sent back since anybody gave it work, or it was found to be fine
	Woke   time.Time            // the last time
	Waited time.Time            // when it was last sent back to wait for its helpers
	Hung   map[string]time.Time // when it was told what nobody else tells it: that a helper or a session it launched is silent, by the file; "timer", "report": that it has to see to one; "idle": that it stands still, since somebody last gave it work; "call": when the user was told that it waits for them, since they last spoke
	Rang   time.Time            // when the timer last got it going that is there for those it launched
	Busy   time.Duration        // how long it has been at work since somebody last looked at what it does
	List   list                 // its own task list
	Past   []string             // what came of the last looks, one line each: the outsider has no memory of its own
	Hands  []string             // what it had in hand at the last looks that found all of it to be part of the job

	Nodes []string  // tree nodes it works on, the latest last
	Maps  []string  // the projects whose map it was given since its memory was last cut down
	Grew  time.Time // up to when its results are on the tree
	Grows time.Time // since when somebody is putting them there
	Left  []string  // what others have put on its nodes and it has not read yet
	Fails int       // calls to the outsider that failed in a row
	Why   string    // why the last one failed
	Lines []string  // for the user, from hooks that cannot show anything

	Shown map[string]int `json:"ShownAt"` // what it was given since its memory was last cut down: nodes, with the number of entries each had, and sums of lines from briefs; older versions have a list under Shown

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

// tells puts the brief in force into a text for the session, without what that has read since its memory was last cut down. When the brief
// does not get into the text whole, or the host may cut what is longer than room bytes, nothing of it counts as read.
func (s *State) tells(all bool, room int, put func(brief string) string) string {
	read := maps.Clone(s.Shown)
	if read == nil {
		read = map[string]int{}
	}
	brief := s.Brief.text(read, all)
	text := put(brief)
	if strings.Contains(text, brief) && len(text) <= room {
		s.Shown = read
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
	t := readTree(root)
	if len(t) == 0 {
		return ""
	}
	s.Root = root
	return "\n# The project you are at work on\n" + t.overview(append(others(*s), *s), 3000) // arbitrary
}

// recall adds what they had said before anybody listened: the program may have come in when the work was half done.
func (s *State) recall(evs []Event) {
	var old []Words
	for _, e := range evs {
		if !e.human() || e.Text == "" || time.Since(e.At) >= saidAge || len(s.Said) > 0 && !e.At.Before(s.Said[0].At) {
			continue
		}
		w := Words{e.At, typed(e.Text)}
		if e.Kind != "user" {
			w.Text = e.reply()
		}
		if !slices.ContainsFunc(s.Said, func(x Words) bool { return x.Text == w.Text }) {
			old = append(old, w)
		}
	}
	s.Said = append(old, s.Said...)
	s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
}

// brought notes that the host itself has now brought these letters. had are those that it has read here before, all says that there was
// nothing else among them.
func (s *State) brought(list []string) (had []Letter, all bool) {
	for _, l := range list {
		i := slices.IndexFunc(s.Mail, func(m Letter) bool { return squeeze(m.Text) == l })
		if i < 0 {
			continue
		}
		if s.Mail[i].Read {
			had = append(had, s.Mail[i])
		}
		s.Mail = slices.Delete(s.Mail, i, i+1)
	}
	return had, len(had) == len(list)
}

// speaks notes what the user has said.
func (s *State) speaks(text, said string) {
	// Leave older unread updates available to each helper.
	if s.Brief.Switch != "" && len(s.Said) > 0 {
		s.Separate = append(s.Separate, s.Said[len(s.Said)-1].At)
		s.Separate = s.Separate[max(0, len(s.Separate)-saidKeep):]
	}
	// Expire advice before the next review. The original goal and the
	// verified project links in Nodes outlive the advice.
	s.Given, s.Unread, s.Quiet = s.N, false, false
	s.Past, s.Hands = nil, nil
	s.Brief = Brief{Goal: s.Brief.Goal}
	if g := s.Brief.Goal; g != nil {
		g.Tell, g.Over = "", ""
		s.Brief.Want = g.Job
	}
	s.Began, s.Done = time.Now(), false
	delete(s.Hung, "call")
	s.news("user", text)
	s.Said = append(s.Said, Words{s.Began, said})
	s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
}

// answers notes what they said to a question. When they let it pass there is nothing to note.
func (s *State) answers(e Event) {
	if (e.Kind == "answer" || e.Kind == "reject") && e.Text != "" {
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
		delete(s.Hung, "idle")
	}
}

func (s *State) acts() {
	s.Acted = time.Now()
	// It goes on. What was all there was what they had wanted before; and with something missing or still running it was let go, not done.
	s.Done = s.Done && !s.fresh() && len(s.Lacks) == 0 && len(s.Open) == 0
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

// The host can record a queued message late. Compare the words kept from
// the hook, including the end where the request may follow a long paste.
func (s *State) heard(e Event) bool {
	if e.Kind == "user" {
		text := squeeze(typed(e.Text))
		return slices.ContainsFunc(s.Said, func(w Words) bool { return squeeze(w.Text) == text })
	}
	// One dialog can bring several answers, often with the same wording.
	return slices.ContainsFunc(s.Said, func(w Words) bool {
		return w.At.Sub(e.At).Abs() < 10*time.Second && w.Text == veil(e.reply())
	})
}

// gaveUp notes that nobody could think about what is new. The session goes on without, and it is tried again
// later. The user is told once, not every minute.
func (s *State) gaveUp(why string) {
	if s.Fails++; s.Fails == 1 {
		s.Why = why
	}
	s.Looked, s.Busy = time.Now(), lookEvery-min(lookEvery, againAfter<<min(s.Fails-1, 8))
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

func (s State) updates(agent string) (news string) {
	last := s.Told[agent]
	for _, w := range s.Said {
		if !last.IsZero() && w.At.After(last) && !slices.ContainsFunc(s.Separate, w.At.Equal) {
			news += "> " + w.Text + "\n"
		}
	}
	return news
}

func (s *State) hung(told map[string]time.Time) {
	if s.Hung == nil {
		s.Hung = map[string]time.Time{}
	}
	maps.Copy(s.Hung, told)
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
		err = s.parse(b)
		if s.Host, s.ID = host, id; err != nil {
			note(s.name() + ": what was written down about it makes no sense and is begun afresh: " + err.Error())
		}
		f(&s)
		if b, err = json.Marshal(s); err != nil {
			return err
		}
		b = fmt.Appendf(nil, "{\"Sum\":%q,%s\n", sum(b[1:]), b[1:])
		return put(fh, b)
	})
	return s, err
}

var put = func(fh *os.File, b []byte) error {
	if _, err := fh.WriteAt(b, 0); err != nil {
		return err
	}
	return fh.Truncate(int64(len(b)))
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
// above is not in it, all of that record is read. A conversation that they cleared is over. One without a record the app has opened by
// itself, to suggest what they may type next, and nobody typed what stands in there: older versions wrote it down as theirs.
func (s State) around(evs []Event) (lines []string) {
	type words struct {
		Words
		in State
	}
	var all []words
	var gone []string
	if s.Host != codex.name { // nobody clears a conversation there, and to look for that takes going through all of the record
		gone = cleared(ccSources(s.Record))
	}
	for _, c := range recent() {
		if c.ID == s.ID || c.Record == "" || s.Up != "" && c.Record == s.Up || slices.Contains(gone, c.ID) || !(c.Root != "" && samePath(c.Root, s.Root) || s.Up != "" && c.Up == s.Up ||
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
		if busy := c.leads(all); busy > 0 && !at.IsZero() {
			how += "; still at work under it: " + plural(busy, "session")
		}
		if lines = append(lines, how); len(lines) == 12 { // arbitrary
			break
		}
	}
	return lines, quiet
}

// leads counts the sessions at work that it has launched.
func (s State) leads(all []State) (n int) {
	for _, c := range all {
		if s.launched(c) && c.works() && time.Since(c.Active) < hangs {
			n++
		}
	}
	return n
}

// sentOut are the sessions that it launched and has to hear of, whoever has spoken there last: they may say one sentence and go.
func (s State) sentOut() []State {
	return slices.DeleteFunc(family(), func(c State) bool {
		return !s.launched(c) || time.Since(c.Active) > saidAge
	})
}

// unheard is what nobody has told a session of those it launched: that one has stopped, broke off or shows no sign any more, each time
// once. Whoever has just stopped may still be heard of by itself. wrote says when each last wrote to it, busy how many are fine.
// The computer was last asleep from off to on: whoever fell silent then has time until the next look.
func (s State) unheard(kids []State, wrote map[string]time.Time, off, on time.Time) (news []string, told map[string]time.Time, busy int) {
	told = map[string]time.Time{}
	for _, k := range kids {
		k = readState(statePath(k.Host, k.ID))
		// At work, or the user may still be answering it. In 60 days of real records they began 122 turns in sessions launched by others that
		// ended without a word to those. 46 were left alone for longer than this, and to 8 of them they came back within half an hour.
		if time.Since(k.Active) < hangs {
			busy++
			continue
		}
		if k.Cut { // that is up to the user
			continue
		}
		quiet, how := k.stands(3) // arbitrary
		switch {
		case quiet.IsZero(), k.works() && quiet.After(off) && time.Since(on) < hangs:
			busy++
		case !quiet.After(s.Hung[k.Record]), !k.works() && wrote[k.ID].After(k.Began):
		case !k.works() && (len(k.Open) > 0 || k.leads(recent()) > 0): // what it waits for gets it going again
			busy++
		default:
			news, told[k.Record] = append(news, how), time.Now()
		}
	}
	return news, told, busy
}

// above tells how the session that launched it is doing, with all that is not there yet: this one may have to go on for it.
// And which others that one has launched and that are not done: somebody may have been at the same piece of work before it,
// or be at it now. Work is handed on from one session to the next, so this goes up as far as the ones above have stopped: what
// they have launched has nobody else to look after it. quiet is when one of those last stopped.
func (s State) above() (lines []string, quiet time.Time) {
	all, more := family(), 0
	for of, up := s, "The one that launched it: "; of.Up != "" && len(lines) < 60; up = "The one before that: " { // two may name each other
		var over State
		for _, c := range all {
			if c.launched(of) && c.ID != of.ID && c.ID != s.ID {
				over = c
			}
		}
		at := time.Time{}
		if over.ID != "" {
			over.Record = of.Up // the host may have put it away since
			stopped, how := over.stands(owedMax)
			at, lines = stopped, append(lines, up+how)
		}
		for _, c := range all {
			if c.ID == s.ID || c.ID == of.ID || c.Up == "" || !samePath(c.Up, of.Up) || c.Done && len(c.Lacks) == 0 {
				continue
			}
			ended, how := c.stands(3) // arbitrary
			if !at.IsZero() && ended.After(quiet) {
				quiet = ended
			}
			if len(lines) >= 12 { // arbitrary
				more++
				continue
			}
			lines = append(lines, "Launched by that one too: "+how)
		}
		if at.IsZero() {
			break
		}
		of = over
	}
	if more > 0 {
		lines = append(lines, "and "+plural(more, "session")+" more, launched by those")
	}
	return lines, quiet
}

// elsewhereFile is where the user says which sessions may be looked at by a model of another house: the id of a session or a folder, one on
// each line. Nobody else writes it. While it is not there nothing goes to another house.
func elsewhereFile() string { return filepath.Join(filepath.Dir(liveDir()), "ask-claude.txt") }

// named says whether they have named this session there, or one above it: whoever is launched for a job belongs to it. An app may give
// one and the same session another folder each day, so it is mostly the id that holds.
func (s State) named() bool {
	list := listed(elsewhereFile())
	if list == nil {
		return false
	}
	all := family()
	for range len(all) + 1 { // two may name each other
		for _, l := range list {
			in, err := filepath.Rel(pathKey(l), pathKey(s.Dir))
			if l == s.ID || filepath.IsAbs(l) && err == nil && filepath.IsLocal(in) {
				return true
			}
		}
		up := slices.IndexFunc(all, func(c State) bool { return c.launched(s) && c.ID != s.ID })
		if up < 0 {
			break
		}
		s = all[up]
	}
	return false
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

// inherit deliberately leaves a new session's brief alone. A new session has one goal of its own.
// Results that belong across sessions come from the project tree and its quoted user words.
func (s *State) inherit(_ []string, _ string) {}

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
	case time.Since(s.Active) > hangs && time.Since(s.Active) < callMax && hosts[s.Host].inCall(s.Record, from):
		how = "at work, waiting for a call to come back for " + span(time.Since(s.Active))
	case time.Since(s.Active) > hangs:
		quiet, how = s.Active.Add(hangs), "no sign of it for "+span(time.Since(s.Active))+", and it has not said that it stopped"
	default:
		how = "at work"
	}
	if how = s.name() + " (" + about + "): " + how; did.Kind != "" {
		how += "; its last step: " + did.Kind + " " + short(veil(did.title()), 100, 40)
	}
	open, still := s.Brief.open(), "; not there yet: "
	if s.Done {
		open, still = s.Lacks, "; let go when it stopped, with this not seen to be there: "
	}
	if s.Done && len(open) == 0 {
		how += "; nothing missing when it stopped"
	} else if len(open) > 0 {
		how += still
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

// pathKey is the same for all ways to write a path. On Linux a capital makes another folder.
func pathKey(p string) string {
	if p = filepath.Clean(p); runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}

func samePath(a, b string) bool { return pathKey(a) == pathKey(b) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// projectRoot is the nearest folder upwards that has .agent-hub, otherwise the root of the git repository.
// A linked git worktree counts as the main one, so that every copy shares one tree. The search ends at
// the home folder: the .agent-hub in there is the program's own.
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
	return repo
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
