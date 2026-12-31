package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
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
		"peer|s9|Send me the logo",
		`report|the app|Permission granted for this exact command only: "print --all"`,
	}
	for i, e := range evs {
		if got := e.Kind + "|" + e.From + "|" + e.Text; i >= len(want) || got != want[i] {
			t.Errorf("%d: %s", i, got)
		}
	}
	if lines := strings.Join(mail(evs, "peer", 5, 900, 100), "\n"); !strings.Contains(lines, "Bakery: Send me the logo") {
		t.Errorf("whoever reads it does not learn the name of who wrote: %s", lines)
	}
	if err != nil || len(evs) != len(want) || task(evs) != &evs[0] || task(evs[1:]) != nil {
		t.Error(err, len(evs))
	}
}

// What another session sent looks typed to a hook. It must not count as the user's words, and still say
// what this piece of the work has to be.

// The user's own words count as theirs, whether or not the record shows them in time.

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
		var with []string
		ask := st.h.ask
		st.h.ask = func(ctx context.Context, s State, model, effort, prompt, in string) (string, error) {
			with = append(with, model)
			return ask(ctx, s, model, effort, prompt, in)
		}
		for _, r := range x.before {
			st.line(r)
		}
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Paint the boat."}})
		st.call("news", Call{Text: "Paint the boat.", Model: x.hook})
		if x.after != nil {
			st.line(x.after)
		}
		st.write("boat.md")
		st.works("boat.md")
		st.busy.Wait()
		if !slices.Equal(with, []string{x.want}) {
			t.Errorf("%s: looked at with %q", name, with)
		}
	}
}

// The name in the record may be one that the service does not take. The account's own model does then.
