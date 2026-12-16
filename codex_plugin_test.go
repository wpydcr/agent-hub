package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// 规则审计读当前 CODEX_HOME 的 AGENTS.md，去掉旧版写进去的接入段；默认目录的同名文件不影响。
func TestSetupContentUsesActiveCodexHome(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	active := filepath.Join(t.TempDir(), "单独的Codex配置")
	t.Setenv("CODEX_HOME", active)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o777)
	os.WriteFile(filepath.Join(home, ".codex", "AGENTS.md"), []byte("默认配置的规则"), 0o666)
	os.MkdirAll(active, 0o777)
	os.WriteFile(filepath.Join(active, "AGENTS.md"), []byte("# 用户规则\n保留原文。\n\n"+codexHead+"\n旧安装路径\n"), 0o666)
	content, err := setupContent("codex")
	if err != nil || string(content) != "# 用户规则\n保留原文。" {
		t.Fatalf("审计没有使用同一个当前配置：%q %v", content, err)
	}
	if globalPaths()[0] != filepath.Join(home, ".claude", "CLAUDE.md") {
		t.Fatal("Codex配置影响了Claude路径")
	}
}

// Codex 钩子写进 CODEX_HOME/hooks.json（用户钩子），插件不注册（A23c1g）。用户钩子的信任只认定义，命令不变，更新插件不作废信任。
func TestCodexHooksInstall(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
	}
	codex := filepath.Join(home, "codex")
	t.Setenv("CODEX_HOME", codex)
	os.MkdirAll(codex, 0o777)
	// 插件不注册钩子，但 plugin.json 的 hooks 键要留着、指向空文件：删掉这个键时 Codex 退回读 hooks/hooks.json（Claude 的），
	// 隔离实测（npm Codex 0.172）注册了 5 个 Claude 钩子。
	var manifest struct{ Name, Skills, Hooks string }
	if err := json.Unmarshal([]byte(readFile(t, ".codex-plugin/plugin.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "agent-hub" || manifest.Skills != "./skills/" || manifest.Hooks != "./hooks/codex.json" {
		t.Fatalf("manifest: %+v", manifest)
	}
	var plugin struct{ Hooks map[string]any }
	if err := json.Unmarshal([]byte(readFile(t, "hooks/codex.json")), &plugin); err != nil || len(plugin.Hooks) != 0 {
		t.Fatalf("插件还在注册 Codex 钩子，会和用户钩子重复，且更新后信任作废：%v %v", plugin.Hooks, err)
	}

	dir := filepath.Join(home, "中文 空格'路径")
	os.MkdirAll(dir, 0o777)
	exe := filepath.Join(dir, "agent-hub.exe")
	source := filepath.Join(home, "helper.go")
	os.WriteFile(source, []byte(`package main
import("encoding/json";"io";"os")
func main(){b,_:=io.ReadAll(os.Stdin);json.NewEncoder(os.Stdout).Encode(map[string]any{"args":os.Args[1:],"input":string(b)})}
`), 0o666)
	build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", exe, source)
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("编译：%v\n%s", err, b)
	}

	path := filepath.Join(codex, "hooks.json")
	own := `{"hooks":[{"type":"command","command":"echo own","timeout":5}]}`
	os.WriteFile(path, []byte(`{"note":"用户自己的字段","hooks":{"SessionStart":[`+own+`],"Stop":[]}}`), 0o666)
	install := func(exe string) string {
		t.Helper()
		var out bytes.Buffer
		if err := codexHooks(exe, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	type handler struct {
		Command, StatusMessage string
		AdditionalContextLimit int
	}
	type group struct {
		Matcher string
		Hooks   []handler
	}
	load := func() (map[string]json.RawMessage, map[string][]group) {
		t.Helper()
		var file map[string]json.RawMessage
		var events map[string][]group
		if err := json.Unmarshal([]byte(readFile(t, path)), &file); err != nil {
			t.Fatal(err)
		}
		json.Unmarshal(file["hooks"], &events)
		return file, events
	}

	if out := install(exe); !strings.Contains(out, "已把 agent-hub 的 6 个 Codex 钩子写进") {
		t.Fatalf("输出：%s", out)
	}
	file, events := load()
	if string(file["note"]) != `"用户自己的字段"` {
		t.Fatalf("用户的字段丢了：%s", file["note"])
	}
	// 信任按"hooks.json 路径:事件:组序号:处理器序号"记：用户已有的组要留在原位，否则它的信任作废
	var first map[string]json.RawMessage
	json.Unmarshal(file["hooks"], &first)
	var session []json.RawMessage
	json.Unmarshal(first["SessionStart"], &session)
	if len(session) != 2 || compactJSON(t, session[0]) != own {
		t.Fatalf("用户已有的 SessionStart 钩子被挪动或改写：%s", first["SessionStart"])
	}
	if len(events) != 6 {
		t.Fatalf("事件数 %d", len(events))
	}
	for _, event := range []string{"SessionStart", "SubagentStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		groups := events[event]
		if len(groups) == 0 || len(groups[len(groups)-1].Hooks) != 1 {
			t.Fatalf("%s 没有排在末尾的 agent-hub 钩子：%+v", event, groups)
		}
		h := groups[len(groups)-1].Hooks[0]
		// JSON 写不了注释，hooks.json 的数在这里标：
		// additionalContextLimit 是 additionalContext 外存到磁盘的阈值，单位约为 token；不写时 2500，0 关闭外存
		// （本机 Codex 0.172 app-server generate-json-schema 的字段说明，work\codex-audit-schema\v2\ConfigRequirementsReadResponse.json:680）。
		// 本项目 Codex 启动注入 12-08 量得约 6200 字，按 A20c2 在本项目量的"10000 token 约 18000 字"折算约 3400 token，
		// 超过 2500 会被外存，所以要设得更高；10000 本身自定，无出处（A22g 盘点-A A090、A092）。
		// 各事件 timeout 10 秒：自定，无出处，钩子实际耗时没量过（A22g 盘点-A A089、A091、A093～A095）。
		if (event == "SessionStart" || event == "SubagentStart") && h.AdditionalContextLimit <= 2500 {
			t.Fatalf("%s 启动内容外存阈值 %d 不高于 Codex 默认 2500，注入会被外存", event, h.AdditionalContextLimit)
		}
		// Codex 在 Windows 用宿主 PowerShell 跑 command，其他系统用 $SHELL -lc。命令按运行平台写，用同一种 shell 验引号和中文路径。
		run := []string{"sh", "-c", h.Command}
		if runtime.GOOS == "windows" {
			run = []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", h.Command}
		}
		cmd := exec.Command(run[0], run[1:]...)
		cmd.Stdin = strings.NewReader(`{"prompt":"中文输入"}`)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("命令 %s: %v\n%s", event, err, b)
		}
		var got struct {
			Args  []string
			Input string
		}
		if err = json.Unmarshal(b, &got); err != nil {
			t.Fatalf("输出：%s", b)
		}
		if !reflect.DeepEqual(got.Args, []string{"hook", "codex", event}) || got.Input != `{"prompt":"中文输入"}` {
			t.Fatalf("参数/stdin 变化：%s", b)
		}
	}

	// 再跑一次：文件一字不改，信任不受影响
	before := readFile(t, path)
	if out := install(exe); !strings.Contains(out, "已是最新") || readFile(t, path) != before {
		t.Fatalf("没变化也改了文件：%s", out)
	}
	// 程序位置变了：原位替换，不重复追加，用户的组不动
	other := filepath.Join(home, "other", "agent-hub.exe")
	install(other)
	_, events = load()
	if s := events["SessionStart"]; len(s) != 2 || s[0].Hooks[0].Command != "echo own" || !strings.Contains(s[1].Hooks[0].Command, "other") {
		t.Fatalf("换位置后：%+v", s)
	}
	// 文件坏了：报错，不覆盖用户的文件
	os.WriteFile(path, []byte("{坏"), 0o666)
	if err := codexHooks(exe, io.Discard); err == nil || readFile(t, path) != "{坏" {
		t.Fatalf("坏文件被覆盖：%v", err)
	}
}

func compactJSON(t *testing.T, b []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// 注册测试读的 Codex 钩子配置：codex-hooks 写进 hooks.json 的那份。
func codexHooksJSON(t *testing.T) string {
	t.Helper()
	t.Setenv("CODEX_HOME", t.TempDir())
	_, b, _, err := codexHooksPlan("agent-hub")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// "codex" 是 codex-hooks 写的用户钩子，其余是插件里的文件。
func hookConfig(t *testing.T, path string) string {
	if path == "codex" {
		return codexHooksJSON(t)
	}
	return readFile(t, path)
}

// codex-hooks 写完钩子后替用户确认信任（用户 12-11 打字"允许，写进做法"，9b5dd4af 第 3699 行）。
// 用真实 codex app-server、隔离 CODEX_HOME（路径含中文和空格）；PATH 上没有 codex 时跳过。
func TestCodexTrust(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("PATH 上没有 codex")
	}
	home := filepath.Join(t.TempDir(), "中文 空格")
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, filepath.Join(home, key))
	}
	codex := filepath.Join(home, "codex")
	t.Setenv("CODEX_HOME", codex)
	os.MkdirAll(codex, 0o777)
	own := func(tag string) string {
		return `{"hooks":[{"type":"command","command":"echo ` + tag + `","timeout":5}]}`
	}
	os.WriteFile(filepath.Join(codex, "hooks.json"), []byte(`{"hooks":{"SessionStart":[`+own("mine-trusted")+`],"Stop":[`+own("mine-untrusted")+`]}}`), 0o666)

	call, stop, err := codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	list := func() map[string]codexHookInfo {
		t.Helper()
		hooks, err := codexHookList(call)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]codexHookInfo{}
		for _, h := range hooks {
			m[h.Key] = h
		}
		return m
	}
	// 用户自己信任过 SessionStart 那个，Stop 那个没信任
	var mine, untrusted codexHookInfo
	for _, h := range list() {
		if h.EventName == "sessionStart" {
			mine = h
		} else {
			untrusted = h
		}
	}
	key, _ := json.Marshal(mine.Key)
	if err := call("config/batchWrite", map[string]any{"edits": []any{map[string]any{"keyPath": "hooks.state." + string(key), "mergeStrategy": "upsert", "value": map[string]string{"trusted_hash": mine.CurrentHash}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if list()[mine.Key].TrustStatus != "trusted" || untrusted.TrustStatus == "trusted" || untrusted.Key == "" {
		t.Fatalf("夹具不对：%+v %+v", list()[mine.Key], untrusted)
	}

	if err := codexHooks(filepath.Join(home, "bin", "agent-hub.exe"), io.Discard); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := codexTrust(&out); err != nil {
		t.Fatal(err)
	}
	after, n := list(), 0
	for _, h := range after {
		if ownCodexHook(h) {
			n++
			if h.TrustStatus != "trusted" {
				t.Fatalf("agent-hub 钩子没信任：%+v", h)
			}
		}
	}
	if n != len(codexEvents) || !strings.Contains(out.String(), "不用") || !strings.Contains(out.String(), "重开") {
		t.Fatalf("agent-hub 钩子 %d 个；输出：%s", n, out.String())
	}
	// 用户别的钩子的信任不动：信任过的仍信任，没信任的仍没信任
	if after[mine.Key].TrustStatus != "trusted" || after[untrusted.Key].TrustStatus == "trusted" {
		t.Fatalf("动了用户别的钩子的信任：%+v %+v", after[mine.Key], after[untrusted.Key])
	}
	// 再跑一次：都已信任，config.toml 一字不改
	config := readFile(t, filepath.Join(codex, "config.toml"))
	if err := codexTrust(io.Discard); err != nil || readFile(t, filepath.Join(codex, "config.toml")) != config {
		t.Fatalf("已信任还改了 config.toml：%v", err)
	}
}

// A21b2f1a：中途复查摘要带本线程 Goal 原文。真实 app-server、隔离 CODEX_HOME：有 Goal、没 Goal、取不到三种。
func TestCodexGoalForDigest(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("PATH 上没有 codex")
	}
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME", "APPDATA", "LOCALAPPDATA", "CODEX_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
		os.MkdirAll(filepath.Join(home, key), 0o777)
	}
	codexGoal := realCodexGoal
	call, stop, err := codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	start := func() string {
		var r struct{ Thread struct{ ID string } }
		if err := call("thread/start", map[string]any{"cwd": home}, &r); err != nil {
			t.Fatal(err)
		}
		return r.Thread.ID
	}
	with, without := start(), start()
	// 没 Goal 的线程也要落盘：真实会话都有 rollout；没设过 Goal 的线程 app-server 报 thread not found，所以设了再清。
	for _, th := range []string{with, without} {
		if err := call("thread/goal/set", map[string]any{"threadId": th, "objective": "只做 tts 推理（用户原话）", "origin": "user"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := call("thread/goal/clear", map[string]any{"threadId": without}, nil); err != nil {
		t.Fatal(err)
	}
	stop()
	if got := codexGoal(with); !strings.Contains(got, "只做 tts 推理（用户原话）") || !strings.Contains(got, "状态：") {
		t.Errorf("有 Goal：%q", got)
	}
	if got := codexGoal(without); !strings.Contains(got, "没有原生 Goal") {
		t.Errorf("没 Goal：%q", got)
	}
	t.Setenv("PATH", home)
	if got := codexGoal(with); !strings.HasPrefix(got, "取不到：") {
		t.Errorf("取不到：%q", got)
	}
}

func TestHandoffSidebar(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("PATH 上没有 codex")
	}
	home := csHome(t)
	for _, key := range []string{"APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, filepath.Join(home, key))
	}
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "侧边栏")
	connect := func() (func(string, any, any), func()) {
		call, stop, err := codexAppServer(30 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		stop = sync.OnceFunc(stop)
		t.Cleanup(stop)
		return func(method string, params, result any) {
			if err := call(method, params, result); err != nil {
				t.Fatal(err)
			}
		}, stop
	}
	run, stop := connect()
	var group struct{ Section struct{ ID string } }
	run("threadSection/create", map[string]string{"name": "协调"}, &group)
	start := func() string {
		var r struct{ Thread struct{ ID string } }
		run("thread/start", map[string]string{"cwd": dir}, &r)
		run("thread/goal/set", map[string]string{"threadId": r.Thread.ID, "objective": "交接", "origin": "user"}, nil)
		return r.Thread.ID
	}
	old, next, last := start(), start(), start()
	var sections struct{ Data []struct{ ID, Name string } }
	run("threadSection/list", map[string]any{}, &sections)
	var pin string
	for _, section := range sections.Data {
		if section.Name == "Pinned" {
			pin = section.ID
		}
	}
	if pin == "" {
		t.Fatal("缺少原生置顶区")
	}
	if err := editList(childrenFile(old), func([]childRecord) []childRecord {
		return []childRecord{{Session: csChild, Root: dir}}
	}); err != nil {
		t.Fatal(err)
	}
	run("thread/section/move", map[string]string{"threadId": old, "sectionId": group.Section.ID}, nil)
	stop()
	mustRun(t, dir, "handoff", "A", next, "--thread", old)
	t.Setenv("CODEX_THREAD_ID", next)
	mustRun(t, dir, "set", "A", "--summary", "接手")
	run, stop = connect()
	var list struct{ Data []struct{ ID string } }
	run("thread/list", map[string]any{"sectionId": group.Section.ID, "archived": false}, &list)
	if len(list.Data) != 2 || list.Data[0].ID != next || list.Data[1].ID != old {
		t.Fatalf("接任者没有排在原分组的旧会话前面：%v", list.Data)
	}
	run("thread/section/move", map[string]string{"threadId": next, "sectionId": pin}, nil)
	stop()
	checkPin := func(want string) {
		t.Helper()
		read, closeServer := connect()
		defer closeServer()
		var pins struct{ Data []struct{ ID string } }
		read("thread/list", map[string]any{"sectionId": pin, "archived": false}, &pins)
		if len(pins.Data) != 1 || pins.Data[0].ID != want {
			t.Fatalf("置顶应只有 %s，实际 %v", want, pins.Data)
		}
	}
	t.Setenv("CODEX_THREAD_ID", "")
	mustRun(t, dir, "handoff", "A", last, "--thread", next)
	checkPin(next)
	t.Setenv("CODEX_THREAD_ID", last)
	mustRun(t, dir, "set", "A", "--summary", "再次接手")
	checkPin(last)
	read, closeServer := connect()
	defer closeServer()
	var active struct{ Data []struct{ ID string } }
	read("thread/list", map[string]any{"archived": false, "includedThreadIds": []string{old, next, last}}, &active)
	if len(active.Data) != 3 {
		t.Fatalf("交接后旧会话应仍可回查：%v", active.Data)
	}
}

// A21a5c：前提已错的会话交给新会话时，handoff 暂停旧会话的 Goal，在节点处理流程记交接。真实 app-server、隔离 CODEX_HOME。
func TestHandoff(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("PATH 上没有 codex")
	}
	now = func() time.Time { return time.Date(2026, 12, 12, 18, 30, 0, 0, time.Local) }
	defer func() { now = time.Now }()
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME", "APPDATA", "LOCALAPPDATA", "CODEX_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
		os.MkdirAll(filepath.Join(home, key), 0o777)
	}
	t.Setenv("CODEX_THREAD_ID", "")
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "交接测试")
	readme := filepath.Join(nodesDir(dir), "A-交接测试", "README.md")
	call, stop, err := codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var r struct{ Thread struct{ ID string } }
	if err := call("thread/start", map[string]any{"cwd": home}, &r); err != nil {
		t.Fatal(err)
	}
	old := r.Thread.ID
	if err := call("thread/goal/set", map[string]any{"threadId": old, "objective": "旧范围（用户原话）", "origin": "user"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := call("thread/start", map[string]any{"cwd": dir}, &r); err != nil {
		t.Fatal(err)
	}
	next := r.Thread.ID
	stop()

	out := mustRun(t, dir, "handoff", "A", next, "--thread", old)
	receipt := codexStopItem{ExitCode: new(int), Output: &out}
	if receipt.ownHandoff(old) {
		t.Fatal("仅指定了接任者就允许退出")
	}
	if !strings.Contains(out, "旧范围（用户原话）") || !strings.Contains(out, "状态：active") {
		t.Errorf("没打出要暂停的 Goal：%s", out)
	}
	if next == old || !strings.Contains(out, "待它在项目") || !strings.Contains(pendingRestart(old), next) {
		t.Fatalf("直接交接不应冒充新会话已开工：%s", out)
	}
	if got := csHook(t, "SessionStart", next, "", dir); !strings.Contains(got, "你接任会话 "+old) || !strings.Contains(got, "set A --status 进行中") {
		t.Fatalf("新会话没有收到本节点的接手提示：%s", got)
	}
	t.Setenv("CODEX_THREAD_ID", next)
	mustRun(t, dir, "set", "A", "--summary", "已阅读节点，重新核实委托")
	if !receipt.ownHandoff(old) || receipt.ownHandoff(next) {
		t.Fatal("只有交出任务的旧会话可在确认接手后退出")
	}
	if pendingRestart(old) != "" || pendingRestart(next) != "" {
		t.Fatal("接任会话更新进度后待办未清")
	}
	t.Setenv("CODEX_THREAD_ID", "")
	call, stop, err = codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var g struct{ Goal struct{ Status string } }
	err = call("thread/goal/get", map[string]string{"threadId": old}, &g)
	stop()
	if err != nil || g.Goal.Status != "paused" {
		t.Errorf("Goal 没暂停：%v %+v", err, g)
	}
	want := "## 处理流程\n\n- 2026-12-12T18:30 重开：会话 " + old + " 前提已错，交给 " + next + "\n\n## 结论\n"
	if got := readFile(t, readme); !strings.Contains(got, want) {
		t.Errorf("README 没在处理流程末尾记交接：%s", got)
	}

	// 对自己跑（CODEX_THREAD_ID 就是要暂停的线程）：运行中的线程由桌面版占着写入，程序不写；
	// Goal 没暂停时报错叫它先用原生 update_goal，README 不动；暂停后再跑就记交接
	call, stop, err = codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := call("thread/start", map[string]any{"cwd": home}, &r); err != nil {
		t.Fatal(err)
	}
	self := r.Thread.ID
	if err := call("thread/goal/set", map[string]any{"threadId": self, "objective": "自己的旧范围", "origin": "user"}, nil); err != nil {
		t.Fatal(err)
	}
	stop()
	t.Setenv("CODEX_THREAD_ID", self)
	before := readFile(t, readme)
	if err := run([]string{"handoff", "A", "new-thread-3"}, dir, io.Discard); err == nil || !strings.Contains(err.Error(), "update_goal") {
		t.Errorf("对自己跑、Goal 没暂停时没叫它先用 update_goal：%v", err)
	}
	if readFile(t, readme) != before {
		t.Error("自己的 Goal 没暂停时仍记了交接")
	}
	call, stop, err = codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	err = call("thread/goal/set", map[string]any{"threadId": self, "status": "paused", "origin": "user"}, nil)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, dir, "handoff", "A", "new-thread-3"); !strings.Contains(out, "已停着（paused）") || !strings.Contains(readFile(t, readme), "会话 "+self+" 前提已错，交给 new-thread-3") {
		t.Errorf("自己已暂停后没记交接：%s", out)
	}
	t.Setenv("CODEX_THREAD_ID", "")

	// 旧会话的 Goal 已是 blocked（卡死的子会话）：不再设 paused，照样记交接。
	// 真实环境里桌面版占着它的写入，设 paused 会报错、交接整个失败；这里看状态没被改写。
	call, stop, err = codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := call("thread/start", map[string]any{"cwd": home}, &r); err != nil {
		t.Fatal(err)
	}
	stuck := r.Thread.ID
	if err := call("thread/goal/set", map[string]any{"threadId": stuck, "objective": "卡死的子会话", "origin": "user"}, nil); err == nil {
		err = call("thread/goal/set", map[string]any{"threadId": stuck, "status": "blocked", "origin": "user"}, nil)
	}
	stop()
	if err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, dir, "handoff", "A", "new-thread-4", "--thread", stuck); !strings.Contains(out, "不用暂停") || !strings.Contains(readFile(t, readme), "会话 "+stuck+" 前提已错，交给 new-thread-4") {
		t.Errorf("blocked 的旧会话没直接记交接：%s", out)
	}
	call, stop, err = codexAppServer(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	err = call("thread/goal/get", map[string]string{"threadId": stuck}, &g)
	stop()
	if err != nil || g.Goal.Status != "blocked" {
		t.Errorf("blocked 的 Goal 被改写：%v %+v", err, g)
	}

	// 线程不存在、没给线程：报错，README 不动
	before = readFile(t, readme)
	if err := run([]string{"handoff", "A", "new-thread-2", "--thread", "019b0000-0000-7000-8000-000000000000"}, dir, io.Discard); err == nil {
		t.Error("线程不存在没报错")
	}
	if err := run([]string{"handoff", "A", "new-thread-2"}, dir, io.Discard); err == nil || !strings.Contains(err.Error(), "--thread") {
		t.Errorf("没给线程时没让人用 --thread 指定：%v", err)
	}
	if readFile(t, readme) != before {
		t.Error("出错时仍改了 README")
	}
}

// A21a5c1：执行会话判了重开、没有开新会话的授权时，跑 handoff <节点> -；开它的主线程下一次调工具就收到替它重开的提醒。
// Goal 暂停用替身（真实 app-server 上 goal/set 在 TestHandoff 测）。
func TestHandoffPendingNotifiesParent(t *testing.T) {
	base := time.Date(2026, 12, 12, 19, 0, 0, 0, time.Local)
	at := func(d time.Duration) { now = func() time.Time { return base.Add(d) } }
	at(0)
	defer func() { now = time.Now }()
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME", "CODEX_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
		os.MkdirAll(filepath.Join(home, key), 0o777)
	}
	var paused []string
	realPause := codexPause
	codexPause = func(thread string, out io.Writer) error { paused = append(paused, thread); return nil }
	defer func() { codexPause = realPause }()

	const parent, child, child2, top = "019b0000-0000-7000-8000-0000000000aa", "019b0000-0000-7000-8000-0000000000c1", "019b0000-0000-7000-8000-0000000000c2", "019b0000-0000-7000-8000-0000000000d1"
	day := filepath.Join(home, "CODEX_HOME", "sessions", "2026", "12", "12")
	os.MkdirAll(day, 0o777)
	rollout := func(tid string, delegated bool) {
		lines := []string{jsonBody(map[string]any{"type": "session_meta", "payload": map[string]any{"id": tid}})}
		if delegated {
			lines = append(lines, jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "name": "create_thread", "namespace": "codex_app",
				"output": "<codex_delegation> <source_thread_id>" + parent + "</source_thread_id> <input>做 A</input> </codex_delegation>"}}))
		}
		lines = append(lines, codexCLIUser)
		os.WriteFile(filepath.Join(day, "rollout-2026-12-12T18-00-00-"+tid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	}
	rollout(child, true)
	rollout(child2, true)
	rollout(top, false)

	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "交接测试")
	readme := filepath.Join(nodesDir(dir), "A-交接测试", "README.md")
	state := filepath.Join(home, "AGENT_HUB_HOME", "sessions", parent+".restart.json")
	tr := filepath.Join(home, "main.jsonl")
	os.WriteFile(tr, []byte(codexCLIUser+"\n"), 0o600)
	elsewhere := t.TempDir() // 父会话的工作目录不是项目
	hook := func(event, sid, cwd string) string {
		var out bytes.Buffer
		if err := codexHook(event, strings.NewReader(jsonBody(map[string]string{"cwd": cwd, "session_id": sid, "transcript_path": tr})), cwd, &out); err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		json.Unmarshal(out.Bytes(), &result)
		return nativeContext(result)
	}
	reminder := "[agent-hub 重开待接手] 你开的会话 " + child + "（节点 A）"

	t.Setenv("CODEX_THREAD_ID", child)
	mustRun(t, dir, "handoff", "A", "-")
	out := mustRun(t, dir, "handoff", "A", "-") // 同一会话跑两次只留一条
	if !strings.Contains(out, "已记给协调它的会话 "+parent) || len(paused) != 2 || paused[1] != child {
		t.Fatalf("没暂停本会话或没记给开它的会话：%v\n%s", paused, out)
	}
	if !strings.Contains(readFile(t, readme), "- 2026-12-12T19:00 重开待接手：会话 "+child+" 前提已错\n") {
		t.Errorf("README 没记待接手：%s", readFile(t, readme))
	}
	if n := strings.Count(readFile(t, state), child); n != 1 {
		t.Fatalf("开它的会话的重开记录应有 1 条，有 %d 条", n)
	}
	if got := successorOf(dir, child); got != "" {
		t.Errorf("未指定接任者就登记了接任：%q", got)
	}

	// 项目里没有进行中节点、主线程的工作目录也不是项目：照样送到，只送给开它的会话，-C 指子会话的项目根
	if got := hook("PostToolUse", "019b0000-0000-7000-8000-0000000000ee", elsewhere); strings.Contains(got, child) {
		t.Errorf("别的会话收到了提醒：%s", got)
	}
	got := hook("PostToolUse", parent, elsewhere)
	if !strings.Contains(got, reminder) || !strings.Contains(got, "handoff A <新会话id> --thread "+child) || !strings.Contains(got, "不给它发纠正") {
		t.Fatalf("主线程下一次调工具没收到重开提醒：%s", got)
	}
	exe, _ := os.Executable()
	if !strings.Contains(got, shellCall(exe)+" -C "+shellQuote(dir)+" handoff") {
		t.Errorf("提醒里的项目根不是子会话的项目 %s：%s", dir, got)
	}
	if _, err := os.Stat(state); err != nil {
		t.Errorf("送出即删，协调会话中断会丢工作：%v", err)
	}
	if got := hook("PostToolUse", parent, elsewhere); strings.Contains(got, child) {
		t.Errorf("送过一次后仍提醒：%s", got)
	}

	for _, event := range []string{"SessionStart", "UserPromptSubmit"} {
		if got := hook(event, parent, elsewhere); !strings.Contains(got, reminder) {
			t.Errorf("%s 没恢复提醒：%s", event, got)
		}
	}
	t.Setenv("CODEX_THREAD_ID", parent)
	mustRun(t, dir, "handoff", "A", "new-thread-8", "--thread", child)
	mustRun(t, dir, "set", "A", "--summary", "协调者的更新")
	t.Setenv("CODEX_THREAD_ID", "new-thread-8")
	mustRun(t, dir, "new", "-", "其他节点")
	mustRun(t, dir, "set", "B", "--status", "进行中")
	other := t.TempDir()
	mustRun(t, other, "init")
	mustRun(t, other, "new", "-", "其他项目")
	mustRun(t, other, "set", "A", "--status", "进行中")
	mustRun(t, dir, "set", "A", "--title", "改名")
	if got := hook("UserPromptSubmit", parent, elsewhere); !strings.Contains(got, "new-thread-8") || strings.Contains(got, "用 create_thread") {
		t.Errorf("只指定接任者，或其他线程、项目、节点更新，不能清除待办或要求重复开会话：%s", got)
	}
	mustRun(t, dir, "set", "a", "--status", "进行中")
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("接手后记录没清：%v", err)
	}

	// 接任者可能比协调者的 handoff 命令更早开始工作。
	t.Setenv("CODEX_THREAD_ID", child2)
	mustRun(t, dir, "handoff", "A", "-")
	t.Setenv("CODEX_THREAD_ID", "new-thread-9")
	mustRun(t, dir, "set", "A", "--summary", "已按节点开始")
	if _, err := os.Stat(state); err != nil {
		t.Errorf("尚未指定接任者就清除：%v", err)
	}
	t.Setenv("CODEX_THREAD_ID", parent)
	mustRun(t, dir, "handoff", "A", "new-thread-9", "--thread", child2)
	if got := hook("PostToolUse", parent, elsewhere); strings.Contains(got, child2) {
		t.Errorf("接手后仍提醒：%s", got)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("接手后记录没清：%v", err)
	}

	// 确认接手后，定期反思也不再提醒。
	hook("SessionStart", parent, dir)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	at(time.Minute)
	hook("PostToolUse", parent, dir) // 反思从这里起算
	at(2*time.Minute + reflectEvery)
	if got := hook("PostToolUse", parent, dir); !strings.Contains(got, "定期反思") || strings.Contains(got, child) {
		t.Errorf("定期反思又送了重开提醒，或反思没到：%s", got)
	}

	// 顶层会话（rollout 没有 create_thread 委派行）：照样暂停 Goal，退出码 0，不写记录，叫它向用户报告
	t.Setenv("CODEX_THREAD_ID", top)
	out = mustRun(t, dir, "handoff", "A", "-")
	if paused[len(paused)-1] != top || !strings.Contains(out, "没有开它的会话：向用户报告前提已错") {
		t.Errorf("顶层会话：%v\n%s", paused, out)
	}
	if files, _ := filepath.Glob(filepath.Join(home, "AGENT_HUB_HOME", "sessions", "*.restart.json")); len(files) != 0 {
		t.Errorf("顶层会话写了记录：%v", files)
	}
}

// 硬依赖缺一个，Claude Code 就不加载整个插件，钩子全停且不提示（12-16 本机，A23c1e2）。ponytail 是可选技能，由 setup 装。
func TestClaudePluginHasNoHardDependency(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(".claude-plugin", "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"dependencies"`) {
		t.Error("plugin.json 又声明了依赖")
	}
}
