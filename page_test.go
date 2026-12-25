package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPage(t *testing.T) {
	root := project(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	editTree(root, "claude/1", []Op{{Do: "add", ID: "a", Name: "A house on the lake", State: "doing"}, {Do: "add", ID: "b", In: "a", Name: "The roof", State: "broken"}})
	rules := filepath.Join(root, "AGENTS.md")
	os.WriteFile(rules, []byte("Never buy tropical wood.\n"), 0o644)
	h := pageServer(root, "k", func() {})
	ask := func(key, path string, body any) (int, string) {
		r := httptest.NewRequest("GET", path, nil)
		if body != nil {
			b, _ := json.Marshal(body)
			r = httptest.NewRequest("POST", path, strings.NewReader(string(b)))
		}
		r.Header.Set("X-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, _ := ask("", "/look", nil); code != http.StatusForbidden {
		t.Error("another web page can read everything")
	}
	change("codex", "s1", func(*State) {})
	if code, s := ask("k", "/look", nil); code != 200 || !strings.Contains(s, "The roof") || !strings.Contains(s, "AGENTS.md") || !strings.Contains(s, `"Heard":{"claude":"","codex":"just now"}`) {
		t.Error(code, s)
	}
	if code, s := ask("k", "/edit", cxObject{"Root": root, "Op": Op{Do: "change", ID: "A1", State: "works", Now: "it no longer leaks"}}); code != 200 {
		t.Error(code, s)
	}
	n := readTree(root)["A1"]
	if n.State != "works" || len(n.Log) != 1 || n.Log[0].By != "user" {
		t.Errorf("what the user changed must be written down as theirs: %+v", n)
	}
	if code, _ := ask("k", "/edit", cxObject{"Root": t.TempDir(), "Op": Op{Do: "add", Name: "x"}}); code == 200 {
		t.Error("wrote into a folder that is no project of ours")
	}
	secret := filepath.Join(root, "secret.env")
	os.WriteFile(secret, []byte("k=1"), 0o600)
	if code, s := ask("k", "/file?path="+secret+"&root="+root, nil); code == 200 {
		t.Error("the page can read any file:", s)
	}
	save := cxObject{"Root": root, "Path": rules, "Was": "Never buy tropical wood.\n", "Text": "Never buy new wood.\n"}
	if code, s := ask("k", "/file", save); code != 200 {
		t.Error(code, s)
	}
	if code, _ := ask("k", "/file", save); code == 200 {
		t.Error("wrote over what somebody else had changed meanwhile")
	}
}
