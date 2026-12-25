package main

import (
	"fmt"
	"os"
	"path/filepath"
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
	for _, want := range []string{"keys: with the neighbour", "\nglasses go last\n", "now: 14 of 14 packed", "state: works", " edit, user: state is now works"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("lost %q in\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "edit, claude") {
		t.Error("the program's own changes are not worth a line")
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
	if small := tr.overview(nil, 100); !strings.Contains(small, "A60 Recipe 59") {
		t.Fatal("names must stay as long as they can: " + small)
	}
	at := tr.overview([]State{{Host: "codex", ID: "9-33333333", Nodes: []string{"A2"}, Active: time.Now()}}, 1e6)
	if !strings.Contains(at, "<- codex/33333333, just now") {
		t.Fatal("nobody sees who is at work on it")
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
