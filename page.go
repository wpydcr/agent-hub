package main

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// The page shows what the tree and the sessions say and lets the user change it. It sends nobody to
// work. It is served to this computer only, for as long as somebody looks at it.

//go:embed page.html
var pageHTML []byte

const pageIdle = 3 * time.Minute // arbitrary; browsers let a page in the background ask once a minute

// Every project that ever got a tree, one path per line.
func projectsFile() string { return filepath.Join(filepath.Dir(liveDir()), "projects.txt") }

func projects() (roots []string) {
	return slices.DeleteFunc(listed(projectsFile()), func(r string) bool { return !exists(treeDir(r)) })
}

// listed are the lines of such a file, without what an editor or "copy as path" puts around them.
func listed(file string) (list []string) {
	b, _ := slurp(file)
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.Trim(l, "\ufeff\" \t\r"); l != "" {
			list = append(list, l)
		}
	}
	return list
}

func addProject(root string) {
	locked(projectsFile()+".lock", func() error {
		b, err := slurp(projectsFile())
		if err != nil || slices.ContainsFunc(projects(), func(r string) bool { return samePath(r, root) }) {
			return err
		}
		return replaceFile(projectsFile(), append(b, "\n"+root+"\n"...)) // also those on a disk that is not there now
	})
}

type pageNode struct {
	ID, Under, Name, State, Now, Why, Where string
	Needs                                   []string
	Off                                     bool // it went with a part above it that was given up
	Log                                     []Entry
}

type pageSession struct {
	Name, On string // as the app calls it, and what it is for
	Missing  []string
	Nodes    []string
	From     string // the session that launched it, also as the app calls it
	Child    bool   // even when its parent is no longer on the page
	Ago      string // when it last did something, or how it ended
	Works    bool   // or somebody does for it
	Stuck    string // the error that its last two turns both ended with
}

type pageData struct {
	Projects []string
	Root     string
	Nodes    []pageNode
	Sessions []pageSession // those at work, those that others work for, and those that stopped before all was there
	Files    []string
	Tally    string            // the last hundred messages: 1 had to correct a session, 0 did not
	Heard    map[string]string // when a hook last ran in each host; empty: never
	Deaf     map[string]string // hosts where sessions do things and no hook runs; when they last did
	Run      string            // what sets up the hooks of Codex
}

func look(root string) pageData {
	exe, _ := os.Executable()
	d := pageData{Projects: projects(), Root: root, Nodes: []pageNode{}, Sessions: []pageSession{}, Run: cxRun(exe) + " codex"} // the page walks through these two: never null
	if !slices.ContainsFunc(d.Projects, func(r string) bool { return samePath(r, root) }) {
		d.Root = ""
		if len(d.Projects) > 0 {
			d.Root = d.Projects[len(d.Projects)-1]
		}
	}
	t, on := readTree(d.Root), map[string]bool{}
	for _, r := range t.rows() {
		on[r.ID] = true
	}
	for _, n := range t {
		d.Nodes = append(d.Nodes, pageNode{n.ID, n.Under, n.Name, n.State, n.Now, n.Why, n.Where, strings.Fields(n.Needs), !on[n.ID], n.Log})
	}
	slices.SortFunc(d.Nodes, func(a, b pageNode) int { return idLess(a.ID, b.ID) })
	all := lastWeek(d.Root)
	busy := func(s State) bool { return !s.Cut && s.works() && time.Since(s.Active) < 15*time.Minute } // arbitrary
	for _, s := range all {
		p := pageSession{On: s.Brief.Want, Nodes: s.Nodes, Ago: ago(s.Active), Works: busy(s)}
		out, boss := 0, State{}
		for _, c := range all {
			if c.launched(s) {
				boss = c
			} else if s.launched(c) && busy(c) {
				out++
			}
		}
		if i := slices.Index(s.List.State, "in_progress"); i >= 0 && p.Works {
			p.On = s.List.What[i]
		}
		if open := s.Brief.open(); !s.Done && (p.Works || !s.Brief.idle()) {
			for i, x := range open {
				if i == 5 { // arbitrary
					p.Missing = append(p.Missing, fmt.Sprintf("and %d more", len(open)-i))
					break
				}
				p.Missing = append(p.Missing, x.Must)
			}
		}
		if p.Works || p.Missing != nil || time.Since(s.Active) < 24*time.Hour { // arbitrary: each one costs a look into its record
			p.Stuck = s.stuck()
		}
		switch {
		case p.Works:
		case out > 0:
			p.Works, p.Ago = true, plural(out, "session")+" that it launched at work"
		case p.Missing == nil && p.Stuck == "":
			continue
		case s.Waits:
			p.Ago = "waits for its helpers"
		case s.Ended.IsZero():
			p.Ago = "no sign of it for " + span(time.Since(s.Active))
		default:
			p.Ago = "stopped " + ago(s.Ended)
		}
		if p.Name = s.called(); boss.ID != "" {
			p.From = boss.called()
		}
		if child := hosts[s.Host].child; p.Works && len(p.Nodes) > 0 {
			p.Child = s.Up != "" || child != nil && s.Record != "" && child(s.Record)
		}
		d.Sessions = append(d.Sessions, p)
	}
	d.Heard, d.Deaf = heard(d.Root, all)
	d.Files = ownFiles(d.Root)
	tally, _ := os.ReadFile(tallyFile())
	d.Tally = tail(string(tally), 100)
	return d
}

// lastWeek are the sessions of a project, the latest first. What one of them still owes is soon forgotten.
func lastWeek(root string) (list []State) {
	const week = 7 * 24 * time.Hour // arbitrary
	files, _ := filepath.Glob(filepath.Join(liveDir(), "*.json"))
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || time.Since(st.ModTime()) > week {
			continue
		}
		s := readState(f)
		if st, err := os.Stat(s.Record); err == nil && s.works() && st.ModTime().After(s.Active) { // it may think for long, or write
			s.Active = st.ModTime()
		}
		if s.Root != "" && samePath(s.Root, root) && time.Since(s.Active) < week {
			list = append(list, s)
		}
	}
	slices.SortFunc(list, func(a, b State) int { return b.Active.Compare(a.Active) })
	return list
}

// called is its name with the title in front that the app's own list has for it. The user sees nothing else of it there.
func (s State) called() string {
	title := ccTitle(s)
	if s.Host == "codex" {
		title = cxTitle(s)
	}
	if title != "" {
		title = "“" + title + "” "
	}
	return title + s.name()
}

// nearEnd is where to begin with a record whose last lines are enough. All of one can take seconds.
func nearEnd(record string) int64 {
	st, err := os.Stat(record)
	if err != nil {
		return 1
	}
	return max(1, st.Size()-1<<16) // arbitrary
}

// stuck is the error that its last two turns both ended with. The next one will, too.
func (s State) stuck() string {
	before, last := s.errors()
	if last != before {
		return ""
	}
	return last
}

// errors are what the last turn ended with and the one before it, empty for one that did not end with an error.
func (s State) errors() (before, last string) {
	begins := true
	evs, _, _ := hosts[s.Host].read(s.Record, nearEnd(s.Record))
	for _, e := range evs {
		if e.arrived() {
			begins = true
			continue
		}
		if begins {
			before, begins = last, false
		}
		if last = ""; e.Kind == "error" {
			last = short(e.Text, 200, 0)
		}
	}
	return before, last
}

// heard: a host that runs no hook cannot say so, and nobody would notice. Hosts that are not on this
// computer are left out. deaf are those where a session has done something long after the last hook ran.
func heard(root string, all []State) (last, deaf map[string]string) {
	last, deaf = map[string]string{}, map[string]string{}
	day := func(ago int) string { // Codex sorts its records by the day a thread began; there are too many to look at all
		return filepath.Join(codexHome(), "sessions", time.Now().AddDate(0, 0, -ago).Format("2006/01/02"), "*.jsonl")
	}
	records := map[string][]string{"claude": {filepath.Join(claudeHome(), "projects", ccFolder(root), "*.jsonl")}, "codex": {day(0), day(1)}}
	for _, s := range all {
		records[s.Host] = append(records[s.Host], s.Record)
	}
	for host, home := range map[string]string{"claude": claudeHome(), "codex": codexHome()} {
		if !exists(home) {
			continue
		}
		var ran time.Time
		hooks := written(filepath.Join(liveDir(), host+"-*.json"))
		if len(hooks) > 0 {
			ran = hooks[0].at
		}
		if last[host] = ""; !ran.IsZero() {
			last[host] = ago(ran)
		}
		if exists(offFile()) {
			continue
		}
		for _, f := range written(records[host]...) {
			var own time.Time // the last hook of that very session: others may be heard while it is not
			for _, s := range hooks {
				if strings.Contains(filepath.Base(f.path), strings.TrimSuffix(strings.TrimPrefix(filepath.Base(s.path), host+"-"), ".json")) {
					own = s.at
				}
			}
			late := func(at time.Time) bool { return at.Sub(own) > 10*time.Minute && time.Since(at) < 24*time.Hour } // arbitrary
			if !late(f.at) {
				continue
			}
			if at := did(host, f); late(at) {
				deaf[host] = ago(at)
				break
			}
		}
	}
	return last, deaf
}

type writing struct {
	path string
	at   time.Time
}

// written are the files that fit, the one last written to first.
func written(patterns ...string) (list []writing) {
	for _, p := range patterns {
		files, _ := filepath.Glob(p)
		for _, f := range files {
			if st, err := os.Stat(f); err == nil {
				list = append(list, writing{f, st.ModTime()})
			}
		}
	}
	slices.SortFunc(list, func(a, b writing) int { return b.at.Compare(a.at) })
	return list
}

// did is when a session last did something for which its host runs a hook that leaves a trace. A script runs
// none, nor do the app's own commands; that of a helper on Codex is not written down.
func did(host string, w writing) (at time.Time) {
	none := false
	look := func(b []byte) {
		none = none || bytes.Contains(b, []byte(`"entrypoint":"sdk-cli"`)) || bytes.Contains(b, []byte(`"source":{"subagent"`))
	}
	if f, err := os.Open(w.path); err == nil { // Codex says at the start whose thread it is
		b := make([]byte, 1<<12) // arbitrary
		n, _ := f.Read(b)
		look(b[:n])
		f.Close()
	}
	if eachLine(w.path, nearEnd(w.path), look); none {
		return at
	}
	evs, _, _ := hosts[host].read(w.path, nearEnd(w.path))
	for _, e := range evs {
		if e.acts() || e.Kind == "user" && !strings.HasPrefix(e.Text, "/") {
			if at = e.At; at.IsZero() {
				at = w.at
			}
		}
	}
	return at
}

func claudeHome() string {
	user, _ := os.UserHomeDir()
	return firstOf(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(user, ".claude"))
}

// ownFiles are the files that tell sessions how to work and that the user may want to change: the rules
// of the project and of this computer, what sessions noted down, and the words agent-hub keeps.
func ownFiles(root string) (list []string) {
	cc, cx := claudeHome(), codexHome()
	try := []string{filepath.Join(root, "AGENTS.md"), filepath.Join(root, "CLAUDE.md"), filepath.Join(cc, "CLAUDE.md"), filepath.Join(cx, "AGENTS.md"), wordsFile(), hereFile(root)}
	notes, _ := filepath.Glob(filepath.Join(cc, "projects", ccFolder(root), "memory", "*.md"))
	for _, p := range append(try, notes...) {
		if exists(p) {
			list = append(list, p)
		}
	}
	return list
}

// ccFolder is the name Claude Code gives a project's folder.
func ccFolder(root string) string {
	return strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, root)
}

func pageServer(root, key string, touched func()) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(pageHTML)
	})
	api := func(path string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			// The key is in the part of the address that is never sent; another web page cannot know it.
			if r.Header.Get("X-Key") != key {
				http.Error(w, "no", http.StatusForbidden)
				return
			}
			touched()
			v, err := f(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		})
	}
	known := func(root string) error {
		if !slices.ContainsFunc(projects(), func(r string) bool { return samePath(r, root) }) {
			return errors.New("not a project agent-hub knows")
		}
		return nil
	}
	api("GET /look", func(r *http.Request) (any, error) { return look(firstOf(r.FormValue("root"), root)), nil })
	api("POST /edit", func(r *http.Request) (any, error) {
		var in struct {
			Root string
			Op   Op
			Was  map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		in.Op.Was = in.Was
		if err := known(in.Root); err != nil {
			return nil, err
		}
		ids, err := editTree(in.Root, "user", []Op{in.Op})
		if err == nil && len(ids) > 0 { // whatever the user writes here counts as said
			if log := readTree(in.Root)[ids[0]].Log; len(log) > 0 && log[len(log)-1].By == "user" {
				post(others(State{Root: in.Root}), "user", ids[0], log[len(log)-1].Text)
			}
		}
		return ids, err
	})
	type file struct{ Root, Path, Text, Was string }
	mine := func(f file) error {
		if err := known(f.Root); err != nil {
			return err
		}
		if !slices.Contains(ownFiles(f.Root), f.Path) {
			return errors.New("not a file this page may touch")
		}
		return nil
	}
	api("GET /file", func(r *http.Request) (any, error) {
		f := file{Root: r.FormValue("root"), Path: r.FormValue("path")}
		if err := mine(f); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(f.Path)
		f.Text = string(b)
		return f, err
	})
	api("POST /file", func(r *http.Request) (any, error) {
		var f file
		if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
			return nil, err
		}
		if err := mine(f); err != nil {
			return nil, err
		}
		if b, err := os.ReadFile(f.Path); err != nil || string(b) != f.Was {
			return nil, errors.New("somebody else has changed this file since you opened it; open it again")
		}
		f.Was = f.Text
		return f, replaceFile(f.Path, []byte(f.Text))
	})
	return mux
}

func servePage(root string) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	b := make([]byte, 16)
	rand.Read(b)
	key := hex.EncodeToString(b)
	var last atomic.Int64
	touch := func() { last.Store(time.Now().UnixNano()) }
	touch()
	go func() {
		for time.Since(time.Unix(0, last.Load())) < pageIdle {
			time.Sleep(5 * time.Second)
		}
		ln.Close()
	}()
	if err := browse(fmt.Sprintf("http://%s/#%s", ln.Addr(), key)); err != nil {
		return err
	}
	if err := http.Serve(ln, pageServer(root, key, touch)); !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

func browse(url string) error {
	if os.Getenv("AGENT_HUB_PRINT") != "" { // tests open it themselves
		fmt.Println(url)
		return nil
	}
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	}
	return exec.Command("xdg-open", url).Start()
}

// An update puts the program into another folder, and some day the old one is gone. The icon follows.
func iconFile() string { return filepath.Join(filepath.Dir(liveDir()), "icon") }

func followIcon() {
	if exe, err := os.ReadFile(iconFile()); err == nil && !exists(string(exe)) {
		launch("desktop")
	}
}

// putOnDesktop leaves an icon that opens the page.
func putOnDesktop(exe string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	desk := filepath.Join(home, "Desktop")
	switch runtime.GOOS {
	case "windows": // the desktop may be elsewhere, for example in OneDrive; Windows knows
		c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", `$p = Join-Path ([Environment]::GetFolderPath('Desktop')) 'agent-hub.lnk'
$l = (New-Object -ComObject WScript.Shell).CreateShortcut($p); $l.TargetPath = $env:AGENT_HUB_EXE; $l.Arguments = 'open'; $l.WindowStyle = 7; $l.Save()`)
		c.Env = append(os.Environ(), "AGENT_HUB_EXE="+exe)
		quiet(c)
		if out, err := c.CombinedOutput(); err != nil {
			return "", fmt.Errorf("%v: %s", err, tail(string(out), 300))
		}
		return "agent-hub is on your desktop.", nil
	case "darwin":
		return "agent-hub.command is on your desktop.", os.WriteFile(filepath.Join(desk, "agent-hub.command"), []byte("#!/bin/sh\nexec '"+strings.ReplaceAll(exe, "'", `'\''`)+"' open\n"), 0o755)
	}
	return "agent-hub is on your desktop.", os.WriteFile(filepath.Join(desk, "agent-hub.desktop"), []byte("[Desktop Entry]\nType=Application\nName=agent-hub\nTerminal=false\nExec=\""+exe+"\" open\n"), 0o755)
}
