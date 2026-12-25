package main

import (
	"context"
	_ "embed"
	"encoding/json"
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
	cardMax     = 1200
	keptMax     = 60
	growMax     = 3 * time.Minute // a call that hangs never comes back; the next stop tries again
)

// grow writes on the tree what a stretch of work came to. The outsider reads the record and says what
// changed; nobody has to remember to do it.
func grow(ctx context.Context, h host, s State, evs, parent []Event) (touched []string, err error) {
	t, all := readTree(s.Root), append(others(s), s)
	input := growPrompt + Material{Events: evs, Parent: parent}.text(atStop) + "\n# The map now\n" + t.forOutsider(s, all)
	if len(t) == 0 {
		input += "\n\n# What the project had before there was a map\n" + firstOf(atHand(s.Root), "(nothing)")
	}
	reply, err := h.ask(ctx, s.Exe, s.Model, "low", veil(input))
	if err != nil {
		return nil, err
	}
	var out struct {
		Ops  []Op
		Keep []string
	}
	if err := lastObject(reply, &out); err != nil {
		return nil, err
	}
	keepWords(out.Keep, evs)
	if len(out.Ops) == 0 {
		return nil, nil
	}
	touched, err = editTree(s.Root, s.name(), out.Ops)
	for _, o := range out.Ops {
		if o.Do == "note" {
			post(others(s), s.name(), o.ID, o.Text) // read again: a session may have begun meanwhile
		}
	}
	return touched, err
}

// atHand is what a project already has when its map is still empty: what it says about itself, its
// latest commits, and what an older agent-hub noted down.
func atHand(root string) string {
	var b strings.Builder
	for _, f := range []string{"README.md", ".agent/goal.md"} {
		if t, err := os.ReadFile(filepath.Join(root, f)); err == nil {
			fmt.Fprintf(&b, "## %s\n%s\n", f, short(string(t), 2500, 0))
		}
	}
	git := exec.Command("git", "-C", root, "log", "--format=%as %s", "-40")
	quiet(git)
	if out, err := git.Output(); err == nil && len(out) > 0 {
		fmt.Fprintf(&b, "## The latest commits\n%s", out)
	}
	notes, _ := filepath.Glob(filepath.Join(root, ".agent", "nodes", "*", "README.md"))
	for i, n := range notes {
		if i == 0 {
			b.WriteString("## Older notes, one folder each: .agent/nodes/<folder> [state] what came of it\n")
		}
		t, _ := os.ReadFile(n)
		of := func(k string) string {
			_, v, _ := strings.Cut(string(t), "\n"+k+": ")
			v, _, _ = strings.Cut(v, "\n")
			return strings.TrimSpace(v)
		}
		fmt.Fprintf(&b, "%s [%s] %s\n", filepath.Base(filepath.Dir(n)), of("status"), short(of("summary"), max(40, 36000/len(notes)), 0))
	}
	return b.String()
}

// growNow is what the background process does after a session has stopped with something done.
func growNow(h host, id string) {
	mine, before := false, time.Time{}
	s, err := change(h.name, id, func(s *State) {
		if mine = s.Acted.After(s.Grew); mine {
			before, s.Grew = s.Grew, time.Now()
		}
	})
	if err != nil || !mine {
		return
	}
	evs, parent, err := readWhole(h.read, h.origin, s.Record)
	if err != nil || len(evs) == 0 {
		return
	}
	s.Root = workedOn(evs, s.Root)
	if !canHost(s.Root) {
		return
	}
	began := time.Now()
	ctx, done := context.WithTimeout(context.Background(), growMax)
	defer done()
	ids, err := grow(ctx, h, s, evs, parent)
	note(fmt.Sprintf("%s tree: %v after %s, %v", s.name(), ids, span(time.Since(began)), err))
	change(h.name, id, func(now *State) {
		if now.Root = s.Root; err != nil {
			now.Grew = before
		}
		for _, id := range ids {
			now.on(id)
		}
	})
}

// workedOn is the project most of the edited files belong to since the user last spoke. A session may be
// opened in one place and work in another.
func workedOn(evs []Event, root string) string {
	count, best := map[string]int{}, root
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

// forOutsider is the overview and the full text of the nodes that are open or that this session is on.
func (t Tree) forOutsider(s State, all []State) string {
	if len(t) == 0 {
		return "(empty)"
	}
	b, left := t.overview(all, overviewMax), cardsMax
	var walk func(id string)
	walk = func(id string) {
		for _, n := range t.under(id) {
			if n.State == "doing" || n.State == "broken" || slices.Contains(s.Nodes, n.ID) {
				if c := t.card(n.ID, all, cardMax); left > len([]rune(c)) {
					b += "\n" + c + "\n"
					left -= len([]rune(c))
				}
			}
			walk(n.ID)
		}
	}
	walk("")
	return b
}

// post tells the sessions at work on a node what somebody has just written there. It counts as news to
// them: the outsider thinks about it, and they get it at their next action.
func post(all []State, by, node, text string) {
	for _, s := range all {
		if s.name() == by || !s.works() || time.Since(s.Active) > 2*time.Hour || !slices.Contains(s.Nodes, canon(node)) { // arbitrary
			continue
		}
		kind := map[bool]string{true: "user", false: "other"}[by == "user"]
		s, err := change(s.Host, s.ID, func(s *State) {
			s.news(kind, "on "+canon(node)+" of the project's map: "+text)
			s.News[len(s.News)-1].From = by
		})
		if err == nil {
			think(s)
		}
	}
}

// lastObject reads the JSON object out of a reply that may have words around it.
func lastObject(s string, v any) error {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return errors.New("no answer in: " + tail(s, 200))
	}
	return json.Unmarshal([]byte(s[i:j+1]), v)
}

// said reports whether the user really wrote these words. Spaces and punctuation do not count: a model that
// copies a sentence likes to put its own kind of comma into it.
func said(quote string, evs []Event) bool {
	q := squeeze(quote)
	return q != "" && slices.ContainsFunc(evs, func(e Event) bool { return e.human() && strings.Contains(squeeze(e.Text), q) })
}

func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// What the user said that holds for any work of theirs. Copied, never reworded; they can edit the file.
func wordsFile() string { return filepath.Join(filepath.Dir(liveDir()), "words.md") }

func keptWords() []string { list, _ := loadWords(); return list }

func loadWords() (list []string, err error) {
	b, err := slurp(wordsFile())
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "- ") {
			list = append(list, l)
		}
	}
	return list, err
}

func keepWords(quotes []string, evs []Event) error {
	quotes = slices.DeleteFunc(quotes, func(q string) bool { return !said(q, evs) })
	if len(quotes) == 0 {
		return nil
	}
	return locked(wordsFile()+".lock", func() error {
		list, err := loadWords()
		if err != nil {
			return err
		}
		for _, q := range quotes {
			if !strings.Contains(squeeze(strings.Join(list, " ")), squeeze(q)) {
				list = append(list, "- "+time.Now().Format("2006-01-02")+" "+oneLine(q))
			}
		}
		list = list[max(0, len(list)-keptMax):]
		return replaceFile(wordsFile(), []byte("What you said that holds for all your work. Copied word for word by agent-hub; delete or edit any line.\n\n"+strings.Join(list, "\n")+"\n"))
	})
}
