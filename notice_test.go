package main

import (
	"testing"
	"time"
)

// The app sends word by itself when a session that this one has opened has ended a turn. It comes the way their own words do, and may look
// like them. Only the record says who it was: nothing begins afresh for a notice, and everything does for them.
func TestNoticeIsNotTheirWord(t *testing.T) {
	const notice = "<system-reminder>\nThe session \"Seating plan\" you started finished a turn.\n</system-reminder>"
	for _, x := range []struct {
		text, by string
		afresh   bool
	}{
		{notice, "host_synthetic", false},
		{"<system-reminder>\nLinked sessions now: none.\n</system-reminder>\nThe hall is too small, find another one.", "human", true},
		{"The hall is too small, find another one.", "human", true},
	} {
		st := onStage(t)
		st.types("Plan the wedding")
		st.write("guests")
		change("claude", "s1", func(s *State) { s.Work.Worked, s.Advice, s.Cut = lookAfter-time.Minute, "The date is not set.", true })
		row := cxObject{"type": "user", "timestamp": now(), "turnOrigin": x.by, "message": cxObject{"content": x.text}}
		if x.by == "human" {
			row["origin"] = cxObject{"kind": "human"}
		}
		st.line(row)
		c := ccIn(t, "UserPromptSubmit", cxObject{"prompt": x.text})
		c.Session, c.Record, c.Dir = "s1", st.path, st.root
		gate(st.h, c)
		arrivals(st.h, Call{Session: "s1", Record: st.path})
		if s := st.state(); (s.Work.Worked < time.Minute) != x.afresh || (s.Advice == "") != x.afresh || s.Cut == x.afresh {
			t.Errorf("%s, %.40q: worked %v, advice %q, stopped by them: %t", x.by, x.text, s.Work.Worked, s.Advice, s.Cut)
		}
	}
}

// No hook tells that a session broke off. When they come back to it after days, those days were no work.
func TestBackAfterDays(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Plan the wedding")
		st.write("guests")
		st.later(72 * time.Hour)
		st.types("Go on with the tables")
		st.write("tables")
		if s := st.state(); st.asks() != 0 || s.Work.Worked > time.Minute {
			t.Errorf("it has just begun again, and that counts as %v of work", s.Work.Worked)
		}
	})
}

// How to hand work out to sessions is for the one that they talk to, once. A session that was opened for a piece of it does not get that.
func TestHowToHandOutIsForTheMainOne(t *testing.T) {
	for who, child := range map[string]bool{"main": false, "child": true, "child, by its record": true} {
		st := onStage(t)
		st.h.child = func(string) bool { return who == "child, by its record" }
		if who == "child" {
			change("claude", "s1", func(s *State) { s.Boss = "main" })
		}
		if got := st.types("Plan the wedding").Tell + st.write("guests.md").Tell; got != map[bool]string{false: putIt, true: childIt}[child] {
			t.Errorf("%s: %q", who, got)
		}
		if got := st.types("In June").Tell + st.write("guests.md").Tell; got != "" {
			t.Errorf("%s, a second time: %q", who, got)
		}
	}
}
