package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What the outsider gets to see. Each of these was missing when it judged somebody's real work.

func section(in, title string) string {
	_, in, _ = strings.Cut(in, "# "+title)
	in, _, _ = strings.Cut(in, "\n\n# ")
	return in
}

// It sees what came of its own earlier looks: what it told the session to stop, where it sent it, what it struck off.
func TestPastLooks(t *testing.T) {
	st := onStage(t)
	says := map[string]string{"news": `{"want":"The clinic in the new building","bar":[{"must":"Open by March","quote":"open by March","there":"no"}],"size":"work","tell_them":"x","holds":[{"rule":"No plan before the lease","quote":"lease first"}]}`,
		"stop": `{"want":"The clinic in the new building","bar":[{"must":"Open by March","quote":"open by March","there":"no"}],"size":"work","done_with":[2],"drop":"a third colour for the sign","do":[{"result":"The movers are booked","can_start":true,"who":"you"}]}`}
	st.says(says)
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Open by March, the lease first."}})
	st.call("news", Call{User: true, Text: "Open by March, the lease first."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.call("stop", Call{Text: "The sign is blue now."})
	st.write("todo.md")
	st.call("stop", Call{Text: "The sign is green now."})
	in := section(st.asked.Load().(string), "What you found when you looked before")
	for _, x := range []string{"told it to stop: a third colour for the sign", "sent it back to: The movers are booked", "struck off: ", "No plan before the lease"} {
		if !strings.Contains(in, x) {
			t.Errorf("%q is missing in %q", x, in)
		}
	}
}

// They grumble in the session next door. What they say there counts here too, and says where it was said.
func TestNextDoor(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief})
	change("claude", "next-door", func(s *State) {
		s.Root, s.Dir, s.Active, s.Brief.Want = st.root, st.root, time.Now(), "The waiting room painted"
		s.Said = []Words{{time.Now().Add(-time.Hour), "Stop polishing the corners, nobody looks there"}, {time.Now().Add(-100 * time.Hour), "Good morning from last week"}}
	})
	change("claude", "elsewhere", func(s *State) {
		s.Root, s.Active, s.Said = t.TempDir(), time.Now(), []Words{{time.Now(), "Water the garden"}}
	})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.busy.Wait()
	in := section(st.asked.Load().(string), "What they said lately in other sessions")
	if !strings.Contains(in, "Stop polishing the corners") || !strings.Contains(in, "The waiting room painted") {
		t.Error("nobody hears what they say next door:", in)
	}
	if strings.Contains(in, "garden") || strings.Contains(in, "last week") || strings.Contains(in, "Move the clinic") {
		t.Error("too much:", in)
	}
}

// shelf is where Claude keeps its records, each named after the session.
type shelf string

func (d shelf) file(id string) string { return filepath.Join(string(d), "shop", id+".jsonl") }

func (d shelf) put(id string, rows ...string) string {
	os.MkdirAll(filepath.Dir(d.file(id)), 0o755)
	f, _ := os.OpenFile(d.file(id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	f.WriteString(strings.Join(rows, "\n") + "\n")
	f.Close()
	return d.file(id)
}

func ccTyped(id, text string, ago time.Duration) string {
	b, _ := json.Marshal(cxObject{"type": "user", "uuid": id, "timestamp": time.Now().Add(-ago).UTC().Format(time.RFC3339Nano), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
	return string(b)
}

// ccComes is what the host writes down about where a session comes from.
func ccComes(from string) string { return `{"type":"derived-from","v":1,"sessions":[` + from + `]}` }

// They have cleared the conversation: they want to begin afresh. What they had said in it, or in what it came from, does not
// get back in by another way. What they say next door does, and so does all that a session was handed with its work.
func TestCleared(t *testing.T) {
	trip, dinner := ccTyped("u1", "Forty children to the lighthouse, home by five", 5*time.Hour), ccTyped("u2", "The wedding dinner: no nuts, in anything", 3*time.Hour)
	for _, c := range []struct {
		from         []string
		trip, dinner bool
	}{
		{[]string{ccComes(`{"id":"old","via":"clear"}`)}, false, false},
		{[]string{ccComes(`{"id":"first","via":"fork"},{"id":"old","via":"compact"},{"id":"old","via":"clear"}`)}, false, false},
		{[]string{ccComes(`{"id":"first","via":"clear"},{"id":"old","via":"fork"}`), dinner}, false, true},
		{[]string{dinner, ccComes(`{"id":"first","via":"fork"},{"id":"old","via":"fork"},{"id":"old","via":"clear"},{"id":"old","via":"launch","started":"s1"}`)}, true, true},
	} {
		st, all := onStage(t), shelf(t.TempDir())
		st.h.origin, st.path = originClaude, all.file("s1")
		all.put("first", trip)
		all.put("old", dinner)
		all.put("s1", c.from...)
		for id, said := range map[string]string{"old": "The wedding dinner: no nuts, in anything", "next-door": "Stop polishing the corners"} {
			change("claude", id, func(s *State) {
				s.Root, s.Record, s.Active, s.Said = st.root, all.file(id), time.Now(), []Words{{time.Now().Add(-3 * time.Hour), said}}
			})
		}
		all.put("s1", ccTyped("u3", "What does the ferry cost?", 0))
		st.call("news", Call{User: true, Text: "What does the ferry cost?"})
		st.busy.Wait()
		in := st.asked.Load().(string)
		if got := strings.Contains(in, "Forty children"); got != c.trip {
			t.Errorf("%s: the trip is in there: %v", c.from, got)
		}
		if got := strings.Contains(in, "no nuts"); got != c.dinner {
			_, at, _ := strings.Cut(in, "no nuts")
			t.Errorf("%s: the dinner is in there: %v, before %q", c.from, got, head(at, 60))
		}
		if !strings.Contains(in, "Stop polishing the corners") {
			t.Error("nobody hears what they say next door")
		}
	}
}

// A session that got a copy of another one with its work begins with the rows of that one, and says only after them where it
// comes from itself. What they have said in the other one since is not in the copy. It counts like in any that launched one.
func TestCopyOfAnother(t *testing.T) {
	all := shelf(t.TempDir())
	said := func(evs []Event) (s string) {
		for _, e := range evs {
			if e.human() {
				s += e.Text + "|"
			}
		}
		return s
	}
	trip, coaches := ccTyped("u1", "Forty children to the lighthouse", 5*time.Hour), ccTyped("u2", "Two coaches, home by five", 4*time.Hour)
	first := all.put("first", trip)
	copied := []string{trip, ccComes(`{"id":"first","via":"fork"},{"id":"first","via":"launch","started":"old"}`), coaches}
	for i := range 80 {
		copied = append(copied, fmt.Sprintf(`{"type":"assistant","uuid":"a%d","timestamp":%q,"message":{"content":[{"type":"text","text":"Seat %d is taken, derived-from the list"}]}}`, i, time.Now().Add(-3*time.Hour).UTC().Format(time.RFC3339), i))
	}
	old := all.put("old", append(copied, ccTyped("u4", "Nobody goes near the cliffs", time.Hour))...)
	me := all.put("me", append(copied, ccComes(`{"id":"first","via":"fork"},{"id":"old","via":"fork"},{"id":"first","via":"launch","started":"me"},{"id":"old","via":"launch","started":"me"}`), ccTyped("u3", "You get the ferry tickets", 2*time.Hour))...)
	if earlier, up := originClaude(me, nil); !slices.Equal(earlier, []string{first, old}) || up != old {
		t.Error("it does not know where it comes from:", earlier, up)
	}
	evs, parent, _ := readWhole(readClaude, originClaude, me)
	if said(evs) != "Forty children to the lighthouse|Two coaches, home by five|You get the ferry tickets|" || said(parent) != "Nobody goes near the cliffs|" {
		t.Errorf("in this one: %q, in the other one since: %q", said(evs), said(parent))
	}
	kid := all.put("kid", ccComes(`{"id":"old","via":"launch","started":"kid"},{"id":"first","via":"launch","started":"kid"}`), ccTyped("u5", "Print the name tags", 0))
	if earlier, up := originClaude(kid, nil); earlier != nil || up != old {
		t.Error("one that was launched without a copy:", earlier, up)
	}
	if evs, parent, _ = readWhole(readClaude, originClaude, kid); said(evs) != "Print the name tags|" || said(parent) != "Forty children to the lighthouse|Two coaches, home by five|Nobody goes near the cliffs|" {
		t.Errorf("without a copy, in this one: %q, in the one that launched it: %q", said(evs), said(parent))
	}
}

// Many short letters fit in, and the one that gave out the work stays whatever comes after it.
func TestAllLetters(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Listen to the head chef"}, {Kind: "peer", From: "head-chef", Text: "Make a dinner for sixty, no nuts in anything"}}
	for i := range 12 {
		evs = append(evs, Event{Kind: "peer", From: "waiter", Text: fmt.Sprint("table ", i, " is laid")})
	}
	evs = append(evs, Event{Kind: "say", Text: "Good."})
	in := Material{Events: evs}.text(atStop)
	for _, x := range []string{"no nuts in anything", "table 0 is", "table 5 is", "table 11 is"} {
		if !strings.Contains(in, x) {
			t.Error("lost although there was room:", x)
		}
	}
	for i := range 60 {
		evs = append(evs, Event{Kind: "peer", From: "waiter", Text: fmt.Sprint("table ", i, strings.Repeat(" and one more chair", 40))})
	}
	if in = strings.Join(mail(evs, "peer", 5, 900, 100), "\n"); !strings.Contains(in, "no nuts in anything") || !strings.Contains(in, "table 59") || len([]rune(in)) > 6000 {
		t.Error("the work itself is gone, or it is all too long:", len([]rune(in)))
	}
}

// A script has written the file. It is a result like one that was written by hand.
func TestMadeByCommand(t *testing.T) {
	dir, then := t.TempDir(), time.Now().Add(-time.Minute)
	put := func(name, text string, at time.Time) {
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
		os.Chtimes(filepath.Join(dir, name), at, at)
	}
	put("menu.csv", "soup, no nuts", time.Now())
	put("guests.csv", "sixty names", then.Add(-time.Hour))
	os.MkdirAll(filepath.Join(dir, "out"), 0o755)
	put("out/seats.txt", "table one", time.Now())
	evs := []Event{{Kind: "user", At: then, Text: "A menu and a plan of the seats"}, {Kind: "run", At: time.Now(), Text: "python make.py guests.csv -o menu.csv"},
		{Kind: "use", At: time.Now(), Note: "js", Text: `code: fs.writeFileSync("out/seats.txt", all)`}, {Kind: "say", Text: "Both are there."}}
	in := section(Material{Events: evs, Dir: dir}.text(atStop), "What it wrote since they last spoke")
	if !strings.Contains(in, "soup, no nuts") || !strings.Contains(in, "table one") {
		t.Error("the result itself is not there:", in)
	}
	if strings.Contains(in, "sixty names") {
		t.Error("it only read that one:", in)
	}
}

// Rules stand in files that the host puts before every session. The outsider reads each as it was put there last. A quote from
// one names the file: they have not said it here. What sessions noted down themselves is no rule of anybody's.
func TestRulesInFiles(t *testing.T) {
	key := strings.Repeat("Ab1", 12)
	file := func(kind, path, text string) cxObject { return cxObject{"type": kind, "path": path, "content": text} }
	put := func(changed bool, files ...cxObject) string {
		b, _ := json.Marshal(cxObject{"type": "attachment", "timestamp": now(), "attachment": cxObject{"type": "instructions", "changed": changed, "files": files}})
		return string(b)
	}
	typed := `{"type":"user","timestamp":"` + now() + `","origin":{"kind":"human"},"message":{"content":"A dinner for sixty. No nuts in anything."}}`
	codex, _ := json.Marshal(cxObject{"type": "response_item", "payload": cxObject{"type": "message", "role": "user", "id": "r", "content": []any{cxObject{"type": "input_text", "text": "Never ring a guest before ten.\nThe key is " + key + "\nNo nuts in anything."}},
		"internal_chat_message_metadata_passthrough": cxObject{"content_item_metadata": []any{cxObject{"provenance": cxObject{"type": "agents_md"}}}}}})
	for name, c := range map[string]struct {
		read reader
		rows []string
		from string
	}{"claude": {readClaude, []string{typed, put(false, file("User", "/home/mia/.claude/CLAUDE.md", "Never ring a guest before ten.\nThe key is "+key+"\nNo nuts in anything."), file("Project", "/hall/AGENTS.md", "One supplier for each dish."), file("AutoMem", "/hall/MEMORY.md", "They like the soup salty.")),
		put(true, file("Project", "/hall/CLAUDE.md", "Two suppliers for each dish."), file("Project", "/hall/AGENTS.md", "Two suppliers for each dish."))}, "CLAUDE.md"},
		"codex": {readCodex, []string{string(codex), cxTyped("A dinner for sixty. No nuts in anything."), string(codex)}, "AGENTS.md"}} {
		evs, _, err := readWhole(c.read, func(string, []Event) ([]string, string) { return nil, "" }, cxSample(t, c.rows...))
		if err != nil {
			t.Fatal(err)
		}
		if evs[len(evs)-1].Kind == "rules" {
			t.Error(name, "a file is taken for the last thing that happened")
		}
		all := Material{Events: evs}.text(atStop)
		in := section(all, "The rules")
		if !strings.Contains(in, "Never ring a guest before ten") || strings.Contains(in, key) || strings.Contains(section(all, "What they said"), "Never ring") {
			t.Error(name, "cannot see the rules, or takes them for something they said, or gets to see a key:", all)
		}
		if name == "claude" && (strings.Count(in, "Two suppliers") != 1 || strings.Index(in, "Two suppliers") > strings.Index(in, "Never ring") || strings.Contains(in, "One supplier") || strings.Contains(in, "salty")) {
			t.Error("not as the files are now, each once, the project's first:", in)
		}
		b, err := parseBrief(`{"want":"The dinner","bar":[{"must":"No nuts","quote":"no nuts in anything"}],"holds":[{"rule":"No calls early","quote":"never ring a guest before ten"},{"rule":"Salty soup","quote":"like the soup salty"}]}`, evs)
		if err != nil || len(b.Holds) != 1 || b.Holds[0].By != c.from || b.Bar[0].Quote == "" || b.Bar[0].By != "" {
			t.Error(name, "a rule is not known as one, or what they said here is taken for one:", b, err)
		}
	}
	// Wherever the host writes them down, they are nothing that happened: the rest of what the outsider reads stays the same.
	line := func(at int, kind, more string) string {
		return `{"type":"` + kind + `","uuid":"` + strconv.Itoa(at) + `","timestamp":"2026-01-05T09:` + fmt.Sprintf("%02d", at) + `:00Z",` + more + `}`
	}
	files := line(5, "attachment", `"attachment":{"type":"instructions","files":[{"type":"User","path":"/a/CLAUDE.md","content":"Never ring a guest before ten."}]}`)
	said := func(at int, text string) string {
		return line(at, "user", `"origin":{"kind":"human"},"message":{"content":"`+text+`"}`)
	}
	reply := func(at int, text string) string {
		return line(at, "assistant", `"message":{"content":[{"type":"text","text":"`+text+`"}]}`)
	}
	over := `{"type":"system","subtype":"turn_duration"}`
	first := []string{files, said(1, "A dinner for sixty."), files, reply(2, "Here is the menu."), files, over, said(3, "No"), files}
	then := []string{files, said(3, "No nuts."), files, reply(4, "Changed."), files, over, files}
	read := func(with bool) string {
		sift := func(rows []string) string {
			return cxSample(t, slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return r == files && !with })...)
		}
		before, now := sift(first), sift(then)
		evs, _, err := readWhole(readClaude, func(p string, _ []Event) ([]string, string) { return []string{before}, "" }, now)
		if err != nil {
			t.Fatal(err)
		}
		return Material{Events: evs}.text(atStop)
	}
	with, without := read(true), read(false)
	if in := section(with, "The rules"); !strings.Contains(in, "Never ring") || strings.Replace(with, "# The rules"+in+"\n\n", "", 1) != without {
		t.Errorf("rules in the way of what happened:\n%s\n---- without them:\n%s", with, without)
	}
	// Of long ones each keeps both its ends, and what they said here comes before all of it, whole.
	wipe := strings.Repeat("wipe the tables. ", 2000)
	evs := []Event{{Kind: "rules", From: "/a/CLAUDE.md", Text: "First of all: " + wipe + "Lock the door last."}, {Kind: "rules", From: "/hall/AGENTS.md", Text: "Tonight: " + wipe + "Count the spoons."},
		{Kind: "user", Text: "Sixty guests. " + strings.Repeat("And one more wish. ", 300) + "No nuts."}, {Kind: "say", Text: "Done."}}
	all := Material{Events: evs}.text(atStop)
	in := section(all, "The rules")
	for _, end := range []string{"First of all", "Lock the door last", "Tonight", "Count the spoons"} {
		if !strings.Contains(in, end) {
			t.Error("of two long files this is gone:", end)
		}
	}
	if len([]rune(in)) > rulesMax+600 || !strings.HasPrefix(all, "# What they said") || !strings.Contains(section(all, "What they said"), strings.TrimSpace(evs[2].Text)) {
		t.Error("long rules get in the way of what they said here:", len([]rune(in)))
	}
	// They cost as much as all the rest: only where what the session does, or that it stops, is held against them.
	for moment, want := range map[string]bool{atNews: false, atTimer: true, atStop: true} {
		if strings.Contains(Material{Events: evs}.text(moment), "Lock the door") != want {
			t.Error(moment, "gets the rules:", !want)
		}
	}
	if strings.Contains(Material{Events: evs, Since: new(time.Time)}.text(atStop), "Lock the door") {
		t.Error("whoever keeps the map pays for rules that say nothing about it")
	}
}

// It has stopped without a word, or is about to ask: they do not have a reply in front of them.
func TestWhatIsInFrontOfThem(t *testing.T) {
	evs := []Event{{Kind: "say", Text: "Hello"}, {Kind: "user", Text: "Is the oven on?"}, {Kind: "run", Text: "oven --status"}}
	if in := section(Material{Events: evs}.text(atStop), "Now"); !strings.Contains(in, "has not said a word") || strings.Contains(in, "last reply in front of them") {
		t.Error(in)
	}
	evs = append(evs, Event{Kind: "say", Text: "Which oven?"})
	if in := section(Material{Events: evs, Asks: true}.text(atStop), "Now"); !strings.Contains(in, "about to ask them") || strings.Contains(in, "has stopped") {
		t.Error(in)
	}
	if in := section(Material{Events: evs}.text(atStop), "Now"); !strings.Contains(in, "last reply in front of them") {
		t.Error(in)
	}
}

// Somebody has to be able to find out what it had read when it judged wrong.
func TestLooksAreKept(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "letter": `{"changes": false}`})
	kept := func() (texts []string) {
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(liveDir()), "looks", "*"))
		for _, f := range files {
			b, _ := os.ReadFile(f)
			texts = append(texts, string(b))
		}
		return texts
	}
	key := strings.Repeat("Ab1", 12)
	st.call("news", Call{User: true, Text: "We have to open by March. The key is " + key})
	st.busy.Wait()
	if l := kept(); len(l) != 1 || strings.Contains(l[0], key) || !strings.Contains(l[0], "We have to open by March. The key is "+leftOut) || !strings.Contains(l[0], "Whether the lease allows a clinic") {
		t.Fatal("what it read or what it said is not there, or a key is:", l)
	}
	for i := range looksMax {
		st.call("news", Call{Text: fmt.Sprint("<task-notification> box ", i, " is packed")})
		st.busy.Wait()
	}
	if l := kept(); len(l) != looksMax || strings.Contains(strings.Join(l, "\n"), "Whether the lease allows a clinic") {
		t.Errorf("%d looks are kept, or not the latest", len(l))
	}
}

// Held back, a long text is not lost. One with a key in it goes into no file of ours.
func TestHeldTextIsKept(t *testing.T) {
	st, n := onStage(t), 0
	hold := func(tool string, in cxObject) string {
		n++
		st.reply.Store(strings.Replace(moveBrief, "new building", fmt.Sprintf("building %d", n), 1))
		st.call("news", Call{User: true, Text: "We have to open by March."})
		a := st.call("before", Call{Tool: tool, Input: in})
		if a.Deny == "" {
			t.Fatal("not held back")
		}
		st.call("batch", Call{})
		_, p, _ := strings.Cut(a.Deny, "is kept in ")
		p, _, _ = strings.Cut(p, ". If all")
		return p
	}
	write := func(text string) string { return hold("Write", cxObject{"file_path": "plan.md", "content": text}) }
	text := strings.Repeat("One box after the other.\n", 200)
	patch := "*** Begin Patch\n*** Add File: plan.md\n+" + text + "*** End Patch"
	for got, want := range map[string]string{write(text): text, hold("apply_patch", cxObject{"command": patch}): patch} {
		if b, _ := os.ReadFile(got); string(b) != want {
			t.Error("the session has to write all of it out again:", head(want, 40))
		}
	}
	if p := write("Boxes."); p != "" {
		t.Error("nobody needs that one:", p)
	}
	if p := write(text + "password: tulip7daffodil"); p != "" {
		t.Error("a password lies in a file of ours:", p)
	}
}

// Opened among the tools, it works on the exhibition. That project's map is the one it needs, and that is where
// its results go, also after its memory was cut down.
func TestWorksElsewhere(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	hall := filepath.Join(t.TempDir(), "AutumnExhibition2025Hall") // looks like a key, and they have typed it
	os.MkdirAll(filepath.Join(hall, ".git"), 0o755)
	edit(t, hall, "claude/11111111", Op{Do: "add", Name: "The lights in the great hall", State: "doing", Now: "two are up"})
	st.call("start", Call{})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Hang the lamps in AutumnExhibition2025Hall, the lease first"}})
	for i := range 3 {
		st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": fmt.Sprint("w", i), "name": "Write", "input": cxObject{"file_path": filepath.Join(hall, fmt.Sprint("lamp", i, ".md")), "content": "x"}}}}})
	}
	st.call("news", Call{Text: "<task-notification> the lamps are here"})
	if a := st.write("todo.md"); !strings.Contains(a.Deny, "The lights in the great hall") {
		t.Error("it works on the exhibition and does not see what is known about it:", a.Deny)
	}
	if a := st.call("start", Call{}); !strings.Contains(a.Tell, "The lights in the great hall") || !samePath(st.state().Root, hall) {
		t.Error("after its memory was cut down it is back among the tools:", st.state().Root)
	}
}

// Whether it does any good to send a session back shows in the log.
func TestWakeLeavesATrace(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.write("todo.md")
	st.call("stop", Call{Text: "Shall I go on?"})
	st.call("stop", Call{Text: "I wait."})
	st.write("todo.md") // held back: there is a new brief
	st.call("batch", Call{})
	st.write("todo.md")
	st.call("stop", Call{Text: "One is done."})
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
	if log := string(b); strings.Count(log, "and has done nothing") != 1 || strings.Count(log, "and has done something") != 1 {
		t.Error(log)
	}
}

// They ask, and it stops without a word. That is no answer.
func TestStopsWithoutAWord(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": `{"want":"To know whether the oven is on","size":"answer"}`, "stop": `{"want":"To know whether the oven is on","size":"answer","do":[{"result":"Whether the oven is on","can_start":true,"who":"you"}]}`})
	st.call("news", Call{User: true, Text: "Is the oven on?"})
	st.busy.Wait()
	if a := st.call("stop", Call{Text: " "}); !strings.Contains(a.Wake, "Whether the oven is on") {
		t.Error("nobody notices:", a)
	}
	st.calls.Store(0)
	if a := st.call("stop", Call{Text: "It is on."}); a.Wake != "" {
		t.Error("they have their answer:", a.Wake)
	}
}

// What they want comes first, and all of it stays below what the host hands on in one piece.
func TestOpening(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief})
	for i := range 150 {
		edit(t, st.root, "claude/11111111", Op{Do: "add", ID: fmt.Sprint("n", i), Name: fmt.Sprint("Room number ", i), State: "doing", Now: "somebody is painting the walls in there"})
	}
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.busy.Wait()
	a := st.call("start", Call{})
	if n := len([]rune(a.Tell)); n > 9800 {
		t.Error("the host hands on only the beginning of so much:", n)
	}
	if want, project := strings.Index(a.Tell, "What they want: The clinic"), strings.Index(a.Tell, "# The project\n"); want < 0 || project < want {
		t.Error("the map comes before what they want:", want, project)
	}
}

// They answer in a dialog and turn everything round with it. That is their word like any other.
func TestTypedIntoADialog(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.call("helper", Call{Agent: "a1"})
	st.call("before", Call{Tool: "AskUserQuestion", Input: cxObject{"questions": []any{cxObject{"question": "Which movers?"}}}})
	time.Sleep(5 * time.Millisecond)
	st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "q1", "content": "answered"}}},
		"toolUseResult": cxObject{"questions": []any{cxObject{"question": "Which movers?", "options": []any{cxObject{"label": "Smith"}}}}, "answers": cxObject{"Which movers?": "None, we stay where we are"}}})
	st.calls.Store(0)
	st.later(time.Hour) // so long they took to answer
	st.call("batch", Call{})
	if a := st.write("movers.md"); st.calls.Load() != 1 || !strings.Contains(a.Deny, "What they want") {
		t.Errorf("nobody has thought about it (%d looks): %+v", st.calls.Load(), a)
	}
	if in := st.asked.Load().(string); strings.Count(in, "None, we stay where we are") != 1 {
		t.Error("it is there twice, or not at all")
	}
	if a := gate(st.h, Call{Event: "before", Session: "s1", Agent: "a1", Tool: "Write", Input: cxObject{"file_path": "movers.md"}}); !strings.Contains(a.Deny, "None, we stay where we are") {
		t.Error("the helper goes on with the old plan:", a.Deny)
	}
	st.calls.Store(0)
	st.call("batch", Call{})
	if st.write("movers.md"); st.calls.Load() != 0 {
		t.Error("thought about twice")
	}
}

// A session that died has told nobody what it had got done. The next one in the project sees to it.
func TestLeftBehind(t *testing.T) {
	st := onStage(t)
	old := time.Now().Add(-2 * hangs)
	for id, f := range map[string]func(*State){
		"died":    func(s *State) {},
		"at-work": func(s *State) { s.Active = time.Now() },
		"grown":   func(s *State) { s.Grew = time.Now() },
		"stopped": func(s *State) { s.Ended = old },
		"idle":    func(s *State) { s.Acted = time.Time{} },
	} {
		change("claude", id, func(s *State) { s.Root, s.Active, s.Acted = st.root, old, old; f(s) })
	}
	st.call("start", Call{})
	if n := st.grown.Load(); n != 2 {
		t.Errorf("the results of %d sessions are written down, one had died and one was stopped", n)
	}
}

// Three sessions got the same words. Only what each does tells them apart. One died before anybody looked.
func TestTellingThemApart(t *testing.T) {
	st := onCodex(t)
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2031", "04", "05")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "rollout-2031-04-05T05-00-00-s1.jsonl"), []byte("{}\n"), 0o600)
	at := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	letter := `{"timestamp":"` + at() + `","type":"response_item","payload":{"type":"function_call_output","name":"send_message_to_thread","output":"<codex_delegation>\n<source_thread_id>s1</source_thread_id>\n<input>Taste every dish in your part of the kitchen</input>\n</codex_delegation>"}}`
	for _, who := range []string{"soup", "fish", "cake"} {
		rows := []string{`{"type":"session_meta"}`, letter}
		if who == "cake" {
			rows = append(rows, `{"timestamp":"`+at()+`","type":"event_msg","payload":{"type":"task_complete","turn_id":"x","error":{"message":"Selected model is at capacity."}}}`)
		} else {
			rows = append(rows, `{"timestamp":"`+at()+`","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"c1","command":"taste `+who+`","status":"completed","exit_code":0}}}`)
		}
		p := filepath.Join(dir, "rollout-2031-04-05T06-00-00-"+who+".jsonl")
		os.WriteFile(p, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
		change("codex", who, func(s *State) {
			if s.Record, s.Active = p, time.Now(); who != "cake" {
				s.Up, s.Looked = filepath.Join(dir, "rollout-2031-04-05T05-00-00-s1.jsonl"), time.Now()
			}
		})
	}
	change("codex", "oven", func(s *State) { s.Up, s.Active, s.Record = "rollout-fish.jsonl", time.Now(), st.path })
	change("codex", "fish", func(s *State) { s.Ended = time.Now() })
	lines, _ := State{Host: "codex", ID: "s1"}.below()
	all := strings.Join(lines, "\n")
	if len(lines) != 3 || !strings.Contains(all, "taste soup") || !strings.Contains(all, "taste fish") || strings.Count(all, "Taste every dish") != 3 || !strings.Contains(all, "at capacity") {
		t.Error("nobody can tell which is which:", all)
	}
	if strings.Count(all, "still at work under it: 1 session") != 1 {
		t.Error("one has stopped, and something under it goes on:", all)
	}
}

// They began with a long order and have said a great deal since. The order must not be the first thing that is cut.
func TestTheOrderStaysWhole(t *testing.T) {
	order := "Move the clinic."
	for i := range 40 {
		order += fmt.Sprintf(" Point %d: room %d gets its lamps back.", i, i)
	}
	evs := []Event{{Kind: "user", Text: order}}
	for i := range 900 {
		evs = append(evs, Event{Kind: "user", Text: fmt.Sprint("Remark ", i, strings.Repeat(" on the walls", 4))})
	}
	_, lines := words(evs, wordsMax)
	if all := strings.Join(lines, "\n"); !strings.Contains(all, "Point 39: room 39") || !strings.Contains(all, "Remark 899") || len([]rune(all)) > wordsMax*5/4 {
		t.Error("the order was cut, or it is all too long:", len([]rune(all)), head(all, 300))
	}
	evs = evs[:1]
	for i := range 300 {
		evs = append(evs, Event{Kind: "user", Text: fmt.Sprint(i, strings.Repeat(" more", 18))})
	}
	n := 0
	for _, e := range evs {
		n += len([]rune(e.Text))
	}
	if _, lines = words(evs, n); strings.Contains(strings.Join(lines, ""), " … ") {
		t.Error("something was cut though all of it fits")
	}
}

// A session that sends the same line every ten minutes does not fill the page with it.
func TestSameLetterAgain(t *testing.T) {
	evs := []Event{{Kind: "peer", From: "waiter", Text: "Lay the tables"}}
	for range 13 {
		evs = append(evs, Event{Kind: "peer", From: "cook", Text: "The soup is on."})
	}
	evs = append(evs, Event{Kind: "peer", From: "waiter", Text: "The soup is on."})
	lines := mail(evs, "peer", 5, 900, 100)
	if all := strings.Join(lines, "\n"); len(lines) != 3 || !strings.Contains(lines[1], "cook (13 times): The soup is on.") || strings.Contains(lines[2], "times") {
		t.Error(all)
	}
}

// Twenty demands are twenty demands for the session and for those it sends out, however they are listed.
func TestAllDemands(t *testing.T) {
	st := onStage(t)
	var bar []string
	for i := range 20 {
		bar = append(bar, fmt.Sprintf(`{"must":"Room %d has its lamps","there":"no"}`, i))
	}
	st.reply.Store(`{"want":"The clinic moved","size":"work","tell_them":"x","bar":[` + strings.Join(bar, ",") + `]}`)
	st.call("news", Call{User: true, Text: "Every room gets its lamps back."})
	deny := st.write("todo.md").Deny
	helper := st.call("helper", Call{Agent: "a1"}).Tell
	for i := range 20 {
		if x := fmt.Sprintf("Room %d has its lamps", i); !strings.Contains(deny, x) || !strings.Contains(helper, x) {
			t.Error("nobody told it:", x)
		}
	}
}

// They refuse what the session wants to do and say why. Whoever is at work for it hears that too.
func TestRefusalReachesHelpers(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.write("todo.md")
	st.call("helper", Call{Agent: "a1"})
	time.Sleep(5 * time.Millisecond)
	st.line(cxObject{"type": "user", "timestamp": now(), "toolDenialKind": "user-rejected", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "c1", "is_error": true, "content": "Rejected. To tell you how to proceed, the user said:\nThe old sign stays"}}}})
	do := func() string {
		st.busy.Wait()
		return st.call("before", Call{Agent: "a1", Tool: "Write", Input: cxObject{"file_path": "b.md"}}).Deny
	}
	if a, b := do(), do(); !strings.Contains(a+b, "The old sign stays") {
		t.Error("the helper takes the old sign down:", a, b)
	}
}

// agent-hub came in when the work was half done. What they had said until then counts next door too.
func TestSaidBeforeItCame(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	at := func(h time.Duration) string { return time.Now().Add(-h * time.Hour).UTC().Format(time.RFC3339Nano) }
	for h, text := range map[time.Duration]string{100: "Long ago", 3: "Not a word to the landlord"} {
		st.line(cxObject{"type": "user", "timestamp": at(h), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
	}
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Move the clinic"}})
	st.call("news", Call{User: true, Text: "Move the clinic"})
	st.busy.Wait()
	got := ""
	for _, w := range st.state().Said {
		got += w.Text + "|"
	}
	if got != "Good morning|Not a word to the landlord|Move the clinic|" && got != "Not a word to the landlord|Good morning|Move the clinic|" {
		t.Error(got)
	}
}

// Opened among the tools, it is about to change something in the exhibition for the first time.
func TestFirstChangeElsewhere(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	hall, shed := t.TempDir(), t.TempDir()
	for _, d := range []string{hall, shed} {
		os.MkdirAll(filepath.Join(d, ".git"), 0o755)
	}
	edit(t, hall, "claude/11111111", Op{Do: "add", Name: "The glass of the cases", State: "doing", Now: "glossy paper was tried, it mirrors"})
	st.call("start", Call{})
	st.call("news", Call{User: true, Text: "Print the signs."})
	st.write("todo.md")
	st.call("batch", Call{})
	file := func(dir string) string {
		defer st.call("batch", Call{})
		return st.call("before", Call{Tool: "Write", Input: cxObject{"file_path": filepath.Join(dir, "sign.md")}}).Deny
	}
	if d := file(shed); d != "" {
		t.Error("nothing is known there:", d)
	}
	if d := file(hall); !strings.Contains(d, "glossy paper was tried") {
		t.Error("it is about to try it again:", d)
	}
	if d := file(hall); d != "" || !samePath(st.state().Root, hall) {
		t.Error("told twice, or its results still go to the tools:", d, st.state().Root)
	}
	edit(t, shed, "claude/11111111", Op{Do: "add", Name: "The ladder", State: "broken", Now: "a rung is missing"})
	change("claude", "s1", func(s *State) { s.Maps = s.Maps[:1] })
	st.reply.Store(strings.Replace(moveBrief, "in the new building", "in the shed", 1))
	st.call("news", Call{User: true, Text: "And one for the shed."})
	if d := file(shed); !strings.Contains(d, "What they want") || !strings.Contains(d, "a rung is missing") {
		t.Error("held back twice in a row, once for each thing it has to know:", d)
	}
}

// A session works where it changes files. What it runs may lie anywhere, it may put something right next door and come back,
// and its memory may be cut down: its results go to the project it is at work on, and only a change next door gets the map there.
func TestWhereItWorks(t *testing.T) {
	for does, works := range map[string]string{
		"run shop, change home, run shop":                     "home", // prints its programme with a tool of the print shop
		"run home, run shop":                                  "home",
		"run home, change shop, change home, change home":     "home", // puts a price right there, then writes its own letters
		"run home, change shop, start, run home, change shop": "shop", // was opened at home, and that is all
		"run home, change barn":                               "barn", // of which there is no map yet
		"change home, change desk":                            "home", // a note to itself, in no project
	} {
		t.Run(does, func(t *testing.T) {
			st := onStage(t)
			st.reply.Store(moveBrief)
			in, known := map[string]string{"home": st.root, "shop": t.TempDir(), "barn": filepath.Join(t.TempDir(), "Mira's & Sons"), "desk": t.TempDir()}, map[string]int{"home": 1, "shop": 1}
			for name, root := range in {
				if name != "desk" {
					os.MkdirAll(filepath.Join(root, ".git"), 0o755)
				}
				if known[name] > 0 {
					edit(t, root, "claude/11111111", Op{Do: "add", Name: "What is known about the " + name, State: "doing"})
				}
			}
			do := func(kind, where string) (got string) {
				c := Call{Tool: "Write", Input: cxObject{"file_path": filepath.Join(in[where], "list.md")}}
				if kind == "run" {
					c = Call{Tool: "Bash", Input: cxObject{"command": filepath.Join(in[where], "bin", "convert") + " list.md"}}
				}
				if got = st.call("before", c).Deny; got != "" { // it does it again
					st.call("batch", Call{})
					got += st.call("before", c).Deny
				}
				st.call("batch", Call{})
				st.did(c.Tool, c.Input, "done")
				return got
			}
			speak := func(text string) {
				st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
				st.call("news", Call{User: true, Text: text})
			}
			st.call("start", Call{})
			speak("We have to open by March, the lease first.")
			for i, d := range strings.Split(does, ", ") {
				if d == "start" {
					st.call("start", Call{})
					continue
				}
				kind, where, _ := strings.Cut(d, " ")
				if got := do(kind, where); kind == "run" && (i > 0 && got != "" || strings.Contains(got, "What is known about")) {
					t.Errorf("held back at %q, as if it worked there: %s", d, got)
				}
			}
			if root := st.state().Root; !samePath(root, in[works]) {
				t.Error("it counts as at work in", root)
			}
			speak("And now the posters.")
			do("run", "home")
			st.busy.Wait()
			st.reply.Store(`{"ops":[{"do":"add","id":"p","name":"The posters","state":"works"}]}`)
			growNow(st.h, "s1")
			for name, root := range in {
				if got := len(readTree(root)) > known[name]; got != (name == works) {
					t.Errorf("what came of it is on the map of the %s: %v", name, got)
				}
			}
		})
	}
}

// The chef opened a session for the kitchen, the kitchen one for the cakes. What was said to the chef holds for
// the cakes, and whoever makes them has to know that somebody else is at it already and how that is going.
func TestHandedOnTwice(t *testing.T) {
	st := onCodex(t)
	day := filepath.Join(t.TempDir(), "sessions", "2031", "04", "05")
	os.MkdirAll(day, 0o755)
	file := func(id string, lines ...any) string {
		st.path = filepath.Join(day, "rollout-2031-04-05T06-00-00-"+id+".jsonl")
		os.WriteFile(st.path, nil, 0o600)
		for _, l := range lines {
			st.line(l)
		}
		return st.path
	}
	from := func(id, text string) any {
		return cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "name": "create_thread", "output": "<codex_delegation>\n  <source_thread_id>" + id + "</source_thread_id>\n  <input>" + text + "</input>\n</codex_delegation>"}}
	}
	file("head-chef", cxSaid(time.Now(), "A dinner for eighty, no nuts, in anything"))
	kitchen := file("kitchen", from("head-chef", "Cook the dinner"))
	other := file("other-cakes", from("kitchen", "Bake the cakes"))
	cakes := file("cakes", from("kitchen", "Bake the cakes, the other one is stuck"))

	_, parent, _ := readWhole(readCodex, originCodex, cakes)
	if len(parent) == 0 || !parent[0].human() || !strings.Contains(parent[0].Text, "no nuts") {
		t.Errorf("what they said at the top is not there: %+v", parent)
	}
	b, _ := parseBrief(dinnerBrief, nil)
	b.Holds = []Hold{{Rule: "No nuts", Quote: "no nuts, in anything"}, {Rule: "Use the old oven", Quote: "the old oven", By: "your task"}}
	long := time.Now().Add(-2 * hangs)
	os.Chtimes(other, long, long)
	change("codex", "kitchen", func(s *State) { s.Record, s.Active, s.Ended, s.N, s.Brief = kitchen, time.Now(), time.Now(), 1, b })
	change("codex", "other-cakes", func(s *State) { s.Record, s.Up, s.Active = other, kitchen, long })
	change("codex", "pastry", func(s *State) { s.Up, s.Active, s.Done = kitchen, long, true })
	st.reply.Store(dinnerBrief)
	st.write("cake.md")
	in := section(st.asked.Load().(string), "The session that launched it")
	if !strings.Contains(in, "The one that launched it: ") || !strings.Contains(in, "Launched by that one too: ") || !strings.Contains(in, "no sign of it for") || strings.Count(in, "Launched by") != 1 {
		t.Error("it does not see who is at it beside it:", in)
	}
	holds := ""
	for _, h := range st.state().Brief.Holds {
		holds += h.Rule + "|"
	}
	if s := st.state().Brief; holds != "No nuts|" || len(s.Owed) > 0 {
		t.Error("of what holds in the kitchen, their own words hold for the cakes too, and the dinner is still the kitchen's:", holds, s.Owed)
	}
}

// It goes on where another session left off, in a new record. What that one still owed them, this one owes, also when that one
// has launched it.
func TestGoesOnForAnother(t *testing.T) {
	for _, launched := range []bool{false, true} {
		st := onStage(t)
		b, _ := parseBrief(moveBrief, []Event{{Kind: "user", Text: "We have to open by March. Lease first."}})
		change("claude", "before-it", func(s *State) { s.N, s.Brief = 1, b })
		st.h.origin = func(string, []Event) ([]string, string) {
			before := filepath.Join(st.root, "before-it.jsonl")
			return []string{before}, map[bool]string{true: before}[launched]
		}
		st.reply.Store(`{"want":"The waiting room painted","bar":[{"must":"Painted white","there":"no"}],"size":"work","tell_them":"x"}`)
		st.call("news", Call{User: true, Text: "Now paint the waiting room"})
		st.busy.Wait()
		if s := st.state().Brief; len(s.Owed) != 1 || s.Owed[0].Must != "Open by March" || len(s.Holds) != 1 {
			t.Errorf("forgotten with the change of record, or there twice: %+v", s)
		}
	}
}

// A thread that was forked goes on in a record of its own, with the old rows copied or on top of the old file. What the old one
// still owed them and what they had set holds in there too. One that only went on in a new file owes nobody else's.
func TestForkOwesTheSame(t *testing.T) {
	for first, owes := range map[string]int{
		`"forked_from_id":"dinner-thread"`:                                  1,
		`"history_base":{"thread_id":"dinner-thread","end_byte_offset":%d}`: 1,
		`"history_base":{"thread_id":"s1","end_byte_offset":%d}`:            0,
		`"source":"vscode"`: 0,
	} {
		st := onCodex(t)
		day := filepath.Join(t.TempDir(), "sessions", "2031", "04", "05")
		os.MkdirAll(day, 0o755)
		file := func(name string, rows ...string) string {
			p := filepath.Join(day, "rollout-2031-04-05T06-00-00-"+name+".jsonl")
			os.WriteFile(p, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
			return p
		}
		old := file("dinner-thread", `{"type":"session_meta","payload":{"id":"dinner-thread"}}`, cxTyped("A dinner for eighty: no nuts, in anything"))
		file("s1", `{"type":"session_meta","payload":{"id":"s1"}}`, cxTyped("Name tags for the guests"))
		b, _ := parseBrief(dinnerBrief, nil)
		b.Holds = []Hold{{Rule: "No nuts", Quote: "no nuts, in anything"}, {Rule: "Use the old oven", Quote: "the old oven", By: "your task"}}
		change("codex", "dinner-thread", func(s *State) { s.Record, s.N, s.Brief = old, 1, b })
		if size, _ := os.Stat(old); strings.Contains(first, "%d") {
			first = fmt.Sprintf(first, size.Size())
		}
		st.path = file("s1_n9", `{"type":"session_meta","payload":{"id":"s1",`+first+`}}`)
		st.reply.Store(`{"want":"Music for the wedding","bar":[{"must":"The band is booked","there":"no"}],"size":"work","tell_them":"x"}`)
		st.call("news", Call{User: true, Text: "Now the band"})
		st.busy.Wait()
		if s := st.state().Brief; s.Want != "Music for the wedding" || len(s.Owed) != owes || len(s.Holds) != owes {
			t.Errorf("%s: owes %d, want %d: %+v", first, len(s.Owed), owes, s)
		}
	}
}

// Somebody takes over from a session that owes them fourteen things. All of them are in view and not only the first few. Of the
// others that one has launched, the first few do.
func TestAllThatIsLeft(t *testing.T) {
	st := onStage(t)
	var bar []Demand
	for i := range 14 {
		bar = append(bar, Demand{Must: fmt.Sprintf("Room %d has its lamps", i), There: "no"})
	}
	boss := filepath.Join(st.root, "the-boss.jsonl")
	st.h.origin = func(string, []Event) ([]string, string) { return nil, boss }
	for id, up := range map[string]string{"the-boss": "", "painters": boss} {
		change("claude", id, func(s *State) {
			s.Up, s.Active, s.Ended, s.N, s.Brief = up, time.Now(), time.Now(), 1, Brief{Want: "The clinic moved", Bar: bar}
		})
	}
	st.reply.Store(moveBrief)
	st.call("news", Call{Text: "Take over from me"})
	st.busy.Wait()
	up, beside, _ := strings.Cut(section(st.asked.Load().(string), "The session that launched it"), "Launched by that one too: ")
	if n := strings.Count(up, "has its lamps"); n != 14 || strings.Contains(up, " more") {
		t.Errorf("%d of 14: %s", n, up)
	}
	if n := strings.Count(beside, "has its lamps"); n != 3 || !strings.Contains(beside, "and 11 more") {
		t.Errorf("%d of the one beside it: %s", n, beside)
	}
}

// Each of their messages counts, also two that were thought about in one go: the last one may correct it.
func TestEachMessageCounts(t *testing.T) {
	st := onStage(t)
	st.reply.Store(strings.Replace(moveBrief, `"size"`, `"again":true,"size"`, 1))
	change("claude", "s1", func(s *State) { s.Beat = time.Now() }) // somebody is at it already
	st.call("news", Call{User: true, Text: "Move the clinic."})
	st.call("news", Call{User: true, Text: "By March, I told you."})
	change("claude", "s1", func(s *State) { s.Beat = time.Time{} })
	st.write("todo.md")
	st.busy.Wait()
	if b, _ := os.ReadFile(tallyFile()); string(b) != "01" {
		t.Errorf("two messages, the second a correction: %q", b)
	}
}
