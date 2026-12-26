package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// How often it looks, holds and wakes. Each of these went on without an end in somebody's real work.

func (st *stage) says(moments map[string]string) { // a different answer for each kind of question
	st.h.ask = func(ctx context.Context, _ State, _, _, in string) (string, error) {
		if st.asked.Store(in); !strings.HasPrefix(in, othersPrompt[:60]) { // that is the second half of a look
			st.calls.Add(1)
		}
		select {
		case <-time.After(st.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		switch {
		case strings.HasPrefix(in, arrivedPrompt[:60]):
			return moments["letter"], nil
		case strings.HasPrefix(in, coursePrompt[:60]):
			return firstOf(moments["course"], onItsWay), nil
		case strings.HasPrefix(in, othersPrompt[:60]):
			return firstOf(moments["others"], `{"do":[]}`), nil
		case strings.Contains(in, "The session has stopped") || strings.Contains(in, "about to ask them"):
			return moments["stop"], nil
		}
		return moments["news"], nil
	}
}

// timed counts the looks that the clock brings, and only those.
func (st *stage) timed() *atomic.Int32 {
	n, ask := new(atomic.Int32), st.h.ask
	st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
		if !strings.HasPrefix(in, othersPrompt[:60]) && strings.Contains(in, "The session is still working. It has not handed anything to the user.") {
			n.Add(1)
		}
		return ask(ctx, s, model, effort, in)
	}
	return n
}

// rings is a timer that gets it going. On Codex no hook tells.
func (st *stage) rings() {
	if st.h.silent {
		st.timer()
	} else {
		st.call("news", Call{Text: "<task-notification> time to see how things stand"})
	}
	st.busy.Wait()
}

// A timer gets it going once an hour, for a few minutes each time. That adds up: after ten minutes of work somebody looks at what it
// does, and again after ten more. The hours between do not count. The map hears of it as often, and not each time it has run a check.
func TestShortTurns(t *testing.T) {
	for _, codex := range []bool{false, true} {
		for each, want := range map[time.Duration]int32{3 * time.Minute: 2, time.Minute: 0} {
			st, over := onStage(t), "batch"
			if codex {
				st, over = onCodex(t), "after"
			}
			st.says(map[string]string{"news": dinnerBrief, "stop": `{"leave": true}`, "letter": `{"changes": false}`})
			st.call("news", Call{User: true, Text: "The dinner: no nuts, in anything"})
			st.write("menu.md")
			st.call(over, Call{})
			if st.call("stop", Call{Text: "The kitchen is at it."}); !st.state().Done {
				t.Fatal("it was not let go, so this tries nothing")
			}
			looks := st.timed()
			st.grown.Store(0)
			for range 8 {
				st.later(time.Hour)
				st.rings()
				st.call("before", Call{Tool: "Bash", Input: cxObject{"command": "cat replies.txt"}})
				st.later(each)
				st.call(over, Call{})
				st.busy.Wait()
				st.call("stop", Call{Text: "One more has said no. We go on as planned."})
				st.busy.Wait()
			}
			if n, maps := looks.Load(), st.grown.Load(); n != want || maps != want {
				t.Errorf("on Codex %v, at work eight times for %v: looked at %d times and %d times on the map, want %d", codex, each, n, maps, want)
			}
		}
	}
}

// What is done stays done until somebody wants something else. Clearing away a folder is nothing new.
func TestDoneStaysDone(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`, "letter": `{"changes": false}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.write("todo.md")
	st.call("stop", Call{Text: "We are in, the first patient came at nine."})
	st.calls.Store(0)
	for range 3 {
		st.call("news", Call{Text: "<task-notification> the movers have left"})
		st.busy.Wait()
		st.call("before", Call{Tool: "Bash", Input: cxObject{"command": "rm -r boxes"}})
		st.call("stop", Call{Text: "The boxes are gone."})
	}
	if st.calls.Load() != 3 {
		t.Error("three small questions about three notes would do, it asked", st.calls.Load())
	}
	st.call("news", Call{User: true, Text: "Now the waiting room."})
	st.busy.Wait()
	st.calls.Store(0)
	if st.call("stop", Call{Text: "Painted."}); st.calls.Load() != 1 {
		t.Error("they wanted something else, and nobody looked whether it is there:", st.calls.Load())
	}
	st.says(map[string]string{"news": `{"leave": true}`, "stop": `{"leave": true}`})
	st.call("news", Call{User: true, Text: "And the sign over the door, in blue."}) // plain enough, nothing to add to it
	st.busy.Wait()
	st.calls.Store(0)
	st.write("sign.svg")
	if st.call("stop", Call{Text: "The sign is up, in green."}); st.calls.Load() != 1 {
		t.Error("nothing was to add to what they said, so nobody looked whether it is there:", st.calls.Load())
	}
	st.call("news", Call{User: true, Text: "Thanks."})
	st.busy.Wait()
	st.calls.Store(0)
	if st.call("stop", Call{Text: "You are welcome."}); st.calls.Load() != 0 {
		t.Error("a word of thanks answered, and it was looked at:", st.calls.Load())
	}
}

// To be let go is not to be done. It waits for something that runs, or something is missing that only they can bring. Then it goes on,
// stops again and leaves something to them: somebody looks at that, however it got going.
func TestGoesOnAfterItWasLetGo(t *testing.T) {
	const lacks = `{"bar": [{"must": "The guests have a room", "there": "no"}], "leave": true}`
	oven := []Job{{What: "the oven timer"}}
	for name, c := range map[string]struct {
		says        string
		runs, still []Job
		does        bool
		want        int32
	}{
		"it ran out, and it went on":   {`{"leave": true}`, oven, nil, true, 1},
		"it ran out, and it says so":   {`{"leave": true}`, oven, nil, false, 1},
		"it runs, and it went on":      {`{"leave": true}`, oven, oven, true, 1},
		"it runs, and nothing is new":  {`{"leave": true}`, oven, oven, false, 0},
		"something was missing":        {lacks, nil, nil, true, 1},
		"all there, and it cleared up": {`{"leave": true}`, nil, nil, true, 0},
	} {
		st := onStage(t)
		st.says(map[string]string{"news": dinnerBrief, "stop": c.says, "letter": `{"changes": false}`})
		st.call("news", Call{User: true, Text: "The dinner: no nuts, in anything"})
		st.write("menu.md")
		st.call("batch", Call{})
		if st.call("stop", Call{Text: "It is in the oven.", Running: c.runs}); !st.state().Done {
			t.Fatal(name, "- it was not let go, so this tries nothing")
		}
		st.call("news", Call{Text: "<task-notification> forty minutes are over"})
		st.busy.Wait()
		if c.does {
			st.call("before", Call{Tool: "Bash", Input: cxObject{"command": "cat replies.txt"}})
			st.call("batch", Call{})
		}
		st.busy.Wait()
		change("claude", "s1", func(s *State) { s.Brief.Bar = []Demand{{Must: "The guests have a room", There: "no"}} }) // else it does nothing but answer
		st.calls.Store(0)
		if st.call("stop", Call{Text: "Shall I lay the table?", Running: c.still}); st.calls.Load() != c.want {
			t.Errorf("%s: looked at %d times, want %d", name, st.calls.Load(), c.want)
		}
	}
}

// Letters do not keep it going for ever, whatever they say and however the outsider puts it each time.
func TestWokenOverAndOver(t *testing.T) {
	st := onStage(t)
	says := map[string]string{"news": moveBrief, "stop": moveBrief, "letter": `{"changes": false}`}
	st.says(says)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.busy.Wait()
	round := func() (woken bool) {
		st.call("news", Call{Order: true, Text: "<cross-session-message> How far are you?"})
		st.busy.Wait()
		change("claude", "s1", (*State).acts)
		return st.call("stop", Call{Text: "Waiting for the landlord."}).Wake != ""
	}
	n := 0
	for i := range roundsMax + 2 {
		if i > roundsMax/2 {
			says["letter"], says["news"] = `{"changes": true}`, strings.Replace(moveBrief, `"bar":[`, fmt.Sprintf(`"bar":[{"must":"The door, put in other words %d","there":"no"},`, i), 1)
		}
		if round() {
			n++
		}
	}
	if n != roundsMax {
		t.Errorf("sent back %d times, at most %d would do", n, roundsMax)
	}
}

// It asks them something it could settle. It hears that once. If it asks again, it knows why.
func TestAsksAgain(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": moveBrief})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	held := 0
	for range 6 {
		if a := st.call("before", Call{Tool: "AskUserQuestion", Input: cxObject{"questions": []any{cxObject{"question": "Which of the two streets?"}}}}); a.Deny != "" {
			held++
			st.call("batch", Call{})
		}
	}
	if held != 1 {
		t.Errorf("held back %d times", held)
	}
	time.Sleep(5 * time.Millisecond)
	st.write("todo.md")
	if a := st.call("before", Call{Tool: "AskUserQuestion", Input: cxObject{"questions": []any{cxObject{"question": "Which day?"}}}}); a.Deny == "" {
		t.Error("it went on, and nobody looks at its next question")
	}
	for range roundsMax {
		time.Sleep(5 * time.Millisecond)
		st.call("batch", Call{})
		st.write("todo.md")
		st.call("before", Call{Tool: "AskUserQuestion", Input: cxObject{"questions": []any{cxObject{"question": "Which hour?"}}}})
	}
	if a := st.call("stop", Call{Text: "We are in."}); a.Wake == "" {
		t.Error("its questions were held back so often that nobody looks at what it hands over:", a)
	}
}

// Nobody has started to think. The session must not wait the full time at each action, and they hear of it.
func TestNobodyThinks(t *testing.T) {
	defer func(d time.Duration) { beatMax = d }(beatMax)
	beatMax = 300 * time.Millisecond
	st := onStage(t)
	launch = func(...string) error { return nil }
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	began, told := time.Now(), 0
	for i := range 5 {
		if a := st.write(fmt.Sprint(i, ".md")); a.Deny != "" {
			t.Error("held for nothing:", a.Deny)
		} else if a.Show != "" {
			told++
		}
	}
	if took := time.Since(began); took > 2*time.Second || told != 1 {
		t.Errorf("five actions took %v, and they were told %d times", took, told)
	}
}

// Notes keep coming in. An action waits for those that were there before it, not for the next ones.
func TestSteadyStream(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "letter": `{"changes": false}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.delay = 300 * time.Millisecond
	stop := make(chan bool)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(120 * time.Millisecond):
				st.call("news", Call{Text: fmt.Sprint("<task-notification> box ", i, " is packed")})
			}
		}
	}()
	time.Sleep(400 * time.Millisecond)
	began := time.Now()
	st.write("todo.md")
	if took := time.Since(began); took > 1500*time.Millisecond {
		t.Error("waited for notes that came after it:", took)
	}
	close(stop)
}

// The look from time to time has just begun when the session stops. What counts now is what it hands over.
func TestStopsDuringTheLook(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.h.stop = 12 * time.Second // on a busy computer
	ask, looking := st.h.ask, make(chan bool, 9)
	st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
		if strings.Contains(in, "The session is still working") {
			looking <- true
			select { // nobody needs it any more once the session has stopped
			case <-ctx.Done():
			case <-time.After(2 * st.h.stop):
			}
		}
		return ask(ctx, s, model, effort, in)
	}
	st.later(time.Hour)
	st.write("todo.md")
	<-looking
	if st.call("stop", Call{Text: "We are in."}); !st.state().Done {
		t.Error("nobody looked at what it handed over")
	}
}

// Asleep until a timer rang, or cut off in the middle of a turn and taken up again two days later: that was no work.
func TestWaitingIsNotWork(t *testing.T) {
	for _, codex := range []bool{false, true} {
		for how, wait := range map[string]func(*stage){
			"asleep": func(st *stage) {
				st.call("stop", Call{Text: "The landlord has to answer first."})
				st.later(50 * time.Hour)
				st.rings()
			},
			"the app was closed": func(st *stage) {
				st.later(50 * time.Hour)
				st.call("start", Call{})
				st.call("news", Call{User: true, Text: "Go on"})
			},
			"an error ended the turn": func(st *stage) {
				st.later(50 * time.Hour)
				st.call("news", Call{User: true, Text: "Go on"})
			},
		} {
			st, over := onStage(t), "batch"
			if codex {
				st, over = onCodex(t), "after"
			}
			st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`, "letter": `{"changes": false}`})
			looks := st.timed()
			st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
			st.write("todo.md")
			st.call(over, Call{})
			wait(st)
			st.write("todo.md")
			st.call(over, Call{})
			st.write("todo.md")
			if st.busy.Wait(); looks.Load() != 0 {
				t.Errorf("on Codex %v, %s: it has just begun again, and it was looked at as if it had been at it for two days", codex, how)
			}
		}
	}
}

// It will not be sent back for ever, and only once when it does nothing about it. What is still missing then, somebody has to
// tell them.
func TestLastTimeSaysSo(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "stop": moveBrief})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	for says, n := range map[string]int{"has done nothing about it since": 1, "did not look at its last reply": roundsMax} {
		change("claude", "s1", func(s *State) { s.Woken = 0 })
		for i := 1; i <= n; i++ {
			for range n - 1 {
				st.write("todo.md") // the first may be held back
				st.call("batch", Call{})
			}
			a := st.call("stop", Call{Text: "One more is done."})
			if a.Wake == "" || strings.Contains(a.Wake, "the last time") != (i == roundsMax) {
				t.Errorf("time %d of %d: %s", i, n, tail(a.Wake, 200))
			}
		}
		if a := st.call("stop", Call{Text: "One more is done."}); a.Wake != "" {
			t.Error("and once more")
		}
		if a := st.call("news", Call{Text: "<task-notification> the lamp has come"}); !strings.Contains(a.Show, says) || !strings.Contains(a.Show, "Open by March") {
			t.Error("nobody sends it back any more, and they are not told:", a.Show)
		}
	}
}

// Helpers are still at work and the session stops. When they have just spoken they look at the reply now, so it
// is looked at. When only a helper has reported, it waits for the next. And in the end all of it is looked at,
// whatever was found on the way.
func TestLooksWhileHelpersRun(t *testing.T) {
	old := hangs
	hangs = 3 * time.Second
	defer func() { hangs = old }()
	st := onStage(t)
	st.h.stop = time.Second
	file := filepath.Join(st.root, "agent-a1.jsonl")
	os.WriteFile(file, []byte("{}\n"), 0o600)
	busy := Call{Text: "The painters are asked. Shall I choose the colour?", Running: []Job{{What: "Ask the painters", File: file}}}
	st.says(map[string]string{"news": moveBrief, "stop": moveBrief, "letter": `{"changes": false}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.write("todo.md")
	if a := st.call("stop", busy); !strings.Contains(a.Wake, "Whether the lease allows") || !strings.Contains(st.asked.Load().(string), "goes on by itself when one of them ends: Ask the painters") {
		t.Error("they are asked something it can settle itself, and nobody sees it:", a.Wake)
	}
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`, "letter": `{"changes": false}`})
	st.calls.Store(0)
	if a := st.call("stop", busy); a.Wake != "" || st.calls.Load() != 0 {
		t.Error("nobody has spoken since:", st.calls.Load(), a.Wake)
	}
	st.call("news", Call{User: true, Text: "And hurry."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.write("todo.md")
	st.calls.Store(0)
	if a := st.call("stop", busy); a.Wake != "" || st.calls.Load() != 1 || !st.state().Waits {
		t.Error("they have spoken again:", st.calls.Load(), a.Wake)
	}
	st.call("news", Call{Text: "<task-notification> the painters have answered"})
	st.busy.Wait()
	st.calls.Store(0)
	if st.call("stop", Call{Text: "All is done."}); st.calls.Load() != 1 || !st.state().Done {
		t.Error("nobody has looked at the end of it:", st.calls.Load())
	}
}

// Nothing was done and nothing is missing: there is nothing to look at.
func TestNothingToLookAt(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": `{"want":"Short answers from now on","size":"small","bar":[{"must":"Short answers","there":"seen"}]}`})
	st.call("news", Call{User: true, Text: "/short"})
	st.busy.Wait()
	st.calls.Store(0)
	if st.call("stop", Call{Text: "From now on."}); st.calls.Load() != 0 {
		t.Error("looked at though nothing was done and nothing is missing")
	}
}

// The same brief again is nothing new to a session.
func TestSameBriefAgain(t *testing.T) {
	st := onStage(t)
	st.says(map[string]string{"news": moveBrief, "letter": `{"changes": true}`})
	const says = "We have to open by March. Move the clinic, lease first."
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": says}})
	st.call("news", Call{User: true, Text: says})
	st.write("todo.md")
	st.call("batch", Call{})
	for i := range 3 {
		st.call("news", Call{Text: fmt.Sprint("<task-notification> helper ", i, " is back")})
		if a := st.write("report.md"); a.Deny != "" {
			t.Error("held back for what it has read already:", head(a.Deny, 200))
		}
	}
}

// A reply that nobody could check says so. The stop hook of Claude cannot show them anything, and neither can
// the one at the beginning: the line comes with the next one that can, and only once.
func TestTheyHearOfIt(t *testing.T) {
	for _, slow := range []bool{false, true} {
		for _, codex := range []bool{false, true} {
			st, says := onStage(t), "could not check this reply"
			if codex {
				st = onCodex(t)
			}
			st.says(map[string]string{"news": moveBrief}) // nothing comes back when it has stopped
			st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
			st.write("todo.md")
			st.call("batch", Call{})
			if slow {
				st.delay, st.h.stop, says = time.Second, 300*time.Millisecond, "still reading this reply"
			}
			var told []bool
			for _, a := range []Answer{st.call("stop", Call{Text: "We are in."}), st.call("news", Call{User: true, Text: "And?"}), st.call("news", Call{User: true, Text: "And now?"})} {
				told = append(told, strings.Contains(a.Show, says))
			}
			if told[0] != codex || told[1] == codex || told[2] {
				t.Errorf("slow %v, on Codex %v, told at the stop, with their next message, with the one after: %v", slow, codex, told)
			}
			st.busy.Wait() // or it goes on in the next one's folder
		}
	}
}

// The process that thinks was killed at it. The action that waits for it sends for another one.
func TestThinkerKilled(t *testing.T) {
	defer func(d time.Duration) { beatMax = d }(beatMax)
	beatMax = 300 * time.Millisecond
	st := onStage(t)
	st.reply.Store(moveBrief)
	started, dead := launch, 1
	launch = func(args ...string) error {
		if dead--; dead >= 0 {
			change("claude", "s1", func(s *State) { s.Beat = time.Now() })
			return nil
		}
		return started(args...)
	}
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	if a := st.write("todo.md"); !strings.Contains(a.Deny, "What they want") {
		t.Errorf("it goes ahead and nobody has thought: %+v", a)
	}
}

// One command took hours. What came of it is looked at when it is over, not after the next action.
func TestAfterHours(t *testing.T) {
	for _, codex := range []bool{false, true} {
		st, over := onStage(t), "batch"
		if codex {
			st, over = onCodex(t), "after"
		}
		st.reply.Store(moveBrief)
		st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
		st.write("todo.md")
		st.call(over, Call{})
		st.calls.Store(0)
		st.later(lookEvery)
		if codex {
			st.ran("make floor-plan", "done")
		}
		st.call(over, Call{})
		if st.busy.Wait(); st.calls.Load() != 1 {
			t.Errorf("on Codex %v, looked at %d times", codex, st.calls.Load())
		}
	}
}

// Refusing something is an answer. The hour it waited for that was no hour of work.
func TestWaitedForThem(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.call("batch", Call{})
	st.calls.Store(0)
	st.later(time.Hour)
	st.line(cxObject{"type": "user", "timestamp": now(), "toolDenialKind": "user-rejected", "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "q1", "is_error": true, "content": "The user doesn't want to proceed with this tool use. The tool use was rejected."}}}})
	st.write("todo.md")
	if st.busy.Wait(); st.calls.Load() != 0 {
		t.Error("it had just begun again, and it was looked at as if it had worked for an hour")
	}
}

// While somebody reads its last reply it goes on by itself. What it does then has been seen by nobody.
func TestGoesOnMeanwhile(t *testing.T) {
	st := onCodex(t)
	st.says(map[string]string{"news": moveBrief, "stop": `{"leave": true}`})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic."})
	st.write("todo.md")
	st.ran("ls", "todo.md")
	ask := st.h.ask
	st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
		change("claude", "s1", func(s *State) { s.acts() })
		return ask(ctx, s, model, effort, in)
	}
	if st.call("stop", Call{Text: "We are in."}); st.state().Done {
		t.Error("it counts as done, with something in it that nobody has looked at")
	}
}

// One small step between two questions. A stop has a fuse, a question has none.
func TestSameQuestionForEver(t *testing.T) {
	st, held, told := onStage(t), 0, false
	st.says(map[string]string{"news": moveBrief, "stop": moveBrief})
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic, lease first."})
	for range 12 {
		st.call("before", Call{Tool: "Bash", Input: cxObject{"command": "ls"}})
		st.call("batch", Call{})
		if a := st.call("before", Call{Tool: "AskUserQuestion", Input: cxObject{"questions": []any{cxObject{"question": "Which floor?"}}}}); a.Deny != "" {
			held, told = held+1, told || strings.Contains(a.Show, "Which floor?")
		}
		st.call("batch", Call{})
	}
	if held > roundsMax || !told {
		t.Errorf("held %d times, they saw what was asked: %t", held, told)
	}
}

// The result is the reply itself. Sent back, it wrote the second of three.
func TestReplyIsTheResult(t *testing.T) {
	st := onStage(t)
	brief := func(second string) string {
		return `{"want":"Three invitations, here in the chat","size":"work","bar":[{"must":"The staff","quote":"one for the staff","there":"` + second + `"},{"must":"The parents","quote":"one for the parents","there":"no"}]}`
	}
	st.says(map[string]string{"news": brief("no"), "stop": brief("no")})
	st.call("news", Call{User: true, Text: "Write them here: one for the teachers, one for the staff, one for the parents."})
	if a := st.call("stop", Call{Text: "Dear teachers, no marking on Friday. Shall I go on?"}); a.Wake == "" {
		t.Fatal("not sent back at all")
	}
	time.Sleep(20 * time.Millisecond)
	st.says(map[string]string{"stop": brief("seen")})
	if a := st.call("stop", Call{Text: "Dear staff, bring your families. Shall I go on?"}); a.Wake == "" {
		t.Errorf("it wrote one since, and they read: %q", st.state().Lines)
	}
}

// The net is gone for a moment when the session stops. Nobody else gets it going again.
func TestLooksAgainLater(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	st.call("news", Call{User: true, Text: "We have to open by March. Move the clinic, lease first."})
	for range 2 {
		st.write("todo.md")
		st.call("batch", Call{})
	}
	old := againAfter
	againAfter = 300 * time.Millisecond
	defer func() { againAfter = old }()
	st.reply.Store("")
	time.AfterFunc(500*time.Millisecond, func() { st.reply.Store(moveBrief) })
	if a := st.call("stop", Call{Text: "The first room is packed. Shall I go on?"}); a.Wake == "" {
		t.Errorf("it stays stopped. shown now: %q, kept until they speak again: %q", a.Show, st.state().Lines)
	}
	st.busy.Wait()
}
