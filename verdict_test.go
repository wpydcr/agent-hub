package main

import (
	"strings"
	"testing"
	"time"
)

// Only a look at what a session has handed over can send it back. The brief from the beginning says what was missing before
// anything was done, and it is no verdict.
func TestOnlyALookSendsBack(t *testing.T) {
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		for how, says := range map[string]string{"failed": "could not check", "slow": "still reading"} {
			t.Run(name+" "+how, func(t *testing.T) {
				st := on(t)
				st.says(map[string]string{"news": moveBrief, "stop": map[string]string{"slow": `{"leave": true}`}[how]})
				st.call("news", Call{User: true, Text: "Write the notice for the move, open by March."})
				st.busy.Wait()
				if how == "slow" {
					st.delay, st.h.stop = 800*time.Millisecond, 100*time.Millisecond
				}
				a := st.call("stop", Call{Text: "We are moving. From March on you find us at the harbour."})
				if a.Wake != "" || st.state().Woken != 0 {
					t.Error("sent back, and nobody has read what it handed over:", a.Wake)
				}
				if s := a.Show + strings.Join(st.state().Lines, ""); !strings.Contains(s, says) {
					t.Errorf("the user does not hear that nobody has read it: %q", s)
				}
				st.busy.Wait()
				if a := st.write("notice.md"); (a.Deny != "") != (how == "failed") {
					t.Error("what was worked out before is lost, or comes after it was found fine:", a.Deny)
				}
				st.busy.Wait()
			})
		}
	}
}

// That a session has only answered means something once it is known what they wanted. Before that a promise, or half of
// what they asked for, looks the same.
func TestAnsweredWhat(t *testing.T) {
	const fine = `{"want": "Two names for the boat", "bar": [{"must": "Two names", "there": "seen"}], "size": "work"}`
	const half = `{"want": "Two names for the boat", "bar": [{"must": "Two names", "there": "no"}], "size": "work", "do": [{"result": "The second name", "can_start": true, "who": "you"}]}`
	for before, brief := range map[string]string{"nothing was known": "", "something else was, and it is done": fine} {
		t.Run(before, func(t *testing.T) {
			st := onStage(t)
			if brief != "" {
				st.says(map[string]string{"news": brief})
				st.call("news", Call{User: true, Text: "Name the boat."})
				st.busy.Wait()
			}
			st.says(map[string]string{"news": "", "stop": half})
			st.call("news", Call{User: true, Text: "Two names for the boat, please."})
			st.busy.Wait()
			if a := st.call("stop", Call{Text: "Harbour Light."}); !strings.Contains(a.Wake, "The second name") {
				t.Errorf("nobody had worked out what they want, and it passes for answered: %+v", a)
			}
			st.busy.Wait()
		})
	}
}

// One session can start another in its shell. The note is from the one that runs the command, and that is the one that has
// acted last.
func TestWhoseNote(t *testing.T) {
	onStage(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "11111111-aaaa")
	t.Setenv("CODEX_THREAD_ID", "22222222-bbbb")
	if by := author(); by != "" {
		t.Error("nobody can know who it was, and it is signed by", by)
	}
	for _, inner := range []State{{Host: "codex", ID: "22222222-bbbb"}, {Host: "claude", ID: "11111111-aaaa"}, {Host: "codex", ID: "22222222-bbbb"}} {
		change(inner.Host, inner.ID, func(s *State) { s.Active = time.Now() })
		for range 20 {
			if by := author(); by != inner.name() {
				t.Fatal("the note of", inner.name(), "is signed by", by)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if by := author(); by != "codex/222-bbbb" {
		t.Error(by)
	}
	t.Setenv("CODEX_THREAD_ID", "")
	if by := author(); by != "user" {
		t.Error(by)
	}
}
