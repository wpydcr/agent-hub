package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// No test may write to a real folder.
func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "agent-hub-test")
	os.Setenv("AGENT_HUB_HOME", dir)
	markMax = 0 // most records here do not show who sent what
	if os.Getenv("AGENT_HUB_LIVE") == "" {
		os.Setenv("CLAUDE_CONFIG_DIR", dir)
		os.Setenv("CODEX_HOME", dir)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// Twenty helpers at work: what each hook writes down stays, nobody finds half of it, and nobody waits long.
type stage struct {
	t     *testing.T
	h     host
	path  string
	root  string
	reply atomic.Value // string
	asked atomic.Value // string
	calls atomic.Int32
	delay time.Duration
	grown atomic.Int32
	busy  sync.WaitGroup
}

func onStage(t *testing.T) *stage {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	st := &stage{t: t, root: t.TempDir()}
	os.MkdirAll(filepath.Join(st.root, ".git"), 0o755)
	st.path = filepath.Join(st.root, "record.jsonl")
	st.h = host{name: "claude", read: readClaude, origin: func(string, []Event) ([]string, string) { return nil, "" }, exe: func() string { return "x" }, hold: 3 * time.Second, stop: 3 * time.Second,
		kind: claudeKind, shows: claude.shows, draw: claude.draw, opens: claude.opens, ask: func(ctx context.Context, _ State, _, _, prompt, input string) (string, error) {
			st.calls.Add(1)
			st.asked.Store(prompt + input)
			select {
			case <-time.After(st.delay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			if r := st.reply.Load().(string); r != "" && strings.HasPrefix(prompt, coursePrompt[:60]) {
				return onItsWay, nil
			} else if r != "" {
				return r, nil
			}
			return "", errors.New("out of quota")
		}}
	st.asked.Store("")
	st.reply.Store(`{"leave": true}`)
	old := launch
	launch = func(args ...string) error {
		if args[0] == "think" {
			st.busy.Add(1)
			go func() {
				defer st.busy.Done()
				thinker(st.h, args[2])
			}()
		} else {
			st.grown.Add(1)
		}
		return nil
	}
	t.Cleanup(func() {
		st.busy.Wait()
		launch = old
	})
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "Good morning"}})
	return st
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (st *stage) line(v any) {
	b, _ := json.Marshal(v)
	f, _ := os.OpenFile(st.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	f.Write(append(b, '\n'))
	f.Close()
}

func (st *stage) state() State { return readState(statePath("claude", "s1")) }

func (st *stage) call(event string, more Call) Answer {
	more.Event, more.Session, more.Dir, more.Record = event, "s1", st.root, st.path
	return gate(st.h, more)
}

func (st *stage) write(file string) Answer {
	return st.call("before", Call{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(st.root, file)}})
}

// later lets time pass: all that is written down about the session is that much older.
func (st *stage) later(d time.Duration) {
	change("claude", "s1", func(s *State) {
		for _, at := range []*time.Time{&s.Active, &s.Began, &s.Acted, &s.Ended, &s.Looked, &s.Saw, &s.At, &s.Woke, &s.Grew} {
			if !at.IsZero() {
				*at = at.Add(-d)
			}
		}
		for i := range s.Said {
			s.Said[i].At = s.Said[i].At.Add(-d)
		}
	})
}

const (
	moveBrief = `{"leave":false,"goal":{"quote":"Move the clinic","ends_in":"Open by March"},"bar":[{"must":"Open by March","quote":"open by March","there":"no"}],"size":"work","tell_them":"You want the clinic open by March.",
"holds":[{"rule":"No floor plan before the lease","quote":"lease first","until":"the lease is signed"}],
"do":[{"result":"Whether the lease allows a clinic","can_start":true,"who":"you"},{"result":"The floor plan","can_start":false,"who":"you"}]}`
)

const (
	onItsWay  = `{"job":"Move the clinic","in_hand":[{"what":"Reading the lease","without":"Whether they may move at all","course":"on its way"}],"say":"Fine, go on.","tell_them":"It is on its way."}`
	lostSight = `{"job":"Move the clinic into the new building","ends_in":"Patients in the new rooms","cause":"Nobody has rung the landlord",
"in_hand":[{"what":"Packing the archive","without":"The move","course":"on its way"},{"what":"Finding the fourteenth shade for the sign","without":"nothing","against":"lease first","course":"lost sight"}],
"open":"The lease, on a house that is not theirs yet","say":"Who cares about the sign? Where is the lease?","tell_them":"I told it to leave the sign and get the lease."}`
)

// The first change after the user spoke waits for the brief, is refused once with it, and goes through
// the second time. Looking around is not held up.
func (st *stage) put(name, text string) {
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "name": name, "output": text}})
}
func (st *stage) letter(text string) {
	st.put("send_message_to_thread", "<codex_delegation>\n  <source_thread_id>head-chef</source_thread_id>\n  <input>"+text+"</input>\n</codex_delegation>")
}
func (st *stage) timer() {
	st.put("automation_run", "<heartbeat>\n  <automation_id>a1</automation_id>\n  <current_time_iso>2031-04-05T06:00:00Z</current_time_iso>\n  <instructions>\nSee how the wedding dinner stands\n  </instructions>\n</heartbeat>\n")
}
func (st *stage) ran(cmd, out string) {
	id := fmt.Sprint("x", time.Now().UnixNano())
	st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "CommandExecution", "id": id, "command": cmd, "status": "completed", "exit_code": 0, "aggregated_output": out}}})
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "call_id": id, "output": out}})
}

const dinnerBrief = `{"leave":false,"goal":{"quote":"The dinner: no nuts, in anything","ends_in":"A menu without nuts"}, "bar": [{"must": "No nuts anywhere", "quote": "no nuts, in anything", "there": "no"}], "size": "work", "tell_them": "Dinner without nuts", "look_first": "guests.txt, which nobody has opened", "do": [{"result": "A menu without nuts", "can_start": true, "who": "you"}]}`

func cxSaid(at time.Time, text string) any {
	return cxObject{"type": "response_item", "timestamp": at.UTC().Format(time.RFC3339Nano), "payload": cxObject{"type": "message", "role": "user", "content": []any{cxObject{"type": "input_text", "text": text}}, "internal_chat_message_metadata_passthrough": cxObject{"content_item_metadata": []any{cxObject{"provenance": cxObject{"type": "user"}}}}}}
}

func goalBrief(job, quote string) string {
	b, _ := json.Marshal(cxObject{"goal": cxObject{"job": job, "kind": "answer", "ends_in": "What they have at the end of: " + job, "beside": []any{"Mending what one of them lacks"}, "quote": quote, "tell_them": "The job: " + job}, "bar": []any{cxObject{"must": "Something they need", "there": "no"}}, "size": "work", "tell_them": "Not there yet"})
	return string(b)
}

func onCodex(t *testing.T) *stage {
	st := onStage(t)
	st.h.read, st.h.kind, st.h.origin, st.h.silent, st.h.wait, st.h.delivered, st.h.shows, st.h.room, st.h.opens, st.h.alarm, st.h.reports, st.h.draw = readCodex, codexKind, originCodex, true, codex.wait, cxDelivered, codex.shows, codex.room, codex.opens, codex.alarm, codex.reports, codex.draw
	os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"id":"s1"}}`+"\n"), 0o600)
	return st
}
func (st *stage) types(text string) {
	st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
	st.call("news", Call{User: true, Text: text})
}

func (st *stage) says(moments map[string]string) {
	st.h.ask = func(ctx context.Context, _ State, _, _, prompt, in string) (string, error) {
		st.asked.Store(prompt + in)
		st.calls.Add(1)
		select {
		case <-time.After(st.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		switch {
		case strings.HasPrefix(prompt, arrivedPrompt[:60]):
			return firstOf(moments["letter"], `{"changes":false}`), nil
		case strings.HasPrefix(prompt, coursePrompt[:60]):
			return firstOf(moments["course"], `{"say":""}`), nil
		case strings.HasPrefix(prompt, stopPrompt[:60]):
			return moments["stop"], nil
		default:
			return moments["news"], nil
		}
	}
}
