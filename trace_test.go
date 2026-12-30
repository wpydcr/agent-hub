package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Whoever goes through the log has to see of every stop whether somebody looked, and if not, why. One without a line reads as if the
// hook had never run.
func TestEveryStopLeavesATrace(t *testing.T) {
	for name, x := range map[string]struct {
		before func(st *stage)
		out    bool
		says   string
	}{
		"nobody looked yet": {func(st *stage) { st.types("Paint the fence"); st.write("fence.md") }, false, "let go"},
		"helpers are out":   {func(st *stage) { st.types("Paint the fence"); st.write("fence.md") }, true, "not looked at, as helpers are out: sand the posts"},
		"they only talked":  {func(st *stage) { st.types("Which colour is best?") }, false, "not looked at, as it has used no tool"},
		"nothing since then": {func(st *stage) {
			st.types("Paint the fence")
			st.write("fence.md")
			st.stop("Done.")
			st.call("news", Call{Text: "The paint shop has written."})
		}, false, "not looked at, as it has done nothing since the last look at one"},
		"a little work": {func(st *stage) {
			st.types("Paint the fence")
			st.write("fence.md")
			st.stop("Done.")
			st.write("gate.md")
		}, false, "of work since the last look at one"},
		"they stopped it": {func(st *stage) { st.types("Paint the fence"); st.write("fence.md"); st.call("interrupt", Call{}) }, false, "not looked at, as the user had stopped it"},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				log := func() string {
					b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
					return string(b)
				}
				x.before(st)
				was := len(log())
				c := Call{Text: "The fence is blue."}
				if x.out {
					c.Running = []Job{{What: "sand the posts", File: "h1"}, {What: "a server"}}
				}
				st.call("stop", c)
				if got := log()[was:]; strings.Count(got, " stop: ") != 1 || !strings.Contains(got, x.says) || strings.Contains(got, "a server") {
					t.Errorf("one line that says %q is due, and there is:\n%s", x.says, got)
				}
			})
		})
	}
}

// Another hook of a stop that somebody has looked at has nothing to add.
func TestOneTraceForAStop(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Paint the fence")
		st.write("fence.md")
		for range 3 {
			st.stop("The fence is blue.")
		}
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
		if n := strings.Count(string(b), " stop: "); n != 1 {
			t.Errorf("%d lines:\n%s", n, b)
		}
	})
}

// Codex wakes nobody when a helper is done, so the session is told to wait, once. When it stops all the same, that has its line too.
func TestStopAfterBeingToldToWaitLeavesATrace(t *testing.T) {
	st := onCodex(t)
	st.types("Paint the fence")
	st.write("fence.md")
	st.sent("sander", 0)
	st.stop("The posts are being sanded.")
	st.stop("Still being sanded.")
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
	if strings.Count(string(b), "told to wait for") != 1 || strings.Count(string(b), "not looked at, as helpers are out: ") != 1 {
		t.Errorf("%s", b)
	}
}

// They wrote again before the hook got to run: that stop is over.
func TestOvertakenStopLeavesATrace(t *testing.T) {
	st := onStage(t)
	st.types("Paint the fence")
	st.write("fence.md")
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "text", "text": "It is blue."}}}})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Now the gate"}})
	st.stop("It is blue.")
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
	if !strings.Contains(string(b), "not looked at, as they had written again") || st.asks() != 0 {
		t.Errorf("asked %d times:\n%s", st.asks(), b)
	}
}
