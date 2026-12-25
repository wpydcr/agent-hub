package main

import (
	"strings"
	"testing"
)

const flatBrief = `{"want":"A flat they can move into in June","bar":[{"must":"Under 1200 a month","quote":"nothing over 1200","there":"no"},{"must":"A balcony","quote":"with a big balcony","there":"claimed"}],
"size":"work","tell_them":"You want a flat for June, nothing over 1200.","rests_on":"whether the agency takes a dog",
"holds":[{"rule":"no agency fees","quote":"I will not pay an agency","until":"they agree to a fee","looks_like":["*/agency/","send_message","x"]},{"rule":"no ground floor","quote":"never a ground floor","until":""}],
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
	for _, want := range []string{`Under 1200 a month — "nothing over 1200" [not there yet]`, "In force until they agree to a fee: no agency fees", "Now, side by side:\n- The agency's answer about the dog [hand it to a helper]", "Only after that:\n- Letters to landlords [you do it yourself] Good when: names the dog"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if b.breaks(`Write C:\flat\Agency\contract.md`) == nil || b.breaks(`Write C:\flat\xylophone.md`) != nil || b.breaks("Bash python budget.py") != nil {
		t.Error("breaks must see the limit, and nothing by a single letter")
	}
	// The way is the session's own until it has stopped.
	if s := b.at(atNews).String(); strings.Contains(s, "about the dog") || !strings.Contains(s, "nothing over 1200") {
		t.Error("told how to go on, or not what they want:", s)
	}
}

func TestBriefForms(t *testing.T) {
	if b, err := parseBrief(`{"leave": true}`, nil); err != nil || !b.Leave {
		t.Error("leave is an answer", err)
	}
	if b, err := parseBrief(`{"leave": "false", "want": "a roof", "bar": [{"must": "dry"}], "again": "true", "do": [{"result": "x", "can_start": "true"}]}`, nil); err != nil || b.Leave || !b.Again || !b.Do[0].Start {
		t.Error("lost over quotation marks", b, err)
	}
	for _, bad := range []string{"", "I would start with the roof.", `{"want":"a roof"}`, `{"size":"work","do":[{"result":"x"}]}`} {
		if _, err := parseBrief(bad, nil); err == nil {
			t.Errorf("%q was taken for a brief", bad)
		}
	}
	if _, err := parseBrief(`{"want":"the opening hours","size":"answer"}`, nil); err != nil {
		t.Error("a plain question needs no pieces", err)
	}
}
