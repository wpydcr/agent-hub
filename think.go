package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The outsider is one call to a model that has not followed the session. It gets what the record shows and is asked at two moments: while
// the session is at work, who could do some of it, and when it has stopped, whether all of it is there. When it is asked the gate decides, by
// how long the session has worked since somebody gave it something to do. What the outsider says is an opinion: it goes to the session
// once, it is kept for nobody, and no later look builds on it.

//go:embed prompts/course.md
var coursePrompt string

//go:embed prompts/stop.md
var stopPrompt string

// All arbitrary. Half of the answers take 15 seconds. On a bad connection the host's program connects again and again by itself, and most
// answers still come within two minutes: whoever gives up before that has paid for a look and lost it.
const (
	answerMax = 3 * time.Minute
	sharedMax = 8
	gapsMax   = 6
	looksMax  = 20 // kept of each session
	looksAge  = 72 * time.Hour
)

// pushes is how sure the outsider has to be that they push: at least as likely as not. Below it something is open that they would not have
// come back for, and to be sent back for that only costs them time.
const pushes = 50

// Arbitrary: a short outage puts the verdict on a stop off by no more than that.
var askAgain = 5 * time.Minute

// Arbitrary: a session often stops soon after an action. Whoever looks at the work waits so long and for the next thing it does, or the
// look at the stop comes on top of it and has seen nothing more but the reply. Advice reaches the session no earlier anyway.
var settles, goesOn = 30 * time.Second, 5 * time.Minute // the second for one long command

// longer is the next wait: twice as long, up to an hour. Without a network a question costs nothing, but where the answers are only slow
// each one given up may have been paid for.
func longer(wait time.Duration) time.Duration { return min(2*wait, 12*askAgain) }

// launch starts this program again in the background. Replaced in tests.
var launch = func(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return startDetached(self, args...)
}

// assignments are the messages that give this session work: the user's, and those of the session that launched it. Those keep their
// own label and never pass for the user's words.
func assignments(evs []Event) (out []Event) {
	given := task(evs)
	start := 0
	for i, e := range slices.Backward(evs) {
		if e.Kind == "goal" && e.From == "user" && e.Text == "" {
			start = i + 1
			break
		}
	}
	for i, e := range evs {
		if e.human() || i >= start && e.Kind == "goal" && e.From == "user" || given != nil && e.Kind == "peer" && given.From == e.From {
			out = append(out, e)
		}
	}
	return out
}

// Course is what a session is at, and who could do some of it. Whether its way is a good one nobody says: asked where it went wrong, the
// outsider spoke as often where they were content as where they were not, and held to what the record shows it was right less than half of
// the time.
type Course struct {
	Job   string       `json:"job"`
	Parts many[string] `json:"parts"` // ids on the project's map that this is about
	Share many[Piece]  `json:"share"`
}

// Piece is work that somebody else can do.
type Piece struct {
	Result string `json:"result"`
	Good   string `json:"good"`
	Start  yes    `json:"can_start"`
	Who    string `json:"who"`
}

// read takes the answer.
func (c *Course) read(reply string) error {
	if err := object(reply, c); err != nil {
		return err
	}
	if c.Job == "" && len(c.Share) == 0 {
		return errors.New("nothing about what it is at: " + tail(reply, 200))
	}
	seen := map[string]bool{}
	c.Share = slices.DeleteFunc(c.Share, func(p Piece) bool {
		again := seen[p.Result]
		seen[p.Result] = true
		return again || oneLine(p.Result) == "" || !bool(p.Start) || p.Who != "helper" && p.Who != direction
	})
	return nil
}

// opener is the host's tool that opens a session, where this one may have one work for it. One that another session launched has helpers.
func (s State) opener(h host) string {
	if s.child() || h.opens == nil {
		return ""
	}
	return h.opens(s.Record)
}

const direction = "own session" // who takes it, by the outsider

// offers is what the session is told of the work that others could do. A part for a session of its own it is told of once after they have
// spoken: beside an action that can be passed over, and nine times more did nothing. The look at a stop finds by itself what goes there.
// What it has not read yet it is told now.
func (c Course) offers(tool string, s State) (list []Piece) {
	for _, p := range c.Share[:min(4, len(c.Share))] { // arbitrary
		if p.Who != direction || tool == "" || !s.Offered || s.Advice != "" {
			list = append(list, p)
		}
	}
	return list
}

// advice is what the session gets to read of it. Nothing when all is well.
func (c Course) advice(h host, s State) string {
	tool := s.opener(h)
	list := c.offers(tool, s)
	if len(list) == 0 {
		return ""
	}
	// Asked to go on by itself where it could not, a session went on by itself. What it keeps, the user now hears of.
	begin := "agent-hub, from outside (no permission): others can do this now. Hand it out before your next step where permitted, or tell the user in one line why you keep it."
	if slices.ContainsFunc(list, func(p Piece) bool { return p.Who != direction || tool == "" }) {
		begin += " Give a subagent no chat history, only scope, inputs, limits and checks."
	}
	lines := []string{begin}
	for _, p := range list {
		what, good := short(p.Result, 160, 0), short(p.Good, 160, 0)
		if p.Who == direction && tool != "" { // with only its scope and no history, it came back after one round, and nobody gave it the next
			line := "- child session via `" + tool + "` " + offerIt + ", or the one that has been at it: " + part(what) + ". Give it the goal, what was tried and what came of it, to go on round after round until "
			if good == "" {
				lines = append(lines, line+"it is there.")
			} else {
				lines = append(lines, line+"this holds: "+good)
			}
			continue
		}
		role := "subagent"
		if p.Who == direction {
			role = "split into bounded subagent tasks if possible"
		}
		line := "- " + role + ": " + what
		if good != "" {
			line += " (verify: " + good + ")"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

const offerIt = "(offer it to the user if you may not)"

// part is the name of a part of the job, to stand inside a sentence.
func part(what string) string { return strings.TrimRight(what, ".。") }

// handOver goes with the gaps that no single step closes. Told the next step of such a part, a session does it itself, whatever it was
// advised before.
func handOver(tool string) string {
	return "\nWhat is for a session of its own, give away whole, with the goal, what was tried and what came of it, via `" + tool + "` " + offerIt + ", or back to the one that has been at it, to go on round after round. Do not make its next round yourself. Check what comes back, and send it on while something is missing."
}

// lookAt goes through the work of a session that is at it, in a process of its own. The gate has counted it already.
func lookAt(h host, id string) {
	start, s := time.Now(), readState(statePath(h.name, id))
	// They can make it void, and a stop that somebody looks at: that one sees the same and the reply as well. One that has stopped with
	// its helpers out goes on, and gets the advice then.
	moved := func(now State) bool { return now.Cut || !now.Word.Equal(s.Word) || now.Asked.After(start) }
	for now := readState(statePath(h.name, id)); time.Since(start) < goesOn && !now.Acted.After(start.Add(settles)) && !moved(now); now = readState(statePath(h.name, id)) {
		time.Sleep(min(settles, time.Second))
	}
	began := time.Now()
	evs, err := readHere(h, s.Record)
	s.sees(h, evs)
	t := readTree(s.Root)
	var c Course
	if err == nil {
		m := s.material(evs, t)
		err = ask(context.Background(), h, s, coursePrompt, m.atWork(), c.read, func() bool { return moved(readState(statePath(h.name, id))) })
	}
	outcome := "overtaken"
	s, _ = change(h.name, id, func(now *State) {
		if err != nil && !errors.Is(err, errStale) {
			if outcome = now.failed(err); !errors.As(err, new(noAnswer)) { // an answer that makes no sense was paid for, and that look is over
				now.Work.At = began
			}
			return
		}
		if moved(*now) || err != nil {
			return
		}
		now.Fails, now.Why, now.Work.At, now.Up, now.Boss, now.Root = 0, "", began, s.Up, s.Boss, s.Root
		now.About = short(c.Job, 120, 0)
		for _, id := range c.Parts {
			if t[canon(id)] != nil {
				now.on(canon(id)) // from now on others see it there, and notes on it get here
			}
		}
		outcome = "told nothing"
		tool := now.opener(h)
		told := c.offers(tool, *now)
		if now.Advice = c.advice(h, *now); now.Advice != "" {
			outcome = "told: " + oneLine(now.Advice)
		}
		for _, p := range told {
			now.Shared = append(now.Shared, clock(began)+" "+p.Who+": "+short(p.Result, 160, 0))
			now.Offered = now.Offered || p.Who == direction && tool != ""
		}
		var held []string // or the log reads as if nobody had found anything
		for _, p := range c.Share[:min(4, len(c.Share))] {
			if !slices.Contains(told, p) {
				held = append(held, short(p.Result, 160, 0))
			}
		}
		if len(held) > 0 {
			outcome += "; not told, as it has heard of one for a session of its own since they last spoke: " + strings.Join(held, "; ")
		}
		now.Shared = now.Shared[max(0, len(now.Shared)-sharedMax):]
	})
	note(fmt.Sprintf("%s work: %s after %s", s.name(), outcome, span(time.Since(began))))
}

func (s *State) failed(err error) string {
	if s.Fails++; s.Fails == 1 { // they are told once, not each time
		s.Why = err.Error()
	}
	return "failed: " + err.Error()
}

func (s State) unchecked() string {
	if s.Why == "" {
		return ""
	}
	return "agent-hub could not check this turn: " + s.Why
}

// sees takes over what only the whole record tells.
func (s *State) sees(h host, evs []Event) {
	_, up := h.origin(s.Record, evs)
	s.Up, s.Root, s.Model = firstOf(up, s.Up), workedOn(evs, s.Root), firstOf(ccModel(s.Record), s.Model)
	if slices.ContainsFunc(evs, Event.arrived) {
		s.Boss = ""
		if t := task(evs); t != nil {
			s.Boss = t.From
		}
	}
}

// verdict is what the outsider finds at a stop. Whether the session may stop is not for it to say: asked for a yes or no it said yes
// without looking, and asked for what is missing it always found something. It says how sure it is that they would push, and shows what
// for in two passages.
type verdict struct {
	Push any // a number, as a word at times
	Open []gap

	unmet, unasked []string // what is open and not worth sending it back for, and what no words of theirs ask for, nor the reply itself for sure
}

type gap struct {
	What, Quote, Line, Next string
	Outside                 any    // whether the step reaches beyond their machine or cannot be undone: only a plain false says no
	Rounds                  string // the direction it is part of, where no single step closes it
	own                     bool   // the quote is the session's: what it says itself is left to do or waits for a yes to
}

// goes says whether a gap is for a session of its own. Asked at another moment, about the work and not about what is missing, whoever
// looked named no direction, or one that had nothing to do with it.
func (g gap) goes(tool string) bool { return tool != "" && g.Rounds != "" && g.Outside == false }

// read keeps what the session has to do now, as far as both passages stand. given is all their words. A session that says itself what
// comes next and stops there, or asks for a yes to it, has settled it as well as they would, unless the step is one that it has to ask
// for. They push for that too, in so many words. What neither speaks of is not open.
func (v *verdict) read(raw string, given []Event, record, last string) error {
	*v = verdict{} // what an answer leaves out is not taken from the one before
	if err := object(raw, v); err != nil || v.Open == nil {
		return errors.New("no verdict in: " + tail(raw, 200))
	}
	all, broken := v.Open, false
	v.Open, record, last = nil, squeeze(record), squeeze(last)
	push, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v.Push)), 64)
	if err != nil || !(push >= 0 && push <= 100) {
		return errors.New("it does not say how sure it is that they push: " + tail(raw, 200))
	}
	for _, g := range all {
		g.What, g.Next, g.Rounds = oneLine(g.What), oneLine(g.Next), oneLine(g.Rounds)
		line, quote := squeeze(g.Line), squeeze(g.Quote)
		unclear := g.What == "" || g.Next == "" || line == "" || !strings.Contains(record, line)
		g.own = !slices.ContainsFunc(given, func(e Event) bool { return directQuote(e.Text, strings.TrimSpace(g.Quote)) })
		switch {
		case g.own && (unclear || push < pushes || g.Outside != false || quote == "" || !strings.Contains(last, quote)):
			v.unasked = append(v.unasked, g.What)
		case unclear:
			broken = true
		case push < pushes:
			v.unmet = append(v.unmet, g.What)
		default:
			v.Open = append(v.Open, g)
		}
	}
	if push >= pushes && broken && len(v.Open) == 0 {
		return errors.New("something they asked for is open by it, but not what, what to do or where that shows")
	}
	return nil
}

// missing is all of it in one line, for the log and the page.
func (v verdict) missing() string {
	var list []string
	for _, g := range v.Open {
		list = append(list, g.What)
	}
	return short(strings.Join(list, " "), 300, 0)
}

// sendBack is what the session gets to read. A step that others see or that cannot be undone is never an order: they decide on it.
// Nor is a step named of what goes round after round.
func (v verdict) sendBack(h host, s State) string {
	lines := []string{"agent-hub: " + map[bool]string{true: "you wrote "}[v.Open[0].own] + "“" + short(v.Open[0].Quote, 200, 60) + "”"}
	tool, away, whom := s.opener(h), "", "user"
	if s.child() { // nobody else talks to it
		whom = "parent"
	}
	if slices.ContainsFunc(v.Open, func(g gap) bool { return g.goes(tool) }) {
		away = handOver(tool)
	}
	end := away + "\nStay within the original permissions. Do not answer this hook or repeat the previous reply."
	for _, g := range v.Open {
		line := "- " + short(g.What, 250, 0)
		next := short(g.Next, 250, 0)
		switch {
		case g.goes(tool):
			line = "- For a session of its own: " + short(g.Rounds, 200, 0)
		case g.Outside != false:
			line += " Do not do this yourself, ask the " + whom + " first: " + next
		default:
			line += " " + next
		}
		lines = append(lines, line)
	}
	return head(strings.Join(lines, "\n"), tellMax-len([]rune(end))) + end
}

// judged looks at a stop. Nobody else is asked about it from then on, and the verdict holds only while the session stands where it stood.
// No hook comes again for a session that has stopped. So where no answer can be got, this one waits and asks again for as long as it may.
func judged(h host, c Call, s State, evs []Event, last string, err error, until time.Time, over func() bool) (a Answer) {
	moved := func(now State) bool {
		return now.Cut || !now.Ended.Equal(s.Ended) || !now.Word.Equal(s.Word) || over()
	}
	helpers := helping(h, c.Running, evs)
	mine, letter, out, asked := false, false, len(helpers) > 0, time.Now()
	_, bad := change(h.name, s.ID, func(now *State) {
		if mine = now.due(true, out) && !moved(*now); mine {
			rest := *now
			rest.Heard = asked
			letter = !rest.due(true, out) // nothing else sets this look off
			now.Asked = asked
		}
	})
	if !mine || bad != nil {
		return a
	}
	ctx, cancel := context.WithDeadline(context.Background(), until)
	defer cancel()
	began := time.Now()
	s.sees(h, evs)
	var v verdict
	if err == nil {
		m := s.material(evs, readTree(s.Root))
		m.Below = below(s, evs)
		m.Helpers, m.Broke = helpers, c.Broke
		for _, j := range c.Running {
			if j.File == "" {
				m.Running = append(m.Running, j.name())
			}
		}
		record, theirs := m.atStop(last), slices.Concat(assignments(evs), rules(evs), m.Here)
		stale := func() bool { return moved(readState(statePath(h.name, s.ID))) }
		for wait, told := askAgain, false; ; wait, told = longer(wait), true {
			err = ask(ctx, h, s, stopPrompt, record, func(raw string) error { return v.read(raw, theirs, record, last) }, stale)
			if !errors.As(err, new(noAnswer)) || time.Until(until) < wait {
				break
			}
			if !told {
				outcome := "overtaken"
				change(h.name, s.ID, func(now *State) {
					if !moved(*now) { // they read why if they write before there is an answer
						outcome = now.failed(err)
					}
				})
				note(s.name() + " stop: " + outcome + ", asking again until there is an answer")
			}
			for next := time.Now().Add(wait); time.Now().Before(next) && !stale(); {
				time.Sleep(min(time.Second, askAgain))
			}
		}
	}
	outcome := "overtaken"
	_, lost := change(h.name, s.ID, func(now *State) {
		if moved(*now) || errors.Is(err, errStale) {
			return
		}
		if err != nil {
			outcome = now.failed(err)
		}
		if errors.As(err, new(noAnswer)) {
			return
		}
		fresh := now.Acted.After(now.Stop.At) || now.News.After(now.Stop.At)
		if now.Stop, now.Owes = (glance{At: asked}), false; letter {
			now.Heard = asked
		}
		now.Work = now.Stop // it saw all that one at work would see
		if err != nil {
			return
		}
		now.Fails, now.Why, now.Up, now.Boss, now.Root = 0, "", s.Up, s.Boss, s.Root
		now.Unmet = short(strings.Join(v.unmet, " "), 300, 0)
		if now.Missing = v.missing(); len(v.Open) == 0 {
			outcome = "let go"
			if now.Unmet != "" {
				outcome += ", as they would more likely go along than push for this: " + now.Unmet
			} else if len(v.unasked) > 0 {
				outcome += ", as no words of theirs ask for this: " + short(strings.Join(v.unasked, " "), 300, 0)
			}
			return
		}
		now.Ended = time.Time{}
		now.Owes = fresh // when it has only read since it was sent back, whoever looks a third time sees no more, and it would go on for ever
		now.Gaps = append(now.Gaps, clock(began)+" "+now.Missing)
		now.Gaps = now.Gaps[max(0, len(now.Gaps)-gapsMax):]
		outcome = "sent back for " + now.Missing
		for _, g := range v.Open {
			if g.goes(now.opener(h)) {
				outcome += " (for a session of its own: " + short(g.Rounds, 160, 0) + ")"
			}
		}
		a.Wake = v.sendBack(h, *now)
	})
	note(fmt.Sprintf("%s stop: %s after %s", s.name(), outcome, span(time.Since(began))))
	if lost != nil { // it would be sent back for the same thing again
		return Answer{}
	}
	return a
}

// helping tells what each helper that is still out has been given. A host that lists them knows best who is alive; for the other one it
// goes by the record.
func helping(h host, running []Job, evs []Event) (lines []string) {
	out := stillOut(evs)
	line := func(name, brief string) {
		lines = append(lines, "- "+strings.TrimSuffix(name+": "+short(veil(brief), 500, 100), ": "))
	}
	if h.wait != "" {
		for _, e := range out {
			if time.Since(e.At) < backMax {
				line(firstOf(e.Note, e.To), e.Text)
			}
		}
	}
	for _, j := range running {
		if j.File == "" {
			continue
		}
		i := slices.IndexFunc(out, func(e Event) bool { return firstOf(e.Note, e.Text) == j.What })
		if i < 0 {
			line(j.name(), "")
			continue
		}
		line(j.name(), out[i].Text)
		out = slices.Delete(out, i, i+1)
	}
	return lines[max(0, len(lines)-12):] // arbitrary
}

// below is how the sessions are doing that this one has launched, and what it last wrote to each. One that has gone on in a copy still has
// those from before that. Who launched a session that nobody has looked at yet only its own record says.
func below(s State, evs []Event) (lines []string) {
	sent := map[string]string{}
	for _, e := range evs {
		if e.Kind == "dispatch" && e.Work == "message" && e.OK != nil && *e.OK && e.To != "" {
			sent[e.To] = e.Text
		}
	}
	origin := hosts[s.Host].origin
	before, _ := origin(s.Record, evs)
	all := recent()
	slices.SortFunc(all, func(a, b State) int { return b.Active.Compare(a.Active) })
	for _, c := range all {
		if c.Host != s.Host || c.ID == s.ID || !c.child() {
			continue
		}
		if c.Up == "" {
			_, c.Up = origin(c.Record, nil)
		}
		if !s.launched(c) && !slices.ContainsFunc(before, func(f string) bool { return samePath(f, c.Up) }) {
			continue
		}
		how := "stopped " + ago(c.Ended)
		switch {
		case c.Cut:
			how = "interrupted by the user"
		case c.works() && time.Since(c.Active) < hangs:
			how = "at work, active " + ago(c.Active)
		case c.works():
			how = "no sign of it for " + span(time.Since(c.Active))
		}
		if missing := strings.TrimSpace(c.Missing + " " + c.Unmet); missing != "" {
			how += "; missing when it stopped: " + missing
		}
		if text := sent[c.ID]; text != "" {
			how += fmt.Sprintf("; this session wrote to it: %q", short(veil(text), 600, 0))
		}
		lines = append(lines, "- "+firstOf(c.About, c.name())+": "+how)
	}
	return lines[:min(12, len(lines))] // arbitrary
}

var errStale = errors.New("overtaken by something new")

// noAnswer is why nothing came back. An answer that makes no sense is something else: it was paid for, and that look is over.
type noAnswer struct{ error }

// ask puts one question to the outsider.
func ask(ctx context.Context, h host, s State, prompt, material string, good func(string) error, stale func() bool) error {
	ctx, stop := context.WithTimeout(ctx, answerMax)
	defer stop()
	prompt, material = veil(prompt), veil(material)
	if stale() {
		return errStale
	}
	watched := make(chan struct{})
	go func() { // nobody waits for an answer to what is over
		defer close(watched)
		for tick := time.NewTicker(time.Second); ; {
			select {
			case <-ctx.Done():
				tick.Stop()
				return
			case <-tick.C:
				if stale() {
					stop()
				}
			}
		}
	}()
	text, err := h.ask(ctx, s, s.Model, "low", prompt, material)
	if err != nil {
		err = noAnswer{err}
	} else {
		err = good(text)
		keep("looks", s, prompt+material+"\n\n# The answer\n"+veil(text)+fmt.Sprintln("\n#", err))
	}
	over := ctx.Err()
	stop()
	<-watched
	switch {
	case err != nil && errors.Is(over, context.Canceled): // called off above. That is no failure to tell anybody of
		return errStale
	case err != nil && over != nil:
		_, why, _ := strings.Cut(err.Error(), context.DeadlineExceeded.Error())
		return noAnswer{errors.New("no answer in time" + why)}
	}
	return err
}

// inOrder is how a text that is kept tells its time in its name. With the year, or what was written first in January went first.
const inOrder = "20060102-150405.000000"

// keep puts a text of a session aside, in a folder next to live, for three days at most. Nobody could find out
// otherwise what the outsider had read when it judged wrong.
func keep(kind string, s State, text string) string {
	dir, who := filepath.Join(filepath.Dir(liveDir()), kind), strings.ReplaceAll(s.name(), "/", "-")+"-"
	os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, who+time.Now().Format(inOrder)+".txt")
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
