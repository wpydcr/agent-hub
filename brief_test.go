package main

import (
	"strings"
	"testing"
	"time"
)

const flatBrief = `{"want":"A flat they can move into in June","bar":[{"must":"Under 1200 a month","quote":"nothing over 1200","there":"no"},{"must":"A balcony","quote":"with a big balcony","there":"claimed"}],
"size":"work","tell_them":"You want a flat for June, nothing over 1200.","look_first":"whether the agency takes a dog",
"holds":[{"rule":"no agency fees","quote":"I will not pay an agency","until":"they agree to a fee"},{"rule":"no ground floor","quote":"never a ground floor","until":""}],
"do":[{"result":"The agency's answer about the dog","can_start":true,"who":"helper"},{"result":"Letters to landlords","good":"names the dog","can_start":false,"who":"you"}]}`

func TestBriefQuotes(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Find me a flat for June, nothing\nover 1200. I will not pay an agency."}, {Kind: "say", Text: "with a big balcony, never a ground floor"}}
	b, err := parseBrief("Sure.\n```json\n"+flatBrief+"\n```", evs)
	if err != nil {
		t.Fatal(err)
	}
	if b.Bar[0].Quote == "" || b.Bar[1].Quote != "" {
		t.Error("only what the user said may stand as a quote", b.Bar)
	}
	if len(b.Holds) != 1 || b.Holds[0].Rule != "no agency fees" {
		t.Error("a rule nobody set is still in force", b.Holds)
	}
	s := b.String()
	for _, want := range []string{"Under 1200 a month — \"nothing over 1200\"\n", "In force until they lift it:\n- no agency fees (until they agree to a fee) — \"I will not pay an agency\"\n", "Now:\n- The agency's answer about the dog [hand it to a helper]", "Only after that:\n- Letters to landlords [you do it yourself] Good when: names the dog"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	// Once it is at work, the way is the session's own until it has stopped.
	if s := b.at(atLate, true).String(); strings.Contains(s, "about the dog") || !strings.Contains(s, "nothing over 1200") {
		t.Error("told how to go on, or not what they want:", s)
	}
}

// What has to stop is theirs to say. When they have just said so the session reads it before it does anything else.
func TestTheySayStop(t *testing.T) {
	for again, heard := range map[string]bool{"true": true, "false": false} {
		b, err := parseBrief(`{"want":"A garden party in May","bar":[{"must":"Everybody sits"}],"again":`+again+`,"drop":"a third plan of the tables","show":"the second plan"}`, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s := b.at(atNews, true).String(); strings.Contains(s, "Stop: a third plan") != heard || strings.Contains(s, "the second plan") {
			t.Error("they told it to stop:", again, "and it reads", s)
		}
	}
	asked := func(kind string) string {
		return Material{Events: []Event{{Kind: "user", Text: "A garden party in May"}, {Kind: kind, Text: "No more plans"}}}.text(atNews)
	}
	if s := asked("user"); !strings.Contains(s, "what they have just told it to stop") {
		t.Error("the outsider does not know that it may pass this on:", s)
	}
	if s := asked("peer"); !strings.Contains(s, "leave out drop") {
		t.Error("another session cannot stop it in their name:", s)
	}
}

func TestBriefForms(t *testing.T) {
	if b, err := parseBrief(`{"leave": true}`, nil); err != nil || !b.Leave {
		t.Error("leave is an answer", err)
	}
	if b, err := parseBrief(`{"leave": "false", "want": "a roof", "bar": [{"must": "dry"}], "again": "true", "do": [{"result": "x", "can_start": "true"}]}`, nil); err != nil || b.Leave || !b.Again || !b.Do[0].Start {
		t.Error("lost over quotation marks", b, err)
	}
	for _, bad := range []string{"", "I would start with the roof.", `{"want":"a roof"}`} {
		if _, err := parseBrief(bad, nil); err == nil {
			t.Errorf("%q was taken for a brief", bad)
		}
	}
	if _, err := parseBrief(`{"want":"the opening hours","size":"answer"}`, nil); err != nil {
		t.Error("a plain question needs no pieces", err)
	}
}

// They turn to something else. What they had asked for and what they had ruled out stays, until the
// outsider says of each that it is there or that they took it back.
func TestCarry(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "A flat for June, nothing over 1200, with a big balcony. I will not pay an agency. And now the van: it has to take a piano."}}
	flat, err := parseBrief(flatBrief, evs)
	if err != nil {
		t.Fatal(err)
	}
	next := func(last Brief, more string) Brief {
		b, err := parseBrief(`{"want":"A van for the move",`+more+`"bar":[{"must":"Takes the piano","quote":"has to take a piano","there":"no"}],"size":"work"}`, evs)
		if err != nil {
			t.Fatal(err)
		}
		return b.at(atNews, true).carry(last)
	}
	b := next(flat, "")
	if s := b.String(); !strings.Contains(s, "Still owed to them from before:\n- Under 1200 a month") || !strings.Contains(s, "- A balcony") || !strings.Contains(s, "no agency fees") {
		t.Error("another topic, and what they said before is forgotten:", s)
	}
	list := strings.Join(b.standing(), "\n")
	if !strings.HasPrefix(list, "1. owed: Under 1200") || !strings.Contains(list, "3. owed since ") || !strings.Contains(list, ": Takes the piano") || !strings.Contains(list, "4. limit: In force until they agree to a fee") {
		t.Fatal(list)
	}
	b = next(b, `"done_with":[2,"4"],`)
	if s := b.String(); !strings.Contains(s, "Under 1200") || strings.Contains(s, "balcony") || strings.Contains(s, "agency") || strings.Count(s, "piano") != 2 {
		t.Error("what is there or was lifted stays, or something is in it twice:", s)
	}
	b.Bar[0].Must = "The piano fits"
	if s := next(b, "").String(); strings.Count(s, "piano") != 2 {
		t.Error("one demand in two wordings is there twice:", s)
	}
	b.Bar[0].There = "seen"
	if s := next(b, "").String(); strings.Count(s, "piano") != 2 || !strings.Contains(s, "Under 1200") {
		t.Error(s)
	}
	// More at once than a session can keep in view: it reads the first ones, and the rest is not lost.
	many := Brief{Want: "A wedding", Bar: []Demand{{Must: "a"}, {Must: "b"}, {Must: "c"}, {Must: "d"}, {Must: "e"}, {Must: "f", There: "seen"}, {Must: "g"}, {Must: "h"}}}.carry(flat)
	if s := many.String(); len(many.Bar) != barMax || len(many.open()) != 9 || strings.Contains(s, "- f") || !strings.Contains(s, "from before:\n- Under 1200") || !strings.Contains(s, "- h (not their words)\n") {
		t.Error("lost, or the session has to read all of it:", s)
	}
	if many = (Brief{Want: "A cake", Bar: []Demand{{Must: "i"}}}).carry(many); len(many.open()) != 10 || !strings.Contains(many.String(), "from before:\n- Under 1200") || !strings.Contains(many.String(), "\n- and also: b; c; d; e\n") {
		t.Error("what was said first has to come first:", many.String())
	}
}

// Hardly anything in a long record is their words. Whoever looks for those does not go through all the rest: with a record of 300 MB
// the answer was there and the session waited 40 seconds more for it.
func TestTheirWordsInALongRecord(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	evs := []Event{{Kind: "user", Text: "Nobody but me talks to the landlord", At: at}, {Kind: "peer", From: "s9", Text: "Paint nothing before Friday", At: at}}
	out := strings.Repeat("Sorted another shelf of the archive; nothing was missing. ", 100)
	for range 4000 {
		evs = append(evs, Event{Kind: "run", Text: out, At: at})
	}
	for name, look := range map[string]func() bool{
		"the brief": func() bool {
			b, err := parseBrief(`{"bar":[{"must":"The flat is let","there":"no"}],"holds":[{"rule":"Leave the landlord to them","quote":"Nobody but me talks to the landlord"}],"size":"work"}`, evs)
			return err == nil && len(b.Holds) == 1 && b.Holds[0].By == "" && b.Holds[0].Said.Equal(at)
		},
		"another session's": func() bool {
			_, by, ok := whose("Paint nothing before Friday", evs)
			return ok && by == "another session"
		},
		"the day": func() bool { return dayOf("Nobody but me talks to the landlord", evs) == at.Format("2006-01-02") },
		"what they said before": func() bool {
			s := State{Said: []Words{{time.Now(), "Go on"}}}
			s.recall(evs)
			return len(s.Said) == 2 && s.Said[0].Text == evs[0].Text
		},
	} {
		began := time.Now()
		if !look() {
			t.Error(name, "is not found")
		}
		if took := time.Since(began); took > time.Second {
			t.Errorf("%s: %v", name, took)
		}
	}
}
