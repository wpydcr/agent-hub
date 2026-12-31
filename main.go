package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// version is the day of the release; a second one on the same day gets a letter behind it. Each host has a copy of its
// own, and nothing else tells which one is at work.
const version = "2026-12-29"

const usage = "agent-hub " + version + ` keeps sessions of Claude Code and Codex on what you asked for.

  agent-hub tree [<id>]          the project here: every part and where it stands, or one part in full
  agent-hub note <id> <text>     leave word on a part; sessions at work on it get it at once
  agent-hub open                 see and change it all in the browser
  agent-hub desktop              put an icon for that on the desktop
  agent-hub codex                let Codex use agent-hub (writes its hooks and trusts them)
  agent-hub codex off            take these hooks out again, before you remove the plugin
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
	err := run(dir, args[0], args[1:])
	calls.Wait() // those that were given up have to be stopped before we go
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-hub:", err)
		os.Exit(1)
	}
}

func run(dir, cmd string, a []string) error {
	need := func(n int) bool { return len(a) >= n }
	// Whoever asks how a command is used has not told it to do anything. Further on in a note it is a word like others.
	if (slices.Contains(a, "--help") || slices.Contains(a, "-h")) && (cmd != "note" || len(a) <= 2) {
		cmd = ""
	}
	switch {
	case cmd == "hook" && need(1):
		hook(a)
	case cmd == "look" && need(2):
		lookAt(hosts[a[0]], a[1])
	case cmd == "grow" && need(2):
		growNow(hosts[a[0]], a[1])
	case cmd == "tree":
		root := projectRoot(dir)
		waitForMap(State{Root: root})
		if left := notOnMap(State{Root: root}); left != "" {
			defer fmt.Println("\n" + left)
		}
		t, all := readTree(root), others(State{Root: root})
		switch {
		case len(t) == 0:
			fmt.Println("Nothing here yet. The tree grows by itself once a session has brought something about. For one opened right in your home folder, on the desktop, in Documents or in Downloads it does not: give the work a folder of its own.")
		case need(1):
			fmt.Println(firstOf(t.card(a[0], all, 1<<20), "There is no part "+a[0]+"."))
		default:
			fmt.Print(t.overview(all, 1<<20))
		}
	case cmd == "note" && need(2):
		root, by := projectRoot(dir), author()
		if by == "" {
			return errors.New("this runs in a Claude Code session and in a Codex one at once, and neither is known here: unset CLAUDE_CODE_SESSION_ID or CODEX_THREAD_ID, whichever is not yours")
		}
		text := veil(strings.Join(a[1:], " "))
		ids, err := editTree(root, by, []Op{{Do: "note", ID: a[0], Text: text}})
		if err == nil && len(ids) == 0 {
			err = fmt.Errorf("there is no part %s", a[0])
		}
		if err != nil {
			return err
		}
		if to := post(others(State{Root: root}), by, ids[0], text); len(to) > 0 {
			fmt.Printf("%s: this goes to %s now, and it stays on the part.\n", ids[0], strings.Join(to, ", "))
		} else {
			fmt.Printf("Nobody is at work on %s now, so it reaches nobody at once. It stays on the part, and for %s everybody who looks at the project sees it.\n", ids[0], span(noteShown))
		}
	case cmd == "codex" && need(1) && a[0] == "off":
		said, err := removeCodex()
		fmt.Println(said)
		return err
	case (cmd == "codex" || cmd == "codex-hooks") && !need(1): // the second is what older versions called it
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
	case cmd == "open" || cmd == "web": // the second is what icons of older versions call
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
	default:
		fmt.Println(usage)
	}
	return nil
}

var hosts = map[string]host{"claude": claude, "codex": codex}

func offFile() string { return filepath.Join(filepath.Dir(liveDir()), "off") }

// outdated returns what to tell the user when a newer version than this one has run on this computer, for example in the
// other host. A copy that is not brought up to date goes on without any error.
func outdated(host string) string {
	file := filepath.Join(filepath.Dir(liveDir()), "newest")
	b, _ := slurp(file)
	newest := strings.TrimSpace(string(b))
	if newest < version {
		os.MkdirAll(filepath.Dir(file), 0o755)
		replaceFile(file, []byte(version))
	}
	if newest <= version {
		return ""
	}
	name, how := "Claude Code", "`claude plugin marketplace update agent-hub` and `claude plugin update agent-hub@agent-hub`, then type /reload-plugins here"
	if host == "codex" {
		name, how = "Codex", "`codex plugin marketplace upgrade agent-hub` and `codex plugin add agent-hub@agent-hub`"
	}
	return fmt.Sprintf("agent-hub in %s is from %s. A newer one, from %s, has run on this computer. To update, run %s.", name, version, newest, how)
}

// author says who is at the keyboard: a session, or the user.
func author() string {
	claude, codex := State{Host: "claude", ID: os.Getenv("CLAUDE_CODE_SESSION_ID")}, State{Host: "codex", ID: os.Getenv("CODEX_THREAD_ID")}
	switch {
	case claude.ID == "" && codex.ID == "":
		return "user"
	case claude.ID == "":
		return codex.name()
	case codex.ID == "":
		return claude.name()
	}
	// One was started from within the other. A hook has just told of the command that this is, so its session was active last.
	switch readState(statePath("claude", claude.ID)).Active.Compare(readState(statePath("codex", codex.ID)).Active) {
	case 1:
		return claude.name()
	case -1:
		return codex.name()
	}
	return "" // nobody knows
}

// hook answers one hook call. Whatever goes wrong in here, the session goes on: no output, exit code 0,
// and a line in the log.
// hook runs one hook of a host: its name, the event, and how many seconds the host allows for it, where it is a long one.
func hook(a []string) {
	name := a[0]
	defer func() {
		if r := recover(); r != nil {
			note(fmt.Sprint(name, " panic: ", r))
			os.Exit(0)
		}
	}()
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return
	}
	if h, known := hosts[name]; known {
		hosts[name] = h.within(a)
	}
	out, errs, code := called(name, raw)
	os.Stdout.Write(out)
	os.Stderr.WriteString(errs)
	os.Exit(code)
}

// within gives the look at a stop the time that the hook says it has, less some room for startup and the reply.
func (h host) within(a []string) host {
	if len(a) > 2 {
		if n, _ := strconv.Atoi(a[2]); n > 20 {
			h.stop = time.Duration(n-10) * time.Second
		}
	}
	return h
}

func called(name string, raw []byte) (out []byte, errs string, code int) {
	if os.Getenv("AGENT_HUB_OFF") != "" || exists(offFile()) {
		return
	}
	// A session nobody watches, started by a script, costs more than it gains. Claude Code also marks unattended programmatic sessions; versions
	// that do not say so have a name for their own command line only.
	if (os.Getenv("CLAUDE_CODE_SESSION_ATTENDED") == "0" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") == "sdk-cli") && os.Getenv("AGENT_HUB_SCRIPTS") == "" {
		return
	}
	h, known := hosts[name]
	if !known { // the hooks of an older version: the session was open when this one took its place
		h = claude
	}
	c, err := h.call(raw)
	switch {
	case err != nil:
		note(name + ": " + err.Error())
	case known:
		return h.answer(c, gate(h, c))
	case c.Event == "news":
		return h.answer(c, Answer{Show: "agent-hub was updated while this session was open. It does nothing in here until you type /reload-plugins, or close the app and open it again."})
	}
	return
}

// note adds a line to ~/.agent-hub/log.txt: what the program did, how long it took and what went wrong.
func note(line string) {
	os.MkdirAll(liveDir(), 0o755)
	f, err := os.OpenFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintln(f, time.Now().Format(stamp), "v"+version, line)
		f.Close()
	}
}
