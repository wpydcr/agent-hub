package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryCodexStructuredSources(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HUB_HOME", home)
	root := t.TempDir()
	meta, err := json.Marshal(map[string]any{"type": "session_meta", "timestamp": "2026-12-01T17:00:00Z", "payload": map[string]string{"cwd": root}})
	if err != nil {
		t.Fatal(err)
	}
	// 提问框的回答包含标签；用户重复强调的话也必须保留。
	// 同一正文的结构化注入和 Claude isMeta 记录不能抹掉 Codex 用户输入。
	injected := strings.Replace(codexCorrection, `"type":"user"}}]`, `"type":"agents_md"}}]`, 1)
	harness := strings.Replace(codexCorrection, `"type":"user"}}]`, `"type":"harness"}}]`, 1)
	mixed := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Stop hook feedback 也是用户可以写的正文"},{"type":"input_text","text":"绝不能收的规则注入"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}},{"provenance":{"type":"harness"}}]}}}`
	rows := []string{string(meta), codexAssistant, codexQuestionReply, codexCorrection, codexCorrection, injected, harness, codexAgent, mixed,
		`{"type":"user","isMeta":true,"message":{"content":"还差两项，请接着做完。\n"}}`}
	f := filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-structured.jsonl")
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(strings.Join(rows, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := history(root, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "：4 条") || !strings.Contains(out.String(), "共 1 个会话") {
		t.Fatalf("history_count 应为 4：%s", out.String())
	}
	b, err := os.ReadFile(filepath.Join(root, ".agent", "import", "2026-12-01-rollout-structured.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	wantAnswer := "<send_user_message_question_reply>\n[{\"questionItemId\":\"[\\\"request_user_input_async\\\",\\\"call_00000000000000000000000000000001\\\",0]\",\"question\":\"库存表要按仓库分组，还是按品类分组？有样表的话请给链接。\",\"answer\":\"[https://example.org/stock/](https://example.org/stock/)\"}]\n</send_user_message_question_reply>"
	for _, want := range []string{wantAnswer, "Stop hook feedback 也是用户可以写的正文", "## 第 3 行", "## 第 4 行", "## 第 5 行", "## 第 9 行", "> 助手前一条：我会先核对库存表"} {
		if !strings.Contains(got, want) {
			t.Errorf("用户原话或来源丢失 %q：%s", want, got)
		}
	}
	if strings.Count(got, "还差两项，请接着做完。") != 2 || strings.Count(got, "## 第 ") != 4 {
		t.Errorf("重复强调未保留或注入被收录：%s", got)
	}
	for _, bad := range []string{"绝不能收的规则注入", "Message Type", "旧格式", "## 第 6 行", "## 第 7 行"} {
		if strings.Contains(got, bad) {
			t.Errorf("不应收录 %q：%s", bad, got)
		}
	}
}

func TestHistoryCodexLegacySourcesRemainUnconfirmed(t *testing.T) {
	legacy := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"旧版用户消息"}]}}`
	legacyKinds := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"有种类但没有来源的旧消息"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"]}}}`
	rows := []string{legacy, legacy, strings.Replace(legacy, "旧版用户消息", "<environment_context>旧注入", 1), legacyKinds}
	for _, source := range []string{`[]`, `null`, `{}`, `[{"provenance":{"type":"agents_md"}}]`, `[{"provenance":{"type":"harness"}}]`, `[{"provenance":{}}]`} {
		rows = append(rows, `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"不可确认的新消息"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":`+source+`}}}`)
	}
	f := codexTranscript(t, rows...)
	var out strings.Builder
	_, _, count, _ := extract(f, nil, &out)
	got := out.String()
	if count != 2 || strings.Count(got, "旧格式，来源未经结构化确认") != 2 || !strings.Contains(got, "旧版用户消息") || !strings.Contains(got, "有种类但没有来源的旧消息") {
		t.Errorf("旧格式应保留两条并逐条说明来源未确认，得 %d：%s", count, got)
	}
	if strings.Contains(got, "不可确认的新消息") || strings.Contains(got, "旧注入") {
		t.Errorf("显式来源或旧格式筛选失效：%s", got)
	}
	if got := codexDigest(f, ""); strings.Contains(got, "旧版用户消息") || strings.Contains(got, "有种类但没有来源的旧消息") {
		t.Errorf("自动摘要不得把旧格式回退当成结构化用户来源：%s", got)
	}
}

func TestHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	root := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(root, ".agent", "nodes"), 0o777)
	esc := func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }
	write := func(rel, body string) {
		f := filepath.Join(home, rel)
		os.MkdirAll(filepath.Dir(f), 0o777)
		os.WriteFile(f, []byte(body), 0o666)
	}
	// 在项目里开的 Claude 会话：用户消息、插入消息、工具结果、旁支、环境消息、重复
	write(".claude/projects/p/in.jsonl", strings.Join([]string{
		`{"type":"user","timestamp":"2026-11-01T01:00:00Z","cwd":"` + esc(root) + `","message":{"content":"<command-name>/x</command-name>"}}`,
		`{"type":"assistant","cwd":"` + esc(root) + `","message":{"content":[{"type":"text","text":"助手说甲"}]}}`,
		`{"type":"user","cwd":"` + esc(root) + `","message":{"content":"用户一"}}`,
		`{"type":"user","cwd":"` + esc(root) + `","message":{"content":[{"type":"tool_result","content":"工具输出"}]}}`,
		`{"type":"queue-operation","operation":"enqueue","content":"插入二"}`,
		`{"type":"user","isSidechain":true,"cwd":"` + esc(root) + `","message":{"content":"旁支"}}`,
		`{"type":"user","cwd":"` + esc(root) + `","message":{"content":"用户一"}}`,
	}, "\n"))
	// 主目录开的会话，助手动作用到项目路径（正斜杠）
	write(".claude/projects/home/mention.jsonl", strings.Join([]string{
		`{"type":"user","timestamp":"2026-11-02T01:00:00Z","cwd":"C:\\work\\x","message":{"content":"做那个项目"}}`,
		`{"type":"assistant","cwd":"C:\\work\\x","message":{"content":[{"type":"tool_use","input":{"command":"ls ` + strings.ReplaceAll(root, `\`, "/") + `"}}]}}`,
	}, "\n"))
	// 路径只出现在钩子注入里：不算
	write(".claude/projects/home/hookonly.jsonl", strings.Join([]string{
		`{"type":"attachment","cwd":"C:\\work\\x","content":"已登记的项目：` + esc(root) + `"}`,
		`{"type":"user","cwd":"C:\\work\\x","message":{"content":"别的事"}}`,
	}, "\n"))
	// 工作目录是同名前缀的兄弟目录：不算
	write(".claude/projects/sib/sibling.jsonl", `{"type":"user","cwd":"`+esc(root+"-test")+`","message":{"content":"兄弟目录"}}`)
	// Codex 会话，工作目录是旧路径
	old := filepath.Join(t.TempDir(), "old")
	write(".codex/sessions/2026/11/03/rollout-a.jsonl", strings.Join([]string{
		`{"timestamp":"2026-11-03T01:00:00Z","type":"session_meta","payload":{"cwd":"` + esc(old) + `"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions\n..."}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"codex 助手"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"codex 用户"}]}}`,
	}, "\n"))

	var out strings.Builder
	if err := history(root, []string{old}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "共 3 个会话") {
		t.Fatalf("会话数不对：%s", out.String())
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, ".agent", "import", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	in := read("2026-11-01-in.md")
	for _, want := range []string{"## 第 3 行", "> 助手前一条：助手说甲\n\n用户一", "## 第 5 行", "插入二"} {
		if !strings.Contains(in, want) {
			t.Errorf("缺 %q：\n%s", want, in)
		}
	}
	for _, bad := range []string{"command-name", "工具输出", "旁支"} {
		if strings.Contains(in, bad) {
			t.Errorf("不该有 %q", bad)
		}
	}
	if strings.Count(in, "用户一") != 1 {
		t.Error("重复消息没去掉")
	}
	if !strings.Contains(read("2026-11-02-mention.md"), "做那个项目") {
		t.Error("主目录会话没提取")
	}
	if c := read("2026-11-03-rollout-a.md"); !strings.Contains(c, "> 助手前一条：codex 助手\n\ncodex 用户") || strings.Contains(c, "AGENTS.md instructions") {
		t.Errorf("Codex 提取不对：\n%s", c)
	}
}

// 提问框（AskUserQuestion）的回答存为工具结果：按 toolUseResult 认，content 的套话换成别的文字也照样收；普通工具结果、拒绝不收（A16e）
func TestAnswer(t *testing.T) {
	f := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(f, []byte(strings.Join([]string{
		`{"type":"assistant","timestamp":"2026-11-01T01:00:00Z","message":{"content":[{"type":"text","text":"先问一下"}]}}`,
		`{"type":"user","timestamp":"2026-11-01T01:01:00Z","message":{"content":[{"type":"tool_result","content":"别的版本的套话","tool_use_id":"t1"}]},"toolUseResult":{"questions":[{"question":"选哪个？","options":[]},{"question":"没答的？"}],"answers":{"选哪个？":"选甲，另外改乙"},"annotations":{}}}`,
		`{"type":"user","timestamp":"2026-11-01T01:02:00Z","message":{"content":[{"type":"tool_result","content":"工具输出","tool_use_id":"t2"}]},"toolUseResult":{"stdout":"工具输出"}}`,
		`{"type":"user","timestamp":"2026-11-01T01:03:00Z","message":{"content":[{"type":"tool_result","content":"拒绝套话","tool_use_id":"t3","is_error":true}]},"toolUseResult":"User rejected tool use"}`,
	}, "\n")), 0o666)
	var b strings.Builder
	_, _, n, _ := extract(f, nil, &b)
	d, _, _ := digest(f)
	want := "提问框：选哪个？\n回答：选甲，另外改乙"
	for name, s := range map[string]string{"history": b.String(), "digest": d} {
		if !strings.Contains(s, want) {
			t.Errorf("%s 缺提问框回答：\n%s", name, s)
		}
		for _, bad := range []string{"没答的", "工具输出", "套话"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s 不该有 %q：\n%s", name, bad, s)
			}
		}
	}
	if n != 1 || !strings.Contains(b.String(), "> 助手前一条：先问一下\n\n提问框") {
		t.Errorf("history 应只有 1 条、带助手前一条，得 %d：\n%s", n, b.String())
	}
}

// "是不是用户打的字"一个判据（A19c 第 10 条）。字段形状取自真实 Claude 记录：origin.kind 有 human、peer、task-notification；
// 续接摘要带 isCompactSummary；旧记录没有这些字段。confirm-goal 与 review、history 用同一判据。
func TestClaudeUserTypedFields(t *testing.T) {
	for _, tc := range []struct {
		name, line string
		typed      bool
	}{
		{"用户输入", `{"type":"user","message":{"content":"继续做库存表"},"origin":{"kind":"human"}}`, true},
		{"用户的斜杠命令：字段优先于前缀表", `{"type":"user","message":{"content":"<command-message>demo:check</command-message>\n<command-name>/demo:check</command-name>\n<command-args>检查一遍</command-args>"},"origin":{"kind":"human"}}`, true},
		{"任务通知", `{"type":"user","message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"},"origin":{"kind":"task-notification","producer":"session-task"}}`, false},
		{"跨会话消息", `{"type":"user","isMeta":true,"message":{"content":"Another Claude session sent a message:\n<cross-session-message from=\"x\">\n好\n</cross-session-message>"},"origin":{"kind":"peer"}}`, false},
		{"续接摘要", `{"type":"user","isCompactSummary":true,"message":{"content":"This session is being continued from a previous conversation that ran out of context."}}`, false},
		{"措辞换了的续接摘要（构造：前缀表认不出）", `{"type":"user","isCompactSummary":true,"message":{"content":"Summary of the earlier conversation."}}`, false},
		{"没有字段的旧记录", `{"type":"user","message":{"content":"开始吧"}}`, true},
		{"没有字段的旧命令输出", `{"type":"user","message":{"content":"<local-command-stdout>Set effort</local-command-stdout>"}}`, false},
		{"回合中途人打的消息（不该收的同形态记录见 TestQueuedHumanMessage）", strings.TrimSpace(queuedHuman), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var e record
			if err := json.Unmarshal([]byte(tc.line), &e); err != nil {
				t.Fatal(err)
			}
			if got := e.userTyped(e.said(), nil); got != tc.typed {
				t.Fatalf("userTyped = %v，应为 %v", got, tc.typed)
			}
			if open, _ := opener(e, e.said(), nil); (open == e.said()) != tc.typed {
				t.Fatalf("review 与反思摘要的 opener 判法不同：%q", open)
			}
			if _, _, err := goalEvidence("claude", []byte(claudeGoalQuestion), []byte(tc.line)); (err == nil) != tc.typed {
				t.Fatalf("confirm-goal 判法不同：%v", err)
			}
		})
	}
}

// 回合中途人打的消息（A21b5f）。前 11 行按真实记录的结构造：enqueue 为空、prompt 是数组、
// 前拼侧会话的 system-reminder、remove 带拼好的正文；第 10 行是无 origin 的平台通知。
// 后面是不该收的同形态记录，和带正文的 enqueue 加 attachment。
// 答案表由没写改动的人按样本原文定。
const queuedFixture = `{"type":"user","isSidechain":false,"timestamp":"2026-12-10T00:50:00Z","origin":{"kind":"human"},"message":{"role":"user","content":"给库存表加一列备注"}}
{"type":"assistant","isSidechain":false,"timestamp":"2026-12-10T00:51:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go build ./..."}}]}}
{"type":"user","isSidechain":false,"timestamp":"2026-12-10T00:51:05Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}
{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-10T01:04:00Z","sessionId":"s","content":""}
{"type":"attachment","isSidechain":false,"timestamp":"2026-12-10T01:04:01Z","attachment":{"type":"queued_command","prompt":[{"type":"text","text":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>"},{"type":"text","text":"备注列加好了吗？"}],"commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}
{"type":"queue-operation","operation":"remove","timestamp":"2026-12-10T01:04:01Z","sessionId":"s","content":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>\n备注列加好了吗？"}
{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-10T01:05:00Z","sessionId":"s","content":""}
{"type":"attachment","isSidechain":false,"timestamp":"2026-12-10T01:05:01Z","attachment":{"type":"queued_command","prompt":[{"type":"text","text":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>\n\n表头写的是什么？"}],"commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}
{"type":"queue-operation","operation":"remove","timestamp":"2026-12-10T01:05:01Z","sessionId":"s","content":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>\n表头写的是什么？"}
{"type":"attachment","isSidechain":false,"timestamp":"2026-12-10T01:05:30Z","attachment":{"type":"queued_command","prompt":"<system-reminder>\nThe session \"侧会话\" you started finished its turn.\n</system-reminder>","commandMode":"prompt"}}
{"type":"assistant","isSidechain":false,"timestamp":"2026-12-10T01:06:00Z","message":{"role":"assistant","content":[{"type":"text","text":"表头写的是“备注”，我在核对数值。"}]}}
{"type":"attachment","timestamp":"2026-12-10T01:07:00Z","attachment":{"type":"queued_command","prompt":"<task-notification>\n<task-id>a6</task-id>\n<status>killed</status>\n</task-notification>","commandMode":"task-notification","rowSource":"harness"}}
{"type":"attachment","timestamp":"2026-12-10T01:07:01Z","attachment":{"type":"queued_command","prompt":"<cross-session-message from=\"bridge:x\" from-name=\"核对数据\">\n跨会话的话\n</cross-session-message>","commandMode":"prompt","origin":{"kind":"peer","from":"bridge:x"},"isMeta":true}}
{"type":"attachment","timestamp":"2026-12-10T01:07:02Z","attachment":{"type":"queued_command","prompt":"<agent-message from=\"a1\">\n子代理交回的报告\n</agent-message>","commandMode":"prompt","origin":{"kind":"peer"},"handback":true}}
{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-10T01:08:00Z","content":"请再核对一遍合计"}
{"type":"attachment","timestamp":"2026-12-10T01:08:00Z","attachment":{"type":"queued_command","prompt":"请再核对一遍合计","commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}
`

func TestQueuedHumanMessage(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(tr, []byte(queuedFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	human := []string{"给库存表加一列备注", "备注列加好了吗？", "表头写的是什么？", "请再核对一遍合计"}
	not := []string{"<system-reminder>", "<task-id>a6", "子代理交回的报告"}

	d, _, _ := digest(tr)
	users, _, _ := strings.Cut(strings.SplitN(d, "## 用户最近的原话", 2)[1], "## ")
	// 中途送到的跨会话消息是委派方的话：进委派来源，不进用户原话（A21b12）
	if strings.Contains(users, "跨会话的话") || !strings.Contains(d, "跨会话的话") {
		t.Errorf("中途跨会话消息应只在委派来源里：%s", d)
	}
	for _, s := range human {
		if strings.Count(users, s) != 1 {
			t.Errorf("摘要的用户原话里 %q 应出现 1 次：%s", s, users)
		}
	}
	for _, s := range not {
		if strings.Contains(d, s) {
			t.Errorf("摘要不该有 %q：%s", s, d)
		}
	}

	var b strings.Builder
	if _, _, n, _ := extract(tr, nil, &b); n != len(human) {
		t.Errorf("history 导入 %d 条，应为 %d：%s", n, len(human), b.String())
	}

	evidence, sources, err := reviewEvidence("claude", tr)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## 用户原话（回合中途送入）\n\n输入源行：第 5 行\n后续原生记录：第 6–7 行\n\n备注列加好了吗？\n",
		"## 用户原话（回合中途送入）\n\n输入源行：第 8 行\n后续原生记录：第 9–12 行\n\n表头写的是什么？\n",
		"## 委派方 opener 原文（回合中途送入）\n\n输入源行：第 13 行\n",
		"## 用户原话（回合中途送入）\n\n输入源行：第 16 行\n",
	} {
		if !strings.Contains(sources, want) {
			t.Errorf("来源索引缺 %q：%s", want, sources)
		}
	}
	for _, s := range not {
		if strings.Contains(sources, s) {
			t.Errorf("来源索引不该有 %q：%s", s, sources)
		}
	}
	// 给新代理的原话（A21b12h1）：人打的每句都在，委派方的话不在
	scan, _ := reviewScan("claude", tr, "")
	for _, s := range human {
		if !strings.Contains(scan.words, s) {
			t.Errorf("用户原话缺 %q：%s", s, scan.words)
		}
	}
	if strings.Contains(scan.words, "跨会话的话") {
		t.Errorf("委派方的话混进了用户原话：%s", scan.words)
	}
	// 中途消息不清主材料：它之前动手的记录还在，本轮仍从第 1 行算
	if !strings.Contains(evidence, "最近输入之后的原生范围：第 1–") || !strings.Contains(evidence, "go build") {
		t.Errorf("中途消息清掉了本轮主材料：%s", evidence)
	}
}

// 他用 /goal 定的目标是他的原话：复查、复核、给新代理的原话文件和历史里都要有；换模型、压缩这类命令不是
func TestGoalCommandIsUserWord(t *testing.T) {
	command := func(name, args string) string {
		return jsonBody(map[string]any{"type": "user", "turnOrigin": "human", "message": map[string]any{"role": "user",
			"content": "<command-name>/" + name + "</command-name>\n            <command-message>" + name + "</command-message>\n            <command-args>" + args + "</command-args>"}}) + "\n"
	}
	const goal = "至少收齐 30 家门店的\n日报才算完"
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(tr, []byte(goalLines(goalUser("收一下日报"))+command("goal", goal)+command("goal", "")+command("model", "sonnet-x")+goalLines(goalSays("收到 12 家。"))), 0o600)
	d, _, _ := digest(tr)
	scan, err := reviewScan("claude", tr, "")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	extract(tr, nil, &b)
	for name, s := range map[string]string{"复查摘要": d, "来源索引": scan.sources, "给新代理的原话": scan.words, "历史": b.String()} {
		if !strings.Contains(s, "/goal "+goal) || strings.Contains(s, "sonnet-x") {
			t.Errorf("%s 里该有他定的目标，不该有换模型的命令：%s", name, s)
		}
	}
	if strings.Count(scan.words, "/goal") != 1 {
		t.Errorf("只打 /goal 看状态的不算他的话：%s", scan.words)
	}
	if !strings.Contains(scan.evidence, "第 2 行｜用户原话：/goal 至少收齐 30 家门店的 日报才算完") {
		t.Errorf("复核清单要逐条交代他定的目标：%.900s", scan.evidence)
	}
	st := goalState{Goal: "🎯🎯 本会话目标：收日报。"}
	st.hear("/compact")
	st.hear("/goal " + goal)
	if st.Answer != "/goal 至少收齐 30 家门店的 日报才算完" {
		t.Errorf("会话目标后面要跟上他定的：%q", st.Answer)
	}
}

// 平台有时在他的话前面拼一大段说明，比摘要给一句话的篇幅还长：各处都只收他的话
func TestHostNoteBeforeUserWords(t *testing.T) {
	note := "<system-reminder>\n" + strings.Repeat("The app moved your files. ", 200) + "\n</system-reminder>"
	human := func(content any) string {
		return jsonBody(map[string]any{"type": "user", "timestamp": "2026-12-10T01:00:00Z", "origin": map[string]any{"kind": "human"}, "message": map[string]any{"role": "user", "content": content}}) + "\n"
	}
	const first, reply = "给面包店排一周的班表", "周三只排一个人"
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(tr, []byte(human(note+"\n\n"+first)+goalLines(goalSays("🎯🎯 本会话目标：排一周的班表，贴在后厨能看清。对吗？"))+
		human([]any{map[string]any{"type": "text", "text": note}, map[string]any{"type": "text", "text": reply}})), 0o600)
	d, _, _ := digest(tr)
	scan, err := reviewScan("claude", tr, "")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	extract(tr, nil, &b)
	g := readGoal("claude", tr, func(sessionGoal) bool { return false })
	for name, s := range map[string]string{"复查摘要": d, "来源索引": scan.sources, "复核材料": scan.evidence, "给新代理的原话": scan.words, "历史": b.String()} {
		if !strings.Contains(s, first) || !strings.Contains(s, reply) || strings.Contains(s, "The app moved") {
			t.Errorf("%s 该有他的两句话，不该有平台说明：%.700s", name, s)
		}
	}
	if g.answer != reply {
		t.Errorf("他对目标的回答应是他打的那句：%.200q", g.answer)
	}
}
