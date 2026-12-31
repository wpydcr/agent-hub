package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// What the outsider reads. The user's words are copied, the session's actions are counted, results
// are shown as they were. Nothing is judged here.

// All limits here are arbitrary; most real sessions stay below them. The words come first: of what
// the session did, a fifth of the text gave the same answers in half the time.
const (
	wordsMax = 30000
	stepsMax = 3500
	toldMax  = 9000
	actsMax  = 16000 // of ten minutes' work at the median two commands in three stay whole
	actsSeen = 600   // so many actions at most, or a session of weeks does not fit into any question
	madeMax  = 2000

	requestsMax = 20000 // for a look at a session
	repliesMax  = 5500  // what the session said in between
	lookMaxActs = 20000 // a hundred for each action: with fewer nothing is left of them
	replyMax    = 12000
)

// Material is what the outsider gets to see, for a look at a session or for the map.
type Material struct {
	Events  []Event   // the whole conversation, oldest first
	Project string    // project records for reference, never a source of assignments
	Dir     string    // where files the user named by their name alone are; empty: do not look on the disk
	Child   bool      // another session has launched it
	Looked  time.Time // when somebody last looked at what the session does
	Below   []string  // at a stop: how the sessions it launched are doing
	Helpers []string  // at a stop: helpers still at work, with what they were given
	Running []string  // at a stop: commands still going
	Broke   bool      // at a stop: an error ended the turn
	Here    []Event   // what they said about the project in other sessions
	Gaps    []string  // what it was sent back for since they last spoke
	Shared  []string  // what it was told since then that others could do
}

// material is what there is to say about a session at any look.
func (s State) material(evs []Event, t Tree) Material {
	m := Material{Events: evs, Project: projectContext(s, t), Dir: firstOf(s.Dir, s.Root), Child: s.child() || task(evs) != nil, Looked: s.Work.At, Gaps: s.Gaps, Shared: s.Shared}
	m.Here = slices.DeleteFunc(saidHere(s.Root), func(e Event) bool { // those of this session stand in it
		return slices.ContainsFunc(evs, func(x Event) bool { return x.human() && strings.Contains(squeeze(x.Text), squeeze(e.Text)) })
	})
	return m
}

var (
	spaces = regexp.MustCompile(`\s*\n\s*`)
	pasted = regexp.MustCompile(`(?s)<pasted_content[^>]*>(.*?)</pasted_content[^>]*>`)
	setsUp = regexp.MustCompile(`(?i)^[(\s]*(?:(?:(?:cd|pushd|set-location|export|set)\s[^;\n]*?|\$(?:erroractionpreference|progresspreference|outputencoding|env:\w+)\s*=[^;\n]*?|\[[\w.]+\]::\w+\s*=[^;\n]*?)\s*(?:&&|;|\n)\s*)+`)
)

// A step is named by the label the session gave it, or by the command without what only gets things ready.
func (e Event) title() string {
	if e.Kind == "use" {
		return strings.TrimPrefix(e.Note, "_") + " " + e.Text
	}
	t := firstOf(e.Note, setsUp.ReplaceAllString(e.Text, ""), e.Text)
	if e.Kind == "dispatch" && (e.Work == "card" || e.OK != nil && !*e.OK) {
		return "nobody started on: " + t
	}
	return t
}

func (e Event) file() string { return filepath.Base(strings.ReplaceAll(e.Text, `\`, "/")) }

// One line; when too long, keep the head and the end. How much of a text is kept is arbitrary, here and wherever
// short, head or tail is called.
func short(s string, head, end int) string {
	s = pasted.ReplaceAllStringFunc(s, func(m string) string {
		b := []rune(strings.TrimSpace(pasted.FindStringSubmatch(m)[1]))
		if len(b) > 700 {
			b = slices.Concat(b[:450], []rune(fmt.Sprintf(" …%d characters left out… ", len(b)-650)), b[len(b)-200:])
		}
		return "<pasted: " + string(b) + ">"
	})
	r := []rune(spaces.ReplaceAllString(strings.TrimSpace(s), " / "))
	if len(r) <= head+end+10 {
		return string(r)
	}
	return string(r[:head]) + " … " + string(r[len(r)-end:])
}

func clock(t time.Time) string { return t.Local().Format("01-02 15:04") }

func span(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < 90*time.Minute:
		return fmt.Sprintf("%d min", int(d.Minutes()+0.5))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1f h", d.Hours())
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24+0.5))
}

func (e Event) mark() string {
	switch {
	case e.OK == nil:
		return ""
	case e.Barred:
		return "refused by the host's own check: "
	case *e.OK:
		return "ok: "
	}
	return "failed: "
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	if strings.HasSuffix(one, "ch") {
		return fmt.Sprintf("%d %ses", n, one)
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// most counts names and lists those that come up most.
func most(names []string) string {
	count, order := map[string]int{}, []string{}
	for _, n := range names {
		if count[n]++; count[n] == 1 {
			order = append(order, n)
		}
	}
	slices.SortStableFunc(order, func(a, b string) int { return count[b] - count[a] })
	var l []string
	for _, n := range order[:min(6, len(order))] {
		if count[n] > 1 {
			n = fmt.Sprintf("%s ×%d", n, count[n])
		}
		l = append(l, n)
	}
	s := strings.Join(l, ", ")
	if len(order) > 6 {
		s += fmt.Sprintf(" and %d more", len(order)-6)
	}
	return s
}

// What happened in one stretch, counted.
func counted(evs []Event) string {
	var runs, bad, peers, reports, rang int
	var files, used, sent, broke []string
	for _, e := range evs {
		switch e.Kind {
		case "edit":
			files = append(files, e.file())
		case "use":
			used = append(used, strings.TrimPrefix(e.Note, "_"))
		case "error":
			broke = append(broke, "a turn ended with an error: "+short(e.Text, 120, 0))
		case "run":
			runs++
			if e.OK != nil && !*e.OK {
				bad++
			}
		case "dispatch":
			sent = append(sent, short(e.title(), 60, 0))
		case "peer":
			peers++
		case "report":
			reports++
		case "timer":
			rang++
		}
	}
	var p []string
	if len(files) > 0 {
		p = append(p, "edited "+most(files))
	}
	if runs > 0 {
		s := plural(runs, "command")
		if bad > 0 {
			s += fmt.Sprintf(" (%d failed)", bad)
		}
		p = append(p, s)
	}
	if len(used) > 0 {
		p = append(p, "used "+most(used))
	}
	if len(sent) > 0 {
		s := plural(len(sent), "dispatch") + " (" + strings.Join(sent[:min(4, len(sent))], "; ")
		if len(sent) > 4 {
			s += "; …"
		}
		p = append(p, s+")")
	}
	if peers > 0 {
		p = append(p, plural(peers, "message")+" from other sessions")
	}
	if reports > 0 {
		p = append(p, plural(reports, "report")+" from helpers")
	}
	if rang > 0 {
		p = append(p, "a timer woke it "+plural(rang, "time"))
	}
	p = append(p, broke[max(0, len(broke)-1):]...)
	if len(p) == 0 {
		return "no action"
	}
	return strings.Join(p, "; ")
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// fit makes the lines fit. The recent ones stay as they are, and so do the first few unless they take more
// than a third of the room: they said what all of it is about. Of the others, the longest give way first and
// keep both ends. When that is not enough the oldest go, after the first few, and a line says so.
func fit(lines []string, limit, head, recent int) []string {
	old, whole := max(0, len(lines)-recent), 0
	for room := limit / 3; whole < min(head, old); whole++ {
		if room -= len([]rune(lines[whole])); room < 0 {
			break
		}
	}
	var long []int
	for i, l := range lines {
		if n := len([]rune(l)); i >= whole && i < old {
			long = append(long, n)
		} else {
			limit -= n
		}
	}
	each := max(level(long, limit), 60) // arbitrary: less of a line says nothing
	total, drop := 0, 0
	lines = slices.Clone(lines)
	for i := whole; i < old; i++ {
		if len([]rune(lines[i])) > each {
			lines[i] = short(lines[i], each*3/4, each/4)
		}
		total += len([]rune(lines[i]))
	}
	for total > limit*11/10 && old-head-drop > 0 { // the marks where something was cut take a little room
		total -= len([]rune(lines[head+drop]))
		drop++
	}
	if drop == 0 {
		return lines
	}
	return slices.Concat(lines[:head], []string{fmt.Sprintf("… %d older lines left out …", drop)}, lines[head+drop:])
}

// level is how much each may take of the room there is when the longest give way first.
func level(sizes []int, room int) (each int) {
	slices.Sort(sizes)
	for i, n := range sizes {
		if each = max(0, room) / (len(sizes) - i); n > each {
			break
		}
		room, each = room-n, n
	}
	return each
}

// Everything the user said. [n] numbers the messages. While there is room it stays whole, with what they
// pasted into it: that may be the order itself.
func words(evs []Event, limit int) (at []int, lines []string) {
	for i, e := range evs {
		if e.human() && strings.TrimSpace(e.Text) != "" {
			at = append(at, i)
		}
	}
	for _, whole := range []bool{true, false} {
		lines = nil
		room := limit
		for j, i := range at {
			e := evs[i]
			s := fmt.Sprintf("[%d] %s ", j+1, clock(e.At))
			switch e.Kind {
			case "answer":
				opts := strings.Split(e.Ask, "\x1f")
				how := "answered"
				if slices.Contains(opts[1:], strings.TrimSpace(e.Text)) {
					how = "picked an option the session wrote"
				}
				s += fmt.Sprintf("(the session asked: %s) %s: ", short(opts[0], 160, 0), how)
			case "reject":
				s += "(while refusing one of the session's actions) "
			}
			if whole {
				e.Text = pasted.ReplaceAllString(e.Text, "<pasted: $1>")
			}
			text := short(e.Text, limit/4, limit/12)
			room -= len([]rune(text))
			lines = append(lines, s+text)
		}
		if room >= 0 {
			return at, lines
		}
	}
	return at, fit(lines, limit, 5, 1)
}

// What the session did after each message. A long stretch is cut every 30 minutes (arbitrary),
// otherwise a string of small moves does not show.
func steps(evs []Event, at []int, label string) (lines []string) {
	for j, i := range at {
		end := len(evs)
		if j+1 < len(at) {
			end = at[j+1]
		}
		seg := evs[i+1 : end]
		s := fmt.Sprintf("After "+label+": ", j+1)
		if len(seg) == 0 {
			lines = append(lines, s+"no action")
			continue
		}
		took := seg[len(seg)-1].At.Sub(evs[i].At)
		s += span(max(0, took)) + "; " + counted(seg)
		var last string
		for _, e := range seg {
			if e.Kind == "stop" {
				s += "; the user pressed stop"
				break
			}
		}
		for _, e := range seg {
			if e.Kind == "say" {
				last = e.Text
			}
		}
		if took <= 45*time.Minute || len(seg) <= 40 {
			if last != "" && j+1 < len(at) {
				s += `. Last reply: "` + short(last, 200, 80) + `"`
			}
			lines = append(lines, s)
			continue
		}
		lines = append(lines, s+". Piece by piece:")
		for k := 0; k < len(seg); {
			m := k
			for m < len(seg) && seg[m].At.Before(seg[k].At.Add(30*time.Minute)) {
				m++
			}
			part, say, res := seg[k:m], "", ""
			for _, e := range part {
				if e.Kind == "say" && len(e.Text) > len(say) {
					say = e.Text
				}
				if e.Kind == "run" && e.Out != "" {
					res = e.Out
				}
			}
			l := "    from " + clock(part[0].At) + ": " + counted(part)
			if say != "" {
				l += `. Said: "` + short(say, 220, 0) + `"`
			}
			if res != "" {
				l += ". End of the last command's output: " + tail(short(res, 400, 0), 100)
			}
			lines = append(lines, l)
			k = m
		}
	}
	return lines
}

// The same command run again and again: lay the results side by side and let the outsider see
// whether they moved. Commands that differ in any argument may be about different things and are
// not merged.
func repeats(evs []Event) (lines []string) {
	type group struct {
		name string
		outs []string
	}
	groups, order := map[string]*group{}, []string{}
	for _, e := range evs {
		if e.Kind != "run" || e.Out == "" || e.Text == "" {
			continue
		}
		if groups[e.Text] == nil {
			groups[e.Text] = &group{name: short(e.title(), 80, 0)}
			order = append(order, e.Text)
		}
		ls := strings.Split(strings.TrimSpace(e.Out), "\n")
		groups[e.Text].outs = append(groups[e.Text].outs, tail(ls[len(ls)-1], 80))
	}
	slices.SortStableFunc(order, func(a, b string) int { return len(groups[b].outs) - len(groups[a].outs) })
	for _, k := range order[:min(6, len(order))] {
		g := groups[k]
		if len(g.outs) < 3 {
			break
		}
		outs := g.outs
		if len(outs) > 8 {
			outs = slices.Concat(outs[:2], []string{"…"}, outs[len(outs)-5:])
		}
		lines = append(lines, fmt.Sprintf("%s: %d runs, last line of each result: %s", g.name, len(g.outs), strings.Join(outs, " → ")))
	}
	return lines
}

// A file named in the user's words is part of what they said. Whether something is a file is on the disk, not in how it ends; without
// a dot it is a word like others.
// ponytail: a path with spaces is cut short and not found.
var (
	namedFile = regexp.MustCompile(`(?i)(?:[a-z]:[\\/])?[^\s"'<>|*?:，。；：！？（）、“”‘’]+\.[a-z0-9]+\b`)
	wroteFile = regexp.MustCompile(`(?i)(?:[a-z]:[\\/])?[^\s"'<>|*?:，。；：！？（）、“”‘’]+\.(?:md|txt|tex|csv|json|ya?ml|html?)\b`) // in a command
)

func handed(evs []Event, dir string) (lines []string) {
	same := func(p string) string { return strings.ToLower(strings.ReplaceAll(p, `\`, "/")) }
	seen, read := map[string]string{}, map[string]string{} // what is in it: by what they call it, and by each way to end its path
	for _, e := range evs {
		if e.Kind != "read" || e.Out == "" {
			continue
		}
		for p, more := same(e.Text), true; more; _, p, more = strings.Cut(p, "/") {
			read[p] = firstOf(read[p], e.Out)
		}
	}
	left := 4 * readMax // arbitrary; what they named last counts most
	for i := len(evs) - 1; i >= 0; i-- {
		if !evs[i].human() {
			continue
		}
		var here []string
		for _, at := range namedFile.FindAllStringIndex(evs[i].Text, -1) {
			p, t, old := "", "", false
			// "plan.py,v2" may be one file, or one and something behind it. Arbitrary: no path is longer than that
			for whole := namedFile.FindString(head(evs[i].Text[at[0]:at[1]], 500)); t == "" && whole != "" && left > 0; whole = namedFile.FindString(whole[:strings.LastIndex(whole, ".")]) {
				at[1] = at[0] + len(whole)
				// "seefacts.txt" without a space in between happens in scripts that do not use any
				p = firstOf(strings.TrimLeftFunc(whole, func(r rune) bool { return r > 0x2e80 }), whole)
				if t, old = seen[same(p)]; !old {
					t = firstOf(beginning(dir, p, readMax), read[strings.TrimLeft(same(p), "/")])
					seen[same(p)] = t
				}
			}
			if t == "" || old {
				continue
			}
			before, after := clause.Split(evs[i].Text[:at[0]], -1), clause.Split(evs[i].Text[at[1]:], 2)
			// arbitrary: so short a file is there for the key in it
			if len([]rune(t)) < 200 && keyWord.MatchString(before[len(before)-1]+" "+after[0]) && veil(t) == t {
				t = "(not shown to you: it may hold a key or a password)"
			}
			left -= len([]rune(t))
			here = append(here, "## "+p+"\n"+t)
		}
		lines = append(here, lines...)
	}
	return lines
}

var clause = regexp.MustCompile(`[\n，。；！？]|[,;.!?]\s`)

var margin = regexp.MustCompile(`(?:\s*\n\s*\+?)+\s*`) // with the mark of a line that has come

// made is the result itself, not what the session says about it: the last files it wrote since they last
// spoke, the latest first, as they are on the disk. A command wrote what it names and what has changed since.
// What stands in shown is not there a second time, nor is a long file that was only changed in places: what
// has changed says more than how it begins.
func made(evs []Event, dir, shown string) (lines []string) {
	flat := func(s string) string { return margin.ReplaceAllString("\n"+s, "\n") }
	seen, n := map[string]bool{}, 0
	for i := len(evs) - 1; i >= 0; i-- {
		files := []string{evs[i].Text}
		if evs[i].Kind == "run" || evs[i].Kind == "use" {
			files = slices.DeleteFunc(wroteFile.FindAllString(evs[i].Text, -1), func(p string) bool {
				st, err := os.Stat(at(dir, p))
				return err != nil || !st.ModTime().After(evs[0].At)
			})
		} else if evs[i].Kind != "edit" {
			continue
		}
		for _, p := range files {
			if seen[at(dir, p)] {
				continue
			}
			t, d := beginning(dir, p, madeMax), len([]rune(evs[i].Diff))
			if t == "" || d > 0 && d < madeMax && len([]rune(t)) == madeMax { // all of it may have been written before that
				continue
			}
			seen[at(dir, p)] = true
			if !strings.Contains(flat(shown), flat(t)) {
				lines = append(lines, "## "+p+"\n"+t)
			}
			if n++; n == 4 { // arbitrary
				return lines
			}
		}
	}
	return lines
}

// elsewhere is an address on the web, or text with escaped line ends in it. Windows would take seconds to look for a computer of that name.
var elsewhere = regexp.MustCompile(`^(//|\\\\.*\\\\)`)

// at is where a file is that somebody has named; empty when nobody can tell.
func at(dir, p string) string {
	switch {
	case elsewhere.MatchString(p):
		return ""
	case filepath.IsAbs(p) || dir == "":
		return p
	}
	return filepath.Join(dir, p)
}

// beginning reads the first part of a text file. A page or a picture that is not text says nothing here.
func beginning(dir, p string, limit int) string {
	p = at(dir, p)
	st, err := os.Stat(p)
	if !filepath.IsAbs(p) || err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return ""
	}
	b, _ := os.ReadFile(p)
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return ""
	}
	return head(string(b), limit)
}

// mail is what others sent: room for so many long ones, or for any number of short ones. The first stays, it
// is mostly the one that gave out the work. What somebody sends again and again stands there once.
func mail(evs []Event, kind string, long, front, end int) (lines []string) {
	times := map[[2]string]int{}
	for i := len(evs) - 1; i >= 0; i-- {
		if e := evs[i]; e.Kind == kind {
			times[[2]string{e.From, e.Text}]++
		}
	}
	left := map[[2]string]int{}
	for _, e := range evs {
		k := [2]string{e.From, e.Text}
		if left[k]++; e.Kind != kind || left[k] < times[k] {
			continue
		}
		if times[k] > 1 {
			e.Note = firstOf(e.Note, e.From) + " (" + plural(times[k], "time") + ")"
		}
		lines = append(lines, clock(e.At)+" "+firstOf(e.Note, e.From)+": "+short(firstOf(e.Text, e.Out), front, end))
	}
	return fit(lines, long*(front+end), 1, 2)
}

// sections puts a text together. One with nothing in it is left out.
type sections struct{ strings.Builder }

func (b *sections) add(title string, lines ...string) {
	if text := strings.TrimSpace(strings.Join(lines, "\n")); text != "" {
		b.WriteString("# " + title + "\n" + text + "\n\n")
	}
}

// headed is a heading in such a file. As it stands it would read as one of the material's own, and what follows as no rule.
var headed = regexp.MustCompile(`(?m)^#+ `)

// rules are the files that hold for this session whoever speaks to it, each as it was given last. They are the user's words, and all of
// them are there: which of them counts here only shows when the work is held against them.
func rules(evs []Event) (list []Event) {
	for _, e := range evs {
		if e.Kind == "rules" {
			if i := slices.IndexFunc(list, func(x Event) bool { return samePath(x.Note, e.Note) }); i >= 0 {
				list[i] = e
			} else {
				list = append(list, e)
			}
		}
	}
	return list
}

// base is what both looks have in common: who gave what to do, what became of it and what the project knows. It does not grow with
// the session: of the user's words the longest give way first, and the latest stay whole.
func (m Material) base(replies, way int, last string) *sections {
	b := &sections{}
	b.add("Session", map[bool]string{true: "Another session launched it and gives it work.", false: "The user works with it directly."}[m.Child],
		// The host tells the outsider that it may only read. It took that for the session's lot and told it that it could not delete.
		"Whatever you have been told about a sandbox, permissions, tools or a folder is about you. The session has its own: only what it did shows what it may do.")
	var standing, here []string
	for _, e := range rules(m.Events) {
		standing = append(standing, "## "+filepath.Base(strings.ReplaceAll(e.Note, `\`, "/"))+"\n"+headed.ReplaceAllString(strings.TrimSpace(e.Text), "##$0"))
	}
	for _, e := range m.Here {
		here = append(here, strings.TrimSpace(e.Note+" "+e.Text))
	}
	b.add("The user's standing rules for every session here, this one too", standing...)
	b.add("What the user said about this project in other sessions (where two differ the later one holds, and what they say in this session above both)", fit(here, hereMax, 5, 10)...)
	requests, title := assignments(m.Events), theTalk
	if len(requests) == 0 {
		title = "What the session has said, its own words and no evidence. Who gave it the work is not on record"
	}
	b.add(title, m.talk(replies, way, last)...)
	if work := workEvidence(m.Events); work != "" {
		b.WriteString(work + "\n")
	}
	if m.Project != "" {
		b.WriteString(strings.TrimSpace(m.Project) + "\n\n")
	}
	b.add("What it did (oldest first; - and + are lines that went out of a file and came into it; … is where the program has cut; each result is the end of the raw output)", latest(m.Events, m.Looked, lookMaxActs, lookMaxActs/100, false)...)
	named := slices.DeleteFunc(slices.Clone(m.Events), func(e Event) bool { return e.Kind != "read" }) // what the session read of them
	b.add("Files named in the latest request (the beginning of each, no authority)", handed(append(named, requests[max(0, len(requests)-1):]...), m.Dir)...)
	return b
}

func (m Material) atWork(before []string) string {
	b := m.base(8, 2500, "") // both arbitrary
	b.add("What was said to it from outside before (no evidence)", before...)
	b.add("What it was told before that others could do. What it did send out stands under delegated work", m.Shared...)
	b.add("Now", "The session is at work.")
	return b.String()
}

const theTalk = "User words and assignments in this session, oldest first, each with what the session said to them after it. That is cut, assigns nothing and is no evidence; where none of it follows their words, the program has left it out. They have read what it said at a stop; an app may fold away what it said on the way"

// talk is the conversation in one piece: what they said and what they were told after it. Kept apart, an old question of theirs read as
// one that nobody had answered. Of the session's words there are, from the latest back and as far as there is room, the reply at each stop
// and the first thing it said after each of theirs, as they also write while it is at work. Since their last word there are so many of the
// latest replies, the first one, which is the one that answers them however often it has stopped since for a letter or a timer, and what it
// said on the way: what it did last does not show that every round ends with the same fault in another place. The reply before their last
// word is the longest, as they can accept a proposal by reference. The end of a reply is where it says what is still wrong.
func (m Material) talk(replies, way int, last string) (list []string) {
	var said []string
	var at []int
	given := assignments(m.Events)
	for i, e := range m.Events {
		if len(at) == len(given) || e != given[len(at)] {
			continue
		}
		at = append(at, i)
		by := map[string]string{"goal": "goal set by user in app", "peer": "assignment from launching session", "answer": "user answer", "reject": "user refusing an action"}[e.Kind]
		text := e.Text
		if q, _, _ := strings.Cut(e.Ask, "\x1f"); q != "" {
			text = "(asked: " + short(q, 200, 0) + ") " + text
		}
		said = append(said, fmt.Sprintf("[%d, %s, %s] %s", len(at), firstOf(by, "user"), clock(e.At), text))
	}
	rows, kept := make([]string, len(m.Events)), fit(said, requestsMax, 2, 3)
	for i, l := range kept {
		if i > 2 { // a mark takes the place of those left out after the first two
			i += len(said) - len(kept)
		}
		rows[at[i]] = l
	}
	theirs, first, proposal, answers := -1, -1, -1, map[int]bool{}
	if len(at) > 0 {
		theirs = at[len(at)-1]
	}
	open := false
	for i, e := range m.Events {
		switch {
		case slices.Contains(at, i):
			open = true
		case e.Kind != "say" || strings.TrimSpace(e.Text) == "":
		case e.ended() && i < theirs:
			open, proposal = false, i
		case e.ended() && first < 0:
			open, first = false, i
		case open:
			answers[i], open = true, false
		}
	}
	room, gone := repliesMax, 0
	mark := func(i int) {
		if gone > 0 { // what is not there reads as if it had never been said
			rows[i] = strings.TrimSpace(rows[i] + fmt.Sprintf("\n… %d more left out here …", gone))
		}
		gone = 0
	}
	for i, e := range slices.Backward(m.Events) {
		if rows[i] != "" {
			mark(i)
			continue
		}
		text, where := linked.ReplaceAllString(e.Text, "$1"), "on the way: "
		if e.Kind != "say" || strings.TrimSpace(text) == "" || i > theirs && strings.TrimSpace(e.Text) == strings.TrimSpace(last) {
			continue
		}
		switch {
		case i == proposal:
			text, where = short(text, 1200, 800), "at a stop: "
		case e.ended():
			where = "at a stop: "
			if i < theirs {
				text = short(text, 150, 300)
				break
			}
			if replies--; replies < 0 && i != first {
				gone++
				continue
			}
			text = short(text, 250, 550)
		case answers[i]:
			text = short(text, 200, 150)
		case i > theirs && way > 0:
			text = short(text, 220, 80)
			way -= len([]rune(text))
		case i > theirs:
			gone++
			continue
		default:
			continue
		}
		text = "  the session, " + clock(e.At) + ", " + where + text
		if room -= len([]rune(text)); room < 0 && i != first {
			if i > theirs {
				gone++
			}
			continue
		}
		rows[i] = text
		mark(i)
	}
	return slices.DeleteFunc(rows, func(l string) bool { return l == "" })
}

// ended: with these words it ended a turn.
func (e Event) ended() bool {
	return e.Kind == "say" && e.OK != nil && *e.OK && strings.TrimSpace(e.Text) != ""
}

// linked is a link or a picture in a reply: where it leads takes more room than what it says.
var linked = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)

// atStop: the reply may not be in the record yet. An empty one is empty, and no earlier one takes its place. But they have read the
// earlier ones, and it may have been told to wait and not to answer.
func (m Material) atStop(last string) string {
	b := m.base(3, 1200, last) // both arbitrary
	b.add("Sessions that this one has launched", m.Below...)
	b.add("Helpers still at work, and what each was given to do. Nobody else is at the rest", m.Helpers...)
	b.add("Commands still going. One that ends gets the session going again.", m.Running...)
	b.add("What it was sent back for since they last spoke, oldest first", m.Gaps...)
	none := "(it stopped without a word)"
	if m.Broke {
		none = "(an error ended the turn before it could reply)"
	}
	b.add("The last reply", firstOf(short(last, replyMax*3/4, replyMax/4), none))
	b.add("Now", "The session has stopped.")
	return b.String()
}

// ForMap is what a session came to since its results were last put on the map.
type ForMap struct {
	Events, Parent []Event  // the session, and the one that launched it
	Kept           []string // the user's words from other work that still count
	Here           []Event  // what they said in earlier sessions on this project
	Wrote          []Event  // what they wrote on the map with their own hands
	Since          time.Time
}

func (m ForMap) String() string {
	b := &sections{}
	at, said := words(m.Events, wordsMax)
	b.add("What they said (copied from the raw record, oldest first; what the session asked is not theirs)", firstOf(strings.Join(said, "\n"), "(nothing in this session can be traced to the user)"))
	_, up := words(m.Parent, wordsMax*2/3)
	b.add("What they said in the main session that launched this one", up...)
	var wrote, here []string
	for _, e := range m.Wrote {
		wrote = append(wrote, clock(e.At)+" "+e.Note+": "+short(e.Text, 300, 0))
	}
	for _, e := range m.Here {
		here = append(here, strings.TrimSpace(e.Note+" "+e.Text))
	}
	b.add("What they wrote on the project's map", fit(wrote, 3000, 0, 3)...) // arbitrary
	b.add("What they said about this project in earlier sessions (where two differ the later one holds, and what they say in this session above both)", fit(here, hereMax, 5, 10)...)
	b.add("What they said in other work and never took back", m.Kept...)
	letters := m.Events
	if given := task(m.Events); given != nil {
		b.add("The piece of work this session was launched with (not the user's words)", short(given.Text, 5000, 1000))
		letters = letters[slices.IndexFunc(letters, Event.arrived)+1:]
	}
	b.add("What other sessions sent (not the user's words)", mail(letters, "peer", 5, 900, 100)...)
	label, from := "[%d]", 0
	if len(at) > 0 {
		from = at[len(at)-1]
	} else { // launched by another session: its messages take the place of the user's
		label = "message %d from another session"
		for i, e := range m.Events {
			if e.Kind == "peer" {
				at = append(at, i)
			}
		}
	}
	if i := slices.IndexFunc(m.Events, func(e Event) bool { return e.At.After(m.Since) }); i >= 0 {
		from = i // what came before is on the map, however long ago they last spoke
	}
	since, n, room := m.Events[from:], 0, stepsMax
	for _, e := range since {
		if e.acts() {
			n++
		}
	}
	if n > actsSeen { // what came of those that are left out below stands only here
		room = wordsMax
	}
	b.add("What the session did after each message (counted by the program)", fit(steps(m.Events, at, label), room, 0, 2)...)
	b.add("What helpers have reported since", mail(since, "report", 6, 700, 300)...)
	b.add("The same command run again and again", repeats(since)...)
	acts := latest(since, time.Time{}, actsMax/2, actsSeen, true)
	b.add("The session's latest actions (oldest first; dispatch is what it gave others to do; each result is the end of the raw output)", acts...)
	b.add("What it has told them since (oldest first)", told(since, toldMax)...)
	b.add("What it wrote since (the beginning of each file, as it is now, unless it stands among the actions)", made(since, "", strings.Join(acts, "\n"))...)
	return b.String()
}

// latest is what the session did last, what came of it and what it has looked at since. What nobody has looked at yet is there
// with all that it ran, changed or told others, whatever the session calls it: what goes against the user's words shows nowhere
// else. When there is not enough room the longest give way first, and when there are too many the oldest go. The rest is there in brief.
func latest(evs []Event, looked time.Time, room, count int, includeDispatch bool) (lines []string) {
	type act struct {
		name, body, end, out, then string
		edit                       bool
	}
	var did []act
	var opened []string
	then := func() {
		if len(opened) > 0 && len(did) == 0 {
			did = []act{{name: "looked at " + most(opened)}}
		} else if len(opened) > 0 {
			did[len(did)-1].then = "\n  then looked at " + most(opened)
		}
		opened = nil
	}
	known := func(e Event) bool { return !looked.IsZero() && !e.At.After(looked) }
	// A letter to a session that this one did not launch stands nowhere else: what they had asked to be told there read as never sent.
	action := func(e Event) bool {
		return e.acts() && (includeDispatch || e.Kind != "dispatch" || e.Work == "message")
	}
	from, again := len(evs), map[string]bool{}
	for n := 0; from > 0 && (n < 20 || n < count && !known(evs[from-1])); from-- { // arbitrary
		if action(evs[from-1]) {
			n++
		}
	}
	for _, e := range evs[from:] {
		if e.Kind == "read" {
			opened = append(opened, e.file())
		} else if e.Kind == "tool" && e.Note != "" && (e.Out != "" || e.OK == nil) { // from the others nothing came back
			found := e.Text + " " + short(veil(e.Note), 100, 0)
			if e.Out != "" {
				found += " (" + tail(short(veil(e.Out), outMax, 0), 100) + ")"
			}
			opened = append(opened, found)
		}
		if !action(e) {
			continue
		}
		then()
		name, sep, body := strings.TrimPrefix(e.Note, "_"), ": ", e.Text
		switch {
		case e.Kind == "edit":
			name, sep, body = e.Text, "\n  ", e.Diff
		case e.Kind == "dispatch" && e.OK != nil && !*e.OK:
			name, body = e.title(), ""
		case e.Kind == "use" || name == "":
			sep = " "
		}
		body = strings.TrimSpace(veil(body)) // before anything is cut: half a key does not look like one
		if e.Kind != "edit" && known(e) {
			body = trim(setsUp.ReplaceAllString(body, ""), 100)
		} else if e.Kind == "edit" && known(e) && strings.HasPrefix(body, "+") && !strings.Contains(body, "\n-") {
			// The file preview can show additions again. It cannot show what was removed.
			if len([]rune(body)) > 100 {
				body = trimLines(strings.Split(body, "\n"), 100)
			}
		} else if len(body) > 200 && again[body] { // arbitrary
			body = "(the same text again)"
		}
		again[body] = true
		a := act{edit: e.Kind == "edit", name: strings.TrimSpace(clock(e.At) + " " + e.Kind + " " + short(veil(name), 90, 40))} // the end of a path is the file
		if body != "" {
			a.name, a.body = a.name+sep, strings.ReplaceAll(body, "\n", "\n  ")
		}
		if e.Kind != "edit" && e.Out != "" || e.OK != nil && !*e.OK {
			a.end, a.out = " → "+e.mark(), short(veil(e.Out), outMax, 0)
		}
		did = append(did, a)
	}
	then()
	room = max(room, 100*len(did)) // arbitrary: so much is left of each when there are very many
	const least = 160              // arbitrary: so much of each result is always there
	left, sizes, more := room, []int(nil), []int(nil)
	for _, a := range did {
		out := len([]rune(a.out))
		left -= len([]rune(a.name+a.end+a.then)) + min(out, least)
		sizes, more = append(sizes, len([]rune(a.body))), append(more, max(0, out-least))
	}
	each := level(slices.Clone(sizes), left)
	for _, n := range sizes {
		left -= min(n, each)
	}
	result := least + level(more, left) // the room that is over: a check that was cut away looks like one that was not made
	for _, a := range did {
		body := a.body
		if a.edit {
			// Give a removal and its replacement room for a line each.
			// The final fit still limits all actions together.
			limit := max(each, 2*room/len(did))
			if len([]rune(body)) > limit {
				body = trimLines(strings.Split(body, "\n  "), limit)
			}
		} else {
			body = trim(body, each)
		}
		out := tail(a.out, result)
		if out != strings.TrimSpace(a.out) {
			out = "…" + out
		}
		lines = append(lines, a.name+body+a.end+out+a.then)
	}
	lines = fit(lines, room*6/5, 0, 0) // arbitrary: the marks where something was cut and the ends of lines take room too
	if slices.ContainsFunc(evs[:from], func(e Event) bool { return action(e) && !known(e) }) {
		lines = slices.Insert(lines, 0, "… older actions left out …")
	}
	return lines
}

var chained = regexp.MustCompile(`(;|&&)[ \t]+`)

// trim makes commands fit. Any line of a script, and any command in a line, can be the one that matters, so
// all of them keep their beginning and the longest give way first. When that is not enough, some go from the middle.
func trim(s string, room int) string {
	if len([]rune(s)) <= room {
		return s
	}
	return trimLines(spaces.Split(chained.ReplaceAllString(s, "$1\n"), -1), room)
}

func trimLines(parts []string, room int) string {
	var sizes []int
	for _, p := range parts {
		sizes = append(sizes, len([]rune(p)))
	}
	each, total := max(level(slices.Clone(sizes), room), 30), 0 // arbitrary: less does not say what a line does
	for _, n := range sizes {
		total += min(n, each)
	}
	gone, mid := 0, 0
	for ; total > room && len(parts) > 1; gone++ {
		mid = len(parts) / 2
		total -= min(sizes[mid], each)
		parts, sizes = slices.Delete(parts, mid, mid+1), slices.Delete(sizes, mid, mid+1)
	}
	end := each / 4
	if each < 80 { // arbitrary: too little for both ends
		end = 0
	}
	for i, p := range parts {
		parts[i] = short(p, each-end, end)
	}
	if gone > 0 {
		parts = slices.Insert(parts, mid, fmt.Sprintf("… %s left out …", plural(gone, "line")))
	}
	return strings.Join(parts, "\n  ")
}

// told returns what the session said, the latest in full, older ones shorter.
func told(evs []Event, limit int) (lines []string) {
	for i := len(evs) - 1; i >= 0 && limit > 0; i-- {
		if evs[i].Kind != "say" {
			continue
		}
		n := 400
		if len(lines) == 0 || len([]rune(evs[i].Text)) > 900 { // arbitrary: long ones are deliveries, not remarks
			n = 3500
		}
		if len(lines) == 0 {
			n = 6000
		}
		l := clock(evs[i].At) + map[bool]string{true: " ", false: " (on its way) "}[evs[i].OK != nil] + short(evs[i].Text, min(n, limit), 0)
		limit -= len([]rune(l))
		lines = append(lines, l)
	}
	slices.Reverse(lines)
	return lines
}
