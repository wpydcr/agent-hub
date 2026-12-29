package main

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Quotes hold what the outsider says to what somebody has said. Nothing is asked or forbidden in the user's name unless they said so.

// yes also takes "true" in quotation marks: a whole brief must not be lost over that.
type yes bool

func (y *yes) UnmarshalJSON(b []byte) error {
	*y = yes(strings.HasPrefix(strings.ToLower(strings.Trim(string(b), `" `)), "true"))
	return nil
}

// many takes one thing for a list of them.
type many[T any] []T

func (m *many[T]) UnmarshalJSON(b []byte) error {
	var l []json.RawMessage
	if json.Unmarshal(b, &l) != nil {
		l = []json.RawMessage{b}
	}
	for _, x := range l {
		var v T
		json.Unmarshal(x, &v) // what has the right shape in there is read all the same
		*m = append(*m, v)
	}
	return nil
}

// plainMarks puts the marks of JSON back where a model that writes Chinese or Japanese has set their wide forms. What stands in
// quotation marks stays as it is.
func plainMarks(s string) string {
	quoted, escaped := false, false
	return strings.Map(func(r rune) rune {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && strings.ContainsRune("［］｛｝：，", r):
			return r - 0xFEE0
		}
		return r
	}, s)
}

// object reads the first JSON object in a reply that may have words around it. What has the wrong shape in
// there is left out: a whole answer must not be lost over that.
func object(s string, v any) error {
	for i := 0; ; i++ {
		j := strings.IndexByte(s[i:], '{')
		if j < 0 {
			return errors.New("no answer in: " + tail(s, 200))
		}
		i += j
		var shape *json.UnmarshalTypeError
		if err := json.NewDecoder(strings.NewReader(plainMarks(s[i:]))).Decode(v); err == nil || errors.As(err, &shape) {
			return nil
		}
	}
}

func directQuote(text, quote string) bool {
	return strings.TrimSpace(quote) != "" && strings.Contains(text, quote)
}

// Where a model puts a quote together from several places. It may copy the number of the message too.
var gaps = regexp.MustCompile(`…|\.{3}|[;；\n/"“”]|\[\d+\]`)

// whose says whose words a quote is made of, and gives it back as it stands there.
func whose(quote string, evs []Event) (as, by string, ok bool) {
	if squeeze(quote) == "" {
		return "", "", false
	}
	look := func(who string, evs []Event, theirs func(Event) bool) bool {
		in := func(piece string) (string, bool) {
			for _, e := range evs {
				if !theirs(e) { // first: a long record has tens of thousands of others, and looking through all of them took 40 seconds
					continue
				}
				if from, to := find(e.Text, piece); to > 0 {
					return clauseOf(e.Text, from, to), true
				}
			}
			return "", false
		}
		if as, ok = in(quote); !ok {
			var parts []string
			for _, piece := range gaps.Split(quote, -1) {
				if squeeze(piece) == "" {
					continue
				}
				p, found := in(piece)
				if !found {
					return false
				}
				parts = append(parts, p)
			}
			as, ok = strings.Join(parts, " … "), true
		}
		by = who
		return true
	}
	peer := func(e Event) bool { return e.Kind == "peer" }
	if look("", evs, func(e Event) bool { return e.human() || e.Kind == "goal" && e.From == "user" }) {
		return
	}
	if t := task(evs); t != nil && look("your task", []Event{*t}, peer) {
		return
	}
	look("another session", evs, peer)
	return
}

// find says where the words of q stand in s. Spaces and marks do not count: a model that copies a sentence
// likes to put its own kind of comma into it. A piece of a word is no word.
func find(s, q string) (from, to int) {
	want := []rune(squeeze(q))
	have, at := bare(s)
	for i := 0; len(want) > 0 && i+len(want) <= len(have); i++ {
		if !slices.Equal(have[i:i+len(want)], want) {
			continue
		}
		from, to = at[i], at[i+len(want)-1]
		_, n := utf8.DecodeRuneInString(s[to:])
		if to += n; !splits(s, from) && !splits(s, to) {
			return from, to
		}
	}
	return 0, 0
}

// bare is what of a text counts in a quote, and where each letter of it stands.
func bare(s string) (have []rune, at []int) {
	for i, r := range s {
		if x := squeeze(string(r)); x != "" {
			have, at = append(have, []rune(x)[0]), append(at, i)
		}
	}
	return have, at
}

// splits says whether a place in a text is in the middle of a word. In some scripts nobody can tell.
func splits(s string, at int) bool {
	a, _ := utf8.DecodeLastRuneInString(s[:at])
	b, _ := utf8.DecodeRuneInString(s[at:])
	return spaced(a) && spaced(b)
}

// spaced: a letter or a digit of a script that has spaces between its words.
func spaced(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r)) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
}

// clauseOf gives back a very short quote with the clause it stands in: a "not" may have been next to it.
func clauseOf(s string, from, to int) string {
	if len([]rune(squeeze(s[from:to]))) < 8 { // arbitrary
		if i := clause.FindAllStringIndex(s[:from], -1); i != nil {
			from = i[len(i)-1][1]
		} else {
			from = 0
		}
		if i := clause.FindStringIndex(s[to:]); i != nil {
			to += i[0]
		} else {
			to = len(s)
		}
	}
	return short(strings.Join(strings.Fields(strings.TrimRight(s[from:to], " \n.,;!?。，；！？")), " "), 200, 60)
}
