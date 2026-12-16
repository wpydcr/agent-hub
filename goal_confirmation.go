package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 只证明原话来源和顺序。同意与否及同意对象仍由执行代理判断。
type goalConfirmation struct {
	Version        int             `json:"version"`
	Tool           string          `json:"tool"`
	Transcript     string          `json:"transcript"`
	QuestionLine   int             `json:"question_line"`
	ReplyLine      int             `json:"reply_line"`
	Question       string          `json:"question"`
	Reply          string          `json:"reply"`
	QuestionRecord json.RawMessage `json:"question_record"`
	ReplyRecord    json.RawMessage `json:"reply_record"`
	GoalSHA256     string          `json:"goal_sha256,omitempty"` // 确认时 goal.md 的哈希（代理建议，用户在提问框点选推荐项后说这些都不该问；A19c 第 14 条）
}

const goalLegacyAsk = "目标确认记录来源待核。按 .agent/goal-confirmed.md 中的原话和日期查本项目原始会话，找到助手展示整理目标和其后真实用户答复，再由执行代理核对是否同意；有证据就用 agent-hub confirm-goal 迁移。不要只因旧格式再问用户。没有证据时明确报告来源待核，不假称已确认。待核完成前不继续业务。\n"
const goalInvalidAsk = "目标确认记录来源待核。.agent/state/goal-confirmation.json 无效；先查原始会话中的展示和真实用户答复，用 agent-hub confirm-goal 重新保存证据。不要把无效记录当作已确认，也不要只因格式问题让用户重答。待核完成前不继续业务。\n"

const goalChangedAsk = "goal.md 在确认后改过，需要重新确认。\n" + goalAsk

// 去 BOM、行尾统一成 LF、去首尾空白再算：CRLF 转换、PowerShell 加 BOM 不算改目标。
func goalHash(root string) string {
	b, _ := os.ReadFile(filepath.Join(root, ".agent", "goal.md"))
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	return hashOf(bytes.TrimSpace(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))))
}

func goalConfirmationPath(root string) string {
	return filepath.Join(root, ".agent", "state", "goal-confirmation.json")
}

// receipt 自带原生记录，项目搬家后不依赖旧电脑上的日志。不能防恶意手写。
func goalReminder(root string) string {
	b, err := os.ReadFile(goalConfirmationPath(root))
	if err == nil {
		var c goalConfirmation
		if json.Unmarshal(b, &c) == nil && c.Version == 1 && strings.TrimSpace(c.Transcript) != "" && c.QuestionLine > 0 && c.ReplyLine > c.QuestionLine {
			q, a, err := goalEvidence(c.Tool, c.QuestionRecord, c.ReplyRecord)
			if err == nil && q == c.Question && a == c.Reply {
				if c.GoalSHA256 == "" {
					// 旧记录没有哈希：补记当前 goal.md，不丢已有确认。写失败下次再补。
					c.GoalSHA256 = goalHash(root)
					if b, err := json.MarshalIndent(c, "", "  "); err == nil {
						writeFile(goalConfirmationPath(root), append(b, '\n'))
					}
				}
				if c.GoalSHA256 != goalHash(root) {
					return goalChangedAsk
				}
				return ""
			}
		}
		return goalInvalidAsk
	}
	if !errors.Is(err, os.ErrNotExist) {
		return goalInvalidAsk
	}
	legacy, err := os.ReadFile(filepath.Join(root, ".agent", "goal-confirmed.md"))
	if strings.TrimSpace(string(legacy)) != "" || err != nil && !errors.Is(err, os.ErrNotExist) {
		return goalLegacyAsk
	}
	return goalAsk
}

func confirmGoal(args []string, root string, out io.Writer) error {
	fs := flag.NewFlagSet("confirm-goal", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tool := fs.String("tool", "", "")
	transcript := fs.String("transcript", "", "")
	questionLine := fs.Int("question-line", 0, "")
	replyLine := fs.Int("reply-line", 0, "")
	if fs.Parse(args) != nil || fs.NArg() != 0 || (*tool != "codex" && *tool != "claude") || strings.TrimSpace(*transcript) == "" || *questionLine <= 0 || *replyLine <= *questionLine {
		return errors.New("用法：agent-hub confirm-goal --tool codex|claude --transcript <原生jsonl> --question-line N --reply-line M（M 大于 N）")
	}
	p := *transcript
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	c := goalConfirmation{Version: 1, Tool: *tool, Transcript: p, QuestionLine: *questionLine, ReplyLine: *replyLine, GoalSHA256: goalHash(root)}
	r := bufio.NewReader(f)
	for n := 1; n <= *replyLine; n++ {
		line, err := r.ReadBytes('\n')
		if n == *questionLine {
			c.QuestionRecord = append([]byte(nil), line...)
		}
		if n == *replyLine {
			c.ReplyRecord = append([]byte(nil), line...)
		}
		if err != nil && (err != io.EOF || n < *replyLine || len(line) == 0) {
			return fmt.Errorf("原生会话缺行或读取失败（第 %d 行）：%w", n, err)
		}
	}
	c.Question, c.Reply, err = goalEvidence(c.Tool, c.QuestionRecord, c.ReplyRecord)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(goalConfirmationPath(root)), 0o777); err != nil {
		return err
	}
	if err := writeFile(goalConfirmationPath(root), append(b, '\n')); err != nil {
		return err
	}
	fmt.Fprintln(out, "已保存展示与用户答复的原生来源，并绑定当前 goal.md；之后改 goal.md 要重新确认。此记录不自动判断用户是否同意；由执行代理核对原话及目标。")
	return nil
}

type codexAnswer struct {
	QuestionItemID   string `json:"questionItemId"`
	Question, Answer string
	CallID           string `json:"-"`
	Index            int    `json:"-"`
}

func (a codexAnswer) matches(callID string, index int, title string) bool {
	return a.CallID == callID && a.Index == index && a.Question == title
}

// Codex 桌面的一封回信可以同时答几次提问。逐项取出有答复的题。
func codexAnswers(body string) (answers []codexAnswer) {
	const start, end = "<send_user_message_question_reply>", "</send_user_message_question_reply>"
	body = strings.TrimSpace(body)
	if !strings.HasPrefix(body, start) || !strings.HasSuffix(body, end) || json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(body, start), end)), &answers) != nil {
		return nil
	}
	valid := answers[:0]
	for _, a := range answers {
		name := ""
		a.Index = -1 // JSON null 不改 int 的值，不能当作第 0 题。
		id := []any{&name, &a.CallID, &a.Index}
		if json.Unmarshal([]byte(a.QuestionItemID), &id) != nil || len(id) != 3 || name != "request_user_input_async" || a.CallID == "" || a.Index < 0 {
			continue
		}
		if strings.TrimSpace(a.Question) != "" && strings.TrimSpace(a.Answer) != "" {
			valid = append(valid, a)
		}
	}
	return valid
}

// 按已知平台结构取证。不用同意词表，不要求目标全文复述。
func goalEvidence(tool string, question, reply []byte) (q, a string, err error) {
	invalid := errors.New("来源无效：需要助手展示/提问记录，以及其后真实用户答复；原生提问框还须对应同一次提问")
	switch tool {
	case "codex":
		var qr, ar codexRecord
		// call_id 不能用 Go 字段名的默认映射。
		var native struct {
			Payload struct {
				Type, Name, Channel, Phase string
				CallID                     string `json:"call_id"`
				Arguments                  string
			}
		}
		if json.Unmarshal(question, &qr) != nil || json.Unmarshal(reply, &ar) != nil || json.Unmarshal(question, &native) != nil || qr.Type != "response_item" || ar.Type != "response_item" || native.Payload.Channel == "analysis" || native.Payload.Phase == "analysis" {
			return "", "", invalid
		}
		if qr.Payload.Type == "message" && qr.Payload.Role == "assistant" {
			for _, part := range qr.Payload.Content {
				if part.Type == "output_text" {
					q += part.Text
				}
			}
			a = ar.userText()
			// 原生问答封套必须走下面的对应校验，不能当普通聊天。
			if strings.HasPrefix(strings.TrimSpace(a), "<send_user_message_question_reply>") {
				return "", "", invalid
			}
		} else if native.Payload.Type == "function_call" && native.Payload.Name == "request_user_input_async" && native.Payload.CallID != "" {
			var args struct{ Questions []struct{ Title string } }
			if json.Unmarshal([]byte(native.Payload.Arguments), &args) != nil {
				return "", "", invalid
			}
			for _, answer := range codexAnswers(ar.userText()) {
				if answer.Index >= len(args.Questions) || !answer.matches(native.Payload.CallID, answer.Index, args.Questions[answer.Index].Title) {
					continue
				}
				q += answer.Question + "\n"
				a += answer.Answer + "\n"
			}
		}
	case "claude":
		var qr, ar record
		if json.Unmarshal(question, &qr) != nil || json.Unmarshal(reply, &ar) != nil || qr.Type != "assistant" || ar.Type != "user" || qr.IsSidechain || qr.IsMeta || ar.IsSidechain || !ar.userTyped(ar.said(), nil) {
			return "", "", invalid
		}
		q, a = text(qr.Message.Content), text(ar.Message.Content)
		if a == "" {
			var calls []struct {
				Type, ID, Name string
				Input          struct{ Questions []struct{ Question string } }
			}
			var results []struct {
				Type      string
				ToolUseID string `json:"tool_use_id"`
				IsError   bool   `json:"is_error"`
			}
			var result struct {
				Questions []struct{ Question string }
				Answers   map[string]string
			}
			if json.Unmarshal(qr.Message.Content, &calls) != nil || json.Unmarshal(ar.Message.Content, &results) != nil || json.Unmarshal(ar.ToolUseResult, &result) != nil {
				return "", "", invalid
			}
			q = ""
			for _, call := range calls {
				if call.Type != "tool_use" || call.Name != "AskUserQuestion" || call.ID == "" {
					continue
				}
				for _, res := range results {
					if res.Type != "tool_result" || res.ToolUseID != call.ID || res.IsError {
						continue
					}
					for _, question := range result.Questions {
						answer := result.Answers[question.Question]
						if strings.TrimSpace(answer) == "" {
							continue
						}
						matched := false
						for _, asked := range call.Input.Questions {
							if asked.Question == question.Question {
								matched = true
							}
						}
						if !matched || strings.TrimSpace(question.Question) == "" || strings.TrimSpace(answer) == "" {
							return "", "", invalid
						}
						q += question.Question + "\n"
						a += answer + "\n"
					}
				}
			}
		}
	default:
		return "", "", invalid
	}
	q, a = strings.TrimSpace(q), strings.TrimSpace(a)
	if q == "" || a == "" {
		return "", "", invalid
	}
	return q, a, nil
}
