package main

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These are about what whoever looks gets to read, and when a look is due.

// rules is the row by which the host writes down the files that hold for a session.
func (st *stage) rules(file, kind, text string) {
	if st.h.wait != "" {
		// in the order in which the host writes it: rows are told apart by how they begin
		st.line(json.RawMessage(`{"timestamp":` + asJSON(now()) + `,"ordinal":7,"type":"world_state","payload":{"full":true,"state":{"tools":"` + strings.Repeat("x", 600) + `","agents_md":{"text":` + asJSON(text) + `}}}}`))
		return
	}
	st.line(cxObject{"type": "attachment", "uuid": "r" + now(), "timestamp": now(), "attachment": cxObject{"type": "instructions", "files": []any{cxObject{"path": file, "type": kind, "content": text}}}})
}

// given is what stands there as work given to the session.
func given(material string) string {
	var theirs []string
	for _, l := range strings.Split(section(material, "User words and assignments in this session"), "\n") {
		if !strings.HasPrefix(l, "  the session, ") { // what it said to them in between is not theirs
			theirs = append(theirs, l)
		}
	}
	return strings.Join(theirs, "\n")
}

const standing = "The user's standing rules"

// The files that hold for every session are their words too. Whoever looks reads all of each, however long, as it stands now, whether the
// session is at work or has stopped. What the host lets a session write for itself is none of them.
func TestStandingRulesAreReadWhole(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		long := "Find what brings a fault about before you mend it.\n" + strings.Repeat("Write short sentences. ", 900) + "\n\n# Manners\n\nAsk nothing that you can find out."
		st.rules(map[bool]string{true: `\home\X\RULES.md`, false: "/home/x/RULES.md"}[runtime.GOOS == "windows"], "User", "Work on Sundays too.")
		st.rules("/home/x/RULES.md", "User", long)
		if st.h.wait == "" {
			st.rules("/home/x/notes.md", "AutoMem", "I noted that they like tea.")
			st.line(cxObject{"type": "attachment", "timestamp": now(), "attachment": cxObject{"type": "queued_command", "files": []any{cxObject{"type": "User", "path": "/home/x/menu.md", "content": "There is tea."}}}})
		}
		st.worked("Tune the organ")
		st.works("pipes.txt")
		st.busy.Wait()
		atWork := st.asked.Load().(string)
		st.stop("It is in tune.")
		for look, in := range map[string]string{"at work": atWork, "at a stop": st.asked.Load().(string)} {
			if in = section(in, standing); strings.Contains(in, "/home/x") || !strings.Contains(in, strings.Replace(long, "# Manners", "### Manners", 1)) || strings.Contains(in, "Sundays") || strings.Contains(in, "tea") {
				t.Errorf("%s: %d characters of their rules: %s … %s", look, len([]rune(in)), head(in, 200), tail(in, 200))
			}
		}
	})
}

// What they ask of any work of theirs is asked of this one. The notes that others made of the project are not their words.
func TestSentBackByARuleOfTheirs(t *testing.T) {
	for name, x := range map[string]struct {
		quote string
		wakes bool
	}{
		"a rule":                       {"Find what brings a fault about before you mend it.", true},
		"what they said some days ago": {"The organ has to last until Easter", true},
		"what it said itself":          {"Next I listen to the pipes.", true},
		"nobody":                       {"Buy a new organ.", false},
	} {
		t.Run(name, func(t *testing.T) {
			onHosts(t, func(t *testing.T, st *stage) {
				if err := keepIn(hereFile(st.root), hereHead, []string{"The organ has to last until Easter."}, []Event{{Kind: "user", Text: "The organ has to last until Easter.", At: time.Now().Add(-90 * time.Hour)}}); err != nil {
					t.Fatal(err)
				}
				st.rules("/home/x/RULES.md", "User", "Find what brings a fault about before you mend it.")
				st.worked("The organ wheezes")
				st.reply.Store(openAre(cxObject{"what": "Nobody knows why it wheezes.", "quote": x.quote, "line": "The bellows are taped.", "next": "Listen to each pipe.", "outside": false}))
				if w := st.stop("The bellows are taped. Next I listen to the pipes.").Wake; (w != "") != x.wakes {
					t.Errorf("sent back with %q", w)
				}
			})
		})
	}
}

// A goal that they set in another session stands there in their own words, all of them and not the last alone. What they have said in
// this session as well is not there twice.
func TestWordsFromOtherSessions(t *testing.T) {
	st := onStage(t)
	var said []string
	for i := range 12 {
		said = append(said, fmt.Sprintf("Goal %02d: the harvest is in before the rain, and nobody works after dark", i))
	}
	for _, q := range append(said, "Mow the north field") {
		if err := keepIn(hereFile(st.root), hereHead, []string{q}, []Event{{Kind: "user", Text: q, At: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	st.worked("Mow the north field")
	st.said("I go by this: " + said[3])
	st.works("field.txt")
	st.busy.Wait()
	atWork := st.asked.Load().(string)
	st.stop("It is mown.")
	for look, in := range map[string]string{"at work": atWork, "at a stop": st.asked.Load().(string)} {
		here := section(in, "What the user said about this project in other sessions")
		for _, q := range said {
			if strings.Count(here, q) != 1 {
				t.Errorf("%s: %q is not there once: %s", look, q, here)
			}
		}
		if strings.Contains(here, "north field") || strings.Contains(given(in), "Goal") {
			t.Errorf("%s: this session and the others are mixed up: %s", look, here)
		}
	}
}

// due is one rule. Each row takes one thing away or adds it.
func TestWhenALookIsDue(t *testing.T) {
	at := time.Now()
	ago := func(m int) time.Time { return at.Add(-time.Duration(m) * time.Minute) }
	base := State{Word: ago(60), News: ago(60), Used: ago(1), Acted: ago(1), Ended: at, Asked: ago(5), Work: glance{ago(5), time.Minute}, Stop: glance{ago(5), time.Minute}}
	for name, x := range map[string]struct {
		change            func(*State)
		work, out, stands bool // at work, at a stop with helpers out, at a stop
	}{
		"it did a little since":       {func(s *State) {}, false, false, false},
		"it did much since":           {func(s *State) { s.Work.Worked, s.Stop.Worked = lookAfter, lookAfter }, true, true, true},
		"it only read, for long":      {func(s *State) { s.Work.Worked, s.Stop.Worked, s.Acted = lookAfter, lookAfter, ago(9) }, false, false, false},
		"they spoke":                  {func(s *State) { s.Word, s.News = ago(2), ago(2) }, false, false, true},
		"a letter came":               {func(s *State) { s.News = ago(2) }, false, false, true},
		"letters, again and again":    {func(s *State) { s.News, s.Heard = ago(2), ago(9) }, false, false, false},
		"letters, a while apart":      {func(s *State) { s.News, s.Heard = ago(2), ago(10) }, false, false, true},
		"a letter it was looked at":   {func(s *State) { s.News, s.Heard = ago(6), ago(10) }, false, false, false},
		"letters, and they spoke":     {func(s *State) { s.Word, s.News, s.Heard = ago(2), ago(2), ago(3) }, false, false, true},
		"letters, and it did much":    {func(s *State) { s.Work.Worked, s.Stop.Worked, s.News, s.Heard = lookAfter, lookAfter, ago(2), ago(3) }, true, true, true},
		"it was sent back":            {func(s *State) { s.Owes = true }, false, true, true},
		"sent back, and it only read": {func(s *State) { s.Owes, s.Acted = true, ago(9) }, false, true, true},
		"sent back, it did nothing":   {func(s *State) { s.Owes, s.Acted, s.Used = true, ago(9), ago(9) }, false, false, false},
		"sent back, asked about this": {func(s *State) { s.Owes, s.Asked = true, at }, false, false, false},
		"sent back, a letter came":    {func(s *State) { s.Owes, s.Acted, s.Used, s.News = true, ago(9), ago(9), ago(2) }, false, true, true},
		"a letter, and it only read":  {func(s *State) { s.Work.Worked, s.Stop.Worked, s.Acted, s.News = lookAfter, lookAfter, ago(9), ago(2) }, true, true, true},
		"they spoke since the asking": {func(s *State) { s.Ended, s.Asked, s.Word, s.News = ago(3), ago(2), ago(1), ago(1) }, false, false, true},
		"nobody gave it work":         {func(s *State) { s.Word, s.Owes, s.Work.Worked, s.Stop.Worked = time.Time{}, true, lookAfter, lookAfter }, false, false, false},
		"it has used no tool":         {func(s *State) { s.Used, s.News = time.Time{}, ago(2) }, false, false, false},
	} {
		s := base
		x.change(&s)
		if work, out, stands := s.due(false, false), s.due(true, true), s.due(true, false); work != x.work || out != x.out || stands != x.stands {
			t.Errorf("%s: at work %v, with helpers out %v, at a stop %v", name, work, out, stands)
		}
	}
}

// A session often stops right after an action. The look at work waits for the next one, and where a stop comes first, the look at that is
// the only one. A command that takes long is not waited for.
// It goes on while somebody looks at its work. Nobody has seen what it does then, whatever comes of the look.
func TestWorkDuringALookIsNew(t *testing.T) {
	for _, says := range []string{onItsWay, "I cannot say."} {
		st := onStage(t)
		st.course.Store(says)
		st.worked("Move the clinic")
		ask := st.h.ask
		st.h.ask = func(ctx context.Context, s State, a, b, c, d string) (string, error) {
			st.write("lease.md")
			change("claude", "s1", func(s *State) { s.Work.Worked = time.Minute })
			return ask(ctx, s, a, b, c, d)
		}
		st.works("sign.svg")
		if n := st.asks(); n != 1 {
			t.Errorf("%s: asked %d times", says, n)
		}
		if s := st.state(); s.Work.At.IsZero() || !s.Acted.After(s.Work.At) || s.Work.Worked < time.Minute {
			t.Errorf("%s: looked at %v, it did something at %v and worked for %v since", says, s.Work.At, s.Acted, s.Work.Worked)
		}
	}
}

func TestMaterialIsNamedAndBounded(t *testing.T) {
	yes, at := true, time.Now()
	var here []Event
	for i := range 300 {
		here = append(here, Event{Kind: "user", Text: fmt.Sprintf("Goal %03d: the harvest is in before the rain comes", i)})
	}
	if in := section(Material{Here: here}.atStop(""), "What the user said about this project in other sessions"); len([]rune(in)) > hereMax*5/4 || !strings.Contains(in, "Goal 299") {
		t.Errorf("%d characters from other sessions: … %s", len([]rune(in)), tail(in, 100))
	}
	letters := []Event{{Kind: "report", From: "s9", Note: "Bakery", Text: "The logo?"}, {Kind: "report", From: "s9", Note: "Bakery", Text: "The logo?"}, {Kind: "report", From: "s8", Note: "Florist", Out: brokeOff}}
	if in := strings.Join(mail(letters, "report", 5, 900, 100), "\n"); !strings.Contains(in, "Bakery (2 times): The logo?") || !strings.Contains(in, "Florist: "+brokeOff) {
		t.Errorf("letters: %s", in)
	}
	if got := (Event{Kind: "dispatch", Work: "card", Note: "Menus", OK: &yes}).title(); got != "nobody started on: Menus" {
		t.Errorf("a card that nobody clicked: %s", got)
	}
	if m := (State{Work: glance{At: at}}).material(nil, nil); !m.Looked.Equal(at) {
		t.Errorf("up to where somebody has seen it: %v, want %v", m.Looked, at)
	}
}

// What their word does to all that hangs on it, and what a letter does not.
func TestTheirWordStartsItOver(t *testing.T) {
	at := time.Now()
	ago := func(m int) time.Time { return at.Add(-time.Duration(m) * time.Minute) }
	s := State{Word: ago(60), News: ago(30), Owes: true, Work: glance{ago(40), 20 * time.Minute}, Stop: glance{ago(40), 20 * time.Minute}}
	s.takes(Event{At: ago(35), Kind: "peer", From: "s9", Text: "The hall is free."}) // read late
	if !s.News.Equal(ago(30)) || !s.Owes {
		t.Errorf("an old letter: %v, %v", s.News, s.Owes)
	}
	s.renew(ago(2))
	if !s.News.Equal(ago(2)) || s.Owes || s.Work.Worked > 3*time.Minute || s.Stop.Worked != 20*time.Minute {
		t.Errorf("their word: new since %v, sent back %v, at work %v and %v", s.News, s.Owes, s.Work.Worked, s.Stop.Worked)
	}
	var old State
	if old.parse([]byte(asJSON(cxObject{"Host": "claude", "ID": "s1", "Word": ago(5)}))); !old.News.Equal(old.Word) {
		t.Errorf("the state of a version without News: %v, and they spoke at %v", old.News, old.Word)
	}
}

// Both clocks go on with every action, or whoever goes on for hours without a word of theirs is looked at no more.
func TestBothClocksGoOn(t *testing.T) {
	onHosts(t, func(t *testing.T, st *stage) {
		st.types("Paint the fence")
		st.write("a.txt")
		change("claude", "s1", func(s *State) { s.Active, s.Word = s.Active.Add(-lookAfter/2), s.Word.Add(-time.Hour) })
		st.write("b.txt")
		if s := readState(statePath(st.h.name, "s1")); s.Work.Worked < lookAfter/2 || s.Stop.Worked < lookAfter/2 {
			t.Errorf("at work %v, since the last look at a stop %v", s.Work.Worked, s.Stop.Worked)
		}
	})
}

// shipped is what the program waits outside the tests, which do not.
var shipped = struct{ settles, goesOn time.Duration }{settles, goesOn}

// The spans are chosen, and each has a reason to be about what it is. People complained about circling after a median of 14 minutes, so
// a look comes before that; and one every few minutes costs more than it finds. A session often stops within seconds of an action, and
// one long command must not put the look off for as long as it takes.
func TestSpans(t *testing.T) {
	at := time.Now()
	for worked, want := range map[time.Duration]bool{7 * time.Minute: false, 13 * time.Minute: true} {
		s := State{Word: at.Add(-time.Hour), Used: at, Acted: at, Ended: at, Work: glance{Worked: worked}}
		if s.due(false, false) != want {
			t.Errorf("after %v of work somebody looks: %v", worked, !want)
		}
	}
	if shipped.settles < 10*time.Second || shipped.goesOn < 2*time.Minute || shipped.goesOn > lookAfter {
		t.Errorf("it waits %v for a session to go on, and %v at most", shipped.settles, shipped.goesOn)
	}
}

func TestLookAtWorkWaitsForAStop(t *testing.T) {
	defer func() { settles, goesOn = 0, 0 }()
	asked := func(st *stage) {
		for end := time.Now().Add(20 * time.Second); st.calls.Load() == 0 && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
	}
	for next, x := range map[string]struct {
		goesOn time.Duration
		do     func(*stage)
		looks  int
	}{
		"it goes on at once, stops": {time.Minute, func(st *stage) {
			st.write("todo.md")
			time.Sleep(1500 * time.Millisecond)
			st.stop("It has moved.")
		}, 1},
		"it stops":   {time.Minute, func(st *stage) { st.stop("It has moved.") }, 1},
		"it goes on": {time.Minute, func(st *stage) { st.write("todo.md") }, 1},
		"it goes on, stops": {time.Minute, func(st *stage) {
			st.write("todo.md")
			asked(st)
			st.busy.Wait()
			st.write("b.md")
			st.stop("It has moved.")
		}, 2},
		"a command takes long": {3 * time.Second, func(st *stage) {
			began := time.Now()
			if asked(st); time.Since(began) > 6*time.Second {
				st.t.Errorf("a long command, and somebody looks only after %v", time.Since(began))
			}
			if st.calls.Load() == 0 {
				st.t.Error("a long command, and nobody looks")
				st.call("interrupt", Call{}) // or it waits for ever
			}
		}, 1},
	} {
		settles, goesOn = 50*time.Millisecond, x.goesOn
		if next == "it goes on at once, stops" { // before it has settled
			settles = time.Minute
		}
		st := onStage(t)
		st.worked("Move the clinic")
		st.works("sign.svg")
		time.Sleep(200 * time.Millisecond)
		if n := st.calls.Load(); n != 0 {
			t.Errorf("%s: somebody looked before that", next)
		}
		x.do(st)
		began := time.Now()
		st.busy.Wait()
		if next == "it stops" && time.Since(began) > 20*time.Second {
			t.Error("the look is void, and it went on waiting")
		}
		if s := st.state(); next == "it goes on" && !s.Work.At.After(s.Acted) {
			t.Error("what it did while somebody waited was looked at, and counts as new")
		}
		if n := st.asks(); n != x.looks {
			t.Errorf("%s: asked %d times, want %d", next, n, x.looks)
		}
	}
}
