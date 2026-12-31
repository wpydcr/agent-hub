package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// asksFor is what the outsider makes of one thing that a reply asks for. By it that is all there is to say.
func asksFor(ask, whose, quote, next string) cxObject {
	return cxObject{"ask": ask, "whose": whose, "quote": quote, "next": next}
}

// A reply can hand somebody what they have settled already, or what another session is waiting for. It is sent back for that, and only
// where the reply really asks for it and they have really said so.
func TestAskedForWhatIsNotTheirs(t *testing.T) {
	for name, c := range map[string]struct {
		said, reply string
		ask         cxObject
		wakes       bool
	}{
		"a bakery, settled": {said: "Order the flour if it is under 20 a sack, and tell me when it comes", reply: "It is 18 a sack. Shall I order the flour?",
			ask: asksFor("Shall I order the flour?", "session", "Order the flour if it is under 20 a sack", "Pay for 40 sacks."), wakes: true},
		"a thesis, it can find out": {said: "Bring the footnotes in order", reply: "**Tell me** which edition chapter 2 quotes.",
			ask: asksFor("Tell me which edition chapter 2 quotes", "session", "", "Open the scan."), wakes: true},
		"a film, of another session": {said: "Cut the harbour scene", reply: "The scene is cut. Still waiting for you: choose the paint for the boat.",
			ask: asksFor("choose the paint for the boat", "elsewhere", "", ""), wakes: true},
		"they want to be asked first": {said: "Write to the landlord, but ask me first before you send it", reply: "The letter is written. May I send it?",
			ask: asksFor("May I send it?", "theirs", "", "")},
		"it asks for no such thing": {said: "Order the flour", reply: "The flour is ordered.",
			ask: asksFor("Shall I order the flour?", "session", "Order the flour", "Order it.")},
		"another one asks for no such thing": {said: "Cut the harbour scene", reply: "The scene is cut.",
			ask: asksFor("choose the paint for the boat", "elsewhere", "", "")},
		"they never said so": {said: "Look up what flour costs", reply: "It is 18 a sack. Shall I order the flour?",
			ask: asksFor("Shall I order the flour?", "session", "Order the flour if it is under 20 a sack", "Order it.")},
		"the session says so, not they": {said: "Look up what flour costs", reply: "It is 18 a sack. Shall I order the flour?",
			ask: asksFor("Shall I order the flour?", "session", "It is 18 a sack", "Order it.")},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				st.types(c.said)
				st.write("work.txt")
				st.reply.Store(asJSON(cxObject{"open": []any{}, "asks": []any{c.ask}}))
				w := st.stop(c.reply).Wake
				if (w != "") != c.wakes {
					t.Fatalf("%q", w)
				}
				if n := st.asks(); n != 1 {
					t.Errorf("%d calls for one stop", n)
				}
				if !c.wakes {
					return
				}
				next, _ := c.ask["next"].(string)
				if !strings.Contains(w, "“"+c.ask["ask"].(string)+"”") || !strings.Contains(w, c.ask["quote"].(string)) || next != "" && strings.Contains(w, next) || !strings.Contains(w, "Stay within the original permissions.") {
					t.Error(w)
				}
				if other := c.ask["whose"] == "elsewhere"; strings.Contains(w, "not part of this job") != other || strings.Contains(w, "do now") == other {
					t.Error("what is of another session is taken up, or its own is dropped:", w)
				}
				if a := st.stop(c.reply); a.Wake != "" {
					t.Error("sent back twice for one word of theirs:", a.Wake)
				}
				b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
				if !strings.Contains(string(b), "sent back for the reply asks") {
					t.Errorf("the log does not tell that it was for what the reply asks: %s", b)
				}
			})
		})
	}
}

// The reply of a child goes to the session that launched it, and whether it may ask that one for something is for that one to say. So what
// it asks for is not even a question at its stop, while what is missing still is. A session that they opened gets the question whole.
func TestChildMayAskWhoeverLaunchedIt(t *testing.T) {
	for _, c := range []struct{ said, reply, missing string }{
		{"Cut the harbour scene to two minutes", "It is three minutes long. Do you want it shorter? Left for you: the sound.", "The scene is too long."},
		{"Bring the footnotes in order", "Chapter 2 is still open. Which edition does it quote?", "Chapter 2 is not in order."},
	} {
		for _, kid := range []bool{true, false} {
			t.Run(fmt.Sprint(c.said, ", child: ", kid), func(t *testing.T) {
				onHosts(t, func(t *testing.T, st *stage) {
					if !kid {
						st.types(c.said)
					} else if os.WriteFile(st.path, nil, 0o600); st.h.wait != "" {
						st.line(cxObject{"type": "session_meta", "payload": cxObject{"id": "s1"}})
						st.letter("the-planner", c.said)
					} else {
						st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "peer", "from": "the-planner"}, "message": cxObject{"content": c.said}})
					}
					st.write("work.txt")
					line, _, _ := strings.Cut(c.reply, ".")
					st.reply.Store(asJSON(cxObject{"open": []any{open(c.said, line, "Go on with it.")}}))
					w := st.stop(c.reply).Wake
					if s := st.state(); s.child() != kid {
						t.Fatalf("not the sample it should be, given work by %q", s.Boss)
					}
					if !strings.Contains(w, "Go on with it.") {
						t.Errorf("what is missing no longer counts: %q", w)
					}
					if kid && strings.Contains(w, "user") {
						t.Error("the words of the session that launched it pass for the user's:", w)
					}
					asked := st.asked.Load().(string)
					if whole := strings.HasPrefix(asked, stopPrompt); whole == kid {
						t.Errorf("the question is whole: %t", whole)
					}
					if kid && (strings.Contains(asked, "asks\"") || !strings.Contains(asked, c.reply)) {
						t.Errorf("a child is asked what its reply asks for:\n%s", asked)
					}
				})
			})
		}
	}
	// Only that paragraph and its place in the answer are gone, and nothing else speaks of them.
	para := stopPrompt[strings.Index(stopPrompt, "\"asks\": "):strings.Index(stopPrompt, "Answer with one JSON")]
	form := stopPrompt[strings.LastIndex(stopPrompt, ",\"asks\""):strings.LastIndex(stopPrompt, "}")]
	if want := strings.Replace(strings.Replace(stopPrompt, para, "", 1), form, "", 1); stopQuestion(true) != want || stopQuestion(false) != stopPrompt || strings.Contains(want, "asks") {
		t.Errorf("%s", stopQuestion(true))
	}
}

// What is missing and what the reply asks for are often one thing. Then it is said once, in words that order nothing: whether they still
// have to be asked is not for the outsider to say, and the step may publish or pay.
func TestAskedForWhatIsMissing(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Print the posters and hang them up by Friday")
		st.write("poster.txt")
		gap, sure := open("Print the posters", "The posters are not printed.", "Pay the printer 300."), open("hang them up", "Nothing hangs yet.", "Rent a ladder.")
		gap["outside"] = true
		say := func(asks ...any) string {
			st.reply.Store(asJSON(cxObject{"open": []any{gap, sure}, "asks": asks}))
			return st.stop("The poster is drawn. Shall I have it printed? The choir is waiting for your song list.").Wake
		}
		w := say(asksFor("Shall I have it printed?", "session", "Print the posters", "Pay the printer 300."), asksFor("The choir is waiting for your song list", "elsewhere", "", ""))
		for _, once := range []string{"Print the posters”", "The posters are not printed.", "Nothing hangs yet.", "Shall I have it printed?", "your song list", "Stay within"} {
			if strings.Count(w, once) != 1 {
				t.Errorf("%q stands there %d times: %s", once, strings.Count(w, once), w)
			}
		}
		for _, no := range []string{"Pay the printer", "Rent a ladder", "ask the user first"} {
			if strings.Contains(w, no) {
				t.Errorf("%q: %s", no, w)
			}
		}
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(liveDir()), "log.txt"))
		if !strings.Contains(string(b), "sent back for The posters are not printed. Nothing hangs yet. Also, the reply asks ") {
			t.Errorf("the log does not keep the two apart: %s", b)
		}
		st.types("And the posters?")
		st.write("poster.txt")
		if w := say(asksFor("The choir is waiting for your song list", "elsewhere", "", "")); !strings.Contains(w, "ask the user first: Pay the printer 300.") || !strings.Contains(w, "Nothing hangs yet. Rent a ladder.") {
			t.Error("something of another session changes what is said about its own work:", w)
		}
	})
}

// However much there is to say, what it may do stands at the end of it.
func TestPermissionsAreNotCutOff(t *testing.T) {
	st := onStage(t)
	st.inApp(true)
	st.types("Move the clinic")
	st.write("first.txt")
	long, reply := strings.Repeat("The lease has to be signed by the owner. ", 400), strings.Repeat("Will you sign the lease for the new house? ", 20)
	var gaps, asks []any
	for range 9 {
		gaps, asks = append(gaps, open("Move the clinic", long, long)), append(asks, asksFor(reply, "session", "Move the clinic", long), asksFor(reply, "elsewhere", "", ""))
	}
	st.reply.Store(asJSON(cxObject{"open": gaps, "asks": asks}))
	if w := st.stop(reply).Wake; len([]rune(w)) > tellMax || !strings.Contains(w, "needs no yes") || !strings.HasSuffix(w, "repeat the previous reply.") {
		t.Errorf("%d characters: %s", len([]rune(w)), w)
	}
	time.Sleep(2 * time.Millisecond)
	st.worked("Move the clinic")
	for _, g := range gaps {
		g.(cxObject)["rounds"] = long
	}
	st.reply.Store(asJSON(cxObject{"open": gaps, "asks": asks}))
	if w := st.stop(reply).Wake; len([]rune(w)) > tellMax || !strings.Contains(w, handedOver) || !strings.Contains(w, "something is missing.\nStay within") || !strings.HasSuffix(w, "repeat the previous reply.") {
		t.Errorf("with a part to hand over, %d characters: %s", len([]rune(w)), w)
	}
}
