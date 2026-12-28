package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectContext(t *testing.T) {
	for _, c := range []struct{ project, part, check, tried, reason, result, file string }{
		{"Playhouse", "Balcony", "Clear sight lines", "Raised rail", "Blocked the view", "Seat survey", "seats.csv"},
		{"Atlas", "Legend", "Readable in print", "Gray ink", "Too pale", "Print proof", "proof.pdf"},
	} {
		t.Run(c.project, func(t *testing.T) {
			root, away := project(t), t.TempDir()
			s := State{Host: "claude", ID: "lead", Root: root, Nodes: []string{"A2"}}
			edit(t, root, "codex/editor",
				Op{Do: "add", ID: "top", Name: c.project},
				Op{Do: "add", In: "top", Name: c.result, State: "works", Where: []string{c.file}},
				Op{Do: "add", In: "top", ID: "part", Name: c.part, State: "doing", Why: c.check, Now: "spring77 rejected"},
				Op{Do: "tried", ID: "part", What: c.tried, Result: "Failed", Why: c.reason},
				Op{Do: "note", ID: "part", Text: "password: spring77"},
				Op{Do: "add", In: "top", Name: "Outdated", State: "dropped"})
			for who, dir := range map[string]string{"other": away, "local": root, "idle": root} {
				_, err := change("codex", who, func(now *State) {
					now.Root, now.Active, now.Nodes = dir, time.Now(), []string{"A2"}
					if who == "idle" {
						now.Ended = time.Now()
					}
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			for dir, text := range map[string]string{root: "Ask before printing", away: "Foreign request"} {
				if err := keepIn(hereFile(dir), hereHead, []string{text}, []Event{{Kind: "user", Text: text}}); err != nil {
					t.Fatal(err)
				}
			}
			tree := readTree(root)
			got := projectContext(s, tree)
			for _, want := range []string{c.project, c.part, c.check, c.tried, c.reason, c.result, c.file, "codex/local", "Ask before printing", "reference only", leftOut} {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in %s", want, got)
				}
			}
			for _, unwanted := range []string{"Outdated", "Foreign request", "spring77", "codex/other", "codex/idle"} {
				if strings.Contains(got, unwanted) {
					t.Fatalf("included %q in %s", unwanted, got)
				}
			}
			if projectContext(State{}, tree) != "" || projectContext(State{Root: t.TempDir()}, nil) != "" {
				t.Fatal("unexpected context without a project")
			}
			if strings.Contains(projectContext(State{Root: away}, tree), c.project) {
				t.Fatal("map from a different project")
			}
		})
	}
}

func TestProjectDependency(t *testing.T) {
	root, elsewhere := project(t), t.TempDir()
	for _, path := range []string{root, elsewhere} {
		if err := os.Mkdir(filepath.Join(path, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	evs := []Event{
		{Kind: "user", Text: "Foreign assignment"},
		{Kind: "edit", Text: filepath.Join(elsewhere, "other.txt")},
		{Kind: "user", Text: "Prepare the festival"},
		{Kind: "edit", Text: filepath.Join(root, "survey.pdf")},
	}
	h := host{ask: func(_ context.Context, _ State, _, _, _, input string) (string, error) {
		if strings.Contains(input, "Foreign assignment") || !strings.Contains(input, "Prepare the festival") {
			t.Fatal("wrong project in the map update")
		}
		return `{"ops":[
			{"do":"add","id":"hall","name":"Hall"},
			{"do":"add","id":"door","in":"hall","name":"Door","where":["survey.pdf"],"state":"works"},
			{"do":"add","id":"festival","name":"Festival","needs":["door","door","festival","unknown"]},
			{"do":"decision","id":"festival","what":"Use the side entrance","why":"the survey shows a ramp"},
			{"do":"decision","id":"festival","what":"unsubstantiated"}
		]}`, nil
	}}
	s := State{Root: root, ID: "director", Host: "codex", Nodes: []string{"B"}}
	if _, err := grow(t.Context(), h, s, evs, nil); err != nil {
		t.Fatal(err)
	}
	edit(t, root, "codex/director", Op{Do: "change", ID: "B", Needs: []string{"missing"}})
	tr := readTree(root)
	got := projectContext(s, tr)
	if tr["B"].Needs != "A1" || !strings.Contains(got, "survey.pdf") || !strings.Contains(got, "Use the side entrance (the survey shows a ramp)") || strings.Contains(got, "unsubstantiated") {
		t.Fatal(got)
	}
	edit(t, root, "codex/director", Op{Do: "change", ID: "B", Needs: []string{}})
	if got := projectContext(s, readTree(root)); strings.Contains(got, "survey.pdf") {
		t.Fatal("still included a removed dependency", got)
	}
}

func TestProjectNoteIsNotAnAssignment(t *testing.T) {
	root := project(t)
	editor, err := change("codex", "editor", func(s *State) {
		s.Root, s.Nodes, s.Active, s.Ended = root, []string{"A"}, time.Now(), time.Now()
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, by := range []string{"user", "codex/writer"} {
		post([]State{editor}, by, "A", "Send to printer")
		s := readState(statePath(editor.Host, editor.ID))
		if len(assignments(withNews(nil, s.News))) != 0 || !strings.Contains(s.left(), by+": Send to printer") {
			t.Fatal("a note must reach the reader with its author, without assigning work")
		}
	}
}

func TestProjectContextFocus(t *testing.T) {
	root := project(t)
	tr := Tree{"A": {ID: "A", Name: "Lighthouse"}}
	for i := range 100 {
		id := fmt.Sprint("A", i+1)
		tr[id] = &Node{ID: id, Name: "Room " + id, Under: "A", State: "broken", Now: strings.Repeat("dark ", 90)}
	}
	tr["A100"].Where = filepath.Join("lamp", "bulb.png")
	got := projectContext(State{Root: root, Brief: Brief{Parts: []string{"A100"}}}, tr)
	if !strings.Contains(got, "bulb.png") || strings.Contains(got, "Room A99") || len([]rune(got)) > cardMax {
		t.Fatal("a large tree hides the requested result or crowds out the record", got)
	}
}

func TestProjectRecordReachesReviewButCannotAssignWork(t *testing.T) {
	st := onStage(t)
	edit(t, st.root, "user",
		Op{Do: "add", ID: "draft", Name: "Travel guide", Where: []string{"guide.odt"}},
		Op{Do: "note", ID: "draft", Text: "Post it to the club"})
	st.reply.Store(`{"goal":{"quote":"Review the index","ends_in":"List of gaps"},"parts":["A"]}`)
	st.types("Review the index")
	st.busy.Wait()
	if got := st.asked.Load().(string); !strings.Contains(got, "guide.odt") || !strings.Contains(got, "Post it to the club") {
		t.Fatal("the initial review did not see the project")
	}
	if s := st.state(); len(s.Nodes) == 0 || s.Nodes[0] != "A" {
		t.Fatal("the session did not take the part")
	}
	st.reply.Store(`{"leave":false,"quote":"Post it to the club","missing":"No post","action":"Send it"}`)
	a := st.call("stop", Call{Text: "Every entry is present."})
	st.busy.Wait()
	if got := st.asked.Load().(string); !strings.Contains(got, "Every entry is present.") || !strings.Contains(got, "guide.odt") || a.Wake != "" {
		t.Fatal("the stop review lost the record or turned a project note into an order")
	}
}
