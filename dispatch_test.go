package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Use the arguments the hosts actually pass. Codex adds the event name to every
// command. Only the second Claude Stop command asks whether to stay stopped.
func TestRegisteredHooks(t *testing.T) {
	t.Setenv("AGENT_HUB_OFF", "")
	t.Setenv("AGENT_HUB_SCRIPTS", "1")
	for _, name := range []string{"codex", "claude"} {
		var file struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command     string
					Args        []string
					AsyncRewake bool
				}
			}
		}
		b, err := os.ReadFile("hooks/hooks.json")
		after := "PostToolBatch"
		if name == "codex" {
			b, err = cxPlan("agent-hub", nil)
			after = "PostToolUse"
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &file); err != nil {
			t.Fatal(err)
		}
		for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", after, "SubagentStart", "Stop", "Interrupt"} {
			groups := file.Hooks[event]
			if len(groups) != 1 || len(groups[0].Hooks) == 0 {
				t.Errorf("%s has no single group for %s", name, event)
				continue
			}
			for _, h := range groups[0].Hooks {
				t.Run(name+"/"+event, func(t *testing.T) {
					args := h.Args
					if name == "codex" {
						args = strings.Fields(strings.TrimPrefix(h.Command, cxRun("agent-hub")))
					}
					if len(args) < 2 || args[0] != "hook" || args[1] != name {
						t.Fatal(args)
					}
					st := map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex}[name](t)
					old := hosts[name]
					st.h.name, st.h.call, st.h.answer = name, old.call, old.answer
					hosts[name] = st.h
					defer func() { hosts[name] = old }()
					in := cxObject{"hook_event_name": event, "session_id": "s1", "cwd": st.root, "transcript_path": st.path, "tool_name": "Write", "prompt": "Plan a dinner without nuts", "last_assistant_message": "The harbour is four miles away."}
					if event == "SubagentStart" {
						in["agent_id"] = "chef"
					}
					change(name, "s1", func(s *State) {
						switch event {
						case "PreToolUse":
							s.Ended = time.Now()
						case "PostToolUse":
							s.N = 1
						case "Stop":
							s.Used, s.Cut = time.Now(), true
						}
					})
					raw, _ := json.Marshal(in)
					out, errs, code := called(args[1], raw, args[2:]...)
					st.busy.Wait()
					s := readState(statePath(name, "s1"))
					syncStop := name == "claude" && !h.AsyncRewake
					ok := map[string]bool{
						"SessionStart":     len(out) > 0 && len(s.Maps) > 0,
						"UserPromptSubmit": len(s.Said) > 0,
						"PreToolUse":       s.Ended.IsZero() && !s.Began.IsZero(),
						"PostToolUse":      s.Given == 1,
						"PostToolBatch":    !s.Used.IsZero(),
						"SubagentStart":    !s.Told["chef"].IsZero(),
						"Stop":             s.Ended.IsZero() == syncStop && s.Stood.IsZero() != syncStop,
						"Interrupt":        s.Cut && !s.Ended.IsZero(),
					}
					if !ok[event] || code != 0 || errs != "" {
						t.Errorf("%v missed %s: stdout %q, stderr %q, exit %d", args, event, out, errs, code)
					}
				})
			}
		}
	}
}
