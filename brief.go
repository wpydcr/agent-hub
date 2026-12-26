package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed prompts/think.md
var thinkPrompt string

// Brief is what the outsider hands over: what the user wants, what of it is there, what they set. Only
// about a session that has stopped does it also say how to go on. Or nothing has to change.
type Brief struct {
	Leave yes          `json:"leave,omitempty"`
	Next  string       `json:"next,omitempty"` // what the user would say now; it settles whether anything has to be said
	Want  string       `json:"want,omitempty"`
	Bar   many[Demand] `json:"bar,omitempty"`
	Owed  []Demand     `json:"owed,omitempty"` // kept by the program: what was missing in earlier briefs and still is
	Done  nums         `json:"done_with,omitempty"`
	Size  string       `json:"size,omitempty"` // answer small work
	Tell  string       `json:"tell_them,omitempty"`
	Parts many[string] `json:"parts,omitempty"` // ids on the project's map that this is about
	Again yes          `json:"again,omitempty"` // their last message had to correct the session
	First string       `json:"look_first,omitempty"`
	Not   string       `json:"not_theirs,omitempty"` // passed off as their wish, and they never said it
	Holds many[Hold]   `json:"holds,omitempty"`
	Drop  string       `json:"drop,omitempty"`
	Show  string       `json:"show,omitempty"`
	Do    many[Piece]  `json:"do,omitempty"`
	Off   *Course      `json:"off,omitempty"` // kept by the program: the session has come off what they want, and has to hear that
}

// Course is where the work of a session leads that has been at it for a while.
type Course struct {
	Job   string     `json:"job"`
	Ends  string     `json:"ends_in"`
	Cause string     `json:"cause"`
	Hand  many[Hand] `json:"in_hand"`
	Open  string     `json:"open"`
	Say   string     `json:"say"`
	Tell  string     `json:"tell_them"`
}

// Hand is one of the things a session is at. Each gets its own verdict: with one for all of them, the piece that is right
// covered up for the others in 9 of 14 looks that let a session go on the wrong way.
type Hand struct {
	What    string `json:"what"`
	Without string `json:"without"` // what they would miss if it came off
	Against string `json:"against"`
	Course  string `json:"course"`
}

func (h Hand) on() bool { return strings.Contains(strings.ToLower(h.Course), "on its way") }

type Demand struct {
	Must  string `json:"must"`
	Quote string `json:"quote,omitempty"`
	By    string `json:"by,omitempty"`  // whose words these are; empty: the user's
	There string `json:"there"`         // seen claimed no
	Why   string `json:"why,omitempty"` // what shows it

	Since time.Time `json:"since,omitzero"` // kept by the program: when it was first written down
}

type Hold struct {
	Rule  string `json:"rule"`
	Quote string `json:"quote"`
	By    string `json:"by,omitempty"`
	Until string `json:"until,omitempty"`
}

type Piece struct {
	Result string `json:"result"`
	Good   string `json:"good,omitempty"`
	Start  yes    `json:"can_start"`
	Who    string `json:"who"`
}

// yes also takes "true" in quotation marks: a whole brief must not be lost over that.
type yes bool

func (y *yes) UnmarshalJSON(b []byte) error {
	*y = yes(strings.HasPrefix(strings.ToLower(strings.Trim(string(b), `" `)), "true"))
	return nil
}

// many takes one thing for a list of them.
type many[T any] []T

func (m *many[T]) UnmarshalJSON(b []byte) error {
	var l []json.RawMessage
	if json.Unmarshal(b, &l) != nil {
		l = []json.RawMessage{b}
	}
	for _, x := range l {
		var v T
		json.Unmarshal(x, &v) // what has the right shape in there is read all the same
		*m = append(*m, v)
	}
	return nil
}

// A bare text for a demand is what it is about.
func (d *Demand) UnmarshalJSON(b []byte) error {
	type plain Demand
	if json.Unmarshal(b, &d.Must) == nil {
		return nil
	}
	return json.Unmarshal(b, (*plain)(d))
}

// object reads the first JSON object in a reply that may have words around it. What has the wrong shape in
// there is left out: a whole answer must not be lost over that.
func object(s string, v any) error {
	for i := 0; ; i++ {
		j := strings.IndexByte(s[i:], '{')
		if j < 0 {
			return errors.New("no answer in: " + tail(s, 200))
		}
		i += j
		var shape *json.UnmarshalTypeError
		if err := json.NewDecoder(strings.NewReader(s[i:])).Decode(v); err == nil || errors.As(err, &shape) {
			return nil
		}
	}
}

// nums takes numbers however they are written.
type nums []int

func (n *nums) UnmarshalJSON(b []byte) error {
	for _, x := range strings.FieldsFunc(string(b), func(r rune) bool { return r < '0' || r > '9' }) {
		if i, err := strconv.Atoi(x); err == nil {
			*n = append(*n, i)
		}
	}
	return nil
}

// parseBrief reads the reply and looks up every quote in the record. A wrong quote goes, and a rule that
// rests on a wrong quote goes with it. Words that are not the user's say whose they are: nothing is
// asked or forbidden in the user's name unless they said so.
func parseBrief(reply string, evs []Event) (b Brief, err error) {
	if err = object(reply, &b); err != nil || b.Leave {
		return b, err
	}
	b.Bar = slices.DeleteFunc(b.Bar, func(d Demand) bool { return d.Must == "" })
	for i := range b.Bar {
		d := &b.Bar[i]
		d.Quote, d.By, _ = whose(d.Quote, evs)
	}
	holds := b.Holds
	b.Holds = nil
	for _, h := range holds {
		ok := false
		if h.Quote, h.By, ok = whose(h.Quote, evs); ok && h.Rule != "" {
			b.Holds = append(b.Holds, h)
		}
	}
	if b.Want == "" || len(b.Bar)+len(b.Do) == 0 && b.Size != "answer" {
		return b, errors.New("the brief says nothing: " + tail(reply, 200))
	}
	return b, nil
}

// steered is the brief in force with what the outsider made of where the work leads. What it said last about the way there
// is out of date.
func (b Brief) steered(reply string, evs []Event) (Brief, error) {
	var c Course
	if err := object(reply, &c); err != nil {
		return b, err
	}
	c.Hand = slices.DeleteFunc(c.Hand, func(h Hand) bool { return h.What == "" || h.Course == "" })
	if len(c.Hand) == 0 {
		return b, errors.New("nothing about what it is at: " + tail(reply, 200))
	}
	on := true
	for i, h := range c.Hand {
		quote, by, _ := whose(h.Against, evs)
		if by != "" { // nothing is forbidden in their name that they never said
			quote = ""
		}
		c.Hand[i].Against, on = quote, on && h.on()
	}
	b.Leave, b.Again, b.Next, b.Tell, b.Drop, b.Show, b.Do, b.Off = yes(on), false, c.Say, c.Tell, "", "", nil, &c
	return b, nil
}

// Where a model puts a quote together from several places. It may copy the number of the message too.
var gaps = regexp.MustCompile(`…|\.{3}|[;；\n/"“”]|\[\d+\]`)

// whose says whose words a quote is made of, and gives it back as it stands there.
func whose(quote string, evs []Event) (as, by string, ok bool) {
	if squeeze(quote) == "" {
		return "", "", false
	}
	look := func(who string, evs []Event, theirs func(Event) bool) bool {
		in := func(piece string) (string, bool) {
			for _, e := range evs {
				if from, to := find(e.Text, piece); theirs(e) && to > 0 {
					return clauseOf(e.Text, from, to), true
				}
			}
			return "", false
		}
		if as, ok = in(quote); !ok {
			var parts []string
			for _, piece := range gaps.Split(quote, -1) {
				if squeeze(piece) == "" {
					continue
				}
				p, found := in(piece)
				if !found {
					return false
				}
				parts = append(parts, p)
			}
			as, ok = strings.Join(parts, " … "), true
		}
		by = who
		return true
	}
	peer := func(e Event) bool { return e.Kind == "peer" }
	if look("", evs, func(e Event) bool { return e.human() || e.Kind == "goal" && e.From == "user" }) {
		return
	}
	if t := task(evs); t != nil && look("your task", []Event{*t}, peer) {
		return
	}
	for _, e := range evs {
		if e.Kind == "rules" && look(filepath.Base(strings.ReplaceAll(e.From, `\`, "/")), []Event{e}, func(Event) bool { return true }) {
			return
		}
	}
	look("another session", evs, peer)
	return
}

// find says where the words of q stand in s. Spaces and marks do not count: a model that copies a sentence
// likes to put its own kind of comma into it. A piece of a word is no word.
func find(s, q string) (from, to int) {
	want := []rune(squeeze(q))
	var have []rune
	var at []int
	for i, r := range s {
		if x := squeeze(string(r)); x != "" {
			have, at = append(have, []rune(x)[0]), append(at, i)
		}
	}
	for i := 0; len(want) > 0 && i+len(want) <= len(have); i++ {
		if !slices.Equal(have[i:i+len(want)], want) {
			continue
		}
		from, to = at[i], at[i+len(want)-1]
		_, n := utf8.DecodeRuneInString(s[to:])
		if to += n; !splits(s, from) && !splits(s, to) {
			return from, to
		}
	}
	return 0, 0
}

// splits says whether a place in a text is in the middle of a word. In some scripts nobody can tell.
func splits(s string, at int) bool {
	a, _ := utf8.DecodeLastRuneInString(s[:at])
	b, _ := utf8.DecodeRuneInString(s[at:])
	return spaced(a) && spaced(b)
}

// spaced: a letter or a digit of a script that has spaces between its words.
func spaced(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r)) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
}

// clauseOf gives back a very short quote with the clause it stands in: a "not" may have been next to it.
func clauseOf(s string, from, to int) string {
	if len([]rune(squeeze(s[from:to]))) < 8 { // arbitrary
		if i := clause.FindAllStringIndex(s[:from], -1); i != nil {
			from = i[len(i)-1][1]
		} else {
			from = 0
		}
		if i := clause.FindStringIndex(s[to:]); i != nil {
			to += i[0]
		} else {
			to = len(s)
		}
	}
	return short(strings.Join(strings.Fields(strings.TrimRight(s[from:to], " \n.,;!?。，；！？")), " "), 200, 60)
}

// Arbitrary. barMax, owedShown and holdsShown are what a session has to read, the outsider sees all of it.
const (
	barMax     = 5
	owedShown  = 5
	owedMax    = 100
	holdsShown = 8
	holdsMax   = 40
)

func missing(bar []Demand) []Demand {
	return slices.DeleteFunc(slices.Clone(bar), func(d Demand) bool { return d.There == "seen" })
}

// idle: they only asked something, and nothing from before is owed.
func (b Brief) idle() bool { return b.Size == "answer" && len(b.Owed) == 0 }

// open is what was missing by this brief, the oldest first.
func (b Brief) open() []Demand { return slices.Concat(b.Owed, missing(b.Bar)) }

// standing is what stays until the outsider puts its number into done_with.
func (b Brief) standing() (lines []string) {
	for _, d := range b.open() {
		since := ""
		if !d.Since.IsZero() {
			since = " since " + clock(d.Since)
		}
		lines = append(lines, fmt.Sprintf("%d. owed%s: %s", len(lines)+1, since, d))
	}
	for _, h := range b.Holds {
		lines = append(lines, fmt.Sprintf("%d. limit: %s", len(lines)+1, h))
	}
	return lines
}

// carry takes over what stood in the last brief. Each is written afresh for the work at hand, and they may
// have turned to something else: that must not make anybody forget what they are owed or what they set.
// Nor must it get lost that they asked for more at once than a session can keep in view.
func (b Brief) carry(last Brief) Brief {
	b.Owed = nil
	first := min(barMax, len(b.Bar))
	n := 0
	stays := func() bool { n++; return !slices.Contains(b.Done, n) }
	old, now := last.open(), time.Now()
	quotes := func(d Demand) string { return squeeze(d.Quote) }
	rests := func(h Hold) string { return squeeze(h.Quote) }
	for i := range b.Bar {
		if b.Bar[i].Since = now; last.Want == "" && len(old) == 0 {
			continue
		}
		for _, d := range slices.Concat(old, last.Bar) {
			if d.Must == b.Bar[i].Must || same(b.Bar[i], b.Bar, d, old, quotes) {
				b.Bar[i].Since = d.Since
				break
			}
		}
	}
	for _, d := range old {
		if stays() && !slices.ContainsFunc(b.Bar, func(x Demand) bool { return x.Must == d.Must || same(x, b.Bar, d, old, quotes) }) {
			b.Owed = append(b.Owed, d)
		}
	}
	var holds []Hold
	for _, h := range last.Holds {
		if stays() && !slices.ContainsFunc(b.Holds, func(x Hold) bool { return x.Rule == h.Rule || same(x, b.Holds, h, last.Holds, rests) }) {
			holds = append(holds, h)
		}
	}
	b.Bar, b.Owed = b.Bar[:first], append(b.Owed, missing(b.Bar[first:])...)
	b.Holds = append(holds, b.Holds...)
	b.Owed, b.Holds, b.Done = b.Owed[max(0, len(b.Owed)-owedMax):], b.Holds[max(0, len(b.Holds)-holdsMax):], nil
	return b
}

// same: each time it is written in other words, so the quote tells what was meant. It cannot where several
// things rest on one sentence.
func same[T any](a T, as []T, b T, bs []T, quote func(T) string) bool {
	once := func(l []T) bool {
		n := 0
		for _, x := range l {
			if quote(x) == quote(a) {
				n++
			}
		}
		return n <= 1
	}
	return quote(a) != "" && quote(a) == quote(b) && once(as) && once(bs)
}

// came is what the next one to look has to know of this look: what it struck off, what it stopped, where it
// sent the session.
func (b Brief) came(last Brief) string {
	var p []string
	stood := last.standing()
	for _, n := range b.Done {
		if n > 0 && n <= len(stood) {
			_, l, _ := strings.Cut(stood[n-1], ": ")
			p = append(p, "struck off: "+short(l, 150, 50))
		}
	}
	if b.Off != nil {
		for _, h := range b.Off.Hand {
			if !h.on() {
				p = append(p, fmt.Sprintf("told it %q: %s", h.Course, h.What))
			}
		}
	}
	if b.Drop != "" {
		p = append(p, "told it to stop: "+b.Drop)
	}
	if b.Show != "" {
		p = append(p, "told it to give them right then: "+b.Show)
	}
	for _, start := range []yes{true, false} {
		for _, x := range b.Do {
			if x.Start == start {
				p = append(p, map[yes]string{true: "sent it back to: ", false: "after that: "}[start]+x.Result)
			}
		}
	}
	return strings.Join(p, "; ")
}

// at leaves of the brief what the outsider may say at that moment, whatever it wrote.
func (b Brief) at(moment string) Brief {
	if moment != atStop {
		b.Do, b.Show = nil, ""
		if !bool(b.Again) { // what has to stop right now they say themselves
			b.Drop = ""
		}
	}
	return b
}

// hand is the brief as it is put before a session that is about to act, to ask, or that has stopped,
// with whatever else it has to know at that moment.
func (b Brief) hand(what, known string) string {
	if b.Off != nil {
		return "agent-hub held this back so that you read this first: somebody who has not followed you looked at what you have in hand, and not all of it is the job they gave.\n\n" + b.Off.String() + known +
			"\nCome off what is not part of it, call back whoever is out for that, and put nothing of the same kind in its place. Where you were mending spots, get at what brings them about. Settle the rest from the end back: what does the job end in, and what closes the gap to that? If what you were about to do is part of it, do it again. Do not answer this."
	}
	text := b.String() + known
	switch what {
	case "stop":
		return "agent-hub read what you have just handed over, and it is not done yet.\n\n" + text + "\nGo on from here. Do not answer this."
	case "ask":
		return "agent-hub held this question back: you can go on without asking them.\n\n" + text + "\nDo not answer this."
	}
	return "agent-hub held this back so that you read this first: what the user wants, worked out from the record by somebody who has not followed you.\n\n" + text +
		"\nThe way there is yours. Settle it from the end back: what closes that gap, whether it exists already, here or elsewhere, what comes first, what can go out side by side. If what you were about to do is part of that, do it again; if not, do what is. Do not answer this."
}

func (c Course) String() (s string) {
	lines := [][2]string{{"The job they gave", c.Job}, {"It ends in", c.Ends}, {"What brings about what they complain of", c.Cause}}
	for _, h := range c.Hand {
		if h.on() {
			lines = append(lines, [2]string{"Part of it, go on with that", h.What})
		} else {
			lines = append(lines, [2]string{"Not part of it (" + h.Course + ")", h.What}, [2]string{"- without it they would miss", h.Without}, [2]string{"- their own words against it", h.Against})
		}
	}
	for _, l := range append(lines, [2]string{"Part of it, and nobody is at it", c.Open},
		[2]string{"What they would say if they looked in now (a guess: not their words, and it allows nothing)", c.Say}) {
		if l[1] != "" {
			s += l[0] + ": " + oneLine(l[1]) + "\n"
		}
	}
	return s
}

// String is the brief as a session reads it.
func (b Brief) String() string {
	var s strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&s, format+"\n", a...) }
	line("What they want: %s", b.Want)
	if len(b.Bar) > 0 {
		line("They say yes when:")
	}
	for _, d := range b.Bar {
		line("- %s", d)
	}
	if len(b.Owed) > 0 {
		line("Still owed to them from before:")
	}
	for _, d := range b.Owed[:min(owedShown, len(b.Owed))] { // the oldest: those are the ones forgotten
		line("- %s", d)
	}
	if rest := b.Owed[min(owedShown, len(b.Owed)):]; len(rest) > 0 {
		line("- and also: %s", names(rest, func(d Demand) string { return d.Must }))
	}
	if b.First != "" {
		line("Look at this before you make anything, unless you have by now: %s", b.First) // it went on reading while this was written
	}
	older := max(0, len(b.Holds)-holdsShown)
	for _, h := range b.Holds[older:] {
		line("%s", h)
	}
	if older > 0 {
		line("In force as well: %s", names(b.Holds[:older], func(h Hold) string { return h.Rule }))
	}
	if b.Not != "" {
		line("Nothing they said bears this out, whoever says so: %s", b.Not)
	}
	if b.Drop != "" {
		line("Stop: %s", b.Drop)
	}
	if b.Show != "" {
		line("Give them now: %s", b.Show)
	}
	for _, start := range []bool{true, false} {
		title := map[bool]string{true: "Now, side by side:", false: "Only after that:"}[start]
		for _, p := range b.Do {
			if bool(p.Start) != start {
				continue
			}
			if title != "" {
				line("%s", title)
				title = ""
			}
			who := map[string]string{"you": "you do it yourself", "helper": "hand it to a helper", "own session": "give it a session of its own"}[p.Who]
			l := "- " + p.Result + " [" + firstOf(who, p.Who, "you do it yourself") + "]"
			if p.Good != "" {
				l += " Good when: " + p.Good
			}
			line("%s", l)
		}
	}
	return s.String()
}

// names is a list of which there is no room for more than what each is called.
func names[T any](l []T, name func(T) string) (s string) {
	for i, x := range l {
		if len([]rune(s)) > 600 { // arbitrary
			return s + fmt.Sprintf("; and %d more", len(l)-i)
		}
		if s += "; "; i == 0 {
			s = ""
		}
		s += name(x)
	}
	return s
}

// String says nothing about a demand of which there is nothing to say yet: before the work has begun that is all of them.
func (d Demand) String() string {
	there := map[string]string{"seen": "there", "claimed": "only claimed so far"}[d.There]
	if d.Why != "" {
		there = firstOf(there, "not there yet") + ": " + oneLine(d.Why)
	}
	if there != "" {
		there = " [" + there + "]"
	}
	return d.Must + firstOf(quoted(d.Quote, d.By), " (not their words)") + there
}

func (h Hold) String() string {
	return "In force until " + firstOf(h.Until, "they lift it") + ": " + h.Rule + quoted(h.Quote, h.By)
}

func quoted(q, by string) string {
	if q == "" {
		return ""
	}
	if by != "" {
		by += ": "
	}
	return " — " + by + `"` + oneLine(q) + `"`
}
