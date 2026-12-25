package main

import (
	"context"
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
	Text    string // news: what arrived; stop: the last reply
	User    bool   // news: the user typed it, not a helper, a timer or another session
	Order   bool   // news: another session wrote, not a helper
	Tool    string // before, after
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
	// delivered: was the model given a result since that place in the record? nil: the host tells us, with
	// a batch event.
	delivered func(record string, from int64) bool
	// settle does what has to be done once on this computer and returns what to tell the user. May be nil.
	settle func() string
	// self is how a session there calls this program. nil: by its name.
	self func() string
	hold time.Duration // longest a hook may hold an action
	stop time.Duration // longest the stop hook waits for the verdict
}
