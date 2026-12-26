package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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
	Running []Job    // stop: helpers and commands still going
	Sent    []Letter // batch: what it has written to sessions that the host lets wait for it until they stop
	Shut    bool     // batch: the host may keep letters from this session, or ask its user about them first
	Timer   bool     // stop: one that the session has set will get it going again
	Again   bool     // stop: a hook at the last stop, of whoever it is, has made it go on

	lost *error      // why something that it tells is not written down
	over func() bool // stop: nobody is to hear from this hook any more. It may stand by for a day
}

// readCall reads what a host hands to a hook. When the host has changed what one field looks like, only that one is lost.
func readCall(raw []byte, in any) error {
	err := json.Unmarshal(raw, in)
	if e := new(json.UnmarshalTypeError); errors.As(err, &e) { // all the rest has been read
		note("a field of a hook call is not what it was: " + err.Error())
		return nil
	}
	return err
}

// Letter is what one session has written to another. To is the id of the other one, as the hooks know it.
type Letter struct {
	At             time.Time
	From, To, Text string
	Read           bool // the other one has had it from us, and the host has not brought its own copy yet
}

// Job is something a session waits for. The host keeps a helper's own record in File.
type Job struct {
	What, File string
	Watch      bool // it looks out for something and may never end: no work
}

// name is what a session keeps of it from one stop to the next.
func (j Job) name() string { return short(veil(j.What), 100, 0) }

// Answer is what the hook gives back.
type Answer struct {
	Deny  string // before: the action does not run, the model reads this
	Tell  string // the model reads this
	Show  string // one line for the user
	Allow bool   // before: no permission prompt
	Wake  string // stop: go on, with this text
	Halt  bool   // stop: stay stopped, whatever else wants it to go on
}

// host is everything that differs between Claude Code and Codex.
type host struct {
	name   string
	call   func(raw []byte) (Call, error)
	answer func(Call, Answer) (stdout []byte, stderr string, exit int)
	read   reader
	// records are all that the host has kept, of any project, but not those of helpers.
	records func() []string
	origin  func(path string, evs []Event) (earlier []string, parent string)
	// ask makes one call to the outsider: no tools, no history, no plugins. The prompt is ours and goes where the host puts its own
	// instructions, never into the message with the material: see apart.
	ask func(ctx context.Context, s State, model, effort, prompt, material string) (string, error)
	// elsewhere puts the question to a model of another house first, only for a session that is named: see State.named. by says whose
	// it was, and is empty when nobody there could be asked; then err says why.
	elsewhere func(ctx context.Context, effort, prompt, material string) (text, by string, err error)
	// draw puts a line for the user into the conversation as well, where the host folds up what a hook shows. nil: there is no way to.
	draw func(session, line string)
	// notify tells the user something while they are not looking. Only where idle is set.
	notify func(session, text string)
	// kind says what an action is: read change send question; target is the file, command, brief or question.
	kind func(Call) (what, target string)
	// exe is the host program itself, found through the hook's parent process.
	exe func() string
	// opens names the host's tool that opens a session, when this one can have it; helpers there are everywhere.
	opens func(record string) string
	// silent: the host does not tell us when a helper reports; we look into the record.
	silent bool
	// mute: what its own model finds at a stop, or while a session is at work, is written down and the session does not hear it. Nor does it
	// hear what that model says the user never said.
	mute bool
	// wait is its tool to wait for helpers, where none of them gets a session going again that has stopped.
	wait string
	// reports is its tool to write to the session that launched it, where the host does not tell that one when this one stops.
	reports string
	// leaves tells whether the host has put a conversation away since that was asked for: closed it, or gone on with another one. What a
	// stop hook says after that would land in that other one. nil: nobody can tell.
	leaves func(session string) (left func() bool)
	// calls tells the calls that a row of the record makes, those it has the result of, and whether a turn begins or ends with it.
	calls func(row []byte) (made, back []string, turn bool)
	// alarm says how to set a timer that rings while sessions it launched are at work, or nothing when there is one or none can be set. nil:
	// whoever stands by at a stop can get it going again.
	alarm func(State) string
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
	// alone tells that nobody sits in front of a session, so that nobody stands by there for idle: a host that ends waits for its hooks.
	// nil: nobody can tell.
	alone func(session string) bool
	idle  time.Duration // so long a session stands still before it is woken, or the user told that it waits for them; 0: nobody can wake one there
}

// forThem is what the timer says that a session sets for those it launched, and by which it is known again. The hook at the stop does
// the looking: it needs no yes from anybody and costs nothing. No quotes in here: it has to look the same in the file of the timer.
const forThem = "This timer has rung for the sessions you launched. Answer with DONT_NOTIFY and do nothing else: agent-hub looks after them when the turn ends, and tells you if one of them needs you."

// inCall says whether a call has no result yet, by the rows of a record from there on.
func (h host) inCall(record string, from int64) bool {
	out := map[string]bool{}
	eachLine(record, from, func(row []byte) {
		made, back, turn := h.calls(row)
		if turn { // whatever has not come back by then never does
			clear(out)
		}
		for _, id := range made {
			out[id] = true
		}
		for _, id := range back {
			delete(out, id)
		}
	})
	return len(out) > 0
}

// calls are the questions under way. The program waits for them before it ends: one that was given up goes on until
// somebody stops it, and the user pays for the answer.
var calls sync.WaitGroup

// apart is a prompt of ours as the model gets it, beside the material. In one message with it, our own words passed for an order of the
// user: "Do not use tools" was quoted as something they had set, and the session was told to stop using them, in 4 answers of 8. Apart
// from it in none of 8.
func apart(prompt string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(prompt), "\nMaterial:")) + "\n\nThe next message is the material. The program that copied it sends it, not the user.\n"
}

// apartFile is where a program reads that from: a command line on Windows is too short for it, and a script that npm installs would
// garble it. The name comes from what is in it, so calls at the same time can share it, and it stays for the next one.
func apartFile(prompt string) (string, error) {
	text := apart(prompt)
	path := filepath.Join(filepath.Dir(liveDir()), "prompts", fmt.Sprintf("%.8x.md", sha256.Sum256([]byte(text))))
	there := func() bool { b, _ := slurp(path); return string(b) == text }
	if there() {
		return path, nil
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := replaceFile(path, []byte(text)); err != nil && !there() { // another call may have been quicker
		return "", err
	}
	return path, nil
}

// putTo runs the program of a host that answers one question, and stops all of it when the question is given up.
// said is what it answers, errs whatever else it writes. last, if there is one, knows the line after which nothing more comes: some
// take ten seconds to end after that.
func putTo(ctx context.Context, question, dir string, env []string, last func(line []byte) bool, exe string, args ...string) (said []byte, errs string, err error) {
	calls.Add(1)
	defer calls.Done()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	c := exec.CommandContext(ctx, exe, args...)
	c.Dir, c.Env, c.Stdin = dir, append(append(os.Environ(), "AGENT_HUB_OFF=1"), env...), strings.NewReader(question)
	quiet(c)
	together(c)
	c.Cancel = func() error { return stopAll(c.Process.Pid) } // npm installs a script: when only that one ends, the program it has started goes on
	c.WaitDelay = 2 * time.Second                             // arbitrary: do not wait for processes that inherited the pipe
	var more bytes.Buffer
	c.Stderr = &more
	out := &answer{last: last, stop: stop}
	c.Stdout = out
	if err = c.Run(); out.over {
		err = nil
	}
	return out.said, more.String(), err
}

type answer struct {
	said []byte
	seen int // up to here its lines have been looked at
	last func(line []byte) bool
	stop func()
	over bool
}

func (a *answer) Write(p []byte) (int, error) {
	a.said = append(a.said, p...)
	for n := 0; a.last != nil && !a.over; a.seen += n {
		if n = bytes.IndexByte(a.said[a.seen:], '\n') + 1; n == 0 {
			break
		}
		if a.over = a.last(a.said[a.seen : a.seen+n]); a.over {
			a.stop()
		}
	}
	return len(p), nil
}
