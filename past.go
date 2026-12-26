package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// What the user has said about a project outlasts the session they said it in. Their words are kept for each project by itself, in
// the user's own folder and not in the project's: that one may be public, and people do share the map.

const hereHead = "What you said about this project, for every session on it. " + wordsNote

const hereMax = 6000 // characters of them that the outsider reads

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

// saidHere is what they have said about a project, the oldest first.
func saidHere(root string) (evs []Event) {
	if !canHost(root) {
		return nil
	}
	return asSaid(keptIn(hereFile(root), hereHead))
}

// asSaid are such lines as words of theirs, with the day in Note. They have no time by which they could count as said in the session at
// hand: that would change the goal there.
func asSaid(lines []string) (evs []Event) {
	for _, l := range lines {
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
