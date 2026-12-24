package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 用户说到一件事，别的会话在这件事上留下的节点要送到；不相干的话什么都不送；同一个节点每会话只送一次。
func TestRelatedNodes(t *testing.T) {
	home := isolateReview(t)
	dir := filepath.Join(home, "proj")
	mustRun(t, dir, "init")
	for _, n := range [][2]string{
		{"发票识别漏掉手写金额", "扫描件先转灰度再识别，手写金额能认出九成；直接识别彩色扫描件会漏"},
		{"月度报表导出成 PDF 时表格跨页断行", "用打印样式控制分页可行；截图拼接试过，字会糊"},
		{"仓库盘点数和账面数对不上", "盘点表按批次汇总后对上了"},
		{"会员名单去重", "按电话号码去重可行，按姓名会误并"},
		{"温室夜间湿度超标", "先开循环风机再加热，湿度半小时回落"},
		{"食堂菜单轮换", "按周排菜，相邻两天不重样"},
	} {
		mustRun(t, dir, "new", "-", n[0])
		names, _ := listNodes(dir)
		mustRun(t, dir, "set", idOf(names[len(names)-1]), "--summary", n[1])
	}
	sid := 0
	for said, want := range map[string]string{
		"报表导出 PDF 以后，表格跨页的地方断行了，怎么又坏了": "- B（待定）月度报表导出成 PDF",
		"这批扫描件里手写金额又没识别出来，发票对不上":       "- A（待定）发票识别漏掉手写金额",
		"温室昨天夜间湿度又超标了，风机开了没用":          "- E（待定）温室夜间湿度超标",
		"好的，继续":              "",
		"今天天气怎么样，帮我写一首诗":     "",
		"把这首歌的歌名改成英文":        "",
		"会员那边来电话说周五开会，提醒我一下": "",
	} {
		sid++
		me := fmt.Sprint("rel-", sid)
		got := relatedText(dir, me, said)
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s：要 %q，得到 %q", said, want, got)
		}
		if again := relatedText(dir, me, said); again != "" {
			t.Errorf("同一个节点又送了一次：%s", again)
		}
	}
	noise := "<task-notification>\n报表导出 PDF 以后，表格跨页的地方断行了\n</task-notification>"
	if got := relatedText(dir, "rel-notice", noise); got != "" {
		t.Errorf("后台通知不送：%s", got)
	}
	var out strings.Builder
	raw, _ := json.Marshal(map[string]string{"session_id": "rel-hook", "cwd": dir, "transcript_path": filepath.Join(home, "t.jsonl"), "prompt": "报表导出 PDF 以后，表格跨页的地方断行了"})
	if err := sessionStartFor(strings.NewReader(string(raw)), dir, &strings.Builder{}, "claude"); err != nil { // 会话开始才关联项目
		t.Fatal(err)
	}
	if err := promptSubmit(strings.NewReader(string(raw)), dir, &out); err != nil || !strings.Contains(out.String(), "B（待定）月度报表导出成 PDF") {
		t.Fatalf("每条消息的提醒没带上：%s %v", &out, err)
	}
}

// 本会话自己改的节点不再当成"新建或更新"送回来；别的会话改的照送，自己改过、别人又改的也照送。
func TestOwnChangeNotSentBack(t *testing.T) {
	home := isolateReview(t)
	dir := filepath.Join(home, "proj")
	mustRun(t, dir, "init")
	defer func() { now = time.Now }()
	clock := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	now = func() time.Time { return clock }
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	nodeBaseline(dir, "me")
	clock = clock.Add(5 * time.Minute)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "me")
	mustRun(t, dir, "new", "-", "自己建的")
	mustRun(t, dir, "set", "a", "--summary", "自己写的")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "other")
	mustRun(t, dir, "new", "-", "别人建的")
	clock = clock.Add(5 * time.Minute)
	if got, _, _ := nodeList(dir, "me", false); strings.Contains(got, "自己建的") || !strings.Contains(got, "别人建的") {
		t.Fatalf("清单不对：%s", got)
	}
	mustRun(t, dir, "set", "A", "--summary", "别人补的")
	clock = clock.Add(5 * time.Minute)
	if got, _, _ := nodeList(dir, "me", false); !strings.Contains(got, "别人补的") {
		t.Fatalf("自己改过、别人又改的要送：%s", got)
	}
}

// 同一目录近期开过几个会话又没接入：会话开头叫会话告诉用户一次，隔两周才再说；单个会话的目录不说。
func TestShareHint(t *testing.T) {
	home := isolateReview(t)
	outside, logs := filepath.Join(home, "work"), filepath.Join(home, "logs")
	os.MkdirAll(outside, 0o777)
	os.MkdirAll(logs, 0o777)
	start := func() string {
		raw, _ := json.Marshal(map[string]string{"session_id": "hint", "cwd": outside, "transcript_path": filepath.Join(logs, "a.jsonl")})
		var out strings.Builder
		if err := sessionStartFor(strings.NewReader(string(raw)), outside, &out, "claude"); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for i, name := range []string{"a", "b", "c"} {
		if got := start(); strings.Contains(got, "共用一棵节点树") {
			t.Fatalf("只有 %d 个会话，不该提：%s", i, got)
		}
		os.WriteFile(filepath.Join(logs, name+".jsonl"), []byte("{}\n"), 0o666)
	}
	if got := start(); !strings.Contains(got, "3 个会话") || !strings.Contains(got, "共用一棵节点树") {
		t.Fatalf("三个会话没接入，要提一次：%s", got)
	}
	if got := start(); strings.Contains(got, "共用一棵节点树") {
		t.Fatalf("同一目录不重复提：%s", got)
	}
}
