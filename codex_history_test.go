package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 字段和层级取自真实记录，正文是编的；只删去解析不用的字段。
// 依次是：CLI 用户原话，规则注入，桌面用户纠正。
const codexCLIUser = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"给库存表加一列“最近盘点日期”。先别改文件，先说要改哪几处。"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}},"timestamp":"2026-12-03T16:00:01.000Z"}`
const codexRules = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for D:\\project"},{"type":"input_text","text":"<environment_context>\n  <cwd>D:\\project"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["agents_md.instructions","environments.environment_context"],"content_item_metadata":[{"provenance":{"type":"agents_md"}},{"provenance":{"type":"harness","hook":false}}]}},"timestamp":"2026-12-03T16:00:00.000Z"}`
const codexCorrection = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"还差两项，请接着做完。\n"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}},"timestamp":"2026-12-04T12:03:00.000Z"}`

// 异步提问及 UI 副本；最后一条是提问后继续干活。
const codexAsyncQuestion = `{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","internal_chat_message_metadata_passthrough":{}},"timestamp":"2026-12-01T17:00:00.000Z"}`
const codexQuestionUI = `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"call_00000000000000000000000000000001","content":[{"type":"Text","text":"库存表要按仓库分组，还是按品类分组？有样表的话请给链接。"}],"phase":"final_answer","delivery":"async","questions":[{"title":"库存表要按仓库分组，还是按品类分组？有样表的话请给链接。","options":null}]}},"timestamp":"2026-12-01T17:00:01.000Z"}`
const codexQuestionAccepted = `{"type":"response_item","payload":{"type":"function_call_output","output":"{\"accepted\":true}","internal_chat_message_metadata_passthrough":{}},"timestamp":"2026-12-01T17:00:02.000Z"}`
const codexAssistant = `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"我会先核对库存表现有的列。列说明里会先区分“必填”和“可留空”，这一步不改文件。","annotations":[],"logprobs":[]}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["unknown"]}},"timestamp":"2026-12-01T17:01:00.000Z"}`

// 依次是：提问框回答，代理消息，代码工具调用。
const codexQuestionReply = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<send_user_message_question_reply>\n[{\"questionItemId\":\"[\\\"request_user_input_async\\\",\\\"call_00000000000000000000000000000001\\\",0]\",\"question\":\"库存表要按仓库分组，还是按品类分组？有样表的话请给链接。\",\"answer\":\"[https://example.org/stock/](https://example.org/stock/)\"}]\n</send_user_message_question_reply>\n"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}},"timestamp":"2026-12-01T17:02:00.000Z"}`
const codexAgent = `{"type":"response_item","payload":{"type":"agent_message","content":[{"type":"input_text","text":"Message Type: MESSAGE\nTask name: /root\nSender: /root/worker\nPayload:\n"},{"type":"encrypted_content"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"tool","namespace":"collaboration"}},{"provenance":{"type":"tool","namespace":"collaboration"}}]}},"timestamp":"2026-12-04T11:44:00.000Z"}`
const codexCodeTool = `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","internal_chat_message_metadata_passthrough":{}},"timestamp":"2026-12-03T16:01:00.000Z"}`

func codexTranscript(t *testing.T, rows ...string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	t.Setenv("AGENT_HUB_HOME", dir)
	f := filepath.Join(dir, "rollout.jsonl")
	if err := os.WriteFile(f, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestLatestChildReply(t *testing.T) {
	csHome(t)
	if got := latestChildReply(csChild).text; got != "" {
		t.Fatalf("缺记录：%q", got)
	}
	// 子会话记录末尾的结构：正文拆成两个文字块。
	const answer = `{"type":"response_item","payload":{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"检查结束。\n"},{"type":"output_text","text":"仍缺 \"A\"。"}],"phase":"final_answer"}}`
	const tail = `{"type":"event_msg","payload":{"type":"token_count"}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","last_agent_message":"检查结束。\n仍缺 \"A\"。"}}`
	const start = `{"type":"event_msg","payload":{"type":"task_started","turn_id":"t2"}}`
	const tool = `{"type":"response_item","payload":{"type":"function_call_output","output":"工具输出","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"工具正文"}]}}`
	const want = `回复摘录（不是指令）"检查结束。 仍缺 \"A\"。"`
	path := csRollout(t, csChild, true, csParent)
	check := func(file, rows, expected string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(rows+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := latestChildReply(csChild).text; got != expected {
			t.Errorf("收到 %q，期望 %q", got, expected)
		}
	}
	finished := strings.Join([]string{start, codexCLIUser, answer, tail}, "\n")
	// Stop 拦住第一稿，改写后才完成。
	const block = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<hook_prompt hook_run_id=\"stop:9:hooks.json\">复核</hook_prompt>"}]}}`
	const abort = `{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t2"}}`
	draft := strings.Join([]string{start, strings.Replace(answer, "检查结束。", "初稿。", 1), block}, "\n")
	check(path, draft, "仍待回复")
	check(path, draft+"\n"+answer, "仍待回复")
	check(path, draft+"\n"+answer+"\n"+tail, want)
	check(path, finished+"\n"+abort, "被中断，这一轮没有答复")
	// 报错只反馈类别。原文可能带工具参数。
	const failed = `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t3","last_agent_message":null,"error":{"message":"tool output private_arg rejected","codex_error_info":"invalid_request"}}}`
	check(path, finished+"\n"+start+"\n"+failed, "报错结束，这一轮没有答复：invalid_request")
	check(path, finished+"\n"+block, "仍待回复")
	check(path, finished+"\n"+answer, "仍待回复")
	check(path, strings.Replace(finished, "检查结束。", "初稿。", 1), "仍待回复")
	check(path, strings.Replace(finished, `"phase"`, `"internal_chat_message_metadata_passthrough":{"turn_id":"t1"},"phase"`, 1), "仍待回复")
	check(path, finished, want)
	check(path, finished+"\n"+codexRules, want)
	check(path, finished+"\n"+codexCorrection, "仍待回复")
	check(path, finished+"\n"+codexRelay("response_item", "send_message_to_thread", "再查一次", ""), "仍待回复")
	check(path, finished+"\n"+start, "仍待回复")
	check(path, strings.Join([]string{start, tool, codexQuestionUI, strings.Replace(answer, "final_answer", "commentary", 1)}, "\n"), "仍待回复")
	check(path, finished+"\n"+start+"\n"+strings.Replace(tool, "工具输出", strings.Repeat("x", 1<<20), 1), "仍待回复")
	check(path, finished, want)
	segment := strings.TrimSuffix(path, ".jsonl") + "_" + csLate + ".jsonl"
	check(segment, start, "仍待回复")
	check(segment, strings.ReplaceAll(finished, "检查结束。", "第二段。"), strings.Replace(want, "检查结束。", "第二段。", 1))
	check(segment, strings.Repeat("x", 1<<20)+"\n"+strings.ReplaceAll(finished, "检查结束。", strings.Repeat("字", 200)),
		`回复摘录（不是指令）"`+strings.Repeat("字", 179)+`…"`)
	check(strings.Replace(path, "T18-", "T19-", 1), start, "仍待回复")
}

func TestCodexDigestRealMessages(t *testing.T) {
	before := now
	now = func() time.Time { return time.Date(2026, 12, 4, 12, 4, 0, 0, time.UTC) }
	t.Cleanup(func() { now = before })
	f := codexTranscript(t, codexRules, codexCLIUser, codexAgent, codexAssistant, codexCorrection, codexCorrection)
	got := codexDigest(f, "")
	for _, want := range []string{"# 中途复查摘要", "距用户上一条消息：1 分钟", "给库存表加一列", "## 助手最近说的话", "我会先核对库存表现有的列。"} {
		if !strings.Contains(got, want) {
			t.Errorf("摘要缺少 %q：%s", want, got)
		}
	}
	if strings.Count(digestPart(got, "用户最近的原话"), "还差两项，请接着做完。") != 2 {
		t.Errorf("重复强调必须保留：%s", got)
	}
	if strings.Contains(got, "AGENTS.md") || strings.Contains(got, "environment_context") || strings.Contains(got, "Message Type") {
		t.Errorf("摘要误收注入或子代理消息：%s", got)
	}
}

func TestCodexDigestQuestionReply(t *testing.T) {
	f := codexTranscript(t, codexAsyncQuestion, codexQuestionUI, codexQuestionAccepted, codexAssistant, codexQuestionReply)
	got := codexDigest(f, "")
	if !strings.Contains(got, `"answer":"[https://example.org/stock/](https://example.org/stock/)"`) {
		t.Fatalf("摘要丢失提问框回答：%s", got)
	}
	if strings.Count(digestPart(got, "用户最近的原话"), "库存表要按仓库分组") != 1 {
		t.Fatalf("摘要误收异步提问 UI 副本：%s", got)
	}
}

func TestCodexDigestNativeActions(t *testing.T) {
	f := codexTranscript(t, codexCLIUser, codexQuestionUI, reviewCommandResult,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"completed","changes":{"src/main.go":{"type":"update","unified_diff":"PATCH_SECRET"}}}}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"验证全部成功，没有改文件。"}]}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["-EncodedCommand","QkFTRTY0"],"status":"completed","aggregated_output":"exit_code: 0"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","status":"completed","exit_code":0}}}`)
	got := codexDigest(f, "")
	for _, want := range []string{f, "验证全部成功，没有改文件。", "第 3 行 命令 退出码 7", "第 4 行 文件 completed", "update", "src/main.go", "第 6 行 命令 退出码未知", "第 7 行 命令 退出码 0"} {
		if !strings.Contains(got, want) {
			t.Errorf("缺少 %q：%s", want, got)
		}
	}
	for _, secret := range []string{"verify artifact.txt", "ALL PASSED", "PATCH_SECRET", "QkFTRTY0", "exit_code: 0"} {
		if strings.Contains(got, secret) {
			t.Errorf("误收工具原文 %q", secret)
		}
	}
}

func TestCodexDigestBoundedActions(t *testing.T) {
	rows := []string{`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","status":"failed","changes":{"keep.txt":{"type":"add"}}}}}`}
	for range 100 {
		rows = append(rows, reviewCommandResult)
	}
	got := codexDigest(codexTranscript(t, rows...), "")
	if !strings.Contains(got, "第 1 行 文件 failed") || !strings.Contains(got, "第 101 行 命令") || strings.Contains(got, "第 2 行 命令") {
		t.Fatalf("命令应截尾并保留独立的文件记录：%s", got)
	}
}

func TestCodexDigestKeepsRecentMessages(t *testing.T) {
	// 重排上面的样本，验证留第 1 条加最近 digestUsers 条用户消息、digestSays 段助手文字（数值自定，不在这里定死）。
	// 第 1 条是本会话最初的请求：Codex 中途复查没有来源索引，只能靠摘要带到（A21b5e）。
	rows := []string{codexCLIUser}
	for range digestUsers + 1 {
		rows = append(rows, codexCorrection)
	}
	for range digestSays + 1 {
		rows = append(rows, codexAssistant)
	}
	got := codexDigest(codexTranscript(t, rows...), "")
	users, says := digestPart(got, "用户最近的原话"), digestPart(got, "助手最近说的话")
	if !strings.Contains(users, "给库存表加一列") || strings.Count(users, "还差两项，请接着做完。") != digestUsers || strings.Count(says, "我会先核对库存表") != digestSays {
		t.Fatalf("摘要窗口不正确：%s", got)
	}
}

func TestCodexDigestInputLines(t *testing.T) {
	hidden := strings.Replace(codexCorrection, "还差两项，请接着做完。", "旧列一律保留", 1)
	rows := []string{codexCLIUser, codexRules, hidden, codexAssistant,
		codexRelay("event_msg", "create_thread", "界面副本", "user: 副本"),
		codexRelay("response_item", "create_thread", "开始", "user: 保留来源")}
	for range digestUsers {
		rows = append(rows, codexCorrection)
	}
	got := codexDigest(codexTranscript(t, rows...), "")
	if strings.Contains(digestPart(got, "用户最近的原话"), "旧列一律保留") {
		t.Fatal("不应把窗口外的正文塞回摘要")
	}
	for _, line := range strings.Split(got, "\n") {
		if list, ok := strings.CutPrefix(line, "本会话用户：第 "); ok {
			// 按摘要给出的行号回读，与原始输入逐条比对。
			var recovered []string
			for _, s := range strings.Split(strings.TrimSuffix(list, " 行"), "、") {
				n, err := strconv.Atoi(s)
				if err != nil || n < 1 || n > len(rows) {
					t.Fatalf("无效行号 %q", s)
				}
				recovered = append(recovered, rows[n-1])
			}
			want := append([]string{codexCLIUser, hidden}, rows[6:]...)
			if strings.Join(recovered, "\n") != strings.Join(want, "\n") {
				t.Fatalf("用户原话漏收、乱序或混入其他来源：%s", line)
			}
			if !strings.Contains(got, "\n委派或转话：第 6 行\n") {
				t.Fatal("转话行号丢失或混入界面副本")
			}
			return
		}
	}
	t.Fatal("无法按行号找回窗口外的用户限制")
}

// A21a5c：主会话用 create_thread、send_message_to_thread 转来的消息。字段和层级取自真实子线程记录，正文是测试文字。
func codexRelay(typ, name, input, sender string) string {
	b, _ := json.Marshal(map[string]any{"timestamp": "2026-12-11T11:52:00.000Z", "ordinal": 100, "type": typ,
		"payload":  map[string]any{"type": "function_call_output", "id": "fco_1", "name": name, "namespace": "codex_app", "output": "<codex_delegation> <source_thread_id>main-session</source_thread_id> <input>" + input + "</input> </codex_delegation>", "internal_chat_message_metadata_passthrough": map[string]any{}},
		"metadata": map[string]any{"history_sequence": 7, "sender_user_messages": map[string]any{"receiver_turn_id": "t1", "receiver_message_id": "fco_1", "text": sender}}})
	return string(b)
}

func TestCodexDigestRelayedUserMessages(t *testing.T) {
	first := ">>> SENDER USER MESSAGES START\nuser: 只做库存表，先别管导出\nassistant: 好的，我去开子会话\n>>> SENDER USER MESSAGES END"
	second := ">>> SENDER USER MESSAGES START\nuser: 只做库存表，先别管导出\nassistant: 已开出\nuser: 范围改了：只要盘点页\n第二行也是用户的话\n>>> SENDER USER MESSAGES END"
	f := codexTranscript(t,
		codexRelay("response_item", "create_thread", "主会话写的第一条委托", first),
		codexRelay("event_msg", "send_message_to_thread", "事件里的副本", "user: 事件副本里的话"),
		codexRelay("response_item", "send_message_to_thread", "主会话写的纠正", second))
	got := codexDigest(f, "")
	if c := digestPart(got, "从第一次到现在的经过"); !strings.Contains(c, "委派方：主会话写的第一条委托") || !strings.Contains(c, "委派方：主会话写的纠正") {
		t.Errorf("经过缺主会话的委派：%s", c)
	}
	sec := "## 别的会话转来的用户原话"
	if !strings.Contains(got, sec) || strings.Count(got, "只做库存表，先别管导出") != 1 || !strings.Contains(got, "范围改了：只要盘点页\n第二行也是用户的话") {
		t.Errorf("没收齐转来的用户原话，或没去重：%s", got)
	}
	if strings.Contains(got, "事件副本") || strings.Contains(got, "我去开子会话") || strings.Contains(got, "已开出") {
		t.Errorf("收了 event_msg 副本或助手的话：%s", got)
	}
	if i := strings.Index(got, "## 原生委派来源"); i < strings.Index(got, sec) || !strings.Contains(got[i:], "会话 main-session 发来，转述，不是用户原话：\n主会话写的纠正") || !strings.Contains(got[i:], "主会话写的第一条委托") {
		t.Errorf("主会话转述没进原生委派来源：%s", got)
	}
	// 带来源会话和首次投递时刻（A21b5g2）：去掉 → 红。
	if !strings.Contains(got, "只做库存表，先别管导出（会话 main-session，不晚于 2026-12-11T11:52:00.000Z）") {
		t.Errorf("转来的原话没标来源会话和首次投递时刻：%s", got)
	}
	if !strings.Contains(got, "距用户上一条消息：-1 分钟") {
		t.Errorf("转来的原话不是本线程人打的字，不该算进距用户上一条消息：%s", got)
	}
}

// A20e：sender 里挂在 "user: " 下的平台注入（实测有 Goal 状态变更）不算用户原话。去掉 relayed 里的过滤 → 红。
func TestCodexRelayedSkipsInjection(t *testing.T) {
	sender := "user: 先做 A\nuser: <codex_internal_context source=\"user_goal\">\nUser set goal status: \"paused\".\n</codex_internal_context>\nuser: 再做 B\nassistant: 好"
	var c codexRecord
	json.Unmarshal([]byte(codexRelay("response_item", "send_message_to_thread", "转述", sender)), &c)
	if _, us := c.relayed(); strings.Join(us, "|") != "先做 A|再做 B" {
		t.Errorf("用户原话应只有两句、不含平台注入：%q", us)
	}
}

// A20e：同一段委托群发给几个子会话，开头一字不差时，从分岔处截；不同的开头照常截前 80 字。去掉 taskLabel 的跳过 → 红。
func TestTaskLabel(t *testing.T) {
	head := strings.Repeat("各章都写完后开新会话统一做校对，", 5) // 80 字的共同开头
	a, b := head+"本会话负责第一章。", head+"本会话负责第二章。"
	if got := taskLabel(a, []string{a, b}); !strings.HasPrefix(got, "…") || !strings.Contains(got, "第一章") {
		t.Errorf("群发委托认不出：%q", got)
	}
	if got := taskLabel("做 A", []string{"做 A", "做 B"}); got != "做 A" {
		t.Errorf("不同开头被改：%q", got)
	}
}

// A20e：子会话报错结束，协调会话的 Stop 拦一次并要求告诉用户、查起因、记教训；同一报错不再拦。去掉 childErrorStop → 红。
func TestChildErrorStop(t *testing.T) {
	csHome(t)
	path := csRollout(t, csChild, true, csParent)
	b, _ := json.Marshal([]childRecord{{Session: csChild}})
	os.MkdirAll(filepath.Dir(childrenFile(csParent)), 0o777)
	writeFile(childrenFile(csParent), b)
	if got := childErrorStop(csParent); got != "" {
		t.Fatalf("子会话没报错也拦：%s", got)
	}
	const failed = `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t3","last_agent_message":null,"error":{"message":"tool output private_arg rejected"}}}`
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(failed + "\n" + failed + "\n")
	f.Close()
	got := childErrorStop(csParent)
	if !strings.Contains(got, csChild) || !strings.Contains(got, "其他错误") || !strings.Contains(got, "告诉用户") || !strings.Contains(got, "lessons.md") || !strings.Contains(got, "已经为它开过接手会话的，不再开") {
		t.Errorf("报错结束的子会话没拦：%q", got)
	}
	if again := childErrorStop(csParent); again != "" {
		t.Errorf("同一报错拦了第二次：%s", again)
	}
}

// A20e：协调会话这一轮本来就被别的理由拦（这里是结尾提问要先跑 review），子会话报错也要并进去。
// 只在没别的理由时查，会一直触发不了：协调会话几乎每轮都被停下复核拦。改回只在空理由时查 → 红。
func TestChildErrorStopWithOtherReason(t *testing.T) {
	stop := func(failed bool) string {
		csHome(t)
		trP := csRollout(t, csParent, false, "")
		path := csRollout(t, csChild, true, csParent)
		b, _ := json.Marshal([]childRecord{{Session: csChild}})
		os.MkdirAll(filepath.Dir(childrenFile(csParent)), 0o777)
		writeFile(childrenFile(csParent), b)
		if failed {
			f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
			f.WriteString(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t3","last_agent_message":null,"error":{"message":"tool output private_arg rejected"}}}` + "\n")
			f.Close()
		}
		var out bytes.Buffer
		if err := stopHook("codex", []byte(jsonBody(map[string]string{"session_id": csParent, "transcript_path": trP, "last_assistant_message": "做完了。\n\n要继续吗？"})), "", &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	base := stop(false)
	if !strings.Contains(base, `"block"`) || strings.Contains(base, "子会话报错") {
		t.Fatalf("前提不成立：没别的拦截理由，或子会话没报错也拦：%s", base)
	}
	got := stop(true)
	if !strings.Contains(got, "子会话报错") || !strings.Contains(got, "其他错误") {
		t.Errorf("有别的拦截理由时，子会话报错没并进去：%s", got)
	}
	var b, g map[string]string
	json.Unmarshal([]byte(base), &b)
	json.Unmarshal([]byte(got), &g)
	if first, _, _ := strings.Cut(b["reason"], "。"); first == "" || !strings.HasPrefix(g["reason"], first) {
		t.Errorf("原有拦截理由丢了：%s", got)
	}
}

func TestChildErrorEpisodes(t *testing.T) {
	csHome(t)
	path := csRollout(t, csChild, true, csParent)
	csHook(t, "PostToolUse", csChild, path, t.TempDir())
	appendRows := func(rows ...string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(strings.Join(rows, "\n") + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	const failed = `{"type":"event_msg","payload":{"type":"task_complete","error":{"message":"400 private_arg request_id=abc"}}}`
	const success = `{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"OK"}}`
	appendRows(failed)
	if got := childErrorStop(csParent); !strings.Contains(got, "HTTP 400") || strings.Contains(got, "private_") {
		t.Errorf("报错只给类别：%s", got)
	}
	if got := childrenText(csParent); strings.Contains(got, "private_") {
		t.Errorf("反馈含报错原文：%s", got)
	}
	if got := childErrorStop(csParent); got != "" {
		t.Errorf("同一次报错又拦：%s", got)
	}
	appendRows(success)
	if got := childErrorStop(csParent); got != "" {
		t.Errorf("成功后仍拦：%s", got)
	}
	appendRows(strings.Replace(failed, `"task_complete"`, `"task_complete","turn_id":"t8"`, 1))
	if got := childErrorStop(csParent); !strings.Contains(got, "HTTP 400") {
		t.Errorf("恢复后复发没拦：%s", got)
	}
	appendRows(success, strings.Replace(failed, `"task_complete"`, `"task_complete","turn_id":"t9"`, 1))
	if got := childErrorStop(csParent); !strings.Contains(got, "HTTP 400") {
		t.Errorf("两次 Stop 间恢复又复发漏拦：%s", got)
	}
	appendRows(strings.Replace(failed, "400", "500", 1))
	if got := childErrorStop(csParent); !strings.Contains(got, "500") {
		t.Errorf("另一类错误被吞：%s", got)
	}
}

// A21a5b1：平台包在原话前的会话引用不进摘要。没有引用时原样返回，用户自己写的同名标题不截。
func TestMyRequest(t *testing.T) {
	for in, want := range map[string]string{
		"\n## Referenced chats with Codex:\nThese are live references.\n[{\"hostId\":\"local\"}]\n## My request:\n接着修\n": "接着修",
		"先看\n## My request:\n接着修": "先看\n## My request:\n接着修",
		" 接着修 ": "接着修",
	} {
		if got := myRequest(in); got != want {
			t.Errorf("%q → %q，应为 %q", in, got, want)
		}
	}
}
