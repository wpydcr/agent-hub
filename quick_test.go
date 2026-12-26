package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A record can have hundreds of megabytes, and as many again above it. Somebody waits for all of it to be read.

// meet lets nobody go on before a second one is there too, for five seconds at most.
func meet() (come func()) {
	var in atomic.Int32
	both := make(chan bool)
	return func() {
		if in.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(5 * time.Second):
		}
	}
}

func TestRowsSideBySide(t *testing.T) {
	come := meet()
	began := time.Now()
	var got []string
	inTurn(func(line func([]byte)) {
		for i := range 40 {
			line([]byte(fmt.Sprintf("%02d%s", i, strings.Repeat(" ", 1<<18))))
		}
	}, func(b []byte) (string, bool) {
		if come(); b[1] == '0' { // the first of each piece take longest
			time.Sleep(20 * time.Millisecond)
		}
		return string(b[:2]), b[1] != '3'
	}, func(s string) { got = append(got, s) })
	if time.Since(began) > 4*time.Second {
		t.Error("one after the other")
	}
	if len(got) != 36 || !slices.IsSorted(got) {
		t.Error("not in the order they stand in, or some are missing:", got)
	}
}

func TestRecordsSideBySide(t *testing.T) {
	come := meet()
	began := time.Now()
	evs, parent, err := readWhole(func(path string, _ int64) ([]Event, int64, error) {
		come()
		return []Event{{Kind: "user", Text: "Move the piano to " + path}, {Kind: "run", Text: "measure the stairs"}}, 0, nil
	}, func(path string, _ []Event) ([]string, string) {
		return nil, map[string]string{"the hall": "the attic"}[path]
	}, "the hall")
	if err != nil || time.Since(began) > 4*time.Second {
		t.Error("the one above is read only when this one is through:", err)
	}
	if len(evs) != 2 || len(parent) != 1 || parent[0].Text != "Move the piano to the attic" {
		t.Errorf("of the one above only what was said counts: %+v %+v", evs, parent)
	}
}

// All that a model has seen so far is written down again each time its memory is cut down. None of that is taken apart.
func TestCutDownRowIsNotTakenApart(t *testing.T) {
	r, ok := cxApart([]byte(`{"timestamp":"2031-04-05T06:00:00Z","ordinal":7,"type":"compacted","payload":{"message":"","replacement_history":[{"no end`))
	if !ok || r.Type != "compacted" || r.Timestamp.Year() != 2031 {
		t.Errorf("%v %+v", ok, r)
	}
}

// Who sent out a session stands at its beginning, and it may be long.
func TestSenderStandsAtTheBeginning(t *testing.T) {
	day := filepath.Join(t.TempDir(), "sessions", "2031", "04", "05")
	os.MkdirAll(day, 0o755)
	file := func(id string, rows ...string) string {
		p := filepath.Join(day, "rollout-2031-04-05T06-00-00-"+id+".jsonl")
		os.WriteFile(p, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
		return p
	}
	letter := func(from string) string {
		return `{"type":"response_item","payload":{"type":"function_call_output","name":"create_thread","output":"<codex_delegation><source_thread_id>` + from + `</source_thread_id><input>Tune it</input></codex_delegation>"}}`
	}
	first, second := file("mover", cxTyped("Move the piano")), file("cook", cxTyped("Soup for ten"))
	kid := file("tuner", `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Ready"}]}}`, letter("mover"), letter("cook"))
	if _, up := originCodex(kid, nil); up != first {
		t.Error("sent out by", up, "and not by", second)
	}
	if _, up := originCodex(first, nil); up != "" {
		t.Error("the user has opened it, and not", up)
	}
	if n := len(cxBegins(kid)); n != 2 {
		t.Error("it has read on after that:", n)
	}
}

// On Codex nobody clears a conversation.
func TestNothingClearedOnCodex(t *testing.T) {
	path := cxSample(t, cxTyped("Tune the piano"))
	State{Host: "codex", ID: "s1", Record: path}.around(nil)
	if _, looked := ccPlaces.Load(path); looked {
		t.Error("it has gone through all of the record for that")
	}
}

func TestTail(t *testing.T) {
	for _, s := range []string{"", "  ", "note", "  the last bar  \n", "Klavier für Zürich", "钢琴搬到阁楼", "a\xffb\xfe"} {
		for n := range 9 {
			r := []rune(strings.TrimSpace(s))
			if want := string(r[max(0, len(r)-n):]); tail(s, n) != want {
				t.Errorf("%q, %d: %q and not %q", s, n, tail(s, n), want)
			}
		}
	}
}

// What nobody has called for the app has put there: a letter, a goal, a timer.
func TestPutThereByTheApp(t *testing.T) {
	put := func(name, text string) string {
		return `{"type":"response_item","payload":{"type":"function_call_output","name":"` + name + `","output":"` + text + `"}}`
	}
	evs := cxRead(t, cxSample(t, cxTyped("Tune the piano"),
		put("goal_objective", "It is in tune"),
		put("send_message_to_thread", "<codex_delegation><source_thread_id>s9</source_thread_id><input>The stairs are free</input></codex_delegation>"),
		put("automation_run", "<heartbeat><instructions>Look at the strings</instructions></heartbeat>")))
	if len(evs) != 4 || evs[1].Kind != "goal" || evs[1].Text != "It is in tune" || evs[2].Kind != "peer" || evs[2].From != "s9" || evs[2].Text != "The stairs are free" || evs[3].Kind != "timer" || evs[3].Text != "Look at the strings" {
		t.Errorf("%+v", evs)
	}
}
