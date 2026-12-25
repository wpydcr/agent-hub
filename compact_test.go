package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only the numbers change, everything else in the user's settings stays byte for byte.
func TestCompacted(t *testing.T) {
	for _, x := range []struct{ old, want, was string }{
		{"", "{\n  \"autoCompactWindow\": 400000}\n", "not set"},
		{`{"theme":"dark"}`, "{\n  \"autoCompactWindow\": 400000,\"theme\":\"dark\"}", "not set"},
		{`{ "autoCompactWindow" : 150000, "modelSettings": {"big": {"autoCompactWindow": "auto"}, "small":{"autoCompactWindow":400000}} }`,
			`{ "autoCompactWindow" : 400000, "modelSettings": {"big": {"autoCompactWindow": 400000}, "small":{"autoCompactWindow":400000}} }`, `150000, "auto"`},
		{`{"autoCompactWindow":400000}`, `{"autoCompactWindow":400000}`, ""},
	} {
		b, was, err := compacted([]byte(x.old))
		if err != nil || string(b) != x.want || strings.Join(was, ", ") != x.was || !json.Valid(b) {
			t.Errorf("%s\nbecame %s (%v, %v)\nwant   %s (%s)", x.old, b, was, err, x.want, x.was)
		}
	}
	if _, _, err := compacted([]byte(`{"theme":`)); err == nil {
		t.Error("a broken file was touched")
	}
}

func TestCompactOnce(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	file := filepath.Join(dir, "settings.json")
	os.MkdirAll(liveDir(), 0o755)
	os.WriteFile(file, []byte(`{"theme":`), 0o600)
	if said := compactClaude(); said != "" {
		t.Error(said)
	}
	os.WriteFile(file, []byte(`{"theme":"dark"}`), 0o600)
	if said := compactClaude(); !strings.Contains(said, "400000") || !strings.Contains(said, "before: not set") {
		t.Error("the broken file kept it from trying again, or the user is not told:", said)
	}
	os.WriteFile(file, []byte(`{"autoCompactWindow":200000}`), 0o600) // the user picks another number
	if said := compactClaude(); said != "" {
		t.Error(said)
	}
	if b, _ := os.ReadFile(file); string(b) != `{"autoCompactWindow":200000}` {
		t.Errorf("the user's own number was overwritten: %s", b)
	}
}

func TestCompactCodex(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	limit, writes := 90000, 0
	call := func(method string, params, result any) error {
		if method == "config/batchWrite" {
			writes++
			if b, _ := json.Marshal(params); !strings.Contains(string(b), `"model_auto_compact_token_limit"`) || !strings.Contains(string(b), "400000") {
				t.Errorf("%s", b)
			}
			return nil
		}
		return json.Unmarshal(fmt.Appendf(nil, `{"config":{"model_auto_compact_token_limit":%d}}`, limit), result)
	}
	if said := cxCompact(call, "one"); !strings.Contains(said, "before: 90000") || writes != 1 {
		t.Error(said, writes)
	}
	if said := cxCompact(call, "one"); said != "" || writes != 1 {
		t.Error("set a second time:", said, writes)
	}
	if limit = compactAt; cxCompact(call, "two") != "" || writes != 1 {
		t.Error("wrote what was there already")
	}
}
