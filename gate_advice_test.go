package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Everybody gets the map when they begin, and nobody old notes with it. How to go about the work comes later: see TestOpeningWaitsForTheRecord.
func TestSessionOpeningIsTheMap(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		edit(t, st.root, "user", Op{Do: "add", Name: "Music festival", Now: "The stage is late"}, Op{Do: "tried", ID: "A", What: "Old itinerary"})
		a := st.call("start", Call{})
		if strings.Contains(a.Tell, childIt) || strings.Contains(a.Tell, putIt) || !strings.Contains(a.Tell, "Music festival") || strings.Contains(a.Tell, "Old itinerary") || !strings.Contains(a.Tell, "tree <id>") {
			t.Errorf("opening: %s", a.Tell)
		}
		if b := st.call("start", Call{}); b.Tell != "" {
			t.Errorf("opened again, and it still has all of that: %s", b.Tell)
		}
		if b := st.call("start", Call{Fresh: true}); b.Tell != a.Tell {
			t.Errorf("its memory was cut down, and now it gets: %s", b.Tell)
		}
	})
}

func TestImmediateCoordination(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Prepare the fair and compare tents")
		a := st.write("fair.md")
		for _, part := range []string{"one line", "child sessions", "subagents", "verify", "permissions", "fresh chat before work", "Keep corrections here"} {
			if !strings.Contains(a.Tell, part) {
				t.Errorf("missing %q at its first action: %s", part, a.Tell)
			}
		}
		if a := st.types("Use blue tents").Tell + st.write("fair.md").Tell; a != "" {
			t.Errorf("repeated on a correction: %s", a)
		}
	})
}

// What was found before they spoke may not hold any more, however they spoke. A timer, a helper and a stranger change nothing about it.
func TestAdviceExpiresBeforeNewWords(t *testing.T) {
	dialog := cxObject{"type": "user", "timestamp": now(), "toolUseResult": cxObject{"questions": []any{cxObject{"question": "What next?", "options": []any{}}}, "answers": cxObject{"What next?": "Just prices"}},
		"message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "q", "content": "answered"}}}}
	for name, c := range map[string]struct {
		on   func(*testing.T) *stage
		do   func(*stage)
		gone bool
	}{
		"they type":              {onStage, func(st *stage) { st.types("Only compare the prices") }, true},
		"they type on Codex":     {onCodex, func(st *stage) { st.types("Only compare the prices") }, true},
		"in a dialog":            {onStage, func(st *stage) { dialog["timestamp"] = now(); st.line(dialog) }, true},
		"whoever launched it":    {onCodex, func(st *stage) { st.letter("the-boss", "Only compare the prices") }, true},
		"some other session":     {onCodex, func(st *stage) { st.letter("the-florist", "Tulips are in") }, false},
		"it stops and is let go": {onStage, func(st *stage) { st.stop("The list is there."); st.busy.Wait() }, false},
		"it stops and is sent back": {onStage, func(st *stage) {
			st.reply.Store(lacks("Select a supplier", "No supplier is chosen.", "Choose one."))
			if st.stop("No supplier is chosen.").Wake == "" {
				st.t.Error("not sent back, so this tries nothing")
			}
		}, false},
		"a timer": {onCodex, func(st *stage) {
			st.put("automation_run", "<heartbeat>\n<instructions>\nSee how it stands\n</instructions>\n</heartbeat>")
		}, false},
		"a helper has reported": {onStage, func(st *stage) {
			st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "task-notification"}, "message": cxObject{"content": "The tulips are in"}})
			st.call("news", Call{Text: "<task-notification>The tulips are in"})
		}, false},
	} {
		st := c.on(t)
		if strings.Contains(name, "launched") || strings.Contains(name, "other") {
			st.letter("the-boss", "Select a supplier")
			st.write("list.txt")
		} else {
			st.worked("Select a supplier")
		}
		change("claude", "s1", func(s *State) { s.Advice, s.Tells = "Contact the florist", "It should contact the florist" })
		time.Sleep(2 * time.Millisecond) // so that the clock says which came first
		c.do(st)
		if a := st.write("prices.txt"); strings.Contains(a.Tell+a.Show, "florist") == c.gone {
			t.Errorf("%s: %+v", name, a)
		}
	}
}

// Advice stands beside the next action, once. It holds nothing up and gives no permission.
func TestAdviceKeepsHostPermissions(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.worked("Move the clinic")
		st.course.Store(lostSight)
		if a := st.works("sign.svg"); a.Tell != "" {
			t.Error("nobody has looked yet:", a.Tell)
		}
		st.busy.Wait()
		for i := range 3 {
			a := st.write("itinerary.md")
			if strings.Contains(a.Tell, "The lease is still not signed.") != (i == 0) || strings.Contains(a.Show, "painting the sign") != (i == 0) || a.Wake != "" {
				t.Errorf("action %d: %+v", i, a)
			}
			if out, stderr, exit := st.h.answer(Call{Event: "before"}, a); exit != 0 || stderr != "" || strings.Contains(string(out), "ermissionDecision") || strings.Contains(string(out), `"decision"`) {
				t.Errorf("advice changed permission: %s %s %d", out, stderr, exit)
			}
		}
		if since := time.Since(st.state().Acted); since > time.Second {
			t.Error("an action was missed:", since)
		}
	})
}

// Whoever is about to do something does not wait for the outsider.
func TestActionDoesNotWait(t *testing.T) {
	st := onStage(t)
	st.worked("Move the clinic")
	st.delay = 2 * time.Second
	began := time.Now()
	st.works("notes.md")
	if took := time.Since(began); took > time.Second {
		t.Error("the action waited for", took)
	}
	if st.busy.Wait(); st.calls.Load() != 1 {
		t.Error("nobody looked, so this shows nothing")
	}
}

// Work that others could do was named and the session kept it. Whoever looks next learns that. Once the user speaks it is over.
func TestOffersAreRemembered(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.worked("Plan the wedding")
		st.course.Store(`{"in_hand":[{"what":"The seating","course":"on its way"}],"share":[{"result":"Compare the six caterers","who":"helper","can_start":true}]}`)
		look := func() string {
			change(st.h.name, "s1", func(s *State) { s.Work.Worked = 2 * lookAfter })
			st.write("seating.md")
			st.busy.Wait()
			return section(st.asked.Load().(string), "What it was told before that others could do")
		}
		if in := look(); strings.Contains(in, "caterers") {
			t.Fatal("it was told before anybody looked:", in)
		}
		if in := look(); !strings.Contains(in, "helper: Compare the six caterers") {
			t.Errorf("nobody can see that it was told: %q", in)
		}
		st.types("Now the flowers")
		st.write("flowers.md")
		if s := st.state(); len(s.Shared) > 0 {
			t.Error("they spoke, and it still stands:", s.Shared)
		}
	})
}

// Only what is off its way is spoken about, and what stands against them needs their own words.
func TestAdviceOnlySpeaksAboutAProblem(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Deliver printed menus. No musicians, please."}, {Kind: "peer", From: "the-baker", Text: "No candles"}}
	for _, tc := range []struct{ reply, want string }{
		{`{"in_hand":[{"what":"Proofreading","course":"on its way"}],"say":"Everything looks fine.","tell_them":"Fine."}`, ""},
		{`{"in_hand":[{"what":"Booking a band","course":"against them","against":"No violins"}],"say":"Drop the band."}`, ""},
		{`{"in_hand":[{"what":"Buying candles","course":"against them","against":"No candles"}],"say":"Drop the candles."}`, ""},
		{`{"in_hand":[{"what":"Booking a band","course":"against them","against":"No musicians"}],"say":"Drop the band."}`, "Drop the band."},
		{`{"in_hand":[{"what":"Proofreading","course":"on its way"},{"what":"Sending files to a closed printer","course":"lost sight"}],"say":"The printer is closed.\nFind another printer."}`, "The printer is closed. / Find another printer."},
		{`{"in_hand":[{"what":"Clearing out the cellar","course":"too early"}],"say":"Nobody has seen the list yet."}`, "Nobody has seen the list yet."},
		{`{"in_hand":［{"what":"寄出请柬","course"："lost sight"}］，"say":"名单［初稿］还没定，先等。","share":［］}`, "名单［初稿］还没定，先等。"},
	} {
		var c Course
		if err := c.read(tc.reply, evs); err != nil {
			t.Fatal(err)
		}
		text := c.advice(host{}, State{})
		if (text != "") != (tc.want != "") || !strings.HasSuffix(text, tc.want) || text != "" && !strings.Contains(text, "no permission") || (c.Tell != "") && tc.want == "" {
			t.Errorf("got %q, want %q", text, tc.want)
		}
		if again := c.advice(host{}, State{Advised: []string{c.Say}}); again != "" {
			t.Errorf("said before, and said again: %q", again)
		}
	}
	for _, none := range []string{"", "All is well.", `{"say":"Stop"}`, `{"in_hand":[{"what":"Proofreading"}],"say":"Stop"}`} {
		if err := new(Course).read(none, evs); err == nil {
			t.Errorf("that is no answer: %q", none)
		}
	}
}

func TestAdviceFiltersUnavailableAndDuplicateWork(t *testing.T) {
	var c Course
	err := c.read(`{"in_hand":[{"what":"Plan the move","course":"on its way"}],"share":[
		{"result":"Arrange the ovens","good":"They fit through the door","who":"own session","can_start":true,"with":"fake"},
		{"result":"Arrange the ovens","who":"helper","can_start":true},
		{"result":"Count the trays","who":"helper","can_start":true},
		{"result":"Blocked","who":"helper","can_start":false},
		{"result":"Decision","who":"you","can_start":true},
		{"result":"Unknown","who":"vendor","can_start":true},
		{"result":" ","who":"helper","can_start":true}
	]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for tool, role := range map[string]string{"": "split into bounded subagent tasks", "open_child": "child session via `open_child`"} {
		text := c.advice(host{opens: func(string) string { return tool }}, State{})
		if strings.Count(text, "Arrange the ovens") != 1 || !strings.Contains(text, "They fit through the door") || !strings.Contains(text, "- subagent: Count the trays") || strings.Count(text, "\n- ") != 2 {
			t.Errorf("tool %q: %s", tool, text)
		}
		for _, want := range []string{role, "no chat history", "permitted", "tell the user in one line why you keep it"} {
			if !strings.Contains(text, want) {
				t.Errorf("tool %q: missing %q in %s", tool, want, text)
			}
		}
		if strings.Contains(text, "fake") {
			t.Error("a tool name from the outsider got through:", text)
		}
	}
}

// There are three levels: a session that another one gives work has helpers and opens none itself, whatever its app could do. One that
// the user went on with in a copy comes from another session too, and is theirs all the same.
func TestChildOpensNoSession(t *testing.T) {
	c := Course{Share: []Piece{{Result: "Try the ovens until the crust holds", Who: "own session", Start: true}}}
	h := host{opens: func(string) string { return "open_child" }}
	for who, s := range map[string]State{"main": {}, "main, gone on in a copy": {Up: "before.jsonl"}, "child": {Up: "main.jsonl", Boss: "main"}, "child of one that is gone": {Boss: "main"}} {
		text := c.advice(h, s)
		main := strings.HasPrefix(who, "main")
		if strings.Contains(text, "open_child") != main || strings.Contains(text, "split into bounded subagent tasks") == main || !strings.Contains(text, "Try the ovens") {
			t.Errorf("%s: %s", who, text)
		}
		if got := s.material(nil, nil).atWork(nil); strings.Contains(got, "The user works with it directly.") != main || strings.Contains(got, "Another session launched it") == main {
			t.Errorf("%s: the outsider is told otherwise: %s", who, short(got, 200, 0))
		}
	}
}

// A field of the wrong kind costs that field and not the answer.
func TestSlipInAShortAnswer(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "When does the ferry leave?"}}
	var c Course
	if err := c.read(`{"job":5,"in_hand":{"what":"Asking the harbour","course":"lost sight"},"say":"It leaves at nine.","tell_them":["x"],"share":[{"result":"The fares","can_start":"true","who":"helper"}]}`, evs); err != nil || c.Say == "" || len(c.Hand) != 1 || len(c.Share) != 1 {
		t.Errorf("%+v %v", c, err)
	}
	var v verdict
	if err := v.read(`{"says":5,"push":"7","open":[]}`, evs, "When does the ferry leave?"); err != nil || len(v.Open) != 0 {
		t.Error(v, err)
	}
}

// The host waits for no hook of ours at a stop: it wakes the session when there is something to tell it.
func TestHookForTheStop(t *testing.T) {
	var file struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Timeout     int
				AsyncRewake bool
			}
		}
	}
	b, _ := os.ReadFile("hooks/hooks.json")
	json.Unmarshal(b, &file)
	for event, groups := range file.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if h.AsyncRewake != strings.HasPrefix(event, "Stop") || !h.AsyncRewake && h.Timeout > 15 || h.AsyncRewake && time.Duration(h.Timeout)*time.Second <= claude.stop {
					t.Error("not as it should be:", event, h)
				}
			}
		}
	}
	if len(file.Hooks["Stop"]) != 1 || len(file.Hooks["Stop"][0].Hooks) != 1 {
		t.Error("more than one hook at a stop")
	}
}
