package main

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

//go:embed prompts/grow.md
var growPrompt string

// All arbitrary. The overview has to fit into what a host hands to a session in one piece.
const (
	overviewMax = 9000
	cardsMax    = 6000
	cardMax     = 2400
	keptMax     = 60
	growMax     = 3 * time.Minute // a call that hangs never comes back; the next stop tries again
)

// grow writes on the tree what a stretch of work came to. The outsider reads the record and says what
// changed; nobody has to remember to do it.
func grow(ctx context.Context, h host, s State, evs, parent []Event) (touched []string, err error) {
	t, all := readTree(s.Root), append(others(s), s)
	input := growPrompt + Material{Events: evs, Parent: parent, Kept: keptWords(), Wrote: t.wrote(), Since: &s.Grew}.text(atStop) + "\n# The map now, kept in " + treeDir(s.Root) + "\n" + t.forOutsider(s, all)
	if len(t) == 0 {
		input += "\n\n# What the project had before there was a map\n" + firstOf(atHand(s.Root), "(nothing)")
	}
	reply, err := h.ask(ctx, s.Exe, s.Model, "low", veil(input))
	if err != nil {
		return nil, err
	}
	var out struct {
		Ops  []Op
		Keep many[string]
	}
	if err := object(reply, &out); err != nil || out.Ops == nil {
		return nil, cmp.Or(err, errors.New("no list of changes in: "+tail(reply, 200)))
	}
	keepWords(out.Keep, evs)
	if len(out.Ops) == 0 {
		return nil, nil
	}
	var gone []string
	top := t.under("")
	for i, o := range out.Ops {
		n := t.find(o.ID)
		switch {
		case n != nil: // somebody may have changed it on the page meanwhile
			out.Ops[i].Was = map[string]string{"name": n.Name, "state": n.State, "now": n.Now, "why": n.Why, "where": n.Where}
			if o.State == "dropped" && n.State != o.State {
				gone = append(gone, n.Name)
			}
		case o.Do == "tried" && len(top) == 1 && !slices.ContainsFunc(out.Ops, func(a Op) bool { return a.Do == "add" && a.ID == o.ID }):
			out.Ops[i].ID = top[0].ID // nobody knows that part, but what was found must not get lost
		}
	}
	touched, err = editTree(s.Root, s.name(), out.Ops)
	if err == nil && gone != nil { // from now on sessions leave these alone
		showLater(h, Call{Session: s.ID}, "agent-hub: on the project's map this counts as given up now: "+strings.Join(gone, ", ")+". If that is wrong, say so.")
	}
	for _, o := range out.Ops {
		if n := t.find(o.ID); n != nil && o.Do == "note" {
			post(others(s), s.name(), n.ID, o.Text) // read again: a session may have begun meanwhile
		}
	}
	return touched, err
}

// atHand is what a project already has when its map is still empty: what it says about itself, or at least
// what is in it, its latest commits, and what an older agent-hub noted down.
func atHand(root string) string {
	var b strings.Builder
	for _, f := range []struct {
		name      string
		head, end int // arbitrary
	}{{"README.md", 2500, 0}, {".agent/goal.md", 2500, 0}, {".agent/lessons.md", 3000, 3000}} { // the latest lessons are at the end
		if t, err := os.ReadFile(filepath.Join(root, f.name)); err == nil {
			fmt.Fprintf(&b, "## %s\n%s\n", f.name, short(string(t), f.head, f.end))
		}
	}
	if !exists(filepath.Join(root, "README.md")) {
		var names []string
		files, _ := os.ReadDir(root)
		for _, f := range files {
			if !strings.HasPrefix(f.Name(), ".") {
				names = append(names, f.Name()+map[bool]string{true: "/"}[f.IsDir()])
			}
		}
		if more := len(names) - 60; more > 0 { // arbitrary
			names = append(names[:60], fmt.Sprintf("and %d more", more))
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, "## In the folder\n%s\n", strings.Join(names, "\n"))
		}
	}
	git := exec.Command("git", "-C", root, "log", "--format=%as %s", "-40") // arbitrary
	quiet(git)
	if out, err := git.Output(); err == nil && len(out) > 0 {
		fmt.Fprintf(&b, "## The latest commits\n%s", out)
	}
	notes, _ := filepath.Glob(filepath.Join(root, ".agent", "nodes", "*", "README.md"))
	for i, n := range notes {
		if i == 0 {
			fmt.Fprintf(&b, "## Older notes, one folder each: .agent/nodes/<folder> [state, last changed; today is %s] what came of it\n", time.Now().Format("2006-01-02"))
		}
		t, _ := os.ReadFile(n)
		of := func(k string) string {
			_, v, _ := strings.Cut(string(t), "\n"+k+": ")
			v, _, _ = strings.Cut(v, "\n")
			return strings.TrimSpace(v)
		}
		state := of("status")
		if at := head(of("updated"), len("2006-01-02")); at != "" {
			state += ", " + at
		}
		fmt.Fprintf(&b, "%s [%s] %s\n", filepath.Base(filepath.Dir(n)), state, short(of("summary"), max(40, 36000/len(notes)), 0)) // arbitrary
	}
	return b.String()
}

// growNow is what the background process does after a session has stopped with something done.
func growNow(h host, id string) {
	mine, began := false, time.Now()
	s, err := change(h.name, id, func(s *State) {
		if mine = s.Acted.After(s.Grew) && began.Sub(s.Grows) > growMax+time.Minute; mine { // it may have been killed the last time
			s.Grows = began
		}
	})
	if err != nil || !mine {
		return
	}
	defer change(h.name, id, func(s *State) { s.Grows = time.Time{} })
	evs, parent, err := readWhole(h.read, h.origin, s.Record)
	if err != nil || len(evs) == 0 {
		return
	}
	s.Root = workedOn(evs, s.Root)
	if !canHost(s.Root) {
		return
	}
	ctx, done := context.WithTimeout(context.Background(), growMax)
	defer done()
	ids, err := grow(ctx, h, s, evs, parent)
	note(fmt.Sprintf("%s tree: %v after %s, %v", s.name(), ids, span(time.Since(began)), err))
	change(h.name, id, func(now *State) {
		if now.Root = s.Root; err == nil {
			now.Grew = began
		}
		for _, id := range ids {
			now.on(id)
		}
	})
}

// workedOn is the project most of the edited files belong to since the user last spoke. A session may be
// opened in one place and work in another.
func workedOn(evs []Event, root string) string {
	count, best := map[string]int{}, firstOf(projectRoot(root), root) // another clone may have got a tree since
	for _, e := range evs {
		if e.human() {
			clear(count)
		}
		if e.Kind == "edit" && filepath.IsAbs(e.Text) {
			if r := projectRoot(filepath.Dir(e.Text)); r != "" && canHost(r) {
				count[r]++
			}
		}
	}
	for r, n := range count {
		if n > count[best] {
			best = r
		}
	}
	return best
}

// forOutsider is the overview and the full text of the nodes that this session is on, then of the others that are open. Of its own
// it also has what sessions no longer get to see: nobody else could say again what still holds of that.
func (t Tree) forOutsider(s State, all []State) string {
	if len(t) == 0 {
		return "(empty)"
	}
	b, left := t.overview(all, overviewMax), cardsMax
	for _, own := range []bool{true, false} {
		for _, r := range t.rows() {
			c, old := t.card(r.ID, all, cardMax), ""
			if slices.Contains(s.Nodes, r.ID) != own || !own && r.State != "doing" && r.State != "broken" || left <= len([]rune(c)) {
				continue
			}
			left -= len([]rune(c))
			b += "\n" + c + "\n"
			for _, e := range t[r.ID].Log {
				if own && e.Kind != "edit" && !strings.Contains(c, e.String()) {
					old += e.String() + "\n"
				}
			}
			if old != "" {
				b += "No longer shown to sessions:\n" + tail(old, cardMax) + "\n"
			}
		}
	}
	return b
}

// post gives the sessions on a node what somebody has just written there, and returns those that are at work now.
// The host does not bring it to them: they get the words at their next action, and the outsider thinks about it.
func post(all []State, by, node, text string) (to []string) {
	for _, s := range all {
		if s.name() == by || time.Since(s.Active) > noteShown || !slices.Contains(s.Nodes, canon(node)) {
			continue
		}
		kind := map[bool]string{true: "user", false: "other"}[by == "user"]
		s, err := change(s.Host, s.ID, func(s *State) {
			s.news(kind, "on "+canon(node)+" of the project's map: "+text)
			s.News[len(s.News)-1].From = by
			s.Left = append(s.Left, node+", from "+by+": "+text)
		})
		if err == nil && s.works() && time.Since(s.Active) < atWorkMax {
			to = append(to, s.name())
			think(s)
		}
	}
	return to
}

func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// What the user said that holds for any work of theirs. Copied, never reworded. The file is theirs: the
// program only ever adds a line at the end. It keeps its own record of those, so that one they have taken
// out does not come back.
func wordsFile() string  { return filepath.Join(filepath.Dir(liveDir()), "words.md") }
func copiedFile() string { return filepath.Join(filepath.Dir(liveDir()), "words-copied.txt") }

const wordsHead = "What you said that holds for all your work. Copied word for word by agent-hub; delete or edit any line."

// keptWords are all the lines they wrote or changed there, and the latest copies.
func keptWords() (list []string) {
	b, _ := slurp(wordsFile())
	ours, _ := slurp(copiedFile())
	copies := 0
	for _, l := range slices.Backward(strings.Split(strings.ReplaceAll(string(b), "\ufeff", ""), "\n")) {
		l = strings.TrimSpace(l)
		if l == "" || l == wordsHead {
			continue
		}
		if strings.Contains("\n"+string(ours), "\n"+l+"\n") {
			if copies++; copies > keptMax {
				continue
			}
		}
		list = append(list, l)
	}
	slices.Reverse(list)
	return list
}

func keepWords(quotes []string, evs []Event) error {
	quotes = slices.DeleteFunc(quotes, func(q string) bool {
		_, by, ok := whose(q, evs)
		return !ok || by != "" // only their own words
	})
	if len(quotes) == 0 {
		return nil
	}
	return locked(wordsFile()+".lock", func() error {
		b, e1 := slurp(wordsFile())
		ours, e2 := slurp(copiedFile())
		if err := errors.Join(e1, e2); err != nil {
			return err
		}
		text, added := string(b), ""
		theirs := strings.ReplaceAll(text, wordsHead, "")
		if len(ours) == 0 { // older versions kept no record: what is there is what they copied
			ours = []byte(theirs)
		}
		for _, q := range quotes {
			if !strings.Contains(squeeze(string(ours)+theirs+added), squeeze(q)) {
				added += "- " + time.Now().Format("2006-01-02") + " " + oneLine(q) + "\n"
			}
		}
		switch {
		case added == "":
			return nil
		case text == "":
			text = wordsHead + "\n\n"
		case !strings.HasSuffix(text, "\n"):
			text += "\n"
		}
		if err := replaceFile(wordsFile(), []byte(text+added)); err != nil {
			return err
		}
		return replaceFile(copiedFile(), []byte(string(ours)+"\n"+added))
	})
}
