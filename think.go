package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The outsider is one call to a model that has not followed the session. It gets what the record shows and is asked at two moments: while
// the session is at work, where that leads, and when it has stopped, whether all of it is there. When it is asked the gate decides, by
// how long the session has worked since somebody gave it something to do. What the outsider says is an opinion: it goes to the session
// once, it is kept for nobody, and no later look builds on it.

//go:embed prompts/course.md
var coursePrompt string

//go:embed prompts/stop.md
var stopPrompt string

// All arbitrary. Half of the answers take 15 seconds. On a bad connection the host's program connects again and again by itself, and most
// answers still come within two minutes: whoever gives up before that has paid for a look and lost it.
const (
	answerMax  = 3 * time.Minute
	advisedMax = 3
	sharedMax  = 8
	gapsMax    = 6
	looksMax   = 20 // kept of each session
	looksAge   = 72 * time.Hour
)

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

// Course is where the work of a session leads.
type Course struct {
	Job   string       `json:"job"`
	Parts many[string] `json:"parts"` // ids on the project's map that this is about
	Hand  many[Hand]   `json:"in_hand"`
	Share many[Piece]  `json:"share"`
	Say   string       `json:"say"`
	Tell  string       `json:"tell_them"`
}

// Hand is one of the things a session is at. Each gets its own verdict: with one for all of them, the piece that is right
// covered up for the others in 9 of 14 looks that let a session go on the wrong way.
type Hand struct {
	What    string `json:"what"`
	Against string `json:"against"`
	Course  string `json:"course"`
}

func (h Hand) is(verdict string) bool { return strings.Contains(strings.ToLower(h.Course), verdict) }

// Piece is work that somebody else can do.
type Piece struct {
	Result string `json:"result"`
	Good   string `json:"good"`
	Start  yes    `json:"can_start"`
	Who    string `json:"who"`
}

// read takes the answer. A correction needs something that is off its way, and one in the user's name needs their words.
func (c *Course) read(reply string, evs []Event) error {
	if err := object(reply, c); err != nil {
		return err
	}
	c.Hand = slices.DeleteFunc(c.Hand, func(h Hand) bool { return h.What == "" || h.Course == "" })
	if len(c.Hand) == 0 && c.Job == "" { // with a job and nothing in hand yet there is nothing to say
		return errors.New("nothing about what it is at: " + tail(reply, 200))
	}
	off := slices.ContainsFunc(c.Hand, func(h Hand) bool {
		if h.is("against them") {
			_, by, ok := whose(h.Against, evs)
			return ok && by == ""
		}
		return !h.is("on its way")
	})
	if c.Say = oneLine(c.Say); !off {
		c.Say, c.Tell = "", ""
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
	var lines []string
	if c.Say != "" && !slices.Contains(s.Advised, c.Say) {
		lines = append(lines, "agent-hub, from outside (a suggestion, no permission): "+short(c.Say, 600, 0))
	}
	tool := s.opener(h)
	list := c.offers(tool, s)
	if len(list) == 0 {
		return strings.Join(lines, "\n")
	}
	// Asked to go on by itself where it could not, a session went on by itself. What it keeps, the user now hears of.
	begin := "agent-hub, from outside (no permission): others can do this now. Hand it out before your next step where permitted, or tell the user in one line why you keep it."
	if slices.ContainsFunc(list, func(p Piece) bool { return p.Who != direction || tool == "" }) {
		begin += " Give a subagent no chat history, only scope, inputs, limits and checks."
	}
	lines = append(lines, begin)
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
		err = ask(context.Background(), h, s, coursePrompt, m.atWork(s.Advised), func(raw string) error { return c.read(raw, evs) }, func() bool { return moved(readState(statePath(h.name, id))) })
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
		outcome = "on its way"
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
		if c.Say != "" && now.Advice != "" {
			now.Tells = "agent-hub: " + short(firstOf(c.Tell, c.Say), 200, 0)
			now.Advised = append(now.Advised, c.Say)
			now.Advised = now.Advised[max(0, len(now.Advised)-advisedMax):]
		}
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

// verdict is what the outsider finds open at a stop. Whether the session may stop is not for it to say: asked for a yes or no it said
// yes without looking. It has to show each gap in two passages and say who has to move, and the rest follows from that.
type verdict struct {
	Job  string
	Open []gap
	Asks many[plea]

	unmet []string // what is open and not for the session to move on
}

type gap struct {
	What, Quote, Line, Turn, Next string
	Outside                       any    // whether the step reaches beyond their machine or cannot be undone: only a plain false says no
	Rounds                        string // the direction it is part of, where no single step closes it
}

// goes says whether a gap is for a session of its own. Asked at another moment, about the work and not about what is missing, whoever
// looked named no direction, or one that had nothing to do with it.
func (g gap) goes(tool string) bool { return tool != "" && g.Rounds != "" && g.Outside == false }

// plea is something that the last reply leaves to them. Whose it is, asked for each by itself, shows what a list of gaps does not: that
// they settled it before, or that another session waits for it. The step that comes with it is not read, as it may publish or pay.
type plea struct{ Ask, Whose, Quote string }

// read keeps what the session itself has to do now and what it leaves to them and should not, as far as the passages stand where they
// are said to: given has all that is their words.
func (v *verdict) read(raw string, given []Event, record, reply string) error {
	if err := object(raw, v); err != nil || v.Open == nil {
		return errors.New("no verdict in: " + tail(raw, 200))
	}
	all := v.Open
	v.Open, v.unmet = []gap{}, nil
	record, reply = squeeze(record), squeeze(reply)
	said := func(quote string) bool {
		return slices.ContainsFunc(given, func(e Event) bool { return directQuote(e.Text, strings.TrimSpace(quote)) })
	}
	claimed := false
	for _, g := range all {
		mine := g.Turn == "session"
		if !mine && g.Turn != "nobody" && g.Turn != "user" {
			continue
		}
		claimed = claimed || mine
		g.What, g.Next, g.Rounds = oneLine(g.What), oneLine(g.Next), oneLine(g.Rounds)
		line := squeeze(g.Line)
		if g.What == "" || mine && g.Next == "" || !said(g.Quote) || line == "" || !strings.Contains(record, line) {
			continue
		}
		if mine {
			v.Open = append(v.Open, g)
		} else {
			v.unmet = append(v.unmet, g.What)
		}
	}
	v.Asks = slices.DeleteFunc(v.Asks, func(l plea) bool {
		if l.Whose != "session" && l.Whose != "elsewhere" {
			return true
		}
		claimed = true
		ask := squeeze(l.Ask)
		return ask == "" || !strings.Contains(reply, ask) || l.Whose == "session" && strings.TrimSpace(l.Quote) != "" && !said(l.Quote)
	})
	if claimed && v.nothing() {
		return errors.New("something is open by it, but not what, what to do, who asked for it or where that shows")
	}
	return nil
}

func (v verdict) nothing() bool { return len(v.Open)+len(v.Asks) == 0 }

func (v verdict) leaves(whose string) (list []plea) {
	for _, l := range v.Asks {
		if l.Whose == whose && len(list) < 4 { // arbitrary, as many as there are gaps
			list = append(list, l)
		}
	}
	return list
}

// missing is all of it in one line, for the log and the page.
func (v verdict) missing() string {
	var list []string
	for _, g := range v.Open {
		list = append(list, g.What)
	}
	text, also := short(strings.Join(list, " "), 300, 0), "the reply asks them for what "
	if text != "" {
		also = " Also, " + also
	}
	for _, x := range [][2]string{{"session", "is settled or its own to do"}, {"elsewhere", "is not part of this job"}} {
		for _, l := range v.leaves(x[0]) {
			text, also = text+also+x[1]+": “"+short(l.Ask, 80, 0)+"”", "; what "
		}
	}
	return text
}

// sendBack is what the session gets to read. A step that others see or that cannot be undone is never an order: they decide on it.
// Where the reply has asked them for something that they settled, no step is named at all. It is mostly the same thing as one of the
// gaps, and to be told to ask first is then as wrong as to be told to do it: that is between their words and the permissions it has.
// Nor is a step named of what goes round after round.
func (v verdict) sendBack(h host, s State) string {
	lines, quoted, own := []string{"agent-hub, about your last reply:"}, "", v.leaves("session")
	tool, away := s.opener(h), ""
	if slices.ContainsFunc(v.Open, func(g gap) bool { return g.goes(tool) }) {
		away = handOver(tool)
	}
	end := away + "\nStay within the original permissions. Do not answer this hook or repeat the previous reply."
	if len(v.Open) > 0 {
		quoted = v.Open[0].Quote
		lines[0] = "agent-hub: “" + short(quoted, 200, 60) + "”"
	}
	for _, l := range own {
		line := "- You ask for this: “" + short(l.Ask, 120, 0) + "”"
		if l.Quote != "" && l.Quote != quoted {
			line += ", though you were told: “" + short(l.Quote, 120, 0) + "”"
		}
		lines = append(lines, line+".")
	}
	if len(own) > 0 {
		now := "what needs no yes, do now"
		if away != "" {
			now = "what needs no yes goes ahead now"
		}
		lines = append(lines, "Go by what you were told and the permissions you have: "+now+". Leave the rest as asked.")
	}
	for _, l := range v.leaves("elsewhere") {
		lines = append(lines, "- “"+short(l.Ask, 120, 0)+"” is not part of this job. Do not bring it to the user again, and do not do it yourself.")
	}
	for _, g := range v.Open {
		line := "- " + short(g.What, 250, 0)
		next := short(g.Next, 250, 0)
		switch {
		case g.goes(tool):
			line = "- For a session of its own: " + short(g.Rounds, 200, 0)
		case len(own) > 0:
		case g.Outside != false:
			line += " Do not do this yourself, ask the user first: " + next
		default:
			line += " " + next
		}
		lines = append(lines, line)
	}
	return head(strings.Join(lines, "\n"), tellMax-len([]rune(end))) + end
}

// asksPart is where the question of a stop deals with what the reply asks for.
var asksPart = regexp.MustCompile(`(?s)"asks": .*?\n\n|,"asks":\[.*?\]`)

// stopQuestion leaves that out for a child: its reply goes to the session that launched it, and that one says what it may be asked for.
func stopQuestion(child bool) string {
	if child {
		return asksPart.ReplaceAllString(stopPrompt, "")
	}
	return stopPrompt
}

// judged looks at a stop. Nobody else is asked about it from then on, and the verdict holds only while the session stands where it stood.
// No hook comes again for a session that has stopped. So where no answer can be got, this one waits and asks again for as long as it may.
func judged(h host, c Call, s State, evs []Event, last string, err error, until time.Time, over func() bool) (a Answer) {
	moved := func(now State) bool {
		return now.Cut || !now.Ended.Equal(s.Ended) || !now.Word.Equal(s.Word) || over()
	}
	helpers := helping(h, c.Running, evs)
	out := len(helpers) > 0
	mine, asked := false, time.Now()
	_, bad := change(h.name, s.ID, func(now *State) {
		if mine = now.due(true, out) && !moved(*now); mine {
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
			err = ask(ctx, h, s, stopQuestion(s.child()), record, func(raw string) error { return v.read(raw, theirs, record, last) }, stale)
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
		now.Stop, now.Owes = glance{At: asked}, false
		now.Work = now.Stop // it saw all that one at work would see
		if err != nil {
			return
		}
		now.Fails, now.Why, now.Up, now.Boss, now.Root = 0, "", s.Up, s.Boss, s.Root
		now.Unmet = short(strings.Join(v.unmet, " "), 300, 0)
		if now.Missing = v.missing(); v.nothing() {
			outcome = "let go"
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

// below is how the sessions are doing that this one has launched, and what it last wrote to each.
func below(s State, evs []Event) (lines []string) {
	sent := map[string]string{}
	for _, e := range evs {
		if e.Kind == "dispatch" && e.Work == "message" && e.OK != nil && *e.OK && e.To != "" {
			sent[e.To] = e.Text
		}
	}
	for _, c := range recent() {
		if c.Host != s.Host || c.ID == s.ID || !s.launched(c) {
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
