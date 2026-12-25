package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var cxEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "Interrupt", "SubagentStart"}

// Seconds. PreToolUse may hold a change until the brief is there, Stop waits for the verdict; both are a
// little longer than what the gate itself allows. Interrupt cannot have more than 3.
var cxTimeout = map[string]int{"SessionStart": 15, "UserPromptSubmit": 10, "PreToolUse": 60, "PostToolUse": 10, "Stop": 60, "Interrupt": 3, "SubagentStart": 10}

// Codex does not put a plugin's programs on the path.
func cxRun(exe string) string {
	if runtime.GOOS == "windows" {
		return "& '" + strings.ReplaceAll(exe, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(exe, "'", "'\\''") + "'"
}

func cxCommand(exe, name string) string { return cxRun(exe) + " hook codex " + name }

// cxOwn finds the copy that Codex installed. Its path outlasts an update; the path of a copy that Claude
// Code installed has the version in it.
func cxOwn(exe string) (string, error) {
	const cache = "plugins/cache/agent-hub/agent-hub/"
	if own, _ := filepath.Glob(filepath.Join(codexHome(), cache+"*/bin", filepath.Base(exe))); len(own) > 0 {
		return own[len(own)-1], nil
	}
	if strings.Contains(filepath.ToSlash(exe), "/"+cache) {
		return "", errors.New("Codex does not have the plugin yet. Install it there first, see https://github.com/wpydcr/agent-hub#install")
	}
	return exe, nil
}

// Keep unknown fields and the position of every other handler: the host keys its trust records by
// group and handler index. When ownership is unclear, stop rather than touch another plugin.
func cxPlan(exe string, old []byte) ([]byte, error) {
	doc := cxObject{"hooks": cxObject{}}
	if old != nil {
		doc = nil
		d := json.NewDecoder(bytes.NewReader(old))
		d.UseNumber()
		if d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF {
			return nil, errors.New("hooks.json is not valid JSON; nothing changed")
		}
	}
	groups, ok := doc["hooks"].(cxObject)
	if !ok {
		return nil, errors.New("hooks.json has no hooks object; nothing changed")
	}
	changed := false
	for _, name := range cxEvents {
		title := "agent-hub: " + name
		list, ok := groups[name].([]any)
		if _, exists := groups[name]; exists && !ok {
			return nil, fmt.Errorf("%s is not a list of hook groups", name)
		}
		var own cxObject
		for _, g := range list {
			group, _ := g.(cxObject)
			hs, ok := group["hooks"].([]any)
			if !ok {
				return nil, fmt.Errorf("%s has an invalid hook group", name)
			}
			for _, v := range hs {
				h, _ := v.(cxObject)
				if h["statusMessage"] != title {
					continue
				}
				command, _ := h["command"].(string)
				if own != nil || h["type"] != "command" || !strings.HasSuffix(command, " hook codex "+name) || len(hs) != 1 {
					return nil, fmt.Errorf("%s: our handler is duplicated or shares a group; separate it first", name)
				}
				own = h
				if _, exists := group["matcher"]; exists {
					delete(group, "matcher")
					changed = true
				}
			}
		}
		if own == nil {
			own = cxObject{"type": "command", "statusMessage": title}
			groups[name] = append(list, cxObject{"hooks": []any{own}})
			changed = true
		}
		if command := cxCommand(exe, name); own["command"] != command {
			own["command"] = command
			changed = true
		}
		if fmt.Sprint(own["timeout"]) != fmt.Sprint(cxTimeout[name]) {
			own["timeout"] = cxTimeout[name]
			changed = true
		}
	}
	// Older versions hooked events we no longer use. Drop ours only when it is the last group, so no
	// other handler changes position.
	for name, v := range groups {
		list, _ := v.([]any)
		if len(list) == 0 || slices.Contains(cxEvents, name) {
			continue
		}
		g, _ := list[len(list)-1].(cxObject)
		hs, _ := g["hooks"].([]any)
		if len(hs) != 1 {
			continue
		}
		if h, _ := hs[0].(cxObject); h["statusMessage"] == "agent-hub: "+name {
			groups[name], changed = list[:len(list)-1], true
			if len(list) == 1 {
				delete(groups, name)
			}
		}
	}
	if !changed {
		return nil, nil
	}
	return json.MarshalIndent(doc, "", "  ")
}

func codexHome() string {
	user, _ := os.UserHomeDir()
	return firstOf(os.Getenv("CODEX_HOME"), filepath.Join(user, ".codex"))
}

// cxStale reports whether the hooks Codex runs were written by an older version. A hook only says so:
// trust is written when the user or a session runs the command, never behind their back.
func cxStale(exe string) bool {
	old, err := os.ReadFile(filepath.Join(codexHome(), "hooks.json"))
	if err != nil {
		return false
	}
	b, err := cxPlan(exe, old)
	return err == nil && b != nil
}

func installCodex(exe string) (string, error) {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\r\n") {
		return "", errors.New("the program path must be absolute")
	}
	info, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the program path is not a regular file")
	}
	home := codexHome()
	if !filepath.IsAbs(home) {
		return "", errors.New("CODEX_HOME must be an absolute path")
	}
	if err = os.MkdirAll(home, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(home, "hooks.json")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	b, err := cxPlan(exe, old)
	if err != nil {
		return "", err
	}
	if b != nil {
		f, err := os.CreateTemp(home, ".hooks-*")
		if err != nil {
			return "", err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(b)
		closeErr := f.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		if st, e := os.Lstat(path); e == nil && !st.Mode().IsRegular() {
			return "", errors.New("hooks.json is not a regular file")
		}
		now, e := os.ReadFile(path)
		if (e != nil && !os.IsNotExist(e)) || !bytes.Equal(now, old) {
			return "", errors.New("hooks.json changed while we were writing; try again")
		}
		if err = os.Rename(f.Name(), path); err != nil {
			return "", err
		}
	}
	call, stop, err := cxServer(home)
	if err == nil {
		defer stop()
		err = cxTrust(call, home, exe)
	}
	if err != nil {
		return "Hooks written, but trust is not confirmed. Check /hooks in Codex.", err
	}
	return "Codex now trusts the agent-hub hooks. " + cxCompact(call, home) + "If you use the desktop app, quit it fully and open it again.", nil
}

type cxCall = func(method string, params, result any) error

// cxServer starts Codex's own config service. Called only when the user installs, never from a hook.
func cxServer(home string) (call cxCall, stop func(), err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // arbitrary: total time for the host to start and answer
	cmd := exec.CommandContext(ctx, "codex", "app-server")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	cmd.Dir = home
	in, e1 := cmd.StdinPipe()
	out, e2 := cmd.StdoutPipe()
	if err = errors.Join(e1, e2); err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	closeOnTimeout := context.AfterFunc(ctx, func() { out.Close(); in.Close() })
	stop = func() { closeOnTimeout(); in.Close(); cmd.Process.Kill(); cmd.Wait(); cancel() }
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	seq := 0
	call = func(method string, params, result any) error {
		seq++
		if e := enc.Encode(cxObject{"method": method, "params": params, "id": seq}); e != nil {
			return e
		}
		for {
			var response struct {
				ID            int
				Result, Error json.RawMessage
			}
			if e := dec.Decode(&response); e != nil {
				return e
			}
			if response.ID != seq {
				continue
			}
			if len(response.Error) > 0 && string(response.Error) != "null" {
				return fmt.Errorf("codex app-server refused %s", method)
			}
			if result == nil {
				return nil
			}
			return json.Unmarshal(response.Result, result)
		}
	}
	if err = call("initialize", cxObject{"clientInfo": cxObject{"name": "agent-hub", "version": "1"}, "capabilities": cxObject{"experimentalApi": true}}, nil); err != nil {
		stop()
		return nil, nil, err
	}
	return call, stop, nil
}

// cxCompact sets, once, the size at which sessions cut down their memory, and returns what to tell the
// user. The window stays as it is: a larger one costs more with every request, that is for the user to decide.
func cxCompact(call cxCall, home string) string {
	const key = "model_auto_compact_token_limit"
	file := filepath.Join(home, "config.toml")
	mark := compactMark(file)
	if exists(mark) {
		return ""
	}
	var now struct {
		Config struct {
			Limit int `json:"model_auto_compact_token_limit"`
		}
	}
	err := call("config/read", cxObject{}, &now)
	if err == nil && now.Config.Limit != compactAt {
		err = call("config/batchWrite", cxObject{"edits": []cxObject{{"keyPath": key, "mergeStrategy": "replace", "value": compactAt}}}, nil)
	}
	if err != nil {
		return fmt.Sprintf("%s could not be set in %s: %v. ", key, file, err)
	}
	os.MkdirAll(liveDir(), 0o755)
	os.WriteFile(mark, nil, 0o644)
	if now.Config.Limit == compactAt {
		return ""
	}
	return fmt.Sprintf("Sessions now cut down their memory at about %d tokens, earlier with a model whose window is smaller (%s in %s, before: %d; 0 is not set). Change it there if you want another number, agent-hub will not touch it again. ", compactAt, key, file, now.Config.Limit)
}

// cxTrust uses the host's own config API: hashes are read, not computed, and no other command or project
// is touched.
func cxTrust(call cxCall, home, exe string) (err error) {
	for pass := 0; pass < 2; pass++ {
		var list struct {
			Data []struct {
				Hooks []struct {
					Key, Source, SourcePath, EventName, StatusMessage, CurrentHash, Command, TrustStatus, HandlerType string
					Enabled, Async                                                                                    bool
					Matcher                                                                                           *string
				}
			}
		}
		if err = call("hooks/list", cxObject{"cwds": []string{home}}, &list); err != nil {
			return err
		}
		if len(list.Data) != 1 {
			return errors.New("codex app-server returned no hook list")
		}
		var edits []cxObject
		expected, err := os.Stat(filepath.Join(home, "hooks.json"))
		if err != nil {
			return err
		}
		for _, name := range cxEvents {
			count := 0
			for _, h := range list.Data[0].Hooks {
				if h.Source != "user" || h.StatusMessage != "agent-hub: "+name || !strings.EqualFold(h.EventName, name) {
					continue
				}
				src, e := os.Stat(h.SourcePath)
				if e != nil || !os.SameFile(expected, src) || h.HandlerType != "command" || h.Command != cxCommand(exe, name) || h.Key == "" || h.CurrentHash == "" || h.Async || h.Matcher != nil {
					return fmt.Errorf("%s differs from what was installed", name)
				}
				count++
				if !h.Enabled {
					return fmt.Errorf("%s is disabled", name)
				}
				if h.TrustStatus == "trusted" {
					continue
				}
				if pass > 0 {
					return fmt.Errorf("%s is not trusted", name)
				}
				k, _ := json.Marshal(h.Key)
				edits = append(edits, cxObject{"keyPath": "hooks.state." + string(k) + ".trusted_hash", "mergeStrategy": "upsert", "value": h.CurrentHash})
			}
			if count != 1 {
				return fmt.Errorf("%s is registered %d times", name, count)
			}
		}
		if len(edits) == 0 {
			return nil
		}
		if err = call("config/batchWrite", cxObject{"edits": edits}, nil); err != nil {
			return err
		}
	}
	return errors.New("could not verify the hooks")
}
