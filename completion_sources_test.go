package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 只用原生结构构造无关业务输入，不引用行为评测材料。
func completionInput(tool, message string) string {
	var value any = map[string]any{"type": "user", "message": map[string]string{"content": message}}
	if tool == "codex" {
		value = map[string]any{"type": "response_item", "payload": map[string]any{
			"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": message}},
			"internal_chat_message_metadata_passthrough": map[string]any{"content_item_metadata": []any{map[string]any{"provenance": map[string]string{"type": "user"}}}},
		}}
	}
	b, _ := json.Marshal(value)
	return string(b)
}

func TestCompletionOrdinaryChildRejectsUnknownIdentity(t *testing.T) {
	isolateReview(t)
	tr := codexRoleTranscript(t, "implement_export")
	for _, tc := range []struct{ tr, child, parent string }{
		{"", codexChildID, codexParentID}, {tr, codexParentID, codexParentID}, {tr, codexChildID, codexChildID},
	} {
		if got, err := codexChildRoleAt(tc.tr, tc.child, tc.parent, t.TempDir()); err == nil || got != "" {
			t.Fatalf("缺少原生身份仍送入入口：%q %v", got, err)
		}
	}
}

func TestCompletionReviewAllInputSources(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		t.Run(tool, func(t *testing.T) {
			home := isolateReview(t)
			original := "原要求：导出原始顺序。\n" + strings.Repeat("完整约束。", 180) + "\n末尾约束：保留空值。"
			rows := []string{completionInput(tool, original)}
			old := `{"type":"response_item","payload":{"type":"function_call","name":"export","arguments":"EARLIER_TOOL"}}`
			if tool == "claude" {
				old = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"EARLIER_TOOL"}}]}}`
			}
			rows = append(rows, old)
			for i := 0; i < 7; i++ {
				rows = append(rows, completionInput(tool, "同一委托的补充信息"))
			}
			rows = append(rows, old)
			tr := filepath.Join(home, "native.jsonl")
			os.WriteFile(tr, []byte(strings.Join(rows, "\n")+"\n"), 0o600)
			if err := review([]string{"--claim", "done", "--tool", tool, "--session", "complete-sources", "--transcript", tr}, home, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			base := filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "complete-sources.review")
			sources := readFile(t, base+".sources.md")
			for _, want := range []string{original, "输入源行：第 1 行", "后续原生记录：第 2–2 行", "后续原生记录：第 10–10 行", "快照末行：第 10 行"} {
				if !strings.Contains(sources, want) {
					t.Errorf("完整索引缺 %q", want)
				}
			}
			if strings.Count(sources, "同一委托的补充信息") != 7 || strings.Contains(sources, "EARLIER_TOOL") {
				t.Fatal("索引裁了重复输入或复制了全会话工具")
			}
			main := readFile(t, base+".md")
			if !strings.Contains(main, base+".sources.md") || !strings.Contains(main, base+".records.md") || !strings.Contains(main, "快照末行：第 10 行") {
				t.Fatal("主材料没指出完整来源或错误描述覆盖范围")
			}
			if strings.Count(main, "EARLIER_TOOL") != 1 {
				t.Fatal("最近详情混入此前工具")
			}
			// 日志追加不会悄悄成为本次材料已核对范围。
			f, _ := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o600)
			f.WriteString(completionInput(tool, "SNAPSHOT_AFTER_APPEND") + "\n")
			f.Close()
			if strings.Contains(readFile(t, base+".sources.md"), "SNAPSHOT_AFTER_APPEND") {
				t.Fatal("追加日志改变了本次索引")
			}
		})
	}
}

func TestSourcesLocateProposalBeforeApproval(t *testing.T) {
	tr := codexTranscript(t, completionInput("codex", "分析问题"),
		`{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"问题甲和乙"}]}}`,
		completionInput("codex", "同意，请修复"),
		`{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"只做甲"}]}}`)
	_, index, err := reviewEvidence("codex", tr)
	if err != nil || !strings.Contains(index, "输入源行：第 3 行\n此前助手答复：第 2 行") || strings.Contains(index, "问题甲和乙") {
		t.Fatalf("承接来源错误或混入助手原文：%s %v", index, err)
	}
}

func TestCompletionSourcesDelegationIsNotHuman(t *testing.T) {
	home := isolateReview(t)
	tr := filepath.Join(home, "delegated.jsonl")
	os.WriteFile(tr, []byte(codexNativeDelegation+"\n"+completionInput("codex", "人类补充。")+"\n"), 0o600)
	if err := review([]string{"--claim", "done", "--tool", "codex", "--session", "source-provenance", "--transcript", tr}, home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	s := readFile(t, filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "source-provenance.review.sources.md"))
	if !strings.Contains(s, "父代理委派来源") || !strings.Contains(s, "人类原话") || strings.Contains(s, "PRIVATE_ENCRYPTED_BYTES") || !strings.Contains(s, "正文加密不可读") {
		t.Fatal("来源混淆或泄漏密文")
	}
}

func TestCompletionReviewVisibleDecision(t *testing.T) {
	for _, tool := range []string{"codex", "claude"} {
		t.Run(tool, func(t *testing.T) {
			home := isolateReview(t)
			decision := "这里需要检查真实交付：" + strings.Repeat("可见原文。", 200) + "末尾决定。"
			visible := func(s string) string {
				value := map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]string{{"type": "thinking", "thinking": "PRIVATE_THOUGHT"}, {"type": "text", "text": s}}}}
				if tool == "codex" {
					value = map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": s}}}}
				}
				b, _ := json.Marshal(value)
				return string(b)
			}
			tr := filepath.Join(home, "visible.jsonl")
			os.WriteFile(tr, []byte(strings.Join([]string{completionInput(tool, "原委托。"), visible("OLD_DECISION"), completionInput(tool, "补充。"), visible(decision)}, "\n")+"\n"), 0o600)
			if err := review([]string{"--claim", "done", "--tool", tool, "--session", "visible-decision", "--transcript", tr}, home, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			s := readFile(t, filepath.Join(os.Getenv("AGENT_HUB_HOME"), "sessions", "visible-decision.review.md"))
			if !strings.Contains(s, decision) || !strings.Contains(s, "第 4 行") || strings.Contains(s, "OLD_DECISION") || strings.Contains(s, "PRIVATE_THOUGHT") {
				t.Fatal("最近输入后的完整可见决定或源行丢失，或混入旧决定与私有思考")
			}
		})
	}
}
