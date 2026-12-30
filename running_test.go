package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// scripted is a call of the tool by which a session on Codex has commands run, and what came back of it.
func (st *stage) scripted(tool, id, script, out string) {
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "custom_tool_call", "name": tool, "call_id": id, "input": script}})
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "custom_tool_call_output", "call_id": id, "output": []any{cxObject{"type": "input_text", "text": "Script completed\nOutput:\n"}, cxObject{"type": "input_text", "text": out}}}})
}

// going is the host's row on the commands that are not over; without a state it has let go of them. The host writes that key first.
func (st *stage) going(state string, ids ...int) {
	var list []string
	for _, id := range ids {
		one := "null"
		if state != "" {
			one = fmt.Sprintf(`{"session_id":%d,"status":%q,"in_use":false}`, id, state)
		}
		list = append(list, fmt.Sprintf(`"%d":%s`, id, one))
	}
	f, _ := os.OpenFile(st.path, os.O_APPEND|os.O_WRONLY, 0o644)
	fmt.Fprintf(f, `{"timestamp":%q,"type":"world_state","payload":{"full":false,"state":{"command_sessions":{"sessions":{%s}}}}}`+"\n", now(), strings.Join(list, ","))
	f.Close()
}

func (st *stage) over(process int, cmd, out string, exit int) {
	status := "completed"
	if exit != 0 {
		status = "failed"
	}
	st.line(cxObject{"type": "event_msg", "timestamp": now(), "payload": cxObject{"type": "item_completed", "item": cxObject{"type": "CommandExecution", "id": fmt.Sprint("exec-", process), "process_id": fmt.Sprint(process), "command": cmd, "status": status, "exit_code": exit, "aggregated_output": out}}})
}

// The host writes a command down when it is over. One that went on for long was in no material until then: a look saw only the tries before it,
// which had failed, and told the user that nothing showed it had begun.
func TestCommandStillGoingIsSeen(t *testing.T) {
	for name, c := range map[string]struct{ script, out, cmd string }{
		"a bakery's oven":   {"await tools.exec_command({cmd: 'oven --hours 9'})", "door shut\nheating since six", "oven --hours 9"},
		"a film, exporting": {"await run(`export harbour.mov`)", "process 52, first frame written", "export harbour.mov"},
	} {
		t.Run(name, func(t *testing.T) {
			st := onCodex(t)
			st.types("Get it going and tell me")
			look := func() string {
				evs, _, err := st.h.read(st.path, 0)
				if err != nil {
					t.Fatal(err)
				}
				return section(Material{Events: evs}.atWork(nil), "What it did")
			}
			st.scripted("exec", "c1", c.script+" // first", "No such file")
			st.over(1, c.cmd, "No such file", 1)
			if in := look(); strings.Contains(in, notOver) || strings.Count(in, " run ") != 1 {
				t.Fatal("one that is over:", in)
			}
			st.scripted("exec", "c2", c.script, c.out)
			st.going("Running", 412)
			in := look()
			for _, want := range []string{notOver, c.script, strings.Split(c.out, "\n")[0], "No such file"} {
				if !strings.Contains(in, want) {
					t.Errorf("no %q: %s", want, in)
				}
			}
			if strings.Contains(in, "→ ok") {
				t.Error("nobody knows yet how it ends:", in)
			}
			st.scripted("wait", "c3", "", "still at it")
			st.going("Running", 412) // the host says so again, also after it has cut the memory down
			if in := look(); strings.Count(in, notOver) != 1 {
				t.Error("one command stands there more than once:", in)
			}
			st.going("Exited", 412)
			st.over(412, c.cmd, "all of it is there", 0)
			st.going("", 412)
			if in := look(); strings.Contains(in, notOver) || strings.Contains(in, c.script) || strings.Count(in, " run ") != 2 || !strings.Contains(in, "all of it is there") {
				t.Error("it is over, and that is not what one reads:", in)
			}
		})
	}
}

// Two that go on side by side end one after the other. And what a session does while they go is not mistaken for them.
func TestCommandsSideBySide(t *testing.T) {
	st := onCodex(t)
	st.types("Bake the bread and heat the shop")
	st.scripted("exec", "c1", "bake(); heat()", "both on")
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call", "name": "list_agents", "call_id": "l1", "arguments": "{}"}})
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "function_call_output", "call_id": "l1", "output": "nobody is here"}})
	st.going("Running", 7, 8)
	st.scripted("exec", "c2", "count the trays", "40")
	st.over(9, "count trays", "40", 0)
	st.going("Exited", 9) // over before the host has named it
	st.going("", 9, 10)
	st.over(7, "bake", "twelve loaves", 0)
	evs, _, err := st.h.read(st.path, 0)
	in := section(Material{Events: evs}.atWork(nil), "What it did")
	if err != nil || strings.Count(in, notOver) != 1 || strings.Count(in, "bake(); heat()") != 1 || strings.Count(in, "twelve loaves") != 1 || strings.Contains(in, "count the trays") || !strings.Contains(in, "both on") {
		t.Error(err, in)
	}
}

// What came back of the call before is not what this one has printed.
func TestCommandWithoutWord(t *testing.T) {
	st := onCodex(t)
	st.types("Print the posters")
	st.scripted("exec", "c1", "count the paper", "nine sheets")
	st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "custom_tool_call", "name": "exec", "call_id": "c2", "input": "print the posters"}})
	st.going("Running", 3)
	evs, _, err := st.h.read(st.path, 0)
	in := section(Material{Events: evs}.atWork(nil), "What it did")
	if err != nil || !strings.Contains(in, notOver+": print the posters") || strings.Contains(in, "nine sheets") {
		t.Error(err, in)
	}
}
