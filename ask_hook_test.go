package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// 不注册，判得再对也不运行。
func TestAskHookRegistered(t *testing.T) {
	var cfg struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct {
				Command string
				Args    []string
			}
		}
	}
	for _, c := range []struct {
		path, call string
		tools      []string
	}{
		{"hooks/hooks.json", "hook ask", []string{"AskUserQuestion", "Write", "Bash", "Edit", "NotebookEdit", "Agent"}},
		{"codex", "hook codex PreToolUse", []string{"request_user_input", "request_user_input_async", "apply_patch"}},
	} {
		if err := json.Unmarshal([]byte(hookConfig(t, c.path)), &cfg); err != nil {
			t.Fatal(err)
		}
		for _, tool := range c.tools {
			found := false
			for _, e := range cfg.Hooks["PreToolUse"] {
				for _, h := range e.Hooks {
					if regexp.MustCompile("^(" + e.Matcher + ")$").MatchString(tool) && strings.Contains(h.Command+" "+strings.Join(h.Args, " "), c.call) {
						found = true
					}
				}
			}
			if !found {
				t.Errorf("%s 没把 %s 接到 %s", c.path, tool, c.call)
			}
		}
	}
}

// 该拦：选项带推荐标记的提问框，一次四题和一次一题各一份；不该拦：只问用户事实。
func TestAskHookDeniesRecommendedOptions(t *testing.T) {
	pre := func(tool, input string) string {
		return `{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"` + tool + `","tool_input":` + input + `,"tool_use_id":"t"}`
	}
	fact := `{"questions":[{"question":"这个项目的代码在哪个目录？","header":"代码目录","multiSelect":false,"options":[{"label":"repo/","description":"仓库根下的 repo 目录"},{"label":"src/","description":"仓库根下的 src 目录"}]}]}`
	for _, tc := range []struct {
		name, in string
		deny     bool
	}{
		{"claude_four_questions", pre("AskUserQuestion", strings.TrimSpace(readFile(t, "testdata/ask-recommended-1.json"))), true},
		{"claude_one_question", pre("AskUserQuestion", strings.TrimSpace(readFile(t, "testdata/ask-recommended-2.json"))), true},
		{"claude_fact", pre("AskUserQuestion", fact), false},
		{"claude_english", pre("AskUserQuestion", strings.Replace(fact, `"label":"repo/"`, `"label":"repo/ (RECOMMENDED)"`, 1)), true},
		// 否定不是推荐标记。
		{"claude_not_recommended", pre("AskUserQuestion", strings.Replace(fact, `"label":"src/"`, `"label":"src/（不推荐）"`, 1)), false},
		{"claude_english_not", pre("AskUserQuestion", strings.Replace(fact, `"description":"仓库根下的 src 目录"`, `"description":"Not recommended: legacy"`, 1)), false},
		{"claude_mixed", pre("AskUserQuestion", strings.Replace(strings.Replace(fact, `"label":"src/"`, `"label":"src/（不推荐）"`, 1), `"label":"repo/"`, `"label":"repo/（推荐）"`, 1)), true},
		// Codex 桌面 request_user_input_async 的选项是字符串（格式照真实记录）。
		{"codex_desktop", pre("request_user_input_async", `{"questions":[{"title":"盘点表留多久？","options":["留一年，便于对账（推荐）","只留本月"]}]}`), true},
		{"codex_desktop_fact", pre("request_user_input_async", `{"questions":[{"title":"签好字后回复。","options":["签好了"]}]}`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := askHook(strings.NewReader(tc.in), &out); err != nil {
				t.Fatal(err)
			}
			if tc.deny {
				if !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), askDenyReason) || !strings.Contains(out.String(), `"hookEventName":"PreToolUse"`) {
					t.Fatalf("带推荐标记的提问没拦：%s", out.String())
				}
			} else if out.Len() != 0 {
				t.Fatalf("没有推荐标记也有输出：%s", out.String())
			}
			// Codex 入口把 PreToolUse 转给同一判断。
			if strings.Contains(tc.in, "request_user_input") {
				out.Reset()
				if err := codexHook("PreToolUse", strings.NewReader(tc.in), t.TempDir(), &out); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(out.String(), `"permissionDecision":"deny"`) != tc.deny {
					t.Fatalf("Codex 入口判错：%s", out.String())
				}
			}
		})
	}
}
