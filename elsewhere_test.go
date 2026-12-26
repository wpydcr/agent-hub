package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Three sessions, each launched by the one before, one that nobody launched and one in a folder that is called nearly the same.
func TestNamed(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	const cook, baker, helper, tailor, florist = "cook-id-a", "baker-id-b", "helper-id-c", "tailor-id-d", "florist-id-e"
	disk, _ := filepath.Abs(t.TempDir())
	at := func(p ...string) string { return filepath.Join(append([]string{disk}, p...)...) }
	for id, x := range map[string]struct{ dir, up string }{
		cook: {at("wedding", "monday"), ""}, baker: {at("tuesday"), cook}, helper: {at("wednesday"), baker}, tailor: {at("suits"), ""}, florist: {at("wedding flowers"), ""},
	} {
		change("codex", id, func(s *State) {
			s.Dir, s.Looked, s.Active = x.dir, time.Now(), time.Now()
			if x.up != "" {
				s.Up = at("sessions", "rollout-2031-04-05T06-07-08-"+x.up+"_01b.jsonl")
			}
		})
	}
	for name, x := range map[string]struct{ lines, yes string }{
		"nothing is there":            {"-", ""},
		"nothing in it":               {"\n \n", ""},
		"the first":                   {"\ufeff" + cook + "\r\n", "cook baker helper"},
		"the one in between":          {baker, "baker helper"},
		"half an id":                  {cook[:8], ""},
		"two of them":                 {helper + "\n" + tailor, "helper tailor"},
		"a folder, copied as a path":  {`"` + at("wedding") + `"`, "cook baker helper"},
		"a folder on another disk":    {at("elsewhere"), ""},
		"no whole path":               {"wedding\n.", ""},
		"taken out again, others not": {tailor, "tailor"},
	} {
		os.Remove(elsewhereFile())
		if x.lines != "-" {
			os.WriteFile(elsewhereFile(), []byte(x.lines), 0o600)
		}
		for who, id := range map[string]string{"cook": cook, "baker": baker, "helper": helper, "tailor": tailor, "florist": florist} {
			if got, want := readState(statePath("codex", id)).named(), strings.Contains(x.yes, who); got != want {
				t.Errorf("%s: %s is named %v, want %v", name, who, got, want)
			}
		}
	}
}
