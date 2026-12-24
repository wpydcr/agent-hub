package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var testHome string // TestMain 给所有测试用的临时目录

// 任何测试都写不到真实的 ~/.claude、~/.codex、~/.agent-hub。TestMain 少隔离一个变量，这里就红。
func TestHomesIsolated(t *testing.T) {
	keys := []string{"HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "AGENT_HUB_HOME"}
	for _, key := range keys {
		if testHome == "" || !strings.HasPrefix(os.Getenv(key), testHome) {
			t.Errorf("%s 没有指到测试的临时目录", key)
		}
	}
	for _, key := range keys[2:] { // 有的测试清空它们，清空后也不能落到真实目录
		t.Setenv(key, "")
	}
	for _, dir := range []string{globalPaths()[0], codexHome(), hubHome()} {
		if !strings.HasPrefix(dir, testHome) {
			t.Error("清空变量后落到了临时目录以外")
		}
	}
	// codex 自己找主目录时不看上面这些变量：起它时要明写
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho \"$CODEX_HOME\" > \"$0.txt\"\n"), 0o777)
	os.WriteFile(filepath.Join(bin, "codex.cmd"), []byte("@echo %CODEX_HOME%>\"%~dp0codex.txt\"\r\n"), 0o777)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	codexAppServer(30 * time.Second)
	if got := strings.TrimSpace(readFile(t, filepath.Join(bin, "codex.txt"))); got != codexHome() {
		t.Errorf("起 codex 时没指定目录：%q", got)
	}
}

// 两端的配置目录和状态都换成空的临时目录，返回两份设置的路径
func compactHome(t *testing.T) (claude, codex string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "中文 空格")
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
		os.MkdirAll(filepath.Join(home, key), 0o777)
	}
	return filepath.Join(home, "CLAUDE_CONFIG_DIR", "settings.json"), filepath.Join(home, "CODEX_HOME", "config.toml")
}

// 起真的程序跑会话开始钩子，返回会话收到的文字
func startHook(t *testing.T, tool, root string, extra map[string]any) string {
	t.Helper()
	if tool == "codex" {
		return nativeContext(nativeHook(t, root, "SessionStart", extra))
	}
	input := map[string]any{"cwd": root, "session_id": "claude-start"}
	for key, value := range extra {
		input[key] = value
	}
	cmd := exec.Command(os.Args[0], "hook", "session-start")
	cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
	cmd.Stdin = strings.NewReader(jsonBody(input))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

const compactSaid = "token 自动压缩"

// 只换该换的值，其余逐字节不变，说出原来的数；写成以后用户怎么改都不动
func TestCompactClaude(t *testing.T) {
	const missing = "（没有这个文件）"
	for _, c := range []struct{ name, before, after, was string }{
		{"缺文件", missing, "{\n  \"autoCompactWindow\": 400000}\n", "原来 没设"},
		{"缺键", "\ufeff{\r\n\t\"env\": {\"A\":\"\\u4e2d<&>\"},\r\n\t\"n\":12345678901234567890 \r\n}\r\n",
			"\ufeff{\n  \"autoCompactWindow\": 400000,\r\n\t\"env\": {\"A\":\"\\u4e2d<&>\"},\r\n\t\"n\":12345678901234567890 \r\n}\r\n", "原来 没设"},
		{"更大、按模型写的", `{"modelSettings":{"m-a":{"autoCompactWindow":200000,"z":1},"m-b":{"autoCompactWindow":"auto"},"m-c":{"autoCompactWindow":"auto"}},"x":[1, 2],"autoCompactWindow" : 1000000 }`,
			`{"modelSettings":{"m-a":{"autoCompactWindow":400000,"z":1},"m-b":{"autoCompactWindow":400000},"m-c":{"autoCompactWindow":400000}},"x":[1, 2],"autoCompactWindow" : 400000 }`, `原来 200000 "auto" 1000000`},
		{"已对", `{"autoCompactWindow": 400000}`, `{"autoCompactWindow": 400000}`, ""},
	} {
		p, _ := compactHome(t)
		if c.before != missing {
			os.WriteFile(p, []byte(c.before), 0o600)
		}
		if startHook(t, "claude", t.TempDir(), map[string]any{"agent_id": "sub"}); c.before != missing && readFile(t, p) != c.before {
			t.Fatalf("%s：子代理启动也改了设置", c.name)
		}
		out := startHook(t, "claude", t.TempDir(), nil)
		if got := readFile(t, p); got != c.after || strings.Contains(out, compactSaid) != (c.was != "") || !strings.Contains(out, c.was) || !strings.Contains(out, "未关联项目") {
			t.Fatalf("%s：%q\n%s", c.name, got, out)
		}
		for _, mine := range []string{`{"autoCompactWindow":250000}`, `{}`} {
			os.WriteFile(p, []byte(mine), 0o600)
			if out := startHook(t, "claude", t.TempDir(), nil); readFile(t, p) != mine || strings.Contains(out, compactSaid) {
				t.Fatalf("%s：动了用户后来改的值：%s", c.name, readFile(t, p))
			}
		}
	}
	// 坏文件不碰，只说一次；修好后照写
	p, _ := compactHome(t)
	for i, bad := range []string{`{"autoCompactWindow": 1,`, "", "[]"} {
		os.WriteFile(p, []byte(bad), 0o600)
		if out := startHook(t, "claude", t.TempDir(), nil); readFile(t, p) != bad || strings.Contains(out, "不是有效的 JSON") != (i == 0) {
			t.Fatalf("坏文件 %q：%s\n%s", bad, readFile(t, p), out)
		}
	}
	os.WriteFile(p, []byte(`{}`), 0o600)
	if startHook(t, "claude", t.TempDir(), nil); !strings.Contains(readFile(t, p), "400000") {
		t.Fatal("没写成过一次，以后就不再试")
	}
}

func TestReplaceConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "真文件.json")
	os.WriteFile(file, []byte("旧"), 0o640)
	path := filepath.Join(dir, "settings.json")
	linked := os.Symlink(file, path) == nil
	if !linked { // Windows 上没有建链接的权限
		path = file
	}
	if err := replaceConfig(path, []byte("旧"), []byte("新")); err != nil || readFile(t, file) != "新" {
		t.Fatalf("没换掉：%v", err)
	}
	if st, _ := os.Lstat(path); linked && st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("符号链接变成了普通文件")
	}
	if st, _ := os.Stat(file); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Fatalf("权限变了：%v", st.Mode())
	}
	if replaceConfig(path, []byte("旧"), []byte("更新")) == nil || readFile(t, file) != "新" {
		t.Fatal("读出以后又被改过，仍盖掉了")
	}
	os.Chmod(file, 0o440)
	defer os.Chmod(file, 0o640)
	if err := replaceConfig(path, []byte("新"), []byte("更新")); err == nil || err.Error() != "文件是只读的" || readFile(t, file) != "新" {
		t.Fatalf("只读的文件也改了：%v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Fatalf("留下了临时文件：%v", left)
	}
}

// 用真实 codex app-server、隔离的 CODEX_HOME；PATH 上没有 codex 时跳过。写完由另一个 app-server 读回合并后的值
func TestCompactCodex(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("PATH 上没有 codex")
	}
	model := func(slug string, window, max int) string {
		return fmt.Sprintf(`{"slug":%q,"context_window":%d,"max_context_window":%d}`, slug, window, max)
	}
	small, big, low := model("m-small", 272000, 872000), model("m-big", 500000, 872000), model("m-low", 200000, 200000)
	const tail = "\nnotify = [\"a\"] # 说明\n\n# 注释\n[projects.'x y']\ntrust_level = \"trusted\"\n"
	const costly, stuck = "更费额度", "窗口没有调大"
	for _, c := range []struct {
		name, before, models string
		limit, window        int
		say                  string // 空：不出声
	}{
		{"没设", "model = \"m-small\"" + tail, small + "," + big, 400000, 500000, costly},
		{"没写模型", tail, small, 400000, 500000, costly},
		{"更大，窗口够", "model = \"m-new\"\nmodel_auto_compact_token_limit = 800_000\nmodel_context_window = 1000000" + tail, small, 400000, 1000000, "原来 800000"},
		{"已对", "model = \"m-big\"\nmodel_auto_compact_token_limit = 400_000\nmodel_context_window = 500000" + tail, small + "," + big, 400000, 500000, ""},
		{"所用模型默认窗口够", "model = \"m-big\"\nmodel_auto_compact_token_limit = 400000" + tail, small + "," + big, 400000, 500000, costly},
		{"有模型撑不住", "model = \"m-small\"" + tail, small + "," + low, 400000, 0, stuck},
		{"模型不在清单里", "model = \"m-new\"" + tail, small, 400000, 0, stuck},
		{"没有清单", tail, "", 400000, 0, stuck},
		{"自定义供应商", "model = \"m-small\"\nmodel_provider = \"mine\"\n[model_providers.mine]\nname = \"mine\"\nbase_url = \"http://127.0.0.1:1\"\n", small, 400000, 0, stuck},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, p := compactHome(t)
			os.WriteFile(p, []byte(c.before), 0o600)
			os.WriteFile(filepath.Join(filepath.Dir(p), "models_cache.json"), []byte(`{"models":[`+c.models+`]}`), 0o600)
			out := startHook(t, "codex", t.TempDir(), nil)
			call, stop, err := codexAppServer(30 * time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			var r struct {
				Config struct {
					Window int `json:"model_context_window"`
					Limit  int `json:"model_auto_compact_token_limit"`
				}
			}
			if err := call("config/read", map[string]any{}, &r); err != nil || r.Config.Limit != c.limit || r.Config.Window != c.window {
				t.Fatalf("合并后的值 %+v：%v\n%s\n%s", r.Config, err, readFile(t, p), out)
			}
			if strings.Contains(out, compactSaid) != (c.say != "") || !strings.Contains(out, c.say) || strings.Contains(out, costly) != (c.say == costly) {
				t.Fatalf("说的不对：%s", out)
			}
			for _, l := range strings.Split(c.before, "\n") { // 别的内容不动
				if !strings.HasPrefix(l, "model_auto") && !strings.HasPrefix(l, "model_context") && !strings.Contains(readFile(t, p), l) {
					t.Fatalf("少了 %q：%s", l, readFile(t, p))
				}
			}
			os.WriteFile(p, []byte(c.before), 0o600) // 用户后来自己改回去
			if out := startHook(t, "codex", t.TempDir(), nil); readFile(t, p) != c.before || strings.Contains(out, compactSaid) {
				t.Fatalf("动了用户后来改的值：%s", readFile(t, p))
			}
		})
	}
}

// Codex 一直不回应：注入照样完整送到，总耗时不超过 6 秒（自定；宿主 10 秒杀掉钩子）
func TestCompactHungCodex(t *testing.T) {
	_, p := compactHome(t)
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o777)
	os.WriteFile(filepath.Join(bin, "codex.cmd"), []byte("@ping -n 30 127.0.0.1 >nul\r\n"), 0o777)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := t.TempDir()
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "整理报表")
	begin := time.Now()
	got := startHook(t, "codex", root, nil)
	if d := time.Since(begin); d > 6*time.Second || !strings.Contains(got, "整理报表") || !strings.Contains(got, "没能把 "+p) {
		t.Fatalf("用了 %v：%s", d, got)
	}
}
