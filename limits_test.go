package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// An answer that is right and written a little differently must not be thrown away.
func TestSlipsInTheAnswer(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Paint the nursery before Friday. Not the ceiling!\nAnd nothing that smells, please; the cat stays in the house."}}
	good := `"want":"A painted nursery","size":"work","bar":[{"must":"Done by Friday","quote":"before Friday","there":"no"}],"holds":[{"rule":"Leave the ceiling","quote":"Not the ceiling"}]`
	for name, reply := range map[string]string{
		"words after it":              "{" + good + "}\nThe {bar} may need another look.",
		"words before it":             "Here {it} is: {" + good + "}",
		"one text for a list":         `{` + good + `,"parts":"A1"}`,
		"a list for one text":         `{` + good + `,"look_first":["the paint","the lamp"]}`,
		"one limit, not in a list":    `{` + strings.Replace(strings.Replace(good, `"holds":[`, `"holds":`, 1), `ceiling"}]`, `ceiling"}`, 1) + `}`,
		"a truth in quotation marks":  `{"leave":"false",` + good + `}`,
		"a number for one of the ids": `{` + good + `,"parts":[12]}`,
	} {
		if b, err := parseBrief(reply, evs); err != nil || b.Want == "" || len(b.Bar) != 1 || b.Bar[0].Quote == "" || len(b.Holds) != 1 || strings.Contains(reply, "A1") && len(b.Parts) != 1 {
			t.Errorf("%s: %v %+v", name, err, b)
		}
	}
	if b, _ := parseBrief(`{`+strings.Replace(good, `"bar":[`, `"bar":["Paint it",`, 1)+`}`, evs); len(b.Bar) != 2 || b.Bar[0].Must != "Paint it" {
		t.Errorf("a bare text among the demands: %+v", b.Bar)
	}
	for _, none := range []string{"I cannot say.", `{"want":"A painted`, "{}"} {
		if b, err := parseBrief(none, evs); err == nil {
			t.Errorf("%q counts as an answer: %+v", none, b)
		}
	}
	var out struct{ Breaks *yes }
	if object(`{"breaks": "true"}`, &out); out.Breaks == nil || !*out.Breaks {
		t.Error("a yes in quotation marks is none")
	}
}

// A quote put together from several places holds when each piece is theirs. One that they never said makes
// no rule, and a demand that rests on it says that it is not in their words.
func TestQuotesInPieces(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Paint the nursery before Friday. Not the ceiling!"}, {Kind: "user", Text: "Nothing that smells, the cat stays in the house."}}
	hold := func(quote string) int {
		b, _ := parseBrief(`{"want":"x","bar":[{"must":"y"}],"size":"work","holds":[{"rule":"r","quote":"`+quote+`"}]}`, evs)
		return len(b.Holds)
	}
	for quote, want := range map[string]int{
		"Not the ceiling … nothing that smells":   1,
		"not the ceiling; the cat stays":          1,
		"Not the ceiling / the cat stays":         1,
		"Not the ceiling/the cat stays":           1,
		"[1] Not the ceiling":                     1, // the material numbers what they said
		`\"Not the ceiling\" \"the cat stays\"`:   1,
		"[1] No green":                            0,
		"Not the ceiling ... not the door either": 0,
		"No green": 0,
		"int the":  0, // a piece of a word
	} {
		if hold(quote) != want {
			t.Errorf("%q makes %d rules", quote, 1-want)
		}
	}
	b, _ := parseBrief(`{"want":"x","size":"work","bar":[{"must":"Green walls","quote":"walls in green","there":"no"},{"must":"No smell","quote":"smells","there":"no"}]}`, evs)
	if s := b.String(); !strings.Contains(s, "Green walls (not their words)") || !strings.Contains(s, `"Nothing that smells"`) {
		t.Error("nobody can see whose demand it is, or a word stands there without what it was said about:", s)
	}
}

// Four things from one sentence are four things. One in other words is still the same one.
func TestSameSentence(t *testing.T) {
	const all = "bring the chairs, the lamps, the piano and the cake"
	last := Brief{Bar: []Demand{{Must: "Chairs", Quote: all, There: "no"}, {Must: "Lamps", Quote: all, There: "no"}, {Must: "Piano", Quote: all, There: "no"}, {Must: "Cake", Quote: all, There: "no"}, {Must: "By six", Quote: "by six", There: "no"}},
		Holds: []Hold{{Rule: "No candles", Quote: "no candles, no fireworks"}, {Rule: "No fireworks", Quote: "no candles, no fireworks"}}}.carry(Brief{})
	b := Brief{Bar: []Demand{{Must: "The cake is there", Quote: all, There: "no"}, {Must: "Everything is there by six", Quote: "by six", There: "no"}}, Holds: []Hold{{Rule: "Nothing that burns", Quote: "no candles, no fireworks"}}}.carry(last)
	s := b.String()
	for _, x := range []string{"Chairs", "Lamps", "Piano", "No candles", "No fireworks"} {
		if !strings.Contains(s, x) {
			t.Error("asked for in the same sentence as something else, and gone:", x)
		}
	}
	if strings.Count(s, `"by six"`) != 1 {
		t.Error("the same demand is there twice:", s)
	}
}

// The outsider sees since when something is owed and what was wrong with it, whatever it calls it this time.
func TestSinceWhen(t *testing.T) {
	first := Brief{Bar: []Demand{{Must: "The lamp comes on at once", Quote: "at once", There: "no", Why: "it took nine seconds"}}}.carry(Brief{})
	then := time.Now().Add(-3 * time.Hour)
	first.Bar[0].Since = then
	again := Brief{Bar: []Demand{{Must: "No waiting for the lamp", Quote: "at once", There: "no"}, {Must: "A second lamp", There: "no"}}}.carry(first)
	if got := strings.Join(again.standing(), "\n"); !strings.Contains(got, "1. owed since "+clock(then)+": No waiting for the lamp") || strings.Contains(got, "owed since "+clock(then)+": A second lamp") {
		t.Error(got)
	}
	if s := first.String(); !strings.Contains(s, "not there yet: it took nine seconds") {
		t.Error("the session does not hear what is wrong with it:", s)
	}
}

// Nothing they have ruled out is dropped because they ruled out so much.
func TestManyLimits(t *testing.T) {
	var b Brief
	for i := range 20 {
		b = Brief{Holds: []Hold{{Rule: fmt.Sprintf("Rule %02d", i), Quote: fmt.Sprintf("rule %02d", i)}}}.carry(b)
	}
	s, list := b.String(), strings.Join(b.standing(), "\n")
	for i := range 20 {
		if r := fmt.Sprintf("Rule %02d", i); !strings.Contains(s, r) || !strings.Contains(list, r) {
			t.Error("the session or the outsider never hears of", r)
		}
	}
	if strings.Count(s, "In force until") != holdsShown {
		t.Error("the session has to read all of them in full:", s)
	}
}
