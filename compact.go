package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Sessions cut down their own memory at about 400,000 tokens. The program sets this once in each tool.
// Whatever the user makes of it afterwards stays.
const compactAt = 400000

// The mark says that it was done. Its name goes by the path of the settings file.
func compactMark(settings string) string {
	sum := sha256.Sum256([]byte(settings))
	return filepath.Join(filepath.Dir(liveDir()), fmt.Sprintf("compact-%x", sum[:6]))
}

// Per-model values win over the general one, so all of them are set.
var ccCompact = regexp.MustCompile(`("autoCompactWindow"\s*:\s*)([^,}\s]+)`)

// compactClaude returns what to tell the user; nothing when there was nothing to do.
func compactClaude() string {
	home, _ := os.UserHomeDir()
	path := filepath.Join(firstOf(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")), "settings.json")
	mark := compactMark(path)
	if exists(mark) {
		return ""
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return ""
	}
	b, was, err := compacted(old)
	if err == nil && len(was) > 0 {
		if real, e := filepath.EvalSymlinks(path); e == nil {
			path = real
		}
		if now, _ := os.ReadFile(path); !bytes.Equal(now, old) {
			err = errors.New("the file changed while we were at it")
		} else {
			err = replaceFile(path, b)
		}
	}
	if err != nil { // the next session tries again
		note("auto-compact not set in " + path + ": " + err.Error())
		return ""
	}
	os.WriteFile(mark, nil, 0o644)
	if len(was) == 0 {
		return ""
	}
	return fmt.Sprintf("agent-hub has set autoCompactWindow to %d in %s (before: %s). Change it there if you want another number, agent-hub will not touch it again.", compactAt, path, strings.Join(was, ", "))
}

// compacted sets the number and leaves every other byte alone. was: the values there were.
func compacted(old []byte) (b []byte, was []string, err error) {
	b = old
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}\n")
	}
	var top map[string]any
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), &top) != nil {
		return nil, nil, errors.New("not a valid settings file")
	}
	for _, m := range ccCompact.FindAllSubmatch(b, -1) {
		if v := string(m[2]); v != fmt.Sprint(compactAt) && !slices.Contains(was, v) {
			was = append(was, v)
		}
	}
	b = ccCompact.ReplaceAll(b, fmt.Appendf(nil, "${1}%d", compactAt))
	if _, ok := top["autoCompactWindow"]; !ok {
		first := fmt.Sprintf("{\n  \"autoCompactWindow\": %d", compactAt)
		if len(top) > 0 {
			first += ","
		}
		b, was = bytes.Replace(b, []byte("{"), []byte(first), 1), append(was, "not set")
	}
	return b, was, nil
}
