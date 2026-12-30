package main

import (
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
		wakes, kid  bool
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
		"a child, for the one that launched it": {said: "Cut the harbour scene", reply: "The scene is cut. Left for the main session: put the sound on it.",
			ask: asksFor("put the sound on it", "elsewhere", "", ""), kid: true},
		"a child, settled": {said: "Cut the harbour scene to two minutes", reply: "It is three minutes long. Do you want it shorter?",
			ask: asksFor("Do you want it shorter?", "session", "Cut the harbour scene to two minutes", "Cut it."), wakes: true, kid: true},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				if !c.kid {
					st.types(c.said)
				} else if os.WriteFile(st.path, nil, 0o600); st.h.wait != "" {
					st.line(cxObject{"type": "session_meta", "payload": cxObject{"id": "s1"}})
					st.letter("the-planner", c.said)
				} else {
					st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "peer", "from": "the-planner"}, "message": cxObject{"content": c.said}})
				}
				st.write("work.txt")
				st.reply.Store(asJSON(cxObject{"open": []any{}, "asks": []any{c.ask}}))
				w := st.stop(c.reply).Wake
				if (w != "") != c.wakes {
					t.Fatalf("%q", w)
				}
				if s := st.state(); s.child() != c.kid {
					t.Fatalf("not the sample it should be, given work by %q", s.Boss)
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
				if c.kid && strings.Contains(w, "user") {
					t.Error("the words of the session that launched it pass for the user's:", w)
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
