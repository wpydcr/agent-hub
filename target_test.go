package main

import (
	"strings"
	"testing"
	"time"
)

func TestGoalIgnoresForkRetainsCompact(t *testing.T) {
	const old = "Restore the violin"
	const now = "Book the ferry"
	store := shelf(t.TempDir())
	first := ccTyped("u1", old, time.Hour)
	store.put("music", first)
	fork := store.put("trip", first, ccComes(`{"id":"music","via":"fork"}`), ccTyped("u2", now, time.Minute))
	compacted := store.put("continued", ccComes(`{"id":"trip","via":"compact"}`))
	cc := claude
	cx := cxSample(t, asJSON(cxObject{"type": "session_meta", "timestamp": time.Now().Add(-time.Minute), "payload": cxObject{"forked_from_id": "music"}}), asJSON(cxSaid(time.Now().Add(-time.Hour), old)), asJSON(cxSaid(time.Now(), now)))
	for _, test := range []struct {
		h    host
		path string
	}{{cc, fork}, {cc, compacted}, {codex, cx}} {
		s := State{Host: test.h.name, Model: "small", Record: test.path}
		evs, err := s.read(test.h)
		if err != nil || len(evs) != 1 || evs[0].Text != now {
			t.Errorf("record from %s: %+v %v", test.h.name, evs, err)
		}
	}
}

func TestGoalUsesCurrentStopText(t *testing.T) {
	const old = "Here is the summary"
	evs := []Event{{Kind: "say", Text: old}, {Kind: "user", Text: "Add dates"}, {Kind: "say", Text: "Checking"}}
	evs = withNews(evs, []News{{Kind: "stop", Text: old}})
	if evs[len(evs)-1].Text != old {
		t.Error("the current final reply was lost because it appeared in a previous turn")
	}
}

func TestGoalChangeDuringFirstLook(t *testing.T) {
	const a, b = "Make a shopping list", "Tune the organ"
	evs := []Event{{Kind: "user", Text: a, At: time.Unix(1, 0)}, {Kind: "user", Text: b, At: time.Unix(2, 0)}}
	got := (Brief{Goal: &Goal{Quote: a}, Switch: b, Tell: "Start a new session."}).settle(nil, evs)
	if got.Goal == nil || got.Goal.Job != a || got.Switch != b {
		t.Fatalf("two requests coalesced into one: %+v", got)
	}
	got = (Brief{Goal: &Goal{Quote: b}, Switch: a}).settle(nil, evs)
	if got.Switch != "" {
		t.Fatal("the older request counted as a switch")
	}
}

func TestGoalAfterAppClear(t *testing.T) {
	const stale = "Frame the prints"
	evs := []Event{{Kind: "goal", From: "user", Text: stale}, {Kind: "goal", From: "user"}}
	if got := (Brief{Goal: &Goal{Quote: stale}}).settle(nil, evs); got.Goal != nil {
		t.Fatal("cleared app goal was taken as an assignment")
	}
}

func TestGoalCanResume(t *testing.T) {
	st := onStage(t)
	const original = "Write the menu"
	const other = "Buy a car"
	st.reply.Store(goalBrief(original, original))
	st.types(original)
	st.busy.Wait()
	for _, tc := range []struct{ text, reply, want string }{
		{"Include tea", `{"switch":""}`, ""},
		{other, `{"switch":"Buy a car","tell_them":"Open a new session."}`, other},
		{"Any news?", `{"switch":""}`, other},
		{"Return to the menu", `{"switch":"","resume":true}`, ""},
	} {
		st.reply.Store(tc.reply)
		st.types(tc.text)
		st.busy.Wait()
		if b := st.state().Brief; b.Goal == nil || b.Goal.Job != original || b.Switch != tc.want {
			t.Fatalf("%s: %+v", tc.text, b)
		}
	}
}

func TestGoalUsesThisSession(t *testing.T) {
	const request = "Translate the timetable"
	const foreign = "Paint the windows"
	for _, tc := range []struct {
		kind, from string
		want       bool
	}{
		{"user", "", true}, {"goal", "user", true}, {"goal", "", false},
		{"report", "planner", false}, {"say", "", false}, {"peer", "planner", false},
	} {
		evs := []Event{{Kind: "user", Text: "Here are my notes."}, {Kind: tc.kind, From: tc.from, Text: request}}
		b, err := parseBrief(goalBrief(foreign, request), evs)
		if err != nil {
			t.Fatal(err)
		}
		b = b.settle(nil, evs)
		if (b.Goal != nil) != tc.want || b.Goal != nil && (b.Goal.Job != request || b.Goal.Quote != request) {
			t.Errorf("%s by %q gave %+v", tc.kind, tc.from, b.Goal)
		}
	}
	if b := (Brief{Want: foreign}).settle(nil, []Event{{Kind: "user", Text: request}}); b.Goal != nil {
		t.Error("unsupported model guess became the goal")
	}
}

func TestGoalInAppAndAssignment(t *testing.T) {
	for _, tc := range []Event{{Kind: "goal", From: "user", Text: "Open the gallery"}, {Kind: "peer", From: "curator", Text: "List the paintings"}} {
		m := Material{Events: []Event{tc, {Kind: "goal", Text: "Write a novel"}, {Kind: "report", Text: "Buy a boat"}}}
		in := m.minimalText(atNews)
		if !strings.Contains(in, tc.Text) || strings.Contains(in, "Write a novel") || strings.Contains(in, "Buy a boat") {
			t.Errorf("wrong source: %s", in)
		}
	}
}

func TestOnlyNewWordsCanSwitch(t *testing.T) {
	old := &Goal{Job: "Bind the book", Quote: "Bind the book", Set: time.Unix(1, 0), At: time.Unix(1, 0)}
	for _, tc := range []struct{ quote, want string }{
		{"Bind the book", ""}, {"Change the price", ""}, {"", ""}, {"Find a tutor", "Find a tutor"},
	} {
		evs := []Event{{Kind: "user", Text: old.Job, At: old.Set}, {Kind: "peer", Text: "Change the price", At: time.Unix(2, 0)}, {Kind: "user", Text: "Find a tutor", At: time.Unix(3, 0)}}
		raw := asJSON(cxObject{"switch": tc.quote, "tell_them": "Please open a new session."})
		b, err := parseBrief(raw, evs)
		if err != nil {
			t.Fatal(err)
		}
		b = b.settle(old, evs)
		if b.Goal == nil || b.Goal.Job != old.Job || b.Switch != tc.want {
			t.Errorf("switch %q: %+v", tc.quote, b)
		}
	}
}

func TestGoalAndStopInSameBatch(t *testing.T) {
	for _, stop := range []string{`{"leave":true}`, `{"leave":false,"tell_them":"Add the map."}`, `{"leave":false}`, `{}`} {
		st := onStage(t)
		const work = "Publish the guide"
		st.says(map[string]string{"news": goalBrief(work, work), "stop": stop})
		change("claude", "s1", func(s *State) {
			s.Record, s.Root = st.path, st.root
			s.news("user", work)
			s.news("stop", "The map is missing.")
		})
		thinker(st.h, "s1")
		s := st.state()
		if st.calls.Load() != 2 || !strings.Contains(st.asked.Load().(string), "The map is missing.") || s.Brief.Goal == nil || s.Brief.Goal.Job != work || len(s.News) != 0 {
			t.Errorf("lost work or reply, %d looks: %+v", st.calls.Load(), s.Brief)
			continue
		}
		switch {
		case strings.Contains(stop, "true"):
			if !s.Done || s.Given != s.N || !bool(s.Brief.Leave) {
				t.Error("success did not reach the gate")
			}
		case strings.Contains(stop, "Add the map"):
			if s.Done || s.N <= s.Given || s.Brief.Tell != "Add the map." {
				t.Error("missing step did not reach the gate")
			}
		case s.Fails == 0:
			t.Error("no verdict was treated as a reason to wake")
		}
	}
}

func TestFirstRealRequestAfterQuestion(t *testing.T) {
	st := onStage(t)
	st.reply.Store(`{"size":"answer","want":"What time is it?"}`)
	st.types("What time is it?")
	st.busy.Wait()
	if st.state().Brief.Goal != nil {
		t.Fatal("question became a work goal")
	}
	const work = "Make a seating plan"
	st.reply.Store(goalBrief(work, work))
	st.types(work)
	st.busy.Wait()
	if b := st.state().Brief; b.Goal == nil || b.Goal.Job != work {
		t.Errorf("no goal: %+v", b)
	}
}
