package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// leaves stops while a helper is out. On Codex the first such stop is only told to wait, so this one is the next.
func (st *stage) leaves(text string) Answer {
	if st.h.wait != "" {
		if a := st.stop(text); !strings.Contains(a.Wake, "Wait for them") {
			return Answer{Wake: "not told to wait: " + a.Wake}
		}
		return st.stop(text)
	}
	return st.call("stop", Call{Text: text, Running: []Job{{What: "Sand the posts", File: "h1"}, {What: "a server"}}})
}

// sands is a helper that has got its work.
func (st *stage) sands() {
	if st.h.wait != "" {
		st.sent("sander", 0)
		return
	}
	st.line(cxObject{"type": "assistant", "uuid": "d1", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": "d1", "name": "Agent", "input": cxObject{"description": "Sand the posts", "prompt": "Take the twelve posts behind the shed. Leave the gate alone."}}}}})
	st.line(cxObject{"type": "user", "uuid": "d2", "timestamp": now(), "toolUseResult": cxObject{"isAsync": true, "status": "async_launched", "agentId": "h1"}, "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "d1", "content": "Async agent launched successfully."}}}})
}

func (st *stage) clocks(busy, since time.Duration) {
	change(st.h.name, "s1", func(s *State) { s.Busy, s.Since = busy, since })
}

// While a helper is out the session stops again and again, and may have work of its own that nobody is at. Such a stop is looked at when
// it has worked for a while since anybody last looked, at work or at a stop. A new word alone does not do it.
func TestStopWithHelpersOut(t *testing.T) {
	const long, short = lookFirst + time.Second, lookFirst - 10*time.Second
	for name, x := range map[string]struct {
		busy, since time.Duration
		idle, looks bool
	}{
		"it has worked for a while":           {long, long, false, true},
		"they have only just written":         {0, 0, false, false},
		"somebody has looked at the work":     {short, long, false, false},
		"somebody has looked at another stop": {long, short, false, false},
		"it has only read since":              {long, long, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.types("Paint the fence, and write the bill in bill.md")
				st.write("fence.md")
				st.sands()
				st.clocks(x.busy, x.since)
				if x.idle {
					change(st.h.name, "s1", func(s *State) { s.Looking, s.Looked = s.Acted, s.Acted })
				}
				n := st.asks()
				st.reply.Store(lacks("write the bill in bill.md", "There is no bill yet.", "Write it."))
				a := st.leaves("The posts are being sanded. There is no bill yet.")
				if looked := st.asks() > n; looked != x.looks || strings.Contains(a.Wake, "no bill") != x.looks {
					t.Fatalf("looked at: %v, told: %q", looked, a.Wake)
				}
				b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
				if strings.Contains(string(b), "not looked at, as helpers are out: ") == x.looks || strings.Contains(string(b), "a server") {
					t.Errorf("the log:\n%s", b)
				}
			})
		})
	}
}

// Such a look stands for the next one at work too, else two would come one after the other. Another stop puts nothing off.
func TestLookWithHelpersOutCountsForBoth(t *testing.T) {
	for _, out := range []bool{true, false} {
		onHosts(t, func(t *testing.T, st *stage) {
			st.types("Paint the fence")
			st.write("fence.md")
			st.clocks(lookAgain-time.Second, lookFirst+time.Second)
			if out {
				st.sands()
				st.leaves("The posts are being sanded.")
			} else {
				st.stop("The fence is blue.")
			}
			if s := readState(statePath(st.h.name, "s1")); s.Looked.IsZero() || s.Since != 0 || (s.Busy == 0) != out || s.Looking.IsZero() == out {
				t.Errorf("out: %v, looked at the stop %v, since %v; at work %v, busy %v", out, !s.Looked.IsZero(), s.Since, !s.Looking.IsZero(), s.Busy)
			}
			n := st.asks()
			if st.stop("Nothing new."); st.asks() != n {
				t.Error("asked again about the same")
			}
		})
	}
}

// Whoever looks sees who is still at work and at what, apart from commands. One that has handed back is not among them.
func TestWhoLooksSeesTheHelpersOut(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Paint the fence, and write the bill in bill.md")
		st.write("fence.md")
		if st.h.wait != "" {
			st.sent("buyer", 0)
			st.back("buyer")
			st.sent("lost", 2*backMax)
		}
		st.sands()
		st.clocks(lookFirst+time.Second, lookFirst+time.Second)
		st.leaves("The posts are being sanded.")
		in := st.asked.Load().(string)
		got := section(in, "Helpers still at work, and what each was given to do. Nobody else is at the rest")
		want := []string{"Sand the posts", "Leave the gate alone."}
		if st.h.wait != "" { // what they are given is sealed there
			want = []string{"sander"}
		}
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%q is not in %q", w, got)
			}
		}
		if strings.Contains(got, "a server") || strings.Contains(got, "buyer") || strings.Contains(got, "lost") {
			t.Errorf("not a helper that is out: %q", got)
		}
		if st.h.wait == "" {
			if c := section(in, "Commands still going. One that ends gets the session going again."); !strings.Contains(c, "a server") || strings.Contains(c, "Sand") {
				t.Errorf("commands: %q", c)
			}
		}
	})
}

// Another hook of a stop that somebody is being asked about neither asks again nor writes a line.
func TestOneLookWithHelpersOut(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Paint the fence")
		st.write("fence.md")
		st.sands()
		if st.h.wait != "" {
			st.stop("The posts are being sanded.") // told to wait
		}
		st.clocks(lookFirst+time.Second, lookFirst+time.Second)
		change(st.h.name, "s1", func(s *State) { s.Ended, s.Asked = time.Now(), time.Now().Add(time.Millisecond) })
		log := filepath.Join(filepath.Dir(liveDir()), "log.txt")
		before, _ := os.ReadFile(log)
		n := st.asks()
		st.call("stop", Call{Text: "The posts are being sanded.", Running: map[bool][]Job{true: {{What: "Sand the posts", File: "h1"}}}[st.h.wait == ""]})
		if after, _ := os.ReadFile(log); st.asks() != n || string(after) != string(before) {
			t.Errorf("asked %d times more:\n%s", st.asks()-n, after[len(before):])
		}
	})
}
