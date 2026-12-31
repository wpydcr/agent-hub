package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// names is a look at the work by which a part of it goes to somebody else, or nothing does.
func names(what, who string) string {
	share := []any{}
	if what != "" {
		share = append(share, cxObject{"result": what, "good": "it holds for a week", "who": who, "can_start": true})
	}
	return asJSON(cxObject{"job": "The job", "in_hand": []any{cxObject{"what": "The job", "course": "on its way"}}, "share": share})
}

// inApp is a session in the desktop app, which has a tool that opens one, or in a terminal. It gives the name of that tool.
func (st *stage) inApp(app bool) (tool string) {
	if st.h.wait != "" {
		who := "codex_exec"
		if app {
			who = "Codex Desktop"
		}
		os.WriteFile(st.path, []byte(asJSON(cxObject{"type": "session_meta", "payload": cxObject{"id": "s1", "originator": who}})+"\n"), 0o600)
		tool = "create_thread"
	} else {
		who := "cli"
		if app {
			who = "claude-desktop"
		}
		os.WriteFile(st.path, []byte(asJSON(cxObject{"type": "system", "timestamp": now(), "entrypoint": who})+"\n"), 0o600)
		tool = "start_session"
	}
	if got := st.h.opens(st.path); (got == tool) != app {
		st.t.Fatalf("not the sample it should be: %q opens a session", got)
	}
	return tool
}

// looks lets somebody look at its work, and gives what it reads of that at its next action.
func (st *stage) looks(says string) string {
	st.course.Store(says)
	st.works("work.txt")
	st.busy.Wait()
	return st.write("work.txt").Tell
}

const handedOver = "Do not make its next round yourself"

// rounds is a gap that no single step closes, with the part of the job that it is about.
func rounds(quote, what, next, direction string) cxObject {
	g := open(quote, what, next)
	g["rounds"] = direction
	return g
}

func openAre(gaps ...any) string { return asJSON(cxObject{"open": gaps}) }

// A part that goes round after round is not done when the next step is: told that step, the session did it itself, time after time, though
// it had been told to hand the part over. So whoever finds the gap says which kind it is, and of such a part it reads no step. The look at
// the work has nothing to do with it: it may have named nobody, or something else.
func TestDirectionIsHandedOver(t *testing.T) {
	for name, c := range map[string]struct{ said, direction, gap, next, small string }{
		"a bakery": {"The sourdough must not collapse any more", "Find out why the sourdough collapses", "It still collapses after an hour.", "Bake it with less water.", "Write the price on the board."},
		"a survey": {"Find out why the totals differ", "找出多出来的住户从哪里来。", "1,200 homes are not explained.", "Compare the street lists.", "Put the source under the chart."},
		"a film":   {"Get the voices to match the lips", "Find out why the voices drift", "Scene 7 still drifts.", "Export it at 48 kHz.", "Make the credits from the list of names."},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				tool := st.inApp(true)
				st.types(c.said)
				st.write("work.txt")
				st.busy.Wait()
				st.looks(names("Repair the roof", "own session"))
				part := strings.TrimRight(c.direction, "。")
				before := st.asks()
				st.reply.Store(openAre(rounds(c.said, c.gap, c.next, c.direction), open(c.said, "There is a small thing.", c.small)))
				w := st.stop("Another round is done.").Wake
				if n := st.asks() - before; n != 1 {
					t.Errorf("%d calls for one stop", n)
				}
				for _, want := range []string{part, handedOver, "`" + tool + "`", "back to the one that has been at it", "what was tried", "round after round", "offer it to the user if you may not", "- There is a small thing. " + c.small} {
					if strings.Count(w, want) != 1 {
						t.Errorf("%q does not stand there once: %s", want, w)
					}
				}
				if strings.Contains(w, c.next) || strings.Contains(w, "roof") {
					t.Error("it is told the next step, and does that itself, or it is told of something else:", w)
				}
				if !strings.HasSuffix(w, "Stay within the original permissions. Do not answer this hook or repeat the previous reply.") {
					t.Error("what it may do does not stand at the end:", w)
				}
			})
		})
	}
}

// Everywhere else it is told the next step, as before, also when the look at the work has named a part for somebody else.
func TestNoDirectionNoHandingOver(t *testing.T) {
	const said, part = "The sourdough must not collapse any more", "Find out why the sourdough collapses"
	one := rounds(said, "It still collapses.", "Bake it with less water.", part)
	settles := open(said, "It still collapses.", "Bake it with less water.")
	blank := rounds(said, "It still collapses.", "Bake it with less water.", " ")
	public := rounds(said, "It still collapses.", "Bake it with less water.", part)
	public["outside"] = true
	for name, c := range map[string]struct {
		app, kid bool
		gap      cxObject
		has      string
	}{
		"a step settles it":       {app: true, gap: settles, has: "It still collapses. Bake it with less water."},
		"nothing is named":        {app: true, gap: blank, has: "It still collapses. Bake it with less water."},
		"others would see it":     {app: true, gap: public, has: "ask the user first: Bake it with less water."},
		"in a terminal":           {gap: one, has: "It still collapses. Bake it with less water."},
		"launched by another one": {app: true, kid: true, gap: one, has: "It still collapses. Bake it with less water."},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.inApp(c.app)
				if !c.kid {
					st.types(said)
				} else if st.h.wait != "" {
					st.letter("the-planner", said)
				} else {
					st.line(cxObject{"type": "user", "timestamp": now(), "entrypoint": "claude-desktop", "origin": cxObject{"kind": "peer", "from": "the-planner"}, "message": cxObject{"content": said}})
				}
				st.write("work.txt")
				st.busy.Wait()
				look := names(part, "own session")
				if told := st.looks(look); c.app && c.kid == strings.Contains(told, "child session") {
					t.Error("who may open one is mixed up:", told)
				}
				if s := st.state(); s.child() != c.kid {
					t.Fatalf("not the sample it should be, given work by %q", s.Boss)
				}
				st.reply.Store(openAre(c.gap))
				if w := st.stop("Another round is done.").Wake; !strings.Contains(w, c.has) || strings.Contains(w, handedOver) || strings.Contains(w, part) {
					t.Error(w)
				}
			})
		})
	}
}

// Said again beside every other action, it was passed over nine times. Once is enough, the stop says it too. Work for helpers is another
// matter, and a new word of theirs begins it all again.
func TestDirectionIsToldOnce(t *testing.T) {
	const part = "Find out why the sourdough collapses"
	both := asJSON(cxObject{"job": "Bread", "in_hand": []any{cxObject{"what": "Bread", "course": "on its way"}}, "share": []any{
		cxObject{"result": part, "who": "own session", "can_start": true}, cxObject{"result": "Weigh the ten loaves", "who": "helper", "can_start": true}}})
	onHosts(t, func(t *testing.T, st *stage) {
		st.inApp(true)
		st.worked("The sourdough must not collapse any more")
		if told := st.looks(names(part, "own session")); strings.Count(told, part) != 1 {
			t.Fatal("not told at all:", told)
		}
		if told := st.looks(names("Why the sourdough collapses, and what to do", "own session")); told != "" {
			t.Error("told again in other words:", told)
		}
		if log := logged(); !strings.Contains(log, "not told, as it has heard of one for a session of its own since they last spoke: Why the sourdough collapses, and what to do") {
			t.Errorf("nobody can see that it was found and held back:\n%s", log)
		}
		if told := st.looks(both); strings.Contains(told, "sourdough") || !strings.Contains(told, "- subagent: Weigh the ten loaves") || !strings.Contains(told, "no chat history") {
			t.Error("the helper's task goes with it, or it is told again:", told)
		}
		if in := section(st.asked.Load().(string), "What it was told before that others could do"); strings.Count(in, "own session: ") != 1 {
			t.Errorf("whoever looks is told that it heard this more often than it did: %q", in)
		}
		time.Sleep(2 * time.Millisecond)
		st.types("And the crust is too dark")
		st.write("work.txt")
		if told := st.looks(names(part, "own session")); strings.Count(told, part) != 1 {
			t.Error("they have spoken, and it is not told:", told)
		}
	})
	// What the next look replaces before any action, it has never read.
	c := Course{Share: []Piece{{Result: part, Who: "own session", Start: true}}}
	h := host{opens: func(string) string { return "open_child" }}
	for unread, want := range map[string]bool{"": false, "child session: " + part: true} {
		if text := c.advice(h, State{Offered: true, Advice: unread}); strings.Contains(text, part) != want {
			t.Errorf("before it: %q, now: %q", unread, text)
		}
	}
}

// A reply can also ask them for what is not theirs to give, or a step is theirs to allow. What it reads of both does not order one thing
// and its opposite.
func TestDirectionBesideOtherWords(t *testing.T) {
	const said, part, small = "The sourdough must not collapse any more. Put the recipe on our page when it is right", "Find out why the sourdough collapses", "Write the price on the board."
	const reply = "It still collapses. Shall I try once more? The choir is waiting for your song list."
	settled, other := asksFor("Shall I try once more?", "session", "The sourdough must not collapse any more", "Bake again."), asksFor("The choir is waiting for your song list", "elsewhere", "", "")
	gap, step := rounds("The sourdough must not collapse any more", "It still collapses.", "Bake it with less water.", part), open("The sourdough must not collapse any more", "The price is missing.", small)
	public := open("Put the recipe on our page when it is right", "The page has no recipe.", "Publish it.")
	public["outside"] = true
	for name, c := range map[string]struct {
		gaps, asks []any
		hands      bool
		has        []string
	}{
		"settled long ago":        {[]any{gap}, []any{settled}, true, []string{"what needs no yes goes ahead", "Leave the rest as asked."}},
		"settled, a small gap":    {[]any{step}, []any{settled}, false, []string{"what needs no yes, do now"}},
		"settled, no gap":         {[]any{}, []any{settled}, false, []string{"what needs no yes, do now"}},
		"of another session":      {[]any{gap}, []any{other}, true, []string{"do not do it yourself."}},
		"only of another session": {[]any{}, []any{other}, false, []string{"do not do it yourself."}},
		"a step that is for them": {[]any{gap, public, step}, []any{}, true, []string{"ask the user first: Publish it.", "missing. " + small}},
		"all of it":               {[]any{gap, public, step}, []any{settled, other}, true, []string{"what needs no yes goes ahead", "do not do it yourself."}},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.inApp(true)
				st.worked(said)
				st.reply.Store(asJSON(cxObject{"open": c.gaps, "asks": c.asks}))
				w := st.stop(reply).Wake
				if w == "" || strings.Contains(w, handedOver) != c.hands {
					t.Fatalf("handed over: %t, %s", !c.hands, w)
				}
				for _, want := range c.has {
					if strings.Count(w, want) != 1 {
						t.Errorf("%q does not stand there once: %s", want, w)
					}
				}
				for _, no := range []string{"do now", "Bake"} {
					if c.hands && strings.Contains(w, no) {
						t.Errorf("%q goes against the rest: %s", no, w)
					}
				}
			})
		})
	}
}
