package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The tree is what a project is made of: the parts of the finished thing, where each one stands, what
// was tried, and what people and sessions left for each other. One plain file per part, inside the
// project, so Claude Code, Codex and people share the same one and anybody can edit it by hand.
//
// A node is never a piece of work. Repairing a part adds a line to its file, not a node.
type Node struct {
	ID    string
	Under string // parent, empty at the top
	Name  string
	State string
	Now   string // what one would find looking at it today
	Why   string // what it is for and when it is good enough
	Where string // files and links
	Needs string // ids of other results this one depends on, separated by spaces
	Log   []Entry

	at    time.Time // when its file was last written
	root  string    // the project it was read from. Never written to the node.
	extra []string  // head lines a person wrote that we do not know; written back untouched
}

type Entry struct {
	At   time.Time
	Kind string // tried, decision, note, edit; empty: a line a person wrote, kept as it is
	By   string // claude/11111111, codex/22222222, user
	Text string
}

// Op is one change. Ids made up in an "add" may be used by the ops that follow it.
type Op struct {
	Do, ID, In, Name, Why, State, Now string
	Where                             many[string]
	Needs                             []string `json:",omitempty"`
	What, Result, Text                string

	// What the fields said when somebody read them: none is written over that says something else by now. On the
	// page the user may also empty them.
	Was map[string]string `json:"-"`
}

type Tree map[string]*Node // by id

var states = []string{"todo", "doing", "works", "broken", "dropped"}

const stamp = "2006-01-02 15:04"

// The overview shows a name with its state behind it; small models copy both.
var stateTail = regexp.MustCompile(`\s*\[(todo|doing|works|broken|dropped)(, untouched [^\]]*)?\]\s*$`)

var entryLine = regexp.MustCompile(`^- (\d{4}-\d\d-\d\d \d\d:\d\d) (tried|decision|note|edit), (\S+): (.*)$`)

func treeDir(root string) string { return filepath.Join(root, ".agent-hub", "tree") }

func parseNode(id, text string) *Node {
	n, head := &Node{ID: id}, true
	field := map[string]*string{"under": &n.Under, "state": &n.State, "now": &n.Now, "why": &n.Why, "where": &n.Where, "needs": &n.Needs}
	for _, l := range strings.Split(strings.NewReplacer("\r\n", "\n", "\ufeff", "").Replace(text), "\n") { // some editors put that mark in front
		if strings.TrimSpace(l) == "" {
			continue
		}
		if m := entryLine.FindStringSubmatch(l); m != nil {
			at, _ := time.ParseInLocation(stamp, m[1], time.Local)
			n.Log, head = append(n.Log, Entry{at, m[2], m[3], m[4]}), false
			continue
		}
		key, val, _ := strings.Cut(l, ":")
		switch p := field[key]; {
		case !head:
			n.Log = append(n.Log, Entry{Text: l})
		case strings.HasPrefix(l, "# ") && n.Name == "":
			n.Name = strings.TrimSpace(l[2:])
		case p != nil && *p == "":
			*p = strings.TrimSpace(val)
		default:
			n.extra = append(n.extra, l)
		}
	}
	return n
}

func (e Entry) String() string {
	if e.Kind == "" {
		return e.Text
	}
	return "- " + e.At.Local().Format(stamp) + " " + e.Kind + ", " + e.By + ": " + oneLine(e.Text)
}

func (n *Node) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", oneLine(n.Name))
	for _, kv := range [][2]string{{"under", n.Under}, {"state", n.State}, {"now", n.Now}, {"why", n.Why}, {"where", n.Where}, {"needs", n.Needs}} {
		if kv[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", kv[0], oneLine(kv[1]))
		}
	}
	for _, l := range n.extra {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n")
	for _, e := range n.Log {
		b.WriteString(e.String() + "\n")
	}
	return b.String()
}

func oneLine(s string) string {
	return spaces.ReplaceAllString(strings.TrimSpace(strings.ReplaceAll(s, "\r", "")), " / ")
}

func readTree(root string) Tree { t, _, _ := loadTree(root); return t }

// loadTree fails when a node cannot be read now: a new one would get its number and be written over it.
// odd are files whose name is no number, such as the copies a synced folder makes.
func loadTree(root string) (t Tree, odd []string, err error) {
	t = Tree{}
	if root == "" {
		return t, nil, nil
	}
	files, err := os.ReadDir(treeDir(root)) // no pattern: the project's folder may have [ ] in its name
	if os.IsNotExist(err) {
		err = nil
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".md")
		id := canon(name)
		if !ok {
			continue
		} else if id == "" {
			odd = append(odd, f.Name())
			continue
		}
		text, e := slurp(filepath.Join(treeDir(root), f.Name()))
		if e != nil {
			err = e
		} else if text != nil { // nil: somebody has just deleted it
			t[id] = parseNode(id, string(text))
			t[id].root = root
			if st, e := f.Info(); e == nil {
				t[id].at = st.ModTime()
			}
		}
	}
	for _, n := range t { // what nobody finds stays as they wrote it
		if up := t.find(n.Under); up != nil && !t.within(up.ID, n.ID) {
			n.Under = up.ID
		}
	}
	return t, odd, err
}

// find takes an id, or a name that only one node has: people write that, and models do too.
func (t Tree) find(ref string) (found *Node) {
	if n := t[canon(ref)]; n != nil || ref == "" {
		return n
	}
	for _, n := range t {
		if strings.EqualFold(n.Name, ref) {
			if found != nil {
				return nil
			}
			found = n
		}
	}
	return found
}

// editTree applies the ops one after the other and returns the ids they touched. An op about a node
// that does not exist, or with a state we do not know, is left out: a wrong word must not lose the rest.
func editTree(root, by string, ops []Op) (touched []string, err error) {
	if !canHost(root) {
		return nil, errors.New("no tree here: not inside a project")
	}
	dir := treeDir(root)
	first := !exists(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	addProject(root)
	if first { // the tree quotes the user: it stays out of git until somebody decides otherwise
		os.WriteFile(filepath.Join(root, ".agent-hub", ".gitignore"), []byte("# The tree quotes people. Delete this file to share it through git.\n*\n"), 0o644)
	}
	err = locked(filepath.Join(dir, ".lock"), func() error {
		t, odd, err := loadTree(root)
		if err != nil {
			return err
		}
		if odd != nil {
			note("left out in " + dir + ", the name is no number of a part: " + strings.Join(odd, ", "))
		}
		given := map[string]string{}
		find := func(id string) *Node { return t.find(firstOf(given[id], id)) }
		for _, o := range ops {
			n, up := find(o.ID), find(o.In)
			o.Name = oneLine(stateTail.ReplaceAllString(o.Name, ""))
			if o.Do == "add" && o.Name != "" && given[o.ID] == "" {
				if top := t.under(""); up == nil && o.In != "" && len(top) == 1 { // nobody knows that parent, but it belongs to the whole
					up = top[0]
				}
				under := ""
				if up != nil {
					under = up.ID
				}
				beside := t.under(under)
				if i := slices.IndexFunc(beside, func(x *Node) bool { return strings.EqualFold(x.Name, o.Name) }); i >= 0 {
					n = beside[i]
				} else {
					n = &Node{ID: t.next(under), Under: under}
					t[n.ID] = n
				}
				if o.Do = "change"; o.ID != "" {
					given[o.ID] = n.ID
				}
			}
			switch {
			case n == nil:
				continue
			case o.Do == "change":
				if up != nil && !t.within(up.ID, n.ID) {
					n.Under = up.ID
				}
				if o.Needs != nil {
					ids := []string{}
					for _, ref := range o.Needs {
						if dep := find(ref); dep != nil && dep != n && !slices.Contains(ids, dep.ID) {
							ids = append(ids, dep.ID)
						}
					}
					if len(o.Needs) > 0 && len(ids) == 0 {
						ids = nil // an unknown reference cannot erase an existing dependency
					}
					o.Needs = ids
				}
				if err := n.set(o, by); err != nil {
					return err
				}
			case o.Do == "tried" && o.What != "":
				text := o.What + " → " + o.Result
				if o.Why != "" {
					text += " (" + o.Why + ")"
				}
				n.Log = append(n.Log, Entry{time.Now(), "tried", by, text})
			case o.Do == "note" && o.Text != "":
				n.Log = append(n.Log, Entry{time.Now(), "note", by, o.Text})
			case o.Do == "decision" && o.What != "" && o.Why != "":
				n.Log = append(n.Log, Entry{time.Now(), "decision", by, o.What + " (" + o.Why + ")"})
			default:
				continue
			}
			if !slices.Contains(touched, n.ID) {
				touched = append(touched, n.ID)
			}
		}
		for _, id := range touched {
			if err := replaceFile(filepath.Join(dir, id+".md"), []byte(t[id].String())); err != nil {
				return err
			}
		}
		return nil
	})
	return touched, err
}

// set fills in the fields the op names. What the user changed is written down as theirs, so that the
// outsider takes it as their word. A state leaves behind what it was, whoever changed it, and the sentence
// that went with it: otherwise nobody can undo a wrong guess about many parts at once.
func (n *Node) set(o Op, by string) error {
	var did []string
	for _, f := range []struct {
		name string
		to   *string
		val  string
	}{{"name", &n.Name, o.Name}, {"state", &n.State, o.State}, {"now", &n.Now, o.Now}, {"why", &n.Why, o.Why}, {"where", &n.Where, strings.Join(o.Where, "; ")}, {"needs", &n.Needs, strings.Join(o.Needs, " ")}} {
		old := *f.to
		was, meant := o.Was[f.name]
		clearNeeds := f.name == "needs" && o.Needs != nil
		switch {
		case f.val == old || f.val == "" && !clearNeeds && (!meant || by != "user") || f.name == "state" && f.val != "" && !slices.Contains(states, f.val):
			continue
		case meant && was != old && by != "user": // whoever has changed it since knew more
			continue
		case meant && was != old:
			return fmt.Errorf("somebody else has changed this part since you opened it, %s: %s. Open it again", f.name, firstOf(old, "empty"))
		case f.name == "name" && f.val == "":
			return errors.New("a part needs a name")
		}
		*f.to = f.val
		switch {
		case f.name == "state" && old != "":
			did = append(did, "state: "+old+" → "+firstOf(f.val, "empty"))
		case by == "user":
			did = append(did, f.name+" is now "+firstOf(f.val, "empty"))
		case f.name == "now" && old != "" && did != nil:
			did = append(did, "it said: "+old)
		}
	}
	if did != nil {
		n.Log = append(n.Log, Entry{time.Now(), "edit", by, strings.Join(did, "; ")})
	}
	return nil
}

// within says whether id is top or somewhere below it.
func (t Tree) within(id, top string) bool {
	for i := 0; id != "" && t[id] != nil && i < 100; i++ {
		if id == top {
			return true
		}
		id = t[id].Under
	}
	return false
}

func (t Tree) under(id string) (list []*Node) {
	for _, n := range t {
		if n.Under == id || id == "" && t[n.Under] == nil { // the parent's file is gone: still show it
			list = append(list, n)
		}
	}
	slices.SortFunc(list, func(x, y *Node) int { return idLess(x.ID, y.ID) })
	return list
}

type row struct {
	*Node
	deep int
}

// rows is the tree from the top down, as one reads it. What hangs under a part that was given up went with it.
func (t Tree) rows() (list []row) {
	var walk func(id string, deep int)
	walk = func(id string, deep int) {
		for _, n := range t.under(id) {
			if list = append(list, row{n, deep}); n.State != "dropped" {
				walk(n.ID, deep+1)
			}
		}
	}
	walk("", 0)
	return list
}

// overview is the whole tree on one page, one line per node. When it gets too long, first the parts that are
// finished lose their sentence, then all of them. When the names alone are too many, those that are open keep
// theirs, with all they belong to, and of the rest the upper levels.
func (t Tree) overview(all []State, limit int) string {
	rows, lines := t.rows(), map[string]string{}
	write := func(cut int) string {
		var b strings.Builder
		for _, r := range rows {
			in := strings.Repeat("  ", r.deep)
			l := in + r.ID + " " + r.Name
			if long := time.Since(r.at); (r.State == "doing" || r.State == "broken") && !r.at.IsZero() && long > 7*24*time.Hour { // arbitrary
				l += " [" + r.State + ", untouched for " + span(long) + "]"
			} else if r.State != "" {
				l += " [" + r.State + "]"
			}
			if r.Now != "" && (cut == 0 || cut == 1 && r.State != "works" && r.State != "dropped") {
				l += " " + r.Now
			}
			if w := workers(r.ID, all); len(w) > 0 {
				l += " <- " + strings.Join(w, "; ")
			}
			notes := r.fresh()
			hide := max(0, len(notes)-2) // arbitrary
			if hide > 0 {
				l += " (" + plural(hide, "new note") + " not shown)"
			}
			l += "\n"
			for _, e := range notes[hide:] {
				l += in + "  note, " + e.By + ", " + ago(e.At) + ": " + short(e.Text, 160, 0) + "\n"
			}
			lines[r.ID] = l
			b.WriteString(l)
		}
		return b.String()
	}
	for cut := range 3 {
		if s := write(cut); len([]rune(s)) <= limit {
			return s
		}
	}
	open := func(r row) int {
		if r.State == "doing" || r.State == "broken" || len(workers(r.ID, all)) > 0 || len(r.fresh()) > 0 {
			return 0
		}
		return 1
	}
	first := slices.Clone(rows)
	slices.SortStableFunc(first, func(a, b row) int { return cmp.Or(open(a)-open(b), a.deep-b.deep) })
	kept, left := map[string]bool{}, limit-30 // for the line at the end
	for _, r := range first {
		with, size := []string{}, 0
		for id := r.ID; lines[id] != "" && !kept[id]; id = t[id].Under {
			with, size = append(with, id), size+len([]rune(lines[id]))
		}
		if size > left {
			continue
		}
		left -= size
		for _, id := range with {
			kept[id] = true
		}
	}
	var b strings.Builder
	for _, r := range rows {
		if kept[r.ID] {
			b.WriteString(lines[r.ID])
		}
	}
	fmt.Fprintf(&b, "(%s not shown)\n", plural(len(rows)-len(kept), "node"))
	return b.String()
}

// Live sessions older than this are not woken by a map note. This runtime
// delivery limit does not hide the note from the project map.
const noteShown = 72 * time.Hour

// fresh are notes on a node that somebody can have missed. Age does not make a
// result irrelevant, so the overview's size limit is the only pruning point.
func (n *Node) fresh() (list []Entry) {
	for _, e := range n.Log {
		if e.Kind == "note" {
			list = append(list, e)
		}
	}
	return list
}

// wrote is what the user put on the map with their own hands, newest last.
func (t Tree) wrote() (evs []Event) {
	for _, n := range t {
		for _, e := range n.Log {
			if e.By == "user" && e.Kind != "" {
				evs = append(evs, Event{Kind: "user", At: e.At, Text: e.Text, Note: n.ID + " " + n.Name})
			}
		}
	}
	slices.SortStableFunc(evs, func(a, b Event) int { return a.At.Compare(b.At) })
	return evs[max(0, len(evs)-60):] // arbitrary
}

// card is one node in full. The newest entries matter most, so the oldest go first, each as a whole: half of one misleads.
func (t Tree) card(id string, all []State, limit int) string {
	n := t[canon(id)]
	if n == nil {
		return ""
	}
	text := n.String()
	if len([]rune(text)) > limit { // the file keeps what the state was; what was tried counts for more here
		short := *n
		short.Log = slices.DeleteFunc(slices.Clone(n.Log), func(e Entry) bool { return e.Kind == "edit" && e.By != "user" })
		size := len([]rune(short.String())) + 200 // arbitrary: for the lines that are added below
		short.Log = slices.DeleteFunc(short.Log, func(e Entry) bool {
			goes := size > limit && e.Kind != "" && e.By != "user"
			if goes {
				size -= len([]rune(e.String())) + 1
			}
			return goes
		})
		short.extra = append(slices.Clone(n.extra), fmt.Sprintf("… %d older ones left out …", len(n.Log)-len(short.Log)))
		text = short.String()
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	lines[0] = "## " + n.ID + " " + n.Name
	if w := workers(n.ID, all); len(w) > 0 {
		lines = slices.Insert(lines, 1, "at work on it: "+strings.Join(w, "; "))
	}
	if n.State == "dropped" { // the overview is silent about these, and what was tried there is still worth finding
		var gone []string
		for _, id := range slices.SortedFunc(maps.Keys(t), idLess) {
			if id != n.ID && t.within(id, n.ID) {
				gone = append(gone, id+" "+t[id].Name)
			}
		}
		if gone != nil {
			lines = slices.Insert(lines, 1, "given up with it: "+strings.Join(gone, "; "))
		}
	}
	return strings.Join(fit(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), limit, 6, 1), "\n")
}

const atWorkMax = 2 * time.Hour // arbitrary

// Sessions at work on a node right now, as the program sees it. One that was cut off never says that it stopped.
func workers(id string, all []State) (list []string) {
	for _, s := range all {
		if slices.Contains(s.Nodes, id) && s.works() && time.Since(s.Active) < atWorkMax {
			w := s.name() + ", " + ago(s.Active)
			if s.died != "" {
				w += ", its last turn ended with an error: " + s.died
			}
			list = append(list, w)
		}
	}
	return list
}

func ago(t time.Time) string {
	if d := time.Since(t); d > time.Minute {
		return span(d) + " ago"
	}
	return "just now"
}

// Ids alternate letters and digits, so an id shows where it branched off: A, A2, A2b, A2b1. A node that
// is moved keeps its id.
var idForm = regexp.MustCompile(`^[a-z]+(\d+[a-z]+)*(\d+)?$`)

func canon(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if !idForm.MatchString(id) {
		return ""
	}
	i := strings.IndexFunc(id, unicode.IsDigit)
	if i < 0 {
		i = len(id)
	}
	return strings.ToUpper(id[:i]) + id[i:]
}

// Shorter runs first, so that Z comes before AA and 9 before 10.
func idLess(a, b string) int {
	for a != "" && b != "" {
		x, y := segment(a), segment(b)
		if c := cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(strings.ToLower(x), strings.ToLower(y))); c != 0 {
			return c
		}
		a, b = a[len(x):], b[len(y):]
	}
	return cmp.Compare(len(a), len(b))
}

func segment(id string) string {
	digit := unicode.IsDigit(rune(id[0]))
	i := strings.IndexFunc(id, func(r rune) bool { return unicode.IsDigit(r) != digit })
	if i < 0 {
		return id
	}
	return id[:i]
}

// next is the first free id under a parent. Files are never deleted by the program, so an old id never
// points to a new thing. When somebody else has deleted one, what hung under it is not the new thing's.
func (t Tree) next(parent string) string {
	letters := parent == "" || unicode.IsDigit(rune(parent[len(parent)-1]))
	for i := 1; ; i++ {
		seg := strconv.Itoa(i)
		if letters {
			seg = ""
			for n := i; n > 0; n = (n - 1) / 26 {
				seg = string(rune('a'+(n-1)%26)) + seg
			}
		}
		if id := canon(parent + seg); t[id] == nil && len(t.under(id)) == 0 {
			return id
		}
	}
}
