package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 接任链（A20e，那台电脑 12-12 真实现场）：01a2 开 9688、5dc1，01a2 交接给 9688；9688 开 00df、e1f1、e472、e6fd，9688 交接给 00df。
// 00df 的 thread_source 也是 agent_created_thread、转达行的 source_thread_id 也是 9688，旧版把它登记成 9688 的子会话；
// 交接后才第一次登记的执行会话也登到 9688 名下。两种情形各测一遍：有 .successor 文件；只有节点 README 的交接行（这一版以前的交接）。
// 会红的地方：handoff 不写 .successor → "没写接任记录"红；successorOf 去掉 README 退路 → 只有 README 的情形全红；
// 接任链只走一步 → "5dc1 没登到 00df"红；不判接任者 → "00df 被登记"、"00df 拿到子会话文字"红；
// 登记时不从别的 children.json 删 → "e1f1 不只登在 00df"红；handoff - 退回时不沿链走 → "e6fd 的收件方"红；
// reflectFor 的 Codex 一侧不排除接任者 → "00df 拿到子会话文字"红。
func TestSuccessorChain(t *testing.T) {
	for _, withFile := range []bool{true, false} {
		name := "README 行"
		if withFile {
			name = ".successor 文件"
		}
		t.Run(name, func(t *testing.T) { successorScenario(t, withFile) })
	}
}

func successorScenario(t *testing.T, withFile bool) {
	const (
		s01a2 = "01a25ad6-0000-7000-8000-000000000001"
		s9688 = "019b9688-0000-7000-8000-000000000002"
		s5dc1 = "019b5dc1-0000-7000-8000-000000000003"
		s00df = "01a200df-0000-7000-8000-000000000004"
		se1f1 = "01a2e1f1-0000-7000-8000-000000000005"
		se472 = "01a2e472-0000-7000-8000-000000000006"
		se6fd = "01a2e6fd-0000-7000-8000-000000000007"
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
		s01a2: csRollout(t, s01a2, false, ""),
		s9688: csRollout(t, s9688, true, s01a2),
		s5dc1: csRollout(t, s5dc1, true, s01a2),
		s00df: csRollout(t, s00df, true, s9688),
		se1f1: csRollout(t, se1f1, true, s9688),
		se472: csRollout(t, se472, true, s9688),
		se6fd: csRollout(t, se6fd, true, s9688),
	}
	for sid, p := range tr {
		csHook(t, "SessionStart", sid, p, dir)
	}
	mustRun(t, dir, "handoff", "A", s9688, "--thread", s01a2)
	t.Setenv("CODEX_THREAD_ID", s9688)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	mustRun(t, dir, "handoff", "A", s00df, "--thread", s9688)
	t.Setenv("CODEX_THREAD_ID", s00df)
	mustRun(t, dir, "set", "A", "--summary", "第二次接手")
	if got := pendingRestart(s00df); got != "" {
		t.Errorf("接任链末端已更新同一节点，仍有待办：%s", got)
	}
	succ := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", s9688+".successor")
	if withFile {
		if b, _ := os.ReadFile(succ); strings.TrimSpace(string(b)) != s00df {
			t.Fatalf("handoff 没写接任记录：%q", b)
		}
	} else { // 这一版以前的交接：只有 README 里的交接行
		files, _ := filepath.Glob(filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "*.successor"))
		for _, f := range files {
			os.Remove(f)
		}
	}
	// 旧版已登错的：00df、e1f1 在 9688 名下
	editList(childrenFile(s9688), func([]childRecord) []childRecord {
		return []childRecord{{s00df, dir}, {se1f1, dir}}
	})

	for _, sid := range []string{s00df, se1f1, se472, s5dc1} {
		csHook(t, "UserPromptSubmit", sid, tr[sid], dir)
	}
	if c := coordinatorOf(s00df); c != "" {
		t.Errorf("接任者 00df 被登记在 %s 名下", c)
	}
	if _, err := os.Stat(childrenFile(s9688)); !os.IsNotExist(err) {
		t.Errorf("9688 的登记没清空：%+v", readChildren(s9688))
	}
	got := readChildren(s00df)
	if !hasChild(got, se472) {
		t.Errorf("e472 首次登记没登到 00df：%+v", got)
	}
	if !hasChild(got, s5dc1) {
		t.Errorf("两级链上 5dc1 没登到 00df：%+v", got)
	}
	files, _ := filepath.Glob(childrenFile("*"))
	if !hasChild(got, se1f1) || len(files) != 1 {
		t.Errorf("e1f1 不只登在 00df 名下：%v %+v", files, got)
	}

	// 判重开文字：接任者拿顶层文字，执行会话拿子会话文字
	due := func(sid string) {
		f := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", sid+".reflect")
		os.WriteFile(f, []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0o666)
	}
	due(s00df)
	if r := csHook(t, "PostToolUse", s00df, tr[s00df], dir); !strings.Contains(r, "用宿主开会话的工具新开") || strings.Contains(r, restartCodexChild) {
		t.Errorf("接任者 00df 拿到子会话文字：%s", r)
	}
	due(se1f1)
	if r := csHook(t, "PostToolUse", se1f1, tr[se1f1], dir); !strings.Contains(r, restartCodexChild) {
		t.Errorf("执行会话 e1f1 没拿到子会话文字：%s", r)
	}

	// handoff - 的收件方：登记过的 e1f1 按登记；还没登记的 e6fd 沿接任链走到 00df
	for _, sid := range []string{se1f1, se6fd} {
		t.Setenv("CODEX_THREAD_ID", sid)
		if out := mustRun(t, dir, "handoff", "A", "-"); !strings.Contains(out, "已记给协调它的会话 "+s00df) {
			t.Errorf("%s 的收件方不是 00df：%s", sid, out)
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
	// 已安装旧版本发过一次接任通知。升级后没有新用户输入。
	if err := os.WriteFile(filepath.Join(hubHome(), "sessions", csNewTop+".succeeded"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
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
		answer, other := "已验收播放", csChild2
		if id == csChild2 {
			answer, other = "待修复延迟", csChild
		}
		appendEvent(id, `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"`+answer+`"}]}}`)
		if err := writeFile(hookSeenFile(id, "Stop"), []byte(`{"time":"2026-12-13T12:55:00Z"}`)); err != nil {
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
	mustRun(t, dir, "review", "--tool", "codex", "--session", csNewTop, "--transcript", tr[csNewTop])
	review := readFile(t, filepath.Join(hubHome(), "sessions", csNewTop+".review.md"))
	if !strings.Contains(review, "待修复延迟") || !strings.Contains(review, "已验收播放") || !strings.Contains(review, "协调复核") || !strings.Contains(review, coordinatorDuty) {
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

// 接任提醒（A20e1），照那台电脑 87d0 的顺序：87d0 已有钩子记录之后，f046 才 handoff 给它；87d0 自己 set 进行中，restart.json 被删。
// 旧版只靠 restart.json 送"待接手"，87d0 一次都没收到。会红的地方：PostToolUse 不调 successionNotice → "没收到"红；
// 不写 .succeeded → "又送了一次"红。
func TestSuccessionNotice(t *testing.T) {
	const (
		s00df = "01a200df-0000-7000-8000-000000000004"
		sf046 = "01a2f046-0000-7000-8000-000000000008"
		s87d0 = "01a287d0-0000-7000-8000-000000000009"
		se1f1 = "01a2e1f1-0000-7000-8000-000000000005"
	)
	csHome(t)
	realPause := codexPause
	codexPause = func(string, io.Writer) error { return nil }
	defer func() { codexPause = realPause }()
	dir := t.TempDir()
	mustRun(t, dir, "init")
	mustRun(t, dir, "new", "-", "接任")
	tr := map[string]string{
		s00df: csRollout(t, s00df, false, ""),
		sf046: csRollout(t, sf046, true, s00df),
		s87d0: csRollout(t, s87d0, true, sf046),
		se1f1: csRollout(t, se1f1, true, s00df),
	}
	mustRun(t, dir, "handoff", "A", sf046, "--thread", s00df)
	t.Setenv("CODEX_THREAD_ID", sf046)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	for _, sid := range []string{s87d0, se1f1} {
		csHook(t, "SessionStart", sid, tr[sid], dir)
		if r := csHook(t, "PostToolUse", sid, tr[sid], dir); strings.Contains(r, "[agent-hub 接任]") {
			t.Fatalf("交接前 %s 就收到接任提醒：%s", sid, r)
		}
	}
	mustRun(t, dir, "handoff", "A", s87d0, "--thread", sf046)
	t.Setenv("CODEX_THREAD_ID", s87d0)
	mustRun(t, dir, "set", "A", "--status", "进行中")
	if files, _ := filepath.Glob(restartFile("*")); len(files) != 0 {
		t.Fatalf("样本不对：restart.json 应已被 acknowledgeWork 删：%v", files)
	}
	r := csHook(t, "PostToolUse", s87d0, tr[s87d0], dir)
	if strings.Count(r, "[agent-hub 接任]") != 1 {
		t.Fatalf("接任者下一次调工具没收到一次接任提醒：%s", r)
	}
	for _, want := range []string{s00df + " → " + sf046, "不为它问用户", "read_thread"} {
		if !strings.Contains(r, want) {
			t.Errorf("接任提醒缺 %q：%s", want, r)
		}
	}
	chain, _, _ := strings.Cut(r, "。前任协调的子会话")
	if strings.Contains(chain, s87d0) {
		t.Errorf("前任链里列了本会话：%s", r)
	}
	if r := csHook(t, "PostToolUse", s87d0, tr[s87d0], dir); strings.Contains(r, "[agent-hub 接任]") {
		t.Errorf("接任提醒又送了一次：%s", r)
	}
	if r := csHook(t, "PostToolUse", se1f1, tr[se1f1], dir); strings.Contains(r, "[agent-hub 接任]") {
		t.Errorf("非接任者收到接任提醒：%s", r)
	}
	// 执行会话重开：e1f1 没有子会话，接任它的执行会话没有协调分工可转，不送。
	const se2f2 = "01a2e2f2-0000-7000-8000-00000000000a"
	tr2 := csRollout(t, se2f2, true, s87d0)
	csHook(t, "SessionStart", se2f2, tr2, dir)
	mustRun(t, dir, "handoff", "A", se2f2, "--thread", se1f1)
	if r := csHook(t, "PostToolUse", se2f2, tr2, dir); strings.Contains(r, "[agent-hub 接任]") {
		t.Errorf("接任执行会话（没转来子会话）收到协调分工提醒：%s", r)
	}
}
