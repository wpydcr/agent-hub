package main

import (
	"encoding/json"
	"os"
	"regexp"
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
	wideMax   = 3           // a sign of breaking a limit that meant nothing so often is too wide
	several   = 3           // open pieces on its own list; fewer are done sooner than handed out
	startMax  = time.Minute // a helper that has not begun by then did not start
	wokenMax  = 3           // with nothing done about it
	roundsMax = 5           // whatever it did, until somebody gives it something to do: going round in circles is worse than stopping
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
	switch {
	case c.Session == "":
		return a
	case c.Event == "helper":
		s, _ := change(h.name, c.Session, func(s *State) {
			s.Sent++
			s.told(c.Agent)
		})
		return Answer{Tell: h.commands(s.forHelper())}
	case c.Agent != "":
		if c.Event == "before" {
			return helped(h, c)
		}
		return a
	}
	switch c.Event {
	case "start":
		return begin(h, c)
	case "news":
		if h.settle != nil { // not when a session begins: nobody would see what it says
			a.Show = h.settle()
		}
		think(seen(h, c, func(s *State) {
			s.turn(c.User || c.Order)
			text := veil(c.Text)
			if !c.User {
				s.news("other", text)
				return
			}
			s.Began, s.Done = time.Now(), false
			s.news("user", text)
			s.Said = append(s.Said, Words{time.Now(), typed(text)})
			s.Said = s.Said[max(0, len(s.Said)-saidKeep):]
		}))
	case "before":
		return before(h, c)
	case "after":
		arrivals(h, c)
	case "batch":
		change(h.name, c.Session, func(s *State) { s.Unread = false })
	case "stop":
		return stopped(h, c)
	case "interrupt":
		seen(h, c, func(s *State) { s.Cut, s.Ended = true, time.Now() })
	}
	return a
}

// typed leaves out what the app has put around their words.
func typed(text string) string { return short(firstOf(ccClean(text), text), saidMax, 0) }

// seen writes down what a hook call tells about the session, and whatever else f adds.
func seen(h host, c Call, f func(*State)) State {
	s, _ := change(h.name, c.Session, func(s *State) {
		if c.Record != "" && c.Record != s.Record { // the host may go on in another file
			s.Record, s.Read, s.Mark = c.Record, 0, 0
		}
		s.Model = firstOf(c.Model, s.Model)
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
	known := ""
	s := seen(h, c, func(s *State) {
		if s.Shown = nil; s.N > 0 && !s.Brief.idle() {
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
	if s.N > 0 && !s.Brief.idle() {
		text += "\n\n# What the user wants, worked out from the record\n" + s.Brief.String() + known
	}
	a.Tell = h.commands(text)
	return a
}

func before(h host, c Call) (a Answer) {
	arrivals(h, c)
	what, target := h.kind(c)
	s := seen(h, c, func(s *State) {
		s.Ended, s.Waits = time.Time{}, false
		if listTool.MatchString(c.Tool) {
			s.List.update(c.Input)
		}
		busy, every := s.Began, lookEvery
		if s.Looked.After(busy) {
			busy = s.Looked
		}
		if s.Fails > 0 {
			every = min(every, againAfter<<min(s.Fails-1, 8))
		}
		if !busy.IsZero() && time.Since(busy) > every && len(s.News) == 0 {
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
	if what == "question" {
		return question(h, c, target)
	}
	if a = limit(h, c, s, target); a.Deny != "" {
		return a
	}
	if what == "send" {
		seen(h, c, func(s *State) {
			s.acts()
			if s.Sending = s.Acted; !startsHelper.MatchString(c.Tool) { // nobody tells us when a session has opened
				s.Sent++
			}
		})
		a.Allow = true
		return a
	}
	alone, why := "", ""
	seen(h, c, func(s *State) {
		if alone = s.alone(); alone != "" {
			s.handed()
			return
		}
		s.acts()
		why, s.Why = s.Why, ""
	})
	if alone != "" {
		return Answer{Deny: "agent-hub: before you go on by yourself, " + alone + " Then go on with this."}
	}
	if why != "" {
		a.Show = firstOf(a.Show, "agent-hub could not think this through, the session goes on without it: "+why)
	}
	return a
}

// The host says when these have begun.
var startsHelper = regexp.MustCompile(`^(Agent|Task)$|spawn_agent$`)

// limit looks at an action that bears a sign of breaking what they set. What has come about since counts,
// so every such action is looked at afresh, and trying again does not get it through. When nobody can
// look it goes ahead and they see that: a broken check must not stop the work.
func limit(h host, c Call, s State, target string) (a Answer) {
	r, _ := s.Brief.breaks(c.Tool + " " + target)
	if r == nil {
		return a
	}
	action := c.Tool + " " + target
	if c.Tool != "Bash" && c.Tool != "PowerShell" { // of a command the target is all there is to see
		in, _ := json.Marshal(c.Input)
		action += "\n" + string(in)
	}
	yes, why, err := glance(h, s, action)
	switch {
	case err != nil:
		a.Show = "agent-hub could not check this against what you set (" + r.Rule + "), it goes ahead: " + err.Error()
	case yes:
		a.Deny = "agent-hub: not now. " + why + "\n" + r.String() + "\nDo first what that waits for, or something else that is missing. Only the user can lift it: if this is wrong, tell them which line."
	default:
		change(h.name, c.Session, func(s *State) {
			if r, sign := s.Brief.breaks(c.Tool + " " + target); r != nil {
				if r.Wide == nil {
					r.Wide = map[string]int{}
				}
				r.Wide[sign]++
			}
		})
	}
	return a
}

// helped is the gate for a helper. It has had the user's words since it began. What they set binds it too,
// and what they have said since gets to it once, at its next change.
func helped(h host, c Call) (a Answer) {
	what, target := h.kind(c)
	if what != "send" && what != "change" {
		return a
	}
	s := readState(statePath(h.name, c.Session))
	if !s.waiting("user") { // until then it may turn out that somebody else said it
		news, last := "", s.Told[c.Agent]
		for _, w := range s.Said {
			if !last.IsZero() && w.At.After(last) {
				news += "> " + w.Text + "\n"
			}
		}
		if last.IsZero() || news != "" {
			change(h.name, c.Session, func(s *State) { s.told(c.Agent) })
		}
		if news != "" {
			return Answer{Deny: "agent-hub: the user has spoken since you were sent out.\n" + news + "If that changes your task, go by it and say so in your report. If not, do this again."}
		}
	}
	a = limit(h, c, s, target)
	a.Allow = what == "send" && a.Deny == ""
	return a
}

// alone says so when the session goes down a long list by itself, once for each brief.
func (s *State) alone() string {
	if s.Sent > 0 || s.Brief.Size == "small" || time.Since(s.Sending) < startMax || s.Held || len(s.List.left()) < several {
		return ""
	}
	s.Held = true
	return "look at your own list as a whole: " + s.List.open() +
		"\nWhat on it does not wait for anything else? Send that out now, side by side: to helpers, or a long line of work to a session of its own. Keep what needs the whole picture or is over in minutes."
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
		w := short(s.Said[i].Text, left, 0)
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
	s := seen(h, c, func(s *State) { s.news("ask", veil(text)) })
	think(s)
	s = await(h, s, h.hold, func(s State) bool { return !s.waiting("ask") })
	a, _ = handOver(h, c, "question")
	return a
}

// stopped decides whether a session that hands back to the user may do so.
func stopped(h host, c Call) (a Answer) {
	arrivals(h, c)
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
	if s.Cut || s.tired() {
		launch("grow", h.name, c.Session)
		return a
	}
	think(s)
	s = await(h, s, h.stop, func(s State) bool { return moved(s) || !s.waiting("user", "other") })
	if moved(s) {
		return a
	}
	_, quiet := s.below() // "nothing missing" held for how the sessions it launched were doing then
	if !quiet.After(s.Looked) && (s.Done || !s.Acted.After(s.Began) && (s.N == 0 || s.Brief.idle())) {
		note(s.name() + " stop: not looked at, it was done before or only answered a question")
		return a
	}
	s = seen(h, c, func(s *State) { s.Ended = mine; s.news("stop", veil(c.Text)) })
	think(s)
	s = await(h, s, time.Until(until), func(s State) bool { return moved(s) || !s.waiting("user", "other", "stop") })
	if moved(s) {
		return a
	}
	brief, ok := handOver(h, c, "stop")
	if !ok {
		return a
	}
	seen(h, c, func(s *State) { s.woken() })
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
		if s = readState(statePath(h.name, c.Session)); !s.Ended.Equal(mine) || s.Cut || s.tired() {
			return a
		}
		for _, j := range c.Running {
			if st, err := os.Stat(j.File); err != nil || time.Since(mine) < hangs || time.Since(st.ModTime()) < hangs {
				continue
			}
			seen(h, c, func(s *State) { s.woken() })
			return Answer{Wake: "agent-hub: a helper you are waiting for has written nothing for " + span(hangs) + ": " + j.What + "\nSee whether it still gets anywhere. If not, stop it, keep what it has and get the rest another way."}
		}
	}
	return a
}

// arrivals finds what has reached the session without a hook: on Codex only what the user types runs one.
// Letters, timers and what helpers hand back are in the record and nowhere else.
func arrivals(h host, c Call) {
	if !h.silent {
		return
	}
	s := readState(statePath(h.name, c.Session))
	record, from, first := firstOf(c.Record, s.Record), s.Read, false
	if record != s.Record || from == 0 { // new to us, or the host goes on in another file
		if first = true; exists(record) {
			st, _ := os.Stat(record)
			from = max(1, st.Size()-1<<20) // arbitrary: a long record takes seconds to read
		}
	}
	evs, next, err := h.read(record, from)
	if err != nil {
		return
	}
	if first { // what the session has already worked on is not new
		done := 0
		for i, e := range evs {
			if e.acts() {
				done = i + 1
			}
		}
		evs = evs[done:]
	}
	read := s.Read
	think(seen(h, c, func(s *State) {
		if s.Read != read { // another hook was faster
			return
		}
		s.Read = next
		for _, e := range evs {
			if e.human() || !e.arrived() {
				continue
			}
			s.turn(e.Kind != "report")
			if e.Kind != "timer" || s.N == 0 { // a timer says the same each time
				s.news("other", e.From+": "+short(veil(e.Text), 2500, 1500))
			}
		}
	}))
}
