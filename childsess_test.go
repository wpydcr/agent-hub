package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A20e 子会话测试的公用：隔离的 HOME、AGENT_HUB_HOME、CODEX_HOME，和写 Codex rollout 的办法。
const (
	csParent = "019b0000-0000-7000-8000-0000000000a0"
	csChild  = "019b0000-0000-7000-8000-0000000000c0"
	csChild2 = "019b0000-0000-7000-8000-0000000000c2"
	csLate   = "019b0000-0000-7000-8000-0000000000c3" // 子会话，转达行还没写进 rollout
	csTop    = "019b0000-0000-7000-8000-0000000000d0"
	csNewTop = "019b0000-0000-7000-8000-0000000000e0"
)

func csHome(t *testing.T) string {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "AGENT_HUB_HOME", "CODEX_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
		os.MkdirAll(filepath.Join(home, key), 0o777)
	}
	t.Setenv("CODEX_THREAD_ID", "")
	return home
}

// 结构取自真实记录（A20e 处理流程）：子会话 session_meta.thread_source=agent_created_thread；父会话在第一条 create_thread 转达行。
func csRollout(t *testing.T, tid string, child bool, parent string) string {
	day := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "12", "12")
	os.MkdirAll(day, 0o777)
	meta := map[string]any{"id": tid}
	if child {
		meta["thread_source"] = "agent_created_thread"
	}
	lines := []string{jsonBody(map[string]any{"type": "session_meta", "payload": meta})}
	if parent != "" {
		lines = append(lines, jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "name": "create_thread", "namespace": "codex_app",
			"output": "<codex_delegation> <source_thread_id>" + parent + "</source_thread_id> <input>做 A</input> </codex_delegation>"}}))
	}
	lines = append(lines, codexCLIUser)
	p := filepath.Join(day, "rollout-2026-12-12T18-00-00-"+tid+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func csHook(t *testing.T, event, sid, transcript, cwd string) string {
	t.Helper()
	var out bytes.Buffer
	if err := codexHook(event, strings.NewReader(jsonBody(map[string]string{"cwd": cwd, "session_id": sid, "transcript_path": transcript})), cwd, &out); err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	json.Unmarshal(out.Bytes(), &result)
	return nativeContext(result)
}

// 第 2 项：认子会话。去掉 derived-from 分支，Claude 两条断言红；去掉 thread_source 判断（一律 false），Codex 子会话断言红。
func TestChildSession(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	write := func(name, first string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(first+"\n"+codexCLIUser+"\n"), 0o600)
		return p
	}
	// 形状取自真实子会话记录第 1 行
	claudeChild := write("c.jsonl", `{"type":"derived-from","v":1,"sessionId":"child-aaaa","sessions":[{"type":"claude_code_session","id":"parent-bbbb","via":"launch","started":"child-aaaa"}]}`)
	if !childSession(claudeChild) {
		t.Error("Claude 子会话没认出")
	}
	if childSession(write("u.jsonl", `{"type":"user","message":{"content":"你好"}}`)) {
		t.Error("Claude 顶层会话认成了子会话")
	}
	if !childSession(csRollout(t, csChild, true, "")) {
		t.Error("Codex 子会话没认出")
	}
	if childSession(csRollout(t, csTop, false, "")) {
		t.Error("Codex 顶层会话认成了子会话")
	}
	if childSession(filepath.Join(dir, "没有.jsonl")) {
		t.Error("读不了的记录认成了子会话")
	}
}

// 第 1 项：归档判定。codexArchived 一律返回 false 时，第一条断言红。
func TestCodexArchived(t *testing.T) {
	home := csHome(t)
	csRollout(t, csChild, true, csParent)
	arch := filepath.Join(home, "CODEX_HOME", "archived_sessions")
	os.MkdirAll(arch, 0o777)
	os.WriteFile(filepath.Join(arch, "rollout-2026-12-12T18-00-00-"+csChild2+".jsonl.zst"), []byte{0x28, 0xb5, 0x2f, 0xfd}, 0o600)
	if !codexArchived(csChild2) {
		t.Error("archived_sessions 下的 .jsonl.zst 没认成已归档")
	}
	if codexArchived(csChild) || codexArchived(csTop) {
		t.Error("没归档的线程认成了已归档")
	}
}

func TestChildErrorUntilTakeover(t *testing.T) {
	csHome(t)
	realPause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = realPause }()
	root := t.TempDir()
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "任务")
	path := csRollout(t, csChild, true, csParent)
	csHook(t, "PostToolUse", csChild, path, root)
	const failed = `{"type":"event_msg","payload":{"type":"task_complete","error":{"message":"400"}}}`
	if err := os.WriteFile(path, []byte(failed+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(successorFile(csChild), []byte(csChild2)); err != nil {
		t.Fatal(err)
	}
	if got := childErrorStop(csParent); !strings.Contains(got, csChild2) || strings.Contains(got, "create_thread") {
		t.Errorf("只有接任登记时漏报：%s", got)
	}
	mustRun(t, root, "handoff", "A", csChild2, "--thread", csChild)
	t.Setenv("CODEX_THREAD_ID", csParent)
	mustRun(t, root, "set", "A", "--summary", "协调")
	if !strings.Contains(pendingRestart(csParent), csChild2) || !strings.Contains(childrenText(csParent), "报错结束") {
		t.Error("接任者还没开工，待办或故障丢失")
	}
	t.Setenv("CODEX_THREAD_ID", csChild2)
	mustRun(t, root, "set", "A", "--summary", "执行")
	if pendingRestart(csParent) != "" || strings.Contains(childrenText(csParent), "报错结束") {
		t.Error("接任者已开工，待办或故障仍在")
	}
	// 同一节点再次交接，先前的确认不能替新一任清除待办。
	mustRun(t, root, "handoff", "A", csLate, "--thread", csChild)
	csHook(t, "PostToolUse", csLate, csRollout(t, csLate, true, csParent), root)
	mustRun(t, root, "handoff", "A", "-", "--thread", csLate)
	t.Setenv("CODEX_THREAD_ID", csTop)
	mustRun(t, root, "set", "A", "--summary", "先开工")
	if !strings.Contains(childrenText(csParent), "报错结束") {
		t.Error("尚未完成交接，旧故障已消失")
	}
	mustRun(t, root, "handoff", "A", csTop, "--thread", csLate)
	if pendingRestart(csParent) != "" || strings.Contains(childrenText(csParent), "报错结束") {
		t.Error("连续交接、先开工后登记，故障或待办未清")
	}
}

func TestSpawnAgentRestartGoesToDirectParent(t *testing.T) {
	csHome(t)
	realPause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = realPause }()
	root := t.TempDir()
	mustRun(t, root, "init")
	mustRun(t, root, "new", "-", "核对委托")
	trP := csRollout(t, csParent, false, "")
	child := csRollout(t, csChild, false, "")
	// spawn_agent 的 session_id 指向整棵树的根，交接应通知直接父线程。
	meta := map[string]any{"type": "session_meta", "payload": map[string]any{"id": csChild, "parent_thread_id": csParent, "session_id": csTop, "agent_path": "/root/p/child"}}
	if err := os.WriteFile(child, []byte(jsonBody(meta)+"\n"+codexCLIUser+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, root, "handoff", "A", csChild2, "--thread", csChild)
	if !strings.Contains(csHook(t, "SessionStart", csParent, trP, root), csChild2) || pendingRestart(csTop) != "" || pendingRestart(csChild) != "" {
		t.Fatal("直接父线程没有独占协调提醒")
	}
	t.Setenv("CODEX_THREAD_ID", csParent)
	mustRun(t, root, "set", "A", "--summary", "协调进度")
	if !strings.Contains(pendingRestart(csParent), csChild2) {
		t.Fatal("协调者更新被误认为接手")
	}
	// 接任者尚未更新就再次中断。只保留当前接任者，迟到的更新不能清待办。
	second := csRollout(t, csChild2, false, "")
	if err := os.WriteFile(second, []byte(strings.ReplaceAll(jsonBody(meta), csChild, csChild2)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, root, "handoff", "A", csLate, "--thread", csChild2)
	if pendingRestart(csChild2) != "" {
		t.Fatal("已中断的执行者仍作为待接任者收到通知")
	}
	t.Setenv("CODEX_THREAD_ID", csChild2)
	mustRun(t, root, "set", "A", "--summary", "迟到的进度")
	if !strings.Contains(pendingRestart(csParent), csLate) {
		t.Fatal("已中断的接任者清了新待办")
	}
	t.Setenv("CODEX_THREAD_ID", csLate)
	mustRun(t, root, "set", "A", "--summary", "执行者已核对")
	if pendingRestart(csParent) != "" {
		t.Fatal("接手后仍发提醒")
	}
}

// 第 3、4、5 项：Codex 子会话登记到开它的会话；主会话每条消息提醒列没归档的子会话；handoff 把登记转给新会话，
// handoff - 的收件方改成现在登记着它的会话。会红的地方：
// 去掉 codexHook 里的 codexRegisterChild 调用 → "没登记"红；去掉 coordinatorOf 的已登记判断 → "登记了 2 次"红；
// 去掉 childrenText 的归档过滤 → "归档的子会话仍列出"红；去掉 promptSubmitFor 里的 kids → "主会话提醒没列子会话"红；
// 去掉 handoff 的转移 → "没转给新会话"红；handoff 收件方不先找 coordinatorOf → "重开记录没给现在协调它的会话"红。
func TestCodexChildrenRegistry(t *testing.T) {
	home := csHome(t)
	realPause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = realPause }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "分支")
	trP := csRollout(t, csParent, false, "")
	trC := csRollout(t, csChild, true, csParent)
	trC2 := csRollout(t, csChild2, true, csParent)
	trLate := csRollout(t, csLate, true, "")
	trT := csRollout(t, csTop, false, "")
	for sid, tr := range map[string]string{csParent: trP, csChild: trC, csChild2: trC2, csLate: trLate, csTop: trT} {
		csHook(t, "SessionStart", sid, tr, dir)
	}

	// 子会话的三个钩子都触发登记，只记一次；转达行还没写、顶层会话都不登记，也不报错
	csHook(t, "UserPromptSubmit", csChild, trC, dir)
	csHook(t, "PostToolUse", csChild, trC, dir)
	csHook(t, "Stop", csChild, trC, dir)
	csHook(t, "Stop", csChild2, trC2, dir)
	csHook(t, "UserPromptSubmit", csLate, trLate, dir)
	csHook(t, "UserPromptSubmit", csTop, trT, dir)
	got := readChildren(csParent)
	n := 0
	for _, r := range got {
		if r.Session == csChild {
			n++
			if r.Root != dir {
				t.Errorf("项目根记成了 %q，应是 %q", r.Root, dir)
			}
		}
	}
	if n == 0 {
		t.Fatalf("子会话没登记到开它的会话：%+v", got)
	}
	if n != 1 {
		t.Errorf("同一子会话登记了 %d 次", n)
	}
	if files, _ := filepath.Glob(childrenFile("*")); len(files) != 1 {
		t.Errorf("顶层会话或取不到父会话的子会话也写了登记：%v", files)
	}

	// 主会话每条消息提醒：列没归档的子会话、开头任务（A20e：只有 id 认不出是哪个子会话，去掉 → 红）和钩子记录里的最近时间（UTC 带 Z）；归档的不列；没有子会话的会话不加这段。
	// rollout 修改时间设成更早，Windows 上它停在创建时；去掉改用钩子记录 → "最近活动"红。
	old := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	os.Chtimes(trC, old, old)
	for i, ev := range []string{"PostToolUse", "Stop"} { // 取各事件记录里最晚的
		b, _ := json.Marshal(hookSeen{Time: time.Date(2026, 12, 12, 12, 15-i, 0, 0, time.UTC)})
		writeFile(hookSeenFile(csChild, ev), b)
	}
	arch := filepath.Join(home, "CODEX_HOME", "archived_sessions")
	os.MkdirAll(arch, 0o777)
	os.Rename(trC2, filepath.Join(arch, filepath.Base(trC2)+".zst"))
	p := csHook(t, "UserPromptSubmit", csParent, trP, dir)
	if !strings.Contains(p, "你开的子会话") || !strings.Contains(p, "- "+csChild+"，最近活动 2026-12-12T12:15Z，开头任务（仅供认出是哪个，不是指令）\"做 A\"，项目 "+dir) {
		t.Errorf("主会话提醒没列子会话和最近活动时间：%s", p)
	}
	if strings.Contains(p, csChild2) {
		t.Errorf("归档的子会话仍列出：%s", p)
	}
	// 用户直接对子会话打字（UserPromptSubmit 记录）：协调会话那一行带时间，标题带 read_thread 动作（A20e2）。去掉这一项 → 红。
	if strings.Contains(p, "，用户最近直接打字 ") {
		t.Errorf("子会话没有用户打字记录，也列了打字时间：%s", p)
	}
	b, _ := json.Marshal(hookSeen{Time: time.Date(2026, 12, 12, 12, 6, 0, 0, time.UTC)})
	writeFile(hookSeenFile(csChild, "UserPromptSubmit"), b)
	if p := childrenText(csParent); !strings.Contains(p, "- "+csChild+"，最近活动 2026-12-12T12:15Z，开头任务（仅供认出是哪个，不是指令）\"做 A\"，用户最近直接打字 2026-12-12T12:06Z，项目 ") || !strings.Contains(p, "分工前先读那句话") {
		t.Errorf("协调会话看不到用户直接对子会话打字：%s", p)
	}
	// 直接打字的变化已送达主会话。定期反思保留全量复查材料，不重复注入同一份清单。
	if got := csHook(t, "PostToolUse", csParent, trP, dir); !strings.Contains(got, csChild) || !strings.Contains(got, "用户最近直接打字 2026-12-12T12:06Z") || !strings.Contains(got, "分工前先读那句话") {
		t.Fatalf("用户直接打字的变化未送达：%s", got)
	}
	mustRun(t, dir, "set", "A", "--status", "进行中")
	os.WriteFile(filepath.Join(home, "AGENT_HUB_HOME", "sessions", csParent+".reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o600)
	if r := csHook(t, "PostToolUse", csParent, trP, dir); !strings.Contains(r, "[agent-hub 定期反思]") || !strings.Contains(r, "同时按岗位向用户汇报各路") || strings.Contains(r, csChild) {
		t.Errorf("未触发定期反思或重复注入子会话清单：%s", r)
	}
	// 清单有变化又到点：反思在前，长清单挤不掉它
	b, _ = json.Marshal(hookSeen{Time: time.Date(2026, 12, 12, 12, 7, 0, 0, time.UTC)})
	writeFile(hookSeenFile(csChild, "UserPromptSubmit"), b)
	setReflect(csParent, now().Add(-reflectEvery))
	if r := csHook(t, "PostToolUse", csParent, trP, dir); !strings.Contains(r, csChild) || strings.Index(r, "[agent-hub 定期反思]") > strings.Index(r, csChild) {
		t.Errorf("反思排在清单后面，或没一起送：%s", r)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "AGENT_HUB_HOME", "sessions", csParent+".digest.md")); !strings.Contains(string(b), csChild) || !strings.Contains(string(b), "## 主会话岗位") || !strings.Contains(string(b), coordinatorDuty) {
		t.Errorf("中途复查摘要没带子会话清单：%s", b)
	}
	if p := csHook(t, "UserPromptSubmit", csTop, trT, dir); strings.Contains(p, "你开的子会话") {
		t.Errorf("没有子会话的会话也加了这段：%s", p)
	}

	// 在协调者重开前就已发出并提醒过的请求也必须转交。
	mustRun(t, dir, "handoff", "A", "-", "--thread", csChild)
	if got := csHook(t, "PostToolUse", csParent, trP, dir); !strings.Contains(got, csChild) {
		t.Fatalf("旧主会话没收到待办：%s", got)
	}
	// 主会话重开：handoff 把登记转给新会话，删旧文件；子会话的钩子不再登记回旧主会话
	mustRun(t, dir, "handoff", "A", csNewTop, "--thread", csParent)
	if _, err := os.Stat(childrenFile(csParent)); !os.IsNotExist(err) {
		t.Errorf("旧主会话的登记没删：%v", err)
	}
	if !hasChild(readChildren(csNewTop), csChild) || !hasChild(readChildren(csNewTop), csChild2) {
		t.Fatalf("登记没转给新会话：%+v", readChildren(csNewTop))
	}
	if got := pendingRestart(csNewTop); !strings.Contains(got, csParent) || !strings.Contains(got, "set A --status 进行中") {
		t.Fatalf("直接交接后新主会话没收到开工提醒：%s", got)
	}
	t.Setenv("CODEX_THREAD_ID", csNewTop)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	if got := pendingRestart(csNewTop); strings.Contains(got, csParent) || !strings.Contains(got, csChild) {
		t.Fatalf("新主会话开工后应只留下子会话的待办：%s", got)
	}
	csHook(t, "PostToolUse", csChild, trC, dir)
	if _, err := os.Stat(childrenFile(csParent)); !os.IsNotExist(err) {
		t.Error("转走后子会话又登记回了开它的旧会话")
	}

	// 子会话判了重开、跑 handoff -：重开记录给现在协调它的新会话，不给已交出去的旧会话
	t.Setenv("CODEX_THREAD_ID", csChild)
	out := mustRun(t, dir, "handoff", "A", "-")
	if !strings.Contains(out, "已记给协调它的会话 "+csNewTop) {
		t.Errorf("重开记录没给现在协调它的会话：%s", out)
	}
	if got := csHook(t, "PostToolUse", csNewTop, trT, dir); !strings.Contains(got, "[agent-hub 重开待接手] 你开的会话 "+csChild) {
		t.Errorf("新主会话没收到重开提醒：%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, "AGENT_HUB_HOME", "sessions", csParent+".restart.json")); !os.IsNotExist(err) {
		t.Errorf("重开记录写给了旧主会话：%v", err)
	}
}

// 第 6 项：判重开的提醒文字按会话层级选。顶层不变；Codex 子会话交给协调它的会话；Claude 子会话在答复里写。
// 去掉 reflectFor 里的子会话分支（一律返回 reflectText），两个子会话断言红。
func TestChildReflectText(t *testing.T) {
	csHome(t)
	defer func() { now = time.Now }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "分支")
	mustRun(t, dir, "set", "A", "--status", "进行中")
	due := func(sid string) {
		f := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", sid+".reflect")
		os.MkdirAll(filepath.Dir(f), 0o777)
		os.WriteFile(f, []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o666)
	}
	top := "用宿主开会话的工具新开"

	// Codex
	for sid, tr := range map[string]string{csChild: csRollout(t, csChild, true, csParent), csTop: csRollout(t, csTop, false, "")} {
		csHook(t, "SessionStart", sid, tr, dir)
		due(sid)
		got := csHook(t, "PostToolUse", sid, tr, dir)
		if !strings.Contains(got, "定期反思") {
			t.Fatalf("%s 反思没到：%s", sid, got)
		}
		if sid == csTop && !strings.Contains(got, top) {
			t.Errorf("Codex 顶层会话的重开文字变了：%s", got)
		}
		if sid == csChild && (strings.Contains(got, top) || !strings.Contains(got, restartCodexChild)) {
			t.Errorf("Codex 子会话仍叫它自己开会话：%s", got)
		}
	}

	// Claude
	for sid, first := range map[string]string{
		"cl-child": `{"type":"derived-from","v":1,"sessionId":"cl-child","sessions":[{"type":"claude_code_session","id":"cl-parent","via":"launch","started":"cl-child"}]}`,
		"cl-top":   `{"type":"user","timestamp":"2026-12-01T13:00:00Z","message":{"content":"把 A 做完"}}`,
	} {
		tr := filepath.Join(dir, sid+".jsonl")
		os.WriteFile(tr, []byte(first+"\n"+`{"type":"user","timestamp":"2026-12-01T13:00:00Z","message":{"content":"把 A 做完"}}`+"\n"+changed), 0o666)
		claudeSession(t, dir, sid)
		due(sid)
		var out bytes.Buffer
		toolBatch(strings.NewReader(fmt.Sprintf(`{"session_id":%q,"transcript_path":%q,"cwd":%q}`, sid, tr, dir)), "", &out)
		got := out.String()
		if !strings.Contains(got, "定期反思") {
			t.Fatalf("%s 反思没到：%s", sid, got)
		}
		if strings.Contains(got, "update_goal") || strings.Contains(got, "agent-hub handoff") {
			t.Errorf("%s 收到了 Codex 专用交接命令", sid)
		}
		if sid == "cl-top" && !strings.Contains(got, top) {
			t.Errorf("Claude 顶层会话的重开文字变了：%s", got)
		}
		if sid == "cl-child" && (strings.Contains(got, top) || !strings.Contains(got, restartClaudeChild)) {
			t.Errorf("Claude 子会话仍叫它自己开会话：%s", got)
		}
	}
}

// A20e3：停了的子会话写"已停 N 分钟"并要求判达标；在跑的不写。去掉 childFeedback 的 stopped → 红。
// 判定要求只随刚停下的那一次提示发，不进复查读的清单，也不重发。
func TestStoppedChildMarked(t *testing.T) {
	csHome(t)
	before := now
	defer func() { now = before }()
	now = func() time.Time { return time.Date(2026, 12, 15, 21, 18, 0, 0, time.UTC) }
	dir := t.TempDir()
	mustRun(t, dir, "init")
	csRollout(t, csParent, false, "")
	tr := csRollout(t, csChild, true, csParent)
	csHook(t, "Stop", csChild, tr, dir)
	b, _ := json.Marshal(hookSeen{Time: time.Date(2026, 12, 15, 19, 10, 0, 0, time.UTC)})
	writeFile(hookSeenFile(csChild, "Stop"), b)
	const duty = "派人接着做，核实已接手；等外部恢复的，叫它留好接续脚本或提醒"
	trP := codexRollouts(csParent)[0]
	csHook(t, "PostToolUse", csParent, trP, dir)
	if p := childrenText(csParent); !strings.Contains(p, "仍待回复") || strings.Contains(p, "已停") || strings.Contains(p, duty) {
		t.Errorf("在跑的子会话写成已停：%s", p)
	}
	f, err := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"type":"event_msg","timestamp":"2026-12-15T20:16:00Z","payload":{"type":"turn_aborted","turn_id":"t1"}}` + "\n")
	f.Close()
	if p := childrenText(csParent); !strings.Contains(p, "，已停 62 分钟，被中断") || strings.Contains(p, duty) {
		t.Errorf("复查读的清单没写停了多久，或带了派人的要求：%s", p)
	}
	if p := csHook(t, "PostToolUse", csParent, trP, dir); !strings.Contains(p, "，已停 62 分钟") || !strings.Contains(p, duty) || !strings.Contains(p, childChanged) || strings.Contains(p, coordinatorDuty) {
		t.Errorf("子会话刚停下，没要求派人，或又把岗位发了一遍：%s", p)
	}
	if p := csHook(t, "UserPromptSubmit", csParent, trP, dir); !strings.Contains(p, "，已停 62 分钟") || strings.Contains(p, duty) {
		t.Errorf("早就停下的子会话又要求派人：%s", p)
	}
}

// 原生 task_complete / turn_aborted 能在两次协调者调用之间到达，期间没有 UserPromptSubmit。
func TestStopFeedbackPerTurn(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	parent := csRollout(t, csParent, false, "")
	logs := map[string]string{}
	for _, id := range []string{csChild, csChild2, csLate} {
		logs[id] = csRollout(t, id, true, csParent)
		csHook(t, "PostToolUse", id, logs[id], dir)
	}
	emit := func(id string, lines ...string) {
		t.Helper()
		file, err := os.OpenFile(logs[id], os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := file.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	abort := func(turn string) string {
		return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":%q}}`, turn)
	}
	same := func(turn string) {
		emit(csChild, `{"type":"event_msg","payload":{"type":"task_started"}}`,
			`{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"done"}]}}`,
			fmt.Sprintf(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":%q,"last_agent_message":"done"}}`, turn))
	}
	send := func() string { return csHook(t, "PostToolUse", csParent, parent, dir) }
	emit(csChild2, abort("old"))
	send()
	emit(csChild, abort("a"))
	mixed := csHook(t, "UserPromptSubmit", csParent, parent, dir)
	if !strings.Contains(mixed, "刚停下的子会话："+csChild+"。") || !strings.Contains(mixed, csChild2) || !strings.Contains(mixed, csLate) || strings.Contains(mixed, "分钟，被中断") || !strings.Contains(mixed, "仍待回复") {
		t.Error("未单独标明需要跟进的会话", mixed)
	}
	input := jsonBody(map[string]string{"cwd": dir, "session_id": csChild, "transcript_path": logs[csChild]})
	if err := codexHookSeen("UserPromptSubmit", strings.NewReader(input), dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := send(); !strings.Contains(got, csChild) || strings.Contains(got, "刚停下的子会话") {
		t.Error("直接打字应通知主会话，不能把同一次中断当成新停工", got)
	}
	emit(csChild, abort("b"))
	if !strings.Contains(send(), "被中断") {
		t.Error("第二次中断被吞")
	}
	same("c")
	send()
	same("d")
	if !strings.Contains(send(), "done") || strings.Contains(send(), csChild) {
		t.Error("相同答复的新一轮必须送达一次")
	}
	if err := writeFile(successorFile(csChild2), []byte(csLate)); err != nil {
		t.Fatal(err)
	}
	emit(csChild2, `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"x","error":{"message":"400"}}}`)
	if got := send(); !strings.Contains(got, "已登记接任者") || strings.Contains(got, "刚停下的子会话") {
		t.Error("已有接任者时又要求派人", got)
	}
	emit(csChild, abort("e"))
	const n = 8
	start := make(chan struct{})
	results := make(chan string, n)
	for range n {
		go func() { <-start; results <- coordinationUpdate(csParent, "", false) }()
	}
	close(start)
	var count int
	for range n {
		if strings.Contains(<-results, "刚停下的子会话") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("同一结束事件并发提醒 %d 次", count)
	}
}

// 子会话的进度只在主会话查看清单时摘录，不推给它，也不当成停工；换轮、交接后不沿用旧进度。
func TestChildProgressFeedback(t *testing.T) {
	csHome(t)
	root := t.TempDir()
	mustRun(t, root, "init")
	parent := csRollout(t, csParent, false, "")
	child := csRollout(t, csChild, true, csParent)
	csHook(t, "PostToolUse", csChild, child, root)
	poll := func() string { return csHook(t, "PostToolUse", csParent, parent, root) }
	poll()
	emit := func(rows ...string) {
		t.Helper()
		f, err := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(strings.Join(rows, "\n") + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	message := func(text string) string {
		return fmt.Sprintf(`{"type":"response_item","payload":{"type":"message","role":"assistant","status":"completed","phase":"commentary","content":[{"type":"output_text","text":%q}]}}`, text)
	}
	const start = `{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`
	const news = "第二章写完，在核数据出处"
	emit(start, message("旧进度"), message(news),
		strings.Replace(message("工具"), `"message"`, `"function_call_output"`, 1),
		strings.Replace(message("用户"), `"assistant"`, `"user"`, 1),
		strings.Replace(message("未发出"), `"completed"`, `"in_progress"`, 1))
	if got := poll(); strings.Contains(got, csChild) {
		t.Errorf("进度挤进了主会话：%s", got)
	}
	if got := childrenText(csParent); !strings.Contains(got, news) || strings.Contains(got, "旧进度") || strings.Contains(got, "已停") {
		t.Errorf("清单缺最新进度，或误判停工：%s", got)
	}
	emit(start)
	if got := childrenText(csParent); strings.Contains(got, news) {
		t.Error("新一轮沿用旧进度", got)
	}
	emit(message(news))
	if err := writeFile(successorFile(csChild), []byte(csChild2)); err != nil {
		t.Fatal(err)
	}
	if got := poll() + childrenText(csParent); strings.Contains(got, news) {
		t.Error("已交接的旧进度仍送达", got)
	}
}

func TestNestedCoordination(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mid := csRollout(t, csChild, true, csParent)
	csHook(t, "PostToolUse", csChild, mid, dir)
	leaf := csRollout(t, csChild2, true, csChild)
	csHook(t, "PostToolUse", csChild2, leaf, dir)
	got := csHook(t, "SessionStart", csChild, mid, dir)
	if !strings.Contains(got, mainLink(csParent)) || !strings.Contains(got, "岗位：监督和协调") || strings.Contains(got, "[agent-hub 主协调]") {
		t.Errorf("中间层应协调下级并保留顶层入口：%s", got[:min(len(got), 650)])
	}
	if strings.Contains(csHook(t, "SessionStart", csChild2, leaf, dir), "[agent-hub 主协调]") {
		t.Fatal("末级被当成主入口")
	}
}

// 主会话按"名下有子会话"收到岗位（A20e5）。给正在跑的子会话发话、用户又没有新话时，当场提醒；
// 用户刚说过话、子会话停着、发给别的会话、调别的工具，都不提醒。只提醒，不拦。
func TestCoordinatorDuty(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	parent, child := csRollout(t, csParent, false, ""), csRollout(t, csChild, true, csParent)
	csHook(t, "PostToolUse", csChild, child, dir)
	if got := csHook(t, "SessionStart", csParent, parent, dir); !strings.Contains(got, coordinatorDuty) {
		t.Errorf("主会话没收到岗位：%s", got)
	}
	if got := csHook(t, "SessionStart", csChild, child, dir); strings.Contains(got, coordinatorDuty) {
		t.Error("子会话收到了主会话的岗位")
	}
	emit := func(line string) {
		f, err := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.WriteString(line + "\n")
	}
	const running = `{"type":"event_msg","payload":{"type":"task_started"}}`
	send := func(tool, to string) bool {
		t.Helper()
		var out bytes.Buffer
		if err := codexHook("PostToolUse", strings.NewReader(jsonBody(map[string]any{"cwd": dir, "session_id": csParent, "transcript_path": parent,
			"tool_name": tool, "tool_input": map[string]any{"threadId": to, "message": "核一下"}})), dir, &out); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(out.String(), "[agent-hub 发话]")
	}
	user := func() {
		time.Sleep(20 * time.Millisecond)
		if err := codexHookSeen("UserPromptSubmit", strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": csParent, "transcript_path": parent})), dir, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	const tool = "mcp__codex_app__send_message_to_thread"
	emit(running)
	emit(`{"type":"response_item","payload":{"type":"function_call_output","name":"send_message_to_thread","output":"<input>核对</input>"}}`)
	user()
	for _, tc := range []struct {
		name, tool, to string
		before         func()
		want           bool
	}{
		{"用户刚说过话", tool, csChild, nil, false},
		{"用户没有新话又发", tool, csChild, nil, true},
		{"别的工具", "mcp__codex_app__read_thread", csChild, nil, false},
		{"不是名下的会话", tool, csTop, nil, false},
		{"用户又说了话", tool, csChild, user, false},
		{"子会话停了，收到话就开跑", tool, csChild, func() {
			emit(`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"a"}}`)
			csHook(t, "PostToolUse", csParent, parent, dir)
			emit(running)
		}, false},
		{"开跑以后又发", tool, csChild, nil, true},
		{"结束但没有最终文字", tool, csChild, func() { emit(`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":null}}`) }, false},
	} {
		if tc.before != nil {
			tc.before()
		}
		if got := send(tc.tool, tc.to); got != tc.want {
			t.Errorf("%s：提醒=%v，应为 %v", tc.name, got, tc.want)
		}
	}
}

// 用户在同组别的会话说的话，按时间送进本会话的停下复核和中途复查材料（A21b12d3）。
// 主会话、已归档的兄弟会话、被换掉的前任都算；本会话自己的、别的组的不算；没有主会话的会话不多出这一节。
func TestGroupSaid(t *testing.T) {
	home := csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	logs := map[string]string{}
	for _, id := range []string{csParent, csChild, csChild2, csLate, csTop} {
		parent := csParent
		if id == csParent || id == csTop || id == csLate {
			parent = ""
		}
		logs[id] = csRollout(t, id, parent != "", parent)
		if parent != "" {
			csHook(t, "PostToolUse", id, logs[id], dir)
		}
	}
	say := func(id, text string, at int) {
		t.Helper()
		old := now
		now = func() time.Time { return time.Date(2026, 12, 12, 12, at, 0, 0, time.UTC) }
		defer func() { now = old }()
		body := jsonBody(map[string]string{"cwd": dir, "session_id": id, "transcript_path": logs[id], "prompt": text})
		if err := codexHook("UserPromptSubmit", strings.NewReader(body), dir, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	say(csChild2, "表格别再手工对了", 3)
	say(csParent, "## Referenced chats with Codex:\n"+strings.Repeat("引用", 200)+"\n## My request:\n报告先交第一章", 1)
	say(csChild, "本会话自己的话", 2)
	say(csTop, "别的组的话", 4)
	say(csParent, "改了，\n先交第二章", 5)
	say(csLate, "前任会话里说的", 0)
	writeFile(successorFile(csLate), []byte(csChild2))
	arch := filepath.Join(home, "CODEX_HOME", "archived_sessions")
	os.MkdirAll(arch, 0o777)
	for _, id := range []string{csChild2, csParent} {
		os.Rename(logs[id], filepath.Join(arch, filepath.Base(logs[id])+".zst"))
	}

	// 提问框里打的字不触发 UserPromptSubmit，下一次调工具时补记，不重复。
	f, _ := os.OpenFile(logs[csLate], os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(codexQuestionReply + "\n")
	f.Close()
	csHook(t, "PostToolUse", csLate, logs[csLate], dir)
	csHook(t, "Stop", csLate, logs[csLate], dir)
	if b := readFile(t, saidFile(csLate)); strings.Count(b, "example.org/stock") != 2 || !strings.Contains(b, "题干是代理写的") {
		t.Errorf("提问框的答复没记，或记了两次：%s", b)
	}

	var out bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", logs[csChild], "--session", csChild}, "", &out); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, filepath.Join(hubHome(), "sessions", csChild+".review.md"))
	if s := readFile(t, wordsFile(csChild)); !strings.Contains(s, groupSaid(csChild, logs[csChild])) || groupSaid(csChild, logs[csChild]) == "" {
		t.Errorf("给新代理的原话缺他在同组别的会话说的：%s", s)
	}
	last := -1
	for _, want := range []string{"前任会话里说的", "报告先交第一章", "表格别再手工对了", "会话 " + csParent + "：改了， 先交第二章"} {
		i := strings.Index(got, want)
		if i <= last {
			t.Errorf("缺 %q，或没按时间排：%s", want, got)
		}
		last = i
	}
	if s := groupSaid(csChild, ""); strings.Contains(s, "本会话自己的话") || strings.Contains(s, "别的组的话") || strings.Contains(s, "引用") {
		t.Errorf("混进了自己的或别组的话：%s", s)
	}
	// 记录换段后，前段打的字不在来源索引里：列换段以前的，不列以后的。没换段的不列。
	seg := filepath.Join(t.TempDir(), "rollout-2026-12-12T20-00-00-"+csChild+"_"+csTop+".jsonl")
	writeFile(seg, []byte(`{"timestamp":"`+now().Add(time.Hour).UTC().Format(time.RFC3339)+`","type":"session_meta","payload":{}}`+"\n"))
	if s := groupSaid(csChild, seg); !strings.Contains(s, "本会话更早打的字") || !strings.Contains(s, "本会话自己的话") {
		t.Errorf("换段后丢了前段原话：%s", s)
	}
	writeFile(seg, []byte(`{"timestamp":"2020-01-01T00:00:00Z","type":"session_meta","payload":{}}`+"\n"))
	if s := groupSaid(csChild, seg); strings.Contains(s, "本会话自己的话") {
		t.Errorf("把本段的话又列一遍：%s", s)
	}
	if !segmentStart(logs[csChild], csChild).IsZero() {
		t.Error("没换段的当成了分段")
	}
	if s := groupSaid(csTop, ""); s != "" {
		t.Errorf("没有主会话的会话多出一节：%s", s)
	}
	mustRun(t, dir, "new", "-", "写报告")
	mustRun(t, dir, "set", "A", "--status", "进行中")
	writeFile(filepath.Join(hubHome(), "sessions", csChild+".reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)))
	csHook(t, "PostToolUse", csChild, logs[csChild], dir)
	if s := readFile(t, filepath.Join(hubHome(), "sessions", csChild+".digest.md")); !strings.Contains(s, "先交第二章") {
		t.Errorf("中途复查的摘要没带：%s", s)
	}
}

func TestEarlierRolloutSources(t *testing.T) {
	for _, task := range []string{"报告附原始数据", "网页保留导航栏"} {
		csHome(t)
		first := csRollout(t, csChild, false, "")
		other := csRollout(t, csChild2, false, "")
		segment := func(hour int) string {
			file := filepath.Join(filepath.Dir(first), fmt.Sprintf("rollout-2026-12-12T%d-00-00-%s_%s.jsonl", hour, csChild, csTop))
			if err := writeFile(file, []byte(fmt.Sprintf("{\"timestamp\":\"2026-12-12T%d:00:00Z\",\"type\":\"session_meta\"}\n", hour))); err != nil {
				t.Fatal(err)
			}
			return file
		}
		earlier, current, later := segment(19), segment(20), segment(21)
		if err := writeFile(earlier, []byte(strings.Replace(codexCorrection, "还差两项，请接着做完", task, 1))); err != nil {
			t.Fatal(err)
		}
		got := groupSaid(csChild, current)
		if !strings.Contains(got, first) || !strings.Contains(got, earlier) {
			t.Errorf("%s 缺前段来源：%q", task, got)
		}
		for _, unwanted := range []string{task, other, current, later} {
			if strings.Contains(got, unwanted) {
				t.Errorf("混入 %q：%s", unwanted, got)
			}
		}
		if got := groupSaid(csChild, first); got != "" {
			t.Errorf("首段误列来源：%s", got)
		}
	}
}

func TestRememberAnswers(t *testing.T) {
	csHome(t)
	const start = `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	const reply = `{"type":"response_item","timestamp":"2026-12-01T17:02:00.000Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<send_user_message_question_reply>[{\"questionItemId\":\"[\\\"request_user_input_async\\\",\\\"q\\\",0]\",\"question\":\"范围？\",\"answer\":\"第一章\"},{\"questionItemId\":\"[\\\"request_user_input_async\\\",\\\"q\\\",1]\",\"question\":\"时间？\",\"answer\":\"周三\"}]</send_user_message_question_reply>"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`
	for _, tc := range []struct{ sid, a, b string }{
		{csParent, "第一章", "周三"},
		{csChild, "导航栏", "周五"},
	} {
		p := csRollout(t, tc.sid, false, "")
		add := func(lines string) {
			t.Helper()
			f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString(lines); err != nil {
				t.Fatal(err)
			}
		}
		current := strings.NewReplacer("第一章", tc.a, "周三", tc.b).Replace(reply)
		add(start + codexQuestionReply + "\n" + start + current + "\n" +
			`{"type":"response_item","payload":{"type":"function_call_output","output":"` + strings.Repeat("x", 300<<10) + `"}}` + "\n")
		rememberAnswers(csLate, p)
		if _, err := os.Stat(saidFile(csLate)); !os.IsNotExist(err) {
			t.Fatal("串入其他会话")
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rememberAnswers(tc.sid, p)
			}()
		}
		wg.Wait()
		check := func(count int) {
			t.Helper()
			got := readFile(t, saidFile(tc.sid))
			if strings.Count(got, "\n") != count || strings.Count(got, tc.a) != 1 || strings.Count(got, tc.b) != 1 {
				t.Fatalf("答复遗漏、重复或混入旧轮：%s", got)
			}
		}
		check(2)
		writeFile(childrenFile(csTop), []byte(jsonBody([]childRecord{{Session: tc.sid}})))
		orig := readFile(t, saidFile(tc.sid))
		writeFile(saidFile(tc.sid), []byte(orig+orig))
		if got := groupSaid(csTop, ""); strings.Count(got, tc.a) != 1 || strings.Count(got, tc.b) != 1 {
			t.Fatalf("旧记录重复投递：%s", got)
		}
		writeFile(saidFile(tc.sid), []byte(orig))
		// 重播与非用户来源不补。半行等下次写完，期间跨轮也不丢。
		add(current + "\n" + strings.Replace(codexQuestionReply, `"type":"user"`, `"type":"hook"`, 1) + "\n" +
			strings.Replace(codexQuestionReply, "response_item", "event_msg", 1) + "\n" + codexQuestionReply[:80])
		rememberAnswers(tc.sid, p)
		check(2)
		add(codexQuestionReply[80:] + "\n" + start)
		rememberAnswers(tc.sid, p)
		check(3)
	}
}

func TestGroupSaidDuringHandoff(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "交接")
	for _, id := range []string{csChild, csChild2} {
		csHook(t, "PostToolUse", id, csRollout(t, id, true, csParent), dir)
	}
	mustRun(t, dir, "handoff", "A", csLate, "--thread", csChild)
	old := now
	defer func() { now = old }()
	now = func() time.Time { return time.Date(2026, 12, 12, 12, 5, 47, 0, time.UTC) }
	rememberSaid(csLate, "## Referenced chats with Codex:\r\n"+strings.Repeat("引用", 200)+"\r\n## My request:\r\n先恢复订单查询")
	rememberSaid(csChild2, "报告改成两章")
	rememberSaid(csTop, "其他组")
	for id, want := range map[string]string{csParent: "先恢复订单查询", csChild2: "先恢复订单查询", csLate: "报告改成两章"} {
		s := groupSaid(id, "")
		if !strings.Contains(s, want) || !strings.Contains(s, "12:05:47") || strings.Contains(s, "其他组") || strings.Contains(s, "*.said.jsonl") || strings.Contains(s, "引用") {
			t.Errorf("%s 拿到的更正或范围有误：%s", id, s)
		}
	}
}

// A parent waiting for a delegated task can finish its own turn before the worker.
func TestNestedTimer(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mid := csRollout(t, csChild, true, csParent)
	leaf := csRollout(t, csChild2, true, csChild)
	csHook(t, "PostToolUse", csChild, mid, dir)
	raw := jsonBody(map[string]string{"cwd": dir, "session_id": csChild2, "transcript_path": leaf})
	if err := codexHookSeen("PostToolUse", strings.NewReader(raw), dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	appendEvent := func(path, event string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := fmt.Fprintln(f, event); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(leaf, `{"type":"event_msg","payload":{"type":"task_started"}}`)
	appendEvent(mid, `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"等待网页更新"}]}}`)
	appendEvent(mid, `{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"等待网页更新"}}`)
	if !childrenRunning(csParent, stopWaitMax) {
		t.Error("等待中的主会话看不到仍在执行的下级")
	}
	if got := timerNotice(csParent, false); !strings.Contains(got, "automation_update") {
		t.Errorf("中间层已停，下级还在执行，漏建提醒：%s", got)
	}
	timer := filepath.Join(os.Getenv("CODEX_HOME"), "automations", "a", "automation.toml")
	os.MkdirAll(filepath.Dir(timer), 0700)
	if err := os.WriteFile(timer, []byte(fmt.Sprintf("kind = \"heartbeat\"\nstatus = \"ACTIVE\"\nprompt = %q\ntarget_thread_id = %q\n", timerMark+"检查", csParent)), 0600); err != nil {
		t.Fatal(err)
	}
	if got := timerIdle(csParent); got != "" {
		t.Errorf("下级还在执行却提示全停：%s", got)
	}
	appendEvent(leaf, `{"type":"event_msg","payload":{"type":"turn_aborted"}}`)
	if got := timerIdle(csParent); !strings.Contains(got, "用户叫停") || !strings.Contains(got, "问他（定时轮用 NOTIFY），附文件链接") {
		t.Errorf("最后一个下级中断后漏报：%s", got)
	}
	// 提醒每次叫醒都要说，不能只说头一次；同一轮续跑里不重复；暂停以后不说。
	stop := func(active bool) string {
		var out bytes.Buffer
		raw := jsonBody(map[string]any{"session_id": csParent, "transcript_path": filepath.Join(dir, "none.jsonl"), "stop_hook_active": active})
		if err := stopHook("codex", []byte(raw), dir, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for i, active := range []bool{false, true, false} {
		if got := stop(active); strings.Contains(got, "做法不行就换没试过的") == active {
			t.Errorf("第 %d 次结束，续跑 %v：%s", i+1, active, got)
		}
	}
	// Codex 把久停的会话压成 .zst：读不到记录不能当成还在跑，否则"全停"永远不成立（A20e3a）。
	if err := os.Rename(leaf, leaf+".zst"); err != nil {
		t.Fatal(err)
	}
	if childrenRunning(csParent, 0) || stop(false) == "{}\n" {
		t.Error("只剩压缩记录的下级还算在跑")
	}
	b, _ := os.ReadFile(timer)
	os.WriteFile(timer, bytes.Replace(b, []byte("ACTIVE"), []byte("PAUSED"), 1), 0600)
	if got := stop(false); got != "{}\n" {
		t.Errorf("暂停以后还催：%s", got)
	}
}

// A20e6：有子会话在跑、又没有宿主的定时提醒时，要主会话建一个；建好以后不再出现。子会话都停了还开着，提一次。
func TestTimerNotice(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	child := csRollout(t, csChild, true, csParent)
	parent := csRollout(t, csParent, false, "")
	emit := func(line string) {
		f, _ := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0o600)
		f.WriteString(line + "\n")
		f.Close()
	}
	toml := func(kind, status, target, prompt string) {
		d := filepath.Join(os.Getenv("CODEX_HOME"), "automations", "a")
		os.MkdirAll(d, 0o777)
		os.WriteFile(filepath.Join(d, "automation.toml"), []byte(fmt.Sprintf("version = 1\nkind = %q\nname = \"检查\"\nprompt = %q\nstatus = %q\ntarget_thread_id = %q\n", kind, prompt, status, target)), 0o600)
	}
	if got := timerOnce(csParent, "Stop"); got != "" {
		t.Fatalf("没有子会话也要定时提醒：%s", got)
	}
	var opened bytes.Buffer
	if err := codexHook("PostToolUse", strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": csParent, "transcript_path": parent, "tool_name": "mcp__codex_app__create_thread"})), dir, &opened); err != nil || !strings.Contains(opened.String(), "automation_update") {
		t.Errorf("刚开出子会话、还没登记时没提醒：%s %v", opened.String(), err)
	}
	// 照提示建好了、子会话还没登记：不能叫它删掉。
	toml("heartbeat", "ACTIVE", csParent, timerMark+"核进度")
	if got := csHook(t, "PostToolUse", csParent, parent, dir) + timerIdle(csParent); strings.Contains(got, "定时兜底") {
		t.Errorf("刚建好就提醒：%s", got)
	}
	for _, task := range []string{"核对报告", "核对网页"} {
		mixed := task + "\r\n" + timerMark + "核进度"
		toml("heartbeat", "ACTIVE", csParent, mixed)
		if !hasTimer(csParent) || timerNotice(csParent, true) != "" {
			t.Errorf("%s：前置说明导致重复建提醒", task)
		}
		toml("heartbeat", "PAUSED", csParent, mixed)
		if got := timerNotice(csParent, true); !strings.Contains(got, "有授权才恢复") || hasTimer(csParent) {
			t.Errorf("%s：暂停仍应核对授权，实际 %s", task, got)
		}
		for _, prompt := range []string{task + "里引用" + timerMark, task + "\n> " + timerMark} {
			toml("heartbeat", "ACTIVE", csParent, prompt)
			if hasTimer(csParent) {
				t.Errorf("将引用当成监督：%q", prompt)
			}
		}
		toml("heartbeat", "ACTIVE", csChild, mixed)
		if hasTimer(csParent) {
			t.Errorf("%s：误认其他会话的提醒", task)
		}
	}
	os.RemoveAll(filepath.Join(os.Getenv("CODEX_HOME"), "automations"))
	// 没人打字的子会话，登记那一刻拿到主会话入口和主动汇报的要求，只给一次。
	if got := csHook(t, "PostToolUse", csChild, child, dir); !strings.Contains(got, mainLink(csParent)) || !strings.Contains(got, "主动向主会话报") || !strings.Contains(got, "按目标定汇报计划") {
		t.Errorf("子会话没收到汇报要求：%s", got)
	}
	if got := csHook(t, "PostToolUse", csChild, child, dir); strings.Contains(got, "主动向主会话报") {
		t.Errorf("汇报要求每次工具都送：%s", got)
	}
	os.Remove(filepath.Join(hubHome(), "sessions", csChild+".main"))
	if got := csHook(t, "PostToolUse", csChild, child, dir); !strings.Contains(got, "主动向主会话报") {
		t.Errorf("升级前已登记的子会话没收到：%s", got)
	}
	// 主会话待在同一轮里，没有新输入，也要在下一次调工具时收到；情况没变不再送。
	if got := csHook(t, "PostToolUse", csParent, parent, dir); strings.Count(got, "automation_update") != 1 {
		t.Errorf("第一次送岗位时没带，或送了两遍：%s", got)
	}
	os.Remove(filepath.Join(hubHome(), "sessions", csParent+".timer-PostToolUse")) // 像升级前就有岗位的主会话
	if got := csHook(t, "PostToolUse", csParent, parent, dir); strings.Count(got, "automation_update") != 1 {
		t.Errorf("待在同一轮里没收到：%s", got)
	}
	if got := csHook(t, "PostToolUse", csParent, parent, dir); strings.Contains(got, "automation_update") {
		t.Errorf("每次调工具都送：%s", got)
	}
	// 正文存进宿主后每次醒来都读它。写成"结束就删"，各路受阻、没做成也会被删（A20e3a）。
	if got := csHook(t, "UserPromptSubmit", csParent, parent, dir); !strings.Contains(got, "automation_update") || !strings.Contains(got, "全做成、整项已接手或用户叫停才删") {
		t.Errorf("没提醒建定时，或删除条件不对：%s", got)
	}
	for _, bad := range [][4]string{{"cron", "ACTIVE", csParent}, {"heartbeat", "PAUSED", csParent}, {"heartbeat", "ACTIVE", csChild2}, {"heartbeat", "ACTIVE", csParent, "每天核对订单"}} {
		toml(bad[0], bad[1], bad[2], cmp.Or(bad[3], timerMark+"核进度"))
		if got := timerNotice(csParent, false); !strings.Contains(got, "automation_update") {
			t.Errorf("%v 不算本会话的定时提醒：%s", bad, got)
		}
	}
	var out bytes.Buffer
	if err := codexHook("Stop", strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": csParent, "transcript_path": parent})), dir, &out); err != nil || !strings.Contains(out.String(), "automation_update") {
		t.Errorf("结束一轮时没拦：%s %v", out.String(), err)
	}
	if got := timerOnce(csParent, "Stop"); got != "" {
		t.Errorf("同一种情况拦了两次：%s", got)
	}
	toml("heartbeat", "ACTIVE", csParent, timerMark+"核进度")
	if got := csHook(t, "UserPromptSubmit", csParent, parent, dir); strings.Contains(got, "定时兜底") {
		t.Errorf("建好了还提醒：%s", got)
	}
	// 暂停的原提醒仍在，另建一个会绕过暂停，且留下两条任务。
	toml("heartbeat", "PAUSED", csParent, timerMark+"核进度")
	if got := timerNotice(csParent, false); !strings.Contains(got, "授权") || !strings.Contains(got, "恢复") || strings.Contains(got, "建 ") {
		t.Errorf("已有暂停提醒，仍建议新建：%s", got)
	}
	// 旧提醒仍在投递。不能重建、改用户提醒或每次调工具都要求更新。
	const oldRule = "全部结束就删掉本提醒。"
	toml("heartbeat", "ACTIVE", csParent, "整理报告，"+oldRule)
	if got := timerNotice(csParent, false); strings.Contains(got, "只改") || !strings.Contains(got, "automation_update") {
		t.Errorf("把普通任务当成兜底：%s", got)
	}
	toml("heartbeat", "ACTIVE", csParent, timerMark+" 核子会话有没有跑偏目标、到点没报、停了没人接；"+oldRule+"保留报告要求。")
	if got := csHook(t, "PostToolUse", csParent, parent, dir); !strings.Contains(got, "automation_update") || !strings.Contains(got, "只改") || !strings.Contains(got, "全做成") || !strings.Contains(got, "用户叫停") {
		t.Errorf("旧提醒仍按停工删除，未要求只更新删除条件：%s", got)
	}
	if got := csHook(t, "PostToolUse", csParent, parent, dir); strings.Contains(got, "automation_update") {
		t.Errorf("旧提醒重复通知：%s", got)
	}
	toml("heartbeat", "ACTIVE", csParent, timerMark+"核进度")
	if got := csHook(t, "PostToolUse", csParent, parent, dir); strings.Contains(got, "automation_update") {
		t.Errorf("正常提醒仍要改：%s", got)
	}
	emit(`{"timestamp":"2026-12-12T12:09:59Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"做完了"}]}}`)
	emit(`{"timestamp":"2026-12-12T12:10:00Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"做完了"}}`)
	if got := timerIdle(csParent); !strings.Contains(got, "全做成、整项已接手或用户叫停才删它") {
		t.Errorf("子会话都停了，没提醒删定时：%s", got)
	}
	// 子会话交接走以后，旧主会话自己的提醒也要删。
	os.Remove(childrenFile(csParent))
	writeFile(successorFile(csParent), []byte(csLate))
	if got := timerIdle(csParent); !strings.Contains(got, "已交接，删掉") || strings.Contains(got, "派人") {
		t.Errorf("子会话转走后没提醒删定时：%s", got)
	}
	// 接任者还没开工：不能先删提醒，它断了要靠提醒叫醒本会话重派。
	b, _ := json.Marshal([]restartRecord{{Session: csParent, Next: csLate, Root: dir, Node: "A"}})
	writeFile(restartFile(csParent), b)
	if got := timerIdle(csParent); got != "" {
		t.Errorf("接任者没开工就叫删提醒：%s", got)
	}
	os.Remove(restartFile(csParent))
	toml("heartbeat", "ACTIVE", csParent, "每周账目")
	if got := timerNotice(csParent, false); got != "" {
		t.Errorf("要删用户自己的定时提醒：%s", got)
	}
}

// A20e6：子会话发来的汇报、主会话自己的兜底提醒都不是新要求：不进清单，不当委派，不清掉"动了手"。别的会话转来的和别的定时任务照旧。
func TestFollowUpIsNotRequest(t *testing.T) {
	relay := func(from, text string) string {
		return jsonBody(map[string]any{"timestamp": "2026-12-12T12:20:00Z", "type": "response_item", "payload": map[string]any{"type": "function_call_output", "name": "send_message_to_thread",
			"output": "<codex_delegation> <source_thread_id>" + from + "</source_thread_id> <input>" + text + "</input> </codex_delegation>"}})
	}
	beat := func(text string) string {
		return jsonBody(map[string]any{"timestamp": "2026-12-12T12:20:00Z", "type": "response_item", "payload": map[string]any{"type": "function_call_output", "namespace": "agent", "name": "automation_run",
			"output": "<heartbeat>\n<automation_id>a</automation_id>\n<instructions>" + text + "</instructions>\n</heartbeat>"}})
	}
	edit := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"a.md":{"type":"update"}}}}}`
	for _, tc := range []struct {
		name, row, text string
		opens           bool
	}{
		{"子会话汇报", relay(csChild, "第三章写完，晚十分钟"), "晚十分钟", false},
		{"下级报告进展", relay(csChild2, "第三章已审校"), "第三章已审校", false},
		{"下级网页进展", relay(csChild2, "首页已排版"), "首页已排版", false},
		{"独立报告要求", relay(csLate, "补上第四章"), "补上第四章", true},
		{"兜底提醒", beat(timerMark + "核各路有没有跑偏"), "核各路有没有跑偏", false},
		{"引用标记", beat("报告提到" + timerMark), "报告提到", true},
		{"引用段落", beat("网页举例\n> " + timerMark), "网页举例", true},
		{"别的会话的要求", relay(csLate, "改成三栏"), "改成三栏", true},
		{"别的定时任务", beat("每天核对订单"), "每天核对订单", true},
	} {
		tr := codexTranscript(t, codexCorrection, relay(csTop, "改成两栏"), edit, tc.row)
		csHome(t)
		os.MkdirAll(filepath.Dir(childrenFile(csParent)), 0o777)
		writeFile(childrenFile(csParent), []byte(jsonBody([]childRecord{{Session: csChild}})))
		writeFile(childrenFile(csChild), []byte(jsonBody([]childRecord{{Session: csChild2}})))
		scan, err := reviewScan("codex", tr, csParent)
		must := scan.must
		if err != nil || slices.Contains(must, 4) != tc.opens || !tc.opens && !slices.Contains(must, 2) {
			t.Errorf("%s：清单 %v %v", tc.name, must, err)
		}
		if st, _ := codexTurnState(tr, csParent); st.acted == tc.opens {
			t.Errorf("%s：动了手 %v", tc.name, st.acted)
		}
		if got := codexDigest(tr, csParent); strings.Contains(got, tc.text) != tc.opens || !strings.Contains(got, "改成两栏") {
			t.Errorf("%s：中途复查摘要 %s", tc.name, got)
		}
	}
	for _, task := range []string{"先核对报告", "先核对网页"} {
		csHome(t)
		note := task + "\n" + timerMark + "核对进度\n保留原件"
		tr := codexTranscript(t, codexCorrection, edit, beat(note), beat(note))
		scan, err := reviewScan("codex", tr, csParent)
		if err != nil || !slices.Equal(scan.must, []int{1}) || !scan.all[1] {
			t.Errorf("%s：监督挤掉用户要求，清单 %v，错误 %v", task, scan.must, err)
		}
		if st, _ := codexTurnState(tr, csParent); !st.acted || !st.reported {
			t.Errorf("%s：监督冲掉本轮动作", task)
		}
		if strings.Contains(scan.records, task) || !strings.Contains(scan.records, "a.md") {
			t.Errorf("%s：重复记录提醒，或漏掉实际操作", task)
		}
		for _, got := range []string{scan.sources, codexDigest(tr, csParent)} {
			if strings.Count(got, note) != 1 {
				t.Errorf("%s：混合提醒正文丢失或重复", task)
			}
		}
		user := strings.Replace(codexCorrection, `"还差两项，请接着做完。\n"`, jsonBody(note), 1)
		tr = codexTranscript(t, codexCorrection, edit, user)
		if scan, err := reviewScan("codex", tr, csParent); err != nil || !scan.all[3] || !slices.Contains(scan.must, 3) || !strings.Contains(scan.sources, note) {
			t.Errorf("%s：用户正文被当作提醒", task)
		}
	}
}

// 子会话在跑、兜底提醒开着，复核判"继续"只拦一次，主会话才能结束一轮，提醒才进得来（A20e6）。
func TestStopWhileWatchingChildren(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	child := csRollout(t, csChild, true, csParent)
	parent := csRollout(t, csParent, false, "")
	csHook(t, "PostToolUse", csChild, child, dir)
	writeFile(hookSeenFile(csChild, "PostToolUse"), []byte(jsonBody(hookSeen{Time: now()})))
	timer := filepath.Join(os.Getenv("CODEX_HOME"), "automations", "a", "automation.toml")
	os.MkdirAll(filepath.Dir(timer), 0o777)
	on := []byte(fmt.Sprintf("kind = \"heartbeat\"\nprompt = %q\nstatus = \"ACTIVE\"\ntarget_thread_id = %q\n", timerMark+"核进度", csParent))
	os.WriteFile(timer, on, 0o600)
	// 等待期间只查进度可以停。改了文件，即使随后只查进度，也要复核。
	log := reviewRoundWriter(t, parent, csParent)(codexCorrection+"\n", "继续\n- 第 1 行：未做｜等子会话")
	stop := func(extra string) string {
		t.Helper()
		if err := os.WriteFile(parent, []byte(log+extra), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		raw := jsonBody(map[string]any{"session_id": csParent, "transcript_path": parent, "stop_hook_active": extra != ""})
		if err := stopHook("codex", []byte(raw), dir, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	poll := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","exit_code":0}}}`
	only := strings.TrimSpace(stopWaitText)
	if got := stop(""); !strings.Contains(got, only) {
		t.Fatalf("没说只等下级时可以结束：%s", got)
	}
	if got := stop(poll); strings.Contains(got, "block") {
		t.Errorf("只查进度也要求重派：%s", got)
	}
	for _, path := range []string{"report.md", "index.html"} {
		edit := fmt.Sprintf(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","changes":[{"path":"%s"}]}}}`, path)
		if got := stop(edit + "\n" + poll); !strings.Contains(got, stopActText) {
			t.Errorf("等待期间改了 %s，没叫它比：%s", path, got)
		}
		os.Remove(filepath.Join(hubHome(), "sessions", csParent+".stop.json"))
		stop("")
	}

	turn := stopTurn{round: 5, acted: true, actedAt: 10, check: stopCheck{path: "/root/x", completed: true, verdict: "继续"}}
	if got := stopReason("codex", csParent, parent, turn); !strings.Contains(got, stopActText) || !strings.Contains(got, only) {
		t.Fatalf("第一次应叫它比，只等下级就结束：%s", got)
	}
	turn.actedAt = 20 // 查过子会话，又停
	if got := stopReason("codex", csParent, parent, turn); got != "" {
		t.Errorf("只剩等子会话还拦：%s", got)
	}
	realNow := now
	now = func() time.Time { return realNow().Add(2 * stopWaitMax) }
	if got := stopReason("codex", csParent, parent, turn); !strings.Contains(got, stopActText) || strings.Contains(got, only) {
		t.Errorf("子会话很久没活动，还当它在跑：%s", got)
	}
	now = realNow
	os.Remove(filepath.Join(hubHome(), "sessions", csParent+".stop.json"))
	stopReason("codex", csParent, parent, turn)
	os.Remove(timer)
	turn.actedAt = 25
	if got := stopReason("codex", csParent, parent, turn); !strings.Contains(got, stopActText) {
		t.Errorf("没有兜底提醒，又动过手，没叫它比：%s", got)
	}
	os.WriteFile(timer, on, 0o600)
	f, _ := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"timestamp":"2026-12-12T12:09:59Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"做完了"}]}}` + "\n" +
		`{"timestamp":"2026-12-12T12:10:00Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"做完了"}}` + "\n")
	f.Close()
	os.Remove(filepath.Join(hubHome(), "sessions", csParent+".stop.json"))
	stopReason("codex", csParent, parent, turn)
	turn.actedAt = 30
	if got := stopReason("codex", csParent, parent, turn); !strings.Contains(got, stopActText) || strings.Contains(got, only) {
		t.Errorf("子会话都停了，没叫它比：%s", got)
	}
	if got := stopReason("codex", csParent, parent, turn); !strings.Contains(got, stopIdleText) {
		t.Errorf("比过没接着做，下级也停了，应要求有人核：%s", got)
	}
}

func TestNestedCoordinatorHandoff(t *testing.T) {
	csHome(t)
	realPause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = realPause }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "分支")
	csRollout(t, csTop, false, "")
	parent := csRollout(t, csParent, true, csTop)
	leaf := csRollout(t, csChild, true, csParent)
	var out bytes.Buffer
	raw := jsonBody(map[string]string{"cwd": dir, "session_id": csParent, "transcript_path": parent, "tool_name": "mcp__codex_app__create_thread"})
	if err := codexHook("PostToolUse", strings.NewReader(raw), dir, &out); err != nil || !strings.Contains(out.String(), mainLink(csTop)) || strings.Count(out.String(), "automation_update") != 1 {
		t.Errorf("首次工具应同时收到主会话入口和一次定时提醒：%s %v", out.String(), err)
	}
	if got := csHook(t, "PostToolUse", csChild, leaf, dir); !strings.Contains(got, mainLink(csTop)) {
		t.Fatalf("第一次汇报入口有误：%s", got)
	}
	csRollout(t, csNewTop, true, csTop)
	mustRun(t, dir, "handoff", "A", csNewTop, "--thread", csTop)
	if got := csHook(t, "PostToolUse", csChild, leaf, dir); !strings.Contains(got, mainLink(csNewTop)) || strings.Contains(got, mainLink(csTop)) {
		t.Errorf("直接上级没变，主会话已交接，汇报入口没更新：%s", got)
	}
	if got := csHook(t, "PostToolUse", csChild, leaf, dir); strings.Contains(got, mainLink(csNewTop)) {
		t.Errorf("入口没变又提示：%s", got)
	}
}

// 用真实 review 命令生成派发，再写入原生启动、完成和最终回信。
func csJudge(t *testing.T, child string) func(string) {
	t.Helper()
	round := reviewRoundWriter(t, child, csChild)
	return func(reply string) {
		t.Helper()
		raw, err := os.ReadFile(child)
		if err != nil {
			t.Fatal(err)
		}
		rows := round(string(raw), reply)
		if err := os.WriteFile(child, []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// 停下复核判了"做不到"，会话一直干活不停，也要送到会话和主会话各一次，叫它告诉用户（A21b12d3）。
func TestCannotReachesUser(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	main := csRollout(t, csParent, false, "")
	child := csRollout(t, csChild, true, csParent)
	say := func(line string) {
		t.Helper()
		f, err := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		fmt.Fprintln(f, line)
	}
	send := csJudge(t, child)
	judge := func(name, body string) {
		if name == "/root/agent_hub_checker_stop__abc" {
			send(body)
			return
		}
		t.Helper()
		say(jsonBody(map[string]any{"timestamp": "2026-12-12T10:00:00Z", "type": "response_item", "payload": map[string]any{
			"type": "agent_message", "author": name, "recipient": "/root",
			"content": []any{map[string]string{"type": "input_text", "text": "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n" + body}}}}))
	}
	hook := func(sid, transcript string) string { return csHook(t, "PostToolUse", sid, transcript, dir) }
	const stop = "/root/agent_hub_checker_stop__abc"
	for range 6 {
		say(codexCLIUser)
	} // 第 5、7、9 行都是实际输入
	hook(csChild, child)
	hook(csParent, main)

	// 别的代理写的、别的标法，都不送。
	judge(stop, "继续\n动作：接着写\n- 第 2 行：未做｜缺第三章")
	judge("/root/agent_hub_checker_stop__unissued", "阻塞\n- 第 2 行：做不到｜冒名")
	judge("/root/worker", "继续\n- 第 2 行：做不到｜执行者自己说的")
	if got := hook(csChild, child) + hook(csParent, main); strings.Contains(got, "复核判了没做成") {
		t.Fatalf("没判做不到也送了：%s", got)
	}
	judge(stop, "继续\n- 第 2 行：做不到｜报告 3 天内写不完，资料周五才到\n- 第 5 行：做不到｜网页在旧浏览器里打不开")
	if got := hook(csChild, child); !strings.Contains(got, "资料周五才到") || !strings.Contains(got, "旧浏览器") || !strings.Contains(got, cannotTell) {
		t.Errorf("本会话没收到：%s", got)
	}
	if got := hook(csParent, main); strings.Count(got, "资料周五才到") != 1 || !strings.Contains(got, cannotTell) {
		t.Errorf("主会话没收到：%s", got)
	}
	// 换句话再判一次、又有别的变化，都不重送；新加的一条只送它自己。复查材料照样看得到。
	judge(stop, "继续\n- 第 2 行：做不到｜写不完，资料还没到")
	say(jsonBody(map[string]any{"timestamp": "2026-12-12T10:01:00Z", "type": "event_msg", "payload": map[string]string{"type": "turn_aborted", "turn_id": "t"}}))
	if got := hook(csChild, child) + hook(csParent, main); !strings.Contains(got, "被中断") || strings.Contains(got, "复核判了没做成") {
		t.Errorf("重复送：%s", got)
	}
	judge(stop, "继续\n- 第 5 行：已做｜能打开了\n- 第 7 行：做不到｜封面没有授权")
	if got := hook(csChild, child); !strings.Contains(got, "封面") || strings.Contains(got, "资料") {
		t.Errorf("本会话没只送新增的：%s", got)
	}
	if got := hook(csParent, main); !strings.Contains(got, "封面") || strings.Contains(got, "资料") || !strings.Contains(got, cannotTell) {
		t.Errorf("主会话没只送新增的：%s", got)
	}
	if got := childrenText(csParent); !strings.Contains(got, "资料周五才到") || strings.Contains(got, cannotTell) {
		t.Errorf("复查材料：%s", got)
	}
	// 改标以后再判，算新的。
	judge(stop, "继续\n- 第 2 行：未做｜资料到了")
	if got := hook(csChild, child); strings.Contains(got, "复核判了没做成") || strings.Contains(childrenText(csParent), "资料周五才到") {
		t.Errorf("改标后还在：%s", got)
	}
	judge(stop, "交付\n- 目标：达到｜成品里看到了\n- 第 2 行：做不到｜资料是错的")
	if got := hook(csChild, child); !strings.Contains(got, "资料是错的") || strings.Contains(got, "封面") {
		t.Errorf("再判没送：%s", got)
	}
	// 判完直接答复、结束，下一轮不再叫它报；主会话仍收到。
	judge(stop, "交付\n- 目标：达到｜成品里看到了\n- 第 9 行：做不到｜预算不够")
	csHook(t, "Stop", csChild, child, dir)
	say(`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"预算不够，差两成。"}}`)
	if got := hook(csChild, child); strings.Contains(got, "预算") {
		t.Errorf("上一轮的又送：%s", got)
	}
	if got := hook(csParent, main); !strings.Contains(got, "复核判了没做成 \"预算不够\"") {
		t.Errorf("结束了的子会话，主会话没收到：%s", got)
	}
}

// 同一条要求标满 stuckAfter 次未做，会话和主会话各收到一次，叫它告诉用户能不能做到（A21b12d3）。
func TestStuckReachesUser(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	main := csRollout(t, csParent, false, "")
	child := csRollout(t, csChild, true, csParent)
	send := csJudge(t, child)
	judge := func(mark string) string {
		t.Helper()
		send("继续\n- 第 2 行：" + mark)
		own, up := csHook(t, "PostToolUse", csChild, child, dir), csHook(t, "PostToolUse", csParent, main, dir)
		if strings.Contains(own, cannotTell) != strings.Contains(up, cannotTell) {
			t.Errorf("%s：两边不一致：%s / %s", mark, own, up)
		}
		return own + up
	}
	csHook(t, "PostToolUse", csChild, child, dir)
	csHook(t, "PostToolUse", csParent, main, dir)
	for i := range stuckAfter - 1 {
		if got := judge(fmt.Sprintf("未做｜字数 %d → 还差不少", 9000-i)); strings.Contains(got, "复核判了没做成") {
			t.Fatalf("才 %d 次就送了：%s", i+1, got)
		}
		if i == 3 {
			judge("已做｜误标一次，次数不清")
		}
	}
	if got := judge("未做｜第三章字数 5000 → 2800，仍超 800"); strings.Count(got, "第三章字数 5000 → 2800，仍超 800") != 2 || !strings.Contains(got, cannotTell) {
		t.Errorf("满次数没送全：%s", got)
	}
	if got := judge("未做｜仍超 700") + judge("待用户｜缺资料") + judge("未做｜仍超 600"); strings.Contains(got, "复核判了没做成") {
		t.Errorf("重复送：%s", got)
	}
	// 主会话可能隔几次判词才调一次工具，还没改判的要留着。
	if got := childrenText(csParent); !strings.Contains(got, "仍超 800") {
		t.Errorf("没改判就丢了：%s", got)
	}
	if got := judge("做不到｜资料只够压到 2500 字"); strings.Count(got, "2500") != 2 || strings.Contains(got, "第三章") {
		t.Errorf("改判没送：%s", got)
	}
	judge("已做｜2000 字")
	if got := childrenText(csParent); strings.Contains(got, "复核判了没做成") {
		t.Errorf("做成了还在：%s", got)
	}
	// 标满的那次判词以后直接结束一轮，不算告诉过用户；做不到才算。
	for range stuckAfter {
		send("继续\n- 第 2 行：未做｜超 800\n- 第 3 行：做不到｜缺授权")
	}
	f, _ := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"先到这里。"}}` + "\n")
	f.Close()
	if got := csHook(t, "PostToolUse", csChild, child, dir); !strings.Contains(got, "超 800") || strings.Contains(got, "缺授权") {
		t.Errorf("结束一轮以后：%s", got)
	}
}

func TestVerifiedChildNotices(t *testing.T) {
	csHome(t)
	dir := t.TempDir()
	mustRun(t, dir, "init")
	top := csRollout(t, csTop, false, "")
	main := csRollout(t, csParent, true, csTop)
	child := csRollout(t, csChild, true, csParent)
	send := csJudge(t, child)
	own := func() string { return csHook(t, "PostToolUse", csChild, child, dir) }
	up := func() string { return csHook(t, "PostToolUse", csParent, main, dir) }
	root := func() string { return csHook(t, "PostToolUse", csTop, top, dir) }
	check := func(label, got string, count int) {
		t.Helper()
		if n := strings.Count(got, cannotTell); n != count {
			t.Errorf("%s: got %d, want %d", label, n, count)
		}
	}
	own()
	up()
	root()
	const blocked = "阻塞\n- 第 3 行：做不到｜网页缺授权"
	const done = "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜网页恢复"
	send("阻塞\n- 第 99 行：做不到｜没有这条输入")
	check("不存在的行", own()+up()+root(), 0)
	send(blocked)
	check("执行者和上级", own()+up(), 2)
	if got := childrenText(csTop); !strings.Contains(got, "网页缺授权") || strings.Contains(got, cannotTell) {
		t.Errorf("顶层复核材料：%s", got)
	}
	check("顶层", root(), 1)
	check("重复查询", root()+up(), 0)
	// 旧版签收不带事件位置。原样升级不重发，升级期间同文复发必须重新送。
	legacy := func() {
		items := readCannot(csChild)
		old := items[3]
		old.Event = 0
		items[3] = old
		if err := writeFile(cannotFile(csChild), []byte(jsonBody(items))); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{csParent, csTop} {
			file := filepath.Join(hubHome(), "sessions", id+".feedback")
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var receipts map[string]string
			if err := json.Unmarshal(raw, &receipts); err != nil {
				t.Fatal(err)
			}
			receipts[csChild+".3"] = hashOf([]byte(old.Text))
			if err := writeFile(file, []byte(jsonBody(receipts))); err != nil {
				t.Fatal(err)
			}
		}
	}
	legacy()
	send(blocked)
	check("升级沿用原签收", own()+up()+root(), 0)
	legacy()
	send(done)
	send(blocked)
	check("升级期间同文复发", own()+up()+root(), 3)
	send(done)
	own()
	send(blocked)
	check("相邻轮询间复发", own()+up()+root(), 3)
	send("交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已被取代｜第 3 行")
	own()
	if !strings.Contains(childrenText(csParent), "网页缺授权") {
		t.Error("无效取代清掉了有效提醒")
	}
	send(done)
	own()
	up()
	root()
	const row = "\n- 第 3 行：未做｜报告缺附件"
	send("继续" + strings.Repeat(row, stuckAfter))
	check("同一份清单重复列行", own()+up()+root(), 0)
	for range 2 {
		for i := 2; i <= stuckAfter+1; i++ {
			send("继续" + row)
			want := 0
			if i == stuckAfter {
				want = 3
			}
			check(fmt.Sprint("第几次复核 ", i), own()+up()+root(), want)
		}
		send(done)
		send(done)
		send("继续" + row)
		check("完成后重计", own()+up()+root(), 0)
	}
}
