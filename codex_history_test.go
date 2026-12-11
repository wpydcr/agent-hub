package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 样本来自 work/Codex会话结构-20261204.samples.jsonl；只删去解析不用的字段。
// C:12：CLI 用户原话。C:8：规则注入。D:683：桌面用户纠正。
const codexCLIUser = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"我要在这个项目里新做一件事：给网页加一个按状态筛选节点的下拉框。先别动手改任何文件。按项目规程，告诉我它该挂在哪个节点下；再把节点树上所有进行中和待定的节点按编号全部列出来（编号和状态）。"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}},"timestamp":"2026-12-03T16:17:31.179Z"}`
const codexRules = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for D:\\project"},{"type":"input_text","text":"<environment_context>\n  <cwd>D:\\project"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["agents_md.instructions","environments.environment_context"],"content_item_metadata":[{"provenance":{"type":"agents_md"}},{"provenance":{"type":"harness","hook":false}}]}},"timestamp":"2026-12-03T16:17:31.001Z"}`
const codexCorrection = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"没做完你为什么停下来？？？\n"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}},"timestamp":"2026-12-04T12:03:13.983Z"}`

// Q:388、389、391：异步提问及 UI 副本。Q:408：提问后继续干活。
const codexAsyncQuestion = `{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","internal_chat_message_metadata_passthrough":{}},"timestamp":"2026-12-01T17:04:53.638Z"}`
const codexQuestionUI = `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"call_6fbb976b5261404f940528a411eeb7ad","content":[{"type":"Text","text":"你说的 XYZ 模型有全称、论文题名或链接吗？我目前不能确定这个简称对应哪个模型。"}],"phase":"final_answer","delivery":"async","questions":[{"title":"你说的 XYZ 模型有全称、论文题名或链接吗？我目前不能确定这个简称对应哪个模型。","options":null}]}},"timestamp":"2026-12-01T17:04:53.654Z"}`
const codexQuestionAccepted = `{"type":"response_item","payload":{"type":"function_call_output","output":"{\"accepted\":true}","internal_chat_message_metadata_passthrough":{}},"timestamp":"2026-12-01T17:04:53.791Z"}`
const codexAssistant = `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"我会使用 agent-reach 的 Exa 网页搜索核实这个简称。评阅笔记会先区分“新增物品的处理尚未说明”和“必须从头重训整个模型”，后一个判断目前没有足够依据。","annotations":[],"logprobs":[]}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["unknown"]}},"timestamp":"2026-12-01T17:05:31.359Z"}`

// Q:423：提问框回答。D:86：代理消息。C:41：代码工具调用。
const codexQuestionReply = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<send_user_message_question_reply>\n[{\"questionItemId\":\"[\\\"request_user_input_async\\\",\\\"call_6fbb976b5261404f940528a411eeb7ad\\\",0]\",\"question\":\"你说的 XYZ 模型有全称、论文题名或链接吗？我目前不能确定这个简称对应哪个模型。\",\"answer\":\"[https://example.org/xyz/](https://example.org/xyz/)\"}]\n</send_user_message_question_reply>\n"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}},"timestamp":"2026-12-01T17:05:52.957Z"}`
const codexAgent = `{"type":"response_item","payload":{"type":"agent_message","content":[{"type":"input_text","text":"Message Type: MESSAGE\nTask name: /root\nSender: /root/codex_audit\nPayload:\n"},{"type":"encrypted_content"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"tool","namespace":"collaboration"}},{"provenance":{"type":"tool","namespace":"collaboration"}}]}},"timestamp":"2026-12-04T11:44:25.618Z"}`
const codexCodeTool = `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","internal_chat_message_metadata_passthrough":{}},"timestamp":"2026-12-03T16:18:07.710Z"}`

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

func TestCodexDigestRealMessages(t *testing.T) {
	before := now
	now = func() time.Time { return time.Date(2026, 12, 4, 12, 4, 13, 983000000, time.UTC) }
	t.Cleanup(func() { now = before })
	f := codexTranscript(t, codexRules, codexCLIUser, codexAgent, codexAssistant, codexCorrection, codexCorrection)
	got := codexDigest(f)
	for _, want := range []string{"# 中途复查摘要", "距用户上一条消息：1 分钟", "给网页加一个按状态筛选节点的下拉框", "## 助手最近说的话", "我会使用 agent-reach 的 Exa 网页搜索核实这个简称。"} {
		if !strings.Contains(got, want) {
			t.Errorf("摘要缺少 %q：%s", want, got)
		}
	}
	if strings.Count(got, "没做完你为什么停下来？？？") != 2 {
		t.Errorf("重复强调必须保留：%s", got)
	}
	if strings.Contains(got, "AGENTS.md") || strings.Contains(got, "environment_context") || strings.Contains(got, "Message Type") {
		t.Errorf("摘要误收注入或子代理消息：%s", got)
	}
}

func TestCodexDigestQuestionReply(t *testing.T) {
	f := codexTranscript(t, codexAsyncQuestion, codexQuestionUI, codexQuestionAccepted, codexAssistant, codexQuestionReply)
	got := codexDigest(f)
	if !strings.Contains(got, `"answer":"[https://example.org/xyz/](https://example.org/xyz/)"`) {
		t.Fatalf("摘要丢失提问框回答：%s", got)
	}
	if strings.Count(got, "你说的 XYZ 模型有全称") != 1 {
		t.Fatalf("摘要误收异步提问 UI 副本：%s", got)
	}
}

func TestCodexDigestKeepsRecentMessages(t *testing.T) {
	// 重排真实记录，验证留第 1 条加最近 digestUsers 条用户消息、digestSays 段助手文字（数值自定，不在这里定死）。
	// 第 1 条是本会话最初的请求：Codex 中途复查没有来源索引，只能靠摘要带到（A21b5e）。
	rows := []string{codexCLIUser}
	for range digestUsers + 1 {
		rows = append(rows, codexCorrection)
	}
	for range digestSays + 1 {
		rows = append(rows, codexAssistant)
	}
	got := codexDigest(codexTranscript(t, rows...))
	if !strings.Contains(got, "给网页加一个按状态筛选节点的下拉框") || strings.Count(got, "没做完你为什么停下来？？？") != digestUsers || strings.Count(got, "我会使用 agent-reach") != digestSays {
		t.Fatalf("摘要窗口不正确：%s", got)
	}
}
