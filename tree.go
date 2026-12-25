package main

import (
	"cmp"
	"errors"
	"fmt"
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
	Log   []Entry

	extra []string // head lines a person wrote that we do not know; written back untouched
}

type Entry struct {
	At   time.Time
	Kind string // tried, note, edit; empty: a line a person wrote, kept as it is
	By   string // claude/11111111, codex/22222222, user
	Text string
}

// Op is one change. Ids made up in an "add" may be used by the ops that follow it.
type Op struct {
	Do, ID, In, Name, Why, State, Now string
	Where                             []string
	What, Result, Text                string
}

type Tree map[string]*Node // by id

var states = []string{"todo", "doing", "works", "broken", "dropped"}

const stamp = "2006-01-02 15:04"

// The overview shows a name with its state behind it; small models copy both.
var stateTail = regexp.MustCompile(`\s*\[(todo|doing|works|broken|dropped)\]\s*$`)

var entryLine = regexp.MustCompile(`^- (\d{4}-\d\d-\d\d \d\d:\d\d) (tried|note|edit), (\S+): (.*)$`)

func treeDir(root string) string { return filepath.Join(root, ".agent-hub", "tree") }

func parseNode(id, text string) *Node {
	n, head := &Node{ID: id}, true
	field := map[string]*string{"under": &n.Under, "state": &n.State, "now": &n.Now, "why": &n.Why, "where": &n.Where}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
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
	n.Under = canon(n.Under)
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
	for _, kv := range [][2]string{{"under", n.Under}, {"state", n.State}, {"now", n.Now}, {"why", n.Why}, {"where", n.Where}} {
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

func readTree(root string) Tree { t, _ := loadTree(root); return t }

// loadTree fails when a node cannot be read now: a new one would get its number and be written over it.
func loadTree(root string) (t Tree, err error) {
	t = Tree{}
	if root == "" {
		return t, nil
	}
	fs, _ := filepath.Glob(filepath.Join(treeDir(root), "*.md"))
	for _, f := range fs {
		text, e := slurp(f)
		if e != nil {
			err = e
		} else if text != nil { // nil: somebody has just deleted it
			id := canon(strings.TrimSuffix(filepath.Base(f), ".md"))
			t[id] = parseNode(id, string(text))
		}
	}
	return t, err
}

// editTree applies the ops one after the other and returns the ids they touched. An op about a node
// that does not exist, or with a state we do not know, is left out: a wrong word must not lose the rest.
func editTree(root, by string, ops []Op) (touched []string, err error) {
	if !canHost(root) {
		return nil, errors.New("no tree here: not inside a project")
	}
	dir := treeDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	// The tree quotes the user. It stays out of git until somebody decides otherwise.
	if ign := filepath.Join(root, ".agent-hub", ".gitignore"); !exists(ign) {
		addProject(root)
		os.WriteFile(ign, []byte("# The tree quotes people. Delete this file to share it through git.\n*\n"), 0o644)
	}
	err = locked(filepath.Join(dir, ".lock"), func() error {
		t, err := loadTree(root)
		if err != nil {
			return err
		}
		given := map[string]string{}
		find := func(id string) *Node { return t[canon(firstOf(given[id], id))] }
		for _, o := range ops {
			n, up := find(o.ID), find(o.In)
			switch {
			case o.Do == "add" && o.Name != "" && given[o.ID] == "":
				under := ""
				if up != nil {
					under = up.ID
				}
				n = &Node{ID: t.next(under), Under: under}
				t[n.ID], given[o.ID] = n, n.ID
				n.set(o, by)
			case n == nil:
				continue
			case o.Do == "change":
				if up != nil && !t.within(up.ID, n.ID) {
					n.Under = up.ID
				}
				n.set(o, by)
			case o.Do == "tried" && o.What != "":
				text := o.What + " → " + o.Result
				if o.Why != "" {
					text += " (" + o.Why + ")"
				}
				n.Log = append(n.Log, Entry{time.Now(), "tried", by, text})
			case o.Do == "note" && o.Text != "":
				n.Log = append(n.Log, Entry{time.Now(), "note", by, o.Text})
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
// outsider takes it as their word.
func (n *Node) set(o Op, by string) {
	var did []string
	for _, f := range []struct {
		name string
		to   *string
		val  string
	}{{"name", &n.Name, stateTail.ReplaceAllString(o.Name, "")}, {"state", &n.State, o.State}, {"now", &n.Now, o.Now}, {"why", &n.Why, o.Why}, {"where", &n.Where, strings.Join(o.Where, "; ")}} {
		if f.val == "" || f.val == *f.to || f.name == "state" && !slices.Contains(states, f.val) {
			continue
		}
		*f.to = f.val
		did = append(did, f.name+" is now "+f.val)
	}
	if by == "user" && len(did) > 0 {
		n.Log = append(n.Log, Entry{time.Now(), "edit", by, strings.Join(did, "; ")})
	}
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

// overview is the whole tree on one page, one line per node. When it gets too long, first the parts
// that are finished lose their sentence, then all of them, then the deepest levels go.
func (t Tree) overview(all []State, limit int) string {
	show := func(cut, deep int) string {
		var b strings.Builder
		hidden := 0
		var walk func(id string, d int)
		walk = func(id string, d int) {
			for _, n := range t.under(id) {
				if d >= deep || d > 50 {
					hidden++
					continue
				}
				b.WriteString(strings.Repeat("  ", d) + n.ID + " " + n.Name + " [" + firstOf(n.State, "todo") + "]")
				if n.Now != "" && (cut == 0 || cut == 1 && n.State != "works" && n.State != "dropped") {
					b.WriteString(" " + n.Now)
				}
				if w := workers(n.ID, all); len(w) > 0 {
					b.WriteString(" <- " + strings.Join(w, "; "))
				}
				b.WriteString("\n")
				if cut < 2 {
					for _, e := range n.fresh() {
						b.WriteString(strings.Repeat("  ", d+1) + "note, " + e.By + ", " + ago(e.At) + ": " + short(e.Text, 160, 0) + "\n")
					}
				}
				walk(n.ID, d+1)
			}
		}
		walk("", 0)
		if hidden > 0 {
			fmt.Fprintf(&b, "(%s with deeper ones not shown)\n", plural(hidden, "node"))
		}
		return b.String()
	}
	s := show(0, 50)
	for _, w := range [][2]int{{1, 50}, {2, 50}, {2, 4}, {2, 3}, {2, 2}} {
		if len([]rune(s)) <= limit {
			break
		}
		s = show(w[0], w[1])
	}
	return s
}

// fresh are the last notes on a node that nobody can have missed for long.
func (n *Node) fresh() (list []Entry) {
	for _, e := range n.Log {
		if e.Kind == "note" && time.Since(e.At) < 72*time.Hour { // arbitrary
			list = append(list, e)
		}
	}
	return list[max(0, len(list)-2):]
}

// wrote is what the user put on the map with their own hands, newest last.
func (t Tree) wrote() (evs []Event) {
	for _, n := range t {
		for _, e := range n.Log {
			if e.By == "user" && e.Kind != "" {
				evs = append(evs, Event{Kind: "user", At: e.At, Text: n.ID + " " + n.Name + ": " + e.Text})
			}
		}
	}
	slices.SortStableFunc(evs, func(a, b Event) int { return a.At.Compare(b.At) })
	return evs[max(0, len(evs)-12):] // arbitrary
}

// card is one node in full. The newest entries matter most, so the oldest go first.
func (t Tree) card(id string, all []State, limit int) string {
	n := t[canon(id)]
	if n == nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(n.String()), "\n")
	lines[0] = "## " + n.ID + " " + n.Name
	if w := workers(n.ID, all); len(w) > 0 {
		lines = append(lines[:1], append([]string{"at work on it: " + strings.Join(w, "; ")}, lines[1:]...)...)
	}
	return strings.Join(fit(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), limit, 6, 1), "\n")
}

// Sessions at work on a node right now, as the program sees it.
func workers(id string, all []State) (list []string) {
	for _, s := range all {
		if slices.Contains(s.Nodes, id) && time.Since(s.Active) < 2*time.Hour { // arbitrary
			list = append(list, s.name()+", "+ago(s.Active))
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
// points to a new thing.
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
		if id := canon(parent + seg); t[id] == nil {
			return id
		}
	}
}
