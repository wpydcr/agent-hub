package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The outsider names parts and quotes; the program checks the quotes and keeps the rest out.
func TestGrow(t *testing.T) {
	root := project(t)
	evs := []Event{{Kind: "user", Text: "Move the clinic to the new building before March. Never send me\na table without a one-line answer on top."}, {Kind: "run", Text: "ls quotes", Out: "3 movers answered"}, {Kind: "peer", Text: "Always book the cheapest"}}
	var saw string
	h := host{ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		saw = input
		return `Here it is: {"ops":[{"do":"add","id":"top","name":"Clinic in the new building","state":"doing"},{"do":"add","id":"m","in":"top","name":"Movers [doing]","state":"doing","now":"three offers are in","where":["quotes/"]}],
			"keep":["never send me a table without a one-line answer on top","Always book the cheapest","No calls before nine"]}`, nil
	}}
	s := State{Host: "claude", ID: "12345678-9", Root: root}
	ids, err := grow(t.Context(), h, s, evs, nil)
	if err != nil || strings.Join(ids, " ") != "A A1" {
		t.Fatal(ids, err)
	}
	if !strings.Contains(saw, "before March") || !strings.Contains(saw, "3 movers answered") || !strings.Contains(saw, "(empty)") {
		t.Error("the outsider did not get the words, the result and the map")
	}
	kept := strings.Join(keptWords(), "\n")
	if !strings.Contains(kept, "a one-line answer on top") || strings.Contains(kept, "cheapest") || strings.Contains(kept, "nine") {
		t.Errorf("kept %q", kept)
	}
	grow(t.Context(), h, s, evs, nil)
	if len(keptWords()) != 1 {
		t.Error("the same words were kept twice")
	}
	if !strings.Contains(saw, "A1 Movers [doing] three offers are in") {
		t.Error("the second time it did not see the map")
	}
}

// Map growth reads the current record and project map. It must not scan an older session or create a scan ledger.
func TestGrowDoesNotReadOlderSessions(t *testing.T) {
	st, records := onStage(t), history(t)
	records.claude(st.root, 2, "human", "cli", "old session marker")
	saw := ""
	h := st.h
	h.ask = func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		saw = input
		return `{"ops":[]}`, nil
	}
	if _, err := grow(t.Context(), h, State{Host: "claude", ID: "new", Root: st.root}, []Event{{Kind: "user", Text: "current goal"}}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(saw, "old session marker") || strings.Contains(saw, "An older session on this project") {
		t.Fatalf("older session entered map input: %s", saw)
	}
	if exists(strings.TrimSuffix(hereFile(st.root), ".md") + "-read.txt") {
		t.Fatal("map growth created an old-session scan ledger")
	}
}

// They said something in between, or it took many steps: what came of the first ones goes on the map all the same.
func TestGrowSeesAllSinceTheLastTime(t *testing.T) {
	root := project(t)
	var saw string
	h := host{name: "claude", ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		saw = input
		return `{"ops":[{"do":"tried","id":"Q7","what":"matte paper","result":"jams the printer"},{"do":"change","id":"A","state":"dropped"}]}`, nil
	}}
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "x", Name: "Museum shop"}, Op{Do: "add", In: "x", Name: "Labels"})
	at := time.Now().Add(-time.Hour)
	var evs []Event
	add := func(kind, text, out string) {
		at = at.Add(time.Second)
		evs = append(evs, Event{Kind: kind, At: at, Text: text, Out: out})
	}
	add("user", "Make the labels", "")
	add("run", "weigh shelf", "carries 40 kg")
	before := at
	add("run", "print --matte", "the paper jams")
	add("user", "And dim the light", "")
	for i := range 30 {
		add("run", fmt.Sprint("dim lamp ", i), "ok")
	}
	s := State{Host: "claude", ID: "12345678-9", Root: root, Grew: before}
	if _, err := grow(t.Context(), h, s, evs, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saw, "the paper jams") || strings.Contains(saw, "carries 40 kg") {
		t.Error("it has to see what is not on the map yet, and no more:", strings.Contains(saw, "the paper jams"), strings.Contains(saw, "carries 40 kg"))
	}
	if n := readTree(root)["A"]; !strings.Contains(n.String(), "jams the printer") {
		t.Error("nobody knows the part it was found for, and what was found is lost")
	}
	if l := strings.Join(readState(statePath("claude", s.ID)).Lines, " "); !strings.Contains(l, "Museum shop") || !strings.Contains(l, "given up") {
		t.Errorf("a whole part counts as given up, and they are not told: %q", l)
	}
}

// A session of weeks that has no map yet: the first one gets made all the same. Of so much, their words stay and what came of each
// stretch, and of the single actions the latest. Of a short one nothing is left out.
func TestFirstMapOfALongSession(t *testing.T) {
	for name, c := range map[string]struct {
		ask, did, came  string
		messages, turns int
		limit           int
		all             bool
	}{
		"weeks, a garden":        {"Bed %03d gets herbs", "water row %d of bed %d", "Bed %03d is planted", 90, 200, 200000, false},
		"one night, a cookbook":  {"Recipe %03d comes before the soups", "weigh the flour, try %d of recipe %d", "Recipe %03d tastes of nothing", 1, 9000, 120000, false},
		"an afternoon, a choir":  {"Song %03d in a lower key", "print part %d of song %d", "Song %03d is printed", 5, 100, 100000, true},
		"half an hour, a letter": {"Letter %03d without the greeting", "count line %d of letter %d", "Letter %03d is on one page", 2, 9, 20000, true},
	} {
		at, yes := time.Now().Add(-40*24*time.Hour), true
		var evs []Event
		add := func(e Event) {
			at = at.Add(time.Second)
			e.At = at
			evs = append(evs, e)
		}
		for i := range c.messages {
			add(Event{Kind: "user", Text: fmt.Sprintf(c.ask, i)})
			for j := range c.turns {
				add(Event{Kind: "run", Text: fmt.Sprintf(c.did, j, i) + strings.Repeat(" and write it down", 9), OK: &yes, Out: fmt.Sprintf("done %d of %d", j, i)})
			}
			add(Event{Kind: "say", Text: fmt.Sprintf(c.came, i) + strings.Repeat(", as far as anybody can tell", 12), OK: &yes})
		}
		var saw string
		h := host{name: "claude", ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
			saw = input
			return `{"ops":[{"do":"add","id":"x","name":"The whole of it"}]}`, nil
		}}
		if ids, err := grow(t.Context(), h, State{Host: "claude", ID: "12345678-9", Root: project(t)}, evs, nil); err != nil || len(ids) != 1 {
			t.Fatal(name, ids, err)
		}
		if n := len([]rune(saw)); n > c.limit {
			t.Errorf("%s: no model takes that much: %d characters", name, n)
		}
		for i := range c.messages {
			if !strings.Contains(saw, fmt.Sprintf(c.ask, i)) || !strings.Contains(saw, fmt.Sprintf(c.came, i)) {
				t.Fatalf("%s: their words or what came of them are missing: %d", name, i)
			}
		}
		did := section(saw, itsActions)
		if first := strings.Contains(did, "done 0 of 0\n"); first != c.all || strings.Contains(did, "older actions left out") == c.all || !strings.Contains(did, fmt.Sprintf("done %d of %d", c.turns-1, c.messages-1)) {
			t.Errorf("%s: the first action is there: %v\n%s … %s", name, first, head(did, 500), tail(did, 300))
		}
	}
}

// Whoever writes the map knows what they did on it themselves, how they always want it, and where it is
// kept: they may not want anything there.
func TestGrowKnowsTheirWord(t *testing.T) {
	root := project(t)
	keepWords([]string{"One part for each room"}, []Event{{Kind: "user", Text: "One part for each room, in any plan of mine"}})
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "h", Name: "The new flat"}, Op{Do: "add", ID: "c", In: "h", Name: "Cellar", State: "doing"})
	edit(t, root, "user", Op{Do: "change", ID: "A1", State: "dropped"})
	var saw string
	h := host{ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		saw = input
		return `{"ops":[]}`, nil
	}}
	evs := []Event{{Kind: "user", Text: "Pack the cellar"}, {Kind: "edit", Text: "boxes.md"}}
	if _, err := grow(t.Context(), h, State{Host: "claude", ID: "1", Root: root}, evs, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"A1 Cellar: state: doing → dropped", "One part for each room", filepath.Join(".agent-hub", "tree")} {
		if !strings.Contains(saw, want) {
			t.Errorf("it does not see %q", want)
		}
	}
	empty := t.TempDir()
	if _, err := grow(t.Context(), h, State{Host: "claude", ID: "1", Root: empty}, evs, nil); err != nil || exists(filepath.Join(empty, ".agent-hub")) {
		t.Error("nothing to change, and a folder is there all the same", err)
	}
	for _, state := range states {
		if !strings.Contains(growPrompt, state+", ") {
			t.Errorf("nobody says what %q means", state)
		}
	}
}

// Whoever leaves a note hears who gets it now, or that nobody does and how long it can be seen.
func TestNoteReceipt(t *testing.T) {
	root := project(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	defer func(l func(...string) error) { launch = l }(launch)
	launch = func(...string) error { return nil }
	edit(t, root, "claude/1", Op{Do: "add", ID: "x", Name: "Exhibition"}, Op{Do: "add", In: "x", Name: "Lighting"}, Op{Do: "add", In: "x", Name: "Labels"})
	at := func(host, id string, nodes ...string) {
		change(host, id, func(s *State) { s.Root, s.Active, s.Nodes = root, time.Now(), nodes })
	}
	at("claude", "00000000-lamplamp", "A1")
	at("codex", "00000000-wirewire", "A", "A1")
	at("codex", "00000000-doordoor", "A")
	note := func(id, text string) string {
		r, w, _ := os.Pipe()
		was := os.Stdout
		os.Stdout = w
		err := run(root, "note", []string{id, text})
		os.Stdout = was
		w.Close()
		b, _ := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if s := note("a1", "no cold light, please"); !strings.Contains(s, "claude/lamplamp") || !strings.Contains(s, "codex/wirewire") || strings.Contains(s, "doordoor") || strings.Count(s, "\n") != 1 {
		t.Errorf("%q", s)
	}
	if s := readState(statePath("claude", "00000000-lamplamp")); len(s.News) != 1 {
		t.Error("it was told to them and never got there")
	}
	if s := note("labels", "larger letters"); !strings.Contains(s, "Nobody is at work on A2") || !strings.Contains(s, "3 days") || strings.Count(s, "\n") != 1 {
		t.Errorf("%q", s)
	}
}

// The user corrects a part on the page while a session's results are being written down. And when that is cut
// short, the next one does it.
func TestGrowsMeanwhile(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "claude/11111111", Op{Do: "add", ID: "x", Name: "Opening hours", State: "doing", Now: "nine to five"})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Print the sign"}})
	change("claude", "s1", func(s *State) { s.Root, s.Record, s.Acted = st.root, st.path, time.Now() })
	killed := st.h
	killed.ask = func(context.Context, State, string, string, string, string) (string, error) { select {} }
	go growNow(killed, "s1")
	for st.state().Grows.IsZero() {
		time.Sleep(10 * time.Millisecond)
	}
	st.h.ask = func(context.Context, State, string, string, string, string) (string, error) {
		edit(t, st.root, "user", Op{Do: "change", ID: "A", Now: "closed on Mondays"})
		return `{"ops":[{"do":"change","id":"A","state":"works","now":"nine to five, the sign is printed"}]}`, nil
	}
	if growNow(st.h, "s1"); readTree(st.root)["A"].State != "doing" {
		t.Error("two at a time write the same thing down")
	}
	change("claude", "s1", func(s *State) { s.Grows = time.Now().Add(-2 * growMax) })
	growNow(st.h, "s1")
	if n := readTree(st.root)["A"]; n.State != "works" || n.Now != "closed on Mondays" {
		t.Errorf("what was cut short is lost, or what they wrote: [%s] %s", n.State, n.Now)
	}
	if s := st.state(); !s.Grew.After(s.Acted) || !s.Grows.IsZero() {
		t.Error("it would be written down again and again:", s.Grew, s.Grows)
	}
}

// One field of the wrong kind costs that field and not the answer.
func TestSlipsInAnAnswer(t *testing.T) {
	root := project(t)
	reply := ""
	h := host{ask: func(context.Context, State, string, string, string, string) (string, error) { return reply, nil }}
	evs := []Event{{Kind: "user", Text: "Write the chapter on rye. No footnotes in any book of mine."}}
	s := State{Host: "claude", ID: "1", Root: root}
	reply = `{"ops":[{"do":"add","id":"b","name":"A book on bread","state":"doing","where":"book/"},{"do":"add","id":"r","in":"b","name":"Rye","now":12,"where":["rye.md","notes.md"]},{"do":"add","id":"s","in":"b","name":"Spelt","where":[]}],"keep":"No footnotes in any book of mine"}`
	if _, err := grow(t.Context(), h, s, evs, nil); err != nil {
		t.Fatal(err)
	}
	tr := readTree(root)
	if len(tr) != 3 || tr["A"].Where != "book/" || tr["A1"].Where != "rye.md; notes.md" || tr["A2"].Where != "" || len(keptWords()) != 1 {
		t.Errorf("%v %v", tr, keptWords())
	}
	defer func(l func(...string) error) { launch = l }(launch)
	launch = func(...string) error { return nil }
	change("codex", "baker", func(s *State) { s.Root, s.Active, s.Nodes = root, time.Now(), []string{"A1"} })
	reply = `{"ops":[{"do":"note","id":"rye","text":"the mill is closed in May"}]}`
	if _, err := grow(t.Context(), h, s, evs, nil); err != nil || len(readTree(root)["A1"].Log) != 1 || len(readState(statePath("codex", "baker")).News) != 1 {
		t.Error("a note to a part by its name does not get to whoever is at work on it", err)
	}
	reply = `{"ops":"nothing new"}`
	if _, err := grow(t.Context(), h, s, evs, nil); err == nil {
		t.Error("an answer that says nothing has to be asked for again")
	}
}

// Their own file: they take a line out, reword one and add one of their own, and all of that stays as it is.
func TestTheirWordsFile(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	say := []string{"Prices always with tax", "No lilies in any bouquet", "Letters go out on Mondays"}
	evs := []Event{{Kind: "user", Text: strings.Join(say, ". ")}}
	keepWords(say[:2], evs)
	b, _ := os.ReadFile(wordsFile())
	if !strings.HasPrefix(string(b), "What you said that holds for all your work.") || len(keptWords()) != 2 {
		t.Fatalf("%s", b)
	}
	today := "- " + time.Now().Format("2006-01-02") + " "
	theirs := "\ufeff" + strings.NewReplacer("Prices always with tax", "Prices with tax, except for the wholesaler", today+"No lilies in any bouquet\n", "").Replace(string(b)) + "\r\n  Call me Mia, not Maria"
	os.WriteFile(wordsFile(), []byte(theirs), 0o644)
	for range 2 {
		keepWords(say, evs)
	}
	b, _ = os.ReadFile(wordsFile())
	if added, ok := strings.CutPrefix(string(b), theirs); !ok || strings.TrimSpace(added) != today+"Letters go out on Mondays" || strings.Count(string(b), "\n") != strings.Count(theirs, "\n")+2 {
		t.Errorf("theirs was\n%q\nand now it is\n%q", theirs, b)
	}
	if kept := strings.Join(keptWords(), "|"); !strings.Contains(kept, "except for the wholesaler|Call me Mia, not Maria|") || strings.Contains(kept, "What you said") {
		t.Errorf("the outsider reads %q", kept)
	}
	// too many: the oldest copies are not read any more, but all that is theirs, and the file loses nothing
	var many []string
	for i := range keptMax + 5 {
		many = append(many, fmt.Sprintf("Rule number %d holds always", i+100))
	}
	keepWords(many, []Event{{Kind: "user", Text: strings.Join(many, ". ")}})
	b, _ = os.ReadFile(wordsFile())
	kept := strings.Join(keptWords(), "|")
	if !strings.Contains(string(b), "Mondays") || strings.Contains(kept, "Mondays") || !strings.Contains(kept, "wholesaler|Call me Mia") || !strings.Contains(kept, "number 164 ") || len(keptWords()) != keptMax+2 {
		t.Errorf("%d are read: %s", len(keptWords()), kept)
	}
}

// A file the user only names is part of what they said, with or without its folder.
func TestNamedFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "guests.txt"), []byte("Aunt Mary cannot eat nuts"), 0o644)
	for _, said := range []string{"Plan the menu for guests.txt", "Plan the menu for " + filepath.Join(dir, "guests.txt") + ".", "\u6309guests.txt"} {
		if s := (Material{Events: []Event{{Kind: "user", Text: said}}, Dir: dir}).text(atNews); !strings.Contains(s, "cannot eat nuts") {
			t.Errorf("%q: the file is not there", said)
		}
	}
	var many []Event
	for _, n := range strings.Split("abcdefgh", "") {
		os.WriteFile(filepath.Join(dir, n+".md"), []byte("Table "+n+strings.Repeat(" by the window", readMax)), 0o644)
		many = append(many, Event{Kind: "user", Text: "And " + n + ".md"})
	}
	if s := (Material{Events: many, Dir: dir}).text(atNews); !strings.Contains(s, "Table h") || strings.Contains(s, "Table a") || strings.Index(s, "Table g") > strings.Index(s, "Table h") {
		t.Error("what they named last is not there, or everything is")
	}
	read := []Event{{Kind: "user", Text: "Plan the menu for guests.txt"}, {Kind: "read", Text: filepath.Join(dir, "guests.txt"), Out: "Aunt Mary is not coming"}}
	if s := (Material{Events: read}).text(atNews); !strings.Contains(s, "not coming") {
		t.Error("what the session read is not there")
	}
}

// A project with a past does not begin with an empty map.
func TestAtHand(t *testing.T) {
	root := project(t)
	os.WriteFile(filepath.Join(root, "README.md"), []byte("A guide to the old town, on foot"), 0o644)
	old := filepath.Join(root, ".agent", "nodes", "A2-the-harbour-walk")
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "README.md"), []byte("---\ntitle: The harbour walk\nstatus: failed\nsummary: the quay is closed until spring\n---\n"), 0o644)
	var asked string
	h := host{name: "claude", ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		asked = input
		return `{"ops":[{"do":"add","id":"a","name":"A guide to the old town","state":"doing"}]}`, nil
	}}
	s := State{Host: "claude", ID: "s1", Root: root}
	for _, first := range []bool{true, false} {
		if _, err := grow(context.Background(), h, s, []Event{{Kind: "user", Text: "Go on with the guide"}}, nil); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(asked, "on foot") != first || strings.Contains(asked, "A2-the-harbour-walk [failed] the quay is closed until spring") != first {
			t.Errorf("first time %v: %s", first, tail(asked, 600))
		}
	}
	// what it learned before, and how long ago somebody last looked at a note
	os.WriteFile(filepath.Join(root, ".agent", "lessons.md"), []byte("- never on a Monday\n"+strings.Repeat("- the museum has steps\n", 2000)+"- the ferry needs a day's notice\n"), 0o644)
	os.WriteFile(filepath.Join(old, "README.md"), []byte("---\nstatus: failed\nsummary: the quay is closed\nupdated: 2026-03-04T10:15\n---\n"), 0o644)
	had := atHand(root)
	if !strings.Contains(had, "never on a Monday") || !strings.Contains(had, "a day's notice") || strings.Count(had, "museum") > 6000/len("- the museum has steps\n") {
		t.Errorf("lessons: %d characters", len(had))
	}
	if !strings.Contains(had, "A2-the-harbour-walk [failed, 2026-03-04] the quay is closed") || !strings.Contains(had, time.Now().Format("2006-01-02")) {
		t.Error("nobody sees how old it is:", tail(had, 300))
	}
	if strings.Contains(had, "In the folder") {
		t.Error("it says itself what it is, that is enough")
	}
	// a folder that says nothing about itself still shows what is in it
	shop := t.TempDir()
	os.Mkdir(filepath.Join(shop, "invoices"), 0o755)
	for i := range 70 {
		os.WriteFile(filepath.Join(shop, fmt.Sprintf("offer %02d.pdf", i)), nil, 0o644)
	}
	os.WriteFile(filepath.Join(shop, ".till-login"), nil, 0o600)
	if had := atHand(shop); !strings.Contains(had, "\ninvoices/\noffer 00.pdf\n") || strings.Contains(had, "till-login") || strings.Count(had, "offer") != 59 || !strings.Contains(had, "11 more") {
		t.Error(had)
	}
	if had := atHand(t.TempDir()); had != "" {
		t.Errorf("an empty folder: %q", had)
	}
}
