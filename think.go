package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

//go:embed prompts/glance.md
var glancePrompt string

// All arbitrary. An answer took 7 to 40 seconds in trials.
const (
	secondAfter = 30 * time.Second // nothing back by then: ask again, the first good answer counts
	answerMax   = 90 * time.Second
	glanceMax   = 25 * time.Second
	beatMax     = 10 * time.Second // no sign of life for longer: the thinker is gone
)

var errStale = errors.New("the user spoke again")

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
func think(s State) {
	if len(s.News) > 0 && time.Since(s.Beat) > beatMax {
		launch("think", s.Host, s.ID)
	}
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
	moment := atNews
	if !s.waiting("user", "other") {
		moment = atStop
		if s.waiting("timer") {
			moment = atTimer
		}
	}
	evs, parent, err := s.read(h)
	evs = withNews(evs, s.News)
	m := Material{Events: evs, Parent: parent, Kept: keptWords(), Dir: firstOf(s.Dir, s.Root), Open: s.Open}
	t := readTree(s.Root)
	if m.Wrote = t.wrote(); len(t) > 0 {
		m.Tree = t.overview(append(others(s), s), overviewMax)
		for _, id := range s.Nodes[max(0, len(s.Nodes)-3):] {
			m.Tree += "\n" + t.card(id, nil, cardMax)
		}
	}
	if s.N > 0 && !s.waiting("user") {
		m.Brief = s.Brief.String()
	}
	var b Brief
	if len(evs) > 0 {
		err = ask(ctx, h, s, "medium", thinkPrompt+m.text(moment), func(reply string) (err error) {
			b, err = parseBrief(reply, slices.Concat(evs, parent, m.Wrote))
			return err
		}, func() bool {
			return slices.ContainsFunc(readState(statePath(s.Host, s.ID)).News, func(n News) bool { return n.N > last && n.Kind == "user" })
		})
	}
	b = b.at(moment)
	if errors.Is(err, errStale) {
		return // what is thought through now would not contain their last words: start over with them
	}
	became := "nothing to change"
	defer func() {
		note(fmt.Sprintf("%s %s: %s after %s, %s", s.name(), moment, plural(len(s.News), "thing"), span(time.Since(began)), became))
	}()
	change(h.name, s.ID, func(s *State) {
		s.News = slices.DeleteFunc(s.News, func(n News) bool { return n.N <= last })
		s.Looked, s.Why = time.Now(), ""
		switch {
		case err != nil:
			s.Fails++
			s.Why = err.Error()
			became = "failed: " + s.Why
			return
		case !bool(b.Leave):
			s.N++
			s.Brief, s.Sent, s.Held, s.Refused, s.Passed = b, 0, false, 0, nil
			for _, id := range b.Parts {
				if t[canon(id)] != nil {
					s.on(canon(id)) // from now on others see it there, and notes on it get here
				}
			}
			became = fmt.Sprintf("brief %d: %s", s.N, b.Tell)
		case moment == atStop:
			s.Given = s.N // all is there, so what it was not told yet has no use any more
		}
		s.Fails = 0
	})
	if err == nil && s.waiting("user") {
		tally(bool(b.Again))
	}
	if moment == atStop && b.Leave {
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
// another session or the app sent never count as the user's.
func (s *State) read(h host) (evs, parent []Event, err error) {
	size, err := int64(-1), errors.New("the session has no record")
	for end := time.Now().Add(markMax); ; time.Sleep(100 * time.Millisecond) {
		if st, _ := os.Stat(s.Record); st != nil && st.Size() != size { // a new session may not have one yet
			size = st.Size()
			evs, parent, err = readWhole(h.read, h.origin, s.Record)
		}
		if s.senders(evs) || time.Now().After(end) {
			break
		}
	}
	var not []string
	for _, n := range s.News {
		if n.Kind == "other" {
			not = append(not, short(n.Text, saidMax, 0))
		}
	}
	if slices.ContainsFunc(s.Said, func(x string) bool { return slices.Contains(not, x) }) {
		change(s.Host, s.ID, func(s *State) {
			s.Said = slices.DeleteFunc(s.Said, func(x string) bool { return slices.Contains(not, x) })
		})
	}
	return evs, parent, err
}

// senders goes by what the record says about who sent what. It is false while something is not there yet.
func (s *State) senders(evs []Event) (all bool) {
	all = true
	for i, n := range s.News {
		if n.Kind != "user" {
			continue
		}
		typed, whole := squeeze(ccClean(n.Text)), squeeze(ccTags.ReplaceAllString(n.Text, ""))
		at := -1
		for j := len(evs) - 1; j >= 0 && at < 0 && evs[j].At.After(n.At.Add(-10*time.Second)); j-- { // arbitrary: "go on" may have been said before
			if t := squeeze(evs[j].Text); evs[j].arrived() && (t == typed || t == whole) {
				at = j
			}
		}
		if at < 0 {
			all = false
		} else if !evs[at].human() {
			s.News[i].Kind = "other"
		}
	}
	return all
}

// withNews adds what a hook has seen and the record does not show yet.
func withNews(evs []Event, news []News) []Event {
	for _, n := range news {
		e := Event{At: n.At, Text: n.Text}
		switch n.Kind {
		case "user":
			e.Kind = "user"
		case "ask":
			e.Kind = "say"
		case "other":
			if n.From == "" {
				continue
			}
			e.Kind, e.From = "peer", n.From
		default:
			continue
		}
		if !slices.ContainsFunc(evs[max(0, len(evs)-200):], func(x Event) bool { return x.Kind == e.Kind && squeeze(x.Text) == squeeze(e.Text) }) {
			evs = append(evs, e)
		}
	}
	return evs
}

// ask puts one question to the outsider. When the first answer is slow or useless it asks once more.
func ask(ctx context.Context, h host, s State, effort, input string, good func(string) error, stale func() bool) error {
	ctx, stop := context.WithTimeout(ctx, answerMax)
	defer stop()
	type reply struct {
		text string
		err  error
	}
	got := make(chan reply, 2)
	asked, open := 0, 0
	start := func() {
		if asked < 2 {
			asked, open = asked+1, open+1
			go func() { t, err := h.ask(ctx, s.Exe, s.Model, effort, input); got <- reply{t, err} }()
		}
	}
	start()
	look := time.NewTicker(300 * time.Millisecond)
	defer look.Stop()
	second := time.After(secondAfter)
	for {
		select {
		case r := <-got:
			open--
			if r.err == nil {
				r.err = good(r.text)
			}
			if r.err == nil {
				return nil
			}
			if start(); open == 0 {
				return r.err
			}
		case <-second:
			note(s.name() + ": no answer yet, asking a second time")
			start()
		case <-look.C:
			if stale() {
				return errStale
			}
		case <-ctx.Done():
			return errors.New("no answer in time")
		}
	}
}

// glance asks one small question about one action that looks like breaking what the user set.
func glance(h host, s State, action string) (breaks bool, why string, err error) {
	var out struct {
		Breaks bool
		Why    string
	}
	set := "They want: " + s.Brief.Want + "\n"
	for _, r := range s.Brief.Holds {
		set += r.String() + "\n"
	}
	ctx, stop := context.WithTimeout(context.Background(), glanceMax)
	defer stop()
	err = ask(ctx, h, s, "low", glancePrompt+"# What the user set\n"+set+"\n# What the session is about to do\n"+head(action, 2500)+"\n", func(reply string) error {
		return lastObject(reply, &out)
	}, func() bool { return false })
	return out.Breaks && err == nil, out.Why, err
}
