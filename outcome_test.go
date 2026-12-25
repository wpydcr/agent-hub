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

// What the host's own check refuses is not the user's no, and its words say how they get asked. A hook's
// refusal, and what has been tried again since, are not that.
func TestBarred(t *testing.T) {
	const how = "If you do other work first, repeat this call once after it, as your last, or the user won't be asked."
	var lines []string
	add := func(v any) { b, _ := json.Marshal(v); lines = append(lines, string(b)) }
	add(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Fix the oven's timer and switch it on for me"}})
	step := func(cmd, kind, out string) {
		id := fmt.Sprint(len(lines))
		add(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "name": "Bash", "id": id, "input": cxObject{"command": cmd}}}}})
		add(cxObject{"type": "user", "toolDenialKind": kind, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": out, "is_error": kind != ""}}}})
	}
	text := func() string {
		evs, _, err := readClaude(cxSample(t, lines...), 0)
		if err != nil {
			t.Fatal(err)
		}
		return Material{Events: evs}.text(atStop)
	}
	step("oven --on", "automode-blocked", "Permission for this action was denied by the classifier. Reason: [Heat]. "+strings.Repeat("Go on with the rest. ", 40)+how)
	step("timer --test", "", "rings after 40 minutes")
	step("timer --label", "permission-rule", "PreToolUse:Bash hook error: read this first")
	s := text()
	_, s, _ = strings.Cut(s, "own checks refused")
	if s, _, _ = strings.Cut(s, "\n# "); !strings.Contains(s, "oven --on (2 actions after it)") || !strings.Contains(s, "[Heat]") || !strings.Contains(s, how) || strings.Contains(s, "hook error") {
		t.Error("the outsider takes it for the user's no:", s)
	}
	step("oven --on", "", "180 degrees")
	if s := text(); strings.Contains(s, "own checks refused") {
		t.Error("they have let it through since:", s)
	}
}

// Much of what sessions do goes through neither a shell nor a file: they send mail, fill in pages, publish.
// The outsider has to see whom it went to and what came of it, and must not take a letter to a customer for
// one to another session.
func TestOtherTools(t *testing.T) {
	var lines []string
	add := func(v any) { b, _ := json.Marshal(v); lines = append(lines, string(b)) }
	add(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Invite the choirs, one letter each"}})
	step := func(tool string, in cxObject, out string) {
		id := fmt.Sprint(len(lines))
		add(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "name": tool, "id": id, "input": in}}}})
		add(cxObject{"type": "user", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": out}}}})
	}
	letter := strings.Repeat("Dear singers, we would love to have you in May. ", 12)
	for _, to := range []string{"north@choir.example", "south@choir.example"} {
		step("mcp__0a1b2c3d__send_message", cxObject{"body": letter, "subject": "A concert in May", "to": to, "cc": nil}, "sent to "+to)
	}
	step("mcp__0a1b2c3d__search_threads", cxObject{"query": "choir"}, "2 threads")
	step("mcp__app_session_mgmt__send_message", cxObject{"session_id": "s7", "message": "Book the hall"}, "delivered")
	evs, _, err := readClaude(cxSample(t, lines...), 0)
	if err != nil {
		t.Fatal(err)
	}
	s := Material{Events: evs}.text(atStop)
	for _, want := range []string{"send_message ×2", "send_message to: north@choir.example; subject: A concert in May; body: Dear singers", "sent to south@choir.example", "1 dispatch (Book the hall)"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in what the outsider sees:\n%s", want, s)
		}
	}
	if strings.Contains(s, "search_threads") {
		t.Error("looking something up counts as doing something")
	}
}

// The dialog lets them add a line of their own to the option they pick.
func TestRemarkOnAnAnswer(t *testing.T) {
	ask := cxObject{"questions": []any{cxObject{"question": "Which hall?", "options": []any{cxObject{"label": "The church"}, cxObject{"label": "The school"}}}}, "answers": cxObject{"Which hall?": "The church"}}
	row := func() []Event {
		b, _ := json.Marshal(cxObject{"type": "user", "toolUseResult": ask, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "q", "content": "answered"}}}})
		evs, _, _ := readClaude(cxSample(t, string(b)), 0)
		return evs
	}
	if _, l := words(row()); len(l) != 1 || !strings.Contains(l[0], "picked an option the session wrote: The church") {
		t.Fatal(l)
	}
	ask["annotations"] = cxObject{"Which hall?": cxObject{"notes": "but only if it is heated"}}
	if _, l := words(row()); len(l) != 1 || !strings.Contains(l[0], "but only if it is heated") || !strings.Contains(l[0], "The church") {
		t.Error("what they wrote beside the option is lost:", l)
	}
}
