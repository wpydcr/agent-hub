package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Use the arguments the hosts actually pass. Codex adds the event name to every command. A hook that is registered and does nothing only
// costs time: there is none after an action.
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
		if name == "codex" {
			b, err = cxPlan("agent-hub", nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &file); err != nil {
			t.Fatal(err)
		}
		events := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "SubagentStart", "Stop", "Interrupt"}
		if name == "claude" { // Codex has no hook for a turn that an error has ended
			events = append(events, "StopFailure")
		}
		if len(file.Hooks) != len(events) {
			t.Errorf("%s registers %d events, and this looks at %d", name, len(file.Hooks), len(events))
		}
		for _, event := range events {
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
					edit(t, st.root, "user", Op{Do: "add", ID: "A", Name: "A dinner"})
					change(name, "s1", func(s *State) {
						switch event {
						case "PreToolUse":
							s.Ended = time.Now()
						case "Stop", "StopFailure":
							s.Used, s.Cut = time.Now(), true
						}
					})
					raw, _ := json.Marshal(in)
					out, errs, code := called(args[1], raw)
					st.busy.Wait()
					s := readState(statePath(name, "s1"))
					ok := map[string]bool{
						"SessionStart":     len(out) > 0 && len(s.Maps) > 0,
						"UserPromptSubmit": !s.Active.IsZero(),
						"PreToolUse":       len(out) > 0 && s.Put && s.Ended.IsZero() && !s.Used.IsZero(),
						"SubagentStart":    !s.Told["chef"].IsZero(),
						"Stop":             !s.Ended.IsZero(),
						"StopFailure":      !s.Ended.IsZero(),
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
