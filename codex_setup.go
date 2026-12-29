package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"
)

var cxEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "Stop", "Interrupt", "SubagentStart"}

// Seconds. Stop waits for the verdict, a little longer than the gate, which the command tells how long that is: sessions that were open
// before, and hooks that nobody has written anew, still have the time of their version. Interrupt cannot have more than 3.
var cxTimeout = map[string]int{"SessionStart": 15, "UserPromptSubmit": 10, "PreToolUse": 10, "Stop": 200, "Interrupt": 3, "SubagentStart": 10}

// Codex does not put a plugin's programs on the path.
func cxRun(exe string) string {
	if runtime.GOOS == "windows" {
		return "& '" + strings.ReplaceAll(exe, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(exe, "'", "'\\''") + "'"
}

func cxCommand(exe, name string) string {
	command := cxRun(exe) + " hook codex " + name
	if name == "Stop" {
		command += fmt.Sprint(" ", cxTimeout[name])
	}
	return command
}

// cxOurs: the command is one that this version or an older one has written.
func cxOurs(command, name string) bool {
	return strings.HasSuffix(strings.TrimRight(command, " 0123456789"), " hook codex "+name)
}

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

func cxDoc(old []byte) (doc, groups cxObject, err error) {
	doc = cxObject{"hooks": cxObject{}}
	if old != nil {
		doc = nil
		d := json.NewDecoder(bytes.NewReader(old))
		d.UseNumber()
		if d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF {
			return nil, nil, errors.New("hooks.json is not valid JSON; nothing changed")
		}
	}
	groups, ok := doc["hooks"].(cxObject)
	if !ok {
		return nil, nil, errors.New("hooks.json has no hooks object; nothing changed")
	}
	return doc, groups, nil
}

// Keep unknown fields and the position of every other handler: the host keys its trust records by
// group and handler index. When ownership is unclear, stop rather than touch another plugin.
func cxPlan(exe string, old []byte) ([]byte, error) {
	doc, groups, err := cxDoc(old)
	if err != nil {
		return nil, err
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
				if own != nil || h["type"] != "command" || !cxOurs(command, name) || len(hs) != 1 {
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
	for name := range groups { // older versions hooked events we no longer use
		if !slices.Contains(cxEvents, name) {
			gone, err := cxDrop(groups, name)
			if err != nil {
				return nil, err
			}
			changed = changed || gone
		}
	}
	if !changed {
		return nil, nil
	}
	return cxOver(old, doc), nil
}

// cxWithout takes out every hook that we have written. Nil: there is none.
func cxWithout(old []byte) ([]byte, error) {
	doc, groups, err := cxDoc(old)
	changed := false
	for name := range groups {
		gone, e := cxDrop(groups, name)
		changed, err = changed || gone, errors.Join(err, e)
	}
	if err != nil || !changed {
		return nil, err
	}
	return cxOver(old, doc), nil
}

// cxDrop takes our hook for one event out. An empty group stays where others stand behind it: they keep their position.
func cxDrop(groups cxObject, name string) (gone bool, err error) {
	list, _ := groups[name].([]any)
	for i := len(list) - 1; i >= 0; i-- {
		g, _ := list[i].(cxObject)
		hs, _ := g["hooks"].([]any)
		if !slices.ContainsFunc(hs, func(v any) bool {
			h, _ := v.(cxObject)
			command, _ := h["command"].(string)
			return h["statusMessage"] == "agent-hub: "+name && cxOurs(command, name)
		}) {
			continue
		}
		if len(hs) > 1 {
			return false, fmt.Errorf("%s: our handler shares a group; separate it first", name)
		}
		if gone = true; i == len(list)-1 {
			list = list[:i]
		} else {
			list[i] = cxObject{"hooks": []any{}}
		}
	}
	if gone {
		groups[name] = list
	}
	if gone && len(list) == 0 {
		delete(groups, name)
	}
	return gone, nil
}

// cxOver returns the text of the file with doc in it.
func cxOver(old []byte, doc cxObject) []byte {
	body := bytes.TrimSpace(old)
	if !bytes.Contains(body, []byte("\n")) { // all on one line, where nobody would find theirs among ours
		var b bytes.Buffer
		json.Indent(&b, body, "", "  ")
		old, body = b.Bytes(), b.Bytes()
	}
	return bytes.Replace(old, body, []byte(cxPatch(body, doc, "")), 1)
}

// cxPatch writes v over old, the text it was read from. What has not changed stays as people wrote it: the order, the
// spaces and every & and <.
func cxPatch(old []byte, v any, indent string) string {
	var was any
	d := json.NewDecoder(bytes.NewReader(old))
	d.UseNumber()
	if d.Decode(&was) == nil && reflect.DeepEqual(was, v) {
		return string(old)
	}
	object, isObject := v.(cxObject)
	list, isList := v.([]any)
	if !isObject && !isList {
		return cxJSON(v)
	}
	rest, open, shut := maps.Clone(object), "{", "}"
	place := func(i int) string { return fmt.Sprintf("%9d", i) } // sorts like the number
	if isList {
		rest, open, shut = cxObject{}, "[", "]"
		for i, x := range list {
			rest[place(i)] = x
		}
	}
	from, text, tail, inner := 1, "", "\n"+indent, indent+"  "
	if bytes.HasPrefix(old, []byte(open)) {
		d = json.NewDecoder(bytes.NewReader(old))
		d.Token()
		for i := 0; d.More(); i++ {
			name := place(i)
			if isObject {
				t, _ := d.Token()
				name = t.(string)
			}
			var raw json.RawMessage
			d.Decode(&raw)
			to := int(d.InputOffset())
			lead := string(old[from : to-len(raw)])
			if from = to; i > 0 && text == "" { // what stood before it is gone, so the comma goes too
				_, lead, _ = strings.Cut(lead, ",")
			}
			if x, ok := rest[name]; ok {
				text += lead + cxPatch(raw, x, inner)
				delete(rest, name)
			}
			tail = string(old[to : len(old)-1])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(rest)) {
		if text != "" {
			text += ","
		}
		if text += "\n" + inner; isObject {
			text += cxJSON(name) + ": "
		}
		text += cxPatch(nil, rest[name], inner)
	}
	if text == "" {
		tail = ""
	}
	return open + text + tail + shut
}

// cxJSON leaves & and < as they are: people read them, and Codex does not know them as \u0026 in the name of a setting.
func cxJSON(v any) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(v)
	return strings.TrimSpace(b.String())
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
	ours, _ := cxWithout(old) // none: the user has taken them out, and this session began before that
	return err == nil && b != nil && ours != nil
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
		if err = cxWrite(path, old, b); err != nil {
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
	return "Codex now trusts the agent-hub hooks. " + cxCompact(call, home) + "They run in every session you open from now on, not in those already open. In the app, open it as “Codex”: what you open as “ChatGPT” or “Work” is run from OpenAI's servers, and no hook on this computer runs there.", nil
}

// removeCodex takes our hooks out of Codex again, and the trust that was written for them.
func removeCodex() (string, error) {
	home := codexHome()
	path := filepath.Join(home, "hooks.json")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	b, err := cxWithout(old)
	if err != nil {
		return "", err
	}
	if b == nil {
		return "There are no agent-hub hooks in " + path + ".", nil
	}
	// Their names have to be asked for while they are still there.
	var edits []cxObject
	call, stop, failed := cxServer(home)
	if failed == nil {
		defer stop()
		var hooks []cxHook
		hooks, failed = cxList(call, home)
		for _, h := range hooks {
			if name, ok := strings.CutPrefix(h.StatusMessage, "agent-hub: "); ok && h.Source == "user" && cxOurs(h.Command, name) {
				edits = append(edits, cxObject{"keyPath": "hooks.state." + cxJSON(h.Key), "mergeStrategy": "replace", "value": nil})
			}
		}
	}
	if err = cxWrite(path, old, b); err != nil {
		return "", err
	}
	if failed == nil && len(edits) > 0 {
		failed = call("config/batchWrite", cxObject{"edits": edits}, nil)
	}
	said := "The agent-hub hooks are out of " + path + ". Sessions you open from now on are without them; those already open keep theirs."
	if failed != nil {
		said += fmt.Sprintf(" The lines that say you trust them are still in %s (%v). They do nothing any more.", filepath.Join(home, "config.toml"), failed)
	}
	return said, nil
}

// cxWrite puts b in the place of old, unless somebody else has changed the file meanwhile.
func cxWrite(path string, old, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".hooks-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if st, e := os.Lstat(path); e == nil && !st.Mode().IsRegular() {
		return errors.New("hooks.json is not a regular file")
	}
	now, e := os.ReadFile(path)
	if (e != nil && !os.IsNotExist(e)) || !bytes.Equal(now, old) {
		return errors.New("hooks.json changed while we were writing; try again")
	}
	return os.Rename(f.Name(), path)
}

type cxCall = func(method string, params, result any) error

// cxServer starts Codex's own config service. Called only when the user installs or removes, never from a hook.
var cxServer = func(home string) (call cxCall, stop func(), err error) {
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

// Codex cuts down the memory at the smaller of compactAt and nine tenths of the window, so the window has to
// leave room for it. It never goes beyond what the model can take, as long as Codex knows the model.
const cxWindow = 500000

// cxCompact sets, once, the size at which sessions cut down their memory, and returns what to tell the
// user. A window that they or their own provider have set stays.
func cxCompact(call cxCall, home string) string {
	file := filepath.Join(home, "config.toml")
	limit, window := compactMark(file), compactMark(file+" window")
	if exists(limit) && exists(window) {
		return ""
	}
	var now struct {
		Config struct {
			Limit    int    `json:"model_auto_compact_token_limit"`
			Window   int    `json:"model_context_window"`
			Provider string `json:"model_provider"`
		}
	}
	err := call("config/read", cxObject{}, &now)
	was, edits, said := now.Config, []cxObject{}, []string{}
	set := func(key string, value, before int) {
		edits = append(edits, cxObject{"keyPath": key, "mergeStrategy": "replace", "value": value})
		said = append(said, fmt.Sprintf("%s = %d (before: %d)", key, value, before))
	}
	if !exists(limit) && was.Limit != compactAt {
		set("model_auto_compact_token_limit", compactAt, was.Limit)
		was.Limit = compactAt
	}
	if !exists(window) && was.Window == 0 && was.Limit == compactAt && (was.Provider == "" || was.Provider == "openai") {
		set("model_context_window", cxWindow, 0)
	}
	if err == nil && len(edits) > 0 {
		err = call("config/batchWrite", cxObject{"edits": edits}, nil)
	}
	if err != nil {
		return fmt.Sprintf("The size at which sessions cut down their memory could not be set in %s: %v. ", file, err)
	}
	os.MkdirAll(liveDir(), 0o755)
	os.WriteFile(limit, nil, 0o644)
	os.WriteFile(window, nil, 0o644)
	if len(edits) == 0 {
		return ""
	}
	return fmt.Sprintf("Sessions now cut down their memory at about %d tokens. Set in %s, where 0 is not set: %s. With some models a request above 272000 tokens uses up more of the plan. Change the numbers there if you want others, agent-hub will not touch them again. ", compactAt, file, strings.Join(said, ", "))
}

type cxHook struct {
	Key, Source, SourcePath, EventName, StatusMessage, CurrentHash, Command, TrustStatus, HandlerType string
	Enabled, Async                                                                                    bool
	Matcher                                                                                           *string
}

func cxList(call cxCall, home string) ([]cxHook, error) {
	var list struct{ Data []struct{ Hooks []cxHook } }
	if err := call("hooks/list", cxObject{"cwds": []string{home}}, &list); err != nil {
		return nil, err
	}
	if len(list.Data) != 1 {
		return nil, errors.New("codex app-server returned no hook list")
	}
	return list.Data[0].Hooks, nil
}

// cxTrust uses the host's own config API: hashes are read, not computed, and no other command or project
// is touched.
func cxTrust(call cxCall, home, exe string) (err error) {
	for pass := 0; pass < 2; pass++ {
		hooks, err := cxList(call, home)
		if err != nil {
			return err
		}
		var edits []cxObject
		expected, err := os.Stat(filepath.Join(home, "hooks.json"))
		if err != nil {
			return err
		}
		for _, name := range cxEvents {
			count := 0
			for _, h := range hooks {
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
				edits = append(edits, cxObject{"keyPath": "hooks.state." + cxJSON(h.Key) + ".trusted_hash", "mergeStrategy": "upsert", "value": h.CurrentHash})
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
