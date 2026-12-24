package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 仓库是公开的：注释和样本里不留真实会话的痕迹，样本里的会话号都自己编（前两段末尾是 0000）。
// 只查得出下面几种形状。换了说法的内容查不出，推送前仍要通读改动。
func TestNoTraceOfRealSessions(t *testing.T) {
	const pinned = "01984de2-8f74-7c91-a3b2-5c5e937cf318" // Codex 内置置顶区的编号，codex_hooks.go 在用
	id := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	made := regexp.MustCompile(`^[0-9a-f]{4}0000-0000-`)
	home := regexp.MustCompile(`(?i)[a-z]:[\\/]+users[\\/]`)
	story := regexp.MustCompile(`20\d\d-\d\d-\d\d|第 ?\d{3,} ?行|[那另]一?台电脑`)
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "bin" {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == ".git" { // 工作副本里它是文件，内容是本机路径
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, s := range id.FindAllString(string(b), -1) {
			if s != pinned && !made.MatchString(s) {
				t.Errorf("%s 里像是真实会话号：%s", p, s)
			}
		}
		if s := home.FindString(string(b)); s != "" {
			t.Errorf("%s 里有本机路径：%s", p, s)
		}
		if filepath.Ext(p) != ".go" {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, b, parser.ParseComments)
		if err != nil {
			return err
		}
		for _, c := range f.Comments {
			for _, l := range strings.Split(c.Text(), "\n") {
				if story.MatchString(l) {
					t.Errorf("%s 的注释写了某次真实事件的日期、记录行号或哪台电脑：%s", fset.Position(c.Pos()), l)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
