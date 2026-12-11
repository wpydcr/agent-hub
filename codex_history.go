package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type codexRecord struct {
	Type, Timestamp string
	Line            int `json:"-"`
	Payload         struct {
		Type, Role, Author, Recipient string
		Content                       []struct{ Type, Text string }
		Metadata                      struct {
			Items json.RawMessage `json:"content_item_metadata"`
		} `json:"internal_chat_message_metadata_passthrough"`
	}
}

// 只收用户输入对应的内容块；规则、环境和钩子注入也可能使用 user 角色。
func (e codexRecord) userText() string {
	return strings.TrimSpace(e.userTextRaw())
}

func (e codexRecord) userTextRaw() string {
	if e.Payload.Type != "message" || e.Payload.Role != "user" {
		return ""
	}
	var items []struct {
		Provenance struct{ Type string }
	}
	if json.Unmarshal(e.Payload.Metadata.Items, &items) != nil {
		return ""
	}
	var parts []string
	for i, p := range e.Payload.Content {
		if p.Type == "input_text" && i < len(items) && items[i].Provenance.Type == "user" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// 工作起点可以是原生父代理定向委派。它不是人类原话，也不能用于目标确认。
func (e codexRecord) workOpener() (string, bool) {
	if s := e.userText(); s != "" {
		return s, false
	}
	if e.Type != "response_item" || e.Payload.Type != "agent_message" || e.Payload.Author == "" || !strings.HasPrefix(e.Payload.Recipient, e.Payload.Author+"/") {
		return "", false
	}
	var items []struct {
		Provenance struct{ Type, Namespace string }
	}
	if json.Unmarshal(e.Payload.Metadata.Items, &items) != nil {
		return "", false
	}
	var visible []string
	encrypted := false
	for i, p := range e.Payload.Content {
		if i >= len(items) || items[i].Provenance.Type != "tool" || items[i].Provenance.Namespace != "collaboration" {
			return "", false
		}
		if p.Type == "input_text" {
			visible = append(visible, p.Text)
		}
		if p.Type == "encrypted_content" {
			encrypted = true
		}
	}
	if len(visible) == 0 || !encrypted {
		return "", false
	}
	return fmt.Sprintf("第 %d 行 %s\nauthor：%s\nrecipient：%s\n可见文本：\n%s\n正文加密不可读，须从已确认 goal、相关节点或原始委派上下文补核；不当人类原话，不表示用户同意。加密块未复制。", e.Line, e.Timestamp, e.Payload.Author, e.Payload.Recipient, strings.Join(visible, "\n")), true
}

// 不收 item_completed：它会重复记录已经在 response_item 里的助手文字。
func readCodex(transcript string, visit func(codexRecord)) bool {
	f, err := os.Open(transcript)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		var e codexRecord
		if json.Unmarshal(line, &e) == nil && e.Type == "response_item" {
			e.Line = n
			visit(e)
		}
		if err != nil {
			return true
		}
	}
}

func codexDigest(transcript string) string {
	var users, delegated, says []string
	var lastUser time.Time
	if !readCodex(transcript, func(e codexRecord) {
		if s := e.userText(); s != "" {
			users = append(users, e.Timestamp+" "+cut(s, 500)) // 截 500 字：自定，无出处（A22g 盘点-A A004）
			lastUser, _ = time.Parse(time.RFC3339, e.Timestamp)
		}
		if s, from := e.workOpener(); from {
			delegated = append(delegated, s)
		}
		if e.Payload.Type == "message" && e.Payload.Role == "assistant" {
			var parts []string
			for _, p := range e.Payload.Content {
				if p.Type == "output_text" {
					parts = append(parts, p.Text)
				}
			}
			if s := strings.TrimSpace(strings.Join(parts, "\n")); s != "" {
				says = append(says, e.Timestamp+" "+strings.Join(strings.Fields(cut(s, 300)), " ")) // 截 300 字：自定，无出处（A22g 盘点-A A005）
			}
		}
	}) {
		return ""
	}
	mins := -1
	if !lastUser.IsZero() {
		mins = int(now().Sub(lastUser).Minutes())
	}
	section := ""
	if len(delegated) > 0 { // 第 1 条加最后 5 条：自定，无出处（A22g 盘点-A A006）
		section = "\n\n## 原生委派来源\n\n" + strings.Join(firstLast(delegated, 5), "\n\n")
	}
	// 用户的话也留第 1 条：Codex 的中途复查没有启动钩子送来源索引，本会话最初的请求只能靠摘要带到
	return "# 中途复查摘要\n\n距用户上一条消息：" + strconv.Itoa(mins) + " 分钟\n\n## 用户最近的原话\n\n- " + strings.Join(firstLast(users, digestUsers), "\n- ") + section +
		"\n\n## 助手最近说的话\n\n- " + strings.Join(says[max(0, len(says)-digestSays):], "\n- ") + "\n"
}
