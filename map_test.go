package main

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// readers are the ways to read the map. Each returns what whoever reads gets to see.
var readers = map[string]func(*stage) string{
	"a session begins": func(st *stage) string {
		return gate(st.h, Call{Event: "start", Session: "s2", Dir: st.root}).Tell
	},
	"a session turns to it": func(st *stage) string {
		gate(st.h, Call{Event: "start", Session: "s2", Dir: st.t.TempDir()})
		return gate(st.h, Call{Event: "before", Session: "s2", Tool: "Write", Input: map[string]any{"file_path": filepath.Join(st.root, "a.txt")}}).Tell
	},
	"a command": func(st *stage) string { return st.tree() },
	"the page":  func(st *stage) string { return st.page("") },
}

func (st *stage) tree() string {
	r, w, _ := os.Pipe()
	was := os.Stdout
	os.Stdout = w
	run(st.root, "tree", nil)
	os.Stdout = was
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func (st *stage) page(query string) string {
	r := httptest.NewRequest("GET", "/look?root="+url.QueryEscape(st.root)+query, nil)
	r.Header.Set("X-Key", "k")
	w := httptest.NewRecorder()
	pageServer(st.root, "k", func() {}).ServeHTTP(w, r)
	return w.Body.String()
}

// writes lets the map be written for real, in a process of its own as it were, and says what whoever keeps it answers.
func (st *stage) writes(says string, takes time.Duration) {
	st.reply.Store(says)
	st.delay = takes
	launch = func(args ...string) error {
		st.grown.Add(1)
		st.busy.Add(1)
		go func() {
			defer st.busy.Done()
			growNow(st.h, args[2])
		}()
		return nil
	}
}

// clinic is a project with a map and a session that got something done there two hours after it was last put on it.
func clinic(t *testing.T) *stage {
	st := onStage(t)
	edit(t, st.root, "claude/x", Op{Do: "add", ID: "c", Name: "The clinic", State: "doing"})
	st.worked("We have to open by March. Move the clinic.")
	change("claude", "s1", func(s *State) { s.Grew, s.Acted = time.Now().Add(-2*time.Hour), time.Now() })
	return st
}

const lease = `{"ops":[{"do":"add","in":"A","name":"The lease","state":"broken"}]}`

// Nobody reads the map while a session goes on, stops or is sent back, so nothing is put there. When somebody is about to read it, what the
// session did is, once an hour at most, and whoever reads the map in between can tell that it is not all there.
func TestMapIsWrittenForWhoeverReadsIt(t *testing.T) {
	mapWait = 100 * time.Millisecond
	defer func() { mapWait = 90 * time.Second }()
	for name, reads := range readers {
		for grew, want := range map[time.Duration]int32{2 * time.Hour: 1, 10 * time.Minute: 0} {
			t.Run(fmt.Sprint(name, ", ", grew), func(t *testing.T) {
				st := clinic(t)
				change("claude", "s1", func(s *State) { s.Grew = time.Now().Add(-grew) })
				st.grown.Store(0)
				st.works("todo.md")
				st.busy.Wait() // else the stop takes its place
				st.reply.Store(lacks("Move the clinic", "Boxes", "Move the boxes."))
				if a := st.stop("Half of it is there."); a.Wake == "" {
					t.Error("nobody sends it back, so this tries nothing")
				}
				st.reply.Store(letGo)
				st.works("todo.md")
				st.busy.Wait()
				st.stop("All of it is there.")
				if st.busy.Wait(); st.calls.Load() < 3 {
					t.Error("nobody looks at it, so this tries nothing:", st.calls.Load())
				}
				if n := st.grown.Load(); n != 0 {
					t.Errorf("put on the map %d times, and nobody has read it", n)
				}
				saw := reads(st)
				if st.grown.Load() != want {
					t.Errorf("somebody reads it: put there %d times, want %d", st.grown.Load(), want)
				}
				if strings.Contains(saw, "The clinic") && !strings.Contains(saw, "Not on this map yet, what these did: claude/s1 since ") {
					t.Error("the old map passes for the new one:", saw)
				}
				if want == 0 && !strings.Contains(saw, "The clinic") {
					t.Error("nothing is under way, and it gets no map:", saw)
				}
			})
		}
	}
}

// A page that is open behind others goes on asking. Nobody reads it.
func TestPageBehindOthers(t *testing.T) {
	st := clinic(t)
	if st.page("&hidden=true"); st.grown.Load() != 0 {
		t.Error("the map is written for a page that nobody looks at")
	}
	if st.page("&hidden=false"); st.grown.Load() != 1 {
		t.Error("somebody looks at the page, and the map is not written")
	}
}

// Whoever asks for the map by a command waits for it and gets the new one, with nothing about what is missing.
func TestTreeIsWaitedFor(t *testing.T) {
	st := clinic(t)
	st.writes(lease, 500*time.Millisecond)
	if s := st.tree(); !strings.Contains(s, "The lease") || strings.Contains(s, "Not on this map") {
		t.Error("it was not waited for:", s)
	}
	if st.tree(); st.grown.Load() != 1 {
		t.Error("nothing was done since, and it is written again")
	}
}

// When nothing comes of an update, whoever has waited for it is not kept, and learns whose work is not there.
func TestTreeWithoutAnAnswer(t *testing.T) {
	defer func() { mapWait = 90 * time.Second }()
	for name, x := range map[string]struct {
		says        string
		takes, wait time.Duration
	}{"it fails": {"", 300 * time.Millisecond, 90 * time.Second}, "it takes too long": {lease, 3 * time.Second, time.Second}} {
		st := clinic(t)
		st.writes(x.says, x.takes)
		mapWait = x.wait
		began := time.Now()
		if s := st.tree(); !strings.Contains(s, "The clinic") || strings.Contains(s, "The lease") || !strings.Contains(s, "what these did: claude/s1 since ") {
			t.Error(name+": the old map passes for the new one:", s)
		}
		if took := time.Since(began); took < min(x.takes, x.wait) || took > 2500*time.Millisecond {
			t.Error(name+": waited for", took)
		}
		st.busy.Wait()
	}
}

// Two sessions begin at the same moment. The map is written once, neither gets the old one, and both get the new one, once, at their first
// action after that.
func TestTwoBeginAtOnce(t *testing.T) {
	st := clinic(t)
	st.writes(lease, time.Second)
	both := func(event string) (said [2]string) {
		var wg sync.WaitGroup
		for i := range said {
			wg.Add(1)
			go func() {
				defer wg.Done()
				said[i] = gate(st.h, Call{Event: event, Session: fmt.Sprint("new", i), Dir: st.root, Tool: "Write", Input: map[string]any{"file_path": filepath.Join(st.root, "a.txt")}}).Tell
			}()
		}
		wg.Wait()
		return said
	}
	a := both("start")
	for st.state().Grows.IsZero() {
		time.Sleep(10 * time.Millisecond)
	}
	for i, b := range both("before") {
		if strings.Contains(a[i]+b, "The clinic") {
			t.Error("it got the map from before:", a[i]+b)
		}
	}
	if st.busy.Wait(); st.calls.Load() != 1 {
		t.Errorf("the same thing was written down %d times", st.calls.Load())
	}
	for _, s := range both("before") {
		if !strings.Contains(s, "The lease") || strings.Contains(s, "Not on this map yet, what these did: claude/s1") {
			t.Error("it is written, and the session does not get it:", s)
		}
	}
	for _, s := range both("before") {
		if strings.Contains(s, "The lease") {
			t.Error("it gets it again:", s)
		}
	}
}

// Whoever was at the map has failed or was killed. The next session does not wait for that, and is told.
func TestNobodyIsAtTheMapAnyMore(t *testing.T) {
	for name, ends := range map[string]func(*State){
		"failed": func(s *State) { s.Grows, s.Unput = time.Now().Add(-time.Second), true },
		"killed": func(s *State) { s.Grows = time.Now().Add(-growMax - time.Second) },
	} {
		st := clinic(t)
		change("claude", "s1", func(s *State) { s.Grows = time.Now() }) // it is being written
		if s := readers["a session begins"](st); strings.Contains(s, "The clinic") {
			t.Fatal("it got the map from before:", s)
		}
		change("claude", "s1", ends)
		s := gate(st.h, Call{Event: "before", Session: "s2", Tool: "Read"}).Tell
		if !strings.Contains(s, "The clinic") || !strings.Contains(s, "Not on this map yet, what these did: claude/s1 since ") {
			t.Errorf("%s, and the next session gets: %s", name, s)
		}
	}
}

// An update that failed has used up its hour. After that it is tried again when somebody reads the map.
func TestFailedMapWaitsAnHour(t *testing.T) {
	for ago, want := range map[time.Duration]int32{30 * time.Minute: 0, 61 * time.Minute: 1} {
		st := clinic(t)
		st.reply.Store("")
		growNow(st.h, "s1")
		if s := st.state(); st.calls.Load() != 1 || !s.Unput || !s.Acted.After(s.Grew) || s.Grows.IsZero() {
			t.Fatal("it did not fail, so this tries nothing:", s.Grew, s.Grows)
		}
		st.reply.Store(letGo)
		st.later(ago)
		if readers["a session begins"](st); st.grown.Load() != want {
			t.Errorf("%v after it failed: tried %d times, want %d", ago, st.grown.Load(), want)
		}
		change("claude", "s1", func(s *State) { s.Grows = time.Time{} })
		st.reply.Store(`{"ops":[]}`)
		if growNow(st.h, "s1"); st.state().Unput {
			t.Error("it is there, and still counts as failed")
		}
	}
}

// A session whose memory was cut down gets the map again. What it did itself since it was last put there is not on it, and it is told.
func TestOwnWorkIsNotOnMap(t *testing.T) {
	const own = "Nor is what you did last."
	st := clinic(t)
	if s := st.call("start", Call{Fresh: true}).Tell; !strings.Contains(s, "The clinic") || !strings.Contains(s, own) {
		t.Error("it takes the old map for what it has done:", s)
	}
	change("claude", "s1", func(s *State) { s.Grew = time.Now() })
	if s := st.call("start", Call{Fresh: true}).Tell; !strings.Contains(s, "The clinic") || strings.Contains(s, own) {
		t.Error("all of it is there:", s)
	}
	other := st.t.TempDir()
	os.MkdirAll(filepath.Join(other, ".git"), 0o755)
	edit(t, other, "claude/x", Op{Do: "add", ID: "g", Name: "The garden"})
	st.write("todo.md")
	if s := st.call("before", Call{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(other, "a.txt")}}).Tell; !strings.Contains(s, "The garden") || strings.Contains(s, own) {
		t.Error("it did nothing in this project yet:", s)
	}
}

// After a long silence many have something for the map. That is not paid for all at once, and the reader sees how many are left.
func TestManyBehind(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "claude/x", Op{Do: "add", ID: "c", Name: "The clinic", State: "doing"})
	old := time.Now().Add(-2 * time.Hour)
	for i := range 5 {
		change("claude", fmt.Sprint("late", i), func(s *State) { s.Root, s.Active, s.Acted, s.Ended = st.root, old, old, old })
	}
	if s := readers["the page"](st); st.grown.Load() != behindMax || !strings.Contains(s, "what these did: claude/late0, claude/late1, claude/late2, 2 more.") {
		t.Error(st.grown.Load(), "at once:", s)
	}
}

// Another session finds something out at a part that this one was given before. It hears of that once, and of nothing else that
// stands there, whether or not the outsider has anything new to say.
