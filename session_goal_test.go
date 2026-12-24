package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var goalCwd string

func goalLines(rows ...any) string {
	var b strings.Builder
	for _, r := range rows {
		s, _ := json.Marshal(r)
		b.Write(append(s, '\n'))
	}
	return b.String()
}

func goalUser(s string) any {
	return map[string]any{"type": "user", "entrypoint": "claude-desktop", "message": map[string]any{"content": s}}
}

func goalSays(s string) any {
	return map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}}}
}

// 一次工具调用和它的结果
func goalTool(id, name string, input, result any) string {
	return goalLines(map[string]any{"type": "assistant", "cwd": goalCwd, "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}},
		map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "x"}}}, "toolUseResult": result})
}

// 写过目标的会话。测停下时别的判断用
func goalKnown(t *testing.T, sid string) {
	t.Helper()
	if err := (goalState{Goal: "🎯🎯 本会话目标：一页价目表。", Round: -1}).write(sid); err != nil {
		t.Fatal(err)
	}
}

// 出错以后应用自己补发的一句：没有 origin，也不带 isMeta
var goalResume = strings.Replace(goalLines(goalUser("Continue from where you left off.")), `{`, `{"turnOrigin":"host_synthetic",`, 1)

// 提问框：他答了，和被钩子或他拒掉
func goalBox(q string, answered bool) string {
	in := map[string]any{"questions": []any{map[string]any{"question": q}}}
	if !answered {
		return goalTool("q", "AskUserQuestion", in, "Error: PreToolUse:AskUserQuestion hook error")
	}
	return goalTool("q", "AskUserQuestion", in, map[string]any{"questions": in["questions"], "answers": map[string]any{q: "对"}})
}

func codexBox(q, a string) string {
	return `<send_user_message_question_reply>` + jsonBody([]any{map[string]string{"questionItemId": `["request_user_input_async","c1",0]`, "question": q, "answer": a}}) + `</send_user_message_question_reply>`
}

func TestSessionGoalClaude(t *testing.T) {
	isolateHome(t)
	hub := t.TempDir()
	t.Setenv("AGENT_HUB_HOME", hub)
	dir := t.TempDir()
	cwd := filepath.Join(dir, "shop")
	os.MkdirAll(cwd, 0o777)
	goalCwd = cwd
	menu := filepath.Join(cwd, "menu.md")
	os.WriteFile(menu, []byte("x"), 0o666)
	tr := filepath.Join(dir, "t.jsonl")
	n := 0
	// 每次用新会话号，状态文件不串
	call := func(rows, tool string, input map[string]any) string {
		n++
		os.WriteFile(tr, []byte(rows), 0o666)
		return preTool(t, map[string]any{"session_id": "s" + strings.Repeat("a", n), "transcript_path": tr, "cwd": cwd, "tool_name": tool, "tool_input": input})
	}
	edit := map[string]any{"file_path": menu}
	ask := goalLines(goalUser("把价目表改成能贴墙上的"))
	said := goalLines(goalSays("先查过了。\n\n**本会话目标：** 一页能打印贴墙的价目表，给到店客人看。对吗？"))
	yes := goalLines(goalUser("不对，是给外卖平台用的"))
	refused := goalTool("r1", "Edit", edit, "Error: PreToolUse:Edit hook error: "+goalDeny)
	for _, c := range []struct {
		name, rows, tool string
		input            map[string]any
		want             bool
	}{
		{"没对过就改文件", ask, "Edit", edit, true},
		{"没对过就派干活的代理", ask, "Agent", map[string]any{"subagent_type": "general-purpose"}, true},
		{"管道执行脚本", ask, "Bash", map[string]any{"command": "cat <<'EXAMPLE' | sh\ncat > report.txt\nEXAMPLE"}, true},
		{"只展示脚本示例", ask, "Bash", map[string]any{"command": "cat <<'EXAMPLE'\ncat > report.txt\nEXAMPLE"}, false},
		{"没对过就用 cat 写文件", ask, "Bash", map[string]any{"command": "cat > a.md <<EOF\nx\nEOF"}, true},
		{"写了目标没等答复", ask + said, "Edit", edit, true},
		{"拦过一次又试", ask + refused, "Edit", edit, true},
		{"拦过两次放行", ask + refused + strings.ReplaceAll(refused, "r1", "r2"), "Edit", edit, false},
		{"一条消息并行派三个，只算一次", ask + strings.ReplaceAll(refused+strings.ReplaceAll(refused, "r1", "r2")+strings.ReplaceAll(refused, "r1", "r3"), `"message":{"content":[{"id"`, `"message":{"id":"m1","content":[{"id"`), "Edit", edit, true},
		{"按了 Esc 不算答", ask + said + goalLines(goalUser("[Request interrupted by user]")), "Edit", edit, true},
		{"出错后应用补发的不算答", ask + said + goalResume, "Edit", edit, true},
		{"打命令不算答", ask + said + goalLines(goalUser("<command-name>/model</command-name>")), "Edit", edit, true},
		{"目标写成标题", ask + goalLines(goalSays("## 本会话目标\n\n一页价目表。对吗？")) + yes, "Edit", edit, false},
		{"批准了计划", ask + goalTool("p", "ExitPlanMode", map[string]any{}, map[string]any{"plan": "x"}), "Edit", edit, false},
		{"用户答过", ask + said + yes, "Edit", edit, false},
		{"目标写在提问框里，答过", ask + goalBox("本会话目标：一页价目表。对吗？", true), "Edit", edit, false},
		{"提问框被拒掉，他没看到", ask + goalBox("本会话目标：一页价目表。对吗？", false), "Edit", edit, true},
		{"早就动过手的旧会话", ask + goalTool("w", "Edit", edit, map[string]any{"filePath": menu}), "Edit", edit, false},
		{"草稿不算动过手", ask + goalTool("w", "Write", map[string]any{"file_path": filepath.Join(dir, "scratch", "n.md")}, map[string]any{"type": "create"}), "Edit", edit, true},
		{"别的会话派来的", goalLines(goalUser("Another Claude session sent a message:\n<cross-session-message from=\"a\">\n改价目表\n</cross-session-message>")), "Edit", edit, false},
		{"别的会话开的", goalLines(goalUser(openedBy + ": 价目表\n\n改价目表")), "Edit", edit, false},
		{"别的会话开的，前面带系统提示", goalLines(goalUser("<system-reminder>\nLinked sessions now.\n</system-reminder>\n\n" + openedBy + ": 价目表\n\n改价目表")), "Edit", edit, false},
		{"无人值守", strings.ReplaceAll(ask, "claude-desktop", "sdk-cli"), "Edit", edit, false},
		{"人在别的客户端里打字", strings.ReplaceAll(ask, `"claude-desktop"`, `"sdk-cli","origin":{"kind":"human"}`), "Edit", edit, true},
		{"桌面里起的无人值守", strings.ReplaceAll(ask, `"entrypoint"`, `"turnOrigin":"sdk","entrypoint"`), "Edit", edit, false},
		{"看网页的代理", ask, "Agent", map[string]any{"subagent_type": "web-fetch"}, false},
		{"只跑命令", ask, "Bash", map[string]any{"command": "curl -s https://example.com"}, false},
		{"只查找的代理", ask, "Agent", map[string]any{"subagent_type": "Explore"}, false},
		{"自己的代理", ask, "Agent", map[string]any{"subagent_type": "agent-hub:mounter"}, false},
		{"写草稿", ask, "Write", map[string]any{"file_path": filepath.Join(dir, "scratch", "n.md")}, false},
	} {
		got := strings.Contains(call(c.rows, c.tool, c.input), goalDenyMark)
		if got != c.want {
			t.Errorf("%s：拦=%v，应为 %v", c.name, got, c.want)
		}
	}
	// 有定论后不再读会话记录
	in := map[string]any{"session_id": "done", "transcript_path": tr, "cwd": cwd, "tool_name": "Edit", "tool_input": edit}
	os.WriteFile(tr, []byte(ask+said+yes), 0o666)
	preTool(t, in)
	os.WriteFile(tr, []byte(ask), 0o666)
	if r := preTool(t, in); r != "" {
		t.Errorf("对过一次的会话不该再问：%q", r)
	}

	// 复查和复核的材料里有原段、答复和改写版；没对过的不出这一节
	rows := ask + said + yes + goalLines(goalSays("本会话目标：外卖平台用的价目图。"))
	os.WriteFile(tr, []byte(rows), 0o666)
	d, _, _ := digest(tr)
	for _, want := range []string{"会话写给用户的目标和他的下一句", "一页能打印贴墙的价目表", "是给外卖平台用的", "外卖平台用的价目图"} {
		if !strings.Contains(d, want) || !strings.Contains(readGoal("claude", tr, nil).section(""), want) {
			t.Errorf("材料缺 %q：%.600s", want, d)
		}
	}
	os.WriteFile(tr, []byte(ask+said), 0o666)
	if d, _, _ := digest(tr); !strings.Contains(d, "一页能打印贴墙的价目表") || strings.Contains(d, "他紧接着说") {
		t.Error("他还没答：目标要在，不能写成他说过话")
	}

	// 停在等用户确认目标，不拦去复核；动过手以后写同样的话照旧拦
	stop := func(rows string) string {
		os.WriteFile(tr, []byte(rows), 0o666)
		var out strings.Builder
		raw, _ := json.Marshal(map[string]any{"session_id": "stop", "transcript_path": tr, "last_assistant_message": "本会话目标：一页价目表。对吗？"})
		if err := stopHook("claude", raw, "", &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := stop(ask + refused + said); strings.Contains(got, "block") {
		t.Errorf("等用户确认目标时不该拦：%s", got)
	}
	if got := stop(ask + goalTool("w", "Edit", edit, map[string]any{"filePath": menu}) + said); !strings.Contains(got, "block") {
		t.Errorf("动过手没复核，照旧该拦：%s", got)
	}
}

func TestSessionGoalCodex(t *testing.T) {
	isolateHome(t)
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	dir := t.TempDir()
	cwd := filepath.Join(dir, "shop")
	run := func(sid, rows string) bool {
		tr := filepath.Join(dir, sid+".jsonl")
		os.WriteFile(tr, []byte(rows), 0o666)
		return strings.Contains(preTool(t, map[string]any{"session_id": sid, "transcript_path": tr, "cwd": cwd, "tool_name": "apply_patch",
			"tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: keep.txt\n@@\n-a\n+b\n*** End Patch\n"}}), goalDenyMark)
	}
	first := `{"type":"session_meta","payload":{"originator":"Codex Desktop"}}` + "\n"
	say := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"本会话目标：一页价目表。对吗？"}]}}` + "\n"
	user := codexUserLine("对") + "\n"
	ask := first + codexUserLine("改价目表") + "\n"
	if !run("a", ask) || !run("a", ask) || run("a", ask) {
		t.Error("没对过：拦两次后放行")
	}
	if st := readGoalState("a"); st.Denials != 2 || st.DeniedAt != 2 {
		t.Errorf("记下拦过几次、最后一次在第几行：%+v", st)
	}
	if run("b", ask+say+user) || readGoalState("b").DeniedAt != 0 {
		t.Error("用户答过，该放，也不能记成拦过")
	}
	if run("f", ask+codexUserLine(codexBox("本会话目标：一页价目表。对吗？", "对"))+"\n") {
		t.Error("在提问框里答过，该放")
	}
	if run("c", strings.Replace(ask, "Codex Desktop", "codex_exec", 1)) {
		t.Error("codex exec 没人答，该放")
	}
	if run("d", strings.Replace(ask, `"originator"`, `"parent_thread_id":"p","originator"`, 1)) {
		t.Error("子代理该放")
	}
	if run("e", first+codexRelay("response_item", "create_thread", "改价目表", "user: 改价目表")+"\n") {
		t.Error("主会话派来的，该放")
	}
	tr := filepath.Join(dir, "b.jsonl")
	if d := codexDigest(tr, "b"); !strings.Contains(d, "会话写给用户的目标") || !strings.Contains(d, "他紧接着说（第 4 行）：\n对") {
		t.Errorf("复查材料缺会话目标：%.500s", d)
	}
}

// 停下时：他在、会话在干活、从没把目标写给他，叫它写。最后一条是它写给用户的话
func goalStopRun(t *testing.T, tool, sid, rows, last string) string {
	t.Helper()
	tr := filepath.Join(t.TempDir(), sid+".jsonl")
	os.WriteFile(tr, []byte(rows), 0o666)
	raw, _ := json.Marshal(map[string]any{"session_id": sid, "transcript_path": tr, "last_assistant_message": last})
	var out bytes.Buffer
	var got struct{ Reason string }
	if err := stopHook(tool, raw, "", &out); err != nil || json.Unmarshal(out.Bytes(), &got) != nil {
		t.Fatalf("%v：%s", err, out.String())
	}
	return got.Reason
}

func TestGoalAtStopClaude(t *testing.T) {
	isolateHome(t)
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	dir := t.TempDir()
	goalCwd = dir
	os.MkdirAll(filepath.Join(dir, "shop"), 0o777)
	menu := filepath.Join(dir, "shop", "menu.md")
	edit := goalTool("e", "Edit", map[string]any{"file_path": menu}, map[string]any{"filePath": menu})
	run := goalTool("b", "Bash", map[string]any{"command": "python count.py"}, "x")
	look := goalTool("l", "Read", map[string]any{"file_path": menu}, "x")
	ask := goalLines(goalUser("为什么周二的客流掉了一半？"))
	peer := goalLines(goalUser("Another Claude session sent a message:\n<cross-session-message from=\"a\">\n改价目表\n</cross-session-message>"))
	const done, goal = "因为周二停电。", "🎯🎯 Objectif : comprendre la chute du mardi, pour le gérant. C'est bien ça ?"
	stop := func(sid, rows, last string) string { return goalStopRun(t, "claude", sid, rows, last) }

	// 一直在用的会话：早就改过文件，第一处不拦。停下时叫它写，也照旧要复核
	used := ask + edit
	if r := stop("used", used, done); !strings.Contains(r, goalLateToo) || !strings.Contains(r, stopActText) {
		t.Errorf("在用的会话从没写过目标，停下时应叫它写，并照旧要求复核：%s", r)
	}
	if r := stop("used", used, done); strings.Contains(r, goalDenyMark) {
		t.Errorf("同一轮只叫一次：%s", r)
	}
	// 叫过以后只在中途写过，他多半没看到
	mid := used + goalLines(goalSays(goal)) + run + goalLines(goalUser("那周三呢？")) + run
	if r := stop("used", mid, done); !strings.Contains(r, goalDenyMark) {
		t.Errorf("最后的答复里没有，下一轮还要叫：%s", r)
	}
	// 叫了没写成（例如那一轮被打断），他每次再开口都要叫，直到写给他；写成一次就不再叫
	for _, day := range []string{"周四", "周五", "周六"} {
		mid += goalLines(goalUser(day+"呢？")) + run
		if r := stop("used", mid, done); !strings.Contains(r, goalDenyMark) {
			t.Errorf("他还没看到过，%s那一轮还要叫：%s", day, r)
		}
	}
	stop("used", mid, goal)
	if r := stop("used", mid+goalLines(goalSays(goal), goalUser("周日呢？"))+run, done); strings.Contains(r, goalDenyMark) || !strings.Contains(goalNow("used"), goal) {
		t.Errorf("写给他过，不再叫：%s", r)
	}

	// 从没改过产出、只跑过命令的，也照旧要复核：写目标不能顶掉它
	if r := stop("ran", ask+run, done); !strings.Contains(r, goalLateToo) || !strings.Contains(r, stopActText) {
		t.Errorf("两件要一次说完：%s", r)
	}
	// 拦满次数放过去、已经改了产出的，写了目标也照旧要核
	if r := stop("pushed", ask+strings.Repeat(goalTool("r", "Edit", map[string]any{"file_path": menu}, "Error: PreToolUse:Edit hook error: "+goalDeny), 2)+edit, goal); !strings.Contains(r, stopActText) {
		t.Errorf("改过产出的照旧要核：%s", r)
	}
	if r := stop("wrote", ask+run, goal); !strings.Contains(r, stopActText) || strings.Contains(r, goalDenyMark) {
		t.Errorf("自己写了目标，跑过的命令照旧要核：%s", r)
	}
	// 动手前被拦下、写了目标等他答的，不用先等一次复核；哪种语言都认；下一轮不再叫
	refused := goalTool("r", "Edit", map[string]any{"file_path": menu}, "Error: PreToolUse:Edit hook error: "+goalDeny)
	if r := stop("asked", ask+run+refused, goal); r != "" {
		t.Errorf("写了目标就等他答：%s", r)
	}
	if !strings.Contains(goalNow("asked"), goal) {
		t.Error("写给他的那一段没存下")
	}
	next := ask + run + refused + goalLines(goalSays(goal), goalUser("对。把周二的排班改了")) + edit
	if r := stop("asked", next, done); strings.Contains(r, goalDenyMark) || !strings.Contains(r, stopActText) {
		t.Errorf("写过目标以后照旧复核，不再叫写：%s", r)
	}
	// 改写过的：后面那句话是新的提问，照旧要复核
	if r := stop("asked", next+goalLines(goalUser("再加上周三")), "🎯🎯 周二、周三的排班。\n\n周三用新表还是旧表？"); !strings.Contains(r, stopAskText) || !strings.Contains(goalNow("asked"), "周三的排班") {
		t.Errorf("改写目标的那次不免提问：%s", r)
	}

	// 头一次写目标的那一轮：“对不对”不算提问；改过产出、没复核过的照旧要复核
	if r := stop("first", used, goal); strings.Contains(r, stopAskText) || !strings.Contains(r, stopActText) {
		t.Errorf("问目标对不对不算提问，没复核过的产出照旧要核：%s", r)
	}

	// 写着目标的那份答复被拦去复核。Claude 里他看得到那一份，最后一条没有也不再叫
	stop("kept", used, goal)
	if r := stop("kept", used, done); strings.Contains(r, goalDenyMark) {
		t.Errorf("他已经看到了：%s", r)
	}

	// 头一次写目标的那一轮，还问了别的：那一问照旧要核
	for i, last := range []string{goal + "\n\n旧表要不要删？", "旧表要不要删？\n\n" + goal, strings.TrimSuffix(goal, " C'est bien ça ?") + "\n\n旧表要不要删？对吗？"} {
		if r := stop("both"+strings.Repeat("a", i), used+goalLines(goalUser("看一眼"))+look, last); !strings.Contains(r, stopAskText) {
			t.Errorf("还问了别的，照旧要核：%q %s", last, r)
		}
	}
	// 动手前被拦下以后，改用命令动手：照旧要核
	if r := stop("sed", ask+refused+goalTool("s", "Bash", map[string]any{"command": "sed -i s/a/b/ menu.md"}, "x"), goal); !strings.Contains(r, stopActText) {
		t.Errorf("被拦以后又动了手：%s", r)
	}

	for _, c := range []struct{ name, rows, last string }{
		{"只看只答", ask + look, done},
		{"别的会话派来的", peer + edit, done},
		{"他开的会话，这一轮是别的会话派的", ask + look + peer + edit, done},
		{"无人值守", strings.ReplaceAll(ask, `"entrypoint"`, `"turnOrigin":"sdk","entrypoint"`) + edit, done},
		{"目标写在提问框里，答过", ask + goalBox(goal, true) + edit, done},
	} {
		if r := stop("no-"+hashOf([]byte(c.name))[:8], c.rows, c.last); strings.Contains(r, goalDenyMark) {
			t.Errorf("%s，不该叫：%s", c.name, r)
		}
	}
	for sid, rows := range map[string]string{
		"joined": peer + edit + queuedHuman, // 别的会话派来的活，他中途插了话：他在
		"box":    ask + goalBox(goal, false) + edit,
		"client": strings.ReplaceAll(ask, `"claude-desktop"`, `"sdk-cli","origin":{"kind":"human"}`) + edit,
	} {
		if r := stop(sid, rows, done); !strings.Contains(r, goalDenyMark) {
			t.Errorf("%s：他在，又没看到过目标，应叫：%s", sid, r)
		}
	}

	// 叫过以后写在提问框里、他答了：他看到了，不再叫；他在框里的更正跟着目标走
	no := strings.Replace(goalBox(goal, true), `:"对"`, `:"不，给收银员看"`, 1)
	if r := stop("ran", ask+run+goalLines(goalUser("那周三呢？"))+no+run, done); strings.Contains(r, goalDenyMark) || !strings.Contains(goalNow("ran"), "不，给收银员看") {
		t.Errorf("提问框里答过的不再叫，更正要留住：%s %s", r, goalNow("ran"))
	}

	// 停下叫过以后，动手前不再拦：停下说“先写一段再办上面的”，动手前又说“等他答”，会话只好把同一份答复再写一遍
	gate := func(sid, rows string) string {
		return goalCheck("claude", []byte(jsonBody(map[string]any{"session_id": sid, "cwd": filepath.Dir(menu), "tool_name": "Agent",
			"transcript_path": writeRows(t, rows), "tool_input": map[string]any{"subagent_type": "general-purpose"}})))
	}
	if r := gate("ran", ask+run); r != "" {
		t.Errorf("停下叫过的不再拦：%s", r)
	}
	// 他答过了，只是换了记录文件
	goalKnown(t, "moved")
	goalAnswer("moved", "对")
	if r := gate("moved", ask); r != "" {
		t.Errorf("他答过，不该再拦：%s", r)
	}
	// 打字那一刻存下的不一定是他说的：应用补发的“请继续”、定时任务的话。不算他答过，也不写成他说的
	goalStopRun(t, "claude", "auto", ask+run, "改好了。\n\n"+goal)
	for _, s := range []string{"Continue from where you left off.", "每天九点核一次价目表"} {
		goalAnswer("auto", s)
	}
	told := ask + run + goalLines(goalSays(goal)) + goalResume + strings.Replace(goalLines(goalUser("每天九点核一次价目表")), `{`, `{"isMeta":true,"turnOrigin":"scheduled",`, 1)
	if r := gate("auto", told); !strings.Contains(r, goalDenyMark) {
		t.Errorf("他没答过，动手前照旧拦：%s", r)
	}
	goalStopRun(t, "claude", "auto", told+run, "接着改好了。")
	if s := goalNow("auto"); strings.Contains(s, "他接着说") {
		t.Errorf("不是他说的，写成了他说的：%s", s)
	}
	told += goalLines(goalUser("[Request interrupted by user]"), goalUser("字再大一点")) + run
	goalStopRun(t, "claude", "auto", told, "放大了。")
	if s := goalNow("auto"); !strings.Contains(s, "他接着说：字再大一点\n") {
		t.Errorf("他说的要留住：%s", s)
	}
	// 重写的那份答复，记录里可能还没有
	goalStopRun(t, "claude", "auto", told, "放大了。\n\n🎯🎯 本会话目标：一张大字海报。")
	if s := goalNow("auto"); !strings.Contains(s, "大字海报") || strings.Contains(s, "他接着说") {
		t.Errorf("重写时已经照他说的改了，不再跟着送：%s", s)
	}
	// 别的会话派来的，他不在场：应用补发一句，不等于他说过话
	if r := stop("sent", goalLines(goalUser(openedBy+": 价目表\n\n改价目表"))+goalResume+run, done); strings.Contains(r, goalDenyMark) {
		t.Errorf("他不在场，不叫写目标：%s", r)
	}
	// 没叫过、写了还没等到他答的，照旧拦
	if r := gate("asked", ask+run+goalLines(goalSays(goal))); !strings.Contains(r, goalDenyMark) {
		t.Errorf("他还没答，动手前照旧拦：%s", r)
	}
}

func writeRows(t *testing.T, rows string) string {
	t.Helper()
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(tr, []byte(rows), 0o666)
	return tr
}

// 叫会话写在答复末尾，取到结尾：分段、分条、隔着空行都要留住
func TestGoalText(t *testing.T) {
	const goal = "🎯🎯 本会话目标：\n\n**拿到什么**：一页价目表。\n\n给到店客人看。\n\n1. 能贴墙上。\n\n2. 只写在卖的。\n\n对吗？"
	if got := goalText("停电。\n\n" + goal + "\n"); got != goal {
		t.Errorf("取短了：%q", got)
	}
	if got := goalText("🎯🎯 本会话目标：给到店客人看。\n\n改成：\n\n" + goal); got != goal {
		t.Errorf("前面引了旧的，取最后写的：%q", got)
	}
	// 平常的答复拿一个 🎯 当小标题。当成目标，就再也不问他了
	for _, s := range []string{"停电。对吗？", "改好了。\n\n🎯 重点：周二别排班。", "## 🎯 结论\n\n停电。"} {
		if got := goalText(s); got != "" {
			t.Errorf("没有目标：%q", got)
		}
	}
	if got := goalText("🎯 本会话目标：一页价目表。"); got == "" {
		t.Error("少写一个也认")
	}
	if n := len([]rune(goalText("🎯🎯 " + strings.Repeat("表", 2*goalMax)))); n > goalMax+20 {
		t.Errorf("封顶没生效：%d", n)
	}
}

// 他更正了：会话还没重写时，连他的话一起送；重写了就送新的，中途写的也算
func TestGoalCorrected(t *testing.T) {
	isolateHome(t)
	t.Setenv("AGENT_HUB_HOME", t.TempDir())
	const old, fixed = "🎯🎯 本会话目标：一页价目表，给到店客人看。对吗？", "🎯🎯 本会话目标：一页价目表，给外卖平台用。"
	say := func(in map[string]string) string {
		var out bytes.Buffer
		if err := promptSubmit(strings.NewReader(jsonBody(in)), "", &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	dir := t.TempDir()
	typed := func(sid, prompt string) string { return say(map[string]string{"cwd": dir, "session_id": sid, "prompt": prompt}) }
	claude := goalLines(goalUser("改价目表"), goalSays(old))
	codex := `{"type":"session_meta","payload":{"originator":"Codex Desktop"}}` + "\n" + codexUserLine("改价目表") + "\n"
	codexSays := func(s string) string {
		return jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": s}}}}) + "\n"
	}
	for _, c := range []struct{ tool, before, after string }{
		{"claude", claude, claude + goalLines(goalUser("不对，是给外卖平台用的"), goalSays(fixed)) + goalTool("b", "Bash", map[string]any{"command": "python count.py"}, "x")},
		{"codex", codex + codexSays(old), codex + codexSays(old) + codexUserLine("不对，是给外卖平台用的") + "\n" + codexSays(fixed)},
	} {
		// 早先写过、他更正了、会话没重写；存着比记录里更新的，不倒回去
		user, sid := goalLines(goalUser("不对，是给外卖平台用的"), goalUser("字再大一点")), "early-"+c.tool
		if c.tool == "codex" {
			user = codexUserLine("不对，是给外卖平台用的") + "\n" + codexUserLine("字再大一点") + "\n"
		}
		if goalStopRun(t, c.tool, sid, c.before+user, "改完要不要发给你？"); !strings.Contains(goalNow(sid), old+"\n他接着说：不对，是给外卖平台用的\n") {
			t.Errorf("%s 早先写的，他的更正要留住：%s", c.tool, goalNow(sid))
		}
		goalKnown(t, sid)
		if goalStopRun(t, c.tool, sid, c.before+user, "改完了。"); strings.Contains(goalNow(sid), old) {
			t.Errorf("%s 上一轮写的把后来存下的顶掉了：%s", c.tool, goalNow(sid))
		}
		sid = "fix-" + c.tool
		goalStopRun(t, c.tool, sid, c.before, old)
		typed(sid, "/compact")
		if c.tool == "claude" { // Codex 的这个钩子只在他打字时跑
			typed(sid, "<task-notification>\n<status>completed</status>")
		}
		say(map[string]string{"cwd": dir, "session_id": sid, "agent_id": "a1", "prompt": "查一下字号"})
		typed(sid, "等一下，我看看")
		// 长的留两头：更正常写在一大段的末尾
		typed(sid, "## Referenced chats with Codex:\nx\n## My request:\n"+strings.Repeat("背景", ctxMax)+"。不对，是给外卖平台用的")
		if s := typed(sid, "字再大一点"); !strings.Contains(s, old+"\n他接着说：等一下，我看看\n背景") || !strings.Contains(s, "。不对，是给外卖平台用的\n") || strings.Contains(s, "字再大一点") {
			t.Errorf("%s 只送旧目标，会话会照被否掉的做：%s", c.tool, s)
		}
		for range 9 {
			typed(sid, strings.Repeat("字", ctxMax/4))
		}
		// 满了丢中间的，他最近说的一定在
		typed(sid, "价格也标上")
		if s := goalNow(sid); len([]rune(s)) > 2*ctxMax || !strings.Contains(s, "他接着说：等一下，我看看\n字") || !strings.Contains(s, "\n价格也标上\n") || strings.Contains(s, "背景") {
			t.Errorf("%s 满了以后：%s", c.tool, s)
		}
		goalStopRun(t, c.tool, sid, c.after, "改好了。")
		if s := goalNow(sid); !strings.Contains(s, fixed) || strings.Contains(s, "到店客人") || strings.Contains(s, "他接着说") {
			t.Errorf("%s 重写以后送新的：%s", c.tool, s)
		}
		// 又在提问框里改写、他答了，也送新的
		box := goalBox("🎯🎯 本会话目标：一张海报。对吗？", true)
		if c.tool == "codex" {
			box = codexUserLine(codexBox("🎯🎯 本会话目标：一张海报。对吗？", "对")) + "\n"
		}
		goalStopRun(t, c.tool, sid, c.after+box, "改好了。")
		if s := goalNow(sid); !strings.Contains(s, "一张海报") || strings.Contains(s, fixed) || strings.Contains(s, "他接着说") {
			t.Errorf("%s 提问框里改写的：%s", c.tool, s)
		}
	}
}

func TestGoalAtStopCodex(t *testing.T) {
	csHome(t)
	first := `{"type":"session_meta","payload":{"originator":"Codex Desktop"}}` + "\n"
	turn := `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	cmd := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["pwsh","-Command","python count.py"]}}}` + "\n"
	report := jsonBody(map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "name": "send_message_to_thread",
		"output": "<codex_delegation> <source_thread_id>" + csChild + "</source_thread_id> <input>第三章写完</input> </codex_delegation>"}}) + "\n"
	rows := first + turn + codexUserLine("为什么周二的客流掉了一半？") + "\n" + cmd
	const goal = "🎯🎯 本会话目标：查清周二客流为什么掉，给店长看。对吗？"
	stop := func(sid, rows, last string) string { return goalStopRun(t, "codex", sid, rows, last) }

	if r := stop("ran", rows, "停电。"); !strings.Contains(r, goalLateToo) || !strings.Contains(r, stopActText) {
		t.Errorf("跑过命令没复核，写目标不能顶掉它：%s", r)
	}
	if r := stop("both", rows, "停电。"); r == "" {
		t.Error("应叫")
	}
	if r := stop("both", rows, "停电。\n\n"+goal); strings.Contains(r, goalDenyMark) || !strings.Contains(goalNow("both"), "给店长看") {
		t.Errorf("写了目标就不再叫它写：%s", r)
	}
	// 动手前被拦下的，写了目标等他答，不用先等一次复核
	(goalState{Denials: 1, DeniedAt: 9}).write("denied")
	if r := stop("denied", rows, goal); r != "" {
		t.Errorf("被拦下来写目标的：%s", r)
	}
	(goalState{Denials: 1, DeniedAt: 3}).write("denied")
	if r := stop("denied", rows, goal); !strings.Contains(r, stopActText) {
		t.Errorf("被拦以后又跑了命令，照旧要核：%s", r)
	}
	// 写着目标的那份答复被拦去复核，最后一条里没有了：他只看得到最后一条，再叫一次
	if r := stop("lost", rows, goal); !strings.Contains(r, stopActText) {
		t.Errorf("应拦：%s", r)
	}
	if r := stop("lost", rows, "停电。复核过了。"); !strings.Contains(r, goalDenyMark) {
		t.Errorf("最后一条里没有目标，应再叫：%s", r)
	}
	// 这一轮叫过了，不再叫；下一轮要叫
	for _, last := range []string{"停电。", goal, "停电。复核过了。"} {
		stop("next", rows, last)
	}
	if r := stop("next", rows+turn+codexUserLine("那周三呢？")+"\n"+cmd, "没停电。"); !strings.Contains(r, goalDenyMark) {
		t.Errorf("他还没看到过，下一轮应再叫：%s", r)
	}
	if r := stop("question", first+turn+codexUserLine("把价目表改了")+"\n", "要不要换字体？"); !strings.Contains(r, goalLateToo) || !strings.Contains(r, stopAskText) {
		t.Errorf("在问他，也从没写过目标：%s", r)
	}
	if r := stop("ran", rows+turn+codexUserLine(codexBox(goal, "不，给收银员看"))+"\n"+cmd, "停电。"); strings.Contains(r, goalDenyMark) || !strings.Contains(goalNow("ran"), "给收银员看") {
		t.Errorf("提问框里答过的不再叫，更正要留住：%s %s", r, goalNow("ran"))
	}
	// 换了新的记录文件，目标写在旧的那份里，复核的材料也要有
	if s := readGoal("codex", writeRows(t, first+codexUserLine("接着做")+"\n"), nil).section("both"); !strings.Contains(s, "给店长看") {
		t.Errorf("材料里缺早先写的目标：%s", s)
	}
	if r := stop("exec", strings.Replace(rows, "Codex Desktop", "codex_exec", 1), "停电。"); strings.Contains(r, goalDenyMark) {
		t.Errorf("codex exec 没人答：%s", r)
	}

	// 协调会话：登记着子会话。子会话来信那一回合他不在，写了他也看不到；他自己说话的那一回合才叫
	csRollout(t, csParent, false, "")
	csRollout(t, csChild, true, csParent)
	writeFile(childrenFile(csParent), []byte(jsonBody([]childRecord{{Session: csChild}})))
	if r := stop(csParent, rows+turn+report+cmd, "收到。"); strings.Contains(r, goalDenyMark) {
		t.Errorf("子会话来信的回合，他不在：%s", r)
	}
	if r := stop(csParent, rows+turn+report+turn+codexUserLine("进展呢？")+"\n", "写完三章。"); !strings.Contains(r, goalDenyMark) {
		t.Errorf("他问主会话，应叫：%s", r)
	}
	if stop(csParent, rows, goal); !strings.Contains(readGoal("codex", "没有", nil).section(csChild), "给店长看") {
		t.Error("子会话的材料里应有主会话写给用户的目标")
	}
}

// 目标随他打的字、会话开头和压缩后送；宿主的通知、代理交回、别的会话来信不带
func TestGoalSent(t *testing.T) {
	isolateHome(t)
	hub, dir := t.TempDir(), t.TempDir()
	t.Setenv("AGENT_HUB_HOME", hub)
	mustRun(t, dir, "init")
	os.WriteFile(filepath.Join(dir, ".agent", "goal.md"), []byte("# 项目目标\n\n门店日报按时发。\n"), 0o666)
	say := func(sid, cwd, prompt string) string {
		var out bytes.Buffer
		if err := promptSubmit(strings.NewReader(jsonBody(map[string]string{"cwd": cwd, "session_id": sid, "prompt": prompt})), "", &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	claudeSession(t, dir, "g")
	if s := say("g", dir, "接着做"); !strings.Contains(s, "目标：门店日报按时发。") {
		t.Errorf("还没写过会话目标，用项目目标：%s", s)
	}
	goalKnown(t, "g")
	const want = "🎯🎯 本会话目标：一页价目表。"
	for _, prompt := range []string{"接着做", "<system-reminder>\nx\n</system-reminder>\n接着做", "<pasted_content id=\"1\">\n接着做", "<ide_opened_file>menu.md</ide_opened_file>\n接着做", "[Image #1]"} {
		if s := say("g", dir, prompt); !strings.Contains(s, want) || strings.Contains(s, "门店日报") || !strings.Contains(s, remindRule) {
			t.Errorf("他打的字要带会话目标：%q %s", prompt, s)
		}
	}
	for _, prompt := range []string{"<task-notification>\n<status>completed</status>", "Another Claude session sent a message:\n<cross-session-message from=\"a\">\n改\n</cross-session-message>", openedBy + ": 价目表\n\n改"} {
		if s := say("g", dir, prompt); strings.Contains(s, want) || strings.Contains(s, remindRule) {
			t.Errorf("不是他说的话，不带：%q %s", prompt, s)
		}
	}
	// 没接入项目的会话也有
	goalKnown(t, "out")
	if s := say("out", t.TempDir(), "接着做"); !strings.Contains(s, want) {
		t.Errorf("没接入项目也要带：%s", s)
	}
	// 压缩后宿主可能只留开头约 2000 字
	var out bytes.Buffer
	if err := sessionStart(strings.NewReader(jsonBody(map[string]string{"cwd": dir, "session_id": "g", "source": "compact", "transcript_path": "t.jsonl"})), "", &out); err != nil {
		t.Fatal(err)
	}
	if r := []rune(out.String()); !strings.Contains(string(r[:min(len(r), 2000)]), want) {
		t.Errorf("压缩后开头要有会话目标：%.600s", out.String())
	}
	if s := nativeContext(nativeHook(t, dir, "SessionStart", map[string]any{"session_id": "g"})); !strings.Contains(s, want) {
		t.Errorf("Codex 会话开头要有会话目标：%.600s", s)
	}
}

// 人在 Codex 里打的一句话
func codexUserLine(s string) string {
	b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user",
		"content": []any{map[string]string{"type": "input_text", "text": s}},
		"internal_chat_message_metadata_passthrough": map[string]any{"content_item_metadata": []any{map[string]any{"provenance": map[string]string{"type": "user"}}}}}})
	return string(b)
}
