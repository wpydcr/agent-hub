package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

// What the user has said about a project outlasts the session they said it in. Their words are kept for each project by itself, in
// the user's own folder and not in the project's: that one may be public, and people do share the map.

const hereHead = "What you said about this project, for every session on it. " + wordsNote

// All arbitrary.
const (
	hereMax  = 6000 // characters of them that the outsider reads
	oldMax   = 40   // questions, at most, that have a session from before in them
	oldWords = 12000
	oldSteps = 3000
	oldTime  = 30 * time.Second // for looking through records in which they said nothing; the next time goes on from there
)

// hereFile is where they are kept. The sum tells apart those whose folders have the same name.
func hereFile(root string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '-'
	}, head(filepath.Base(root), 40))
	return filepath.Join(filepath.Dir(liveDir()), "words", fmt.Sprintf("%s-%.6x.md", safe, sha256.Sum256([]byte(pathKey(root)))))
}

// saidHere is what they have said about a project, the oldest first, with the day in Note. It has no time by which it could count
// as said in the session at hand: that would change the goal there.
func saidHere(root string) (evs []Event) {
	if !canHost(root) {
		return nil
	}
	for _, l := range keptIn(hereFile(root), hereHead) {
		e := Event{Kind: "user", Text: l}
		if m := dated.FindStringSubmatch(l); m != nil {
			e.Note, e.Text = m[1], l[len(m[0]):]
		}
		evs = append(evs, e)
	}
	slices.SortStableFunc(evs, func(a, b Event) int { return strings.Compare(a.Note, b.Note) })
	return evs
}

var scratch = os.TempDir

// only leaves what was said and done about one project. In a session that has changed files of another one too, those are the
// stretches in which it changed files of this one and none elsewhere: no project gets to read what was said about the next.
func only(evs []Event, root string) (list []Event) {
	const here, elsewhere = 1, 2
	own := []string{scratch(), claudeHome(), codexHome()} // what a session writes there it writes for itself
	in := func(file, dir string) bool {
		return strings.HasPrefix(pathKey(file), pathKey(dir)+string(filepath.Separator))
	}
	places := func(evs []Event) (at int) {
		for _, e := range evs {
			if e.Kind == "edit" && filepath.IsAbs(e.Text) {
				switch r := projectRoot(filepath.Dir(e.Text)); { // most folders carry no mark of a project, and then it is ""
				case samePath(r, root), r == "" && in(e.Text, root):
					at |= here
				case r != "" || !slices.ContainsFunc(own, func(dir string) bool { return in(e.Text, dir) }):
					at |= elsewhere
				}
			}
		}
		return at
	}
	if places(evs)&elsewhere == 0 {
		return evs
	}
	for from := 0; from < len(evs); {
		to := from + 1
		for to < len(evs) && !evs[to].human() {
			to++
		}
		if places(evs[from:to]) == here {
			list = append(list, evs[from:to]...)
		}
		from = to
	}
	return list
}

// opening tells where a session was opened and when, by the first row that says so, and whether a person can have typed in it. What a
// script or another program types looks like the user's words in the record.
func opening(path string) (dir string, at time.Time, typed bool) {
	for line := range cxLines(path, 1<<22) { // arbitrary
		var r struct {
			Cwd, Entrypoint string
			Timestamp       time.Time
			Payload         struct {
				Cwd    string
				Source json.RawMessage
			}
		}
		if json.Unmarshal(line, &r) != nil || r.Cwd+r.Payload.Cwd == "" {
			continue
		}
		by := string(r.Payload.Source)
		return cmp.Or(r.Cwd, r.Payload.Cwd), r.Timestamp, r.Entrypoint != "sdk-cli" && by != `"exec"` && by != `"mcp"` && !strings.HasPrefix(by, "{")
	}
	return "", at, false
}

// older is one session of this project from the time before anybody kept its words, the latest first: what they said last is most
// likely to hold still. Each time the map is brought up to date it is the turn of one more, until all are read or there were enough.
// done notes that it has been read. One that nobody could make anything of comes up once more and no third time.
func older(s State) (evs []Event, done func()) {
	done = func() {}
	if !canHost(s.Root) {
		return nil, done
	}
	name := func(path string) string { return strings.TrimSuffix(filepath.Base(path), ".zst") } // the host may pack or move it meanwhile
	file, began := strings.TrimSuffix(hereFile(s.Root), ".md")+"-read.txt", time.Now()
	add := func(line string) {
		os.MkdirAll(filepath.Dir(file), 0o755)
		if f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(f, line)
			f.Close()
		}
	}
	b, err := slurp(file)
	if err != nil {
		return nil, done
	}
	list := strings.Split(string(b), "\n")
	since, err := time.Parse(time.RFC3339, list[0])
	if err != nil { // sessions that begin from now on write down themselves what was said in them
		since = began
		add(began.Format(time.RFC3339))
	}
	asked := map[string]int{}
	for _, l := range list {
		if how, which, _ := strings.Cut(l, " "); how == "asked" {
			asked[which]++
			asked[""]++
		} else if how == "read" {
			asked[which] = 2
		}
	}
	if slices.Contains(list, "all") || asked[""] >= oldMax {
		return nil, done
	}
	host := map[string]host{}
	var all []string
	for _, h := range hosts {
		for _, p := range h.records() {
			host[p] = h
			all = append(all, p)
		}
	}
	mine := map[string]bool{}
	for _, w := range written(all...) {
		id := name(w.path)
		if asked[id] > 1 || id == name(s.Record) {
			continue
		}
		dir, at, typed := opening(w.path)
		if _, known := mine[dir]; !known {
			mine[dir] = dir != "" && samePath(cmp.Or(projectRoot(dir), dir), s.Root)
		}
		if !typed || !mine[dir] || !at.Before(since) {
			continue
		}
		evs, _, _ := host[w.path].read(w.path, 0)
		hide(evs)
		sameEnds(evs)
		if evs = only(evs, s.Root); slices.ContainsFunc(evs, Event.human) {
			add("asked " + id)
			return evs, func() { add("read " + id) }
		}
		if add("read " + id); time.Since(began) > oldTime {
			return nil, done
		}
	}
	add("all")
	return nil, done
}

// asOlder is what the outsider gets to see of such a session: their words first, then what came of each.
func asOlder(evs []Event) string {
	at, said := words(evs, oldWords)
	return "\n\n# An older session on this project, from before the map (nobody has looked at it yet; what the map and their later words say is newer)\n## What they said in it\n" +
		strings.Join(said, "\n") + "\n## What the session did after each message\n" + strings.Join(fit(steps(evs, at, "[%d]"), oldSteps, 0, 2), "\n") + "\n"
}
