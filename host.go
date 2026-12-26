package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Call is one hook call, the same shape for both hosts.
type Call struct {
	Event   string // start news before after stop interrupt; helper: one begins; batch: the model gets the results of all it had decided on
	Session string
	Agent   string // set when a helper makes the call
	Dir     string
	Record  string // raw session record
	Model   string
	Text    string  // news: what arrived; stop: the last reply
	User    bool    // news: the user typed it, not a helper, a timer or another session
	Replies []Event // news: it is what they said to questions of the session, and Text is empty
	Order   bool    // news: another session wrote, not a helper
	Tool    string  // before, after
	Input   map[string]any
	Running []Job // stop: helpers and commands still going
}

// Job is something a session waits for. The host keeps a helper's own record in File.
type Job struct{ What, File string }

// Answer is what the hook gives back.
type Answer struct {
	Deny  string // before: the action does not run, the model reads this
	Tell  string // the model reads this
	Show  string // one line for the user
	Allow bool   // before: no permission prompt
	Wake  string // stop: go on, with this text
}

// host is everything that differs between Claude Code and Codex.
type host struct {
	name   string
	call   func(raw []byte) (Call, error)
	answer func(Call, Answer) (stdout []byte, stderr string, exit int)
	read   reader
	origin func(path string, evs []Event) (earlier []string, parent string)
	// ask makes one call to the outsider: no tools, no history, no plugins.
	ask func(ctx context.Context, exe, model, effort, input string) (string, error)
	// kind says what an action is: read change send question; target is the file, command, brief or question.
	kind func(Call) (what, target string)
	// exe is the host program itself, found through the hook's parent process.
	exe func() string
	// silent: the host does not tell us when a helper reports; we look into the record.
	silent bool
	// wait is its tool to wait for helpers, where none of them gets a session going again that has stopped.
	wait string
	// delivered: was the model given a result since that place in the record? nil: the host tells us, with
	// a batch event.
	delivered func(record string, from int64) bool
	// settle does what has to be done once on this computer and returns what to tell the user. May be nil.
	settle func() string
	// self is how a session there calls this program. nil: by its name.
	self  func() string
	shows string        // the events at which a line for the user gets to them
	room  int           // how much of what a session gets when it begins the host hands on in one piece; 0: roomMax
	hold  time.Duration // longest a hook may hold an action
	stop  time.Duration // longest the stop hook waits for the verdict
}

// calls are the questions under way. The program waits for them before it ends: one that was given up goes on until
// somebody stops it, and the user pays for the answer.
var calls sync.WaitGroup

// putTo runs the program of a host that answers one question, and stops all of it when the question is given up.
// said is what it answers, errs whatever else it writes.
func putTo(ctx context.Context, question, dir string, env []string, exe string, args ...string) (said []byte, errs string, err error) {
	calls.Add(1)
	defer calls.Done()
	c := exec.CommandContext(ctx, exe, args...)
	c.Dir, c.Env, c.Stdin = dir, append(append(os.Environ(), "AGENT_HUB_OFF=1"), env...), strings.NewReader(question)
	quiet(c)
	c.Cancel = func() error { // npm installs a script: when only that one ends, the program it has started goes on
		if runtime.GOOS != "windows" {
			return c.Process.Signal(syscall.SIGTERM) // the script passes it on
		}
		kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid))
		quiet(kill)
		return kill.Run()
	}
	c.WaitDelay = 2 * time.Second // arbitrary: do not wait for processes that inherited the pipe
	var more bytes.Buffer
	c.Stderr = &more
	said, err = c.Output()
	return said, more.String(), err
}
