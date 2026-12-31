package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// They asked something and were answered. Then only letters came in, and the session stopped many times more. Whoever looks has to see
// that answer, and that not all is shown: what does not stand there reads as if it had never been said.
func TestAnswerToTheirLastWordsStays(t *testing.T) {
	yes := true
	for name, x := range map[string]struct{ ask, answer, later string }{
		"a move":  {"Why does the van come so late?", "The van is late because the bridge is shut until noon.", "Boxes packed: room"},
		"a trial": {"Why is the third dough flat?", "The third dough is flat, its yeast had been too warm.", "Loaves weighed: tray"},
	} {
		for _, stops := range []int{0, 2, 3, 4, 30} {
			t.Run(fmt.Sprint(name, stops), func(t *testing.T) {
				at := time.Date(2030, 5, 4, 8, 0, 0, 0, time.UTC)
				var evs []Event
				add := func(kind, text string, ends bool) {
					at = at.Add(time.Minute)
					e := Event{ID: fmt.Sprint(len(evs)), Kind: kind, Text: text, At: at}
					if ends {
						e.OK = &yes
					}
					evs = append(evs, e)
				}
				add("user", "Get it all ready", false)
				add("say", "An older answer.", true)
				add("user", x.ask, false)
				add("say", "I will find out.", false)
				add("say", x.answer, true)
				for i := range stops {
					add("peer", "Anything new?", false)
					add("say", fmt.Sprintf("%s %d.", x.later, i+1), true)
				}
				for look, in := range map[string]string{"stop": Material{Events: evs}.atStop("Nothing new."), "work": Material{Events: evs}.atWork(nil)} {
					in = section(in, theTalk)
					if !strings.Contains(in, x.answer) {
						t.Errorf("%s: their answer is not there:\n%s", look, in)
					}
					keeps := map[string]int{"stop": 3, "work": 8}[look]
					if stops > 0 && !strings.Contains(in, fmt.Sprintf("%s %d.", x.later, stops)) {
						t.Errorf("%s: the latest reply is not there:\n%s", look, in)
					}
					if n := strings.Count(in, x.later); n != min(stops, keeps) {
						t.Errorf("%s: %d later replies", look, n)
					}
					if older := strings.Index(in, "An older answer"); older < strings.Index(in, "Get it all ready") || older > strings.Index(in, x.ask) {
						t.Errorf("%s: that was said before they asked:\n%s", look, in)
					}
					mark := fmt.Sprintf("… %d more left out here …", stops-keeps)
					if got := strings.Contains(in, "left out"); got != (stops > keeps) || got && strings.Index(in, mark) < strings.Index(in, x.answer) {
						t.Errorf("%s: it does not say rightly what is left out:\n%s", look, in)
					}
				}
			})
		}
	}
}

// What it said on the way gives way when there is no room, and that is said too.
func TestSaidOnTheWayLeftOut(t *testing.T) {
	yes := true
	evs := []Event{{ID: "u", Kind: "user", Text: "Paint the fence"}, {ID: "a", Kind: "say", Text: "It is primed.", OK: &yes}}
	for i := range 40 {
		evs = append(evs, Event{ID: fmt.Sprint(i), Kind: "say", Text: fmt.Sprintf("Board %02d ", i) + strings.Repeat("is dry ", 25)})
	}
	in := strings.Join(Material{Events: evs}.talk(3, 1200, ""), "\n")
	if !strings.Contains(in, "It is primed.") || !strings.Contains(in, "Board 39") || strings.Contains(in, "Board 00") {
		t.Error("the first reply and the latest words belong there:\n" + in)
	}
	if n := 40 - strings.Count(in, "Board "); !strings.Contains(in, fmt.Sprintf("… %d more left out here …", n)) {
		t.Errorf("%d are left out, and it does not say so:\n%s", n, in)
	}
	evs = append(evs[:1:1], append(evs[2:], evs[1])...) // all of it before the first reply
	if in := (Material{Events: evs}).talk(3, 1200, ""); !strings.HasSuffix(in[1], "more left out here …") || !strings.Contains(in[len(in)-1], "It is primed.") {
		t.Errorf("it does not begin with what is left out:\n%s", strings.Join(in, "\n"))
	}
}

// They ask one thing, are told while the work goes on, and write the next. An outsider that saw the question and no answer had it given
// once more.
func TestAnsweredOnTheWay(t *testing.T) {
	yes := true
	for ask, answer := range map[string]string{
		"Why was the choir moved to the back?": "The choir was moved for the light, and the front row hears it better.",
		"Is the ferry cheaper than the train?": "The ferry costs a third less, but it only goes on Sundays.",
	} {
		for _, ends := range []*bool{nil, &yes} {
			evs := []Event{{Kind: "user", Text: "Get it all ready"}, {Kind: "say", Text: "I begin."}, {Kind: "user", Text: ask}, {Kind: "say", Text: answer, OK: ends}, {Kind: "run", Text: "ls"}, {Kind: "say", Text: "On with the lists."},
				{Kind: "user", Text: "Fold the programmes as well"}, {Kind: "say", Text: "The programmes are folded.", OK: &yes}}
			for look, in := range (Material{Events: evs}).looks() {
				in = section(in, theTalk)
				if a, b, c := strings.Index(in, ask), strings.Index(in, answer), strings.Index(in, "Fold the programmes"); a < 0 || b < a || c < b {
					t.Errorf("%s: what they were told does not follow what they asked:\n%s", look, in)
				}
			}
		}
	}
}

// Of a talk that has gone on for weeks the latest answers stay, and all of it keeps to its room.
func TestLongTalkKeepsToItsRoom(t *testing.T) {
	yes := true
	var evs []Event
	for i := range 200 {
		evs = append(evs, Event{ID: fmt.Sprint("u", i), Kind: "user", Text: fmt.Sprintf("Question %03d", i)}, Event{ID: fmt.Sprint("s", i), Kind: "say", OK: &yes, Text: fmt.Sprintf("Answer %03d ", i) + strings.Repeat("and so it goes on ", 200)})
	}
	in := strings.Join(Material{Events: evs}.talk(3, 1200, ""), "\n")
	if !strings.Contains(in, "Answer 199") || !strings.Contains(in, "Answer 195") || strings.Contains(in, "Answer 000") || !strings.Contains(in, "Question 000") {
		t.Error("the latest answers belong there, and all that they asked:\n" + in)
	}
	if n := len([]rune(in)) - len([]rune(strings.Join(Material{Events: assignments(evs)}.talk(3, 1200, ""), "\n"))); n > repliesMax*11/10 {
		t.Error("it takes more than its room:", n)
	}
}

// They have it tell somebody else something. That it did stands there on both hosts, or it is sent back to do it once more.
func TestToldAnotherSession(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		const letter = "The hall is ours until ten. Bring the short ladder."
		st.types("Tell the session on the lights that the hall is ours until ten")
		if st.h.wait != "" {
			st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{
				"type": "McpToolCall", "server": "codex_app", "id": "m1", "tool": "send_message_to_thread", "status": "completed",
				"arguments": cxObject{"threadId": "lights", "prompt": letter},
			}}})
		} else {
			st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": "m1", "name": "mcp__ccd_session_mgmt__send_message", "input": cxObject{"session_id": "local_lights", "message": letter}}}}})
			st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "m1", "content": "sent"}}}})
		}
		evs, err := readHere(st.h, st.path)
		if err != nil {
			t.Fatal(err)
		}
		for look, in := range (Material{Events: evs}).looks() {
			if in = section(in, "What it did"); strings.Count(in, "Bring the short ladder.") != 1 {
				t.Errorf("%s: the letter it sent is not there once: %q", look, in)
			}
		}
	})
}
