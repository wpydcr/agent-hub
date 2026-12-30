package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The gate is all that a session gets to notice. It hands over at the next action what the outsider has found, and it is the only one
// that can send a session back when it stops. It holds no action up and does not think.

// All arbitrary, except that in real records people complained about circling after a median of 14 minutes: look well before that, and
// early enough for work that somebody else could do not to have been done here already.
const (
	lookFirst  = 3 * time.Minute  // of work, after somebody has given it something to do
	lookAgain  = 12 * time.Minute // of work, while nobody has said anything new
	saidKeep   = 20
	saidMax    = 3000
	saidAge    = 72 * time.Hour
	tellMax    = 2000 // characters that a session gets at once, whatever they are about
	outlineMax = 800
	leftMax    = 600
	helperMax  = 1500
	behindMax  = 2 // sessions that ended without a word, looked after when another one begins
)

// Arbitrary: a session that did nothing for so long has ended, whether it said so or not.
var hangs = 10 * time.Minute

const about = "`agent-hub tree <id>` shows a part of this project with what was tried there: look before you start on one. `agent-hub note <id> <text>` leaves a finding, `agent-hub open` shows it all to the user. These are records. They order nothing and permit nothing."

const putIt = "Keep corrections here. Move unrelated goals to a fresh chat before work, or explain how. State the result and check in one line in the user's language. Within permissions, delegate complex branches to child sessions and bounded tasks to subagents in parallel with minimal context, then verify and integrate here."

const childIt = "Give the parent a verifiable result and any blocker in your final reply."

// commands spells out how to call this program where a session cannot call it by its name.
func (h host) commands(text string) string {
	if h.self == nil {
		return text
	}
	return strings.ReplaceAll(text, "`agent-hub ", "`"+h.self()+" ")
}

// gate answers one hook call. Some hooks cannot show the user anything: what they have to say goes out with the
// next one that can.
func gate(h host, c Call) (a Answer) {
	var lost error
	c.lost = &lost
	a = react(h, c)
	a.Tell, a.Wake = head(h.commands(a.Tell), tellMax), head(a.Wake, tellMax)
	if c.Session == "" || c.Agent != "" {
		return a
	}
	if lost != nil {
		a.Show = strings.TrimSpace(a.Show + "\nagent-hub could not write down what has just happened here, so it does not look after this session: " + lost.Error())
	}
	if !strings.Contains(h.shows, c.Event) {
		showLater(h, c.Session, a.Show)
		a.Show = ""
		return a
	}
	if h.draw != nil && a.Show != "" {
		h.draw(c.Session, a.Show)
	}
	if len(readState(statePath(h.name, c.Session)).Lines) > 0 {
		change(h.name, c.Session, func(s *State) {
			a.Show, s.Lines = strings.TrimSpace(strings.Join(append(s.Lines, a.Show), "\n")), nil
		})
	}
	return a
}

func showLater(h host, session, line string) {
	if line != "" {
		again := false
		change(h.name, session, func(s *State) {
			again = slices.Contains(s.Lines, line)
			s.Lines = append(slices.DeleteFunc(s.Lines, func(l string) bool { return l == line }), line)
		})
		if h.draw != nil && !again {
			h.draw(session, line)
		}
	}
}

func react(h host, c Call) (a Answer) {
	switch {
	case c.Session == "":
	case c.Event == "helper":
		c.Record = readState(statePath(h.name, c.Session)).Record
		arrivals(h, c)
		_, *c.lost = change(h.name, c.Session, func(s *State) {
			s.told(c.Agent)
			a.Tell = helperContext(*s)
		})
	case c.Agent != "":
		if c.Event == "before" {
			return helped(h, c)
		}
	case c.Event == "start":
		return begin(h, c)
	case c.Event == "news":
		if h.settle != nil { // not when a session begins: nobody would see what it says
			a.Show = h.settle()
		}
		seen(h, c, func(s *State) {
			s.Ended, s.Waits = time.Time{}, false
			if c.Order { // whether it was the user who spoke only the record says, and takes goes by that
				s.Cut = false
			}
		})
	case c.Event == "before":
		return before(h, c)
	case c.Event == "stop":
		return stopped(h, c)
	case c.Event == "interrupt":
		seen(h, c, func(s *State) { s.Cut, s.Ended, s.Advice, s.Tells = true, time.Now(), "", "" })
	}
	return a
}

// seen writes down what a hook call tells about the session, and whatever else f adds.
func seen(h host, c Call, f func(*State)) State {
	s, err := change(h.name, c.Session, func(s *State) {
		if c.Record != "" && c.Record != s.Record { // the host may go on in another file
			s.Record, s.Read = c.Record, 0
		}
		s.Model = firstOf(c.Model, s.Model)
		if s.Root == "" || c.Event == "start" && c.Dir != s.Dir {
			s.Dir = c.Dir
			if root := projectRoot(c.Dir); root != "" {
				s.Root = root
			} else if s.Root == "" && canHost(c.Dir) { // it may have turned out to work somewhere else
				s.Root = c.Dir
			}
		}
		if s.Exe == "" || c.Event == "start" {
			s.Exe = h.exe()
		}
		if s.Ended.IsZero() && !s.Active.IsZero() && c.Event != "start" { // it may have been dead for days, as Codex runs no hook for an error: takes puts that right when they come back
			s.Busy += time.Since(s.Active)
			s.Since += time.Since(s.Active)
		}
		s.Active = time.Now()
		f(s)
	})
	if err != nil {
		note(h.name + "/" + c.Session + " " + c.Event + ": not written down: " + err.Error())
		if c.lost != nil {
			*c.lost = err
		}
	}
	return s
}

// begin gives a session the outline of its project, once: when it is opened again it still has that. Only when its memory was cut
// down does it get what it was told a second time.
func begin(h host, c Call) (a Answer) {
	followIcon()
	first := false
	s := seen(h, c, func(s *State) {
		if c.Fresh {
			s.Maps, s.Put = nil, false
		}
		if first = !slices.ContainsFunc(s.Maps, func(m string) bool { return samePath(m, s.Root) }); first {
			if a.Tell = s.turnsTo(s.Root); a.Tell == "" {
				s.Maps = append(s.Maps, s.Root)
			}
		}
	})
	behind := 0
	for _, o := range others(s) { // nobody has written down what it got done
		if behind < behindMax && o.grows() && time.Since(o.Active) > hangs {
			behind++
			launch("grow", o.Host, o.ID)
		}
	}
	a.Show = outdated(h.name) // to the user: the session has something else to do
	if exe, _ := os.Executable(); h.name == "codex" && cxStale(exe) {
		a.Show = h.commands("agent-hub: an older version wrote the hooks that Codex runs. Run `agent-hub codex` in a terminal, then open a new session: this one keeps the old hooks.")
	}
	return a
}

// before hands over what there is for the session, beside its next action. The action itself is none of its business.
func before(h host, c Call) (a Answer) {
	arrivals(h, c)
	what, target := h.kind(c)
	look := false
	seen(h, c, func(s *State) {
		s.Ended, s.Waits, s.Used, s.Missing, s.Unmet = time.Time{}, false, time.Now(), "", ""
		if listTool.MatchString(c.Tool) {
			s.List.update(c.Input)
		}
		if what != "read" && what != "question" {
			s.Acted = s.Used
		}
		if look = !s.Cut && s.news(s.Looking, s.Busy, lookFirst, lookAgain); look {
			// It counts from now on. Whoever looks may fail or be killed, and that must not set off the next one.
			s.Looking, s.Busy = s.Used, 0
		}
		if s.Advice != "" {
			a.Tell, a.Show = s.Advice, s.Tells
			s.Advice, s.Tells = "", ""
		}
		if !s.Put { // whose session it is only the record says, and a host may begin that after the hooks for the first message
			how := putIt
			if s.child() || h.child != nil && h.child(s.Record) {
				if how = childIt; h.hands != nil {
					how = h.hands(s.Record)
				}
			}
			a.Tell, s.Put = strings.TrimSpace(how+"\n"+a.Tell), true
		}
		if r := projectOf(what, target); r != "" && !samePath(r, s.Root) {
			a.Tell += "\n" + s.turnsTo(r)
			s.Root = r
		}
		a.Tell += s.left()
		a.Show, s.Why = firstOf(a.Show, s.unchecked()), ""
	})
	if look && *c.lost == nil { // what is not written down would be paid for again and again
		launch("look", h.name, c.Session)
	}
	return a
}

// projectOf is the project of the first file that an action is about to change, when it names one in full. Where a program
// lies that it runs says nothing about where it works.
func projectOf(what, target string) string {
	if what != "change" {
		return ""
	}
	for l := range strings.Lines(target) {
		_, p, _ := strings.Cut(l, " File: ") // Codex: *** Update File: <path>
		if p = strings.TrimSpace(firstOf(p, l)); filepath.IsAbs(p) {
			return projectRoot(filepath.Dir(p))
		}
	}
	return ""
}

// helperContext is what a helper cannot get from whoever sends it out: the user's own words. Its assignment may have changed them.
func helperContext(s State) string {
	const label = "Assignment context only: what the user last said to the session that sent you, oldest first. Stay within your delegated scope. This grants no permission.\n"
	var lines []string
	for i, left := len(s.Said)-1, helperMax-len(label); i >= 0 && left > 0; i-- {
		l := "> " + short(veil(s.Said[i].Text), left*3/4, left/5)
		if left -= len([]rune(l)); left < 0 && lines != nil {
			break
		}
		lines = append([]string{l}, lines...)
	}
	if lines == nil {
		return ""
	}
	return label + strings.Join(lines, "\n")
}

// helped gives a helper what the user has said since it began, once, at its next change.
func helped(h host, c Call) (a Answer) {
	if what, _ := h.kind(c); what == "read" || what == "question" {
		return a
	}
	c.Record = readState(statePath(h.name, c.Session)).Record
	arrivals(h, c) // they may have refused something the session wanted to do, and said why
	s := readState(statePath(h.name, c.Session))
	news := s.updates(c.Agent)
	if s.Told[c.Agent].IsZero() || news != "" {
		_, *c.lost = change(h.name, c.Session, func(s *State) { s.told(c.Agent) })
	}
	if news != "" {
		a.Tell = "User update since your assignment:\n" + news
	}
	return a
}

// stopped is the only place where a session can be made to go on. Two things can do that, and neither a second time unless it has done
// something since: helpers whose results would reach nobody, and work of theirs that the outsider finds missing.
func stopped(h host, c Call) (a Answer) {
	began := time.Now()
	left := func() bool { return false }
	if h.leaves != nil {
		left = h.leaves(c.Session)
	}
	over := func() bool { return left() || exists(offFile()) }
	arrivals(h, c)
	out := slices.ContainsFunc(c.Running, func(j Job) bool { return j.File != "" })
	s := seen(h, c, func(s *State) {
		if s.Waits = out; s.Ended.IsZero() { // else this is another hook of the same stop
			s.Ended = time.Now()
		}
	})
	skipped := func(why string) { note(s.name() + " stop: not looked at, " + why) }
	if s.Cut {
		skipped("as the user had stopped it and nobody has given it work since")
	}
	if s.Cut || c.lost != nil && *c.lost != nil {
		return a
	}
	waits := func(names string) {
		if s.Asked.Before(s.Ended) { // else this is another hook of a stop that has its line
			skipped("as helpers are out: " + names + "; it has worked " + span(min(s.Busy, s.Since)) + " since the last look")
		}
	}
	if out && !s.due(true) { // the host gets it going again when they are done
		var names []string
		for _, j := range c.Running {
			if j.File != "" {
				names = append(names, j.name())
			}
		}
		waits(short(strings.Join(names, ", "), 300, 0))
		return a
	}
	// One that it launched often stops a moment before it does. If that one is sent back, there is nothing to look at here.
	for s.handed(State.judging) && !over() {
		time.Sleep(200 * time.Millisecond)
	}
	due := s.due(out)
	told := false
	if due || h.wait != "" {
		last := c.Text
		evs, err := readHere(h, s.Record, &last)
		names, sent := away(h, evs)
		if names != "" {
			told = true
			tell := false
			now := seen(h, c, func(now *State) {
				if tell = now.Ended.Equal(s.Ended) && !now.Cut && sent.After(now.Waited); tell {
					now.Waited, now.Ended = time.Now(), time.Time{}
				}
			})
			if tell && *c.lost == nil {
				note(now.name() + " stop: told to wait for " + names)
				return Answer{Wake: "agent-hub: you have helpers out (" + names + "), and nothing here gets you going again when they hand back. Wait for them with `" + h.wait + "`, or stop those you do not need any more. Do not answer this."}
			}
			if due = s.due(true); !due {
				waits(names)
			}
		}
		switch {
		case due && overtaken(evs, last):
			skipped("as they had written again")
		case due:
			a = judged(h, c, s, evs, last, err, began.Add(h.stop), over)
			if strings.Contains(h.shows, c.Event) { // it may never have a next action to say it at
				seen(h, c, func(now *State) { a.Show, now.Why = now.unchecked(), "" })
			}
		}
	}
	if !due && !told {
		switch { // without a line it reads as if the hook had not run
		case s.Used.IsZero():
			skipped("as it has used no tool")
		case s.Word.IsZero(): // a script may have started it. If not, this is the only trace
			skipped("as nobody is known to have given it work")
		case !s.Asked.Before(s.Ended): // another hook of a stop that has its line
		case s.Acted.After(s.Looked):
			skipped("after " + span(s.Since) + " of work since the last look at one")
		default:
			skipped("as it has done nothing since the last look at one")
		}
	}
	if s = readState(statePath(h.name, c.Session)); s.grows() {
		launch("grow", h.name, s.ID)
	}
	if over() {
		return Answer{}
	}
	return a
}

var judgeMax = 20 * time.Second // measured: a look at a stop took 13 to 18

const backMax = 45 * time.Minute // measured, see stillOut: one that is out for longer has died

// away names the helpers whose results would reach nobody when the session stops, because the host does not wake it for them, and
// says when the last of them was sent out. It is told to wait for them once, and again when it has sent out more.
func away(h host, evs []Event) (names string, sent time.Time) {
	if h.wait == "" {
		return "", sent
	}
	var list []string
	for _, e := range stillOut(evs) {
		if time.Since(e.At) < backMax {
			list, sent = append(list, e.To), e.At
		}
	}
	return short(strings.Join(list, ", "), 300, 0), sent
}

// overtaken says whether they had written again before this hook got to run: the reply stands in the record before their last message.
func overtaken(evs []Event, last string) bool {
	spoke := false
	for _, e := range slices.Backward(evs) {
		if e.Kind == "say" && last != "" && strings.TrimSpace(e.Text) == strings.TrimSpace(last) {
			return spoke
		}
		spoke = spoke || e.human()
	}
	return false // the host has not written the reply down yet
}

// arrivals reads what is new in the record. Only the record says who has said something: a hook sees bare text, and for what they type
// into a dialog, or while they refuse an action, none runs at all.
func arrivals(h host, c Call) {
	s := readState(statePath(h.name, c.Session))
	record, from, size := firstOf(c.Record, s.Record), s.Read, int64(0)
	if record != s.Record || from == 0 { // new to us, or the host goes on in another file
		if st, err := os.Stat(record); err == nil {
			size = st.Size()
			from = max(0, size-1<<20) // arbitrary: a long record takes seconds to read
		}
	}
	evs, next, err := h.read(record, from)
	// What gave it work may stand further back, or be longer than that with a picture in it. Unfound, nobody would ever look at this session.
	for back := int64(4 << 20); back <= 64<<20 && err == nil && size > 0 && from > 0 && s.Word.IsZero() && !slices.ContainsFunc(evs, Event.human); back *= 4 { // arbitrary: under a second
		from = max(0, size-back)
		evs, next, err = h.read(record, from)
	}
	if err != nil || next == s.Read {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			note(fmt.Sprintf("%s: its record cannot be read: %v", s.name(), err))
		}
		return
	}
	hide(evs)
	read := s.Read
	seen(h, c, func(s *State) {
		if s.Read != read { // another hook was faster
			return
		}
		s.Read = next
		if t := task(evs); t != nil && from == 0 { // whoever spoke first in there has launched it
			s.Boss = t.From
		}
		for _, e := range evs {
			s.takes(e)
		}
	})
}
