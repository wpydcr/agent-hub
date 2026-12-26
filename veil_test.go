package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Keys and passwords as people really write them down, and what only looks like one. None is shaped like
// the keys of a real vendor: GitHub takes that for a real one and refuses the push.
func TestVeil(t *testing.T) {
	for in, secret := range map[string]string{
		"the shop's password: tulip-7":                                        "tulip-7",
		"PASSWORD = basil99":                                                  "basil99",
		"Passwd: Kiosk":                                                       "Kiosk",
		"后台密码是 daffodil":                                                      "daffodil",
		"口令：open;sesame":                                                      "open",
		"账号密码：mia tulip":                                                      "tulip",
		"账号密码：admin01 Rose4711，先登录再改首页":                                       "Rose4711",
		"账号/密码：mia / tulip7":                                                  "tulip7",
		"账号密码：\nmia\ntulip7":                                                  "tulip7",
		"账号密码：qwe482913":                                                      "qwe482913",
		"账号密码：qwe qwe482913":                                                  "qwe482913",
		"账号密码都是 qwe482913":                                                    "qwe482913",
		"账号：qwe482913 密码：qwe482913":                                           "qwe482913",
		"login and password: qwe482913":                                       "qwe482913",
		"用户名密码 qwe482913，登进去看":                                                "qwe482913",
		"密码改成 tulip7 了":                                                       "tulip7",
		"密码（后台）：tulip":                                                        "tulip",
		"密码123456":                                                            "123456",
		"APIKEY：Zk4v-Qm2L":                                                    "Zk4v",
		"password for the till: tulip":                                        "tulip",
		"The password for the till is rose47, open at nine":                   "rose47",
		"password hunter22 for the till":                                      "hunter22",
		"account: mia tulip7":                                                 "tulip7",
		"token=ab12cd34ef":                                                    "ab12cd34ef",
		"密钥 zx90-qw12-er56":                                                   "zx90-qw12-er56",
		`{"password": "my tulip dress", "user": "mia"}`:                       "dress",
		`curl -d "{\"password\":\"tulip\"}" http://localhost:8080/login`:      "tulip",
		"curl -u mia:tulip https://example.org":                               "tulip",
		"<password>tulip</password>":                                          "tulip",
		"| 密码 | tulip |":                                                      "tulip",
		"use till-live-Zk4v9Qm2Lx8Rt6Wp1Ns7Yb3Hc_0a-Q for the menu":           "Zk4v9Qm2Lx8Rt6Wp1Ns7Yb3Hc",
		"till_QwErTyUiOpAsDfGhJkLzXcVbNm":                                     "QwErTyUiOpAsDfGhJkLzXcVbNm",
		"curl -H 'Authorization: Basic bWlhOnR1bGlw'":                         "bWlhOnR1bGlw",
		"postgres://baker:oven@db.example.org/orders":                         "oven",
		"-----BEGIN PRIVATE KEY-----\nMII/ab/cd\n-----END PRIVATE KEY-----\n": "MII/ab",
	} {
		out := veil(in)
		if strings.Contains(out, secret) || !strings.Contains(out, leftOut) {
			t.Errorf("%q went out as %q", in, out)
		}
		if again := veil(out); again != out {
			t.Errorf("not the same the second time: %q, %q", out, again)
		}
	}
	for _, s := range []string{
		"The key points are in menu.md, page 12. Keep them.",
		"The password is wrong when I log in. Fix the page by 2031-04-05, not later.",
		"Password rules: minimum 12 characters, one digit.\nPasswords:\n- must be long",
		"密码登录的页面要简单一点，忘记密码的入口放在右边。至少 8 位，错误 5 次锁定 1800 秒，密钥长度至少 2048 位",
		"密码要改得长一点，账号密码登录的页面分成 page1 和 page2",
		"Build the password reset page, then the page for login and password. Both are required.",
		"token 上限 400000，API key 方案用 example-large-5-6，把令牌用量降到 200000 以下",
		"key: Ctrl+Shift+F12, key: PageDown, cookies: no nuts, 200 g flour",
		"PASSWORD=<your password>\nTOKEN=${TOKEN}\npassword: ${DB_PASSWORD}",
		"The key is in C:\\shop\\Menu2031b\\key.txt",
		"Compact at 400000 tokens, max_tokens: 400000",
		"D:\\shop\\2031\\price-list-2031-04-05.xlsx, 12 rows, 3400.50 in total",
		"commit a1b2c3d, a906300c2719874d4a3cd98d2d159924e2b5c19d, session 01900000-aaaa-7bbb-8ccc-0123456789ab",
		"https://example.org/recipes/sourdough?page=2#step-3 http://localhost:8080/orders",
		"--- PASS: TestTheWholeBakeryOpensOnTime internationalization 12345678901234567890123",
		"他要的是：token 用量降一半，secret santa 的名单周五定",
	} {
		if out := veil(s); out != s {
			t.Errorf("%q became %q", s, out)
		}
	}
}

// The second time it stands somewhere with nothing beside it that says what it is.
func TestVeilElsewhere(t *testing.T) {
	evs := []Event{
		{Kind: "user", Text: "账号密码：mia tulip7。首页放郁金香"},
		{Kind: "run", Text: "python open.py mia tulip7", Note: "try tulip7", Out: "mia/tulip7 is in"},
		{Kind: "report", Text: "I am in with tulip7, and the tulips are on the front page"},
	}
	hide(evs)
	for _, e := range evs {
		if all := e.Text + e.Note + e.Out; strings.Contains(all, "tulip7") || !strings.Contains(all, leftOut) {
			t.Error(all)
		}
	}
	if !strings.Contains(evs[0].Text, "首页放郁金香") || !strings.Contains(evs[2].Text, "the tulips are on") {
		t.Error(evs)
	}
}

// A file they named counts as what they said, unless it is there for the key in it.
func TestVeiledFiles(t *testing.T) {
	dir := t.TempDir()
	brief := strings.Repeat("Three tiers, no nuts, white icing. ", 60) + "The oven's password: basil99"
	for name, text := range map[string]string{"key.txt": "tulips", "till.txt": "Zk4v9Qm2Lx8Rt6Wp1Ns7Yb3Hc", "cake.md": brief, "short.md": "No nuts.", "door.md": "Ring twice.\npassword: rose\nMind the cat."} {
		os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)
	}
	in := veil(Material{Dir: dir, Events: []Event{{Kind: "user", Text: "The key is in key.txt, what I want is in cake.md and short.md\nThe till is till.txt\nThe door has a password, see door.md"}}}.text(atNews))
	for _, no := range []string{"tulips", "Zk4v9", "basil99", "rose"} {
		if strings.Contains(in, no) {
			t.Error("shown:", no)
		}
	}
	for _, yes := range []string{"Three tiers", "No nuts.", "Mind the cat."} {
		if !strings.Contains(in, yes) {
			t.Error("kept from the outsider:", yes)
		}
	}
	if strings.Count(in, "not shown to you") != 1 {
		t.Error(in)
	}
}

// Nothing that goes out and nothing that is written down has the password in it.
func TestNoSecretLeaves(t *testing.T) {
	st := onStage(t)
	st.reply.Store(moveBrief)
	line := func(text string) {
		st.line(cxObject{"type": "user", "timestamp": now(), "origin": cxObject{"kind": "human"}, "message": cxObject{"content": text}})
	}
	os.WriteFile(filepath.Join(st.root, "alarm.md"), []byte("# The alarm\npassword: basil99\nIt rings after ten seconds."), 0o600)
	const said = "We have to open by March. The alarm's password: basil99, more in alarm.md"
	line(said)
	st.call("news", Call{User: true, Text: said})
	st.write("todo.md")
	st.line(cxObject{"type": "assistant", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_use", "id": "c1", "name": "Bash", "input": cxObject{"command": "cat alarm.txt"}}}}})
	st.line(cxObject{"type": "user", "timestamp": now(), "message": cxObject{"content": []any{cxObject{"type": "tool_result", "tool_use_id": "c1", "content": "password=basil99"}}}})
	for _, f := range []func(){
		func() {},
		func() { st.call("stop", Call{Text: "The alarm is set."}) },
		func() {
			change("claude", "s1", func(s *State) { s.acts() })
			edit(t, st.root, "you", Op{Do: "add", ID: "d", Name: "Door", Now: "the door's password: basil99"}) // a person may put it there
			st.reply.Store(`{"ops": [{"do": "add", "id": "A", "name": "Alarm", "state": "works"}], "keep": ["We have to open by March. The alarm's password: ‹left out›"]}`)
			growNow(st.h, "s1")
		},
	} {
		if f(); strings.Contains(st.asked.Load().(string), "basil99") || !strings.Contains(st.asked.Load().(string), "open by March") {
			t.Error("it went out:", st.asked.Load())
		}
	}
	os.RemoveAll(treeDir(st.root))
	helper := gate(st.h, Call{Event: "helper", Session: "s1", Agent: "a1"}).Tell
	kept, _ := slurp(wordsFile())
	state, _ := slurp(statePath("claude", "s1"))
	for what, text := range map[string]string{"a helper": helper, "the words kept for good": string(kept), "the state": string(state)} {
		if strings.Contains(text, "basil99") || !strings.Contains(text, "open by March") {
			t.Error(what, text)
		}
	}
}

// A letter stays on the disk until it has been thought through.
func TestNoSecretInALetter(t *testing.T) {
	st := onCodex(t)
	st.reply.Store(dinnerBrief)
	ask, seen := st.h.ask, ""
	st.h.ask = func(ctx context.Context, s State, model, effort, in string) (string, error) {
		b, _ := slurp(statePath("claude", "s1"))
		seen = string(b)
		return ask(ctx, s, model, effort, in)
	}
	st.call("start", Call{})
	st.letter("Plan the wedding dinner. The cellar's password: basil99")
	if st.write("menu.md"); strings.Contains(seen, "basil99") || !strings.Contains(seen, "Plan the wedding dinner") {
		t.Error(seen)
	}
}

// What they typed while no hook was there to hear it and a command that is still going are written down like all the rest.
func TestNoSecretIsWrittenDown(t *testing.T) {
	st := onStage(t)
	st.call("news", Call{User: true, Text: "Print the flyer."})
	st.ran("ls", "flyer.pdf")
	st.call("batch", Call{})
	at := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	st.line(cxObject{"type": "user", "timestamp": at, "origin": cxObject{"kind": "human"}, "message": cxObject{"content": "The password for the till is rose47, and print the prices too."}})
	st.call("batch", Call{})
	st.call("batch", Call{})
	if n := strings.Count(fmt.Sprint(st.state().Said), "the prices"); n != 1 {
		t.Error("the same words are taken for", n)
	}
	st.call("stop", Call{Text: "It prints.", Running: []Job{{What: "till --password tulip7 --watch"}}})
	b, _ := os.ReadFile(statePath("claude", "s1"))
	for _, secret := range []string{"rose47", "tulip7"} {
		if strings.Contains(string(b), secret) {
			t.Error("written down with the rest:", secret)
		}
	}
	for _, rest := range []string{"print the prices too", "--watch"} {
		if !strings.Contains(string(b), rest) {
			t.Error("not written down at all:", rest)
		}
	}
}
