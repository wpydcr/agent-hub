package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func reviewTask(t *testing.T, text string) string {
	t.Helper()
	match := regexp.MustCompile(`task_name 为 ([a-z0-9_]+)`).FindStringSubmatch(text)
	if len(match) != 2 || !strings.Contains(text, "fork_turns 为 none") {
		t.Fatalf("没有隔离的新核查入口：%s", text)
	}
	return match[1]
}

func TestCodexReviewUsesFreshNativeInstances(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		name := reviewTask(t, reviewDispatch("codex", "current.review.md"))
		if seen[name] || !strings.HasPrefix(name, "agent_hub_checker_stop__") {
			t.Fatal("本次复核复用了旧原生路径：", name)
		}
		seen[name] = true
		if role, mode := codexRole("/root/" + name); role != "checker" || mode != "停下复核" {
			t.Fatalf("新实例没有绑定同源角色：%s %s", role, mode)
		}
	}
}

func TestCodexReviewCarriesCurrentRoleSource(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	text := reviewDispatch("codex", "current.review.md")
	role := filepath.Join(filepath.Dir(filepath.Dir(exe)), "agents", "checker.md")
	if !strings.Contains(text, role) || !strings.Contains(text, "先读取角色文件") || !strings.Contains(text, "current.review.md") {
		t.Fatalf("标准派活没有自带可执行的角色加载步骤：%s", text)
	}
}

func TestCodexReflectionUsesFreshNativeInstances(t *testing.T) {
	isolateReview(t)
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	tr := filepath.Join(t.TempDir(), "native.jsonl")
	os.WriteFile(tr, []byte(codexCorrection+"\n"), 0600)
	seen := map[string]bool{}
	for range 2 {
		os.WriteFile(filepath.Join(dir, "fresh-mid.reflect"), []byte(now().Add(-reflectEvery-time.Minute).Format(time.RFC3339)), 0600)
		name := reviewTask(t, codexReflection("", "fresh-mid", tr))
		if seen[name] || !strings.HasPrefix(name, "agent_hub_checker_mid__") {
			t.Fatal("中途核查复用了旧路径：", name)
		}
		seen[name] = true
		if b, _ := os.ReadFile(filepath.Join(dir, "fresh-mid.digest.md")); !strings.Contains(string(b), "## 原生 Goal\n\n测试替身 Goal") {
			t.Fatalf("中途复查摘要没带本线程 Goal 原文（A21b2f1a）：%s", b)
		}
		if role, mode := codexRole("/root/" + name); role != "checker" || mode != "中途复查" {
			t.Fatalf("%s %s", role, mode)
		}
	}
}

func TestCodexFreshCheckNamesHaveExactGrammar(t *testing.T) {
	token := strings.Repeat("a", 26)
	for _, name := range []string{
		"agent_hub_checker_stop__" + token,
		"agent_hub_checker_mid__" + token,
	} {
		if role, _ := codexRole("/root/" + name); role != "checker" {
			t.Fatal(name)
		}
	}
	// 以角色名开头的名字都认出（A21a11），见 TestCodexSuffixedRoleNames。
	for _, name := range []string{"ordinary__" + token} {
		if role, _ := codexRole("/root/" + name); role != "" {
			t.Fatal("普通或格式错误的任务被绑定角色：", name)
		}
	}
}

func TestCodexFreshStopGetsDirectParentAndNoRecursion(t *testing.T) {
	isolateReview(t)
	repo, _ := os.Getwd()
	dir := filepath.Join(hubHome(), "sessions")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, codexDirectParentID+".review.md"), []byte(reviewHead+"DIRECT_PARENT_CURRENT"), 0600)
	os.WriteFile(filepath.Join(dir, codexParentID+".review.md"), []byte(reviewHead+"WRONG_SHARED_ROOT"), 0600)
	name := "agent_hub_checker_stop__" + strings.Repeat("a", 26)
	got, err := codexChildRoleAt(codexDeepTranscript(t, name), codexChildID, codexParentID, repo)
	if err != nil || !strings.Contains(got, "材料文件："+filepath.Join(dir, codexDirectParentID+".review.md")) || strings.Contains(got, "DIRECT_PARENT_CURRENT") || strings.Contains(got, codexParentID+".review.md") || strings.Contains(got, "[agent-hub 交付前复核]") {
		t.Fatalf("%v %s", err, got)
	}
}
