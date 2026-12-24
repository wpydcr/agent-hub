package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// 会话目标（A18c）：每个有人用的会话，都把目标写给用户认一次。
// 项目目标（goal.md）只认一次，之后的会话都不再问；没接入项目的会话从来不问。所以每个会话另认一次。
// 复查和复核都拿它比：没有它，只能从最近几句话猜，评语会顶掉目标。
// 两处拦：第一次改产出文件或派干活的代理以前（goalCheck）；停下时在干活却还没写过（goalStop）。
// 只有第一处时，动过手的会话全放行，用户一直在用的正是这种。
// 已知上限：Codex 第一处只拦 apply_patch；Claude 只用外部工具干活的，停下时认不出。
const (
	goalDenyMark = "[agent-hub 会话目标]"
	// 认这一段靠开头两个 🎯：用户用哪种语言都一样，平常的答复也不会这样开头（一个 🎯 常被拿来当小标题）
	goalHow = "以“🎯🎯 本会话目标：”开头，🎯🎯 不变，其余用他的语言：他最后要拿到什么、给谁用、做到什么样他才会收下、他限定了什么、你替他默认了什么。按他从头说过的话写，用他的原词，不写做法，300 字以内。最后问他对不对。"

	goalDeny = goalDenyMark + " 没执行。本会话还没跟用户对过目标。先用只读工具弄清，再给用户写一段，" + goalHow + "能查到的自己查，不列问题清单。写完结束本轮等他答。他同时问了别的，先答那个。项目目标也没确认的，合成这一次问。他答了就开工；有更正，照更正重写这一段就开工，不再问第二次。"
	goalLate = goalDenyMark + " 本会话还没跟用户对过目标。"
	// 走到这两句时已不用复核。不写明，它会为末尾那一问再派一次，他要多等几分钟才看得到这一段。
	// Claude 的答复不带工具调用时原样显示；Codex 一轮结束后只露出最后一条
	goalLateClaude = goalLate + "不再复核。刚才的答复他看得到，不重发。接着只写一段，" + goalHow
	goalLateCodex  = goalLate + "不再复核。答复照常写完整，最后加一段，" + goalHow
	// 先写再办：复核时就有目标可比
	goalLateToo = goalLate + "先写一段再办上面的，最后的答复末尾带上它，" + goalHow
	goalNowText = "[agent-hub] 你写给用户的目标，做事和复核都拿它比：\n%s\n他更正、改要求或另派新活，才在答复里重写这一段，不再问对不对。评语、追问不改它。\n"
)

var goalSaid = regexp.MustCompile(`(?m)^[\s>#*_-]*(?:🎯🎯|(?:🎯 *)?本会话目标[*_ \t]*(?:[：:]|\r?$))`)

const goalMax = 1000 // 自定，无出处：只防整篇答复被当成目标

// 写给用户的那一段。叫它写在答复末尾，所以从最后一处取到结尾：按空行断，分条写的只剩头一条
func goalText(s string) string {
	at := goalSaid.FindAllStringIndex(s, -1)
	if at == nil {
		return ""
	}
	return cut(strings.TrimSpace(s[at[len(at)-1][0]:]), goalMax)
}

// 写在提问框里的，答过才算写给他看过：被钩子或他拒掉的提问框没有回答。他的回答跟在后面
func goalBoxed(tool, said string) (goal string) {
	if tool == "claude" && strings.HasPrefix(said, askedBox) {
		return goalText(strings.ReplaceAll(said, askedBox, "\n"))
	}
	for _, a := range codexAnswers(said) {
		goal = cmp.Or(goalText(a.Question+"\n回答："+a.Answer), goal)
	}
	return goal
}

// 程序自己的 <会话>.goal.json
type goalState struct {
	Settled  bool   // 动手不用再拦
	Denials  int    // 只给 Codex 用：它拒绝后的记录形状没核过。DeniedAt 是最后一次拦时记录有几行
	DeniedAt int    `json:",omitempty"`
	Goal     string `json:",omitempty"` // 最新写给用户的那一段
	Answer   string `json:",omitempty"` // 他看到以后说的，封顶 ctxMax
	Round    int    `json:",omitempty"` // 头一次写给他的那一轮；-1 是停下以前就写过
	Asked    []int  `json:",omitempty"` // 停下时最近叫它写的那一轮
}

func goalFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".goal.json") }

func readGoalState(sid string) (st goalState) {
	if sessRE.MatchString(sid) {
		b, _ := os.ReadFile(goalFile(sid))
		json.Unmarshal(b, &st)
	}
	return st
}

func (st goalState) write(sid string) error {
	b, _ := json.Marshal(st)
	os.MkdirAll(filepath.Dir(goalFile(sid)), 0o777)
	return writeFile(goalFile(sid), b)
}

// 按 Esc、打斜杠命令不是在答目标
var notAnswer = regexp.MustCompile(`^(?:\[Request interrupted|<command-|<local-command)`)

// 只查只答的代理，派它们不算动手
var lookOnly = map[string]bool{"Explore": true, "Plan": true, "web-fetch": true, "claude-code-guide": true}

// 动手前最多拦这么多次，不管写没写，免得会话卡住。自定，无出处。
// 停下时每轮叫一次，直到写给他：叫了以后那一轮可能被打断，按次数封顶他就再也看不到
const goalDenials = 2

type sessionGoal struct {
	settled                 bool // 动手不用再拦：对过了、已经动过手，或没人可问
	worked                  bool // 改过产出文件、派过干活的代理
	boxed                   bool // 目标写在提问框里
	denials, deniedAt       int  // 被拦几次，最后一次在第几行
	line                    int  // 读到第几行，只给 Codex 用
	said, answer, rewritten string
	saidAt, answerAt        int
	opened                  bool
	refused                 string            // 上次被拦的那条消息
	acts                    map[string]string // 动手的工具调用和它所在的消息
	cwd                     string            // Codex 会话的工作目录
}

func (g *sessionGoal) statement(n int, s string) {
	switch {
	case !goalSaid.MatchString(s):
	case g.answer == "":
		g.said, g.saidAt = s, n
	default:
		g.rewritten = s
	}
}

func (g *sessionGoal) box(n int, goal string) {
	g.boxed = g.boxed || goal != ""
	g.statement(n, goal)
}

// 无人值守、定时开的一句，没人可问。桌面会话里起的 claude -p 继承桌面的 entrypoint，要看 turnOrigin
var unattended = regexp.MustCompile(`"entrypoint":"sdk|"turnOrigin":"sdk"|"turnOrigin":"scheduled"`)

func (e record) nobody(line []byte) bool { return e.Origin.Kind != "human" && unattended.Match(line) }

// 开一轮的话。from：别的会话、父代理或定时任务派来的，目标由派的人给
func (g *sessionGoal) open(n int, s string, from bool) {
	g.settled = g.settled || from && !g.opened
	g.opened = true
	if !from && g.said != "" && g.answer == "" && !notAnswer.MatchString(s) {
		g.answer, g.answerAt, g.settled = s, n, true
	}
}

var patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+?)\r?$`)

// 派干活的代理，或改产出文件
func goalAct(name string, input json.RawMessage, cwd string) bool {
	var in struct {
		FilePath string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		Agent    string `json:"subagent_type"`
		Command  string
		Input    string
	}
	json.Unmarshal(input, &in)
	var files []string
	switch name {
	case "Agent":
		return !lookOnly[in.Agent] && !strings.HasPrefix(in.Agent, "agent-hub:")
	case "Bash":
		files = catFiles(in.Command, cwd)
	case "apply_patch":
		for _, m := range patchFile.FindAllStringSubmatch(in.Command+"\n"+in.Input, -1) {
			if !filepath.IsAbs(m[1]) {
				m[1] = filepath.Join(cwd, m[1])
			}
			files = append(files, m[1])
		}
	case "Write", "Edit", "NotebookEdit":
		files = []string{in.FilePath + in.Notebook}
	}
	return slices.ContainsFunc(files, func(f string) bool { return f != "" && !notOutput(f, cwd) })
}

func (g *sessionGoal) claude(n int, line []byte, e record) {
	switch e.Type {
	case "user":
		// 续接摘要开头的是旧会话
		g.settled = g.settled || !g.opened && (e.IsCompactSummary || e.nobody(line))
		if s, from := opener(e, e.said(), nil); s != "" {
			g.box(n, goalBoxed("claude", s))
			g.open(n, s, from)
		}
		var failed string
		bad := json.Unmarshal(e.ToolUseResult, &failed) == nil
		var parts []struct {
			ID string `json:"tool_use_id"`
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			from := g.acts[p.ID]
			switch {
			case from == "":
			case !bad:
				g.settled, g.worked = true, true
			// 同一条消息里并行的几个调用算一次。记录里调用和结果是交错的，只能按消息号认
			case strings.Contains(failed, goalDenyMark):
				if g.deniedAt = n; from != g.refused {
					g.denials, g.refused = g.denials+1, from
				}
			}
		}
	case "assistant":
		var msg struct{ Message struct{ ID string } }
		json.Unmarshal(line, &msg)
		g.statement(n, text(e.Message.Content))
		var parts []struct {
			Type, ID, Name string
			Input          json.RawMessage
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			// 用户批准了计划，也是对过
			if p.Name == "ExitPlanMode" || goalAct(p.Name, p.Input, e.Cwd) {
				if g.acts == nil {
					g.acts = map[string]string{}
				}
				g.acts[p.ID] = cmp.Or(msg.Message.ID, p.ID)
			}
		}
	}
}

func (g *sessionGoal) codex(e codexRecord) {
	g.line = e.Line
	g.statement(e.Line, e.assistantText())
	if e.opensRound() {
		s := e.userText()
		g.box(e.Line, goalBoxed("codex", s))
		g.open(e.Line, s, s == "")
	}
	for p := range e.Payload.Item.Changes {
		if !notOutput(p, g.cwd) {
			g.settled, g.worked = true, true
		}
	}
}

// 只问一件事时，enough 一成立就停。会话记录读不了当不用问，免得每次都拦。
func readGoal(tool, transcript string, enough func(sessionGoal) bool) (g sessionGoal) {
	fh, err := os.Open(transcript)
	if err != nil {
		return sessionGoal{settled: true}
	}
	defer fh.Close()
	if tool == "codex" {
		var first struct {
			Payload struct {
				Originator, Cwd string
				Parent          string `json:"parent_thread_id"`
			}
		}
		line, _ := bufio.NewReader(fh).ReadBytes('\n')
		json.Unmarshal(line, &first)
		g.cwd = first.Payload.Cwd
		// codex exec 没人答；子代理的目标由派的人给
		g.settled = strings.Contains(first.Payload.Originator, "exec") || first.Payload.Parent != ""
		if enough == nil || !enough(g) {
			readCodex(transcript, g.codex)
		}
		return g
	}
	for n, line := range lines(fh, claudeSkip, &err) {
		var e record
		if e.UnmarshalJSON(line) == nil && !e.IsSidechain {
			g.claude(n, line, e)
		}
		if enough != nil && enough(g) {
			break
		}
	}
	return g
}

// 中途复查、停下复核的材料开头。要怎么比写在这里，拿旧角色说明的复核也看得到。
func (g sessionGoal) section(sid string) string {
	var b strings.Builder
	if goal := readGoalState(sid).Goal; g.said == "" && goal != "" { // Codex 换了新的记录文件，目标写在旧的那份里
		fmt.Fprintf(&b, "会话早先写给他的：\n%s\n\n", goal)
	}
	if g.said != "" {
		fmt.Fprintf(&b, "会话写的（第 %d 行）：\n%s\n\n", g.saidAt, goalText(g.said))
	}
	if g.answer != "" {
		fmt.Fprintf(&b, "他紧接着说（第 %d 行）：\n%s\n\n", g.answerAt, cut(g.answer, msgMax))
	}
	if g.rewritten != "" {
		fmt.Fprintf(&b, "会话后来改写的：\n%s\n\n", goalText(g.rewritten))
	}
	if id := mainThread(sid); id != sid && readGoalState(id).Goal != "" {
		fmt.Fprintf(&b, "派活的主会话写给他的：\n%s\n\n", readGoalState(id).Goal)
	}
	if b.Len() == 0 {
		return ""
	}
	return "## 会话写给用户的目标和他的下一句\n\n先拿它比。和他的原话冲突时，按原话。他后来的评语、追问不替换它；另派新活或改范围的，按新话。\n\n" + b.String()
}

// 随用户打的字、会话开始和压缩后送。他看到以后说的跟着送：他更正了、会话没照着重写时，光送旧的就错了
func goalNow(sid string) string {
	st := readGoalState(sid)
	if st.Goal == "" {
		return ""
	}
	return fmt.Sprintf(goalNowText, st.said())
}

func (st goalState) said() string {
	if st.Answer == "" {
		return st.Goal
	}
	return st.Goal + "\n他接着说：" + st.Answer
}

// 更正常常不在头一句，也常写在一大段的末尾：几句都留，长的留两头。
// 满了从中间丢：头一句多半是在答目标对不对，最近几句是他现在要的。原来满了就不收，他刚说的反而看不到
func (st *goalState) hear(said string) {
	r := []rune(oneLine(myRequest(said)))
	if len(r) == 0 || r[0] == '/' && !strings.HasPrefix(string(r), "/goal ") { // 别的斜杠命令不是在答
		return
	}
	if n := ctxMax / 4; len(r) > 2*n {
		r = slices.Concat(r[:n], []rune(" … "), r[len(r)-n:])
	}
	all := strings.Split(strings.TrimSpace(st.Answer+"\n"+string(r)), "\n")
	for len(all) > 2 && len([]rune(strings.Join(all, "\n"))) > ctxMax {
		all = slices.Delete(all, 1, 2)
	}
	st.Answer = strings.Join(all, "\n")
}

func goalAnswer(sid, said string) {
	if st := readGoalState(sid); st.Goal != "" {
		st.hear(said)
		st.write(sid)
	}
}

// 停下时存下写给用户的那一段；这一轮他说过话、会话在干活，却从没写给他过的，叫它写。
func goalStop(tool, sid, transcript, last string, t *stopTurn) (ask bool) {
	if t.round == 0 || t.handoff || !sessRE.MatchString(sid) {
		return false
	}
	st, goal := readGoalState(sid), goalText(last)
	was := st
	if goal != "" {
		t.heard = nil
		t.goal, st.Round = goal, cmp.Or(st.Round, t.round)
	} else if tool == "codex" && st.Round == t.round {
		st.Round = 0 // 头一次写它的那份答复被拦下重来，最后一条里没有了。Codex 收起前面的，他看不到
	}
	if goal != "" && st.Round == t.round {
		// 问的是目标对不对。还问了别的，照旧算提问
		before, _, _ := strings.Cut(last, goal)
		t.ask = t.ask && (strings.ContainsAny(lastPara(before), "？?") || strings.Count(goal, "？")+strings.Count(goal, "?") > 1)
		// 复核放行时没算上这一问。动手前被拦下、写了目标就停的，先前跑的命令只是在弄清
		if t.passed == "交付" && !t.ask || max(readGoal(tool, transcript, nil).deniedAt, st.DeniedAt) > t.actedAt {
			t.acted = false
		}
	}
	if t.goal != "" && t.goal != st.Goal && (st.Round != 0 || was.Round != 0) { // 他更正以后，动手前重写的也算
		st.Goal, st.Answer = t.goal, ""
	}
	// 他打字那一刻分不清是不是他说的：应用补发的“请继续”、定时任务的话也走那个钩子。停下时按会话记录重记
	if t.goalAt > 0 && st.Goal != "" {
		st.Answer = ""
		for _, s := range t.heard {
			st.hear(s)
		}
	}
	if st.Round != was.Round || st.Goal != was.Goal || st.Answer != was.Answer {
		st.write(sid)
	}
	if st.Round != 0 {
		return false
	}
	if !t.spoke || !t.worked && !t.ask && len(readChildren(sid)) == 0 || t.pending(tool) || slices.Contains(st.Asked, t.round) {
		return false
	}
	g := readGoal(tool, transcript, nil)
	// 写在提问框里，或装上这道关以前就写过、他也接了话。叫过它写以后，中途写的不算：带工具调用的文字他多半看不到
	if g.boxed || g.answer != "" && len(st.Asked) == 0 {
		st.Goal, st.Round = goalText(cmp.Or(g.rewritten, g.said)), -1
		st.write(sid)
		if g.rewritten == "" && !g.boxed { // 提问框的，回答已经跟在目标后面
			goalAnswer(sid, g.answer)
		}
		return false
	}
	// 停下时叫过，动手前就不再拦。两处都叫，同一份答复会写好几遍
	st.Asked, st.Settled = []int{t.round}, true
	return st.write(sid) == nil // 记不下就不叫，免得每次都拦
}

// PreToolUse：还没对过目标就动手的，返回拒绝理由。有定论就记进程序自己的文件，之后不再读会话记录。
func goalCheck(tool string, raw []byte) string {
	var in struct {
		AgentID    string `json:"agent_id"`
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
		ToolName   string `json:"tool_name"`
		Cwd        string
		ToolInput  json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(raw, &in) != nil || in.AgentID != "" || !sessRE.MatchString(in.SessionID) || !goalAct(in.ToolName, in.ToolInput, in.Cwd) {
		return ""
	}
	st := readGoalState(in.SessionID)
	if st.Settled || tool == "codex" && st.Answer != "" {
		return ""
	}
	g := readGoal(tool, in.Transcript, func(g sessionGoal) bool { return g.settled })
	// 存下的那句可能不是他说的（见 goalStop），记录里有目标就按记录算；换了记录文件、里面没有的才信它
	st.Settled = g.settled || g.said == "" && st.Answer != "" || max(g.denials, st.Denials) >= goalDenials
	if tool == "codex" && !st.Settled {
		st.Denials, st.DeniedAt = st.Denials+1, g.line
	}
	if st.Settled || tool == "codex" {
		// 记不下就放行，免得每次都拦
		if st.write(in.SessionID) != nil || st.Settled {
			return ""
		}
	}
	return goalDeny
}
