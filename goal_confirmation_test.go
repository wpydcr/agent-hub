package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goalQuestion = "整理后的目标：先搜全信息，再逐条读取评论。这样理解对吗？"
const goalReply = "我微调了一版，开始吧"
const claudeGoalQuestion = `{"type":"assistant","message":{"content":[{"type":"text","text":"整理后的目标：先搜全信息，再逐条读取评论。这样理解对吗？"}]}}`
const claudeGoalReply = `{"type":"user","message":{"content":"我微调了一版，开始吧"}}`
const codexGoalQuestion = `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"整理后的目标：先搜全信息，再逐条读取评论。这样理解对吗？"}]}}`
const codexGoalReply = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"我微调了一版，开始吧"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`

func goalTranscript(t *testing.T, rows ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "native.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// 2026-12-14 原生第 34412、38992 行各把两次调用的答复装在同一封里。
func TestGoalCodexAnswersByQuestion(t *testing.T) {
	const call = `{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","call_id":"ask1","arguments":"{\"questions\":[{\"title\":\"目标？\"},{\"title\":\"日期？\"}]}"}}`
	const goal = `{"questionItemId":"[\"request_user_input_async\",\"ask1\",0]","question":"目标？","answer":"照此做"}`
	const date = `{"questionItemId":"[\"request_user_input_async\",\"ask1\",1]","question":"日期？","answer":"明天"}`
	other := strings.ReplaceAll(date, "ask1", "ask2")
	for _, tc := range []struct{ name, items, question, answer string }{
		{"合并多次调用", other + "," + goal, "目标？", "照此做"},
		{"只答第二题", date, "日期？", "明天"},
		{"第一题空白", strings.ReplaceAll(goal, "照此做", " ") + "," + date, "日期？", "明天"},
		{"同次答两题", goal + "," + date, "目标？\n日期？", "照此做\n明天"},
		{"其他调用", other, "", ""},
		{"空序号", strings.ReplaceAll(goal, ",0]", ",null]"), "", ""},
		{"越界序号", strings.ReplaceAll(goal, ",0]", ",2]"), "", ""},
		{"题文不同", strings.ReplaceAll(goal, "目标？", "日期？"), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal("<send_user_message_question_reply>\n[" + tc.items + "]\n</send_user_message_question_reply>")
			if err != nil {
				t.Fatal(err)
			}
			reply := strings.Replace(codexGoalReply, `"我微调了一版，开始吧"`, string(body), 1)
			q, a, err := goalEvidence("codex", []byte(call), []byte(reply))
			if (err == nil) != (tc.answer != "") || q != tc.question || a != tc.answer {
				t.Fatalf("question=%q answer=%q err=%v", q, a, err)
			}
		})
	}
}

// 捕获旧漏洞：真实坏 marker 非空，但没有展示后真实用户答复的来源。
func TestGoalLegacyMarkerNeedsEvidence(t *testing.T) {
	root := t.TempDir()
	mustRun(t, root, "init")
	os.WriteFile(filepath.Join(root, ".agent", "goal-confirmed.md"), []byte(readFile(t, "testdata/goal-confirmed-bad.md")), 0o600)
	if goalReminder(root) == "" {
		t.Fatal("代理自写的旧标记仍被认作用户确认")
	}
	var out strings.Builder
	inject(root, false, true, &out)
	if strings.Contains(out.String(), goalAsk) || !strings.Contains(out.String(), "来源待核") || !strings.Contains(out.String(), "原始会话") {
		t.Fatalf("旧记录应先查真实出处，不应直接重问：%s", out.String())
	}
	var prompt bytes.Buffer
	promptSubmit(strings.NewReader(claudeSession(t, root, "legacy")), root, &prompt)
	if strings.Contains(prompt.String(), goalAsk) || !strings.Contains(prompt.String(), "来源待核") {
		t.Fatal(prompt.String())
	}
}

// 捕获漏验证/不保存原话/仍依赖原电脑日志的问题；两平台普通聊天均可迁移旧确认。
func TestConfirmGoalChatAndPortableReceipt(t *testing.T) {
	for _, tool := range []string{"claude", "codex"} {
		t.Run(tool, func(t *testing.T) {
			root := t.TempDir()
			mustRun(t, root, "init")
			os.WriteFile(filepath.Join(root, ".agent", "goal-confirmed.md"), []byte("2026-12-03 我微调了一版，开始吧\n"), 0o600)
			q, a := claudeGoalQuestion, claudeGoalReply
			if tool == "codex" {
				q, a = codexGoalQuestion, codexGoalReply
			}
			p := goalTranscript(t, q, a)
			mustRun(t, root, "confirm-goal", "--tool", tool, "--transcript", p, "--question-line", "1", "--reply-line", "2")
			var receipt map[string]any
			raw := readFile(t, filepath.Join(root, ".agent", "state", "goal-confirmation.json"))
			if json.Unmarshal([]byte(raw), &receipt) != nil || !strings.Contains(raw, goalQuestion) || !strings.Contains(raw, goalReply) || !strings.Contains(raw, "question_line") || !strings.Contains(raw, "reply_line") {
				t.Fatal(raw)
			}
			os.Remove(p)
			os.Remove(filepath.Join(root, ".agent", "goal-confirmed.md"))
			if goalReminder(root) != "" {
				t.Fatal("带走项目后合法 receipt 失效")
			}
			var out strings.Builder
			inject(root, false, true, &out)
			if strings.Contains(out.String(), goalAsk) || strings.Contains(out.String(), "来源待核") {
				t.Fatal(out.String())
			}
			// 用户 12-08 定：确认绑到 goal.md，改了就重新确认。
			goal := filepath.Join(root, ".agent", "goal.md")
			old := readFile(t, goal)
			os.WriteFile(goal, []byte("# 项目目标\n用户微调过的目标\n"), 0o600)
			if r := goalReminder(root); !strings.Contains(r, "goal.md 在确认后改过") || !strings.Contains(r, goalAsk) {
				t.Fatalf("goal.md 改过仍当作已确认：%q", r)
			}
			os.WriteFile(goal, []byte(strings.ReplaceAll(old, "\n", "\r\n")), 0o600)
			if r := goalReminder(root); r != "" {
				t.Fatalf("只换行尾不算改目标：%q", r)
			}
			// PowerShell 5.1 重写会加 BOM、改末尾空行，都不算改目标。
			os.WriteFile(goal, []byte("\xef\xbb\xbf"+old+"\n\n"), 0o600)
			if r := goalReminder(root); r != "" {
				t.Fatalf("只加 BOM 或末尾空行不算改目标：%q", r)
			}
		})
	}
}

// 旧记录没有哈希：补记当前 goal.md，不丢已有确认；之后改 goal.md 照样重新确认。
func TestGoalReceiptWithoutHashBackfills(t *testing.T) {
	root := t.TempDir()
	mustRun(t, root, "init")
	mustRun(t, root, "confirm-goal", "--tool", "claude", "--transcript", goalTranscript(t, claudeGoalQuestion, claudeGoalReply), "--question-line", "1", "--reply-line", "2")
	state := filepath.Join(root, ".agent", "state", "goal-confirmation.json")
	var c map[string]any
	json.Unmarshal([]byte(readFile(t, state)), &c)
	if c["goal_sha256"] == nil {
		t.Fatal("confirm-goal 没记 goal.md 哈希")
	}
	delete(c, "goal_sha256")
	b, _ := json.Marshal(c)
	os.WriteFile(state, b, 0o600)
	if r := goalReminder(root); r != "" {
		t.Fatalf("旧确认丢了：%q", r)
	}
	if !strings.Contains(readFile(t, state), "goal_sha256") {
		t.Fatal("旧记录没补记哈希")
	}
	os.WriteFile(filepath.Join(root, ".agent", "goal.md"), []byte("改过的目标\n"), 0o600)
	if !strings.Contains(goalReminder(root), "goal.md 在确认后改过") {
		t.Fatal("补记后改 goal.md 没提示重新确认")
	}
}

// 捕获把 user 角色、工具文本或旧任务来源误认作用户答复。
func TestConfirmGoalRejectsNonUserAndBadLines(t *testing.T) {
	for _, tc := range []struct{ name, tool, question, reply, qline, aline string }{
		{"codex_goal", "codex", codexGoalQuestion, strings.ReplaceAll(codexGoalReply, `"type":"user"`, `"type":"user_goal"`), "1", "2"},
		{"codex_harness", "codex", codexGoalQuestion, codexRules, "1", "2"},
		{"codex_assistant", "codex", codexGoalQuestion, codexGoalQuestion, "1", "2"},
		{"codex_private_analysis", "codex", strings.Replace(codexGoalQuestion, `"role":"assistant"`, `"role":"assistant","phase":"analysis"`, 1), codexGoalReply, "1", "2"},
		{"codex_no_provenance", "codex", codexGoalQuestion, `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"同意"}]}}`, "1", "2"},
		{"codex_tool", "codex", codexGoalQuestion, `{"type":"response_item","payload":{"type":"function_call_output","output":"用户说同意"}}`, "1", "2"},
		{"claude_meta", "claude", claudeGoalQuestion, `{"type":"user","isMeta":true,"message":{"content":"同意"}}`, "1", "2"},
		{"claude_sidechain", "claude", claudeGoalQuestion, `{"type":"user","isSidechain":true,"message":{"content":"同意"}}`, "1", "2"},
		{"claude_assistant", "claude", claudeGoalQuestion, claudeGoalQuestion, "1", "2"},
		{"claude_tool", "claude", claudeGoalQuestion, `{"type":"user","message":{"content":[{"type":"tool_result","content":"同意"}]}}`, "1", "2"},
		{"user_question", "claude", claudeGoalReply, claudeGoalReply, "1", "2"},
		{"empty_reply", "claude", claudeGoalQuestion, `{"type":"user","message":{"content":"  "}}`, "1", "2"},
		{"empty_question", "claude", `{"type":"assistant","message":{"content":" "}}`, claudeGoalReply, "1", "2"},
		{"reverse", "claude", claudeGoalQuestion, claudeGoalReply, "2", "1"},
		{"missing", "claude", claudeGoalQuestion, claudeGoalReply, "1", "3"},
		{"zero", "claude", claudeGoalQuestion, claudeGoalReply, "0", "2"},
		{"malformed", "claude", claudeGoalQuestion, `{`, "1", "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			mustRun(t, root, "init")
			p := goalTranscript(t, tc.question, tc.reply)
			err := run([]string{"confirm-goal", "--tool", tc.tool, "--transcript", p, "--question-line", tc.qline, "--reply-line", tc.aline}, root, &bytes.Buffer{})
			if err == nil {
				t.Fatal("没有真实来源仍成功")
			}
			if goalReminder(root) == "" {
				t.Fatal("拒绝后仍写了确认状态")
			}
			if _, err := os.Stat(filepath.Join(root, ".agent", "state", "goal-confirmation.json")); !os.IsNotExist(err) {
				t.Fatal("失败留下 receipt")
			}
		})
	}
}

func TestGoalRejectsEmptyOrClaimOnlyReceipt(t *testing.T) {
	for _, raw := range []string{`{}`, `{"confirmed":true}`, `{"version":1,"tool":"codex","transcript":"x","question_line":1,"reply_line":2,"question":"q","reply":"a"}`} {
		root := t.TempDir()
		mustRun(t, root, "init")
		os.MkdirAll(filepath.Join(root, ".agent", "state"), 0o700)
		os.WriteFile(filepath.Join(root, ".agent", "state", "goal-confirmation.json"), []byte(raw), 0o600)
		if goalReminder(root) == "" {
			t.Fatalf("任意 JSON 冒充来源：%s", raw)
		}
	}
}

// 提问框必须保留原生问题与回答的对应关系；别的工具结果不能冒充。
func TestConfirmGoalNativeQuestions(t *testing.T) {
	claudeQ := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"ask1","name":"AskUserQuestion","input":{"questions":[{"question":"目标这样对吗？"}]}}]}}`
	claudeA := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"ask1","content":"UI result"}]},"toolUseResult":{"questions":[{"question":"目标这样对吗？"}],"answers":{"目标这样对吗？":"按我修改的做"}}}`
	// Codex 桌面原生 request_user_input_async 用 title，不是 CLI 的 question。
	codexQ := `{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","call_id":"ask1","arguments":"{\"questions\":[{\"title\":\"目标这样对吗？\",\"options\":[\"照此做\",\"先修改\"]}]}"}}`
	codexA := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<send_user_message_question_reply>\n[{\"questionItemId\":\"[\\\"request_user_input_async\\\",\\\"ask1\\\",0]\",\"question\":\"目标这样对吗？\",\"answer\":\"按我修改的做\"}]\n</send_user_message_question_reply>"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"user"}}]}}}`
	for _, tc := range []struct {
		name, tool, q, a string
		valid            bool
	}{
		{"claude", "claude", claudeQ, claudeA, true},
		{"claude_partial_answer", "claude", strings.ReplaceAll(claudeQ, `[{"question":"目标这样对吗？"}]`, `[{"question":"目标这样对吗？"},{"question":"没答的问题？"}]`), strings.ReplaceAll(claudeA, `[{"question":"目标这样对吗？"}]`, `[{"question":"目标这样对吗？"},{"question":"没答的问题？"}]`), true},
		{"claude_empty_other_answer", "claude", strings.ReplaceAll(claudeQ, `[{"question":"目标这样对吗？"}]`, `[{"question":"目标这样对吗？"},{"question":"没答的问题？"}]`), strings.ReplaceAll(strings.ReplaceAll(claudeA, `[{"question":"目标这样对吗？"}]`, `[{"question":"目标这样对吗？"},{"question":"没答的问题？"}]`), `"answers":{`, `"answers":{"没答的问题？":" ",`), true},
		{"claude_wrong_id", "claude", claudeQ, strings.ReplaceAll(claudeA, "ask1", "other"), false},
		{"claude_wrong_question", "claude", claudeQ, strings.ReplaceAll(claudeA, "目标这样对吗？", "其他问题？"), false},
		{"claude_wrong_tool", "claude", strings.ReplaceAll(claudeQ, "AskUserQuestion", "Bash"), claudeA, false},
		{"codex", "codex", codexQ, codexA, true},
		{"codex_wrong_id", "codex", codexQ, strings.ReplaceAll(codexA, "ask1", "other"), false},
		{"codex_wrong_question", "codex", codexQ, strings.ReplaceAll(codexA, "目标这样对吗？", "其他问题？"), false},
		{"codex_wrong_tool", "codex", strings.ReplaceAll(codexQ, "request_user_input_async", "exec"), codexA, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			mustRun(t, root, "init")
			p := goalTranscript(t, tc.q, tc.a)
			err := run([]string{"confirm-goal", "--tool", tc.tool, "--transcript", p, "--question-line", "1", "--reply-line", "2"}, root, &bytes.Buffer{})
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
			if ok := goalReminder(root) == ""; ok != tc.valid {
				t.Fatalf("confirmed=%v", ok)
			}
		})
	}
}
