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

func setupAudited(tool string) bool {
	b, err := setupContent(tool)
	preset, presetErr := setupPreset()
	s := readSetupState()[tool]
	return err == nil && presetErr == nil && s.Content == hashOf(b) && s.Preset == hashOf(preset)
}

// 会话开始末尾加的一行：已审计不加；从没审计过要求先审计；审计过、指纹变了只提示用户（A22b2）。
// 压缩上下文也触发会话开始：那时早过了第一次答复，再提示一次，会话就在进展中间插一句不相干的话。
func setupLine(tool string, raw []byte) string {
	if setupAudited(tool) {
		return ""
	}
	if _, ok := readSetupState()[tool]; ok {
		var h struct{ Source string }
		if json.Unmarshal(raw, &h); h.Source == "compact" {
			return ""
		}
		return setupNotice + "\n"
	}
	return setupAsk + "\n"
}

// 只在 setup 工作流程完成审计后记录。拒绝新增规则也可以完成审计。
func setupState(tool string, out io.Writer) error {
	if tool != "" {
		if tool != "claude" && tool != "codex" {
			return errors.New("审计工具必须是 claude 或 codex")
		}
		content, err := setupContent(tool)
		if err != nil {
			return err
		}
		preset, err := setupPreset()
		if err != nil {
			return fmt.Errorf("读取审计预设：%w", err)
		}
		state := readSetupState()
		if state == nil {
			state = map[string]setupStamp{}
		}
		state[tool] = setupStamp{hashOf(content), hashOf(preset)}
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
