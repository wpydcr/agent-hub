package main

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// readOnly says whether a shell command only looks. Only commands we know count; anything else is taken
// for a change, which then waits a few seconds for the brief.
// ponytail: a small word list, not a shell parser. A miss costs seconds, not work.
func readOnly(cmd string) bool {
	cmd, ok := bare(cmd)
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
