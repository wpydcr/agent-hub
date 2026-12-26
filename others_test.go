package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A session that does every piece by itself loses the whole over the detail. What others can do at the same time is named, piece by
// piece, with who gets it. Whatever does not come apart is not talked about.

const forOthers = `{"do":[{"result":"The forty wall texts","good":"each names its lender","can_start":true,"who":"helper"},{"result":"The letters to the lenders, back and forth","can_start":"true","who":"own session"},{"result":"The order of the rooms","can_start":true,"who":"you"},{"result":"The printed guide","can_start":false,"who":"helper"}],
"tell_them":"I told it to give the wall texts and the loans to others."}`

func (st *stage) opening(course, others string) {
	st.says(map[string]string{"news": moveBrief, "course": course, "others": others})
	st.types("We have to open by March. Move the clinic, lease first.")
	st.write("todo.md")
	st.call("batch", Call{})
}

// tenMinutes on somebody has looked, and what is returned is what the next action gets.
func (st *stage) tenMinutes(then Call) Answer {
	st.later(lookEvery + time.Second)
	if a := st.write("rooms.md"); a.Deny != "" {
		st.t.Error("the look holds something up:", a.Deny)
	}
	st.busy.Wait()
	return st.call("before", then)
}

func TestOthersCanDoIt(t *testing.T) {
	draft := Call{Tool: "Write", Input: cxObject{"file_path": "text-7.md"}}
	st := onStage(t)
	st.opening(onItsWay, forOthers)
	a := st.tenMinutes(draft)
	for _, want := range []string{"- The forty wall texts [hand it to a helper] Good when: each names its lender", "- The letters to the lenders, back and forth [", share} {
		if !strings.Contains(a.Deny, want) {
			t.Errorf("the session does not hear %q in %q", want, a.Deny)
		}
	}
	for _, no := range []string{"order of the rooms", "printed guide", "not all of it is the job", "Open by March —"} {
		if strings.Contains(a.Deny, no) {
			t.Errorf("%q has no place in it: %q", no, a.Deny)
		}
	}
	if a.Show != "" {
		t.Error("the user reads that work was given to others, and the session has only been told so:", a.Show)
	}
	st.call("batch", Call{})
	if a := st.call("before", draft); a.Deny != "" {
		t.Error("it may keep it and say why, and is held up again:", a.Deny)
	}
	if a := st.call("start", Call{}); strings.Contains(a.Tell, "wall texts") || !strings.Contains(a.Tell, "Open by March") {
		t.Error("its memory is cut down, and it sends the same out twice:", a.Tell)
	}
	st.call("batch", Call{})
	st.tenMinutes(draft)
	if in := section(st.asked.Load().(string), "What you found when you looked before"); !strings.Contains(in, "told it to give to others: The forty wall texts") {
		t.Error("the next one to look does not know what it was told:", in)
	}

	// It gives work to others already: that is no moment to stop it.
	st = onStage(t)
	st.opening(onItsWay, forOthers)
	if a := st.tenMinutes(Call{Tool: "Agent", Input: cxObject{"description": "Wall texts", "prompt": "Write the forty wall texts"}}); a.Deny != "" || !a.Allow || !strings.Contains(a.Tell, "letters to the lenders") {
		t.Error("held up while it does what it is to hear, or it hears nothing:", a)
	}
	if a := st.call("before", draft); a.Deny != "" {
		t.Error("told twice:", a.Deny)
	}

	// Unless they have just spoken: it may be that nobody else is to touch it.
	st = onStage(t)
	st.opening(onItsWay, forOthers)
	st.later(lookEvery + time.Second)
	st.write("rooms.md")
	st.busy.Wait()
	change("claude", "s1", func(s *State) { s.news("user", "Nobody but you writes to the lenders.") })
	a = st.call("before", Call{Tool: "Agent", Input: cxObject{"description": "Letters", "prompt": "Write to the lenders"}})
	if a.Deny == "" || a.Allow {
		t.Error("it goes out before anybody has looked at what they said:", a)
	}
}

// Looked at once, a long line of work is always nearly over. That it has been so for hours shows in what was in hand at the looks before,
// and only the question who should do it gets to see that: whether it is still the job is judged afresh each time.
func TestInHandBefore(t *testing.T) {
	const before = "What it had in hand when somebody looked before"
	for _, hand := range [][2]string{{"Trying the glaze on one tile after another", "Writing down what the last tile showed"}, {"Checking the lease, clause by clause", "Asking about the clause on pets"}} {
		st, asked := onStage(t), []string{}
		st.opening("", `{"do":[]}`)
		for i := range 2 {
			st.says(map[string]string{"course": strings.Replace(onItsWay, "Reading the lease", hand[i], 1)})
			ask := st.h.ask
			st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
				if strings.HasPrefix(in, othersPrompt[:60]) {
					asked = append(asked, in)
				} else if strings.Contains(in, before) {
					t.Error("whether it is the job is judged by what was found before")
				}
				return ask(ctx, s, model, effort, in)
			}
			st.tenMinutes(Call{Tool: "Write", Input: cxObject{"file_path": "a.md"}})
			st.call("batch", Call{})
		}
		if len(asked) != 2 {
			t.Fatal("asked", len(asked), "times")
		}
		if strings.Contains(asked[0], before) || !strings.Contains(section(asked[1], before), hand[0]) || strings.Contains(section(asked[1], before), hand[1]) {
			t.Error("it cannot see how long the session has been at it:", section(asked[1], before))
		}
	}
}

// Nothing to give away: not a word. Something that is not part of the job: that comes first, and alone. A session that went down a
// list went on the wrong way side by side.
func TestNothingForOthers(t *testing.T) {
	draft := Call{Tool: "Write", Input: cxObject{"file_path": "text-7.md"}}
	for name, do := range map[string]string{
		"each step waits":  `[]`,
		"only for itself":  `[{"result":"Weigh the three offers","can_start":true,"who":"you"}]`,
		"it cannot start":  `[{"result":"Print the guide","can_start":false,"who":"helper"}]`,
		"they are at it":   `[{"result":"Hang the lamps","can_start":true,"who":"taken by the electrician"}]`,
		"nobody was named": `[{"result":"Hang the lamps","can_start":true}]`,
	} {
		st := onStage(t)
		st.opening(onItsWay, `{"do":`+do+`,"tell_them":"Lamps"}`)
		if a := st.tenMinutes(draft); a.Deny != "" || a.Show != "" || a.Tell != "" {
			t.Error(name+": and it is held up:", a)
		}
	}
	st := onStage(t)
	st.opening(lostSight, `{"do":[{"result":"Ask three landlords","can_start":true,"who":"helper"}]}`)
	if a := st.tenMinutes(draft); !strings.Contains(a.Deny, "fourteenth shade") || strings.Contains(a.Deny, "three landlords") || strings.Contains(a.Deny, share) {
		t.Error("it has lost its way, and gets more to do:", a.Deny)
	}
	if strings.HasPrefix(st.asked.Load().(string), othersPrompt[:60]) {
		t.Error("asked what others could do of work that is not the job")
	}
}

// When the work begins it hears what can go out at once. A question, a small thing, a single piece or a way of one step after the
// other gets no word about that.
func TestApartFromTheStart(t *testing.T) {
	brief := func(size, do string) Brief {
		b, err := parseBrief(`{"want":"Porto by September","bar":[{"must":"A school for both"}],"size":"`+size+`","do":[`+do+`]}`, nil)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const long, schools, movers, plan, dog = `{"result":"Schools with places, asked one after the other","can_start":true,"who":"own session"}`, `{"result":"Schools with places","can_start":true,"who":"helper"}`, `{"result":"What the three movers cost","can_start":true,"who":"helper"}`, `{"result":"The page with all dates","can_start":false,"who":"you"}`, `{"result":"Weigh the two flats","can_start":true,"who":"you"}`
	for _, c := range []struct {
		name, size, moment, do string
		heard                  bool
	}{
		{"two for others", "work", atNews, schools + "," + movers + "," + plan, true},
		{"one for others, one for itself", "work", atNews, schools + "," + dog, true},
		{"a question", "answer", atNews, schools + "," + movers, false},
		{"over in a few steps", "small", atNews, schools + "," + movers, false},
		{"one piece", "work", atNews, schools, false},
		{"one after the other", "work", atNews, schools + "," + plan, false},
		{"one long line of work", "work", atNews, long, true},
		{"one long line of work, the rest after it", "work", atNews, long + "," + plan, true},
		{"one piece, over in a few steps", "small", atNews, schools, false},
		{"nothing for others", "work", atNews, dog + "," + dog, false},
		{"it is at work", "work", atLate, schools + "," + movers, false},
	} {
		b := brief(c.size, c.do).at(c.moment, true)
		s := b.hand(b.String(), "change", "")
		if strings.Contains(s, share) != c.heard || strings.Contains(s, "Schools with places") != c.heard || strings.Contains(s, "all dates") {
			t.Error(c.name+": it reads", s)
		}
	}
	// The outsider has to know that it may say so, and only while nobody has looked at the work.
	for _, kind := range []string{"user", "peer"} {
		for _, goal := range []*Goal{nil, {Job: "Porto"}} {
			in := Material{Goal: goal, Events: []Event{{Kind: "user", Text: "We move to Porto"}, {Kind: kind, Text: "And the dog"}}}.text(atNews)
			if strings.Contains(in, itsParts) != (goal == nil) {
				t.Error("asked for what is for others:", goal != nil, kind)
			}
		}
	}
}

// Once the work has been taken apart, nothing that comes in has it taken apart again: neither a letter nor a word of theirs.
func TestTakenApartOnce(t *testing.T) {
	st := onStage(t)
	const two = `{"want":"The film","bar":[{"must":"Three scenes"}],"size":"work","again":true,"goal":{"job":"The film","ends_in":"One film"},"do":[{"result":"Subtitles in French","can_start":true,"who":"helper"},{"result":"Cut of scene two","can_start":true,"who":"helper"}]}`
	st.says(map[string]string{"news": two, "letter": `{"changes": true}`})
	st.types("Three scenes, one film, with French subtitles")
	if a := st.write("cut.md"); !strings.Contains(a.Deny, "Subtitles in French") {
		t.Fatal("it does not hear what can go out:", a)
	}
	st.call("batch", Call{})
	st.says(map[string]string{"news": strings.Replace(two, "Subtitles in French", "Poster for the first night", 1), "letter": `{"changes": true}`})
	st.call("news", Call{Text: `<cross-session-message from="local_2" name="Sound">The hum is gone</cross-session-message>`})
	st.busy.Wait()
	st.call("batch", Call{})
	st.types("The poster has to be blue")
	if a, s := st.write("cut.md"), st.state(); s.N != 3 || len(s.Brief.Do) > 0 || strings.Contains(a.Deny+a.Tell, "Poster") {
		t.Error("something comes in, and it is told again to send work out, or nobody has looked:", s.N, a)
	}
}

// Not every session can open another one. One that cannot gets the piece named for a helper, which it has everywhere.
func TestWhoCanOpenASession(t *testing.T) {
	file := func(rows string) string {
		f := filepath.Join(t.TempDir(), "record.jsonl")
		os.WriteFile(f, []byte(rows), 0o600)
		return f
	}
	for rows, want := range map[string]string{
		`{"type":"user","entrypoint":"claude-desktop","message":{"content":"The guide to the old town"}}` + "\n": "start_session",
		`{"type":"user","entrypoint":"cli","message":{"content":"Is it \"claude-desktop\"?"}}` + "\n":            "",
	} {
		if got := claude.opens(file(rows)); got != want {
			t.Errorf("%s: %q", rows, got)
		}
	}
	for rows, want := range map[string]string{
		`{"type":"session_meta","payload":{"id":"a","originator":"Codex Desktop"}}` + "\n": "create_thread",
		`{"type":"session_meta","payload":{"id":"a","originator":"codex_exec"}}` + "\n":    "",
	} {
		if got := codex.opens(file(rows)); got != want {
			t.Errorf("%s: %q", rows, got)
		}
	}
	for tool, want := range map[string]string{"": "back and forth [hand it to a helper]", "start_session": "back and forth [give it a session of its own: start_session]"} {
		st := onStage(t)
		st.h.opens = func(string) string { return tool }
		st.opening(onItsWay, forOthers)
		if a := st.tenMinutes(Call{Tool: "Write", Input: cxObject{"file_path": "a.md"}}); !strings.Contains(a.Deny, want) {
			t.Errorf("with %q it reads %s", tool, a.Deny)
		}
	}
}

// On Codex a brief from a stop that came too late is heard at the next one, without a new look. What could have gone out while it was
// still at work is no verdict on what it hands over.
func TestStopIsLookedAtAllTheSame(t *testing.T) {
	for _, moment := range []string{atNews, atTimer} {
		st := onCodex(t)
		st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`})
		st.typed("We have to open by March, lease first")
		st.write("todo.md")
		st.call("after", Call{})
		change("claude", "s1", func(s *State) { // it had looked, and nothing was done any more that could have brought it across
			s.N++
			s.Looked = time.Now()
			if s.Brief.Do = []Piece{{Result: "Ask three landlords", Start: true, Who: "helper"}}; moment == atTimer {
				s.Saw, s.Brief.Off = s.Looked, &Course{Hand: []Hand{{What: "Reading the lease", Course: "on its way"}}}
			}
		})
		st.calls.Store(0)
		if a := st.call("stop", Call{Text: "Everything is there: the lease, the plan, the keys."}); a.Wake != "" || st.calls.Load() == 0 {
			t.Error(moment+": sent back over what could have gone out earlier, and nobody has read what it hands over:", a)
		}
	}
}
