package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

const codexRoleUsage = `Codex 的 agent-hub 技能由插件提供：使用 agent-hub:setup 审计全局规则，使用 agent-hub:import 接入已开工项目。
工作角色用 spawn_agent 派独立子代理。挂载、检查、梳理、审核分别用 task_name：agent_hub_mounter、agent_hub_checker、agent_hub_curator、agent_hub_reviewer，要区分同名时在后面加 __<后缀>。中途、停下复核用本次提醒或 review 生成的独立 task_name，fork_turns 为 none，每次新建。SubagentStart 会直接送达同源角色原文；中途、停下复核另附父材料的文件路径。普通任务名不绑定角色。没有子代理工具时，报告该角色未执行。

`

const codexGoalUsage = `[agent-hub 原生 Goal] 仅实际执行节点的会话接入。用户或系统/开发者指令已明确要求原生 Goal 时，先按本次委托确定节点，读其输入里的目的和用户原话（不从完成标准出发：完成标准是代理写的），再调用 get_goal。已有属于本次委托的 unfinished Goal 就沿用，相关子步骤不替换它；其他委托的 unfinished Goal 不覆盖。没有 Goal 或旧 Goal 已 complete 时，调用 create_goal。objective 只写用户要的结果，引用户原话，加节点路径；不得缩小原委托。每一句都要对得上用户原话，对不上的不写。不写代理自定的门槛、时长、做法，完成标准里标"自定"的也不写：它们写进节点 README，标"自定"。原因：Goal 建后代理改不了 objective（create_goal 遇未完成的 Goal 报错，update_goal 只改状态），自定的写进去，就锁住它一轮轮续跑。Goal 或委托的前提已错时，不改 Goal，不发纠正让它续跑：按定期反思"判为重开时"的做法换新会话。你开出的会话报告前提已错，或你发现它的 Goal、委托与用户后来的原话冲突时，同样不给它发纠正：有授权时，新开会话接手，运行 agent-hub handoff <节点> <新会话id> --thread <旧会话id>，然后归档旧会话；没有授权时向用户报告。它没有授权、运行了 agent-hub handoff <节点> - 时，你下一次调工具会收到替它重开的提醒。不要从全项目进行中节点批量创建 Goal。没有明确要求时不擅自创建。仅在用户明确指定时设置 token_budget。
Goal 维持执行，不证明完成。核心结果已按原条件达到并经独立 checker 核验后，才用 update_goal 标 complete；不能用核验 bug 存在、测试通过或节点状态替代结果。先报告已有子结果，继续未完成核心工作。真实阻塞仍须遵守原生连续三回合且不能自行推进的规则。用户主动暂停遵守原生规则。没有这些工具的会话保持现有工作方式，不声称 Goal 已开启。本程序不代调 Goal 工具。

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

// 替用户确认 agent-hub 的 Codex 钩子的信任：用户 12-11 对"要不要把由 Agent 替你写信任做成标准做法"打字"允许，写进做法"（A23c1g）。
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
		t := time.AfterFunc(5*time.Second, func() { cmd.Process.Kill() })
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
	call, stop, err := codexAppServer(2 * time.Second) // 自定，无出处：钩子超时 10 秒，initialize、get 各等 2 秒，加 stop 最多等 5 秒，共 9 秒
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
	if !sessRE.MatchString(thread) {
		return errors.New("不知道要暂停哪个会话：用 --thread <旧会话id> 指定，或在 Codex 会话里运行（取 CODEX_THREAD_ID）")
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
		s, head := string(b), "\n## 处理流程\n"
		if !strings.Contains(s, head) {
			s = strings.TrimRight(s, "\n") + "\n" + head + "\n"
		}
		start := strings.Index(s, head) + len(head)
		j := len(s) // 处理流程在文末：追加到末尾
		if k := strings.Index(s[start:], "\n## "); k >= 0 {
			j = start + k
		}
		s = s[:start] + strings.TrimRight(s[start:j], "\n") + "\n" + line + s[j:]
		return os.WriteFile(p, []byte(s), 0o666)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "已在 %s 记下交接。\n", filepath.Join(nodesDir(root), name, "README.md"))
	// 旧会话协调的子会话随交接转给新会话（A20e）
	if moved := readChildren(thread); sessRE.MatchString(next) && len(moved) > 0 {
		err := editList(childrenFile(next), func(rs []childRecord) []childRecord {
			for _, m := range moved {
				if !hasChild(rs, m.Session) {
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
	if sessRE.MatchString(next) && next != thread {
		os.MkdirAll(filepath.Dir(successorFile(thread)), 0o777)
		if err := writeFile(successorFile(thread), []byte(next)); err != nil {
			return err
		}
	}
	// 收件方是现在协调它的会话：先找登记；没登记时，开它的会话沿接任链走到底
	parent := coordinatorOf(thread)
	if parent == "" {
		if parent = codexParentThread(thread); parent != "" {
			chain := successorChain(root, parent)
			parent = chain[len(chain)-1]
		}
	}
	if parent == "" {
		if next == "-" {
			fmt.Fprintln(out, "没有开它的会话：向用户报告前提已错，给出新会话第一条消息的原文。")
		}
		return nil
	}
	// 先删同一会话的旧记录（新会话已接手，或同一会话又跑了一次 handoff -），待接手时再记一条
	err = editRestart(parent, func(rs []restartRecord) []restartRecord {
		rs = slices.DeleteFunc(rs, func(r restartRecord) bool { return r.Session == thread })
		if next == "-" {
			rs = append(rs, restartRecord{Session: thread, Node: idOf(name), Root: root})
		}
		return rs
	})
	if err == nil && next == "-" {
		fmt.Fprintf(out, "已记给协调它的会话 %s：它下一次调工具时收到提醒，替本会话开新会话接手。向用户报告前提已错，给出新会话第一条消息的原文。\n", parent)
	}
	return err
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
	if g.Goal.Status == "paused" {
		fmt.Fprintln(out, "已是暂停。")
		return nil
	}
	// 本会话正在运行时，桌面版占着它的写入，独立 app-server 设不了（真实报错"already has an active writer"，A21a5c 12-12）
	if thread == os.Getenv("CODEX_THREAD_ID") {
		return errors.New("本会话正在运行，程序写不了它的 Goal：先用原生 update_goal 把本会话的 Goal 设为 paused，再运行本命令")
	}
	if err := call("thread/goal/set", map[string]any{"threadId": thread, "status": "paused", "origin": "user"}, nil); err != nil {
		return err
	}
	fmt.Fprintln(out, "已暂停。")
	return nil
}

// 开本线程的会话：rollout 里第一条 create_thread 委派行（function_call_output）的 <source_thread_id>。
// 顶层会话没有，返回空。行结构只在另一台电脑的真实 rollout 上核过（A21a5c1 已知上限）。
func codexParentThread(tid string) string {
	for _, f := range codexRollouts(tid) {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		r := bufio.NewReaderSize(fh, 1<<20)
		for {
			line, err := r.ReadBytes('\n')
			if bytes.Contains(line, []byte("source_thread_id")) { // 不带尖括号：Go 写的 JSON 把 < 转成 \u003c
				var e codexRecord
				var output string
				if json.Unmarshal(line, &e) == nil && e.Type == "response_item" && e.Payload.Type == "function_call_output" &&
					e.Payload.Name == "create_thread" && json.Unmarshal(e.Payload.Output, &output) == nil {
					_, rest, _ := strings.Cut(output, "<source_thread_id>")
					id, _, _ := strings.Cut(rest, "</source_thread_id>")
					if id = strings.TrimSpace(id); id != tid && sessRE.MatchString(id) {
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

func childrenFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".children.json") }

func readChildren(sid string) (rs []childRecord) {
	b, _ := os.ReadFile(childrenFile(sid))
	json.Unmarshal(b, &rs) // 坏了当没有：最多重登一次
	return rs
}

func hasChild(rs []childRecord, sid string) bool {
	return slices.ContainsFunc(rs, func(r childRecord) bool { return r.Session == sid })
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

var handoffRE = regexp.MustCompile(`重开：会话 (\S+) 前提已错，交给 (\S+)`)

// id 的接任者，没有返回空。先读 .successor；没有时在 root 的节点 README 里找 handoff 写的交接行。
// README 这条退路只为兼容旧交接：这一版以前的 handoff 不写 .successor（那台电脑 12-12 已有的交接）。
// ponytail: 从人读改的 README 读程序写过的交接行，人改了这行就认不出；只兼容旧交接，那些会话都归档后删掉这段和 root 参数。
func successorOf(root, id string) string {
	if b, err := os.ReadFile(successorFile(id)); err == nil {
		if s := strings.TrimSpace(string(b)); sessRE.MatchString(s) {
			return s
		}
	}
	if root == "" {
		return ""
	}
	names, _ := listNodes(root)
	for _, name := range names {
		b, _ := os.ReadFile(filepath.Join(nodesDir(root), name, "README.md"))
		for _, m := range handoffRE.FindAllStringSubmatch(string(b), -1) {
			if m[1] == id && sessRE.MatchString(m[2]) && m[2] != id {
				return m[2]
			}
		}
	}
	return ""
}

// 从 id 起的接任链（含 id），最后一个是现在协调的会话。遇到重复就停，防成环。
func successorChain(root, id string) []string {
	chain := []string{id}
	for {
		if id = successorOf(root, id); id == "" || slices.Contains(chain, id) {
			return chain
		}
		chain = append(chain, id)
	}
}

// 本会话是开它的会话的接任者（新主会话）：开它的会话沿接任链能走到本会话。
// 旧主会话用 create_thread 开新主会话，新主会话的 thread_source、转达行和执行会话一样，只有交接记录分得开。
func codexSuccessor(root, sid string) bool {
	raw := codexParentThread(sid)
	return raw != "" && slices.Contains(successorChain(root, raw)[1:], sid)
}

// Codex 子会话的 UserPromptSubmit、PostToolUse、Stop（A20e）：登记到现在协调它的会话（开它的会话沿接任链走到底）。
// 每次都算目标：在目标名下就不动；不在就从别的登记里删掉再加进目标（交接后才登记的、旧版登错的都自己搬过去）。
// 接任者是主会话，不登记，并从现登记处删掉（一个会话只登记在一处）。
// 子会话启动时开它的会话还没写进 rollout，所以不在 SessionStart 登记。取不到开它的会话就不登记、不报错，下一次钩子再试。
func codexRegisterChild(raw []byte, cwd string) {
	var in struct {
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Transcript string `json:"transcript_path"`
	}
	if json.Unmarshal(raw, &in) != nil || in.AgentID != "" || !sessRE.MatchString(in.SessionID) || !childSession(in.Transcript) {
		return
	}
	parent := codexParentThread(in.SessionID)
	if parent == "" {
		return
	}
	root, _, _ := hookRoot(bytes.NewReader(raw), cwd, false) // 未关联时记空，接任链只看 .successor
	chain := successorChain(root, parent)
	target := chain[len(chain)-1]
	if slices.Contains(chain[1:], in.SessionID) {
		target = ""
	}
	cur := coordinatorOf(in.SessionID) // 登记唯一：只从现登记处搬走
	if cur == target {
		return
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
}

// Codex 主会话每条消息提醒（A20e）：它登记着的、没归档的子会话，和最近活动时间（本程序钩子记录里最晚的时间，不读 Codex 的数据库）。
func childrenText(sid string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	var b strings.Builder
	for _, r := range readChildren(sid) {
		if codexArchived(r.Session) {
			continue
		}
		// 取本程序钩子记录里的时间，不取 rollout 修改时间：Windows 上 Codex 一直开着 rollout 追加写，
		// 修改时间停在创建时（那台电脑 12-12：4 个在跑的子会话都显示两个多小时前）。
		var last time.Time
		for _, e := range codexEvents {
			if t := lastHook(r.Session, e.name); t.After(last) {
				last = t
			}
		}
		when := "钩子没运行过"
		if !last.IsZero() {
			when = last.UTC().Format(timeFmt) + "Z"
		}
		fmt.Fprintf(&b, "- %s，最近活动 %s", r.Session, when)
		if r.Root != "" {
			fmt.Fprintf(&b, "，项目 %s", r.Root)
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return ""
	}
	return "你开的子会话（没归档的；进展用 read_thread 读）：\n" + b.String()
}

// 程序自己的状态（~/.agent-hub/sessions/<协调它的会话>.restart.json），不写进人读的文件。
type restartRecord struct{ Session, Node, Root string }

func editRestart(sid string, f func([]restartRecord) []restartRecord) error {
	return editList(filepath.Join(hubHome(), "sessions", sid+".restart.json"), f)
}

// 改程序自己的列表状态文件，改完为空就删文件。
// ponytail: 不加锁，两个钩子或 handoff 同一刻读写同一文件时可能丢一条；真出现再加文件锁
func editList[T any](p string, f func([]T) []T) error {
	var rs []T
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &rs) // 坏了当没有：最多少送一次提醒、重登一次
	}
	if rs = f(rs); len(rs) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		return err
	}
	b, _ := json.Marshal(rs)
	return writeFile(p, b)
}

const restartText = "[agent-hub 重开待接手] 你开的会话 %s（节点 %s）判了重开：前提已错，它的 Goal 已暂停。不给它发纠正。有开新会话的授权时：用 create_thread 开新会话，第一条消息用它最后报告里给的原文（用 read_thread 读）；运行 agent-hub -C \"%s\" handoff %s <新会话id> --thread %s；再用 set_thread_archived 归档 %s。没有授权时，向用户报告。\n"

// 主线程 PostToolUse（A21a5c1）：它开的会话跑了 handoff <节点> - 时，送替它重开的提醒。判据是状态文件，不从 read_thread 的文字里匹配词。
// 每条只送一次，送出即删（审查：重复送防的是假设情形）。
func restartNotice(sid string) string {
	if !sessRE.MatchString(sid) {
		return ""
	}
	var b strings.Builder
	editRestart(sid, func(rs []restartRecord) []restartRecord {
		for _, r := range rs {
			fmt.Fprintf(&b, restartText, r.Session, r.Node, r.Root, r.Node, r.Session, r.Session)
		}
		return nil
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
	if event == "Stop" || event == "UserPromptSubmit" || event == "PostToolUse" {
		codexRegisterChild(raw, cwd)
	}
	if event == "Stop" {
		return stopHook("codex", raw, cwd, out)
	}
	var input struct {
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Transcript string `json:"transcript_path"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return fmt.Errorf("Codex 钩子输入：%w", err)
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
		if event == "SessionStart" && role == "" {
			if identity.ID == "" {
				text.WriteString(reviewReminder("codex", currentID, input.Transcript))
			}
			text.WriteString(codexGoalStart)
		}
		if event == "SubagentStart" {
			s, err := codexChildRole(identity, input.Transcript)
			if err != nil {
				codexHookError(event, input.SessionID, input.AgentID, input.Transcript, err)
				return err
			}
			text.WriteString(s)
		}
		if role != "" {
			// 专职角色只拿判断要用的项目内容；执行用法（new/set 步骤）、角色派法、原生 Goal 和 setup 提示是给执行代理的，
			// 另一台电脑的 mounter 拿到后改了主会话在用节点的摘要（A21a11）。
			// 未关联时照旧只给状态和入口，角色据此知道没有项目记录。
			if rootErr != nil {
				err = unassociated(raw, &text, true)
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
		if !setupAudited("codex") {
			fmt.Fprintln(&text, setupAsk)
		}
		return context(text.String())
	case "UserPromptSubmit":
		if input.AgentID != "" {
			return nil
		}
		var text strings.Builder
		if err := promptSubmitFor(bytes.NewReader(raw), cwd, &text, false); err != nil {
			return err
		}
		return context(text.String())
	case "PostToolUse":
		s := ""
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
						list, _, err := nodeList(root, input.SessionID)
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
		return context(restartNotice(input.SessionID) + s)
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

func codexReflection(root, sid, transcript string) string {
	if !reflectDue(sid) {
		return ""
	}
	summary := codexDigest(transcript)
	if summary == "" {
		return fmt.Sprintf("[agent-hub 定期反思] 已过 %d 分钟，但会话记录不可读。先按项目目标复查本轮工作，并报告缺少摘要。\n", reflectMins)
	}
	summary += "\n## 原生 Goal\n\n" + codexGoal(sid) + "\n"
	file := filepath.Join(hubHome(), "sessions", sid+".digest.md")
	if err := os.WriteFile(file, []byte(summary), 0o666); err != nil {
		return fmt.Sprintf("[agent-hub 定期反思] 已过 %d 分钟，但摘要写入失败：%v。先按项目目标复查本轮工作。\n", reflectMins, err)
	}
	dispatch := "用 spawn_agent 新建 task_name 为 " + codexCheckName("agent_hub_checker_mid") + "、fork_turns 为 none 的独立子代理做中途复查，不用 followup_task 复用旧核查"
	return fmt.Sprintf(reflectFor(childSession(transcript) && !codexSuccessor(root, sid), false), reflectMins, dispatch, codexCheckerPrompt("中途复查", file))
}
