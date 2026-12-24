package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 开工前拦一次（A21b20）：每一轮主代理第一次新建文件以前，拒绝一次。要求先说清要做什么，再联网查规范和现成工具。
// 没有这一拦时，会话常不查现成做法就动手写。拒绝的理由在调用前送到；放行时的提醒在文件写下后才到。
// 只用一个结构化判据：本轮还没新建过文件，也没被本钩子拒过。不判查得对不对：A21c3 按身份精确拦改动，越修越复杂。
// 列出本会话的联网查询，让代理自己看到没查规范（只查过一项别的资料时，按"查没查"放行会漏）。
// 已知上限：命令行只认 cat 写出的（catFiles），脚本里建的文件不拦；改已有文件不拦；子代理新建的文件不拦；只保证被要求先查，不保证查得好。
const createMark = "[agent-hub 开工前]"

// 动手前先想清任务到底要什么，再查社区有没有现成的做法（A21b20a）。
// 实测：只在用户开口时提醒，代理不照做；写文件前拦下，代理才照做。所以只留这一处。
const createText = createMark + " 没写。新工作先派 agent-hub:mounter，给它用户原话，按它交回的做。查到现成的而不用时，先打开它的说明页，写出为什么不能用。小改或已经查过的，先在答复里写出要做什么、给谁用、什么算好、查到了什么，再写文件。\n要新建的是 %s，本轮第一个新文件。%s\n"

// Codex 用旧措辞，只多"什么算好"。实测：换成派代理的措辞，多数走"先写说明"的口子，很少去查；旧措辞过半会联网查（A21b20a）。
const createTextCodex = createMark + " 你要新建 %s。这是本轮第一个新文件。\n%s\n先在答复里写出要做的东西是什么、给谁用、什么算好。再联网查这类产物的规范写法，和现成的工具、技能。查到现成的工具、技能而不用它时，先打开它的说明页（README、文档）。在答复里写出按说明它能不能用，并引出说明里的依据。查完再写。已查过的，先写出查到了什么，再重试。本轮只拦这一次。"

// 列出的联网查询条数。自定，无出处。
const createQueries = 8

func createReason(tool, file string, queries []string) string {
	q := "主会话没有联网查询。"
	if len(queries) > 0 {
		queries = queries[max(0, len(queries)-createQueries):]
		q = "主会话最近的联网查询：\n- " + strings.Join(queries, "\n- ")
	}
	if tool == "codex" {
		return fmt.Sprintf(createTextCodex, file, q)
	}
	return fmt.Sprintf(createText, file, q)
}

// 不算产出的地方：宿主自己的目录（记忆、配置），和工作目录以外的系统临时目录。
// 会话先往临时目录写草稿时，不能用掉这一轮唯一的拦截，否则真正的成品拦不到（A21b20a）。
func notOutput(p, cwd string) bool {
	in := func(d string) bool {
		r, err := filepath.Rel(d, p)
		return d != "" && err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}
	home, _ := os.UserHomeDir()
	if in(filepath.Join(home, ".claude")) || in(filepath.Join(home, ".codex")) || in(os.Getenv("CLAUDE_CONFIG_DIR")) || in(os.Getenv("CODEX_HOME")) {
		return true
	}
	return cwd != "" && !in(cwd) && (in(os.TempDir()) || in("/tmp") || in("/private/tmp"))
}

// 联网查询：WebSearch 的 query，WebFetch 的 url，名字含 search、fetch 的 MCP 调用。ToolSearch 只是载入工具，不算。
func webQuery(name string, input json.RawMessage) string {
	var in struct{ Query, URL string }
	json.Unmarshal(input, &in)
	low := strings.ToLower(name)
	switch {
	case name == "WebSearch", name == "WebFetch":
	case strings.HasPrefix(low, "mcp__") && (strings.Contains(low, "search") || strings.Contains(low, "fetch")):
		if in.Query == "" && in.URL == "" {
			return name + " " + string(input)
		}
	default:
		return ""
	}
	return strings.TrimSpace(in.Query + " " + in.URL)
}

// Claude：本轮主代理是否已新建过文件，或被本钩子拒过；和本会话的联网查询。本轮起点同 Stop（opener，回合中途的消息不算）。
func claudeCreateSeen(transcript, cwd string) (seen bool, queries []string, ok bool) {
	fh, err := os.Open(transcript)
	if err != nil {
		return false, nil, false
	}
	defer fh.Close()
	meta := metaSet(transcript)
	tasks, round, denials, spoke := claudeTasks{}, 0, 0, false
	defer func() {
		// 拒过一次、之后一句话没说也没去查就重写的，再拒一次：实测近半数这样绕过
		seen = seen || denials > 1 || denials == 1 && spoke
		for id, run := range tasks {
			if seen || run.line <= round || claudeAgentType(transcript, id) != "agent-hub:mounter" {
				continue // 先筛再读：交回要整份读子代理的记录，大会话会超过钩子时限
			}
			_, reply := run.result(transcript, id, time.Time{})
			seen = reply != ""
		}
	}()
	for n, line := range lines(fh, claudeSkip, &err) {
		var e record
		if e.UnmarshalJSON(line) == nil && !e.IsSidechain {
			switch e.Type {
			case "user":
				if open, _ := opener(e, e.said(), meta); open != "" && !e.Queued {
					seen, round, denials = false, n, 0
				}
				var res struct{ Type, FilePath string }
				var denied string
				if json.Unmarshal(e.ToolUseResult, &res) == nil && res.Type == "create" && !notOutput(res.FilePath, cwd) {
					seen = true
				}
				if json.Unmarshal(e.ToolUseResult, &denied) == nil && strings.Contains(denied, createMark) {
					denials, spoke = denials+1, false
				}
			case "assistant":
				var parts []struct {
					Type, Name string
					Input      json.RawMessage
				}
				json.Unmarshal(e.Message.Content, &parts)
				spoke = spoke || text(e.Message.Content) != "" || e.claudeProgress() != ""
				for _, p := range parts {
					spoke = spoke || p.Name == "Agent" || webQuery(p.Name, p.Input) != ""
					if q := webQuery(p.Name, p.Input); p.Type == "tool_use" && q != "" {
						queries = append(queries, q)
					}
				}
			}
		}
		tasks.update(e, n, time.Time{})
	}
	return seen, queries, true
}

// Codex：同上，读原生 rollout。新建按 item_completed 的 FileChange（changes 里 type=add）认；被拒按工具输出里有本钩子的标记认。
// 联网按 web.search 和名字含 search、fetch 的 McpToolCall 认。child：子代理的会话。
// round：本轮起点行号。被拒的记录形状没在真实 Codex 上核过（A21b20 缺口），所以 createCheck 另把拒过的轮次记进程序自己的状态文件；
// 认不出拒绝时，这一轮每次新建都会被拦，Codex 就建不了文件。
// ponytail: 输出里只是引用了标记也算拒过
func codexCreateSeen(transcript, cwd string) (seen, child bool, queries []string, round int, ok bool) {
	fh, err := os.Open(transcript)
	if err != nil {
		return false, false, nil, 0, false
	}
	defer fh.Close()
	unread := codexSkip("Extension")
	skip := func(line []byte) bool {
		return unread(line) && !bytes.Contains(line, []byte(createMark)) && !webTool.Match(line[:min(len(line), 600)])
	}
	for n, line := range lines(fh, skip, &err) {
		var e struct {
			Type    string
			Payload struct {
				Type     string
				ParentID string `json:"parent_thread_id"`
				Item     struct {
					Type, Kind, Query, Tool string
					Arguments               json.RawMessage
					Changes                 map[string]struct{ Type string }
				}
			}
		}
		if json.Unmarshal(line, &e) == nil {
			switch {
			case e.Type == "session_meta" && e.Payload.ParentID != "":
				child = true
			case e.Type == "response_item":
				var c codexRecord
				if json.Unmarshal(line, &c) == nil {
					if c.opensRound() {
						seen, round = false, n
					}
				}
				if strings.HasSuffix(e.Payload.Type, "_output") && bytes.Contains(line, []byte(createMark)) {
					seen = true
				}
			case e.Type == "event_msg" && e.Payload.Type == "item_completed":
				it := e.Payload.Item
				for p, c := range it.Changes {
					if it.Type == "FileChange" && c.Type == "add" && !notOutput(p, cwd) {
						seen = true
					}
				}
				if it.Type == "Extension" && it.Kind == "web.search" && it.Query != "" {
					queries = append(queries, it.Query)
				}
				if q := webQuery("mcp__"+it.Tool, it.Arguments); it.Type == "McpToolCall" && q != "" {
					queries = append(queries, q)
				}
			}
		}
	}
	return seen, child, queries, round, true
}

// 插件工具里联网的，名字写在行首
var webTool = regexp.MustCompile(`(?i)"tool":"[^"]*(?:search|fetch)`)

// 补丁里新建的文件：`*** Add File: <路径>` 行，相对路径按 cwd 算。
func addedFiles(patch, cwd string) []string {
	var files []string
	for _, l := range strings.Split(patch, "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "*** Add File: "); ok {
			if !filepath.IsAbs(p) {
				p = filepath.Join(cwd, p)
			}
			files = append(files, filepath.Clean(p))
		}
	}
	return files
}

const shellWord = `("[^"\n]+"|'[^'\n]+'|[^\s;&|<>()"'=\[\]*?]+)`

var (
	// cat 写出的文件：cat > 文件 <<EOF、cat <<EOF > 文件、cat 片段 > 成品。cat 要在命令位置，别的程序的输出、追加（>>）、2> 不算手写新文件
	catFile     = regexp.MustCompile(`(?m)(?:^|[;&({]|\b(?:do|then)[ \t])[ \t]*cat\b(?:[^\n;|&>()=]*[^\n;|&>()=0-9])?>[ \t]*` + shellWord)
	shellCd     = regexp.MustCompile(`(?:^|[;&(\n])[ \t]*cd[ \t]+` + shellWord)
	shellSet    = regexp.MustCompile(`(?:^|[;&\s])([A-Za-z_]\w*)=` + shellWord)
	gitBashPath = regexp.MustCompile(`^/([A-Za-z])/`)
)

// cat 接收的正文不是后续命令。只跳过能配对的简单分隔符，保留命令行上的重定向。
// 正文还可能通过管道交给程序执行。分隔符后只接受简单的文件重定向。
var catHere = regexp.MustCompile(`(?:^|[;&])[ \t]*cat\b(?:[^<;|&#'"]|"[^"]*"|'[^']*')*<<(-?)[ \t]*('[[:word:]]+'|"[[:word:]]+"|[[:word:]]+)(?:[ \t]*>[ \t]*` + shellWord + `)?[ \t]*$`)

func catCommands(cmd string) string {
	if !strings.Contains(cmd, "<<") {
		return cmd
	}
	lines := strings.Split(cmd, "\n")
	for i := 0; i < len(lines); i++ {
		m := catHere.FindStringSubmatch(strings.TrimSuffix(lines[i], "\r"))
		if m == nil {
			continue
		}
		end := strings.Trim(m[2], `"'`)
		for j := i + 1; j < len(lines); j++ {
			line := strings.TrimSuffix(lines[j], "\r")
			if m[1] == "-" {
				line = strings.TrimLeft(line, "\t")
			}
			if line == end {
				clear(lines[i+1 : j+1])
				i = j
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

// 命令行用 cat 写出的文件。只看 Write 时，用 cat > 文件 <<EOF 写出整个模块就绕过了拦截（A21b20a）。
// 路径按命令里的 cd 和赋值算；带着算不出的变量就跳过，等于放行。
func catFiles(cmd, cwd string) []string {
	cmd = catCommands(cmd)
	var files []string
	for _, m := range catFile.FindAllStringSubmatchIndex(cmd, -1) {
		before, vars := cmd[:m[2]], map[string]string{}
		for _, v := range shellSet.FindAllStringSubmatch(before, -1) {
			if _, ok := vars[v[1]]; !ok { // 第一次赋值为准：正文里的同名变量不是 shell 的
				vars[v[1]] = strings.Trim(v[2], `"'`)
			}
		}
		join := func(dir, word string) string {
			p := os.Expand(strings.Trim(word, `"'`), func(k string) string {
				if v, ok := vars[k]; ok {
					return v
				}
				return "$"
			})
			if filepath.Separator == '\\' {
				p = gitBashPath.ReplaceAllString(p, "$1:/")
			}
			if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") {
				return p
			}
			return filepath.Join(dir, p)
		}
		dir := cwd
		for _, c := range shellCd.FindAllStringSubmatch(before, -1) {
			dir = join(dir, c[1])
		}
		p := join(dir, cmd[m[2]:m[3]])
		if !strings.ContainsAny(p, "$`~") && !strings.HasPrefix(p, "/dev/") {
			files = append(files, filepath.Clean(p))
		}
	}
	return files
}

// PreToolUse 的 Write、Bash（Claude）、apply_patch（Codex）。返回拒绝理由；空表示放行。会话记录读不了就放行，免得每次新建都拦。
func createCheck(tool string, raw []byte) string {
	var in struct {
		AgentID    string `json:"agent_id"`
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
		Cwd        string
		ToolInput  struct {
			FilePath       string `json:"file_path"`
			Command, Input string
		} `json:"tool_input"`
	}
	if json.Unmarshal(raw, &in) != nil || in.AgentID != "" {
		return ""
	}
	files := addedFiles(in.ToolInput.Command+"\n"+in.ToolInput.Input, in.Cwd)
	if tool == "claude" {
		files = catFiles(in.ToolInput.Command, in.Cwd)
		if in.ToolInput.FilePath != "" {
			files = []string{in.ToolInput.FilePath}
		}
	}
	file := ""
	for _, p := range files {
		if _, err := os.Stat(p); err != nil && file == "" && !notOutput(p, in.Cwd) {
			file = p
		}
	}
	if file == "" {
		return ""
	}
	var seen, child, ok bool
	var queries []string
	if tool == "claude" {
		seen, queries, ok = claudeCreateSeen(in.Transcript, in.Cwd)
	} else {
		var round int
		seen, child, queries, round, ok = codexCreateSeen(in.Transcript, in.Cwd)
		// 本轮拒过就放行；记不下状态也放行，免得每次新建都拦
		f := filepath.Join(hubHome(), "sessions", in.SessionID+".create.json")
		mark := []byte(fmt.Sprint(round))
		if b, _ := os.ReadFile(f); !sessRE.MatchString(in.SessionID) || bytes.Equal(b, mark) || os.MkdirAll(filepath.Dir(f), 0o777) != nil || writeFile(f, mark) != nil {
			seen = true
		}
	}
	if !ok || seen || child {
		return ""
	}
	return createReason(tool, file, queries)
}
