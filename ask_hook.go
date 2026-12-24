package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// 提问框的选项带"推荐"，说明代理已有建议；全局规则写"我已有建议的决定，也不问"。
const askDenyReason = "你已有建议。按建议做，做完报告你选了什么、为什么。只在缺只有用户知道的事实、动作超出用户请求或不可逆时才问。"

var notRecommended = strings.NewReplacer("不推荐", "", "not recommended", "")

// Claude AskUserQuestion 与 Codex CLI request_user_input 的选项是 {label, description}；Codex 桌面 request_user_input_async 的选项是字符串。
func askRecommends(input json.RawMessage) bool {
	var in struct {
		Questions []struct{ Options []any }
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	for _, q := range in.Questions {
		for _, o := range q.Options {
			// 字符串和对象都按文本查。否定（不推荐、not recommended）不是推荐标记。
			if s := notRecommended.Replace(strings.ToLower(fmt.Sprint(o))); strings.Contains(s, "推荐") || strings.Contains(s, "recommended") {
				return true
			}
		}
	}
	return false
}

// 两平台的 PreToolUse 按 tool_name 分派：新建文件（Write、Bash、apply_patch）见 create_hook.go；提问工具有推荐标记就拒绝。动手前先对会话目标，见 session_goal.go。不拒绝时不输出、放行。
func askHook(in io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	var input struct {
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	tool := "claude"
	if input.ToolName == "apply_patch" {
		tool = "codex"
	}
	reason := goalCheck(tool, raw)
	switch {
	case reason != "":
	case input.ToolName == "Write", input.ToolName == "Bash":
		reason = createCheck("claude", raw)
	case input.ToolName == "apply_patch":
		reason = createCheck("codex", raw)
	case askRecommends(input.ToolInput):
		reason = askDenyReason
	}
	if reason == "" {
		return nil
	}
	return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}})
}
