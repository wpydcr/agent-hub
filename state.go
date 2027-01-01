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

// State is where one session stands. Hooks and the outsider talk through it and through nothing else. Other sessions learn from it
// what this one does.
type State struct {
	Host, ID string // claude or codex; the host's session id
	Dir      string // where it was opened
	Root     string // the project this session works on
	Record   string // raw session record
	Up       string // that of the session which this one comes from
	Boss     string // how that one signs what it writes here
	Model    string
	Exe      string // the host program, to call the outsider with

	Active time.Time // last hook call
	Acted  time.Time // last change or dispatch by the session itself
	Used   time.Time // last use of any tool, also of one that only looks
	Ended  time.Time // when it stopped; zero while it works
	Waits  bool      // it stopped to wait for its helpers
	Cut    bool      // the user pressed stop
	Read   int64     // how far the record was searched for what has been said
	Said   []Words   // the last things they typed, as they typed them; a dialog counts

	// Whether somebody looks hangs on these: see due.
	Word  time.Time // when somebody last gave it work or put it right
	News  time.Time // when anybody last said something to it: they, a helper, another session
	Work  glance    // the last look at it, at work or at a stop
	Stop  glance    // the last one at a stop
	Asked time.Time // when somebody was last asked about a stop, whether or not an answer came
	Heard time.Time // the last look at a stop that letters and reports alone had set off
	Owes  bool      `json:",omitempty"` // it was sent back, and nobody has looked at a stop since

	Gaps    []string `json:",omitempty"` // what was missing each time it was sent back since their word
	Shared  []string `json:",omitempty"` // what it was told since then that others could do
	Offered bool     `json:",omitempty"` // it has been told of a part for a session of its own since they last spoke

	Advice  string    // for its next action
	Tells   string    // the same for the user, in one line
	Advised []string  `json:",omitempty"` // the last few of these
	About   string    // what it is at, by the last look
	Missing string    // what was not there when it stopped
	Unmet   string    // the same, as far as it was let go all the same
	Waited  time.Time // when it was last told to wait for its helpers

	Told  map[string]time.Time // when each helper last got what they said
	Put   bool                 // it has been told how to go about the work
	List  list                 // its own task list
	Nodes []string             // tree nodes it works on, the latest last
	Maps  []string             // the projects whose map it was given since its memory was last cut down
	Grew  time.Time            // up to when its results are on the tree
	Grows time.Time            // since when somebody is putting them there
	Unput bool                 `json:",omitempty"` // whoever did last has failed
	Left  []string             // what others have put on its nodes and it has not read yet
	Fails int                  // looks that failed in a row
	Why   string               // why the last one did
	Lines []string             // for the user, from hooks that cannot show anything

	died string // the error that its last turn ended with, when it has been silent since; others fills it in
}

// glance is a look that got an answer: when it began, and how long the session has been at work since then or since somebody was last asked.
type glance struct {
	At     time.Time
	Worked time.Duration
}

type Words struct {
	At   time.Time
	Text string
}

// The signature the program puts on everything this session writes. It is the end of the id: Codex ids
// begin with the time, so sessions opened within a minute of each other begin alike.
func (s State) name() string { return s.Host + "/" + s.ID[max(0, len(s.ID)-8):] }

// on notes that it works on a node.
func (s *State) on(id string) {
	s.Nodes = append(slices.DeleteFunc(s.Nodes, func(x string) bool { return x == id }), id)
	s.Nodes = s.Nodes[max(0, len(s.Nodes)-5):] // arbitrary
}

// turnsTo gives it the map of a project that it turns to, once. It may have been opened somewhere else.
func (s *State) turnsTo(root string) string {
	if !s.lacksMap(root) {
		return ""
	}
	here := samePath(s.Root, root)
	s.Maps, s.Root = append(s.Maps, root), root
	o := outline(readTree(root), append(others(*s), *s))
	if o != "" {
		o = strings.TrimSpace(o + "\n" + notOnMap(*s))
		if here && s.Acted.After(s.Grew) { // its memory was cut down, and it would look for that on the map
			o += "\nNor is what you did last."
		}
	}
	return o
}

// outline is what a session gets of a map: which parts there are, how they stand and who is at them. The rest it looks up when it needs it.
func outline(t Tree, all []State) string {
	if len(t) == 0 {
		return ""
	}
	for _, n := range t {
		n.Log, n.Now = nil, ""
	}
	return about + "\n\n# The project\n" + t.overview(all, outlineMax)
}

// renew takes down that somebody gave it work or put it right. What was found before that is over: it was about something else.
func (s *State) renew(at time.Time) {
	if at.After(s.News) {
		s.News = at
	}
	if at.After(s.Word) {
		s.Word, s.Work.Worked = at, min(s.Work.Worked, max(0, time.Since(at)))
		s.Advice, s.Tells, s.Missing, s.Unmet, s.Gaps, s.Shared = "", "", "", "", nil, nil
		s.Offered, s.Owes = false, false
		if at.After(s.Ended) { // whoever launched it may give it work again after the user stopped it, and no hook tells of that
			s.Cut = false
		}
	}
}

// due is the one rule for when somebody looks: when there is something new since the last look. New is what anybody said to the session,
// and what it did itself; what the outsider told it is not, or the program would set itself off. At a stop the word of whoever gives it
// work counts at once, as one sentence can change what is wanted. So does a letter or a report, but sessions write to each other every few
// minutes, for days: the looks that nothing but those has set off are a while apart. What it did counts after it has worked for as long: one
// that a timer wakes does a little each time. One that has helpers out has not really stopped, so there it goes by that alone, as at
// work. When it was sent back, the next stop is looked at whoever is out and however little it did, if only it did something: to have
// read is enough, once.
// Nobody is asked twice about one stop. Where no tool was ever used they talk, and they see the answer themselves.
func (s State) due(stopped, out bool) bool {
	last := s.Work
	if stopped && !out {
		last = s.Stop
	}
	did := last.Worked >= lookAfter && (s.Acted.After(last.At) || s.News.After(last.At))
	switch {
	case s.Word.IsZero():
		return false
	case !stopped:
		return did
	case s.Used.IsZero() || s.Asked.After(s.Word) && !s.Asked.Before(s.Ended):
		return false
	}
	return s.Owes && (s.Used.After(last.At) || s.News.After(last.At)) || did ||
		!out && (s.Word.After(last.At) || s.News.After(last.At) && time.Since(s.Heard) >= lookAfter)
}

// takes notes what the record says somebody has said to it.
func (s *State) takes(e Event) {
	if e.human() { // it stood in front of them until then: that was no work
		s.Work.Worked = min(s.Work.Worked, max(0, time.Since(e.At)))
	}
	switch {
	case e.human() && strings.TrimSpace(e.Text) != "", e.Kind == "goal" && e.From == "user" && e.Text != "":
		w := Words{e.At, typed(e.Text)}
		if e.Kind == "answer" || e.Kind == "reject" {
			w.Text = e.reply()
		}
		s.Said = append(s.Said, w)
		s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
		s.renew(e.At)
	case e.Kind == "peer" || e.Kind == "report" || e.Kind == "back":
		if e.From != theApp && e.At.After(s.News) {
			s.News = e.At
		}
		if e.At.After(s.Ended) { // it is at work again, and not every host has a hook that tells of that
			s.Ended, s.Waits = time.Time{}, false
		}
		if e.Kind == "peer" && s.Boss != "" && s.Boss == e.From {
			s.renew(e.At)
		}
	}
}

// typed leaves out what the app has put around their words. What they want often stands below something long that they pasted.
func typed(text string) string {
	return short(firstOf(ccClean(text), text), saidMax*3/4, saidMax/4)
}

// child: another session gives it work. It hands work to helpers and opens no session of its own. That it comes from another one
// is not enough: a copy that the user went on in does too.
func (s State) child() bool { return s.Boss != "" }

func (s State) works() bool { return s.Ended.IsZero() || s.Waits }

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
		if !last.IsZero() && w.At.After(last) {
			news += "> " + w.Text + "\n"
		}
	}
	return news
}

// left is what others have written for it on the map and it has not read yet.
func (s *State) left() (text string) {
	if len(s.Left) > 0 {
		text = "\nLeft for you on the project's map (`agent-hub note <id> <text>` answers it):\n> " + short(strings.Join(s.Left, "\n> "), leftMax*3/4, leftMax/4) + "\n"
	}
	s.Left = nil
	return text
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
			if err = s.parse(b); !errors.Is(err, halfWritten) {
				return nil // the same would be in it the next time
			}
		}
		return err
	})
	return s
}

var halfWritten = errors.New("half written")

// A state begins with a sum over the rest of it, so that whoever reads it while it is written finds out. It looks like one more
// field: versions from before it, still at work after an update or on the other host, can read the file as well.
var summed = regexp.MustCompile(`^\{"Sum":"([0-9a-f]{8})",`)

func sum(b []byte) string { return fmt.Sprintf("%08x", crc32.ChecksumIEEE(b)) }

func (s *State) parse(b []byte) error {
	b, _, _ = bytes.Cut(b, []byte("\n"))
	if len(b) == 0 {
		return nil // somebody has just made it, or died there
	}
	m := summed.FindSubmatch(b)
	if m != nil && string(m[1]) != sum(b[len(m[0]):]) {
		return halfWritten
	}
	err := json.Unmarshal(b, s)
	if kind := (*json.UnmarshalTypeError)(nil); errors.As(err, &kind) {
		err = nil // another version keeps something else under that name. The rest of it has been read
	} else if err != nil && m == nil {
		err = halfWritten // from before the sum
	}
	if !bytes.Contains(b, []byte(`"Word":`)) { // an older version has written it, perhaps in the middle of a turn that goes on under this one
		if n := len(s.Said); n > 0 {
			s.Word = s.Said[n-1].At
		} else {
			s.Read = 0 // another session gave it work, and only the record says which
		}
		if s.Used.IsZero() {
			s.Used = s.Acted
		}
	}
	if s.News.Before(s.Word) { // it comes from a version that did not know News
		s.News = s.Word
	}
	return err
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

func (s State) launched(c State) bool {
	return s.ID != "" && c.child() && strings.Contains(filepath.Base(c.Up), s.ID)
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
