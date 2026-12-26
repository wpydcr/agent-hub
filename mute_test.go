package main

import (
	"strings"
	"testing"
	"time"
)

// A host whose model cannot be trusted with it for now: what it finds while the session is at work, or has stopped, goes into the log and no
// further. What they want is still said at the start, and a job that comes apart is still handed out.
func TestOnlyWrittenDown(t *testing.T) {
	apart := `{"do":[{"result":"The menu","can_start":true,"who":"helper"}],"tell_them":"The menu can go to somebody else."}`
	for name, c := range map[string]struct {
		mute          bool
		course, stop  string
		held, handout bool
	}{
		"off its way":            {true, lostSight, moveBrief, false, false},
		"off its way, and heard": {false, lostSight, moveBrief, true, false},
		"on its way, two pieces": {true, onItsWay, moveBrief, false, true},
	} {
		st := onStage(t)
		st.h.mute = c.mute
		st.says(map[string]string{"news": goalBrief("Move the clinic", "by March"), "course": c.course, "others": apart, "stop": c.stop, "letter": `{"changes": false}`})
		st.types("We have to open by March. Move the clinic by March")
		if a := st.write("todo.md"); !strings.Contains(a.Deny, "Move the clinic") {
			t.Fatal(name, "- it does not hear what they want:", a.Deny)
		}
		st.call("batch", Call{})
		st.later(lookEvery + time.Second)
		st.write("sign.svg")
		st.busy.Wait()
		a := st.write("sign.svg")
		if held := strings.Contains(a.Deny+a.Tell, "fourteenth shade"); held != c.held {
			t.Errorf("%s: called off its work %v, want %v: %s", name, held, c.held, a.Deny+a.Tell)
		}
		if out := strings.Contains(a.Deny+a.Tell, "The menu"); out != c.handout {
			t.Errorf("%s: told to hand out %v, want %v: %s", name, out, c.handout, a.Deny+a.Tell)
		}
		if c.mute && !c.handout && (!strings.Contains(logged(), "does not hear this") || !strings.Contains(logged(), "fourteenth shade")) {
			t.Error(name, "- and nobody can read what was found")
		}
		if a := st.call("stop", Call{Text: "The boxes are packed."}); (a.Wake != "") == c.mute {
			t.Errorf("%s: sent back at the stop %v: %s", name, a.Wake != "", a.Wake)
		}
		st.busy.Wait()
	}
	if !codex.mute || claude.mute {
		t.Error("it is Codex that this is for")
	}
}
