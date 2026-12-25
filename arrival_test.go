package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

// A session in the Codex app: hooks run for what the user types and for nothing else that arrives.
func onCodex(t *testing.T) *stage {
	st := onStage(t)
	st.h.read, st.h.kind, st.h.origin, st.h.silent, st.h.delivered = readCodex, codexKind, originCodex, true, cxDelivered
	os.WriteFile(st.path, []byte(`{"type":"session_meta","payload":{"id":"s1"}}`+"\n"), 0o600)
	return st
}

func (st *stage) put(name, text string) { // what the app writes down when something else than the user speaks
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

const dinnerBrief = `{"want": "A dinner for the wedding that both families like", "bar": [{"must": "No nuts anywhere", "quote": "no nuts, in anything", "there": "no"}], "size": "work", "tell_them": "Dinner without nuts", "look_first": "guests.txt, which nobody has opened",
"do": [{"result": "A menu without nuts", "can_start": true, "who": "you"}]}`

// A session that another one has opened: nobody types there, and still it knows what is wanted before it
// changes anything.
func TestOpenedByAnother(t *testing.T) {
	st := onCodex(t)
	st.reply.Store(dinnerBrief)
	st.call("start", Call{})
	st.letter("Plan the wedding dinner: no nuts, in anything")
	if a := st.write("menu.md"); !strings.Contains(a.Deny, `your task: "no nuts, in anything"`) || !strings.Contains(a.Deny, "guests.txt") || st.calls.Load() != 1 {
		t.Fatalf("it began without knowing what is wanted: %+v", a)
	}
	st.ran("cat guests.txt", "80 guests")
	if a := st.write("menu.md"); a.Deny != "" || st.calls.Load() != 1 {
		t.Error("held twice by one letter:", a.Deny, st.calls.Load())
	}
	st.ran("cook --trial", "tastes good")
	st.letter("The groom cannot have fish either")
	st.reply.Store(`{"changes": false}`)
	if a := st.write("menu.md"); a.Deny != "" || !strings.Contains(st.asked.Load().(string), "cannot have fish") {
		t.Error("the next letter was not thought about:", a.Deny, st.asked.Load())
	}
	if s := st.state(); len(s.Said) != 0 {
		t.Error("a letter counts as the user's words:", s.Said)
	}
}

// What it has worked on already is not new to a session that agent-hub sees for the first time. And two
// hooks at the same moment write one letter down once.
func TestOldLetters(t *testing.T) {
	st := onCodex(t)
	st.letter("Plan the wedding dinner: no nuts, in anything")
	st.ran("cat guests.txt", "80 guests")
	if a := st.write("menu.md"); a.Deny != "" || st.state().Seq != 0 {
		t.Error("it has to think about a letter it is done with:", a.Deny)
	}
	st.letter("No fish either")
	after := Call{Event: "after", Session: "s1", Dir: st.root, Record: st.path}
	slow := st.h
	slow.read = func(path string, from int64) ([]Event, int64, error) {
		evs, next, err := st.h.read(path, from)
		gate(st.h, after)
		return evs, next, err
	}
	if gate(slow, after); st.state().Seq != 1 {
		t.Errorf("one letter was written down %d times", st.state().Seq)
	}
}

// Woken three times, it was given up. A letter or a timer gives it another chance; nothing but its own
// result ends that.
func TestLookedAtAgain(t *testing.T) {
	for name, arrive := range map[string]func(*stage){"a letter": func(st *stage) { st.letter("How far is the dinner?") }, "a timer": (*stage).timer} {
		st := onCodex(t)
		st.reply.Store(dinnerBrief)
		st.letter("Plan the wedding dinner: no nuts, in anything")
		st.write("menu.md")
		for range wokenMax + 1 {
			st.call("stop", Call{Text: "The dinner is under way."})
		}
		if n := st.state().Woken; n != wokenMax {
			t.Fatal(name, n)
		}
		arrive(st)
		if a := st.call("stop", Call{Text: "Goal: the wedding dinner. It is under way."}); !strings.Contains(a.Wake, "A menu without nuts") {
			t.Errorf("after %s it says how things stand and stops, and nobody looks: %+v", name, a)
		}
		st.reply.Store(`{"leave": true}`)
		if st.call("stop", Call{Text: "The menu is in menu.md, no nuts."}); !st.state().Done {
			t.Fatal(name, st.state())
		}
		st.calls.Store(0)
		st.timer()
		if a := st.call("stop", Call{Text: "All done."}); a.Wake != "" || st.calls.Load() != 0 {
			t.Error("a timer rings after the work is done, and everything is gone through again:", a.Wake, st.calls.Load())
		}
	}
}

// It passes their words on to a session that is there already and stops. That is an action like any other.
func TestPassedOn(t *testing.T) {
	st := onCodex(t)
	st.reply.Store(dinnerBrief)
	st.call("news", Call{User: true, Order: true, Text: "The dinner: no nuts, in anything"})
	pass := Call{Tool: "codex_app__send_message_to_thread", Input: map[string]any{"threadId": "pastry", "prompt": "no nuts, in anything"}}
	if a := st.call("before", pass); !strings.Contains(a.Deny, "no nuts, in anything") {
		t.Errorf("passed on before anybody had thought: %+v", a)
	}
	st.ran("ls", "menu.md")
	if a := st.call("before", pass); a.Deny != "" {
		t.Errorf("%+v", a)
	}
	st.calls.Store(0)
	if st.call("stop", Call{Text: "Passed on."}); st.calls.Load() == 0 {
		t.Error("nobody looked when it stopped")
	}
}

// What nobody sees from inside: who has heard of the result, and what will get the session going again.
func TestWhoKnows(t *testing.T) {
	row := func(name, args string) string {
		b, _ := json.Marshal(args)
		return fmt.Sprintf(`{"type":"response_item","timestamp":%q,"payload":{"type":"function_call","name":%q,"call_id":"c%d","arguments":%s}}`, now(), name, time.Now().UnixNano(), b)
	}
	st := onCodex(t)
	st.letter("Plan the wedding dinner")
	see := func() string {
		time.Sleep(2 * time.Millisecond)
		return Material{Events: cxRead(t, st.path), Silent: true}.text(atStop)
	}
	add := func(s string) {
		var v any
		json.Unmarshal([]byte(s), &v)
		st.line(v)
	}
	st.ran("cook", "ready")
	if in := see(); !strings.Contains(in, "nothing was ever sent to it") || !strings.Contains(in, "no timer has rung so far") {
		t.Error(in)
	}
	add(row("send_message_to_thread", `{"threadId":"head-chef","prompt":"The soup is ready"}`))
	st.timer()
	if in := see(); !strings.Contains(in, "was written to at") || !strings.Contains(in, "a timer last rang at") || !strings.Contains(in, "a timer woke it 1 time") {
		t.Error(in)
	}
	st.ran("cook", "burnt")
	if in := see(); !strings.Contains(in, "work has been done since") {
		t.Error(in)
	}
	if in := (Material{Events: cxRead(t, st.path)}).text(atStop); strings.Contains(in, "It goes on only when") {
		t.Error("said of a host that tells them by itself")
	}
}

// A helper that could not begin is not somebody at work.
func TestNobodyStarted(t *testing.T) {
	call := `{"type":"response_item","payload":{"type":"function_call","name":"spawn_agent","call_id":"%s","arguments":"{\"task_name\":\"%s\"}"}}`
	out := `{"type":"response_item","payload":{"type":"function_call_output","call_id":"%s","output":%q}}`
	in := Material{Events: cxRead(t, cxSample(t, fmt.Sprintf(call, "a", "flowers"), fmt.Sprintf(out, "a", `{"task_name":"/root/flowers"}`),
		fmt.Sprintf(call, "b", "music"), fmt.Sprintf(out, "b", "no more than six at a time")))}.text(atStop)
	if !strings.Contains(in, "dispatch flowers → ok") || !strings.Contains(in, "nobody started on: music → failed: no more than six at a time") {
		t.Error(in)
	}
}

func psEncoded(s string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Some call everything through PowerShell in Base64. What counts is the script, not the call.
func TestUnwrap(t *testing.T) {
	look, act := psEncoded("Get-Content '菜单.md' | Select-Object -First 5"), psEncoded("Remove-Item old-menu.md; Write-Output '好了'")
	for cmd, want := range map[string]string{
		`. 'C:\tools\run.ps1' -SessionId 's1' -EncodedScript '` + look + `'`: "Get-Content '菜单.md' | Select-Object -First 5",
		"powershell -NoProfile -enc " + act:                                  "Remove-Item old-menu.md; Write-Output '好了'",
		"cd shop; pwsh -EncodedCommand " + look + " ; rm x":                  "cd shop;Get-Content '菜单.md' | Select-Object -First 5; rm x",
		"grep -e AAAABBBBCCCCDDDDEEEE menu.md":                               "grep -e AAAABBBBCCCCDDDDEEEE menu.md",
		"openssl enc -d -in Zk4v9Qm2Lx8Rt6Wp1Ns7":                            "openssl enc -d -in Zk4v9Qm2Lx8Rt6Wp1Ns7",
		"git log --oneline":                                                  "git log --oneline",
	} {
		if got := unwrap(cmd); got != want {
			t.Errorf("%s\n  is %q\nwant %q", cmd, got, want)
		}
	}
	for script, looks := range map[string]bool{look: true, act: false} {
		cmd := `. 'C:\tools\run.ps1' -SessionId 's1' -EncodedScript '` + script + `'`
		for _, k := range []func(Call) (string, string){codexKind, claudeKind} {
			if what, target := k(Call{Tool: "Bash", Input: map[string]any{"command": cmd}}); (what == "read") != looks || !strings.Contains(target, "menu") && !strings.Contains(target, "菜单") {
				t.Error(what, target)
			}
		}
	}
	evs := cxRead(t, cxSample(t, `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"x","command":["pwsh","-Command","$ErrorActionPreference='Stop'; Set-Location 'D:\\shop'; powershell -enc `+act+`"],"status":"completed","exit_code":0}}}`))
	if len(evs) != 1 || !strings.HasPrefix(evs[0].title(), "Remove-Item old-menu.md") {
		t.Error(evs)
	}
}

// What every result ends with hides what the results say.
func TestSameEnds(t *testing.T) {
	var evs []Event
	for i := range 6 {
		evs = append(evs, Event{Kind: "run", Text: "bake", Out: fmt.Sprintf("batch %d\n%d loaves\nTip: the log is in run.log\n(end of output)", i, i)})
	}
	evs = append(evs, Event{Kind: "run", Text: "ls", Out: "oven"}, Event{Kind: "say", Text: "(end of output)"})
	sameEnds(evs)
	for i := range 6 {
		if want := fmt.Sprintf("batch %d\n%d loaves", i, i); evs[i].Out != want {
			t.Errorf("%q", evs[i].Out)
		}
	}
	few := []Event{{Kind: "run", Out: "a\nok"}, {Kind: "run", Out: "b\nok"}}
	if sameEnds(few); few[0].Out != "a\nok" || evs[6].Out != "oven" {
		t.Error(few, evs[6])
	}
}

// A model that copies a sentence puts its own kind of comma into it. They still said it.
func TestQuotesWithOtherMarks(t *testing.T) {
	evs := []Event{{Kind: "user", Text: "不要坚果，什么里面都不要！鱼也别放。"}}
	b, err := parseBrief(`{"want": "x", "bar": [{"must": "y", "quote": "不要坚果, 什么里面都不要!", "there": "no"}], "holds": [{"rule": "z", "quote": "鱼也别放."}, {"rule": "w", "quote": "鱼可以放"}]}`, evs)
	if err != nil || b.Bar[0].Quote == "" || len(b.Holds) != 1 || b.Holds[0].Rule != "z" {
		t.Error(b, err)
	}
}

// Hooks and the thinker read and write one file at the same moment. Nobody may take a file that is busy
// for an empty one.
func TestSharedState(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	change("claude", "busy", func(s *State) { s.Dir = "bakery" })
	var wg sync.WaitGroup
	var lost sync.Map
	for w := range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range 40 {
				if _, err := change("claude", "busy", func(s *State) { s.Seq++ }); err != nil {
					lost.Store(fmt.Sprint("write ", w, i, err), true)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := range 200 {
				if s := readState(statePath("claude", "busy")); s.Dir != "bakery" {
					lost.Store(fmt.Sprint("read ", w, i), true)
				}
			}
		}()
	}
	wg.Wait()
	lost.Range(func(k, _ any) bool { t.Error(k); return false })
	if s := readState(statePath("claude", "busy")); s.Seq != 160 {
		t.Error("changes went missing:", 160-s.Seq)
	}
}

// A session that looks after others found nothing missing and stopped. Then one of the others stops short, dies
// or goes silent. When it is woken the next time, that has to be in view, and "nothing missing" no longer holds.
func TestBelow(t *testing.T) {
	hour := func(n int) time.Time { return time.Now().Add(-time.Duration(n) * time.Hour) }
	broken := cxSample(t, `{"type":"session_meta"}`, `{"timestamp":"`+hour(1).UTC().Format(time.RFC3339)+`","type":"event_msg","payload":{"type":"task_complete","turn_id":"x","error":{"message":"Selected model is at capacity."}}}`)
	os.Chtimes(broken, hour(1), hour(1))
	for name, x := range map[string]struct {
		child func(*State)
		say   string
	}{
		"stopped short": {func(s *State) { s.Active, s.Ended = time.Now(), time.Now() }, "stopped just now; not there yet: No nuts anywhere"},
		"silent":        {func(s *State) { s.Active = hour(1) }, "no sign of it for 60 min"},
		"died":          {func(s *State) { s.Active, s.Record = hour(1), broken }, "ended with an error 60 min ago: Selected model is at capacity."},
		"at work":       {func(s *State) { s.Active = time.Now() }, ""},
		"waits":         {func(s *State) { s.Active, s.Ended, s.Waits = hour(1), hour(1), true }, ""},
	} {
		st := onCodex(t)
		st.reply.Store(dinnerBrief)
		st.letter("See to it that the wedding dinner gets done")
		st.write("menu.md")
		st.reply.Store(`{"leave": true}`)
		st.call("stop", Call{Text: "The kitchen is at it."})
		if !st.state().Done {
			t.Fatal(name, st.state())
		}
		change("claude", "s1", func(s *State) { s.Looked = hour(2) })
		b, _ := parseBrief(dinnerBrief, nil)
		change("codex", "kitchen", func(s *State) {
			s.Up, s.Brief, s.N = "/records/rollout-s1.jsonl", b, 1
			x.child(s)
		})
		st.calls.Store(0)
		st.reply.Store(dinnerBrief)
		st.timer()
		a := st.call("stop", Call{Text: "The kitchen is still at it."})
		if x.say == "" {
			if st.calls.Load() != 0 {
				t.Error(name, "nothing has happened, and everything is gone through again")
			}
			continue
		}
		if in := st.asked.Load().(string); a.Wake == "" || !strings.Contains(in, x.say) {
			_, in, _ = strings.Cut(in, "The sessions it launched")
			t.Errorf("%s: nobody notices: %q, seen: %s", name, a.Wake, head(in, 600))
		}
		st.reply.Store(`{"leave": true}`)
		st.call("stop", Call{Text: "I have written to it."})
		st.calls.Store(0)
		st.timer()
		if st.call("stop", Call{Text: "As I said."}); st.calls.Load() != 0 {
			t.Error(name, "the same thing is looked at over and over")
		}
	}
}

// A session learns from its own record who has launched it, and that one finds it by that.
func TestWhoLaunched(t *testing.T) {
	st := onCodex(t)
	home := t.TempDir()
	st.path = filepath.Join(home, "sessions", "2031", "04", "05", "rollout-2031-04-05T06-00-00-kitchen.jsonl")
	os.MkdirAll(filepath.Dir(st.path), 0o755)
	os.WriteFile(filepath.Join(filepath.Dir(st.path), "rollout-2031-04-05T05-00-00-head-chef.jsonl"), []byte("{}\n"), 0o600)
	os.WriteFile(st.path, []byte("{}\n"), 0o600)
	st.reply.Store(dinnerBrief)
	st.letter("Plan the wedding dinner: no nuts, in anything")
	st.write("menu.md")
	st.busy.Wait()
	if l, _ := (State{Host: "codex", ID: "head-chef"}).below(); len(l) != 1 || !strings.Contains(l[0], "A dinner for the wedding") || !strings.HasSuffix(l[0], "at work; not there yet: No nuts anywhere") {
		t.Error(l)
	}
	if l, _ := (State{Host: "codex", ID: "waiter"}).below(); len(l) != 0 {
		t.Error("somebody else's:", l)
	}
}
