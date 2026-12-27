package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed prompts/start.md
var startPrompt string

// Kept for callers that used the old name. Session decisions use startPrompt,
// arrivedPrompt, coursePrompt, and stopPrompt separately.
var thinkPrompt = startPrompt

// Brief is the small decision the outsider hands over. The goal is fixed for the
// lifetime of a session. A new goal belongs to a new session.
type Brief struct {
	Resume yes          `json:"resume,omitempty"`
	Switch string       `json:"switch,omitempty"` // verified new assignment, for a fresh session
	Leave  yes          `json:"leave,omitempty"`
	Next   string       `json:"next,omitempty"` // what the user would say now; it settles whether anything has to be said
	Goal   *Goal        `json:"goal,omitempty"`
	Want   string       `json:"want,omitempty"` // the job of the goal; without one, what the outsider took them to want
	Bar    many[Demand] `json:"bar,omitempty"`
	Owed   []Demand     `json:"owed,omitempty"` // kept by the program: what was missing in earlier briefs and still is
	Done   nums         `json:"done_with,omitempty"`
	Size   string       `json:"size,omitempty"` // answer small work
	Tell   string       `json:"tell_them,omitempty"`
	Parts  many[string] `json:"parts,omitempty"` // ids on the project's map that this is about
	Again  yes          `json:"again,omitempty"` // their last message had to correct the session
	First  string       `json:"look_first,omitempty"`
	Not    string       `json:"not_theirs,omitempty"` // passed off as their wish, and they never said it
	Holds  many[Hold]   `json:"holds,omitempty"`
	Drop   string       `json:"drop,omitempty"`
	Show   string       `json:"show,omitempty"`
	Do     many[Piece]  `json:"do,omitempty"`
	Off    *Course      `json:"off,omitempty"` // kept by the program: the session has come off what they want, and has to hear that
}

// Goal is the job they gave at the start. Later looks measure against it.
type Goal struct {
	Job    string       `json:"job"`
	Kind   string       `json:"kind"` // what a job with that verb ends in, a key of over
	Ends   string       `json:"ends_in"`
	Beside many[string] `json:"beside,omitempty"` // jobs close to it that are not part of it
	Quote  string       `json:"quote,omitempty"`
	By     string       `json:"by,omitempty"` // recorded source, never taken from a model
	Tell   string       `json:"tell_them,omitempty"`
	Over   string       `json:"tell_end,omitempty"`

	At  time.Time `json:"at,omitzero"`  // kept by the program: up to here their words have been weighed for it
	Set time.Time `json:"set,omitzero"` // and up to here it was made of them
}

// over says when a job of that kind is over. The outsider only names the kind. Left to say it in its own words each time, it
// wrote once that a choice ends in an answer and once that it ends in something ready for use, and with the second in front of
// it a look lets a session go on for hours making good what was only to be judged.
var over = map[string]string{
	"answer": "They want an answer. It is over when they have it, also when it is that nothing will do yet and what stands in the way. To put right, speed up or build on one of the things looked at is another job, however much that one would gain by it.",
	"thing":  "They want the thing itself. It is over when it holds where they will use it.",
	"cure":   "They want the trouble gone. It is over when what brings it about is gone, everywhere it shows. To mend the spot they pointed at is not that.",
	"care":   "They want others to get there. It is over when each of those has what they want of it. To do it for them is another job.",
}

func (g Goal) String() string {
	s := g.Job
	if g.Ends != "" {
		s += "\nIt ends in: " + oneLine(g.Ends)
	}
	if o := over[g.Kind]; o != "" {
		s += "\n" + o
	}
	if len(g.Beside) > 0 {
		s += "\nClose to it and not part of it: " + strings.Join(g.Beside, "; ")
	}
	return s
}

// A goal comes from one message in this session. For a delegated job the
// sender's assignment has its own label and never becomes the user's words.
func assignments(evs []Event) (out []Event) {
	given := task(evs)
	start := 0
	for i, e := range slices.Backward(evs) {
		if e.Kind == "goal" && e.From == "user" && e.Text == "" {
			start = i + 1
			break
		}
	}
	for i, e := range evs {
		if e.human() || i >= start && e.Kind == "goal" && e.From == "user" || given != nil && e.Kind == "peer" && given.From == e.From {
			out = append(out, e)
		}
	}
	return out
}

func directQuote(text, quote string) bool {
	return strings.TrimSpace(quote) != "" && strings.Contains(text, quote)
}

func (b Brief) settle(last *Goal, evs []Event) Brief {
	src := assignments(evs)
	if last == nil {
		if b.Size == "answer" {
			return Brief{Size: "answer", Tell: b.Tell}
		}
		quote, ends := b.Want, ""
		if b.Goal != nil {
			quote, ends = b.Goal.Quote, b.Goal.Ends
		}
		quote = strings.TrimSpace(quote)
		i := slices.IndexFunc(src, func(e Event) bool { return directQuote(e.Text, quote) })
		if i < 0 {
			b.Goal, b.Want, b.Switch = nil, "", ""
			return b
		}
		e := src[i]
		last = &Goal{Job: quote, Quote: quote, By: e.Kind, Ends: ends, At: e.At, Set: e.At}
		if b.Switch == "" {
			last.Tell = b.Tell
		}
		src = src[i+1:]
	}
	g := *last
	b.Goal, b.Want = &g, g.Job
	b.Switch = strings.TrimSpace(b.Switch)
	found := false
	for _, e := range src {
		if e.At.After(last.At) {
			found = found || directQuote(e.Text, b.Switch)
			if e.At.After(g.At) {
				g.At = e.At
			}
		}
	}
	if !found || b.Switch == g.Quote {
		b.Switch = ""
	}
	return b
}

// idles: they only asked something, and nothing has to stop.
func (b Brief) idles() bool { return b.Size == "answer" && b.Drop == "" && b.Off == nil }

// Course is where the work of a session leads that has been at it for a while.
type Course struct {
	Job   string      `json:"job"` // kept by the program: the goal it was measured against
	Cause string      `json:"cause"`
	Hand  many[Hand]  `json:"in_hand"`
	Share many[Piece] `json:"share,omitempty"`
	Open  string      `json:"open"`
	Say   string      `json:"say"`
	Tell  string      `json:"tell_them"`
}

// on: all it has in hand is part of the job.
func (c Course) on() bool { return !slices.ContainsFunc(c.Hand, func(h Hand) bool { return !h.on() }) }

// Hand is one of the things a session is at. Each gets its own verdict: with one for all of them, the piece that is right
// covered up for the others in 9 of 14 looks that let a session go on the wrong way.
type Hand struct {
	What    string `json:"what"`
	Without string `json:"without"` // what they would miss if it came off
	Against string `json:"against"`
	Course  string `json:"course"`
}

var verdict = regexp.MustCompile(`(?i)on its way|against them|lost sight|mending spots`)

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

	Said time.Time `json:"said,omitzero"` // kept by the program: when they said it
}

type Piece struct {
	Result string `json:"result"`
	Good   string `json:"good,omitempty"`
	Start  yes    `json:"can_start"`
	Who    string `json:"who"`

	With string `json:"with,omitempty"` // kept by the program: the host's tool that opens a session
}

// out: somebody else can do it, and right away.
func (p Piece) out() bool { return bool(p.Start) && (p.Who == "helper" || p.Who == "own session") }

// apart is what can go on side by side, when some of it is for others.
func (b Brief) apart() []Piece {
	l := slices.DeleteFunc(slices.Clone(b.Do), func(p Piece) bool { return !bool(p.Start) })
	if !slices.ContainsFunc(l, Piece.out) {
		return nil
	}
	return l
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
	if err = object(reply, &b); err != nil {
		return b, err
	}
	// The model may know the old schema, but these fields create cross-round
	// memory and side work. The current record is the only source of truth.
	b.Owed, b.Holds, b.Done = nil, nil, nil
	if b.Goal != nil {
		b.Goal.Beside = nil
	}
	b.Bar = slices.DeleteFunc(b.Bar, func(d Demand) bool { return d.Must == "" })
	for i := range b.Bar {
		d := &b.Bar[i]
		quote, ok := d.Quote, false
		if d.Quote, d.By, ok = whose(quote, evs); !ok { // a limit needs it word for word: with one word more or less it may forbid the opposite
			d.Quote = meant(quote, evs)
		}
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
	c.Hand = slices.DeleteFunc(c.Hand, func(h Hand) bool { return h.What == "" || !verdict.MatchString(h.Course) }) // what nobody can read stops nobody
	if len(c.Hand) == 0 {
		return b, errors.New("nothing about what it is at: " + tail(reply, 200))
	}
	for i, h := range c.Hand {
		quote, by, _ := whose(h.Against, evs)
		if by != "" { // nothing is forbidden in their name that they never said
			quote = ""
		}
		if c.Hand[i].Against = quote; quote == "" && strings.EqualFold(verdict.FindString(h.Course), "against them") {
			c.Hand[i].Course = "on its way (no words of theirs are against it)" // that verdict is nothing but their words
			c.Say = ""                                                          // it was guessed from the same
		}
	}
	if b.Goal != nil {
		c.Job = b.Goal.String()
	}
	c.Share = slices.DeleteFunc(c.Share, func(p Piece) bool { return !p.out() })
	// A normal on-course look is silent. A drift or a large independent piece
	// must be stored so the next action can carry one line or dispatch it.
	b.Leave, b.Again, b.Next, b.Tell, b.Drop, b.Show, b.Do, b.Off = yes(c.on() && len(c.Share) == 0 && c.Say == ""), false, c.Say, c.Tell, "", "", c.Share, &c
	return b, nil
}

// shared is the same brief with what others can do meanwhile. It is asked for only when all in hand is part of the job, and by
// itself: asked both at once, the outsider went easy on sessions that had come off their way. The user gets no line about it: whether the
// session sends anything out nobody knows yet, and when it does the app shows them.
func (b Brief) shared(reply string) (Brief, error) {
	var out struct {
		Do many[Piece]
	}
	if err := object(reply, &out); err != nil {
		return b, err
	}
	if out.Do = slices.DeleteFunc(out.Do, func(p Piece) bool { return !p.out() }); len(out.Do) > 0 {
		b.Leave, b.Do, b.Next, b.Tell = false, out.Do, "", ""
	}
	return b, nil
}

// found is what the second question goes by. Seen once, what a session is at looks nearly over; that it looked so before, and went on, shows
// only in what it had in hand at the looks before this one.
func (c Course) found(before []string) (s string) {
	if len(before) > 0 {
		s = "\n\n# What it had in hand when somebody looked before (all of it part of the job)\n" + strings.Join(before, "\n")
	}
	s += "\n\n# What it has in hand, as it has just been written down\n"
	for _, h := range c.Hand {
		s += "- " + h.What + "\n"
	}
	return s + "Still open: " + firstOf(c.Open, "(nothing was named)")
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
				if !theirs(e) { // first: a long record has tens of thousands of others, and looking through all of them took 40 seconds
					continue
				}
				if from, to := find(e.Text, piece); to > 0 {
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
	look("another session", evs, peer)
	return
}

// find says where the words of q stand in s. Spaces and marks do not count: a model that copies a sentence
// likes to put its own kind of comma into it. A piece of a word is no word.
func find(s, q string) (from, to int) {
	want := []rune(squeeze(q))
	have, at := bare(s)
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

// bare is what of a text counts in a quote, and where each letter of it stands.
func bare(s string) (have []rune, at []int) {
	for i, r := range s {
		if x := squeeze(string(r)); x != "" {
			have, at = append(have, []rune(x)[0]), append(at, i)
		}
	}
	return have, at
}

// meant is the sentence of theirs that a quote stands for in which up to one letter in eight is wrong, three at most, or nothing. What
// comes back is what they said and never the quote: one letter can turn it into the opposite. Of 647 quotes from real work
// one was wrong like that, by one letter in 33; of those found nowhere the nearest was 6 off in 20.
func meant(quote string, evs []Event) (as string) {
	want := []rune(squeeze(quote))
	if len(want) == 0 { // nothing was quoted, and nothing stands everywhere
		return ""
	}
	least := min(3, len(want)/8) + 1
	type part struct{ off, from int } // so many letters are wrong when it begins there
	for _, e := range evs {
		if !e.human() && !(e.Kind == "goal" && e.From == "user") {
			continue
		}
		have, at := bare(e.Text)
		best := make([]part, len(want)+1) // for each length of the quote, the best part of the text that ends here
		for i := range best {
			best[i].off = i
		}
		for j, r := range have {
			last := best[0]
			best[0].from = j + 1
			for i, w := range want {
				p := last
				if w != r {
					p.off++
				}
				last = best[i+1]
				for _, x := range []part{last, best[i]} {
					if x.off+1 < p.off {
						p = part{x.off + 1, x.from}
					}
				}
				best[i+1] = p
			}
			if p := best[len(want)]; p.off < least {
				from, to := at[p.from], at[j]+utf8.RuneLen(r)
				for splits(e.Text, from) {
					_, n := utf8.DecodeLastRuneInString(e.Text[:from])
					from -= n
				}
				for splits(e.Text, to) {
					_, n := utf8.DecodeRuneInString(e.Text[to:])
					to += n
				}
				least, as = p.off, clauseOf(e.Text, from, to)
			}
		}
	}
	return as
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
	// Old briefs are not a second task list. Keep only the current user words.
	b.Owed, b.Holds, b.Done = nil, nil, nil
	if len(b.Bar) > barMax {
		b.Bar = b.Bar[:barMax]
	}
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
				did := map[yes]string{true: "sent it back to: ", false: "after that: "}[start]
				if x.out() {
					did = "told it to give to others: "
				}
				p = append(p, did+x.Result)
			}
		}
	}
	return strings.Join(p, "; ")
}

// at leaves of the brief what the outsider may say at that moment, whatever it wrote.
func (b Brief) at(moment string, spoke bool) Brief {
	if moment != atStop {
		b.Do, b.Show = b.apart(), ""
		short := len(b.Do) == 1 && b.Do[0].Who != "own session" // one piece alone, and no long line of work: sent out, it took longer and cost twice as much
		if moment != atTimer && (moment != atNews || b.Size != "work" || short) {
			b.Do = nil
		}
		if spoke && !bool(b.Again) { // what has to stop right now they say themselves
			b.Drop = ""
		}
	}
	return b
}

// hand is the brief as it is put before a session that is about to act, to ask, or that has stopped,
// with whatever else it has to know at that moment.
func (b Brief) hand(text, what, known string) string {
	if b.Off != nil && b.Off.on() {
		return "agent-hub held this back once so that you read this first.\n\n" + b.steer() + known + "\nThen go on with what you keep. Do not answer this."
	}
	if b.Off != nil {
		return "agent-hub held this back so that you read this first: somebody who has not followed you looked at what you have in hand, and not all of it is the job they gave.\n\n" + b.Off.String() + known +
			"\nCome off what is not part of it, call back whoever is out for that, and put nothing of the same kind in its place. Where you were mending spots, get at what brings them about. Settle the rest from the end back: what does the job end in, and what closes the gap to that? Do not answer this."
	}
	text += known
	switch what {
	case "stop":
		return "agent-hub read what you have just handed over, and it is not done yet.\n\n" + text + "\nGo on from here. Do not answer this."
	case "ask":
		return "agent-hub held this question back: you can go on without asking them.\n\n" + text + "\nIf only they can know, ask again now: it goes through. Do not answer this."
	}
	way := "\nThe way there is yours. Settle it from the end back: what closes that gap, whether it exists already, here or elsewhere, what comes first, what can go out side by side."
	if len(b.apart()) > 0 {
		way = "\n" + share
	}
	return "agent-hub held this back so that you read this first: what the user wants, worked out from the record by somebody who has not followed you.\n\n" + text + way +
		" If what you were about to do is part of that, do it again; if not, do what is. Do not answer this."
}

// share goes with what others can do. Told in general to send work out, sessions did so no more often than at any other time.
const share = "Send out in one go what is marked for others and not out yet, each with what it needs to know. Here it fills your memory, also when each step waits for the last. You hold the whole together: what comes back, what has to be settled, what the user gets. They hand back the result and what shows that it holds; what still comes up there is theirs too. What is over in a few steps do yourself; say so."

// steer is what a session that has been at it for a while has to hear.
func (b Brief) steer() string {
	if !b.Off.on() {
		return b.Off.String()
	}
	return "Somebody who has not followed you looked at what you have in hand. It is the job they gave, but this is for others to do, so that its detail stays out of your memory:\n" + pieces(b.Do) + share + "\n"
}

func pieces(l []Piece) (s string) {
	for _, p := range l {
		who := map[string]string{"you": "you do it yourself", "helper": "hand it to a helper", "own session": "give it a session of its own"}[p.Who]
		if p.With != "" {
			who += ": " + p.With
		}
		s += "- " + p.Result + " [" + firstOf(who, p.Who, "you do it yourself") + "]"
		if p.Good != "" {
			s += " Good when: " + p.Good
		}
		s += "\n"
	}
	return s
}

// String is what the session reads. What is on its way is not named: next to what is not, it reads as leave to go on with that.
func (c Course) String() (s string) {
	s = "The job they gave: " + c.Job + "\n"
	lines := [][2]string{{"Part of it, and nobody is at it: begin with that", c.Open}, {"What brings about what they complain of", c.Cause}}
	for _, h := range c.Hand {
		if !h.on() {
			lines = append(lines, [2]string{"Not part of it (" + h.Course + ")", h.What}, [2]string{"- without it they would miss", h.Without}, [2]string{"- their own words against it", h.Against})
		}
	}
	for _, l := range append(lines, [2]string{"What they would say if they looked in now (a guess: not their words, and it allows nothing)", c.Say}) {
		if l[1] != "" {
			s += l[0] + ": " + oneLine(l[1]) + "\n"
		}
	}
	return s
}

// String is the brief as somebody reads it who has read none of it before.
func (b Brief) String() string { return b.text(map[string]int{}, true) }

// text leaves out what the reader has in its memory: read says what that is, and takes in what is new. The bar is always there in full,
// and every limit with its rule. What is owed stands there in full once, or by name when it was in the bar until now. After that it
// only counts, unless all of it has to be named.
func (b Brief) text(read map[string]int, all bool) string {
	unread := func(x string) bool {
		_, has := read[sum([]byte(x))]
		read[sum([]byte(x))] = 1
		return !has
	}
	name := func(d Demand) string { unread(d.Must); return d.Must }
	whole := func(d Demand) bool { unread(quoted(d.Quote, d.By)); return unread(d.String()) }
	var s strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&s, format+"\n", a...) }
	switch {
	case b.Goal != nil:
		line("What they want: %s", b.Goal)
	case b.Want != "":
		line("What they want: %s", b.Want)
	}
	if len(b.Bar) > 0 {
		line("They say yes when:")
	}
	for _, d := range b.Bar {
		whole(d)
		line("- %s", d)
	}
	if len(b.Owed) > 0 {
		line("Still owed to them from before:")
	}
	var rest, known []Demand
	for i, d := range b.Owed {
		_, named := read[sum([]byte(d.Must))]
		switch {
		case i < owedShown && whole(d): // the oldest: those are the ones forgotten
			name(d)
			line("- %s", d)
		case named:
			known = append(known, d)
		default:
			rest = append(rest, d)
		}
	}
	if all { // those it has not read come first: there may not be room for all
		rest, known = append(rest, known...), nil
	}
	also := names(rest, name)
	if len(known) > 0 {
		also = strings.TrimPrefix(also+fmt.Sprintf("; and %d that you have read here before", len(known)), "; and ")
	}
	if also != "" {
		line("- and also: %s", also)
	}
	if b.First != "" {
		line("Look at this before you make anything, unless you have by now: %s", b.First) // it went on reading while this was written
	}
	if len(b.Holds) > 0 {
		line("In force until %s:", lifted)
	}
	older := max(0, len(b.Holds)-holdsShown)
	for _, h := range b.Holds[older:] {
		line("- %s", h.rule(unread(quoted(h.Quote, h.By))))
	}
	if older > 0 {
		line("- and also: %s", names(b.Holds[:older], func(h Hold) string { return h.Rule }))
	}
	if b.Not != "" {
		line("Nothing they said in this session bears this out (what they said elsewhere is not seen here): %s", b.Not)
	}
	if b.Drop != "" {
		line("Stop: %s", b.Drop)
	}
	if b.Show != "" {
		line("Give them now: %s", b.Show)
	}
	for _, start := range []bool{true, false} {
		l := slices.DeleteFunc(slices.Clone(b.Do), func(p Piece) bool { return bool(p.Start) != start })
		if len(l) > 0 {
			s.WriteString(map[bool]string{true: "Now:\n", false: "Only after that:\n"}[start] + pieces(l))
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

const lifted = "they lift it" // what ends a limit when nothing else does

// rule is a limit under the heading that all of them share. The quote it rests on is only there when it has not been read.
func (h Hold) rule(quote bool) string {
	s := h.Rule
	if h.Until != "" && !strings.EqualFold(h.Until, lifted) {
		s += " (until " + h.Until + ")"
	}
	if quote {
		if !h.Said.IsZero() {
			s += " (said " + clock(h.Said) + ")"
		}
		return s + quoted(h.Quote, h.By)
	}
	if h.By != "" {
		s += " — " + h.By
	}
	return s
}

func (h Hold) String() string {
	when := ""
	if !h.Said.IsZero() {
		when = " (said " + clock(h.Said) + ")"
	}
	return "In force until " + firstOf(h.Until, lifted) + when + ": " + h.Rule + quoted(h.Quote, h.By)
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
