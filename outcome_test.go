package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPairedOutcomes(t *testing.T) {
	for _, host := range []string{"Claude", "Codex"} {
		show := func(vals []int) string {
			lines := []string{}
			add := func(v any) { b, _ := json.Marshal(v); lines = append(lines, string(b)) }
			if host == "Claude" {
				add(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "bring every row back"}})
			} else {
				add(cxObject{"type": "response_item", "payload": cxObject{"type": "message", "role": "user", "content": []any{cxObject{"type": "input_text", "text": "bring every row back"}}, "internal_chat_message_metadata_passthrough": cxObject{"content_item_metadata": []any{cxObject{"provenance": cxObject{"type": "user"}}}}}})
			}
			for i, n := range vals {
				id := fmt.Sprint(i)
				val := fmt.Sprintf("miss=%d", n)
				if host == "Claude" {
					add(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "name": "Bash", "id": id, "input": cxObject{"command": "check"}}}}})
					add(cxObject{"type": "user", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": val}}}})
				} else {
					add(cxObject{"type": "response_item", "payload": cxObject{"type": "function_call", "name": "exec_command", "call_id": id, "arguments": `{"cmd":"check"}`}})
					add(cxObject{"type": "response_item", "payload": cxObject{"type": "function_call_output", "call_id": id, "output": val}})
				}
			}
			read := readCodex
			if host == "Claude" {
				read = readClaude
			}
			ev, _, err := read(cxSample(t, lines...), 0)
			if err != nil {
				t.Fatal(err)
			}
			return Material{Events: ev}.text(atTimer)
		}
		a, b := show([]int{24, 8, 0}), show([]int{24, 24, 24})
		ok := a != b && strings.Contains(a, "miss=24 → miss=8 → miss=0") && strings.Contains(b, "miss=24 → miss=24 → miss=24")
		t.Log(host, ok)
		if !ok {
			t.Error(a, b)
		}
	}
}

// A stopped session is judged by what it wrote, read from the disk, and not by its own word.
func TestMade(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "menu.md"), []byte("Soup of the day: to be filled in"), 0o644)
	os.WriteFile(filepath.Join(dir, "logo.png"), []byte{0x89, 'P', 'N', 'G', 0, 0, 1}, 0o644)
	m := Material{Dir: dir, Events: []Event{{Kind: "user", Text: "The menu for Friday"}, {Kind: "edit", Text: "menu.md"}, {Kind: "edit", Text: filepath.Join(dir, "logo.png")}, {Kind: "say", Text: "The menu is complete."}}}
	if s := m.text(atStop); !strings.Contains(s, "to be filled in") || strings.Contains(s, "PNG") {
		t.Error(s)
	}
	if s := m.text(atTimer); strings.Contains(s, "to be filled in") {
		t.Error("half a menu is no result yet")
	}
}

func TestDifferentNativeIds(t *testing.T) {
	read := func(p string, _ int64) ([]Event, int64, error) {
		if p == "old" {
			return nil, 0, nil
		}
		return []Event{{Kind: "user", Text: "go on", ID: "a"}, {Kind: "user", Text: "go on", ID: "b"}}, 0, nil
	}
	e, _, _ := readWhole(read, func(string, []Event) ([]string, string) { return []string{"old"}, "" }, "now")
	if len(e) != 2 {
		t.Errorf("the user said it twice, %d kept", len(e))
	}
}
func TestInsufficientEvidence(t *testing.T) {
	s := Material{Events: []Event{{Kind: "say", At: time.Now(), Text: "I will start checking"}}}.text(atTimer)
	if strings.Contains(s, "handed this session its work") {
		t.Error("claimed that somebody sent the work, with no record of it")
	}
}
func TestSeparateJobs(t *testing.T) {
	var e []Event
	for i := 1; i <= 3; i++ {
		e = append(e, Event{Kind: "run", Text: fmt.Sprintf("check chapter%d", i), Out: "ok"})
	}
	if len(repeats(e)) > 0 {
		t.Error("three chapters were counted as one command repeated")
	}
}
