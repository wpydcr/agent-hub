package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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

// What a hook says when a session begins is not shown to anybody.
func TestCompactIsSeen(t *testing.T) {
	st := onStage(t)
	st.h.settle = func() string { return "set to 400000" }
	if a := st.call("start", Call{}); a.Show != "" {
		t.Error("said where nobody sees it:", a.Show)
	}
	if a := st.call("news", Call{User: true, Text: "A poster for the fair."}); a.Show != "set to 400000" {
		t.Errorf("the user is not told: %+v", a)
	}
}

func TestCompactCodex(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	config, wrote := "", ""
	call := func(method string, params, result any) error {
		if method == "config/batchWrite" {
			b, _ := json.Marshal(params)
			for _, m := range regexp.MustCompile(`"keyPath":"(\w+)","mergeStrategy":"replace","value":(\d+)`).FindAllStringSubmatch(string(b), -1) {
				wrote += m[1] + "=" + m[2] + " "
			}
			return nil
		}
		return json.Unmarshal([]byte(`{"config":{`+config+`}}`), result)
	}
	const limit, window = "model_auto_compact_token_limit=400000 ", "model_context_window=500000 "
	for _, x := range []struct{ home, config, want string }{
		{"fresh", ``, limit + window},
		{"own number", `"model_auto_compact_token_limit":90000,"model_provider":"openai"`, limit + window},
		{"own window", `"model_context_window":1000000`, limit},
		{"own window", ``, ""}, // both are done, whatever has become of them
		{"own provider", `"model_provider":"my-server"`, limit},
		{"was there", `"model_auto_compact_token_limit":400000,"model_context_window":300000`, ""},
	} {
		config, wrote = x.config, ""
		if said := cxCompact(call, x.home); wrote != x.want || (said == "") != (x.want == "") {
			t.Errorf("%s: wrote %q, said %q", x.home, wrote, said)
		}
	}
	// An older version has set the limit only. The user's own number is theirs by now.
	for number, want := range map[string]string{"400000": window, "200000": ""} {
		home := t.TempDir()
		os.WriteFile(compactMark(filepath.Join(home, "config.toml")), nil, 0o600)
		config, wrote = `"model_auto_compact_token_limit":`+number, ""
		if cxCompact(call, home); wrote != want {
			t.Errorf("limit %s: wrote %q", number, wrote)
		}
	}
}
