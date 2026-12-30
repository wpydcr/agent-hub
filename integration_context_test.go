package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// looks are both ways to put the material: while the session is at work, and when it has stopped.
func (m Material) looks() map[string]string {
	return map[string]string{"at work": m.atWork(nil), "at a stop": m.atStop("All is ready.")}
}

const (
	theirWords = "User words and assignments"
	itsReplies = "Earlier replies"
)

func TestReviewContextSeparatesSources(t *testing.T) {
	events := []Event{
		{Kind: "peer", From: "curator", Text: "Prepare the catalogue"},
		{Kind: "user", Text: "Keep both languages"},
		{Kind: "dispatch", To: "/editor", Text: "Check the translation", Work: "helper"},
		{Kind: "report", From: "/editor", Text: "Labels checked"},
		{Kind: "peer", From: "printer", Text: "Order more paper"},
		{Kind: "run", Text: "Print proof"},
	}
	const reference = "# Project records (reference only)\nPlan the next exhibition"
	for moment, got := range (Material{Events: events, Project: reference, Child: true}).looks() {
		for _, want := range []string{"Another session launched it", "assignment from launching session", events[0].Text, events[1].Text, events[3].Text, events[5].Text, reference} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q in %s", moment, want, got)
			}
		}
		words := section(got, theirWords)
		for _, no := range []string{events[2].Text, events[3].Text, events[4].Text, "Plan the next exhibition"} {
			if strings.Contains(words, no) {
				t.Errorf("%s: background became an assignment: %s", moment, words)
			}
		}
		if strings.Count(got, events[2].Text) != 1 {
			t.Errorf("%s: what it sent out is there more than once: %s", moment, got)
		}
	}
}

// Whose the goal is that drives a session makes all the difference. One that they have taken back is none.
func TestGoalInAppAndAssignment(t *testing.T) {
	for _, tc := range []Event{{Kind: "goal", From: "user", Text: "Open the gallery"}, {Kind: "peer", From: "curator", Text: "List the paintings"}} {
		m := Material{Events: []Event{tc, {Kind: "goal", Text: "Write a novel"}, {Kind: "report", Text: "Buy a boat"}}}
		for moment, got := range m.looks() {
			if in := section(got, theirWords); !strings.Contains(in, tc.Text) || strings.Contains(in, "Write a novel") || strings.Contains(in, "Buy a boat") {
				t.Errorf("%s: wrong source: %s", moment, in)
			}
		}
	}
	const stale = "Frame the prints"
	if got := assignments([]Event{{Kind: "goal", From: "user", Text: stale}, {Kind: "goal", From: "user"}}); len(got) != 0 {
		t.Error("a cleared goal still counts as an assignment:", got)
	}
}

// What the session did, said and was asked stands in either look, whether it came before their last message or after it.
func TestWordInBetween(t *testing.T) {
	events := []Event{{Kind: "user", Text: "Move the clinic, open by March."}, {Kind: "run", Text: "order new-doors", Out: "ok"}, {Kind: "user", Text: "How far are you?"}}
	for moment, in := range (Material{Events: events}).looks() {
		if !strings.Contains(in, "order new-doors") || strings.Index(in, "open by March") > strings.Index(in, "How far are you?") {
			t.Errorf("%s: actions before the later message are lost, or the messages changed places: %s", moment, in)
		}
	}
	at, stop := (Material{Events: events}).atWork(nil), (Material{Events: events}).atStop("Half of the boxes are packed.\nThe doors come on Monday.")
	if strings.Contains(at, "The last reply") || !strings.Contains(section(stop, "The last reply"), "Half of the boxes are packed. / The doors come on Monday.") {
		t.Error("it has handed something over only when it has stopped, and then all of that counts:", stop)
	}
	if got := (Material{Events: events}).atWork([]string{"The lease is not signed."}); !strings.Contains(section(got, "What was said to it from outside before"), "The lease is not signed.") {
		t.Error("nobody can tell what it has heard already:", got)
	}
}

func TestProposalIsReferenceOnly(t *testing.T) {
	done := true
	evs := []Event{
		{Kind: "user", Text: "Plan an exhibition"},
		{Kind: "say", Text: "Check the doors before opening.", OK: &done},
		{Kind: "say", Text: "Draft in progress"},
		{Kind: "user", Text: "Do that."},
		{Kind: "say", Text: "Ready."},
	}
	for moment, got := range (Material{Events: evs}).looks() {
		if in := section(got, itsReplies); !strings.Contains(in, "Before request 2: "+evs[1].Text) || strings.Contains(got, "Draft in progress") || strings.Contains(section(got, theirWords), evs[1].Text) {
			t.Error(moment, got)
		}
	}
	if err := new(verdict).read(lacks(evs[1].Text, "The doors", "Check them."), assignments(evs), evs[1].Text, ""); err == nil {
		t.Error("its own proposal passes for what they asked for")
	}
}

func TestReferenceBeforeTurnClosed(t *testing.T) {
	st := onCodex(t)
	st.line(cxSaid(time.Now(), "Plan the crossing"))
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "message", "role": "assistant", "phase": "final_answer", "content": []any{cxObject{"type": "output_text", "text": "Verify the tides."}}}})
	st.line(cxSaid(time.Now(), "Do that."))
	evs, err := readHere(st.h, st.path)
	if err != nil || !strings.Contains(replyContext(evs, assignments(evs)), "Verify the tides.") {
		t.Error("lost the proposal when the user replied before turn completion", err)
	}
}

func TestNewRequestIncludesItsNamedDocument(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "route.md"), []byte("Compare the ferry and railway."), 0o600); err != nil {
		t.Fatal(err)
	}
	m := Material{Dir: dir, Events: []Event{{Kind: "user", Text: "Proceed with route.md"}}}
	for moment, got := range m.looks() {
		if !strings.Contains(got, "Compare the ferry and railway.") {
			t.Error(moment, "lost the current attachment")
		}
	}
	m.Events = append(m.Events, Event{Kind: "user", Text: "What does a transfer mean?"})
	for moment, got := range m.looks() {
		if strings.Contains(got, "Compare the ferry and railway.") {
			t.Error(moment, "unrelated question reopened an old file")
		}
	}
}

// The outsider sees who is at work for the session, or it would have the same sent out again.
func TestWhoIsStillAtWork(t *testing.T) {
	st := onStage(t)
	sent := func(id, what string) {
		st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": id, "name": "Agent", "input": cxObject{"description": what, "prompt": what}}}}})
		st.line(cxObject{"type": "user", "timestamp": now(), "toolUseResult": cxObject{"status": "async_launched"}, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": id, "content": "started"}}}})
	}
	sent("h1", "Ask the town about parking")
	sent("h2", "Find out what the X-ray machine weighs")
	st.line(cxObject{"type": "attachment", "timestamp": now(), "attachment": cxObject{"type": "queued_command", "origin": cxObject{"kind": "task-notification"}, "prompt": "<task-notification>\n<task-id>a7</task-id>\n<tool-use-id>h1</tool-use-id>\n<status>completed</status>\n<result>Twelve places behind the church</result>\n</task-notification>"}})
	evs, _, _ := readClaude(st.path, 0)
	for moment, got := range (Material{Events: evs}).looks() {
		parking, xray := "", ""
		for l := range strings.Lines(section(got, "Recent delegated work")) {
			if strings.Contains(l, "parking") {
				parking = l
			}
			if strings.Contains(l, "X-ray") {
				xray = l
			}
		}
		if !strings.Contains(parking, "Twelve places") || xray == "" || strings.Contains(xray, "reported") {
			t.Errorf("%s: nobody can tell who has handed back: %q %q", moment, parking, xray)
		}
	}
}

// Of the sessions it has launched, and only of those, the outsider sees at a stop how each stands, what was missing there and what was
// last written to it.
func TestStopCanSeeDirectChildAcrossProjects(t *testing.T) {
	st := onCodex(t)
	st.path = filepath.Join(st.root, "s1.jsonl")
	st.types("Print the tickets")
	st.write("tickets")
	for _, tc := range []struct{ id, status, message string }{
		{"one", "completed", "Check the blue ink."},
		{"two", "failed", "Change to red ink."},
	} {
		st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{
			"type": "McpToolCall", "server": "codex_app", "id": tc.id, "tool": "send_message_to_thread", "status": tc.status,
			"arguments": cxObject{"threadId": "direct", "prompt": tc.message},
		}}})
	}
	for id, up := range map[string]string{"direct": st.path, "unrelated": "someone-else.jsonl"} {
		change(st.h.name, id, func(s *State) {
			s.Up, s.Boss, s.Root, s.Active, s.About, s.Missing = up, "the one above", t.TempDir(), time.Now(), "The ink for "+id, "a sample for "+id
			s.Said = []Words{{time.Now(), "Private child assignment"}}
		})
	}
	st.call("stop", Call{Text: "The printer is working."})
	got := section(st.asked.Load().(string), "Sessions that this one has launched")
	if !strings.Contains(got, "The ink for direct: at work") || !strings.Contains(got, "a sample for direct") || strings.Contains(got, "unrelated") || strings.Contains(got, "Private child assignment") {
		t.Error("show activity for the actual child only:", got)
	}
	if !strings.Contains(got, "Check the blue ink.") || strings.Contains(got, "Change to red ink.") {
		t.Error("the parent must see its own last successful instructions beside the activity:", got)
	}
}
