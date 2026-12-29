package main

import (
	"strings"
	"testing"
	"time"
)

func TestEditsAreNotShellCommands(t *testing.T) {
	for _, pair := range [][2]string{
		{"-printCopies = 12; // " + strings.Repeat("archive ", 10), "+printCopies = 24; // " + strings.Repeat("revised ", 10)},
		{"-The ferry leaves at dawn; " + strings.Repeat("information ", 6), "+The ferry leaves at noon; " + strings.Repeat("instructions ", 6)},
	} {
		command := "list " + strings.Repeat("tickets ", 20) + "; verify routes && print " + strings.Repeat("copies ", 20)
		events := []Event{
			{Kind: "run", Text: command},
			{Kind: "edit", Text: "schedule", Diff: pair[0] + "\n" + pair[1]},
		}
		got := strings.Join(latest(events, time.Now(), stepsMax, actsSeen, false), "\n")
		if !strings.Contains(got, "verify routes &&\n") || !strings.Contains(got, "print copies") {
			t.Errorf("lost a chained command: %s", got)
		}
		for _, line := range pair {
			if !strings.Contains(got, strings.TrimSpace(line)) {
				t.Errorf("short edit lost evidence: %s", got)
			}
		}
	}
}

func TestLongEditFitsAfterMasking(t *testing.T) {
	const room = 320
	diff := "-closed; staff only\n+open; password=" + strings.Repeat("lilac", 200) + " for visitors " + strings.Repeat("details ", 120)
	events := []Event{{Kind: "edit", Text: "notice", Diff: diff}}
	got := strings.Join(latest(events, time.Time{}, room, actsSeen, false), "\n")
	if len([]rune(got)) > room*6/5*11/10 {
		t.Errorf("edit exceeded the overall allowance: %s", got)
	}
	if strings.Contains(got, "lilac") || !strings.Contains(got, "-closed; staff only") ||
		!strings.Contains(got, "+open; password="+leftOut+" for visitors") {
		t.Errorf("expected both changes with the password masked before trimming: %s", got)
	}
}
