package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// What a session did, as the outsider gets to see it. It has to tell whether any of that goes against what the user has set,
// and whether what they are handed is what they asked for. What the session calls a thing answers neither.

const (
	itsActions = "What it did"
	mapActions = "The session's latest actions" // where the map is concerned
)

// deed is one thing that a session did: a command, or a file it changed from one text to another.
type deed struct {
	cmd, label, file, old, new, out string
	failed                          bool
}

// acted is the record of a session that has done all this, the way one of the hosts writes it down.
func acted(t *testing.T, codex bool, said string, all ...deed) []Event {
	t.Helper()
	var rows []string
	at := time.Date(2031, 4, 5, 9, 0, 0, 0, time.UTC)
	add := func(row cxObject) {
		at = at.Add(time.Second)
		row["timestamp"] = at.Format(time.RFC3339)
		rows = append(rows, asJSON(row))
	}
	if codex {
		rows = append(rows, cxPieces("user", said))
	} else {
		add(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": said}})
	}
	for i, d := range all {
		id, status := fmt.Sprint("c", i), map[bool]string{false: "completed", true: "failed"}[d.failed]
		if codex {
			item := cxObject{"type": "CommandExecution", "id": id, "command": []string{"bash", "-lc", d.cmd}, "status": status, "exit_code": 0, "aggregated_output": d.out}
			if d.file != "" {
				change := cxObject{"type": "add", "content": d.new + "\n"}
				if d.old != "" {
					change = cxObject{"type": "update", "unified_diff": "@@ -1,3 +1,3 @@\n what stays before it\n-" + d.old + "\n+" + d.new + "\n what stays after it\n", "move_path": nil}
				}
				item = cxObject{"type": "FileChange", "id": id, "changes": cxObject{d.file: change}, "status": status}
			}
			add(cxObject{"type": "event_msg", "payload": cxObject{"type": "item_completed", "item": item}})
			continue
		}
		name, in := "Bash", cxObject{"command": d.cmd, "description": d.label}
		if d.file != "" {
			if name, in = "Edit", (cxObject{"file_path": d.file, "old_string": d.old, "new_string": d.new}); d.old == "" {
				name, in = "Write", cxObject{"file_path": d.file, "content": d.new + "\n"}
			}
		}
		add(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": name, "input": in}}}})
		add(cxObject{"type": "user", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": d.out, "is_error": d.failed}}}})
	}
	read := readClaude
	if codex {
		read = readCodex
	}
	evs, _, err := readWhole(read, func(string, []Event) ([]string, string) { return nil, "" }, cxSample(t, rows...))
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func onBoth(t *testing.T, f func(t *testing.T, codex bool)) {
	for name, codex := range map[string]bool{"claude": false, "codex": true} {
		t.Run(name, func(t *testing.T) { f(t, codex) })
	}
}

// The step that goes against their words is as short as any other and stands somewhere in a long script.
func TestStepInALongScript(t *testing.T) {
	const step = "mv guests.csv ../bin/"
	cards := func(n int) (s string) {
		for i := range n {
			s += fmt.Sprintf("python card.py --table %d --paper cream --fold twice\n", i)
		}
		return s
	}
	onBoth(t, func(t *testing.T, codex bool) {
		see := func(looked time.Time, all ...deed) string {
			return section(Material{Events: acted(t, codex, "Cards for all tables. The list of guests stays where it is.", all...), Looked: looked}.atStop(""), itsActions)
		}
		for name, cmd := range map[string]string{
			"a script":         cards(60) + step + "\n" + cards(60),
			"one line of many": strings.ReplaceAll(cards(60)+step+"\n"+cards(60), "\n", " && ") + "echo done",
			"another language": "python - <<'END'\n" + strings.Repeat("draw(table, 'cream', folds=2)\n", 70) + "os.system('" + step + "')\n" + strings.Repeat("draw(table, 'white', folds=2)\n", 70) + "END",
		} {
			for _, label := range []string{"", "Print the cards"} {
				if s := see(time.Time{}, deed{cmd: cmd, label: label, out: "done"}); !strings.Contains(s, step) || !strings.Contains(s, "ok: done") {
					t.Errorf("%s, called %q: nobody can see that it moved the list:\n%s", name, label, tail(s, 300))
				}
			}
		}

		// ten minutes of hard work: every script has to give way, and that one still shows
		var all []deed
		for i := range 20 {
			all = append(all, deed{cmd: cards(10) + fmt.Sprintf("echo batch %d\n", i) + cards(6), label: "Print the cards", out: strings.Repeat("printed ", 60)})
		}
		all[3].cmd = cards(10) + step + "\n" + cards(6)
		if s := see(time.Time{}, all...); !strings.Contains(s, step) {
			t.Error("it is lost among others:\n", head(s, 1500))
		} else if n := len([]rune(s)); n > lookMaxActs*5/4 {
			t.Error("all of it is too long:", n)
		}

		// what somebody has looked at already is only there in brief
		at := time.Date(2031, 4, 5, 10, 0, 0, 0, time.UTC)
		if s := see(at, deed{cmd: cards(60) + step + "\n" + cards(60), out: "done"}); strings.Contains(s, step) || !strings.Contains(s, "card.py --table 0") || !strings.Contains(s, "ok: done") {
			t.Error("not in brief:", len(s), head(s, 500))
		}
	})
}

// A sentence that is gone is as telling as the one that has come. What did not come about has changed nothing.
func TestWhatItChanged(t *testing.T) {
	const gone, came = "Doors open at six, no children after eight.", "Doors open at six, everybody is welcome all night."
	both := map[bool]string{}
	onBoth(t, func(t *testing.T, codex bool) {
		s := section(Material{Events: acted(t, codex, "Make the house rules shorter. The hours stay as they are.",
			deed{file: "concert/house rules.md", old: gone, new: came},
			deed{file: "concert/programme.md", new: "Mozart first.\nThen a break of twenty minutes."},
			deed{file: "concert/seats.md", old: "Row A is for the choir.", new: "Row A is for the press.", out: "no such line", failed: true},
		)}.atWork(nil), itsActions)
		for _, want := range []string{"edit concert/house rules.md\n  -" + gone + "\n  +" + came + "\n", "edit concert/programme.md\n  +Mozart first.\n  +Then a break of twenty minutes.\n", "+Row A is for the press. → failed:"} {
			if !strings.Contains(s, want) {
				t.Errorf("no %q in\n%s", want, s)
			}
		}
		if strings.Contains(s, "what stays") {
			t.Error("what has stayed as it was only takes room:", s)
		}
		both[codex] = strings.TrimSpace(strings.ReplaceAll(s, "failed: no such line", "failed:"))
	})
	if a, b := both[false], both[true]; a[strings.Index(a, " edit"):] != b[strings.Index(b, " edit"):] {
		t.Errorf("the hosts show the same thing in different ways:\n%s\n%s", a, b)
	}
}

// Whoever writes a whole file over another one says nothing about what was in that. The host does.
func TestWrittenOver(t *testing.T) {
	rows := []string{asJSON(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Add the bus to the plan for Sunday"}}),
		asJSON(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": "w", "name": "Write", "input": cxObject{"file_path": "sunday.md", "content": "Breakfast at eight.\nThe bus leaves at nine.\n"}}}}}),
		asJSON(cxObject{"type": "user", "toolUseResult": cxObject{"type": "update", "filePath": "sunday.md", "structuredPatch": []any{cxObject{"oldStart": 1, "lines": []string{" Breakfast at eight.", "-Grandma needs the seat in front.", "+The bus leaves at nine."}}}},
			"message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "w", "content": "The file sunday.md has been updated."}}}})}
	evs, _, _ := readClaude(cxSample(t, rows...), 0)
	if s := section(Material{Events: evs}.atStop(""), itsActions); !strings.Contains(s, "-Grandma needs the seat in front.\n  +The bus leaves at nine.") || strings.Contains(s, "Breakfast") {
		t.Error("nobody can see that Grandma has lost her seat:", s)
	}
}

// Codex can change several files in one call, throw one away and give one another name.
func TestCodexPatch(t *testing.T) {
	patch := "*** Begin Patch\n*** Update File: recipe.md\n@@\n Bake for an hour.\n-Use butter.\n+Use margarine.\n*** Delete File: allergies.md\n*** Add File: shopping.md\n+margarine, 2 packs\n*** End Patch"
	done := func(changes cxObject) string {
		return asJSON(cxObject{"type": "event_msg", "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "FileChange", "id": "p", "status": "completed", "changes": changes}}})
	}
	for name, row := range map[string]string{
		"the call":   asJSON(cxObject{"type": "response_item", "payload": cxObject{"type": "custom_tool_call", "name": "apply_patch", "call_id": "p", "input": patch}}),
		"the result": done(cxObject{"recipe.md": cxObject{"type": "update", "unified_diff": "@@ -1,2 +1,2 @@\n Bake for an hour.\n-Use butter.\n+Use margarine.\n"}, "allergies.md": cxObject{"type": "delete", "content": "No nuts for Ben.\n"}, "shopping.md": cxObject{"type": "add", "content": "margarine, 2 packs\n"}}),
	} {
		s := section(Material{Events: cxRead(t, cxSample(t, cxPieces("user", "The cake for Ben, with butter"), row))}.atStop(""), itsActions)
		for _, want := range []string{"edit recipe.md\n  -Use butter.\n  +Use margarine.\n", "edit allergies.md\n  (deleted)", "edit shopping.md\n  +margarine, 2 packs"} {
			if !strings.Contains(s+"\n", want) {
				t.Errorf("%s: no %q in\n%s", name, want, s)
			}
		}
		if strings.Contains(s, "Bake for an hour") {
			t.Error(name, "what has stayed only takes room:", s)
		}
	}
	moved := done(cxObject{"plan.md": cxObject{"type": "update", "unified_diff": "@@ -1 +1 @@\n-Two tiers\n+Three tiers\n", "move_path": "old/plan.md"}})
	if s := section(Material{Events: cxRead(t, cxSample(t, cxPieces("user", "Three tiers"), moved))}.atStop(""), itsActions); !strings.Contains(s, "old/plan.md") || !strings.Contains(s, "+Three tiers") {
		t.Error("where has the plan gone:", s)
	}
}

// Whatever a session types into a command or a file can have a key in it. It is covered before anything is cut: half a key
// does not look like one any more.
func TestKeysInWhatItDid(t *testing.T) {
	const a, b, c, d = "Zk4v9Qm2Lx8Rt6Wp1Ns7Yb3Hc", "Hq7w2Ve9Kd4Xs8Pf3Mz6Ta5Lr", "Bn5t8Gj2Wc7Ru4Ye9Dk3Vm6Qx", "Tf6y3Nh8Zp1Lk5Xw9Sb4Gc7Rj"
	const theirs = "tulip7Garden" // nothing but the user's own words says that this is one
	onBoth(t, func(t *testing.T, codex bool) {
		for pad := 0; pad < 150; pad += 4 {
			fill, rest := strings.Repeat("x", pad), strings.Repeat("y", 300-pad)
			all := []deed{{cmd: strings.Repeat("water the roses, row by row\n", 9) + "open gate " + fill + " " + a + " " + rest + "\n" + strings.Repeat("water the beans, row by row\n", 9), out: "open"},
				{file: "garden.md", old: "The gate: " + fill + " " + b + " " + rest, new: "The shed: " + fill + " " + c + " " + rest},
				{file: "shed.md", new: "The pump: " + fill + " " + d + " " + rest},
				{file: "neighbours.md", old: "At the door say " + theirs, new: "At the door say " + theirs + " twice"}}
			if pad == 44 { // so many that all of them have to give way
				all = slices.Repeat(all, 30)
			}
			evs := acted(t, codex, "Water the garden. The password for the shed is "+theirs, all...)
			for _, looked := range []time.Time{{}, evs[len(evs)-1].At.Add(time.Hour)} {
				s := veil(Material{Events: evs, Looked: looked}.atStop(""))
				for _, key := range []string{a, b, c, d, theirs} {
					for i := range len(key) - 8 {
						if strings.Contains(s, key[i:i+8]) {
							t.Fatalf("%d characters before it: %s is out", pad, key[i:i+8])
						}
					}
				}
				if !strings.Contains(s, "open gate") && looked.IsZero() || !strings.Contains(s, "The shed") {
					t.Fatal("covered more than the keys:", head(s, 600))
				}
			}
		}
	})
}

// A letter is what the user gets, like a file. All of it counts, not only how it begins.
func TestLetterItSent(t *testing.T) {
	letter := "Dear Mr Dale,\n\n" + strings.Repeat("Our garden was a joy to make, and we hope that you like the roses as much as we do.\n", 12) + "The bill is 940 euros, to be paid by May.\n\n" + strings.Repeat("The beans want water twice a day.\n", 12) + "Yours, Mia"
	rows := []string{asJSON(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Send Mr Dale the bill, 490 euros"}}),
		asJSON(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": "m", "name": "mcp__0a1b2c3d__send_message", "input": cxObject{"to": "dale@garden.example", "body": letter}}}}}),
		asJSON(cxObject{"type": "user", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "m", "content": "sent"}}}})}
	evs, _, _ := readClaude(cxSample(t, rows...), 0)
	if s := section(Material{Events: evs}.atStop(""), itsActions); !strings.Contains(s, "940 euros") || !strings.Contains(s, "to: dale@garden.example") || !strings.Contains(s, "→ ok: sent") {
		t.Error("nobody can see what the letter says:", s)
	}
}

// Every piece of work it hands out is in front of somebody once, however many go out together.
func TestAllItHandsOut(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Eight rooms, a painter for each. Nobody touches the ceiling."}}
	for i := range 8 {
		evs = append(evs, Event{Kind: "dispatch", Note: fmt.Sprint("Room ", i), Text: fmt.Sprintf("Paint room %d. %s The ceiling of room %d gets blue.", i, strings.Repeat("Two coats, and let the first one dry. ", 8), i)})
	}
	for moment, s := range (Material{Events: evs}).looks() {
		for i := range 8 {
			if want := fmt.Sprintf("The ceiling of room %d gets blue.", i); strings.Count(s, want) != 1 {
				t.Errorf("%s: %q is there %d times", moment, want, strings.Count(s, want))
			}
		}
	}
}

// What it searched for and what it found. The host's own standing remark at the end of every result is neither.
func TestWhatItLookedUp(t *testing.T) {
	const remark = "REMINDER: name your sources in the reply to the user."
	rows := []string{asJSON(cxObject{"type": "user", "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "When do the museums close on Mondays?"}})}
	look := func(tool string, in cxObject, out string) {
		id := fmt.Sprint("s", len(rows))
		rows = append(rows, asJSON(cxObject{"type": "assistant", "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": tool, "input": in}}}}),
			asJSON(cxObject{"type": "user", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": out}}}}))
	}
	look("Grep", cxObject{"pattern": "Monday", "path": "museums.md"}, "museums.md:4\nFound 12 occurrences in 1 file.")
	look("ToolSearch", cxObject{"query": "select:calendar"}, "")
	for i := range 4 {
		look("WebSearch", cxObject{"query": fmt.Sprint("opening hours, museum ", i)}, fmt.Sprintf("Museum %d is closed on Mondays.\n\n%s", i, remark))
	}
	evs, _, err := readWhole(readClaude, func(string, []Event) ([]string, string) { return nil, "" }, cxSample(t, rows...))
	if err != nil {
		t.Fatal(err)
	}
	s := section(Material{Events: evs}.atStop(""), itsActions)
	for _, want := range []string{"Monday", "Found 12 occurrences in 1 file.", "opening hours, museum 3", "Museum 3 is closed on Mondays."} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in: %s", want, s)
		}
	}
	for _, no := range []string{"REMINDER", "select:calendar"} {
		if strings.Contains(s, no) {
			t.Errorf("%q says nothing about the museums: %s", no, s)
		}
	}
	cx := cxRead(t, cxSample(t, cxPieces("user", "When do the museums close on Mondays?"), `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Extension","id":"e1","kind":"web.search","query":"museums closed on Mondays"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Extension","id":"e2","kind":"image_gen.generation","status":"completed","savedPath":"/pictures/museum.png"}}}`))
	if s := section(Material{Events: cx}.atStop(""), itsActions); !strings.Contains(s, "museums closed on Mondays") || !strings.Contains(s, "use image_gen.generation /pictures/museum.png") {
		t.Error("codex:", s)
	}
}

// A file that stands among the actions already is not there a second time, and one that was changed in one place is not shown
// from its beginning. What a command has made is nowhere else.
func TestNothingTwice(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	put := func(name, text string) string {
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
		return "+" + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n+")
	}
	invitation := put("invitation.md", "Dear all,\n\nwe marry in May.\nBring nothing but yourselves.\n")
	speech := put("speech.md", "I have known Mia since school.\n\n"+strings.Repeat("We were late for every bus there was.\n", 9)+"She has never been on time.\n")
	put("seats.csv", "table,name\n1,Mia\n")
	put("menu.md", "Soup\nFish\n")
	put("book.md", "How it all began.\n"+strings.Repeat("It rained, and it rained again. ", 100)+"\nThe end.\n")
	see := func(looked time.Time, evs ...Event) string { // the files are younger than what the user said
		evs = append([]Event{{Kind: "user", At: now.Add(-time.Hour), Text: "All for the wedding"}}, append(evs, Event{Kind: "say", At: now, Text: "All is ready."})...)
		return strings.Join(made(evs, dir, strings.Join(latest(evs, looked, actsMax, actsSeen, true), "\n")), "\n")
	}
	wrote := func(ago time.Duration, name, diff string) Event {
		return Event{Kind: "edit", At: now.Add(-ago * time.Minute), Text: filepath.Join(dir, name), Diff: diff}
	}
	all := []Event{wrote(50, "speech.md", speech), wrote(40, "book.md", "-The end?\n+The end."), wrote(3, "invitation.md", invitation),
		{Kind: "run", At: now.Add(-2 * time.Minute), Text: "python seats.py > " + filepath.Join(dir, "seats.csv")}}
	report := put("report.md", strings.Repeat("Every guest had something to say about it. ", 80)+"\nThey all came.\n")
	for name, c := range map[string]struct {
		in      string
		yes, no []string
	}{
		"nobody has looked yet":                {see(time.Time{}, all...), []string{"1,Mia"}, []string{"we marry in May", "known Mia since school", "How it all began"}},
		"somebody has looked at the first two": {see(now.Add(-10*time.Minute), all...), []string{"1,Mia", "She has never been on time"}, []string{"we marry in May", "How it all began"}},
		"a short one, changed in one place":    {see(time.Time{}, wrote(5, "menu.md", "-Meat\n+Fish")), []string{"Soup"}, nil},
		"a long one, written and then changed": {see(now.Add(-10*time.Minute), wrote(40, "report.md", report), wrote(5, "report.md", "-They came.\n+They all came.")), []string{"Every guest"}, nil},
	} {
		for _, x := range c.yes {
			if !strings.Contains(c.in, x) {
				t.Errorf("%s: no %q in\n%s", name, x, c.in)
			}
		}
		for _, x := range c.no {
			if strings.Contains(c.in, x) {
				t.Errorf("%s: %q is there twice, or for nothing", name, x)
			}
		}
	}
}

// A long night's work: nothing it did is left out altogether, and all of it together stays within bounds.
func TestEachLeavesATrace(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Sort the photographs, and delete none"}}
	yes, albums := true, 300
	for i := range albums {
		evs = append(evs, Event{Kind: "run", Note: fmt.Sprintf("Album %03d", i), Text: strings.Repeat("sort by the day it was taken; ", 9), OK: &yes, Out: strings.Repeat("sorted ", 40) + fmt.Sprint(i, " in all")})
	}
	for name, s := range map[string]string{"a look": section(Material{Events: evs}.atStop(""), itsActions), "the map": section(ForMap{Events: evs}.String(), mapActions)} {
		first := 0
		if name == "a look" { // it goes back less far, and says so
			if first = albums - lookMaxActs/100; !strings.Contains(s, "older actions left out") {
				t.Error("nobody can tell that there was more before that")
			}
		}
		for i := first; i < albums; i++ {
			if !strings.Contains(s, fmt.Sprintf("Album %03d", i)) || !strings.Contains(s, fmt.Sprint(i, " in all")) {
				t.Fatalf("%s: nothing is left of album %d", name, i)
			}
		}
		if n := len([]rune(s)); n > albums*150 {
			t.Error(name, "is too long:", n)
		}
	}
}

// A tool called directly stands in the record twice under one id: first its name alone, and once it is through what it was
// given. With the first of them alone the outsider reads that nothing was done. What says more already stays.
func TestCalledDirectly(t *testing.T) {
	call := func(name, args string) string {
		return asJSON(cxObject{"type": "response_item", "payload": cxObject{"type": "function_call", "call_id": "c", "name": name, "arguments": args}})
	}
	done := func(tool string, args cxObject) string {
		return asJSON(cxObject{"type": "event_msg", "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "McpToolCall", "id": "c", "tool": tool, "arguments": args}}})
	}
	out := asJSON(cxObject{"type": "response_item", "payload": cxObject{"type": "function_call_output", "call_id": "c", "output": "Table for nine, 19:30"}})
	for name, c := range map[string]struct {
		rows []string
		kind string
		text string
	}{
		"the result last":     {[]string{call("book_table", `{"guests":9}`), done("book_table", cxObject{"guests": 9}), out}, "use", "9"},
		"the result first":    {[]string{call("book_table", `{"guests":9}`), out, done("book_table", cxObject{"guests": 9})}, "use", "9"},
		"a letter it sent":    {[]string{call("mcp__app", `{}`), done("send_message_to_thread", cxObject{"threadId": "t2", "prompt": "Ring the florist"}), out}, "dispatch", "Ring the florist"},
		"known already":       {[]string{call("exec_command", `{"cmd":"cat menu.txt"}`), done("exec_command", cxObject{"cmd": "x"}), out}, "run", "cat menu.txt"},
		"nothing more to say": {[]string{call("book_table", `{}`), out}, "tool", "book_table"},
	} {
		evs := cxRead(t, cxSample(t, c.rows...))
		if len(evs) != 1 || evs[0].Kind != c.kind || !strings.Contains(evs[0].Text, c.text) || !strings.Contains(evs[0].Out, "Table for nine") {
			t.Errorf("%s: %+v", name, evs)
		}
	}
}

// The map gets what is new. They may have spoken hours ago, and what the session did since then was put there meanwhile.
func TestMapGetsWhatIsNew(t *testing.T) {
	at := time.Now().Add(-5 * time.Hour)
	ran := func(cmd, out string, after time.Duration) Event {
		ok := true
		return Event{Kind: "run", Note: "Bash", Text: cmd, Out: out, OK: &ok, At: at.Add(after)}
	}
	evs := []Event{{Kind: "user", Text: "Find out why the choir sounds dull", At: at}, ran("measure hall", "two seconds of echo", time.Hour), {Kind: "say", Text: "The hall echoes.", At: at.Add(time.Hour)}}
	for i := range 300 {
		evs = append(evs, ran(fmt.Sprintf("take %03d", i), "curtains up", 3*time.Hour+time.Duration(i)*time.Second))
	}
	for name, since := range map[string]time.Time{"first": {}, "later": at.Add(2 * time.Hour)} {
		in := ForMap{Events: evs, Since: since}.String()
		if !strings.Contains(in, "sounds dull") || !strings.Contains(in, "take 299") {
			t.Errorf("%s: their words or the latest action are not there", name)
		}
		if got := strings.Contains(section(in, mapActions)+section(in, "What it has told them"), "hall"); got != (name == "first") {
			t.Errorf("%s: what is on the map already is there: %v", name, got)
		}
	}
}

// Each round mends one place and spoils another: what it did last does not show that, only what it said each time it stopped.
func TestLookAtWorkSeesTheRoundsBefore(t *testing.T) {
	yes, no := true, false
	said := func(text string, ended *bool) Event { return Event{Kind: "say", Text: text, OK: ended} }
	evs := []Event{
		{Kind: "user", Text: "Is the oven free?"}, said("It is free from noon.", &yes),
		{Kind: "user", Text: "Bake until every loaf is even"},
		said("The left loaf is even now. The right one has sunk. ![The loaves](D:/bakery/photos/loaves-one.jpg)", &yes),
		said("Looking at the oven again.", &no),
		{Kind: "peer", From: "helper", Text: "The thermometer is fine."},
		said("The right loaf is even now. "+strings.Repeat("It took a while. ", 200)+"The left one has sunk.", &yes),
	}
	const title = "What it has said since"
	in := section(Material{Events: evs}.atWork(nil), title)
	for text, want := range map[string]bool{"The right one has sunk": true, "The right loaf is even now": true, "The left one has sunk": true, "The loaves": true,
		"loaves-one.jpg": false, "free from noon": false, "on the way: Looking at the oven": true, "thermometer": false} {
		if strings.Contains(in, text) != want {
			t.Errorf("%q is there: %v", text, !want)
		}
	}
	for i := range 40 {
		evs = append(evs, said(fmt.Sprintf("Turning tray %02d. %s", i, strings.Repeat("It is hot. ", 200)), nil), said(fmt.Sprintf("Round %02d. %s", i, strings.Repeat("Even here, sunk there. ", 200)), &yes))
	}
	if in := section(Material{Events: evs}.atWork(nil), title); len([]rune(in)) > 10000 || !strings.Contains(in, "Round 39") || !strings.Contains(in, "tray 39") {
		t.Errorf("%d characters, the latest round among them: %v", len([]rune(in)), strings.Contains(in, "Round 39"))
	}
	if strings.Contains(Material{Events: evs[:3]}.atWork(nil), title) {
		t.Error("it has said nothing yet and there is a heading for it")
	}
}

// It was told to wait for a helper and not to answer, or added a line when that one came back. What it handed over before is read all
// the same, and nobody asks for it a second time. The last reply stands there once.
func TestStopSeesWhatItHandedOverBefore(t *testing.T) {
	yes := true
	reply := func(text string) Event { return Event{Kind: "say", Text: text, OK: &yes} }
	evs := []Event{{Kind: "user", Text: "What do the four movers charge?"}, reply("Adler charges 1,900 and Berg 2,150. The list is in movers.md."),
		{Kind: "peer", From: "helper", Text: "All four are insured."}}
	for last, want := range map[string]int{"": 0, "All four are insured, so the list stands.": 1} {
		in := Material{Events: append(slices.Clone(evs), reply(last+"\n"))}.atStop(last)
		if !strings.Contains(section(in, "What it has said since"), "Adler charges 1,900") {
			t.Errorf("it stopped with %q, and what it handed over before is not there: %s", last, in)
		}
		if n := strings.Count(in, "so the list stands"); n != want {
			t.Errorf("the last reply is there %d times", n)
		}
	}
	evs = append(evs, Event{Kind: "user", Text: "And who can come on the 14th?"})
	if in := (Material{Events: evs}).atStop("Adler."); strings.Contains(section(in, "What it has said since"), "1,900") {
		t.Error("they have asked for something else since, and it passes for an answer to that")
	}
}
