package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 与技能读同一份发行预设。文字更新不要求重编 exe。
var setupPreset = func() ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(exe)), "rules", "通用规则.md"))
}

type setupStamp struct {
	Content string `json:"content"`
	Preset  string `json:"preset"`
}

func readSetupState() map[string]setupStamp {
	b, _ := os.ReadFile(filepath.Join(hubHome(), "setup.json"))
	var state map[string]setupStamp
	if json.Unmarshal(b, &state) != nil {
		return nil
	}
	return state
}

func setupContent(tool string) ([]byte, error) {
	i := 0
	if tool == "codex" {
		i = 1
	}
	b, err := os.ReadFile(globalPaths()[i])
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	text := string(b)
	if tool == "codex" {
		if start, end := codexSection(text); start >= 0 {
			text = text[:start] + text[end:]
		}
	}
	return []byte(strings.TrimSpace(text)), nil
}

func currentSetup(tool string) (setupStamp, error) {
	content, err := setupContent(tool)
	if err != nil {
		return setupStamp{}, err
	}
	preset, err := setupPreset()
	if err != nil {
		return setupStamp{}, fmt.Errorf("读取审计预设：%w", err)
	}
	return setupStamp{hashOf(content), hashOf(preset)}, nil
}

func setupAudited(tool string) bool {
	current, err := currentSetup(tool)
	return err == nil && current == readSetupState()[tool]
}

// 首次审计仍按原流程。已审计后只提示变化，不自动开审（A22b2）。
func setupLine(tool string, raw []byte) string {
	audited, ok := readSetupState()[tool]
	if !ok {
		return setupAsk + "\n"
	}
	var h struct {
		Source    string
		SessionID string `json:"session_id"`
	}
	json.Unmarshal(raw, &h)
	current, err := currentSetup(tool)
	valid := sessRE.MatchString(h.SessionID)
	p := filepath.Join(hubHome(), "sessions", h.SessionID+"."+tool+".setup")
	if err == nil && current == audited {
		if valid {
			os.Remove(p)
		}
		return ""
	}
	// 压缩不打断任务，也不把尚未提示的变化记成已提示。
	if h.Source == "compact" {
		return ""
	}
	if valid && err == nil {
		// 仅在同一会话恢复时去重。只记指纹，不改审计记录。读写失败仍提示。
		key := hashOf([]byte(audited.Content + audited.Preset + current.Content + current.Preset))
		if last, _ := os.ReadFile(p); h.Source == "resume" && string(last) == key {
			return ""
		}
		if os.MkdirAll(filepath.Dir(p), 0o777) == nil {
			writeFile(p, []byte(key))
		}
	}
	return setupNotice + "\n"
}

// 只在 setup 工作流程完成审计后记录。拒绝新增规则也可以完成审计。
func setupState(tool string, out io.Writer) error {
	if tool != "" {
		if tool != "claude" && tool != "codex" {
			return errors.New("审计工具必须是 claude 或 codex")
		}
		current, err := currentSetup(tool)
		if err != nil {
			return err
		}
		state := readSetupState()
		if state == nil {
			state = map[string]setupStamp{}
		}
		state[tool] = current
		b, err := json.MarshalIndent(state, "", "  ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(hubHome(), 0o777); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(hubHome(), "setup.json"), append(b, '\n')); err != nil {
			return err
		}
	}
	for i, tool := range []string{"claude", "codex"} {
		status := "需审计"
		if setupAudited(tool) {
			status = "已审计"
		} else if _, err := os.Stat(globalPaths()[i]); errors.Is(err, os.ErrNotExist) {
			status = "未配置全局规则，使用此工具时需审计"
		}
		fmt.Fprintf(out, "%s：%s（%s）\n", tool, status, globalPaths()[i])
	}
	return nil
}
