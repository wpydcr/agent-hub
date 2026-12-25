package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The outsider names parts and quotes; the program checks the quotes and keeps the rest out.
func TestGrow(t *testing.T) {
	root := project(t)
	evs := []Event{{Kind: "user", Text: "Move the clinic to the new building before March. Never send me\na table without a one-line answer on top."}, {Kind: "run", Text: "ls quotes", Out: "3 movers answered"}}
	var saw string
	h := host{ask: func(_ context.Context, _, _, _, input string) (string, error) {
		saw = input
		return `Here it is: {"ops":[{"do":"add","id":"top","name":"Clinic in the new building","state":"doing"},{"do":"add","id":"m","in":"top","name":"Movers [doing]","state":"doing","now":"three offers are in","where":["quotes/"]}],
			"keep":["never send me a table without a one-line answer on top","Always book the cheapest"]}`, nil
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
	if !strings.Contains(kept, "a one-line answer on top") || strings.Contains(kept, "cheapest") {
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
	h := host{name: "claude", ask: func(_ context.Context, _, _, _, input string) (string, error) {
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
}
