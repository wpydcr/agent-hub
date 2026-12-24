package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func mustRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, dir, &out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func TestHandoffHidesOnlyRejectedSummary(t *testing.T) {
	csHome(t)
	oldNow, oldPause := now, codexPause
	defer func() { now, codexPause = oldNow, oldPause }()
	codexPause = func(string, io.Writer) error { return nil }
	for _, mode := range []string{"直接交接", "先待接手"} {
		t.Run(mode, func(t *testing.T) {
			now = func() time.Time { return time.Date(2026, 12, 13, 0, 10, 0, 0, time.Local) }
			root := t.TempDir()
			mustRun(t, root, "init")
			mustRun(t, root, "new", "-", "长任务")
			mustRun(t, root, "set", "A", "--status", "已完成", "--summary", "旧版已交付")
			mustRun(t, root, "set", "A", "--status", "进行中")
			p := filepath.Join(nodesDir(root), "A-长任务", "README.md")
			check := func(want, reject string) {
				t.Helper()
				tree, err := treeSection(root, false)
				if err != nil {
					t.Fatal(err)
				}
				list, _, err := nodeList(root, "a5-test", true)
				if err != nil {
					t.Fatal(err)
				}
				for _, text := range []string{tree, list, mustRun(t, root, "tree")} {
					if !strings.Contains(text, want) || strings.Contains(text, reject) {
						t.Errorf("要显示 %q，不能显示 %q，收到 %s", want, reject, text)
					}
				}
			}
			check("旧版已交付", "待复核")
			switch mode {
			case "先待接手":
				mustRun(t, root, "handoff", "A", "-", "--thread", codexChildID)
			default:
				mustRun(t, root, "handoff", "A", codexParentID, "--thread", codexChildID)
			}
			check("待复核", "旧版已交付")
			if !strings.Contains(readFile(t, p), "旧版已交付") {
				t.Fatal("原始记录被改写")
			}
			if !strings.Contains(readFile(t, p), "已失效的旧摘要：旧版已交付") {
				t.Fatal("未归档旧摘要")
			}
			mustRun(t, root, "set", "A", "--summary", "已核实任务范围")
			if mode == "先待接手" {
				now = func() time.Time { return time.Date(2026, 12, 13, 0, 12, 0, 0, time.Local) }
				mustRun(t, root, "handoff", "A", codexParentID, "--thread", codexChildID)
			}
			check("已核实任务范围", "待复核")
		})
	}
}

// 不带参数是看命令一览，不算错（A23d）；命令写错仍报错。
func TestNoArgs(t *testing.T) {
	if out := mustRun(t, t.TempDir()); !strings.Contains(out, "agent-hub tree") {
		t.Fatalf("没打出用法: %q", out)
	}
	if run([]string{"bogus"}, t.TempDir(), io.Discard) == nil {
		t.Fatal("未知命令应报错")
	}
}

// 每个子命令带 -h、--help 都打出自己的用法、正常退出，项目外也行；参数真缺时仍报错（A23d1）。
func TestSubcommandHelp(t *testing.T) {
	empty := t.TempDir() // 没有 .agent/
	for _, sub := range []string{"init", "new", "set", "tree", "use", "history", "confirm-goal", "review", "web", "setup-state", "hook"} {
		for _, h := range []string{"--help", "-h"} {
			out := mustRun(t, empty, sub, h)
			want := "agent-hub " + sub
			if sub == "hook" { // usage 没写 hook，给全文
				want = "agent-hub tree"
			}
			if !strings.Contains(out, want) {
				t.Fatalf("%s %s 输出：%q", sub, h, out)
			}
		}
	}
	if es, _ := os.ReadDir(empty); len(es) != 0 {
		t.Fatal("看用法不应建任何文件")
	}
	if out := mustRun(t, empty, "set", "A1", "--help"); strings.Contains(out, "agent-hub new") {
		t.Fatalf("set 的用法混进了别的子命令：%q", out)
	}
	dir := t.TempDir()
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	mustRun(t, dir, "init")
	for _, args := range [][]string{{"new"}, {"set"}, {"set", "A"}, {"use"}, {"review"}, {"confirm-goal"}} {
		if run(args, dir, io.Discard) == nil {
			t.Fatalf("%v 缺参数应报错", args)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFlow(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 12, 1, 13, 20, 0, 0, time.Local) }
	defer func() { now = time.Now }()
	dir := t.TempDir()

	// init 建四样东西；再跑一次不覆盖已有内容
	mustRun(t, dir, "init")
	goal := filepath.Join(dir, ".agent", "goal.md")
	os.WriteFile(goal, []byte("# 项目目标\n手写内容\n"), 0o666)
	mustRun(t, dir, "init")
	if !strings.Contains(readFile(t, goal), "手写内容") {
		t.Fatal("init 覆盖了已有的 goal.md")
	}
	for _, n := range []string{".agent/lessons.md", ".agent/nodes", "AGENTS.md"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); err == nil {
		t.Fatal("init 不应建 CLAUDE.md：Claude Code 自己读 AGENTS.md")
	}
	d := t.TempDir() // 已有 AGENTS.md：不动
	os.WriteFile(filepath.Join(d, "AGENTS.md"), []byte("已有规则\n"), 0o666)
	mustRun(t, d, "init")
	if got := readFile(t, filepath.Join(d, "AGENTS.md")); got != "已有规则\n" {
		t.Fatalf("init 改了已有的 AGENTS.md：%q", got)
	}

	// new：子目录里运行也能向上找到根；标题转目录名
	sub := filepath.Join(dir, "a", "b")
	os.MkdirAll(sub, 0o777)
	if id := strings.Split(mustRun(t, sub, "new", "-", "重做 agent-hub"), "\n")[0]; id != "A" {
		t.Fatalf("第一个编号是 %q", id)
	}
	// new 第一行是编号，后面附标题写法：建节点那一刻提醒（A19a10）
	if out := mustRun(t, dir, "new", "A", `最小产品：节点树 a/b?c`); strings.Split(out, "\n")[0] != "A1" || !strings.Contains(out, "不夹版本号") {
		t.Fatalf("new 输出：%q", out)
	}
	p := filepath.Join(dir, ".agent", "nodes", "A1-最小产品-节点树-a-b-c", "README.md")
	want := "---\ntitle: 最小产品：节点树 a/b?c\nstatus: 待定\nparent: A-重做-agent-hub\nsummary:\ncreated: 2026-12-01T13:20\nupdated: 2026-12-01T13:20\n---\n\n## 输入\n\n## 处理流程\n\n## 结论\n"
	if got := readFile(t, p); got != want {
		t.Fatalf("节点文件:\n%s", got)
	}
	// 目录名用完整标题，不截半截（A22g1）
	if title := "超限警告在 Codex 下描述错：只显示前 2000 字、Full output 文件都不存在"; dirTitle(title) != "超限警告在-Codex-下描述错-只显示前-2000-字-Full-output-文件都不存在" {
		t.Fatalf("目录名截掉了标题：%s", dirTitle(title))
	}
	var out bytes.Buffer
	empty := t.TempDir()
	if run([]string{"init", "sub"}, empty, &out) == nil { // 别的目录用 -C，init 不收位置参数
		t.Fatal("init sub 应报错")
	}
	if run([]string{"init", "--help"}, empty, &out) != nil { // 看用法不算失败（A23d1）
		t.Fatal("init --help 应正常退出")
	}
	if es, _ := os.ReadDir(empty); len(es) != 0 {
		t.Fatal("init 带多余参数不应建任何目录")
	}
	if run([]string{"new", "Z", "x"}, dir, &out) == nil {
		t.Fatal("上级不存在应报错")
	}

	// set：改状态和摘要、更新 updated、正文不动；非法状态报错
	now = func() time.Time { return time.Date(2026, 12, 1, 15, 20, 0, 0, time.Local) }
	mustRun(t, dir, "set", "A1", "--status", "进行中", "--summary", "写代码中")
	got := readFile(t, p)
	for _, s := range []string{"status: 进行中\n", "summary: 写代码中\n", "updated: 2026-12-01T15:20\n", "created: 2026-12-01T13:20\n", "## 处理流程\n"} {
		if !strings.Contains(got, s) {
			t.Fatalf("缺 %q:\n%s", s, got)
		}
	}
	if run([]string{"set", "A1", "--status", "完成"}, dir, &out) == nil {
		t.Fatal("非法状态应报错")
	}
	if run([]string{"set", "B", "--status", "失败"}, dir, &out) == nil {
		t.Fatal("节点不存在应报错")
	}

	// tree：按 parent 缩进，显示编号、状态、标题、摘要、距今
	now = func() time.Time { return time.Date(2026, 12, 1, 16, 0, 0, 0, time.Local) }
	tree := mustRun(t, dir, "tree")
	wantTree := "A [待定] 重做 agent-hub（2 小时前更新）\n  A1 [进行中] 最小产品：节点树 a/b?c — 写代码中（40 分钟前更新）\n"
	if tree != wantTree {
		t.Fatalf("tree:\n%s", tree)
	}
	// 终止或失败的节点下还有已完成、进行中的下级（A19a11）：放在树最前面
	mustRun(t, dir, "set", "A", "--status", "终止")
	if tree := mustRun(t, dir, "tree"); !strings.HasPrefix(tree, "终止或失败的节点下还有已完成、进行中的下级：A [终止] → A1 [进行中]\nA [终止]") {
		t.Fatalf("tree 应先列上下级状态的事实:\n%s", tree)
	}
	mustRun(t, dir, "set", "A", "--status", "待定")

	// frontmatter 缺字段或没有结束 --- 时 set 报错、文件不动；没有结束 --- 的不当 meta 读
	for _, text := range []string{"---\ntitle: x\n---\n", "---\nstatus: 待定\n"} {
		os.WriteFile(p, []byte(text), 0o666)
		if run([]string{"set", "A1", "--status", "失败"}, dir, &out) == nil || readFile(t, p) != text {
			t.Fatalf("应报错且不改文件：%q", text)
		}
	}
	if m, _ := readMeta(p); len(m) != 0 {
		t.Fatalf("没有结束 --- 不应读出 meta：%v", m)
	}
}

// set --parent：节点和子树按新上级重新编号、改目录名，下级的 parent 跟着改，原兄弟编号不变，打印新旧对照；
// 挂回原上级时编号不变；成环、上级不存在都报错且不改文件；- 改为顶层（层的类型变了，下级编号也跟着换类型）
func TestReparent(t *testing.T) {
	now = func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.Local) }
	defer func() { now = time.Now }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	for _, a := range [][2]string{{"-", "a"}, {"A", "b"}, {"A1", "c"}, {"A", "e"}, {"-", "d"}, {"B", "f"}} { // A a ← A1 b ← A1a c；A ← A2 e；B d ← B1 f
		mustRun(t, dir, "new", a[0], a[1])
	}
	if got := mustRun(t, dir, "set", "a1", "--parent", "b"); !strings.HasPrefix(got, "A1 → B2\nA1a → B2a\n旧→新，已记对照") {
		t.Fatalf("对照输出：%q", got)
	}
	want := "A [待定] a（刚刚更新）\n  A2 [待定] e（刚刚更新）\nB [待定] d（刚刚更新）\n  B1 [待定] f（刚刚更新）\n  B2 [待定] b（刚刚更新）\n    B2a [待定] c（刚刚更新）\n"
	if tree := mustRun(t, dir, "tree"); tree != want {
		t.Fatalf("tree:\n%s", tree)
	}
	nodes := filepath.Join(dir, ".agent", "nodes")
	if names, _ := listNodes(dir); strings.Join(names, " ") != "A-a A2-e B-d B1-f B2-b B2a-c" {
		t.Fatalf("目录名：%v", names)
	}
	p := filepath.Join(nodes, "B2-b", "README.md")
	if got := readFile(t, p); !strings.Contains(got, "\nparent: B-d\n") {
		t.Fatalf("改挂节点的 frontmatter:\n%s", got)
	}
	if got := readFile(t, filepath.Join(nodes, "B2a-c", "README.md")); !strings.Contains(got, "\nparent: B2-b\n") {
		t.Fatalf("下级的 frontmatter:\n%s", got)
	}
	if got := mustRun(t, dir, "set", "B2", "--parent", "B"); got != "" { // 挂回原上级：编号不变
		t.Fatalf("挂回原上级不应重新编号：%q", got)
	}
	before := readFile(t, p)
	var out bytes.Buffer
	for _, to := range []string{"B2", "B2a", "Z", "001"} {
		if run([]string{"set", "B2", "--parent", to}, dir, &out) == nil || readFile(t, p) != before {
			t.Fatalf("挂到 %s 应报错且不改文件", to)
		}
	}
	if got := mustRun(t, dir, "set", "B2", "--title", " 新  标题 "); got != "B2-b → B2-新-标题\n" { // 目录名跟着标题改（A19a1a）
		t.Fatalf("改标题的对照：%q", got)
	}
	p = filepath.Join(nodes, "B2-新-标题", "README.md")
	if got := readFile(t, p); !strings.Contains(got, "\ntitle: 新 标题\n") {
		t.Fatalf("改标题:\n%s", got)
	}
	if got := readFile(t, filepath.Join(nodes, "B2a-c", "README.md")); !strings.Contains(got, "\nparent: B2-新-标题\n") {
		t.Fatalf("改标题后下级的 frontmatter:\n%s", got)
	}
	if tree := mustRun(t, dir, "tree"); !strings.Contains(tree, "  B2 [待定] 新 标题（刚刚更新）\n    B2a [待定] c") {
		t.Fatalf("改标题后 tree:\n%s", tree)
	}
	child := filepath.Join(nodes, "B2a-c", "README.md")
	setFields(child, map[string]string{"parent": "B2-b"}) // 改名中途失败：下级的 parent 仍是旧全名
	if tree := mustRun(t, dir, "tree"); !strings.Contains(tree, "  B2 [待定] 新 标题（刚刚更新）\n    B2a [待定] c") {
		t.Fatalf("parent 写旧全名时 tree:\n%s", tree)
	}
	if got := mustRun(t, dir, "set", "B2", "--title", "新 标题"); got != "" { // 目录名已对上：不改名
		t.Fatalf("同名标题不应改目录：%q", got)
	}
	if run([]string{"set", "B2", "--title", " "}, dir, &out) == nil {
		t.Fatal("空标题应报错")
	}
	if got := mustRun(t, dir, "set", "B2", "--parent", "-"); !strings.HasPrefix(got, "B2 → C\nB2a → C1\n旧→新，已记对照") {
		t.Fatalf("改为顶层的对照：%q", got)
	}
	if got := readFile(t, filepath.Join(nodes, "C-新-标题", "README.md")); !strings.Contains(got, "\nparent:\n") {
		t.Fatalf("改为顶层:\n%s", got)
	}
	if got := readFile(t, filepath.Join(nodes, "C1-c", "README.md")); !strings.Contains(got, "\nparent: C-新-标题\n") {
		t.Fatalf("改为顶层后下级的 frontmatter:\n%s", got)
	}
	mustRun(t, dir, "set", "C", "--parent", "A", "--title", "x") // 同时改挂和改标题
	if names, _ := listNodes(dir); !strings.Contains(strings.Join(names, " "), "A3-x A3a-c") || !strings.Contains(readFile(t, filepath.Join(nodes, "A3a-c", "README.md")), "\nparent: A3-x\n") {
		t.Fatalf("同时改挂和改标题：%v", names)
	}
}

// set 改状态或摘要时，列出项目规则里按编号引这个节点的行（A22g2）：词界只按 ASCII，根节点不搜，旧编号也搜。
func TestSetListsRuleRefs(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	for _, a := range [][2]string{{"-", "a"}, {"A", "x"}, {"A", "y"}, {"-", "b"}} { // A、A1、A2、B
		mustRun(t, dir, "new", a[0], a[1])
	}
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# 项目规则\n- 规则一（A2）\n- A2改了就重审\n- 见 A2c\n- 见 A22\n- 附录 A 和盘点-A\n- 盘点前先读 work\\盘点做法.md。\n- 装机前先读 .agent/docs/装机.md。出处在 .agent/lessons.md\n"), 0o666)
	os.Mkdir(filepath.Join(dir, "work"), 0o777)
	os.Mkdir(filepath.Join(dir, ".agent", "docs"), 0o777)
	os.WriteFile(filepath.Join(dir, ".agent", "docs", "装机.md"), []byte("装 A2 前\n"), 0o666)
	os.WriteFile(filepath.Join(dir, ".agent", "lessons.md"), []byte("A2 原话\n"), 0o666) // 原话，不搜
	os.WriteFile(filepath.Join(dir, "work", "盘点做法.md"), []byte("测 A2 时\n"), 0o666)
	os.WriteFile(filepath.Join(dir, "work", "历史报告.md"), []byte("A2 当时\n"), 0o666) // AGENTS.md 没点名，不搜
	want := "引用 A2 的规则：AGENTS.md:2\n引用 A2 的规则：AGENTS.md:3\n引用 A2 的规则：work/盘点做法.md:1\n引用 A2 的规则：.agent/docs/装机.md:1\n逐行核对：这些规则的前提在这次改动后是否还成立。不成立的，改写或删掉那一行。\n"
	if got := mustRun(t, dir, "set", "A2", "--summary", "s"); got != want {
		t.Fatalf("set A2：%q", got)
	}
	if got := mustRun(t, dir, "set", "A", "--status", "终止"); got != "" {
		t.Fatalf("根节点不搜：%q", got)
	}
	if got := mustRun(t, dir, "set", "A2", "--title", "z"); got != "A2-y → A2-z\n" { // 只改标题不搜
		t.Fatalf("改标题：%q", got)
	}
	mustRun(t, dir, "set", "A2", "--parent", "B")
	if got := mustRun(t, dir, "set", "B1", "--summary", "s"); got != want { // 改挂后按旧编号 A2 搜到
		t.Fatalf("旧编号：%q", got)
	}
}

// 改挂（A19c 第 26 条）：正文里的旧编号不改；旧→新记进 .agent/state/id-map.json；
// 命令认旧编号并打印现编号，旧号不再发给新节点，网页搜索认旧编号。
func TestReparentIDMap(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	for _, a := range [][2]string{{"-", "a"}, {"A", "b"}, {"A1", "c"}, {"-", "d"}} { // A a ← A1 b ← A1a c；B d
		mustRun(t, dir, "new", a[0], a[1])
	}
	goal := filepath.Join(dir, ".agent", "goal.md")
	os.WriteFile(goal, []byte("见 A1 和 A1a。\n"), 0o666)
	if got := mustRun(t, dir, "set", "A1", "--parent", "B"); got != "A1 → B1\nA1a → B1a\n旧→新，已记对照（.agent/state/id-map.json）。命令和网页搜索认旧编号；正文里的旧编号不改。\n" {
		t.Fatalf("改挂输出：%q", got)
	}
	if got := readFile(t, goal); got != "见 A1 和 A1a。\n" {
		t.Fatalf("正文不该改：%q", got)
	}
	if got := mustRun(t, dir, "new", "A", "x"); !strings.HasPrefix(got, "A2\n") { // A 下已没有节点，A1 仍不复用
		t.Fatalf("旧号被复用：%q", got)
	}
	if got := mustRun(t, dir, "set", "a1", "--summary", "s"); got != "a1 是旧编号，现为 B1\n" {
		t.Fatalf("旧编号 set：%q", got)
	}
	if m, _ := readMeta(filepath.Join(dir, ".agent", "nodes", "B1-b", "README.md")); m["summary"] != "s" {
		t.Fatalf("旧编号没改到现节点：%v", m)
	}
	if got := mustRun(t, dir, "new", "A1a", "y"); !strings.HasPrefix(got, "A1a 是旧编号，现为 B1a\nB1a1\n") {
		t.Fatalf("旧编号作上级：%q", got)
	}
	mustRun(t, dir, "set", "B1", "--parent", "A2") // 再挪一次：A1→B1→A2a
	if got := mustRun(t, dir, "set", "A1", "--status", "待定"); !strings.HasPrefix(got, "A1 是旧编号，现为 A2a\n") {
		t.Fatalf("两次改挂后的旧编号：%q", got)
	}
	var old []string
	for _, n := range projectView(dir).Nodes {
		if n.ID == "A2a" {
			old = n.Old
		}
	}
	if slices.Sort(old); !slices.Equal(old, []string{"A1", "B1"}) {
		t.Fatalf("网页没带旧编号：%v", old)
	}
	mapFile := filepath.Join(dir, ".agent", "state", "id-map.json")
	os.WriteFile(mapFile, []byte("null"), 0o666) // 手改成 null：改挂不 panic，记得下对照
	mustRun(t, dir, "new", "-", "e")
	if got := mustRun(t, dir, "set", "C", "--parent", "A"); !strings.HasPrefix(got, "C → A3") || !strings.Contains(readFile(t, mapFile), `"C": "A3"`) {
		t.Fatalf("对照为 null 时改挂：%q", got)
	}
	os.WriteFile(mapFile, []byte("{坏"), 0o666)
	// 对照坏了：发新号、认旧编号、改挂报错并写明文件和修法（不当空表，否则复用旧号）；按现编号改状态、摘要和 tree 照常
	for _, args := range [][]string{{"new", "A", "z"}, {"set", "A1", "--summary", "x"}, {"set", "A2", "--parent", "-"}} {
		var out strings.Builder
		if err := run(args, dir, &out); err == nil || !strings.Contains(err.Error(), "id-map.json") || !strings.Contains(err.Error(), "按这个格式修好") {
			t.Fatalf("%v 对照坏了应报错并写明修法：%v", args, err)
		}
	}
	mustRun(t, dir, "set", "A2a", "--status", "已完成", "--summary", "照常")
	mustRun(t, dir, "tree")
}

// 改名中途失败（目录被占用）：对照只记真改了名的编号。没改成的记进去，以后这个号发给新节点时，网页会把旧编号标到它上面（A19c 审查正确性 3）。
func TestReparentRenameFailMap(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	for _, a := range [][2]string{{"-", "a"}, {"A", "b"}, {"A1", "c"}, {"-", "d"}} { // A ← A1 ← A1a；B
		mustRun(t, dir, "new", a[0], a[1])
	}
	h, err := os.Create(filepath.Join(dir, ".agent", "nodes", "A1a-c", "占用.txt")) // Windows 上打开的文件挡住目录改名
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err = run([]string{"set", "A1", "--parent", "B"}, dir, &out)
	h.Close()
	if err == nil {
		t.Fatal("目录被占用时改名应失败")
	}
	if m, _ := loadIDMap(dir); fmt.Sprint(m) != "map[A1:B1]" {
		t.Fatalf("对照应只记改成了的：%v", m)
	}
}

// 编号：四层各分配一次；数字层过 9、字母层过 z 不重号；tree 与网页里 A2 在 A10 前、Z 在 AA 前；命令行编号不分大小写。
func TestIDs(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	newID := func(parent string) string { return strings.Split(mustRun(t, dir, "new", parent, "x"), "\n")[0] }
	if a, b, c, d := newID("-"), newID("A"), newID("A1"), newID("A1a"); a+" "+b+" "+c+" "+d != "A A1 A1a A1a1" {
		t.Fatalf("四层编号：%s %s %s %s", a, b, c, d)
	}
	var last string
	for range 10 {
		last = newID("a") // 小写上级编号也认
	}
	if last != "A11" {
		t.Fatalf("A 下第 11 个子节点：%s", last)
	}
	for range 26 {
		last = newID("-")
	}
	if last != "AA" {
		t.Fatalf("第 27 个顶层节点：%s", last)
	}
	for range 26 {
		last = newID("a1")
	}
	if last != "A1aa" {
		t.Fatalf("字母层第 27 个子节点：%s", last)
	}
	if got := newID("A1AA"); got != "A1aa1" {
		t.Fatalf("大写写法的上级：%s", got)
	}
	mustRun(t, dir, "set", "a1A1", "--status", "进行中")
	if m, _ := readMeta(filepath.Join(nodesDir(dir), "A1a1-x", "README.md")); m["status"] != "进行中" {
		t.Fatalf("小写写法的编号没改到 A1a1：%v", m)
	}
	var out bytes.Buffer
	for _, id := range []string{"001", "1", "A01", "A1A1A"} {
		if run([]string{"set", id, "--status", "失败"}, dir, &out) == nil {
			t.Fatalf("%s 不是合格编号，应报错", id)
		}
	}
	tree := mustRun(t, dir, "tree")
	before := func(s, a, b string) bool {
		i, j := strings.Index(s, a), strings.Index(s, b)
		return i >= 0 && j >= 0 && i < j
	}
	if !before(tree, "\n  A2 [", "\n  A10 [") || !before(tree, "\nZ [", "\nAA [") || !before(tree, "\n    A1z [", "\n    A1aa [") {
		t.Fatalf("tree 顺序不对：\n%s", tree)
	}
	var ids []string
	for _, n := range projectView(dir).Nodes {
		ids = append(ids, n.ID)
	}
	s := " " + strings.Join(ids, " ") + " "
	if !before(s, " A2 ", " A10 ") || !before(s, " Z ", " AA ") || !strings.Contains(s, " A1a1 ") {
		t.Fatalf("网页节点顺序：%s", s)
	}
}

func TestNoRoot(t *testing.T) {
	var out bytes.Buffer
	if run([]string{"tree"}, t.TempDir(), &out) == nil {
		t.Fatal("没有 .agent 应报错")
	}
	// -C <项目根>：项目外运行，不用先 cd
	proj, outside := t.TempDir(), t.TempDir()
	mustRun(t, outside, "-C", proj, "init")
	if id := strings.Split(mustRun(t, outside, "-C", proj, "new", "-", "x"), "\n")[0]; id != "A" {
		t.Fatalf("-C new 得到 %q", id)
	}
	if _, err := os.Stat(filepath.Join(outside, ".agent")); err == nil {
		t.Fatal("-C 不应在当前目录建 .agent/")
	}
}

// 设了 AGENT_HUB_AS_MAIN 时，测试程序本身充当 agent-hub，供并发测试起多个真实进程。
var realCodexGoal func(string) string

func TestMain(m *testing.M) {
	if os.Getenv("AGENT_HUB_AS_MAIN") == "1" {
		os.Args = append([]string{"agent-hub"}, os.Args[1:]...)
		main()
		os.Exit(0)
	}
	home, _ := os.MkdirTemp("", "agent-hub-home") // 钩子会写 projects.json：所有测试（含子进程）都不碰真实 ~/.agent-hub
	os.Setenv("AGENT_HUB_HOME", home)
	os.Setenv("CODEX_HOME", filepath.Join(home, "codex")) // 中途复查会起 app-server 读 Goal：不碰真实 ~/.codex
	// 会话开始会改两端的压缩设置（compact.go）：也不碰真实 ~/.claude。有的测试清空上面的变量，清空后退回 HOME、USERPROFILE 下面
	os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	testHome = home
	compactLine = func(string) string { return "" }
	realCodexGoal = codexGoal
	codexGoal = func(string) string { return "测试替身 Goal" }
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// 多个会话（独立进程）同时 new：序号不重复、不缺号。
func TestConcurrentNew(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	const n = 20
	var replies [n]string
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "new", "-", fmt.Sprint("并发", i)) // 标题各不相同：目录名不同，只靠锁防撞号
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
			out, err := cmd.Output()
			if err != nil {
				t.Errorf("子进程建节点失败：%v，输出：%s", err, out)
				return
			}
			replies[i] = string(out)
		}()
	}
	wg.Wait()
	names, err := listNodes(dir)
	if err != nil || len(names) != n {
		t.Fatalf("应有 %d 个节点，实际 %v，错误 %v", n, names, err)
	}
	for i, name := range names {
		if want := string(rune('A' + i)); idOf(name) != want {
			t.Fatalf("应有连续编号，缺 %s，实际 %v", want, names)
		}
	}
	// 宿主提示也在标准输出上。逐行找编号，核对它指向该进程创建的节点。
	for i, reply := range replies {
		var ids []string
		for _, line := range strings.Split(reply, "\n") {
			if id := strings.TrimSpace(line); len(id) == 1 && id[0] >= 'A' && id[0] <= 'Z' {
				ids = append(ids, id)
			}
		}
		if len(ids) != 1 || !slices.Contains(names, fmt.Sprintf("%s-并发%d", ids[0], i)) {
			t.Errorf("并发%d 的返回编号与目录不符：%q，实际 %v", i, reply, names)
		}
	}
}

func TestSessionStart(t *testing.T) {
	var out bytes.Buffer
	dir := t.TempDir()
	sessionStart(strings.NewReader(`{"cwd":`+fmt.Sprintf("%q", dir)+`}`), "", &out)
	if s := out.String(); !strings.Contains(s, "未关联项目") || strings.Contains(s, "规程") || strings.Contains(s, "# 项目目标") {
		t.Fatalf("没有 .agent/ 时应只有未关联状态和选择入口：%q", s)
	}
	mustRun(t, dir, "init")
	os.WriteFile(filepath.Join(dir, ".agent", "lessons.md"), []byte("# 项目教训\n- 原始记录甲\n"), 0o666)
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# 项目规则\n- 规则甲\n"), 0o666)
	mustRun(t, dir, "new", "-", "第一件事")
	out.Reset()
	sessionStart(strings.NewReader(`{"cwd":`+fmt.Sprintf("%q", dir)+`}`), "", &out)
	if s := out.String(); strings.Contains(s, "规则甲") || !strings.Contains(s, "A [待定] 第一件事") {
		t.Fatalf("会话在项目根时工具自己读 AGENTS.md，不应注入：\n%s", s)
	}
	out.Reset()
	sessionStart(strings.NewReader(""), filepath.Join(dir, ".agent"), &out) // stdin 不是 JSON 时用传入的目录；子目录里 Codex 不读项目根的 AGENTS.md
	s := out.String()
	for _, want := range []string{"agent-hub new", "# 项目目标", "A [待定] 第一件事", "规则甲"} {
		if !strings.Contains(s, want) {
			t.Fatalf("注入缺 %q：\n%s", want, s)
		}
	}
	if strings.Contains(s, "原始记录甲") {
		t.Fatal("lessons.md 是原始记录，不应注入")
	}
	if u := fmt.Sprintf(hookUsage, ""); !strings.Contains(u, "A1a1") || strings.Contains(u, "003") || strings.Contains(u, "目录名不变") {
		t.Fatalf("用法里的编号写法不对：\n%s", u)
	}
}

// Claude 会话开始：钩子记下宿主工作区，之后的用户消息和工具批只用它（A19c 第 9 条）。返回同一会话的钩子输入，带一句用户打的字。
func claudeSession(t *testing.T, dir, sid string) string {
	t.Helper()
	in := jsonBody(map[string]string{"cwd": dir, "session_id": sid, "prompt": "接着做"})
	if err := sessionStart(strings.NewReader(in), "", io.Discard); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestPromptSubmit(t *testing.T) {
	var out bytes.Buffer
	dir := t.TempDir()
	promptSubmit(strings.NewReader(jsonBody(map[string]string{"cwd": dir, "prompt": "接着做"})), "", &out)
	if !strings.Contains(out.String(), "未关联项目") {
		t.Fatalf("没有 .agent/ 时应明确未关联：%q", out.String())
	}
	out.Reset()
	mustRun(t, dir, "init")
	os.WriteFile(filepath.Join(dir, ".agent", "goal.md"), []byte("# 项目目标\n\n目标一句。\n第二句。\n"), 0o666)
	defer func() { now = time.Now }()
	now = func() time.Time { return time.Date(2026, 12, 1, 13, 0, 0, 0, time.Local) }
	for i := range 20 { // 进行中节点多到清单放不下，验折叠
		mustRun(t, dir, "new", "-", fmt.Sprint("节点", i))
		if i > 0 {
			mustRun(t, dir, "set", encode([]int{i + 1}), "--status", "进行中", "--summary", strings.Repeat("长", 100))
		}
	}
	now = func() time.Time { return time.Date(2026, 12, 1, 13, 5, 0, 0, time.Local) } // 会话开始后没有新变化：只看进行中一栏
	promptSubmit(strings.NewReader(claudeSession(t, dir, "prompt")), "", &out)
	s := out.String()
	for _, want := range []string{"目标：目标一句。\n", "一件事一个节点", "进行中节点的编号"} {
		if !strings.Contains(s, want) {
			t.Fatalf("提醒缺 %q：\n%s", want, s)
		}
	}
	if strings.Contains(s, "- B ") || strings.Contains(s, "第二句") {
		t.Fatalf("提醒不该每条都列进行中的节点，也不列目标第二句：\n%s", s)
	}
	list, _, err := nodeList(dir, "prompt", true) // 定期反思仍列
	if err != nil || !strings.Contains(list, "- B 节点1 — 长") || !strings.Contains(list, "另有") || strings.Contains(list, "- A ") {
		t.Fatalf("反思的清单不对：%s %v", list, err)
	}
	// 提醒按编号指向用法的步骤，不复述步骤；用法改了编号，提醒要跟着改（A20b4）
	if !strings.Contains(s, "用法第 3 步") || !strings.Contains(hookUsage, "\n1. 开始前") || !strings.Contains(hookUsage, "\n3. 做完时") {
		t.Fatalf("提醒指向的用法步骤对不上：\n%s", s)
	}
	if n := len([]rune(list)); n > remindMax+len([]rune("进行中的节点：\n")) {
		t.Fatalf("节点清单 %d 字，超过 %d：\n%s", n, remindMax, s)
	}
}

// A20b2a：同项目别的会话新建、设进行中、改摘要的节点，送到正在做事的会话。样本照失败时的条件造：
// 13 个进行中节点（原算法整栏折成"另有 N 个"），新节点不排第一；每条消息提醒和两端定期反思都验，只在变化后第一次作为新变化出现。
func TestNodeListDeliversOtherSessionChange(t *testing.T) {
	home := isolateReview(t)
	dir := filepath.Join(home, "proj")
	mustRun(t, dir, "init")
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)
	defer func() { now = time.Now }()
	at := func(d time.Duration) { now = func() time.Time { return base.Add(d) } }
	at(0)
	for i := range 13 {
		mustRun(t, dir, "new", "-", fmt.Sprint("排查", i))
		mustRun(t, dir, "set", encode([]int{i + 1}), "--status", "进行中", "--summary", "进行中：在核对这张表的列和合计，下一步看结果")
	}
	codex := func(event, sid string) string {
		var out bytes.Buffer
		tr := filepath.Join(home, sid+".jsonl")
		os.WriteFile(tr, []byte(codexCLIUser+"\n"), 0o600)
		if err := codexHook(event, strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": sid, "transcript_path": tr})), dir, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	claude := func(f func(io.Reader, string, io.Writer) error, sid string) string {
		var out bytes.Buffer
		tr := filepath.Join(home, sid+".jsonl")
		os.WriteFile(tr, []byte(`{"type":"user","timestamp":"2026-12-11T10:05:00+08:00","message":{"content":"把表头改好"}}`+"\n"+changed), 0o600)
		if err := f(strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": sid, "transcript_path": tr})), "", &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	at(5 * time.Minute) // 10:05 四个会话开始；做事的两个各调一次工具，定期反思起算
	codex("SessionStart", "cx-msg")
	codex("SessionStart", "cx-tool")
	claude(sessionStart, "cl-msg")
	claude(sessionStart, "cl-tool")
	codex("PostToolUse", "cx-tool")
	claude(toolBatch, "cl-tool")
	at(11 * time.Minute) // 10:11 另一会话建共用节点（排在 D 下，不在第一个），10:15 设进行中、改摘要
	mustRun(t, dir, "new", "D", "共用表头")
	at(15 * time.Minute)
	mustRun(t, dir, "set", "D1", "--status", "进行中", "--summary", "负责各表共用的表头")
	want := "D1（进行中）共用表头 — 负责各表共用的表头"
	at(30 * time.Minute) // 10:30 发消息的会话：下一条提醒列出 D1
	for name, got := range map[string]string{"Codex 提醒": codex("UserPromptSubmit", "cx-msg"), "Claude 提醒": claude(promptSubmit, "cl-msg")} {
		if !strings.Contains(got, "上次提醒后新建或更新的节点") || !strings.Contains(got, want) {
			t.Fatalf("%s没列出新节点：\n%s", name, got)
		}
	}
	at(40 * time.Minute) // 下一条不再当新变化
	for name, got := range map[string]string{"Codex 提醒": codex("UserPromptSubmit", "cx-msg"), "Claude 提醒": claude(promptSubmit, "cl-msg")} {
		if strings.Contains(got, "上次提醒后新建或更新的节点") {
			t.Fatalf("%s重复列新变化：\n%s", name, got)
		}
	}
	at(5*time.Minute + reflectEvery + time.Minute) // 只调工具的会话：到点的定期反思里列出 D1（间隔是自定的 reflectEvery，不在这里定死）
	for name, got := range map[string]string{"Codex 反思": codex("PostToolUse", "cx-tool"), "Claude 反思": claude(toolBatch, "cl-tool")} {
		if !strings.Contains(got, "定期反思") || !strings.Contains(got, want) {
			t.Fatalf("%s没列出新节点：\n%s", name, got)
		}
	}
	// updated 只到分钟：变化和送出在同一分钟时，送出后再改的照列，下一次不重列（真实宿主实测出过重列）。
	msg := func() map[string]string {
		return map[string]string{"Codex 提醒": codex("UserPromptSubmit", "cx-msg"), "Claude 提醒": claude(promptSubmit, "cl-msg")}
	}
	at(50 * time.Minute)
	for _, v := range []string{"第二版摘要", "第三版摘要"} {
		mustRun(t, dir, "set", "D1", "--summary", v)
		for name, got := range msg() {
			if !strings.Contains(got, "D1（进行中）共用表头 — "+v) {
				t.Fatalf("%s同一分钟里的变化没列：\n%s", name, got)
			}
		}
	}
	at(60 * time.Minute)
	for name, got := range msg() {
		if strings.Contains(got, "上次提醒后新建或更新的节点") {
			t.Fatalf("%s重列同一分钟送过的变化：\n%s", name, got)
		}
	}
}

// 会话恢复（resume、压缩、线程恢复）会再跑 SessionStart，它不能吞掉上次提醒后的变化。原先出过的错：
// 外面 set A、set B、new C 后 resume，SessionStart 先把 A、B 记成已送出，紧接着的提醒就不列了。
func TestNodeListSurvivesResume(t *testing.T) {
	home := isolateReview(t)
	dir := filepath.Join(home, "proj")
	mustRun(t, dir, "init")
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)
	defer func() { now = time.Now }()
	at := func(d time.Duration) { now = func() time.Time { return base.Add(d) } }
	at(0)
	mustRun(t, dir, "new", "-", "甲事")
	mustRun(t, dir, "new", "-", "乙事")
	mustRun(t, dir, "set", "A", "--status", "进行中", "--summary", "旧摘要")
	hook := map[string]func(event, sid string) string{
		"Codex": func(event, sid string) string {
			var out bytes.Buffer
			tr := filepath.Join(home, sid+".jsonl")
			os.WriteFile(tr, []byte(codexCLIUser+"\n"), 0o600)
			if err := codexHook(event, strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": sid, "transcript_path": tr})), dir, &out); err != nil {
				t.Fatal(err)
			}
			return out.String()
		},
		"Claude": func(event, sid string) string {
			var out bytes.Buffer
			tr := filepath.Join(home, sid+".jsonl")
			os.WriteFile(tr, []byte(`{"type":"user","timestamp":"2026-12-11T10:01:00+08:00","message":{"content":"继续"}}`+"\n"), 0o600)
			f := map[string]func(io.Reader, string, io.Writer) error{"SessionStart": sessionStart, "UserPromptSubmit": promptSubmit}[event]
			if err := f(strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": sid, "transcript_path": tr})), "", &out); err != nil {
				t.Fatal(err)
			}
			return out.String()
		},
	}
	for tool, h := range hook { // 会话开始，两轮
		sid := "s-" + tool
		at(time.Minute)
		h("SessionStart", sid)
		h("UserPromptSubmit", sid)
		at(2 * time.Minute)
		h("UserPromptSubmit", sid)
	}
	at(5 * time.Minute) // 外面改节点：A 改摘要、B 设进行中、新建待定的 C
	mustRun(t, dir, "set", "A", "--summary", "新摘要")
	mustRun(t, dir, "set", "B", "--status", "进行中")
	mustRun(t, dir, "new", "-", "丙事")
	at(8 * time.Minute) // resume：SessionStart 先跑，同一分钟里第三轮提醒
	for tool, h := range hook {
		sid := "s-" + tool
		h("SessionStart", sid)
		got := h("UserPromptSubmit", sid)
		for _, want := range []string{"A（进行中）甲事 — 新摘要", "B（进行中）乙事", "C（待定）丙事"} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s resume 后的提醒缺 %q：\n%s", tool, want, got)
			}
		}
	}
}

// 会话开在项目外：执行代理明确选择后注入完整内容，恢复时保留选择。
func TestAssociate(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	base := t.TempDir()
	proj := filepath.Join(base, "demo-proj")
	mustRun(t, base, "-C", "demo-proj", "init") // init 建目录、登记项目
	mustRun(t, proj, "new", "-", "第一件事")
	mustRun(t, proj, "set", "A", "--status", "进行中")
	os.WriteFile(filepath.Join(proj, "AGENTS.md"), []byte("# 项目规则\n- 规则乙\n"), 0o666) // 项目外会话工具读不到它，要注入
	outside := t.TempDir()
	steps := []struct {
		f            func(io.Reader, string, io.Writer) error
		prompt, want string
	}{
		{sessionStart, "", "未关联项目"},
		{promptSubmit, "今天天气怎样", "未关联项目"},
		{promptSubmit, "继续做Demo-Proj项目", "未关联项目"},
		{promptSubmit, "无关的话", "[agent-hub 提醒]"},
		{sessionStart, "", "A [进行中] 第一件事"},
		{sessionStart, "", "规则乙"},
	}
	for i, st := range steps {
		if i == 3 {
			if got := mustRun(t, outside, "use", "--session", "s-1", "Demo-Proj"); !strings.Contains(got, "规则乙") {
				t.Fatal(got)
			}
		}
		var b bytes.Buffer
		in, _ := json.Marshal(map[string]string{"cwd": outside, "session_id": "s-1", "prompt": st.prompt})
		st.f(bytes.NewReader(in), "", &b)
		if s := b.String(); (st.want == "" && s != "") || !strings.Contains(s, st.want) {
			t.Fatalf("第 %d 步缺 %q：%s", i+1, st.want, s)
		}
		// 未关联时：整段说明只在会话开始送；每条消息只有状态和 use 命令，不加载项目（A20a3d）
		if s := b.String(); i < 3 && strings.Contains(s, "第一件事") || i == 0 && !strings.Contains(s, "命令入口") || (i == 1 || i == 2) && (strings.Contains(s, "命令入口") || strings.Contains(s, " init`") || !strings.Contains(s, " use ")) {
			t.Fatalf("第 %d 步未关联输出不对：%s", i+1, s)
		}
	}
}

// 同一棵树的 Codex 输出不误报 PATH；Claude 的用法保持原样。
func TestInjectCommandPath(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	var codex, claude strings.Builder
	if err := inject(dir, false, false, &codex); err != nil {
		t.Fatal(err)
	}
	if err := inject(dir, false, true, &claude); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(codex.String(), "agent-hub 命令在 Bash 与 PowerShell 的 PATH 上") || !strings.Contains(codex.String(), "完整路径") {
		t.Fatal("Codex 应使用启动说明里的完整 exe 路径，不能声称在 PATH 上")
	}
	if !strings.Contains(claude.String(), fmt.Sprintf(hookUsage, dir)) {
		t.Fatal("Claude 的用法不应改变")
	}
	// 两边只允许命令路径说明不同，目标、节点树等内容必须保留。
	start := "\n# 项目目标"
	cx, cl := strings.Index(codex.String(), start), strings.Index(claude.String(), start)
	if cx < 0 || cl < 0 || codex.String()[cx:] != claude.String()[cl:] {
		t.Fatal("调用方不同不应改变目标和节点树")
	}
}

// 会话开始注入只带树的前两层（整行）和更深的进行中节点（只写编号标题）；tree 仍是全树（A19c 第 20 条）。
func TestInjectBriefTree(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	for _, a := range [][2]string{{"-", "项目"}, {"A", "功能"}, {"A1", "做完的"}, {"A1a", "在做的"}, {"A1a", "没做的"}} { // A ← A1 ← A1a ← A1a1、A1a2
		mustRun(t, dir, "new", a[0], a[1])
	}
	mustRun(t, dir, "set", "A1", "--summary", "功能摘要")
	mustRun(t, dir, "set", "A1a", "--status", "已完成", "--summary", "做完摘要")
	mustRun(t, dir, "set", "A1a1", "--status", "进行中", "--summary", "在做摘要")
	var inj strings.Builder
	inject(dir, false, true, &inj)
	_, tree, _ := strings.Cut(inj.String(), "完整的树用 agent-hub tree 查看。\n")
	if want := "A [待定] 项目（刚刚更新）\n  A1 [待定] 功能 — 功能摘要（刚刚更新）\n    A1a1 [进行中] 在做的\n"; tree != want {
		t.Fatalf("注入的树：%q\n应为：%q", tree, want)
	}
	if full := mustRun(t, dir, "tree"); !strings.Contains(full, "    A1a [已完成] 做完的 — 做完摘要") || !strings.Contains(full, "A1a2 [待定] 没做的") {
		t.Fatalf("tree 应是全树：\n%s", full)
	}
}

// Claude 注入超限时，第二层已完成、终止、失败的节点不带摘要，行数不变；不超限和 Codex 照旧（A20a11a）。
func TestInjectTrimOverLimit(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "功能")
	mustRun(t, dir, "set", "A", "--summary", "顶层摘要")
	sts := []string{"已完成", "终止", "失败", "进行中", "待定"}
	for i, st := range sts { // A1…A5
		mustRun(t, dir, "new", "A", "第二层"+st)
		mustRun(t, dir, "set", fmt.Sprintf("A%d", i+1), "--status", st, "--summary", "摘要"+st)
	}
	mustRun(t, dir, "new", "A4", "更深")
	mustRun(t, dir, "set", "A4a", "--status", "进行中")
	start := func(tool string) string {
		var out strings.Builder
		if err := sessionStartFor(strings.NewReader(jsonBody(map[string]string{"cwd": dir})), dir, &out, tool); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	full, _ := treeSection(dir, false)
	if !strings.Contains(start("claude"), full) {
		t.Fatal("不超限时 Claude 注入的树应照旧")
	}
	for i, st := range sts {
		mustRun(t, dir, "set", fmt.Sprintf("A%d", i+1), "--summary", "摘要"+st+strings.Repeat("长", injectMax/4))
	}
	full, _ = treeSection(dir, false)
	if !strings.Contains(start("codex"), full) {
		t.Fatal("Codex 注入的树应照旧")
	}
	out := start("claude")
	if strings.HasPrefix(out, "警告") || utf8.RuneCountInString(out) > injectMax || !strings.Contains(out, "第二层已完成、终止、失败的节点不带摘要") {
		t.Fatalf("去摘要后应不超限、不警告，标题写明：%d 字 %.120s", utf8.RuneCountInString(out), out)
	}
	for i, st := range sts {
		row := fmt.Sprintf("\n  A%d [%s] 第二层%s", i+1, st, st)
		_, rest, ok := strings.Cut(out, row)
		line, _, _ := strings.Cut(rest, "\n")
		if keep := st == "进行中" || st == "待定"; !ok || strings.Contains(line, "摘要") != keep {
			t.Fatalf("第二层 %s 行（应带摘要 %v）：%q", st, keep, line)
		}
	}
	if !strings.Contains(out, "\nA [待定] 功能 — 顶层摘要") || !strings.Contains(out, "\n    A4a [进行中] 更深\n") {
		t.Fatalf("第一层和更深的进行中节点应照旧：%s", out)
	}
}

func TestInjectWarnsOverLimit(t *testing.T) {
	dir := t.TempDir()
	initProject(dir, io.Discard)
	in := jsonBody(map[string]string{"cwd": dir, "session_id": "warn", "transcript_path": filepath.Join(dir, "t.jsonl")})
	start := func() string {
		var out strings.Builder
		if err := sessionStartFor(strings.NewReader(in), dir, &out, "claude"); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if strings.HasPrefix(start(), "警告") {
		t.Fatal("没超限也警告")
	}
	// 注入正文不超限、加上会话目标和 setup 提示才超限：也警告，会话目标紧跟警告（A19c 第 21 条）
	goalKnown(t, "warn")
	var inj strings.Builder
	inject(dir, false, true, &inj)
	goal := "# 项目目标\n" + strings.Repeat("目", injectMax-utf8.RuneCountInString(inj.String())-30)
	os.WriteFile(filepath.Join(dir, ".agent", "goal.md"), []byte(goal), 0o666)
	inj.Reset()
	inject(dir, false, true, &inj)
	out := start()
	if n := utf8.RuneCountInString(inj.String()); n > injectMax || n < injectMax-60 {
		t.Fatalf("样本没落在注入不超限、整段超限的区间：注入 %d 字", n)
	}
	if _, rest, ok := strings.Cut(out, "\n\n"); !strings.HasPrefix(out, "警告：本次输出 ") || !ok || !strings.HasPrefix(rest, goalNow("warn")) {
		t.Fatalf("整段超限没警告，或会话目标不在警告之后：%.200s", out)
	}
	os.WriteFile(filepath.Join(dir, ".agent", "goal.md"), []byte(strings.Repeat("目", injectMax)), 0o666)
	out = start()
	if !strings.HasPrefix(out, "警告：本次输出 ") || !strings.Contains(out, strings.Repeat("目", injectMax)) {
		t.Fatalf("超限没警告或丢了内容：%.80s", out)
	}
	// Codex：不加警告，内容不少（A20c3）
	var codex strings.Builder
	sessionStartFor(strings.NewReader(""), dir, &codex, "codex")
	if strings.HasPrefix(codex.String(), "警告") || !strings.Contains(codex.String(), strings.Repeat("目", injectMax)) {
		t.Fatalf("Codex 下不该有超限警告：%.80s", codex.String())
	}
	// hooks.json 的无参入口按 Claude 处理，没有 session_id 也不猜成 Codex（A19c 第 2 条）
	t.Setenv("USERPROFILE", t.TempDir()) // 入口会修桌面快捷方式
	cmd := exec.Command(os.Args[0], "hook", "session-start")
	cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
	cmd.Stdin = strings.NewReader(jsonBody(map[string]string{"cwd": dir}))
	if claude, err := cmd.Output(); err != nil || !strings.HasPrefix(string(claude), "警告：本次输出 ") {
		t.Fatalf("Claude Code 钩子下超限应警告：%v %.80s", err, claude)
	}
}

// 目标确认（A18a、A18a1、A16b）：无记录先问；旧记录先查来源；真实证据迁移后不重问。
func TestGoalConfirm(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	os.WriteFile(filepath.Join(dir, ".agent", "goal.md"), []byte("# 项目目标\n\n目标一句。\n"), 0o666)
	in := claudeSession(t, dir, "confirm")
	hook := func(f func(io.Reader, string, io.Writer) error, _ string) string {
		var b bytes.Buffer
		f(strings.NewReader(in), dir, &b)
		return b.String()
	}
	var inj strings.Builder
	inject(dir, false, true, &inj)
	if !strings.HasPrefix(inj.String(), goalAsk) || !strings.HasPrefix(hook(promptSubmit, ""), "[agent-hub 提醒] "+goalAsk) {
		t.Fatalf("没有确认行时应先要求确认：\n%s", inj.String()[:200])
	}
	os.WriteFile(filepath.Join(dir, ".agent", "goal-confirmed.md"), []byte("2026-01-05 对\n"), 0o666)
	inj.Reset()
	inject(dir, false, true, &inj)
	p := hook(promptSubmit, "")
	if strings.Contains(inj.String(), goalAsk) || !strings.Contains(p, "来源待核") || !strings.Contains(p, "原始会话") {
		t.Fatalf("旧确认应先查来源，不应直接重问：\n%s", p)
	}
	tr := goalTranscript(t, claudeGoalQuestion, claudeGoalReply)
	mustRun(t, dir, "confirm-goal", "--tool", "claude", "--transcript", tr, "--question-line", "1", "--reply-line", "2")
	inj.Reset()
	inject(dir, false, true, &inj)
	p = hook(promptSubmit, "")
	if strings.Contains(inj.String(), goalAsk) || strings.Contains(inj.String(), "来源待核。先查") || !strings.HasPrefix(p, "[agent-hub 提醒] 目标：目标一句。\n") {
		t.Fatalf("真实确认迁移后不该重问：\n%s", p)
	}
}

// 动过一次手：只查只答的轮不反思
const changed = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":"a.go"}}]}}` + "\n"

// 定期反思：首次只起算；满 30 分钟时附反思要求和摘要文件；紧接着的下一次不再附。用户说话时不先反思，免得他等。
func TestReflect(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "节点")
	mustRun(t, dir, "set", "A", "--status", "进行中")
	tr := filepath.Join(dir, "t.jsonl")
	os.WriteFile(tr, []byte(`{"type":"user","timestamp":"2026-12-01T13:00:00Z","message":{"content":"把 A 做完"}}
{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-01T13:00:00Z","content":"把 A 做完"}
{"type":"user","timestamp":"2026-12-01T13:01:00Z","message":{"content":[{"type":"tool_result","content":"x"}]}}
{"type":"user","isSidechain":true,"timestamp":"2026-12-01T13:02:00Z","message":{"content":"子代理的派活"}}
{"type":"assistant","timestamp":"2026-12-01T13:03:00Z","message":{"content":[{"type":"text","text":"在核对第三张表"}]}}
`+changed), 0o666)
	claudeSession(t, dir, "s1")
	in := jsonBody(map[string]string{"session_id": "s1", "transcript_path": tr, "cwd": dir, "prompt": "接着做"})
	defer func() { now = time.Now }()
	at := func(m int) string {
		now = func() time.Time { return time.Date(2026, 12, 1, 13, m, 0, 0, time.UTC) }
		var said, out bytes.Buffer
		promptSubmit(strings.NewReader(in), "", &said)
		if s := said.String(); strings.Contains(s, "定期反思") || !strings.Contains(s, "纠正你") {
			t.Fatalf("用户说话时只给普通提醒：\n%s", s)
		}
		toolBatch(strings.NewReader(in), "", &out)
		return out.String()
	}
	if s := at(10); strings.Contains(s, "定期反思") {
		t.Fatalf("第一条消息不该反思：\n%s", s)
	}
	s := at(10 + reflectMins) // 到点的数是自定的 reflectEvery，不在这里定死（A22g1）
	if !strings.Contains(s, "定期反思") || !strings.Contains(s, checkerEffort) {
		t.Fatalf("满 30 分钟应反思，检查代理的强度写明：\n%s", s)
	}
	d := readFile(t, filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "s1.digest.md"))
	if !strings.Contains(d, fmt.Sprintf("距用户上一条消息：%d 分钟", 10+reflectMins)) || strings.Count(digestPart(d, "用户最近的原话"), "把 A 做完") != 1 || !strings.Contains(digestPart(d, "从第一次到现在的经过"), "用户：把 A 做完｜动手 1 次｜停下时说：在核对第三张表") || strings.Contains(d, "子代理") {
		t.Fatalf("摘要不对：\n%s", d)
	}
	if s := at(11 + reflectMins); strings.Contains(s, "定期反思") {
		t.Fatalf("刚反思过不该再反思：\n%s", s)
	}
}

// 到点时他刚问了一句、会话才查了一下：先答他，过几分钟还在做再派
func TestReflectWaitsAfterUserSpoke(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "节点")
	mustRun(t, dir, "set", "A", "--status", "进行中")
	defer func() { now = time.Now }()
	start := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	look := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"curl -s https://example.com/hours"}}]}}` + "\n"
	for i, said := range []string{"周末几点开门", "把报名表重排一遍"} {
		now = func() time.Time { return start }
		sid := fmt.Sprintf("spoke%d", i)
		tr := filepath.Join(dir, sid+".jsonl")
		os.WriteFile(tr, []byte(`{"type":"user","timestamp":"2026-12-01T13:40:00Z","message":{"content":"`+said+`"}}`+"\n"+look), 0o666)
		claudeSession(t, dir, sid)
		in := jsonBody(map[string]string{"session_id": sid, "transcript_path": tr, "cwd": dir})
		at := func(d time.Duration) string {
			now = func() time.Time { return start.Add(d) }
			var out bytes.Buffer
			toolBatch(strings.NewReader(in), "", &out)
			return out.String()
		}
		at(0) // 起算
		spoke := 40 * time.Minute
		if s := at(spoke + quickMax - time.Second); strings.Contains(s, "定期反思") {
			t.Errorf("%s：刚开口就派复查：\n%s", said, s)
		}
		if s := at(spoke + quickMax + reflectRetry); !strings.Contains(s, "定期反思") {
			t.Errorf("%s：还在做，到点该派：\n%s", said, s)
		}
	}
}

func TestConcurrentReflection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGENT_HUB_HOME", home)
	reflectDue("concurrent")
	clock := filepath.Join(home, "sessions", "concurrent.reflect")
	due := now().Add(-reflectEvery - time.Minute).Format(time.RFC3339)
	if err := os.WriteFile(clock, []byte(due), 0o666); err != nil {
		t.Fatal(err)
	}
	// 并行的工具同时到点，只有一个去读记录、派发。
	got := make(chan bool, 8)
	for range cap(got) {
		go func() { got <- reflectDue("concurrent") }()
	}
	n := 0
	for range cap(got) {
		if <-got {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("应只派发一次，得到 %d 次", n)
	}
}

// 检查代理的强度固定：角色文件管新开的会话，派活说明管已经开着的
func TestCheckerEffort(t *testing.T) {
	role := strings.Replace(readFile(t, "agents/checker.md"), "\neffort: ", "\neffort 填 ", 1)
	for _, s := range []string{role, reviewDispatch("claude", "f", "")} {
		if !strings.Contains(s, checkerEffort) {
			t.Errorf("没写强度，会跟着会话走：%.300s", s)
		}
	}
}

func TestReflectionRetriesAfterFailure(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		for _, failure := range []string{"open", "read", "write"} {
			t.Run(tool+"/"+failure, func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("AGENT_HUB_HOME", home)
				t.Setenv("USERPROFILE", home)
				t.Setenv("HOME", home)
				tr := filepath.Join(home, "rollout.jsonl")
				run := func() string {
					if tool == "codex" {
						return codexReflection(home, "retry", tr)
					}
					return reflection("retry", tr)
				}
				if got := run(); got != "" {
					t.Fatal("首次调用只应起算", got)
				}
				clock := filepath.Join(home, "sessions", "retry.reflect")
				due := now().Add(-reflectEvery - time.Minute).Format(time.RFC3339)
				if err := os.WriteFile(clock, []byte(due), 0o666); err != nil {
					t.Fatal(err)
				}
				file := filepath.Join(home, "sessions", "retry.digest.md")
				writeTranscript := func() {
					if err := os.WriteFile(tr, []byte(changed), 0o666); err != nil {
						t.Fatal(err)
					}
				}
				if failure == "read" { // 目录可以打开，读取时才报错
					if err := os.Mkdir(tr, 0o777); err != nil {
						t.Fatal(err)
					}
				}
				if failure == "write" {
					writeTranscript()
					if err := os.Mkdir(file, 0o777); err != nil {
						t.Fatal(err)
					}
				}
				if got := run(); strings.Contains(got, "中途复查") {
					t.Fatal("失败时不能派发", got)
				}
				if failure != "write" {
					if failure == "read" {
						if err := os.Remove(tr); err != nil {
							t.Fatal(err)
						}
					}
					writeTranscript()
				} else if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
				if got := run(); got != "" {
					t.Fatal("没送成时，不能每用一次工具都整份重读", got)
				}
				defer func(old func() time.Time) { now = old }(now)
				later := now().Add(reflectRetry + time.Second)
				now = func() time.Time { return later }
				if got := run(); !strings.Contains(got, "中途复查") || readFile(t, file) == "" {
					t.Fatal("恢复后过几分钟没有补派复查", got)
				}
				if got := run(); got != "" {
					t.Fatal("成功后重复派发", got)
				}
			})
		}
	}
}

// 回合中间（PostToolBatch）也反思（A10e1）：子代理里不反思，也不耗掉到点；没有进行中节点时不反思。
func TestToolBatchReflect(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "节点")
	mustRun(t, dir, "set", "A", "--status", "进行中")
	tr := filepath.Join(dir, "t.jsonl")
	os.WriteFile(tr, []byte(`{"type":"user","timestamp":"2026-12-01T13:00:00Z","message":{"content":"把 A 做完"}}
`+changed), 0o666)
	claudeSession(t, dir, "s2")
	defer func() { now = time.Now }()
	at := func(m int, agent string) string {
		now = func() time.Time { return time.Date(2026, 12, 1, 13, m, 0, 0, time.UTC) }
		var out bytes.Buffer
		toolBatch(strings.NewReader(fmt.Sprintf(`{"session_id":"s2","transcript_path":%q,"cwd":%q,"agent_id":%q}`, tr, dir, agent)), "", &out)
		return out.String()
	}
	if s := at(10, ""); s != "" {
		t.Fatalf("第一批不该反思：\n%s", s)
	}
	if s := at(10+reflectMins, "sub1"); s != "" {
		t.Fatalf("子代理里不该反思：\n%s", s)
	}
	s := at(10+reflectMins, "")
	var o struct {
		H struct{ HookEventName, AdditionalContext string } `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(s), &o) != nil || o.H.HookEventName != "PostToolBatch" || !strings.Contains(o.H.AdditionalContext, "定期反思") {
		t.Fatalf("满 30 分钟应在回合中间反思（子代理不能耗掉到点）：\n%s", s)
	}
	if s := at(11+reflectMins, ""); s != "" {
		t.Fatalf("刚反思过不该再反思：\n%s", s)
	}
	mustRun(t, dir, "set", "A", "--status", "已完成")
	if s := at(50+reflectMins, ""); s != "" {
		t.Fatalf("没有进行中节点不该反思：\n%s", s)
	}
}

// 没接入的项目也反思：多数项目没接入。只查只答的轮不反思。
func TestReflectWithoutProject(t *testing.T) {
	home := isolateReview(t)
	os.MkdirAll(filepath.Join(hubHome(), "sessions"), 0o777)
	for _, c := range []struct {
		name, body string
		want       bool
	}{
		{"改了合同", changed, true},
		{"跑了统计脚本", strings.Replace(changed, `"Edit","input":{"file_path":"a.go"}`, `"Bash","input":{"command":"python stats.py"}`, 1), true},
		{"只看了一眼库存", strings.Replace(changed, `"Edit","input":{"file_path":"a.go"}`, `"Bash","input":{"command":"ls stock"}`, 1), false},
		{"连着查了四十分钟资料", `{"type":"user","timestamp":"2026-12-01T09:00:00Z","message":{"content":"查清供应商"}}` + "\n" + `{"type":"assistant","timestamp":"2026-12-01T09:40:00Z","message":{"content":[{"type":"text","text":"还在查"}]}}` + "\n", true},
		{"改完以后用户又问了一句", changed + `{"type":"user","message":{"content":"现在多少了"}}` + "\n", false},
	} {
		sid := fmt.Sprint("free-reflect-", len(c.body))
		tr := filepath.Join(home, sid+".jsonl")
		os.WriteFile(tr, []byte(`{"type":"user","message":{"content":"把这份东西做好"}}`+"\n"+c.body), 0o600)
		writeFile(filepath.Join(hubHome(), "sessions", sid+".reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)))
		var out bytes.Buffer
		if err := toolBatch(strings.NewReader(jsonBody(map[string]string{"cwd": home, "session_id": sid, "transcript_path": tr})), home, &out); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), "定期反思"); got != c.want {
			t.Errorf("%s：反思=%v，应为 %v", c.name, got, c.want)
		}
	}
}

// Codex 端没接入的项目同样反思，且摘要带经过。
func TestCodexReflectWithoutProject(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	tr := csRollout(t, csTop, false, "")
	csHook(t, "SessionStart", csTop, tr, dir)
	writeFile(filepath.Join(hubHome(), "sessions", csTop+".reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)))
	if got := csHook(t, "PostToolUse", csTop, tr, dir); !strings.Contains(got, "定期反思") {
		t.Fatalf("没接入的项目没反思：%s", got)
	}
	if d := readFile(t, filepath.Join(hubHome(), "sessions", csTop+".digest.md")); !strings.Contains(d, "## 从第一次到现在的经过") {
		t.Fatalf("摘要没带经过：%s", d)
	}
}

// 经过：一轮一行，自己一直做的每半小时另起一行，中间太多时略去并写明，子代理交回的行号带上。
func TestCourse(t *testing.T) {
	var c course
	stamp := func(m int) string {
		return time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).Add(time.Duration(m) * time.Minute).Format(time.RFC3339)
	}
	c.open(3, stamp(0), "用户：把报价单做出来")
	c.row(5, stamp(2)).acts++
	c.row(9, stamp(3)).last = "单价对不上，先改了税率"
	c.row(12, stamp(3+reflectMins)).acts++
	got := c.text()
	for _, want := range []string{"- 第 3 行 12-01 09:00 用户：把报价单做出来｜动手 1 次｜停下时说：单价对不上，先改了税率\n", "- 第 12 行 12-01 09:33｜动手 1 次\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺 %q：\n%s", want, got)
		}
	}
	for i := range courseHead + courseTail {
		c.open(100+i, stamp(100+i), "用户：再改")
	}
	if got = c.text(); !strings.Contains(got, "中间 2 轮没列") || !strings.Contains(got, "把报价单做出来") || strings.Count(got, "\n- 第") != courseHead+courseTail {
		t.Errorf("略去中间不对：\n%s", got)
	}
}

// 委派式会话（A21b5，记录格式取自真实会话）：开场任务、跨会话消息开启一轮，子代理交回、task-notification 不开。
const (
	openTask = `{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"content":"<system-reminder>\nLinked sessions now.\n</system-reminder>\n\nBackground (from the session that started this one):\n开场背景\n\nTask:\n接手 A1b"}}` + "\n"
	crossQ   = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:20:00Z","content":"<cross-session-message from=\"bridge:x\" hop-chain=\"h1\" from-name=\"对接\">\n委派方第二条\n</cross-session-message>"}` + "\n"
	crossU   = `{"type":"user","timestamp":"2026-12-03T10:20:01Z","message":{"content":"Another Claude session sent a message:\n<cross-session-message from=\"bridge:x\" from-name=\"对接\">\n委派方第二条\n</cross-session-message>\n\nThis came from another Claude session — not typed by your user."}}` + "\n"
	handA    = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:30:00Z","content":"<agent-message from=\"a1\">\n[Subagent hand-back] 交回正文\n</agent-message>"}` + "\n" +
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:30:00Z","content":"<task-notification>\n<task-id>a1</task-id>\n<tool-use-id>toolu_1</tool-use-id>\n<status>completed</status>\n</task-notification>"}` + "\n" +
		`{"type":"user","timestamp":"2026-12-03T10:30:01Z","message":{"content":"Another Claude session sent a message:\n<agent-message from=\"a1\">\n[Subagent hand-back] 交回正文\n</agent-message>"}}` + "\n"
	sayReport = `{"type":"assistant","message":{"content":[{"type":"text","text":"做完了，汇报如下。"}]}}` + "\n"
)

// 平台注入的消息（A21b5a）：user 记录带 isMeta；定时自查另有一条不带 isMeta、正文相同的排队记录；跨会话消息的 user 记录也带 isMeta。
const (
	metaU  = `{"type":"user","timestamp":"2026-12-03T10:40:00Z","isMeta":true,"message":{"content":"Your response above was cut off mid-stream. Resume directly."}}` + "\n"
	wakeQ  = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:41:00Z","content":"【定时自查，不是用户输入】看进度"}` + "\n"
	wakeU  = `{"type":"user","timestamp":"2026-12-03T10:41:01Z","isMeta":true,"message":{"content":"【定时自查，不是用户输入】看进度"}}` + "\n"
	typedU = `{"type":"user","timestamp":"2026-12-03T10:05:00Z","message":{"content":"用户亲手打的"}}` + "\n"
)

var crossUMeta = strings.Replace(crossU, `"type":"user",`, `"type":"user","isMeta":true,`, 1)

func TestDigestMeta(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(tr, []byte(openTask+typedU+metaU+wakeQ+wakeU+crossUMeta), 0o666)
	d, _, _ := digest(tr)
	if !strings.Contains(digestPart(d, "用户最近的原话"), "用户亲手打的") || !strings.Contains(digestPart(d, "原生委派来源"), "委派方第二条") || strings.Contains(d, "cut off") || strings.Contains(d, "定时自查") {
		t.Errorf("摘要应有用户的话和委派方消息，没有平台注入的：\n%s", d)
	}
}

// 摘要的一节：从"## head"到下一个"## "。
func digestPart(d, head string) string {
	_, s, _ := strings.Cut(d, "## "+head+"\n")
	s, _, _ = strings.Cut(s, "\n## ")
	return s
}

func TestNarrationEvidence(t *testing.T) {
	isolateReview(t)
	const tag = "\x42\x09narration\x12\x01\x01"
	sign := base64.StdEncoding.EncodeToString([]byte(tag))
	for _, job := range []string{"整理菜单", "校对教案"} {
		t.Run(job, func(t *testing.T) {
			tr := filepath.Join(t.TempDir(), "t.jsonl")
			goal := "本会话目标：" + job
			block := func(kind, msg, sig string) string {
				return goalLines(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
					map[string]any{"type": kind, "thinking": msg, "signature": sig},
				}}})
			}
			aside := block("thinking", goal, sign)
			reply := goalLines(goalUser("进度呢"))
			if _, _, err := goalEvidence("claude", []byte(aside), []byte(reply)); err == nil {
				t.Error("宿主改写不能当成确认问题")
			}
			question := goalLines(goalSays(goal))
			if _, _, err := goalEvidence("claude", []byte(question), []byte(strings.Replace(aside, "assistant", "user", 1))); err == nil {
				t.Error("改写不能代替用户回答")
			}
			if _, _, err := goalEvidence("claude", []byte(question), []byte(goalLines(goalUser("对")))); err != nil {
				t.Error(err)
			}
			mixed := strings.Replace(aside, "]}", `,{"type":"text","text":"正式答复"}]}`, 1)
			if q, _, err := goalEvidence("claude", []byte(mixed), []byte(reply)); err != nil || q != "正式答复" {
				t.Errorf("同条消息只取原文：%q %v", q, err)
			}
			input := goalLines(goalUser(job)) + mixed +
				block("redacted_thinking", "错块", sign) + block("thinking", "截断", sign+"!") +
				block("thinking", "同名", base64.StdEncoding.EncodeToString([]byte("not-narration")))
			if err := os.WriteFile(tr, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			scan, err := reviewScan("claude", tr, "case27")
			if err != nil {
				t.Fatal(err)
			}
			d, _, _ := digest(tr)
			for _, part := range []string{d, scan.records} {
				if !strings.Contains(part, "正式答复") || !strings.Contains(part, "改写") || !strings.Contains(part, goal) {
					t.Errorf("进度、标注或正式答复丢失：%s", part)
				}
				for _, bad := range []string{"错块", "截断", "同名"} {
					if strings.Contains(part, bad) {
						t.Errorf("误收%s", bad)
					}
				}
			}
			if strings.Contains(scan.evidence, goal) || !strings.Contains(digestPart(d, "从第一次到现在的经过"), "正式答复") {
				t.Error("改写不能替代正式答复")
			}
		})
	}
}

// 做事途中说的话，宿主存成改写过的短句：摘要里要有，但不占名额，不挤掉真正的答复；真正的思考不进摘要。
func TestDigestNarration(t *testing.T) {
	block := func(kind, text, sign string) string {
		return `{"type":"assistant","timestamp":"2026-12-24T00:00:00Z","message":{"content":[{"type":"` + kind + `","` + kind + `":"` + text + `","signature":"` + base64.StdEncoding.EncodeToString([]byte(sign)) + `"}]}}` + "\n"
	}
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(tr, []byte(typedU+block("text", "真正的答复", "")+strings.Repeat(block("thinking", "途中的短句", "\x42\x09narration\x12\x01\x01"), digestSays+1)+block("thinking", "心里想的", "\x08\x10")), 0o666)
	d, _, _ := digest(tr)
	says := digestPart(d, "助手最近说的话")
	if !strings.Contains(says, "真正的答复") || strings.Count(says, "途中的短句") != digestSays+1 || strings.Contains(d, "心里想的") {
		t.Errorf("短句要在、答复不能被挤掉、思考不能进：\n%s", d)
	}
}

// "用户最近的原话"下只有人打的字，委派方的话另成一节（A21b5e）：读的一方按标题就分得清谁说的。
func TestDigestSplitsDelegated(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(tr, []byte(openTask+typedU+crossQ+crossU), 0o666)
	d, _, _ := digest(tr)
	users, del := digestPart(d, "用户最近的原话"), digestPart(d, "原生委派来源")
	if !strings.Contains(users, "用户亲手打的") || strings.Contains(users, "委派方第二条") || strings.Contains(users, "开场背景") {
		t.Errorf("用户一节应只有人打的字：\n%s", d)
	}
	if !strings.Contains(del, "开场背景") || !strings.Contains(del, "委派方第二条") || strings.Contains(del, "用户亲手打的") {
		t.Errorf("委派方的话应另成一节：\n%s", d)
	}
}

// 摘要收开场任务和委派方消息（排队记录与用户记录去重），开场任务不被"最近 5 条"挤掉；不收子代理交回和 task-notification；有委派方消息时分钟数不是 -1。
func TestDigestDelegated(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	more := "" // 5 条较早的委派方消息：开场任务不在"最近 5 条"里，也要留着
	for i := range 5 {
		more += fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:1%d:00Z","content":"<cross-session-message from=\"x\">\n早先第 %d 条\n</cross-session-message>"}`+"\n", i, i)
	}
	os.WriteFile(tr, []byte(openTask+more+crossQ+crossU+handA+sayReport), 0o666)
	defer func() { now = time.Now }()
	now = func() time.Time { return time.Date(2026, 12, 3, 10, 50, 0, 0, time.UTC) }
	d, _, _ := digest(tr)
	for _, want := range []string{"Background (from the session that started this one):\n开场背景", "委派方第二条", "距用户上一条消息：-1 分钟"} {
		if !strings.Contains(d, want) {
			t.Errorf("摘要缺 %q：\n%s", want, d)
		}
	}
	if strings.Count(digestPart(d, "原生委派来源"), "委派方第二条") != 1 || strings.Contains(digestPart(d, "原生委派来源"), "早先第 0 条") || strings.Contains(d, "交回正文") || strings.Contains(d, "task-notification") {
		t.Errorf("摘要应去重、不收交回和 task-notification：\n%s", d)
	}
}

// 用户打字 2 条、其后委派方 7 条：委派方说得多也挤不掉用户的 2 条（A21b5b）；委派方留第 1 条加最近 5 条
func TestDigestUserQuota(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	body := ""
	for i := range 2 {
		body += fmt.Sprintf(`{"type":"user","timestamp":"2026-12-03T10:0%d:00Z","message":{"content":"用户第 %d 条"}}`+"\n", i, i)
	}
	for i := range 7 {
		body += fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:1%d:00Z","content":"<cross-session-message from=\"x\">\n委派第 %d 条\n</cross-session-message>"}`+"\n", i, i)
	}
	os.WriteFile(tr, []byte(body), 0o666)
	d, _, _ := digest(tr)
	for i, want := range []string{"用户第 0 条", "用户第 1 条", "委派第 0 条", "委派第 2 条", "委派第 6 条"} {
		if !strings.Contains(d, want) {
			t.Errorf("%d 摘要缺 %q：\n%s", i, want, d)
		}
	}
	if strings.Contains(digestPart(d, "原生委派来源"), "委派第 1 条") {
		t.Errorf("第 1 条和最近 5 条之外的委派方消息不该留：\n%s", d)
	}
}

// 标记只是一段正文。另一端有标记不能证明当前端已经审计。
func TestSetupAsk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	proj := t.TempDir()
	start := func(dir string) string {
		var b bytes.Buffer
		sessionStart(strings.NewReader(jsonBody(map[string]string{"cwd": dir})), "", &b)
		return b.String()
	}
	if s := start(proj); !strings.HasSuffix(s, setupAsk+"\n") {
		t.Fatalf("没有标记时项目外应提醒：%q", s)
	}
	mustRun(t, proj, "init")
	if s := start(proj); !strings.HasSuffix(s, setupAsk+"\n") {
		t.Fatalf("没有标记时项目内应提醒：%q", s)
	}
	os.Mkdir(filepath.Join(home, ".codex"), 0o777)
	os.WriteFile(filepath.Join(home, ".codex", "AGENTS.md"), []byte("# 规则\n\n<!-- agent-hub 预设规则 -->\n- 甲\n"), 0o666)
	if s := start(proj); !strings.Contains(s, setupAsk) {
		t.Fatalf("正文标记不能代替审计状态：%q", s)
	}
}
