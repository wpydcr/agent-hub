package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type codexIdentity struct {
	ID, RootSessionID, ParentThreadID, AgentPath string
}

// 原文始终来自运行中 exe 所在仓库；不依赖复制到用户目录的角色文件。
func codexChildRole(identity codexIdentity, transcript string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位 Codex 角色原文：%w", err)
	}
	return codexChildRoleText(identity, transcript, filepath.Dir(filepath.Dir(exe)))
}

// 共享根用于核对归属；直接父用于继承项目和读取父材料。
func codexChildIdentity(transcript, agentID, sessionID string) (codexIdentity, error) {
	var identity codexIdentity
	if transcript == "" {
		return identity, fmt.Errorf("Codex 子代理缺少原生会话路径；不能生成角色或自身复核入口")
	}
	f, err := os.Open(transcript)
	if err != nil {
		return identity, fmt.Errorf("读取 Codex 子代理会话：%w", err)
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadBytes('\n')
	var meta struct {
		Type    string
		Payload struct {
			ID        string
			SessionID string `json:"session_id"`
			ParentID  string `json:"parent_thread_id"`
			Source    json.RawMessage
		}
	}
	if err := json.Unmarshal(line, &meta); err != nil {
		return identity, fmt.Errorf("读取 Codex 子代理首条元数据：%w", err)
	}
	var source struct {
		Subagent struct {
			Spawn struct {
				Path string `json:"agent_path"`
			} `json:"thread_spawn"`
		}
	}
	if meta.Type != "session_meta" || json.Unmarshal(meta.Payload.Source, &source) != nil {
		return identity, fmt.Errorf("Codex 子代理缺少原生 session_meta 或 subagent 来源")
	}
	if !sessRE.MatchString(agentID) || meta.Payload.ID != agentID {
		return identity, fmt.Errorf("Codex 子代理 ID 不匹配：元数据 %q，钩子输入 %q", meta.Payload.ID, agentID)
	}
	if !sessRE.MatchString(sessionID) || meta.Payload.SessionID != sessionID {
		return identity, fmt.Errorf("Codex 共享根会话 ID 不匹配：元数据 %q，钩子输入 %q", meta.Payload.SessionID, sessionID)
	}
	if !sessRE.MatchString(meta.Payload.ParentID) || meta.Payload.ParentID == meta.Payload.ID {
		return identity, fmt.Errorf("Codex 直接父线程 ID 缺失、无效或自指：%q", meta.Payload.ParentID)
	}
	if source.Subagent.Spawn.Path == "" {
		return identity, fmt.Errorf("Codex 子代理缺少原生 agent_path；不能判断是否专职角色")
	}
	return codexIdentity{ID: meta.Payload.ID, RootSessionID: meta.Payload.SessionID, ParentThreadID: meta.Payload.ParentID, AgentPath: source.Subagent.Spawn.Path}, nil
}

// 核查实例使用独立原生路径；不复用上一次核查的上下文或角色版本。
func codexCheckName(base string) string {
	return base + "__" + strings.ToLower(rand.Text())
}

// 名字以角色名开头就认，后接什么都行（A21a11）：Codex 同一路径只能派一次，执行会话会自己改名。另一台电脑派出
// agent_hub_mounter__health_probe、agent_hub_checker_float_output_actual 等，原规则只认正名和 26 位随机后缀的核查名，
// 它们被当成普通子代理，拿到执行用法，mounter 改了节点摘要。中途、停下核查前缀更长，排在 checker 前面先比。
// 独立实例仍由 codexCheckName 每次生成新后缀；SubagentStart 只在新派时触发，认名不影响是否复用。
// ponytail: 前缀匹配，agent_hub_checker_stopgap 这类名字会认成停下复核；出现再按词界切。
var codexRoles = []struct{ prefix, role, mode string }{
	{"agent_hub_checker_mid", "checker", "中途复查"},
	{"agent_hub_checker_stop", "checker", "停下复核"},
	{"agent_hub_mounter", "mounter", ""},
	{"agent_hub_checker", "checker", ""},
	{"agent_hub_curator", "curator", ""},
	{"agent_hub_reviewer", "reviewer", ""},
}

func codexRole(agentPath string) (role, mode string) {
	name := path.Base(agentPath)
	for _, r := range codexRoles {
		if strings.HasPrefix(name, r.prefix) {
			return r.role, r.mode
		}
	}
	return "", ""
}

func codexChildRoleText(identity codexIdentity, transcript, repo string) (string, error) {
	role, mode := codexRole(identity.AgentPath)
	if role == "" {
		return "只做分派的一步。按节点路径读 README.md 的“## 输入”，对照用户原话和最新纠正。核对现场后再用旧结论。节点输入与原话冲突或前提已错时，停止沿用，报给协调者重派。按委托用 set <编号> --summary 记录进度，回报证据和未完成项。协调者负责分派、Goal 和结项。\n", nil
	}
	b, err := os.ReadFile(filepath.Join(repo, "agents", role+".md"))
	if err != nil {
		return "", fmt.Errorf("读取 Codex 角色 %s 原文：%w", role, err)
	}
	if mode != "" {
		suffix := ".digest.md"
		if mode == "停下复核" {
			suffix = ".review.md"
		}
		material := filepath.Join(hubHome(), "sessions", identity.ParentThreadID+suffix)
		d, err := os.ReadFile(material)
		if err != nil {
			return "", fmt.Errorf("读取 Codex 角色摘要：%w", err)
		}
		if mode == "停下复核" && !strings.HasPrefix(string(d), reviewHead) {
			return "", fmt.Errorf("停下复核没有 review 生成的即时材料；父代理先执行 review，再派 agent_hub_checker_stop。旧中途摘要不能代替本次材料")
		}
		// 只送材料路径：整份材料 0.5～3.7 MB，嵌进来会被宿主截断（A19c 第 22 条）
		return "本次执行" + mode + "，按角色原文的“" + mode + "”一节执行。材料文件：" + material + "\n\n" + string(b), nil
	}
	return string(b), nil
}

// 普通执行者从委托中的路径找节点，不把别的节点摘要或协调者的派活流程带入。
func workerInject(root string, rules bool, out io.Writer) error {
	command, err := codexCommand()
	if err != nil {
		return err
	}
	goal, _ := os.ReadFile(filepath.Join(root, ".agent", "goal.md"))
	fmt.Fprintf(out, "项目根：%s。%s 在项目外先加 -C <项目根>。\n%s\n", root, command, goal)
	if rules {
		b, _ := os.ReadFile(filepath.Join(root, "AGENTS.md"))
		out.Write(b)
	}
	return nil
}
