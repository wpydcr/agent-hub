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
	"regexp"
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
	growMax     = 3 * time.Minute // a call that hangs never comes back; it is tried again later
	mapAge      = 14 * 24 * time.Hour
)

// grow writes on the tree what a stretch of work came to. The outsider reads the record and says what
// changed; nobody has to remember to do it.
func grow(ctx context.Context, h host, s State, evs, parent []Event) (touched []string, err error) {
	if !canHost(s.Root) {
		return nil, nil
	}
	evs, parent = only(evs, s.Root), only(parent, s.Root)
	t, all := readTree(s.Root), append(others(s), s)
	input := ForMap{Events: evs, Parent: parent, Kept: keptWords(), Here: saidHere(s.Root), Wrote: t.wrote(), Since: s.Grew}.String() + "\n# The map now, kept in " + treeDir(s.Root) + "\n" + t.forOutsider(s, all)
	if len(t) == 0 {
		input += "\n\n# What the project had before there was a map\n" + firstOf(atHand(s.Root), "(nothing)")
	}
	reply, err := h.ask(ctx, s, s.Model, "low", veil(growPrompt), veil(input))
	if err != nil {
		return nil, err
	}
	var out struct {
		Ops  []Op
		Keep many[string]
		Here many[string] `json:"keep_here"`
	}
	if err := object(reply, &out); err != nil || out.Ops == nil {
		return nil, cmp.Or(err, errors.New("no list of changes in: "+tail(reply, 200)))
	}
	keepWords(out.Keep, evs)
	keepIn(hereFile(s.Root), hereHead, out.Here, evs)
	if len(out.Ops) == 0 {
		return nil, nil
	}
	var gone []string
	top := t.under("")
	for i, o := range out.Ops {
		n := t.find(o.ID)
		switch {
		case n != nil: // somebody may have changed it on the page meanwhile
			out.Ops[i].Was = map[string]string{"name": n.Name, "state": n.State, "now": n.Now, "why": n.Why, "where": n.Where, "needs": n.Needs}
			if o.State == "dropped" && n.State != o.State {
				gone = append(gone, n.Name)
			}
		case o.Do == "tried" && len(top) == 1 && !slices.ContainsFunc(out.Ops, func(a Op) bool { return a.Do == "add" && a.ID == o.ID }):
			out.Ops[i].ID = top[0].ID // nobody knows that part, but what was found must not get lost
		}
	}
	if touched, err = editTree(s.Root, s.name(), out.Ops); err != nil { // nobody hears of what is not on the map
		return touched, err
	}
	if gone != nil { // from now on sessions leave these alone
		showLater(h, s.ID, "agent-hub: on the project's map this counts as given up now: "+strings.Join(gone, ", ")+". If that is wrong, say so.")
	}
	for _, o := range out.Ops {
		if n := t.find(o.ID); n != nil && o.Do == "note" {
			post(others(s), s.name(), n.ID, o.Text) // read again: a session may have begun meanwhile
		}
	}
	return touched, nil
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

// upToDate has what the other sessions of a project got done put on its map, and says whether somebody is at that. It is asked when
// somebody is about to read the map, and at no other time: of the updates that were made as the work went on, two in three were
// overwritten by the next one before anybody had read them.
func upToDate(me State) bool {
	list := onProject(me)
	slices.SortFunc(list, func(a, b State) int { return b.Active.Compare(a.Active) })
	begun := 0
	for _, o := range list {
		if begun < behindMax && o.grows() && launch("grow", o.Host, o.ID) == nil {
			begun++
		}
	}
	return begun > 0 || beingWritten(me)
}

func beingWritten(me State) bool { return slices.ContainsFunc(onProject(me), State.isPut) }

var mapWait = 90 * time.Second // measured: of 403 updates, 99 in 100 took 81 s or less

// waitForMap is for whoever has asked for the map and can wait. The process that writes takes a moment before it says that it is at it.
func waitForMap(me State) {
	began := time.Now()
	if !upToDate(me) {
		return
	}
	// In this order: asked the other way round, one that begins in between is seen by neither.
	for time.Since(began) < mapWait && (time.Since(began) < 5*time.Second && slices.ContainsFunc(onProject(me), State.grows) || beingWritten(me)) {
		time.Sleep(200 * time.Millisecond)
	}
}

// notOnMap names those whose work the map does not have, so that nobody takes an old one for new: an update can fail, it takes a while,
// and there is one an hour at most.
func notOnMap(me State) string {
	var who []string
	for _, o := range onProject(me) {
		switch {
		case !o.Acted.After(o.Grew):
		case o.Grew.IsZero():
			who = append(who, o.name())
		default:
			who = append(who, o.name()+" since "+o.Grew.Local().Format("01-02 15:04"))
		}
	}
	if len(who) == 0 {
		return ""
	}
	slices.Sort(who)
	if more := len(who) - 3; more > 0 { // arbitrary
		who = append(who[:3], fmt.Sprintf("%d more", more))
	}
	return "Not on this map yet, what these did: " + strings.Join(who, ", ") + "."
}

// onProject are the other sessions that have worked on a project. What one of them did stands on no map while nobody reads it, so they
// count for longer than those that somebody may want to talk to.
func onProject(me State) []State {
	if !canHost(me.Root) {
		return nil
	}
	return slices.DeleteFunc(sessions(mapAge), func(s State) bool { return s.ID == me.ID || s.Root == "" || !samePath(s.Root, me.Root) })
}

// lacksMap: it has not been given the one of this project yet.
func (s State) lacksMap(root string) bool {
	return canHost(root) && !slices.ContainsFunc(s.Maps, func(m string) bool { return samePath(m, root) })
}

// isPut: somebody is putting what it did on the map. Whoever has been at it for longer than that takes was killed.
func (s State) isPut() bool {
	return !s.Unput && s.Acted.After(s.Grew) && !s.Grows.IsZero() && time.Since(s.Grows) < growMax
}

// grows says whether what a session got done has to go on the map when somebody wants to read that: once an hour at most. An attempt
// that failed counts too: Grows stays then.
func (s State) grows() bool {
	return s.unwritten() && time.Since(s.Grew) > time.Hour && time.Since(s.Grows) > time.Hour
}

// unwritten: it got something done that is not on the map, and nobody is at it. Whoever was may have been killed.
func (s State) unwritten() bool {
	return s.Acted.After(s.Grew) && time.Since(s.Grows) > growMax+time.Minute
}

// growNow is what the background process does.
func growNow(h host, id string) {
	mine, began := false, time.Now()
	s, err := change(h.name, id, func(s *State) {
		if mine = s.unwritten(); mine {
			s.Grows, s.Unput = began, false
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
	ctx, done := context.WithTimeout(context.Background(), growMax)
	defer done()
	ids, err := grow(ctx, h, s, evs, parent)
	note(fmt.Sprintf("%s tree: %v after %s, %v", s.name(), ids, span(time.Since(began)), err))
	change(h.name, id, func(now *State) {
		now.Root, now.Unput = s.Root, err != nil
		if err == nil { // else Grows stays, and nobody tries again for an hour
			now.Grew, now.Grows = began, time.Time{}
		}
		for _, id := range ids {
			now.on(id)
		}
	})
}

// workedOn is the project most of the edited files belong to since the user last spoke. A session may be
// opened in one place and work in another.
func workedOn(evs []Event, root string) string {
	count, of, best := map[string]int{}, map[string]string{}, root
	for _, e := range evs {
		if e.human() {
			clear(count)
		}
		if e.Kind == "edit" && filepath.IsAbs(e.Text) {
			dir := filepath.Dir(e.Text)
			r, known := of[dir]
			if !known { // the same few folders thousands of times
				if r = projectRoot(dir); !canHost(r) {
					r = ""
				}
				of[dir] = r
			}
			if r != "" {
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
// The host does not bring it to them: they get the words at their next action. Nobody is asked about it and nobody is woken for it.
func post(all []State, by, node, text string) (to []string) {
	text = veil(text)
	for _, s := range all {
		if s.name() == by || time.Since(s.Active) > noteShown || !slices.Contains(s.Nodes, canon(node)) {
			continue
		}
		s, err := change(s.Host, s.ID, func(s *State) {
			s.Left = append(s.Left, node+", from "+by+": "+text)
		})
		if err == nil && s.works() && time.Since(s.Active) < atWorkMax {
			to = append(to, s.name())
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
func wordsFile() string { return filepath.Join(filepath.Dir(liveDir()), "words.md") }

func copied(file string) string { return strings.TrimSuffix(file, ".md") + "-copied.txt" }

const (
	wordsNote = "Copied word for word by agent-hub; delete or edit any line."
	wordsHead = "What you said that holds for all your work. " + wordsNote
)

// A line of ours begins with the day they said it.
var dated = regexp.MustCompile(`^- (\d{4}-\d\d-\d\d) `)

func keptWords() []string { return keptIn(wordsFile(), wordsHead) }
func keepWords(quotes []string, evs []Event) error {
	return keepIn(wordsFile(), wordsHead, quotes, evs)
}

// keptIn are all the lines they wrote or changed there, and the latest copies: those they said last, whenever they were copied.
func keptIn(file, title string) (list []string) {
	b, _ := slurp(file)
	ours, _ := slurp(copied(file))
	var copies []string
	for l := range strings.SplitSeq(strings.ReplaceAll(string(b), "\ufeff", ""), "\n") {
		if l = strings.TrimSpace(l); l == "" || l == title {
			continue
		}
		if list = append(list, l); strings.Contains("\n"+string(ours), "\n"+l+"\n") {
			copies = append(copies, l)
		}
	}
	slices.SortStableFunc(copies, func(a, b string) int { return strings.Compare(dated.FindString(a), dated.FindString(b)) })
	copies = copies[:max(0, len(copies)-keptMax)]
	return slices.DeleteFunc(list, func(l string) bool { return slices.Contains(copies, l) })
}

func keepIn(file, title string, quotes []string, evs []Event) error {
	var theirOwn, days []string
	for _, q := range quotes {
		if as, by, ok := whose(q, evs); ok && by == "" { // only their own words
			theirOwn, days = append(theirOwn, as), append(days, dayOf(q, evs))
		}
	}
	if len(theirOwn) == 0 {
		return nil
	}
	return locked(file+".lock", func() error {
		b, e1 := slurp(file)
		ours, e2 := slurp(copied(file))
		if err := errors.Join(e1, e2); err != nil {
			return err
		}
		text, added := string(b), ""
		theirs := strings.ReplaceAll(text, title, "")
		if len(ours) == 0 { // older versions kept no record: what is there is what they copied
			ours = []byte(theirs)
		}
		for i, q := range theirOwn {
			if !strings.Contains(squeeze(string(ours)+theirs+added), squeeze(q)) {
				added += "- " + days[i] + " " + oneLine(q) + "\n"
			}
		}
		switch {
		case added == "":
			return nil
		case text == "":
			text = title + "\n\n"
		case !strings.HasSuffix(text, "\n"):
			text += "\n"
		}
		if err := replaceFile(file, []byte(text+added)); err != nil {
			return err
		}
		return replaceFile(copied(file), []byte(string(ours)+"\n"+added))
	})
}

// dayOf is when they said something, the last time if they said it more than once.
func dayOf(quote string, evs []Event) string {
	at := time.Now()
	for _, piece := range append([]string{quote}, gaps.Split(quote, -1)...) {
		for _, e := range slices.Backward(evs) {
			if !e.human() {
				continue
			}
			if _, to := find(e.Text, piece); to > 0 {
				if !e.At.IsZero() {
					at = e.At
				}
				return at.Local().Format("2006-01-02")
			}
		}
	}
	return at.Format("2006-01-02")
}
