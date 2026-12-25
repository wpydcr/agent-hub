package main

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
)

//go:embed prompts/think.md
var thinkPrompt string

// Brief is what the outsider hands over: what the user wants, what of it is there, what they set. Only
// about a session that has stopped does it also say how to go on. Or nothing has to change.
type Brief struct {
	Leave   yes      `json:"leave,omitempty"`
	Want    string   `json:"want,omitempty"`
	Bar     []Demand `json:"bar,omitempty"`
	Size    string   `json:"size,omitempty"` // answer small work
	Tell    string   `json:"tell_them,omitempty"`
	Parts   []string `json:"parts,omitempty"` // ids on the project's map that this is about
	Again   yes      `json:"again,omitempty"` // their last message had to correct the session
	RestsOn string   `json:"rests_on,omitempty"`
	Holds   []Hold   `json:"holds,omitempty"`
	Drop    string   `json:"drop,omitempty"`
	Show    string   `json:"show,omitempty"`
	Do      []Piece  `json:"do,omitempty"`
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

// at leaves of the brief what the outsider may say at that moment, whatever it wrote.
func (b Brief) at(moment string) Brief {
	if moment != atStop {
		b.RestsOn, b.Do = "", nil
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
		there := map[string]string{"seen": "there", "claimed": "only claimed so far"}[d.There]
		line("- %s%s [%s]", d.Must, quoted(d.Quote, d.By), firstOf(there, "not there yet"))
	}
	if b.RestsOn != "" {
		line("Everything rests on this, and nobody knows it yet: %s", b.RestsOn)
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

// breaks finds the limit that an action seems to go against. The outsider named the signs; whether it
// really does, it is asked again before anything is refused.
func (b Brief) breaks(action string) *Hold {
	action = strings.ToLower(strings.ReplaceAll(action, `\`, "/"))
	for i, h := range b.Holds {
		for _, l := range h.Looks {
			l = strings.ToLower(strings.ReplaceAll(strings.Trim(strings.TrimSpace(l), "*`"), `\`, "/"))
			if len([]rune(l)) >= 3 && strings.Contains(action, l) {
				return &b.Holds[i]
			}
		}
	}
	return nil
}
