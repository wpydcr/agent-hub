// agent-hub：项目节点树。命令：init、new、set、tree、web（见 web.go）；hook session-start、hook prompt-submit 等供插件的钩子调用。
// 节点平放在 .agent/nodes/<编号>-<标题>/README.md。编号按层级字母数字交替（A、A1、A1a、A1a1），tree 的上下级看 frontmatter 的 parent。
// ponytail: bin/ 下三个平台的程序直接进 git，每次发版历史增长三份（压缩后共约 10 MB）；仓库变大时改为 GitHub Release 附件，由安装步骤下载。
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	statuses = []string{"待定", "进行中", "已完成", "失败", "终止"}
	now      = time.Now                              // 测试里换成固定时间
	nonWord  = regexp.MustCompile(`[^\p{L}\p{N}_]+`) // 比规格（只换 Windows 文件名不允许的字符和空白）宽，自定，无出处（A22g 盘点-A A048）
	segRE    = regexp.MustCompile(`[A-Za-z]+|[0-9]+`)
	sessRE   = regexp.MustCompile(`^[\w-]+$`)
)

const timeFmt = "2006-01-02T15:04"

const usage = `用法：
  agent-hub init
  agent-hub new <上级编号或 -> "<标题>"
  agent-hub set <编号> [--status 待定|进行中|已完成|失败|终止] [--summary "<文字>"] [--parent <上级编号或 ->] [--title "<标题>"]
  agent-hub tree
  agent-hub coordinator（查看当前项目的 Codex 主会话入口）
  agent-hub use [--session <原生会话ID>] <项目路径或精确项目名>
  agent-hub history [旧路径...]
  agent-hub confirm-goal --tool codex|claude --transcript <原生jsonl> --question-line N --reply-line M
  agent-hub review --tool codex|claude --transcript <原生jsonl> --session <原生会话ID>
  agent-hub web [--shortcut] [--no-open]
  agent-hub setup-state [--record claude|codex]
  agent-hub codex-hooks
  agent-hub handoff <节点> <新会话id> [--thread <旧会话id>]
  agent-hub handoff <节点> - [--thread <旧会话id>]（判了重开、没有开新会话的授权时：暂停 Goal，通知协调它的会话）
  agent-hub -C <目录> <上面任一命令>`

func main() {
	cwd, _ := os.Getwd()
	cmd := os.Args[1:]
	if len(cmd) >= 2 && cmd[0] == "-C" {
		cmd = cmd[2:]
	}
	if len(cmd) == 0 || cmd[0] != "hook" && cmd[0] != "codex-hooks" {
		fmt.Print(hooksDown()) // 命令输出开头报钩子没在运行（A20d）；钩子自己的输出是给宿主的 JSON，不加；codex-hooks 正是恢复办法（写钩子并替用户确认信任），不加
	}
	if err := run(os.Args[1:], cwd, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "agent-hub:", err)
		os.Exit(1)
	}
}

func run(args []string, cwd string, out io.Writer) error {
	if len(args) >= 2 && args[0] == "-C" { // 同 git -C：项目外的会话写项目根，不用先 cd
		if filepath.IsAbs(args[1]) {
			cwd = args[1]
		} else {
			cwd = filepath.Join(cwd, args[1])
		}
		args = args[2:]
	}
	if len(args) == 0 { // README 让新用户这样看命令一览：不当错误（A23d）
		_, err := io.WriteString(out, usage+"\n")
		return err
	}
	// 带 -h、--help 是看用法，不是失败；放在各子命令和 findRoot 之前，项目外也能看（A23d1）
	if slices.ContainsFunc(args, func(a string) bool { return a == "-h" || a == "--help" }) {
		_, err := io.WriteString(out, usageOf(args[0])+"\n")
		return err
	}
	if args[0] == "init" {
		if len(args) > 1 { // init 带多余参数不能在当前目录建 .agent/；别的目录用 -C
			return errors.New(usage)
		}
		return initProject(cwd, out)
	}
	if args[0] == "web" {
		return web(args[1:], out)
	}
	if args[0] == "use" {
		return useProject(args[1:], cwd, out)
	}
	if args[0] == "review" {
		return review(args[1:], cwd, out)
	}
	if args[0] == "wait" {
		return waitAgents(args[1:], out)
	}
	if len(args) == 2 && args[0] == "hook" && args[1] == "checker-start" {
		return checkerStart(os.Stdin, out)
	}
	if args[0] == "codex-hooks" && len(args) == 1 {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if err = codexHooks(exe, out); err != nil {
			return err
		}
		if err = codexTrust(out); err != nil {
			return fmt.Errorf("钩子已写进 Codex 的用户钩子文件，但没能替用户确认信任：%w。%s", err, codexTrustManual)
		}
		return nil
	}
	if args[0] == "setup-state" {
		if len(args) == 1 {
			return setupState("", out)
		}
		if len(args) == 3 && args[1] == "--record" {
			return setupState(args[2], out)
		}
		return errors.New(usage)
	}
	if len(args) == 3 && args[0] == "hook" && args[1] == "codex" {
		return codexHookSeen(args[2], os.Stdin, cwd, out)
	}
	if (len(args) == 2 || len(args) == 3) && args[0] == "hook" && args[1] == "session-start" {
		tool := "claude" // hooks.json 无参调用；Codex 走 hook codex <事件>
		if len(args) == 3 {
			tool = args[2]
			if tool != "claude" && tool != "codex" {
				return errors.New("启动工具必须是 claude 或 codex")
			}
		}
		makeShortcut(io.Discard, true) // 插件更新删掉旧缓存后，把桌面快捷方式改指新 exe；失败不影响注入
		return sessionStartFor(os.Stdin, cwd, out, tool)
	}
	if len(args) == 2 && args[0] == "hook" && args[1] == "prompt-submit" {
		return promptSubmit(os.Stdin, cwd, out)
	}
	if len(args) == 2 && args[0] == "hook" && args[1] == "ask" {
		return askHook(os.Stdin, out)
	}
	if len(args) == 2 && args[0] == "hook" && args[1] == "stop" {
		raw, _ := io.ReadAll(os.Stdin)
		return stopHook("claude", raw, cwd, out)
	}
	if len(args) == 2 && args[0] == "hook" && args[1] == "tool-batch" {
		return toolBatch(os.Stdin, cwd, out)
	}
	root, err := findRoot(cwd)
	if err != nil {
		return err
	}
	switch args[0] {
	case "new":
		if len(args) != 3 {
			return errors.New(usage)
		}
		id, err := newNode(root, args[1], args[2], out)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, id)
		// 建节点那一刻提醒标题写法：只写在用法里，长上下文中会被忽略（A19a10）
		fmt.Fprintln(out, "标题写这件事是什么、为谁解决什么，用用户的话，不夹版本号、日期、技术细节。不合适时用 set --title 改。")
		return nil
	case "set":
		if len(args) < 2 {
			return errors.New(usage)
		}
		fs := flag.NewFlagSet("set", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.String("status", "", "")
		fs.String("summary", "", "")
		fs.String("parent", "", "")
		fs.String("title", "", "")
		if err := fs.Parse(args[2:]); err != nil || fs.NArg() > 0 {
			return errors.New(usage)
		}
		set := map[string]string{}
		fs.Visit(func(f *flag.Flag) { set[f.Name] = f.Value.String() })
		if st, ok := set["status"]; ok && !slices.Contains(statuses, st) {
			return fmt.Errorf("状态 %q 不在 %s 之内", st, strings.Join(statuses, "、"))
		}
		if t, ok := set["title"]; ok && oneLine(t) == "" {
			return errors.New("标题不能为空")
		}
		if len(set) == 0 {
			return errors.New(usage)
		}
		if err := setNode(root, args[1], set, out); err != nil {
			return err
		}
		if tid := os.Getenv("CODEX_THREAD_ID"); tid != "" && (set["status"] == "进行中" || strings.TrimSpace(set["summary"]) != "") {
			if err := acknowledgeWork(root, args[1], tid); err != nil {
				return fmt.Errorf("节点已更新，接手确认失败：%w", err)
			}
		}
		_, st := set["status"]
		if _, sm := set["summary"]; st || sm {
			printRuleRefs(root, args[1], out)
		}
		if set["status"] == "进行中" && os.Getenv("CODEX_THREAD_ID") != "" { // 只有 Codex 有原生 Goal（A19c 第 11 条）
			fmt.Fprintf(out, "项目根：%s。 本次 set 节点：%s；同次改名或重编号时，按上面的对照找到 .agent/nodes/ 下的 README.md。先读其输入中的目的和完成标准，再接入当前委托的原生 Goal。\n", root, args[1])
			fmt.Fprint(out, codexGoalUsage)
		}
		return nil
	case "tree":
		return printTree(root, false, false, out)
	case "coordinator":
		ids := projectCoordinators(root)
		if len(ids) == 0 {
			return errors.New("本项目还没有可定位的主会话")
		}
		if len(ids) > 1 {
			fmt.Fprintln(out, "本项目有多个独立协调者，按各自子会话区分。")
		}
		for _, id := range ids {
			fmt.Fprintln(out, mainLink(id))
			fmt.Fprint(out, childrenText(id))
		}
		return nil
	case "history":
		return history(root, args[1:], out)
	case "confirm-goal":
		return confirmGoal(args[1:], root, out)
	case "handoff":
		if len(args) < 3 {
			return errors.New(usage)
		}
		fs := flag.NewFlagSet("handoff", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		thread := fs.String("thread", os.Getenv("CODEX_THREAD_ID"), "")
		if err := fs.Parse(args[3:]); err != nil || fs.NArg() > 0 {
			return errors.New(usage)
		}
		return handoff(root, args[1], args[2], *thread, out)
	}
	return errors.New(usage)
}

// 子命令在 usage 里的那几行；usage 没写的（hook、拼错的）给全文。
func usageOf(sub string) string {
	var lines []string
	for _, l := range strings.Split(usage, "\n") {
		if rest, ok := strings.CutPrefix(l, "  agent-hub "+sub); ok && (rest == "" || rest[0] == ' ') {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return usage
	}
	return "用法：\n" + strings.Join(lines, "\n")
}

func initProject(dir string, out io.Writer) error {
	a := filepath.Join(dir, ".agent")
	if err := os.MkdirAll(filepath.Join(a, "nodes"), 0o777); err != nil {
		return err
	}
	// 项目规则在项目根的 AGENTS.md，Claude Code 与 Codex 都会自己读
	for name, head := range map[string]string{".agent/goal.md": "# 项目目标\n", ".agent/lessons.md": "# 项目教训（原始记录）\n", "AGENTS.md": "# 项目规则\n"} {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if errors.Is(err, os.ErrExist) {
			continue // 已存在就不动
		}
		if err != nil {
			return err
		}
		f.WriteString(head)
		f.Close()
	}
	rememberProject(dir) // 项目外的会话靠登记表找到它
	fmt.Fprintln(out, a)
	fmt.Fprintln(out, "项目以前做过工作时，用 agent-hub:import 技能接入：它从会话记录、Claude 记忆、文档和 git 写出目标、规则和节点树。")
	fmt.Fprint(out, goalReminder(dir))
	return nil
}

func findRoot(dir string) (string, error) {
	for d := dir; ; {
		if st, err := os.Stat(filepath.Join(d, ".agent")); err == nil && st.IsDir() {
			return d, nil
		}
		up := filepath.Dir(d)
		if up == d {
			return "", fmt.Errorf("从 %s 向上没有找到 .agent/，先运行 agent-hub init", dir)
		}
		d = up
	}
}

func nodesDir(root string) string { return filepath.Join(root, ".agent", "nodes") }

// 节点目录名列表，按编号排序：A、A1、A2、A10、A1 的下级排在 A1 与 A2 之间，Z、AA。
func listNodes(root string) ([]string, error) {
	es, err := os.ReadDir(nodesDir(root))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range es {
		if id, _, ok := strings.Cut(e.Name(), "-"); e.IsDir() && ok && id != "" && encode(decode(id)) == id {
			out = append(out, e.Name())
		}
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Compare(decode(idOf(a)), decode(idOf(b))) })
	return out, nil
}

// 编号的生成、解析、比较都在下面几个函数里。
// 编号逐层写：第 0 层大写字母，奇数层数字，其余偶数层小写字母。字母层与数字层交替，所以按字符类就能切成各层。
// 字母层是双射 26 进制：A…Z 是 1…26，AA 是 27。这样位数多者大，同位数按字母序。

func idOf(name string) string { id, _, _ := strings.Cut(name, "-"); return id }

// decode 把编号切成各层的序号，不分大小写。不合格的编号由调用方用 encode 回写比对查出。
func decode(id string) []int {
	var v []int
	for _, s := range segRE.FindAllString(id, -1) {
		n, err := strconv.Atoi(s)
		if err != nil { // 字母层
			for _, c := range strings.ToLower(s) {
				n = n*26 + int(c-'a') + 1
			}
		}
		v = append(v, n)
	}
	return v
}

func encode(v []int) string {
	var b strings.Builder
	for i, n := range v {
		if i%2 == 1 {
			b.WriteString(strconv.Itoa(n))
			continue
		}
		s := ""
		for ; n > 0; n = (n - 1) / 26 {
			s = string(rune('a'+(n-1)%26)) + s
		}
		if i == 0 {
			s = strings.ToUpper(s)
		}
		b.WriteString(s)
	}
	return b.String()
}

// 上级 parent（各层序号）下的下一个序号：现存子节点的最大序号加 1。
func nextSeq(names []string, parent []int) int {
	next := 1
	for _, name := range names {
		if v := decode(idOf(name)); len(v) == len(parent)+1 && slices.Equal(v[:len(parent)], parent) {
			next = max(next, v[len(parent)]+1)
		}
	}
	return next
}

// 编号可以写成目录全名（A1-最小产品），也可以只写编号（A1、a1），大小写都认。
// 只比编号：parent 里写着旧标题的全名（改名中途失败）仍找得到上级（A19a1a）。
func resolve(names []string, id string) string {
	for _, name := range names {
		if strings.EqualFold(idOf(name), idOf(id)) {
			return name
		}
	}
	return ""
}

// 改挂留下的旧编号→新编号（A19c 第 26 条）。程序自管，正文里的旧编号不改；命令和网页搜索靠它认旧编号，nextSeq 靠它不复用旧号。
func idMapPath(root string) string { return filepath.Join(root, ".agent", "state", "id-map.json") }

// 文件坏了报错，不当空表：当空表会复用旧号，下次保存还会冲掉全部对照。只有要用对照的路报错：发新号、认旧编号、改挂。
func loadIDMap(root string) (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(idMapPath(root))
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if m == nil { // 手改成 null 时 Unmarshal 置空，不报错
		m = map[string]string{}
	}
	if err != nil {
		return nil, fmt.Errorf(`改挂编号对照 %s 读不了：%w。它是 JSON 对象 {"旧编号": "新编号"}，按这个格式修好；确认用不到旧编号时也可删掉它，但删后旧编号可能再发给新节点`, idMapPath(root), err)
	}
	return m, nil
}

// 旧编号对应的现存节点目录名；不是旧编号时返回空。写对照时已把更早的旧编号改指最新编号，一跳即到。
func followIDMap(m map[string]string, names []string, id string) string {
	return resolve(names, m[encode(decode(idOf(id)))])
}

func saveIDMap(root string, m map[string]string) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.MkdirAll(filepath.Dir(idMapPath(root)), 0o777); err != nil {
		return err
	}
	return writeFile(idMapPath(root), b)
}

// 命令接受的编号：先按现编号找，找不到再认旧编号，并打印现编号。
func resolveNow(m map[string]string, names []string, id string, out io.Writer) string {
	if name := resolve(names, id); name != "" {
		return name
	}
	name := followIDMap(m, names, id)
	if name != "" {
		fmt.Fprintf(out, "%s 是旧编号，现为 %s\n", id, idOf(name))
	}
	return name
}

// 分配序号时，现存节点和记过的旧编号都算占用。
func taken(names []string, m map[string]string) []string {
	return slices.Concat(names, slices.Collect(maps.Keys(m)))
}

// 目录名用完整标题，不截：子代理按目录名看节点，半截名会带偏（A19a1a）。原截 20 字无出处（A22g 盘点-A A070）。
// 真实约束是路径长度：Windows 默认 MAX_PATH 260，本机 LongPathsEnabled=0、git 没开 core.longpaths。
// 12-08 量：本机 5 个项目 221 个节点，最长标题 47 字；按最长的项目根（82 字，Codex 自建目录）、最长文件名 18 字算，最长路径约 170 字。
// ponytail: 标题超过约 130 字才会超 260，那时 PowerShell 5.1、git 报路径过长，看得见；真遇到再按项目根算上限
func dirTitle(title string) string {
	s := strings.Trim(nonWord.ReplaceAllString(title, "-"), "-")
	if s == "" {
		s = "node"
	}
	return s
}

// 项目锁：O_EXCL 建锁文件，跨进程互斥"分配序号→建目录"和"读→改→写"。
func withLock(root string, f func() error) error {
	return withFileLock(filepath.Join(root, ".agent", ".lock"), f)
}

func withFileLock(p string, f func() error) error {
	deadline := time.Now().Add(15 * time.Second)
	for {
		h, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if err == nil {
			h.Close()
			break
		}
		if !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrPermission) { // Windows 上删除中的锁文件报拒绝访问
			return err
		}
		// ponytail: 锁只保护毫秒级操作，活过 10 秒视为崩溃残留直接删；两个等待者同时判残留时有极小概率误删新锁
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) > 10*time.Second {
			os.Remove(p)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待项目锁超时：%s", p)
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer os.Remove(p)
	return f()
}

func newNode(root, parent, title string, out io.Writer) (string, error) {
	title = oneLine(title)
	if title == "" {
		return "", errors.New("标题不能为空")
	}
	var id string
	err := withLock(root, func() error {
		names, err := listNodes(root)
		if err != nil {
			return err
		}
		m, err := loadIDMap(root)
		if err != nil {
			return err
		}
		if parent == "-" {
			parent = ""
		} else if p := resolveNow(m, names, parent, out); p != "" {
			parent = p
		} else {
			return fmt.Errorf("上级节点 %s 不存在", parent)
		}
		pv := decode(idOf(parent))
		id = encode(append(pv, nextSeq(taken(names, m), pv)))
		dir := filepath.Join(nodesDir(root), id+"-"+dirTitle(title))
		if err := os.Mkdir(dir, 0o777); err != nil {
			return err
		}
		t := now().Format(timeFmt)
		text := fmt.Sprintf("---\ntitle: %s\nstatus: %s\n%s\nsummary:\ncreated: %s\nupdated: %s\n---\n\n## 输入\n\n## 处理流程\n\n## 结论\n",
			title, statuses[0], strings.TrimSpace("parent: "+parent), t, t)
		return os.WriteFile(filepath.Join(dir, "README.md"), []byte(text), 0o666)
	})
	return id, err
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// frontmatter：首行 ---，到下一个 --- 为止，每行 key: value。返回全部行和结束 --- 的行号；没有 frontmatter 时行号为 -1。
func frontmatter(b []byte) ([]string, int) {
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if i := slices.Index(lines[1:], "---"); lines[0] == "---" && i >= 0 {
		return lines, i + 1
	}
	return lines, -1
}

func readMeta(path string) (map[string]string, error) {
	return nodeMeta(path, false)
}

const handoffReview = "旧前提已错，结论待复核。请读节点输入和用户原话。"

var priorHandoff = regexp.MustCompile(`^- (\d{4}-\d\d-\d\dT\d\d:\d\d) 重开(?:待接手)?：会话 ([\w-]+) 前提已错(?:，交给 [\w-]+)?$`)

// 先报待接手再指定接任者时，以第一次判错的时间为准。两次之间可能已经写了新进度。
func firstHandoffs(lines []string) map[string]string {
	at := map[string]string{}
	for _, line := range lines {
		if h := priorHandoff.FindStringSubmatch(line); h != nil && at[h[2]] == "" {
			at[h[2]] = h[1]
		}
	}
	return at
}

func metaFromLines(lines []string, end int) map[string]string {
	meta := map[string]string{}
	for _, l := range lines[1:max(end, 1)] {
		if k, v, ok := strings.Cut(l, ":"); ok {
			meta[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return meta
}

func nodeMeta(path string, display bool) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines, end := frontmatter(b)
	meta := metaFromLines(lines, end)
	// 旧版交接没有归档摘要。仅屏蔽早于交接的摘要，同一分钟无法推断先后。
	if display && meta["summary"] != "" && bytes.Contains(b, []byte("前提已错")) {
		if start := slices.Index(lines, "## 处理流程"); start >= 0 {
			process := lines[start+1:]
			if i := slices.IndexFunc(process, func(line string) bool { return strings.HasPrefix(line, "## ") }); i >= 0 {
				process = process[:i]
			}
			for _, at := range firstHandoffs(process) {
				if meta["updated"] < at {
					meta["summary"] = handoffReview
					break
				}
			}
		}
	}
	return meta, nil
}

// 改挂（--parent）是修正挂错的节点：节点和整棵子树按新上级重新编号、改目录名，下级的 parent 跟着改，打印新旧编号对照。
// 旧→新记进 .agent/state/id-map.json，正文里的旧编号不改（A19c 第 26 条：改写正文靠整词匹配，误改不报错）。
// 改标题（--title）也改目录名，下级的 parent 跟着改，打印新旧目录名（A19a1a）。
func setNode(root, id string, set map[string]string, out io.Writer) error {
	return withLock(root, func() (err error) {
		names, err := listNodes(root)
		if err != nil {
			return err
		}
		idMap, mapErr := loadIDMap(root) // 对照坏了，按现编号改状态、摘要、标题照常
		if _, ok := set["parent"]; mapErr != nil && (ok || resolve(names, id) == "") {
			return mapErr
		}
		name := resolveNow(idMap, names, id, out)
		if name == "" {
			return fmt.Errorf("节点 %s 不存在", id)
		}
		moved := map[string]string{} // 旧目录名 → 新目录名
		if p, ok := set["parent"]; ok {
			np := ""
			if p != "-" {
				if np = resolveNow(idMap, names, p, out); np == "" {
					return fmt.Errorf("上级节点 %s 不存在", p)
				}
			}
			for a, i := np, 0; a != "" && i <= len(names); i++ { // 沿新上级的上级链往上走；树里已有环时最多走节点数步
				if a == name {
					return fmt.Errorf("%s 是 %s 自己或它的下级，挂过去会成环", p, id)
				}
				m, _ := readMeta(filepath.Join(nodesDir(root), a, "README.md"))
				a = resolve(names, m["parent"])
			}
			old, to := decode(idOf(name)), decode(idOf(np))
			if !slices.Equal(to, old[:len(old)-1]) { // 挂回原上级时编号不变
				nv := append(to, nextSeq(taken(names, idMap), to))
				for _, n := range names {
					if v := decode(idOf(n)); len(v) >= len(old) && slices.Equal(v[:len(old)], old) {
						moved[n] = encode(append(slices.Clone(nv), v[len(old):]...)) + strings.TrimPrefix(n, idOf(n))
					}
				}
			}
			set["parent"] = np
		}
		if t, ok := set["title"]; ok { // 目录名跟着标题改：子代理按目录名看节点（A19a1a）
			if to := idOf(cmp.Or(moved[name], name)) + "-" + dirTitle(t); to != name {
				moved[name] = to
			}
		}
		set["updated"] = now().Format(timeFmt)
		// 先改本节点：frontmatter 有错时报错，目录都还没动
		if err := setFields(filepath.Join(nodesDir(root), name, "README.md"), set); err != nil {
			return err
		}
		// ponytail: 改名中途失败（例如目录被别的程序占用）不回滚，已改的保持，报错里有路径；真遇到再加回滚
		if len(moved) == 0 {
			return nil
		}
		// 本节点换了编号，整棵子树都换；只改标题时 moved 里只有本节点
		renumbered := idOf(moved[name]) != idOf(name)
		if renumbered { // 改成一个记一个；中途出错也把已改成的写盘，没改成的不记（审查正确性 3）
			defer func() { err = errors.Join(err, saveIDMap(root, idMap)) }()
		}
		for _, n := range names { // names 已排序，对照按树的顺序打印
			if n != name { // 上级改了目录名的，parent 跟着改（只改标题时下级不在 moved 里）
				p := filepath.Join(nodesDir(root), n, "README.md")
				m, _ := readMeta(p)
				if to, ok := moved[resolve(names, m["parent"])]; ok {
					if err := setFields(p, map[string]string{"parent": to}); err != nil {
						return err
					}
				}
			}
			to, ok := moved[n]
			if !ok {
				continue
			}
			if err := os.Rename(filepath.Join(nodesDir(root), n), filepath.Join(nodesDir(root), to)); err != nil {
				return err
			}
			if renumbered {
				for k, v := range idMap { // 再挪一次：A1→B1 改指 A2a
					if v == idOf(n) {
						idMap[k] = idOf(to)
					}
				}
				idMap[idOf(n)] = idOf(to)
			}
			if idOf(n) == idOf(to) { // 只改了标题：编号不变，打印目录全名
				fmt.Fprintf(out, "%s → %s\n", n, to)
			} else {
				fmt.Fprintf(out, "%s → %s\n", idOf(n), idOf(to))
			}
		}
		if renumbered {
			fmt.Fprintln(out, "旧→新，已记对照（.agent/state/id-map.json）。命令和网页搜索认旧编号；正文里的旧编号不改。")
		}
		return nil
	})
}

// 节点状态或摘要变了，就是引它作前提的规则该重审的时刻（A22g2）。只提醒，不拦，不改退出码。
// 只搜 AGENTS.md 和它点名的 .md（.agent/ 下的记录除外），不搜别的历史报告；文件名不写死，别的项目也适用。根节点（一个字母）不搜："片 A""盘点-A"会误中。
// Go 的 \b 只按 ASCII 判词界：A2 不中 A2c、A22，紧挨中文的 A2改 能中。旧编号一并搜：正文里的旧编号不改（A19c 第 26 条）。
var mdRef = regexp.MustCompile("[^\\s，。、；：（）()\"'`<>]+\\.md")

func printRuleRefs(root, id string, out io.Writer) {
	names, _ := listNodes(root)
	m, _ := loadIDMap(root)                      // 对照读不了，只少搜旧编号
	name := resolveNow(m, names, id, io.Discard) // 同次改挂过的，id 已是旧编号
	var ids []string
	for _, x := range append(slices.Collect(maps.Keys(m)), idOf(name)) {
		if (x == idOf(name) || m[x] == idOf(name)) && len(decode(x)) > 1 {
			ids = append(ids, regexp.QuoteMeta(x))
		}
	}
	if len(ids) == 0 {
		return
	}
	re := regexp.MustCompile(`\b(` + strings.Join(ids, "|") + `)\b`)
	rules, _ := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	files := []string{"AGENTS.md"}
	for _, p := range mdRef.FindAllString(string(rules), -1) {
		// .agent/ 下只有 docs/ 是规则（接入写的专题文档）；lessons.md、import 摘录存原话
		if p = filepath.ToSlash(p); (!strings.HasPrefix(p, ".agent/") || strings.HasPrefix(p, ".agent/docs/")) && !slices.Contains(files, p) {
			files = append(files, p)
		}
	}
	hit := false
	for _, p := range files {
		b, _ := os.ReadFile(filepath.Join(root, p)) // 不存在的文件读出空
		for i, l := range strings.Split(string(b), "\n") {
			if s := re.FindString(l); s != "" {
				fmt.Fprintf(out, "引用 %s 的规则：%s:%d\n", s, p, i+1)
				hit = true
			}
		}
	}
	if hit { // 只列行号，读到的会话不一定回头核（A22g2 curator）
		fmt.Fprintln(out, "逐行核对：这些规则的前提在这次改动后是否还成立。不成立的，改写或删掉那一行。")
	}
}

// 改 frontmatter 里已有的字段，正文不动。
func setFields(path string, set map[string]string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines, end := frontmatter(b)
	if err := editFields(path, lines, end, set); err != nil {
		return err
	}
	return writeFile(path, []byte(strings.Join(lines, "\n")))
}

func editFields(path string, lines []string, end int, set map[string]string) error {
	if end < 0 {
		return fmt.Errorf("%s 没有 frontmatter", path)
	}
	for _, k := range []string{"title", "status", "summary", "parent", "updated"} {
		v, ok := set[k]
		if !ok {
			continue
		}
		i := slices.IndexFunc(lines[1:end], func(l string) bool {
			key, _, ok := strings.Cut(l, ":")
			return ok && strings.TrimSpace(key) == k
		})
		if i < 0 {
			return fmt.Errorf("%s 的 frontmatter 缺 %s", path, k)
		}
		lines[i+1] = strings.TrimSpace(k + ": " + oneLine(v))
	}
	return nil
}

// brief 为真时（会话开始注入）只列前两层（顶层和它的下一层：本项目是项目节点 A 和它下面的功能）的整行，
// 更深的节点只列进行中的，且只写编号和标题；完整的树用 agent-hub tree 看（A19c 第 20 条：全树超限，会话没去读存下的全文）。
// trim 为真时（Claude 注入超限，见 sessionStartFor）第二层已完成、终止、失败的节点不带摘要（A20a11a：312 节点的真实项目仍超限）。
func printTree(root string, brief, trim bool, out io.Writer) error {
	names, err := listNodes(root)
	if err != nil {
		return err
	}
	nodes := map[string]map[string]string{}
	kids := map[string][]string{}
	var roots []string
	for _, name := range names {
		meta, err := nodeMeta(filepath.Join(nodesDir(root), name, "README.md"), true)
		if err != nil {
			meta = map[string]string{"title": "（读不到 README.md）"}
		}
		nodes[name] = meta
		if p := resolve(names, meta["parent"]); p != "" {
			kids[p] = append(kids[p], name)
		} else {
			roots = append(roots, name)
		}
	}
	if len(names) == 0 {
		fmt.Fprintln(out, "（还没有节点）")
		return nil
	}
	// 上下级状态的事实（A19a11）：逐个节点核对看不出这种组合，一个真实项目四轮重审都漏了。放在树最前面，注入超限时不被截掉。
	var odd []string
	for _, name := range names {
		if st := nodes[name]["status"]; st == "终止" || st == "失败" {
			for _, k := range kids[name] {
				if ks := nodes[k]["status"]; ks == "已完成" || ks == "进行中" {
					odd = append(odd, fmt.Sprintf("%s [%s] → %s [%s]", idOf(name), st, idOf(k), ks))
				}
			}
		}
	}
	if len(odd) > 0 {
		fmt.Fprintf(out, "终止或失败的节点下还有已完成、进行中的下级：%s\n", strings.Join(odd, "；"))
	}
	seen := map[string]bool{}
	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		if seen[name] {
			return
		}
		seen[name] = true
		m := nodes[name]
		if brief && depth > 1 {
			if m["status"] == "进行中" { // 一律缩进两层：中间没列的上级不在，按真实深度缩进会像挂在上一行下面
				fmt.Fprintf(out, "    %s [%s] %s\n", idOf(name), m["status"], m["title"])
			}
			for _, k := range kids[name] {
				walk(k, depth+1)
			}
			return
		}
		line := fmt.Sprintf("%s%s [%s] %s", strings.Repeat("  ", depth), idOf(name), m["status"], m["title"])
		if st := m["status"]; m["summary"] != "" && !(trim && depth == 1 && (st == "已完成" || st == "终止" || st == "失败")) {
			line += " — " + m["summary"]
		}
		if t, err := time.ParseInLocation(timeFmt, m["updated"], time.Local); err == nil && !t.After(now()) {
			line += "（" + ago(now().Sub(t)) + "更新）"
		} else if m["updated"] != "" { // 解析不了或晚于现在（手写时间写错）：原样显示，不编造"刚刚"
			line += "（更新于 " + m["updated"] + "）"
		}
		fmt.Fprintln(out, line)
		for _, k := range kids[name] {
			walk(k, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	for _, name := range names { // parent 成环时，环上的节点从上面走不到，补打出来
		walk(name, 0)
	}
	return nil
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	}
	return fmt.Sprintf("%d 天前", int(d.Hours()/24))
}

const hookUsage = `# agent-hub：本项目用它管理工作
项目根：%s。项目规则在项目根的 AGENTS.md。
项目记录在 .agent/ 里：
- goal.md：目标。
- state/goal-confirmation.json：程序保存的目标确认来源。不要手写。
- lessons.md：教训的原始记录。
- nodes/<编号>-<标题>/README.md：节点。

agent-hub 命令在 Bash 与 PowerShell 的 PATH 上。写 agent-hub 即可。它在项目内的任一目录都能运行。
会话不在项目里时，加 -C <项目根>。不要先 cd。
- agent-hub tree：打印节点树（编号、状态、标题、摘要、更新时间）。
- agent-hub init：在当前目录建 .agent/。没有 AGENTS.md 时，也建 AGENTS.md。
- agent-hub confirm-goal --tool codex|claude --transcript <原生jsonl> --question-line N --reply-line M：执行代理核对用户同意后，保存助手展示/提问与其后真实用户答复的原始记录。N、M 是同一原生会话的行号，M 大于 N。来源证明不代替语义判断。旧 goal-confirmed.md 先查原始出处，找到证据后迁移，不因旧格式直接重问。
- agent-hub new <上级编号> "<标题>"：建节点，打印新编号。
- agent-hub set <编号> [--status 待定|进行中|已完成|失败|终止] [--summary "<一句话>"] [--parent <上级编号>] [--title "<标题>"]：改状态、摘要、上级、标题。改上级时，节点和它的下级都按新上级重新编号，并打印新旧编号对照。命令和网页搜索仍认旧编号；正文里的旧编号不改。
上级编号写 - 时，节点在顶层。编号按层级：顶层是大写字母（A），下一层加数字（A1），再下一层加小写字母（A1a），然后再加数字（A1a1），依此交替。编号不分大小写。
树的第一层是从目标推出的功能（只有一个顶层项目节点时，它的下级是第一层），按用户要得到的结果命名，不写用哪种做法或技术；做法换了，第一层不动。每个写明服务目标的哪一条。新工作挂在它服务的功能下。先做卡住目标最多的功能。

一件事一个节点：
1. 开始前，派 agent-hub:mounter 找上级节点和旧节点，它也找出项目文件里已有的相关产物。然后用 agent-hub new 建节点。在节点 README 的"## 输入"写目的、做什么、完成标准。然后派 agent-hub:checker。checker 判为不合理时，按它说的改，或不做并告诉用户。改动再小、只改规则或文档，也这样做。
2. 开工时，set --status 进行中。工作过程中，在"## 处理流程"记关键步骤和决定。
3. 做完时，在"## 结论"逐条写完成标准是否达到和证据。然后 set --status <状态> --summary "<结论一句话>"。状态说这个节点做出的东西现在怎样：在用的（包括后来被换回、或只等别处验证）已完成；停用、等用户定是否恢复的也已完成，摘要第一句写现停用及原因；不在用、被另一个节点的东西顶替的终止，摘要第一句写被谁取代、现在用什么；被用户去掉的终止；做了没成的失败；还在做的进行中，没开始的待定。失败或终止时，写出原因。最后派 agent-hub:curator。Claude 端派出的 agent-hub 代理都在后台：派完在同一轮运行 agent-hub wait --transcript <原生jsonl> <agentId> 等它交回（工具超时设 600000，默认 120 秒会把它转到后台），再答复用户。curator 交回全局候选时，派 agent-hub:reviewer。在派活说明里写上候选原文和原样记录。
4. 把可独立完成的步骤交给新子代理或子会话。Codex 派子代理用 fork_turns=none。只给节点编号和路径、用户原话、任务边界及必要接口。执行者核对输入和现场，用 agent-hub set <编号> --summary "<做到哪一步、下一步>" 写进度。若前提已错，停用旧执行者，新开接手，只给用户原话和节点路径。先核对接手结果再结项。
不要手写 frontmatter。用命令改状态和时间。
`

// SessionStart 钩子：stdout 的纯文本由 Claude Code 加进会话上下文。
func sessionStart(in io.Reader, cwd string, out io.Writer) error {
	return sessionStartFor(in, cwd, out, "claude")
}

// 超过钩子输出上限时，会话只拿到前约 2000 字预览，Claude Code 把全文存成文件、路径在预览上方；警告放最前面，预览里看得到。
// 警告量整段输出（复核提醒、注入、setup 提示都算），不只量注入正文（A19c 第 21 条）。
// 注入只带树的前两层和进行中节点（printTree 的 brief），本项目不超限。Claude 下整段超限时，先把树换成第二层已结束节点不带摘要的一版（treeSection 的 trim），
// 不超限的项目输出不变（A20a11a）；换后仍超（第一层不是功能的平树、目标或规则很长），警告照旧。
// Codex 按 token 截（10000 tokens），同一次调用的其他输出共用上限，exe 算不出截没截；Codex 自己会标截断，所以 Codex 下不加提示、不去摘要（A20c3）。
func sessionStartFor(in io.Reader, cwd string, w io.Writer, tool string) error {
	raw, _ := io.ReadAll(in)
	var h struct {
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
		AgentID    string `json:"agent_id"`
	}
	json.Unmarshal(raw, &h)
	out := &strings.Builder{}
	var root string
	defer func() {
		s := out.String()
		if tool == "claude" && utf8.RuneCountInString(s) > injectMax && root != "" {
			full, _ := treeSection(root, false)
			short, _ := treeSection(root, true)
			s = strings.Replace(s, full, short, 1)
		}
		if n := utf8.RuneCountInString(s); tool == "claude" && n > injectMax {
			fmt.Fprintf(w, "警告：本次输出 %d 字，超过 %d 字上限，这里只显示前约 2000 字。先读上方\"Full output saved to\"后面的文件，那是完整输出。\n\n", n, injectMax)
		}
		io.WriteString(w, s)
	}()
	if h.AgentID == "" {
		fmt.Fprint(out, reviewReminder(tool, h.SessionID, h.Transcript))
		if tool == "codex" {
			fmt.Fprint(out, codexGoalStart)
		}
	}
	defer func() { // 放最后：前面的输出有"开头是什么"的约定（超限警告、init 提示）
		io.WriteString(out, setupLine(tool, raw))
	}()
	root, cwd, err := hookRoot(bytes.NewReader(raw), cwd, true)
	if err != nil {
		if !errors.Is(err, errNoProject) {
			return err
		}
		return unassociated(raw, out, true)
	}
	if h.AgentID == "" {
		nodeBaseline(root, h.SessionID)
	}
	return inject(root, root != cwd, tool == "claude", out)
}

const setupAsk = "先用 agent-hub:setup 审计当前工具的全局规则，按用户决定补全后，用 agent-hub setup-state --record claude 或 --record codex 记录对应工具的审计。"

// 审计过、之后规则或预设变了：只叫会话告诉用户，不叫它开审（A22b2）。
// 原因：照 setupAsk 开审是用户没要的动作，用户不回应就走不到 --record，每个会话都再来一遍。
const setupNotice = "[agent-hub setup] 上次审计后，当前工具的全局规则或 agent-hub 预设变了。用户没要求时，不运行 agent-hub:setup，也不派审计：那是超出请求的动作。在本会话第一次答复的开头写一句陈述告诉用户：规则或预设有变化，要对照更新时说一声，你就运行 agent-hub:setup。不要写成问句。用户要了再审计，按技能的步骤记录。"

// 会话开始注入：用法、目标、树的前两层和进行中节点；rules 为真时加项目规则。lessons.md 是原始记录，不注入。
// 会话在项目根时不注入规则：Claude Code 与 Codex 都自己读项目根的 AGENTS.md（037 实测）。
// 在子目录时注入：Codex 只读当前目录（项目不是 git 仓库时）的 AGENTS.md（037 实测）。
// ponytail: Claude Code 在子目录也会读上级的 AGENTS.md，所以那里重复加载一次；子目录会话多了再按调用方区分
// claude 为真时（Claude Code 钩子调用）用法写 PATH 上的 agent-hub，否则写完整 exe 路径。超限时去摘要和超限警告都在 sessionStartFor。
func inject(root string, rules, claude bool, out io.Writer) error {
	rememberProject(root) // 网页的项目列表；记不上不影响注入
	io.WriteString(out, goalReminder(root))
	usage := fmt.Sprintf(hookUsage, root)
	if !claude {
		command, err := codexCommand()
		if err != nil {
			return err
		}
		usage = strings.Replace(usage, "agent-hub 命令在 Bash 与 PowerShell 的 PATH 上。写 agent-hub 即可。", command, 1)
	} else if runtime.GOOS != "windows" {
		usage = strings.Replace(usage, "Bash 与 PowerShell 的 PATH", "Bash 的 PATH", 1)
	}
	io.WriteString(out, usage)
	return projectSections(root, rules, out)
}

// Codex 专职角色的项目内容（A21a11）：项目根、命令入口（curator 要 tree、new、set，reviewer 要 setup-state）、目标、树，子目录时加项目规则。
func roleInject(root string, rules bool, out io.Writer) error {
	command, err := codexCommand()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\n# agent-hub 项目\n项目根：%s。项目记录在 .agent/ 里。%s\n", root, command)
	return projectSections(root, rules, out)
}

// 注入里的目标、树，rules 为真时加项目规则。
func projectSections(root string, rules bool, out io.Writer) error {
	section := func(name string) {
		b, _ := os.ReadFile(filepath.Join(root, name))
		fmt.Fprintf(out, "\n%s\n", strings.TrimSpace(string(b)))
	}
	section(".agent/goal.md")
	tree, err := treeSection(root, false)
	if err != nil {
		return err
	}
	io.WriteString(out, tree)
	if rules {
		section("AGENTS.md")
	}
	return nil
}

// 注入里的节点树一节（标题加树）。trim 见 printTree。
func treeSection(root string, trim bool) (string, error) {
	head := "\n# 节点树：只列前两层和更深的进行中节点。"
	if trim {
		head += "本次注入超过字数上限，第二层已完成、终止、失败的节点不带摘要。"
	}
	var b strings.Builder
	fmt.Fprintln(&b, head+"完整的树用 agent-hub tree 查看。")
	err := printTree(root, true, trim, &b)
	return b.String(), err
}

const (
	injectMax = 10000 // Claude Code 钩子输出上限（字符）
	remindMax = 344   // 节点清单的字数上限（每条消息提醒、定期反思）。原管整条提醒（300，加纠正句 44 字）；A20b2a 起只管清单，不含目标行和纠正句：原算法 13 个进行中节点时整栏只剩"另有 N 个"。自定，无出处（A22g 盘点-A A040）
	// 纠正那一句放最前：用户中途的纠正，过去只在节点结束时由 curator 收，常常漏掉（A22e5）
	remindRule    = "这条消息若在纠正你，先把原话、日期和你前一轮做了什么追加到 .agent/lessons.md 末尾，行首写当前进行中节点的编号（如\"- A2c：\"），节点结束时 curator 一并梳理；再做别的。一件事一个节点。做完时，在\"## 结论\"逐条写完成标准是否达到和证据。然后按用法第 3 步选状态，set --status 和 --summary。"
	remindMore    = "- 另有 %d 个进行中的节点。用 agent-hub tree 查看。\n" // 守 remindMax 的配套，同 A040：自定（A22g 盘点-A A042）
	remindMoreNew = "- 另有 %d 个新建或更新的节点。用 agent-hub tree 查看。\n"
)

const (
	reflectEvery = 30 * time.Minute // 自定，无出处：用户只要"按什么规律反思"，没给间隔（A22g 盘点-A A043）
	// 核查持续多久没有进展才再派中途复查。自定，沿用原来的两小时。
	checkerStall   = 2 * time.Hour
	reflectMins    = int(reflectEvery / time.Minute)
	reflectHead    = "[agent-hub 定期反思] 距上次反思已过 %d 分钟。这一轮先%s，派活说明写：%s。checker 交回后，不论结论，用三行告诉用户：用户要什么；你在做什么、在追谁定的标准；checker 的结论和该停在哪里。判为停下报告时：停掉当前这一步，先向用户报告已有结果和卡点，按 checker 写的停在哪里收住，不为自定的门槛再开一轮，把原因记进 .agent/lessons.md。checker 写了换路线的，报告后就照它做，不等用户回复。判为重开时：停掉当前这一步，不再按本会话的前提做，也不给前提已错的会话发纠正。"
	reflectTail    = "不问别的。判为继续时：报告后接着做，不等用户回复。\n"
	replaceSession = "有用户授权开新会话（全局或项目规则写了，或用户本人在会话里说过）时：用宿主开会话的工具新开一个用户看得到的会话，第一条消息只放 checker 列的用户原话和节点路径。"
	reportRestart  = "向用户报告前提已错，给出新会话第一条消息的原文。"
	// handoff 用 CODEX_THREAD_ID 和 Codex app-server。Claude 不执行这些命令。
	pauseForHandoff = "交接前核对本会话的原生 Goal。仅在状态为 active 时先用原生 update_goal 设为 paused。"
	reflectText     = reflectHead + pauseForHandoff + replaceSession + "新会话按原话建自己的 Goal。运行 agent-hub handoff <节点> <新会话id> 在节点记下交接。" + restartCheck + "没有开新会话的授权时：运行 agent-hub handoff <节点> -，程序通知开它的会话。" + reportRestart + reflectTail
	// 子会话由协调它的会话开新会话。
	restartCodexChild  = "本会话是协调会话开出的子会话，不自己开会话。" + pauseForHandoff + "运行 agent-hub handoff <节点> -，由协调它的会话开新会话。在答复里写前提已错和新会话第一条消息的原文。"
	restartClaudeChild = "本会话是协调会话开出的子会话，不开会话：在本轮最后的答复里写前提已错和新会话第一条消息的原文（宿主每轮把子会话的答复送回开它的会话）。"
)

// 定期反思（A21a5）：同一会话距上次反思满 reflectEvery 时为真。没有记录时从现在起算。只记时间，不记派发，不拦截。
func reflectDue(sid string) bool {
	if !sessRE.MatchString(sid) {
		return false
	}
	f := filepath.Join(hubHome(), "sessions", sid+".reflect")
	b, _ := os.ReadFile(f) // 没有文件时 b 为空，Parse 失败，从现在起算
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		os.MkdirAll(filepath.Dir(f), 0o777)
		os.WriteFile(f, []byte(now().Format(time.RFC3339)), 0o666)
	}
	return err == nil && now().Sub(t) >= reflectEvery
}

func writeDigest(file, sid, summary string) error {
	return writeFile(file, []byte(summary+lastStuck(sid)))
}

// 读记录可能很慢，放在锁外。并发钩子写摘要前再查一次，写成功才开始下个间隔。
func saveReflection(sid, summary string) (string, error) {
	base := filepath.Join(hubHome(), "sessions", sid)
	var file string
	err := withFileLock(base+".reflect.lock", func() error {
		if !reflectDue(sid) {
			return nil
		}
		file = base + ".digest.md"
		if err := writeDigest(file, sid, summary); err != nil {
			return err
		}
		return writeFile(base+".reflect", []byte(now().Format(time.RFC3339)))
	})
	return file, err
}

const (
	// 目标正文供用户读改，确认来源由程序单独保存（A18a、A18a1、A16b）。
	goalAsk = "项目目标还没经用户确认。先用白话写出你理解的目标（不知道就问），问用户对不对，然后等待真实用户答复。执行代理核对答复是否同意、同意哪份目标后，用 agent-hub confirm-goal --tool codex|claude --transcript <原生jsonl> --question-line N --reply-line M 保存来源，不手写确认文件。旧任务、source=user_goal、启用插件或选择项目不能代替本次核对。来源证明不代替语义判断。确认后，从目标推出系统要有哪些功能，建成树的第一层：每个按用户要得到的结果命名，不写用哪种做法或技术（做法换了，第一层不动），并写明服务目标的哪一条。再做别的。\n"
)

// goal.md 第一行正文（截 60 字）。
func goalLine(root string) (goal string) {
	goal = "（goal.md 还没写）"
	b, _ := os.ReadFile(filepath.Join(root, ".agent", "goal.md"))
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			goal = cut(l, 60) // 60 字：自定，无出处（A22g 盘点-A A079）
			break
		}
	}
	return goal
}

// 定期反思提醒：同一会话满 reflectEvery 时生成摘要文件，返回提醒正文；没到点返回空。调用方先确认有进行中的节点。
func reflection(sid, transcript string) string {
	if !reflectDue(sid) {
		return ""
	}
	d := digest(transcript)
	if d == "" {
		return ""
	}
	f, err := saveReflection(sid, d)
	if err != nil || f == "" {
		return ""
	}
	return fmt.Sprintf(reflectFor(childSession(transcript), true), reflectMins, "派 agent-hub:checker 做中途复查", "中途复查，摘要文件 "+f)
}

// 判重开时谁开新会话（A20e）：子会话不自己开，交给协调它的会话；顶层会话照旧。
// child 由调用方判：Codex 另排除接任者（新主会话由旧主会话开出，也带子会话标记）。
func reflectFor(child, claude bool) string {
	switch {
	case claude && !child:
		return reflectHead + replaceSession + restartCheck + "没有开新会话的授权时，" + reportRestart + reflectTail
	case !child:
		return reflectText
	case claude:
		return reflectHead + restartClaudeChild + reflectTail
	default:
		return reflectHead + restartCodexChild + reflectTail
	}
}

// PostToolBatch 钩子（A21a5a）：助手在一个回合里自主工作、没有消息进来时，满 reflectEvery 也反思。只发反思，不发普通提醒。
// 子代理与主会话同一 session_id：先排除子代理（agent_id）和没有进行中节点的情形，再计时，免得到点被耗掉。
func toolBatch(in io.Reader, cwd string, out io.Writer) error {
	raw, _ := io.ReadAll(in)
	var input struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		AgentID        string `json:"agent_id"`
	}
	json.Unmarshal(raw, &input)
	root, _, err := hookRoot(bytes.NewReader(raw), cwd, false)
	if err != nil {
		if !errors.Is(err, errNoProject) {
			return err
		}
		return nil
	}
	if input.AgentID != "" {
		return nil
	}
	names, _ := listNodes(root)
	for _, name := range names {
		if m, _ := readMeta(filepath.Join(nodesDir(root), name, "README.md")); m["status"] == "进行中" {
			if s := reflection(input.SessionID, input.TranscriptPath); s != "" {
				list, _, err := nodeList(root, input.SessionID) // 只调工具不发消息时，别的会话的新节点也随反思送到（A20b2a）
				if err != nil {
					return err
				}
				s += list
				return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PostToolBatch", "additionalContext": s}})
			}
			return nil
		}
	}
	return nil
}

// UserPromptSubmit 钩子：每条用户消息附带一段短提醒，抵消长会话里会话开始注入被冲淡。
// 项目外没有明确选择时输出未关联状态。选择项目由 use 完成并注入完整内容。
func promptSubmit(in io.Reader, cwd string, out io.Writer) error {
	return promptSubmitFor(in, cwd, out, true)
}

func promptSubmitFor(in io.Reader, cwd string, out io.Writer, claude bool) error {
	raw, _ := io.ReadAll(in)
	var input struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		AgentID        string `json:"agent_id"`
	}
	json.Unmarshal(raw, &input)
	tool, kids := "codex", ""
	if claude {
		tool = "claude"
	} else {
		kids = childFeedback(input.SessionID, feedbackFull) // Claude 不加：宿主已给主会话 Linked sessions 清单（A20e）
	}
	if input.AgentID == "" {
		fmt.Fprint(out, reviewReminder(tool, input.SessionID, input.TranscriptPath))
	}
	root, _, err := hookRoot(bytes.NewReader(raw), cwd, !claude) // Claude 的用户消息带 cd 后的 cwd，不算宿主换区
	if err != nil {
		if !errors.Is(err, errNoProject) {
			return err
		}
		fmt.Fprint(out, kids) // 子会话的登记不看本会话关联的项目
		return unassociated(raw, out, false)
	}
	list, doing, err := nodeList(root, input.SessionID)
	if err != nil {
		return err
	}
	// Codex 不在这里反思：钩子比这条消息写进 rollout 早，摘要会漏掉它（那台电脑 12-13 c527，A21b5g1）；由 PostToolUse 反思。
	if doing > 0 && claude {
		fmt.Fprint(out, reflection(input.SessionID, input.TranscriptPath))
	} // 普通提醒仍跟在后面：那句“当场记纠正”不能丢（A22e5）
	// 来源状态放最前：待核时也要看得到节点。
	text := "[agent-hub 提醒] " + goalReminder(root) + "目标：" + goalLine(root) + "\n" + list
	if doing == 0 {
		text += "进行中的节点：无。开工前，按用法第 1 步做。\n"
	}
	fmt.Fprintln(out, text+kids+remindRule)
	return nil
}

// 节点清单（A20b2a）：先列本会话上次送出以后新建或 set 过（状态、摘要、标题、上级）的节点，不限状态，含别的会话改的；
// 再按剩余篇幅列其余进行中节点；放不下的合成一行"另有 N 个"。整段守 remindMax。返回进行中节点的个数。
// 只有把清单送出的通道（每条消息提醒、两端定期反思）调它，共用 <sid>.sent.json，只归程序管。会话开始走 nodeBaseline。
// 自己会话改的不排除：节点文件不记是哪个会话改的，没有结构化记录可判。
func nodeList(root, sid string) (string, int, error) {
	names, err := listNodes(root)
	if err != nil {
		return "", 0, err
	}
	// updated 只记到分钟。状态里记上次送出的时间，和那一分钟以后已送出的节点各自的内容：
	// 同一分钟里送出之后又改的节点内容变了，照列；没变的不再列（A20b2a 真实宿主实测：只按分钟比，同一分钟的变化下一次会再列一遍）。
	var st struct {
		Time  time.Time
		Shown map[string]string
	}
	st.Time = now() // 没有记录：从现在起算
	f := filepath.Join(hubHome(), "sessions", sid+".sent.json")
	if b, err := os.ReadFile(f); sessRE.MatchString(sid) && err == nil {
		json.Unmarshal(b, &st)
	}
	cutoff, next := st.Time.Truncate(time.Minute), now().Truncate(time.Minute)
	shown := map[string]string{}
	var fresh, rest [][2]string // 编号（状态）标题、摘要
	doing := 0
	for _, name := range names {
		m, _ := nodeMeta(filepath.Join(nodesDir(root), name, "README.md"), true)
		if m["status"] == "进行中" {
			doing++
		}
		id, seen := idOf(name), m["status"]+"|"+m["title"]+"|"+m["summary"]
		u, err := time.ParseInLocation(timeFmt, m["updated"], time.Local)
		if err == nil && !u.Before(next) {
			shown[id] = seen
		}
		if err == nil && !u.Before(cutoff) && st.Shown[id] != seen {
			fresh = append(fresh, [2]string{id + "（" + m["status"] + "）" + m["title"], m["summary"]})
		} else if m["status"] == "进行中" {
			rest = append(rest, [2]string{id + " " + m["title"], m["summary"]})
		}
	}
	if sessRE.MatchString(sid) {
		st.Time, st.Shown = now(), shown
		b, _ := json.Marshal(st)
		os.MkdirAll(filepath.Dir(f), 0o777)
		os.WriteFile(f, b, 0o666)
	}
	text, budget := "", remindMax
	add := func(head string, items [][2]string, more string) {
		if len(items) == 0 {
			return
		}
		text += head
		// 平分剩余字数（至少 20 字），宁可截短摘要也先让编号和标题露出来；仍放不下的合成一行"另有 N 个"
		width := max(20, budget/len(items)-3) // 至少 20 字：自定，无出处（A22g 盘点-A A080）
		var b strings.Builder
		for i, d := range items {
			l := cut(d[0], width)
			if room := width - utf8.RuneCountInString(l) - 3; d[1] != "" && room >= 8 { // 摘要剩不到 8 字就不显示，免得只剩半个词。8 自定（A22g 盘点-A A083）
				l += " — " + cut(d[1], room)
			}
			l = "- " + l + "\n"
			tail := ""
			if left := len(items) - i - 1; left > 0 {
				tail = fmt.Sprintf(more, left)
			}
			if utf8.RuneCountInString(b.String()+l+tail) > budget {
				fmt.Fprintf(&b, more, len(items)-i)
				break
			}
			b.WriteString(l)
		}
		text += b.String()
		budget -= utf8.RuneCountInString(b.String())
	}
	add("上次提醒后新建或更新的节点：\n", fresh, remindMoreNew)
	add("进行中的节点：\n", rest, remindMore)
	return text, doing, nil
}

// 会话开始（两端，含 resume、压缩、线程恢复）只在本会话还没有记录时建基线：注入带着树，从这里起算。
// 已有记录时不动：它的注入不带清单，记成已送出会吞掉上次提醒后的变化（另一台电脑 12-11 验收，A20b2a）。
func nodeBaseline(root, sid string) {
	if _, err := os.Stat(filepath.Join(hubHome(), "sessions", sid+".sent.json")); errors.Is(err, fs.ErrNotExist) {
		nodeList(root, sid)
	}
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

const codexHead = "## agent-hub（项目记录）"

var nextHead = regexp.MustCompile(`(?m)^#{1,2} `)

func codexSection(text string) (start, end int) {
	start, end = strings.Index(text, codexHead), len(text)
	if start >= 0 {
		if j := nextHead.FindStringIndex(text[start+len(codexHead):]); j != nil {
			end = start + len(codexHead) + j[0]
		}
	}
	return
}
