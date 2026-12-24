package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 接任链（A20e）：First 开 Second、Early，First 交接给 Second；Second 开 Third、WorkA、WorkB、WorkC，Second 交接给 Third。
// Third 的 thread_source 也是 agent_created_thread、转达行的 source_thread_id 也是 Second，旧版把它登记成 Second 的子会话；
// 交接后才第一次登记的执行会话也登到 Second 名下。
// 会红的地方：handoff 不写 .successor → "没写接任记录"红；
// 接任链只走一步 → "Early 没登到 Third"红；不判接任者 → "Third 被登记"、"Third 拿到子会话文字"红；
// 登记时不从别的 children.json 删 → "WorkA 不只登在 Third"红；handoff - 退回时不沿链走 → "WorkC 的收件方"红；
// reflectFor 的 Codex 一侧不排除接任者 → "Third 拿到子会话文字"红。
func TestSuccessorChain(t *testing.T) {
	const (
		sFirst  = "019a0000-0000-7000-8000-000000000001"
		sSecond = "019a0000-0000-7000-8000-000000000002"
		sEarly  = "019a0000-0000-7000-8000-000000000003"
		sThird  = "019a0000-0000-7000-8000-000000000004"
		sWorkA  = "019a0000-0000-7000-8000-000000000005"
		sWorkB  = "019a0000-0000-7000-8000-000000000006"
		sWorkC  = "019a0000-0000-7000-8000-000000000007"
	)
	csHome(t)
	defer func() { now = time.Now }()
	realPause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = realPause }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "接任")
	mustRun(t, dir, "set", "A", "--status", "进行中")
	tr := map[string]string{
		sFirst:  csRollout(t, sFirst, false, ""),
		sSecond: csRollout(t, sSecond, true, sFirst),
		sEarly:  csRollout(t, sEarly, true, sFirst),
		sThird:  csRollout(t, sThird, true, sSecond),
		sWorkA:  csRollout(t, sWorkA, true, sSecond),
		sWorkB:  csRollout(t, sWorkB, true, sSecond),
		sWorkC:  csRollout(t, sWorkC, true, sSecond),
	}
	for sid, p := range tr {
		csHook(t, "SessionStart", sid, p, dir)
	}
	mustRun(t, dir, "handoff", "A", sSecond, "--thread", sFirst)
	t.Setenv("CODEX_THREAD_ID", sSecond)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	mustRun(t, dir, "handoff", "A", sThird, "--thread", sSecond)
	t.Setenv("CODEX_THREAD_ID", sThird)
	mustRun(t, dir, "set", "A", "--summary", "第二次接手")
	if got := pendingRestart(sThird); got != "" {
		t.Errorf("接任链末端已更新同一节点，仍有待办：%s", got)
	}
	succ := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", sSecond+".successor")
	if b, _ := os.ReadFile(succ); strings.TrimSpace(string(b)) != sThird {
		t.Fatalf("handoff 没写接任记录：%q", b)
	}
	// 旧版已登错的：Third、WorkA 在 Second 名下
	editList(childrenFile(sSecond), func([]childRecord) []childRecord {
		return []childRecord{{sThird, dir}, {sWorkA, dir}}
	})

	for _, sid := range []string{sThird, sWorkA, sWorkB, sEarly} {
		csHook(t, "UserPromptSubmit", sid, tr[sid], dir)
	}
	if c := coordinatorOf(sThird); c != "" {
		t.Errorf("接任者 Third 被登记在 %s 名下", c)
	}
	if _, err := os.Stat(childrenFile(sSecond)); !os.IsNotExist(err) {
		t.Errorf("Second 的登记没清空：%+v", readChildren(sSecond))
	}
	got := readChildren(sThird)
	if !hasChild(got, sWorkB) {
		t.Errorf("WorkB 首次登记没登到 Third：%+v", got)
	}
	if !hasChild(got, sEarly) {
		t.Errorf("两级链上 Early 没登到 Third：%+v", got)
	}
	files, _ := filepath.Glob(childrenFile("*"))
	if !hasChild(got, sWorkA) || len(files) != 1 {
		t.Errorf("WorkA 不只登在 Third 名下：%v %+v", files, got)
	}

	// 判重开文字：接任者拿顶层文字，执行会话拿子会话文字
	due := func(sid string) {
		f := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", sid+".reflect")
		os.WriteFile(f, []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o666)
	}
	due(sThird)
	if r := csHook(t, "PostToolUse", sThird, tr[sThird], dir); !strings.Contains(r, "用宿主开会话的工具新开") || strings.Contains(r, restartCodexChild) {
		t.Errorf("接任者 Third 拿到子会话文字：%s", r)
	}
	due(sWorkA)
	if r := csHook(t, "PostToolUse", sWorkA, tr[sWorkA], dir); !strings.Contains(r, restartCodexChild) {
		t.Errorf("执行会话 WorkA 没拿到子会话文字：%s", r)
	}

	// handoff - 的收件方：登记过的 WorkA 按登记；还没登记的 WorkC 沿接任链走到 Third
	for _, sid := range []string{sWorkA, sWorkC} {
		t.Setenv("CODEX_THREAD_ID", sid)
		if out := mustRun(t, dir, "handoff", "A", "-"); !strings.Contains(out, "已记给协调它的会话 "+sThird) {
			t.Errorf("%s 的收件方不是 Third：%s", sid, out)
		}
	}
}

func TestReplacedChildHasOwnEntry(t *testing.T) {
	csHome(t)
	if err := editList(childrenFile(csParent), func([]childRecord) []childRecord {
		return []childRecord{{Session: csChild2}}
	}); err != nil {
		t.Fatal(err)
	}
	for old, next := range map[string]string{csChild: csLate, csLate: csChild2} {
		if err := writeFile(successorFile(old), []byte(next)); err != nil {
			t.Fatal(err)
		}
	}
	got := coordinatorContext(csChild)
	if !strings.Contains(got, "thread://"+csChild2+"?hostId=local") || !strings.Contains(got, mainLink(csParent)) || strings.Contains(got, csLate) {
		t.Fatalf("旧子会话应给出最终执行者和主会话两个入口：%s", got)
	}
}

func TestMainContactAfterHandoff(t *testing.T) {
	csHome(t)
	pause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = pause }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "协调")
	tr := map[string]string{}
	for _, id := range []string{csParent, csChild, csChild2, csNewTop} {
		parent := csParent
		if id == csParent {
			parent = ""
		}
		tr[id] = csRollout(t, id, parent != "", parent)
		csHook(t, "UserPromptSubmit", id, tr[id], dir)
	}
	link := "thread://" + csNewTop + "?hostId=local"
	if out := mustRun(t, dir, "handoff", "A", csNewTop, "--thread", csParent); !strings.Contains(out, link) {
		t.Error("旧入口没有可转发的现任链接")
	}
	if hasChild(readChildren(csNewTop), csNewTop) {
		t.Error("主会话登记成自己的子会话")
	}
	t.Setenv("CODEX_THREAD_ID", csNewTop)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	// 没有新用户输入，也要在下一次调工具时收到岗位和全部子会话。
	first := csHook(t, "PostToolUse", csNewTop, tr[csNewTop], dir)
	for _, want := range []string{csChild, csChild2, coordinatorDuty, "主协调"} {
		if !strings.Contains(first, want) {
			t.Errorf("写进度后缺接任任务 %q", want)
		}
	}
	if again := csHook(t, "PostToolUse", csNewTop, tr[csNewTop], dir); strings.Contains(again, "[agent-hub 协调]") {
		t.Error("无变更却重复打断")
	}
	appendEvent := func(id, row string) {
		t.Helper()
		f, err := os.OpenFile(tr[id], os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err = f.WriteString(row + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	// Stop 时间写入后，task_complete 才到。主会话没有收到新的用户消息。
	for _, id := range []string{csChild, csChild2} {
		answer, other := "已核对封面", csChild2
		if id == csChild2 {
			answer, other = "待补第二章", csChild
		}
		appendEvent(id, `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"`+answer+`"}]}}`)
		if err := writeFile(hookSeenFile(id, "Stop"), []byte(`{"time":"2026-12-13T12:00:00Z"}`)); err != nil {
			t.Fatal(err)
		}
		if got := csHook(t, "PostToolUse", csNewTop, tr[csNewTop], dir); strings.Contains(got, answer) || strings.Contains(got, other) {
			t.Errorf("发送草稿或重发另一路：%s", got)
		}
		appendEvent(id, `{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"`+answer+`"}}`)
		if got := childrenText(csNewTop); !strings.Contains(got, answer) || !strings.Contains(got, other) {
			t.Errorf("全量核对缺反馈：%s", got)
		}
		if got := csHook(t, "PostToolUse", csNewTop, tr[csNewTop], dir); !strings.Contains(got, answer) || strings.Contains(got, other) {
			t.Errorf("应只送达 %s 的答复：%s", id, got)
		}
	}
	if again := csHook(t, "PostToolUse", csNewTop, tr[csNewTop], dir); strings.Contains(again, "[agent-hub 协调]") {
		t.Error("重复发送已完成的答复")
	}
	mustRun(t, dir, "review", "--claim", "done", "--tool", "codex", "--session", csNewTop, "--transcript", tr[csNewTop])
	review := readFile(t, filepath.Join(hubHome(), "sessions", csNewTop+".review.md"))
	if !strings.Contains(review, "待补第二章") || !strings.Contains(review, "已核对封面") || !strings.Contains(review, "协调复核") || !strings.Contains(review, coordinatorDuty) {
		t.Error("未复核实际反馈")
	}
	for _, id := range []string{csChild, csNewTop, csParent} {
		for _, event := range []string{"SessionStart", "UserPromptSubmit"} {
			got := csHook(t, event, id, tr[id], dir)
			if !strings.Contains(got, link) {
				t.Errorf("%s %s 找不到现任", id, event)
			}
			if id == csNewTop && (!strings.Contains(got, csChild2) || !strings.Contains(got, coordinatorDuty)) {
				t.Error("恢复后丢失职责")
			}
		}
	}
	if got := mustRun(t, dir, "coordinator"); !strings.Contains(got, link) || strings.Contains(got, "thread://"+csParent) {
		t.Errorf("项目入口错误 %s", got)
	}
	if ids := projectView(dir).Coordinators; len(ids) != 1 || ids[0] != csNewTop {
		t.Errorf("项目网页入口错误 %v", ids)
	}
	upper := strings.ToUpper(dir)
	if _, err := os.Stat(upper); err == nil && upper != dir {
		if got := mustRun(t, upper, "coordinator"); !strings.Contains(got, link) {
			t.Error("同一项目换大小写后丢失现任入口")
		}
	}
	if ids := projectView(t.TempDir()).Coordinators; len(ids) != 0 {
		t.Errorf("串到其他项目 %v", ids)
	}
}
