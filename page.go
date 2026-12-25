package main

import (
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
	b, _ := slurp(projectsFile())
	for _, r := range strings.Split(string(b), "\n") {
		if r = strings.TrimSpace(r); r != "" && exists(treeDir(r)) {
			roots = append(roots, r)
		}
	}
	return roots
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
	Log                                     []Entry
}

type pageSession struct {
	Name, On string
	Missing  []string
	Nodes    []string
	Ago      string
	Works    bool
}

type pageData struct {
	Projects []string
	Root     string
	Nodes    []pageNode
	Sessions []pageSession
	Files    []string
	Tally    string            // the last hundred messages: 1 had to correct a session, 0 did not
	Heard    map[string]string // when a hook last ran in each host; empty: never
}

func look(root string) pageData {
	d := pageData{Projects: projects(), Root: root, Heard: heard()}
	if !slices.ContainsFunc(d.Projects, func(r string) bool { return samePath(r, root) }) {
		d.Root = ""
		if len(d.Projects) > 0 {
			d.Root = d.Projects[len(d.Projects)-1]
		}
	}
	for _, n := range readTree(d.Root) {
		d.Nodes = append(d.Nodes, pageNode{n.ID, n.Under, n.Name, firstOf(n.State, "todo"), n.Now, n.Why, n.Where, n.Log})
	}
	slices.SortFunc(d.Nodes, func(a, b pageNode) int { return idLess(a.ID, b.ID) })
	all := others(State{Root: d.Root})
	slices.SortFunc(all, func(a, b State) int { return b.Active.Compare(a.Active) })
	for _, s := range all {
		if time.Since(s.Active) > 24*time.Hour { // arbitrary
			continue
		}
		p := pageSession{Name: s.name(), On: s.Brief.Want, Nodes: s.Nodes, Ago: ago(s.Active), Works: s.works() && time.Since(s.Active) < 15*time.Minute}
		if i := slices.Index(s.List.State, "in_progress"); i >= 0 {
			p.On = s.List.What[i]
		}
		for _, x := range s.Brief.Bar {
			if x.There != "seen" {
				p.Missing = append(p.Missing, x.Must)
			}
		}
		d.Sessions = append(d.Sessions, p)
	}
	d.Files = ownFiles(d.Root)
	tally, _ := os.ReadFile(tallyFile())
	d.Tally = tail(string(tally), 100)
	return d
}

// heard: a host that runs no hook cannot say so, and nobody would notice. Hosts that are not on this
// computer are left out.
func heard() map[string]string {
	m := map[string]string{}
	for host, home := range map[string]string{"claude": claudeHome(), "codex": codexHome()} {
		if !exists(home) {
			continue
		}
		var last time.Time
		files, _ := filepath.Glob(filepath.Join(liveDir(), host+"-*.json"))
		for _, f := range files {
			if st, err := os.Stat(f); err == nil && st.ModTime().After(last) {
				last = st.ModTime()
			}
		}
		if m[host] = ""; !last.IsZero() {
			m[host] = ago(last)
		}
	}
	return m
}

func claudeHome() string {
	user, _ := os.UserHomeDir()
	return firstOf(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(user, ".claude"))
}

// ownFiles are the files that tell sessions how to work and that the user may want to change: the rules
// of the project and of this computer, what sessions noted down, and the words agent-hub keeps.
func ownFiles(root string) (list []string) {
	cc, cx := claudeHome(), codexHome()
	try := []string{filepath.Join(root, "AGENTS.md"), filepath.Join(root, "CLAUDE.md"), filepath.Join(cc, "CLAUDE.md"), filepath.Join(cx, "AGENTS.md"), wordsFile()}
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
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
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
