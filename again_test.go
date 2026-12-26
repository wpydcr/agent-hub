package main

import (
	"fmt"
	"strings"
	"testing"
)

// What a session has in its memory it does not read a second time. It never does without a limit, and what they are owed is there
// again as soon as it may have forgotten it.

var dinner = Brief{Want: "A dinner for sixty", Bar: []Demand{{Must: "Hot food for all", Quote: "everybody eats hot", There: "no"}},
	Owed: []Demand{{Must: "The hall is warm", Quote: "not that cold barn again", There: "no", Why: "nobody has rung the caretaker"}, {Must: "A lift for the grandparents", There: "claimed"}},
	Holds: []Hold{{Rule: "Nothing with nuts", Quote: "no nuts, in anything"}, {Rule: "No second caterer", Quote: "stay with Olga", Until: "Olga says no"}, {Rule: "Spend at most 900", Quote: "900 and not more", By: "another session"},
		{Rule: "Every plate is hot", Quote: "everybody eats hot"}}}

func asItIs(brief string) string { return brief }

func TestReadOnce(t *testing.T) {
	for name, b := range map[string]Brief{"a dinner": dinner, "a program": {Want: "A till that prints receipts", Bar: []Demand{{Must: "Prints in two seconds", There: "no"}},
		Owed:  []Demand{{Must: "Works without a network", Quote: "the wifi dies all the time", There: "no", Why: "it hung for a minute"}, {Must: "Big letters", Quote: "I cannot read that", There: "no"}},
		Holds: []Hold{{Rule: "Leave the old price list", Quote: "do not touch the prices"}, {Rule: "No cloud", Quote: "nothing leaves the shop", By: "your task"}}}} {
		s := State{Brief: b}
		first := s.tells(false, wholeMax, asItIs)
		for _, d := range b.Owed {
			if !strings.Contains(first, "- "+d.String()+"\n") {
				t.Error(name, "it has never read this in full:", d, "in", first)
			}
		}
		again := s.tells(false, wholeMax, asItIs)
		if len(again) > len(first)*3/4 || !strings.Contains(again, "- and also: 2 that you have read here before\n") {
			t.Error(name, "all of it once more:", again)
		}
		for _, h := range b.Holds {
			if !strings.Contains(first, `"`+h.Quote+`"`) || strings.Contains(again, ` — "`+h.Quote+`"`) && h.Quote != b.Bar[0].Quote || !strings.Contains(again, "- "+h.Rule) || !strings.Contains(again, h.By) || !strings.Contains(again, h.Until) {
				t.Error(name, "a limit without its rule, what lifts it or whose it is, or with words it has read:", h, "in", again)
			}
		}
		if !strings.Contains(again, "- "+b.Bar[0].String()+"\n") {
			t.Error(name, "what the work is measured by is not there in full:", again)
		}
		for _, d := range b.Owed {
			if named := s.tells(true, wholeMax, asItIs); !strings.Contains(named, d.Must) {
				t.Error(name, "it stops or asks, and does not see what they are still owed:", named)
			}
		}
		s.Brief.Owed = append([]Demand{{Must: "Ready on Friday", Quote: "Friday, not later", There: "no"}}, s.Brief.Owed...)
		s.Brief.Holds = append(s.Brief.Holds, Hold{Rule: "Ask the neighbours first", Quote: "ask next door before"})
		if got := s.tells(false, wholeMax, asItIs); !strings.Contains(got, `- Ready on Friday — "Friday, not later"`) || !strings.Contains(got, `- Ask the neighbours first — "ask next door before"`) {
			t.Error(name, "what is new to it is not there in full:", got)
		}
	}
	if s := dinner.String(); strings.Count(s, `"everybody eats hot"`) != 1 || !strings.Contains(s, "- Every plate is hot\n") {
		t.Error("the same words of theirs twice in one text:", s)
	}
}

// Where the host may have cut the text, or something else stood there, nobody knows what the session got to read.
func TestNotReadWhenCut(t *testing.T) {
	for name, put := range map[string]func(string) string{"too long": func(b string) string { return b + strings.Repeat("x", wholeMax) }, "another text": func(string) string { return "You are off the way." }, "the end is gone": func(b string) string { return b[:len(b)-30] }} {
		s := State{Brief: dinner}
		s.tells(false, wholeMax, put)
		if got := s.tells(false, wholeMax, asItIs); got != dinner.String() {
			t.Error(name, "and taken for read:", got)
		}
	}
}

// There is not room for the names of all that is owed. What it has not read comes first, until it has read all.
func TestAllGetRead(t *testing.T) {
	b, all := Brief{Want: "The move"}, ""
	for i := range 40 {
		b.Owed = append(b.Owed, Demand{Must: fmt.Sprintf("Box %02d is at the new house before noon", i)})
	}
	s := State{Brief: b}
	for range 4 {
		all += s.tells(true, wholeMax, asItIs)
	}
	for _, d := range b.Owed {
		if !strings.Contains(all, d.Must) {
			t.Error("owed, and it never hears of it:", d.Must)
		}
	}
}

// At each door through which a session gets the brief: the next action, the stop, and when its memory has been cut down.
func TestReadOnceAtTheGate(t *testing.T) {
	const owed, limit = `- The hall is warm — "not that cold barn again"`, `- Nothing with nuts — "no nuts, in anything"`
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		t.Run(name, func(t *testing.T) {
			st := on(t)
			give := func() string { // a new look has come to the same
				change("claude", "s1", func(s *State) { s.Brief, s.N = dinner, s.N+1 })
				d := st.write("menu.md").Deny
				st.call("batch", Call{})
				change("claude", "s1", func(s *State) { s.Unread = false })
				return d
			}
			whole := func(s string) bool { return strings.Contains(s, owed) && strings.Contains(s, limit) }
			if d := give(); !whole(d) {
				t.Fatal("it has not read this yet:", d)
			}
			if d := give(); !strings.Contains(d, "- Nothing with nuts\n") || whole(d) || strings.Contains(d, "The hall is warm") {
				t.Error("read twice, or the limit is gone:", d)
			}
			change("claude", "s1", func(s *State) { s.N++ })
			if a, _ := handOver(st.h, Call{Event: "stop", Session: "s1"}, "stop"); !strings.Contains(a.Deny, "The hall is warm; A lift for the grandparents") || !strings.Contains(a.Deny, "- Nothing with nuts\n") {
				t.Error("it has stopped and does not hear what is owed:", a.Deny)
			}
			if name == "codex" {
				st.line(cxObject{"type": "compacted", "timestamp": now(), "payload": cxObject{"message": ""}})
				if d := give(); !whole(d) {
					t.Error("its memory was cut down, no hook has told of that, and it never reads this again:", d)
				}
				give()
			}
			if a := st.call("start", Call{}); !whole(a.Tell) {
				t.Error("gone with its memory:", a.Tell)
			}
			if d := give(); whole(d) {
				t.Error("it has just read this:", d)
			}
		})
	}
}
