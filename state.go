package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

// Several hook processes and several sessions change the same files at once. Whoever creates the lock
// file first goes first.
func locked(lock string, f func() error) error {
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		return err
	}
	for start := time.Now(); ; time.Sleep(15 * time.Millisecond) {
		fh, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fh.Close()
			break
		}
		if st, e := os.Stat(lock); e == nil && time.Since(st.ModTime()) > 10*time.Second { // arbitrary: the holder must have died
			os.Remove(lock)
			continue
		}
		if time.Since(start) > 5*time.Second { // arbitrary
			return fmt.Errorf("timed out waiting for %s", lock)
		}
	}
	defer os.Remove(lock)
	return f()
}

var patience = 2 * time.Second // arbitrary

// patient tries again for a moment. On Windows a file that somebody is reading cannot be replaced, and one
// that is being replaced cannot be read; hooks and the thinker do both all the time.
func patient(f func() error) (err error) {
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		if err = f(); err == nil || os.IsNotExist(err) || time.Now().After(end) {
			return err
		}
	}
}

// slurp reads a file of ours. No file is an empty one. One that cannot be read now is an error: whoever took
// that for an empty one would write over what is in it.
func slurp(path string) (b []byte, err error) {
	err = patient(func() (err error) { b, err = os.ReadFile(path); return err })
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
	if err := patient(func() error { return os.Rename(tmp, path) }); err != nil {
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
	Said   []Words   // the last things they typed, as they typed them
	Read   int64     // how far the record was searched for what no hook tells about
	Beat   time.Time // the thinker is alive
	Looked time.Time // the outsider last had its say
	Done   bool      // it found nothing missing when the session stopped, and nothing has been done since

	News []News // arrived and not thought about yet
	Seq  int    // number of the last one

	Brief   Brief                // in force
	N       int                  // its number; every new brief gets the next one
	Given   int                  // number of the last one handed to the session
	Unread  bool                 // it was handed something while it was still writing out other actions
	At      time.Time            // when that was
	Mark    int64                // how far the record went then
	Sent    int                  // helpers that have begun and sessions that were opened under it
	Sending time.Time            // when it last tried to send somebody out
	Held    bool                 // it was made to look at its own list as a whole
	Told    map[string]time.Time // when each helper last got what they said
	Woken   int                  // times woken since then
	Woke    time.Time            // the last time
	List    list                 // its own task list

	Nodes []string  // tree nodes it works on, the latest last
	Shown []string  // nodes it was given in full since its memory was last cut down
	Grew  time.Time // when its results were last put on the tree
	Fails int       // calls to the outsider that failed in a row
	Why   string    // why the last one failed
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
	s.Nodes = s.Nodes[max(0, len(s.Nodes)-5):]
}

// known is what the map says about the parts the brief is about: what was tried there and what somebody
// left for whoever comes next. A session gets each part once.
func (s *State) known() (text string) {
	t := readTree(s.Root)
	for _, id := range s.Brief.Parts {
		if id = canon(id); t[id] != nil && !slices.Contains(s.Shown, id) {
			if s.Shown = append(s.Shown, id); text == "" {
				text = "\nFrom the project's map:\n"
			}
			text += t.card(id, nil, cardMax) + "\n"
		}
	}
	return text
}

func (s State) works() bool { return s.Ended.IsZero() || s.Waits }

// turn notes that something has reached the session. An order is what somebody gives it to do: the user,
// another session, a timer. It counts afresh how often it was woken.
func (s *State) turn(order bool) {
	if s.Began.IsZero() || !s.Ended.IsZero() {
		s.Began = time.Now()
	}
	if s.Ended, s.Waits = (time.Time{}), false; order {
		s.Cut, s.Woken = false, 0
	}
}

func (s *State) acts() { s.Acted, s.Done = time.Now(), false }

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
	s.Woken, s.Woke, s.Ended, s.Waits = s.Woken+1, time.Now(), time.Time{}, false
}

// tired: a session that did nothing the last time it was woken will do nothing the next time either.
func (s State) tired() bool {
	return s.Woken >= wokenMax && !s.Acted.After(s.Woke) || s.Woken >= roundsMax
}

func (s State) waiting(kinds ...string) bool {
	return slices.ContainsFunc(s.News, func(n News) bool { return slices.Contains(kinds, n.Kind) })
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

func readState(path string) State {
	s, _ := loadState(path)
	return s
}

// A file that makes no sense counts as none, the record still has everything.
func loadState(path string) (s State, err error) {
	b, err := slurp(path)
	json.Unmarshal(b, &s)
	return s, err
}

// change reads, edits and writes a state under its lock and returns the result.
func change(host, id string, f func(*State)) (s State, err error) {
	p := statePath(host, id)
	err = locked(p+".lock", func() error {
		if s, err = loadState(p); err != nil {
			return err
		}
		s.Host, s.ID = host, id
		f(&s)
		b, err := json.Marshal(s)
		if err != nil {
			return err
		}
		return replaceFile(p, b)
	})
	return s, err
}

// recent returns the sessions that were active in the last three days.
func recent() (list []State) {
	fs, _ := filepath.Glob(filepath.Join(liveDir(), "*.json"))
	for _, f := range fs {
		if st, err := os.Stat(f); err != nil || time.Since(st.ModTime()) > 72*time.Hour {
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
	return slices.DeleteFunc(recent(), func(s State) bool { return s.ID == me.ID || s.Root == "" || !samePath(s.Root, me.Root) })
}

// below tells how the sessions it launched are doing, and when one of them last stopped or went silent. Most
// hosts tell nobody, and a session that has died says nothing itself.
func (s State) below() (lines []string, quiet time.Time) {
	all := recent()
	slices.SortStableFunc(all, func(a, b State) int { return b.Active.Compare(a.Active) })
	for _, c := range all {
		if !strings.Contains(filepath.Base(c.Up), s.ID) {
			continue
		}
		at, how := c.stands()
		if at.After(quiet) {
			quiet = at
		}
		if lines = append(lines, how); len(lines) == 12 { // arbitrary
			break
		}
	}
	return lines, quiet
}

// stands says how a session is doing, seen from outside. quiet is zero while it is at work.
func (s State) stands() (quiet time.Time, how string) {
	var last, broke Event
	from := int64(1)
	if st, err := os.Stat(s.Record); err == nil {
		from = max(from, st.Size()-1<<18) // arbitrary
		if st.ModTime().After(s.Active) { // it may think for long, or write
			s.Active = st.ModTime()
		}
	}
	evs, _, _ := hosts[s.Host].read(s.Record, from)
	for _, e := range evs {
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
	case s.Waits:
		how = "waits for its helpers"
	case !s.Ended.IsZero():
		quiet, how = s.Ended, "stopped "+ago(s.Ended)
	case time.Since(s.Active) > hangs:
		quiet, how = s.Active.Add(hangs), "no sign of it for "+span(time.Since(s.Active))+", and it has not said that it stopped"
	default:
		how = "at work"
	}
	how = s.name() + " (" + firstOf(s.Brief.Want, "nobody has looked at it yet") + "): " + how
	if open := s.Brief.open(); s.Done {
		how += "; nothing missing when it stopped"
	} else if len(open) > 0 {
		how += "; not there yet: "
		for i, d := range open[:min(3, len(open))] {
			how += map[bool]string{true: "", false: "; "}[i == 0] + d.Must
		}
		if n := len(open) - 3; n > 0 {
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
