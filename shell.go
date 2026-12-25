package main

import (
	"encoding/base64"
	"encoding/binary"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// A script handed to PowerShell in Base64, by its own switch or by a wrapper with one of its kind.
var encoded = regexp.MustCompile(`(?i)\s-e[a-z]*[\s:=]+["']?([A-Za-z0-9+/]{16,}={0,2})["']?`)

// unwrap puts such a script in the place of the call that carries it. Otherwise nobody can tell what a
// session does: neither the outsider nor the check whether a command only looks.
func unwrap(cmd string) string {
	m := encoded.FindStringSubmatchIndex(cmd)
	if m == nil {
		return cmd
	}
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(cmd[m[2]:m[3]], "="))
	half := make([]uint16, len(b)/2)
	for i := range half {
		half[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	text := string(utf16.Decode(half))
	unreadable := func(r rune) bool { return !unicode.IsPrint(r) && !unicode.IsSpace(r) && r != '\ufeff' }
	if strings.ContainsFunc(text, unreadable) {
		text = string(b)
	}
	if err != nil || !utf8.ValidString(text) || strings.ContainsFunc(text, unreadable) {
		return cmd
	}
	from, rest := strings.LastIndexAny(cmd[:m[0]], ";&|\n")+1, cmd[m[1]:]
	if to := strings.IndexAny(rest, ";&|\n"); to >= 0 {
		rest = rest[to:]
	} else {
		rest = ""
	}
	return strings.TrimSpace(cmd[:from] + strings.Trim(text, "\ufeff \r\n\t") + rest)
}

// readOnly says whether a shell command only looks. Only commands we know count; anything else is taken
// for a change, which then waits a few seconds for the brief.
// ponytail: a small word list, not a shell parser. A miss costs seconds, not work.
func readOnly(cmd string) bool {
	cmd, ok := bare(unwrap(cmd))
	cmd = devNull.ReplaceAllString(cmd, " ")
	if !ok || strings.Contains(cmd, "<<") || strings.Contains(cmd, ">") {
		return false
	}
	for _, part := range shellCuts.Split(cmd, -1) {
		w := strings.Fields(strings.TrimLeft(strings.TrimSpace(part), "({ "))
		for len(w) > 0 && (slices.Contains(shellGlue, w[0]) || strings.Contains(w[0], "=") && w[0][0] != '-') {
			w = w[1:]
		}
		if len(w) > 2 && w[0] == "timeout" {
			w = w[2:]
		}
		if len(w) == 0 {
			continue
		}
		name := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.Trim(w[0], `"'`))), ".exe")
		rest := " " + strings.Join(w[1:], " ")
		if !slices.Contains(shellLooks, name) || shellActs[name] != nil && shellActs[name].MatchString(rest) || shellOnly[name] != nil && !shellOnly[name].MatchString(rest) {
			return false
		}
	}
	return true
}

// bare is a command without the text in quotation marks: a pattern to search for may hold | ; and >. A
// command that runs inside them stays. It is not ok where the marks do not add up.
// ponytail: reads a backslash the way sh does, so PowerShell's "C:\dir\" can hide what comes after it.
func bare(cmd string) (text string, ok bool) {
	var b strings.Builder
	in := []byte{'('} // ( for commands, " for text
	for i := 0; i < len(cmd); i++ {
		c, top := cmd[i], in[len(in)-1]
		switch {
		case c == '\\' && i+1 < len(cmd):
			if i++; top == '(' {
				b.WriteString(cmd[i-1 : i+1])
			}
		case strings.HasPrefix(cmd[i:], "$("):
			in = append(in, '(')
			b.WriteString("$(")
			i++
		case top == '"' && c == '"':
			in = in[:len(in)-1]
		case top == '"' && c == '`':
			return "", false
		case top == '"':
		case c == '"':
			in = append(in, '"')
			b.WriteString("''")
		case c == '\'':
			end := strings.IndexByte(cmd[i+1:], '\'')
			if end < 0 {
				return "", false
			}
			i += end + 1
			b.WriteString("''")
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n;", cmd[i-1]) >= 0):
			for i+1 < len(cmd) && cmd[i+1] != '\n' {
				i++
			}
		default:
			if c == '(' {
				in = append(in, '(')
			} else if c == ')' && len(in) > 1 {
				in = in[:len(in)-1]
			}
			b.WriteByte(c)
		}
	}
	return b.String(), len(in) == 1
}

var (
	devNull    = regexp.MustCompile(`[0-9&]?>{1,2}\s*(/dev/null|\$null|&[0-9])|\s-o\s+/dev/null`)
	shellCuts  = regexp.MustCompile("\\|\\||&&|[;|\n]|\\$\\(|`")
	shellGlue  = strings.Fields("do then else elif if while until ! { ( ) } done fi")
	shellLooks = strings.Fields("for read break continue [[ ls dir cat type head tail tac nl tr od xxd column paste comm grep rg find wc pwd echo printf date seq basename dirname realpath which where file stat du df tree sort uniq cut awk jq diff cmp md5sum sha256sum less more env printenv whoami hostname ps tasklist netstat sleep true false test [ cd export set sed git gh curl " +
		"get-content get-childitem select-string get-date get-process get-ciminstance get-filehash test-path measure-object select-object where-object foreach-object sort-object group-object format-table format-list out-string resolve-path get-item get-itemproperty get-command write-output write-host start-sleep")
	shellActs = map[string]*regexp.Regexp{ // what makes a looking command change something
		"sed":  regexp.MustCompile(`\s-i`),
		"curl": regexp.MustCompile(`\s-(o|O|X|d|F|T|-data|-output|-request|-form)`),
		"find": regexp.MustCompile(`\s-(delete|exec)`),
	}
	shellOnly = map[string]*regexp.Regexp{ // only with these does it look
		"git": regexp.MustCompile(`^\s(-[Cc]\s+\S+\s+)*(status|log|diff|show|branch(\s+-[av]+)?$|rev-parse|ls-files|ls-tree|blame|cat-file|remote -v|config --get|describe|grep|shortlog|worktree list)`),
		"gh":  regexp.MustCompile(`\s(view|list|status|search)\b`),
	}
)
