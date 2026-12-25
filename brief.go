package main

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

//go:embed prompts/think.md
var thinkPrompt string

// Brief is what the outsider hands over: what the user wants, what of it is there, what they set. Only
// about a session that has stopped does it also say how to go on. Or nothing has to change.
type Brief struct {
	Leave yes      `json:"leave,omitempty"`
	Want  string   `json:"want,omitempty"`
	Bar   []Demand `json:"bar,omitempty"`
	Owed  []Demand `json:"owed,omitempty"` // kept by the program: what was missing in earlier briefs and still is
	Done  nums     `json:"done_with,omitempty"`
	Size  string   `json:"size,omitempty"` // answer small work
	Tell  string   `json:"tell_them,omitempty"`
	Parts []string `json:"parts,omitempty"` // ids on the project's map that this is about
	Again yes      `json:"again,omitempty"` // their last message had to correct the session
	First string   `json:"look_first,omitempty"`
	Holds []Hold   `json:"holds,omitempty"`
	Drop  string   `json:"drop,omitempty"`
	Show  string   `json:"show,omitempty"`
	Do    []Piece  `json:"do,omitempty"`
}

type Demand struct {
	Must  string `json:"must"`
	Quote string `json:"quote,omitempty"`
	By    string `json:"by,omitempty"` // whose words these are; empty: the user's
	There string `json:"there"`        // seen claimed no
}

type Hold struct {
	Rule  string   `json:"rule"`
	Quote string   `json:"quote"`
	By    string   `json:"by,omitempty"`
	Until string   `json:"until,omitempty"`
	Looks []string `json:"looks_like,omitempty"`

	Wide map[string]int `json:"wide,omitempty"` // kept by the program: which of these meant nothing, how often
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
	if err = lastObject(reply, &b); err != nil || b.Leave {
		return b, err
	}
	for i := range b.Bar {
		d, ok := &b.Bar[i], false
		if d.By, ok = whose(d.Quote, evs); !ok {
			d.Quote = ""
		}
	}
	holds := b.Holds
	b.Holds = nil
	for _, h := range holds {
		ok := false
		if h.By, ok = whose(h.Quote, evs); ok {
			h.Wide = nil
			b.Holds = append(b.Holds, h)
		}
	}
	if b.Want == "" || len(b.Bar)+len(b.Do) == 0 && b.Size != "answer" {
		return b, errors.New("the brief says nothing: " + tail(reply, 200))
	}
	return b, nil
}

// whose says whose words a quote is made of.
func whose(quote string, evs []Event) (by string, ok bool) {
	if said(quote, evs) {
		return "", true
	}
	holds := func(e Event) bool {
		return e.Kind == "peer" && squeeze(quote) != "" && strings.Contains(squeeze(e.Text), squeeze(quote))
	}
	if t := task(evs); t != nil && holds(*t) {
		return "your task", true
	}
	return "another session", slices.ContainsFunc(evs, holds)
}

// Arbitrary. barMax and owedShown are what a session has to read, the outsider sees all of it.
const (
	barMax    = 5
	owedShown = 5
	owedMax   = 40
	holdsMax  = 8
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
		lines = append(lines, fmt.Sprintf("%d. owed: %s", len(lines)+1, d))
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
	same := func(text, quote, text2, quote2 string) bool {
		return text == text2 || quote != "" && squeeze(quote) == squeeze(quote2)
	}
	for _, d := range last.open() {
		if stays() && !slices.ContainsFunc(b.Bar, func(x Demand) bool { return same(x.Must, x.Quote, d.Must, d.Quote) }) {
			b.Owed = append(b.Owed, d)
		}
	}
	var holds []Hold
	for _, h := range last.Holds {
		if stays() && !slices.ContainsFunc(b.Holds, func(x Hold) bool { return same(x.Rule, x.Quote, h.Rule, h.Quote) }) {
			holds = append(holds, h)
		}
	}
	b.Bar, b.Owed = b.Bar[:first], append(b.Owed, missing(b.Bar[first:])...)
	b.Holds = append(holds, b.Holds...)
	b.Owed, b.Holds, b.Done = b.Owed[max(0, len(b.Owed)-owedMax):], b.Holds[max(0, len(b.Holds)-holdsMax):], nil
	return b
}

// at leaves of the brief what the outsider may say at that moment, whatever it wrote.
func (b Brief) at(moment string) Brief {
	if moment != atStop {
		b.Do = nil
	}
	if moment == atNews {
		b.Drop, b.Show = "", ""
	}
	return b
}

// hand is the brief as it is put before a session that is about to act, to ask, or that has stopped,
// with whatever else it has to know at that moment.
func (b Brief) hand(what, known string) string {
	text := b.String() + known
	switch what {
	case "stop":
		return "agent-hub read what you have just handed over, and it is not done yet.\n\n" + text + "\nGo on from here. Do not answer this."
	case "question":
		return "agent-hub held this question back: you can go on without asking them.\n\n" + text + "\nDo not answer this."
	}
	return "agent-hub held this back so that you read this first: what the user wants, worked out from the record by somebody who has not followed you.\n\n" + text +
		"\nThe way there is yours. Settle it from the end back: what closes that gap, whether it exists already, here or elsewhere, what comes first, what can go out side by side. If what you were about to do is part of that, do it again; if not, do what is. Do not answer this."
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
	if n := len(b.Owed) - owedShown; n > 0 {
		line("- and %d more", n)
	}
	if b.First != "" {
		line("Look at this before you make anything: %s", b.First)
	}
	for _, h := range b.Holds {
		line("%s", h)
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

func (d Demand) String() string {
	there := map[string]string{"seen": "there", "claimed": "only claimed so far"}[d.There]
	return d.Must + quoted(d.Quote, d.By) + " [" + firstOf(there, "not there yet") + "]"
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

// breaks finds the limit that an action seems to go against, and by which sign. The outsider named the
// signs; whether it really does, it is asked again before anything is refused.
func (b Brief) breaks(action string) (*Hold, string) {
	action = strings.ToLower(strings.ReplaceAll(action, `\`, "/"))
	for i, h := range b.Holds {
		for _, l := range h.Looks {
			l = strings.ToLower(strings.ReplaceAll(strings.Trim(strings.TrimSpace(l), "*`"), `\`, "/"))
			if len(l) >= 3 && len([]rune(l)) >= 2 && h.Wide[l] < wideMax && strings.Contains(action, l) {
				return &b.Holds[i], l
			}
		}
	}
	return nil, ""
}
