package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func project(t *testing.T) string {
	t.Helper()
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	return t.TempDir()
}

func edit(t *testing.T, root, by string, ops ...Op) []string {
	t.Helper()
	ids, err := editTree(root, by, ops)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// A short film for a bakery: parts hang under each other by the ids the outsider made up, and a repair
// stays in the node of the part it repairs.
func TestTreeGrows(t *testing.T) {
	root := project(t)
	ids := edit(t, root, "claude/11111111",
		Op{Do: "add", ID: "film", Name: "60-second film about the rye bread", Why: "people come in and ask for it"},
		Op{Do: "add", ID: "s2", In: "film", Name: "Scene 2: the crust", State: "doing", Now: "shot, still too dark"},
		Op{Do: "add", ID: "cut", In: "s2", Name: "Slow-motion cut", State: "todo"},
		Op{Do: "change", ID: "nowhere", State: "works"})
	if got := strings.Join(ids, " "); got != "A A1 A1a" {
		t.Fatalf("ids %q", got)
	}
	edit(t, root, "codex/22222222",
		Op{Do: "tried", ID: "A1", What: "raised the exposure", Result: "crust went grey", Why: "the lamp is behind it"},
		Op{Do: "change", ID: "A1", State: "nearly", Now: "lit from the front, looks right"})
	n := readTree(root)["A1"]
	if len(readTree(root)) != 3 || n.State != "doing" || n.Now != "lit from the front, looks right" || len(n.Log) != 1 || !strings.Contains(n.Log[0].Text, "crust went grey (the lamp is behind it)") {
		t.Fatalf("%+v", n)
	}
	// moving below itself would cut the branch off
	edit(t, root, "claude/11111111", Op{Do: "change", ID: "A", In: "A1a"})
	if readTree(root)["A"].Under != "" {
		t.Fatal("the top hangs under its own grandchild")
	}
}

// A house move. What a person writes into the file by hand stays, and what the user changes on the page
// is marked as theirs.
func TestTreeKeepsWhatPeopleWrite(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "x", Name: "Kitchen boxes", State: "doing", Now: "9 of 14 packed"})
	p := filepath.Join(treeDir(root), "A.md")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), "\n\n", "\nkeys: with the neighbour\n\nglasses go last\n", 1)), 0o644)
	edit(t, root, "claude/11111111", Op{Do: "change", ID: "a", Now: "14 of 14 packed"})
	edit(t, root, "user", Op{Do: "change", ID: "A", State: "works"})
	b, _ = os.ReadFile(p)
	for _, want := range []string{"keys: with the neighbour", "\nglasses go last\n", "now: 14 of 14 packed", "state: works", " edit, user: state: doing → works"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("lost %q in\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "edit, claude") {
		t.Error("the program's own changes are not worth a line")
	}
	// except for a state and what went with it: a wrong guess has to be undone, and nobody else knows what it was
	edit(t, root, "claude/11111111", Op{Do: "change", ID: "A", State: "dropped", Now: "sold"})
	if n := readTree(root)["A"]; len(n.Log) != 2 || !strings.HasSuffix(n.Log[1].String(), " edit, claude/11111111: state: works → dropped; it said: 14 of 14 packed") {
		t.Errorf("nobody can tell what it was before: %v", n.Log)
	}
	// and that takes nothing away from what was tried, where there is little room
	for i := range 8 {
		edit(t, root, "claude/11111111", Op{Do: "change", ID: "A", State: []string{"broken", "doing"}[i%2]}, Op{Do: "tried", ID: "A", What: fmt.Sprint("box ", i), Result: strings.Repeat("too heavy ", 5)})
	}
	if s := readTree(root).card("A", nil, cardMax); !strings.Contains(s, "box 0 → too heavy too heavy too heavy too heavy too heavy\n") {
		t.Error("what was tried had to make room:", s)
	}
}

// Files that did not come from the program: the copy a synced folder makes, one from an editor that puts a
// mark in front, one where somebody wrote the parent's name. None of them may cost a node or the program.
func TestFilesFromElsewhere(t *testing.T) {
	root := filepath.Join(project(t), "Autumn show [2nd]") // which means something in a search pattern
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "x", Name: "Exhibition"}, Op{Do: "add", ID: "h", In: "x", Name: "Main hall"}, Op{Do: "add", ID: "l", In: "h", Name: "Lamps"})
	for name, text := range map[string]string{
		"A1 (1).md": "# Main hall, as it was\nunder: A\n",
		"A2.md":     "\ufeff# Catalogue\r\nunder: a\r\nnow: at the printer's\r\n",
		"A3.md":     "# \nunder: A\n\ufeff# Guided tours\n", // what an older version made of such a file
		"B.md":      "# Posters\nunder: main hall\n",
		"C.md":      "# Opening night\nunder: The party\n",
	} {
		os.WriteFile(filepath.Join(treeDir(root), name), []byte(text), 0o644)
	}
	tr := readTree(root)
	if tr[""] != nil || len(tr) != 7 {
		t.Fatalf("%d nodes, one without a number: %v", len(tr), tr[""])
	}
	if tr["A2"].Name != "Catalogue" || tr["A2"].Under != "A" || tr["A3"].Name != "Guided tours" || tr["B"].Under != "A1" {
		t.Errorf("%+v %+v %+v", tr["A2"], tr["A3"], tr["B"])
	}
	edit(t, root, "claude/11111111", Op{Do: "change", ID: "C", Now: "8 pm"})
	if b, _ := os.ReadFile(filepath.Join(treeDir(root), "C.md")); !strings.Contains(string(b), "under: The party\nnow: 8 pm") {
		t.Errorf("what they wrote is gone: %s", b)
	}
	if log, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt")); !strings.Contains(string(log), "A1 (1).md") {
		t.Errorf("nobody hears that a file was left out: %s", log)
	}
	os.Remove(filepath.Join(treeDir(root), "A1.md"))
	os.Remove(filepath.Join(treeDir(root), "A3.md"))
	if ids := edit(t, root, "claude/11111111", Op{Do: "add", ID: "s", In: "A", Name: "Shop"}); ids[0] != "A3" {
		t.Errorf("the shop got %s; the lamps still hang under A1, and nothing under A3", ids[0])
	}
}

// The outsider makes slips. None of them may put a part beside the whole thing or make a second one of it.
func TestAddsFindTheirPlace(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", Name: "Corner shop"}, Op{Do: "add", In: "A", Name: "Till", State: "doing"}, Op{Do: "add", In: "A", Name: "Window"})
	ids := edit(t, root, "claude/11111111",
		Op{Do: "add", ID: "sign", In: "front", Name: "Sign over the door"},
		Op{Do: "add", ID: "t", In: "A", Name: "till [works]", State: "works"},
		Op{Do: "tried", ID: "t", What: "the old printer", Result: "eats paper"},
		Op{Do: "add", ID: "w", In: "Till", Name: "Window"})
	tr := readTree(root)
	if got := strings.Join(ids, " "); got != "A3 A1 A1a" || len(tr) != 5 || tr["A3"].Under != "A" {
		t.Fatalf("touched %q, there are %d: %s", got, len(tr), tr.overview(nil, 1e6))
	}
	if n := tr["A1"]; n.State != "works" || !strings.Contains(n.String(), "eats paper") {
		t.Errorf("what was said about a part that is there already went somewhere else: %s", n)
	}
	edit(t, root, "claude/11111111", Op{Do: "add", Name: "Move to the new flat"})
	if ids := edit(t, root, "claude/11111111", Op{Do: "add", In: "cellar", Name: "Boxes"}); ids[0] != "C" {
		t.Errorf("nobody knows which of the two it belongs to, and it got %s", ids[0])
	}
}

func TestTreeManyWriters(t *testing.T) {
	root := project(t)
	edit(t, root, "user", Op{Do: "add", ID: "x", Name: "Survey of 40 clinics"})
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			editTree(root, "codex/22222222", []Op{{Do: "note", ID: "A", Text: fmt.Sprint("note ", i)}, {Do: "add", ID: "k", In: "A", Name: fmt.Sprint("clinic ", i)}})
		}()
	}
	wg.Wait()
	tr := readTree(root)
	if n := len(tr["A"].Log); n != 13 || len(tr) != 13 { // 12 notes and the user's own edit
		t.Fatalf("%d lines, %d nodes", n, len(tr))
	}
}

// Too long for one page: finished parts lose their sentence first, open ones keep it.
func TestOverviewShrinks(t *testing.T) {
	root := project(t)
	ops := []Op{{Do: "add", ID: "book", Name: "Cookbook", State: "doing", Now: "half of it stands"}}
	for i := range 60 {
		ops = append(ops, Op{Do: "add", ID: fmt.Sprint("c", i), In: "book", Name: fmt.Sprint("Recipe ", i), State: []string{"works", "broken"}[i%2], Now: strings.Repeat("tasted twice ", 5)})
	}
	edit(t, root, "claude/11111111", ops...)
	tr := readTree(root)
	full, half := tr.overview(nil, 1e6), tr.overview(nil, 4000)
	if !strings.Contains(full, "A1 Recipe 0 [works] tasted") || strings.Contains(half, "A1 Recipe 0 [works] tasted") || !strings.Contains(half, "A2 Recipe 1 [broken] tasted") {
		t.Fatal(half)
	}
	if small := tr.overview(nil, 2000); !strings.Contains(small, "A60 Recipe 59") {
		t.Fatal("names must stay as long as they can: " + small)
	}
	s := State{Host: "codex", ID: "9-33333333", Nodes: []string{"A2"}, Active: time.Now()}
	if at := tr.overview([]State{s}, 1e6); !strings.Contains(at, "<- codex/33333333, just now") {
		t.Fatal("nobody sees who is at work on it")
	}
	if s.Ended = time.Now(); strings.Contains(tr.overview([]State{s}, 1e6), "<-") {
		t.Error("it has handed over and is not at work on anything")
	}
	if s.Waits = true; !strings.Contains(tr.overview([]State{s}, 1e6), "<-") {
		t.Error("it waits for its helpers, so it is still at work on it")
	}
}

// Even the names alone are too long: what somebody is at, what is broken and what somebody has just written
// about keeps its name, however deep down it is, and with it everything it belongs to.
func TestOverviewOfVeryMuch(t *testing.T) {
	tr := Tree{"A": {ID: "A", Name: "Encyclopedia of bread", State: "works"}}
	add := func(under, name, state string) *Node {
		n := &Node{ID: tr.next(under), Under: under, Name: name, State: state, Now: "read by two bakers"}
		tr[n.ID] = n
		return n
	}
	for i := range 25 {
		part := add("A", fmt.Sprint("Volume ", i), "works")
		for j := range 20 {
			add(add(part.ID, fmt.Sprint("Chapter ", i, "-", j), []string{"works", "todo", ""}[j%3]).ID, "Pictures", "works")
		}
	}
	tr["A9c1"].State, tr["A17t1"].State = "broken", "doing"
	tr["A25b1"].Log = []Entry{{time.Now(), "note", "user", "the photo is upside down"}}
	at := []State{{Host: "codex", ID: "9-33333333", Nodes: []string{"A12k1"}, Active: time.Now()}}
	for _, limit := range []int{600, 1500, 6000, 9000} {
		s := tr.overview(at, limit)
		if n := len([]rune(s)); n > limit || n < limit*8/10 {
			t.Errorf("%d characters where there is room for %d", n, limit)
		}
		for _, id := range []string{"A", "A9", "A9c", "A9c1", "A17", "A17t", "A17t1", "A25", "A25b", "A25b1", "A12", "A12k", "A12k1"} {
			if !hasNode(s, id) {
				t.Errorf("in %d characters nobody finds %s", limit, id)
			}
		}
		if !strings.Contains(s, "upside down") {
			t.Errorf("in %d characters nobody reads what somebody left there yesterday", limit)
		}
		if !strings.Contains(s, "not shown") {
			t.Error("and nobody hears that there is more")
		}
	}
	for _, n := range tr {
		n.State = "doing"
	}
	if s := tr.overview(nil, 1500); len([]rune(s)) > 1500 || !hasNode(s, "A25") {
		t.Errorf("everything is open, so the upper levels come first: %s", s)
	}
}

func hasNode(overview, id string) bool {
	return regexp.MustCompile(`(?m)^ *` + id + ` `).MatchString(overview)
}

// A part nobody gave a state has none. What hangs under a part that was given up is given up with it.
func TestGivenUp(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "g", Name: "Allotment"}, Op{Do: "add", ID: "b", In: "g", Name: "Beds", State: "works"},
		Op{Do: "add", ID: "p", In: "g", Name: "Pond", State: "dropped", Now: "the lease forbids it"}, Op{Do: "add", ID: "f", In: "p", Name: "Fish", State: "broken"}, Op{Do: "add", ID: "k", In: "f", Name: "Koi"})
	tr := readTree(root)
	s := tr.forOutsider(State{Nodes: []string{"A2a1"}}, nil)
	if !strings.Contains(s, "A Allotment\n") || !strings.Contains(s, "A1 Beds [works]\n") || !strings.Contains(s, "A2 Pond [dropped] the lease forbids it\n") {
		t.Error("a state that nobody gave, or one that is lost:", s)
	}
	if strings.Contains(s, "Fish") || strings.Contains(s, "Koi") {
		t.Error("they gave up the pond, and it still asks for fish:", s)
	}
	if c := tr.card("A2", nil, 1e6); !strings.Contains(c, "A2a Fish; A2a1 Koi") {
		t.Error("nobody finds any more what was tried there:", c)
	}
}

// A note is seen by everybody for a few days, then it stays on its node.
func TestFreshNotes(t *testing.T) {
	root := project(t)
	edit(t, root, "codex/22222222", Op{Do: "add", ID: "f", Name: "Film"}, Op{Do: "note", ID: "f", Text: "The singer is ill until Friday"})
	tr := readTree(root)
	if s := tr.overview(nil, 1e6); !strings.Contains(s, "note, codex/22222222, just now: The singer is ill until Friday") {
		t.Error(s)
	}
	tr["A"].Log[0].At = time.Now().Add(-100 * time.Hour)
	if s := tr.overview(nil, 1e6); strings.Contains(s, "singer") || !strings.Contains(tr.card("A", nil, 1e6), "singer") {
		t.Error("an old note goes from the overview and stays on the node:", s)
	}
	edit(t, root, "codex/22222222", Op{Do: "note", ID: "A", Text: "The hall is closed on Mondays"}, Op{Do: "note", ID: "A", Text: "The lift is out of order"})
	tr = readTree(root)
	if s := tr.overview(nil, 1e6); strings.Contains(s, "singer") || !strings.Contains(s, "closed on Mondays") || !strings.Contains(s, "(1 new note not shown)") {
		t.Error("three notes in a day, and nobody hears of the first:", s)
	}
}

// Whoever comes next has to know what the last one at this part died of, or it dies of the same.
func TestDiedAtIt(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "codex/22222222", Op{Do: "add", ID: "w", Name: "Wedding speeches"}, Op{Do: "add", In: "w", Name: "The toast", State: "doing"}, Op{Do: "add", In: "w", Name: "The poem", State: "doing"})
	at := time.Now().Add(-2 * hangs)
	for id, row := range map[string]string{
		"A1": `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"x","error":{"message":"Audio input is not supported"}}}`,
		"A2": `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Six lines so far."}]}}`,
	} {
		rec := cxSample(t, cxTyped("Listen to the old one first"), row)
		change("codex", "9-4444444"+id, func(s *State) { s.Root, s.Record, s.Nodes, s.Active, s.Acted = st.root, rec, []string{id}, at, at })
	}
	s := st.call("start", Call{}).Tell
	if !strings.Contains(s, "A1 The toast [doing] <- codex/444444A1, 20 min ago, its last turn ended with an error: Audio input is not supported\n") || !strings.Contains(s, "A2 The poem [doing] <- codex/444444A2, 20 min ago") || strings.Count(s, "an error") != 1 {
		t.Error("nobody tells the next one:", s)
	}
}

// Work that somebody left lying three months ago looks like work of today.
func TestLeftLying(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", ID: "g", Name: "Garden"}, Op{Do: "add", In: "g", Name: "Pond", State: "doing"}, Op{Do: "add", In: "g", Name: "Fence", State: "doing"}, Op{Do: "add", In: "g", Name: "Shed", State: "works"})
	long := time.Now().Add(-90 * 24 * time.Hour)
	for _, id := range []string{"A1", "A3"} {
		os.Chtimes(filepath.Join(treeDir(root), id+".md"), long, long)
	}
	s := readTree(root).overview(nil, 1e6)
	for _, want := range []string{"A1 Pond [doing, untouched for 90 days]\n", "A2 Fence [doing]\n", "A3 Shed [works]\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in %s", want, s)
		}
	}
	edit(t, root, "claude/11111111", Op{Do: "change", ID: "A1", Name: "Pond with fish [doing, untouched for 90 days]"})
	if n := readTree(root)["A1"].Name; n != "Pond with fish" {
		t.Errorf("a model has copied the state into the name: %q", n)
	}
}

// They have taken the file away to share the map, as it says in there.
func TestShared(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/11111111", Op{Do: "add", Name: "Garden"})
	mark := filepath.Join(root, ".agent-hub", ".gitignore")
	if !exists(mark) {
		t.Fatal("it goes into git, and nobody has decided that")
	}
	os.Remove(mark)
	os.Remove(projectsFile()) // and on another computer
	if edit(t, root, "claude/11111111", Op{Do: "note", ID: "A", Text: "Dry soil"}); exists(mark) || len(projects()) != 1 {
		t.Error("it is out of git again, or the page does not list it:", exists(mark), projects())
	}
}

// cloned makes of a folder what git makes of it when it clones a repository.
func cloned(t *testing.T, dir, from string) string {
	t.Helper()
	config := "[core]\n\tbare = false\n"
	if from != "" {
		config += "[remote \"printer\"]\n\turl = https://example.org/printer/proofs.git\n[remote \"origin\"]\n\turl = " + from +
			"\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n\tpushurl = ssh://git@example.org/printer/proofs.git\n[branch \"main\"]\n\tremote = origin\n"
	}
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Two people write one cookbook, each in a clone of their own. However the address is written, it is one book with one map.
// What was cloned from somewhere else is another book, and so is what was cloned from nowhere.
func TestClones(t *testing.T) {
	book, shelf := "https://example.org/lena/cookbook.git", filepath.Join(t.TempDir(), "C# and more", "cookbook.git")
	for _, c := range []struct {
		ours, theirs string
		same         bool
	}{
		{book, "https://example.org/lena/cookbook", true},
		{book, "https://tom@example.org/lena/cookbook/", true},
		{book, "https://tom:4pies@home^2@example.org:8443/lena/cookbook.git", true},
		{book, "git@example.org:lena/cookbook.git", true},
		{book, "example.org:/lena/cookbook", true},
		{"git@example.org:lena/cookbook.git", "ssh://git@Example.org:2222/Lena/Cookbook.git", true},
		{`"` + strings.ReplaceAll(shelf, `\`, `\\`) + `"`, `"` + filepath.ToSlash(shelf) + `"`, true}, // git doubles a backslash
		{book, "https://example.org/tom/cookbook.git", false},                                         // a fork
		{book, "https://example.net/lena/cookbook.git", false},
		{book, "https://example.org/lena/cookbook-for-two.git", false},
		{"git@example.org:2031/cookbook.git", "git@example.org:2032/cookbook.git", false}, // two years, no ports
		{"D:/books/cookbook.git", "E:/books/cookbook.git", false},
		{"../cookbook.git", "../cookbook.git", false}, // what lies beside the one does not lie beside the other
		{"", "", false},
	} {
		ours, theirs := cloned(t, project(t), c.ours), cloned(t, t.TempDir(), c.theirs)
		edit(t, ours, "claude/11111111", Op{Do: "add", Name: "Cookbook"})
		want := map[bool]string{true: ours, false: theirs}[c.same]
		if got := projectRoot(filepath.Join(theirs, "soups")); got != want {
			t.Errorf("%s and %s: got %s, want %s", c.ours, c.theirs, got, want)
		}
	}
}

// The clone can lie inside the project, beside the photographs. And where each clone has a map, none is lost.
func TestWhichCloneHasTheMap(t *testing.T) {
	const book, knives = "git@example.org:lena/cookbook.git", "https://example.org/tom/knives.git"
	add := func(root, name string) { edit(t, root, "claude/11111111", Op{Do: "add", Name: name}) }
	is := func(what, dir, want string) {
		t.Helper()
		if got := projectRoot(dir); got != want {
			t.Errorf("%s: got %s, want %s", what, got, want)
		}
	}
	around := project(t)
	text := cloned(t, filepath.Join(around, "text"), book)
	add(around, "Cookbook with photographs")
	kitchen := cloned(t, t.TempDir(), "https://example.org/tom/kitchen.git")
	cloned(t, filepath.Join(kitchen, "knives"), knives)
	add(kitchen, "Kitchen")

	is("the map lies around the other clone", cloned(t, t.TempDir(), book), around)
	other := cloned(t, t.TempDir(), knives)
	is("what a repository has in it is only something it uses", other, other)

	third := cloned(t, t.TempDir(), book)
	os.Mkdir(filepath.Join(third, ".agent-hub"), 0o755) // they want this one apart
	is("apart", third, third)
	add(third, "Cookbook, the short one")
	is("each keeps what it has", text, around)
	is("each keeps what it has", third, third)
	os.Rename(filepath.Join(third, ".agent-hub"), filepath.Join(t.TempDir(), "put away"))
	is("one was put away", third, around)
}

// A session in each of two clones, while the clinic moves. What was settled in the one, and who is at it, is there for the other,
// also when it began before there was a map. The password in its address stays where it is.
func TestSessionsInTwoClones(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	t.Setenv("CODEX_THREAD_ID", "")
	const secret, settled = "Wa1tingR00m", "the blue chairs stay"
	ours := cloned(t, t.TempDir(), "git@example.org:clinic/move.git")
	cloned(t, st.root, "https://lena:"+secret+"@example.org/clinic/move")
	read := st.call("start", Call{}).Tell
	edit(t, ours, "codex/11111111", Op{Do: "add", ID: "x", Name: "The move"}, Op{Do: "add", In: "x", Name: "The waiting room", State: "doing", Now: settled})
	change("codex", "00000000-chairman", func(s *State) { s.Root, s.Active, s.Nodes = ours, time.Now(), []string{"A1"} })
	st.call("news", Call{User: true, Text: "We have to open by March, lease first."})
	first := st.write("chairs.md").Deny
	if in := st.asked.Load().(string); !strings.Contains(in, settled) || !strings.Contains(first, settled) || !samePath(st.state().Root, ours) {
		t.Errorf("it began before there was a map, and nobody tells it:\n%s\n%s", section(in, "map"), first)
	}
	st.call("batch", Call{})
	if again := st.write("chairs.md").Deny; again != "" {
		t.Error("its own folder counts as another project:", again)
	}
	next := st.call("start", Call{}).Tell
	if !strings.Contains(next, settled+" <- codex/chairman") {
		t.Error("what the other clone knows, and who is at it:", next)
	}
	if err := run(st.root, "note", []string{"A1", "the tall lady wants the green ones back"}); err != nil {
		t.Fatal(err)
	}
	if s := readState(statePath("codex", "00000000-chairman")); len(s.News) != 1 || len(readTree(st.root)) > 0 {
		t.Error("the note does not get across:", s.News, readTree(st.root))
	}
	for _, dir := range []string{os.Getenv("AGENT_HUB_HOME"), ours} {
		filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), secret) {
				t.Error("the password is in", p)
			}
			return nil
		})
	}
	if strings.Contains(read+first+next+st.asked.Load().(string), secret) {
		t.Error("the password was handed on")
	}
}

func TestIDs(t *testing.T) {
	tr := Tree{"A": {ID: "A"}, "A1": {ID: "A1", Under: "A"}}
	for parent, want := range map[string]string{"": "B", "A": "A2", "A1": "A1a"} {
		if got := tr.next(parent); got != want {
			t.Errorf("next under %q is %s, want %s", parent, got, want)
		}
	}
	for i := range 26 {
		tr[string(rune('A'+i))] = &Node{}
	}
	if got := tr.next(""); got != "AA" {
		t.Error(got)
	}
	if idLess("A9", "A10") >= 0 || idLess("Z", "AA") >= 0 {
		t.Error("9 comes before 10, Z before AA")
	}
}

// The program keeps its own files in ~/.agent-hub. That does not make the home folder a project.
func TestHomeIsNoProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	os.MkdirAll(filepath.Join(home, ".agent-hub", "live"), 0o755)
	os.MkdirAll(filepath.Join(home, ".git"), 0o755)
	letters := filepath.Join(home, "papers", "letters")
	os.MkdirAll(letters, 0o755)
	if canHost(filepath.Join(home, "app", "scratch-workspaces", "x1", "scratch-1")) || !canHost(filepath.Join(home, "scratch")) {
		t.Error("a folder that goes with its session gets a tree, or one that stays gets none")
	}
	if r := projectRoot(letters); r != "" {
		t.Errorf("took %s for a project", r)
	}
	os.MkdirAll(filepath.Join(home, "papers", ".agent-hub"), 0o755)
	if r := projectRoot(letters); r != filepath.Join(home, "papers") {
		t.Errorf("got %q", r)
	}
}
