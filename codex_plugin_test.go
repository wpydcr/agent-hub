package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// 规则审计读当前 CODEX_HOME 的 AGENTS.md，去掉旧版写进去的接入段；默认目录的同名文件不影响。
func TestSetupContentUsesActiveCodexHome(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	t.Setenv("AGENT_HUB_HOME", filepath.Join(home, "hub"))
	active := filepath.Join(t.TempDir(), "单独的Codex配置")
	t.Setenv("CODEX_HOME", active)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o777)
	os.WriteFile(filepath.Join(home, ".codex", "AGENTS.md"), []byte("默认配置的规则"), 0o666)
	os.MkdirAll(active, 0o777)
	os.WriteFile(filepath.Join(active, "AGENTS.md"), []byte("# 用户规则\n保留原文。\n\n"+codexHead+"\n旧安装路径\n"), 0o666)
	content, err := setupContent("codex")
	if err != nil || string(content) != "# 用户规则\n保留原文。" {
		t.Fatalf("审计没有使用同一个当前配置：%q %v", content, err)
	}
	if globalPaths()[0] != filepath.Join(home, ".claude", "CLAUDE.md") {
		t.Fatal("Codex配置影响了Claude路径")
	}
}

func TestCodexPluginCommand(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "AGENT_HUB_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
	}
	var manifest struct {
		Name   string
		Skills string
		Hooks  string
	}
	if err := json.Unmarshal([]byte(readFile(t, ".codex-plugin/plugin.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "agent-hub" || manifest.Skills != "./skills/" || manifest.Hooks != "./hooks/codex.json" {
		t.Fatalf("manifest: %+v", manifest)
	}
	var cfg struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command                string
				CommandWindows         string
				AdditionalContextLimit int
			}
		}
	}
	if err := json.Unmarshal([]byte(readFile(t, "hooks/codex.json")), &cfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "中文 空格'路径")
	os.MkdirAll(filepath.Join(dir, "bin"), 0o777)
	t.Setenv("PLUGIN_ROOT", dir)
	source := filepath.Join(home, "helper.go")
	os.WriteFile(source, []byte(`package main
import("encoding/json";"io";"os")
func main(){b,_:=io.ReadAll(os.Stdin);json.NewEncoder(os.Stdout).Encode(map[string]any{"args":os.Args[1:],"input":string(b)})}
`), 0o666)
	build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", filepath.Join(dir, "bin", "agent-hub.exe"), source)
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("编译：%v\n%s", err, b)
	}
	// 带上真实的分派脚本：Git Bash 按 "$PLUGIN_ROOT/bin/agent-hub" 先找到它，它要转给 agent-hub.exe。
	os.WriteFile(filepath.Join(dir, "bin", "agent-hub"), []byte(readFile(t, "bin/agent-hub")), 0o777)
	if len(cfg.Hooks) != 6 {
		t.Fatalf("事件数 %d", len(cfg.Hooks))
	}
	for _, event := range []string{"SessionStart", "SubagentStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		groups := cfg.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("%s 必须单次注册", event)
		}
		handler := groups[0].Hooks[0]
		// JSON 写不了注释，codex.json 的数在这里标：
		// additionalContextLimit 是 additionalContext 外存到磁盘的阈值，单位约为 token；不写时 2500，0 关闭外存
		// （本机 Codex 0.172 app-server generate-json-schema 的字段说明，work\codex-audit-schema\v2\ConfigRequirementsReadResponse.json:680）。
		// 本项目 Codex 启动注入 12-08 量得约 6200 字，按 A20c2 在本项目量的"10000 token 约 18000 字"折算约 3400 token，
		// 超过 2500 会被外存，所以要设得更高；10000 本身自定，无出处（A22g 盘点-A A090、A092）。
		// 各事件 timeout 10 秒：自定，无出处，钩子实际耗时没量过（A22g 盘点-A A089、A091、A093～A095）。
		if (event == "SessionStart" || event == "SubagentStart") && handler.AdditionalContextLimit <= 2500 {
			t.Fatalf("%s 启动内容外存阈值 %d 不高于 Codex 默认 2500，注入会被外存", event, handler.AdditionalContextLimit)
		}
		// Codex 在 Windows 用 commandWindows（宿主 PowerShell），其他系统用 command（$SHELL -lc）。
		// 本机有 Git Bash 的 sh 时，也用它跑 command：经分派脚本转到 bin/agent-hub.exe，验 sh 的引号、路径展开和脚本的 Git Bash 分支。
		runs := [][]string{{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", handler.CommandWindows}}
		if sh, err := exec.LookPath("sh"); err == nil {
			runs = append(runs, []string{sh, "-c", handler.Command})
		}
		for _, run := range runs {
			cmd := exec.Command(run[0], run[1:]...)
			cmd.Stdin = strings.NewReader(`{"prompt":"中文输入"}`)
			b, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("命令 %s %s: %v\n%s", event, run[0], err, b)
			}
			var got struct {
				Args  []string
				Input string
			}
			if err = json.Unmarshal(b, &got); err != nil {
				t.Fatalf("输出：%s", b)
			}
			if !reflect.DeepEqual(got.Args, []string{"hook", "codex", event}) || got.Input != `{"prompt":"中文输入"}` {
				t.Fatalf("参数/stdin 变化（%s）：%s", run[0], b)
			}
		}
	}
}
