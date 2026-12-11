package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const codexRoleUsage = `Codex 的 agent-hub 技能由插件提供：使用 agent-hub:setup 审计全局规则，使用 agent-hub:import 接入已开工项目。
工作角色用 spawn_agent 派独立子代理。挂载、检查、梳理、审核分别用 task_name：agent_hub_mounter、agent_hub_checker、agent_hub_curator、agent_hub_reviewer。中途、停下复核用本次提醒或 review 生成的独立 task_name，fork_turns 为 none，每次新建。SubagentStart 会直接送达同源角色原文；中途、停下复核另附父材料的文件路径。普通任务名不绑定角色。没有子代理工具时，报告该角色未执行。

`

const codexGoalUsage = `[agent-hub 原生 Goal] 仅实际执行节点的会话接入。用户或系统/开发者指令已明确要求原生 Goal 时，先按本次委托确定节点，读其输入的目的和完成标准，再调用 get_goal。已有属于本次委托的 unfinished Goal 就沿用，相关子步骤不替换它；其他委托的 unfinished Goal 不覆盖。没有 Goal 或旧 Goal 已 complete 时，调用 create_goal，objective 写当前完整授权委托要得到的结果及节点路径；不得缩小原委托。不要从全项目进行中节点批量创建 Goal。没有明确要求时不擅自创建。仅在用户明确指定时设置 token_budget。
Goal 维持执行，不证明完成。核心结果已按原条件达到并经独立 checker 核验后，才用 update_goal 标 complete；不能用核验 bug 存在、测试通过或节点状态替代结果。先报告已有子结果，继续未完成核心工作。真实阻塞仍须遵守原生连续三回合且不能自行推进的规则。用户主动暂停遵守原生规则。没有这些工具的会话保持现有工作方式，不声称 Goal 已开启。本程序不代调 Goal 工具。

`

const codexGoalStart = "本 Codex 开发者指令明确要求：实际执行用户已授权的节点任务时，按下列步骤接入原生 Goal；启动或恢复时检查已有 Goal。普通问答、未确定节点及专职检查或挂载任务不创建。\n" + codexGoalUsage

func codexCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Codex 的 agent-hub 命令入口是完整路径 `%s`。在入口后追加子命令，不依赖 PATH。", shellCall(exe)), nil
}

// Codex 有独立事件和原生回合状态。不要按 session_id 是否存在猜平台。
func codexHook(event string, in io.Reader, cwd string, out io.Writer) error {
	// Goal 终态门已删（A19c 第 13 条）。PreToolUse 接提问工具和 apply_patch（A21b20），按 tool_name 分派；旧版配置送来的 Goal 工具没有选项，放行。
	if event == "PreToolUse" {
		return askHook(in, out)
	}
	raw, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	if event == "Stop" {
		return stopHook("codex", raw, cwd, out)
	}
	var input struct {
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Transcript string `json:"transcript_path"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return fmt.Errorf("Codex 钩子输入：%w", err)
	}
	if input.AgentID != "" && (event == "UserPromptSubmit" || event == "PostToolUse") {
		return nil
	}
	var identity codexIdentity
	if event == "SubagentStart" || input.AgentID != "" {
		identity, err = codexChildIdentity(input.Transcript, input.AgentID, input.SessionID)
		if err != nil {
			codexHookError(event, input.SessionID, input.AgentID, input.Transcript, err)
			return err
		}
	}
	currentID := input.SessionID
	if identity.ID != "" {
		currentID = identity.ID
	}
	context := func(text string) error {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": text}})
	}
	root, dir, rootErr := hookRootWithParent(bytes.NewReader(raw), cwd, identity.ParentThreadID, event == "SessionStart" || event == "SubagentStart" || event == "UserPromptSubmit")
	if rootErr != nil && !errors.Is(rootErr, errNoProject) {
		return rootErr
	}
	switch event {
	case "SessionStart", "SubagentStart":
		var text strings.Builder
		if event == "SessionStart" {
			if role, _ := codexRole(identity.AgentPath); role == "" {
				if identity.ID == "" {
					text.WriteString(reviewReminder("codex", currentID, input.Transcript))
				}
				text.WriteString(codexGoalStart)
			}
		}
		if event == "SubagentStart" {
			role, err := codexChildRole(identity, input.Transcript)
			if err != nil {
				codexHookError(event, input.SessionID, input.AgentID, input.Transcript, err)
				return err
			}
			text.WriteString(role)
		}
		text.WriteString(codexRoleUsage)
		if rootErr != nil {
			// 未关联时只给当前状态和明确选择入口。
			if err := unassociated(raw, &text, true); err != nil {
				return err
			}
		} else {
			if event == "SessionStart" && identity.ID == "" {
				nodeList(root, currentID) // 注入带着树：节点清单的"新变化"从这里起算（A20b2a）
			}
			if err := inject(root, root != dir, false, &text); err != nil {
				return err
			}
		}
		if !setupAudited("codex") {
			fmt.Fprintln(&text, setupAsk)
		}
		return context(text.String())
	case "UserPromptSubmit":
		if input.AgentID != "" {
			return nil
		}
		var text strings.Builder
		if err := promptSubmitFor(bytes.NewReader(raw), cwd, &text, false); err != nil {
			return err
		}
		return context(text.String())
	case "PostToolUse":
		if rootErr != nil {
			return nil
		}
		names, err := listNodes(root)
		if err != nil {
			return err
		}
		for _, name := range names {
			m, _ := readMeta(filepath.Join(nodesDir(root), name, "README.md"))
			if m["status"] == "进行中" {
				s := codexReflection(input.SessionID, input.Transcript)
				if s != "" { // 只调工具不发消息时，别的会话的新节点也随反思送到（A20b2a）
					list, _, err := nodeList(root, input.SessionID)
					if err != nil {
						return err
					}
					s += list
				}
				return context(s)
			}
		}
		return nil
	default:
		return fmt.Errorf("不支持的 Codex 钩子事件：%s", event)
	}
}

// 只保存失败调用的白名单字段；记录失败不能替换原钩子错误。
func codexHookError(event, sessionID, agentID, transcript string, cause error) {
	name := "invalid-agent"
	if sessRE.MatchString(agentID) {
		name = agentID
	}
	dir := filepath.Join(hubHome(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	data, _ := json.Marshal(map[string]string{
		"event": event, "status": "failed", "session_id": sessionID,
		"agent_id": agentID, "transcript_path": transcript, "error": cause.Error(),
	})
	_ = writeFile(filepath.Join(dir, name+".hook-error.json"), data)
}

func codexReflection(sid, transcript string) string {
	if !reflectDue(sid) {
		return ""
	}
	summary := codexDigest(transcript)
	if summary == "" {
		return fmt.Sprintf("[agent-hub 定期反思] 已过 %d 分钟，但会话记录不可读。先按项目目标复查本轮工作，并报告缺少摘要。\n", reflectMins)
	}
	file := filepath.Join(hubHome(), "sessions", sid+".digest.md")
	if err := os.WriteFile(file, []byte(summary), 0o666); err != nil {
		return fmt.Sprintf("[agent-hub 定期反思] 已过 %d 分钟，但摘要写入失败：%v。先按项目目标复查本轮工作。\n", reflectMins, err)
	}
	dispatch := "用 spawn_agent 新建 task_name 为 " + codexCheckName("agent_hub_checker_mid") + "、fork_turns 为 none 的独立子代理做中途复查，不用 followup_task 复用旧核查"
	return fmt.Sprintf(reflectText, reflectMins, dispatch, codexCheckerPrompt("中途复查", file))
}
