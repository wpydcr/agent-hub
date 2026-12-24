package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func call(t *testing.T, h http.Handler, method, url, ctype, body string, v any) int {
	t.Helper()
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r.Host = "127.0.0.1:8766"
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if v != nil {
		json.Unmarshal(w.Body.Bytes(), v)
	}
	return w.Code
}

func jsonBody(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestSaveGlobalWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		blocked int
		absent  bool
	}{
		{"第一份只读", 0, false},
		{"第二份只读", 1, false},
		{"第一份原本不存在", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("USERPROFILE", home)
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
			t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
			paths := globalPaths()
			for i, p := range paths {
				if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
					t.Fatal(err)
				}
				if i == 0 && tc.absent {
					continue
				}
				if err := os.WriteFile(p, []byte("共同旧值\n"), 0o666); err != nil {
					t.Fatal(err)
				}
			}
			g := readGlobal()
			if err := os.Chmod(paths[tc.blocked], 0o444); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(paths[tc.blocked], 0o666) })
			current, err := saveGlobal("共同新值\n", g.Hash)
			if err == nil || current.Hash != g.Hash || readGlobal().Hash != g.Hash {
				t.Fatalf("保存失败留下半写：err=%v first=%q second=%q", err, readView(paths[0]).Text, readView(paths[1]).Text)
			}
			for i, p := range paths {
				if i == 0 && tc.absent {
					if _, err := os.Stat(p); !os.IsNotExist(err) {
						t.Fatalf("原本不存在的文件未移除：%v", err)
					}
				} else if readFile(t, p) != "共同旧值\n" || readFile(t, p+".bak") != "共同旧值\n" {
					t.Fatal("旧内容或备份丢失")
				}
				if staged, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".agent-hub-*")); len(staged) != 0 {
					t.Fatalf("暂存文件未清理：%v", staged)
				}
			}
		})
	}
}

func TestSaveGlobalPrepareFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	paths := globalPaths()
	if err := os.MkdirAll(filepath.Dir(paths[0]), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[0], []byte("旧内容\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	g := readGlobal()
	if _, err := saveGlobal("新内容", g.Hash); err == nil || readGlobal().Hash != g.Hash {
		t.Fatalf("准备第二份失败时修改了目标：%v", err)
	}
	if staged, _ := filepath.Glob(filepath.Join(filepath.Dir(paths[0]), ".agent-hub-*")); len(staged) != 0 {
		t.Fatalf("准备失败后暂存文件未清理：%v", staged)
	}
}

func TestCommitGlobalsFailurePositions(t *testing.T) {
	for failAt := 0; failAt < 3; failAt++ {
		t.Run(string(rune('0'+failAt)), func(t *testing.T) {
			dir := t.TempDir()
			var writes []globalWrite
			for i := 0; i < 3; i++ {
				p := filepath.Join(dir, string(rune('a'+i)))
				if err := os.WriteFile(p, []byte("旧"), 0o666); err != nil {
					t.Fatal(err)
				}
				if i != failAt {
					if err := os.WriteFile(p+".stage", []byte("新"), 0o666); err != nil {
						t.Fatal(err)
					}
				}
				writes = append(writes, globalWrite{path: p, temp: p + ".stage", old: []byte("旧"), existed: true})
			}
			if err := commitGlobals(writes); err == nil {
				t.Fatal("应报告缺失的暂存文件")
			}
			for _, w := range writes {
				if readFile(t, w.path) != "旧" {
					t.Fatalf("第 %d 处提交失败后未恢复 %s", failAt, w.path)
				}
			}
		})
	}
}

func TestCommitGlobalsRestoreFailure(t *testing.T) {
	dir := t.TempDir()
	var writes []globalWrite
	for i := 0; i < 3; i++ {
		p := filepath.Join(dir, string(rune('a'+i)))
		for _, name := range []string{p, p + ".bak"} {
			if err := os.WriteFile(name, []byte("旧"), 0o666); err != nil {
				t.Fatal(err)
			}
		}
		if i < 2 {
			if err := os.WriteFile(p+".stage", []byte("新"), 0o666); err != nil {
				t.Fatal(err)
			}
		}
		writes = append(writes, globalWrite{path: p, temp: p + ".stage", old: []byte("旧"), existed: true})
	}
	// 提交后第二份变成只读；第三份提交失败时，第二份无法恢复。
	if err := os.Chmod(writes[1].temp, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(writes[1].path, 0o666) })
	err := commitGlobals(writes)
	if err == nil || !strings.Contains(err.Error(), "恢复 "+writes[1].path+" 失败") || !strings.Contains(err.Error(), writes[1].path+".bak") || !strings.Contains(err.Error(), "保存 "+writes[2].path) {
		t.Fatalf("未同时报告提交和恢复错误及备份位置：%v", err)
	}
	if readFile(t, writes[0].path) != "旧" || readFile(t, writes[1].path) != "新" || readFile(t, writes[2].path) != "旧" || readFile(t, writes[1].path+".bak") != "旧" {
		t.Fatal("恢复失败后未保留真实状态及备份，或跳过了其他目标的恢复")
	}
}

func TestWeb(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	proj := t.TempDir()
	mustRun(t, proj, "init")
	mustRun(t, proj, "new", "-", "甲")
	mustRun(t, proj, "new", "A", "乙")
	mustRun(t, proj, "set", "A1", "--status", "已完成", "--summary", "乙做完了")

	// 会话开始钩子把项目记进 projects.json，重复开始不重复记
	sessionStart(strings.NewReader(jsonBody(map[string]string{"cwd": proj})), "", &strings.Builder{})
	sessionStart(strings.NewReader(jsonBody(map[string]string{"cwd": filepath.Join(proj, ".agent")})), "", &strings.Builder{})
	if ps := loadProjects(); len(ps) != 1 || ps[0] != proj {
		t.Fatalf("projects.json: %v", ps)
	}
	// 同一目录写成正斜杠也不重复记；旧版已记下的重复，读出来只算一个
	rememberProject(filepath.ToSlash(proj))
	if b, _ := os.ReadFile(filepath.Join(home, "hub", "projects.json")); strings.Count(string(b), `"`) != 2 {
		t.Fatalf("斜杠不同记成两个: %s", b)
	}
	os.WriteFile(filepath.Join(home, "hub", "projects.json"), []byte(jsonBody([]string{filepath.ToSlash(proj), proj})), 0o666)
	if ps := loadProjects(); len(ps) != 1 || ps[0] != proj {
		t.Fatalf("已有的重复没去掉: %v", ps)
	}

	h := webHandler()
	if call(t, h, "GET", "/", "", "", nil) != 200 {
		t.Fatal("首页打不开")
	}
	var ps []webProject
	call(t, h, "GET", "/api/projects", "", "", &ps)
	if len(ps) != 1 || len(ps[0].Nodes) != 2 || ps[0].Nodes[1].Parent != ps[0].Nodes[0].Name || ps[0].Nodes[1].Meta["status"] != "已完成" || ps[0].Nodes[1].Ago != "刚刚" {
		t.Fatalf("项目视图: %+v", ps)
	}
	var node fileView
	call(t, h, "GET", "/api/node?project="+proj+"&name="+ps[0].Nodes[1].Name, "", "", &node)
	if !strings.Contains(node.Text, "summary: 乙做完了") {
		t.Fatalf("节点详情: %q", node.Text)
	}
	if call(t, h, "GET", "/api/node?project="+home+"&name=x", "", "", nil) != 404 {
		t.Fatal("不在 projects.json 里的目录应读不到")
	}

	// 改 goal：带读取时的哈希就保存
	goal := filepath.Join(proj, ".agent", "goal.md")
	if code := call(t, h, "POST", "/api/file", "application/json", jsonBody(map[string]string{"Project": proj, "File": ".agent/goal.md", "Text": "# 项目目标\n新目标\n", "Hash": ps[0].Files[".agent/goal.md"].Hash}), nil); code != 200 || readFile(t, goal) != "# 项目目标\n新目标\n" {
		t.Fatalf("保存 goal: %d %q", code, readFile(t, goal))
	}
	// 项目规则存在项目根的 AGENTS.md
	if code := call(t, h, "POST", "/api/file", "application/json", jsonBody(map[string]string{"Project": proj, "File": "AGENTS.md", "Text": "# 项目规则\n- 规则甲\n", "Hash": ps[0].Files["AGENTS.md"].Hash}), nil); code != 200 || readFile(t, filepath.Join(proj, "AGENTS.md")) != "# 项目规则\n- 规则甲\n" {
		t.Fatalf("保存 AGENTS.md: %d", code)
	}
	// 外面改了 lessons.md 之后再从网页保存：拒绝，外面的内容还在
	lessons := filepath.Join(proj, ".agent", "lessons.md")
	os.WriteFile(lessons, []byte("外面写的\n"), 0o666)
	var conflict struct {
		Error   string
		Current fileView
	}
	if code := call(t, h, "POST", "/api/file", "application/json", jsonBody(map[string]string{"Project": proj, "File": ".agent/lessons.md", "Text": "网页写的\n", "Hash": ps[0].Files[".agent/lessons.md"].Hash}), &conflict); code != 409 || conflict.Current.Text != "外面写的\n" || readFile(t, lessons) != "外面写的\n" {
		t.Fatalf("应拒绝覆盖: %d %+v", code, conflict)
	}
	// 外部 Host、text/plain、不在列表里的文件名：都拒绝，文件不变
	r := httptest.NewRequest("POST", "/api/file", strings.NewReader(jsonBody(map[string]string{"Project": proj, "File": ".agent/goal.md", "Text": "x", "Hash": hashOf([]byte(readFile(t, goal)))})))
	r.Host, r.Header["Content-Type"] = "evil.example:8766", []string{"application/json"}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 || call(t, h, "POST", "/api/file", "text/plain", jsonBody(map[string]string{"Project": proj, "File": ".agent/goal.md", "Text": "x", "Hash": hashOf([]byte(readFile(t, goal)))}), nil) != 403 ||
		call(t, h, "POST", "/api/file", "application/json", jsonBody(map[string]string{"Project": proj, "File": "../x.md", "Text": "x"}), nil) != 400 ||
		readFile(t, goal) != "# 项目目标\n新目标\n" {
		t.Fatal("外部 Host / text/plain / 非法文件名应被拒绝且文件不变")
	}

	// 全局规则：按行取最长公共前缀；保存后两份共同部分相同，独有部分不变，各有 .bak
	cl, cx := filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".codex", "AGENTS.md")
	os.MkdirAll(filepath.Dir(cl), 0o777)
	os.MkdirAll(filepath.Dir(cx), 0o777)
	os.WriteFile(cl, []byte("共同1\n共同2\nClaude 独有\n"), 0o666)
	os.WriteFile(cx, []byte("共同1\n共同2\nCodex 独有\n第二行\n"), 0o666)
	var g globalView
	call(t, h, "GET", "/api/global", "", "", &g)
	if g.Text != "共同1\n共同2\n" || g.SharedLines != 2 || g.TailLines != [2]int{1, 2} {
		t.Fatalf("拆分: %+v", g)
	}
	if code := call(t, h, "POST", "/api/global", "application/json", jsonBody(map[string]string{"Text": "新共同", "Hash": g.Hash}), &g); code != 200 {
		t.Fatalf("保存全局: %d", code)
	}
	if readFile(t, cl) != "新共同\nClaude 独有\n" || readFile(t, cx) != "新共同\nCodex 独有\n第二行\n" || readFile(t, cl+".bak") != "共同1\n共同2\nClaude 独有\n" || readFile(t, cx+".bak") != "共同1\n共同2\nCodex 独有\n第二行\n" {
		t.Fatalf("全局写入: %q %q", readFile(t, cl), readFile(t, cx))
	}
	os.WriteFile(cx, []byte("别人改了\n"), 0o666)
	if call(t, h, "POST", "/api/global", "application/json", jsonBody(map[string]string{"Text": "再改", "Hash": g.Hash}), nil) != 409 || readFile(t, cl) != "新共同\nClaude 独有\n" || readFile(t, cx) != "别人改了\n" {
		t.Fatal("全局文件被改过应拒绝，两份都不写")
	}

	// 桌面快捷方式放到临时主目录的桌面
	lnk := filepath.Join(home, "Desktop", "Agent Hub.lnk")
	os.MkdirAll(filepath.Dir(lnk), 0o777)
	t.Setenv("OneDrive", "")
	path := os.Getenv("PATH")
	t.Setenv("PATH", "") // 起 PowerShell 就报错：桌面没有快捷方式时钩子不起它（A19c 第 5 条）
	if err := makeShortcut(io.Discard, true); err != nil {
		t.Fatalf("桌面没有快捷方式仍起 PowerShell：%v", err)
	}
	t.Setenv("PATH", path)
	if _, err := os.Stat(lnk); err == nil {
		t.Fatal("会话开始钩子不该新建快捷方式")
	}
	if err := makeShortcut(&strings.Builder{}, false); err != nil {
		t.Fatal(err)
	}
	// 目标被删（插件更新清掉旧缓存）后，钩子改指当前 exe
	shortcut := func(s string) string {
		b, _ := exec.Command("powershell", "-NoProfile", "-Command", "$s=(New-Object -ComObject WScript.Shell).CreateShortcut('"+lnk+"'); "+s).Output()
		return strings.TrimSpace(string(b))
	}
	shortcut("$s.TargetPath='" + filepath.Join(home, "gone.exe") + "'; $s.Save()")
	makeShortcut(io.Discard, true)
	if exe, _ := os.Executable(); !strings.EqualFold(shortcut("$s.TargetPath"), exe) {
		t.Fatalf("快捷方式目标 %q，应为 %q", shortcut("$s.TargetPath"), exe)
	}
}
