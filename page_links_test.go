package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPageDependsOn(t *testing.T) {
	root, other := project(t), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	edit(t, other, "claude/2", Op{Do: "add", Name: "The garden"}, Op{Do: "add", In: "A", Name: "Fence"}, Op{Do: "add", In: "A", Name: "Pond"}, Op{Do: "add", In: "A", Name: "Lawn"})
	edit(t, root, "claude/1", Op{Do: "add", Name: "Radio show"},
		Op{Do: "add", In: "A", Name: "Broadcast"},
		Op{Do: "add", In: "A", Name: "Studio", State: "works"},
		Op{Do: "add", In: "A2", Name: "Equipment", State: "works"},
		Op{Do: "add", In: "A2a", Name: "Microphone", State: "works", Where: []string{"sound check.wav"}},
		Op{Do: "add", In: "A", Name: "Guest"},
		Op{Do: "change", ID: "A1", Needs: []string{"A2a1", "A3"}},
		Op{Do: "decision", ID: "A1", What: "Record indoors", Why: "The wind distorts voices"})
	if err := os.Remove(filepath.Join(treeDir(root), "A3.md")); err != nil {
		t.Fatal(err)
	}
	words := see(t, root, `
(await until(() => document.querySelector('.card'))).click()
put('Now', 'Rehearsal')
;(await button('Save')).click()
await until(() => document.querySelector('aside .go').disabled)
document.body.append(document.querySelector('aside').innerText)
const mic = [...document.querySelectorAll('aside button')].find(b => b.textContent.includes('Microphone'))
if (mic) {
  mic.click()
  document.body.append(document.querySelector('.card.on b').innerText, ' ', document.querySelector('aside [data-k=Where]').value)
}
`, nil)
	for _, want := range []string{"Depends on", "A2a1 Microphone", "A3 (missing)", "decision,", "Record indoors (The wind distorts voices)", "Microphone sound check.wav"} {
		if !strings.Contains(words, want) {
			t.Errorf("missing %q in %s", want, words)
		}
	}
	if strings.Contains(words, "Lawn") {
		t.Error("followed a reference into another project")
	}
	if n := readTree(root)["A1"]; n.Now != "Rehearsal" || n.Needs != "A2a1 A3" || n.Log[0].Kind != "decision" {
		t.Errorf("lost information while saving: %s", n)
	}
}

func TestPageNodeSessions(t *testing.T) {
	root, other := project(t), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	edit(t, root, "claude/1", Op{Do: "add", Name: "Repair the roof"})
	for _, id := range []string{"main", "helper", "away", "done", "cut", "unbound"} {
		change("claude", id, func(s *State) {
			s.Root, s.Nodes, s.Active = root, []string{"A"}, time.Now()
			switch id {
			case "helper":
				s.Up, s.Boss = "main.jsonl", "main"
			case "main": // they went on in a copy
				s.Up = "before.jsonl"
			case "away":
				s.Root = other
			case "done":
				s.Ended = s.Active
			case "cut":
				s.Cut, s.Waits, s.Ended = true, true, s.Active
			case "unbound":
				s.Nodes = nil
			}
		})
	}
	change("codex", "tiles", func(s *State) {
		s.Root, s.Nodes, s.Active = root, []string{"A"}, time.Now()
		s.Record = cxSample(t, `{"type":"session_meta","payload":{"thread_source":"agent_created_thread"}}`)
	})
	words := see(t, root, `
(await until(() => document.querySelector('.card'))).click()
document.body.textContent = document.querySelector('aside').innerText
`, nil)
	if !strings.Contains(words, "Main session · claude/main") || !strings.Contains(words, "Child session · claude/helper") || !strings.Contains(words, "Child session · codex/tiles") || strings.Count(words, "session ·") != 3 {
		t.Error(words)
	}
}
