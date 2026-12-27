package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed prompts/arrived.md
var arrivedPrompt string

//go:embed prompts/course.md
var coursePrompt string

//go:embed prompts/stop.md
var stopPrompt string

// All arbitrary. Of 91 answers on Claude Code half took 17 seconds and the longest 39; on Codex 45 to 48 have been seen.
const (
	secondAfter = time.Minute // retained for compatibility with old state files
	answerMax   = 60 * time.Second
	pastMax     = 12
	handsMax    = 8
	looksMax    = 20 // of each session
	looksAge    = 72 * time.Hour
)

var againAfter = time.Minute // retained for compatibility with old state files

var beatMax = 10 * time.Second // arbitrary: no sign of life for longer, and the thinker is gone

var errStale = errors.New("overtaken by something new")

// launch starts this program again in the background. Replaced in tests.
var launch = func(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return startDetached(self, args...)
}

// think makes sure somebody is thinking about what is new to a session: one process, started by the
// hook that has the news, gone when nothing is left. It has never seen the session work; it reads the
// record from the outside each time.
func think(s State) error {
	if len(s.News) > 0 && time.Since(s.Beat) > beatMax {
		return launch("think", s.Host, s.ID)
	}
	return nil
}

func thinker(h host, id string) {
	mine := false
	change(h.name, id, func(s *State) {
		if mine = time.Since(s.Beat) > beatMax; mine {
			s.Beat = time.Now()
		}
	})
	if !mine {
		return
	}
	ctx, done := context.WithCancel(context.Background())
	defer done()
	go func() {
		for t := time.NewTicker(beatMax / 4); ; {
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
				change(h.name, id, func(s *State) {
					if ctx.Err() == nil {
						s.Beat = time.Now()
					}
				})
			}
		}
	}()
	for {
		s, err := change(h.name, id, func(s *State) {
			if len(s.News) == 0 { // under the lock: a hook that adds something now finds nobody and starts a new one
				done()
				s.Beat = time.Time{}
			}
		})
		if err != nil || len(s.News) == 0 {
			return
		}
		thinkOnce(ctx, h, s)
	}
}

// thinkOnce takes everything that is new at once and turns it into a brief, or into nothing to change.
func thinkOnce(ctx context.Context, h host, s State) {
	last, began := s.News[len(s.News)-1].N, time.Now()
	evs, err := s.read(h)
	evs = withNews(evs, s.News)
	_, up := h.origin(s.Record, evs)
	s.Up, s.Root = firstOf(up, s.Up), workedOn(evs, s.Root)

	// Older versions accepted a goal from anywhere in the project. Only a
	// quote from this session can survive the first look after an update.
	if g := s.Brief.Goal; g != nil && g.By == "" && err == nil {
		if !slices.ContainsFunc(assignments(evs), func(e Event) bool { return directQuote(e.Text, g.Quote) }) {
			s.Brief = Brief{}
		}
	}
	moment := atNews
	switch {
	case s.waiting("user", "other"):
	case s.Brief.Goal == nil && !s.Brief.idles():
		// A late first look must establish the goal before a stop can test it.
	case s.waiting("stop", "ask"):
		moment = atStop
	default:
		moment = atTimer
	}
	// What is thought through now would not contain their last words, or what the session has just handed over.
	overtaken := func(news []News) bool {
		return slices.ContainsFunc(news, func(n News) bool {
			return n.N > last && (n.Kind == "user" || (moment == atTimer || moment == atLate) && (n.Kind == "stop" || n.Kind == "ask"))
		})
	}
	m := Material{Events: evs, Dir: firstOf(s.Dir, s.Root), Goal: s.Brief.Goal, Asks: s.waiting("ask"), Looked: s.Saw,
		OpenedBy: firstOf(s.Up, "user")}
	if st, e := os.Stat(m.Dir); e == nil {
		m.Writable = st.Mode().Perm()&0o200 != 0
	}
	root, t := s.Root, readTree(s.Root)
	var b Brief
	switch {
	case err != nil:
	case s.Brief.Switch != "" && !s.waiting("user"):
		b = s.Brief
	case moment != atNews && m.Goal == nil:
		b = Brief{Leave: true, Size: "answer"}
	case len(evs) == 0:
		err = errors.New("there is nothing in the session's record")
	default:
		prompt := arrivedPrompt
		switch {
		case m.Goal == nil:
			prompt = startPrompt
		case moment == atTimer:
			prompt = coursePrompt
		case moment == atStop:
			prompt = stopPrompt
		}
		read := func(reply string) (err error) {
			if moment == atTimer {
				b, err = s.Brief.steered(reply, evs)
				return err
			}
			b, err = parseBrief(reply, evs)
			if err != nil {
				return err
			}
			b.Tell = strings.TrimSpace(b.Tell)
			if moment == atStop {
				var result struct{ Leave *bool }
				if json.Unmarshal([]byte(strings.TrimSpace(reply)), &result) != nil || result.Leave == nil || !*result.Leave && b.Tell == "" {
					return errors.New("no stop verdict or missing step")
				}
				b.Goal, b.Want, b.Switch = m.Goal, m.Goal.Job, ""
				return nil
			}
			if m.Goal == nil && bool(b.Leave) {
				b = Brief{Size: "answer"}
			}
			change := strings.TrimSpace(b.Switch) != ""
			b = b.settle(m.Goal, evs)
			if change && (b.Switch == "" || b.Tell == "") {
				return errors.New("no new assignment quoted from this session or no handoff")
			}
			if m.Goal == nil && b.Goal == nil && b.Size != "answer" {
				return errors.New("no assignment quoted from this session")
			}
			if s.Brief.Switch != "" && !bool(b.Resume) && !change {
				b = s.Brief
			}
			b.Leave = false
			return nil
		}
		old := func() bool { return overtaken(readState(statePath(s.Host, s.ID)).News) }
		_, err = ask(ctx, h, s, "low", prompt, m.minimalText(moment), read, old)
	}
	if errors.Is(err, errStale) {
		return // start over with everything
	}
	b = b.at(moment, s.waiting("user"))
	if moment == atNews && s.Brief.Goal != nil { // the work has begun: see itsParts
		b.Do = nil
	}
	for i := range b.Do {
		if b.Do[i].Who != "own session" {
			continue
		}
		if b.Do[i].With = h.opens(s.Record); b.Do[i].With == "" { // it cannot open one
			b.Do[i].Who = "helper"
		}
	}
	came := b.came(s.Brief)
	b = b.carry(s.Brief)
	became, stale, spoke, next := "nothing to change", false, s.waiting("user"), ""
	if b.Next != "" {
		next = " | they would say: " + b.Next
	}
	if b.Off != nil {
		became = names(b.Off.Hand, func(h Hand) string { return h.Course + ": " + h.What })
		if len(b.Do) > 0 {
			became += " | for others: " + names(b.Do, func(p Piece) string { return p.Result })
		}
	}
	given := task(evs)
	ordered := spoke || given != nil && slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == "peer" && e.From == given.From && e.At.After(s.Looked) })
	over := moment == atStop && bool(b.Leave) && s.waiting("stop") && err == nil
	// Keep a stop that follows these words until the fixed goal is known.
	// A later user message supersedes a stop from the previous turn.
	pending := 0
	for _, n := range s.News {
		if n.Kind == "user" {
			pending = 0
		} else if n.Kind == "stop" || n.Kind == "ask" {
			pending = n.N
		}
	}
	if moment != atNews || b.Goal == nil || b.Switch != "" || err != nil {
		pending = 0
	}
	defer func() {
		note(fmt.Sprintf("%s %s: %s after %s, %s%s", s.name(), moment, plural(len(s.News), "thing"), span(time.Since(began)), became, next))
	}()
	change(h.name, s.ID, func(s *State) {
		if stale = overtaken(s.News); stale {
			became = errStale.Error()
			return
		}
		s.Up, s.Root = firstOf(up, s.Up), root
		s.recall(evs)
		s.Left = append(s.Left, s.since(t)...)
		if err != nil {
			s.gaveUp(err.Error())
			became = "failed: " + err.Error()
		}
		s.News = slices.DeleteFunc(s.News, func(n News) bool { return n.N <= last && n.N != pending })
		if s.Looked = time.Now(); moment != atNews && err == nil {
			s.Saw, s.Busy = s.Looked, 0
		}
		if err != nil {
			return
		}
		if moment == atNews && ordered { // whoever gives it work has spoken: they, or the session that launched it
			s.Woken = 0
		}
		if b.Off != nil && b.Off.on() {
			s.Hands = append(s.Hands, clock(began)+" "+names(b.Off.Hand, func(h Hand) string { return h.What }))
			s.Hands = s.Hands[max(0, len(s.Hands)-handsMax):]
		}
		switch {
		case !bool(b.Leave):
			same := s.Brief.Goal == nil && b.Goal == nil || s.Brief.Goal != nil && b.Goal != nil && s.Brief.Goal.Job == b.Goal.Job
			s.Quiet = moment == atNews && !ordered && b.Drop == "" && (s.Given == s.N || s.Quiet) && same && b.Goal != nil
			s.Put = s.Put && (same || s.Brief.Goal == nil) // of another job they have not heard how it understands it
			if s.N++; moment != atStop && s.Given == s.N-1 && b.Off == nil && b.String() == s.Brief.String() && len(s.Left) == 0 {
				s.Given = s.N // word for word what it has read already
			}
			s.Brief, s.Done = b, false
			if b.idles() && b.Tell == "" {
				s.Given = s.N
			}
			for _, id := range b.Parts {
				if t[canon(id)] != nil {
					s.on(canon(id)) // from now on others see it there, and notes on it get here
				}
			}
			if came != "" {
				when := map[string]string{atNews: "when something had arrived", atLate: "while it was at work", atTimer: "while it was at work", atStop: "when it had stopped"}[moment]
				s.Past = append(s.Past, clock(began)+" "+when+", you "+came)
				s.Past = s.Past[max(0, len(s.Past)-pastMax):]
			}
			became = fmt.Sprintf("brief %d: %s", s.N, firstOf(b.Tell, became))
		case over && !s.Acted.After(began): // on Codex a goal can get it going again while somebody reads
			s.Given, s.Done, s.Woken = s.N, true, 0 // it is let go, so what it was not told yet has no use any more
			s.Brief, s.Lacks = b, missing(b.Bar)
		}
		s.Fails, s.Why = 0, ""
	})
	if stale {
		return
	}
	if err == nil {
		said := slices.DeleteFunc(slices.Clone(s.News), func(n News) bool { return n.Kind != "user" })
		for i := range said { // only of the last one it is known whether it corrects the session
			tally(bool(b.Again) && i == len(said)-1)
		}
	}
	if over || err == nil && b.Switch != "" && s.Brief.Switch == "" || err == nil && s.Acted.After(s.Grew) && time.Since(s.Grew) > time.Hour { // arbitrary: it can go on all day, or be sent back each time
		launch("grow", h.name, s.ID)
	}
}

// Whether all this helps shows in one number: how many of the user's messages have to correct a session.
// One character for each message.
func tallyFile() string { return filepath.Join(filepath.Dir(liveDir()), "corrections") }

func tally(again bool) {
	if f, err := os.OpenFile(tallyFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprint(f, map[bool]string{true: "1", false: "0"}[again])
		f.Close()
	}
}

// markMax is how long the record may take to say who sent a message. A hook sees bare text; the host
// writes the message down, and who it is from, a moment after its hooks have run.
var markMax = 3 * time.Second // arbitrary

// read reads the record, once more if need be until it shows who sent what looked typed. Words that
// another session or the app sent never count as the user's. And few hooks say which model a session runs on: the record does, with
// the request that comes right after the message.
func (s *State) read(h host) (evs []Event, err error) {
	size, model, err := int64(-1), s.Model, errors.New("the session has no record")
	for end := time.Now().Add(markMax); ; time.Sleep(100 * time.Millisecond) {
		if st, _ := os.Stat(s.Record); st != nil && st.Size() != size { // a new session may not have one yet
			size = st.Size()
			evs, err = readHere(h, s.Record)
			s.Model = firstOf(ccModel(s.Record), s.Model)
		}
		if s.senders(evs) && s.Model != "" || time.Now().After(end) {
			break
		}
	}
	if s.Model != model {
		change(s.Host, s.ID, func(now *State) { now.Model = s.Model })
	}
	var not []string
	for _, n := range s.News {
		if n.Kind == "other" {
			not = append(not, typed(n.Text))
		}
	}
	if slices.ContainsFunc(s.Said, func(x Words) bool { return slices.Contains(not, x.Text) }) {
		change(s.Host, s.ID, func(s *State) {
			s.Said = slices.DeleteFunc(s.Said, func(x Words) bool { return slices.Contains(not, x.Text) })
		})
	}
	return evs, err
}

// senders goes by what the record says about who sent what. It is false while something is not there yet.
func (s *State) senders(evs []Event) (all bool) {
	all = true
	for i, n := range s.News {
		if n.Kind != "user" {
			continue
		}
		clean, whole := squeeze(ccClean(n.Text)), squeeze(ccTags.ReplaceAllString(n.Text, ""))
		at := -1
		for j := len(evs) - 1; j >= 0 && at < 0 && evs[j].At.After(n.At.Add(-10*time.Second)); j-- { // arbitrary: "go on" may have been said before
			if t := squeeze(evs[j].Text); (evs[j].arrived() || evs[j].Kind == "goal" && evs[j].From == "user") && (t == clean || t == whole) {
				at = j
			}
		}
		if at < 0 {
			all = false
		} else if !evs[at].human() && evs[at].Kind != "goal" {
			s.News[i].Kind = "other"
		}
	}
	return all
}

// withNews adds what a hook has seen and the record does not show yet.
func withNews(evs []Event, news []News) []Event {
	const near = 200 // arbitrary: so far back from the end it may stand there already
	for _, n := range news {
		e := Event{At: n.At, Text: n.Text}
		switch n.Kind {
		case "user":
			e.Kind = "user"
		case "ask": // when they have spoken since, the record has it and what came of it
			if squeeze(n.Text) != "" && !slices.ContainsFunc(evs, func(x Event) bool { return x.human() && x.At.After(n.At) }) {
				e.Kind = "ask"
				evs = append(evs, e)
			}
			continue
		case "stop":
			if strings.TrimSpace(n.Text) != "" {
				// The hook knows the final reply, even if it repeats an earlier turn.
				e.Kind = "say"
				evs = append(evs, e)
			}
			continue
		case "other":
			e.Kind, e.From = "peer", n.From
			if n.From == "" { // the host may write it down only after its hooks have run
				if slices.ContainsFunc(evs[max(0, len(evs)-near):], func(x Event) bool {
					return x.arrived() && squeeze(x.Text) != "" && strings.Contains(squeeze(n.Text), head(squeeze(x.Text), 200))
				}) {
					continue
				}
				e.Kind, e.From = "report", "the host"
			}
		default:
			continue
		}
		if !slices.ContainsFunc(evs[max(0, len(evs)-near):], func(x Event) bool {
			return (x.Kind == e.Kind || e.human() && (x.human() || x.Kind == "goal" && x.From == "user")) && squeeze(x.Text) == squeeze(e.Text)
		}) {
			evs = append(evs, e)
		}
	}
	return evs
}

// keep puts a text of a session aside, in a folder next to live, for three days at most. Nobody could find out
// otherwise what the outsider had read when it judged wrong.
func keep(kind string, s State, text string) string {
	dir, who := filepath.Join(filepath.Dir(liveDir()), kind), strings.ReplaceAll(s.name(), "/", "-")+"-"
	os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, who+time.Now().Format("0102-150405.000000")+".txt")
	if os.WriteFile(path, []byte(text), 0o600) != nil {
		return ""
	}
	var mine []string
	all, _ := filepath.Glob(filepath.Join(dir, "*.txt")) // by name, so by time for each session
	for _, f := range all {
		if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > looksAge {
			os.Remove(f)
		} else if strings.HasPrefix(filepath.Base(f), who) {
			mine = append(mine, f)
		}
	}
	for _, f := range mine[:max(0, len(mine)-looksMax)] {
		os.Remove(f)
	}
	return path
}

// ask puts one question to one outsider. A slow or malformed answer is a
// failed look, not a reason to run a second model or repeat the same prompt.
func ask(ctx context.Context, h host, s State, effort, prompt, material string, good func(string) error, stale func() bool) (by string, err error) {
	ctx, stop := context.WithTimeout(ctx, answerMax)
	defer stop()
	prompt, material = veil(prompt), veil(material)
	if stale() {
		return "", errStale
	}
	text, err := h.ask(ctx, s, s.Model, effort, prompt, material)
	if err == nil {
		err = good(text)
	}
	keep("looks", s, prompt+material+"\n\n# The answer\n"+veil(text)+fmt.Sprintln("\n#", err))
	if err != nil {
		if ctx.Err() != nil {
			return h.name, errors.New("no answer in time")
		}
		return h.name, err
	}
	return h.name, nil
}
