package main

import (
	"regexp"
	"strings"
)

// Keys and passwords turn up in what people type, in files and in what commands print. None of them may
// go out to the outsider or into a file of ours. A wrong guess costs the outsider a word or two, so what
// looks like one goes. A plain word that nobody calls a password is not found.
const (
	leftOut = "‹left out›"

	named  = `(?:(?i:pass(?:word|wd|phrase|code)|\bpwd?\b|secret|credential|api[ _-]?key|authorization)s?|密码|口令|密钥|秘钥|凭据|凭证)`
	hinted = `(?:(?i:token|key|cookie|login|account)s?|令牌|账号|帐号)`
	keyOf  = `(?:\s*[(（][^)）\n]{0,30}[)）]|\s(?:for|of|to|on|at)\s[^:=：\n]{1,40}?)?`
	is     = `\\?["'”’]?(?:\s+is)?[ \t]*(?:(?:[:=：→|]|-?>|是|为)[ \t]*)+`
	char   = "[^\\s\\\\\"'`<>\\x{80}-\\x{10FFFF}]"
	plain  = "[^\\s\\d\\\\\"'`<>\\x{80}-\\x{10FFFF}]" // no digit in it
	and    = `(?:[ \t]*(?:[/,，、|]|和|and)[ \t]*|[ \t]+)`
	// one word, or a name and then the word
	value = `(?:\\?["'“‘` + "`" + `])?(?:(` + plain + `+)` + and + `(` + char + `{4,})|(` + char + `+)` + and + `(` + char + `*\d` + char + `*)|(` + char + `+))`
)

// Each finds one way to write them down; what may be secret is in its groups.
var secrets = []struct {
	at *regexp.Regexp
	is func(word string) bool
}{
	// a private key
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----([^-]+)`), long},
	// https://mia:tulip7@example.org
	{regexp.MustCompile(`://[^\s:/@]+:([^\s/@]+)@`), long},
	// curl -u mia:tulip7
	{regexp.MustCompile(`(?:\s-u|--user)[ =]["']?[^\s:]+:(` + char + `+)`), long},
	// sqlcmd -P tulip, mysql -ptulip: programs that have a letter for it
	{regexp.MustCompile(`\b(?:(?i:sqlcmd|osql|bcp)\b[^\n;|&]*?\s-P|(?i:sshpass|7za?|rar|mysql\w*|mariadb\w*)\b[^\n;|&]*?\s-p)\s*["']?(` + char + `+)`), long},
	{regexp.MustCompile(`(?i:ConvertTo-SecureString)\s+(?:-(?i:String)\s+)?["']([^"'\n]+)["']`), long},
	// "password": "my tulip"
	{regexp.MustCompile(named + `[\w-]*` + keyOf + is + `(?:"([^"\n]+)"|“([^”\n]+)”)`), long},
	// password for the till: tulip
	{regexp.MustCompile(named + `[\w-]*` + keyOf + is + value), long},
	// the password is tulip7
	{regexp.MustCompile(named + `(?:` + keyOf + `\s+is\s+|[\s:：=（(【「]{0,4}|[ \t]*[:：=]\s*` + plain + `+\s+)(` + char + `*\d` + char + `*)`), long},
	// 密码改成 tulip7, account: mia tulip7
	{regexp.MustCompile(`(?:` + named + `|` + hinted + `)[\w-]*(?:\s+is\s+|[\p{Han}\s\\"'“‘:=：→|>-]{0,8})` + value), odd},
	// with nothing beside it that says what it is
	{regexp.MustCompile(`([\w\-+=.~]*[A-Za-z0-9]{20}[\w\-+=.~]*)`), func(w string) bool { return odd(w) && !hash.MatchString(w) }},
}

var (
	hash    = regexp.MustCompile(`^(?:[0-9a-f]+|[0-9A-F]+)$`) // the number of a commit or of a file
	letters = regexp.MustCompile(`[A-Za-z0-9]{6,}`)
	// where they name a file: it may be there for the key in it
	keyWord = regexp.MustCompile(named + `|\b(?i:keys?)\b|账号|帐号|令牌`)
)

func long(w string) bool { return len(w) >= 4 && !strings.HasPrefix(w, "${") }

// odd: digits among the letters, or capitals all over the place. Words and numbers do not look like that,
// nor do names with a version and keys to press together.
func odd(w string) bool {
	for _, r := range letters.FindAllString(w, -1) {
		digits, capitals, small := 0, 0, 0
		for _, c := range r {
			switch {
			case c <= '9':
				digits++
			case c <= 'Z':
				capitals++
			default:
				small++
			}
		}
		if digits > 0 && capitals+small > 0 || 4*min(capitals, small) > capitals+small { // arbitrary
			return true
		}
	}
	return false
}

func veil(s string) string { s, _ = cover(s); return s }

// cover also returns what it has taken out and nobody can take for an ordinary word: the same thing may
// stand somewhere else with nothing beside it that says what it is.
func cover(s string) (out string, found []string) {
	for _, k := range secrets {
		var b strings.Builder
		last := 0
		for _, m := range k.at.FindAllStringSubmatchIndex(s, -1) {
			for g := 2; g < len(m); g += 2 {
				if m[g] < 0 || !k.is(s[m[g]:m[g+1]]) {
					continue
				}
				if w := strings.Trim(s[m[g]:m[g+1]], `\,;.()`); odd(w) {
					found = append(found, w)
				}
				b.WriteString(s[last:m[g]] + leftOut)
				last = m[g+1]
			}
		}
		if last > 0 {
			s = b.String() + s[last:]
		}
	}
	return s, found
}

// hide takes them out of whatever may be quoted later on, and the same ones out of all the rest.
func hide(evs []Event, replies ...*string) {
	var known []string
	for i := range evs {
		if e := &evs[i]; e.human() || e.Kind == "peer" || e.Kind == "goal" {
			text, a := cover(e.Text)
			ask, b := cover(e.Ask)
			e.Text, e.Ask = text, ask
			for _, w := range append(a, b...) {
				known = append(known, w, leftOut)
			}
		}
	}
	if known == nil {
		return
	}
	r := strings.NewReplacer(known...)
	for _, reply := range replies {
		*reply = r.Replace(*reply)
	}
	for i := range evs {
		e := &evs[i]
		if e.Kind != "edit" && e.Kind != "read" { // where a file is, the program has to know itself; what goes out is covered once more
			e.Text = r.Replace(e.Text)
		}
		e.Ask, e.Note, e.Out, e.Diff = r.Replace(e.Ask), r.Replace(e.Note), r.Replace(e.Out), r.Replace(e.Diff)
	}
}
