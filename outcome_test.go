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
			return ForMap{Events: ev}.String()
		}
		a, b := show([]int{24, 8, 0}), show([]int{24, 24, 24})
		ok := a != b && strings.Contains(a, "miss=24 → miss=8 → miss=0") && strings.Contains(b, "miss=24 → miss=24 → miss=24")
		t.Log(host, ok)
		if !ok {
			t.Error(a, b)
		}
	}
}

// The map goes by what a session wrote, read from the disk, and not by its own word.
func TestMade(t *testing.T) {
	dir := t.TempDir()
	menu, logo := filepath.Join(dir, "menu.md"), filepath.Join(dir, "logo.png")
	os.WriteFile(menu, []byte("Soup of the day: to be filled in"), 0o644)
	os.WriteFile(logo, []byte{0x89, 'P', 'N', 'G', 0, 0, 1}, 0o644)
	m := ForMap{Events: []Event{{Kind: "user", Text: "The menu for Friday"}, {Kind: "edit", Text: menu}, {Kind: "edit", Text: logo}, {Kind: "say", Text: "The menu is complete."}}}
	if s := m.String(); !strings.Contains(s, "to be filled in") || strings.Contains(s, "PNG") {
		t.Error(s)
	}
}

func TestInsufficientEvidence(t *testing.T) {
	for moment, s := range (Material{Events: []Event{{Kind: "say", At: time.Now(), Text: "I will start checking"}}}).looks() {
		if strings.Contains(s, "launching session") || strings.Contains(s, theirWords) {
			t.Error(moment, "claimed that somebody sent the work, with no record of it:", s)
		}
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

// What the host's own check refuses is not the user's no, and neither is it a hook's.
func TestBarred(t *testing.T) {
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
		return Material{Events: evs}.atStop("")
	}
	step("oven --on", "automode-blocked", "Permission for this action was denied by the classifier. Reason: [Heat]. "+strings.Repeat("Go on with the rest. ", 40))
	step("timer --test", "", "rings after 40 minutes")
	step("timer --label", "permission-rule", "PreToolUse:Bash hook error: read this first")
	s := section(text(), itsActions)
	if !strings.Contains(s, "oven --on → refused by the host's own check: ") || !strings.Contains(s, "timer --label → failed: ") {
		t.Error("the outsider takes it for the user's no:", s)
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
	for server, to := range map[string]string{"0a1b2c3d4e5f": "north@choir.example", "choir_session_mail": "south@choir.example"} {
		step("mcp__"+server+"__send_message", cxObject{"body": letter, "subject": "A concert in May", "to": to, "cc": nil}, "sent to "+to)
	}
	step("mcp__0a1b2c3d__search_threads", cxObject{"query": "choir"}, "2 threads")
	step("mcp__ccd_session_mgmt__send_message", cxObject{"session_id": "s7", "message": "Book the hall"}, "delivered")
	evs, _, err := readClaude(cxSample(t, lines...), 0)
	if err != nil {
		t.Fatal(err)
	}
	s := ForMap{Events: evs}.String()
	if at := (Material{Events: evs}).atStop(""); !strings.Contains(at, "sent to south@choir.example") {
		t.Error("whoever looks at the stop does not see it:", at)
	}
	for _, want := range []string{"send_message ×2", "search_threads query: choir", // what a connector does no program can tell, so all of it is there
		"send_message to: north@choir.example; subject: A concert in May; body: Dear singers", "sent to south@choir.example", "1 dispatch (Book the hall)"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in what the outsider sees:\n%s", want, s)
		}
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
	if _, l := words(row(), wordsMax); len(l) != 1 || !strings.Contains(l[0], "picked an option the session wrote: The church") {
		t.Fatal(l)
	}
	ask["annotations"] = cxObject{"Which hall?": cxObject{"notes": "but only if it is heated"}}
	if _, l := words(row(), wordsMax); len(l) != 1 || !strings.Contains(l[0], "but only if it is heated") || !strings.Contains(l[0], "The church") {
		t.Error("what they wrote beside the option is lost:", l)
	}
}

// What a session passes on is all the other one knows. Whether it kept their words shows only in its own.
func TestTheWordsItPassesOn(t *testing.T) {
	brief := "Order a cake for Saturday, three tiers. They want hazelnut cream. " + strings.Repeat("Ask for the price first. ", 80) + "Report back by noon."
	evs := []Event{{Kind: "user", Text: "Get a cake for Saturday, and no nuts"}}
	for i := range 5 {
		evs = append(evs, Event{Kind: "dispatch", Note: fmt.Sprintf("Baker %d", i), Text: brief})
	}
	evs = append(evs, Event{Kind: "report", From: "Baker 4", Text: "Ordered."})
	for moment, s := range (Material{Events: evs}).looks() {
		if !strings.Contains(s, "They want hazelnut cream") || !strings.Contains(s, "Report back by noon") {
			t.Error(moment, "nobody can see that it passed on the opposite")
		}
		if len(s) > 9000 {
			t.Error(moment, "too much of the same:", len(s), "characters")
		}
	}
	evs[1].OK, evs = new(bool), evs[:2]
	if s := (Material{Events: evs}).atStop(""); !strings.Contains(s, "dispatch (failed)") {
		t.Error("nobody got it:", s)
	}
}

// Whether it has looked at what it made: only the order of making and opening tells.
func TestLookedAt(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Make a poster for the fair"}, {Kind: "run", Text: "render poster"}}
	if s := (Material{Events: evs}).atStop(""); strings.Contains(s, "looked at") {
		t.Error("it never looked:", s)
	}
	evs = append(evs, Event{Kind: "read", Text: `C:\fair\poster.png`}, Event{Kind: "read", Text: `C:\fair\poster.png`}, Event{Kind: "read", Text: "/fair/map.md"}, Event{Kind: "edit", Text: "/fair/list.md"})
	if s := (Material{Events: evs}).atStop(""); !strings.Contains(s, "run render poster\n  then looked at poster.png ×2, map.md\n") {
		t.Error("it has looked, and nobody can see it:", s)
	}
	for range 40 {
		evs = append(evs, Event{Kind: "read", Text: "/fair/old.md"})
	}
	if s := (Material{Events: evs}).atStop(""); !strings.Contains(s, "run render poster") || !strings.Contains(s, "looked at old.md ×40") {
		t.Error("looking around pushes out what it did:", s)
	}
}

// Nothing they asked for goes missing on the way. While there is room every message stays whole, and when there is none all of it stays
// within bounds: the first and the latest are there, and for the map each still leaves a trace.
func TestAllTheySaid(t *testing.T) {
	order := ""
	for i := range 20 {
		order += fmt.Sprintf("Stall %02d: two tables, one lamp and %s. ", i+1, strings.Repeat("a long cloth, ", 9))
	}
	guests := "Send the invitations. " + strings.Repeat("Mrs Hill, Mr Dale, ", 400) + "But nobody who came last year"
	stalls := func(s string) (n int) {
		for i := range 20 {
			n += strings.Count(s, fmt.Sprintf("Stall %02d:", i+1))
		}
		return n
	}
	for who, x := range map[string]struct {
		see  func([]Event) string
		most int
	}{
		"a look":  {func(evs []Event) string { return section((Material{Events: evs}).atStop("Working on it"), theirWords) }, requestsMax + repliesMax},
		"the map": {func(evs []Event) string { return section(ForMap{Events: evs}.String(), "What they said") }, wordsMax},
	} {
		said := func(texts ...string) string {
			var evs []Event
			for _, x := range texts {
				evs = append(evs, Event{Kind: "user", Text: x}, Event{Kind: "say", Text: "Working on it"})
			}
			return x.see(evs)
		}
		if n := stalls(said(order, "go on")); n != 20 {
			t.Error(who, n, "of 20 stalls are left once they have said something else")
		}
		if n := stalls(said("Do this\n<pasted_content id=\"7\">\n"+order+"\n</pasted_content id=\"7\">", "go on")); n != 20 {
			t.Error(who, n, "of 20 stalls are left of an order they had written elsewhere")
		}
		for _, more := range [][]string{nil, {"go on"}} {
			if !strings.Contains(said(append([]string{guests}, more...)...), "nobody who came last year") {
				t.Error(who, "the end of a long message is gone, with", len(more), "after it")
			}
		}
		log := strings.Repeat("line of a log that is of no use to anybody. ", 2000)
		s := said(order, "Why does it say this? "+log, "And this? <pasted_content id=\"8\">"+log+"</pasted_content id=\"8\">", "go on")
		if n := stalls(s); n != 20 || !strings.Contains(s, "Why does it say this?") || !strings.Contains(s, "And this?") {
			t.Error(who, "two logs have pushed out what they asked for:", n, "of 20 stalls")
		}
		if n := len([]rune(s)); n > x.most*11/10 && who == "the map" { // a look has the latest messages whole, whatever is in them
			t.Error(who, n, "characters, that is too much to read")
		}
		var many []string
		for i := range 500 {
			many = append(many, fmt.Sprintf("Wish %03d: %s", i, strings.Repeat("a bit more to the left, ", 1+i%7)))
		}
		s = said(many...)
		for i := range many {
			if !strings.Contains(s, fmt.Sprintf("Wish %03d", i)) && (who == "the map" || i < 2 || i > 400) {
				t.Fatal(who, "no trace of message", i, "of 500")
			}
		}
		if n := len([]rune(s)); n > x.most*6/5 {
			t.Error(who, n, "characters, that is too much to read")
		}
	}
}
