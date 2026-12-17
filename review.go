package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const reviewHead = "# 停下复核即时摘要\n"
const reviewFileLabel = "即时材料："
const codexStopDispatch = "下一步必须用 spawn_agent 新建独立子代理，task_name 为 "

// 只准备材料。独立派发和收到结论后的实际动作仍由执行代理完成。
func review(args []string, cwd string, out io.Writer) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tool := fs.String("tool", "", "")
	transcript := fs.String("transcript", "", "")
	sid := fs.String("session", "", "")
	if fs.Parse(args) != nil || fs.NArg() != 0 || (*tool != "codex" && *tool != "claude") || *transcript == "" || !sessRE.MatchString(*sid) {
		return errors.New("用法：agent-hub review --tool codex|claude --transcript <原生jsonl> --session <原生会话ID>")
	}
	p := *transcript
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	// 只复用没有后续工作的新鲜决定。复用提示本身不算工作。
	if *tool == "codex" {
		if t, _ := codexTurnState(p, *sid); !t.acted && t.work == "" && t.check.completed && t.check.verdict == "继续" && !t.check.at.IsZero() && now().Sub(t.check.at) < reviewReuse {
			fmt.Fprintf(out, reviewReuseText, t.check.path, t.check.at.Local().Format("15:04"), int(reviewReuse.Minutes()))
			return nil
		}
	}
	evidence, sources, _, _, err := reviewScan(*tool, p, *sid)
	if err != nil {
		return err
	}
	dir := filepath.Join(hubHome(), "sessions")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	file := filepath.Join(dir, *sid+".review.md")
	sourceFile := filepath.Join(dir, *sid+".review.sources.md")
	if err := os.WriteFile(sourceFile, []byte(sources), 0o666); err != nil {
		return err
	}
	material := reviewHead + "\n完整输入来源索引：" + sourceFile + "\n先读索引，按本次委托找到原要求与相关前段工具行。最近输入不等于整个委托。\n\n" + evidence + "\n生成时间：" + now().Format(time.RFC3339Nano) + "\n原生会话：" + p + "\n平台：" + *tool + "\n"
	if *tool == "codex" {
		material += groupSaid(*sid)
		if kids := childrenText(*sid); kids != "" {
			material += "\n## 协调复核\n本会话是主会话。只核本次委托相关的子会话：对照实际反馈，看主会话能否统一答复、说明未完项及由谁跟进。动作只写协调动作：向用户报什么，让哪一路或接任者做什么，派谁核。登记、提醒、节点进度不能证明已协调。\n" + coordinatorDuty + kids
		}
	}
	if err := os.WriteFile(file, []byte(material), 0o666); err != nil {
		return err
	}
	fmt.Fprintln(out, reviewFileLabel+file)
	fmt.Fprintln(out, reviewDispatch(*tool, file, p))
	return nil
}

// 沿用原生用户来源和 Claude opener。工具字段不裁字数，保留参数、关联 ID、结果和产物路径。
func reviewEvidence(tool, transcript string) (string, string, error) {
	evidence, sources, _, _, err := reviewScan(tool, transcript, "")
	return evidence, sources, err
}

// must：停下复核清单要逐条交代的输入行（A21b12），列本轮起点以后的输入，再加上更早的停下复核最后标"未做""做不到"或"待用户"的输入（A21b12a、A21b12g），和用户说过、还没在清单里交代过的话（A21b12e，从首次带清单的复核所覆盖的这批输入算）。
// 更早的输入不全列：列进来时本轮材料里没有它的交付证据，复核就判"未做"误拦（监控会话 12-14 回放：5623、6707 等早已交付的行）。
// 只带标过未做的：12-13 那台电脑一个会话的一条要求在一次复核里标了未做，之后别的委托一到就被挤出清单，此后 15 次复核只在正文提它，最后判阻塞放行（监控会话报）。
// 起点总是一条输入：本轮没有新输入（Goal、插件续跑）时停在最近一条输入上，清单不会空。all 的值标明该行是否为本会话的用户原话。
// listFormat：清单格式随材料走（A21b12）。Claude 会话只在开始时加载角色，插件升级前开的会话拿到的是没有清单格式的旧角色，
// 复核不交清单，Stop 每轮多拦一次（本机 12-14 原生第 27255 行）。
const listFormat = "交回时第一行只写判词，第二行写动作，最后给上面每一行写一行清单：\n" +
	"- 第 N 行：已做｜证据（文件路径、命令结果或原生行号）\n- 第 N 行：未做｜缺什么\n- 第 N 行：做不到｜差什么，查明解决不了的依据\n- 第 N 行：用户说不做｜第 M 行\n- 第 N 行：已被取代｜第 M 行\n- 第 N 行：待用户｜只有用户能提供的事实或材料，或要用户确认的超范围、不可逆动作\n" +
	"判这条输入要的结果做成没有，不判有没有回了话。没全部达到就不写已做。代理自己能做的，不写待用户。有未做的行，判词写继续。第 M 行是第 N 行以后本会话用户本人撤回或改掉这项要求的话。做不到不拦交付，以后仍会列出；头一次写它，动作写现在就告诉用户。\n\n"

// stuckAfter：同一条要求标满几次未做，就把历次缺口按时间列给复核和中途复查，没有更接近就换路线（A21b12d3）。
// 8 自定：真实会话 51 段里，核过的正常做完的最长 7 次（A21b12d）。程序只列记录，不判"近了没有"：次数分不出在变好还是没变，也分不出是在等交回。
const stuckAfter = 8
const stuckHead = "## 反复未做的要求\n"

// 只叫换做法时，复核每次现想一个，自己算出最多补 9、差 70 也照派，四轮都被会话一两分钟证伪（A21b12d3）。
// 逐项填，不只给原则：只写"没有更近就换路线"时，复核把"换一段接着查"叫作换路线，三样都没写（A21b12d3 首个真实样本）。
const stuckRule = "写成：- 第 N 行：未做｜缺什么｜试过几次、留下几次、近了多少｜换什么做法、最多能补多少、怎么比。换一处接着查不算换。没试过的做法合起来也补不上差距，就标做不到。稳步接近、用户指定或只在等交回的，写不换的理由。已分派的让该路换。"

type reviewOrder struct {
	seq  int
	text string
}

// orders 是历次复核叫做的事。没有它，复核每次都当第一次叫：四个真实样本都又叫"再查一处"，也都没写出试过几次（A21b12d3）。
func stuckText(must []int, pending map[int]string, gaps map[int][]string, orders map[int][]reviewOrder) string {
	s := ""
	selected := map[int]string{}
	for _, n := range must {
		if g := gaps[n]; len(g) >= stuckAfter && strings.HasPrefix(pending[n], "未做") {
			for _, order := range orders[n] {
				selected[order.seq] = order.text
			}
			s += fmt.Sprintf("- 第 %d 行已标 %d 次未做。最近 5 次的缺口，从旧到新：%s\n", n, len(g), strings.Join(g[len(g)-5:], " → "))
		}
	}
	if s == "" {
		return ""
	}
	seq := slices.Sorted(maps.Keys(selected))
	if len(seq) > 0 {
		var last []string
		for _, i := range seq[max(0, len(seq)-5):] {
			last = append(last, selected[i])
		}
		s += fmt.Sprintf("最近 %d 次复核叫做的事，从旧到新：\n- %s\n", len(last), strings.Join(last, "\n- "))
	}
	return stuckHead + "\n" + s + stuckRule + "\n\n"
}

var actionRE = regexp.MustCompile(`(?m)^[\s#*-]*(?:接下来的)?(?:具体)?动作`)

// 中途复查用上次停下复核留下的同一节，不重扫记录。
func lastStuck(sid string) string {
	b, _ := os.ReadFile(filepath.Join(hubHome(), "sessions", sid+".review.md"))
	// 只认清单紧接的程序段。助手答复里也可能引用同名标题。
	_, rest, ok := strings.Cut(string(b), listFormat)
	s, found := strings.CutPrefix(rest, stuckHead)
	if !ok || !found {
		return ""
	}
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n\n")
	return "\n" + stuckHead + "取自上次停下复核的材料，之后做成的不算。\n" + s + "\n"
}

func reviewScan(tool, transcript, sid string) (string, string, []int, map[int]bool, error) {
	return scanReview(tool, transcript, sid, nil, 0)
}

func noticeRecord(line []byte) bool {
	for _, token := range []string{`"agent_message"`, `"user"`, `"create_thread"`, `"send_message_to_thread"`, `"automation_run"`, `"task_complete"`, "agent_hub_checker_stop__"} {
		if bytes.Contains(line, []byte(token)) {
			return true
		}
	}
	return false
}

// 钩子只取已核实的提醒，和生成复核材料走同一本账。
func scanReview(tool, transcript, sid string, notices map[int]cannotItem, limit int64) (string, string, []int, map[int]bool, error) {
	fail := func(err error) (string, string, []int, map[int]bool, error) { return "", "", nil, nil, err }
	f, err := os.Open(transcript)
	if err != nil {
		return fail(err)
	}
	children := reportingThreads(sid)
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	// 固定本次字节边界。复核期间的追加不属于这次快照。
	if notices == nil {
		limit = stat.Size()
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, limit), 1<<20)
	meta := map[string]bool{}
	if tool == "claude" {
		meta = metaSetReader(io.NewSectionReader(f, 0, stat.Size()))
	}
	var records, sources, checks strings.Builder
	start, src, end := 0, 0, 0 // start：本轮起点；src：来源索引当前一段的起点
	lastInput, lastKind := "", ""
	previousAnswer, replyTo := 0, 0
	human := false
	var inputs []int
	// 同一对话会穿插多个定时任务。原话仍进来源索引，清单和销项按委托隔离。
	var scope, checkScope string
	owner := map[int]string{}
	all, pending, gaps := map[int]bool{}, map[int]string{}, map[int][]string{}
	orders := map[int][]reviewOrder{}
	seq := 0
	var check stopCheck
	seen := reviewPaths{}
	var claude claudeReview
	// known 是生成那份材料时已有的输入。复核进行中来的新输入不清掉在跑的复核，也不能倒过来当撤回依据
	// （A21b12c：一个会话 72 次复核里 35 次中途来了新输入，标法全丢）。
	// 用首次带清单的复核前、这批输入之前的答复划分旧历史。
	// 取最后一条输入作界线会漏掉首次复核前连发的中间几句。
	ledger, knownFloor := -1, 0
	// final_answer 可能被 Stop 拦下。只有完成事件能让旧答复成为历史分界。
	completed, floor := 0, 0
	var known map[int]bool
	ask := func() {
		known, knownFloor, checkScope = maps.Clone(all), floor, scope
		maps.DeleteFunc(known, func(n int, _ bool) bool { return owner[n] != scope })
	}
	var offset int64
	applyReply := func(reply string) {
		if reply == "" {
			return
		}
		marks := recordMarks(reply, known, pending, gaps)
		if notices != nil {
			applyCannot(notices, marks, gaps, offset)
			return
		}
		for n := range marks {
			if len(gaps[n]) == 0 {
				delete(orders, n)
			}
		}
		if _, rest, _ := strings.Cut(strings.TrimSpace(reply), "\n"); listVerdict(reply) == "继续" {
			// 复核不总按顺序写：本机 23 份真实判词里，6 份先写清单，3 份先写依据。去掉清单行，从写"动作"处取，没有就取开头。
			rest = listRE.ReplaceAllString(rest, "")
			if at := actionRE.FindStringIndex(rest); at != nil {
				rest = rest[at[0]:]
			}
			if s := strings.Join(strings.Fields(rest), " "); s != "" {
				seq++
				order := reviewOrder{seq, cut(s, 120)}
				for n, mark := range marks {
					if strings.HasPrefix(mark, "未做｜") {
						old := orders[n]
						orders[n] = append(old[max(0, len(old)-4):], order)
					}
				}
			}
		}
		if checkScope == "" && ledger < 0 && listRE.MatchString(reply) {
			ledger = knownFloor
		}
	}
	// Codex 桌面已弹给用户、没有答复封套的提问（A21b12f）。不随新输入清空。
	type openAsk struct {
		id    string
		index int
		line  int
		title string
	}
	var asks []openAsk
	relaySeen := map[string]bool{} // 同一句每次投递都被抓，只在首次列（A21b5g2）
	writeSource := func(lastLine int) {
		// 历次调度经常重复同一段委托。只收当前调度和仍有欠项的旧调度。
		if src == 0 || owner[src] != "" && lastLine < end && pending[src] == "" {
			return
		}
		fmt.Fprintf(&sources, "## %s\n\n输入源行：第 %d 行\n", lastKind, src)
		if replyTo > 0 && owner[src] == "" {
			fmt.Fprintf(&sources, "此前助手答复：第 %d 行。用户承接这条答复时回查原文，区分已指出的问题和代理建议。\n", replyTo)
		}
		if src < lastLine {
			fmt.Fprintf(&sources, "后续原生记录：第 %d–%d 行\n", src+1, lastLine)
		} else {
			fmt.Fprintln(&sources, "后续原生记录：无")
		}
		fmt.Fprintf(&sources, "\n%s\n\n", lastInput)
	}
	for n := 1; ; n++ {
		line, readErr := r.ReadBytes('\n')
		if len(line) > 0 {
			end = n
		}
		offset += int64(len(line))
		// 提醒只需输入、复核派发与交回、结束事件。跳过长工具输出，候选仍按原生结构核验。
		if notices != nil && readErr == nil && !noticeRecord(line) {
			continue
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var e record
			if err := json.Unmarshal(line, &e); err != nil {
				return fail(fmt.Errorf("原生会话第 %d 行无效：%w", n, err))
			}
			if !e.IsSidechain {
				open := ""
				direct := false
				job := ""
				kind := "用户原话"
				if tool == "codex" && e.Type == "response_item" {
					var c codexRecord
					if err := json.Unmarshal(line, &c); err != nil {
						return fail(err)
					}
					c.Line = n
					check.receive(c)
					// 单独给出检查者的回信和出处，不当作用户输入或本次放行决定。
					if msg := c.finalReplyToRoot(); msg != "" {
						if role, _ := codexRole(c.Payload.Author); role == "checker" {
							fmt.Fprintf(&checks, "- 第 %d 行 %s：%s\n", n, c.Payload.Author, cut(strings.Join(strings.Fields(msg), " "), 500))
						}
					}
					if e.Payload.Type == "message" && e.Payload.Role == "user" || e.Payload.Type == "agent_message" {
						var delegated bool
						open, delegated = c.workOpener()
						kind = "人类原话"
						if delegated {
							kind = "父代理委派来源（正文加密不可读）"
						} else if open != "" {
							direct = true
							open = c.userTextRaw()
							for _, a := range codexAnswers(open) {
								asks = slices.DeleteFunc(asks, func(q openAsk) bool { return a.matches(q.id, q.index, q.title) })
							}
						}
					} else if e.Payload.Type == "function_call_output" {
						// 主会话用 create_thread、send_message_to_thread 转来的消息（A20e）：只收这类转话的子会话原先找不到起点。
						// 带抓取的用户原话时 kind 不含"委派"，human 为真，不出"本会话没有人类原话出处"。
						if c.followUp(children) {
							// 不列进清单，本轮仍从最近一条要求算起。
						} else if job, open = c.scheduled(); job != "" {
							kind = "定时任务（委派来源）"
						} else if input, users := c.relayed(); input != "" || len(users) > 0 {
							from := c.relaySource()
							open = fmt.Sprintf("第 %d 行 %s %s\n会话 %s 发来，转述，不是用户原话：\n%s", n, c.Timestamp, c.Payload.Name, from, input)
							kind = "别的会话转话（委派来源）"
							var fresh []string
							for _, u := range users {
								if !relaySeen[u] {
									relaySeen[u], fresh = true, append(fresh, u)
								}
							}
							if len(users) > 0 {
								kind = "别的会话转话，含投递时抓取的用户原话"
								list := "：\n- " + strings.Join(fresh, "\n- ")
								if len(fresh) == 0 {
									list = "：与前面投递已列的相同，不再列。"
								}
								open += fmt.Sprintf("\n\n平台投递时从发送方会话 %s 抓取的用户原话，不晚于 %s 说的（不是本线程里人打的字；投递之后的指令和变更可能缺失）", from, c.Timestamp) + list
							}
						}
					}
				} else if tool == "codex" && e.Type == "event_msg" && e.Payload.Type == "task_complete" {
					if notices != nil {
						finishCannot(notices)
					}
					var end codexRecord
					if scope == "" && json.Unmarshal(line, &end) == nil && end.Payload.LastAgentMessage != "" && end.childErrorKind() == "" {
						completed = n
					}
				} else if tool == "codex" && e.Type == "event_msg" && e.Payload.Type == "item_completed" {
					var shown struct {
						Payload struct {
							Item struct {
								Type, ID, Delivery string
								Questions          []struct{ Title string }
							}
						}
					}
					json.Unmarshal(line, &shown)
					if item := shown.Payload.Item; item.Type == "AgentMessage" && item.Delivery == "async" {
						for i, q := range item.Questions {
							owner[n] = scope
							asks = append(asks, openAsk{item.ID, i, n, q.Title})
						}
					}
				} else if tool == "claude" && e.Type == "user" {
					// 已送入的真实消息才开始本轮。同文消息也各自开启一轮，排队不代表已送入。
					var delegated bool
					open, delegated = opener(e, e.said(), meta)
					direct = !delegated
					if delegated {
						kind = "委派方 opener 原文"
					} else if open != "" && text(e.Message.Content) != "" {
						open = textRaw(e.Message.Content)
					}
					if e.Queued && !delegated {
						kind = "用户原话（回合中途送入）"
					} else if e.Queued {
						kind = "委派方 opener 原文（回合中途送入）"
					}
				}
				if open != "" {
					human = human || !strings.Contains(kind, "委派")
					scope, owner[n] = job, job
					inputs = append(inputs, n)
					all[n] = direct
					writeSource(n - 1)
					src = n
					lastInput, lastKind = open, kind
					// 回合中途的消息只进来源索引，不清主材料：清了会丢掉它之前动手的记录（A21b5f）
					if !e.Queued || start == 0 {
						replyTo, floor = previousAnswer, completed
						start = n
						records.Reset()
						checks.Reset()
					}
				}
				if visible := reviewVisibleText(tool, e); start > 0 && strings.TrimSpace(visible) != "" {
					if tool == "codex" {
						var msg struct{ Payload struct{ Phase string } }
						if json.Unmarshal(line, &msg) == nil && msg.Payload.Phase == "final_answer" {
							previousAnswer = n
						}
					} else if tool == "claude" && e.Type == "assistant" && claude.agent == "" {
						// Claude 复核派出后的正文也可能是被拦的草稿。
						completed = n
					}
					fmt.Fprintf(&records, "### 第 %d 行：助手可见原文\n\n%s\n\n", n, visible)
				}
				path := check.path
				selected := reviewToolRecord(tool, e, line, sid, &check, seen)
				if check.path != path {
					ask()
				}
				if notices == nil && start > 0 && len(selected) > 0 && job == "" {
					fmt.Fprintf(&records, "### 第 %d 行\n\n本条结构化退出码：%s\n\n", n, reviewExitCode(selected))
					// 缩进的原生 JSON 不会被工具输出中的 Markdown 围栏截断。
					fmt.Fprintf(&records, "    %s\n\n", bytes.TrimRight(selected, "\r\n"))
				}
				reply, reviewed := "", false
				if tool == "claude" {
					reply, reviewed = claude.receive(e, transcript, sid)
				} else if check.completed && check.reply != "" {
					if check.verdict == "继续" || check.reason() == "" {
						reply = check.reply
					}
					check = stopCheck{}
				}
				applyReply(reply)
				if reviewed {
					ask()
				}
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return fail(readErr)
			}
			break
		}
	}
	if notices != nil {
		return "", "", nil, nil, nil
	}
	if start == 0 {
		return fail(errors.New("未找到真实用户或已有 opener 确定的输入起点；未生成即时材料"))
	}
	applyReply(claude.reply(transcript, ""))
	if ledger < 0 {
		ledger = floor
	}
	inputs = slices.DeleteFunc(inputs, func(n int) bool {
		return owner[n] != scope || scope != "" && n < start && pending[n] == ""
	})
	maps.DeleteFunc(all, func(n int, _ bool) bool { return owner[n] != scope })
	must := reviewInputs(inputs, start, ledger, all, pending, gaps)
	writeSource(end)
	boundary := fmt.Sprintf("快照末行：第 %d 行。原生会话后续追加不属于本次材料。\n", end)
	checkIndex := ""
	if checks.Len() > 0 {
		checkIndex = "\n## 最近输入后的检查者回信摘录（仅作证据线索）\n\n" + checks.String() + "\n"
	}
	noHuman := ""
	if !human {
		noHuman = "本会话没有人类原话出处：下列输入都来自委派方。归给用户的说法在这里找不到用户本人的动作，判无出处，往上游追。\n"
	}
	sourceIndex := "# 完整输入来源\n\n原生会话：" + transcript + "\n" + boundary + noHuman + "\n以下是全部真实用户/opener 输入，保留原文和源行。范围按相邻输入分段，不判断哪条是新任务。按本次委托补核相关前段原生记录；索引不复制全会话工具输出。\n\n" + sources.String()
	latest := ""
	if strings.HasPrefix(lastKind, "父代理委派来源") {
		latest = "\n## 原生委派来源\n\n" + lastInput + "\n"
	}
	carried := ""
	if len(must) > 0 && must[0] < start {
		carried = "早于本轮起点的行，是本会话最早那条输入（还没在清单里交代过），用户说过、还没在清单里交代过的话，或更早的停下复核标了未做、做不到或待用户，之后没解决的；按来源索引和原生记录核它现在做成没有。\n\n"
	}
	last := ""
	for _, n := range must {
		if pending[n] != "" {
			last += fmt.Sprintf("- 第 %d 行上次标%s\n", n, pending[n])
		} else if len(gaps[n]) >= stuckAfter {
			last += fmt.Sprintf("- 第 %d 行标过 %d 次未做，上次标已做。对着原话再独立核一遍，不沿用上次的结论\n", n, len(gaps[n]))
		}
	}
	if last != "" {
		last += "上次没做成、这次改标已做或做不到的，写出上次以后的哪条新证据补上了它。没有新证据，仍标未做。\n\n"
	}
	// 提问原来只埋在长记录里，复核没看到，把要用户放行才能测的要求标成已做（A21b12f）。
	// 只说没有封套，不说用户没答：用户常另外打字答。
	open := ""
	for _, q := range asks {
		if owner[q.line] != scope {
			continue
		}
		var later []int
		for _, n := range inputs {
			if n > q.line && all[n] {
				later = append(later, n)
			}
		}
		said := "之后用户没说过话"
		if len(later) > 0 {
			said = "之后用户打的字在第 " + lineList(later) + " 行"
		}
		open += fmt.Sprintf("- 第 %d 行问：%s（%s）\n", q.line, strings.Join(strings.Fields(q.title), " "), said)
	}
	if open != "" {
		open = "已弹给用户、没有提问框答复的提问：\n" + open + "用户在那之后打字答过的，按那句核。没答又确实要用户同意或提供的，它管到的输入标待用户。\n\n"
	}
	list := "## 停下复核清单要逐条交代的输入\n\n第 " + lineList(must) + " 行（原文见来源索引）。\n\n" + carried + last + open + listFormat
	return boundary + list + stuckText(must, pending, gaps, orders) + checkIndex + fmt.Sprintf("最近输入之后的原生范围：第 %d–%d 行。以下保留助手可见原文、工具参数、结果及源行。完整原要求见来源索引。成败不按输出关键词推断；退出码只代表该命令，不能证明用户结果。\n\n## 最近输入之后的原生记录\n\n%s", start, end, &records) + latest, sourceIndex, must, all, nil
}

func lineList(lines []int) string {
	return strings.ReplaceAll(strings.Trim(fmt.Sprint(lines), "[]"), " ", "、")
}

// Claude SubagentStart，只注册给 agent-hub:checker（hooks.json 的 matcher）。
// 实测 2.1.331：输入的 transcript_path 是根会话的记录，子代理再派 checker 时也是根会话；输入里没有派活说明。
// 开工检查据此核派活说明里归给用户的说法，不只读父代理的转述（A21b16）。
func checkerStart(in io.Reader, out io.Writer) error {
	var h struct {
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
	}
	raw, _ := io.ReadAll(in)
	json.Unmarshal(raw, &h)
	text := "[agent-hub 用户本人的记录] 钩子没拿到父会话记录。派活说明里归给用户的说法无出处可核，往上游追。\n"
	if sessRE.MatchString(h.SessionID) && h.Transcript != "" {
		text = "[agent-hub 用户本人的记录] 原生会话记录：" + h.Transcript + "\n"
		_, sources, err := reviewEvidence("claude", h.Transcript)
		file := filepath.Join(hubHome(), "sessions", h.SessionID+".start.sources.md")
		if err == nil {
			err = os.MkdirAll(filepath.Dir(file), 0o777)
		}
		if err == nil {
			err = os.WriteFile(file, []byte(sources), 0o666)
		}
		if err != nil {
			text += "来源索引没生成：" + err.Error() + "。直接读原生记录核；找不到用户本人的动作，判无出处，往上游追。\n"
		} else {
			text += "来源索引：" + file + "\n"
		}
		// 手机发来的消息排队记录没有正文，提示钩子运行时它还没写进记录，摘要会漏（A21b5g）。checker 启动时按现在的记录重写。
		dg := filepath.Join(hubHome(), "sessions", h.SessionID+".digest.md")
		if _, err := os.Stat(dg); err == nil {
			if d := digest(h.Transcript); d != "" {
				writeDigest(dg, h.SessionID, d)
			}
		}
	}
	return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "SubagentStart", "additionalContext": text}})
}

// 只取助手可见文字，不复制 reasoning、thinking 或其他私有内容。
func reviewVisibleText(tool string, e record) string {
	raw := e.Message.Content
	want := "text"
	if tool == "codex" {
		if e.Type != "response_item" || e.Payload.Type != "message" || e.Payload.Role != "assistant" {
			return ""
		}
		raw, want = e.Payload.Content, "output_text"
	} else if e.Type != "assistant" {
		return ""
	}
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain
	}
	var parts []struct{ Type, Text string }
	json.Unmarshal(raw, &parts)
	var visible []string
	for _, p := range parts {
		if p.Type == want {
			visible = append(visible, p.Text)
		}
	}
	return strings.Join(visible, "\n")
}

func reviewToolRecord(tool string, e record, line []byte, sid string, check *stopCheck, seen reviewPaths) []byte {
	if tool == "codex" {
		if e.Type == "response_item" {
			switch e.Payload.Type {
			case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
				return line
			}
		}
		if e.Type == "event_msg" && e.Payload.Type == "item_completed" {
			var native struct {
				Payload struct{ Item codexStopItem }
			}
			json.Unmarshal(line, &native)
			item := native.Payload.Item
			switch item.Type {
			case "CommandExecution", "McpToolCall":
				if reviewed, path := seen.accept(item, sid); reviewed {
					*check = stopCheck{path: path}
				} else if item.Type == "McpToolCall" {
					return nil
				}
			case "SubAgentActivity":
				check.activity(item, e.Timestamp)
			default:
				if item.Type != "FileChange" {
					return nil
				}
			}
			return line
		}
		return nil
	}
	if e.Type != "assistant" && e.Type != "user" {
		return nil
	}
	var parts []json.RawMessage
	json.Unmarshal(e.Message.Content, &parts)
	var selected []json.RawMessage
	for _, part := range parts {
		var block struct{ Type string }
		json.Unmarshal(part, &block)
		if block.Type == "tool_use" || block.Type == "tool_result" {
			selected = append(selected, part)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	native := map[string]any{"type": e.Type, "timestamp": e.Timestamp, "message": map[string]any{"content": selected}}
	if len(e.ToolUseResult) > 0 {
		native["toolUseResult"] = e.ToolUseResult
	}
	data, _ := json.Marshal(native)
	return data
}

// 只读取已观察到的原生结构。不在 stdout、命令正文或任意嵌套 JSON 中搜退出码。
func reviewExitCode(line []byte) string {
	var e struct {
		Type    string
		Payload struct {
			Type   string
			Output json.RawMessage
			Item   struct {
				Type     string
				ExitCode *int `json:"exit_code"`
			}
		}
	}
	json.Unmarshal(line, &e)
	if e.Type == "event_msg" && e.Payload.Type == "item_completed" && e.Payload.Item.Type == "CommandExecution" && e.Payload.Item.ExitCode != nil {
		return fmt.Sprint(*e.Payload.Item.ExitCode)
	}
	if e.Type == "response_item" && e.Payload.Type == "function_call_output" {
		var output string
		if json.Unmarshal(e.Payload.Output, &output) == nil {
			var result struct {
				ExitCode *int `json:"exit_code"`
			}
			if json.Unmarshal([]byte(output), &result) == nil && result.ExitCode != nil {
				return fmt.Sprint(*result.ExitCode)
			}
		}
	}
	return "未知（没有可用的原生结构化退出码；核对原记录，不据文字猜成功）"
}

// 判继续后的动作说明：旧句"先完成缺项，重新复核"让 Codex 会话每出一个阶段结论就重跑复核，那台电脑 96c3 同一轮 47 分钟跑 7 次（A21b2c1e）。
// 自定：96c3 判继续后重跑间隔 1–11 分钟（监控转述那台电脑原生记录），取过这个范围的整数
const reviewReuse = 15 * time.Minute
const reviewReusePrefix = "本轮 %s 的检查仍有效。"
const continueOrder = "判为继续时，先核对最新要求，再做复核动作里排第一的那件。已完成、有证据做不到、已有人接手或需等待外部条件时，先做其余可推进的事。"
const reviewReuseText = reviewReusePrefix + "%s 判了继续，尚无新结果。本次不生成材料，也不派复核。" + continueOrder + "新增工作后可立即复核，原地重复调用最多复用 %d 分钟。\n"

// 复核按要求排出先后，这里原来只说"接着做清单里标未做的事"：判词先指最大的一段，会话先做了后面的（A21b12d1）。
func reviewDispatch(tool, file, transcript string) string {
	if tool == "codex" {
		return codexStopDispatch + codexCheckName("agent_hub_checker_stop") + "，fork_turns 为 none。用本次生成的名字，不用 followup_task 复用旧核查。派活说明写：" + codexCheckerPrompt("停下复核", file) + "。本命令没有派发。等该检查者最终交回。" + continueOrder + "中途不重跑复核：写节点、报阶段结论都不算做完。清单里标未做的事做成了，或者不是因为等子会话而要结束这一轮时，再运行本命令复核。仅判为交付且结果核实后才结束委托和完成 Goal。正常回复用户，不以一行核对代替答复。"
	}
	return "下一步必须派独立的 agent-hub:checker，派活说明写：停下复核，摘要文件 " + file + "。本命令没有派发。" + claudeWaitText(transcript) + "父代理按结论执行。" + continueOrder + "中途不重跑复核。最后正常回复用户，不以一行核对代替答复。"
}

// 启动协议自带同源角色入口。宿主漏送 SubagentStart 时，仍按当前规范执行。
func codexCheckerPrompt(mode, file string) string {
	exe, err := os.Executable()
	if err != nil {
		return "角色入口不可用：" + err.Error()
	}
	role := filepath.Join(filepath.Dir(filepath.Dir(exe)), "agents", "checker.md")
	return "执行独立核查任务。先读取角色文件 " + role + "，按其中“" + mode + "”一节执行；再读取本次即时材料 " + file
}

func reviewReminder(tool, sid, transcript string) string {
	if !sessRE.MatchString(sid) || transcript == "" {
		return ""
	}
	command, err := reviewCommand(tool, sid, transcript)
	if err != nil {
		return "交付前复核入口不可用：" + err.Error() + "\n"
	}
	// 条件与 Stop 的甲、乙同一判据；定时空查的例外只管会话自己派的，Stop 照旧（A21a5g）；没接入项目的会话也一样（A21b2c1a）
	return "[agent-hub 交付前复核] 这一轮改了文件、跑了命令，或结尾要向用户提问，结束前在 " + shellName + " 运行 `" + command + "`，按输出做。没接入项目的也一样。定时检查没改东西、没新情况的不用。\n"
}

// 本会话的 review 命令（按运行平台的 shell 写）。结束拦截（stop_hook.go）也用它。
func reviewCommand(tool, sid, transcript string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return shellCall(exe) + " review --tool " + tool + " --transcript " + shellQuote(transcript) + " --session " + shellQuote(sid), nil
}

// 程序给代理的命令按运行平台写：Windows 上代理用 PowerShell，其他系统用 sh 一类的 shell。
var shellName = map[bool]string{true: "PowerShell", false: "shell"}[runtime.GOOS == "windows"]

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// PowerShell 要 & 才把引号里的路径当命令运行；sh 直接写引号里的路径。
func shellCall(path string) string {
	if runtime.GOOS == "windows" {
		return "& " + shellQuote(path)
	}
	return shellQuote(path)
}
