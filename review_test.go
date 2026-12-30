package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// at a stop: somebody has given it work, it has done something, and the outsider is about to look.
func (st *stage) worked(job string) {
	st.types(job)
	st.write("result.md")
	st.busy.Wait()
}

func (st *stage) said(text string) {
	if st.h.wait != "" {
		st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "message", "role": "assistant", "content": []any{cxObject{"type": "output_text", "text": text}}}})
		return
	}
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "text", "text": text}}}})
}

// The host hands over the reply before it stands in the record. No earlier one takes its place, not even when there is none.
func TestStopUsesThisReply(t *testing.T) {
	for _, reply := range []string{"Here is the first entry.", ""} {
		onHosts(t, func(t *testing.T, st *stage) {
			st.worked("Write two captions")
			st.said("Previous captions attached.")
			st.reply.Store(lacks("Write two captions", "The second caption", "Write the missing caption."))
			a := st.call("stop", Call{Text: reply})
			if !strings.Contains(a.Wake, "missing caption") || !strings.Contains(a.Wake, "“Write two captions”") {
				t.Errorf("it is not told what is missing and who asked for it: %+v", a)
			}
			if got := section(st.asked.Load().(string), "The last reply"); got != "The last reply" && strings.TrimSpace(strings.TrimPrefix(got, "The last reply")) != firstOf(reply, "(it stopped without a word)") {
				t.Errorf("the reply that was looked at: %q", got)
			}
		})
	}
}

// The host can send a reply before it appears in the transcript. A secret from the record is covered in it all the same, and the reply
// is written down nowhere in the state.
func TestRepeatedSecretInHook(t *testing.T) {
	for _, job := range []string{"Publish the menu.", "Send the rental application."} {
		onHosts(t, func(t *testing.T, st *stage) {
			st.worked(job + " Password: basil99")
			var saved, sent string
			st.h.ask = func(_ context.Context, s State, _, _, _, input string) (string, error) {
				b, err := os.ReadFile(statePath(s.Host, s.ID))
				if err != nil {
					t.Error(err)
				}
				saved, sent = string(b), input
				return letGo, nil
			}
			st.call("stop", Call{Text: "I tried basil99 for order A3941."})
			if strings.Contains(saved+sent, "basil99") || !strings.Contains(sent, "I tried") || !strings.Contains(sent, "order A3941") || strings.Contains(saved, "I tried") {
				t.Errorf("%s: written down %q, sent %q", job, saved, sent)
			}
		})
	}
}

// What a helper, another session, the project's map or the session itself says is seen, and nobody is sent back for it. Only the user and
// the session that launched this one give it work.
func TestStopTakesOrdersFromNobodyElse(t *testing.T) {
	const report, note, letter, reply = "Book a larger hall", "Post it to the club", "Print it on yellow paper", "I could add a map"
	for quote, wakes := range map[string]bool{"Seat the guests": true, "Count the chairs": true, report: false, note: false, letter: false, reply: false, "Seat all the guests": false, "": false} {
		st := onCodex(t)
		edit(t, st.root, "user", Op{Do: "add", ID: "p", Name: "Seating plan"}, Op{Do: "note", ID: "p", Text: note})
		st.letter("the-planner", "Count the chairs")
		st.worked("Seat the guests")
		st.sent("planner", time.Minute)
		st.line(cxObject{"type": "response_item", "timestamp": now(), "payload": cxObject{"type": "agent_message", "author": "/root/planner", "content": []any{cxObject{"type": "input_text", "text": report}}}})
		st.letter("the-printer", letter)
		st.reply.Store(lacks(quote, "A result", "Bring it about."))
		a := st.call("stop", Call{Text: reply})
		if got := st.asked.Load().(string); !strings.Contains(got, report) || !strings.Contains(got, note) || !strings.Contains(got, reply) {
			t.Errorf("%q: the outsider does not see all of it: %s", quote, got)
		}
		if (a.Wake != "") != wakes {
			t.Errorf("%q: %+v", quote, a)
		}
	}
}

// Whatever happens while somebody looks at a stop, the session has moved on, or is let go when nobody answers in time. What was found
// then is told to nobody, also not later.
func TestStopVerdictCannotOutliveItsTurn(t *testing.T) {
	for why, during := range map[string]func(*stage, context.Context){
		"nothing":      func(*stage, context.Context) {},
		"interrupted":  func(st *stage, _ context.Context) { st.call("interrupt", Call{}) },
		"superseded":   func(st *stage, _ context.Context) { st.write("chart") },
		"they spoke":   func(st *stage, _ context.Context) { st.types("What time does the hall close?") },
		"switched off": func(*stage, context.Context) { os.WriteFile(offFile(), nil, 0o600) },
		"put away": func(st *stage, _ context.Context) {
			change("claude", "s1", func(s *State) { s.Model = "gone" })
		},
		"timeout": func(_ *stage, ctx context.Context) { <-ctx.Done() },
	} {
		t.Run(why, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.worked("Deliver a seating chart")
				st.h.stop = 300 * time.Millisecond
				st.h.leaves = func(string) func() bool { return func() bool { return st.state().Model == "gone" } }
				st.h.ask = func(ctx context.Context, _ State, _, _, _, _ string) (string, error) {
					st.calls.Add(1)
					during(st, ctx)
					return lacks("Deliver a seating chart", "The seating chart", "Attach the chart."), ctx.Err()
				}
				began := time.Now()
				a := st.call("stop", Call{Text: "Later."})
				if (a.Wake != "") != (why == "nothing") || st.calls.Load() != 1 || time.Since(began) > 2*time.Second {
					t.Fatalf("after %v, %d looks: %+v", time.Since(began), st.calls.Load(), a)
				}
				if a := st.write("labels"); strings.Contains(a.Tell+a.Show, "chart") {
					t.Errorf("a late verdict reached the next action: %+v", a)
				}
			})
		})
	}
}

// The same for a look at the work, when nobody is at that any more. One that waits for a helper is. It once lost look after look that way.
func TestLateLookIsDropped(t *testing.T) {
	for why, during := range map[string]func(*stage){
		"nothing":     func(*stage) {},
		"interrupted": func(st *stage) { st.call("interrupt", Call{}) },
		"it stopped":  func(st *stage) { st.call("stop", Call{Text: "Done."}) },
		"it waits for a helper": func(st *stage) {
			st.call("stop", Call{Text: "The landlord is being asked.", Running: []Job{{What: "ask the landlord", File: "h1"}}})
		},
		"they spoke": func(st *stage) { st.types("Only the lease, please"); st.write("lease.md") },
	} {
		t.Run(why, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.worked("Move the clinic")
				st.h.ask = func(context.Context, State, string, string, string, string) (string, error) {
					during(st)
					return lostSight, nil
				}
				st.works("sign.svg")
				st.busy.Wait()
				if a := st.write("todo.md"); strings.Contains(a.Tell, "The lease is still not signed.") != (why == "nothing" || why == "it waits for a helper") {
					t.Errorf("%+v", a)
				}
				if s := st.state(); why == "it stopped" && s.Looks != 0 {
					t.Error("it told nobody anything, and the next look comes later for it")
				}
			})
		})
	}
}

// A look that was called off because they stopped the session is no failure. They were told that nobody answered in time.
func TestLookCalledOffIsNoFailure(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.worked("Move the clinic")
		asked := make(chan struct{})
		st.h.ask = func(ctx context.Context, _ State, _, _, _, _ string) (string, error) {
			close(asked)
			<-ctx.Done()
			return "", ctx.Err()
		}
		st.works("sign.svg")
		<-asked
		st.call("interrupt", Call{})
		st.busy.Wait()
		if s := st.state(); s.Fails != 0 || s.Why != "" {
			t.Errorf("%d failures, %q", s.Fails, s.Why)
		}
	})
}

// They have pressed stop. Whatever is missing, nobody looks, nothing gets it going again, and nobody nags them.
func TestTheyPressedStop(t *testing.T) {
	for _, pressed := range []bool{true, false} {
		onHosts(t, func(t *testing.T, st *stage) {
			st.reply.Store(lacks("The dinner: no nuts, in anything", "A menu", "Write it."))
			st.worked("The dinner: no nuts, in anything")
			if pressed {
				st.call("interrupt", Call{})
			}
			b := st.works("menu.md")
			st.busy.Wait()
			a := st.call("stop", Call{Text: "Two dishes are written down."})
			if looks := st.calls.Load(); pressed != (looks == 0) || pressed != (a.Wake == "") || pressed && a.Show+b.Show+b.Tell != "" {
				t.Errorf("stopped by them %v: looked at %d times, %+v %+v", pressed, looks, b, a)
			}
		})
	}
}

// One session works while many hooks run at once. All that they write down stays, and one of them sets off the look.
func TestManyHooksAtOnce(t *testing.T) {
	st := onStage(t)
	st.worked("Move the clinic")
	change("claude", "s1", func(s *State) { s.Busy = 2 * lookMost })
	st.delay = 300 * time.Millisecond
	done := make(chan bool)
	for i := range 20 {
		go func() {
			defer func() { done <- true }()
			if i%2 == 0 {
				st.call("helper", Call{Agent: string(rune('a' + i))})
			} else {
				st.write("todo.md")
			}
		}()
	}
	for range 20 {
		<-done
	}
	st.busy.Wait()
	if s := st.state(); st.calls.Load() != 1 || len(s.Told) != 10 || len(s.Said) == 0 {
		t.Errorf("%d looks, %d of 10 helpers, their words: %v", st.calls.Load(), len(s.Told), s.Said)
	}
}
