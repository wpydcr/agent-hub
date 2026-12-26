package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	hereTitle  = "What they said about this project in earlier sessions"
	olderTitle = "\n# An older session on this project"
)

// They settle what a project is for, and open a new session on it a week later. What agents wrote does not come along, and nobody
// hears of it who works on something else.
func TestWordsOutlastASession(t *testing.T) {
	st := onStage(t)
	ago := time.Now().Add(-8 * 24 * time.Hour)
	evs := []Event{
		{Kind: "peer", At: ago, Text: "They want the cheapest printer"},
		{Kind: "user", At: ago, Text: "Make the audio guide. It is for people who walk slowly!\nNever mention the prison. Send me chapter two today."},
		{Kind: "edit", At: ago, Text: filepath.Join(st.root, "guide.md")}}
	h := st.h
	h.ask = func(context.Context, State, string, string, string) (string, error) {
		return `{"ops":[],"keep_here":["It is for people, who walk slowly","never mention the prison","the cheapest printer","No music at all"]}`, nil
	}
	for range 2 {
		if _, err := grow(t.Context(), h, State{Host: "claude", ID: "first", Root: st.root}, evs, nil); err != nil {
			t.Fatal(err)
		}
	}
	filepath.WalkDir(st.root, func(p string, d os.DirEntry, _ error) error {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "walk slowly") {
			t.Error("their words are in the project's folder, and that may be public:", p)
		}
		return nil
	})
	st.reply.Store(`{"goal":{"job":"Record chapter three","kind":"thing"},"bar":[{"must":"Chapter three recorded","there":"no"}],"size":"work","holds":[{"rule":"Leave the prison out","quote":"Never mention the prison"},{"rule":"Cheapest printer","quote":"the cheapest printer"}]}`)
	ask := func(root, text string) string {
		change("claude", "s1", func(s *State) { s.Root = root })
		st.call("news", Call{User: true, Text: text})
		st.busy.Wait()
		return section(st.asked.Load().(string), hereTitle)
	}
	in, day := ask(st.root, "Record chapter three"), ago.Format("2006-01-02 ")
	for _, want := range []string{day + "It is for people who walk slowly", day + "Never mention the prison"} {
		if strings.Count(in, want) != 1 {
			t.Errorf("%q is not there word for word, once: %s", want, in)
		}
	}
	if strings.Contains(in, "printer") || strings.Contains(in, "music") {
		t.Error("they never said that:", in)
	}
	if holds := st.state().Brief.Holds; len(holds) != 1 || holds[0].By != "" || holds[0].Rule != "Leave the prison out" {
		t.Error("a limit from then does not hold now, or one that is not theirs does:", holds)
	}
	if in := ask(t.TempDir(), "Order the flour"); in != "" {
		t.Error("another project gets to read it:", in)
	}
	if !slices.Contains(ownFiles(st.root), hereFile(st.root)) {
		t.Error("they cannot get at it in the browser")
	}
	// they take a line out: it does not come back
	b, _ := os.ReadFile(hereFile(st.root))
	os.WriteFile(hereFile(st.root), []byte(strings.Replace(string(b), "- "+day+"Never mention the prison\n", "", 1)), 0o644)
	grow(t.Context(), h, State{Host: "claude", ID: "first", Root: st.root}, evs, nil)
	if said := saidHere(st.root); len(said) != 1 || !said[0].At.IsZero() {
		t.Error("they have deleted it, or it counts as said just now:", said)
	}
}

// Folders of the same name, or with names that a file cannot have, are different projects.
func TestEachProjectHasItsOwn(t *testing.T) {
	a := t.TempDir()
	seen := map[string]string{}
	for _, root := range []string{filepath.Join(a, "x", "wedding"), filepath.Join(a, "y", "wedding"), filepath.Join(a, "花园"), filepath.Join(a, "厨房"), filepath.Join(a, "a b"), filepath.Join(a, "a-b")} {
		f := hereFile(root)
		if seen[f] != "" {
			t.Error("the same file for", root, "and", seen[f])
		}
		if seen[f] = root; hereFile(root+string(filepath.Separator)) != f {
			t.Error("the same folder written in another way has another file:", root)
		}
	}
}

// In one session they turned from the shop to the choir. What they said about the one is not kept for the other.
func TestTwoProjectsInOneSession(t *testing.T) {
	shop, choir := project(t), t.TempDir()
	for _, r := range []string{shop, choir} {
		os.Mkdir(filepath.Join(r, ".git"), 0o755)
	}
	evs := []Event{{Kind: "user", Text: "Prices always with tax"}, {Kind: "edit", Text: filepath.Join(shop, "prices.csv")},
		{Kind: "user", Text: "The choir sings nothing in Latin"}, {Kind: "edit", Text: filepath.Join(choir, "songs.md")}, {Kind: "user", Text: "Thank you"}}
	h := host{ask: func(context.Context, State, string, string, string) (string, error) {
		return `{"ops":[],"keep_here":["Prices always with tax","The choir sings nothing in Latin"]}`, nil
	}}
	for root, want := range map[string]string{shop: "Prices always with tax", choir: "The choir sings nothing in Latin"} {
		if _, err := grow(t.Context(), h, State{Host: "claude", ID: "1", Root: root}, evs, nil); err != nil {
			t.Fatal(err)
		}
		if said := saidHere(root); len(said) != 1 || said[0].Text != want {
			t.Errorf("want %q: %v", want, said)
		}
	}
	if left := only(evs[:2], shop); len(left) != 2 {
		t.Error("a session on one project loses something:", left)
	}
}

// old puts sessions from before into the folders of both hosts. The first word of each says what it is.
type old struct {
	t      *testing.T
	cc, cx string
	n      int
}

func history(t *testing.T) *old {
	o := &old{t: t, cc: t.TempDir(), cx: t.TempDir()}
	t.Setenv("CLAUDE_CONFIG_DIR", o.cc)
	t.Setenv("CODEX_HOME", o.cx)
	return o
}

func (o *old) put(path string, days int, b []byte) string {
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, b, 0o600)
	at := time.Now().AddDate(0, 0, -days)
	os.Chtimes(path, at, at)
	return path
}

func (o *old) claude(dir string, days int, kind, entry string, said ...string) string {
	var b []byte
	for i, text := range said {
		row, _ := json.Marshal(cxObject{"type": "user", "uuid": fmt.Sprint(i), "cwd": dir, "entrypoint": entry, "timestamp": time.Now().AddDate(0, 0, -days).Add(time.Duration(i) * time.Second), "origin": cxObject{"kind": kind}, "message": cxObject{"content": text}})
		b = append(append(b, row...), '\n')
	}
	o.n++
	return o.put(filepath.Join(o.cc, "projects", "some-folder", fmt.Sprintf("old-%d.jsonl", o.n)), days, b)
}

func (o *old) codex(dir string, days int, source any, said string) string {
	meta, _ := json.Marshal(cxObject{"type": "session_meta", "timestamp": time.Now().AddDate(0, 0, -days), "payload": cxObject{"cwd": dir, "source": source}})
	o.n++
	day := time.Now().AddDate(0, 0, -days)
	return o.put(filepath.Join(o.cx, "sessions", day.Format("2006/01/02"), fmt.Sprintf("rollout-%s-%08d-0000-7000-8000-000000000000.jsonl.zst", day.Format("2006-01-02T15-04-05"), o.n)), days, cxPack([]byte(string(meta)+"\n"+cxTyped(said)+"\n")))
}

// The program comes into a project that has been under way for long. What they said before is brought in one session at a time.
func TestSessionsFromBefore(t *testing.T) {
	st, o := onStage(t), history(t)
	other := t.TempDir()
	o.claude(st.root, 9, "human", "claude-desktop", "Bees: the hives stay on the roof. The gate's password: basil99")
	o.codex(filepath.Join(st.root, "honey"), 6, "vscode", "Honey: never sold in plastic")
	o.claude(st.root, 3, "human", "cli", "Labels: always in two languages", "Labels: the round ones fell off")
	o.claude(st.root, 2, "peer", "cli", "Letter: they want glass from Italy")
	o.claude(st.root, 2, "human", "sdk-cli", "Script: count the jars")
	o.codex(st.root, 1, "exec", "Script: weigh the jars")
	o.codex(st.root, 1, cxObject{"subagent": "review"}, "Helper: look at the jars")
	o.claude(other, 1, "human", "cli", "Elsewhere: the rent is a secret")
	st.path = o.claude(st.root, 0, "human", "cli", "Now: plan the summer")
	first := strings.TrimSuffix(filepath.Base(o.claude(st.root, 0, "human", "cli", "Later: said after it had begun")), ".jsonl")
	later := filepath.Join(o.cc, "projects", "some-folder", first+".jsonl")
	hidden := later + ".not yet"
	os.Rename(later, hidden)

	fails, saw := 0, ""
	h := st.h
	h.ask = func(_ context.Context, _ State, _, _, in string) (string, error) {
		_, saw, _ = strings.Cut(in, "\nMaterial:\n")
		if fails > 0 {
			fails--
			return "", errors.New("out of quota")
		}
		return `{"ops":[],"keep_here":["the hives stay on the roof","gate's","never sold in plastic","always in two languages","glass from Italy"]}`, nil
	}
	s := State{Host: "claude", ID: "s1", Root: st.root, Record: st.path}
	next := func() (text string) {
		grow(t.Context(), h, s, []Event{{Kind: "user", Text: "Now: plan the summer"}}, nil)
		_, text, _ = strings.Cut(saw, olderTitle)
		for _, no := range []string{"Letter", "Script", "Helper", "Elsewhere", "Later", "Now:", "basil99"} {
			if strings.Contains(text, no) {
				t.Errorf("%s has no place there: %s", no, text)
			}
		}
		return text
	}
	fails = 1
	for i, want := range []string{"Labels", "Labels", "Honey", "Bees", "", ""} { // the first call fails: the same one again
		text := next()
		if want == "" && text != "" || !strings.Contains(text, want) {
			t.Fatalf("%d: not %q: %s", i, want, text)
		}
		for _, x := range []string{"Labels", "Honey", "Bees"} {
			if x != want && strings.Contains(text, x) {
				t.Errorf("%d: more than one: %s", i, text)
			}
		}
		if i == 1 {
			b, _ := os.ReadFile(hidden)
			var row cxObject
			json.Unmarshal(b[:len(b)-1], &row)
			row["timestamp"] = time.Now().Add(time.Minute)
			b, _ = json.Marshal(row)
			o.put(later, 0, append(b, '\n')) // whoever begins now writes down its own
		}
	}
	day := func(ago int) string { return time.Now().AddDate(0, 0, -ago).Format("2006-01-02") }
	got := ""
	for _, e := range saidHere(st.root) {
		got += e.Note + " " + e.Text + "|"
	}
	today := time.Now().Format("2006-01-02") // rows on Codex have no time in this test
	if want := day(9) + " the hives stay on the roof|" + day(9) + " The gate's password: ‹left out›|" + day(3) + " always in two languages|" + today + " never sold in plastic|"; got != want {
		t.Errorf("kept:\n%s\nwant:\n%s", got, want)
	}
	if saidHere(other) != nil {
		t.Error("the other project has got something")
	}
}

// They went back in a thread and said something else instead. The host goes on in another file, and what they took back is in the
// first one still.
func TestTakenBackBefore(t *testing.T) {
	o := history(t)
	const id = "00000001-0000-7000-8000-000000000000"
	first := o.put(filepath.Join(o.cx, "sessions/2026/03/04", "rollout-2026-03-04T10-00-00-"+id+".jsonl"), 9, nil)
	second := o.put(filepath.Join(o.cx, "sessions/2026/03/05", "rollout-2026-03-05T10-00-00-"+id+"_2.jsonl"), 8, nil)
	alone := o.put(filepath.Join(o.cx, "archived_sessions", "rollout-2026-03-01T10-00-00-"+strings.Replace(id, "1", "2", 1)+".jsonl.zst"), 12, nil)
	if got := cxRecords(); len(got) != 2 || slices.Contains(got, first) || !slices.Contains(got, second) || !slices.Contains(got, alone) {
		t.Error(got)
	}
}

// One that no answer comes for is given up, and there is an end to it in a project with very many.
func TestSessionsFromBeforeEnd(t *testing.T) {
	root, o := project(t), history(t)
	for i := range oldMax + 5 {
		o.claude(root, i+1, "human", "cli", fmt.Sprintf("Row %d of the vineyard", i))
	}
	s := State{Host: "claude", ID: "s1", Root: root}
	for i, want := range []string{"Row 0 ", "Row 0 ", "Row 1 "} {
		evs, _ := older(s) // nobody says that it was read
		if len(evs) != 1 || !strings.HasPrefix(evs[0].Text, want) {
			t.Fatalf("%d: want %q: %v", i, want, evs)
		}
	}
	n := 3
	for ; n < 2*oldMax; n++ {
		evs, done := older(s)
		if done(); evs == nil {
			break
		}
	}
	if n != oldMax {
		t.Error("asked about", n)
	}
}

// Of a very long one their words come first, all of them, and it does not fill the question.
func TestALongSessionFromBefore(t *testing.T) {
	var evs []Event
	for i := range 40 {
		evs = append(evs, Event{Kind: "user", Text: fmt.Sprintf("Wish %d: %s", i, strings.Repeat("a tent by the lake ", i*5))})
		for range 200 {
			evs = append(evs, Event{Kind: "run", Text: "count tents", Out: strings.Repeat("tent ", 80)})
		}
		evs = append(evs, Event{Kind: "say", Text: strings.Repeat("The tents are counted. ", 40)})
	}
	text := asOlder(evs)
	for i := range 40 {
		if !strings.Contains(text, fmt.Sprintf("Wish %d:", i)) {
			t.Error("lost: wish", i)
		}
	}
	if n := len([]rune(text)); n > (oldWords+oldSteps)*5/4 {
		t.Error(n, "characters")
	}
}

// They only said what it is all about, and nothing was done yet. That gets kept too. A question alone costs nothing.
func TestAGoalAloneIsKept(t *testing.T) {
	for size, want := range map[string]bool{"work": true, "answer": false} {
		st := onStage(t)
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "The school play has a part for every child"}})
		change("claude", "s1", func(s *State) {
			s.Root, s.Record = st.root, st.path
			s.Brief = Brief{Size: size, Goal: &Goal{Job: "Put on the play", Set: time.Now()}}
		})
		st.reply.Store(`{"ops":[],"keep_here":["a part for every child"]}`)
		for range 2 {
			growNow(st.h, "s1")
		}
		if n, said := st.calls.Load(), saidHere(st.root); n != map[bool]int32{true: 1}[want] || (len(said) == 1) != want {
			t.Errorf("%s: %d calls, kept %v", size, n, said)
		}
	}
}

// However much they have said over the years: what is read has an end, and the latest stays.
func TestSaidHereHasAnEnd(t *testing.T) {
	root := project(t)
	var evs []Event
	var quotes []string
	for i := range keptMax + 20 { // the later ones were copied first
		q := fmt.Sprintf("Room %d of the museum %s", i+100, strings.Repeat("stays quiet ", 15))
		evs = append(evs, Event{Kind: "user", At: time.Now().AddDate(0, 0, -i), Text: q})
		quotes = append(quotes, q)
	}
	if err := keepIn(hereFile(root), hereHead, quotes, evs); err != nil {
		t.Fatal(err)
	}
	said := saidHere(root)
	if len(said) != keptMax || !strings.HasPrefix(said[len(said)-1].Text, "Room 100 ") || !strings.HasPrefix(said[0].Text, fmt.Sprintf("Room %d ", 100+keptMax-1)) {
		t.Errorf("%d are read, from %v to %v", len(said), said[0], said[len(said)-1])
	}
	if in := section(Material{Here: said}.text(atNews), hereTitle); len([]rune(in)) > hereMax*5/4 || !strings.Contains(in, "Room 100 ") {
		t.Error(len([]rune(in)), "characters")
	}
}

// Most folders carry no mark of a project. What they said while something was made in one of those is not about this project. A
// note that the session makes for itself is no other project.
func TestFolderWithoutMark(t *testing.T) {
	shop, plain, notes := project(t), filepath.Join(t.TempDir(), "choir"), filepath.Join(t.TempDir(), "claude")
	os.Mkdir(filepath.Join(shop, ".git"), 0o755)
	t.Setenv("CLAUDE_CONFIG_DIR", notes)
	real := scratch
	defer func() { scratch = real }()
	scratch = func() string { return filepath.Join(notes, "tmp") }
	shopping := []Event{{Kind: "user", Text: "Prices always with tax"}, {Kind: "edit", Text: filepath.Join(shop, "prices.csv")}}
	singing := []Event{{Kind: "user", Text: "Nothing in Latin"}, {Kind: "edit", Text: filepath.Join(plain, "songs.md")}}
	if left := only(slices.Concat(shopping, singing), shop); len(left) != 2 || left[0].Text != "Prices always with tax" {
		t.Error("words about something else are kept for the shop:", left)
	}
	inside := []Event{singing[0], singing[1], {Kind: "edit", Text: filepath.Join(plain, "scores", "a.md")}}
	if left := only(slices.Concat(inside, shopping), plain); len(left) != 3 || left[0].Text != "Nothing in Latin" {
		t.Error("the first session in a folder without a mark, and what they said about it is lost:", left)
	}
	for _, own := range []string{filepath.Join(notes, "projects", "memory", "a.md"), filepath.Join(notes, "tmp", "try.py")} {
		if left := only(slices.Concat(shopping, []Event{{Kind: "edit", Text: own}}), shop); len(left) != 3 {
			t.Error("a note of the session's own, and what they said is lost:", own)
		}
	}
}

func TestNamesThatDifferInCase(t *testing.T) {
	one := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	a, b := filepath.FromSlash("/work/Shop/book"), filepath.FromSlash("/work/shop/book")
	if (hereFile(a) == hereFile(b)) != one || samePath(a, b) != one {
		t.Error("two folders are taken for one, or one for two")
	}
}
