package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 开工前拦一次（A21b20）：每一轮主代理第一次新建文件以前，拒绝一次。要求先说清要做什么，再联网查规范和现成工具。
// 真实失败：做演示文稿直接动手写、导出功能自己从零写代码，都没先查。拒绝的理由在调用前送到；放行时的提醒在文件写下后才到。
// 只用一个结构化判据：本轮还没新建过文件，也没被本钩子拒过。不判查得对不对：A21c3 按身份精确拦改动，越修越复杂。
// 列出本会话的联网查询，让代理自己看到没查规范（有一例本轮已查过一项资料，按"查没查"放行会漏）。
// 已知上限：Bash、脚本建的文件不拦；改已有文件不拦；子代理新建的文件不拦；只保证被要求先查，不保证查得好。
const createMark = "[agent-hub 开工前]"

const createText = createMark + " 你要新建 %s。这是本轮第一个新文件。\n%s\n先在答复里写出要做的东西是什么、给谁用。再联网查这类产物的规范写法，和现成的工具、技能。查到现成的工具、技能而不用它时，先打开它的说明页（README、文档）。在答复里写出按说明它能不能用，并引出说明里的依据。查完再写。已查过的，先写出查到了什么，再重试。本轮只拦这一次。"

// 列出的联网查询条数。自定，无出处。
const createQueries = 8

func createReason(file string, queries []string) string {
	q := "本会话没有联网查询。"
	if len(queries) > 0 {
		queries = queries[max(0, len(queries)-createQueries):]
		q = "本会话最近的联网查询：\n- " + strings.Join(queries, "\n- ")
	}
	return fmt.Sprintf(createText, file, q)
}

// 宿主自己的目录（记忆、配置）不算产出。
func hostDir(p string) bool {
	home, _ := os.UserHomeDir()
	for _, d := range []string{filepath.Join(home, ".claude"), filepath.Join(home, ".codex"), os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME")} {
		if r, err := filepath.Rel(d, p); d != "" && err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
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
func claudeCreateSeen(transcript string) (seen bool, queries []string, ok bool) {
	fh, err := os.Open(transcript)
	if err != nil {
		return false, nil, false
	}
	defer fh.Close()
	meta := metaSet(transcript)
	r := bufio.NewReaderSize(fh, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		var e record
		if json.Unmarshal(line, &e) == nil && !e.IsSidechain {
			switch e.Type {
			case "user":
				if open, _ := opener(e, e.said(), meta); open != "" && !e.Queued {
					seen = false
				}
				var res struct{ Type, FilePath string }
				var denied string
				if json.Unmarshal(e.ToolUseResult, &res) == nil && res.Type == "create" && !hostDir(res.FilePath) ||
					json.Unmarshal(e.ToolUseResult, &denied) == nil && strings.Contains(denied, createMark) {
					seen = true
				}
			case "assistant":
				var parts []struct {
					Type, Name string
					Input      json.RawMessage
				}
				json.Unmarshal(e.Message.Content, &parts)
				for _, p := range parts {
					if q := webQuery(p.Name, p.Input); p.Type == "tool_use" && q != "" {
						queries = append(queries, q)
					}
				}
			}
		}
		if err != nil {
			return seen, queries, true
		}
	}
}

// Codex：同上，读原生 rollout。新建按 item_completed 的 FileChange（changes 里 type=add）认；被拒按工具输出里有本钩子的标记认。
// 联网按 web.search 和名字含 search、fetch 的 McpToolCall 认。child：子代理的会话。
// round：本轮起点行号。被拒的记录形状没在真实 Codex 上核过（A21b20 缺口），所以 createCheck 另把拒过的轮次记进程序自己的状态文件；
// 认不出拒绝时，这一轮每次新建都会被拦，Codex 就建不了文件。
// ponytail: 输出里只是引用了标记也算拒过
func codexCreateSeen(transcript string) (seen, child bool, queries []string, round int, ok bool) {
	fh, err := os.Open(transcript)
	if err != nil {
		return false, false, nil, 0, false
	}
	defer fh.Close()
	r := bufio.NewReaderSize(fh, 1<<20)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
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
					if s, _ := c.workOpener(); s != "" {
						seen, round = false, n
					}
				}
				if strings.HasSuffix(e.Payload.Type, "_output") && bytes.Contains(line, []byte(createMark)) {
					seen = true
				}
			case e.Type == "event_msg" && e.Payload.Type == "item_completed":
				it := e.Payload.Item
				for p, c := range it.Changes {
					if it.Type == "FileChange" && c.Type == "add" && !hostDir(p) {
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
		if err != nil {
			return seen, child, queries, round, true
		}
	}
}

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

// PreToolUse 的 Write（Claude）、apply_patch（Codex）。返回拒绝理由；空表示放行。会话记录读不了就放行，免得每次新建都拦。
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
		files = []string{in.ToolInput.FilePath}
	}
	file := ""
	for _, p := range files {
		if _, err := os.Stat(p); err != nil && file == "" && !hostDir(p) {
			file = p
		}
	}
	if file == "" {
		return ""
	}
	var seen, child, ok bool
	var queries []string
	if tool == "claude" {
		seen, queries, ok = claudeCreateSeen(in.Transcript)
	} else {
		var round int
		seen, child, queries, round, ok = codexCreateSeen(in.Transcript)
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
	return createReason(file, queries)
}
