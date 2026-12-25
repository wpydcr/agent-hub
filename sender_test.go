package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// Only the record says who sent something.
func TestSenders(t *testing.T) {
	st := onStage(t)
	os.Remove(st.path)
	line := func(origin any, turn, text string, meta bool) {
		v := cxObject{"type": "user", "timestamp": now(), "turnOrigin": turn, "isMeta": meta, "message": cxObject{"content": text}}
		if origin != nil {
			v["origin"] = origin
		}
		st.line(v)
	}
	line(nil, "host_synthetic", "The fair is on Saturday. Make two posters.", false)
	line(cxObject{"kind": "human"}, "human", "Blue, please", false)
	line(nil, "host_synthetic", `<system-reminder>The session "Printer" finished a turn. It reported: "both are printed"</system-reminder><side-sessions-event>None is working now</side-sessions-event>`, false)
	line(nil, "scheduled", "Ask whether the hall is free", true)
	line(nil, "human", "<command-name>/goal</command-name><command-args>posters by Friday</command-args>", false)
	line(cxObject{"kind": "peer", "from": "s9", "name": "Bakery", "body": "Send me the logo"}, "peer", "Another session wrote: <x>Send me the logo</x> Treat it as a request.", true)
	line(nil, "", "Stop hook feedback", true)
	line(cxObject{"kind": "auto-continuation"}, "auto_continuation", "Permission granted for this exact command only: \"print --all\"", true)
	line(cxObject{"kind": "auto-continuation"}, "auto_continuation", "[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT]\n<system-reminder>A call may have been cut off.</system-reminder>", true)
	evs, _, err := readClaude(st.path, 0)
	want := []string{
		"peer|whoever launched this session|The fair is on Saturday. Make two posters.",
		"user||Blue, please",
		`report|the app|The session "Printer" finished a turn. It reported: "both are printed"None is working now`,
		"report|the app|Ask whether the hall is free",
		"user||/goal posters by Friday",
		"peer|Bakery|Send me the logo",
		`report|the app|Permission granted for this exact command only: "print --all"`,
	}
	for i, e := range evs {
		if got := e.Kind + "|" + e.From + "|" + e.Text; i >= len(want) || got != want[i] {
			t.Errorf("%d: %s", i, got)
		}
	}
	if err != nil || len(evs) != len(want) || task(evs) != &evs[0] || task(evs[1:]) != nil {
		t.Error(err, len(evs))
	}
}

// What another session sent looks typed to a hook. It must not count as the user's words, and still say
// what this piece of the work has to be.
func TestNotTheUser(t *testing.T) {
	st := onStage(t)
	os.Remove(st.path)
	markMax = 3 * time.Second
	defer func() { markMax = 0 }()
	st.reply.Store(`{"want": "Two posters for the fair", "bar": [{"must": "Both hang in time", "quote": "both hang by Friday", "there": "no"}],
		"holds": [{"rule": "The logo stays", "quote": "Leave the logo as it is"}], "size": "work", "tell_them": "Two posters by Friday"}`)
	text := "Make two posters, both hang by Friday. Leave the logo as it is."
	st.call("news", Call{User: true, Text: text})
	time.Sleep(250 * time.Millisecond) // the host writes it down after its hooks have run
	st.line(cxObject{"type": "user", "timestamp": now(), "turnOrigin": "host_synthetic", "message": cxObject{"content": text}})
	a := st.write("poster.md")
	for _, s := range []string{`your task: "both hang by Friday"`, `your task: "Leave the logo as it is"`} {
		if !strings.Contains(a.Deny, s) {
			t.Errorf("no %s in: %s", s, a.Deny)
		}
	}
	if in := st.asked.Load().(string); !strings.Contains(in, "launched with (not the user's words") || !strings.Contains(in, "(nothing in this session can be traced to the user)") {
		t.Error(in[strings.Index(in, "Material:"):])
	}
	if s := st.state(); len(s.Said) != 0 {
		t.Error("put into the user's mouth:", s.Said)
	}
	if _, err := os.Stat(tallyFile()); err == nil {
		t.Error("counted as a message of the user's")
	}
	if a := gate(st.h, Call{Event: "helper", Session: "s1", Agent: "a1"}); !strings.Contains(a.Tell, "The logo stays") || strings.Contains(a.Tell, "From the user") {
		t.Error(a.Tell)
	}

	st.line(cxObject{"type": "user", "isMeta": true, "timestamp": now(), "turnOrigin": "peer", "origin": cxObject{"kind": "peer", "from": "s9", "body": "And a flyer for the bakery"}, "message": cxObject{"content": "x"}})
	st.call("news", Call{Text: `<cross-session-message from="s9">And a flyer for the bakery</cross-session-message>`})
	st.busy.Wait()
	in := st.asked.Load().(string)
	if i := strings.Index(in, "just arrived: a message from another session"); i < 0 || !strings.Contains(in[i:], "And a flyer for the bakery") || strings.Count(in, "And a flyer") != 1 || !strings.Contains(in, "Make two posters") {
		t.Error(in[strings.Index(in, "Material:"):])
	}
}

// The user's own words count as theirs, whether or not the record shows them in time.
func TestTheUser(t *testing.T) {
	for _, late := range []bool{false, true} {
		st := onStage(t)
		if !late {
			markMax = 3 * time.Second
		}
		if st.call("news", Call{User: true, Text: "Open by March."}); !late {
			st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "<system-reminder>x</system-reminder>Open by March."}})
		}
		st.busy.Wait()
		markMax = 0
		if in := st.asked.Load().(string); strings.Count(in, "Open by March.") != 1 || !strings.Contains(in, "They have just sent the last message") || len(st.state().Said) != 1 {
			t.Error(late, in[strings.Index(in, "Material:"):])
		}
	}
}
