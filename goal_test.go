package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The goal is settled when they give the work. After that only words of theirs move it.

func goalBrief(job, quote string) string {
	b, _ := json.Marshal(cxObject{"goal": cxObject{"job": job, "kind": "answer", "ends_in": "What they have at the end of: " + job, "beside": []any{"Mending what one of them lacks"}, "quote": quote, "tell_them": "The job: " + job},
		"bar": []any{cxObject{"must": "Something they need", "there": "no"}}, "size": "work", "tell_them": "Not there yet"})
	return string(b)
}

// types is a word of theirs that the hook tells about and the host writes down.
func (st *stage) types(text string) {
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
	st.call("news", Call{User: true, Text: text})
}

func TestGoalStands(t *testing.T) {
	for _, work := range []struct{ name, first, job, later, other string }{
		{"a purchase", "Find us a van for the choir, eight seats, and say which one", "Choose a van for the choir", "The heating in the second one is broken, that will not do", "Repair the heating of the second van"},
		{"research", "Compare the three archives and tell me where the letters are likely to be", "Compare three archives", "Why is the second catalogue so hard to read?", "Clean up the second catalogue"},
		{"a text", "Write the speech for my sister's wedding", "Write the wedding speech", "The joke about the boat is too long", "Shorten the joke about the boat"},
	} {
		st := onStage(t)
		st.reply.Store(goalBrief(work.job, work.first))
		st.types(work.first)
		if a := st.write("notes.md"); !strings.Contains(a.Deny, "What they want: "+work.job) || !strings.Contains(a.Deny, "not part of it: Mending") || a.Show != "The job: "+work.job+" What they have at the end of: "+work.job {
			t.Errorf("%s: the goal has to reach the session and them: %q / %q", work.name, a.Deny, a.Show)
		}
		st.call("batch", Call{})

		// The outsider takes what the session is at for the job, and has only their first words for it.
		time.Sleep(5 * time.Millisecond)
		st.reply.Store(goalBrief(work.other, work.first))
		st.types(work.later)
		st.busy.Wait()
		if s := st.state(); s.Brief.Goal.Job != work.job || s.Brief.Want != work.job {
			t.Errorf("%s: it moved without a word of theirs, to %s", work.name, s.Brief.Goal.Job)
		}
		if in := st.asked.Load().(string); !strings.Contains(in, "# The goal, settled") || strings.Index(in, "# The goal, settled") > strings.Index(in, "# What they said") {
			t.Error(work.name + ": the outsider does not get to see it first")
		}

		// Their complaint has been weighed by now. No later look makes a job of it.
		st.reply.Store(goalBrief(work.other, work.later))
		st.write("notes.md")
		st.call("batch", Call{})
		st.call("stop", Call{Text: "Done."})
		st.busy.Wait()
		if s := st.state(); s.Brief.Goal.Job != work.job {
			t.Errorf("%s: an old complaint has become the job: %s", work.name, s.Brief.Goal.Job)
		}

		// They give another job.
		time.Sleep(5 * time.Millisecond)
		st.reply.Store(goalBrief("Book the hall", "Book the hall instead"))
		st.types("Leave that. Book the hall instead")
		st.busy.Wait()
		if s := st.state(); s.Brief.Goal.Job != "Book the hall" {
			t.Errorf("%s: they gave another job, and it still goes by %s", work.name, s.Brief.Goal.Job)
		}
	}
}

// Whoever looks in after ten minutes measures against it, and what the session is told names that job and no other.
func TestGoalAtTheLook(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": goalBrief("Choose a van for the choir", "say which one"),
		"course": `{"job":"Get the second van to run","ends_in":"A van that runs","in_hand":[{"what":"Repairing the heating","without":"nothing","course":"lost sight"}],"say":"Which one?","tell_them":"Off the heating"}`})
	st.types("Find us a van for the choir and say which one")
	st.write("notes.md")
	st.call("batch", Call{})
	st.later(time.Hour)
	st.write("notes.md")
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.HasPrefix(in, coursePrompt[:60]) || !strings.Contains(in, "Choose a van for the choir\nIt ends in: ") {
		t.Error("the look does not have the goal in front of it")
	} else if goal, _, _ := strings.Cut(in[strings.Index(in, "# The goal"):], "\n\n"); !strings.Contains(goal, over["answer"]) {
		t.Error("nobody tells the look when a job of that kind is over:", goal)
	}
	if a := st.write("notes.md"); !strings.Contains(a.Deny, "The job they gave: Choose a van for the choir") || strings.Contains(a.Deny, "Get the second van to run") {
		t.Error("the session is measured against something else:", a.Deny)
	}
}

// A goal stands, so the outsider leaves it out, as it is told to. The rest of what it says counts all the same.
func TestGoalLeftOut(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Choose a van for the choir", "say which one"))
	st.types("Find us a van for the choir and say which one")
	st.write("notes.md")
	st.call("batch", Call{})
	st.reply.Store(`{"bar":[{"must":"Room for the harp","quote":"the harp has to go in","there":"no"}],"size":"work"}`)
	st.types("And the harp has to go in")
	if a := st.write("notes.md"); !strings.Contains(a.Deny, "What they want: Choose a van for the choir") || !strings.Contains(a.Deny, "Room for the harp") {
		t.Errorf("what they said last is lost: %q %q", a.Deny, a.Show)
	}
}

// When a job of a kind is over the program says, each time in the same words. A kind it does not know gets nothing said about it.
func TestKinds(t *testing.T) {
	for kind := range over {
		if !strings.Contains(thinkPrompt, `"`+kind+`": to `) {
			t.Errorf("the outsider is not told what %q is", kind)
		}
	}
	for kind, is := range map[string]string{"answer": "another job", "thing": "where they will use it", "cure": "everywhere it shows", "care": "each of those", "a verb": "", "": ""} {
		if s := (Goal{Job: "Plan the garden", Kind: kind}).String(); !strings.Contains(s, is) || is == "" && s != "Plan the garden" {
			t.Errorf("%q: %s", kind, s)
		}
	}
}

// The program came in when the work was half done, or an older version wrote the state. The goal is settled before anything
// is measured.
func TestGoalComesFirst(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": goalBrief("Choose a van for the choir", "say which one"), "stop": `{"leave":true}`})
	st.types("Find us a van for the choir and say which one")
	st.write("notes.md")
	st.call("batch", Call{})
	change("claude", "s1", func(s *State) { s.Brief.Goal = nil })
	st.later(time.Hour)
	st.write("notes.md")
	st.busy.Wait()
	if in := st.asked.Load().(string); !strings.HasPrefix(in, thinkPrompt[:60]) || st.state().Brief.Goal == nil {
		t.Error("it was measured against nothing")
	}
}

// The session that launched this one has come off the way itself. What it writes later does not make another job of this one.
func TestGoalAndLetters(t *testing.T) {
	first := Event{Kind: "peer", From: "s9", Text: "Take over the van: choose one for the choir", At: time.Now().Add(-2 * time.Hour)}
	said := Event{Kind: "user", Text: "We need a van for the choir", At: first.At.Add(-time.Hour)}
	evs := []Event{said, first, {Kind: "peer", From: "s9", Text: "First repair the heating of the second one, that is more urgent", At: time.Now()}}
	stands := Brief{Goal: &Goal{Job: "Choose a van", Quote: first.Text}}.settle(nil, evs[:2]).Goal
	if b := (Brief{Goal: &Goal{Job: "Repair the heating", Quote: evs[2].Text}}).settle(stands, evs); b.Goal.Job != "Choose a van" {
		t.Error("a letter has moved it:", b.Goal.Job)
	}
	evs = append(evs, Event{Kind: "user", Text: "Forget the van and book the hall", At: time.Now()})
	if b := (Brief{Goal: &Goal{Job: "Book the hall", Quote: "book the hall"}}).settle(stands, evs); b.Goal.Job != "Book the hall" {
		t.Error("they cannot move it any more:", b.Goal.Job)
	}
}

// They have to see what the session takes the job to be. The line of a hook does not reach them in every app, so the session
// says it. It is told so while it reads their first word, and in a session that was at work before there was a goal, at their
// next one; not again after that, and not when a letter comes in.
func TestGoalIsPutToThem(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Choose a van for the choir", "say which one"))
	news := func(user bool, text string) bool {
		defer st.busy.Wait()
		return strings.Contains(st.call("news", Call{User: user, Text: text}).Tell, putIt)
	}
	if news(false, "<task-notification> a helper is back") {
		t.Error("nobody has given it anything to do")
	}
	st = onStage(t)
	st.reply.Store(goalBrief("Choose a van for the choir", "say which one"))
	if !news(true, "Find us a van for the choir and say which one") {
		t.Error("they do not get to see what it takes the job to be")
	}
	for _, x := range []string{"one small change", "begin your reply", "what it ends in", "how you mean to do it and where", "a guess", "without waiting", "if it changes"} {
		if !strings.Contains(putIt, x) {
			t.Errorf("%q: they can put nothing right that they do not hear in time, or it stands still for them", x)
		}
	}
	if news(true, "And the harp has to go in") {
		t.Error("it says it again at each word of theirs")
	}
	change("claude", "s1", func(s *State) { s.Put = false })
	if !news(true, "Go on") {
		t.Error("it was at work before there was a goal, and they never hear of one")
	}
}

// One letter after the other comes in, and what is wanted is written out anew each time. The session gets to read it beside its
// next action. That action is refused only when something has to stop, or when they have spoken.
func TestLetterRefusesNothing(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Choose a van for the choir", "say which one"))
	st.types("Find us a van for the choir and say which one")
	st.write("notes.md")
	st.call("batch", Call{})
	letter := func(i, bar, more string) Answer {
		st.reply.Store(`{"changes":true,"bar":[{"must":"` + bar + `","there":"no"}],"size":"work"` + more + `}`)
		st.line(cxObject{"type": "user", "isMeta": true, "timestamp": now(), "origin": cxObject{"kind": "peer", "from": "s9", "body": "Letter " + i}, "message": cxObject{"content": "x"}})
		st.call("news", Call{Text: "Letter " + i})
		st.busy.Wait()
		return st.write("notes.md")
	}
	for i, bar := range map[string]string{"1": "The price in writing", "2": "Two garages asked"} {
		if a := letter(i, bar, ""); a.Deny != "" || !strings.Contains(a.Tell, bar) {
			t.Errorf("letter %s: refused %q, beside it %q", i, a.Deny, a.Tell)
		}
		st.call("batch", Call{})
	}
	if a := letter("3", "The harp fits", `,"again":true,"drop":"Repainting the first van"`); !strings.Contains(a.Deny, "Repainting the first van") {
		t.Error("something has to stop, and it goes on:", a)
	}
	st.call("batch", Call{})
	if a := letter("4", "The seats are clean", `,"drop":"Buying the van that has no papers"`); !strings.Contains(a.Deny, "Buying the van that has no papers") {
		t.Error("a letter shows that something has to stop, nobody else can say so, and it goes on:", a)
	}
	st.call("batch", Call{})
	st.reply.Store(`{"bar":[{"must":"It is blue","there":"no"}],"size":"work"}`)
	st.types("It has to be blue")
	if a := st.write("notes.md"); !strings.Contains(a.Deny, "It is blue") {
		t.Error("they have spoken, and it goes on without having read it:", a)
	}
}

// They took the job back, and the look at that word missed it. When they come back to it, whatever words they use, the first word
// counts again. A letter in between is no reason to weigh it a second time.
func TestMissedCorrection(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	word := func(min int, kind, text string) Event {
		return Event{Kind: kind, Text: text, At: at.Add(time.Duration(min) * time.Minute)}
	}
	evs := []Event{word(0, "user", "Find a van for the choir")}
	first := Brief{Goal: &Goal{Job: "Choose a van", Quote: "Find a van"}}.settle(nil, evs)
	evs = append(evs, word(10, "user", "Forget the van, book a coach"))
	missed := Brief{}.settle(first.Goal, evs)
	again := Brief{Goal: &Goal{Job: "Book a coach", Quote: "book a coach"}}
	evs = append(evs, word(20, "peer", "The garage has rung"))
	if b := again.settle(missed.Goal, evs); b.Goal.Job != "Choose a van" {
		t.Error("a letter makes it weigh an old word again:", b.Goal)
	}
	evs = append(evs, word(30, "user", "Well?"))
	if in := (Material{Events: evs, Goal: missed.Goal}).text(atNews); !strings.Contains(in, "up to "+clock(first.Goal.Set)+" ") {
		t.Error("it is told that the word which was missed counts no more:", in[:300])
	}
	if b := again.settle(missed.Goal, evs); b.Goal.Job != "Book a coach" {
		t.Error("they took it back, it was missed once, and now nobody can put it right:", b.Goal)
	}
	if b := (Brief{Goal: &Goal{Job: "Choose a van again", Quote: "Find a van"}}).settle(missed.Goal, evs); b.Goal.Job != "Choose a van" {
		t.Error("the word that the goal was made of changes it:", b.Goal)
	}
}

// What they set as the goal in the app is a word of theirs. What the session set there is not, nor is the name that a part has on
// the map.
func TestWhoseGoal(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	last := Brief{Goal: &Goal{Job: "Compare the archives", Quote: "Compare the archives"}}.settle(nil, []Event{{Kind: "user", Text: "Compare the archives", At: at}})
	next := Brief{Goal: &Goal{Job: "Write the catalogue", Quote: "Write the catalogue"}}
	for by, moves := range map[string]bool{"user": true, "": false} {
		b := next.settle(last.Goal, []Event{{Kind: "user", Text: "Compare the archives", At: at}, {Kind: "goal", From: by, Text: "Write the catalogue", At: at.Add(time.Minute)}})
		if (b.Goal.Job == "Write the catalogue") != moves {
			t.Errorf("set in the app by %q: %s", by, b.Goal)
		}
	}
	n := &Node{ID: "A1", Name: "Write the catalogue", Log: []Entry{{Kind: "note", By: "user", Text: "No budget for this yet", At: at.Add(time.Minute)}}}
	if b := next.settle(last.Goal, Tree{"A1": n}.wrote()); b.Goal.Job != "Compare the archives" {
		t.Error("the name of a part counts as a word of theirs:", b.Goal)
	}
	if s := (Material{Events: []Event{{Kind: "user", Text: "Compare the archives", At: at}}, Wrote: Tree{"A1": n}.wrote()}).text(atNews); !strings.Contains(s, "A1 Write the catalogue: No budget for this yet") {
		t.Error("nobody can see which part they wrote that about")
	}
}

// A program starts Codex with a task in its command line. The host marks that text as typed by the user, and nobody typed it.
func TestStartedByProgram(t *testing.T) {
	for source, typed := range map[string]bool{`"exec"`: false, `"vscode"`: true, `{"subagent":"review"}`: true} {
		path := filepath.Join(t.TempDir(), "r.jsonl")
		said, _ := json.Marshal(cxSaid(time.Now(), "Always check the bill of lading twice"))
		os.WriteFile(path, []byte(`{"type":"session_meta","payload":{"id":"s1","source":`+source+"}}\n"+string(said)+"\n"), 0o600)
		evs, _, err := readCodex(path, 0)
		if err != nil || len(evs) != 1 || !evs[0].arrived() || evs[0].human() != typed {
			t.Errorf("%s: %v %+v", source, err, evs)
		}
		if _, by, ok := whose("check the bill of lading", evs); !ok || (by == "") != typed {
			t.Errorf("%s: whose words: %q", source, by)
		}
	}
}

// What they set stands with the day they said it: a rule from last month may be older than what they want now.
func TestLimitHasItsDay(t *testing.T) {
	day := time.Date(2031, 4, 5, 9, 30, 0, 0, time.Local)
	evs := []Event{{Kind: "user", Text: "Nobody but me talks to the landlord", At: day}, {Kind: "peer", From: "s9", Text: "Paint nothing before Friday", At: day}}
	b, err := parseBrief(`{"bar":[{"must":"The flat is let","there":"no"}],"holds":[{"rule":"Leave the landlord to them","quote":"Nobody but me talks to the landlord"},{"rule":"No paint yet","quote":"Paint nothing before Friday"}],"size":"work"}`, evs)
	if err != nil || len(b.Holds) != 2 {
		t.Fatal(err, b.Holds)
	}
	if s := b.Holds[0].String(); !strings.Contains(s, "04-05") {
		t.Error("nobody can tell how old that is:", s)
	}
	if s := b.Holds[1].String(); strings.Contains(s, "04-05") {
		t.Error("the day of a letter is not the day they said it:", s)
	}
}

// A letter refuses nothing, so nothing waits for what the outsider makes of it. For their own words it does, and for the letter that
// a session begins with.
func TestLetterHoldsNothingUp(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Choose a hall for the fair", "say which one"))
	st.types("Find a hall for the fair and say which one")
	st.write("notes.md")
	st.call("batch", Call{})
	st.busy.Wait()
	slow := func(call Call) time.Duration {
		change("claude", "s1", func(s *State) { s.Beat = time.Now().Add(time.Hour) }) // somebody is at it and does not get done
		st.call("news", call)
		st.h.hold = 300 * time.Millisecond
		began := time.Now()
		st.write("notes.md")
		return time.Since(began)
	}
	if d := slow(Call{Text: "The hall by the river has no stage"}); d > 250*time.Millisecond {
		t.Error("it stands still for a letter:", d)
	}
	if d := slow(Call{User: true, Text: "It needs a stage"}); d < 250*time.Millisecond {
		t.Error("they have spoken, and it goes on at once:", d)
	}
	change("claude", "s1", func(s *State) { s.News, s.Brief = nil, Brief{} })
	if d := slow(Call{Text: "You find a hall for the fair"}); d < 250*time.Millisecond {
		t.Error("it begins before anybody has looked at what it was sent for:", d)
	}
}

// A model has once left the goal out, for it took one to stand already. It is told when none does. When it leaves it out all the same,
// what else it has found still reaches the session, and the next look settles the goal.
func TestNoGoalYet(t *testing.T) {
	st := onStage(t)
	st.reply.Store(`{"bar":[{"must":"The barn is dry","quote":"get the barn dry","there":"no"}],"size":"work","tell_them":"A dry barn"}`)
	st.types("Please get the barn dry")
	if a := st.write("roof.md"); !strings.Contains(a.Deny, "The barn is dry") || strings.Contains(a.Show, "could not") || st.calls.Load() != 1 {
		t.Errorf("for want of one thing all of it is thrown away: %d calls, %+v", st.calls.Load(), a)
	}
	if !strings.Contains(st.asked.Load().(string), noGoal) {
		t.Error("it is not told that no goal stands")
	}
	st.call("batch", Call{})
	st.reply.Store(goalBrief("Get the barn dry", "get the barn dry"))
	st.types("How far are you?")
	st.write("roof.md")
	if g := st.state().Brief.Goal; g == nil || g.Job != "Get the barn dry" {
		t.Error("the goal is never settled any more:", g)
	}
	st.call("batch", Call{})
	st.types("And the door?")
	st.write("roof.md")
	if strings.Contains(st.asked.Load().(string), noGoal) {
		t.Error("one stands, and it is told that none does")
	}
}

// The session was open before this version came, and something else than a word of theirs made somebody look first. They still hear
// how it has understood them, once.
func TestGoalIsPutToThemLater(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Choose a cook for the summer", "x"))
	st.call("news", Call{Text: "The agency has sent three names"})
	st.busy.Wait()
	if st.state().Brief.Goal == nil {
		t.Fatal("no goal")
	}
	for i, want := range []bool{true, false} {
		if a := st.call("news", Call{User: true, Text: "Do they know fish?"}); strings.Contains(a.Tell, putIt) != want {
			t.Errorf("word %d: %q", i+1, a.Tell)
		}
	}
}

// What the job cannot end without and nobody is at stands before what it has in hand: a session goes by what it reads first.
func TestOpenComesFirst(t *testing.T) {
	s := Course{Job: "Choose a cook", Open: "Nobody compares the other two cooks", Hand: []Hand{{What: "Teaching the first cook to fry fish", Course: "lost sight"}, {What: "Calling her last kitchen", Course: "on its way"}}}.String()
	open, first := strings.Index(s, "Nobody compares the other two cooks"), strings.Index(s, "Teaching the first cook")
	if open < 0 || open > first || strings.Contains(s, "Calling her last kitchen") {
		t.Error(s)
	}
}

// They have given it another job. How it understands that one they hear too, at their next word, and once.
func TestNextGoalIsPutToThem(t *testing.T) {
	st := onStage(t)
	hears := func(text, reply string) bool {
		st.reply.Store(reply)
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
		a := st.call("news", Call{User: true, Text: text})
		st.busy.Wait()
		return strings.Contains(a.Tell, putIt)
	}
	van := goalBrief("Choose a van for the choir", "a van for the choir")
	hall := goalBrief("Book the hall", "book the hall")
	for i, w := range []struct {
		text, reply string
		hears       bool
	}{{"Find a van for the choir", van, true}, {"With eight seats", van, false}, {"Forget the van and book the hall", hall, false}, {"For a Sunday", hall, true}, {"In May", hall, false}} {
		if got := hears(w.text, w.reply); got != w.hears {
			t.Errorf("word %d: %v", i+1, got)
		}
	}
}

// They only asked something, so a command goes through. Not when something has to stop.
func TestStopComesBeforeAnswer(t *testing.T) {
	for drop, held := range map[string]bool{"": false, "Placing the order": true} {
		st := onStage(t)
		change("claude", "s1", func(s *State) { s.N, s.Brief = 1, Brief{Want: "Explain the quotation", Size: "answer", Drop: drop} })
		if a, ok := handOver(st.h, Call{Event: "before", Session: "s1", Tool: "Bash"}, "run"); ok != held || strings.Contains(a.Deny, "Placing the order") != held {
			t.Errorf("%q: %v %+v", drop, ok, a)
		}
		change("claude", "s1", func(s *State) { s.Given = 0 })
		s, a := readState(statePath("claude", "s1")), Answer{}
		if s.passOn(&a); strings.Contains(a.Tell, "Placing the order") != held {
			t.Errorf("%q, beside a letter: %+v", drop, a)
		}
	}
}

// Where the job ends they hear also when the outsider forgets to say it in their language. What is over at once needs no such line,
// unless something has to stop.
func TestTheyHearWhereItEnds(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "Paint the fence", At: time.Now()}}
	for _, c := range []struct{ size, drop, over, want string }{
		{"work", "", "Fertig, wenn alles blau ist.", "Ich streiche den Zaun. Fertig, wenn alles blau ist."},
		{"work", "", "", "Ich streiche den Zaun. A blue fence"},
		{"small", "", "Fertig, wenn alles blau ist.", ""},
		{"answer", "", "Fertig, wenn alles blau ist.", ""},
		{"small", "Painting the gate", "", "Nur den Zaun, nicht das Tor."},
	} {
		b := Brief{Size: c.size, Drop: c.drop, Tell: "Nur den Zaun, nicht das Tor.", Goal: &Goal{Job: "Paint the fence", Ends: "A blue fence", Tell: "Ich streiche den Zaun.", Over: c.over}}.settle(nil, evs)
		if b.Tell != c.want {
			t.Errorf("%+v: %q", c, b.Tell)
		}
	}
}

// They change the job midway. The next action is held and one line tells them of the new one, without a word more from them. Another
// demand on the same job is no new job.
func TestTheyHearOfTheNextJob(t *testing.T) {
	st := onStage(t)
	for _, w := range []struct{ text, reply, hear string }{
		{"Find a van for the choir", goalBrief("Choose a van for the choir", "a van for the choir"), "Choose a van for the choir"},
		{"Forget the van and book the hall", goalBrief("Book the hall", "book the hall"), "Book the hall"},
	} {
		st.reply.Store(w.reply)
		time.Sleep(5 * time.Millisecond)
		st.types(w.text)
		if a := st.write("notes.md"); a.Deny == "" || a.Show != "The job: "+w.hear+" What they have at the end of: "+w.hear {
			t.Errorf("%s: %+v", w.text, a)
		}
		st.call("batch", Call{})
		if a := st.write("notes.md"); a.Deny != "" || a.Show != "" {
			t.Errorf("%s: they hear it twice: %+v", w.text, a)
		}
		st.call("batch", Call{})
	}
}

// How it would do the work and where stands only in what the session told them. They have spoken since, and whoever looks in measures
// it against that all the same.
func TestRouteStaysInSight(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	for _, w := range []struct{ job, first, way, later, own string }{
		{"Repaint the kitchen", "The kitchen is yellow, make it white", "I paint over it in two coats, the wall by the window first.", "Mind the cat", "The cat is in the garden."},
		{"Translate the leaflet", "We need the leaflet in Dutch", "I put the Dutch under each paragraph in leaflet-print.txt.", "Our name stays as it is", "The name stays."},
	} {
		var evs []Event
		add := func(kind, text string) {
			evs = append(evs, Event{Kind: kind, Text: text, At: at.Add(time.Duration(len(evs)) * time.Minute)})
		}
		add("say", "Yesterday's work is done.")
		add("user", w.first)
		g := &Goal{Job: w.job, Set: evs[1].At}
		add("say", "The job: "+w.job)
		add("run", "ls")
		add("say", w.way)
		const its = "How it told them it would go about the goal"
		sees := func(moment string) string { return Material{Events: evs, Goal: g}.text(moment) }
		if in := sees(atTimer); strings.Contains(in, its) || strings.Count(in, w.way) != 1 {
			t.Errorf("%s: it stands there twice: %s", w.job, in)
		}
		add("user", w.later)
		add("say", w.own)
		for _, moment := range []string{atTimer, atStop} {
			in := section(sees(moment), its)
			if !strings.Contains(in, w.way) {
				t.Errorf("%s, %s: nobody can tell whether it does what it told them: %q", w.job, moment, in)
			}
			if strings.Contains(in, w.own) || strings.Contains(in, "Yesterday") {
				t.Errorf("%s, %s: that is not how it began: %q", w.job, moment, in)
			}
		}
		if g = nil; strings.Contains(sees(atTimer), its) {
			t.Error(w.job + ": there is no goal it could have been about")
		}
	}
}

// The Codex app shows the line of a hook only when the turn is over. What the job is and what it ends in they hear there in time only
// from the session, so the session has to be told to say it.
func TestCodexSaysTheJob(t *testing.T) {
	st := onStage(t)
	st.reply.Store(goalBrief("Pack the shop window", "pack the window"))
	c := cxIn(t, "UserPromptSubmit", cxObject{"prompt": "Please pack the window before the fair"})
	out, _, _ := codexAnswer(c, st.call("news", Call{User: c.User, Text: c.Text}))
	st.busy.Wait()
	var got struct {
		Hook struct{ AdditionalContext string } `json:"hookSpecificOutput"`
	}
	json.Unmarshal(out, &got)
	if !strings.Contains(got.Hook.AdditionalContext, "begin your reply with the job, what it ends in") {
		t.Errorf("nobody tells them in time: %s", out)
	}
}
