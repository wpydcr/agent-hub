package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

const codexRoleUsage = `Codex 的 agent-hub 技能由插件提供：使用 agent-hub:setup 审计全局规则，使用 agent-hub:import 接入已开工项目。
工作角色用 spawn_agent 派独立子代理。挂载、检查、梳理、审核分别用 task_name：agent_hub_mounter、agent_hub_checker、agent_hub_curator、agent_hub_reviewer，要区分同名时在后面加 __<后缀>。中途、停下复核用本次提醒或 review 生成的独立 task_name，fork_turns 为 none，每次新建。SubagentStart 会直接送达同源角色原文；中途、停下复核另附父材料的文件路径。普通任务名不绑定角色。没有子代理工具时，报告该角色未执行。

`

const restartCheck = "查看新会话做了什么，核实接任者已实际接手，再归档旧会话。还在运行的、没确认接手的不归档。"

const restartInput = "先核对旧会话原文和节点。新会话第一条只给仍有效的用户原话和节点路径，保留持续限制和授权，排除已撤回和已完成的一次性要求。旧会话名下有子会话时，写明新会话接任主会话，带上用户讲主会话该怎么工作的原话。"

const codexGoalUsage = `[agent-hub 原生 Goal] 仅实际执行节点的会话接入。用户或系统/开发者指令已明确要求原生 Goal 时，先按本次委托确定节点，读其输入里的目的和用户原话，再调用 get_goal。已有属于本次委托的 unfinished Goal 就沿用，相关子步骤不替换它；其他委托的 unfinished Goal 不覆盖。没有 Goal 或旧 Goal 已 complete 时，调用 create_goal。objective 只写用户要的结果，引用户原话，加节点路径；不得缩小原委托。每句对照用户原话，对不上的不写。不写代理自定的门槛、时长、做法，它们写进节点 README，标"自定"：update_goal 只改状态，写进 objective 就锁住它一轮轮续跑。主会话的 objective 写监督推进哪几路和各路节点路径，各路的要求写在各路自己的 Goal 里。你的或你开出的会话的 Goal、委托与用户后来的话冲突时，不改 Goal，不发纠正，新开会话接手；只有委托冲突、Goal 无冲突且动作已全部改正的，继续原会话。` + restartInput + `运行 agent-hub handoff <节点> <新会话id> --thread <旧会话id> 暂停旧会话的 Goal。` + restartCheck + `没有开新会话的授权时向用户报告。不要从全项目进行中节点批量创建 Goal。没有明确要求时不擅自创建。
Goal 维持执行，不证明完成。核心结果已按原条件达到并经独立 checker 核验后，才用 update_goal 标 complete；测试通过或节点状态不算结果。先报告已有子结果，继续未完成核心工作。阻塞和暂停遵守原生规则。只剩等子会话交回，也算阻塞。没有这些工具的会话保持现有工作方式，不声称 Goal 已开启。

`

const codexGoalStart = "本 Codex 开发者指令明确要求：实际执行用户已授权的节点任务时，按下列步骤接入原生 Goal；启动或恢复时检查已有 Goal。普通问答、未确定节点及专职检查或挂载任务不创建。\n" + codexGoalUsage

func codexCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Codex 的 agent-hub 命令入口是完整路径 `%s`。在入口后追加子命令，不依赖 PATH。", shellCall(exe)), nil
}

// Codex 的钩子写进 CODEX_HOME/hooks.json（用户钩子），插件不注册（A23c1g）。插件钩子的信任含整个插件的内容哈希，
// 插件一更新就作废、钩子停跑；用户钩子的信任只认钩子定义（隔离实测 npm Codex 0.172：换掉命令指向的程序仍 trusted 并运行）。
// 命令写程序的完整路径（插件副本里的那份，更新时原地换内容），更新插件只换程序，命令不变，只在第一次信任（codexTrust 替用户写）。
// 信任按"hooks.json 路径:事件:组序号:处理器序号"记，所以只在末尾追加、原位替换，不挪用户已有的组。
var codexEvents = []struct{ name, matcher string }{
	{"SessionStart", ""}, {"SubagentStart", ""}, {"UserPromptSubmit", ""}, {"PostToolUse", ""}, {"Stop", ""},
	{"PreToolUse", "request_user_input|request_user_input_async|apply_patch"},
}

type codexHandler struct {
	Type                   string `json:"type"`
	Command                string `json:"command"`
	StatusMessage          string `json:"statusMessage"`
	Timeout                int    `json:"timeout"`
	AdditionalContextLimit int    `json:"additionalContextLimit,omitempty"`
}

type codexGroup struct {
	Matcher string         `json:"matcher,omitempty"`
	Hooks   []codexHandler `json:"hooks"`
}

// 数值的出处见 codex_plugin_test.go TestCodexHooksInstall 的注释（10 秒、10000 都是自定）。
func codexHookGroup(exe, event, matcher string) codexGroup {
	h := codexHandler{Type: "command", Command: shellCall(exe) + " hook codex " + event, StatusMessage: "agent-hub: " + event, Timeout: 10}
	if event == "SessionStart" || event == "SubagentStart" {
		h.AdditionalContextLimit = 10000
	}
	return codexGroup{matcher, []codexHandler{h}}
}

// hooks.json 里 agent-hub 的钩子对齐到 exe 后的内容。changed 是要改的事件数，为 0 时 b 为 nil。按 statusMessage 认自己的组。
func codexHooksPlan(exe string) (path string, b []byte, changed int, err error) {
	path = filepath.Join(codexHome(), "hooks.json")
	var file map[string]json.RawMessage
	var events map[string][]json.RawMessage
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return path, nil, 0, err
	}
	if len(bytes.TrimSpace(old)) > 0 {
		if err = json.Unmarshal(old, &file); err == nil && file["hooks"] != nil {
			err = json.Unmarshal(file["hooks"], &events)
		}
		if err != nil {
			return path, nil, 0, fmt.Errorf("%s 不是有效的钩子文件，没有改它：%w", path, err)
		}
	}
	if file == nil {
		file = map[string]json.RawMessage{}
	}
	if events == nil {
		events = map[string][]json.RawMessage{}
	}
	for _, e := range codexEvents {
		want := codexHookGroup(exe, e.name, e.matcher)
		raw, _ := json.Marshal(want)
		var got codexGroup
		i := slices.IndexFunc(events[e.name], func(r json.RawMessage) bool {
			got = codexGroup{}
			json.Unmarshal(r, &got)
			return slices.ContainsFunc(got.Hooks, func(h codexHandler) bool { return h.StatusMessage == want.Hooks[0].StatusMessage })
		})
		switch {
		case i < 0:
			events[e.name] = append(events[e.name], raw)
		case !reflect.DeepEqual(got, want):
			events[e.name][i] = raw
		default:
			continue
		}
		changed++
	}
	if changed == 0 {
		return path, nil, 0, nil
	}
	file["hooks"], _ = json.Marshal(events)
	b, err = json.MarshalIndent(file, "", "  ")
	return path, b, changed, err
}

const codexRestart = "信任后新开的会话生效；正开着的 Codex 桌面版要完全退出再重开，它已开的线程不读新钩子。\n"

// 替用户写信任失败时的退路。
const codexTrustManual = "请用户在终端运行 codex（PowerShell 禁止脚本时用 codex.cmd），输入 /hooks，信任 agent-hub 的钩子。" + codexRestart

// agent-hub codex-hooks：把 Codex 钩子写进用户钩子文件。信任另由 codexTrust 写。
func codexHooks(exe string, out io.Writer) error {
	path, b, changed, err := codexHooksPlan(exe)
	if err != nil {
		return err
	}
	if changed == 0 {
		_, err = fmt.Fprintf(out, "%s 里 agent-hub 的 Codex 钩子已是最新，没有改动。\n", path)
		return err
	}
	os.MkdirAll(filepath.Dir(path), 0o777)
	if err = writeFile(path, b); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "已把 agent-hub 的 %d 个 Codex 钩子写进 %s，命令指向 %s。\n", changed, path, exe)
	return err
}

type codexHookInfo struct{ Key, Source, EventName, StatusMessage, CurrentHash, TrustStatus string }

func ownCodexHook(h codexHookInfo) bool {
	return h.Source == "user" && slices.ContainsFunc(codexEvents, func(e struct{ name, matcher string }) bool { return h.StatusMessage == "agent-hub: "+e.name })
}

// 替用户确认 agent-hub 的 Codex 钩子的信任，用户不用再去 /hooks 里逐个确认（A23c1g）。
// 做法同 Codex 的 /hooks：独立 app-server 的 hooks/list 取 currentHash，config/batchWrite 写 hooks.state.<key>.trusted_hash。
// 只写 source=user、statusMessage 是 "agent-hub: <事件>" 的钩子，不碰用户别的钩子。
func codexTrust(out io.Writer) error {
	call, stop, err := codexAppServer(30 * time.Second) // 自定，无出处：隔离实测每次调用都在 1 秒内回应
	if err != nil {
		return err
	}
	defer stop()
	hooks, err := codexHookList(call)
	if err != nil {
		return err
	}
	var edits []any
	for _, h := range hooks {
		if ownCodexHook(h) && h.TrustStatus != "trusted" {
			key, _ := json.Marshal(h.Key)
			edits = append(edits, map[string]any{"keyPath": "hooks.state." + string(key), "mergeStrategy": "upsert", "value": map[string]string{"trusted_hash": h.CurrentHash}})
		}
	}
	if len(edits) > 0 {
		if err = call("config/batchWrite", map[string]any{"edits": edits}, nil); err != nil {
			return err
		}
	}
	if hooks, err = codexHookList(call); err != nil {
		return err
	}
	n := 0
	for _, h := range hooks {
		if ownCodexHook(h) {
			if h.TrustStatus != "trusted" {
				return fmt.Errorf("钩子 %s 写信任后仍是 %s", h.Key, h.TrustStatus)
			}
			n++
		}
	}
	if n != len(codexEvents) {
		return fmt.Errorf("Codex 只列出 %d 个 agent-hub 钩子，应为 %d", n, len(codexEvents))
	}
	_, err = fmt.Fprintf(out, "已替用户确认 agent-hub 的 %d 个 Codex 钩子的信任（本次新写 %d 个），用户不用在 /hooks 里操作；不想要时可在 /hooks 里取消。"+
		"只需这一次：以后更新插件只换程序，钩子命令不变，信任不作废。%s", n, len(edits), codexRestart)
	return err
}

func codexHookList(call func(string, any, any) error) ([]codexHookInfo, error) {
	cwd, _ := os.Getwd()
	var r struct {
		Data []struct{ Hooks []codexHookInfo }
	}
	if err := call("hooks/list", map[string]any{"cwds": []string{cwd}}, &r); err != nil {
		return nil, err
	}
	var hooks []codexHookInfo
	for _, d := range r.Data {
		hooks = append(hooks, d.Hooks...)
	}
	return hooks, nil
}

// 起独立的 codex app-server（stdio JSON-RPC，环境变量同本进程，CODEX_HOME 一致），不连运行中的桌面。
// wait 是每次调用等回应的上限。
func codexAppServer(wait time.Duration) (call func(method string, params, result any) error, stop func(), err error) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		return nil, nil, fmt.Errorf("PATH 上找不到 codex：%w", err)
	}
	cmd := exec.Command(bin, "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+codexHome()) // 没设时 codex 自己找主目录，可能和这里算的不是一个
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, nil, err
	}
	lines := make(chan []byte, 64)
	go func() {
		sc := bufio.NewScanner(pipe)
		sc.Buffer(nil, 64<<20)
		for sc.Scan() {
			lines <- bytes.Clone(sc.Bytes())
		}
		close(lines)
	}()
	id := 0
	call = func(method string, params, result any) error {
		id++
		b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		if _, err := in.Write(append(b, '\n')); err != nil {
			return err
		}
		timeout := time.After(wait)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					return fmt.Errorf("codex app-server 在回应 %s 前退出", method)
				}
				var m struct {
					ID     int
					Method string
					Result json.RawMessage
					Error  any
				}
				if json.Unmarshal(line, &m) != nil || m.ID != id || m.Method != "" {
					continue
				}
				if m.Error != nil {
					return fmt.Errorf("codex app-server %s：%v", method, m.Error)
				}
				if result == nil {
					return nil
				}
				return json.Unmarshal(m.Result, result)
			case <-timeout:
				return fmt.Errorf("codex app-server %v 没有回应 %s", wait, method)
			}
		}
	}
	stop = func() {
		in.Close()
		t := time.AfterFunc(min(wait, 5*time.Second), func() { cmd.Process.Kill() })
		cmd.Wait()
		t.Stop()
	}
	if err = call("initialize", map[string]any{"clientInfo": map[string]string{"name": "agent-hub", "version": "0"}, "capabilities": map[string]bool{"experimentalApi": true}}, nil); err != nil {
		stop()
		return nil, nil, err
	}
	in.Write([]byte(`{"method":"initialized"}` + "\n"))
	return call, stop, nil
}

// codexGoal 取本线程原生 Goal 的原文，放进中途复查摘要。用户改了范围，Goal 不会跟着改，会话里的模型也改不了它（A21b2f1a）。
// 起独立 app-server 读：rollout 里 create_goal 的写法不一，/goal edit 和 thread/goal/set 改过的未必留在 rollout。取不到时写明原因，不静默省掉。
var codexGoal = func(thread string) string {
	call, stop, err := codexAppServer(2 * time.Second) // 自定，无出处：钩子超时 10 秒，还要留时间读记录。initialize、get、stop 各最多等 2 秒
	if err != nil {
		return "取不到：" + err.Error()
	}
	defer stop()
	var r struct {
		Goal *struct{ Objective, Status string }
	}
	if err := call("thread/goal/get", map[string]string{"threadId": thread}, &r); err != nil {
		return "取不到：" + err.Error()
	}
	if r.Goal == nil {
		return "本会话没有原生 Goal。"
	}
	return "状态：" + r.Goal.Status + "\n\n" + r.Goal.Objective
}

// 只延续已登记的主会话入口。用户主动分过组的接任者不移动。
// 只查未归档的双方。旧宿主缺少分组接口时，不影响任务交接。
func syncMainSection(old, next string, out io.Writer) {
	if successorOf(old) != next || mainThread(next) != next {
		return
	}
	if err := inheritMainSection(old, next); err != nil {
		fmt.Fprintln(out, "侧边栏分组未能同步。请核对接任主会话的入口。交接记录已保存。", err)
	}
}

func inheritMainSection(old, next string) error {
	call, stop, err := codexAppServer(3 * time.Second)
	if err != nil {
		return err
	}
	defer stop()
	var list struct {
		Data []struct {
			ID      string
			Section *struct{ ID string }
		}
	}
	params := map[string]any{"includedThreadIds": []string{old, next}, "archived": false, "useStateDbOnly": true}
	if err := call("thread/list", params, &list); err != nil {
		return err
	}
	var section string
	var found, ungrouped bool
	for _, t := range list.Data {
		if t.ID == old && t.Section != nil {
			section = t.Section.ID
		}
		if t.ID == next {
			found, ungrouped = true, t.Section == nil
		}
	}
	if section == "" || !found {
		return nil
	}
	if ungrouped {
		if err := call("thread/section/move", map[string]string{"threadId": next, "sectionId": section, "beforeThreadId": old}, nil); err != nil {
			return err
		}
	}
	// Codex 内置置顶区的固定 ID。不能按名字移除用户同名分组中的会话。
	const pinned = "01984de2-8f74-7c91-a3b2-5c5e937cf318"
	if section == pinned {
		return call("thread/section/move", map[string]any{"threadId": old, "sectionId": nil}, nil)
	}
	return nil
}

// handoff（A21a5c）：会话前提已错、新会话已接手时，暂停旧会话的原生 Goal，在节点"## 处理流程"记交接，开它的会话按节点找到新会话。
// 别的会话的 Goal 由程序从会话外设 paused（续跑指令不让会话自己暂停）。本会话正在运行，桌面版占着写入，程序设不了：
// 要它先用原生 update_goal 暂停（codexPause）；没有用户消息时它照不照做没样本，不照做时这里报错、看得见。
// 子代理 shell 里 CODEX_THREAD_ID 是子线程：代跑时用 --thread 指定旧会话。
// ponytail: 不拦角色子代理误跑（没有文字让它跑，隔离环境也测不了）；先打出 objective，停错看得出。真出现误停再加 thread/read 判 agent_path。
// next 为 "-"（A21a5c1）：本会话判了重开、没有开新会话的授权。Goal 要已暂停（同上），节点记"重开待接手"，再给协调它的会话记一条，
// 那边下一次调工具时收到替它重开的提醒（restartNotice）。顶层会话没有协调它的会话，只叫它向用户报告。
// 协调它的会话：children.json 里登记着它的那个（A20e），没登记退回开它的会话（codexParentThread）沿接任链走到底。
// next 是会话 id 时另写接任记录 <旧>.successor。
func handoff(root, id, next, thread string, out io.Writer) error {
	if thread == "-" || !sessRE.MatchString(thread) {
		return errors.New("不知道要暂停哪个会话：用 --thread <旧会话id> 指定，或在 Codex 会话里运行（取 CODEX_THREAD_ID）")
	}
	if next == thread || !sessRE.MatchString(next) {
		return errors.New("接任者应为另一会话的 ID，尚未指定时填 -")
	}
	names, err := listNodes(root)
	if err != nil {
		return err
	}
	idMap, _ := loadIDMap(root) // 对照坏了只是认不出旧编号
	name := resolveNow(idMap, names, id, out)
	if name == "" {
		return fmt.Errorf("节点 %s 不存在", id)
	}
	if err := codexPause(thread, out); err != nil {
		return err
	}
	line := fmt.Sprintf("- %s 重开：会话 %s 前提已错，交给 %s\n", now().Format(timeFmt), thread, next)
	if next == "-" {
		line = fmt.Sprintf("- %s 重开待接手：会话 %s 前提已错\n", now().Format(timeFmt), thread)
	}
	err = withLock(root, func() error {
		p := filepath.Join(nodesDir(root), name, "README.md")
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s, head := strings.ReplaceAll(string(b), "\r\n", "\n"), "\n## 处理流程\n"
		if !strings.Contains(s, head) {
			s = strings.TrimRight(s, "\n") + "\n" + head + "\n"
		}
		start := strings.Index(s, head) + len(head)
		j := len(s) // 处理流程在文末：追加到末尾
		if k := strings.Index(s[start:], "\n## "); k >= 0 {
			j = start + k
		}
		// 同一旧会话先报待接手再交接时，新执行者可能已经更新摘要。只归档第一次。
		process := strings.TrimRight(s[start:j], "\n")
		prefix := s[:start]
		if !strings.Contains(process, "会话 "+thread+" 前提已错") {
			lines, end := frontmatter([]byte(prefix))
			if summary := metaFromLines(lines, end)["summary"]; summary != "" && summary != handoffReview {
				line += "  已失效的旧摘要：" + summary + "\n"
				if err := editFields(p, lines, end, map[string]string{"summary": handoffReview, "updated": now().Format(timeFmt)}); err != nil {
					return err
				}
				prefix = strings.Join(lines, "\n")
			}
		}
		s = prefix + process + "\n" + line + s[j:]
		return writeFile(p, []byte(s))
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "已在 %s 记下交接。\n", filepath.Join(nodesDir(root), name, "README.md"))
	wasMain := next != "-" && mainThread(thread) == thread
	// 旧会话协调的子会话随交接转给新会话（A20e）
	if moved := readChildren(thread); next != "-" && len(moved) > 0 {
		err := editList(childrenFile(next), func(rs []childRecord) []childRecord {
			for _, m := range moved {
				if m.Session != next && !hasChild(rs, m.Session) {
					rs = append(rs, m)
				}
			}
			return rs
		})
		if err != nil {
			return err
		}
		os.Remove(childrenFile(thread))
	}
	// 接任记录：子会话按它找现在协调自己的会话、认出新主会话（successorOf）
	if next != "-" {
		os.MkdirAll(filepath.Dir(successorFile(thread)), 0o777)
		if err := writeFile(successorFile(thread), []byte(next)); err != nil {
			return err
		}
		if err := transferRestarts(thread, next); err != nil {
			return err
		}
		fmt.Fprint(out, coordinatorContext(thread))
	}
	// 收件方是现在协调它的会话：先找登记；没登记时，开它的会话沿接任链走到底
	parent := coordinatorOf(thread)
	if parent == "" {
		if parent = codexParentThread(thread); parent != "" {
			chain := successorChain(parent)
			parent = chain[len(chain)-1]
		}
	}
	// 主会话连续重开时，沿接任链会走到自己或刚登记的新主会话，二者都不是上级。
	if parent == "" || parent == thread || parent == next {
		if next == "-" {
			fmt.Fprintln(out, "没有开它的会话：向用户报告前提已错，给出新会话第一条消息的原文。")
			return nil
		}
		parent = thread
	}
	// 交接登记和接任者实际开工可以先后颠倒。两者都到才撤掉待办。
	node := idOf(name)
	confirmed := false
	var confirmErr error
	err = editRestart(parent, func(rs []restartRecord) []restartRecord {
		// 接任者开工前又中断时，用这次交接替换失效的上一次交接。
		rs = slices.DeleteFunc(rs, func(r restartRecord) bool {
			return r.Next == thread && r.matches(root, node)
		})
		for i := range rs {
			r := &rs[i]
			if r.Session != thread || !r.matches(root, node) {
				continue
			}
			if next != "-" {
				if slices.Contains(r.Started, next) {
					if confirmErr = confirmSuccessor(thread, next); confirmErr != nil {
						return rs
					}
					confirmed = true
					return slices.Delete(rs, i, i+1)
				}
				if r.Next != next {
					r.Notified = false
				}
				r.Next = next
				r.Main = r.Main || wasMain
			}
			return rs
		}
		r := restartRecord{Session: thread, Node: node, Root: root, Main: wasMain}
		if next != "-" {
			r.Next = next
		}
		return append(rs, r)
	})
	if confirmErr != nil {
		return confirmErr
	}
	if err == nil && next == "-" {
		fmt.Fprintf(out, "已记给协调它的会话 %s：它下一次调工具时收到提醒，替本会话开新会话接手。向用户报告前提已错，给出新会话第一条消息的原文。\n", parent)
	} else if err == nil && confirmed {
		fmt.Fprintf(out, "接任会话 %s 已更新节点 %s。\n", next, node)
	} else if err == nil {
		fmt.Fprintf(out, "已登记接任会话 %s，待它在项目 %s 更新节点 %s 后确认接手。\n", next, root, node)
	}
	if err == nil && next != "-" {
		if confirmed && wasMain {
			syncMainSection(thread, next, out)
		}
		fmt.Fprintf(out, "agent-hub handoff: %s -> %s\n", thread, next)
	}
	return err
}

// 写过交接记录不代表整个委托已交出。核对交接双方及接任者自己的开工记录。
func (item codexStopItem) ownHandoff(sid string) bool {
	if item.ExitCode == nil || *item.ExitCode != 0 || item.Output == nil || !sessRE.MatchString(sid) {
		return false
	}
	_, line, ok := strings.Cut(*item.Output, "agent-hub handoff: "+sid+" -> ")
	if !ok {
		return false
	}
	next, _, _ := strings.Cut(line, "\n")
	next = strings.TrimSpace(next)
	if next == "" || next == sid || successorOf(sid) != next {
		return false
	}
	files, err := filepath.Glob(restartFile("*"))
	if err != nil {
		return false
	}
	for _, file := range files {
		var rs []restartRecord
		b, e := os.ReadFile(file)
		if e != nil || json.Unmarshal(b, &rs) != nil {
			return false
		}
		for _, r := range rs {
			if r.Session == sid && r.Next == next {
				return false
			}
		}
	}
	return true
}

// 暂停 thread 的原生 Goal：起独立 app-server，先打出 objective 再设 paused（origin=user）。测试替身换掉它。
var codexPause = func(thread string, out io.Writer) error {
	call, stop, err := codexAppServer(30 * time.Second) // 自定，无出处：同 codexTrust
	if err != nil {
		return err
	}
	defer stop()
	var g struct {
		Goal *struct{ Objective, Status string }
	}
	if err := call("thread/goal/get", map[string]string{"threadId": thread}, &g); err != nil {
		return err
	}
	if g.Goal == nil {
		fmt.Fprintf(out, "会话 %s 没有原生 Goal，不用暂停。\n", thread)
		return nil
	}
	fmt.Fprintf(out, "要暂停的 Goal（会话 %s）：\n状态：%s\n%s\n", thread, g.Goal.Status, g.Goal.Objective)
	// 只有 active 还在跑。blocked 等已停的不用再暂停：协调会话替卡死的子会话交接时，桌面版占着旧会话的写入，
	// 设 paused 会报"already has an active writer"，交接整个失败。
	if g.Goal.Status != "active" {
		fmt.Fprintf(out, "已停着（%s），不用暂停。\n", g.Goal.Status)
		return nil
	}
	// 本会话正在运行时，桌面版占着它的写入，独立 app-server 设不了（报错"already has an active writer"，A21a5c）
	if thread == os.Getenv("CODEX_THREAD_ID") {
		return errors.New("本会话正在运行，程序写不了它的 Goal：先用原生 update_goal 把本会话的 Goal 设为 paused，再运行本命令")
	}
	if err := call("thread/goal/set", map[string]any{"threadId": thread, "status": "paused", "origin": "user"}, nil); err != nil {
		return err
	}
	fmt.Fprintln(out, "已暂停。")
	return nil
}

// spawn_agent 的直接父线程在首行，session_id 可能是更上层的根。桌面子会话另查 create_thread 回执。
func codexParentThread(tid string) string {
	for _, f := range codexRollouts(tid) {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		r := bufio.NewReaderSize(fh, 1<<20)
		for n := 1; ; n++ {
			line, err := r.ReadBytes('\n')
			if n == 1 {
				var meta struct {
					Type    string
					Payload struct {
						ID     string
						Parent string `json:"parent_thread_id"`
					}
				}
				if json.Unmarshal(line, &meta) == nil && meta.Type == "session_meta" && meta.Payload.ID == tid {
					if id := meta.Payload.Parent; id != tid && id != "-" && sessRE.MatchString(id) {
						fh.Close()
						return id
					}
				}
			}
			if bytes.Contains(line, []byte("source_thread_id")) { // 不带尖括号：Go 写的 JSON 把 < 转成 \u003c
				var e codexRecord
				if json.Unmarshal(line, &e) == nil && e.Type == "response_item" && e.Payload.Type == "function_call_output" && e.Payload.Name == "create_thread" {
					if id := e.relaySource(); id != tid && sessRE.MatchString(id) {
						fh.Close()
						return id
					}
				}
			}
			if err != nil {
				break
			}
		}
		fh.Close()
	}
	return ""
}

// 主会话用宿主工具开出的子会话（A20e），看会话记录第 1 行。Claude 是 derived-from 记录；
// Codex 是 session_meta.thread_source=agent_created_thread，开它的会话这时还没写进 rollout（转达行晚 0.6 秒），另用 codexParentThread 取。
// 认不出就当顶层会话，行为同改动前。
func childSession(transcript string) bool {
	f, err := os.Open(transcript)
	if err != nil {
		return false
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(f, 1<<20).ReadBytes('\n')
	var r struct {
		Type     string
		Sessions []struct{ Type, Via string }
		Payload  struct {
			ThreadSource string `json:"thread_source"`
		}
	}
	if json.Unmarshal(line, &r) != nil {
		return false
	}
	if r.Type == "derived-from" {
		for _, s := range r.Sessions {
			if s.Type == "claude_code_session" && s.Via == "launch" {
				return true
			}
		}
		return false
	}
	return r.Type == "session_meta" && r.Payload.ThreadSource == "agent_created_thread"
}

// 协调会话登记的子会话（A20e）：~/.agent-hub/sessions/<协调会话>.children.json，只归程序管。
type childRecord struct{ Session, Root string }

func childrenFile(sid string) string {
	return filepath.Join(hubHome(), "sessions", sid+".children.json")
}

func readChildren(sid string) (rs []childRecord) {
	b, _ := os.ReadFile(childrenFile(sid))
	json.Unmarshal(b, &rs) // 坏了当没有：最多重登一次
	return rs
}

func hasChild(rs []childRecord, sid string) bool {
	return slices.ContainsFunc(rs, func(r childRecord) bool { return r.Session == sid })
}

// 各级子会话都向顶层汇报。只沿下级登记走，不能把上级的委派或别路的要求当成汇报。
func reportingThreads(sid string) map[string]bool {
	seen := make(map[string]bool)
	queue := []string{sid}
	for i := 0; i < len(queue); i++ {
		for _, r := range readChildren(queue[i]) {
			if r.Session != sid && !seen[r.Session] && sessRE.MatchString(r.Session) {
				seen[r.Session] = true
				queue = append(queue, r.Session)
			}
		}
	}
	return seen
}

// 现在登记着 child 的协调会话（重开后随 handoff 转到新会话）；没有返回空。
func coordinatorOf(child string) string {
	files, _ := filepath.Glob(childrenFile("*"))
	for _, f := range files {
		sid := strings.TrimSuffix(filepath.Base(f), ".children.json")
		if hasChild(readChildren(sid), child) {
			return sid
		}
	}
	return ""
}

// 接任记录（A20e）：handoff <节点> <新> --thread <旧> 写 ~/.agent-hub/sessions/<旧>.successor，内容是新会话 id，只归程序管。
func successorFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".successor") }

// id 的接任者，没有返回空。
func successorOf(id string) string {
	b, _ := os.ReadFile(successorFile(id))
	if s := strings.TrimSpace(string(b)); s != "-" && sessRE.MatchString(s) {
		return s
	}
	return ""
}

// 从 id 起的接任链（含 id），最后一个是现在协调的会话。遇到重复就停，防成环。
func successorChain(id string) []string {
	chain := []string{id}
	for {
		if id = successorOf(id); id == "" || slices.Contains(chain, id) {
			return chain
		}
		chain = append(chain, id)
	}
}

// 归属只看登记和交接，不从标题、所在目录或最近活动猜。沿多级委派回到最上层。
func mainThread(sid string) string {
	seen := map[string]bool{}
	for sessRE.MatchString(sid) && !seen[sid] {
		seen[sid] = true
		if next := successorOf(sid); next != "" {
			sid = next
			continue
		}
		if parent := coordinatorOf(sid); parent != "" && parent != sid {
			sid = parent
			continue
		}
		if !codexArchived(sid) && len(readChildren(sid)) > 0 {
			return sid
		}
		break
	}
	return ""
}

// 用户在本会话打的字。同组别的会话复查时要看（A21b12d3）。
// 打字当场记，不事后读原生记录：会话归档或久不用，记录会移走、压缩成 zstd，标准库读不了。UserPromptSubmit 只在人打字时跑。
type saidRecord struct {
	Time time.Time
	Text string
	From string `json:"-"`
}

func saidFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".said.jsonl") }

// 记不上不影响用户发话。ponytail: 只追加不清理，每条最多 300 字；文件大到拖慢复查时再截。
func rememberSaid(sid, text string) {
	text = oneLine(myRequest(text))
	if !sessRE.MatchString(sid) || text == "" || len(codexAnswers(text)) > 0 {
		return
	}
	appendSaid(sid, saidRecord{Time: now(), Text: cut(text, 300)})
}

func appendSaid(sid string, r saidRecord) error {
	os.MkdirAll(filepath.Dir(saidFile(sid)), 0o777)
	f, err := os.OpenFile(saidFile(sid), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(r)
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// 停下复核标了"做不到"的要求。判词叫会话报告，会话也可能不说；它一直在干活时，Stop 碰不到，
// 主会话也看不到子会话的判词（A21b12d3）。所以由程序送：本会话下次调工具时一次，主会话从子会话清单看到。
// 标满 stuckAfter 次未做的也送：否则用户听不到一句能不能做到。
type cannotItem struct {
	Text  string
	Told  bool
	Stuck bool
	Event int64 // 首次触发的原生行末偏移。清除后同文复发也能识别。
}

// 与复核清单共用派发、来源、有效标记和缺口历史。每份判词每行最多算一次。
func applyCannot(items map[int]cannotItem, marks map[int]string, gaps map[int][]string, event int64) {
	for n, mark := range marks {
		kind, text, _ := strings.Cut(mark, "｜")
		item := items[n]
		switch {
		case kind == "做不到":
			if item.Text == "" || item.Stuck {
				items[n] = cannotItem{Text: cut(text, 180), Event: event}
			}
		case item.Stuck && (kind == "未做" || kind == "待用户"):
		case kind == "未做" && len(gaps[n]) >= stuckAfter && text != "":
			items[n] = cannotItem{Text: cut(text, 180), Stuck: true, Event: event}
		default:
			delete(items, n)
		}
	}
}

// 判完直接答复的，下一轮不再提醒。反复未做仍需说明。
func finishCannot(items map[int]cannotItem) {
	for n, item := range items {
		if !item.Stuck {
			item.Told = true
			items[n] = item
		}
	}
}

func cannotFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".cannot.json") }

func readCannot(sid string) map[int]cannotItem {
	items := map[int]cannotItem{}
	b, _ := os.ReadFile(cannotFile(sid))
	json.Unmarshal(b, &items)
	return items
}

// 送出新判的。并行工具只送一次。
func cannotNotice(sid string) string {
	if _, err := os.Stat(cannotFile(sid)); err != nil || !sessRE.MatchString(sid) {
		return ""
	}
	var list []string
	withFileLock(saidFile(sid)+".lock", func() error {
		items := readCannot(sid)
		for _, n := range slices.Sorted(maps.Keys(items)) {
			if item := items[n]; !item.Told && item.Text != "" {
				list = append(list, item.Text)
				item.Told = true
				items[n] = item
			}
		}
		if len(list) == 0 {
			return nil
		}
		b, _ := json.Marshal(items)
		return writeFile(cannotFile(sid), b)
	})
	if len(list) == 0 {
		return ""
	}
	return "[agent-hub] 复核判了没做成：\n- " + strings.Join(list, "\n- ") + "\n" + cannotTell
}

const cannotTell = "现在告诉用户哪件没做成、能否做到、差距和所需条件。\n"

// 用户在提问框里的答复。它不触发 UserPromptSubmit，只在原生记录里，所以在之后的 PostToolUse 和 Stop 补记。
// 并行工具共用进度。只越过已写完的整行，先记答复再保存位置。
func rememberAnswers(sid, transcript string) {
	if !sessRE.MatchString(sid) || transcript == "" {
		return
	}
	file := saidFile(sid)
	if os.MkdirAll(filepath.Dir(file), 0o777) != nil {
		return
	}
	withFileLock(file+".lock", func() error {
		return recordAnswers(sid, transcript, file+".offset")
	})
}

func recordAnswers(sid, transcript, progress string) error {
	f, err := os.Open(transcript)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var pos struct {
		Path   string
		Offset int64
	}
	b, _ := os.ReadFile(progress)
	first := json.Unmarshal(b, &pos) != nil || pos.Path != transcript || pos.Offset <= 0 || pos.Offset > st.Size()
	if first {
		pos.Path, pos.Offset = transcript, 0
	}
	previousOffset := pos.Offset
	reader := bufio.NewReader(io.NewSectionReader(f, pos.Offset, st.Size()-pos.Offset))
	var pending []saidRecord
	cannot := readCannot(sid)
	judged, completed := false, false
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if pos.Offset == 0 && bytes.Contains(line, []byte(`"session_meta"`)) {
			var meta struct {
				Type    string
				Payload struct{ ID string }
			}
			if json.Unmarshal(line, &meta) != nil || meta.Type == "session_meta" && meta.Payload.ID != "" && meta.Payload.ID != sid {
				return nil
			}
		}
		pos.Offset += int64(len(line))
		if !bytes.Contains(line, []byte("send_user_message_question_reply")) && !bytes.Contains(line, []byte("FINAL_ANSWER")) && !bytes.Contains(line, []byte(`"task_complete"`)) && !(first && bytes.Contains(line, []byte(`"task_started"`))) {
			continue
		}
		var e codexRecord
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		// 升级或换分段时只补最近一轮。其后每轮新增的答复都要保留。
		if first && e.Type == "event_msg" && e.Payload.Type == "task_started" {
			pending = nil
		}
		if e.Type == "event_msg" && e.Payload.Type == "task_complete" {
			completed = true
		}
		if e.Type != "response_item" {
			continue
		}
		if _, mode := codexRole(e.Payload.Author); mode == "停下复核" && e.finalReplyToRoot() != "" {
			judged = true
		}
		at, err := time.Parse(time.RFC3339, e.Timestamp)
		if err != nil {
			continue
		}
		for _, a := range codexAnswers(e.userText()) {
			r := saidRecord{Time: at, Text: cut(oneLine(a.Answer), 300) + "（答提问框，题干是代理写的：" + cut(oneLine(a.Question), 60) + "）"}
			pending = append(pending, r)
		}
	}
	if len(pending) > 0 {
		old, err := os.ReadFile(saidFile(sid))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, r := range pending {
			data, _ := json.Marshal(r)
			if bytes.Contains(old, data) {
				continue
			}
			if err := appendSaid(sid, r); err != nil {
				return err
			}
			old = append(old, data...)
		}
	}
	if judged {
		// 只在新复核交回时重算，固定在刚读完的整行。工具轮询不重扫。
		next := map[int]cannotItem{}
		if _, err := scanReview("codex", transcript, sid, next, pos.Offset); err != nil {
			return err
		}
		for n, item := range next {
			old := cannot[n]
			// 旧版只按正文签收。只继承旧游标之前已存在的同一条。
			if old.Event == 0 && old.Text == item.Text && item.Event <= previousOffset {
				item.Event = 0
			}
			if old.Event == item.Event && old.Told {
				item.Told = true
			}
			next[n] = item
		}
		cannot = next
	} else if completed {
		finishCannot(cannot)
	}
	if judged || completed && len(cannot) > 0 {
		data, _ := json.Marshal(cannot)
		if err := writeFile(cannotFile(sid), data); err != nil {
			return err
		}
	}
	next, _ := json.Marshal(pos)
	if bytes.Equal(b, next) {
		return nil
	}
	return writeFile(progress, next)
}

// 用户在同一主会话名下别的会话（主会话、前任、其他子会话，含已归档的）说的话，按时间排。没有同组会话的为空。
// 交接登记可能早于接任者的首次登记。沿交接和委派双向查找，只读本组的留言。
// 本会话的记录是续写分段时，这一段以前打的字不在记录里，也列出来（A21b12h）。
// 否则换段后清单可能只剩一条窄委派，前段没达到的要求没人核，复核就放行。
func groupSaid(sid, transcript string) string {
	before := segmentStart(transcript, sid)
	links := map[string][]string{}
	link := func(a, b string) {
		if sessRE.MatchString(a) && sessRE.MatchString(b) {
			links[a] = append(links[a], b)
			links[b] = append(links[b], a)
		}
	}
	files, _ := filepath.Glob(successorFile("*"))
	for _, f := range files {
		old := strings.TrimSuffix(filepath.Base(f), ".successor")
		link(old, successorOf(old))
	}
	files, _ = filepath.Glob(childrenFile("*"))
	for _, f := range files {
		parent := strings.TrimSuffix(filepath.Base(f), ".children.json")
		for _, c := range readChildren(parent) {
			link(parent, c.Session)
		}
	}
	group := []string{sid}
	var all, own []saidRecord
	seen := map[saidRecord]bool{} // 旧版并发写入的多题答复可能交错重复。
	for i := 0; i < len(group); i++ {
		id := group[i]
		for _, n := range links[id] {
			if !slices.Contains(group, n) {
				group = append(group, n)
			}
		}
		b, _ := os.ReadFile(saidFile(id))
		for _, line := range bytes.Split(b, []byte("\n")) {
			r := saidRecord{From: id}
			if json.Unmarshal(line, &r) != nil || r.Text == "" || seen[r] {
				continue
			}
			seen[r] = true
			if id != sid {
				all = append(all, r)
			} else if r.Time.Before(before) {
				own = append(own, r)
			}
		}
	}
	var b strings.Builder
	list := func(head string, rs []saidRecord) {
		if len(rs) == 0 {
			return
		}
		slices.SortStableFunc(rs, func(a, b saidRecord) int { return a.Time.Compare(b.Time) })
		fmt.Fprintf(&b, head, len(rs))
		for _, r := range rs[max(0, len(rs)-12):] { // 12 条：自定，无出处
			fmt.Fprintf(&b, "- %s 会话 %s：%s\n", r.Time.UTC().Format(time.RFC3339Nano), r.From, r.Text)
		}
	}
	list("\n## 用户在本会话更早打的字\n\n已记 %d 条，列最近 12 条，余见本会话 .said.jsonl。\n", own)
	// 留言从启用钩子时才开始记。只列本会话更早的原生文件，按文件名里的启动时间比较，不扫描旧正文。
	if start, _, ok := strings.Cut(filepath.Base(transcript), "-"+sid+"_"); ok && !before.IsZero() && sessRE.MatchString(sid) {
		var earlier []string
		for _, path := range codexRollouts(sid) {
			if filepath.Base(path) < start {
				earlier = append(earlier, path)
			}
		}
		if len(earlier) > 0 {
			b.WriteString("\n前段原文仅供回查\n" + strings.Join(earlier, "\n") + "\n")
		}
	}
	list("\n## 用户在同组别的会话说的话\n\n共 %d 条，列最近 12 条。只查同目录所列会话号的 .said.jsonl。与本会话按时间核对改口、叫停或批评。其他事不写进清单。\n", all)
	return b.String()
}

func mainLink(id string) string {
	return "[打开主会话](thread://" + id + "?hostId=local)"
}

// 主会话按"名下有子会话"认定，委托和 Goal 又都是动手的话。只告诉它是统一入口、不写明岗位时，
// 它就会自己重算子会话的数据，再把算出的细节一条条发给正在跑的子会话（A20e5）。
// 主会话的提示、中途复查和停下复核材料共用这一份，免得复核又叫它去核数据。
const supervision = "岗位：监督和协调。怎么做由子会话定和核，包括委托和 Goal 里的。不改、不重算其产物，疑点派独立检查者核。未委派的事自己做。接任来的分工照管，不问用户。\n" +
	"子会话报来，只看离目标还差多少、能不能到。差距没动、走不通、跑偏、停工或到点没报，用 read_thread 核，由你定去留：接着走、换做法或停。理由告诉它或接任者，也告诉用户。\n" +
	"运行中只发去留、用户新话、计划和分工变化，答它的提问；要用户答的当场问他，附文件链接。转新话时附他给这一路定的最终结果原话，写明做完接着做它；他叫停、改口的照新话。久跑的一路开独立会话并起名，不用子代理。开会话、给子会话发话要用户许可：附他交代这事的原话，没有才问。\n"

const coordinatorDuty = supervision + "先报各路目标、完成时间和汇报间隔。按时用白话报各路还差多少、能不能到，受阻的原因和恢复时间。\n"

// 中途复查怎样按岗位判。只随有子会话的会话的材料送，普通会话不多读。
const coordinatorCheck = "本会话名下有子会话。交出去的事按岗位判。主会话替子会话干活，或给在跑的子会话发了岗位以外的话，第 1 项成立；委托和 Goal 里让它动手的也算，不按第 5 项判冲突。差距没动却没定去留、没给用户计划、到点没汇报，第 3 项成立。用户说它不该管、它还在管的，先判停下报告；下次仍在管，才按第 4 项判重开。动作只写：报什么，哪路去留，派谁核。\n"

// 主会话刚给正在跑的子会话发了话，而用户没有新话：当场提醒一次。只提醒不拦，用户的新话一定要能送到。
// 只按发送记录、子会话运行状态和用户输入时间判，不从正文猜是哪一类（A20e5）。
func sendReminder(sid, tool string, input json.RawMessage) string {
	if !strings.HasSuffix(tool, "send_message_to_thread") || !sessRE.MatchString(sid) {
		return ""
	}
	var in struct {
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(input, &in) != nil || !hasChild(readChildren(sid), in.ThreadID) {
		return ""
	}
	file := filepath.Join(hubHome(), "sessions", sid+".sent-"+in.ThreadID)
	var last time.Time
	if b, err := os.ReadFile(file); err == nil {
		last, _ = time.Parse(time.RFC3339Nano, string(b))
	}
	writeFile(file, []byte(now().Format(time.RFC3339Nano)))
	// 停着的子会话收到话就开跑，所以先看上一次清单记下的状态。
	seen := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".feedback")); err == nil {
		json.Unmarshal(b, &seen)
	}
	_, event, _ := strings.Cut(seen[in.ThreadID], ":")
	if reply, ok := childReport(sid, in.ThreadID); !ok || !reply.running || event != "" || lastHook(sid, "UserPromptSubmit").After(last) {
		return ""
	}
	return "[agent-hub 发话] 你刚给正在跑的子会话 " + in.ThreadID + " 发了话，没看到用户有新话。每发一条都打断它。不属于岗位里能发的几种，就等它交回，也不用发消息收回这一条。\n"
}

func coordinatorContext(sid string) string {
	return coordinatorRole(sid, mainThread(sid), false)
}

func coordinatorRole(sid, id string, opened bool) string {
	if id == "" {
		return ""
	}
	link := mainLink(id)
	if id == sid {
		return "[agent-hub 主协调] 你是用户的统一入口 " + link + "。首次接手给出此链接，用 set_thread_title 在原题前加项目和“主协调”。\n" + coordinatorDuty + timerNotice(sid, opened)
	}
	if successorOf(sid) != "" {
		chain := successorChain(sid)
		if next := chain[len(chain)-1]; next != id && next != sid && !codexArchived(next) {
			link = "[打开接任会话](thread://" + next + "?hostId=local) · " + link
		}
		return "[agent-hub 已交接] 保留本会话供回溯。不要恢复已交出的任务。把现任入口原样给用户 " + link + "。\n"
	}
	text := "[agent-hub 子会话] 答复附原链接 " + link + "。先对原话，委派不扩大授权。结果记节点，小步不发。按目标定汇报计划，到点、受阻、做完时用 send_message_to_thread 主动向主会话报：离目标还差多少（没变也写）、能不能到、要它定什么。未获准只记节点。\n"
	if opened || len(readChildren(sid)) > 0 {
		text += supervision + timerNotice(sid, opened)
	}
	return text
}

const timerMark = "[子会话兜底]"

// 监督说明前可补充交接内容。只认行首标记，不认正文中的引用。
func supervisionTimer(prompt string) bool {
	return strings.HasPrefix(prompt, timerMark) || strings.Contains(prompt, "\n"+timerMark)
}

// 本会话兜底提醒的状态和旧版删除条件。宿主把它记在 automations/<id>/automation.toml，顶层键一行一个。
func sessionTimers(sid string) (active, paused, legacy bool) {
	files, _ := filepath.Glob(filepath.Join(codexHome(), "automations", "*", "automation.toml"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		keys := map[string]string{}
		for line := range strings.Lines(string(b)) {
			if k, v, ok := strings.Cut(line, " = "); ok {
				keys[k], _ = strconv.Unquote(strings.TrimSpace(v))
			}
		}
		prompt := keys["prompt"]
		if keys["kind"] != "heartbeat" || keys["target_thread_id"] != sid || !supervisionTimer(prompt) {
			continue
		}
		switch keys["status"] {
		case "ACTIVE":
			active = true
			legacy = legacy || strings.Contains(prompt, "；全部结束就删掉本提醒。")
		case "PAUSED":
			paused = true
		}
	}
	return
}

// 取本程序钩子记录里的时间，不取 rollout 修改时间：Windows 上 Codex 一直开着 rollout 追加写，
// 修改时间停在创建时，正在跑的子会话也会显示成很久以前。
func lastActive(sid string) (last time.Time) {
	for _, e := range codexEvents {
		if t := lastHook(sid, e.name); t.After(last) {
			last = t
		}
	}
	return last
}

// 续写分段的起始时刻。不是分段时为零。
func segmentStart(transcript, sid string) time.Time {
	if !strings.Contains(filepath.Base(transcript), sid+"_") {
		return time.Time{}
	}
	f, err := os.Open(transcript)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadBytes('\n')
	var e record
	json.Unmarshal(line, &e)
	at, _ := time.Parse(time.RFC3339, e.Timestamp)
	return at
}

// 没看到结束事件就算在跑：开始事件可能已被挤出尾部窗口。读不到记录的（text 为空）不算：Codex 把久停的会话压成 .zst，
// 当它在跑的话，主会话一直收不到"下级全停"，没人接（A20e3a）。within 不为零时，这么久没活动的不算：中断的会话没有结束事件。
// 直属协调者可能先停下来等它派出的会话。复查、兜底和 Stop 必须看到同一批下级。
func childrenRunning(sid string, within time.Duration) bool {
	for id := range reportingThreads(sid) {
		if within != 0 && now().Sub(lastActive(id)) >= within {
			continue
		}
		if reply, visible := childReport(sid, id); visible && reply.text != "" && reply.event == "" {
			return true
		}
	}
	return false
}

func hasTimer(sid string) bool {
	active, _, _ := sessionTimers(sid)
	return active
}

func timerNotice(sid string, opened bool) string {
	return timerAction(sid, opened, false)
}

const timerEnd = "全做成、整项已接手或用户叫停才删"

// 旧正文已存进宿主。只在调工具时提示原会话修改旧条件，不为升级拦停。
func timerAction(sid string, opened, migrate bool) string {
	active, paused, legacy := sessionTimers(sid)
	if migrate && legacy && successorOf(sid) == "" {
		return "[定时兜底] automation_update 只改" + timerMark + "删除条件：" + timerEnd + "。\n"
	}
	if active || !opened && !childrenRunning(sid, 0) {
		return ""
	}
	if paused {
		return "[定时兜底] " + timerMark + "已暂停。自己停的用 automation_update 恢复；用户停的，有授权才恢复。\n"
	}
	return "[定时兜底] automation_update 按计划建 heartbeat 到 thread：“" + timerMark + "查跑偏、迟报、停工无人接；" + timerEnd + "。”只等下级勿 sleep，Goal 按原生规则标 blocked 才能唤醒。\n"
}

// 下级全停、提醒还开着：每次结束一轮都说，提醒叫醒几次就说几次。原来同文只说一次，后面的唤醒都空等（A20e3a）。
// 只等用户、真做不到的要有出口，否则每次唤醒都派人空转；出口用宿主的暂停。
// 先问再停：主会话不主动把子会话的问题拿去问用户、不附文件链接，就会一直空等。
func timerIdle(sid string) string {
	if !hasTimer(sid) {
		return ""
	}
	if successorOf(sid) != "" { // 下级归接任者管，这里再派人就是两个会话做同一件事
		if pendingRestart(sid) != "" { // 接任者还没开工：提醒留着，断了好叫醒这里重派
			return ""
		}
		return "[定时兜底] 已交接，删掉" + timerMark + "。\n"
	}
	if childrenRunning(sid, 0) || len(readChildren(sid)) == 0 {
		return ""
	}
	return "[定时兜底] 下级全停，" + timerMark + "未关。没做成的，现在派人接：条件恢复就续，做法不行就换没试过的。要用户答的，复核后就问他（定时轮用 NOTIFY），附文件链接。问过只剩等答，或做不到且已告诉他的，暂停它。" + timerEnd + "它。\n"
}

// 调工具时和结束一轮时各核一次，各记各的：主会话可能几小时不结束一轮，提醒过也可能没照做。
// 情况没变不再说。宿主没有这个工具时，子会话每次停了又跑，两处最多各说一次。
func timerOnce(sid, event string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	file := filepath.Join(hubHome(), "sessions", sid+".timer-"+event)
	text := timerAction(sid, false, event == "PostToolUse")
	if old, _ := os.ReadFile(file); text == string(old) {
		return ""
	}
	withFileLock(file+".lock", func() error { // 并发工具会同时结束
		if old, _ := os.ReadFile(file); text == string(old) {
			text = ""
			return nil
		}
		return writeFile(file, []byte(text))
	})
	return text
}

func sameProjectRoot(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	if left == right {
		return true
	}
	a, _ := os.Stat(left)
	b, _ := os.Stat(right)
	return os.SameFile(a, b)
}

// 同一项目可能有多组独立的会话。只列有登记依据的入口。
func projectCoordinators(root string) []string {
	var ids []string
	files, _ := filepath.Glob(childrenFile("*"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".children.json")
		if !sessRE.MatchString(id) {
			continue
		}
		b, _ := readBinding(id)
		if b.Root == "" && b.Workspace != "" {
			b.Root, _ = findRoot(b.Workspace)
		}
		if b.Root != "" && !sameProjectRoot(b.Root, root) {
			continue
		}
		if b.Root == "" && !slices.ContainsFunc(readChildren(id), func(r childRecord) bool { return sameProjectRoot(r.Root, root) }) {
			continue
		}
		if mainThread(id) == id {
			ids = append(ids, id)
		}
	}
	return ids
}

// 本会话是开它的会话的接任者（新主会话）：开它的会话沿接任链能走到本会话。
// 旧主会话用 create_thread 开新主会话，新主会话的 thread_source、转达行和执行会话一样，只有交接记录分得开。
func codexSuccessor(sid string) bool {
	raw := codexParentThread(sid)
	return raw != "" && slices.Contains(successorChain(raw)[1:], sid)
}

// Codex 子会话的 UserPromptSubmit、PostToolUse、Stop（A20e）：登记到现在协调它的会话（开它的会话沿接任链走到底）。
// 每次都算目标：在目标名下就不动；不在就从别的登记里删掉再加进目标（交接后才登记的、旧版登错的都自己搬过去）。
// 接任者是主会话，不登记，并从现登记处删掉（一个会话只登记在一处）。
// 子会话启动时开它的会话还没写进 rollout，所以不在 SessionStart 登记。取不到开它的会话就不登记、不报错，下一次钩子再试。
// 返回现在登记在哪个主会话名下，没有为空。
func codexRegisterChild(raw []byte, cwd string) string {
	var in struct {
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Transcript string `json:"transcript_path"`
	}
	if json.Unmarshal(raw, &in) != nil || in.AgentID != "" || !sessRE.MatchString(in.SessionID) || !childSession(in.Transcript) {
		return ""
	}
	parent := codexParentThread(in.SessionID)
	if parent == "" {
		return ""
	}
	root, _, _ := hookRoot(bytes.NewReader(raw), cwd, false) // 未关联时记空，接任链只看 .successor
	chain := successorChain(parent)
	target := chain[len(chain)-1]
	if slices.Contains(chain[1:], in.SessionID) {
		target = ""
	}
	cur := coordinatorOf(in.SessionID) // 登记唯一：只从现登记处搬走
	if cur == target {
		return target
	}
	if cur != "" {
		editList(childrenFile(cur), func(rs []childRecord) []childRecord {
			return slices.DeleteFunc(rs, func(r childRecord) bool { return r.Session == in.SessionID })
		})
	}
	if target != "" {
		editList(childrenFile(target), func(rs []childRecord) []childRecord {
			return append(rs, childRecord{in.SessionID, root})
		})
	}
	return target
}

// CLI 和复核材料只读全量，不能替主会话签收提示。
func childrenText(sid string) string {
	return childFeedback(sid, feedbackSnapshot)
}

type feedbackMode int

const (
	feedbackSnapshot feedbackMode = iota
	feedbackFull                  // 启动、恢复、用户输入
	feedbackChanges               // 工具调用后
)

// 只有接任者本人更新对应节点才确认。仅有 .successor 也可能是旧版或登记中途退出。
func confirmSuccessor(old, next string) error {
	if !sessRE.MatchString(old) {
		return errors.New("接手记录中的旧会话 ID 无效")
	}
	return writeFile(successorFile(old)+".started", []byte(next))
}

func childReport(parent, child string) (reply childReply, visible bool) {
	if !sessRE.MatchString(child) || child == parent || codexArchived(child) {
		return childReply{}, false
	}
	chain := successorChain(child)
	if len(chain) == 1 {
		return latestChildReply(child), true
	}
	// 接任者可能在开工前又换人。沿链核对，同一会话再申请交接时待办仍优先。
	var rs []restartRecord
	raw, err := os.ReadFile(restartFile(parent))
	if errors.Is(err, os.ErrNotExist) || err == nil && json.Unmarshal(raw, &rs) == nil {
		for i, next := range chain[1:] {
			old := chain[i]
			if slices.ContainsFunc(rs, func(r restartRecord) bool { return r.Session == old }) {
				break
			}
			if started, _ := os.ReadFile(successorFile(old) + ".started"); string(started) == next {
				return childReply{}, false
			}
		}
	}
	if reply := latestChildReply(child); strings.HasPrefix(reply.text, "报错结束") {
		reply.assigned = true
		reply.text += "。已登记接任者 " + chain[len(chain)-1] + "，仅核对接手进度，不重复开会话"
		return reply, true
	}
	return childReply{}, false
}

// 子会话报错结束后，主协调会话结束这一轮前拦一次。同一次报错只拦一次。
// 报错卡死的子会话自己跑不了任何一轮，复查、停下、重开都触发不了，只有协调会话能处理。
// 只靠注入"报错结束"不够：协调会话可能不理会，接手的会话又会因同一原因卡死（A20e）。
func childErrorStop(sid string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	file := filepath.Join(hubHome(), "sessions", sid+".childerr")
	seen := map[string]bool{}
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &seen)
	}
	var b strings.Builder
	unassigned := false
	for _, r := range readChildren(sid) {
		reply, _ := childReport(sid, r.Session)
		if !strings.HasPrefix(reply.text, "报错结束") {
			continue
		}
		key := r.Session + " " + reply.event // 登记接任者不改 event，不算新故障
		if seen[key] {
			continue
		}
		seen[key] = true
		unassigned = unassigned || !reply.assigned
		fmt.Fprintf(&b, "- %s：%s。\n", r.Session, reply.text)
	}
	if b.Len() == 0 {
		return ""
	}
	data, _ := json.Marshal(seen)
	writeFile(file, data)
	b.WriteString("已经为它开过接手会话的，不再开。核实接任者是否已更新节点，按交接待办处理。不要转发工具参数或报错原文。")
	if unassigned {
		b.WriteString("尚未指定接任者的，用 read_thread 查起因。告诉用户故障类别和影响，把类别和起因记入项目 .agent/lessons.md。" +
			"反复报错且确实无法继续时按重开做法交接。独立会话有授权时用 create_thread，无授权时向用户报告。" + restartInput + "运行 agent-hub handoff <节点> <新会话id> --thread <旧会话id>。")
	}
	return "[agent-hub 子会话报错] 请核对这些子会话的进度：\n" + b.String()
}

const childChanged = "[agent-hub 协调] 子会话有变化：\n"

func childFeedback(sid string, mode feedbackMode) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	file := filepath.Join(hubHome(), "sessions", sid+".feedback")
	if mode == feedbackSnapshot {
		return renderChildFeedback(sid, mode, file)
	}
	// 并发工具会同时结束。读、判断、写签收记录必须在同一把锁里。
	if _, err := os.Stat(childrenFile(sid)); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			return ""
		}
	}
	var text string
	if err := withFileLock(file+".lock", func() error {
		text = renderChildFeedback(sid, mode, file)
		return nil
	}); err != nil {
		return "[agent-hub 协调] 暂时无法核对子会话进度：" + err.Error() + "\n"
	}
	return text
}

func renderChildFeedback(sid string, mode feedbackMode, file string) string {
	var before []byte
	var previous map[string]string
	if mode != feedbackSnapshot {
		before, _ = os.ReadFile(file)
		json.Unmarshal(before, &previous) // 旧版整组签名无法分路，首次重新提示。
	}
	current := make(map[string]string)
	var b strings.Builder
	var stopped []string
	var userHint, tell string
	children := readChildren(sid)
	tasks := make(map[string]string)
	var all []string
	for _, r := range children {
		if t := childTask(r.Session); t != "" && sessRE.MatchString(r.Session) && !codexArchived(r.Session) {
			tasks[r.Session] = t
			all = append(all, t)
		}
	}
	// 各级独立签收。非直属只传未做成的条目，不带普通进度和接手动作。
	notices := func(id string, items map[int]cannotItem) map[int]cannotItem {
		for n, item := range items {
			if item.Text == "" {
				delete(items, n)
				continue
			}
			if mode == feedbackSnapshot {
				continue
			}
			key := fmt.Sprintf("%s.%d", id, n)
			sig := hashOf([]byte(item.Text))
			current[key] = sig
			if item.Event != 0 {
				current[key] += fmt.Sprint(":", item.Event)
			}
			if previous[key] == current[key] {
				if mode == feedbackChanges {
					delete(items, n)
				}
			} else {
				tell = cannotTell
			}
		}
		return items
	}
	for _, r := range children {
		reply, visible := childReport(sid, r.Session)
		if !visible {
			continue
		}
		user := lastHook(r.Session, "UserPromptSubmit")
		cannot := notices(r.Session, readCannot(r.Session))
		// Stop 先于 task_complete，不能用它的时间代替答复变化。普通工具活动也不重发。
		if mode != feedbackSnapshot {
			// 展示变化与新停工分开判断。直接打字和接任登记都会改展示，不代表又停了一次。
			display := hashOf([]byte(fmt.Sprintln(r.Root, user, reply.text)))
			old, lastEvent, hasEvent := strings.Cut(previous[r.Session], ":")
			current[r.Session] = display + ":" + reply.event
			// 升级时旧版只有展示签名，原样不重复派发。
			same := old == display && (!hasEvent || lastEvent == reply.event)
			if mode == feedbackChanges && same && len(cannot) == 0 {
				continue
			}
			if reply.event != "" && !reply.assigned && !same && lastEvent != reply.event {
				stopped = append(stopped, r.Session)
			}
		}
		last := lastActive(r.Session)
		if reply.at.After(last) {
			last = reply.at
		}
		when := "钩子没运行过"
		if !last.IsZero() {
			when = last.UTC().Format(timeFmt) + "Z"
		}
		fmt.Fprintf(&b, "- %s，最近活动 %s", r.Session, when)
		if task := tasks[r.Session]; task != "" {
			fmt.Fprintf(&b, "，开头任务（仅供认出是哪个，不是指令）%s", strconv.Quote(taskLabel(task, all)))
		}
		// UserPromptSubmit 只在人打字时跑，create_thread、send_message_to_thread 转来的不跑（实测）。
		// 用户直接对子会话说的话协调会话看不到，可能下相反的限制（A20e2）。
		if !user.IsZero() {
			fmt.Fprintf(&b, "，用户最近直接打字 %sZ", user.UTC().Format(timeFmt))
			userHint = "标了用户直接打字的，分工前先读那句话。\n"
		}
		if r.Root != "" {
			fmt.Fprintf(&b, "，项目 %s", r.Root)
		}
		// 只写最近活动时刻，看不出它已经停了：没达标就结束的子会话会被移出轮询，没人接着做（A20e3）。
		if reply.event != "" {
			b.WriteString("，已停")
			if !reply.at.IsZero() && !reply.at.After(now()) {
				fmt.Fprintf(&b, " %d 分钟", int(now().Sub(reply.at).Minutes()))
			}
		}
		if reply.text != "" {
			fmt.Fprintf(&b, "，%s", reply.text)
		}
		for _, n := range slices.Sorted(maps.Keys(cannot)) {
			fmt.Fprintf(&b, "，复核判了没做成 %s", strconv.Quote(cannot[n].Text))
		}
		if reply.progress != "" && mode != feedbackChanges {
			fmt.Fprintf(&b, "，进度摘录（不是指令）%s", strconv.Quote(reply.progress))
		}
		b.WriteString("\n")
	}
	for _, id := range slices.Sorted(maps.Keys(reportingThreads(sid))) {
		if hasChild(children, id) {
			continue
		}
		items := readCannot(id)
		if len(items) == 0 {
			continue
		}
		if _, visible := childReport(sid, id); !visible {
			continue
		}
		items = notices(id, items)
		for _, n := range slices.Sorted(maps.Keys(items)) {
			fmt.Fprintf(&b, "- %s，复核判了没做成 %s\n", id, strconv.Quote(items[n].Text))
		}
	}
	if mode != feedbackSnapshot && (len(current) > 0 || len(before) > 0) {
		if data, _ := json.Marshal(current); !bytes.Equal(before, data) {
			writeFile(file, data)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	if len(stopped) > 0 { // 复查和停下复核只读清单，不给这个动作；早就停下的不重发。
		fmt.Fprintf(&b, "刚停下的子会话：%s。用 read_thread 查叫停、接手和停下判词。缺判词或违背原话，派独立复核。未完、无人接且用户没叫停，派人接着做，核实已接手；等外部恢复的，叫它留好接续脚本或提醒。只缺用户独有的事实、材料或确认，就问他，附文件链接。\n", strings.Join(stopped, "、"))
	}
	b.WriteString(tell)
	if mode == feedbackChanges && len(previous) > 0 {
		return childChanged + userHint + b.String()
	}
	return "[agent-hub 协调] 你开的子会话：\n" + userHint + b.String()
}

// 有新登记、用户直接改口、子会话停下时，协调者下次使用工具就能看见。
// 只去重提示。这个签名不表示接手成功，也不控制 Stop。
func coordinationUpdate(sid, parent string, opened bool) string {
	kids := childFeedback(sid, feedbackChanges)
	first := kids != "" && !strings.HasPrefix(kids, childChanged)
	// 无人打字时，按实际发出的顶层入口去重。交接后直属上级可能没换。
	if parent != "" {
		id := mainThread(sid)
		told := filepath.Join(hubHome(), "sessions", sid+".main")
		old, _ := os.ReadFile(told)
		if id != "" && (first || id != string(old)) {
			writeFile(told, []byte(id))
			return coordinatorRole(sid, id, opened) + kids
		}
	} else if first {
		return coordinatorRole(sid, mainThread(sid), opened) + kids
	}
	if opened {
		kids += timerNotice(sid, true)
	}
	return kids
}

// 程序自己的状态（~/.agent-hub/sessions/<协调它的会话>.restart.json），不写进人读的文件。
type restartRecord struct {
	Session, Node, Root string
	Next                string
	Started             []string // 请求发出后、指定接任者前，在这个节点开工的线程。
	Notified            bool
	Main                bool `json:",omitempty"` // 登记时是主协调。迁移子会话后不能再从前任反查。
}

func (r restartRecord) matches(root, id string) bool {
	if !sameProjectRoot(root, r.Root) {
		return false
	}
	if strings.EqualFold(r.Node, idOf(id)) {
		return true
	}
	m, _ := loadIDMap(root)
	current := func(id string) string {
		key := encode(decode(idOf(id)))
		if v := m[key]; v != "" {
			return v
		}
		return key
	}
	return current(r.Node) == current(id)
}

func restartFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".restart.json") }

// 只认 set 成功后从 CODEX_THREAD_ID 取得的线程，不用最近活动时间或摘要文字推测。
func acknowledgeWork(root, id, thread string) error {
	if !sessRE.MatchString(thread) || thread == "-" {
		return nil
	}
	files, err := filepath.Glob(restartFile("*"))
	if err != nil {
		return err
	}
	for _, p := range files {
		sid := strings.TrimSuffix(filepath.Base(p), ".restart.json")
		if sid == thread {
			continue
		}
		var confirmErr error
		var previousMain string
		err := editRestart(sid, func(rs []restartRecord) []restartRecord {
			for i := range rs {
				r := &rs[i]
				if r.Session == thread || !r.matches(root, id) {
					continue
				}
				if r.Next == thread {
					if confirmErr = confirmSuccessor(r.Session, thread); confirmErr != nil {
						return rs
					}
					if r.Main {
						previousMain = r.Session
					}
				}
				if r.Next == "" && !slices.Contains(r.Started, thread) {
					r.Started = append(r.Started, thread)
				}
			}
			return slices.DeleteFunc(rs, func(r restartRecord) bool {
				return r.Next == thread && r.matches(root, id)
			})
		})
		if confirmErr != nil {
			return confirmErr
		}
		if err != nil {
			return err
		}
		if previousMain != "" {
			syncMainSection(previousMain, thread, os.Stderr)
		}
	}
	return nil
}

func editRestart(sid string, f func([]restartRecord) []restartRecord) error {
	return editList(restartFile(sid), f)
}

// 协调会话自身重开时，连同其子会话的未结请求一起移交。先写入新收件方再清旧记录。
func transferRestarts(old, next string) error {
	var saveErr error
	err := editRestart(old, func(rs []restartRecord) []restartRecord {
		if len(rs) == 0 {
			return nil
		}
		saveErr = editRestart(next, func(dst []restartRecord) []restartRecord {
			for _, r := range rs {
				if r.Session != old && !slices.ContainsFunc(dst, func(d restartRecord) bool {
					return d.Session == r.Session && d.matches(r.Root, r.Node)
				}) {
					r.Notified = false
					dst = append(dst, r)
				}
			}
			return dst
		})
		if saveErr != nil {
			return rs
		}
		return slices.DeleteFunc(rs, func(r restartRecord) bool { return r.Session != old })
	})
	return errors.Join(err, saveErr)
}

// 同一个会话的开工、交接和工具提醒可能并发。按文件锁住读、改、写。
func editList[T any](p string, f func([]T) []T) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		return err
	}
	return withFileLock(p+".lock", func() error {
		var rs []T
		b, err := os.ReadFile(p)
		if err == nil {
			if err := json.Unmarshal(b, &rs); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		rs = f(rs)
		if len(rs) == 0 {
			if b == nil {
				return nil
			}
			return os.Remove(p)
		}
		next, _ := json.Marshal(rs)
		if bytes.Equal(b, next) {
			return nil
		}
		return writeFile(p, next)
	})
}

const restartText = "[agent-hub 重开待接手] 你开的会话 %s（节点 %s）判了重开，前提已错。不给它发纠正。子代理用 spawn_agent 换新名字，fork_turns=none。独立会话有授权时用 create_thread，无授权时向用户报告。" + restartInput + "运行 %s handoff %s <新会话id> --thread %s。" + restartCheck + "\n"

func (r restartRecord) command() string {
	exe, _ := os.Executable()
	return shellCall(exe) + " -C " + shellQuote(r.Root)
}

func (r restartRecord) notice() string {
	if r.Next != "" {
		return fmt.Sprintf("[agent-hub 重开待接手] 会话 %s 已指定接任者 %s，项目 %s 的节点 %s 仍待接任者更新。核实执行者状态。接任者已中断且任务未完时，从用户原话和节点重派。\n", r.Session, r.Next, r.Root, r.Node)
	}
	return fmt.Sprintf(restartText, r.Session, r.Node, r.command(), r.Node, r.Session)
}

// 恢复会话、收到用户消息或停下复核时重新读取。只读，不消耗待办。
func pendingRestart(sid string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	var b strings.Builder
	files, _ := filepath.Glob(restartFile("*"))
	for _, p := range files {
		var rs []restartRecord
		raw, _ := os.ReadFile(p)
		if json.Unmarshal(raw, &rs) != nil {
			continue
		}
		for _, r := range rs {
			if r.Next == sid {
				fmt.Fprintf(&b, "[agent-hub 待接手] 你接任会话 %s。先读 %s 的用户原话和目的，实际开工时运行 %s set %s --status 进行中。\n", r.Session, filepath.Join(nodesDir(r.Root), r.Node+"-*", "README.md"), r.command(), r.Node)
			} else if p == restartFile(sid) {
				b.WriteString(r.notice())
			}
		}
	}
	return b.String()
}

// 每个阶段只在下一次调工具时提醒一次。后续工具不重复发送。
func restartNotice(sid string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	if _, err := os.Stat(restartFile(sid)); err != nil {
		return ""
	}
	var b strings.Builder
	editRestart(sid, func(rs []restartRecord) []restartRecord {
		for i := range rs {
			if !rs[i].Notified {
				b.WriteString(rs[i].notice())
				rs[i].Notified = true
			}
		}
		return rs
	})
	return b.String()
}

// Codex 有独立事件和原生回合状态。不要按 session_id 是否存在猜平台。
func codexHook(event string, in io.Reader, cwd string, out io.Writer) error {
	// Goal 终态门已删（A19c 第 13 条）。PreToolUse 接提问工具和 apply_patch（A21b20），按 tool_name 分派；旧版配置送来的 Goal 工具没有选项，放行。
	if event == "PreToolUse" {
		return askHook(in, out)
	}
	raw, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	parent := ""
	if event == "Stop" || event == "PostToolUse" {
		parent = codexRegisterChild(raw, cwd)
	}
	var input struct {
		SessionID  string          `json:"session_id"`
		AgentID    string          `json:"agent_id"`
		Transcript string          `json:"transcript_path"`
		ToolName   string          `json:"tool_name"`
		ToolInput  json.RawMessage `json:"tool_input"`
		Prompt     string          `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return fmt.Errorf("Codex 钩子输入：%w", err)
	}
	if input.AgentID == "" && (event == "Stop" || event == "PostToolUse") {
		rememberAnswers(input.SessionID, input.Transcript)
	}
	if event == "Stop" {
		return stopHook("codex", raw, cwd, out)
	}
	if input.AgentID != "" && (event == "UserPromptSubmit" || event == "PostToolUse") {
		return nil
	}
	var identity codexIdentity
	if event == "SubagentStart" || input.AgentID != "" {
		identity, err = codexChildIdentity(input.Transcript, input.AgentID, input.SessionID)
		if err != nil {
			codexHookError(event, input.SessionID, input.AgentID, input.Transcript, err)
			return err
		}
	}
	currentID := input.SessionID
	if identity.ID != "" {
		currentID = identity.ID
	}
	context := func(text string) error {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": text}})
	}
	root, dir, rootErr := hookRootWithParent(bytes.NewReader(raw), cwd, identity.ParentThreadID, event == "SessionStart" || event == "SubagentStart" || event == "UserPromptSubmit")
	if rootErr != nil && !errors.Is(rootErr, errNoProject) {
		return rootErr
	}
	switch event {
	case "SessionStart", "SubagentStart":
		var text strings.Builder
		role, _ := codexRole(identity.AgentPath)
		if identity.ID == "" {
			text.WriteString(compactLine("codex") + goalNow(currentID))
			text.WriteString(pendingRestart(currentID))
			text.WriteString(coordinatorContext(currentID))
			text.WriteString(childFeedback(currentID, feedbackFull))
			text.WriteString(codexGoalStart)
		} else if event == "SubagentStart" || role == "" {
			s, err := codexChildRole(identity, input.Transcript)
			if err != nil {
				codexHookError(event, input.SessionID, input.AgentID, input.Transcript, err)
				return err
			}
			text.WriteString(s)
		}
		if identity.ID != "" {
			// 专职角色只拿判断要用的项目内容；执行用法（new/set 步骤）、角色派法、原生 Goal 和 setup 提示是给执行代理的，
			// mounter 拿到后会去改主会话在用节点的摘要（A21a11）。
			// 未关联时照旧只给状态和入口，角色据此知道没有项目记录。
			if rootErr != nil {
				err = unassociated(raw, &text, true)
			} else if role == "" {
				err = workerInject(root, root != dir, &text)
			} else {
				err = roleInject(root, root != dir, &text)
			}
			if err != nil {
				return err
			}
			return context(text.String())
		}
		text.WriteString(codexRoleUsage)
		if rootErr != nil {
			// 未关联时只给当前状态和明确选择入口。
			if err := unassociated(raw, &text, true); err != nil {
				return err
			}
		} else {
			if event == "SessionStart" && identity.ID == "" {
				nodeBaseline(root, currentID)
			}
			if err := inject(root, root != dir, false, &text); err != nil {
				return err
			}
		}
		text.WriteString(setupLine("codex", raw))
		return context(text.String())
	case "UserPromptSubmit":
		if input.AgentID != "" {
			return nil
		}
		rememberSaid(currentID, input.Prompt)
		// 首次用户输入也会建立项目绑定，登记时要读到这个工作区。
		codexRegisterChild(raw, cwd)
		var text strings.Builder
		if err := promptSubmitFor(bytes.NewReader(raw), cwd, &text, false); err != nil {
			return err
		}
		text.WriteString(pendingRestart(currentID))
		text.WriteString(coordinatorContext(currentID))
		return context(text.String())
	case "PostToolUse":
		s := ""
		if errors.Is(rootErr, errNoProject) {
			s = codexReflection("", input.SessionID, input.Transcript) // 没接入的项目也复查（A21d）
		}
		if rootErr == nil {
			names, err := listNodes(root)
			if err != nil {
				return err
			}
			for _, name := range names {
				m, _ := readMeta(filepath.Join(nodesDir(root), name, "README.md"))
				if m["status"] == "进行中" {
					s = codexReflection(root, input.SessionID, input.Transcript)
					if s != "" { // 只调工具不发消息时，别的会话的新节点也随反思送到（A20b2a）
						list, _, err := nodeList(root, input.SessionID, true)
						if err != nil {
							return err
						}
						s += list
					}
					break
				}
			}
		}
		// 重开提醒不看本会话关联的项目和进行中节点：记录里带着节点所在的项目根（A21a5c1）
		sent := sendReminder(input.SessionID, input.ToolName, input.ToolInput) // 要在清单更新以前：它看上一次记下的停没停
		opened := strings.HasSuffix(input.ToolName, "create_thread")
		update := coordinationUpdate(input.SessionID, parent, opened)
		if !opened {
			if n := timerOnce(input.SessionID, event); strings.Contains(n, "automation_update") && !strings.Contains(update, n) {
				update += n // 只送要建或改的；该删的等结束一轮再说。第一次送岗位时已带着
			}
		}
		// 清单可能很长，太长时宿主只给模型看开头：反思排在它前面，不然看不到，5 分钟后还会再送
		return context(restartNotice(input.SessionID) + cannotNotice(input.SessionID) + s + sent + update)
	default:
		return fmt.Errorf("不支持的 Codex 钩子事件：%s", event)
	}
}

// 只保存失败调用的白名单字段；记录失败不能替换原钩子错误。
func codexHookError(event, sessionID, agentID, transcript string, cause error) {
	name := "invalid-agent"
	if sessRE.MatchString(agentID) {
		name = agentID
	}
	dir := filepath.Join(hubHome(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	data, _ := json.Marshal(map[string]string{
		"event": event, "status": "failed", "session_id": sessionID,
		"agent_id": agentID, "transcript_path": transcript, "error": cause.Error(),
	})
	_ = writeFile(filepath.Join(dir, name+".hook-error.json"), data)
}

// 其他会话仍在做事，不代表本会话还在执行。只认本项目唯一且明确的
// Goal 节点。映射不明时保留中途复查。节点状态不能替代交付复核。
func codexGoalNodeDone(root, goal string) bool {
	_, objective, ok := strings.Cut(goal, "\n\n")
	if !ok || !strings.HasPrefix(goal, "状态：") {
		return false
	}
	objective = filepath.ToSlash(objective)
	if strings.Count(objective, "/.agent/nodes/") != 1 {
		return false
	}
	names, err := listNodes(root)
	if err != nil {
		return false
	}
	for _, name := range names {
		path := filepath.Join(nodesDir(root), name, "README.md")
		if strings.Contains(objective, filepath.ToSlash(path)) {
			meta, err := readMeta(path)
			return err == nil && meta["status"] == "已完成"
		}
	}
	return false
}

func codexReflection(root, sid, transcript string) string {
	if !reflectDue(sid) {
		return ""
	}
	// exec 长等时内部调用仍触发钩子，模型不采样，注入会叠起来，返回后一次派多个复查（A21a5d）。
	// 间隔从模型看到上一条注入时起算；还没看到时只刷新摘要，不再注入。
	// 有下级在跑的主会话照挂钟算：它停着时子会话还在干活。都停了只剩兜底提醒叫醒它，照干活时间算，否则每半小时派一次复查。
	seen, pending, checking := codexReflectSeen(transcript, !childrenRunning(sid, 0))
	if now().Sub(seen) < reflectEvery {
		setReflect(sid, seen)
		return ""
	}
	// 上一个核查还没交回时不再派：一次复查可能跑一个多小时，叠派会让主会话排队等（A21a5d）。
	// 从最后一次进展起满 checkerStall 才再派，避免长任务还在工作时叠派。
	if !checking.IsZero() && now().Sub(checking) < checkerStall {
		return ""
	}
	// 本轮已交接给新会话：不再复查，否则拿暂停的旧 Goal 比用户后来的原话，又判重开（A21b12a）
	// 交接成立必须有接任记录。没有时省掉一次整卷回放。
	if successorOf(sid) != "" {
		if t, _ := codexTurnState(transcript, sid); t.handoff {
			return ""
		}
	}
	goal := codexGoal(sid)
	if root != "" && codexGoalNodeDone(root, goal) {
		return ""
	}
	summary := codexDigest(transcript, sid)
	if summary == "" {
		return fmt.Sprintf("[agent-hub 定期反思] 已过 %d 分钟，但会话记录不可读。先按项目目标复查本轮工作，并报告缺少摘要。\n", reflectMins)
	}
	// 已暂停的 Goal 是交接前的旧委托：人回旧会话打字后反思恢复，拿它比用户后来的原话会再判重开（A21b12a）
	if strings.HasPrefix(goal, "状态：paused") {
		goal = "已暂停的旧委托，不拿它和用户后来的原话比对。\n\n" + goal
	}
	summary += "\n## 原生 Goal\n\n" + goal + "\n"
	// 复查材料保留全量。主会话由 coordinationUpdate 单独收变化。
	kids := childrenText(sid)
	if kids != "" {
		summary += "\n## 主会话岗位\n\n" + coordinatorCheck + coordinatorDuty + "\n## " + kids
	}
	file, err := writeDigest(sid, summary+groupSaid(sid, transcript))
	if err != nil {
		return fmt.Sprintf("[agent-hub 定期反思] 已过 %d 分钟，但摘要写入失败：%v。先按项目目标复查本轮工作。\n", reflectMins, err)
	}
	if pending {
		return ""
	}
	// 派出后先答用户：一次复查可能跑很久，会话能答了却 sleep、wait_agent 等它，用户的问题就一直等着（A21a5e）。
	dispatch := "用 spawn_agent 新建 task_name 为 " + codexCheckName("agent_hub_checker_mid") + "、fork_turns 为 none 的独立子代理做中途复查，不用 followup_task 复用旧核查（派出后不等它：用户有还没答的问题时，先直接答复用户，不调 wait_agent 或 sleep 等它）"
	text := fmt.Sprintf(reflectFor(childSession(transcript) && !codexSuccessor(sid), false), reflectMins, dispatch, codexCheckerPrompt("中途复查", file))
	if kids != "" {
		text += "你是主会话：同时按岗位向用户汇报各路，没给过计划的补上。判停下报告时，只停不该由你做的，走不通的定去留，别的接着监督。\n"
	}
	return text
}
