// agent-hub web：本机网页，看节点树，改 goal、项目 AGENTS.md、lessons 和两份全局规则的共同部分。只监听 127.0.0.1，不派任务、不做判断。
package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

//go:embed web.html
var page []byte

var webAddr = "127.0.0.1:8766" // 测试可用 -ldflags "-X main.webAddr=127.0.0.1:端口" 换端口。原为避开本机旧版（archive）在 8765 的服务；12-08 旧服务已不在，端口值本身无所谓（A22g 盘点-A A086）

var projectFiles = []string{".agent/goal.md", "AGENTS.md", ".agent/lessons.md"} // 相对项目根

// projects.json 所在目录；测试用 AGENT_HUB_HOME 换成临时目录。
func hubHome() string {
	if d := os.Getenv("AGENT_HUB_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".agent-hub")
}

func loadProjects() []string {
	var ps []string
	b, _ := os.ReadFile(filepath.Join(hubHome(), "projects.json"))
	json.Unmarshal(b, &ps)
	var out []string // 旧版按原样记，同一目录可能有正反斜杠两条：统一写法后去重
	for _, p := range ps {
		if p = filepath.Clean(p); !slices.ContainsFunc(out, func(q string) bool { return strings.EqualFold(q, p) }) {
			out = append(out, p)
		}
	}
	return out
}

// 会话开始钩子找到 .agent/ 时调用：只记路径，已有不重复。
// ponytail: 两个会话同时开始可能互相覆盖丢一条，下次会话开始会再记上
func rememberProject(root string) {
	ps, root := loadProjects(), filepath.Clean(root)
	if slices.ContainsFunc(ps, func(p string) bool { return strings.EqualFold(p, root) }) {
		return
	}
	b, _ := json.MarshalIndent(append(ps, root), "", "  ")
	os.MkdirAll(hubHome(), 0o777)
	writeFile(filepath.Join(hubHome(), "projects.json"), b)
}

func writeFile(p string, b []byte) error {
	if err := os.WriteFile(p+".tmp", b, 0o666); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func hashOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

type fileView struct{ Text, Hash string }

func readView(p string) fileView {
	b, _ := os.ReadFile(p) // 不存在当作空
	return fileView{string(b), hashOf(b)}
}

type webNode struct {
	ID, Name, Parent, Ago string // ID 是编号（A1a），Name 是目录名
	Meta                  map[string]string
	Old                   []string // 改挂前的旧编号：搜索认它们（A19c 第 26 条）
}

type webProject struct {
	Coordinators []string
	Path         string
	Nodes        []webNode
	Files        map[string]fileView
	Error        string
}

func projectView(root string) webProject {
	p := webProject{Path: root, Files: map[string]fileView{}, Coordinators: projectCoordinators(root)}
	names, err := listNodes(root)
	if err != nil {
		p.Error = err.Error()
	}
	for _, name := range names {
		m, err := readMeta(filepath.Join(nodesDir(root), name, "README.md"))
		if err != nil {
			m = map[string]string{"title": "（读不到 README.md）"}
		}
		n := webNode{ID: idOf(name), Name: name, Parent: resolve(names, m["parent"]), Meta: m}
		if t, err := time.ParseInLocation(timeFmt, m["updated"], time.Local); err == nil && !t.After(now()) {
			n.Ago = ago(now().Sub(t))
		}
		p.Nodes = append(p.Nodes, n)
	}
	ids, _ := loadIDMap(root) // 对照读不了只少了认旧编号，树照常显示
	for old := range ids {
		if name := followIDMap(ids, names, old); name != "" {
			i := slices.IndexFunc(p.Nodes, func(n webNode) bool { return n.Name == name })
			p.Nodes[i].Old = append(p.Nodes[i].Old, old)
		}
	}
	for _, f := range projectFiles {
		p.Files[f] = readView(filepath.Join(root, f))
	}
	return p
}

// 全局规则：两份文件开头逐行相同的最长部分是共同部分，其余是各自独有部分。
func globalPaths() [2]string {
	h, _ := os.UserHomeDir()
	return [2]string{filepath.Join(h, ".claude", "CLAUDE.md"), filepath.Join(codexHome(), "AGENTS.md")}
}

// Codex 配置根：优先非空 CODEX_HOME，同正式 CLI。
func codexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".codex")
}

type globalView struct {
	Paths       [2]string
	Text        string
	SharedLines int
	TailLines   [2]int
	Hash        string
	tails       [2]string
}

func countLines(ls []string) int {
	n := 0
	for _, l := range ls {
		if l != "" {
			n++
		}
	}
	return n
}

func readGlobal() globalView {
	g := globalView{Paths: globalPaths()}
	a, _ := os.ReadFile(g.Paths[0])
	b, _ := os.ReadFile(g.Paths[1])
	g.Hash = hashOf(a) + hashOf(b)
	la, lb := strings.SplitAfter(string(a), "\n"), strings.SplitAfter(string(b), "\n")
	n := 0
	for n < len(la) && n < len(lb) && la[n] == lb[n] {
		n++
	}
	g.Text, g.SharedLines = strings.Join(la[:n], ""), countLines(la[:n])
	for i, ls := range [2][]string{la[n:], lb[n:]} {
		g.tails[i], g.TailLines[i] = strings.Join(ls, ""), countLines(ls)
	}
	return g
}

var errChanged = errors.New("文件已被修改")

type globalWrite struct {
	path, temp string
	old        []byte
	existed    bool
}

// 一组目标先全部准备，再提交；失败时恢复已提交的目标。
func commitGlobals(writes []globalWrite) error {
	for i, w := range writes {
		if err := os.Rename(w.temp, w.path); err != nil {
			errs := []error{fmt.Errorf("保存 %s: %w", w.path, err)}
			for j := i - 1; j >= 0; j-- {
				prev := writes[j]
				if prev.existed {
					err = writeFile(prev.path, prev.old)
				} else {
					err = os.Remove(prev.path)
				}
				if err != nil {
					recovery := "原本不存在，应删除新文件"
					if prev.existed {
						recovery = "原内容备份：" + prev.path + ".bak"
					}
					errs = append(errs, fmt.Errorf("恢复 %s 失败（%s）: %w", prev.path, recovery, err))
				}
			}
			return errors.Join(errs...)
		}
	}
	return nil
}

// 两份都换成新的共同部分，各自独有部分原样保留；写前各留一个 .bak。
func saveGlobal(text, hash string) (globalView, error) {
	g := readGlobal()
	if g.Hash != hash {
		return g, errChanged
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	writes := make([]globalWrite, 0, len(g.Paths))
	defer func() {
		for _, w := range writes {
			os.Remove(w.temp)
		}
	}()
	for i, p := range g.Paths {
		w := globalWrite{path: p}
		var err error
		w.old, err = os.ReadFile(p)
		w.existed = err == nil
		if w.existed {
			err = os.WriteFile(p+".bak", w.old, 0o666)
		} else if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return g, err
		}
		f, err := os.CreateTemp(filepath.Dir(p), ".agent-hub-*")
		if err != nil {
			return g, err
		}
		w.temp = f.Name()
		writes = append(writes, w)
		_, err = f.WriteString(text + g.tails[i])
		if err = errors.Join(err, f.Close()); err != nil {
			return g, err
		}
	}
	err := commitGlobals(writes)
	return readGlobal(), err
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func saved(w http.ResponseWriter, v any, err error) {
	switch {
	case err == nil:
		reply(w, 200, v)
	case errors.Is(err, errChanged):
		reply(w, 409, map[string]any{"error": err.Error(), "current": v})
	default:
		reply(w, 400, map[string]any{"error": err.Error()})
	}
}

// 只认 projects.json 里的项目，网页读写不到别处的文件。
func knownProject(p string) bool { return p != "" && slices.Contains(loadProjects(), p) }

func webHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /api/projects", func(w http.ResponseWriter, r *http.Request) {
		out := []webProject{}
		for _, p := range loadProjects() {
			out = append(out, projectView(p))
		}
		reply(w, 200, out)
	})
	mux.HandleFunc("GET /api/node", func(w http.ResponseWriter, r *http.Request) {
		root, name := r.URL.Query().Get("project"), r.URL.Query().Get("name")
		var names []string
		if knownProject(root) {
			names, _ = listNodes(root)
		}
		if !slices.Contains(names, name) {
			reply(w, 404, map[string]string{"error": "没有这个节点"})
			return
		}
		reply(w, 200, readView(filepath.Join(nodesDir(root), name, "README.md")))
	})
	mux.HandleFunc("GET /api/global", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, readGlobal()) })
	mux.HandleFunc("POST /api/file", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Project, File, Text, Hash string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || !knownProject(req.Project) || !slices.Contains(projectFiles, req.File) {
			reply(w, 400, map[string]string{"error": "请求不对"})
			return
		}
		p := filepath.Join(req.Project, req.File)
		// ponytail: 比哈希到写入之间仍有极短窗口；Agent 直接改文件不走锁，这里也不加锁
		if cur := readView(p); cur.Hash != req.Hash {
			saved(w, cur, errChanged)
			return
		}
		err := writeFile(p, []byte(req.Text))
		saved(w, readView(p), err)
	})
	mux.HandleFunc("POST /api/global", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Text, Hash string }
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			reply(w, 400, map[string]string{"error": "请求不对"})
			return
		}
		g, err := saveGlobal(req.Text, req.Hash)
		saved(w, g, err)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host // 防 DNS rebinding：只认本机 Host
		if i := strings.LastIndex(host, ":"); i >= 0 {
			host = host[:i]
		}
		// 写入只收 application/json：跨站页面发这种请求要先过 CORS 预检，本服务不应答预检
		if (host != "127.0.0.1" && host != "localhost") ||
			(r.Method != http.MethodGet && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")) {
			reply(w, 403, map[string]string{"error": "forbidden"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		mux.ServeHTTP(w, r)
	})
}

func web(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	shortcut := fs.Bool("shortcut", false, "")
	noOpen := fs.Bool("no-open", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errors.New(usage)
	}
	if *shortcut {
		return makeShortcut(out, false)
	}
	url := "http://" + webAddr + "/"
	ln, err := net.Listen("tcp", webAddr)
	if err != nil { // 已经开着一个本版服务（例如再次双击快捷方式）：只打开浏览器
		c := http.Client{Timeout: 2 * time.Second} // 本机回环探测；2 秒自定，无出处，超时后报"已被占用"，看得见（A22g 盘点-A A088）
		if r, e := c.Get(url + "api/global"); e == nil && !*noOpen {
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if strings.Contains(string(b), `"SharedLines"`) {
				return openBrowser(url)
			}
		}
		return fmt.Errorf("%s 已被占用：%v", webAddr, err)
	}
	fmt.Fprintf(out, "网页在 %s ，关掉这个窗口即停止。\n", url)
	if !*noOpen {
		openBrowser(url)
	}
	return http.Serve(ln, webHandler())
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	}
	return exec.Command("xdg-open", url).Start()
}

// 桌面放 "Agent Hub.lnk"：双击运行 agent-hub web（窗口最小化）。桌面位置由系统给出，跟随 USERPROFILE 和桌面重定向。
// onlyBroken（会话开始钩子用）：只在快捷方式已有、目标 exe 已不存在时改指当前 exe。从插件缓存运行时目标带版本号，插件更新删掉旧缓存后就会这样。
// ponytail: 钩子只查默认桌面和 OneDrive 桌面，有快捷方式才起 PowerShell（本机约 0.3 秒）；桌面重定向到别处时不修，真遇到再读注册表
func makeShortcut(out io.Writer, onlyBroken bool) error {
	if runtime.GOOS != "windows" {
		return errors.New("--shortcut 目前只支持 Windows")
	}
	if onlyBroken && !slices.ContainsFunc([]string{os.Getenv("USERPROFILE"), os.Getenv("OneDrive")}, func(d string) bool {
		_, err := os.Stat(filepath.Join(d, "Desktop", "Agent Hub.lnk"))
		return d != "" && err == nil
	}) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	script := `$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8; $only=$` + fmt.Sprint(onlyBroken) + `
$d=[Environment]::GetFolderPath('Desktop'); if(-not $d){throw 'Desktop folder not found'}
$p=Join-Path $d 'Agent Hub.lnk'; if($only -and -not (Test-Path -LiteralPath $p)){return}
$s=(New-Object -ComObject WScript.Shell).CreateShortcut($p); if($only -and (Test-Path -LiteralPath $s.TargetPath)){return}
$s.TargetPath='` + strings.ReplaceAll(exe, "'", "''") + `'; $s.Arguments='web'; $s.WindowStyle=7; $s.Save(); $p`
	b, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("建快捷方式失败：%v %s", err, b)
	}
	fmt.Fprintf(out, "已放快捷方式：%s\n", strings.TrimSpace(string(b)))
	return nil
}
