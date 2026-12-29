package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The map is there so that nobody finds out again what somebody knew already. Here it fills up, the work goes on for hours, and
// several sessions are at the same part.

// nights are entries as long as real ones.
func nights(id string, n int) (ops []Op) {
	for i := range n {
		ops = append(ops, Op{Do: "tried", ID: id, What: fmt.Sprintf("night %d in the parish hall", i), Result: "the tenors drown in the echo, two seconds of it", Why: "stone walls and no curtains"})
	}
	return ops
}

// A part with a long history has no room for all of it. What goes are the oldest entries, the others stay whole, and the reader
// sees how many are gone. The head stays, however many lines it has.
func TestFullPart(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "t", Name: "Choir tour"},
		Op{Do: "add", In: "t", Name: "Hall in the north", State: "doing", Why: "somebody has sung there before it is booked"},
		Op{Do: "add", In: "t", Name: "Hall in the south", State: "doing", Why: "somebody has sung there before it is booked", Where: []string{"halls/south.md"}})
	for _, id := range []string{"A1", "A2"} {
		edit(t, root, "claude/11111111", append([]Op{{Do: "tried", ID: id, What: "the chapel", Result: "too small", Why: "40 seats, says the brochure"},
			{Do: "tried", ID: id, What: "the chapel, counted", Result: "it is large enough", Why: "90 seats, the brochure is wrong"}}, nights(id, 60)...)...)
		for _, all := range [][]State{nil, {{Host: "codex", ID: "22222222", Nodes: []string{id}, Active: time.Now()}}} {
			c := readTree(root).card(id, all, cardMax)
			if n := len([]rune(c)); n > cardMax || n < cardMax*3/4 {
				t.Errorf("%s takes %d characters", id, n)
			}
			if !strings.Contains(c, "why: somebody has sung there before it is booked\n") {
				t.Errorf("%s, %d at work on it: nobody sees any more what it is for:\n%s", id, len(all), c)
			}
			if strings.Contains(c, "40 seats") && !strings.Contains(c, "90 seats") {
				t.Errorf("%s, %d at work on it: the mistake stays, and what corrects it goes", id, len(all))
			}
			shown, whole := strings.Count(c, "\n- "), strings.Count(c, "in the parish hall → the tenors drown in the echo, two seconds of it (stone walls and no curtains)")
			if whole < shown || !strings.Contains(c, "night 59 ") {
				t.Errorf("%s: %d entries are shown, and %d of them one can read", id, shown, whole)
			}
			if !strings.Contains(c, fmt.Sprintf("… %d older ones left out …", 62-shown)) {
				t.Errorf("%s: %d are shown, and what else there is nobody can tell:\n%s", id, shown, head(c, 400))
			}
		}
	}
}

// Sessions no longer see the oldest entries of a full part. Whoever keeps the map does, for the parts that this session is at, and
// can say again what still holds. What the user wrote stays in their own words.
func TestOldFindingsStay(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "b", Name: "Bakery"})
	for i, name := range []string{"Oven", "Shop window", "Price list", "Rye loaf"} {
		id := fmt.Sprint("A", i+1)
		edit(t, root, "claude/11111111", Op{Do: "add", In: "A", Name: name, State: "doing", Now: "half done", Why: "people come back for it", Where: []string{"notes/"}},
			Op{Do: "tried", ID: id, What: "flour from the north mill, " + name, Result: "the loaf stays flat", Why: "too little gluten in it"})
		edit(t, root, "user", Op{Do: "note", ID: id, Text: "No seeds in it, ever"})
		edit(t, root, "claude/11111111", nights(id, 20)...)
	}
	const found = "flour from the north mill, Rye loaf → the loaf stays flat (too little gluten in it)"
	last := func() string { return readTree(root).card("A4", nil, cardMax) }
	if strings.Contains(last(), found) {
		t.Fatal("there is room for all of it, so this tries nothing")
	}
	saw := ""
	h := host{name: "claude", ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		_, saw, _ = strings.Cut(input, "# The map now")
		return `{"ops":[{"do":"tried","id":"A4","what":"north mill flour, still so","result":"flat loaves","why":"too little gluten"}]}`, nil
	}}
	if _, err := grow(t.Context(), h, State{Host: "claude", ID: "12345678-9", Root: root, Nodes: []string{"A4"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saw, found) {
		t.Error("whoever keeps the map cannot say again what it does not see")
	}
	if strings.Contains(saw, "north mill, Oven") {
		t.Error("it has to read the history of parts that this session is not at")
	}
	_, old, _ := strings.Cut(saw, "No longer shown to sessions")
	if old, _, _ = strings.Cut(old, "\n\n"); strings.Contains(old, "No seeds in it") || !strings.Contains(last(), "No seeds in it") {
		t.Error("their own words are up for saying again in others, or have made room for ours")
	}
	if n := len([]rune(saw)); n > overviewMax+cardsMax+2*cardMax {
		t.Error("a long history costs more each time:", n)
	}
	if !strings.Contains(last(), "north mill flour, still so → flat loaves (too little gluten)") {
		t.Error("it was said again, and the next session does not get to see it:", last())
	}
	if log := readTree(root)["A4"].Log; log[1].String()[len("- 2006-01-02 15:04 "):] != "note, user: No seeds in it, ever" || len(log) != 23 {
		t.Error("what was there before is not as it was:", log[1], len(log))
	}
}

// A session can go on for hours without ever coming to an end: it is sent back, or it never stops. The map hears once an hour
// of what it does.
func TestMapWhileItGoesOn(t *testing.T) {
	for _, x := range []struct {
		name string
		grew time.Duration
		back bool
		want int32
	}{{"sent back, two hours after the last time", 2 * time.Hour, true, 1}, {"sent back, ten minutes after", 10 * time.Minute, true, 0},
		{"still at it, two hours after", 2 * time.Hour, false, 1}, {"still at it, ten minutes after", 10 * time.Minute, false, 0}} {
		st := onStage(t)
		st.worked("We have to open by March. Move the clinic.")
		st.reply.Store(lacks("Move the clinic", "Boxes", "Move the boxes."))
		change("claude", "s1", func(s *State) { s.Grew, s.Acted = time.Now().Add(-x.grew), time.Now() })
		st.grown.Store(0)
		if x.back {
			if a := st.call("stop", Call{Text: "Half of it is there."}); a.Wake == "" {
				t.Error("nobody sends it back, so this tries nothing")
			}
		} else {
			st.works("todo.md")
		}
		if st.busy.Wait(); st.calls.Load() != 1 {
			t.Error("nobody looks at it, so this tries nothing")
		}
		if n := st.grown.Load(); n != x.want {
			t.Errorf("%s: %d times on the map, want %d", x.name, n, x.want)
		}
	}
}

// An update that failed has used up its hour, whoever comes by: this session when it stops and the next one that begins. After that it
// is tried again.
func TestFailedMapWaitsAnHour(t *testing.T) {
	for ago, want := range map[time.Duration]int32{30 * time.Minute: 0, 61 * time.Minute: 1} {
		st := onStage(t)
		st.worked("Move the clinic")
		change("claude", "s1", func(s *State) { s.Grew = time.Now().Add(-5 * time.Hour) })
		st.reply.Store("")
		growNow(st.h, "s1")
		if s := st.state(); st.calls.Load() != 1 || !s.Acted.After(s.Grew) || s.Grows.IsZero() {
			t.Fatal("it did not fail, so this tries nothing:", s.Grew, s.Grows)
		}
		st.reply.Store(letGo)
		st.later(ago)
		for who, comes := range map[string]func(){
			"it stops":           func() { st.call("stop", Call{Text: "The boxes are packed."}) },
			"another one begins": func() { gate(st.h, Call{Event: "start", Session: "s2", Dir: st.root}) },
		} {
			change("claude", "s1", func(s *State) { s.Active = time.Now().Add(-2 * hangs) })
			st.grown.Store(0)
			if comes(); st.grown.Load() != want {
				t.Errorf("%v after it failed, %s: tried %d times, want %d", ago, who, st.grown.Load(), want)
			}
		}
	}
}

// Another session finds something out at a part that this one was given before. It hears of that once, and of nothing else that
// stands there, whether or not the outsider has anything new to say.
