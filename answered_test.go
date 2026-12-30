package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// They asked something and were answered. Then only letters came in, and the session stopped many times more. Whoever looks has to see
// that answer, and that not all is shown: what does not stand there reads as if it had never been said.
func TestAnswerToTheirLastWordsStays(t *testing.T) {
	yes := true
	for name, x := range map[string]struct{ ask, answer, later string }{
		"a move":  {"Why does the van come so late?", "The van is late because the bridge is shut until noon.", "Boxes packed: room"},
		"a trial": {"Why is the third dough flat?", "The third dough is flat, its yeast had been too warm.", "Loaves weighed: tray"},
	} {
		for _, stops := range []int{0, 2, 3, 4, 30} {
			t.Run(fmt.Sprint(name, stops), func(t *testing.T) {
				at := time.Date(2030, 5, 4, 8, 0, 0, 0, time.UTC)
				var evs []Event
				add := func(kind, text string, ends bool) {
					at = at.Add(time.Minute)
					e := Event{ID: fmt.Sprint(len(evs)), Kind: kind, Text: text, At: at}
					if ends {
						e.OK = &yes
					}
					evs = append(evs, e)
				}
				add("user", "Get it all ready", false)
				add("say", "An older answer.", true)
				add("user", x.ask, false)
				add("say", "I will find out.", false)
				add("say", x.answer, true)
				for i := range stops {
					add("peer", "Anything new?", false)
					add("say", fmt.Sprintf("%s %d.", x.later, i+1), true)
				}
				for look, in := range map[string]string{"stop": Material{Events: evs}.atStop("Nothing new."), "work": Material{Events: evs}.atWork(nil)} {
					in = section(in, toldThem)
					if !strings.Contains(in, x.answer) {
						t.Errorf("%s: their answer is not there:\n%s", look, in)
					}
					keeps := map[string]int{"stop": 3, "work": 8}[look]
					if stops > 0 && !strings.Contains(in, fmt.Sprintf("%s %d.", x.later, stops)) {
						t.Errorf("%s: the latest reply is not there:\n%s", look, in)
					}
					if n := strings.Count(in, x.later); n != min(stops, keeps) {
						t.Errorf("%s: %d later replies", look, n)
					}
					if strings.Contains(in, "An older answer") {
						t.Errorf("%s: that was said before they asked:\n%s", look, in)
					}
					mark := fmt.Sprintf("… %d more left out here …", stops-keeps)
					if got := strings.Contains(in, "left out"); got != (stops > keeps) || got && strings.Index(in, mark) < strings.Index(in, x.answer) {
						t.Errorf("%s: it does not say rightly what is left out:\n%s", look, in)
					}
				}
			})
		}
	}
}

// What it said on the way gives way when there is no room, and that is said too.
func TestSaidOnTheWayLeftOut(t *testing.T) {
	yes := true
	evs := []Event{{ID: "u", Kind: "user", Text: "Paint the fence"}, {ID: "a", Kind: "say", Text: "It is primed.", OK: &yes}}
	for i := range 40 {
		evs = append(evs, Event{ID: fmt.Sprint(i), Kind: "say", Text: fmt.Sprintf("Board %02d ", i) + strings.Repeat("is dry ", 25)})
	}
	in := strings.Join(stands(evs, 3, 1200, ""), "\n")
	if !strings.Contains(in, "It is primed.") || !strings.Contains(in, "Board 39") || strings.Contains(in, "Board 00") {
		t.Error("the first reply and the latest words belong there:\n" + in)
	}
	if n := 40 - strings.Count(in, "Board "); !strings.Contains(in, fmt.Sprintf("… %d more left out here …", n)) {
		t.Errorf("%d are left out, and it does not say so:\n%s", n, in)
	}
	evs = append(evs[:1:1], append(evs[2:], evs[1])...) // all of it before the first reply
	if in := stands(evs, 3, 1200, ""); !strings.HasSuffix(in[0], "more left out here …") || !strings.Contains(in[len(in)-1], "It is primed.") {
		t.Errorf("it does not begin with what is left out:\n%s", strings.Join(in, "\n"))
	}
}
