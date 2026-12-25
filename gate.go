package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// The gate is what happens at each hook event, the same for both hosts. It does not think. It writes
// down what arrived, and holds an action until what arrived has been thought through.

// All arbitrary, except that in real records people complained about circling after a median of 14
// minutes: look before that.
const (
	lookEvery = 10 * time.Minute
	batchMax  = time.Minute // nobody writes out one batch of actions for longer: the sign that it is over got lost
	heldMax   = 2           // a refusal makes the session think twice; it is no wall, for the outsider can be wrong
	passedMax = 3           // so many actions looked like breaking a limit and did not: the signs are too wide
	several   = 3           // open pieces on its own list; fewer are done sooner than handed out
	wokenMax  = 3
	saidKeep  = 3
	saidMax   = 3000
)

const about = `agent-hub is at work here. Whenever something arrives, somebody who has not followed this session reads its record, works out from the user's own words what they want, what of it is there and what they set, and hands it to you the moment you act. The way there is yours. Do not answer it. If something in the record proves a line of it wrong, say which and go by what you saw.
The project's parts, where each stands and what was tried are kept up for you. ` + "`agent-hub tree <id>` shows a part in full, `agent-hub note <id> <text>` leaves word for whoever is at work on it, `agent-hub open` shows all of it to the user in the browser."

// commands spells out how to call this program where a session cannot call it by its name.
func (h host) commands(text string) string {
	if h.self == nil {
		return text
	}
	return strings.ReplaceAll(text, "`agent-hub ", "`"+h.self()+" ")
}

func gate(h host, c Call) (a Answer) {
	if c.Event == "helper" {
		return Answer{Tell: h.commands(readState(statePath(h.name, c.Session)).forHelper())}
	}
	if c.Agent != "" || c.Session == "" { // helpers have the user's words from the start; they are left alone
		return a
	}
	switch c.Event {
	case "start":
		return begin(h, c)
	case "news":
		think(seen(h, c, func(s *State) {
			s.Ended, s.Waits = time.Time{}, false
			if !c.User {
				s.news("other", c.Text)
				return
			}
			s.Began, s.Cut, s.Woken = time.Now(), false, 0
			s.news("user", c.Text)
			s.Said = append(s.Said, short(c.Text, saidMax, 0))
			s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
		}))
	case "before":
		return before(h, c)
	case "after":
		reports(h, c)
	case "batch":
		change(h.name, c.Session, func(s *State) { s.Unread = false })
	case "stop":
		return stopped(h, c)
	case "interrupt":
		seen(h, c, func(s *State) { s.Cut, s.Ended = true, time.Now() })
	}
	return a
}

// seen writes down what a hook call tells about the session, and whatever else f adds.
func seen(h host, c Call, f func(*State)) State {
	s, _ := change(h.name, c.Session, func(s *State) {
		s.Record, s.Model = firstOf(c.Record, s.Record), firstOf(c.Model, s.Model)
		if s.Root == "" || c.Event == "start" {
			s.Dir, s.Root = c.Dir, projectRoot(c.Dir)
			if s.Root == "" && canHost(c.Dir) {
				s.Root = c.Dir
			}
		}
		if s.Exe == "" || c.Event == "start" {
			s.Exe = h.exe()
		}
		s.Active = time.Now()
		f(s)
	})
	return s
}

// A session that begins, or whose memory was just cut down, gets the project as it stands and the brief
// in force.
func begin(h host, c Call) (a Answer) {
	followIcon()
	if h.settle != nil {
		a.Show = h.settle()
	}
	known := ""
	s := seen(h, c, func(s *State) {
		if s.Shown = nil; s.N > 0 && s.Brief.Size != "answer" {
			known = s.known()
		}
	})
	text := about
	if exe, _ := os.Executable(); h.name == "codex" && cxStale(exe) {
		text += "\n\nAn older version wrote the hooks that Codex runs. Run `agent-hub codex` now, then tell the user to quit Codex fully and open it again."
	}
	if t := readTree(s.Root); len(t) > 0 {
		text += "\n\n# The project\n" + t.overview(append(others(s), s), 6000)
	}
	if s.N > 0 && s.Brief.Size != "answer" {
		text += "\n\n# What the user wants, worked out from the record\n" + s.Brief.String() + known
	}
	a.Tell = h.commands(text)
	return a
}

func before(h host, c Call) (a Answer) {
	reports(h, c)
	what, target := h.kind(c)
	s := seen(h, c, func(s *State) {
		s.Ended, s.Waits = time.Time{}, false
		s.List.update(c.Input)
		busy := s.Began
		if s.Looked.After(busy) {
			busy = s.Looked
		}
		if !busy.IsZero() && time.Since(busy) > lookEvery && len(s.News) == 0 {
			s.news("timer", "")
		}
	})
	think(s)
	if a, ok := handOver(h, c, what); ok || what == "read" {
		return a
	}
	if s.waiting("user", "other") { // something new has not been thought through yet
		s = await(h, s, h.hold, func(s State) bool { return !s.waiting("user", "other") })
		if a, ok := handOver(h, c, what); ok {
			return a
		}
	}
	switch what {
	case "question":
		return question(h, c, target)
	case "send", "change":
		action := c.Tool + " " + target
		if r := s.Brief.breaks(action); r != nil && s.N == s.Given && s.Refused < heldMax && len(s.Passed) < passedMax && !s.Passed[target] {
			if yes, why, _ := glance(h, s, action); yes {
				seen(h, c, func(s *State) { s.Refused++ })
				return Answer{Deny: "agent-hub: not now. " + why + "\n" + r.String() + "\nDo first what that waits for, or something else that is missing."}
			}
			seen(h, c, func(s *State) { set(&s.Passed, target) })
		}
	}
	if what == "send" {
		seen(h, c, func(s *State) { s.Sent++; s.Acted = time.Now() })
		return Answer{Allow: true}
	}
	alone := ""
	s = seen(h, c, func(s *State) {
		if alone = s.alone(); alone != "" {
			s.handed()
			return
		}
		s.Acted = time.Now()
		a.Show, s.Why = s.Why, ""
	})
	if alone != "" {
		return Answer{Deny: "agent-hub: before you go on by yourself, " + alone + " Then go on with this."}
	}
	if a.Show != "" {
		a.Show = "agent-hub could not think this through, the session goes on without it: " + a.Show
	}
	return a
}

// alone says so when the session goes down a long list by itself, once for each brief.
func (s *State) alone() string {
	if s.Sent > 0 || s.Held || len(s.List.left()) < several {
		return ""
	}
	s.Held = true
	return "look at your own list as a whole: " + s.List.open() +
		"\nWhat on it does not wait for anything else? Send that out now, side by side: to helpers, or a long line of work to a session of its own. Keep what needs the whole picture or is over in minutes."
}

func set(m *map[string]bool, k string) {
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[k] = true
}

// await waits until ok holds, the time is up or the session has moved on.
func await(h host, s State, limit time.Duration, ok func(State) bool) State {
	path := statePath(s.Host, s.ID)
	for end := time.Now().Add(limit); !ok(s) && time.Now().Before(end); s = readState(path) {
		time.Sleep(150 * time.Millisecond)
	}
	return s
}

// handOver gives the session a brief it has not had yet. It refuses the action, whatever it is: that is
// the one moment at which a session reads what it is told.
func handOver(h host, c Call, what string) (a Answer, ok bool) {
	give, late, known := false, false, ""
	s, _ := change(h.name, c.Session, func(s *State) {
		if s.N > s.Given && (what != "read" || s.Brief.Size != "answer") {
			s.Given, give, known = s.N, true, s.known()
			if c.Event == "before" {
				s.handed()
			}
			if what == "read" || what == "change" { // both at once: a session held twice in a row loses time for nothing
				if l := s.alone(); l != "" {
					known += "\nBefore you go on by yourself, " + l + "\n"
				}
			}
		} else {
			late = (what == "send" || what == "change") && s.unread(h)
		}
	})
	switch {
	case give:
		return Answer{Deny: s.Brief.hand(what, known), Show: s.Brief.Tell}, true
	case late:
		return Answer{Deny: "agent-hub held this back together with the action beside it. Read what came with that one first."}, true
	}
	return a, false
}

// forHelper is what every helper has to know, whoever sends it out and however deep: the user's own
// words. It goes in when the helper begins; what the session wrote as its task is left alone, on Codex
// it cannot even be read. A host cuts off what is longer than 10,000 characters.
func (s State) forHelper() string {
	known := s.N > 0 && s.N == s.Given
	if len(s.Said) == 0 && !known {
		return ""
	}
	words, left := "", 5500
	for i := len(s.Said) - 1; i >= 0 && left > 100; i-- {
		w := short(s.Said[i], left, 0)
		left -= len([]rune(w))
		words = "> " + w + "\n" + words
	}
	text := "# What your task is part of (put here by agent-hub, copied from the record)\nWhere your task says otherwise, this wins; say so in your report.\n"
	if words != "" {
		text += "From the user:\n" + words
	}
	if known {
		k := s.Brief
		text += Brief{Want: k.Want, Bar: k.Bar, Holds: k.Holds}.String()
	}
	if t := readTree(s.Root); len(t) > 0 {
		text += "\n# The project so far (`agent-hub tree <id>` shows a part in full)\n" + t.overview(nil, 1500)
		for _, id := range s.Brief.Parts {
			text += t.card(id, nil, cardMax) + "\n"
		}
	}
	return short(text, 9800, 0)
}

// question treats a dialog like a stop: the session is about to hand the work back.
func question(h host, c Call, text string) (a Answer) {
	s := seen(h, c, func(s *State) { s.news("ask", text) })
	think(s)
	s = await(h, s, h.hold, func(s State) bool { return !s.waiting("ask") })
	a, _ = handOver(h, c, "question")
	return a
}

// stopped decides whether a session that hands back to the user may do so.
func stopped(h host, c Call) (a Answer) {
	reports(h, c)
	if slices.ContainsFunc(c.Running, func(j Job) bool { return j.File != "" }) {
		return waits(h, c)
	}
	s := seen(h, c, func(s *State) {
		s.Ended, s.Waits, s.Open = time.Now(), false, nil
		for _, j := range c.Running { // a server may never end, so this is no reason not to look
			s.Open = append(s.Open, short(j.What, 100, 0))
		}
	})
	mine, until := s.Ended, time.Now().Add(h.stop)
	moved := func(s State) bool { return !s.Ended.Equal(mine) } // the user or a helper has spoken meanwhile
	if s.Cut || s.Woken >= wokenMax {
		launch("grow", h.name, c.Session)
		return a
	}
	think(s)
	s = await(h, s, h.stop, func(s State) bool { return moved(s) || !s.waiting("user", "other") })
	if more := s.N > s.Given && s.Brief.Size != "answer"; moved(s) || !more && !s.Acted.After(s.Began) {
		return a // it only answered, and an answer was all they wanted
	}
	s = seen(h, c, func(s *State) { s.Ended = mine; s.news("stop", c.Text) })
	think(s)
	s = await(h, s, time.Until(until), func(s State) bool { return moved(s) || !s.waiting("user", "other", "stop") })
	if moved(s) {
		return a
	}
	brief, ok := handOver(h, c, "stop")
	if !ok {
		return a
	}
	seen(h, c, func(s *State) { s.Woken++; s.Ended = time.Time{} })
	return Answer{Wake: brief.Deny, Show: brief.Show}
}

// Arbitrary: a helper that writes nothing for so long will hardly come back.
var hangs = 10 * time.Minute

// waits stands by while a session waits for its helpers. They wake it when they are done; when one
// hangs, nobody else would notice.
func waits(h host, c Call) (a Answer) {
	s := seen(h, c, func(s *State) { s.Ended, s.Waits = time.Now(), true })
	mine := s.Ended
	for end := time.Now().Add(h.stop); time.Now().Before(end); time.Sleep(hangs / 30) {
		if s = readState(statePath(h.name, c.Session)); !s.Ended.Equal(mine) || s.Cut || s.Woken >= wokenMax {
			return a
		}
		for _, j := range c.Running {
			if st, err := os.Stat(j.File); err != nil || time.Since(mine) < hangs || time.Since(st.ModTime()) < hangs {
				continue
			}
			seen(h, c, func(s *State) { s.Woken++; s.Ended, s.Waits = time.Time{}, false })
			return Answer{Wake: "agent-hub: a helper you are waiting for has written nothing for " + span(hangs) + ": " + j.What + "\nSee whether it still gets anywhere. If not, stop it, keep what it has and get the rest another way."}
		}
	}
	return a
}

// reports finds what helpers have handed back on a host that does not tell us.
func reports(h host, c Call) {
	if !h.silent {
		return
	}
	s := readState(statePath(h.name, c.Session))
	evs, next, err := h.read(firstOf(c.Record, s.Record), s.Read)
	if err != nil {
		return
	}
	think(seen(h, c, func(s *State) {
		if s.Read > 0 { // the first time everything in the record is old
			for _, e := range evs {
				if e.Kind == "report" {
					s.news("other", fmt.Sprintf("%s: %s", e.From, short(e.Text, 200, 0)))
				}
			}
		}
		s.Read = next
	}))
}
