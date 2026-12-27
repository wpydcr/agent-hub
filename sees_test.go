package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// What the outsider gets to see. Each of these was missing when it judged somebody's real work.

func section(in, title string) string {
	_, in, _ = strings.Cut(in, "# "+title)
	in, _, _ = strings.Cut(in, "\n\n# ")
	return in
}

// It sees what came of its own earlier looks: what it told the session to stop, where it sent it, what it struck off.

// They grumble in the session next door. What they say there counts here too, and says where it was said.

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

// packs is what a program does that hands a script on to PowerShell.
func packs(script string) string {
	var b []byte
	for _, c := range utf16.Encode([]rune(script)) {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Everything it runs goes through a program that takes scripts packed. What the script does is there to be read, in both hosts,
// and a secret in it is not.
func TestPackedScript(t *testing.T) {
	wrap := func(script string) string {
		return ". 'C:\\Shop\\run.ps1' -Session 'till' -EncodedScript '" + packs(script) + "'; exit $code"
	}
	hosts := map[string]func(any) []Event{
		"codex": func(cmd any) []Event {
			st := onCodex(t)
			st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "CommandExecution", "id": "x1", "command": cmd, "status": "completed", "exit_code": 0, "aggregated_output": "ok"}}})
			evs, _, _ := readWhole(codex.read, codex.origin, st.path)
			return evs
		},
		"codex call": func(cmd any) []Event {
			st := onCodex(t)
			arg, _ := json.Marshal(cxObject{"cmd": cmd})
			st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call", "name": "exec_command", "call_id": "x1", "arguments": string(arg)}})
			evs, _, _ := readWhole(codex.read, codex.origin, st.path)
			return evs
		},
		"claude": func(cmd any) []Event {
			in := map[string]any{"command": cmd}
			return ccCall(ccBlock{Name: "PowerShell", Input: in}, time.Now())
		},
	}
	key := "Zk4v9Qm2Lx8Rt6Wp1Ns7Yb3HcAbCdEf12Gh5Jk8Mn3Pq7St0Uv4Wx9Yz6Ba1Dc5e" // as many letters as a packed script could have
	for name, c := range map[string]struct {
		cmd         any
		shows, not  string
		onlyInCodex bool
	}{
		"a film":            {cmd: wrap("Set-Location film\npython cut.py scene4.mov"), shows: "python cut.py scene4.mov"},
		"other letters":     {cmd: wrap("Get-Content 搬家清单.md\nCopy-Item 搬家清单.md D:/new-city"), shows: "Copy-Item 搬家清单.md"},
		"beside it":         {cmd: wrap("Get-Content menu.csv") + "; Remove-Item guests.csv", shows: "Remove-Item guests.csv"},
		"PowerShell's own":  {cmd: "powershell -NoProfile -enc " + packs("Get-Content report.md -Tail 5"), shows: "Get-Content report.md -Tail 5"},
		"in three":          {cmd: []string{"powershell", "-EncodedCommand", packs("Get-Content report.md -Tail 5")}, shows: "Get-Content report.md -Tail 5", onlyInCodex: true},
		"a password in it":  {cmd: wrap("$password = 'tulip-7'\n./publish.ps1 menu.html"), shows: "publish.ps1 menu.html", not: "tulip-7"},
		"a key":             {cmd: "./pay.exe -extra " + key, shows: "pay.exe -extra " + leftOut, not: key[:20]},
		"a letter for it":   {cmd: wrap("sqlcmd -S till -U mia -P tulip-7 -Q 'SELECT 1'"), shows: "SELECT 1", not: "tulip-7"},
		"stuck to it":       {cmd: wrap("mysqldump -u mia -ptulip-7 shop > shop.sql"), shows: "shop.sql", not: "tulip-7"},
		"after the port":    {cmd: wrap("plink -P 2222 -pw tulip-7 mia@till reboot"), shows: "mia@till reboot", not: "tulip-7"},
		"made secure":       {cmd: wrap("$p = ConvertTo-SecureString 'tulip-7' -AsPlainText -Force; ./door.ps1"), shows: "door.ps1", not: "tulip-7"},
		"a packed password": {cmd: "./pay.exe -EncodedPassword " + packs("my tulip dress is red"), shows: "pay.exe", not: "tulip"},
		"password in three": {cmd: []string{"pay.exe", "-password", packs("my tulip dress is red")}, shows: leftOut, not: "tulip", onlyInCodex: true},
		"one in another":    {cmd: wrap("powershell -EncodedCommand " + packs("Remove-Item guests.csv")), shows: "Remove-Item guests.csv"},
		"short":             {cmd: wrap("del cv.doc"), shows: "del cv.doc"},
		"among others":      {cmd: "Set-Location D:/Shop/spring/menus\n$ErrorActionPreference = 'Stop'\n" + wrap("Get-Date") + "\nCopy-Item draft.csv backup.csv\nRemove-Item guests.csv\nCopy-Item final.csv published.csv\nWrite-Output 'Finished'", shows: "Remove-Item guests.csv"},
		"packed, no script": {cmd: "./pay.exe --password " + packs("my tulip dress is red"), shows: "pay.exe", not: "tulip"},
		"nothing packed":    {cmd: "python make.py guests.csv -o menu.csv", shows: "python make.py guests.csv -o menu.csv"},
	} {
		for host, read := range hosts {
			if c.onlyInCodex && host != "codex" {
				continue
			}
			evs := append([]Event{{Kind: "user", At: time.Now(), Text: "Go on"}}, read(c.cmd)...)
			in := veil(Material{Events: evs}.text(atTimer))
			if !strings.Contains(in, c.shows) {
				t.Errorf("%s, %s: nobody sees what it ran: %s", host, name, section(in, "The session's latest actions"))
			}
			if c.not != "" && strings.Contains(in, c.not) {
				t.Errorf("%s, %s: it goes out: %s", host, name, section(in, "The session's latest actions"))
			}
		}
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
	st.call("news", Call{User: true, Text: "Move the clinic. We have to open by March. The key is " + key})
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

// Opened among the tools, it works on the exhibition. That project's map is the one it needs, and that is where
// its results go, also after its memory was cut down.

// Whether it does any good to send a session back shows in the log.

// They ask, and it stops without a word. That is no answer.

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
	if want, project := strings.Index(a.Tell, "What they want: Move the clinic"), strings.Index(a.Tell, "# The project\n"); want < 0 || project < want {
		t.Error("the map comes before what they want:", want, project)
	}
}

// They answer in a dialog and turn everything round with it. That is their word like any other.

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

// A session works where it changes files. What it runs may lie anywhere, it may put something right next door and come back,
// and its memory may be cut down: its results go to the project it is at work on, and only a change next door gets the map there.

// The chef opened a session for the kitchen, the kitchen one for the cakes. What was said to the chef holds for
// the cakes, and whoever makes them has to know that somebody else is at it already and how that is going.

// It goes on where another session left off, in a new record. What that one still owed them, this one owes, also when that one
// has launched it.

// A thread that was forked goes on in a record of its own, with the old rows copied or on top of the old file. What the old one
// still owed them and what they had set holds in there too. One that only went on in a new file owes nobody else's.

// Somebody takes over from a session that owes them fourteen things. All of them are in view and not only the first few. Of the
// others that one has launched, the first few do.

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
