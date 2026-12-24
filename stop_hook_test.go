package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 两平台都注册 Stop（A21b2c1）。不注册，判得再对也不运行。
// JSON 写不了注释，在这里标：hooks.json 各事件的 timeout 都是自定的（A22g 盘点-A A096～A099）。Stop 是 30 秒：10 秒时几百 MB 的记录会超时，被掐掉就直接放行（A21b2c1）。
func TestStopRegistered(t *testing.T) {
	var cfg struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string
				Args    []string
			}
		}
	}
	for path, call := range map[string]string{"hooks/hooks.json": "hook stop", "codex": "hook codex Stop"} {
		if err := json.Unmarshal([]byte(hookConfig(t, path)), &cfg); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range cfg.Hooks["Stop"] {
			for _, h := range e.Hooks {
				found = found || strings.Contains(h.Command+" "+strings.Join(h.Args, " "), call)
			}
		}
		if !found {
			t.Errorf("%s 没把 Stop 接到 %s", path, call)
		}
	}
}

const (
	sU     = `{"type":"user","message":{"content":"接着做"}}` + "\n"
	sRes   = `{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]}}` + "\n"
	sAsk   = `{"type":"assistant","message":{"content":[{"type":"text","text":"先做回放实验吗？"}]}}` + "\n"
	sDone  = `{"type":"assistant","message":{"content":[{"type":"text","text":"做完了。"}]}}` + "\n"
	sRead  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"a.go"}}]}}` + "\n"
	sEdit  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"a.go"}}]}}` + "\n"
	sBash  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"make report"}}]}}` + "\n"
	sAgent = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Agent","input":{"subagent_type":"agent-hub:checker","prompt":"停下复核"}}]}}` + "\n"
	sAuq   = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"AskUserQuestion","input":{"questions":[{"question":"用哪个"}]}}]}}` + "\n"
	sWrap  = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__ccd_turn__wrap_up","input":{"recap":"做完了?","ask":"接着定做法吗"}}]}}` + "\n"
	sWrap0 = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__ccd_turn__wrap_up","input":{"recap":"做完了?"}}]}}` + "\n"
	// 回合中途人打的消息：origin 在 attachment 里，prompt 是数组、前拼平台提醒（结构取自真实记录）
	queuedHuman = `{"type":"attachment","attachment":{"type":"queued_command","prompt":[{"type":"text","text":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>"},{"type":"text","text":"先把标题改短"}],"commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}` + "\n"
	// 在别的会话记录上跑 review（测试），不是本会话的复核
	sReviewOther = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"PowerShell","input":{"command":"& 'agent-hub.exe' review --tool claude --transcript 'x.jsonl' --session 'other-session'"}}]}}` + "\n"
)

// 跑了 review，输出是 out。生成了材料才算复核过
func sReviewSaid(sid, out string) string {
	return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"rv","name":"PowerShell","input":{"command":"& 'agent-hub.exe' review --tool claude --transcript 'x.jsonl' --session '` + sid + `' --claim done"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"rv","content":` + jsonBody(out) + `}]}}` + "\n"
}

func sReview(sid string) string { return sReviewSaid(sid, reviewFileLabel+"x.review.md\n下一步派复核") }

func sWait(sid string) string {
	return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"PowerShell","input":{"command":"& 'agent-hub.exe' wait --transcript 'C:\\p\\` + sid + `.jsonl' a1"}}]}}` + "\n"
}

// 提问判据沿用旧 asked()（A17b、A21b2a）：本轮结尾、收尾工具的 ask 为准，没有收尾工具时正文最后一段的问号；不按短语猜。
func TestStopTurnAsk(t *testing.T) {
	// 两条结尾都要用户定，但没有问号。无问号的交回判不出，是已知上限。
	const b1 = "目标核对：对得上（要求\"每张表按仓库分组\"）。还差一件事要你定：第二张表用旧的还是新的，两张的列\"单位\"对不上，只能由你决定。"
	const sAsk1 = "如果要加这一节，可以补一点：\n\n1. 写明每列的单位。\n\n要补的话告诉我，我来改。"
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		lines, last string
		want        bool
	}{
		{sU + sBash + sRes + sAsk, "", true},
		{sU, "Which one?", true},
		{sU + sAuq + sRes + sDone, "", false}, // AskUserQuestion 在回合中途已答完
		{sU + sDone + sWrap + sRes, "", true},
		{sU + sWrap + sRes + sDone, "", true}, // 收尾文字在 wrap_up 之后，不清掉 ask
		{sU + sDone + sWrap0 + sRes, "", false},
		{sU + sWrap0 + sRes, "下一步做哪个？", false}, // 调了 wrap_up 不带 ask 就是没问（A21b2a）
		{sU + sDone, "", false},
		{sU + sAsk + sU + sDone, "", false},           // 上一轮的提问
		{sU + sAsk + sBash + sRes + sDone, "", false}, // 干活中途的问句
		{sU, b1, false},
		{sU, sAsk1, false},
		{sU, "你上次问\"第二列对吗？\"\n\n已经改好，测试全过。", false},
		{sU, "改好了：\n\n```go\nx := a ? b : c\n```", false},
		{sU, "改成 `a ? b : c` 了。", false},
		{sU, "文档在 https://example.com/p?x=1 。", false},
		{sU, "[继续处理吗？](thread://id?hostId=local)", true},
		// 子会话答复末段带插件加的主会话链接，链接里的 ? 不是提问。整条链接去掉：只去目标会剩"[打开主会话"，挡住上一段真问句。
		{sU, "改好了，测试全过。\n\n" + mainLink("019a0000-0000-7000-8000-000000000000"), false},
		{sU, "改好了，测试全过。" + mainLink("019a0000-0000-7000-8000-000000000000"), false},
		{sU, "要我接着改吗？\n\n" + mainLink("019a0000-0000-7000-8000-000000000000"), true},
		// 末段可能是几个链接用 · 连起来：去掉链接只剩分隔符，要退回上一段，否则上一段的真问句判不出。
		{sU, "要我接着改吗？\n\n[测试记录](out/README.md) · " + mainLink("019a0000-0000-7000-8000-000000000000"), true},
		{sU, "以上已核对完。\n\n[库存表](out/a.csv) · [说明](out/a.md)\n\n" + mainLink("019a0000-0000-7000-8000-000000000000"), false},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "s", c.last).ask; got != c.want {
			t.Errorf("ask(%q, %q) = %v，应为 %v", c.lines, c.last, got, c.want)
		}
	}
}

// 甲：本轮最后一次本会话 review 之后还有改文件、跑命令的调用。只读工具和派子代理不算；别的会话的 review 不算；上一轮的不算。
func TestStopTurnActed(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		name, lines string
		want        bool
	}{
		{"改了文件没跑复核", sU + sEdit + sRes + sDone, true},
		{"跑了命令没跑复核", sU + sBash + sRes + sDone, true},
		{"只读", sU + sRead + sRes + sDone, false},
		{"改完跑了复核再派核查", sU + sEdit + sRes + sReview("own-sid") + sRes + sAgent + sRes + sDone, false},
		{"复核之后又改", sU + sReview("own-sid") + sRes + sEdit + sRes + sDone, true},
		{"复核后 wait 等交回", sU + sReview("own-sid") + sRes + sAgent + sRes + sWait("own-sid") + sRes + sDone, false},
		{"wait 之后又写文件", sU + strings.Replace(sWait("own-sid"), " a1", " a1; Set-Content x.go new", 1), true},
		{"先写文件再 wait", sU + strings.Replace(sWait("own-sid"), "& '", "Set-Content x.go new; & '", 1), true},
		{"改了文件再 wait", sU + sEdit + sRes + sWait("own-sid") + sRes + sDone, true},
		{"别的会话的 review", sU + sEdit + sRes + sReviewOther + sRes + sDone, true},
		{"上一轮动的手", sU + sEdit + sRes + sDone + sU + sRead + sRes + sDone, false},
		{"子代理交回不开新一轮", openTask + sEdit + sRes + handA + sDone, true},
		{"委派方新消息开新一轮", openTask + sEdit + sRes + crossU + sDone, false},
		{"平台续写提示不开新一轮", openTask + sEdit + sRes + metaU + sDone, true},
		// 中途消息之前动了手没复核，之后只回话就停：仍要拦
		{"回合中途人打的消息不开新一轮", sU + sEdit + sRes + queuedHuman + sDone, true},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "own-sid", "").acted; got != c.want {
			t.Errorf("%s：acted = %v，应为 %v", c.name, got, c.want)
		}
	}
}

// 后台等待沿用旧 waiting()（A21b5、A21b5c、A21b5d），格式取自真实记录。超时用常量本身，不写死数值。
// 只查不改的命令不等复核；认不出的一律算动手。
func TestReadOnlyCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		"ls":                                        true,
		"git status --short | head -5":              true,
		"cd /d/x && grep -rn '->' src | wc -l":      true,
		"git -C repo log --oneline -5; date":        true,
		"cat report.md 2>/dev/null":                 true,
		"Get-Content -Encoding UTF8 a.md | Select-String '预算'": true,
		"for f in a b; do head -3 $f; done":         true,
		"gh pr view 12":                             true,
		"P=x.csv; sed -n 1,20p $P":                  true,
		"agent-hub tree":                            true,
		"grep -i -o total sales.csv":                true,
		"":                                          false,
		"echo done > a.txt":                         false,
		"cat <<EOF\nx\nEOF":                         false,
		"sed -i s/a/b/ f":                           false,
		"find . -name x -delete":                    false,
		"sort -o a a":                               false,
		"echo $(rm x)":                              false,
		`echo "$(rm x)"`:                            false,
		`echo "$f's"; rm -rf 'x'`:                   false,
		`head -3 "$f"`:                              true,
		"sed -n -i.bak s/a/b/p f":                   false,
		"find . -iname x":                           true,
		"git push":                                  false,
		"git branch -D x":                           false,
		"gh repo edit --description x":              false,
		"ls && rm x":                                false,
		"python -c 'print(1)'":                      false,
		"curl -s https://x":                         false,
		"agent-hub set A1 --status 已完成":             false,
		"ls & rm x":                                 false,
		"Get-ChildItem | ForEach-Object { del $_ }": false,
	} {
		if got := readOnly(cmd); got != want {
			t.Errorf("%q：%v，应为 %v", cmd, got, want)
		}
	}
}

func TestStopReadOnlyTurn(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	bash := func(cmd string) string { return strings.Replace(sBash, "make report", cmd, 1) }
	edit := func(p string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"` + p + `"}}]}}` + "\n"
	}
	worker := strings.Replace(sAgent, "agent-hub:checker", "general-purpose", 1)
	if !strings.Contains(worker, "general-purpose") {
		t.Fatal("样本没有派发类型")
	}
	for name, c := range map[string]struct {
		lines string
		want  bool
	}{
		"问一句查一下":     {sU + bash("git status") + sRes + sDone, false},
		"查完又改":       {sU + bash("git status") + sRes + sEdit + sRes + sDone, true},
		"派人改自己只看一眼":  {sU + worker + sRes + bash("git diff --stat") + sRes + sDone, true},
		"看一眼再派人改":    {sU + bash("ls") + sRes + worker + sRes + sDone, true},
		"写项目记录也算动手":  {sU + edit("/p/.agent/lessons.md") + sRes + sDone, true},
		"上轮只看过，又问一句":  {sU + bash("ls") + sRes + sU + bash("ls") + sRes + sDone, false},
		"新一轮只问不沿用上轮":  {sU + worker + sRes + bash("ls") + sRes + sU + bash("ls") + sRes + sDone, false},
		"上轮改过，用户又问一句": {sU + sEdit + sRes + sU + bash("ls") + sRes + sDone, false},
		"别的会话派来只看一眼":  {crossU + bash("ls") + sRes + sDone, true},
		"上轮只看过，这轮只派人": {sU + bash("ls") + sRes + sU + worker + sRes + sDone, false},
		"派来的活复核过再看一眼": {crossU + sEdit + sRes + sReview("s") + sRes + sAgent + sRes + bash("git status") + sRes + sDone, false},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "s", "").acted; got != c.want {
			t.Errorf("%s：动了手=%v，应为 %v", name, got, c.want)
		}
	}
}

func TestReviewSameEligibility(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	round := reviewRoundWriter(t, tr, sid)
	for _, work := range []string{"验收报告", "预览网页"} {
		input := codexUserLine(work) + "\n"
		for _, state := range []string{"", "已做", "未做", "待用户", "做不到"} {
			log := input
			if state != "" {
				log = round(input, "交付\n- 目标：达到｜成品里看到了\n- 第 1 行："+state+"｜"+work+"｜实测记录\n- 其他没达到的：无")
			}
			if err := os.WriteFile(tr, []byte(log), 0600); err != nil {
				t.Fatal(err)
			}
			scan, err := reviewScan("codex", tr, sid)
			if err != nil {
				t.Fatal(err)
			}
			instructions, _, _ := strings.Cut(scan.evidence, "## 本轮已在")
			eligible := state != "" && state != "已做"
			if strings.Contains(instructions, "没变") != eligible {
				t.Errorf("%s 上次%s，简写可用应为 %v", work, state, eligible)
			}
			same := expandSame("交付\n- 目标：达到｜成品里看到了\n- 第 1 行：没变\n- 其他没达到的：无", scan.pending)
			if eligible {
				if !strings.Contains(same, state+"｜"+work) {
					t.Errorf("未沿用原标法：%s", same)
				}
			} else if gap := listGap(same, scan.must, scan.all, scan.known); !strings.Contains(gap, "没变") || strings.Contains(gap, "漏了") {
				t.Errorf("无旧标法的简写需要具体提示，实际 %q", gap)
			}
			if gap := listGap("交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无", scan.must, scan.all, scan.known); !strings.Contains(gap, "漏了第 1 行") {
				t.Errorf("漏项未检出：%s", gap)
			}
		}
	}
}

func TestExpandSame(t *testing.T) {
	pending := map[int]string{3: "未做｜缺样张", 9: "待用户｜要签字", 12: ""}
	got := expandSame("继续\n- 第 3、9 行：没变\n- 第 12 行：没变\n- 第 20 行：已做｜a.go", pending)
	if got != "继续\n- 第 3 行：未做｜缺样张\n- 第 9 行：待用户｜要签字\n- 第 12 行：没变\n- 第 20 行：已做｜a.go" {
		t.Fatalf("展开不对：%q", got)
	}
	if got := expandSame("- 第 3、9 行：已做｜b.go\n- 第 20 行：已做｜a.go", pending); got != "- 第 3 行：已做｜b.go\n- 第 9 行：已做｜b.go\n- 第 20 行：已做｜a.go" {
		t.Fatalf("合写的行没逐行展开：%q", got)
	}
	all := map[int]bool{3: true, 9: true, 12: true, 20: true}
	gap := listGap(strings.Replace(got, "继续", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无", 1), []int{3, 9, 12, 20}, all, nil)
	for _, want := range []string{"第 3 行未做", "第 9 行待用户", "第 12 行不能用“没变”"} {
		if !strings.Contains(gap, want) {
			t.Errorf("没变的旧账照样拦，缺 %q：%s", want, gap)
		}
	}
}

func TestStopTurnWaiting(t *testing.T) {
	const (
		launchA = `{"type":"user","message":{"content":[{"type":"tool_result","content":"Async agent launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a1"}}` + "\n"
		launchB = `{"type":"user","message":{"content":[{"type":"tool_result","content":"moved to background"}]},"toolUseResult":{"backgroundTaskId":"b1"}}` + "\n"
		stopB   = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskStop","input":{"task_id":"b1"}}]}}` + "\n"
		resumeA = `{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"{\"success\":true}"}]}]},"toolUseResult":{"success":true,"resumedAgentId":"a1"}}` + "\n"
		waitA   = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T10:25:00Z","content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent \"对照\" is waiting on its own background work</summary>\n</task-notification>"}` + "\n"
	)
	at := func(d time.Duration) string { // 交回（10:30:01）之后 d 的一条助手文字
		ts := time.Date(2026, 12, 3, 10, 30, 1, 0, time.UTC).Add(d).Format(time.RFC3339)
		return `{"type":"assistant","timestamp":"` + ts + `","message":{"content":[{"type":"text","text":"服务开着。"}]}}` + "\n"
	}
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	for _, c := range []struct {
		name, lines string
		want        bool
	}{
		{"派完子代理等交回", crossU + launchA + sDone, true},
		{"子代理交回", crossU + launchA + handA + sDone, false},
		{"后台 Bash 没交回", crossU + launchA + launchB + handA + sDone, true},
		{"后台 Bash 被 TaskStop 停掉", crossU + launchA + launchB + stopB + handA + sDone, false},
		{"续跑后没交回", crossU + launchA + handA + resumeA + sDone, true},
		{"中途 waiting 通知不算交回", crossU + launchA + waitA + sDone, true},
		{"waiting 后真正交回", crossU + launchA + waitA + handA + sDone, false},
		{"常驻 Bash 没到超时", crossU + launchB + handA + at(stopWaitMax-21*time.Minute), true},
		{"常驻 Bash 过了超时", crossU + launchB + handA + at(stopWaitMax), false},
	} {
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if got := claudeStopTurn(tr, "s", "").waiting; got != c.want {
			t.Errorf("%s：waiting = %v，应为 %v", c.name, got, c.want)
		}
	}
}

// 端到端：每轮提问类、甲类各拦一次；拦时要求跑本会话的 review；续跑、子代理、项目外、等后台都放行。
func TestStopHookOncePerRound(t *testing.T) {
	dir := t.TempDir()
	mustRun(t, dir, "init")
	sid := "stop-e2e"
	claudeSession(t, dir, sid)
	goalKnown(t, sid)
	tr := filepath.Join(dir, "t.jsonl")
	hook := func(lines string, extra map[string]any) string {
		t.Helper()
		os.WriteFile(tr, []byte(lines), 0o666)
		in := map[string]any{"session_id": sid, "transcript_path": tr, "cwd": dir}
		for k, v := range extra {
			in[k] = v
		}
		raw, _ := json.Marshal(in)
		var b bytes.Buffer
		if err := stopHook("claude", raw, "", &b); err != nil {
			t.Fatal(err)
		}
		var r struct{ Decision, Reason string }
		if json.Unmarshal(b.Bytes(), &r) != nil || (r.Decision == "block") != (r.Reason != "") {
			t.Fatalf("输出不是拦截：%s", b.String())
		}
		return r.Reason
	}
	// 动过手：先叫它自己拿目标比，不叫派复核；没接着做又停，才要有人核；都说过就放
	log := sU + sEdit + sRes + sDone
	for i, want := range []string{stopActText, stopIdleText, ""} {
		r := hook(log, map[string]any{"stop_hook_active": i > 0})
		if (r == "") != (want == "") || !strings.Contains(r, want) || strings.Contains(r, "现在在") != (i == 1) || strings.Contains(r, "目标核对") ||
			want != "" && !regexp.MustCompile("review --tool claude --transcript '.*' --session '"+sid+"' --claim done`").MatchString(r) {
			t.Fatalf("第 %d 次停，要 %q：%s", i+1, want, r)
		}
	}
	// 接着做了再停，再比。同一回合叫满 stopAsks 次就不再叫比，直接要有人核
	for i := range stopAsks + 1 {
		log += sEdit + sRes + sDone
		want := stopActText
		if i+1 >= stopAsks {
			want = stopIdleText
		}
		if r := hook(log, map[string]any{"stop_hook_active": true}); !strings.Contains(r, want) && i < stopAsks {
			t.Fatalf("续跑里第 %d 次做完，要 %q：%s", i+1, want, r)
		} else if i == stopAsks && r != "" {
			t.Fatalf("都叫过了还拦：%s", r)
		}
	}
	// 宿主另起一回合，重新数
	if r := hook(log+sEdit+sRes+sDone, nil); !strings.Contains(r, stopActText) {
		t.Fatalf("新回合要重新比：%s", r)
	}
	// 跑了 review 没派复核又带着提问停：两样一次说清，叫它立刻复核；再问，要有人核过该不该问
	yi := sU + sEdit + sRes + sReview(sid) + sRes + sAgent + sRes + sWrap
	if r := hook(yi, nil); !strings.Contains(r, "没有派停下复核") || !strings.Contains(r, stopAskText) || strings.Contains(r, stopActText) || !strings.Contains(r, "现在在") {
		t.Fatalf("提问和漏派复核应一起说：%s", r)
	}
	for _, want := range []string{stopIdleText, ""} {
		if r := hook(yi+sAgent+handA+sWrap, nil); (r == "") != (want == "") || !strings.Contains(r, want) {
			t.Fatalf("还是要问，要 %q：%s", want, r)
		}
	}
	// 用户新消息开新一轮：动手又提问，一次拦下两类
	next := yi + sAgent + handA + sEdit + sRes + `{"type":"user","message":{"content":"按你说的改"}}` + "\n" + sBash + sRes + sAsk
	if r := hook(next, nil); !strings.Contains(r, stopAskText) || !strings.Contains(r, stopActText) {
		t.Fatalf("新一轮应同时拦两类：%s", r)
	}
	// 不该命中：只读问答、派完后台子代理等交回、子代理的停
	if r := hook(next+`{"type":"user","message":{"content":"这个函数做什么"}}`+"\n"+sRead+sRes+sDone, nil); r != "" {
		t.Fatalf("只读问答应放行：%s", r)
	}
	launch := `{"type":"user","message":{"content":[{"type":"tool_result","content":"Async agent launched"}]},"toolUseResult":{"isAsync":true,"agentId":"w1"}}` + "\n"
	if r := hook(next+`{"type":"user","message":{"content":"再做一件"}}`+"\n"+sEdit+sRes+sAgent+launch+sDone, nil); r != "" {
		t.Fatalf("后台任务没交回应放行：%s", r)
	}
	if r := hook(sU+sEdit+sRes+sAsk, map[string]any{"agent_id": "sub1", "session_id": "stop-sub"}); r != "" {
		t.Fatalf("子代理的停应放行：%s", r)
	}
}

// 停一次，返回拦截的话；两端都用
func stopSay(t *testing.T, tool, sid, tr, rows, last string, active bool) string {
	t.Helper()
	if err := os.WriteFile(tr, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "last_assistant_message": last, "stop_hook_active": active})
	var out bytes.Buffer
	var r struct{ Reason string }
	if err := stopHook(tool, raw, "", &out); err != nil || json.Unmarshal(out.Bytes(), &r) != nil {
		t.Fatalf("%v：%s", err, out.String())
	}
	return r.Reason
}

// 他问一句、一两分钟答完的，自己比过就能停。改过文件、派过人、超过两分钟、结尾在问他、别的会话派来的，停以前照旧要有人核
func TestQuickAnswerNeedsNoReview(t *testing.T) {
	isolateReview(t)
	at := func(half int, row string) string { // 每格半分钟
		return strings.Replace(row, "{", fmt.Sprintf(`{"timestamp":"2026-12-24T10:%02d:%02dZ",`, half/2, half%2*30), 1)
	}
	item := func(kind string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"` + kind + `","command":["pwsh","-Command","python count.py"],"exit_code":0}}}` + "\n"
	}
	ran, ask := item("CommandExecution"), codexUserLine("为什么周二的客流掉了一半？")+"\n"
	for i, c := range []struct {
		name, tool, rows string
		quick            bool
	}{
		{"问一句", "claude", at(0, sU) + at(1, sBash) + at(2, sRes) + at(3, sDone), true},
		{"改过文件", "claude", at(0, sU) + at(1, sEdit) + at(2, sRes) + at(3, sDone), false},
		{"超过两分钟", "claude", at(0, sU) + at(1, sBash) + at(4, sRes) + at(5, sDone), false},
		{"结尾在问他", "claude", at(0, sU) + at(1, sBash) + at(2, sRes) + at(3, strings.Replace(sDone, "做完了", "要我接着查吗？", 1)), false},
		{"派过干活的代理", "claude", at(0, sU) + at(1, strings.Replace(sAgent, "agent-hub:checker", "general-purpose", 1)) + at(2, sRes+sBash+sRes) + at(3, sDone), false},
		{"别的会话派来的", "claude", at(0, jsonBody(map[string]any{"type": "user", "message": map[string]any{"content": "Another Claude session sent a message:\n<cross-session-message from=\"a\">\n对一下发票\n</cross-session-message>"}})) + "\n" + at(1, sBash) + at(2, sRes) + at(3, sDone), false},
		{"问一句", "codex", at(0, ask) + at(3, ran), true},
		{"改过文件", "codex", at(0, ask) + at(3, item("FileChange")), false},
		{"别的会话派来的", "codex", strings.Replace(codexRelay("response_item", "send_message_to_thread", "把发票对完", ""), "2026-12-11T11:52:00.000Z", "2026-12-24T10:00:00Z", 1) + "\n" + at(3, ran), false},
	} {
		sid := codexParentID[:len(codexParentID)-1] + fmt.Sprint(i)
		goalKnown(t, sid)
		tr := filepath.Join(t.TempDir(), "s.jsonl")
		if r := stopSay(t, c.tool, sid, tr, c.rows, "", false); !strings.Contains(r, stopActText) || strings.Contains(r, stopQuickText) != c.quick {
			t.Errorf("%s %s：先自己比，答完就停的出口=%v：%s", c.tool, c.name, c.quick, r)
		}
		// 只看头一次停：自己比又花了几分钟，不变成要派；问他的那句改掉了，也不变成不用派
		later := at(3, sDone)
		if c.quick {
			later = at(9, sDone)
		}
		if r := stopSay(t, c.tool, sid, tr, c.rows+later, "一共三张。", true); strings.Contains(r, stopIdleText) == c.quick || c.quick && r != "" {
			t.Errorf("%s %s：比过又停，放行=%v：%s", c.tool, c.name, c.quick, r)
		}
	}
}

// 没写做成没做成的，只给目标叫它自己比：不生成材料，也不算复核过。写错的照报
func TestReviewWithoutClaimOnlyCompares(t *testing.T) {
	isolateReview(t)
	for tool, rows := range map[string]string{"claude": sU + sEdit + sRes, "codex": codexCorrection + "\n" + `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange"}}}` + "\n"} {
		goalKnown(t, codexParentID)
		tr := filepath.Join(t.TempDir(), "s.jsonl")
		os.WriteFile(tr, []byte(rows), 0o600)
		run := func(more ...string) (string, error) {
			var out bytes.Buffer
			err := review(append([]string{"--tool", tool, "--transcript", tr, "--session", codexParentID}, more...), "", &out)
			return out.String(), err
		}
		out, err := run()
		if err != nil || !strings.Contains(out, stopActText) || !strings.Contains(out, "一页价目表") || !strings.Contains(out, "--claim done") || strings.Contains(out, reviewFileLabel) {
			t.Errorf("%s：只该给比较的话：%v %s", tool, err, out)
		}
		if left, _ := filepath.Glob(filepath.Join(hubHome(), "sessions", codexParentID+".review.*")); len(left) != 0 {
			t.Errorf("%s：不该生成材料：%v", tool, left)
		}
		if _, err := run("--claim", "差不多"); err == nil {
			t.Errorf("%s：认不出的声明应报错", tool)
		}
	}
}

// 判过可以停、之后没做什么又来跑 review，不派第二份；目标关拦下以后也一样。判过以后又做了事、还能做、该不该问没人核过的照派
func TestSettledReviewNotRepeated(t *testing.T) {
	isolateReview(t)
	defer func() { now = time.Now }()
	now = func() time.Time { v, _ := time.Parse(time.RFC3339, "2026-12-24T10:09:00Z"); return v }
	const ok = "\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜价目表"
	const wait = "\n- 目标：没达到｜缺价格\n- 其他没达到的：无\n- 第 1 行："
	const read = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"git status"}}]}}` + "\n"
	verdicts := map[string]string{"交付": ok, "阻塞": wait + "做不到｜供货商没回｜问过三次，别处也没有", "提问": wait + "待用户｜用新价还是旧价", "继续": wait + "未做｜还差价格", "交付 ": "\n- 第 1 行：已做｜价目表"}
	for i, c := range []struct {
		verdict, claim, after string
		state                 stopState
		again                 bool
	}{
		{verdict: "交付", claim: "done"},
		{verdict: "交付", claim: "stuck", after: "跑"},
		{verdict: "交付", after: "看"},
		{verdict: "阻塞", claim: "stuck"},
		{verdict: "提问", claim: "stuck"},
		{verdict: "阻塞", claim: "done", again: true},
		{verdict: "提问", claim: "done", again: true},
		{verdict: "继续", claim: "stuck", again: true},
		{verdict: "交付 ", claim: "done", again: true}, // 清单不全
		{verdict: "阻塞", claim: "stuck", after: "改", again: true},
		{verdict: "交付", claim: "done", after: "派", again: true},
		{verdict: "交付", claim: "done", state: stopState{Ask: true}, again: true},
		{verdict: "阻塞", claim: "stuck", state: stopState{Sought: "a1:8"}, again: true},
	} {
		sid := "settled-" + strconv.Itoa(i)
		tr := filepath.Join(t.TempDir(), sid+".jsonl")
		sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
		os.MkdirAll(sub, 0o777)
		os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
		os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(strings.ReplaceAll(claudeHandback("call", c.verdict+verdicts[c.verdict], true), "2026-12-15T10:00", "2026-12-24T10:05")), 0o666)
		done := `{"type":"user","timestamp":"2026-12-24T10:05:00Z","isMeta":true,"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n"
		worker := strings.Replace(sAgent, "agent-hub:checker", "general-purpose", 1) + sRes
		rows := sU + worker + sEdit + sRes + sReview(sid) + `{"type":"user","timestamp":"2026-12-24T10:04:00Z","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"a1","prompt":"停下复核，摘要文件 x"}}` + "\n" + done +
			map[string]string{"": "", "看": read + sRes, "跑": sBash + sRes, "改": sEdit + sRes, "派": worker}[c.after]
		os.WriteFile(tr, []byte(rows), 0o600)
		if c.state.Ask || c.state.Sought != "" {
			b, _ := json.Marshal(c.state)
			os.WriteFile(stopFile(sid), b, 0o600)
		}
		args := []string{"--tool", "claude", "--transcript", tr, "--session", sid}
		if c.claim != "" {
			args = append(args, "--claim", c.claim)
		}
		var out bytes.Buffer
		if err := review(args, "", &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), reviewFileLabel) != c.again || strings.Contains(out.String(), reviewSettled) == c.again {
			t.Errorf("判%s，之后%q，说 %s：再派=%v：%s", c.verdict, c.after, c.claim, c.again, out.String())
		}
		if c.verdict != "交付" || c.after != "" || c.state.Ask {
			continue
		}
		// 他还没看过目标：拦下只叫写目标；这时又跑一遍 review 也不派第二份，写了就停
		if r := stopSay(t, "claude", sid, tr, rows+sDone, "做完了。", false); r != goalLateClaude {
			t.Errorf("判了交付，只差写目标：%s", r)
		}
		late := rows + sDone + jsonBody(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"content": "Stop hook feedback:\n" + goalLateClaude}}) + "\n" + sReviewSaid(sid, reviewSettled)
		if r := stopSay(t, "claude", sid, tr, late, "🎯🎯 本会话目标：一页价目表。对吗？", true); r != "" {
			t.Errorf("目标写出来了，不再拦：%s", r)
		}
	}
}

// 没接入项目的会话照同一判据拦（A21b2c1a）：甲、乙各拦一次，只读问答放行。
func TestStopHookNoProject(t *testing.T) {
	isolateReview(t)
	out := t.TempDir() // 没有 .agent/
	tr := filepath.Join(out, "t.jsonl")
	for i, c := range []struct {
		name, lines, want string // want 空表示放行
	}{
		{"甲：动了手没复核", sU + sEdit + sRes + sDone, stopActText},
		{"乙：只读后结尾提问", sU + sRead + sRes + sAsk, stopAskText},
		{"只读问答", sU + sRead + sRes + sDone, ""},
	} {
		sid := fmt.Sprint("stop-out-", i)
		claudeSession(t, out, sid)
		goalKnown(t, sid)
		os.WriteFile(tr, []byte(c.lines), 0o666)
		raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "cwd": out})
		var b bytes.Buffer
		if err := stopHook("claude", raw, "", &b); err != nil {
			t.Fatal(err)
		}
		var r struct{ Decision, Reason string }
		json.Unmarshal(b.Bytes(), &r)
		if c.want == "" && strings.TrimSpace(b.String()) != "{}" {
			t.Errorf("%s 应放行：%s", c.name, b.String())
		}
		if c.want != "" && (r.Decision != "block" || !strings.Contains(r.Reason, c.want) || !strings.Contains(r.Reason, "review --tool claude")) {
			t.Errorf("%s 未接入也应拦：%s", c.name, b.String())
		}
	}
}

// Codex：动手按 item_completed 的 CommandExecution、FileChange 认；提问看 last_assistant_message；子代理会话不管；不拦也输出空对象。
func TestCodexStopReviewEvidence(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := filepath.Join(t.TempDir(), "rollout.jsonl")
	var b bytes.Buffer
	if err := os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	cmd := func(command, output string, code int) string {
		item := map[string]any{"type": "CommandExecution", "command": []string{"pwsh", "-Command", command}, "exit_code": code, "aggregated_output": output}
		line, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(line)
	}
	wrapped := ". 'Run-Script.ps1' -SessionId '" + sid + "' -EncodedScript 'AA=='"
	plain := "agent-hub review --tool codex --transcript r --session " + sid
	wake := func(task string) string {
		return jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "namespace": "agent", "name": "automation_run",
			"output": "<heartbeat>\n<automation_id>a1</automation_id>\n<instructions>" + task + "</instructions>\n</heartbeat>"}})
	}
	ok := cmd(wrapped, "prior output\r\n"+strings.ReplaceAll(out, "\n", "\r\n"), 0)
	for _, tc := range []struct {
		name, events string
		wantAct      bool
	}{
		{"wrapped", ok, false},
		{"plain", cmd(plain, out, 0), false},
		{"wrong session", cmd(wrapped, strings.ReplaceAll(out, sid, "different"), 0), true},
		{"failed", cmd(plain, out, 1), true},
		{"mention", cmd("python log.py "+plain, plain, 0), true},
		{"incomplete", cmd(plain, strings.Split(out, "\n")[0], 0), true},
		{"later command", ok + "\n" + cmd("go test", "", 0), true},
		{"parent asked, only looked", codexRelay("response_item", "send_message_to_thread", "把发票对完", "") + "\n" + cmd("ls", "", 0), true},
		{"own timer, only looked", wake(timerMark+"还有人在做吗") + "\n" + cmd("ls", "", 0), true},
		{"scheduled task, only looked", wake("核对报表") + "\n" + cmd("ls", "", 0), true},
		{"work, then a question", cmd("python pay.py", "", 0) + "\n" + codexCorrection + "\n" + cmd("ls", "", 0), false},
		{"only looked", cmd("Get-Content -Encoding UTF8 'stock list.csv' | Select-Object -First 5", "", 0) + "\n" + cmd("ls", "", 0), false},
		{"looked then changed", cmd("ls", "", 0) + "\n" + cmd("python pay.py", "", 0) + "\n" + cmd("ls", "", 0), true},
		{"later edit", ok + "\n" + `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange"}}}`, true},
	} {
		if err := os.WriteFile(tr, []byte(codexCorrection+"\n"+tc.events+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		turn, _ := codexStopTurn(tr, sid, "done")
		if turn.acted != tc.wantAct || turn.round == 0 {
			t.Errorf("%s: acted=%v, want %v", tc.name, turn.acted, tc.wantAct)
		}
	}
}

func TestStopNeedsIndependentVerdict(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b)
	}
	prepare := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()})
	activity := func(kind string) string {
		return event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": kind, "agent_thread_id": "check-1"})
	}
	result := func(author, kind, verdict string) string {
		// 清单（A21b12）：第 1 行是 codexCorrection，唯一要交代的输入
		msg := "Message Type: " + kind + "\nTask name: /root\nSender: " + author + "\nPayload:\n" + verdict + "\n证据来自现场\n- 目标：达到｜成品里看到了\n- 第 1 行：已做｜现场\n- 其他没达到的：无"
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": author, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		return string(b)
	}
	ok := result(name, "FINAL_ANSWER", "交付")
	run := func(code int) string { return event(map[string]any{"type": "CommandExecution", "exit_code": code}) }
	tidy := run(0)
	diagnostic := func(exit int, text string) string {
		return event(map[string]any{"type": "CommandExecution", "exit_code": exit, "aggregated_output": text})
	}
	started := `{"type":"event_msg","payload":{"type":"task_started"}}`
	report := jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "name": "send_message_to_thread",
		"output": "<codex_delegation> <source_thread_id>" + csChild + "</source_thread_id> <input>第三章写完</input> </codex_delegation>"}})
	done := activity("started") + "\n" + activity("completed") + "\n"
	// 每条链只用一个会话和一份去重记录。不能为每次 Stop 清空状态。
	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprintf("sequence-active-%v", active), func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			goalKnown(t, sid)
			rows := codexCorrection + "\n" + prepare + "\n"
			check := func(extra string, resume, want bool) string {
				t.Helper()
				rows += extra
				if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "stop_hook_active": resume})
				var buf bytes.Buffer
				if err := stopHook("codex", raw, "", &buf); err != nil {
					t.Fatal(err)
				}
				var got struct{ Decision, Reason string }
				if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if (got.Decision == "block") != want {
					t.Errorf("want block %v, got %s", want, buf.String())
				}
				return got.Reason
			}
			check("", false, true)
			check(done, active, false)
			check(result(name, "FINAL_ANSWER", "继续")+"\n", active, true)
			check("", active, false)
			for _, want := range []bool{true, false} { // 判了继续，续跑里改成问用户：拦一次
				raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "stop_hook_active": active, "last_assistant_message": "用甲还是乙？"})
				var buf bytes.Buffer
				if err := stopHook("codex", raw, "", &buf); err != nil || strings.Contains(buf.String(), stopAskText) != want {
					t.Errorf("结尾提问应拦=%v：%s %v", want, buf.String(), err)
				}
			}
			var fresh bytes.Buffer
			if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &fresh); err != nil {
				t.Fatal(err)
			}
			next := strings.ReplaceAll(prepare+"\n"+done+ok+"\n", strings.TrimPrefix(name, "/root/"), reviewTask(t, fresh.String()))
			check(next, active, false)
			rows = codexCorrection + "\n"
			for _, log := range []string{prepare + "\n" + done + ok + "\n", next} {
				check(strings.Replace(log, "已做｜现场", "未做｜欠项", 1), active, true)
				check("", active, false)
			}
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			goalKnown(t, sid)
			rows = codexCorrection + "\n"
			for _, log := range []string{prepare + "\n" + done + ok + "\n", next} {
				events := strings.Split(strings.TrimSpace(log), "\n")
				check(strings.Join(events[:3], "\n")+"\n", active, true)
				check("", active, false)
				reason := check(strings.Replace(events[3], "交付", "继续", 1)+"\n", active, true)
				if !strings.Contains(reason, "本次独立检查要求继续") {
					t.Error("新复核的决定被旧复核覆盖")
				}
				// 只因判继续而拦时不叫立刻复核（A21b2c1e）
				if strings.Contains(reason, "现在在") || !strings.Contains(reason, stopActText) {
					t.Errorf("判继续后叫会话立刻重派复核：%q", reason)
				}
				check("", active, false)
			}
			// 真实顺序也会先处理复核意见，直到命令失败才尝试结束。
			for _, action := range []string{
				event(map[string]any{"type": "CommandExecution", "exit_code": 1, "aggregated_output": "FAIL"}),
				event(map[string]any{"type": "FileChange"}),
			} {
				t.Setenv("AGENT_HUB_HOME", t.TempDir())
				goalKnown(t, sid)
				rows = codexCorrection + "\n"
				check(action+"\n", false, true)
				check(prepare+"\n"+done, active, true)
				reason := check(result(name, "FINAL_ANSWER", "继续")+"\n"+action+"\n", active, true)
				if !strings.Contains(reason, "本次独立检查要求继续") {
					t.Errorf("命令或编辑覆盖了决定：%q", reason)
				}
				// 照判词动了手：先叫它比，不叫立刻重派；没接着做又停，才要有人核。
				if strings.Contains(reason, "现在在") || !strings.Contains(reason, stopActText) {
					t.Errorf("照判词动手后叫会话立刻重派复核：%q", reason)
				}
				for _, more := range []string{"", action + "\n"} {
					if more != "" {
						if reason := check(more, active, true); !strings.Contains(reason, stopActText) {
							t.Errorf("又动了手再停，没叫它比：%q", reason)
						}
					}
					if reason := check("", active, true); !strings.Contains(reason, stopIdleText) {
						t.Errorf("没接着做又停，没要求复核：%q", reason)
					}
					check("", active, false)
				}
				check(next, active, false)
				t.Setenv("AGENT_HUB_HOME", t.TempDir())
				goalKnown(t, sid)
				rows = codexCorrection + "\n"
				check(action+"\n", false, true)
				check(next, active, false)
				check(action+"\n", active, true) // 检查明确失败或有文件编辑。
				// 等判词时动了手：判了什么都先叫它比，不叫立刻重派。
				for _, verdict := range []string{"继续", "交付"} {
					t.Setenv("AGENT_HUB_HOME", t.TempDir())
					goalKnown(t, sid)
					rows = codexCorrection + "\n"
					if reason := check(prepare+"\n"+done+action+"\n"+result(name, "FINAL_ANSWER", verdict)+"\n", active, true); strings.Contains(reason, "现在在") || !strings.Contains(reason, stopActText) {
						t.Errorf("等判词时动了手，判%s：%q", verdict, reason)
					}
					// 等待时先停一次，不能用掉交回后对新工作的复核。
					for _, completed := range []bool{false, true} {
						t.Setenv("AGENT_HUB_HOME", t.TempDir())
						rows = codexCorrection + "\n" + prepare + "\n" + activity("started") + "\n" + action + "\n"
						finish := activity("completed") + "\n"
						if completed {
							rows += finish
							finish = ""
						}
						// 还没写过目标的也先等：现在叫它写，写在等的那一条里，他多半看不到
						if r := check("", active, true); !completed && !strings.Contains(r, "等它交回") || strings.Contains(r, goalDenyMark) {
							t.Errorf("检查者运行中应等原派发：%q", r)
						}
						goalKnown(t, sid)
						check("", active, false)
						if r := check(finish+result(name, "FINAL_ANSWER", verdict)+"\n", active, true); strings.Contains(r, "现在在") || !strings.Contains(r, stopActText) {
							t.Errorf("等待后判%s：%q", verdict, r)
						}
						check("", active, true)
						check("", active, false)
						check(next, active, false)
					}
				}
			}
		})
	}
	t.Run("successive delivery links", func(t *testing.T) {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		goalKnown(t, sid)
		root := filepath.ToSlash(t.TempDir())
		rows := codexCorrection + "\n" + prepare + "\n" + done + ok + "\n"
		if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
		link := func(file string) string { return "[file](" + root + "/" + file + ")" }
		check := func(last string, want ...string) {
			t.Helper()
			turn, _ := codexStopTurn(tr, sid, last)
			reason := stopReason("codex", sid, tr, turn)
			if (reason != "") != (len(want) > 0) {
				t.Errorf("want %v, got %q", want, reason)
			}
			for _, name := range want {
				if strings.Count(reason, name) != 1 {
					t.Errorf("want %q once, got %q", name, reason)
				}
			}
		}
		a, b := link("report.md:3"), link("appendix.csv#L2")
		check(a+b+a, "report.md", "appendix.csv")
		check(b + link("report.md:4:9"))
		check(link("index.html"), "index.html")
		check(a + link("index.html"))
		if filepath.Separator == '\\' {
			check("[file](/"+root+"/style.css:3:4)", "style.css")
			check(link("style.css"))
		}
	})
	t.Run("linked delivery", func(t *testing.T) {
		root := t.TempDir()
		for _, file := range []string{"report final.md", "index.html", "report (2).md"} {
			path := filepath.Join(root, file)
			if err := os.WriteFile(path, []byte("verified"), 0600); err != nil {
				t.Fatal(err)
			}
			link := "[result](" + strings.ReplaceAll(filepath.ToSlash(path), " ", "%20") + "#L1)"
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			test := func(at time.Time, last string, want bool, action string) {
				t.Helper()
				t.Setenv("AGENT_HUB_HOME", t.TempDir())
				goalKnown(t, sid)
				stamped := strings.Replace(prepare, "{", fmt.Sprintf("{\"timestamp\":%q,", at.Format(time.RFC3339Nano)), 1)
				rows := codexCorrection + "\n" + stamped + "\n" + activity("started") + "\n" + action + "\n" + activity("completed") + "\n" + ok + "\n" + action + "\n"
				if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
					t.Fatal(err)
				}
				turn, _ := codexStopTurn(tr, sid, last)
				if reason := stopReason("codex", sid, tr, turn); (reason != "") != want || (want && !strings.Contains(reason, filepath.Base(path))) {
					t.Errorf("%s: want block %v, got %q", last, want, reason)
				}
			}
			// 带行号的链接指同一个文件。漏去行号时，每次重核后答复还是这个链接，会一直拦。
			for _, at := range []string{":5", ":5:3"} {
				lined := strings.Replace(link, "#L1", at, 1)
				test(info.ModTime().Add(time.Minute), lined, false, tidy)
				test(info.ModTime().Add(-time.Minute), lined, true, tidy)
			}
			before, after := info.ModTime().Add(-time.Minute), info.ModTime().Add(time.Minute)
			tool := event(map[string]any{"type": "McpToolCall", "server": "node_repl", "tool": "js", "status": "completed"})
			test(after, link, false, tool)
			test(before, link, true, tool)
			test(info.ModTime(), link, true, tool)
			test(after, link, false, tidy)
			test(before, link, true, tidy)
			test(before, "[source](https://example.org/index.html)", false, tidy)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			test(after, link, true, tidy)
		}
	})
	for _, tc := range []struct {
		label, extra string
		block        bool
	}{
		{"prepared only", "", true},
		{"running", activity("started"), true},
		{"no answer", done, true},
		{"different checker", done + result(name+"old", "FINAL_ANSWER", "交付"), true},
		{"progress", done + result(name, "MESSAGE", "交付"), true},
		{"continue", done + result(name, "FINAL_ANSWER", "继续"), true},
		{"prose", done + result(name, "FINAL_ANSWER", "现在交付第一轮"), true},
		{"current verdict", done + ok, false},
		{"blocked", done + result(name, "FINAL_ANSWER", "阻塞"), false},
		{"later action", done + ok + "\n" + event(map[string]any{"type": "FileChange"}), true},
		// 判交付后的收尾命令（A21b2c1f1）：同一轮放行；宿主又开一轮再跑、改过文件、清单有未做的照旧拦。
		// 退出码或输出单独出现都不能证明检查失败。
		{"assertion failed then query", done + ok + "\n" + diagnostic(1, "Traceback (most recent call last):\r\nAssertionError: mismatch\r\n") + "\n" + tidy, true},
		{"failed test while waiting", activity("started") + "\n" + diagnostic(1, "--- FAIL: TestPage (0.01s)") + "\n" + activity("completed") + "\n" + ok, true},
		{"quoted failure", done + ok + "\n" + diagnostic(0, "AssertionError: old"), false},
		{"process gone", done + ok + "\n" + diagnostic(1, "Process not found"), false},
		{"tidy while waiting", activity("started") + "\n" + tidy + "\n" + activity("completed") + "\n" + ok + "\n" + tidy, false},
		{"no match while waiting", activity("started") + "\n" + run(1) + "\n" + activity("completed") + "\n" + ok, false},
		{"gone check after delivery", done + ok + "\n" + tidy + "\n" + run(1), false},
		{"report while waiting", done + report + "\n" + ok + "\n" + tidy, true},
		{"report then duplicate", done + ok + "\n" + report + "\n" + ok + "\n" + tidy, true},
		{"report before checker starts", report + "\n" + tidy + "\n" + done + ok, true},
		{"turn before checker starts", started + "\n" + tidy + "\n" + done + ok, true},
		{"tidy after delivery", done + ok + "\n" + tidy, false},
		{"tidy, then idle turn", done + ok + "\n" + tidy + "\n" + started, false},
		{"verdict in next turn, then tidy", activity("started") + "\n" + started + "\n" + activity("completed") + "\n" + ok + "\n" + tidy, false},
		{"work in next turn while waiting", activity("started") + "\n" + started + "\n" + tidy + "\n" + activity("completed") + "\n" + ok, true},
		{"work after child report", done + ok + "\n" + report + "\n" + tidy, true},
		{"work in next turn", done + ok + "\n" + started + "\n" + tidy, true},
		{"edit then tidy", done + ok + "\n" + event(map[string]any{"type": "FileChange"}) + "\n" + tidy, true},
		{"tidy after blocked", done + result(name, "FINAL_ANSWER", "阻塞") + "\n" + tidy, false},
		{"edit after blocked", done + result(name, "FINAL_ANSWER", "阻塞") + "\n" + event(map[string]any{"type": "FileChange"}), true},
		{"worker interrupted after review", done + ok + "\n" + event(map[string]any{"type": "SubAgentActivity", "kind": "interrupted", "agent_path": "/root/work"}), true},
		{"worker started after review", done + ok + "\n" + event(map[string]any{"type": "SubAgentActivity", "kind": "started", "agent_path": "/root/work"}), true},
		{"new message", done + ok + "\n" + codexCorrection, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			goalKnown(t, sid)
			os.MkdirAll(filepath.Dir(childrenFile(sid)), 0o777)
			writeFile(childrenFile(sid), []byte(jsonBody([]childRecord{{Session: csChild}})))
			if err := os.WriteFile(tr, []byte(codexCorrection+"\n"+prepare+"\n"+tc.extra+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			turn, _ := codexStopTurn(tr, sid, "done")
			if reason := stopReason("codex", sid, tr, turn); (reason != "") != tc.block {
				t.Fatalf("want block %v; got %q", tc.block, reason)
			}
		})
	}
}

func TestWorkerInterruptionNeedsReview(t *testing.T) {
	isolateReview(t)
	interrupted := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","kind":"interrupted","agent_path":"/root/worker"}}}`
	tr := codexTranscript(t, codexCorrection, interrupted)
	turn, _ := codexStopTurn(tr, codexParentID, "done")
	if reason := stopReason("codex", codexParentID, tr, turn); reason == "" {
		t.Error("只派子代理，工作被中断，仍允许结束")
	}
	main, _, err := reviewEvidence("codex", tr)
	if err != nil || !strings.Contains(main, "/root/worker") || !strings.Contains(main, "interrupted") {
		t.Error("检查者看不到中断", err)
	}
}

func TestCodexStop(t *testing.T) {
	isolateReview(t)
	project := t.TempDir()
	mustRun(t, project, "init")
	sid := codexParentID
	if err := saveBinding(sid, projectBinding{Workspace: project, Root: project}); err != nil {
		t.Fatal(err)
	}
	goalKnown(t, sid)
	cmd := func(c string) string {
		b, _ := json.Marshal(c)
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["pwsh.exe","-Command",` + string(b) + `]}}}`
	}
	review := cmd("& 'agent-hub.exe' review --tool codex --transcript 'r.jsonl' --session '" + sid + "'")
	change := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","changes":{}}}}`
	tr := filepath.Join(project, "rollout.jsonl")
	hook := func(rows []string, extra map[string]any) string {
		t.Helper()
		os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
		in := map[string]any{"session_id": sid, "transcript_path": tr, "cwd": project, "last_assistant_message": "做完了。"}
		for k, v := range extra {
			in[k] = v
		}
		raw, _ := json.Marshal(in)
		var b bytes.Buffer
		if err := codexHook("Stop", bytes.NewReader(raw), project, &b); err != nil {
			t.Fatal(err)
		}
		var r struct{ Decision, Reason string }
		if err := json.Unmarshal(b.Bytes(), &r); err != nil {
			t.Fatalf("Codex Stop 应输出 JSON：%q", b.String())
		}
		return r.Reason
	}
	if r := hook([]string{codexCorrection, cmd("go test ./...")}, nil); !strings.Contains(r, stopActText) || !strings.Contains(r, "review --tool codex") {
		t.Fatalf("跑了命令没复核应拦：%s", r)
	}
	for _, want := range []string{stopIdleText, ""} { // 比过没接着做，又停：要有人核。说过就放
		if r := hook([]string{codexCorrection, cmd("go test ./...")}, nil); (r == "") != (want == "") || !strings.Contains(r, want) {
			t.Fatalf("没接着做又停，要 %q：%s", want, r)
		}
	}
	if r := hook([]string{codexCorrection, change, review, codexCorrection}, map[string]any{"last_assistant_message": "要我接着改吗？"}); !strings.Contains(r, stopAskText) || !strings.Contains(r, "--claim done") {
		t.Fatalf("新一轮提问应拦，并给出必须问他时怎么走：%s", r)
	}
	if r := hook([]string{codexCorrection, change, review}, nil); !strings.Contains(r, stopActText) {
		t.Fatalf("没有输出和退出码的 review 不算跑过：%s", r)
	}
	if r := hook([]string{codexCorrection, codexCorrection, change}, map[string]any{"stop_hook_active": true}); !strings.Contains(r, stopActText) {
		t.Fatalf("续跑里又动了手，要再比一次：%s", r)
	}
	// A20e：只收主会话转话的子会话，交付时 Stop 曾放行。去掉 opensRound 里的 relayed → 红。
	relay := codexRelay("response_item", "create_thread", "主会话写的委托", "user: 做 X")
	if r := hook([]string{change, change, change, change, change, relay, cmd("go test ./...")}, nil); !strings.Contains(r, stopActText) {
		t.Fatalf("只收转话的会话跑了命令没复核应拦：%s", r)
	}
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0o600)
	if s, _ := codexStopTurn(tr, sid, "做完了。\n\n"+mainLink(sid)); s.ask {
		t.Fatal("Codex 末段只有主会话链接不算提问")
	}
	child := `{"type":"session_meta","payload":{"id":"c","parent_thread_id":"` + sid + `"}}`
	if r := hook([]string{child, codexCorrection, codexCorrection, codexCorrection, change}, nil); r != "" {
		t.Fatalf("子代理会话应放行：%s", r)
	}
	if r := hook([]string{codexCorrection, codexCorrection, codexCorrection, codexCorrection, change}, map[string]any{"agent_id": "child"}); r != "" {
		t.Fatalf("带 agent_id 应放行：%s", r)
	}
}

// 本轮派出、没交回的 agent-hub 子代理：Stop 拦一次要求 wait，不按后台等待放行；别的子代理仍放行（A21a12）。
func TestStopWaitsHubAgent(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	launch := `{"type":"user","message":{"content":[{"type":"tool_result","content":"Async agent launched"}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a1"}}` + "\n"
	hand := `{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n"
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	meta := func(typ string, done bool) {
		b, _ := json.Marshal(map[string]any{"agentType": typ, "finished": done})
		os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), b, 0o666)
	}
	sid := "own-sid"
	turn := func(lines string) stopTurn {
		os.WriteFile(tr, []byte(lines), 0o666)
		return claudeStopTurn(tr, sid, "")
	}
	meta("agent-hub:checker", false)
	got := turn(sU + launch + sDone)
	if len(got.hub) != 1 || got.waiting {
		t.Fatalf("复核没交回：hub=%v waiting=%v", got.hub, got.waiting)
	}
	if r := stopReason("claude", sid, tr, got); !strings.Contains(r, " wait --transcript ") || !strings.Contains(r, "a1") {
		t.Fatalf("应拦下要求 wait：%q", r)
	}
	if r := stopReason("claude", sid, tr, got); r != "" {
		t.Fatalf("一轮只拦一次：%q", r)
	}
	if got := turn(sU + launch + hand + sDone); len(got.hub) != 0 {
		t.Fatalf("交回后不再等：%v", got.hub)
	}
	meta("general-purpose", false)
	if got := turn(sU + launch + sDone); len(got.hub) != 0 || !got.waiting {
		t.Fatalf("别的子代理仍按后台等待放行：hub=%v waiting=%v", got.hub, got.waiting)
	}
	meta("agent-hub:checker", false)
	if got := turn(launch + sU + sDone); len(got.hub) != 0 {
		t.Fatalf("上一轮派的不算本轮：%v", got.hub)
	}
}

// 从命令入口验收。先让进程实际等待，再追加宿主的终态。失败也会写 finished=true。
func TestWaitCommand(t *testing.T) {
	for _, tc := range []struct {
		status, want string
		code         int
	}{
		{"completed", "已交回", 0},
		{"waiting", "已交回", 0},
		{"failed", "失败", 1},
		{"killed", "取消", 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			dir := t.TempDir()
			sub := filepath.Join(dir, "s", "subagents")
			if err := os.MkdirAll(sub, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			tr := filepath.Join(dir, "s.jsonl")
			meta := filepath.Join(sub, "agent-a1.meta.json")
			write(tr, sU)
			if tc.status == "waiting" {
				write(tr, sU+`{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a1</task-id>\n<summary>Agent is waiting on its own background work</summary>\n</task-notification>"}`+"\n")
			}
			write(meta, `{"agentType":"agent-hub:checker","finished":false}`)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "wait", "--transcript", tr, "a1")
			cmd.Env = append(os.Environ(), "AGENT_HUB_AS_MAIN=1")
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				t.Fatalf("终态到来前就退出：%v %s", err, &out)
			case <-time.After(250 * time.Millisecond):
			}
			if tc.status == "waiting" {
				// 父记录不再追加。已启动的 wait 仍须发现迟到的交回。
				write(filepath.Join(sub, "agent-a1.jsonl"), claudeHandback("late", "完成", true))
				if err := <-done; err != nil || !strings.Contains(out.String(), "已交回") {
					t.Fatalf("迟到的交回：%v %s", err, &out)
				}
				return
			}
			if tc.status != "killed" {
				write(filepath.Join(sub, "agent-a1.jsonl"), sDone)
				write(meta, `{"agentType":"agent-hub:checker","finished":true}`)
			}
			f, err := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			_, err = fmt.Fprintf(f, `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a1</task-id>\n<status>%s</status>\n</task-notification>"}`+"\n", tc.status)
			if f.Close() != nil || err != nil {
				t.Fatal("写入终态失败")
			}
			err = <-done
			if cmd.ProcessState.ExitCode() != tc.code || !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "a1") || tc.code != 0 && strings.Contains(out.String(), "已交回") {
				t.Fatalf("等待结果不符：%v %s", err, &out)
			}
		})
	}
}

func claudeHandback(id, message string, success bool) string {
	b, _ := json.Marshal(message)
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-15T10:00:02Z","message":{"content":[{"type":"tool_use","id":"%s","name":"SubagentHandback","input":{"message":%s}}]}}
{"type":"user","timestamp":"2026-12-15T10:00:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"%s","content":"{\"success\":%t}"}]}}
`, id, b, id, success)
}

func TestClaudeHandback(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	const sid = "test-handback"
	tr := filepath.Join(t.TempDir(), sid+".jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	child := filepath.Join(sub, "agent-a1.jsonl")
	write(filepath.Join(sub, "agent-a1.meta.json"), `{"agentType":"agent-hub:checker"}`)
	launch := sU + sReview(sid) + `{"type":"user","timestamp":"2026-12-15T10:00:01Z","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"a1","prompt":"停下复核"}}` + "\n"
	waiting := `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-15T10:00:04Z","content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent is waiting on its own background work</summary>\n</task-notification>"}` + "\n"
	resume := `{"type":"user","timestamp":"2026-12-15T10:00:05Z","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"resumedAgentId":"a1"}}` + "\n"
	stopped := `{"type":"assistant","timestamp":"2026-12-15T10:00:05Z","message":{"content":[{"type":"tool_use","name":"TaskStop","input":{"task_id":"a1"}}]}}` + "\n"
	again := launch + waiting + resume + strings.Replace(waiting, "04Z", "06Z", 1)
	done := claudeHandback("a", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜完成", true)
	todo := claudeHandback("b", "继续\n- 第 1 行：未做｜补测", true)
	failed := claudeHandback("c", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜完成", false)
	old, oldPoll := waitMax, waitPoll
	waitMax, waitPoll = 50*time.Millisecond, 10*time.Millisecond
	defer func() { waitMax, waitPoll = old, oldPoll }()
	for _, tc := range []struct {
		name, parent, log, gap string
		wait                   bool
	}{
		{"旧交回", again, done, "", true},
		{"调用早于续跑，结果在续跑后", again, strings.Replace(done, "03Z", "07Z", 1), "", true},
		{"调用编号不符", launch + waiting, strings.Replace(done, "\"tool_use_id\":\"a\"", "\"tool_use_id\":\"x\"", 1), "", true},
		{"失败不能覆盖成功", launch + waiting, todo + failed + sDone, "未做", false},
		{"已完成也不采信失败", launch + handA, todo + failed, "未做", false},
		{"续跑后成功", again, todo + strings.ReplaceAll(done, "10:00:", "10:01:"), "", false},
		{"交回后停掉它留下的命令", launch + waiting + stopped, done, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tr, tc.parent)
			write(child, tc.log)
			got := claudeStopTurn(tr, sid, "")
			if (len(got.hub) != 0) != tc.wait || (got.list != "") != (tc.gap != "") || !strings.Contains(got.list, tc.gap) {
				t.Errorf("hub=%v list=%q", got.hub, got.list)
			}
			err := waitAgents([]string{"--transcript", tr, "a1"}, &bytes.Buffer{})
			if (err != nil) != tc.wait || err != nil && !strings.Contains(err.Error(), "超时") {
				t.Errorf("wait=%v", err)
			}
		})
	}
	write(tr, launch+waiting+stopped)
	write(child, "")
	if err := waitAgents([]string{"--transcript", tr, "a1"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "取消") {
		t.Errorf("没交回就停掉的，照旧算取消：%v", err)
	}
	// 复核判了继续，照它派的代理还在干活：是在等，不是停。后台命令可能一直不停，照旧要拦
	write(child, todo)
	for name, run := range map[string]string{"代理": `"isAsync":true,"agentId":"w1"`, "命令": `"backgroundTaskId":"b1"`} {
		write(tr, launch+handA+`{"type":"user","timestamp":"2026-12-15T10:00:08Z","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{`+run+"}}\n"+sDone)
		if got := claudeStopTurn(tr, sid, ""); got.list == "" || got.waiting != (name == "代理") {
			t.Errorf("%s还在跑：waiting=%v list=%q", name, got.waiting, got.list)
		}
	}
	write(child, done)
	for _, parent := range []string{launch, again} {
		write(tr, parent)
		if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); !strings.Contains(r, " wait ") {
			t.Errorf("每次派发或续跑分别提醒：%q", r)
		}
	}
	// 父记录只报 waiting。迟到的成功交回要采用，新输入来了以后才到的也算：它答的是派出时的清单（A21b12c）。新输入第 6 行仍要交代。
	next := `{"type":"user","timestamp":"2026-12-15T10:02:00Z","message":{"content":"下一件事"}}` + "\n"
	write(tr, launch+waiting+next)
	for _, tc := range []struct{ log, want string }{
		{strings.ReplaceAll(done, "10:00:", "10:01:"), "[6]"},
		{strings.ReplaceAll(done, "10:00:", "10:03:"), "[6]"},
		{done + strings.ReplaceAll(todo, "10:00:", "10:01:"), "[1 6]"},
	} {
		write(child, tc.log)
		scan, err := reviewScan("claude", tr, sid)
		must := scan.must
		if err != nil || fmt.Sprint(must) != tc.want {
			t.Errorf("迟到交回，清单应为 %s，得到 %v %v", tc.want, must, err)
		}
	}
}

func TestWaitAgents(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(tr, []byte(handA), 0600)
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(sDone), 0600)
	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
	os.WriteFile(filepath.Join(sub, "agent-a2.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
	old, oldPoll := waitMax, waitPoll
	waitMax, waitPoll = 50*time.Millisecond, 10*time.Millisecond
	defer func() { waitMax, waitPoll = old, oldPoll }()
	var b bytes.Buffer
	if err := waitAgents([]string{"--transcript", tr, "a1"}, &b); err != nil || !strings.Contains(b.String(), "已交回") {
		t.Fatalf("已结束：%v %q", err, b.String())
	}
	b.Reset()
	if err := waitAgents([]string{"--transcript", tr, "a1", "a2"}, &b); err == nil || !strings.Contains(err.Error(), "a2") || !strings.Contains(err.Error(), "超时") || strings.Contains(b.String(), "已交回") {
		t.Fatalf("没结束要报超时：%v %q", err, b.String())
	}
	os.WriteFile(tr, []byte(strings.ReplaceAll(handA, "a1", "a2")), 0600)
	if err := waitAgents([]string{"--transcript", tr, "a2"}, &b); err == nil || !strings.Contains(err.Error(), "未找到回信") {
		t.Fatalf("完成通知没有对应回信：%v %q", err, b.String())
	}

	// A21b12a：子代理已交回、自己的后台命令没结束，平台只发 waiting 通知。按一次真实停下复核的记录结构造。
	waiting := `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a3</task-id>\n<status>completed</status>\n<summary>Agent \"停下复核\" is waiting on its own background work</summary>\n</task-notification>"}` + "\n"
	handback := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_h","name":"SubagentHandback","input":{"message":"提问\n依据"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"tool_use_id":"toolu_h","type":"tool_result","content":[{"type":"text","text":"{\"success\":true,\"message\":\"Report delivered to your caller.\"}"}]}]}}` + "\n"
	os.WriteFile(tr, []byte(waiting), 0600)
	os.WriteFile(filepath.Join(sub, "agent-a3.jsonl"), []byte(handback), 0600)
	b.Reset()
	if err := waitAgents([]string{"--transcript", tr, "a3"}, &b); err != nil || !strings.Contains(b.String(), "已交回") {
		t.Fatalf("已交回、只剩自己的后台命令，应算交回：%v %q", err, b.String())
	}
	os.WriteFile(filepath.Join(sub, "agent-a3.jsonl"), []byte(sDone), 0600)
	if err := waitAgents([]string{"--transcript", tr, "a3"}, &b); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("没交回的 waiting 不算结束：%v %q", err, b.String())
	}
}

// A21b12：停下复核清单按程序列的输入行机械核，判词写"交付"也不算数。
func TestListGap(t *testing.T) {
	must, all := []int{3, 9}, map[int]bool{3: true, 7: true, 9: true}
	for _, tc := range []struct {
		name, reply string
		block       bool
	}{
		{"都做了", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a.go\n- 第 9 行：已做｜测试", false},
		{"粗体判词", "**交付**\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：用户说不做｜第 7 行\n- 第 9 行：已做｜a", false},
		{"不能用更早的输入撤销", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：用户说不做｜第 7 行", true},
		{"不能自引", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：已被取代｜第 9 行", true},
		{"没有证据", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜ \n- 第 9 行：已做｜a", true},
		{"标签没有分隔符", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做\n- 第 9 行：已做｜a", true},
		{"引用不是清单", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n上次写了第 3 行：已做｜a\n- 第 9 行：已做｜a", true},
		{"重复条目", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 3 行：已做｜b\n- 第 9 行：已做｜a", true},
		{"未知判词", "通过\n- 第 3 行：已做｜a\n- 第 9 行：已做｜a", true},
		{"未做", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：未做｜没复测", true},
		{"漏列", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a", true},
		{"没有清单", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n都做完了", true},
		{"不做引的不是输入", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：用户说不做｜第 8 行", true},
		{"报告改题引用两条补充", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已被取代｜第 7、9 行\n- 第 9 行：已做｜报告", false},
		{"报告混入代理转述", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已被取代｜第 7、8、9 行\n- 第 9 行：已做｜报告", true},
		{"取消发布两次确认", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：用户说不做｜第 7 、 9 行\n- 第 9 行：已做｜取消发布", false},
		{"取消发布混入自引", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：用户说不做｜第 7、3 行\n- 第 9 行：已做｜取消发布", true},
		{"空行号", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已被取代｜第 7、、9 行\n- 第 9 行：已做｜报告", true},
		{"取代没引行", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已被取代｜后来改了\n- 第 9 行：已做｜a", true},
		{"交付却待用户", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜要用户的账号", true},
		{"提问且待用户", "提问\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜要用户的账号", false},
		{"做不到可以交付（A21b12g）", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜多 5 页｜光正文就要 60 页", false},
		{"做不到只写差什么：网页", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜新排版好了一半，仍有错位", true},
		{"做不到只写差什么就提问：报告", "提问\n- 第 3 行：待用户｜选封面\n- 第 9 行：做不到｜还有两章对不上｜ ", true},
		{"做不到只写差什么，但还在继续", "继续\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜还有两章对不上", false},
		{"做不到缺依据", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜ ", true},
		{"还有未做却判提问", "提问\n- 第 3 行：未做｜没复测\n- 第 9 行：待用户｜要用户的账号", true},
		{"阻塞却待用户（A21b12a）", "阻塞\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜缺动用预算的授权", true},
		{"继续且待用户", "继续\n- 第 3 行：已做｜a\n- 第 9 行：待用户｜要用户的账号", false},
		{"缺其他一行：报告的窄委派做完了，总要求没达到", "交付\n- 目标：达到｜成品里看到了\n正文：不能宣称全书已校完\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b", true},
		{"阻塞也要写其他一行", "阻塞\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b", true},
		{"其他未做：报告", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 其他没达到的：未做｜“全书每个数都要对上出处”，第四章没对", true},
		{"其他未做：网页", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n其他没达到的: 未做|“平板上也要能点”，没在平板上试", true},
		{"其他待用户", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 其他没达到的：待用户｜选封面", true},
		{"其他做不到缺依据", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 其他没达到的：做不到｜", true},
		{"其他做不到有依据", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 其他没达到的：做不到｜原书失传，三处馆藏都查过", false},
		{"其他一行带加粗和句号", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- **其他没达到的：**无。", false},
		{"冒号后空格再加粗", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- **其他没达到的**： **无**", false},
		{"其他一行加引号", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- “其他没达到的”：没有", false},
		{"无法不是无", "交付\n- 目标：达到｜成品里看到了\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 其他没达到的：无法证明网页上能点", true},
		{"缺目标一行：改价", "交付\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b", true},
		{"目标没写看到什么：改价", "交付\n- 目标：达到｜ \n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b", true},
		{"逐行都标已做，目标没达到：海报", "交付\n- 目标：没达到｜字还是看不清\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b", true},
		{"没交付的不用写目标", "阻塞\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：做不到｜缺原件｜三处馆藏都查过", false},
		{"清单外的更早输入标未做", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 3 行：已做｜a\n- 第 9 行：已做｜b\n- 第 7 行：未做｜本轮材料里没证据", false},
	} {
		if got := listGap(tc.reply, must, all, nil); (got != "") != tc.block {
			t.Errorf("%s: want block %v, got %q", tc.name, tc.block, got)
		}
	}
}

// Claude：读本轮 review 之后交回的停下复核的最后回复；没派复核也拦一次。
func TestStopClaudeList(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	sid := "own-sid"
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
	launch := `{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"a1","prompt":"停下复核，摘要文件 x"}}` + "\n"
	hand := `{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n"
	reply := func(msg string) {
		os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(claudeHandback("call", msg, true)), 0o666)
	}
	run := func(lines string) string {
		os.WriteFile(tr, []byte(lines), 0o666)
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		return claudeStopTurn(tr, sid, "").list
	}
	full := sU + sReview(sid) + sRes + sAgent + launch + hand + sDone
	reply("交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜a.go")
	for _, c := range []struct{ end, want string }{
		{strings.Replace(hand, "completed", "failed", 1), "失败"},
		{strings.Replace(hand, "completed", "killed", 1), "取消"},
		{`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskStop","input":{"task_id":"a1"}}]}}` + "\n", "取消"},
	} {
		if got := run(strings.Replace(full, hand, c.end, 1)); !strings.Contains(got, c.want) || !strings.Contains(got, "重派") {
			t.Errorf("中断前的答复不能当成交付：%q", got)
		}
	}
	// 用户停掉的这一轮不重派，动了手、问了用户也不叫；下一轮、代理自己停的、停后续跑又交回的照旧
	stopped := func(by string) string {
		return `{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>killed</status>\n<summary>Agent \"停下复核\" was stopped by ` + by + `</summary>\n</task-notification>"}}` + "\n"
	}
	for _, c := range []struct {
		name, lines string
		block       bool
	}{
		{"用户停的", strings.Replace(full, hand, stopped("user"), 1), false},
		{"用户停的，同一轮又动手、提问", strings.Replace(full, hand, stopped("user"), 1) + sBash + sRes + sAsk, false},
		{"用户停的，下一轮又动手", strings.Replace(full, hand, stopped("user"), 1) + sU + sBash + sRes + sDone, true},
		{"用户停的，续跑后交回未做", strings.Replace(full, hand, stopped("user")+hand, 1), true},
		{"代理停的", strings.Replace(full, hand, stopped("Claude"), 1), true},
		{"停过以后会话又派了一次，标了未做", strings.Replace(full, hand, stopped("user"), 1) + sU + sBash + sRes + full, true},
	} {
		reply("继续\n- 其他没达到的：无\n- 第 1 行：未做｜没复测")
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		os.WriteFile(tr, []byte(c.lines), 0o666)
		if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); (r != "") != c.block {
			t.Errorf("%s：拦=%q，应为 %v", c.name, r, c.block)
		}
	}
	// 首行写错：清单标了未做的按继续算，不重派；没标未做的仍重派
	for body, want := range map[string]bool{
		"继续中\n- 其他没达到的：无\n- 第 1 行：未做｜没复测":  false,
		"可以停下\n- 其他没达到的：无\n- 第 1 行：已做｜a.go": true,
		"继续中\n先看未做的那几行":                      true,
	} {
		reply(body)
		if got := run(full); strings.Contains(got, "重派") != want || got == "" {
			t.Errorf("%q：%q，重派应为 %v", body, got, want)
		}
	}
	os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜a.go"}]}}`), 0600)
	if got := run(full); got != "" {
		t.Fatalf("清单合格应放行：%q", got)
	}
	reply("交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：未做｜没复测")
	if got := run(full); !strings.Contains(got, "第 1 行未做") {
		t.Fatalf("未做应拦：%q", got)
	}
	os.WriteFile(tr, []byte(full), 0o666)
	turn := claudeStopTurn(tr, sid, "")
	if r := stopReason("claude", sid, tr, turn); !strings.Contains(r, "第 1 行未做") || strings.Contains(r, "现在在") {
		t.Fatalf("Stop 应拦，只有未做时不叫立刻复核（A21b2c1e）：%q", r)
	}
	if r := stopReason("claude", sid, tr, turn); r != "" {
		t.Fatalf("清单一轮只拦一次：%q", r)
	}
	// 照判词动了手也先叫它接着做，又动了手才要求复核（A21b2c1f）。
	os.RemoveAll(filepath.Join(hubHome(), "sessions"))
	for i, want := range []string{stopActText, stopIdleText, stopActText} {
		if i != 1 {
			full += sBash + sRes + sDone
		}
		os.WriteFile(tr, []byte(full), 0o666)
		if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); (r == "") != (want == "") || !strings.Contains(r, want) {
			t.Fatalf("动手后第 %d 次停，要 %q：%q", i+1, want, r)
		}
	}
	// 本轮已因提问拦过，又带着提问停。
	os.RemoveAll(filepath.Join(hubHome(), "sessions"))
	stopReason("claude", sid, tr, stopTurn{round: 1, ask: true})
	asked := stopTurn{round: 1, ask: true, acted: true, actedAt: 9, list: listTodo + "第 1 行未做。"}
	if r := stopReason("claude", sid, tr, asked); !strings.Contains(r, stopActText) || strings.Contains(r, stopAskText) {
		t.Fatalf("提问只说一次，动了手照旧先比：%q", r)
	}
	if r := stopReason("claude", sid, tr, asked); !strings.Contains(r, stopIdleText) {
		t.Fatalf("还是要问，得有人核过该不该问：%q", r)
	}
	// Claude 端也一样：头一次判做不到，先叫新代理找新做法（A21b12h）。
	os.RemoveAll(filepath.Join(hubHome(), "sessions"))
	reply("阻塞\n- 第 1 行：做不到｜三种排版都放不下｜字数超出版面上限\n- 其他没达到的：无")
	os.WriteFile(tr, []byte(sU+sReview(sid)+sRes+sAgent+launch+hand+sDone), 0o666)
	if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); !strings.Contains(r, "第 1 行。"+cannotText(sid)) {
		t.Fatalf("头一次判做不到应拦：%q", r)
	}
	if got := run(sU + sReview(sid) + sRes + sDone); !strings.Contains(got, "没有派停下复核") {
		t.Fatalf("跑了 review 没派复核应拦：%q", got)
	}
	// 没派复核、清单漏列都是复核本身无效，照旧叫立刻复核（A21b2c1e）
	for _, list := range []string{"这一轮跑了 review，之后没有派停下复核。", listGap("交付", []int{1}, map[int]bool{1: true}, nil)} {
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		if r := stopReason("claude", sid, tr, stopTurn{round: 1, list: list}); !strings.Contains(r, "现在在") {
			t.Fatalf("复核无效应叫立刻复核：%q", r)
		}
	}
	if got := run(sU + sReview(sid) + sRes + launch + hand + sReview(sid) + sRes + sDone); !strings.Contains(got, "没有派停下复核") {
		t.Fatalf("复核派在最后一次 review 之前，不算：%q", got)
	}
	if got := run(sU + sBash + sRes + sDone); got != "" {
		t.Fatalf("没跑 review 不查清单：%q", got)
	}
	// 复核放行后，动过几处也不再整份重派（A21b2c1g）。又派了活、停下被拦过又接着干、清单还有未做、判交付却去问、判提问却没问，照旧拦。
	worker := strings.Replace(sAgent, "agent-hub:checker", "general-purpose", 1)
	stopped2 := `{"type":"user","isMeta":true,"message":{"content":"Stop hook feedback:\n[表还没对完]: 接着对"}}` + "\n"
	resumeW := `{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"success":true,"resumedAgentId":"w9"}}` + "\n" +
		`{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>w9</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n"
	deliver, ask := "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜a.go", "提问\n- 其他没达到的：无\n- 第 1 行：待用户｜要签字"
	for _, c := range []struct {
		body, after string
		want        bool
	}{
		{deliver, sBash + sRes + sDone, false},
		{deliver, sBash + sRes + sAsk, true},
		{deliver, sBash + sRes + worker + sRes + sBash + sRes + sDone, true},
		{deliver, resumeW + sBash + sRes + sDone, true},
		{deliver, sBash + sRes + sDone + stopped2 + sBash + sRes + sDone, true},
		{deliver, sDone + strings.Replace(stopped2, "[表还没对完]: 接着对", goalLateClaude, 1) + sBash + sRes + sDone, false}, // 只叫写目标，写完还是同一份活
		{deliver, sDone + strings.Replace(stopped2, "[表还没对完]: 接着对", stopIdleText+goalLateToo, 1) + sBash + sRes + sDone, true}, // 还叫了别的
		{"继续\n- 其他没达到的：无\n- 第 1 行：未做｜没复测", sBash + sRes + sDone, true},
		{ask, sBash + sRes + sAsk, false},
		{ask, sAsk, false},
		{ask, sAsk + stopped2 + sReviewSaid(sid, reviewSettled) + sAsk, false}, // 说了不派第二份，就得让它停
		{ask, sBash + sRes + sDone, true},
		{ask, sBash + sRes + worker + sRes + sBash + sRes + sAsk, true},
		{"提问\n- 其他没达到的：无\n- 第 1 行：未做｜没复测", sBash + sRes + sAsk, true},
	} {
		os.RemoveAll(filepath.Join(hubHome(), "sessions", sid+".stop.json"))
		reply(c.body)
		os.WriteFile(tr, []byte(sU+sReview(sid)+sRes+sAgent+launch+hand+c.after), 0o666)
		if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); (r != "") != c.want {
			t.Errorf("%q 之后 %q：拦=%q，应为 %v", c.body, c.after, r, c.want)
		}
	}
	// 头一次把目标写给他的那次停下：判了交付，只剩问目标对不对，放；判了提问又动手、没问，或判了交付还问别的，照旧拦
	const goal = "🎯🎯 本会话目标：一页价目表。"
	for i, c := range []struct {
		body, last string
		want       bool
	}{{deliver, goal + "对吗？", false}, {ask, goal, true}, {deliver, goal + "旧表要不要删？对吗？", true}} {
		id := "goal" + strings.Repeat("a", i)
		rows := strings.ReplaceAll(sU+sReview(sid)+sRes+sAgent+launch+hand+sBash+sRes+sDone, sid, id)
		reply(c.body)
		own := filepath.Join(filepath.Dir(tr), id+".jsonl")
		os.MkdirAll(filepath.Join(filepath.Dir(tr), id), 0o777)
		os.CopyFS(filepath.Join(filepath.Dir(tr), id, "subagents"), os.DirFS(sub))
		os.WriteFile(own, []byte(rows), 0o666)
		turn := claudeStopTurn(own, id, c.last)
		goalStop("claude", id, own, c.last, &turn)
		if c.want { // 这一轮已因提问拦过，提问那条不再出声，要靠动手那条拦住
			stopReason("claude", id, own, stopTurn{round: turn.round, check: turn.check, ask: true})
		}
		if r := stopReason("claude", id, own, turn); (r != "") != c.want {
			t.Errorf("%q 之后 %q：拦=%q，应为 %v", c.body, c.last, r, c.want)
		}
	}
	// 这一轮已因提问拦过，判了交付又动手、又提问：提问只拦一次，要靠动手那条拦住。
	reply(deliver)
	os.RemoveAll(filepath.Join(hubHome(), "sessions", sid+".stop.json"))
	stopReason("claude", sid, tr, stopTurn{round: 1, ask: true})
	os.WriteFile(tr, []byte(sU+sReview(sid)+sRes+sAgent+launch+hand+sBash+sRes+sAsk), 0o666)
	if r := stopReason("claude", sid, tr, claudeStopTurn(tr, sid, "")); r == "" {
		t.Error("判交付却又提问，应拦")
	}
	// 说明里提到停下复核的普通代理，不是停下复核。
	other := strings.Replace(launch, `"prompt":"停下复核`, `"prompt":"查一下停下复核`, 1)
	if other == launch {
		t.Fatal("样本没有派发文字")
	}
	if got := run(sU + sReview(sid) + sRes + other + hand + sDone); !strings.Contains(got, "没有派停下复核") {
		t.Fatalf("普通代理不能当成复核：%q", got)
	}
}

// Codex：判词"交付"但清单有未做，或没有清单，Stop 拦一次。
func TestStopCodexList(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b)
	}
	activity := func(kind string) string {
		return event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": kind, "agent_thread_id": "check-1"})
	}
	result := func(payload string) string {
		msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n" + payload
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		return string(b)
	}
	prepare := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()})
	for _, tc := range []struct {
		payload string
		block   bool
	}{
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜现场", false},
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：未做｜没复测", true},
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n证据来自现场", true},
	} {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		rows := codexCorrection + "\n" + prepare + "\n" + activity("started") + "\n" + activity("completed") + "\n" + result(tc.payload) + "\n"
		os.WriteFile(tr, []byte(rows), 0600)
		turn, _ := codexStopTurn(tr, sid, "done")
		r := stopReason("codex", sid, tr, turn)
		if (r != "") != tc.block || (tc.block && !strings.Contains(r, "清单")) {
			t.Errorf("%q: want block %v, got %q", tc.payload, tc.block, r)
		}
		if tc.block {
			if r := stopReason("codex", sid, tr, turn); r != "" {
				t.Errorf("一轮只拦一次：%q", r)
			}
			os.WriteFile(tr, []byte(rows+event(map[string]any{"type": "CommandExecution", "exit_code": 0})+"\n"), 0600)
			turn, _ = codexStopTurn(tr, sid, "done")
			if r := stopReason("codex", sid, tr, turn); !strings.Contains(r, stopActText) {
				t.Errorf("清单没交代清，补做以后没要求重核：%q", r)
			}
		}
	}
	// 头一次判做不到又要停：先叫新代理找新做法。再判就放行。改回未做以后重新算头一次。换新一轮也记得。
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	const cannot, other = "\n- 第 1 行：做不到｜三种排版都放不下\n- 其他没达到的：无", "\n- 第 1 行：已做｜现场\n- 其他没达到的：做不到｜旧稿找不到"
	for i, tc := range []struct {
		payload string
		want    string
	}{
		{"阻塞" + cannot, "第 1 行。" + cannotText(sid)}, {"阻塞" + cannot, ""}, {"交付" + cannot, ""},
		{"继续\n- 第 1 行：未做｜还有一种排版没试", "第 1 行未做"},
		{"交付" + cannot, "第 1 行。" + cannotText(sid)},
		{"交付" + other, "其他没达到的。" + cannotText(sid)}, {"交付" + other, ""},
		{"继续" + cannot, "要求继续"}, {"提问" + cannot, "第 1 行。" + cannotText(sid)}, {"提问" + cannot, ""},
		{"交付\n- 目标：达到｜成品里看到了\n- 第 1 行：已做｜现场\n- 其他没达到的：无", ""}, {"交付" + cannot, "第 1 行。" + cannotText(sid)}, {"交付" + cannot, ""},
	} {
		turn := stopTurn{round: i + 1, check: stopCheck{path: "/root/c" + strconv.Itoa(i), completed: true, reply: tc.payload, verdict: listVerdict(tc.payload)}}
		if tc.want == "第 1 行未做" {
			turn.list = listGap(tc.payload, []int{1}, map[int]bool{1: true}, nil)
		}
		r := stopReason("codex", sid, tr, turn)
		if (r == "") != (tc.want == "") || !strings.Contains(r, tc.want) || strings.Contains(r, cannotText(sid)) != strings.Contains(tc.want, cannotText(sid)) {
			t.Errorf("第 %d 次复核：want %q, got %q", i+1, tc.want, r)
		}
		if tc.want != "" && (strings.Contains(r, "现在在") || !strings.Contains(r, stopActText)) {
			t.Errorf("第 %d 次复核：应先去做，不是立刻重派：%q", i+1, r)
		}
		// 找过新做法仍做不到就放行，不要求它提问：没有要问的、没人在场的轮次会一直出不去。
		if again := stopReason("codex", sid, tr, turn); again != "" {
			t.Errorf("同一份复核拦了两次：%q", again)
		}
	}
	// 缺依据要立刻重核：不同时叫它去找新做法。没重核又停，才叫。
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	const bare = "交付\n- 目标：达到｜成品里看到了\n- 第 1 行：做不到｜三种排版都放不下\n- 其他没达到的：无"
	for i, want := range []string{"第 1 行做不到但没写", cannotText(sid), ""} {
		turn := stopTurn{round: 1, list: listGap(bare, []int{1}, map[int]bool{1: true}, nil), check: stopCheck{path: "/root/bare", completed: true, reply: bare, verdict: "交付"}}
		r := stopReason("codex", sid, tr, turn)
		if (r == "") != (want == "") || !strings.Contains(r, want) || strings.Contains(r, cannotText(sid)) != (i == 1) || strings.Contains(r, "现在在") != (i == 0) {
			t.Errorf("缺依据第 %d 次停：want %q, got %q", i+1, want, r)
		}
	}
	// 列着的行和清单外的都头一次做不到：先只拦列着的；下一次拦清单外的，仍先点列着的；再判才放行。
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	for i, tc := range []struct{ payload, want, not string }{
		{"交付\n- 目标：达到｜成品里看到了\n- 第 1 行：做不到｜读着还不顺\n- 其他没达到的：做不到｜没请第二个人试读", "第 1 行。" + cannotText(sid), "其他没达到的"},
		{"交付\n- 目标：达到｜成品里看到了\n- 第 1 行：做不到｜读着还不顺\n- 其他没达到的：做不到｜没请第二个人试读", "第 1 行" + stopMainText + "复核头一次判做不到：其他没达到的。" + cannotText(sid), "做不到：第 1 行"},
		{"交付\n- 目标：达到｜成品里看到了\n- 第 1 行：做不到｜读着还不顺\n- 其他没达到的：做不到｜没请第二个人试读", "", "派新的"},
		// 又来一条列着的头一次做不到：不把查明过的旧行叫回来重做。
		{"交付\n- 目标：达到｜成品里看到了\n- 第 1 行：做不到｜读着还不顺\n- 第 9 行：做不到｜资料已毁", "第 9 行。" + cannotText(sid), "第 1 行"},
	} {
		turn := stopTurn{round: i + 1, check: stopCheck{path: "/root/o" + strconv.Itoa(i), completed: true, reply: tc.payload, verdict: "交付"}}
		if r := stopReason("codex", sid, tr, turn); !strings.Contains(r, tc.want) || strings.Contains(r, tc.not) {
			t.Errorf("主次第 %d 次：%q", i+1, r)
		}
	}
	// 提问结尾带问号时，也只叫去找新做法，不同时叫它立刻重派复核。
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	asking := stopTurn{round: 1, ask: true, acted: true, actedAt: 9, check: stopCheck{path: "/root/ask", completed: true, reply: "提问" + cannot, verdict: "提问"}}
	if r := stopReason("codex", sid, tr, asking); !strings.Contains(r, cannotText(sid)) || strings.Contains(r, stopAskText) || strings.Contains(r, "现在在") {
		t.Errorf("提问带做不到：%q", r)
	}
	// 换了记录文件，同一行号是另一句话，重新算头一次。
	turn := stopTurn{round: 99, check: stopCheck{path: "/root/new", completed: true, reply: "阻塞" + cannot, verdict: "阻塞"}}
	if r := stopReason("codex", sid, tr+"_2.jsonl", turn); !strings.Contains(r, cannotText(sid)) {
		t.Errorf("换段后的行号沿用了旧段的记录：%q", r)
	}
	main, _, err := reviewEvidence("codex", tr)
	if err != nil || !strings.Contains(main, "停下复核清单要逐条交代的输入\n\n第 1 行") {
		t.Fatalf("材料应列出要交代的输入：%v", err)
	}
}

// 记录换段后，review 的材料要带前段打的字（A21b12h）。
func TestReviewListsEarlierSegment(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := filepath.Join(filepath.Dir(codexTranscript(t, codexCorrection)), "rollout-2026-12-12T20-00-00-"+sid+"_"+csTop+".jsonl")
	writeFile(tr, []byte(`{"timestamp":"2026-12-12T12:00:00Z","type":"session_meta","payload":{}}`+"\n"+codexCorrection+"\n"))
	b, _ := json.Marshal(saidRecord{Time: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), Text: "全书每个数都要对上出处"})
	os.MkdirAll(filepath.Dir(saidFile(sid)), 0o777)
	writeFile(saidFile(sid), append(b, '\n'))
	var out bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(hubHome(), "sessions", sid+".review.md")); !strings.Contains(got, "全书每个数都要对上出处") {
		t.Errorf("材料没带前段打的字：%s", got)
	}
}

// 同一轮上次停下复核判继续、不到期限时，review 不再派复核；过了期限或有新输入照派（A21b2c1e）
func TestReviewReusesRecentContinue(t *testing.T) {
	isolateReview(t)
	defer func() { now = time.Now }()
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"timestamp": "2026-12-14T10:00:00Z", "type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b)
	}
	msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n继续\n- 第 1 行：未做｜还差"
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
	rows := codexCorrection + "\n" + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) + "\n" +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "c1"}) + "\n" +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "c1"}) + "\n" + string(b) + "\n"
	run := func(rows string, at string) string {
		os.WriteFile(tr, []byte(rows), 0o600)
		now = func() time.Time { v, _ := time.Parse(time.RFC3339, at); return v }
		var o bytes.Buffer
		if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &o); err != nil {
			t.Fatal(err)
		}
		return o.String()
	}
	if got := run(rows, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") || !strings.Contains(got, "不派新复核") {
		t.Fatalf("判继续 70 秒后重跑应沿用：%s", got)
	} else {
		checkContinueOrder(t, got)
	}
	stopped := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<hook_prompt hook_run_id=\"stop:9:hooks.json\">复核</hook_prompt>"}]}}` + "\n"
	ran := event(map[string]any{"type": "FileChange"}) + "\n"
	if got := run(strings.Replace(rows, string(b), stopped+string(b), 1)+ran, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
		t.Fatalf("判词到以前拦的不算，应沿用：%s", got)
	}
	if got := run(rows+stopped, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
		t.Fatalf("被拦下、什么都没做，应沿用：%s", got)
	}
	readOnly := event(map[string]any{"type": "CommandExecution", "command": []string{"powershell", "-Command", "git status"}, "exit_code": 0, "aggregated_output": "clean"}) + "\n"
	if got := run(rows+stopped+readOnly, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
		t.Fatalf("判继续后只读查询不该派新复核：%s", got)
	}
	started := `{"timestamp":"2026-12-14T10:00:01Z","type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	workBeforeReply := event(map[string]any{"type": "CommandExecution", "command": []string{"powershell", "-Command", "git commit"}, "exit_code": 0, "aggregated_output": "changed"}) + "\n"
	readBeforeReply := event(map[string]any{"type": "CommandExecution", "command": []string{"powershell", "-Command", "git status"}, "exit_code": 0, "aggregated_output": "clean"}) + "\n"
	lateWork := strings.Replace(rows, string(b)+"\n", started+workBeforeReply+string(b)+"\n", 1)
	if got := run(lateWork+stopped, "2026-12-14T10:01:10Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("检查者回信前的新回合实际命令不该复用旧判词：%s", got)
	}
	lateRead := strings.Replace(rows, string(b)+"\n", started+readBeforeReply+string(b)+"\n", 1)
	if got := run(lateRead+stopped, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
		t.Fatalf("检查者回信前的只读查询不该另派复核：%s", got)
	}
	if got := run(rows+stopped+readOnly+ran, "2026-12-14T10:01:10Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("只读查询后有文件改动，仍应派新复核：%s", got)
	}
	os.WriteFile(childrenFile(sid), []byte(jsonBody([]childRecord{{Session: csChild}})), 0o600)
	report := strings.ReplaceAll(codexRelay("response_item", "send_message_to_thread", "对完了", ""), "main-session", csChild) + "\n"
	if got := run(rows+report, "2026-12-14T10:23:00Z"); strings.Contains(got, "task_name") {
		t.Fatalf("子会话汇报不是新输入，没要结束时应沿用：%s", got)
	}
	if got := run(rows+stopped+report, "2026-12-14T10:23:00Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("子会话交回了新结果、又要结束，应派新复核：%s", got)
	}
	for _, item := range []map[string]any{
		{"type": "FileChange"},
		{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "results"},
		{"type": "SubAgentActivity", "agent_path": "/root/fix", "kind": "completed"},
	} {
		// 会话每出一个阶段结论就重派一次，提示文字管不住（A21b2c1e）。
		worked := rows + event(item) + "\n"
		if got := run(worked, "2026-12-14T10:23:00Z"); strings.Contains(got, "task_name") {
			t.Fatalf("没要结束，做了 %v 就又派复核：%s", item, got)
		}
		if got := run(worked+stopped, "2026-12-14T10:01:10Z"); !strings.Contains(got, "task_name") {
			t.Fatalf("做了 %v 要结束、被拦过，应派新复核：%s", item, got)
		}
	}
	// 判了交付，之后没动过手又来跑：不派第二份。改过、另起一轮又动手、他又说话的照派
	delivered := strings.Replace(rows, `继续\n- 第 1 行：未做｜还差`, `交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜价目表`, 1)
	if delivered == rows {
		t.Fatal("样本没换成交付")
	}
	for extra, again := range map[string]bool{"": false, readOnly: false, ran: true, event(map[string]any{"type": "SubAgentActivity", "agent_path": "/root/fix", "kind": "completed"}) + "\n": true, started + workBeforeReply: true, codexUserLine("再加一页") + "\n": true} {
		if got := run(delivered+extra, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") != again || !again && !strings.Contains(got, "不派第二份") {
			t.Errorf("判了交付又来跑，之后 %.60q，派=%v：%s", extra, again, got)
		}
	}
	// 判了继续，清单却只剩等用户的：会话只能重查状态，每查一次就又派一个，结论都一样（A21b2c1g）。
	checked := event(map[string]any{"type": "CommandExecution", "command": []string{"powershell", "-Command", "git fetch"}, "exit_code": 0, "aggregated_output": ""}) + "\n"
	const undone, none = "- 第 1 行：未做｜还差", "- 其他没达到的：无"
	list := func(marks string) string {
		m, _ := json.Marshal(marks)
		return strings.Replace(rows, undone, strings.Trim(string(m), `"`), 1) + stopped
	}
	waits := list("- 第 1 行：待用户｜缺封面照片\n" + none)
	if got := run(waits+checked, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
		t.Errorf("只剩等用户，重查一遍又派了新复核：%s", got)
	}
	answer := ""
	last := func(rows string) string {
		os.WriteFile(tr, []byte(rows), 0o600)
		turn, _ := codexStopTurn(tr, sid, answer)
		return stopReason("codex", sid, tr, turn)
	}
	if first, again := last(waits), last(waits+checked); !strings.Contains(first, "要求继续") || again != "" {
		t.Errorf("只剩等用户应只拦一次：第一次 %q，重查后 %q", first, again)
	}
	tool := event(map[string]any{"type": "McpToolCall", "server": "node_repl", "tool": "js", "status": "completed"}) + "\n"
	for label, after := range map[string]string{"query": checked, "tool": tool, "read": readOnly, "idle": ""} {
		t.Run("waiting-links-"+label, func(t *testing.T) {
			t.Setenv("AGENT_HUB_HOME", t.TempDir())
			defer func() { answer = "" }()
			body := waits + after
			last(waits)
			dir := t.TempDir()
			path := filepath.Join(dir, "poster.md")
			if err := os.WriteFile(path, []byte("verified"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
				t.Fatal(err)
			}
			answer = "[result](" + filepath.ToSlash(path) + ")"
			if got := last(body); got != "" {
				t.Errorf("文件未变却又拦截：%q", got)
			}
			if got := run(body, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
				t.Errorf("文件未变却又派了复核：%s", got)
			}
			for _, file := range []string{"poster.md", "index.html"} {
				path = filepath.Join(dir, file)
				if err := os.WriteFile(path, []byte("updated"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, now(), now()); err != nil {
					t.Fatal(err)
				}
				answer = "[result](" + filepath.ToSlash(path) + ")"
				if got := last(body); !strings.Contains(got, file) {
					t.Errorf("复核后答复里的文件变了，应拦：%q", got)
				}
				if got := last(body); got != "" {
					t.Errorf("同一文件重复拦截：%q", got)
				}
			}
			answer = ""
			fresh := run(body, "2026-12-14T10:01:10Z")
			next := strings.ReplaceAll(waits, strings.TrimPrefix(name, "/root/"), reviewTask(t, fresh))
			if got := run(next, "2026-12-14T10:01:10Z"); strings.Contains(got, "task_name") {
				t.Errorf("上次复核的文件提醒导致新复核重复派发：%s", got)
			}
		})
	}
	for name, body := range map[string]string{
		"改了文件":     waits + ran,
		"子会话交回了结果": waits + report + checked,
		"还有未做":     list("- 第 1 行：未做｜没复测\n"+none) + checked,
		"清单外还有未做":  list("- 第 1 行：待用户｜缺封面照片\n- 其他没达到的：未做｜没复测") + checked,
		"没写其他一行":   list("- 第 1 行：待用户｜缺封面照片") + checked,
		"重查后子会话才交回": waits + checked + report,
		"清单外做不到": list("- 第 1 行：待用户｜缺封面照片\n- 其他没达到的：做不到｜没凑够样张") + checked,
		"换过回合又跑了命令": waits + `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n" + checked,
		"没有等用户的":   list("- 第 1 行：已做｜a.md\n"+none) + checked,
	} {
		if got := run(body, "2026-12-14T10:23:00Z"); !strings.Contains(got, "task_name") {
			t.Errorf("%s，应派新复核：%s", name, got)
		}
		if turn, _ := codexStopTurn(tr, sid, ""); !turn.acted {
			t.Errorf("%s，停下时也应要求复核", name)
		}
	}
	if got := run(rows, "2026-12-14T11:23:00Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("过了期限应派新复核：%s", got)
	}
	if got := run(rows+codexCorrection+"\n", "2026-12-14T10:01:10Z"); !strings.Contains(got, "task_name") {
		t.Fatalf("有新输入应派新复核：%s", got)
	}
}

// 更早的停下复核标了未做、之后被新输入挤出清单的行，下一次清单照样要交代（A21b12a）。
func TestStopListCarriesOpen(t *testing.T) {
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	sid := "own-sid"
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	sub := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	os.MkdirAll(sub, 0o777)
	check := func(id, msg string) string {
		os.WriteFile(filepath.Join(sub, "agent-"+id+".meta.json"), []byte(`{"agentType":"agent-hub:checker","finished":true}`), 0o666)
		os.WriteFile(filepath.Join(sub, "agent-"+id+".jsonl"), []byte(claudeHandback("call", msg, true)), 0o666)
		return sReview(sid) + sRes + sAgent +
			`{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]},"toolUseResult":{"isAsync":true,"agentId":"` + id + `","prompt":"停下复核，摘要文件 x"}}` + "\n" +
			`{"type":"user","isMeta":true,"message":{"content":"<task-notification>\n<task-id>` + id + `</task-id>\n<status>completed</status>\n</task-notification>"}}` + "\n" + sDone
	}
	next := `{"type":"user","message":{"content":"另一件事"}}` + "\n"
	for _, tc := range []struct {
		second string
		want   string
	}{
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 9 行：已做｜x", "漏了第 1 行"},
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 9 行：已做｜x\n- 第 1 行：未做｜还没达标", "第 1 行未做"},
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 9 行：已做｜x\n- 第 1 行：已做｜y", ""},
	} {
		os.WriteFile(tr, []byte(sU+check("a1", "继续\n- 第 1 行：未做｜没复测")+next+check("a2", tc.second)), 0o666)
		got := claudeStopTurn(tr, sid, "").list
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%q: want %q, got %q", tc.second, tc.want, got)
		}
	}
	// 清单先列等待项，继续做的顺序以检查者的动作和用户最新要求为准。
	pending := check("a2", "继续\n先复测，等原件到手再对照。\n- 第 1 行：待用户｜缺原件\n- 第 9 行：未做｜复测")
	if err := os.WriteFile(tr, []byte(sU+check("a1", "继续\n- 第 1 行：未做｜缺原件")+next+pending), 0600); err != nil {
		t.Fatal(err)
	}
	turn := claudeStopTurn(tr, sid, "")
	reason := stopReason("claude", sid, tr, turn)
	if !strings.Contains(reason, "第 9 行未做") || strings.Contains(reason, "现在在") || stopReason("claude", sid, tr, turn) != "" {
		t.Fatalf("混合待办应先做可做项，且同一提醒只发一次：%s", reason)
	}
	// 标过已做的更早输入不带：早已交付的行列进来会误拦
	os.WriteFile(tr, []byte(sU+check("a1", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜x")+next+check("a2", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 9 行：已做｜x")), 0o666)
	if got := claudeStopTurn(tr, sid, "").list; got != "" {
		t.Errorf("已做的更早输入不该进清单：%q", got)
	}
	// 复核材料生成后别的会话才来的信，复核列不到：先处理，不当漏列叫它马上重核。用户本人的话、派出前就有的信照旧（A21b2c1h）。
	letter := `{"type":"attachment","attachment":{"type":"queued_command","prompt":"<cross-session-message from=\"bridge:x\" from-name=\"对接\">\n委派方第二条\n</cross-session-message>","commandMode":"prompt","origin":{"kind":"peer"}}}` + "\n"
	all := "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜x"
	for _, tc := range []struct {
		name, before, mid string
		redo              bool
	}{
		{"信在派出后到", "", letter, false},
		{"信在派出前到", letter, "", true},
		{"用户在派出后说", "", queuedHuman, true},
	} {
		rows := check("a1", all)
		at := strings.LastIndex(strings.TrimSuffix(rows, sDone), `{"type":"user","isMeta"`)
		os.WriteFile(tr, []byte(sU+tc.before+rows[:at]+tc.mid+rows[at:]), 0o666)
		os.RemoveAll(filepath.Join(hubHome(), "sessions"))
		turn := claudeStopTurn(tr, sid, "")
		got := stopReason("claude", sid, tr, turn)
		if turn.list == "" || strings.Contains(got, "现在在") != tc.redo {
			t.Errorf("%s：马上重核应为 %v：%q %s", tc.name, tc.redo, turn.list, got)
		}
		if stopReason("claude", sid, tr, turn) != "" {
			t.Errorf("%s：没再动手，第二次停应放行", tc.name)
		}
	}
	// 失败、其他角色和错误委托的回信即使写了已做，也不能销项。
	for _, why := range []string{"failed", "wrong role", "other session"} {
		rows := check("a1", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜x")
		switch why {
		case "failed":
			rows = strings.Replace(rows, "<status>completed", "<status>failed", 1)
		case "wrong role":
			os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"agent-hub:worker","finished":true}`), 0o666)
		case "other session":
			rows = strings.Replace(rows, sid, "other-session", 1)
		}
		os.WriteFile(tr, []byte(sU+rows+next+check("a2", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 9 行：已做｜x")), 0o666)
		if got := claudeStopTurn(tr, sid, "").list; !strings.Contains(got, "漏了第 1 行") {
			t.Errorf("%s 不能消掉第 1 行：%q", why, got)
		}
	}
}

func TestStopCodexListCarriesOpen(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	round := reviewRoundWriter(t, tr, sid)
	// 首次复核前连发三条。之后即使检查者漏写、重复写，未核实的中间一条也不能消失。
	burst := strings.Repeat(codexCorrection+"\n", 3)
	last := "- 第 3 行：已做｜报告"
	check := func(log, want, gap string) {
		t.Helper()
		if err := os.WriteFile(tr, []byte(log), 0600); err != nil {
			t.Fatal(err)
		}
		scan, err := reviewScan("codex", tr, sid)
		must := scan.must
		if err != nil || fmt.Sprint(must) != want {
			t.Fatalf("要核对 %s，实际 %v，错误 %v", want, must, err)
		}
		turn, _ := codexStopTurn(tr, sid, "")
		if gap == "" && turn.list != "" || !strings.Contains(turn.list, gap) {
			t.Fatalf("应含 %q，实际 %q", gap, turn.list)
		}
	}
	check(burst, "[1 2 3]", "")
	// 只有重复行或没有清单时，复核被拦的草稿不能把上轮输入变成旧历史。
	draft := `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"已做"}]}}` + "\n"
	for _, report := range []string{"交付", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 2 行：已做｜A\n- 第 2 行：已做｜A"} {
		log := round(burst, report) + draft + codexCorrection + "\n"
		check(log, "[1 2 3 9]", "")
	}

	missed := round(burst, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜导入\n"+last)
	check(missed, "[2 3]", "漏了第 2 行")
	ok := "- 第 2 行：已做｜导出结果\n"
	double := round(missed, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n"+ok+ok+last)
	check(double, "[2 3]", "重复列出第 2 行")
	check(round(double, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n"+ok+last), "[3]", "")

	first := round(codexCorrection+"\n", "继续\n- 第 1 行：未做｜没达标")
	later := strings.Replace(codexCorrection, "还差两项，请接着做完", "先做总表", 1) + "\n"
	n := strings.Count(first, "\n") + 1
	rows := round(first+later, "阻塞\n- 其他没达到的：无\n- 第 "+strconv.Itoa(n)+" 行：已做｜总表做完")
	os.WriteFile(tr, []byte(rows), 0600)
	turn, _ := codexStopTurn(tr, sid, "done")
	if !strings.Contains(turn.list, "漏了第 1 行") {
		t.Fatalf("被新输入挤出清单的未做行应带下去：%q", turn.list)
	}
	// 当场拒绝后，下一份材料必须仍有第 1 行。用真实 review 生成任务名和下一份材料。
	relay := codexRelay("response_item", "send_message_to_thread", "我还在查资料", "") + "\n"
	next := "- 第 6 行：已做｜验收记录"
	for _, tc := range []struct {
		name, input, payload string
		keep                 bool
	}{
		{"错误引用", later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已被取代｜第 9999 行\n" + next, true},
		{"纯转述", relay, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：用户说不做｜第 6 行\n" + next, true},
		{"漏列别的行，本行照销", later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜验收记录", false},
		{"别的行无效，本行照销", later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜验收记录\n- 第 6 行：已做｜", false},
		{"未知判词", later, "好\n- 第 1 行：已做｜验收记录\n" + next, true},
		{"用户取代", strings.Replace(later, "先做总表", "取消上一项，只做总表", 1), "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已被取代｜第 6 行\n" + next, false},
		{"启动与完成线程不同", later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜验收记录\n" + next, true},
		{"未派出的检查者", later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜验收记录\n" + next, true},
	} {
		log := round(first+tc.input, tc.payload)
		lines := strings.Split(log, "\n")
		switch tc.name {
		case "启动与完成线程不同":
			lines[8] = strings.Replace(lines[8], "t/root/", "another/root/", 1)
		case "未派出的检查者":
			lines[9] = strings.ReplaceAll(lines[9], "agent_hub_checker_stop__", "agent_hub_checker_stop__other")
		}
		os.WriteFile(tr, []byte(strings.Join(lines, "\n")), 0600)
		var out bytes.Buffer
		if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".review.md"))
		if err != nil || strings.Contains(string(body), "清单要逐条交代的输入\n\n第 1、6 行") != tc.keep {
			t.Errorf("%s：下一份材料应保留第 1 行=%v，读取错误=%v", tc.name, tc.keep, err)
		}
		// 上次的未做理由写在清单里，复核者不用去翻下面的摘录（A21b12c）。
		list, _, _ := strings.Cut(string(body), "交回时第一行只写判词")
		if strings.Contains(list, "- 第 1 行上次标未做｜") != tc.keep {
			t.Errorf("%s：清单里应有第 1 行上次的未做理由=%v：%s", tc.name, tc.keep, list)
		}
	}
	// 复核派出以后、判词到达以前来了新输入：标法照记，新输入照列（A21b12c）。
	for _, tc := range []struct{ payload, want string }{
		{"继续\n- 第 1 行：未做｜缺总表", "第 1、4 行"},
		{"交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜验收记录", "第 4 行"},
	} {
		lines := strings.SplitAfter(round(codexCorrection+"\n", tc.payload), "\n")
		os.WriteFile(tr, []byte(strings.Join(lines[:3], "")+later+strings.Join(lines[3:], "")), 0600)
		body, _, err := scanBody("codex", tr, sid)
		list, _, _ := strings.Cut(body, "交回时第一行只写判词")
		if err != nil || !strings.Contains(list, "输入\n\n"+tc.want) || strings.Contains(list, "第 1 行上次标未做｜缺总表") != strings.HasPrefix(tc.payload, "继续") {
			t.Errorf("复核中途来新输入，清单应为 %s：%v %s", tc.want, err, list)
		}
	}
	// 反复未做时，材料列出历次复核叫做的事，最近 5 次；判交付的不算（A21b12d3）。
	orders := codexCorrection + "\n"
	for i := 1; i <= stuckAfter; i++ {
		form := "继续\n动作：再查第 %d 处\n- 第 1 行：未做｜仍差 5 分"
		if i == 4 { // 清单和依据写在动作前面
			form = "继续\n清单：\n- 第 1 行：未做｜仍差 5 分\n依据：步骤 7\n动作：再查第 %d 处"
		}
		if i == stuckAfter {
			line := strings.Count(orders, "\n") + 1
			orders = round(orders+later, fmt.Sprintf("继续\n动作：修复按钮\n- 第 1 行：待用户｜缺报告来源\n- 第 %d 行：未做｜按钮无效", line))
			form += fmt.Sprintf("\n- 第 %d 行：已做｜按钮可用", line)
		}
		orders = round(orders, fmt.Sprintf(form, i))
	}
	orders = round(orders, "交付\n- 目标：达到｜成品里看到了\n动作：收尾\n- 第 1 行：未做｜仍差 5 分")
	os.WriteFile(tr, []byte(orders+later), 0600)
	if body, _, err := scanBody("codex", tr, sid); err != nil || !strings.Contains(body, "最近 5 次复核叫做的事，从旧到新：\n- 动作：再查第 4 处\n- 动作：再查第 5 处\n") || !strings.Contains(body, "- 动作：再查第 8 处\n"+stuckRule) {
		t.Errorf("材料没列历次复核叫做的事：%v %.1500s", err, body)
	}
	// 同次检查有两个欠项，动作只列一次。销项后同一行再欠，不带回旧动作。
	both := codexCorrection + "\n" + later
	for i := 1; i <= stuckAfter; i++ {
		both = round(both, fmt.Sprintf("继续\n动作：共同核对%d\n- 第 1 行：未做｜报告\n- 第 2 行：未做｜网页", i))
	}
	if err := os.WriteFile(tr, []byte(both), 0600); err != nil {
		t.Fatal(err)
	}
	body, _, err := scanBody("codex", tr, sid)
	_, section, _ := strings.Cut(body, stuckHead)
	section, _, _ = strings.Cut(section, stuckRule)
	if err != nil || strings.Count(section, "共同核对8") != 1 || !strings.Contains(section, "共同核对4") {
		t.Errorf("同一次复核重复列动作：%v %s", err, section)
	}
	for range 2 {
		both = round(both, "交付\n- 目标：达到｜成品里看到了\n- 第 1 行：已做｜归档\n- 第 2 行：已做｜发布")
	}
	for range stuckAfter {
		both = round(both, "继续\n- 第 1 行：未做｜新版本缺来源")
	}
	if err := os.WriteFile(tr, []byte(both), 0600); err != nil {
		t.Fatal(err)
	}
	body, _, err = scanBody("codex", tr, sid)
	_, section, _ = strings.Cut(body, stuckHead)
	section, _, _ = strings.Cut(section, stuckRule)
	if err != nil || !strings.Contains(section, "新版本缺来源") || strings.Contains(section, "共同核对") {
		t.Errorf("已经结清的动作又出现：%v %s", err, section)
	}
	// 误标过已做的行，后面的复核又标未做：最后一次标法为准，还要列（A21b12c）。
	os.WriteFile(tr, []byte(round(round(codexCorrection+"\n", "交付\n- 目标：达到｜成品里看到了\n- 第 1 行：已做｜只查了最后一章")+later, "继续\n- 第 1 行：未做｜其余几章没查\n- 第 6 行：已做｜总表记录")+later), 0600)
	if body, _, err := scanBody("codex", tr, sid); err != nil || !strings.Contains(body, "输入\n\n第 1、11 行") || !strings.Contains(body, "- 第 1 行上次标未做｜其余几章没查\n") {
		t.Errorf("误标已做后又标未做的行应留在清单：%v %.400s", err, body)
	}
	// 已销的行被补标待用户（它要的同意还没答），下一份清单要再列（A21b12f）。
	os.WriteFile(tr, []byte(round(round(codexCorrection+"\n", "交付\n- 目标：达到｜成品里看到了\n- 第 1 行：已做｜验收记录")+later, "提问\n- 第 6 行：已做｜总表记录\n- 第 1 行：待用户｜第 2 行的提问未答")+later), 0600)
	if body, _, err := scanBody("codex", tr, sid); err != nil || !strings.Contains(body, "输入\n\n第 1、11 行") {
		t.Errorf("补标待用户的已销行应重新列出：%v %.400s", err, body)
	}
	// 做不到的行留在清单里，带着依据；以后标未做就改回来（A21b12g）。委派来的行同样处理。
	for _, input := range []string{codexCorrection + "\n", relay} {
		gone := round(input, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：做不到｜多 5 页，三种排版都试过") + later
		os.WriteFile(tr, []byte(gone), 0600)
		if body, _, err := scanBody("codex", tr, sid); err != nil || !strings.Contains(body, "输入\n\n第 1、6 行") || !strings.Contains(body, "- 第 1 行上次标做不到｜多 5 页，三种排版都试过\n") {
			t.Errorf("做不到的行应留在清单：%v %.500s", err, body)
		}
		os.WriteFile(tr, []byte(round(gone, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：未做｜又有新排版\n- 第 6 行：已做｜总表记录")), 0600)
		if turn, _ := codexStopTurn(tr, sid, "done"); !strings.Contains(turn.list, "第 1 行未做") {
			t.Errorf("做不到应能改回未做：%q", turn.list)
		}
	}
	// 用户连着说两句，第一句没等到复核，起点就移走了：第一句仍要列，交代过才离开（A21b12e）。转来的话不这样留。
	for _, tc := range []struct{ input, want string }{{later, "第 6、7 行"}, {relay, "第 7 行"}} {
		os.WriteFile(tr, []byte(round(codexCorrection+"\n", "交付\n- 目标：达到｜成品里看到了\n- 第 1 行：已做｜验收记录")+tc.input+later), 0600)
		body, _, err := scanBody("codex", tr, sid)
		if err != nil || !strings.Contains(body, "输入\n\n"+tc.want) {
			t.Errorf("没复核过的用户原话，清单应为 %s：%v %.300s", tc.want, err, body)
		}
	}
	// 首条已交付。第 6 行只能靠有效历史清单保留，不能靠强列首条兜底。
	done := round(codexCorrection+"\n", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：已做｜核对原生记录")
	pending := round(done+later, "继续\n- 第 6 行：未做｜总表没做完")
	bad := round(pending+later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 6 行：已被取代｜第 16 行\n- 第 11 行：已做｜总表记录")
	// 回信当时第 16 行还不存在。之后追加的输入不能把该回信变成有效撤销。
	log := round(bad+later, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 16 行：已做｜总表记录")
	if err := os.WriteFile(tr, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	turn, _ = codexStopTurn(tr, sid, "done")
	if !strings.Contains(turn.list, "漏了第 6 行") {
		t.Fatalf("无效回信消掉首条以外的欠项：%q", turn.list)
	}
}

// 用户本人的话标满 stuckAfter 次未做后，连着两次标已做才离开清单；转来的话、次数不够的一次就走（A21b12g）。
func TestLongOpenLineNeedsTwoDone(t *testing.T) {
	known, mine := map[int]bool{1: true, 5: false, 9: true}, map[int]bool{1: true, 5: false, 9: true}
	pending, gaps := map[int]string{}, map[int][]string{}
	list := func() string { return fmt.Sprint(reviewInputs([]int{1, 5, 9}, 9, 0, mine, pending, gaps)) }
	mark := func(m string) { recordMarks("继续\n- 第 1 行："+m+"\n- 第 5 行："+m, known, pending, gaps) }
	for range stuckAfter - 1 {
		mark("未做｜缺出处")
	}
	mark("已做｜只查了一章")
	if got := list(); got != "[9]" {
		t.Errorf("次数不够，标一次已做就离开：%s", got)
	}
	mark("未做｜缺出处")
	mark("已做｜只查了一章")
	if got := list(); got != "[1 9]" {
		t.Errorf("标满次数的用户原话要再核一遍，转来的不用：%s", got)
	}
	for _, first := range []string{"已做｜同一份", "用户说不做｜第 9 行"} {
		recordMarks("交付\n- 目标：达到｜成品里看到了\n- 第 1 行："+first+"\n- 第 1 行：已做｜重复", known, pending, gaps)
		if got := list(); got != "[1 9]" {
			t.Errorf("重复列出不能算第二次确认：%s", got)
		}
	}
	mark("已做｜逐章核过")
	if got := list(); got != "[9]" {
		t.Errorf("连着两次已做应离开：%s", got)
	}
	for range stuckAfter {
		mark("未做｜又坏了")
	}
	recordMarks("继续\n- 第 1 行：用户说不做｜第 9 行", known, pending, gaps)
	if got := list(); got != "[5 9]" {
		t.Errorf("用户撤回的不再核：%s", got)
	}
}

// 同一条要求标满 stuckAfter 次未做，材料按时间列历次缺口，要求没有更接近就换路线；中途复查也带这一节（A21b12d3）。
// 次数不够、做成后、用户撤回后、上次不是未做时都不列：稳步做完的小任务不多读一个字。
func TestStuckLedger(t *testing.T) {
	known := map[int]bool{1: true, 5: true, 9: true}
	report := []string{"缺第三章", "第三章有了，缺数据出处", "出处补了一半", "出处又对不上", "换了表格，出处仍对不上", "改了措辞，出处仍对不上", "重排脚注，出处仍对不上", "又换表格，出处仍对不上", "又改措辞，出处仍对不上"}
	page := []string{"按钮点了没反应", "改了样式，仍没反应", "改了延时，仍没反应", "又改延时，仍没反应", "再改延时，仍没反应", "改了层级，仍没反应", "又改层级，仍没反应", "重写样式，仍没反应"}
	for _, tc := range []struct {
		name  string
		marks []string
		want  []string // 空表示不应有这一节
	}{
		{"多会话写报告，反复对不上出处", report, report[4:]},
		{"单会话反复改同一个网页问题", page, page[3:]},
		{"次数不够", page[:stuckAfter-1], nil},
		{"最后标已做", append(slices.Clone(page), "已做"), nil},
		{"用户撤回", append(slices.Clone(page), "用户说不做｜第 9 行"), nil},
		{"最后在等用户", append(slices.Clone(page), "待用户｜给登录账号"), nil},
		{"误标一次已做，不从头数", append(slices.Clone(page), "已做", "还是没反应"), append(slices.Clone(page[4:]), "还是没反应")},
		{"两次核过做成后又坏，从头数", append(slices.Clone(page), "已做", "已做", page[0]), nil},
	} {
		pending, gaps := map[int]string{}, map[int][]string{}
		for _, m := range tc.marks {
			switch {
			case m == "已做":
				m = "已做｜点开看过"
			case !strings.Contains(m, "｜"):
				m = "未做｜" + m
			}
			recordMarks("继续\n- 第 5 行："+m, known, pending, gaps)
		}
		got := stuckText([]int{1, 5}, pending, gaps, nil)
		if len(tc.want) == 0 {
			if got != "" {
				t.Errorf("%s：不该有这一节：%s", tc.name, got)
			}
			continue
		}
		if !strings.Contains(got, "第 5 行已标 ") || !strings.Contains(got, strings.Join(tc.want, " → ")+"\n") || !strings.Contains(got, stuckRule) {
			t.Errorf("%s：缺历次缺口或换路线：%s", tc.name, got)
		}
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		f := filepath.Join(hubHome(), "sessions", csChild+".review.md")
		os.MkdirAll(filepath.Dir(f), 0o777)
		// 材料可能是升级前的版本写的，清单格式的文字与现在不同
		writeFile(f, []byte(listHead+"最后给上面每一行写一行清单：\n- 旧版写的一行格式\n\n"+got+"## 后面一节\n\n别的内容\n"))
		if mid := lastStuck(csChild); !strings.Contains(mid, tc.want[0]) || !strings.Contains(mid, stuckRule) || strings.Contains(mid, "别的内容") {
			t.Errorf("%s：中途复查没带这一节，或带了别的：%s", tc.name, mid)
		}
	}
	if got := lastStuck(csParent); got != "" {
		t.Errorf("没复核过的会话不该有这一节：%s", got)
	}
}

// 没标满 stuckAfter 次，或改标了做不到，中途复查也要看到停下复核一直判没过（A21b12d3）。
// 只标过一次的、做成的、正文里引用的同样格式不带。
func TestMidwaySeesUndone(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	round := reviewRoundWriter(t, tr, sid)
	quoted := `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"- 第 1 行已标 9 次未做，上次标未做｜引用"}]}}` + "\n"
	for _, tc := range []struct {
		name  string
		marks []string
		want  string
	}{
		{"说明书：句子短了，读者仍复述不出", []string{"未做｜读者复述不出"}, ""},
		{"说明书第二次", []string{"未做｜读者复述不出", "未做｜句子短了，读者仍复述不出"}, "- 第 1 行已标 2 次未做，上次标未做｜句子短了，读者仍复述不出"},
		{"表格：试过后标做不到", []string{"未做｜两表对不上", "未做｜格式齐了，仍对不上", "做不到｜原表缺编号"}, "- 第 1 行已标 2 次未做，上次标做不到｜原表缺编号"},
		{"表格：做成了", []string{"未做｜两表对不上", "未做｜仍对不上", "已做｜逐行核过"}, ""},
	} {
		log := codexCorrection + "\n"
		for _, m := range tc.marks {
			log = round(log, "继续\n- 其他没达到的：无\n- 第 1 行："+m)
		}
		os.WriteFile(tr, []byte(log+quoted), 0o600)
		if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		got := lastStuck(sid)
		if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) || strings.Contains(got, "引用") {
			t.Errorf("%s：应含 %q，实际 %q", tc.name, tc.want, got)
		}
	}
	// 列着的行做成了，没做成的只写在"其他"里：连着没做成也要看到，写"无"以后从头数。
	for _, tc := range []struct {
		name  string
		marks []string
		want  string
	}{
		{"行程：一次", []string{"未做｜“全程不赶”，第二天仍排了五处"}, ""},
		{"行程：两次未做，中间一次做不到", []string{"未做｜第二天仍排了五处", "做不到｜门票只剩早上", "未做｜第三天仍赶\n- 其他没达到的：未做｜没留雨天方案"}, "- 其他没达到的已标 2 次未做，各次不一定是同一件，从旧到新：第二天仍排了五处 → 第三天仍赶；没留雨天方案"},
		{"菜谱：做成后又缺一次", []string{"未做｜少盐版没试做", "未做｜试做偏淡", "无", "未做｜没写份量"}, ""},
		{"菜谱：做不到的每次都列", []string{"做不到｜停产了", "做不到｜停产了", "未做｜没写份量"}, ""},
		{"菜谱：做成了", []string{"未做｜少盐版没试做", "未做｜试做偏淡", "无"}, ""},
	} {
		log := codexCorrection + "\n"
		for _, m := range tc.marks {
			log = round(log, "继续\n- 第 1 行：已做｜核过\n- 其他没达到的："+m)
		}
		os.WriteFile(tr, []byte(log), 0o600)
		if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if got := lastStuck(sid); (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s：应含 %q，实际 %q", tc.name, tc.want, got)
		}
	}
	// 一行标满 stuckAfter 次，不遮住别的行，自己也不重复列。
	list := fmt.Sprintf("- 第 1 行已标 %d 次未做，上次标未做｜缺出处\n- 第 2 行已标 3 次未做，上次标未做｜按钮没反应\n- 第 3 行已标 2 次未做，上次标待用户｜给账号\n\n", stuckAfter)
	stuck := stuckText([]int{1}, map[int]string{1: "未做｜缺出处"}, map[int][]string{1: slices.Repeat([]string{"缺出处"}, stuckAfter)}, nil)
	writeFile(filepath.Join(hubHome(), "sessions", sid+".review.md"), []byte(list+listFormat+stuck+"## 后面一节\n"))
	if got := lastStuck(sid); strings.Count(got, "第 1 行已标") != 1 || !strings.Contains(got, "第 2 行已标 3 次未做，上次标未做｜按钮没反应") || !strings.Contains(got, stuckRule) || strings.Contains(got, "第 3 行") || strings.Contains(got, "后面一节") {
		t.Errorf("老欠项遮住了别的行，或重复、多带：%s", got)
	}
}

// 重开交接后复核判"继续"，旧会话照样放行；没交接时照拦（A21b12a）
func TestCodexStopAfterHandoff(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	var out bytes.Buffer
	if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
		t.Fatal(err)
	}
	name := "/root/" + reviewTask(t, out.String())
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n继续\n- 第 1 行：已做｜已交给新会话"
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
	handoff := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "agent-hub handoff: " + sid + " -> next\n"})
	tail := event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "c1"}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "c1"}) + string(b) + "\n"
	for _, tc := range []struct {
		rows  string
		block bool
	}{
		{codexCorrection + "\n" + tail, true},
		{codexCorrection + "\n" + handoff + tail, false},
		{codexCorrection + "\n" + strings.Replace(handoff, sid, "child", 1) + tail, true},
		{codexCorrection + "\n" + strings.Replace(handoff, "next", "other", 1) + tail, true},
		{codexCorrection + "\n" + strings.Replace(handoff, "\"exit_code\":0", "\"exit_code\":1", 1) + tail, true},
		{codexCorrection + "\n" + handoff + event(map[string]any{"type": "FileChange"}) + tail, true},
		// 只是 grep 到代码里的这句话，不算交接
		{codexCorrection + "\n" + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": "codex_hooks.go:367:\tfmt.Fprintf(out, \"已在 %s 记下交接。\\n\", p)\n"}) + tail, true},
	} {
		t.Setenv("AGENT_HUB_HOME", t.TempDir())
		if err := os.MkdirAll(filepath.Dir(successorFile(sid)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(successorFile(sid), []byte("next"), 0600); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(tr, []byte(tc.rows), 0600)
		turn, _ := codexStopTurn(tr, sid, "done")
		if r := stopReason("codex", sid, tr, turn); (r != "") != tc.block {
			t.Errorf("handoff=%v: want block %v, got %q", !tc.block, tc.block, r)
		}
	}
}

// 最初委托被新一轮挤出、又从没进过清单时，照样列进清单；列过一次就不再强列（A21b12a）
func TestStopListKeepsFirstInput(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	later := strings.Replace(codexCorrection, "还差两项，请接着做完", "先做总表", 1) + "\n"
	list := func(rows string) string {
		os.WriteFile(tr, []byte(rows), 0600)
		var out bytes.Buffer
		if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".review.md"))
		_, s, _ := strings.Cut(string(b), "## 停下复核清单要逐条交代的输入\n\n")
		s, _, _ = strings.Cut(s, "行（")
		return s
	}
	if got := list(codexCorrection + "\n" + later); !strings.HasPrefix(got, "第 1、") {
		t.Fatalf("从没列过的最初委托应列进清单：%q", got)
	}
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600)
	var out bytes.Buffer
	review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out)
	name := "/root/" + reviewTask(t, out.String())
	msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n继续\n- 第 1 行：已做｜x"
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
	first := codexCorrection + "\n" + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "t" + name}) +
		event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "t" + name}) + string(b) + "\n"
	if got := list(first + later); strings.HasPrefix(got, "第 1、") {
		t.Fatalf("列过且已做的最初委托不再强列：%q", got)
	}
}

func reviewRoundWriter(t *testing.T, tr, sid string) func(string, string) string {
	event := func(item map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
		return string(b) + "\n"
	}
	round := func(rows, payload string) string {
		os.WriteFile(tr, []byte(rows), 0600)
		var out bytes.Buffer
		if err := review([]string{"--claim", "done", "--tool", "codex", "--transcript", tr, "--session", sid}, "", &out); err != nil {
			t.Fatal(err)
		}
		name := "/root/" + reviewTask(t, out.String())
		msg := "Message Type: FINAL_ANSWER\nTask name: /root\nSender: " + name + "\nPayload:\n" + payload
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "agent_message", "author": name, "recipient": "/root", "content": []any{map[string]string{"type": "input_text", "text": msg}}}})
		started := event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "started", "agent_thread_id": "t" + name})
		done := event(map[string]any{"type": "SubAgentActivity", "agent_path": name, "kind": "completed", "agent_thread_id": "t" + name})
		return rows + event(map[string]any{"type": "CommandExecution", "exit_code": 0, "aggregated_output": out.String()}) + started + done + string(b) + "\n"
	}
	return round
}

// 定时检查和同一对话内的人工任务各自收尾，交回不能替另一方销项。
func TestScheduledReviewBoundary(t *testing.T) {
	isolateReview(t)
	sid := codexParentID
	tr := codexTranscript(t, codexCorrection)
	round := reviewRoundWriter(t, tr, sid)
	run := func(id, task string) string {
		return jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "function_call_output", "namespace": "agent", "name": "automation_run",
			"output": "<heartbeat>\n<automation_id>" + id + "</automation_id>\n<instructions>" + task + "</instructions>\n</heartbeat>"}}) + "\n"
	}
	check := func(rows, want string) {
		t.Helper()
		if err := os.WriteFile(tr, []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
		scan, err := reviewScan("codex", tr, sid)
		must, all := scan.must, scan.all
		if err != nil || fmt.Sprint(must) != want {
			t.Fatalf("需要 %s，实际 %v：%v", want, must, err)
		}
		if all[6] {
			t.Fatal("定时任务被认作人工输入")
		}
	}
	for _, task := range []string{"核对报表", "检查订单"} {
		auto := run("report", task)
		base := round(codexCorrection+"\n", "提问\n- 第 1 行：待用户｜缺原件")
		log := base + auto
		check(log, "[6]")
		if turn, _ := codexTurnState(tr, sid); turn.round != 6 || !strings.Contains(codexDigest(tr, sid), task) {
			t.Fatalf("定时任务未成为本轮委派：%d", turn.round)
		}
		for _, tc := range []struct {
			mark  string
			block bool
		}{{"已做｜核对记录", false}, {"未做｜仍有差异", true}, {"待用户｜缺材料", true}} {
			done := round(log, "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 6 行："+tc.mark+"\n- 第 1 行：已做｜无关答复")
			check(done, "[6]")
			if turn, _ := codexStopTurn(tr, sid, "done"); (turn.list != "") != tc.block {
				t.Errorf("%s：%s", tc.mark, turn.list)
			}
			check(done+codexCorrection+"\n", "[1 11]")
			manual := round(done+codexCorrection+"\n", "交付\n- 目标：达到｜成品里看到了\n- 其他没达到的：无\n- 第 1 行：待用户｜缺原件\n- 第 11 行：已做｜答复")
			check(manual, "[1 11]")
			if turn, _ := codexStopTurn(tr, sid, "done"); !strings.Contains(turn.list, "第 1 行待用户") {
				t.Fatal("人工任务仍待答却交付")
			}
			if turn, _ := codexStopTurn(tr, sid, "done"); turn.round != 11 {
				t.Fatal("没有切回人工任务")
			}
		}
		pending := round(log, "继续\n- 第 6 行：未做｜仍有差异")
		check(pending+run("other", "另一项"), "[11]")
		check(pending+run("other", "另一项")+auto, "[6 12]")
		check(base+strings.Replace(auto, "\"agent\"", "\"other\"", 1), "[1]")
		check(base+run("", task), "[1]")
		// 人工委托里没做成的"其他"，不算到定时任务头上。
		twice := codexCorrection + "\n"
		for range 2 {
			twice = round(twice, "继续\n- 第 1 行：已做｜核过\n- 其他没达到的：未做｜缺附表")
		}
		for rows, want := range map[string]bool{twice: true, twice + auto: false} {
			os.WriteFile(tr, []byte(rows), 0600)
			if body, _, err := scanBody("codex", tr, sid); err != nil || strings.Contains(body, "- 其他没达到的已标 2 次未做") != want {
				t.Errorf("其他一行串了委托：应列 %v，%v", want, err)
			}
		}
	}
}

func cannotText(sid string) string { return fmt.Sprintf(stopCannotText, wordsFile(sid)) }

// 复核代理的一条 grep 超时后转到后台，代理交回了，它没人停，三个多小时吃光内存。平台只在通知里说一声。
func TestLeftRunning(t *testing.T) {
	isolateReview(t)
	dir := t.TempDir()
	tr := filepath.Join(dir, "s.jsonl")
	sub := filepath.Join(dir, "s", "subagents")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(sub, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for id, kind := range map[string]string{"a1": "agent-hub:checker", "a2": "general-purpose", "a3": "agent-hub:curator"} {
		put("agent-"+id+".meta.json", `{"agentType":"`+kind+`"}`)
		put("agent-"+id+".jsonl", claudeHandback("h", "完成", true))
	}
	put("agent-a3.jsonl", sDone) // 在等自己的命令，还没交回
	note := func(id, tail string) string {
		return "<task-notification>\n<task-id>" + id + "</task-id>\n<tool-use-id>toolu_1</tool-use-id>\n<status>completed</status>\n<summary>Agent \"查 <a>\" " + tail + "</summary>\n</task-notification>"
	}
	const left, over = "is waiting on its own background work", "finished"
	for _, tc := range []struct {
		name, prompt string
		claude       bool
		want         string // 该停的代理
	}{
		{"交回了，命令还在跑", note("a1", left), true, "a1"},
		{"和别的通知一起到", "[SYSTEM NOTIFICATION]\n" + note("a2", over) + "\n\n" + note("a1", left), true, "a1"},
		{"都跑完了", note("a1", over), true, ""},
		{"还没交回，在等自己的命令", note("a3", left), true, ""},
		{"别的代理可能有意留着", note("a2", left), true, ""},
		{"Codex 没有这种通知", note("a1", left), false, ""},
	} {
		var out bytes.Buffer
		in := jsonBody(map[string]string{"cwd": dir, "session_id": "left-running", "transcript_path": tr, "prompt": tc.prompt})
		if err := promptSubmitFor(strings.NewReader(in), "", &out, tc.claude); err != nil {
			t.Fatal(tc.name, err)
		}
		if got := strings.Count(out.String(), "TaskStop"); got != min(len(tc.want), 1) || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s：%q", tc.name, out.String())
		}
	}
}
