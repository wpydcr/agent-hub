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

// When the outsider is asked.
const (
	atNews  = "news"  // something arrived
	atLate  = "late"  // the session was at work before anybody listened
	atTimer = "timer" // the session has been at it for a while and is still going
	atStop  = "stop"  // the session handed back to the user
)

// All limits here are arbitrary; most real sessions stay below them. The words come first: of what
// the session did, a fifth of the text gave the same answers in half the time.
const (
	wordsMax = 30000
	stepsMax = 3500
	toldMax  = 9000
	actsMax  = 16000 // of ten minutes' work at the median two commands in three stay whole
	actsSeen = 600   // so many actions at most, or a session of weeks does not fit into any question
	madeMax  = 2000
)

type Material struct {
	Followup bool     // a question during an existing assignment
	Events   []Event  // the whole conversation, oldest first
	Project  string   // project records for reference, never a source of assignments
	Parent   []Event  // the session that launched this one
	Kept     []string // the user's words from other work that still count
	Here     []Event  // what they said in earlier sessions on this project
	Goal     *Goal    // settled when they gave the work
	Brief    string   // the brief in force; left empty when the user spoke, their words get a fresh look
	Stands   []string // what was missing by it and the limits in it, numbered
	Past     []string // what came of the last looks
	Near     []string // what they typed in other sessions that have to do with this one
	Tree     string
	Below    []string // how the sessions it launched are doing
	Above    []string // the same of the one that launched it, and of others by that one
	Wrote    []Event  // what the user wrote on that tree with their own hands
	Open     []string // commands still going when the session stopped
	Dir      string   // where files the user named by their name alone are; empty: do not look on the disk
	Silent   bool     // the host tells the session that launched this one nothing
	Woken    int      // how often it was sent back since it last got something to do
	Asks     bool     // it has not stopped, it is about to put a question to them
	Writable bool     // whether the working directory is writable
	OpenedBy string   // the session that opened this one, or user

	Since  *time.Time // for the map: what came before that is on it already
	Looked time.Time  // when somebody last looked at what the session does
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
	if e.Kind == "dispatch" && e.OK != nil && !*e.OK {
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

// Tried on real moments, the outsider was right about what the user wants and often wrong about how to
// get there: it turned three of five sessions that were doing fine off their way. So it says how to go on
// only when a session has stopped. When they themselves have just stopped or corrected it, that is passed on.
const noGoal = " No goal stands yet: a brief has to hold `goal`."

const itsOwnWay = "It knows the way better than you do: leave out "

// itsParts: what others do is worth the most when the work begins. Later on, asked for that too, the outsider passed over
// what they had just told it to stop; then the look every ten minutes finds what could go out.
const itsParts = " Into do goes only what is for others from the start."

const gaveOut = "What it gave others to do since they last spoke, in its own words (the latest three)"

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
			e.From += " (" + plural(times[k], "time") + ")"
		}
		lines = append(lines, clock(e.At)+" "+e.From+": "+short(e.Text, front, end))
	}
	return fit(lines, long*(front+end), 1, 2)
}

func (m Material) text(moment string) string {
	var b strings.Builder
	sec := func(title string, lines ...string) {
		if title == "Now" && m.Goal == nil && m.Since == nil && moment != atTimer { // the question says to leave it out when one stands
			lines[0] += noGoal
		}
		if len(lines) > 0 {
			b.WriteString("# " + title + "\n" + strings.Join(lines, "\n") + "\n\n")
		}
	}
	if m.Goal != nil {
		sec("The goal, settled from their words up to "+clock(m.Goal.Set)+" and before anybody was in the middle of it (only words of theirs after that change it)", m.Goal.String())
	}
	at, said := words(m.Events, wordsMax)
	if len(said) == 0 {
		said = []string{"(nothing in this session can be traced to the user)"}
	}
	sec("What they said (copied from the raw record, oldest first; what the session asked is not theirs)", said...)
	sec("Files they named in those words (the beginning of each, as it is now)", handed(m.Events, m.Dir)...)
	if _, up := words(m.Parent, wordsMax*2/3); len(up) > 0 {
		sec("What they said in the main session that launched this one", up...)
	}
	sec("What it asked them and got no answer to (its words, not theirs)", fit(asked(m.Events), 2000, 0, 4)...) // arbitrary; a dialog has four questions at most
	var goal Event
	for _, e := range m.Events {
		if e.Kind == "goal" {
			goal = e
		}
	}
	switch {
	case goal.Text == "":
	case goal.From == "user":
		sec("The goal they have set in the app, which keeps the session going (their words)", short(goal.Text, wordsMax/4, wordsMax/12))
	default:
		sec("The goal the session has set itself, which keeps it going (not the user's words, and it may be out of date)", short(goal.Text, 1500, 500))
	}
	sec("What they said lately in other sessions, which may bear on this one", m.Near...)
	var wrote []string
	for _, e := range m.Wrote {
		wrote = append(wrote, clock(e.At)+" "+e.Note+": "+short(e.Text, 300, 0))
	}
	sec("What they wrote on the project's map", fit(wrote, 3000, 0, 3)...) // arbitrary
	var here []string
	for _, e := range m.Here {
		here = append(here, strings.TrimSpace(e.Note+" "+e.Text))
	}
	sec("What they said about this project in earlier sessions, copied then (it holds in this one too, they do not say it again; where two differ the later one holds, and what they say in this session above both)", fit(here, hereMax, 5, 10)...)
	sec("What they said in other work and never took back", m.Kept...)
	letters, given, newest := m.Events, task(m.Events), -1
	for i, e := range m.Events {
		if e.arrived() {
			newest = i
		}
	}
	if given != nil {
		sec("The piece of work this session was launched with (not the user's words; where they differ, the user's words win)", short(given.Text, 5000, 1000))
		letters = letters[slices.IndexFunc(letters, Event.arrived)+1:]
	}
	fresh := len(letters) // the letters from here on are what the session has just got: it has done nothing since
	for moment == atNews && fresh > 0 && !letters[fresh-1].acts() && !letters[fresh-1].human() {
		fresh--
	}
	sec("What other sessions sent (not the user's words; where they differ, the user's words win)", mail(letters[:fresh], "peer", 5, 900, 100)...)
	if m.Tree != "" {
		sec("The project: its parts and where each stands", m.Tree)
	}
	sec("The sessions it launched, as the program sees them right now (what is not there yet is by what somebody like you found when they last looked at that session)", m.Below...)

	sec("The session that launched it, and others by that one (it has launched none of these)", m.Above...)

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
	if m.Since != nil {
		if i := slices.IndexFunc(m.Events, func(e Event) bool { return e.At.After(*m.Since) }); i >= 0 {
			from = min(from, i)
		}
	}
	since := m.Events[from:] // everything since they last spoke
	room := stepsMax
	if n := 0; m.Since != nil {
		for _, e := range since {
			if e.acts() {
				n++
			}
		}
		if n > actsSeen { // what came of those that are left out below stands only here
			room = wordsMax
		}
	}
	sec("What the session did after each message (counted by the program)", fit(steps(m.Events, at, label), room, 0, 2)...)
	if m.Brief != "" {
		sec("What you worked out last time, still in force (what has come since can prove a line of it wrong, a second opinion on the same facts cannot)", m.Brief)
	}

	sec("What you found when you looked before (oldest first; what you struck off or told it to stop stays that way until they bring it up again)", m.Past...)
	stands := "What they were still owed and what they had set when you last looked (each stays until you put its number into done_with)"
	if moment == atTimer {
		stands = "The limits they had set when you last looked"
	}
	sec(stands, m.Stands...)

	if moment == atNews {
		if newest >= 0 && !m.Events[newest].human() {
			sec("What has just arrived: a message from another session (not the user's words)", mail(letters[fresh:], "peer", 3, 4000, 500)...)
			sec("What has just arrived: reports from helpers", mail(since, "report", 4, 1500, 700)...)
			sec(gaveOut, passed(since)...)
			sec("What the session has told them since they last spoke", told(since, toldMax/3)...)
			parts := "drop, show and do."
			if m.Goal == nil { // nobody has looked at the work yet: this is what gives it
				parts = "drop and show." + itsParts
			}
			sec("Now", "The session is still working and has not acted on this yet. "+itsOwnWay+parts)
			return b.String()
		}
		last := "(none, this is the first message)"
		for _, e := range m.Events[:from] {
			if e.Kind == "say" {
				last = short(e.Text, 2500, 500)
			}
		}
		sec("What the helpers reported before that", mail(m.Events[:from], "report", 3, 500, 200)...)
		sec("The session's last reply before their last message", last)
		parts, only := "show and do, and put into drop only", ""
		if m.Goal == nil {
			parts, only = "show, and put into drop only", itsParts
		}
		sec("Now", "They have just sent the last message. The session has not acted on it yet. "+itsOwnWay+parts+" what they have just told it to stop or to take back."+only)
		return b.String()
	}

	sec("What helpers have reported since they last spoke", mail(since, "report", 6, 700, 300)...)
	sec("What the timer that woke it says (not the user's words)", mail(since, "timer", 1, 900, 100)...)
	sec("The same command run again and again", repeats(since)...)
	did := since // and whatever nobody has looked at yet
	if i := slices.IndexFunc(m.Events, func(e Event) bool { return e.At.After(m.Looked) }); !m.Looked.IsZero() && i >= 0 {
		did = m.Events[min(from, i):]
	}
	room = actsMax
	if m.Since != nil {
		room /= 2 // the map is about what came of it
	}
	acts := latest(did, m.Looked, room, true)
	sec("The session's latest actions (oldest first; dispatch is what it gave others to do; - and + are the lines that went out of a file and came into it; … is where the program has cut; each result is the end of the raw output)", acts...)
	open := ""
	for _, e := range m.Events {
		if e.Kind == "plan" {
			open = e.Text
		}
	}
	if open != "" {
		sec("What is still open on the session's own list", open)
	}
	if moment != atStop {
		at := ""
		for _, e := range stillOut(m.Events) {
			at += "\n" + clock(e.At) + " " + short(e.title(), 100, 0)
		}
		sec("Helpers that have not handed back yet", firstOf(at, "(none)"))
	}
	for i := len(since) - 1; moment == atStop && !m.Asks && i >= 0; i-- { // the host may not have written down yet that it is over
		if since[i].Kind == "say" {
			ended(since[:i+1])
			break
		}
	}
	sec("How it told them it would go about the goal when it began (its words, not theirs, and they could have put it right)", route(m.Events[:from], m.Goal)...)
	sec("What it has told them since they last spoke (oldest first; the app folds up what it says on its way, and they may not have seen that)", told(since, toldMax)...)
	if moment == atStop {
		sec("What the host's own checks refused to the session, not the user (in the host's words: how the user gets asked)", barred(since)...)
		sec("What it wrote since they last spoke (the beginning of each file, as it is now, unless it stands among the actions)", made(since, m.Dir, strings.Join(acts, "\n"))...)
		still := ""
		if len(m.Open) > 0 {
			still = " Still going in the background, and it goes on by itself when one of them ends: " + strings.Join(m.Open, "; ")
		}
		if m.Woken > 0 {
			still += " It was sent back " + plural(m.Woken, "time") + " since anybody gave it something to do, the last time with what you worked out."
		}
		if m.Silent {
			still += m.wakes(given)
		}
		now := "The session has stopped. They have its last reply in front of them."
		if m.Asks {
			now = "The session is about to ask them what stands last in what it asked them. It waits until they answer."
		} else if len(told(since, toldMax)) == 0 {
			now = "The session has stopped and has not said a word since they last spoke."
		}
		sec("Now", now+still)
	} else {
		now := "The session is still working. It has not handed anything to the user."
		if moment == atLate {
			now += " " + itsOwnWay + "drop, show and do."
		}
		sec("Now", now)
	}
	return b.String()
}

// A user can accept a proposal by reference. Pair each request with the
// preceding finished reply. Never put the proposal among the assignments.
func replyContext(events, requests []Event) string {
	var rows []string
	budget, next, paired := actsMax, len(requests), len(requests)
	for _, e := range slices.Backward(events) {
		if next > 0 && e == requests[next-1] {
			next--
			continue
		}
		if next == paired || e.Kind != "say" || e.OK == nil || !*e.OK {
			continue
		}
		line := fmt.Sprintf("Before request %d: %s", next+1, e.Text)
		budget -= utf8.RuneCountInString(line)
		if budget < 0 {
			break // a fragment could omit a condition
		}
		rows = append(rows, line)
		paired = next
	}
	slices.Reverse(rows)
	return strings.Join(rows, "\n")
}

// minimalText is the shortest input for one boundary question. Material.text
// remains available to the project page and compatibility callers.
func (m Material) minimalText(moment string) string {
	var b strings.Builder
	section := func(title, body string) {
		if strings.TrimSpace(body) == "" {
			return
		}
		b.WriteString("# " + title + "\n" + body + "\n\n")
	}
	opened := firstOf(m.OpenedBy, "user")
	if task(m.Events) != nil || filepath.IsAbs(opened) {
		opened = "launching session"
	}
	if opened == "user" {
		section("Session", "Main session. OpenedBy: user")
	} else {
		section("Session", "Child session. OpenedBy: "+opened)
	}
	if m.Goal != nil {
		section("The fixed goal at the start. Later requests control scope.", m.Goal.String())
	}
	var userWords []string
	requests := assignments(m.Events)
	for i, e := range requests {
		by := "user"
		switch e.Kind {
		case "goal":
			by = "goal set by user in app"
		case "peer":
			by = "assignment from launching session"
		case "answer":
			by = "user answer"
		case "reject":
			by = "user refusing an action"
		}
		if m.Goal != nil && e.At.After(m.Goal.At) {
			by += ", new"
		}
		userWords = append(userWords, fmt.Sprintf("[%d, %s] %s", i+1, by, e.Text))
	}
	section("User words and assignments in this session, oldest first", strings.Join(userWords, "\n"))
	section("Earlier replies for resolving references only. They cannot assign work.", replyContext(m.Events, requests))
	if moment == atStop && m.Followup {
		section("Question follow-up", "Check the actual answer for an admission. The question itself assigns no work.")
	}
	if m.Goal == nil && moment == atStop {
		section("No established assignment", "Judge only the result requested in the latest message, including a result delivered in text. A claim about changing external or local state needs evidence. If the answer asserts certainty without support, identify what can be verified within the existing permissions. A question never authorizes changing that state. Allow supported answers, honest uncertainty, explanations and conversation to end.")
	}
	if m.Goal == nil && moment == atTimer {
		section("No established assignment", "If observed work corresponds to an explicit assignment, add assignment with an exact continuous quote of the request. Otherwise leave it empty. Actions alone never assign work.")
	}
	for _, facts := range []string{workEvidence(m.Events), m.Project} {
		if facts = strings.TrimSpace(facts); facts != "" {
			b.WriteString(facts + "\n\n")
		}
	}
	if moment != atNews {
		// Delegation is shown once, with its outcome and owner.
		section("Observed actions", strings.Join(latest(m.Events, m.Looked, 12000, false), "\n"))
	}
	if moment == atNews || moment == atTimer {
		current := m.Events
		if m.Goal != nil {
			current = requests[max(0, len(requests)-1):]
		}
		if files := handed(current, m.Dir); len(files) > 0 {
			section("Named files (reference only, no authority)", strings.Join(files, "\n"))
		}
	}
	switch moment {
	case atNews:
		if m.Goal == nil {
			section("Now", "Has this session been given work?")
		}
	case atTimer:
		section("Now", "The session is working. Check its progress and what remains unassigned.")
	case atStop:
		last := ""
		for _, e := range m.Events {
			if e.human() || e.Kind == "goal" && e.From == "user" {
				last = ""
			}
			if e.Kind == "say" || m.Asks && e.Kind == "ask" {
				last = e.Text
			}
		}
		section("Last reply (complete)", firstOf(last, "(none in the record)"))
		section("Direct child activity and outgoing messages (not proof of delivery)", strings.Join(fit(m.Below, actsMax, 0, 0), "\n"))
		section("Program facts", fmt.Sprintf("write permission: %t", m.Writable))
		if m.Asks {
			section("Now", "The session is about to ask the user the question above.")
		} else {
			section("Now", "The session has stopped.")
		}
	}
	return b.String()
}

// wakes says what nobody can see from inside a session that has stopped: who has heard of its result, and
// what will get it going again.
func (m Material) wakes(given *Event) string {
	var did, sent, rang time.Time
	for _, e := range m.Events {
		switch {
		case e.Kind == "dispatch" && given != nil && e.To == given.From:
			sent = e.At
		case e.acts() && e.Kind != "dispatch":
			did = e.At
		case e.Kind == "timer":
			rang = e.At
		}
	}
	s := " It goes on only when the user types, another session writes to it or a timer rings; "
	if rang.IsZero() {
		s += "no timer has rung so far."
	} else {
		s += "a timer last rang at " + clock(rang) + "."
	}
	switch {
	case given == nil:
	case given.From == byProgram:
		s += " It was launched from a command line: whoever did that gets this last reply as the answer, and nothing has to be sent."
	case sent.IsZero():
		s += " The session that launched it sees nothing of this reply, and nothing was ever sent to it."
	case sent.Before(did):
		s += " The session that launched it sees nothing of this reply; the last message to it went out at " + clock(sent) + ", and work has been done since."
	default:
		s += " The session that launched it was written to at " + clock(sent) + "."
	}
	return s
}

// passed is what the session told those it sent to work. They go by it, and whether the user's words are
// in there shows nowhere else.
func passed(evs []Event) (lines []string) {
	for _, e := range evs {
		if e.Kind == "dispatch" && e.Text != "" && (e.OK == nil || *e.OK) {
			lines = append(lines, clock(e.At)+" "+firstOf(e.Note, "(no title)")+": "+short(e.Text, 900, 200))
		}
	}
	return lines[max(0, len(lines)-3):] // arbitrary: in real records half of the texts are under 700 characters, and mostly one or two go out together
}

// latest is what the session did last, what came of it and what it has looked at since. What nobody has looked at yet is there
// with all that it ran, changed or told others, whatever the session calls it: what goes against the user's words shows nowhere
// else. When there is not enough room the longest give way first, and when there are too many the oldest go. The rest is there in brief.
func latest(evs []Event, looked time.Time, room int, includeDispatch bool) (lines []string) {
	type act struct {
		name, body, end string
		edit            bool
	}
	var did []act
	var opened []string
	then := func() {
		if len(opened) > 0 && len(did) == 0 {
			did = []act{{name: "looked at " + most(opened)}}
		} else if len(opened) > 0 {
			did[len(did)-1].end += "\n  then looked at " + most(opened)
		}
		opened = nil
	}
	known := func(e Event) bool { return !looked.IsZero() && !e.At.After(looked) }
	action := func(e Event) bool { return e.acts() && (includeDispatch || e.Kind != "dispatch") }
	from, again := len(evs), map[string]bool{}
	for n := 0; from > 0 && (n < 20 || n < actsSeen && !known(evs[from-1])); from-- { // arbitrary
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
			a.end = " → " + e.mark() + tail(short(veil(e.Out), outMax, 0), 160)
		}
		did = append(did, a)
	}
	then()
	room = max(room, 100*len(did)) // arbitrary: so much is left of each when there are very many
	left, sizes := room, []int(nil)
	for _, a := range did {
		left -= len([]rune(a.name + a.end))
		sizes = append(sizes, len([]rune(a.body)))
	}
	each := level(sizes, left)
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
		lines = append(lines, a.name+body+a.end)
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

// asked is what they were asked and have not answered. An answer stands among their words, with its question.
func asked(evs []Event) (lines []string) {
	for i, e := range evs {
		if e.Kind != "ask" || e.OK != nil && *e.OK || slices.ContainsFunc(evs[i+1:], func(x Event) bool { return x.Kind == "ask" && strings.Contains(x.Text, e.Text) }) {
			continue
		}
		lines = append(lines, clock(e.At)+map[bool]string{true: " no answer yet: ", false: " they never saw it or let it pass: "}[e.OK == nil]+short(e.Text, 1500, 300))
	}
	return lines
}

// barred is what the session was kept from and has not tried again. Whether the user gets asked can hang
// on what it did after that.
func barred(evs []Event) (lines []string) {
	after := 0
	for i := len(evs) - 1; i >= 0 && len(lines) < 3; i-- { // arbitrary
		e := evs[i]
		switch {
		case !e.Barred:
			if e.acts() {
				after++
			}
		case !slices.ContainsFunc(evs[i+1:], func(x Event) bool { return x.Kind == e.Kind && x.Text == e.Text }):
			l := clock(e.At) + " " + e.Kind + " " + short(e.title(), 160, 0) + " (" + plural(after, "action") + " after it)"
			if len(lines) == 0 { // they all say the same
				l += "\n" + short(e.Out, readMax, 0)
			}
			lines = append([]string{l}, lines...)
		}
	}
	return lines
}

// route is what the session said first when it had been given the goal: how it would do it and where. Once they have spoken again, that is
// no longer among what it told them since.
func route(evs []Event, g *Goal) (lines []string) {
	for _, e := range evs {
		if g == nil || !e.At.After(g.Set) {
			continue
		}
		if e.human() || len(lines) == 3 { // arbitrary: it may have to look first
			break
		}
		if e.Kind == "say" {
			lines = append(lines, short(e.Text, 300, 0))
		}
	}
	return lines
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
