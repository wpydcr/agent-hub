package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const usage = `agent-hub keeps sessions of Claude Code and Codex on what you asked for.

  agent-hub tree [<id>]          the project here: every part and where it stands, or one part in full
  agent-hub note <id> <text>     leave word on a part; sessions at work on it get it at once
  agent-hub open                 see and change it all in the browser
  agent-hub desktop              put an icon for that on the desktop
  agent-hub codex                let Codex use agent-hub (writes its hooks and trusts them)
  agent-hub off | on             stop or start agent-hub everywhere on this computer

Before a command, -C <folder> picks another project.`

func main() {
	args := os.Args[1:]
	dir, _ := os.Getwd()
	if len(args) > 2 && args[0] == "-C" {
		dir, args = args[1], args[2:]
	}
	if len(args) == 0 {
		args = []string{""}
	}
	if err := run(dir, args[0], args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "agent-hub:", err)
		os.Exit(1)
	}
}

func run(dir, cmd string, a []string) error {
	need := func(n int) bool { return len(a) >= n }
	switch {
	case cmd == "hook" && need(1):
		hook(a[0])
	case cmd == "think" && need(2):
		thinker(hosts[a[0]], a[1])
	case cmd == "grow" && need(2):
		growNow(hosts[a[0]], a[1])
	case cmd == "tree":
		root := projectRoot(dir)
		t, all := readTree(root), others(State{Root: root})
		switch {
		case len(t) == 0:
			fmt.Println("Nothing here yet. The tree grows by itself once a session has brought something about.")
		case need(1):
			fmt.Println(firstOf(t.card(a[0], all, 1<<20), "There is no part "+a[0]+"."))
		default:
			fmt.Print(t.overview(all, 1<<20))
		}
	case cmd == "note" && need(2):
		root, by := projectRoot(dir), author()
		text := veil(strings.Join(a[1:], " "))
		ids, err := editTree(root, by, []Op{{Do: "note", ID: a[0], Text: text}})
		if err == nil && len(ids) == 0 {
			err = fmt.Errorf("there is no part %s", a[0])
		}
		if err != nil {
			return err
		}
		post(others(State{Root: root}), by, a[0], text)
	case cmd == "codex" || cmd == "codex-hooks": // the second is what older versions called it
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = cxOwn(exe); err != nil {
			return err
		}
		said, err := installCodex(exe)
		fmt.Println(said)
		return err
	case cmd == "open":
		return launch("serve", projectRoot(dir))
	case cmd == "serve" && need(1):
		return servePage(a[0])
	case cmd == "desktop":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		said, err := putOnDesktop(exe)
		if err == nil {
			fmt.Println(said)
			os.WriteFile(iconFile(), []byte(exe), 0o644)
		}
		return err
	case cmd == "off":
		os.MkdirAll(liveDir(), 0o755)
		return os.WriteFile(offFile(), nil, 0o644)
	case cmd == "on":
		if err := os.Remove(offFile()); !os.IsNotExist(err) {
			return err
		}
	case cmd == "material" && need(2): // what the outsider would read: material <record> <news|timer|stop> [only the first n lines]
		n := 0
		if need(3) {
			n, _ = strconv.Atoi(a[2])
		}
		return printMaterial(dir, a[0], a[1], n)
	default:
		fmt.Println(usage)
	}
	return nil
}

var hosts = map[string]host{"claude": claude, "codex": codex}

func offFile() string { return filepath.Join(filepath.Dir(liveDir()), "off") }

// author says who is at the keyboard: a session, or the user.
func author() string {
	for name, v := range map[string]string{"claude": "CLAUDE_CODE_SESSION_ID", "codex": "CODEX_THREAD_ID"} {
		if id := os.Getenv(v); id != "" {
			return State{Host: name, ID: id}.name()
		}
	}
	return "user"
}

// hook answers one hook call. Whatever goes wrong in here, the session goes on: no output, exit code 0,
// and a line in the log.
func hook(name string) {
	defer func() {
		if r := recover(); r != nil {
			note(fmt.Sprint(name, " panic: ", r))
			os.Exit(0)
		}
	}()
	raw, err := io.ReadAll(os.Stdin)
	h, ok := hosts[name]
	if err != nil || !ok || os.Getenv("AGENT_HUB_OFF") != "" || exists(offFile()) {
		return
	}
	// A session nobody watches, started by a script, costs more than it gains.
	if os.Getenv("CLAUDE_CODE_ENTRYPOINT") == "sdk-cli" && os.Getenv("AGENT_HUB_SCRIPTS") == "" {
		return
	}
	c, err := h.call(raw)
	if err != nil {
		note(name + ": " + err.Error())
		return
	}
	out, errs, code := h.answer(c, gate(h, c))
	os.Stdout.Write(out)
	os.Stderr.WriteString(errs)
	os.Exit(code)
}

// note adds a line to ~/.agent-hub/log.txt: what the program did, how long it took and what went wrong.
func note(line string) {
	os.MkdirAll(liveDir(), 0o755)
	f, err := os.OpenFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintln(f, time.Now().Format(stamp), line)
		f.Close()
	}
}

func printMaterial(dir, path, when string, lines int) error {
	h := claude
	if strings.HasPrefix(filepath.Base(path), "rollout-") {
		h = codex
	}
	read := h.read
	if lines > 0 { // cut the record at that line; its lineage is still looked up at the original place
		read = func(p string, from int64) ([]Event, int64, error) {
			if p != path {
				return h.read(p, from)
			}
			var cut int64
			n := 0
			eachLine(p, 0, func(b []byte) {
				if n < lines {
					cut += int64(len(b))
				}
				n++
			})
			head, err := os.ReadFile(p)
			if err != nil {
				return nil, 0, err
			}
			dir, err := os.MkdirTemp("", "agent-hub-")
			if err != nil {
				return nil, 0, err
			}
			defer os.RemoveAll(dir)
			p = filepath.Join(dir, filepath.Base(p))
			if err := os.WriteFile(p, head[:cut], 0o600); err != nil {
				return nil, 0, err
			}
			return h.read(p, 0)
		}
	}
	evs, parent, err := readWhole(read, h.origin, path)
	if err != nil {
		return err
	}
	fmt.Print(veil(Material{Events: evs, Parent: parent, Dir: dir, Silent: h.silent}.text(when)))
	return nil
}
