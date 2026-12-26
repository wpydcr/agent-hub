package main

import (
	"context"
	"errors"
	"os"
	"slices"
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
	st.call("news", Call{User: true, Text: text, Model: "small"})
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
		if st.call("news", Call{User: true, Text: "Open by March.", Model: "small"}); !late {
			st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "<system-reminder>x</system-reminder>Open by March."}})
		}
		st.busy.Wait()
		markMax = 0
		said := st.state().Said // the first of them is from before
		if in := st.asked.Load().(string); strings.Count(in, "Open by March.") != 1 || !strings.Contains(in, "They have just sent the last message") || len(said) != 2 || said[1].Text != "Open by March." {
			t.Error(late, in[strings.Index(in, "Material:"):])
		}
	}
}

// Whoever looks runs on the model that the session runs on, and nobody pays for a larger one. Few versions of the host tell a hook
// which one that is. The record says it: with the request, a moment after what they have typed, or at least with the answer.
func TestSameModel(t *testing.T) {
	request := func(model string) any { return cxObject{"type": "api-request", "params": cxObject{"model": model}} }
	answer := func(model string, helper bool) any {
		return cxObject{"type": "assistant", "isSidechain": helper, "timestamp": now(), "message": cxObject{"model": model, "content": []any{}}}
	}
	for name, x := range map[string]struct {
		before []any // in the record when they speak
		after  any   // a moment later
		hook   string
		want   string
	}{
		"its very first request":             {nil, request("small"), "", "small"},
		"no request in there":                {[]any{answer("small", false)}, nil, "", "small"},
		"a helper runs on another one":       {[]any{answer("small", false), answer("large", true)}, nil, "", "small"},
		"the host itself says something":     {[]any{answer("small", false), answer("<synthetic>", false)}, nil, "", "small"},
		"they have switched":                 {[]any{request("large"), answer("large", false), request("small"), answer("small", false)}, nil, "large", "small"},
		"the service has a longer name":      {[]any{request("eu.small-v1"), answer("small", false)}, nil, "", "eu.small-v1"},
		"a hook says it, the record nothing": {nil, nil, "small", "small"},
	} {
		st := onStage(t)
		markMax = time.Second
		var with []string
		ask := st.h.ask
		st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
			with = append(with, model)
			return ask(ctx, s, model, effort, in)
		}
		for _, r := range x.before {
			st.line(r)
		}
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Paint the boat."}})
		if x.after != nil {
			time.AfterFunc(200*time.Millisecond, func() { st.line(x.after) })
		}
		st.call("news", Call{User: true, Text: "Paint the boat.", Model: x.hook})
		st.busy.Wait()
		markMax = 0
		if !slices.Equal(with, []string{x.want}) || st.state().Model != x.want { // the one that keeps the tree goes by the state
			t.Errorf("%s: looked at with %q, and kept for later is %q", name, with, st.state().Model)
		}
	}
}

// The name in the record may be one that the service does not take. The account's own model does then.
func TestModelNotTaken(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	ask := st.h.ask
	st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
		if model != "" {
			return "", errors.New("no such model")
		}
		return ask(ctx, s, model, effort, in)
	}
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic.", Model: "small"})
	if a := st.write("todo.md"); !strings.Contains(a.Deny, "What they want") {
		t.Errorf("nobody has thought about it: %+v", a)
	}
}
