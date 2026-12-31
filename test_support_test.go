package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// No test may write to a real folder.
func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "agent-hub-test")
	os.Setenv("AGENT_HUB_HOME", dir)
	if os.Getenv("AGENT_HUB_LIVE") == "" {
		os.Setenv("CLAUDE_CONFIG_DIR", dir)
		os.Setenv("CODEX_HOME", dir)
	}
	settles, goesOn = 0, 0
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// stage is one session with its record, the hooks that run in it and an outsider who says what the test wants.
type stage struct {
	t      *testing.T
	h      host
	path   string
	root   string
	course atomic.Value // string: what the outsider says about the work
	reply  atomic.Value // string: what it says about a stop and to the map; empty: nobody can be asked
	asked  atomic.Value // string
	calls  atomic.Int32
	delay  time.Duration
	grown  atomic.Int32
	busy   sync.WaitGroup
}

const (
	onItsWay  = `{"job":"Move the clinic","in_hand":[{"what":"Reading the lease","without":"Whether they may move at all","course":"on its way"}],"say":"","tell_them":""}`
	lostSight = `{"job":"Move the clinic","in_hand":[{"what":"Packing the archive","course":"on its way"},{"what":"The fourteenth shade for the sign","without":"nothing","course":"lost sight"}],
"say":"The sign has its colour. The lease is still not signed.","tell_them":"It was still painting the sign."}`
	letGo = `{"push":0,"open":[]}`
)

func onStage(t *testing.T) *stage {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	st := &stage{t: t, root: t.TempDir()}
	os.MkdirAll(filepath.Join(st.root, ".git"), 0o755)
	st.path = filepath.Join(st.root, "record.jsonl")
	st.h = claude
	st.h.origin, st.h.exe, st.h.leaves, st.h.settle, st.h.stop = func(string, []Event) ([]string, string) { return nil, "" }, func() string { return "x" }, nil, nil, 3*time.Second
	st.h.ask = func(ctx context.Context, _ State, _, _, prompt, input string) (string, error) {
		st.calls.Add(1)
		st.asked.Store(prompt + input)
		select {
		case <-time.After(st.delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		says := st.reply.Load().(string)
		if says != "" && prompt == coursePrompt {
			says = st.course.Load().(string)
		}
		if says == "" {
			return "", errors.New("out of quota")
		}
		return says, nil
	}
	st.asked.Store("")
	st.course.Store(onItsWay)
	st.reply.Store(letGo)
	old := launch
	launch = func(args ...string) error {
		if args[0] == "look" {
			st.busy.Add(1)
			go func() {
				defer st.busy.Done()
				lookAt(st.h, args[2])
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

// onCodex is the same with a record and hooks of Codex. What is written down about it still goes by the name of claude.
func onCodex(t *testing.T) *stage {
	st := onStage(t)
	ask, exe, stop := st.h.ask, st.h.exe, st.h.stop
	st.h = codex
	st.h.name, st.h.ask, st.h.exe, st.h.stop, st.h.self = "claude", ask, exe, stop, nil
	os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"id":"s1"}}`+"\n"), 0o600)
	return st
}

func onHosts(t *testing.T, f func(t *testing.T, st *stage)) {
	for name, on := range map[string]func(*testing.T) *stage{"claude": onStage, "codex": onCodex} {
		t.Run(name, func(t *testing.T) { f(t, on(t)) })
	}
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

// types is what happens when they send something: it goes into the record, and a hook tells of it.
func (st *stage) types(text string) Answer {
	if st.h.wait != "" {
		st.line(cxSaid(time.Now(), text))
	} else {
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
	}
	return st.call("news", Call{Text: text})
}

// works lets it do one more thing after an hour of work: somebody looks then.
func (st *stage) works(file string) Answer {
	change("claude", "s1", func(s *State) { s.Work.Worked = 2 * lookAfter })
	return st.write(file)
}

// later lets time pass: all that is written down about the session is that much older.
func (st *stage) later(d time.Duration) {
	change("claude", "s1", func(s *State) {
		for _, at := range []*time.Time{&s.Active, &s.Acted, &s.Used, &s.Ended, &s.Word, &s.Work.At, &s.Asked, &s.Stop.At, &s.Heard, &s.News, &s.Waited, &s.Grew, &s.Grows} {
			if !at.IsZero() {
				*at = at.Add(-d)
			}
		}
		for i := range s.Said {
			s.Said[i].At = s.Said[i].At.Add(-d)
		}
	})
}

func (st *stage) put(name, text string) {
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "name": name, "output": text}})
}

func (st *stage) letter(from, text string) {
	st.put("send_message_to_thread", "<codex_delegation>\n  <source_thread_id>"+from+"</source_thread_id>\n  <input>"+text+"</input>\n</codex_delegation>")
}

func (st *stage) ran(cmd, out string) {
	id := fmt.Sprint("x", time.Now().UnixNano())
	st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "CommandExecution", "id": id, "command": cmd, "status": "completed", "exit_code": 0, "aggregated_output": out}}})
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "call_id": id, "output": out}})
}

func cxSaid(at time.Time, text string) any {
	return cxObject{"type": "response_item", "timestamp": at.UTC().Format(time.RFC3339Nano), "payload": cxObject{"type": "message", "role": "user", "content": []any{cxObject{"type": "input_text", "text": text}}, "internal_chat_message_metadata_passthrough": cxObject{"content_item_metadata": []any{cxObject{"provenance": cxObject{"type": "user"}}}}}}
}

// lacks is an outsider's word that something they asked for is missing.
func lacks(quote, missing, action string) string {
	return openAre(open(quote, missing, action))
}

// openAre is an outsider's word that they would push for these.
func openAre(gaps ...any) string { return asJSON(cxObject{"push": 80, "open": gaps}) }

// open is one gap, as the outsider has to show it. Their own words are in every record, so they serve as the line.
func open(quote, what, next string) cxObject {
	return cxObject{"what": what, "quote": quote, "line": quote, "next": next, "outside": false}
}
