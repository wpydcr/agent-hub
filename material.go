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
	atTimer = "timer" // the session has been at it for a while and is still going
	atStop  = "stop"  // the session handed back to the user
)

// All limits here are arbitrary; most real sessions stay below them. The words come first: of what
// the session did, a fifth of the text gave the same answers in half the time.
const (
	wordsMax = 30000
	stepsMax = 3500
	toldMax  = 9000
)

type Material struct {
	Events []Event  // the whole conversation, oldest first
	Parent []Event  // the session that launched this one
	Kept   []string // the user's words from other work that still count
	Brief  string   // the brief in force; left empty when the user spoke, their words get a fresh look
	Stands []string // what was missing by it and the limits in it, numbered
	Tree   string
	Below  []string // how the sessions it launched are doing
	Wrote  []Event  // what the user wrote on that tree with their own hands
	Open   []string // commands still going when the session stopped
	Dir    string   // where files the user named by their name alone are; empty: do not look on the disk
	Silent bool     // the host tells the session that launched this one nothing
	Woken  int      // how often it was sent back since it last got something to do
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

// One line; when too long, keep the head and the end.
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
		l = append(l, fmt.Sprintf("%s ×%d", n, count[n]))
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
			files = append(files, filepath.Base(strings.ReplaceAll(e.Text, `\`, "/")))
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

// When too long, keep the first lines and the recent ones, drop the oldest in between and say so.
func fit(lines []string, limit, head, recent int) []string {
	total, drop := 0, 0
	for _, l := range lines {
		total += len([]rune(l))
	}
	for total > limit && len(lines)-head-drop > recent {
		total -= len([]rune(lines[head+drop]))
		drop++
	}
	if drop == 0 {
		return lines
	}
	return slices.Concat(lines[:head], []string{fmt.Sprintf("… %d older lines left out …", drop)}, lines[head+drop:])
}

// Everything the user said. [n] numbers the messages.
func words(evs []Event) (at []int, lines []string) {
	for i, e := range evs {
		if e.human() && strings.TrimSpace(e.Text) != "" {
			at = append(at, i)
		}
	}
	for j, i := range at {
		e, limit := evs[i], 400 // the newer, the fuller
		if j == len(at)-1 {
			limit = 4000
		} else if j >= len(at)-12 {
			limit = 700
		}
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
		lines = append(lines, s+short(e.Text, limit, 0))
	}
	return at, lines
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

// A file named in the user's words is part of what they said.
// ponytail: a path with spaces is cut short and not found.
var namedFile = regexp.MustCompile(`(?i)(?:[a-z]:[\\/])?[^\s"'<>|*?:，。；：！？（）、“”‘’]+\.(?:md|txt|tex|csv|json|ya?ml|html?)\b`)

func handed(evs []Event, dir string) (lines []string) {
	seen := map[string]bool{}
	same := func(p string) string { return strings.ToLower(strings.ReplaceAll(p, `\`, "/")) }
	left := 4 * readMax // arbitrary; what they named last counts most
	for i := len(evs) - 1; i >= 0; i-- {
		var here []string
		for _, at := range namedFile.FindAllStringIndex(evs[i].Text, -1) {
			p := evs[i].Text[at[0]:at[1]]
			// "seefacts.txt" without a space in between happens in scripts that do not use any
			p = firstOf(strings.TrimLeftFunc(p, func(r rune) bool { return r > 0x2e80 }), p)
			if !evs[i].human() || seen[same(p)] || left <= 0 {
				continue
			}
			seen[same(p)] = true
			t := beginning(dir, p, readMax)
			if j := slices.IndexFunc(evs, func(x Event) bool {
				return x.Kind == "read" && x.Out != "" && strings.HasSuffix("/"+same(x.Text), "/"+strings.TrimLeft(same(p), "/"))
			}); t == "" && j >= 0 {
				t = evs[j].Out
			}
			if t == "" {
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

// made is the result itself, not what the session says about it: the files it wrote since they last
// spoke, the latest first, as they are on the disk.
func made(evs []Event, dir string) (lines []string) {
	seen := map[string]bool{}
	for i := len(evs) - 1; i >= 0 && len(lines) < 4; i-- { // arbitrary
		p := evs[i].Text
		if evs[i].Kind != "edit" || seen[p] {
			continue
		}
		seen[p] = true
		if t := beginning(dir, p, 2000); t != "" {
			lines = append(lines, "## "+p+"\n"+t)
		}
	}
	return lines
}

// beginning reads the first part of a text file. A page or a picture that is not text says nothing here.
func beginning(dir, p string, limit int) string {
	if !filepath.IsAbs(p) {
		if dir == "" {
			return ""
		}
		p = filepath.Join(dir, p)
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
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
// only when a session has stopped.
const itsOwnWay = "It knows the way better than you do: leave out drop, show and do."

func mail(evs []Event, kind string, keep, front, end int) (lines []string) {
	for _, e := range evs {
		if e.Kind == kind {
			lines = append(lines, clock(e.At)+" "+e.From+": "+short(e.Text, front, end))
		}
	}
	if n := len(lines) - keep; n > 0 {
		lines = append([]string{fmt.Sprintf("… %d older ones left out …", n)}, lines[n:]...)
	}
	return lines
}

func (m Material) text(moment string) string {
	var b strings.Builder
	sec := func(title string, lines ...string) {
		if len(lines) > 0 {
			b.WriteString("# " + title + "\n" + strings.Join(lines, "\n") + "\n\n")
		}
	}
	at, said := words(m.Events)
	if len(said) == 0 {
		said = []string{"(nothing in this session can be traced to the user)"}
	}
	sec("What they said (copied from the raw record, oldest first; what the session asked is not theirs)", fit(said, wordsMax, 5, 12)...)
	sec("Files they named in those words (the beginning of each, as it is now)", handed(m.Events, m.Dir)...)
	if _, up := words(m.Parent); len(up) > 0 {
		sec("What they said in the main session that launched this one", fit(up, wordsMax/3, 3, 8)...)
	}
	var wrote []string
	for _, e := range m.Wrote {
		wrote = append(wrote, clock(e.At)+" "+short(e.Text, 300, 0))
	}
	sec("What they wrote on the project's map", wrote...)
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
	since := m.Events[from:] // everything since they last spoke
	sec("What the session did after each message (counted by the program)", fit(steps(m.Events, at, label), stepsMax, 0, 2)...)
	if m.Brief != "" {
		sec("What you worked out last time, still in force (what has come since can prove a line of it wrong, a second opinion on the same facts cannot)", m.Brief)
	}

	sec("What they were still owed and what they had set when you last looked (each stays until you put its number into done_with)", m.Stands...)

	if moment == atNews {
		if newest >= 0 && !m.Events[newest].human() {
			sec("What has just arrived: a message from another session (not the user's words)", mail(letters[fresh:], "peer", 3, 4000, 500)...)
			sec("What has just arrived: reports from helpers", mail(since, "report", 4, 1500, 700)...)
			sec("What the session has told them since they last spoke", told(since, toldMax/3)...)
			sec("Now", "The session is still working and has not acted on this yet. "+itsOwnWay)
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
		sec("Now", "They have just sent the last message. The session has not acted on it yet. "+itsOwnWay)
		return b.String()
	}

	sec("What helpers have reported since they last spoke", mail(since, "report", 6, 700, 300)...)
	sec("The same command run again and again", repeats(since)...)
	sec("The session's latest actions (oldest first; each result is the end of the raw output)", latest(since, 20)...)
	open := ""
	for _, e := range m.Events {
		if e.Kind == "plan" {
			open = e.Text
		}
	}
	if open != "" {
		sec("What is still open on the session's own list", open)
	}
	sec("What it has told them since they last spoke (oldest first)", told(since, toldMax)...)
	if moment == atStop {
		sec("What the host's own checks refused to the session, not the user (in the host's words: how the user gets asked)", barred(since)...)
		sec("What it wrote since they last spoke (the beginning of each file, as it is now)", made(since, m.Dir)...)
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
		sec("Now", "The session has stopped. They have its last reply in front of them."+still)
	} else {
		sec("Now", "The session is still working. It has not handed anything to the user. It knows the way better than you do: leave out do.")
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
	case sent.IsZero():
		s += " The session that launched it sees nothing of this reply, and nothing was ever sent to it."
	case sent.Before(did):
		s += " The session that launched it sees nothing of this reply; the last message to it went out at " + clock(sent) + ", and work has been done since."
	default:
		s += " The session that launched it was written to at " + clock(sent) + "."
	}
	return s
}

// latest is what the session did last and what came of it.
func latest(evs []Event, n int) (lines []string) {
	for _, e := range evs {
		if !e.acts() {
			continue
		}
		l := clock(e.At) + " " + e.Kind + " " + short(e.title(), 120, 0)
		if e.Kind != "edit" && e.Out != "" {
			l += " → " + e.mark() + tail(short(e.Out, 400, 0), 160)
		}
		lines = append(lines, l)
	}
	return lines[max(0, len(lines)-n):]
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
		l := clock(evs[i].At) + " " + short(evs[i].Text, min(n, limit), 0)
		limit -= len([]rune(l))
		lines = append(lines, l)
	}
	slices.Reverse(lines)
	return lines
}
