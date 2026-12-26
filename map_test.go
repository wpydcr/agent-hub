package main

import (
	"cmp"
	"context"
	"encoding/json"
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
	h := host{name: "claude", ask: func(_ context.Context, _ State, _, _, input string) (string, error) {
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
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	back := func() {
		if a := st.call("stop", Call{Text: "Half of it is there."}); a.Wake == "" {
			t.Error("nobody sends it back, so this tries nothing")
		}
	}
	look := func() {
		st.later(lookEvery + time.Second)
		st.calls.Store(0)
		st.write("todo.md")
		if st.busy.Wait(); st.calls.Load() != 1 {
			t.Error("nobody looks at it, so this tries nothing")
		}
	}
	for _, x := range []struct {
		name string
		grew time.Duration
		do   func()
		want int32
	}{{"sent back, two hours after the last time", 2 * time.Hour, back, 1}, {"sent back, ten minutes after", 10 * time.Minute, back, 0},
		{"still at it, two hours after", 2 * time.Hour, look, 1}, {"still at it, ten minutes after", 10 * time.Minute, look, 0}} {
		change("claude", "s1", func(s *State) { s.Grew, s.Acted, s.Woken = time.Now().Add(-x.grew), time.Now(), 0 })
		st.grown.Store(0)
		x.do()
		if st.busy.Wait(); st.grown.Load() != x.want {
			t.Errorf("%s: %d times on the map, want %d", x.name, st.grown.Load(), x.want)
		}
		st.call("batch", Call{})
	}
}

// Another session finds something out at a part that this one was given before. It hears of that once, and of nothing else that
// stands there, whether or not the outsider has anything new to say.
func TestNewOnItsPart(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "codex/22222222", Op{Do: "add", ID: "p", Name: "The play"}, Op{Do: "add", ID: "b", In: "p", Name: "Backdrop", State: "doing", Now: "the frame is up"},
		Op{Do: "tried", ID: "b", What: "bed sheets", Result: "the lamps shine through", Why: "too thin"})
	const brief = `{"want":"A backdrop for the first night","bar":[{"must":"It hangs","there":"no"}],"size":"work","tell_them":"x","parts":["A1"]}`
	say := func(answer, text string) Answer {
		st.reply.Store(answer)
		st.call("news", Call{User: true, Text: text})
		st.busy.Wait()
		a := st.write("backdrop.svg")
		st.call("batch", Call{})
		return a
	}
	if a := say(brief, "Paint the backdrop."); !strings.Contains(a.Deny, "too thin") {
		t.Fatal("it was never given the part:", a)
	}
	st.write("backdrop.svg")
	for i, answer := range []string{`{"leave": true}`, brief, strings.Replace(brief, "first night", "second night", 1)} {
		canvas, own := fmt.Sprintf("canvas of %d m", 6+i), fmt.Sprintf("brush %d", i)
		edit(t, st.root, "codex/22222222", Op{Do: "change", ID: "A1", State: []string{"broken", "doing", "works"}[i], Now: "the beam bends"}, Op{Do: "tried", ID: "A1", What: canvas, Result: "too heavy"})
		edit(t, st.root, st.state().name(), Op{Do: "tried", ID: "A1", What: own, Result: "loses hairs"})
		wants := []string{canvas + " → too heavy", "the beam bends"}
		if i == 2 { // a note gets to it by itself
			wants = append(wants, "Who has the ladder?")
			edit(t, st.root, "codex/22222222", Op{Do: "note", ID: "A1", Text: wants[2]})
			post(others(State{Root: st.root}), "codex/22222222", "A1", wants[2])
			st.busy.Wait()
		}
		a := say(answer, "Go on.")
		got := a.Deny
		if i == 0 { // the outsider has nothing to say, so nothing is held back
			got += a.Tell
		}
		for _, want := range wants {
			if strings.Count(got, want) != 1 {
				t.Errorf("%d: %q is there %d times in: %s", i, want, strings.Count(got, want), got)
			}
		}
		if strings.Contains(got, "too thin") || strings.Contains(got, own) {
			t.Errorf("%d: it reads again what it knows: %s", i, got)
		}
		if a := st.write("backdrop.svg"); a.Deny+a.Tell != "" {
			t.Errorf("%d: told twice: %+v", i, a)
		}
	}
}

// Two projects number their parts alike.
func TestSameNumberElsewhere(t *testing.T) {
	garden, boat := project(t), t.TempDir()
	edit(t, garden, "codex/22222222", Op{Do: "add", Name: "Garden"}, Op{Do: "tried", ID: "A", What: "roses in the shade", Result: "no blossoms"})
	edit(t, boat, "codex/22222222", Op{Do: "add", Name: "Boat"}, Op{Do: "tried", ID: "A", What: "pine for the keel", Result: "it rots"})
	s := State{Host: "claude", ID: "1", Root: garden, Brief: Brief{Parts: []string{"A"}}}
	s.known(roomMax)
	if s.Root = boat; !strings.Contains(s.known(roomMax), "it rots") {
		t.Error("it was given a part of the garden, and gets none of the boat")
	}
}

// A host hands on only so much when a session or a helper begins. The part it is at gives way from its oldest end until it fits.
// When there is no room at all it comes with the next brief.
func TestPartFitsTheStart(t *testing.T) {
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		for _, demands := range []int{1, 5} {
			st := on(t)
			edit(t, st.root, "claude/11111111", append(append([]Op{{Do: "add", ID: "m", Name: "Museum shop"}, {Do: "add", ID: "l", In: "m", Name: "Labels", State: "doing", Why: "one can read them from a metre away"}}, nights("l", 14)...),
				Op{Do: "tried", ID: "l", What: "glossy paper", Result: "nobody can read it", Why: "the lamps are right above"})...)
			b := Brief{Want: "Labels for all the shelves", Size: "work", Parts: []string{"A1"}}
			for i := range demands {
				b.Bar = append(b.Bar, Demand{Must: fmt.Sprintf("The labels of shelf %d: ", i) + strings.Repeat("large letters, few words, ", 4), There: "no"})
				b.Owed = append(b.Owed, Demand{Must: fmt.Sprintf("A list for shelf %d: ", i) + strings.Repeat("what is on it, what it costs, ", 5), There: "no"})
				b.Holds = append(b.Holds, Hold{Rule: fmt.Sprintf("Shelf %d: ", i) + strings.Repeat("nothing gets printed before they have seen it, ", 4), Until: "they have seen it"})
			}
			change("claude", "s1", func(s *State) { s.Root, s.Brief, s.N, s.Given = st.root, b, 1, 1 })
			const newest = "glossy paper → nobody can read it (the lamps are right above)"
			tell := st.call("start", Call{}).Tell
			if n := len([]rune(tell)); n > cmp.Or(st.h.room, roomMax) {
				t.Errorf("%s: %d characters, more than the host hands on", name, n)
			}
			if help := st.call("helper", Call{Agent: "a1"}).Tell; demands == 1 && !strings.Contains(help, newest) {
				t.Errorf("%s: the helper is about to try it again: %s", name, help)
			}
			if !strings.Contains(tell, newest) {
				if demands == 1 {
					t.Errorf("%s: there is room for it: %s", name, tell)
				}
				b.Want += ", and for the till"
				text, _ := json.Marshal(b)
				st.reply.Store(string(text))
				st.call("news", Call{User: true, Text: "And the till."})
				if a := st.write("labels.svg"); !strings.Contains(a.Deny, newest) {
					t.Errorf("%s, %d demands: it was cut off, and it counts as given: %s", name, demands, a.Deny)
				}
			}
			st.busy.Wait()
		}
	}
}
