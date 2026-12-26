package main

import (
	"context"
	"encoding/json"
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
	hereTitle = "What they said about this project in earlier sessions"
)

// They settle what a project is for, and open a new session on it a week later. What agents wrote does not come along, and nobody
// hears of it who works on something else.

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
	h := host{ask: func(context.Context, State, string, string, string, string) (string, error) {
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

// A new session keeps only its own brief. Its parent and earlier records cannot replace its goal or limits.
func TestNewSessionDoesNotInheritBrief(t *testing.T) {
	want := Brief{Goal: &Goal{Job: "Current result"}, Want: "Current result", Owed: []Demand{{Must: "Current evidence"}}, Holds: []Hold{{Rule: "Current limit"}}}
	s := State{Brief: want}
	s.inherit([]string{"/old/session.jsonl"}, "/old/parent.jsonl")
	if s.Brief.Goal == nil || s.Brief.Goal.Job != "Current result" || s.Brief.Want != "Current result" || len(s.Brief.Owed) != 1 || len(s.Brief.Holds) != 1 {
		t.Fatalf("new session brief was replaced: %+v", s.Brief)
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

// What they said for all their work stands in front of the outsider as their words. When it quotes them, they are.
