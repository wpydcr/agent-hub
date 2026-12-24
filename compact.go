package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 会话在约 40 万 token 自动压缩：会话开始时把本端设置里的压缩点写成 compactAt，叫会话告诉用户。
// 每份设置只写成一次，留一个空标记；以后用户改成别的数或删掉，都不再动。
const (
	compactAt     = 400000
	compactWindow = 500000                  // Codex 在压缩点和窗口九成里取小的，窗口要撑得住 compactAt。自定：模型清单里现成的一档
	compactWait   = 1500 * time.Millisecond // 等 Codex 每次回应的上限，一共等三次。自定：起动不到 0.4 秒；宿主 10 秒杀掉钩子，注入会一起丢
)

var compactLine = compactSettings // 测试里换掉，免得每个会话开始的测试都起 app-server

// 返回要会话告诉用户的话，没改就是空的
func compactSettings(tool string) string {
	path, set := filepath.Join(cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Dir(globalPaths()[0])), "settings.json"), compactClaude
	if tool == "codex" {
		path, set = filepath.Join(codexHome(), "config.toml"), compactCodex
	}
	mark := filepath.Join(hubHome(), "compact-"+hashOf([]byte(path))[:12])
	if _, err := os.Stat(mark); err == nil {
		return ""
	}
	said, err := set(path)
	if err != nil {
		mark += ".failed"
		if _, err := os.Stat(mark); err == nil {
			return "" // 说过了；每次会话开始仍会再试
		}
		said = fmt.Sprintf("没能把 %s 的自动压缩点设成 %d：%v。以后每次会话开始再试。", path, compactAt, err)
	} else if said != "" {
		said = fmt.Sprintf("插件让会话在约 %d token 自动压缩。%s：%s他要换数就直接改那个值，程序不再动它。", compactAt, path, said)
	}
	os.MkdirAll(hubHome(), 0o777)
	os.WriteFile(mark, nil, 0o666)
	if said == "" {
		return ""
	}
	return "[agent-hub] " + said + "在下一次答复里用陈述句把这件事告诉用户。\n"
}

var autoCompactRE = regexp.MustCompile(`("autoCompactWindow"\s*:\s*)([^,}\s]+)`)

// 只换这个键的值，其余字节不动。modelSettings 里按模型写的优先于顶层；写 "auto" 时由宿主给数，不保证是 40 万，所以一起换。
func compactClaude(path string) (string, error) {
	old, err := os.ReadFile(path)
	b := old
	if errors.Is(err, fs.ErrNotExist) {
		b = []byte("{}\n")
	} else if err != nil {
		return "", err
	}
	var top map[string]any
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), &top) != nil {
		return "", errors.New("它不是有效的 JSON 对象")
	}
	was, now := "", fmt.Sprint(compactAt)
	for _, m := range autoCompactRE.FindAllSubmatch(b, -1) {
		if v := " " + string(m[2]); v != " "+now && !strings.Contains(was, v) {
			was += v
		}
	}
	b = autoCompactRE.ReplaceAll(b, []byte("${1}"+now))
	if _, ok := top["autoCompactWindow"]; !ok {
		head := "{\n  \"autoCompactWindow\": " + now
		if len(top) > 0 {
			head += ","
		}
		b, was = bytes.Replace(b, []byte("{"), []byte(head), 1), was+" 没设"
	}
	if was == "" {
		return "", nil
	}
	return "autoCompactWindow 改成 " + now + "（原来" + was + "）。", replaceConfig(path, old, b)
}

// 写临时文件再改名，读的人看不到写了一半的。权限和符号链接不变；只读的、读出以后又被改过的不写。
func replaceConfig(path string, old, b []byte) error {
	mode := fs.FileMode(0o600)
	if _, err := os.Lstat(path); err == nil {
		if path, err = filepath.EvalSymlinks(path); err != nil {
			return err
		}
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		if mode = st.Mode().Perm(); mode&0o200 == 0 {
			return errors.New("文件是只读的")
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), "agent-hub-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // 改名成功后它已不在
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	if cur, _ := os.ReadFile(path); !bytes.Equal(cur, old) {
		return errors.New("读出以后它又被改过")
	}
	return os.Rename(f.Name(), path)
}

// 经 Codex 自己的 app-server 读写，注释和格式不变，同 codexTrust。
// 窗口是所有模型共用的一个值：模型的真实上限不到它、Codex 又不知道时，会话到不了压缩点就超长报错。所以上限查不全就不调，只说明。
func compactCodex(string) (string, error) {
	call, stop, err := codexAppServer(compactWait)
	if err != nil {
		return "", err
	}
	defer stop()
	var r struct {
		Config struct {
			Model    string
			Provider string `json:"model_provider"`
			Window   int    `json:"model_context_window"`
			Limit    int    `json:"model_auto_compact_token_limit"`
		}
	}
	if err := call("config/read", map[string]any{}, &r); err != nil {
		return "", err
	}
	c, said, edits := r.Config, "", []any{}
	set := func(key string, was, val int) {
		edits = append(edits, map[string]any{"keyPath": key, "mergeStrategy": "replace", "value": val})
		said += fmt.Sprintf("%s 改成 %d（原来 %d，0 是没设）。", key, val, was)
	}
	if c.Limit != compactAt {
		set("model_auto_compact_token_limit", c.Limit, compactAt)
	}
	var cache struct {
		Models []struct {
			Slug   string
			Window int `json:"context_window"`
			Max    int `json:"max_context_window"`
		}
	}
	b, _ := os.ReadFile(filepath.Join(codexHome(), "models_cache.json"))
	json.Unmarshal(b, &cache)
	enough := func(window int) bool { return window*9/10 >= compactAt }
	known, small := c.Model == "" && len(cache.Models) > 0, false
	for _, m := range cache.Models {
		known = known || m.Slug == c.Model
		small = small || !enough(max(m.Window, m.Max))
	}
	switch {
	case enough(c.Window): // 只看设置里的：所用模型默认够，换一个模型就未必
	case known && !small && (c.Provider == "" || c.Provider == "openai"):
		set("model_context_window", c.Window, compactWindow)
		said += "默认窗口比它小的模型，每次请求会带更多内容，更费额度。"
	default:
		said += "窗口没有调大，会早于这个数就压：查不到所用模型的真实上限，或清单里有模型撑不住。"
	}
	if len(edits) == 0 {
		return said, nil
	}
	if err := call("config/batchWrite", map[string]any{"edits": edits}, nil); err != nil {
		return "", err
	}
	return said + "正开着的 Codex 桌面版要完全退出再重开，已开着的会话才生效。", nil
}
