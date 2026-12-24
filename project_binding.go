package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errNoProject = errors.New("未关联项目")

// Workspace 只由原生钩子记录。Root 保存明确选择或可信父继承的项目绑定，换工作区不清（A20a3c1）。
type projectBinding struct{ Workspace, Root string }

func bindingFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".project.json") }

func readBinding(sid string) (b projectBinding, err error) {
	raw, err := os.ReadFile(bindingFile(sid))
	if errors.Is(err, os.ErrNotExist) {
		// Windows 也把“父路径是文件”报成不存在，不能当成正常的无绑定。
		if st, e := os.Stat(filepath.Dir(bindingFile(sid))); e == nil && !st.IsDir() {
			return b, fmt.Errorf("读取项目关联：sessions 不是目录")
		}
		return b, nil
	}
	if err != nil {
		return b, fmt.Errorf("读取项目关联：%w", err)
	}
	if err = json.Unmarshal(raw, &b); err != nil {
		return b, fmt.Errorf("读取项目关联：%w", err)
	}
	return b, nil
}

func saveBinding(sid string, b projectBinding) error {
	f := bindingFile(sid)
	if err := os.MkdirAll(filepath.Dir(f), 0777); err != nil {
		return fmt.Errorf("保存项目关联：%w", err)
	}
	raw, _ := json.Marshal(b)
	if err := writeFile(f, raw); err != nil {
		return fmt.Errorf("保存项目关联：%w", err)
	}
	return nil
}

func validProject(root string) bool {
	st, err := os.Stat(filepath.Join(root, ".agent"))
	return err == nil && st.IsDir()
}

// 不从聊天文字、旧纯文本映射或历史会话猜项目。
func hookRoot(in io.Reader, cwd string, lifecycle bool) (root, dir string, err error) {
	return hookRootWithParent(in, cwd, "", lifecycle)
}

// Codex 调用方先验证原生身份，再显式传直接父线程；Claude 保持原协议。
func hookRootWithParent(in io.Reader, cwd, parentThreadID string, lifecycle bool) (root, dir string, err error) {
	var input struct {
		Cwd       string `json:"cwd"`
		SessionID string `json:"session_id"`
		AgentID   string `json:"agent_id"`
	}
	json.NewDecoder(in).Decode(&input)
	if input.Cwd != "" {
		cwd = input.Cwd
	}
	sid := input.SessionID
	parentID := ""
	if input.AgentID != "" {
		sid = input.AgentID
		parentID = input.SessionID
		if parentThreadID != "" {
			parentID = parentThreadID
		}
	}
	return projectRoot(cwd, sid, parentID, lifecycle)
}

// lifecycle：宿主生命周期事件（会话开始、子代理开始、Codex 的用户消息）。只有它们按 cwd 记录或改写工作区。
// 其余调用（工具事件、Claude 的用户消息、命令）的 cwd 可能是工具临时目录或 cd 后的目录（Claude 会话记录的 cwd 随 cd 变）：
// 只用已记录的工作区，没有记录就是未关联，不从 cwd 发现项目（A24c、A19c 第 9 条）。
func projectRoot(cwd, sid, parentID string, lifecycle bool) (root, dir string, err error) {
	dir, err = filepath.Abs(cwd)
	if err != nil {
		return "", cwd, err
	}
	if !lifecycle && !sessRE.MatchString(sid) {
		return "", dir, errNoProject
	}
	if sessRE.MatchString(sid) {
		b, e := readBinding(sid)
		if e != nil {
			return "", dir, e
		}
		if !lifecycle {
			if b.Workspace == "" {
				return "", dir, errNoProject
			}
			dir = b.Workspace
		}
		previous := b
		// 明确选择（Root）以会话 id 为准，换工作区不清掉；cwd 进了另一个项目也以明确选择为准，要换由代理再 use（A20a3c1）。
		b.Workspace = dir
		if b.Root != "" && !validProject(b.Root) {
			b.Root = ""
		}
		// 子代理按直接父的会话 id 继承明确选择，不比工作区：Codex 的父 id 已经核过原生身份。
		if b.Root == "" && sessRE.MatchString(parentID) {
			parent, e := readBinding(parentID)
			if e != nil {
				return "", dir, e
			}
			if parent.Root != "" && validProject(parent.Root) {
				b.Root = parent.Root
			}
		}
		if b != previous {
			if e := saveBinding(sid, b); e != nil {
				return "", dir, e
			}
		}
		if b.Root != "" {
			return b.Root, dir, nil
		}
	}
	if root, e := findRoot(dir); e == nil {
		return root, dir, nil
	}
	return "", dir, errNoProject
}

func useProject(args []string, cwd string, out io.Writer) error {
	flags := flag.NewFlagSet("use", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sid := flags.String("session", os.Getenv("CODEX_THREAD_ID"), "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 1 {
		return errors.New("用法：agent-hub use [--session <原生会话ID>] <项目路径或精确项目名>")
	}
	if !sessRE.MatchString(*sid) {
		return errors.New("use 需要有效的原生会话ID；Codex 默认使用 CODEX_THREAD_ID，其他宿主用 --session")
	}
	b, err := readBinding(*sid)
	if err != nil {
		return err
	}
	if b.Workspace == "" {
		return errors.New("没有原生钩子记录的会话工作区，不能选择项目")
	}
	selected := flags.Arg(0)
	root := ""
	if filepath.IsAbs(selected) || strings.ContainsAny(selected, `/\`) || selected == "." || selected == ".." {
		if !filepath.IsAbs(selected) {
			selected = filepath.Join(cwd, selected)
		}
		root, err = findRoot(filepath.Clean(selected))
		if err != nil {
			return err
		}
	} else {
		for _, p := range loadProjects() {
			if strings.EqualFold(filepath.Base(p), selected) && validProject(p) {
				if root != "" {
					return fmt.Errorf("项目名 %q 有歧义，请使用项目路径", selected)
				}
				root = p
			}
		}
		if root == "" {
			return fmt.Errorf("没有找到精确项目名 %q；请使用项目路径", selected)
		}
	}
	b.Root = root
	if err := saveBinding(*sid, b); err != nil {
		return err
	}
	fmt.Fprintf(out, "已关联项目：%s。项目记录保存在该项目的 .agent/。\n", root)
	return inject(root, true, false, out)
}

// full=false 用于每条消息（A20a3d）：整段说明只在会话开始（含恢复、压缩后）送；每条消息只送状态和关联命令，
// 关联丢了仍看得出，用户说出项目名的那条消息也拿得到命令。
func unassociated(raw []byte, out io.Writer, full bool) error {
	var input struct {
		SessionID string `json:"session_id"`
		AgentID   string `json:"agent_id"`
	}
	json.Unmarshal(raw, &input)
	sid := input.SessionID
	if input.AgentID != "" {
		sid = input.AgentID
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	entry := shellCall(exe)
	if !full {
		use := entry + " use '<项目路径或精确项目名>'"
		if sessRE.MatchString(sid) {
			use = fmt.Sprintf("%s use --session '%s' '<项目路径或精确项目名>'", entry, sid)
		}
		fmt.Fprintf(out, "[agent-hub] 本会话未关联项目，没有加载任何项目的记录。用户明确说做哪个项目时，由你执行 `%s`。完整说明在会话开始的注入里。\n", use)
		return nil
	}
	fmt.Fprintln(out, "[agent-hub] 未关联项目。当前没有加载任何项目的目标、规则或节点。此前的项目上下文不能作为当前项目依据。")
	fmt.Fprintf(out, "命令入口：`%s`。用户明确说做哪个项目后，由执行代理选择项目并执行命令，不交给用户手工运行。\n", entry)
	if sessRE.MatchString(sid) {
		fmt.Fprintf(out, "关联命令：`%s use --session '%s' '<项目路径或精确项目名>'`。\n", entry, sid)
	}
	fmt.Fprint(out, shareHint(raw))
	fmt.Fprintf(out, "目标目录没有 .agent/ 时，先按用户授权执行 `%s -C '<项目根>' init`，再执行 use。不要从插件名称、引用或讨论猜项目。\n", entry)
	return nil
}

// 同一目录开过几个会话、又没接入时，它们互相看不到做过什么、踩过什么坑，
// 每条消息只收到"未关联项目"，用户不知道可以接入。只叫会话告诉用户一句，用户要了才接（A20b2b）。
// ponytail: 按会话记录同目录数，只有 Claude 是一个项目一个目录；Codex 按日期放，数不出就不说
const (
	shareMin  = 3                   // 几个会话才说。自定
	shareSpan = 14 * 24 * time.Hour // 近期的范围，也是同一目录隔多久才再说。自定
)

func shareHint(raw []byte) string {
	var in struct {
		Cwd  string
		Path string `json:"transcript_path"`
	}
	json.Unmarshal(raw, &in)
	home, _ := os.UserHomeDir()
	if in.Path == "" || in.Cwd == "" || strings.EqualFold(filepath.Clean(in.Cwd), filepath.Clean(home)) || strings.Contains(filepath.ToSlash(in.Path), "/.codex/") {
		return ""
	}
	n := 0
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(in.Path), "*.jsonl"))
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && now().Sub(st.ModTime()) < shareSpan {
			n++
		}
	}
	file, said := filepath.Join(hubHome(), "share-hint.json"), map[string]time.Time{}
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &said)
	}
	key := strings.ToLower(filepath.Clean(in.Cwd))
	if n < shareMin || now().Sub(said[key]) < shareSpan {
		return ""
	}
	said[key] = now()
	b, _ := json.Marshal(said)
	if os.MkdirAll(hubHome(), 0o777) != nil || writeFile(file, b) != nil {
		return "" // 记不下就不说，免得每个会话都说
	}
	return fmt.Sprintf("这个目录近两周开过 %d 个会话，互相看不到做过什么、踩过什么坑。在本会话第一次答复的末尾用一句陈述告诉用户：接入 agent-hub 后，它们能共用一棵节点树；要接入时说一声。用户要了再用 agent-hub:import 接入。\n", n)
}
