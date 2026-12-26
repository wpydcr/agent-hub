package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// When somebody looks goes by what has happened and by the clock, never by what a thing is called or how often it came up.

// did writes an action and what came of it into the record.
func (st *stage) did(tool string, input cxObject, out string) {
	id := fmt.Sprint("d", time.Now().UnixNano())
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": tool, "input": input}}}})
	st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": out}}}})
}

// Until what they said has been thought through nothing goes ahead but the host's own tools for looking. What a command or a
// connector does nobody can tell by its name.
func TestNoNameLetsAnythingThrough(t *testing.T) {
	for name, x := range map[string]struct {
		on    func(*testing.T) *stage
		looks string
	}{"claude": {onStage, "Read"}, "codex": {onCodex, "view_image"}} {
		for what, c := range map[string]Call{
			"a command that looks":   {Tool: "Bash", Input: cxObject{"command": "cat menu.txt"}},
			"one with another name":  {Tool: "Bash", Input: cxObject{"command": "./show-menu --all"}},
			"a connector that looks": {Tool: "mcp__desk__list_letters"},
			"one that says it marks": {Tool: "mcp__site__mark_published", Input: cxObject{"page": "menu"}},
			"its own list":           {Tool: "update_plan", Input: cxObject{"plan": []any{cxObject{"step": "Print the menu", "status": "pending"}}}},
		} {
			t.Run(name+", "+what, func(t *testing.T) {
				st := x.on(t)
				st.delay = 300 * time.Millisecond
				st.reply.Store(moveBrief)
				st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic, lease first."})
				if a := st.call("before", Call{Tool: x.looks, Input: cxObject{"file_path": "menu.txt"}}); a.Deny != "" || st.state().N != 0 {
					t.Error("opening a file had to wait:", a.Deny)
				}
				if a := st.call("before", c); !strings.Contains(a.Deny, `"open by March"`) {
					t.Errorf("it went ahead before anybody had thought: %+v", a)
				}
				st.busy.Wait()
			})
		}
	}
}

// They only ask something. What has to be looked up for that waits for the thought and is not refused; changing something is.
func TestLooksItUp(t *testing.T) {
	st := onStage(t)
	st.delay = 200 * time.Millisecond
	st.reply.Store(`{"want": "The opening hours on Sunday", "size": "answer", "bar": [{"must": "The hours on Sunday", "quote": "open on Sunday", "there": "no"}]}`)
	st.call("news", Call{User: true, Text: "Are we open on Sunday?"})
	if a := st.call("before", Call{Tool: "Bash", Input: cxObject{"command": "grep -n Sunday hours.md"}}); a.Deny != "" || st.state().N != 1 {
		t.Error("refused, or nobody had thought yet:", a.Deny, st.state().N)
	}
	if a := st.write("hours.md"); !strings.Contains(a.Deny, "The opening hours on Sunday") {
		t.Error("they only asked, and it changes something:", a.Deny)
	}
}

// What goes against something they set is found by what was done, whatever it was called. All of it since the last look is
// put before the outsider, and what it says to stop is stopped at the next action.
func TestLimitsAreWeighed(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief})
	st.call("news", Call{User: true, Text: "Move the clinic, open by March, lease first."})
	st.write("todo.md")
	st.call("batch", Call{})
	ways := []string{"draw plan.svg", "python tools/w3.py --floor 2", "bash weekly.sh", "make next"}
	for i, w := range ways {
		st.did("Bash", cxObject{"command": w, "description": fmt.Sprint("Step ", i)}, "ok")
	}
	st.did("mcp__desk__mark_read", cxObject{"file": "ground-floor.dwg"}, "saved")
	st.did("Write", cxObject{"file_path": "rooms.txt"}, "saved")
	for i := range 40 {
		st.did("Bash", cxObject{"command": fmt.Sprintf("pack box-%02d", i)}, "ok")
	}
	st.calls.Store(0)
	if a := st.write("a.md"); a.Deny != "" || st.calls.Load() != 0 {
		t.Error("every action costs a look:", a.Deny, st.calls.Load())
	}
	st.says(map[string]string{"course": strings.Replace(lostSight, "lost sight", "against them", 1)})
	st.later(lookEvery + time.Second)
	st.write("b.md")
	st.busy.Wait()
	in := st.asked.Load().(string)
	for _, w := range append(ways, "ground-floor.dwg", "rooms.txt", "box-00", "box-39", "In force until the lease is signed") {
		if !strings.Contains(in, w) {
			t.Error("the outsider never gets to see", w)
		}
	}
	if a := st.write("c.md"); !strings.Contains(a.Deny, "Where is the lease?") {
		t.Error("nobody stops what goes against their words:", a.Deny)
	}
}

// Helpers report every few minutes, or the user has a word in the middle of it, and each time that is thought through. The look at what
// the session itself does comes all the same, and so does one at what it did before they spoke again.
func TestNewsDoesNotPutTheLookOff(t *testing.T) {
	for _, who := range []string{"task-notification", "human"} {
		newsDoesNotPutTheLookOff(t, who)
	}
}

func newsDoesNotPutTheLookOff(t *testing.T, who string) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief})
	st.call("news", Call{User: true, Text: "Move the clinic, open by March, lease first."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.did("Bash", cxObject{"command": "draw plan.svg"}, "ok")
	report := func(what string) {
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": who}, "message": cxObject{"content": what}})
		st.call("news", Call{User: who == "human", Text: what})
		st.write("a.md")
		st.busy.Wait()
	}
	if st.later(lookEvery - time.Second); who == "human" {
		st.call("batch", Call{})
	}
	report("Two movers have answered.")
	if in := st.asked.Load().(string); !strings.Contains(in, "Two movers have answered.") {
		t.Fatal("nobody thought about the report:", in)
	}
	st.later(2 * time.Second)
	st.write("b.md")
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.Contains(in, "draw plan.svg") || !strings.Contains(in, "It has not handed anything to the user.") {
		t.Errorf("it has been at it for ten minutes, and nobody looks at what it does because something has come in (%s): %s", who, in[strings.LastIndex(in, "Material:"):])
	}

	st.did("Bash", cxObject{"command": "order new-doors"}, "ok")
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "How far are you?"}})
	st.call("news", Call{User: true, Text: "How far are you?"})
	st.write("c.md")
	st.busy.Wait()
	st.call("stop", Call{Text: "The lease is being read."})
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.Contains(in, "order new-doors") || strings.Contains(in, "draw plan.svg") {
		t.Error("what it did before they spoke again is seen by nobody, or old things come up twice:", in[len(thinkPrompt):])
	}
}

// Whoever is in the middle of it does not notice that it no longer leads to what they want. That is all the outsider is asked
// when a session has been at it for a while, of each thing it is at: that one of them is right does not cover up for the next.
// The session reads the answer before it goes on, once, and it does not pass for their word.
func TestLosesSight(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "course": lostSight})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "We have to open by March. Move the clinic, lease first."}})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic, lease first."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.did("Bash", cxObject{"command": "mix paint --shade 14"}, "ok")
	later := func() Answer {
		st.later(lookEvery + time.Second)
		if a := st.write("sign.md"); a.Deny != "" {
			t.Error("the look holds something up:", a.Deny)
		}
		st.busy.Wait()
		return st.write("sign.md")
	}
	a := later()
	for _, want := range []string{"The job they gave: The clinic open in the new building by March", "Not part of it (lost sight): Finding the fourteenth shade", "would miss: nothing", "nobody is at it: begin with that: The lease", "their own words against it: lease first", "not their words", "Where is the lease?"} {
		if !strings.Contains(a.Deny, want) {
			t.Errorf("the session does not hear %q in %q", want, a.Deny)
		}
	}
	if strings.Contains(a.Deny, "Packing the archive") || strings.Contains(a.Deny, "do it again") {
		t.Error("it hears that it may go on with the rest:", a.Deny)
	}
	if strings.Contains(a.Deny, "They say yes when") || !strings.Contains(a.Show, "leave the sign and get the lease") {
		t.Error("it gets the old list with it, or the user hears nothing of it:", a)
	}
	in := st.asked.Load().(string)
	for want, there := range map[string]bool{"mix paint --shade 14": true, "In force until the lease is signed": true, "owed: ": false, "What you worked out last time": false} {
		if strings.Contains(in, want) != there {
			t.Errorf("where it is going is judged by their words, not by a list made of them: %q %v", want, !there)
		}
	}
	st.call("batch", Call{})
	if a := st.write("sign.md"); a.Deny != "" {
		t.Error("it is told the same twice:", a.Deny)
	}
	if a := later(); !strings.Contains(a.Deny, "Where is the lease?") {
		t.Error("ten minutes on it is still at the sign, and nobody says so again:", a.Deny)
	}
	st.call("batch", Call{})
	if in := section(st.asked.Load().(string), "What you found when you looked before"); !strings.Contains(in, `told it "lost sight": Finding the fourteenth shade`) {
		t.Error("the next one to look does not know what it was told:", in)
	}
	st.says(map[string]string{"course": strings.Replace(lostSight, `"against":"lease first"`, `"against":"never a sign"`, 1)})
	if a := later(); a.Deny == "" || strings.Contains(a.Deny, "never a sign") {
		t.Error("words they never said are held against it:", a.Deny)
	}
	st.call("batch", Call{})
	st.says(map[string]string{"course": onItsWay})
	if a := later(); a.Deny != "" || a.Show != "" {
		t.Error("it is on its way, and it is held up:", a)
	}
	if a := st.call("start", Call{}); !strings.Contains(a.Tell, "Open by March") || strings.Contains(a.Tell, "shade") {
		t.Error("what they want is lost over it, or the reproach outlives what it was about:", a.Tell)
	}
}

// An answer that names nothing the session is at has not answered. And what only another session forbids is not held against it in
// their name.
func TestEachThingInHand(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Cater the fair, nothing fried"}, {Kind: "peer", From: "kitchen", Text: "No cake this year"}}
	hand := func(against, course string) string {
		return `{"job":"Cater the fair","in_hand":[{"what":"Ordering rice","course":"on its way"},{"what":"Baking","against":"` + against + `","course":"` + course + `"}],"say":"Cake?"}`
	}
	for reply, off := range map[string]bool{hand("", "on its way"): false, hand("nothing fried", "against them"): true, hand("no cake this year", "lost sight"): true, hand("", "正在进行"): false, hand("", "nearly there"): false} {
		b, err := Brief{}.steered(reply, evs)
		if err != nil || bool(b.Leave) == off || strings.Contains(strings.ToLower(b.Off.String()), "no cake") {
			t.Errorf("%s: %v, let go %v, it reads %q", reply, err, b.Leave, b.Off)
		}
	}
	for _, reply := range []string{`{"job":"Cater the fair","in_hand":[]}`, `{"job":"Cater the fair","in_hand":[{"what":"Baking"}]}`, `{"job":"Cater the fair","course":"on its way"}`} {
		if _, err := (Brief{}).steered(reply, evs); err == nil {
			t.Error("this passes for an answer:", reply)
		}
	}
}

// The outsider sees who is at work for the session, or it would send out the same again and could not have them called back.
func TestWhoIsStillAtWork(t *testing.T) {
	st := onStage(t)
	sent := func(id, what string) {
		st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": "Agent", "input": cxObject{"description": what, "prompt": what}}}}})
		st.line(cxObject{"type": "user", "timestamp": now(), "toolUseResult": cxObject{"status": "async_launched"}, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": "started"}}}})
	}
	sent("h1", "Ask the town about parking")
	sent("h2", "Find out what the X-ray machine weighs")
	st.line(cxObject{"type": "attachment", "timestamp": now(), "attachment": cxObject{"type": "queued_command", "origin": cxObject{"kind": "task-notification"}, "prompt": "<task-notification>\n<task-id>a7</task-id>\n<tool-use-id>h1</tool-use-id>\n<status>completed</status>\n</task-notification>"}})
	evs, _, _ := readClaude(st.path, 0)
	if out := section(Material{Events: evs}.text(atTimer), "Helpers that have not handed back yet"); !strings.Contains(out, "X-ray machine weighs") || strings.Contains(out, "parking") {
		t.Error("the outsider does not see who is at work now:", out)
	}
}
