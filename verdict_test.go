package main

import (
	"testing"
	"time"
)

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
