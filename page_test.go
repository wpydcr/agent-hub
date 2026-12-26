package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// see opens the page in a real browser, runs a script in it and returns the words one would read there. more
// answers in place of the program where it wants to.
func see(t *testing.T, root, script string, more func(http.Handler, *http.ServeMux)) string {
	t.Helper()
	exe := ""
	for _, p := range []string{`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, `C:\Program Files\Google\Chrome\Application\chrome.exe`, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "google-chrome", "chromium"} {
		if f, err := exec.LookPath(p); err == nil {
			exe = f
			break
		}
	}
	if exe == "" {
		t.Skip("no Edge and no Chrome on this computer")
	}
	mux, h := http.NewServeMux(), pageServer(root, "k", func() {})
	mux.Handle("/", h)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `%s<script type="module">
const until = async f => { for (;;) { const x = f(); if (x) return x; await new Promise(r => setTimeout(r, 20)) } }
const button = text => until(() => [...document.querySelectorAll('button')].find(b => b.textContent.includes(text) && !b.disabled))
const put = (key, value) => { const e = document.querySelector(`+"`aside [data-k=${key}]`"+`); e.value = value; e.dispatchEvent(new Event('input')) }
%s</script>`, pageHTML, script)
	})
	if more != nil {
		more(h, mux)
	}
	s := httptest.NewServer(mux)
	defer s.Close()
	dir, err := os.MkdirTemp("", "agent-hub-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { // the browser holds its files for a moment longer
		for range 20 {
			if os.RemoveAll(dir) == nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	b, err := exec.CommandContext(ctx, exe, "--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1", "--user-data-dir="+dir, "--virtual-time-budget=4000", "--dump-dom", s.URL+"/#k").Output()
	if err != nil {
		t.Skip("the browser does not start here: ", err)
	}
	_, body, _ := strings.Cut(string(b), "<body>")
	body = regexp.MustCompile(`(?s)<script.*?</script>|<[^>]+>`).ReplaceAllString(body, " ")
	return html.UnescapeString(strings.Join(strings.Fields(body), " "))
}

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
	// they may empty a field, but not over what somebody else has written there since they opened it
	edit(t, root, "claude/1", Op{Do: "change", ID: "A1", Now: "the storm took two tiles"})
	empty := cxObject{"Root": root, "Op": cxObject{"Do": "change", "ID": "A1", "Now": "", "Why": "dry"}, "Was": cxObject{"now": "it no longer leaks", "why": ""}}
	if code, s := ask("k", "/edit", empty); code == 200 || !strings.Contains(s, "the storm took two tiles") || readTree(root)["A1"].Why != "" {
		t.Error("they have not seen what they are about to write over:", code, s)
	}
	empty["Was"] = cxObject{"now": "the storm took two tiles", "why": ""}
	if code, s := ask("k", "/edit", empty); code != 200 {
		t.Error(code, s)
	}
	if n := readTree(root)["A1"]; n.Now != "" || n.Why != "dry" || n.State != "works" || !strings.HasSuffix(n.String(), "now is now empty; why is now dry\n") {
		t.Errorf("%s", n)
	}
	if code, _ := ask("k", "/edit", cxObject{"Root": root, "Op": cxObject{"Do": "change", "ID": "A1", "Name": " "}, "Was": cxObject{"name": "The roof"}}); code == 200 || readTree(root)["A1"].Name != "The roof" {
		t.Error("a part without a name")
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

// In the panel they change one thing while a session writes another: both stay. When it is the same one, they
// hear about it and nothing is lost.
func TestPanel(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/1", Op{Do: "add", ID: "m", Name: "Move to the coast"}, Op{Do: "add", In: "m", Name: "Kitchen boxes", State: "doing", Now: "9 of 14 packed", Where: []string{"cellar"}})
	words := see(t, root, `
(await until(() => document.querySelector('.card'))).click()
put('State', 'works'); put('Where', '')
await fetch('/meanwhile', { method: 'POST', body: '12 of 14 packed' })
;(await button('Save')).click()
await until(() => document.querySelector('aside .go').disabled)
put('Now', 'all in the van')
await fetch('/meanwhile', { method: 'POST', body: '13 of 14 packed' })
;(await button('Save')).click()
await until(() => document.querySelector('#bar').textContent)
const note = document.querySelector('aside .put'); note.value = 'mind the glasses'; note.dispatchEvent(new Event('input'))
;(await button('Leave note')).click()
await until(() => document.querySelector('aside .log').textContent.includes('mind the glasses'))
`, func(_ http.Handler, mux *http.ServeMux) {
		mux.HandleFunc("POST /meanwhile", func(_ http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			edit(t, root, "claude/1", Op{Do: "change", ID: "A1", Now: string(b)})
		})
	})
	n := readTree(root)["A1"]
	if n.State != "works" || n.Where != "" || n.Now != "13 of 14 packed" || n.Name != "Kitchen boxes" || len(n.Log) != 2 || n.Log[1].Text != "mind the glasses" {
		t.Errorf("%s", n)
	}
	if !strings.Contains(words, "now: 13 of 14 packed") {
		t.Error("they do not hear why it was not saved:", words)
	}
}

// Who opens the page sees who is at work, who has stopped before it was all there, what is folded away and what
// was given up. A project where nobody has done anything for days is there as well.
func TestPageShows(t *testing.T) {
	root, quiet := project(t), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	edit(t, quiet, "claude/1", Op{Do: "add", Name: "A song for the choir", State: "broken", Now: "the altos cannot reach it"})
	edit(t, root, "claude/1", Op{Do: "add", ID: "f", Name: "Craft fair"},
		Op{Do: "add", ID: "w", In: "f", Name: "Woodwork", State: "works"}, Op{Do: "add", ID: "t", In: "w", Name: "Visitors try it", State: "works"},
		Op{Do: "add", In: "t", Name: "Puzzle bench", State: "works"}, Op{Do: "add", In: "t", Name: "Small planes", State: "dropped"},
		Op{Do: "add", ID: "p", In: "w", Name: "Paints", State: "doing"}, Op{Do: "add", ID: "c", In: "p", Name: "Colours"}, Op{Do: "add", ID: "b", In: "c", Name: "Blue"}, Op{Do: "add", In: "b", Name: "Sky"}, Op{Do: "add", In: "b", Name: "Sea", State: "doing"},
		Op{Do: "add", ID: "k", In: "f", Name: "Kiln", State: "dropped"}, Op{Do: "add", In: "k", Name: "Power line", State: "broken", Now: "it trips"}, Op{Do: "add", In: "k", Name: "Clay", State: "todo"})
	session := func(id, want string, last time.Duration, f func(*State)) {
		change("claude", id, func(s *State) {
			s.Root, s.Active, s.Brief = root, time.Now().Add(-last), Brief{Want: want, Size: "work", Bar: []Demand{{Must: "seen by them", There: "seen"}, {Must: want + ", on paper", There: "claimed"}}}
			if f != nil {
				f(s)
			}
		})
	}
	stopped := func(s *State) { s.Ended = s.Active }
	record := filepath.Join(t.TempDir(), "r.jsonl")
	os.WriteFile(record, []byte("{}\n"), 0o600)
	session("baking", "Bread for two hundred", 40*time.Minute, func(s *State) { s.Record = record }) // no hook for a while, but it writes
	session("at-work", "The seating plan", 5*time.Minute, nil)
	session("parking", "Where they can park", time.Minute, stopped)
	session("stopped", "Invitations to eighty guests", 3*time.Hour, stopped)
	session("broken-off", "The menu", 30*time.Hour, nil)
	session("fourth", "Name tags", 6*24*time.Hour, stopped)
	session("fifth", "Insurance", 6*24*time.Hour+time.Hour, stopped)
	session("all-there", "The poster", time.Hour, func(s *State) { stopped(s); s.Done = true })
	session("only-asked", "Which day it is", time.Hour, func(s *State) { stopped(s); s.Brief.Size = "answer" })
	session("long-ago", "Last year's fair", 9*24*time.Hour, stopped)
	kid := func(s *State) { s.Up = "/records/the-boss.jsonl" }
	session("the-boss", "The whole fair", 2*time.Hour, func(s *State) { stopped(s); s.Done = true }) // done with its own part, and others are at work for it
	session("the-kid1", "Tents", time.Minute, kid)
	session("the-kid2", "Chairs", 9*time.Hour, func(s *State) { stopped(s); kid(s); s.Done = true })
	d := look(root)
	d.Sessions = slices.DeleteFunc(d.Sessions, func(p pageSession) bool {
		boss, kid := p.Name == "claude/the-boss", p.Name == "claude/the-kid1"
		if boss && (!p.Works || !strings.Contains(p.Ago, "1 session")) || kid && p.From != "claude/the-boss" {
			t.Errorf("who waits for whom? %+v", p)
		}
		return boss || kid
	})
	if n := len(look(root).Sessions) - len(d.Sessions); n != 2 {
		t.Errorf("%d of the two are there", n)
	}
	b, _ := json.Marshal(d)
	names := regexp.MustCompile(`"Name":"claude/([a-z-]+)"`).FindAllStringSubmatch(string(b), -1)
	order := ""
	for _, n := range names {
		order += n[1] + " "
	}
	if order != "baking parking at-work stopped oken-off fourth fifth " {
		t.Errorf("%q", order)
	}
	bare := t.TempDir() // they have deleted every part of it
	os.MkdirAll(treeDir(bare), 0o755)
	addProject(bare)
	for _, p := range []string{quiet, bare} {
		if b, _ := json.Marshal(look(p)); strings.Contains(string(b), `"Sessions":null`) || strings.Contains(string(b), `"Nodes":null`) {
			t.Errorf("%s", b)
		}
	}
	words := see(t, root, `
const shot = async name => { await until(() => app.textContent.includes(name)); document.body.append($('p', app.innerText + ' ' + document.querySelector('.tabs .on').title)) }
const $ = (tag, text) => Object.assign(document.createElement(tag), { textContent: text })
await shot('Woodwork')
;(await button('more stopped')).click(); await shot('Insurance')
;[...document.querySelectorAll('.tabs button')].find(b => b.textContent === 'Kiln').click(); await shot('Kiln')
const list = document.querySelector('header select'); list.value = [...list.options].map(o => o.value).find(v => v !== list.value); list.onchange({ target: list }); await shot('altos')
`, nil)
	shots := strings.Split(words, " Progress Rules and memory ")
	if len(shots) != 6 { // the page itself and the four
		t.Fatalf("%q", shots)
	}
	first, all, kiln, song := shots[2], shots[3], shots[4], shots[5]
	for _, want := range []string{"still missing: The seating plan, on paper", "Invitations to eighty guests", "claude/stopped, stopped 3.0 h ago", "The menu", "no sign of it for 30.0 h", "2 more stopped", "1 works, 1 given up", "1 being worked on, 1 more", "1 of 3 work", "claude/baking, just now"} {
		if !strings.Contains(first, want) {
			t.Errorf("not there at once: %q", want)
		}
	}
	if strings.Index(first, "The seating plan") > strings.Index(first, "Where they can park") || strings.Contains(first, "Insurance") || !strings.Contains(all, "Name tags") || strings.Contains(first, "it trips") || strings.Contains(first, "not begun") {
		t.Error(first)
	}
	if !strings.Contains(kiln, "2 given up") || strings.Contains(kiln, "Clay") || !strings.Contains(kiln, "0 of 0 work") {
		t.Error("what went with the kiln still looks open:", kiln)
	}
	if !strings.Contains(song, "the altos cannot reach it") || strings.Contains(words, "gone to sleep") {
		t.Error("nobody was at work there today, and the page is empty:", song)
	}
}

// Several sessions are about the same thing, and all that differs is the end of a number that the user never sees. The app lists
// them by a title, so the page has it too: the one that stands there now, for they may have changed it.
func TestPageTitles(t *testing.T) {
	root, cx := project(t), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", cx)
	edit(t, root, "claude/1", Op{Do: "add", Name: "The wedding"})
	records := shelf(t.TempDir())
	os.WriteFile(filepath.Join(cx, "session_index.jsonl"), []byte(strings.Join([]string{
		`{"id":"the-band","thread_name":"Look after the wedding","updated_at":"2031-04-05T06:07:08Z"}`,
		`{"id":"the-cake","thread_name":"Bake for eighty","updated_at":"2031-04-05T06:07:08Z"}`,
		`{"id":"the-band","thread_name":"Call the band","updated_at":"2031-04-06T06:07:08Z"}`,
	}, "\n")+"\n"), 0o600)
	want := map[string]string{}
	for _, c := range []struct{ host, id, up, name, by, rows string }{
		{"claude", "a-chairs", "", "“Order the chairs” claude/a-chairs", "", `{"type":"custom-title","customTitle":"Chairs","sessionId":"a-chairs"}
{"type":"ai-title","aiTitle":"Seats for a wedding","sessionId":"a-chairs"}
{"type":"custom-title","customTitle":"Order the chairs","sessionId":"a-chairs"}
{"type":"ai-title","aiTitle":"Seats for a wedding","sessionId":"a-chairs"}`},
		{"claude", "b-guests", "a-chairs", "“Who sits where” claude/b-guests", "“Order the chairs” claude/a-chairs", `{"type":"ai-title","aiTitle":"Who sits where","sessionId":"b-guests"}`},
		{"claude", "c-flower", "a-chairs", "claude/c-flower", "“Order the chairs” claude/a-chairs", ccTyped("u1", `Their app writes {"type":"custom-title","customTitle":"Roses"} into its files`, time.Hour)},
		{"codex", "the-band", "", "“Call the band” codex/the-band", "", ""},
		{"codex", "the-wine", "the-band", "codex/the-wine", "“Call the band” codex/the-band", ""},
	} {
		want[c.name] = c.by
		change(c.host, c.id, func(s *State) {
			s.Root, s.Active, s.Record, s.Brief = root, time.Now(), records.put(c.id, c.rows), Brief{Want: "Take over the whole wedding", Size: "work", Bar: []Demand{{Must: "all of it is settled", There: "no"}}}
			if c.up != "" {
				s.Up = records.file(c.up)
			}
		})
	}
	got := map[string]string{}
	for _, p := range look(root).Sessions {
		got[p.Name] = p.From
	}
	if !maps.Equal(got, want) {
		t.Errorf("on the page:\n%q\nin the app:\n%q", got, want)
	}
}

// One part of the page that cannot be shown does not take the rest with it, and does not look as if the program were gone.
func TestPageInParts(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/1", Op{Do: "add", Name: "Harvest supper", State: "doing", Now: "soup is settled"})
	words := see(t, root, "", func(h http.Handler, mux *http.ServeMux) {
		mux.HandleFunc("GET /look", func(w http.ResponseWriter, r *http.Request) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			var all map[string]any
			json.Unmarshal(rec.Body.Bytes(), &all)
			all["Tally"] = 5
			json.NewEncoder(w).Encode(all)
		})
	})
	if !strings.Contains(words, "soup is settled") || !strings.Contains(words, "last heard") && !strings.Contains(words, "never been heard") || strings.Contains(words, "gone to sleep") || !strings.Contains(words, "could not be shown") {
		t.Error(words)
	}
}

// Sessions go on writing their records while no hook runs any more: that is not the same as nobody being at work.
func TestDeaf(t *testing.T) {
	root := project(t)
	cc, cx := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cc)
	t.Setenv("CODEX_HOME", cx)
	edit(t, root, "claude/1", Op{Do: "add", Name: "Harvest supper"})
	put := func(path, text string, ago time.Duration) {
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("{}\n"+text+"\n"), 0o600)
		os.Chtimes(path, time.Now().Add(-ago), time.Now().Add(-ago))
	}
	deaf := func() string {
		var d struct{ Deaf map[string]string }
		b, _ := json.Marshal(look(root))
		json.Unmarshal(b, &d)
		return fmt.Sprint(d.Deaf)
	}
	mine := filepath.Join(cc, "projects", ccFolder(root))
	today := filepath.Join(cx, "sessions", time.Now().Format("2006"), time.Now().Format("01"), time.Now().Format("02"))
	long := filepath.Join(cx, "sessions", "2020", "01", "02", "rollout-soup.jsonl") // a thread that has been open for a long time
	change("claude", "supper", func(s *State) { s.Root = root })
	change("codex", "soup", func(s *State) { s.Root, s.Record = root, long })
	hooked := func(ago time.Duration) {
		for _, h := range []string{"claude-supper.json", "codex-soup.json", "claude-a.json", "codex-1.json"} { // each record has its own
			change(strings.Split(h, "-")[0], strings.TrimSuffix(strings.Split(h, "-")[1], ".json"), func(*State) {})
			os.Chtimes(filepath.Join(liveDir(), h), time.Now().Add(-ago), time.Now().Add(-ago))
		}
	}
	const h = time.Hour
	typed := func(text, by string, ago time.Duration) string {
		return `{"type":"user","entrypoint":"` + by + `","timestamp":"` + time.Now().Add(-ago).UTC().Format(time.RFC3339) + `","origin":{"kind":"human"},"message":{"content":"` + text + `"}}`
	}
	soup := `{"type":"assistant","entrypoint":"cli","timestamp":"` + now() + `","message":{"content":[{"type":"tool_use","id":"t","name":"Write","input":{"file_path":"soup.md"}}]}}`
	bread := cxTyped("Then the bread")
	helper := `{"type":"session_meta","payload":{"id":"x","source":{"subagent":{"thread_spawn":{"depth":1}}}}}` + "\n" + strings.Repeat(`{"type":"world_state"}`+"\n", 5000) + bread
	for _, c := range []struct {
		what   string
		hook   time.Duration
		claude string
		at     time.Duration
		codex  string
		new    time.Duration
		old    time.Duration
		want   string
	}{
		{"nobody is at work", 5 * h, typed("Soup first", "cli", 5*h), 5 * h, bread, 6 * h, 6 * h, "map[]"},
		{"both are", 5 * h, soup, 0, bread, 0, 6 * h, "map[claude:just now codex:just now]"},
		{"in a thread from long ago", 5 * h, typed("Soup first", "cli", 5*h), 5 * h, bread, 6 * h, 0, "map[codex:just now]"},
		{"in two threads, and the page names the last", 5 * h, typed("Soup first", "cli", 5*h), 5 * h, bread, 2 * h, 0, "map[codex:just now]"},
		{"a script and a helper, whose hooks nobody hears", 5 * h, typed("Soup first", "sdk-cli", 0), 0, helper, 0, 6 * h, "map[]"},
		{"they do as they are told here, and the app has opened a thread", 5 * h, typed("Soup first", "cli", 5*h) + "\n" + typed("<command-name>/reload-plugins</command-name>", "cli", 0), 0, `{"type":"session_meta"}`, 0, 6 * h, "map[]"},
		{"the hooks run", time.Minute, soup, 0, bread, 0, 0, "map[]"},
		{"days ago, before it was put in", 100 * h, typed("Soup first", "cli", 50*h), 50 * h, bread, 50 * h, 50 * h, "map[]"},
	} {
		put(filepath.Join(mine, "a.jsonl"), c.claude, c.at)
		put(filepath.Join(today, "rollout-1.jsonl"), c.codex, c.new)
		put(filepath.Join(today, "rollout-2.jsonl"), `{"type":"session_meta"}`, c.new) // a new one where nothing has happened yet
		put(long, cxTyped("And no nuts"), c.old)
		hooked(c.hook)
		if got := deaf(); got != c.want {
			t.Errorf("%s: %s", c.what, got)
		}
	}
	hooked(5 * h)
	put(filepath.Join(mine, "a.jsonl"), soup, 0)
	for _, f := range []string{filepath.Join(today, "rollout-1.jsonl"), long} {
		put(f, bread, 6*h)
	}
	if words := see(t, root, "", nil); !strings.Contains(words, "Claude Code is at work, but agent-hub does not hear it") || !strings.Contains(words, "/reload-plugins") || strings.Contains(words, "Codex is at work") {
		t.Error(words)
	}
	os.WriteFile(offFile(), nil, 0o644)
	if got := deaf(); got != "map[]" {
		t.Error("they have switched it off themselves:", got)
	}
}

// Two turns in a row that end with the same error: the next one will too, and typing into it does not help.
func TestStuckSession(t *testing.T) {
	root := project(t)
	edit(t, root, "claude/1", Op{Do: "add", Name: "Speeches at the wedding"})
	const no = "Audio input is not supported"
	fail := func(text string) string {
		return `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"x","error":{"message":"` + text + `"}}}`
	}
	say := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Here is the first speech."}]}}`
	for what, c := range map[string]struct {
		rows  []string
		stuck bool
	}{
		"twice":                    {[]string{cxTyped("Write it down"), fail(no), cxTyped("Go on"), fail(no)}, true},
		"and they type once more":  {[]string{cxTyped("Write it down"), fail(no), cxTyped("Go on"), say, fail(no), cxTyped("Hello?")}, true},
		"once":                     {[]string{cxTyped("Write it down"), say, cxTyped("Go on"), fail(no)}, false},
		"two lines about one turn": {[]string{cxTyped("Write it down"), fail(no), fail(no)}, false},
		"two different ones":       {[]string{cxTyped("Write it down"), fail(no), cxTyped("Go on"), fail("overloaded")}, false},
		"it got over it":           {[]string{cxTyped("Write it down"), fail(no), cxTyped("Go on"), fail(no), cxTyped("Without the sound"), say}, false},
	} {
		change("codex", "s", func(s *State) { s.Root, s.Active, s.Record = root, time.Now(), cxSample(t, c.rows...) })
		if got := look(root).Sessions[0].Stuck; got != map[bool]string{true: no}[c.stuck] {
			t.Errorf("%s: %q", what, got)
		}
	}
	hour := time.Now().Add(-time.Hour)
	change("codex", "s", func(s *State) {
		s.Active, s.Record = hour, cxSample(t, cxTyped("a"), fail(no), cxTyped("b"), fail(no))
		os.Chtimes(s.Record, hour, hour)
	})
	if words := see(t, root, "", nil); !strings.Contains(words, "Its last two turns ended with the same error: “"+no) {
		t.Error("an hour later nobody sees it any more:", words)
	}
}

// They type into a session that fails at every turn. Nobody tells them there that it will hardly get over it: they are shown
// one line. The session gets nothing to read of it, and it costs no question.
func TestTheyTypeIntoAStuckSession(t *testing.T) {
	const no, late = "Audio input is not supported", "Overloaded, try again later"
	they := func(text string) any {
		return cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}}
	}
	it := func(text string, failed bool) any {
		return cxObject{"type": "assistant", "timestamp": now(), "isApiErrorMessage": failed, "message": cxObject{"content": []any{cxObject{"type": "text", "text": text}}}}
	}
	for what, c := range map[string]struct {
		rows  []any
		by    bool // the user typed what has arrived now
		stuck string
	}{
		"twice the same":     {[]any{they("Write down the speeches"), it(no, true), they("Go on"), it(no, true)}, true, no},
		"any other error":    {[]any{they("Write down the speeches"), it(late, true), they("Go on"), it(late, true)}, true, late},
		"a guest has mailed": {[]any{they("Write down the speeches"), it(no, true), they("Go on"), it(no, true)}, false, ""},
		"once":               {[]any{they("Write down the speeches"), it("Here is the first one.", false), they("Go on"), it(no, true)}, true, ""},
		"two different ones": {[]any{they("Write down the speeches"), it(no, true), they("Go on"), it(late, true)}, true, ""},
		"it only says so":    {[]any{they("What does it say?"), it(no, false), they("Once more"), it(no, false)}, true, ""},
		"it got over it":     {[]any{they("Write down the speeches"), it(no, true), they("Go on"), it(no, true), they("Without the sound"), it("Here they are.", false)}, true, ""},
	} {
		st := onStage(t)
		st.h.settle = func() string { return "Compacting is set up." }
		for _, r := range c.rows {
			st.line(r)
		}
		a := st.call("news", Call{User: c.by, Text: "Are you still there?"})
		st.busy.Wait()
		if shown := strings.Contains(a.Show, "“"+c.stuck+"”"); shown != (c.stuck != "") || !strings.HasPrefix(a.Show, "Compacting is set up.") || strings.Count(a.Show, "\n") != map[bool]int{true: 1}[shown] {
			t.Errorf("%s: they see %q", what, a.Show)
		}
		if out, _, _ := claudeAnswer(Call{Event: "news"}, a); a.Tell+a.Deny+a.Wake != "" || c.stuck != "" && strings.Count(string(out), c.stuck) != 1 {
			t.Errorf("%s: the session reads it: %+v %s", what, a, out)
		}
		if n := st.calls.Load(); n != 1 {
			t.Errorf("%s: %d questions for one message", what, n)
		}
	}

	st := onCodex(t)
	st.h.name = "codex"
	fail := cxObject{"type": "event_msg", "payload": cxObject{"type": "task_complete", "turn_id": "x", "error": cxObject{"message": late}}}
	for _, r := range []any{cxSaid(time.Now(), "Seat the guests"), fail, cxSaid(time.Now(), "Go on"), fail} {
		st.line(r)
	}
	if a := st.call("news", Call{User: true, Text: "Hello?"}); !strings.Contains(a.Show, "“"+late+"”") {
		t.Errorf("on Codex nobody tells them: %+v", a)
	}
}

// No hook runs in one session, and another one on this computer is heard.
func TestDeafBesideOthers(t *testing.T) {
	root, cc := project(t), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cc)
	t.Setenv("CODEX_HOME", filepath.Join(cc, "none"))
	edit(t, root, "claude/1", Op{Do: "add", Name: "Harvest supper"})
	mine := filepath.Join(cc, "projects", ccFolder(root))
	os.MkdirAll(mine, 0o755)
	os.WriteFile(filepath.Join(mine, "mute.jsonl"), []byte("{}\n"+`{"type":"user","entrypoint":"cli","timestamp":"`+now()+`","origin":{"kind":"human"},"message":{"content":"Soup first"}}`+"\n"), 0o600)
	change("claude", "elsewhere", func(s *State) { s.Root = t.TempDir() })
	if look(root).Deaf["claude"] == "" {
		t.Error("nobody hears that session, and the page does not say so")
	}
}
