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
	Tree   string
	Wrote  []Event  // what the user wrote on that tree with their own hands
	Open   []string // commands still going when the session stopped
	Dir    string   // where files the user named by their name alone are; empty: do not look on the disk
}

var (
	spaces = regexp.MustCompile(`\s*\n\s*`)
	pasted = regexp.MustCompile(`(?s)<pasted_content[^>]*>(.*?)</pasted_content[^>]*>`)
	cdPart = regexp.MustCompile(`^[(\s]*(cd\s+("[^"]*"|'[^']*'|\S+)\s*(&&|;)\s*)+`)
)

// A step is named by the label the session gave it, or by the command without its leading cd.
func (e Event) title() string { return firstOf(e.Note, cdPart.ReplaceAllString(e.Text, "")) }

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

// What happened in one stretch, counted.
func counted(evs []Event) string {
	files, order := map[string]int{}, []string{}
	var runs, bad, peers, reports int
	var sent []string
	for _, e := range evs {
		switch e.Kind {
		case "edit":
			f := filepath.Base(strings.ReplaceAll(e.Text, `\`, "/"))
			if files[f] == 0 {
				order = append(order, f)
			}
			files[f]++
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
		}
	}
	var p []string
	if len(order) > 0 {
		slices.SortStableFunc(order, func(a, b string) int { return files[b] - files[a] })
		var f []string
		for _, n := range order[:min(6, len(order))] {
			f = append(f, fmt.Sprintf("%s ×%d", n, files[n]))
		}
		s := "edited " + strings.Join(f, ", ")
		if len(order) > 6 {
			s += fmt.Sprintf(" and %d more", len(order)-6)
		}
		p = append(p, s)
	}
	if runs > 0 {
		s := plural(runs, "command")
		if bad > 0 {
			s += fmt.Sprintf(" (%d failed)", bad)
		}
		p = append(p, s)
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
	for _, e := range evs {
		if !e.human() {
			continue
		}
		for _, p := range namedFile.FindAllString(e.Text, -1) {
			// "seefacts.txt" without a space in between happens in scripts that do not use any
			p = firstOf(strings.TrimLeftFunc(p, func(r rune) bool { return r > 0x2e80 }), p)
			if seen[same(p)] || len(lines) == 4 { // arbitrary
				continue
			}
			seen[same(p)] = true
			text := beginning(dir, p, readMax)
			if i := slices.IndexFunc(evs, func(x Event) bool {
				return x.Kind == "read" && x.Out != "" && strings.HasSuffix("/"+same(x.Text), "/"+strings.TrimLeft(same(p), "/"))
			}); text == "" && i >= 0 {
				text = evs[i].Out
			}
			if text != "" {
				lines = append(lines, "## "+p+"\n"+text)
			}
		}
	}
	return lines
}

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
const itsOwnWay = "It knows the way better than you do: leave out rests_on, drop, show and do."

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
	n := len(m.Events)
	letters, given := m.Events, task(m.Events)
	if given != nil {
		sec("The piece of work this session was launched with (not the user's words; where they differ, the user's words win)", short(given.Text, 5000, 1000))
		letters = letters[slices.IndexFunc(letters, Event.arrived)+1:]
	}
	fresh := moment == atNews && n > 0 && m.Events[n-1].Kind == "peer" && len(letters) > 0
	if fresh {
		letters = letters[:len(letters)-1]
	}
	sec("What other sessions sent (not the user's words; where they differ, the user's words win)", mail(letters, "peer", 5, 900, 100)...)
	if m.Tree != "" {
		sec("The project: its parts and where each stands", m.Tree)
	}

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
		sec("What you worked out last time, still in force", m.Brief)
	}

	if moment == atNews {
		if n > 0 && !m.Events[n-1].human() {
			if fresh {
				sec("What has just arrived: a message from another session (not the user's words)", mail(m.Events[n-1:], "peer", 1, 4000, 500)...)
			}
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
	var did []string
	for _, e := range since {
		if !e.acts() {
			continue
		}
		l := clock(e.At) + " " + e.Kind + " " + short(e.title(), 90, 0)
		if e.Kind != "edit" && e.Out != "" {
			l += " → " + e.mark() + tail(short(e.Out, 400, 0), 160)
		}
		did = append(did, l)
	}
	sec("The session's latest actions (oldest first; each result is the end of the raw output)", did[max(0, len(did)-20):]...)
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
		sec("What it wrote since they last spoke (the beginning of each file, as it is now)", made(since, m.Dir)...)
		still := ""
		if len(m.Open) > 0 {
			still = " Still going in the background, and it goes on by itself when one of them ends: " + strings.Join(m.Open, "; ")
		}
		sec("Now", "The session has stopped. They have its last reply in front of them."+still)
	} else {
		sec("Now", "The session is still working. It has not handed anything to the user. It knows the way better than you do: leave out rests_on and do.")
	}
	return b.String()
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
		l := clock(evs[i].At) + " " + short(evs[i].Text, min(n, limit), 0)
		limit -= len([]rune(l))
		lines = append(lines, l)
	}
	slices.Reverse(lines)
	return lines
}
