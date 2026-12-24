package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 结束拦截（A21b2c1、A21b2c1i）。本轮从最后一条开启一轮的消息算起（真实用户消息或委派方的话），与 review 材料的起点同一判据。
// 1. 动过手又要停：先叫会话自己拿目标比成品，没做成就接着做。没做成也派复核时，复核多半只是再说一遍会话已写明的缺口。
//    同一回合最多叫 stopAsks 次，每次都要它又动过手。
// 2. 比过没接着做、又要停：说做成了的，要有人打开成品看过；说做不下去的，要有人找没试过的做法。简单一问（quick）比过就能停。
// 3. 结尾向用户提了问题：先叫它自己定。Claude 看收尾工具（wrap_up）的 ask，没有收尾工具时看正文最后一段有没有问号；Codex 看 last_assistant_message 最后一段。
// 4. 复核交回以后：照它的判词和清单走，每份复核各提醒一次。
// 复核过没有看 review 的输出，生成了材料才算；材料之后又动手，从头来。
// 拦过几次记在 hubHome/sessions/<会话>.stop.json，只归程序管。子代理和 Claude 后台等待放行。

// 后台任务启动或续跑超过它还没交回，不再算在等，认错只多出看得见的拦截。
// 自定：比见过的正常任务都长（A21b5d）。
const stopWaitMax = time.Hour

// Claude 动手的工具：改文件、跑命令。只读工具（Read、Grep、Glob）和派子代理不算。
var claudeActs = map[string]bool{"Bash": true, "PowerShell": true, "Edit": true, "Write": true, "NotebookEdit": true}

const (
	stopAskText = "你在结尾向用户提了问题，先不等他回答。能查到的、自己能定的、可撤销的不问，直接做。"
	stopActText   = "先拿目标比成品，别比做了多少，写节点、报阶段结论都不算做成。"
	stopNextText  = "- 还差、你能做：现在接着做，不派复核。同一种做法没进展，先找卡在哪，再换做法。\n%s- 做成了：在 %s 运行 `%s --claim done`，按输出做。做不下去、等外面的条件、必须用户定：done 换成 stuck。"
	stopWaitText  = "- 只等在跑的下级：写明等谁、等什么，Goal 照原生规则标 blocked，结束。\n"
	stopQuickText = "- 他只是问你、你没改东西：不派复核，最后一条写完整的答复就结束。\n"
	stopIdleText  = "说做成了、说做不下去，都要独立的人看过才停。"
	// 原话由程序给：叫会话自己给时，它摘，常摘漏，新代理就找回违背用户要求的做法（A21b12h1）
	stopCannotText = "派新的独立代理，叫它先读用户原话 `%s`，你不摘；再给试过的做法，找没试过的做法和现成的东西。找到就先做主要的；没有，写明查过什么，再复核。"
	stopMainText   = "有改善的做法就先做完。"
	listTodo       = "停下复核的清单标了未做：" // 只有未做时用它开头；漏列、引错行、待用户判交付或阻塞是复核本身无效，要立刻重做
	stopDoText     = "现在在 %s 运行 `%s --claim done`，按输出做。没做成、要问用户的，done 换成 stuck。"
)

// 自定，无出处：同一回合里连着叫它自己比几次。每次都要它又动过手才叫，免得没完没了
const stopAsks = 4

// 他问一句、没改文件、没派人，一两分钟就答完的：自己比过就能结束，不派复核。头一次停时定，自己比又花的时间不算。
// 2 分钟自定：真实记录里单纯问一句的多在 2 分钟内答完，2 到 10 分钟的多半在办事。结尾在问他的，多半是把活推回去。
// ponytail: 用命令改的文件认不出，所以只放短回合
const quickMax = 2 * time.Minute

func (t stopTurn) quick(s stopState) bool {
	return t.spoke && !t.edited && !t.sent && t.work == "" && (s.Quick || s.Asked == 0 && !t.ask && t.took > 0 && t.took < quickMax)
}

// 没有目标就写明以什么为准，不把会话自己的理解当成他认过的
func compareText(sid, command string, quick bool) string {
	goal := "没有写给用户认过的目标，以最近收到的要求原文为准。"
	if st := readGoalState(sid); st.Goal != "" {
		goal = "你写给用户的目标：\n" + st.said()
	}
	may := "" // 不用复核就能停的情形，成立才写
	if quick {
		may = stopQuickText
	}
	if childrenRunning(sid, stopWaitMax) { // Claude 有后台任务在跑时直接放行，不会走到这里
		may += stopWaitText
	}
	return stopActText + goal + "\n" + fmt.Sprintf(stopNextText, may, shellName, command)
}

type stopTurn struct {
	goal       string // 本轮最后写的那一段会话目标，中途写的、提问框里的也算
	round      int    // 本轮起点在会话记录里的行号；0 表示没找到起点
	ask        bool
	acted      bool
	active     bool      // 本回合已被停下钩子拦过，正在续跑
	reported   bool      // 复核派出后收到过子会话汇报或兜底提醒
	sent       bool      // Claude：复核交回后又派了代理，或叫原来的接着干
	recheck    bool      // 复核派出后有新工作或检查失败，后续查询不能覆盖
	reviewedAt time.Time // 本次复核派出时的记录时间
	edited     bool      // 上次复核派出后出现过文件改动，随后查询不能覆盖
	actedAt    int       // 最后一次动手的行号
	waiting    bool
	hub        []string // Claude：本轮派出、还没交回的 agent-hub 子代理（A21a12）
	check      stopCheck
	work       string
	list       string        // 停下复核清单没交代清的地方；空表示清单合格或本轮不查（A21b12）
	links      []string      // 复核后改过或已不在的答复链接文件
	handoff    bool          // 本会话已交出任务、接任者已开工，且交接后无新工作
	spoke      bool          // 这一轮用户本人说过话
	goalAt     int           // Claude：最后写会话目标的行号
	heard      []string      // Claude：那以后他本人说过的话
	took       time.Duration // 本轮从开口到现在多久
	worked     bool          // 这一轮干过活。复核过也不清，和 acted 不同
	passed     string        // Claude：复核放行的判词
}

// 本会话的 review：命令参数里有 review --tool 和本会话 ID。在别的会话记录上跑的 review（测试、回放）不算。
// 它做了什么看输出：生成了材料才算复核过，只给出比较的话、说明不派第二份的不算。
func isReview(cmd, sid string) bool {
	return sid != "" && strings.Contains(cmd, "review --tool") && strings.Contains(cmd, sid)
}

// 只读命令：只查不改，用户问一句、查一两下就答，不等复核。每一段都以查看类命令开头，没有重定向、命令替换和写入参数。
// 认不出的一律算动手：认错只多一次看得见的复核；反过来认错会静默放过改动。
// ponytail: 按命令开头认，不解析 shell。sed 脚本里的 w、awk 都不收；真遇到漏放再收紧
var (
	readCmds = regexp.MustCompile(`(?i)^(?:ls|cat|head|tail|wc|grep|rg|egrep|fgrep|find|sort|uniq|cut|tr|diff|cmp|stat|file|du|df|date|pwd|echo|printf|which|ps|jq|tree|basename|dirname|realpath|sha256sum|md5sum|sleep|true|cd|done|fi|tasklist` +
		`|sed -n|git (?:status|log|diff|show|blame|ls-files|rev-parse|cat-file|grep|branch(?: -[avr]+)?$|worktree list|remote -v)|gh \w+ (?:view|list|status|diff|checks)|gh search|agent-hub (?:tree|history|coordinator)` +
		`|get-content|get-childitem|get-item|get-process|get-date|get-filehash|get-command|gc|gci|sls|select-string|select-object|sort-object|measure-object|format-table|format-list|test-path|resolve-path)(?:\s|$)`)
	assignOnly = regexp.MustCompile(`^(?:export +)?\w+=\S*$|^for \w+ in .*$`)
	readPrefix = regexp.MustCompile(`^(?:(?:do|then|else|if|time|timeout \d+s?|\w+=\S*) +)+`)
	gitPlace   = regexp.MustCompile(`^(git|agent-hub)((?: --no-pager| -[Cc] \S+)+)`)
	quotedArg  = regexp.MustCompile("'[^']*'|\"[^\"]*\"")
	toNull     = regexp.MustCompile(`2>&1|[12&]?> ?(?:/dev/null|\$null)`)
	segmentEnd = regexp.MustCompile(`&&|\|\||[;|\r\n]`)
	writeFlag  = regexp.MustCompile(`(?i) (?:-delete|-exec\w*|-ok\w*|-fprint\w*|-i(?:\.\S+)?|--in-place|-o|--output\S*|-u|--unset\S*)(?:\s|$)`)
)

func hideQuoted(cmd string) string {
	return quotedArg.ReplaceAllStringFunc(cmd, func(q string) string {
		if q[0] == '"' && (strings.Contains(q, "$(") || strings.Contains(q, "`")) {
			return "`" // 双引号里的命令替换照样执行
		}
		return "Q"
	})
}

func readOnly(cmd string) bool {
	s := toNull.ReplaceAllString(hideQuoted(cmd), "")
	if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "<>`{}") || strings.Contains(s, "$(") {
		return false
	}
	for _, part := range segmentEnd.Split(s, -1) {
		part = readPrefix.ReplaceAllString(strings.TrimSpace(part), "")
		part = gitPlace.ReplaceAllString(part, "$1")
		if part == "" || assignOnly.MatchString(part) {
			continue
		}
		// grep 的 -i、-o 只管匹配
		grep := strings.HasPrefix(part, "grep ") || strings.HasPrefix(part, "rg ")
		if !readCmds.MatchString(part) || strings.Contains(part, "&") || !grep && writeFlag.MatchString(part) {
			return false
		}
	}
	return true
}

// 只豁免单独的 wait。命令前后还有操作时，仍须复核。兼容 shellCall 生成的路径和直接调用。
var waitOnly = regexp.MustCompile(`^(?:&[ \t]+)?('[^'\r\n]+'|[\w.:/\\-]+)[ \t]+wait[ \t]+--transcript[ \t]+('[^'\r\n]+'|[\w.:/\\-]+)(?:[ \t]+[\w-]+)+$`)

func isWait(cmd, sid string) bool {
	m := waitOnly.FindStringSubmatch(strings.TrimSpace(cmd))
	if sid == "" || m == nil {
		return false
	}
	base := func(s string) string {
		return filepath.Base(strings.ReplaceAll(strings.Trim(s, "'"), `\`, "/"))
	}
	exe := base(m[1])
	return (exe == "agent-hub" || exe == "agent-hub.exe") && base(m[2]) == sid+".jsonl"
}

// Codex 的停下复核还没交回。等待回信不能用掉随后对决定和新工作的提醒。完成事件可能早于最终回信。
func (t stopTurn) pending(tool string) bool {
	return tool == "codex" && t.check.path != "" && (!t.check.completed || t.check.verdict == "")
}

// 程序自己的 <会话>.stop.json：这一轮、这一份复核以后拦过什么
type stopState struct {
	Round                      int
	Review                     string
	Ask, Act, Work, Restart    bool // Act：比过以后没接着做，已要求声明
	Pending, Invalid, Continue bool
	Hub, List                  bool
	Links                      map[string]bool `json:",omitempty"`
	Cannot                     map[string]bool `json:",omitempty"` // 判过"做不到"、已叫去找新做法的行，带记录文件名。跨轮保留
	Sought                     string          `json:",omitempty"` // 叫去找新做法的是哪一份复核
	Later                      int             // 叫它自己比过时，已动手到的行号
	Asked                      int             `json:",omitempty"` // 这一回合连着叫过几次
	Quick                      bool            `json:",omitempty"` // 头一次停时是简单一问
}

func stopFile(sid string) string { return filepath.Join(hubHome(), "sessions", sid+".stop.json") }

func readStop(sid string) (s stopState) {
	b, _ := os.ReadFile(stopFile(sid))
	json.Unmarshal(b, &s)
	return s
}

// 返回拦截理由；空表示放行。没记下次数就不拦，免得每次停都拦。
func stopReason(tool, sid, transcript string, t stopTurn) string {
	// 重开交接后旧会话不再按结果接着做：复核判"继续"也放行，否则两个会话盯同一件事
	if t.round == 0 || t.handoff || (t.waiting && len(t.hub) == 0) || !sessRE.MatchString(sid) {
		return ""
	}
	var restart string
	if tool == "codex" {
		restart = pendingRestart(sid)
	}
	var reason string
	if tool == "codex" {
		reason = t.check.reason()
	}
	if !t.ask && !t.acted && reason == "" && t.work == "" && restart == "" && len(t.hub) == 0 && t.list == "" && len(t.links) == 0 && t.check.reply == "" {
		return ""
	}
	f, s := stopFile(sid), readStop(sid)
	if s.Round != t.round {
		s = stopState{Round: t.round, Cannot: s.Cannot}
	}
	// 派发名由每次 review 独立生成。新检查不能沿用上次的提醒记录。
	if s.Review != t.check.path {
		s = stopState{Round: t.round, Review: t.check.path, Ask: s.Ask, Restart: s.Restart, Cannot: s.Cannot}
	}
	if !t.active {
		s.Asked = 0
	}
	quick := t.quick(s)
	// 宿主只给后台子代理：不等就结束本轮，答复后复核还挂在后台，交回又把会话叫起来（A21a12）。
	if len(t.hub) > 0 {
		if s.Hub {
			return ""
		}
		s.Hub = true
		exe, err := os.Executable()
		b, _ := json.Marshal(s)
		if err != nil || os.MkdirAll(filepath.Dir(f), 0o777) != nil || writeFile(f, b) != nil {
			return ""
		}
		return "[agent-hub 等交回] 本轮派出的 agent-hub 子代理还没交回：" + strings.Join(t.hub, "、") + "。不要结束本轮。现在在 " + shellName + " 运行 `" + waitCommand(exe, transcript, t.hub...) + "`（工具超时设 600000，默认 120 秒会把它转到后台），交回内容随命令结果送到；按结论做完，再给用户完整答复。"
	}
	text, now := "", false // now：复核本身无效，要立刻重做
	pending := t.pending(tool)
	if reason != "" {
		seen := &s.Invalid
		if pending {
			seen = &s.Pending
		} else if t.check.verdict == "继续" {
			seen = &s.Continue
		}
		if !*seen {
			*seen, text, now = true, reason, seen != &s.Continue
		}
	}
	if t.work != "" && !s.Work {
		s.Work, text = true, text+t.work
	}
	if restart != "" && !s.Restart {
		s.Restart, text = true, text+restart
	}
	// 每份清单只提醒一次。新检查者的结论单独核验。
	if t.list != "" && !s.List {
		s.List, text, now = true, text+t.list, now || !strings.HasPrefix(t.list, listTodo)
	}
	// 试过的几种都不行，就会被写成做不到、判阻塞；再想一次，往往还有没试过的做法（A21b12h）。
	// 头一次判了又要停（提问也是停），先叫新代理去找；再判就放行，不会连转。改回别的标法的清掉，以后重新算头一次。
	// 清单要立刻重核时先不叫：重核可能改标未做。
	if t.check.reply != "" && !pending && !(t.list != "" && now) {
		verdict, kept := listVerdict(t.check.reply), map[string]bool{}
		var first, main []string
		seg := " " + filepath.Base(transcript) // 换了记录文件，行号就指别的话
		for _, row := range cannotRows(t.check.reply) {
			listed := !strings.HasPrefix(row, "其他")
			if !s.Cannot[row+seg] {
				if verdict == "继续" || verdict == "" {
					continue
				}
				// 先攻列着的，清单外的留到下一次再拦：两样并列时，会话会转去做次要的，主要的没成。
				if len(first) > 0 && !listed {
					continue
				}
				first = append(first, row)
			} else if listed {
				main = append(main, row)
			}
			kept[row+seg] = true
		}
		// 放行时后面不写盘；清掉的也要记下，否则下次再判做不到不算头一次。
		if !maps.Equal(s.Cannot, kept) {
			s.Cannot = kept
			b, _ := json.Marshal(s)
			writeFile(f, b)
		}
		if len(first) > 0 {
			// 只点清单外的，会话就丢下刚找到的有改善的做法去做次要的（A21b12h）。程序不知道有没有改善，句子带条件。
			if len(main) > 0 && strings.HasPrefix(first[0], "其他") {
				text += strings.Join(main, "、") + stopMainText
			}
			text += "复核头一次判做不到：" + strings.Join(first, "、") + "。" + fmt.Sprintf(stopCannotText, wordsFile(sid))
			s.Sought = t.check.path
			s.Ask, t.ask = true, false // 复核过才走到这里。再叫它"现在运行 review"，找新做法就被跳过
		}
	}
	// 同一次复核中，修正一个链接后仍可能出现另一个。只记已提醒的文件，不占清单的提醒。
	var fresh []string
	for _, path := range t.links {
		if s.Links == nil {
			s.Links = make(map[string]bool)
		}
		key := hashOf([]byte(path))
		if !s.Links[key] {
			s.Links[key] = true
			fresh = append(fresh, strconv.Quote(path))
		}
	}
	if len(fresh) > 0 {
		text += "请复查文件，修正失效链接：" + strings.Join(fresh, "、") + "。"
		now = true
	}
	if t.ask && !s.Ask {
		s.Ask, text = true, text+stopAskText
	}
	// 子会话在跑、兜底提醒也开着：问过一次，就不因查过进度又问。主会话被反复拦时，
	// 只好在同一轮里等，提醒就进不来（A20e6）。
	watched := s.Later > 0 && !t.edited && childrenRunning(sid, stopWaitMax) && hasTimer(sid)
	switch {
	case !pending && t.acted && t.actedAt > s.Later && s.Asked < stopAsks && !watched:
		s.Asked, s.Act, s.Quick = s.Asked+1, false, quick
	case text != "":
	case !pending && !s.Act && (t.acted || t.ask || t.work != "") && !quick && !childrenRunning(sid, stopWaitMax):
		s.Act, text, now = true, stopIdleText, true
	default:
		return ""
	}
	if !pending { // 等交回时没叫它比
		s.Later = max(s.Later, t.actedAt)
	}
	command, err := reviewCommand(tool, sid, transcript)
	if err != nil {
		return ""
	}
	b, _ := json.Marshal(s)
	if os.MkdirAll(filepath.Dir(f), 0o777) != nil || writeFile(f, b) != nil {
		return ""
	}
	if pending && !t.check.completed && t.work == "" && restart == "" {
		return "[agent-hub 停下复核] 已生成本次材料。按原派发指令启动 " + t.check.path + "。已经启动就等它交回。不要重复生成材料。"
	}
	if !now {
		return "[agent-hub 停下复核] " + text + compareText(sid, command, quick)
	}
	return "[agent-hub 停下复核] " + text + fmt.Sprintf(stopDoText, shellName, command)
}

// 读 Claude 会话记录。结尾：最后一个干活的工具调用之后的文字和收尾调用（A21b2a）。不认 AskUserQuestion 为提问：它在回合中途就被答完。
// last 是钩子输入的 last_assistant_message：非空时它就是结尾文字，免得会话记录还没写完最后一条。
// 后台等待沿用旧 waiting()（A21b5、A21b5c、A21b5d）：后台启动的 Agent、Bash 减去 task-notification 和 TaskStop；
// 时间取会话记录里的 timestamp，不用 time.Now()，回放才对得上。
func claudeStopTurn(transcript, sid, last string) stopTurn {
	var t stopTurn
	fh, err := os.Open(transcript)
	if err != nil {
		return t
	}
	defer fh.Close()
	meta := metaSet(transcript)
	var say, ask string
	wrapped := false
	// 这一轮是别的会话派来的活，还没复核过：只看一眼就停也要复核，那边没人看得见。用户本人问的，只查看就不用。
	owed := false
	tasks := claudeTasks{}
	reviewed, stopAgent, stopAt := 0, "", 0
	calls := map[string]int{}         // 本会话 review 的调用，等它的输出
	blockedAt := 0                    // 最后一次停下被拦
	covered := 0                      // 到这一行为止做的都核过。只算到那次 review 调用，同时发出的别的调用照算
	editedAt, sent, looked := 0, 0, 0 // 最后一次改文件、派干活的代理、跑只读命令
	var at, began time.Time
	for n, line := range lines(fh, claudeSkip, &err) {
		var e record
		if e.UnmarshalJSON(line) == nil && !e.IsSidechain {
			if ts, err := time.Parse(time.RFC3339, e.Timestamp); err == nil {
				at = ts
			}
			switch e.Type {
			case "user":
				// 只叫写目标的那次不算：写完再停，还是同一份活
				if s := e.said(); strings.HasPrefix(s, "Stop hook feedback:") && (!strings.Contains(s, goalLate) || strings.Contains(s, goalLateToo)) {
					blockedAt = n
				}
				for id, at := range calls {
					if !bytes.Contains(line, []byte(id)) {
						continue
					}
					delete(calls, id)
					switch {
					case bytes.Contains(line, []byte(reviewFileLabel)):
						reviewed, covered, owed = at, at, false
					case bytes.Contains(line, []byte(reviewSettled)):
						blockedAt = 0
					}
				}
				// 回合中途人打的消息（Queued）不开新一轮：清了 acted，中途消息前动手没复核、之后只回话就停，会漏拦（A21b5f）
				open, from := opener(e, e.said(), meta)
				if goalBoxed("claude", open) != "" {
					t.goalAt, t.heard = n, nil // 回答已经跟在目标后面
				} else if open != "" && !from && !notAnswer.MatchString(open) {
					t.heard = append(t.heard, trimReminder(open))
				}
				if open != "" && e.Queued {
					t.spoke = t.spoke || !from
				} else if open != "" {
					owed, t.spoke, t.worked, t.goal = from, !from && !e.nobody(line), false, goalBoxed("claude", open)
					t.round, covered, say, ask, wrapped, began = n, n, "", "", false, at
				}
			case "assistant":
				var parts []struct {
					Type, Text, Name, ID string
					Input                struct {
						Ask, Command string
						FilePath     string `json:"file_path"`
						Type         string `json:"subagent_type"`
					}
				}
				json.Unmarshal(e.Message.Content, &parts)
				for _, p := range parts {
					switch {
					case p.Type == "text" && strings.TrimSpace(p.Text) != "":
						say = p.Text // 收尾工具在收尾文字之前调用，不清 ask
						if goal := goalText(p.Text); goal != "" {
							t.goal, t.goalAt, t.heard = goal, n, nil
						}
					case p.Type != "tool_use":
					case strings.HasSuffix(p.Name, "wrap_up"):
						ask, wrapped = p.Input.Ask, true
					default: // 之后还在干活，前面的文字不是结尾
						say, ask, wrapped = "", "", false
						// 等本会话复核交回的 wait 不算动手，否则每轮"review、派复核、wait"后都多拦一次（A21a12）
						switch {
						case p.Name == "Agent" && !strings.HasPrefix(p.Input.Type, "agent-hub:"):
							sent, t.worked = n, t.worked || !lookOnly[p.Input.Type]
						case strings.HasSuffix(p.Name, "start_session"), strings.HasSuffix(p.Name, "send_message"), p.Name == "SendMessage":
							t.worked = true // 开会话、给别的会话发话：只协调的会话也在干活
						case !claudeActs[p.Name] || isWait(p.Input.Command, sid):
						case isReview(p.Input.Command, sid):
							calls[p.ID] = n
						case readOnly(p.Input.Command):
							looked = n
						default:
							t.actedAt, t.worked = n, true
							if p.Input.Command == "" {
								editedAt = n
							}
						}
					}
				}
			}
			if id, review := tasks.update(e, n, at); review {
				stopAgent, stopAt = id, n
			}
		}
	}
	var status, reply string
	again := false  // 复核后又叫原来的代理接着干
	agents := false // 有代理在干活
	for id, run := range tasks {
		if run.line == 0 {
			continue // 只有通知，没见过派发
		}
		again = again || run.resumed && run.line > max(reviewed, t.round) && id != stopAgent
		state := run.status
		if state == "waiting" || id == stopAgent {
			var body string
			state, body = run.result(transcript, id, time.Time{})
			if id == stopAgent {
				status, reply = state, body
			}
		}
		switch {
		case state != "":
		case at.Sub(run.at) >= stopWaitMax:
			if id == stopAgent {
				status = "timeout"
			}
		case run.line > t.round && (id == stopAgent || hubAgent(transcript, id)):
			t.hub = append(t.hub, id)
		default:
			t.waiting, agents = true, agents || run.agent
		}
	}
	t.took = at.Sub(began)
	t.acted, t.edited, t.sent = t.actedAt > covered, editedAt > covered, sent > covered || again
	// 活也可能是派出的代理做的，自己只看了一眼
	if looked > covered && (sent > covered || owed) {
		t.acted, t.actedAt = true, max(t.actedAt, looked)
	}
	if reviewed > t.round {
		if stopAt > reviewed && stopAgent != "" {
			// 同轮续跑也要重新等，不能沿用上次提醒。
			t.check.path = stopAgent + ":" + strconv.Itoa(tasks[stopAgent].line)
			t.list, t.check.reply = claudeList(transcript, sid, stopAgent, status, reply)
			t.check.completed, t.check.verdict, t.check.at = true, listVerdict(reply), tasks[stopAgent].at // 没交回的，t.list 不空
			// 复核放行后，收尾改过几处也不再整份重派：实测这样的重派绝大多数没判出要接着做的（A21b2c1g）。
			// 又派了活、停下被拦过又接着干的，照旧要核；用户又说了话，清单会缺那一行。
			if t.list == "" && !t.sent && blockedAt < stopAt {
				t.passed = t.check.verdict
			}
		} else {
			t.list = "这一轮跑了 review，之后没有派停下复核。"
		}
		if t.list != "" && !agents {
			t.waiting = false // 后台命令可能一直不停，不能掩盖没通过的复核。代理会交回，那时再核
		}
	}
	if last != "" {
		say = last
	}
	// 用户停掉复核就是这一轮不要它。当成取消就会一直叫重派（A21b2c1g）。
	// 只免这一轮：下一轮的新活照旧要核。
	if stopAt > t.round && tasks[stopAgent].status == "userstop" {
		t.acted, t.list = false, ""
		return t
	}
	if wrapped {
		t.ask = strings.TrimSpace(ask) != ""
	} else {
		t.ask = strings.ContainsAny(lastPara(say), "？?")
	}
	// 判交付却去问用户、判提问却没问，都没人核过，照旧拦。
	if (t.passed == "交付" || t.passed == "阻塞") && !t.ask || t.passed == "提问" && t.ask {
		t.ask, t.acted = false, false
	}
	return t
}

// PowerShell 包装后 command 可能只有编码参数。review 写完两份材料才输出路径和派活说明。
// 核对同一次命令的退出码和相邻两行，不能把命令里提到 review、别的会话或失败当成成功。
type codexStopItem struct {
	Server, Tool, Status string
	Arguments, Result    json.RawMessage
	Command              json.RawMessage
	Type                 string
	Kind                 string
	AgentPath            string  `json:"agent_path"`
	AgentThread          string  `json:"agent_thread_id"`
	ExitCode             *int    `json:"exit_code"`
	Output               *string `json:"aggregated_output"`
}

// [shell, ..., -Command|-c|-lc, 脚本] 的脚本。编码过的或别的形状返回空，照旧算动手。
func (item codexStopItem) script() string {
	var argv []string
	if json.Unmarshal(item.Command, &argv) != nil || len(argv) < 2 || !shellFlag.MatchString(argv[len(argv)-2]) {
		return ""
	}
	return argv[len(argv)-1]
}

var shellFlag = regexp.MustCompile(`(?i)^-(?:command|l?c)$`)

// Node 的工具事件没有 CommandExecution。只读原生成功结果中的 [退出码, stdout]，
// 还要核对同一次调用的会话、材料和随机派发名。不能把查看旧记录当作新复核。
var nodeReviewSession = regexp.MustCompile(`\breview --tool codex\b[^\r\n;]*? --session [\\'"]*([\w-]+)`)
var nodeReviewOutput = regexp.MustCompile(`\[\s*0,\s*'即时材料：([^'\r\n]+\.review\.md)\\n'\s*\+\s*'([^'\r\n]+)\\n'`)

func (item codexStopItem) nodeReview(sid string) (bool, string) {
	if item.Server != "node_repl" || item.Tool != "js" || item.Status != "completed" || sid == "" {
		return false, ""
	}
	var args struct{ Code string }
	var result struct {
		IsError *bool
		Content []struct{ Type, Text string }
	}
	if json.Unmarshal(item.Arguments, &args) != nil {
		return false, ""
	}
	match := nodeReviewSession.FindStringSubmatch(args.Code)
	if match == nil || match[1] != sid ||
		json.Unmarshal(item.Result, &result) != nil || result.IsError == nil || *result.IsError {
		return false, ""
	}
	for _, part := range result.Content {
		if part.Type != "text" {
			continue
		}
		m := nodeReviewOutput.FindStringSubmatch(part.Text)
		if m == nil {
			continue
		}
		output := reviewFileLabel + m[1] + "\n" + m[2]
		zero := 0
		ok, path := (codexStopItem{ExitCode: &zero, Output: &output}).reviewResult(sid)
		if ok && !strings.Contains(args.Code, strings.TrimPrefix(path, "/root/")) {
			return true, path
		}
	}
	return false, ""
}

// 一次派发只认一次。后续重放工具输出不得撤销新的操作或未做项。
type reviewPaths map[string]bool

func (seen reviewPaths) accept(item codexStopItem, sid string) (bool, string) {
	var ok bool
	var path string
	if item.Type == "McpToolCall" {
		ok, path = item.nodeReview(sid)
	} else {
		ok, path = item.reviewResult(sid)
	}
	if !ok || seen[path] {
		return false, ""
	}
	if path != "" {
		seen[path] = true
	}
	return true, path
}

func (item codexStopItem) reviewResult(sid string) (bool, string) {
	if sid == "" || item.ExitCode == nil || *item.ExitCode != 0 || item.Output == nil {
		return false, ""
	}
	var file string
	for line := range strings.Lines(*item.Output) {
		line = strings.TrimSpace(line)
		if file != "" && strings.HasPrefix(line, codexStopDispatch+"agent_hub_checker_stop__") && strings.Contains(line, file) {
			if name, _, ok := strings.Cut(strings.TrimPrefix(line, codexStopDispatch), "，"); ok && sessRE.MatchString(name) {
				return true, "/root/" + name
			}
		}
		file = ""
		if p, ok := strings.CutPrefix(line, reviewFileLabel); ok && filepath.Base(p) == sid+".review.md" {
			file = p
		}
	}
	return false, ""
}

// 只信本次随机任务名、原生启动和完成事件及相同来源的最终回信。引用、普通消息和旧复核都不算。
type stopCheck struct {
	path, thread, verdict, reply string
	completed                    bool
	blocked                      bool      // 判词到了以后，会话要结束、被停下钩子拦过
	at                           time.Time // 检查者完成的时间（原生记录 timestamp）
}

func (c *stopCheck) activity(item codexStopItem, timestamp string) {
	if c.path == "" || item.AgentPath != c.path || item.AgentThread == "" {
		return
	}
	switch item.Kind {
	case "started":
		*c = stopCheck{path: c.path, thread: item.AgentThread}
	case "completed":
		c.completed = c.thread == item.AgentThread
		c.at, _ = time.Parse(time.RFC3339, timestamp)
	}
}

func (c *stopCheck) receive(e codexRecord) {
	if c.path == "" || e.Payload.Author != c.path || c.thread == "" {
		return
	}
	if msg := e.finalReplyToRoot(); msg != "" {
		line, _, _ := strings.Cut(msg, "\n")
		c.verdict, c.reply = strings.TrimSpace(line), msg
	}
}

// 停下钩子拦过一次的原生记录。
func (e codexRecord) stopBlocked() bool {
	p := e.Payload
	return p.Role == "user" && len(p.Content) > 0 && strings.HasPrefix(p.Content[0].Text, `<hook_prompt hook_run_id="stop:`)
}

func (e codexRecord) finalReplyToRoot() string {
	p := e.Payload
	if p.Type != "agent_message" || p.Recipient != "/root" {
		return ""
	}
	for _, part := range p.Content {
		if part.Type != "input_text" {
			continue
		}
		body := strings.ReplaceAll(part.Text, "\r\n", "\n")
		if !strings.HasPrefix(body, "Message Type: FINAL_ANSWER\n") {
			continue
		}
		if _, msg, ok := strings.Cut(body, "\nPayload:\n"); ok {
			return strings.TrimSpace(msg)
		}
	}
	return ""
}

func (c stopCheck) reason() string {
	if c.path == "" {
		return ""
	}
	if !c.completed || c.verdict == "" {
		return "本次只生成了材料或检查者还没交回最终决定。先核对 " + c.path + " 的进度，仍在运行就等它。不要提前结束 Goal。缺少有效复核时再运行下列命令。"
	}
	switch c.verdict {
	case "交付", "阻塞", "提问":
		return ""
	case "继续":
		return "本次独立检查要求继续。按 " + c.path + " 交回的未完项核对进展。"
	default:
		return "本次独立检查没有给出可核对的决定。按原始委托逐项核实后再交付。"
	}
}

// 读 Codex 原生记录。动手按 item_completed 的 CommandExecution、FileChange 认；本轮起点按 opensRound（人打的字、spawn_agent 委派、主会话转话）。
// 提问只看 last_assistant_message：request_user_input 已由 PreToolUse 拦。没有后台等待判断（Codex 侧未核实原生记录）。
// child：首条 session_meta 带 parent_thread_id，是子代理的会话。
func codexTurnState(transcript, sid string) (t stopTurn, child bool) {
	var check stopCheck
	var nextTurn, followUp bool
	owed, nobody := false, false // owed 同 claudeStopTurn；nobody：codex exec 没人答
	seen := reviewPaths{}
	var work, began, at string
	children := reportingThreads(sid)
	fh, err := os.Open(transcript)
	if err != nil {
		return t, false
	}
	defer fh.Close()
	for n, line := range lines(fh, codexSkip(), &err) {
		var e struct {
			Type, Timestamp string
			Payload         struct {
				Type, Originator string
				ParentID         string `json:"parent_thread_id"`
				Item             codexStopItem
			}
		}
		if json.Unmarshal(line, &e) == nil {
			at = cmp.Or(e.Timestamp, at)
			switch {
			case e.Type == "session_meta":
				child = child || e.Payload.ParentID != ""
				nobody = nobody || strings.Contains(e.Payload.Originator, "exec")
			case e.Type == "response_item":
				var c codexRecord
				if json.Unmarshal(line, &c) == nil {
					c.Line = n
					if c.followUp(children) {
						followUp = true
						t.spoke = t.spoke && !nextTurn // 子会话汇报、定时叫醒的那一回合，他不在
					} else if c.opensRound() {
						owed = c.userText() == ""
						t.round, t.acted, t.handoff, began = n, false, false, at
						t.spoke, t.worked, t.goal = !owed && !nobody, false, goalBoxed("codex", c.userText())
						check = stopCheck{}
						work, t.edited = "", false
						nextTurn, followUp, t.recheck = false, false, false
					}
					t.goal = cmp.Or(goalText(c.assistantText()), t.goal)
					first := check.verdict == ""
					check.receive(c)
					check.blocked = check.blocked || check.verdict != "" && c.stopBlocked()
					// 首次回信可以在新一轮到达，但不能抹掉派出后收到的汇报和已做的事。
					if first && check.verdict != "" {
						nextTurn = false
					}
					// 判词只覆盖派出前的工作。回信期间新回合的实质动作会设 recheck，不能随旧“继续”清掉。
					if first && check.verdict == "继续" && !t.edited && !t.recheck {
						t.acted = false
					}
				}
			case e.Type == "event_msg" && e.Payload.Type == "task_started":
				nextTurn = true
			case e.Type == "event_msg" && e.Payload.Type == "item_completed":
				switch e.Payload.Item.Type {
				case "CommandExecution", "McpToolCall":
					item := e.Payload.Item
					reviewed, path := seen.accept(item, sid)
					if item.Type == "McpToolCall" && !reviewed {
						break
					}
					t.worked = t.worked || !reviewed && !readOnly(item.script())
					if !reviewed {
						if item.said(reviewSettled) {
							t.acted, t.actedAt = false, n
							nextTurn, followUp, t.recheck = false, false, false
							break
						}
						if item.said(stopActText) || check.completed && item.said(fmt.Sprintf(reviewReusePrefix, check.path)) {
							break
						}
						// 还没复核过时，只看的在这里跳过；复核过的在下面判
						if !owed && !followUp && check.path == "" && !t.acted && readOnly(item.script()) {
							break
						}
						t.handoff = item.ownHandoff(sid)
						t.recheck = t.recheck || nextTurn || followUp || (check.path != "" && item.failedCheck())
					}
					if reviewed {
						t.acted, t.actedAt = false, n
					} else if check.path == "" || item.Type != "CommandExecution" || !readOnly(item.script()) {
						// 判“继续”后，单独查看状态或记录不产生新结果，不该立刻换一个复核者。
						// 若此前已有实际动作，保留 t.acted；只读命令不能把它清掉。
						// 还没复核过的照旧算：别的会话派来、定时叫醒的，只看一眼就停也要复核。
						t.acted, t.actedAt = true, n
					}
					// 命令和编辑会使放行失效，但不能撤销检查者要求的工作。
					// 只有新的有效复核才能替换上次决定及待核对的执行记录。
					if reviewed {
						check = stopCheck{path: path}
						owed = false
						t.reviewedAt, _ = time.Parse(time.RFC3339Nano, e.Timestamp)
						work, t.edited = "", false
						nextTurn, followUp, t.recheck = false, false, false
					}
				case "SubAgentActivity":
					item := e.Payload.Item
					if role, _ := codexRole(item.AgentPath); role == "" && item.AgentPath != "" {
						switch item.Kind {
						case "started", "completed", "interacted", "interrupted":
							t.handoff, t.worked = false, true
							work = "代理 " + item.AgentPath + " 有尚未复核的工作（" + item.Kind + "）。核对节点和实际交回。中断或前提错误且任务未完时换新执行者。"
						}
					}
					check.activity(item, e.Timestamp)
				case "FileChange":
					t.handoff = false
					t.acted, t.actedAt, t.edited, t.worked = true, n, true, true
				}
			}
		}
	}
	t.check, t.work, t.reported = check, work, followUp
	from, _ := time.Parse(time.RFC3339, began)
	to, _ := time.Parse(time.RFC3339, at)
	t.took = to.Sub(from)
	return t, child
}

// 程序自己的输出：review 没生成材料，只给了比较的话，或说明沿用上一份
func (item codexStopItem) said(text string) bool {
	return item.ExitCode != nil && *item.ExitCode == 0 && item.Output != nil && strings.HasPrefix(strings.TrimSpace(*item.Output), text)
}

// 未命中也可能退出 1，成功查询也可能打印旧错误。只认失败退出且有明确的检查失败诊断。
var checkFailure = regexp.MustCompile(`(?m)^(?:AssertionError\b|--- FAIL: |FAIL(?:\r?$|\t)|FAILED .+ - )`)

func (item codexStopItem) failedCheck() bool {
	return item.ExitCode != nil && *item.ExitCode != 0 && item.Output != nil && checkFailure.MatchString(*item.Output)
}

// 命令和工具写文件可以没有 FileChange。只查答复链接指向的本地交付物，不猜命令用途，也不遍历工作区。
var deliveryLink = regexp.MustCompile(`\]\(((?:[^()\r\n]|\([^()\r\n]*\))+)\)`)

// 答复常写"文件:行号"或"文件:行:列"。
var lineSuffix = regexp.MustCompile(`(:\d+)+$`)

func changedDelivery(last string, since time.Time) []string {
	var paths []string
	for _, link := range deliveryLink.FindAllStringSubmatch(last, -1) {
		target, _, _ := strings.Cut(link[1], "#")
		path, err := url.PathUnescape(target)
		// Windows 本地链接也会写成 /D:/...。只去掉盘符前的斜杠，网络路径仍跳过。
		if filepath.Separator == '\\' && len(path) > 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		if err != nil || !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") {
			continue
		}
		path = lineSuffix.ReplaceAllString(path, "")
		info, err := os.Stat(path)
		// 同一时刻也可能已写入。只有更早的文件能确定先于复核。
		if os.IsNotExist(err) || (err == nil && info.Mode().IsRegular() && !since.IsZero() && !info.ModTime().Before(since)) {
			paths = append(paths, filepath.ToSlash(filepath.Clean(path)))
		}
	}
	return paths
}

// 判了继续，清单却完整、没有未做和做不到、只剩等用户的，之后也没有改动和交回。会话能做的只有重查状态，
// 重查不算动手，否则每查一次就再派一个结论相同的复核（A21b2c1g）。
func (t stopTurn) onlyUser(transcript, sid string) bool {
	if t.check.verdict != "继续" || t.recheck || t.edited || t.reported {
		return false
	}
	scan, err := reviewScan("codex", transcript, sid)
	if err != nil {
		return false
	}
	reply := expandSame(t.check.reply, scan.pending)
	waits := slices.ContainsFunc(listRE.FindAllStringSubmatch(reply, -1), func(m []string) bool { return m[2] == "待用户" })
	return waits && len(cannotRows(reply)) == 0 && otherRE.MatchString(reply) && listGap(reply, scan.must, scan.all, scan.known) == ""
}

func codexStopTurn(transcript, sid, last string) (stopTurn, bool) {
	t, child := codexTurnState(transcript, sid)
	// 工具直接改写答复里的文件时，可以没有命令或编辑事件。
	if (t.acted || deliveryLink.MatchString(last)) && t.onlyUser(transcript, sid) {
		t.acted = false
		t.links = changedDelivery(last, t.reviewedAt)
	}
	t.ask = strings.ContainsAny(lastPara(last), "？?")
	check := t.check
	if check.path != "" && check.completed && check.reason() == "" {
		if scan, err := reviewScan("codex", transcript, sid); err == nil {
			check.reply = expandSame(check.reply, scan.pending)
			t.check.reply = check.reply
			t.list = listGap(check.reply, scan.must, scan.all, scan.known)
		} else {
			t.list = "无法核对本轮输入，请重新复核。" + err.Error()
		}
		// 清单完整且没有新工作时，查询和清理免重核。派出后改写或移走交付物的仍要核对。
		if t.list == "" && !t.recheck && !t.edited {
			switch {
			case check.verdict == "提问" && t.ask: // 复核过该问
				t.ask, t.acted = false, false
			case check.verdict == "交付":
				t.links = changedDelivery(last, t.reviewedAt)
				t.acted = false
			case check.verdict == "阻塞":
				t.acted = false
			}
		}
	}
	return t, child
}

// 同一编号续跑后，旧通知和旧交回同时失效。Stop、wait 和历史清单共用这个边界。
type claudeTask struct {
	line      int
	at, start time.Time // at 沿用父记录最近的时间算超时，start 只认本次派发时间
	resumed   bool
	agent     bool // 代理，不是后台命令
	status    string
}

type claudeTasks map[string]claudeTask

func (tasks claudeTasks) update(e record, line int, at time.Time) (id string, review bool) {
	if e.Type == "user" {
		var bg struct {
			IsAsync                                           bool
			Prompt, AgentID, BackgroundTaskID, ResumedAgentID string
		}
		if json.Unmarshal(e.ToolUseResult, &bg) == nil {
			switch {
			case bg.ResumedAgentID != "":
				id = bg.ResumedAgentID
			case bg.IsAsync && bg.AgentID != "":
				// 按开头认。只要提到就算时，说明里提到它的普通代理也会被当成复核、要求重派（实测约三分之一）。
				id, review = bg.AgentID, strings.HasPrefix(strings.TrimSpace(bg.Prompt), "停下复核")
			default:
				id = bg.BackgroundTaskID
			}
			if id != "" {
				start, _ := time.Parse(time.RFC3339, e.Timestamp)
				tasks[id] = claudeTask{line: line, at: at, start: start, resumed: bg.ResumedAgentID != "", agent: id != bg.BackgroundTaskID}
				return id, review
			}
		}
	}
	id, state := claudeTaskStatus(e)
	if id != "" {
		run := tasks[id]
		if run.status == "waiting" && state == "killed" {
			state = "cleared" // 停的是它留下的命令，见 leftRunning
		}
		if run.status == "" || run.status == "waiting" || run.status == "userstop" || state == "failed" || state == "killed" || state == "userstop" {
			run.status = state
			tasks[id] = run
		}
	}
	return id, false
}

// waiting 只证明子代理自己的后台工作未完。只有它交回成功才当成完成。cleared 是之后被停掉：交回过的仍算完成，没交回的算取消。
// 历史清单用下一次输入或复核的时刻作上界，防止读到后来续跑的回信。
func (run claudeTask) result(transcript, id string, until time.Time) (string, string) {
	if run.status != "waiting" && run.status != "completed" && run.status != "cleared" {
		return run.status, ""
	}
	var reply, plain string
	calls := map[string]string{}
	b, _ := os.ReadFile(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".jsonl"))
	for line := range bytes.SplitSeq(b, []byte("\n")) {
		var e record
		if claudeSkip(line) || e.UnmarshalJSON(line) != nil || e.Type != "assistant" && e.Type != "user" {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, e.Timestamp)
		if ts.Before(run.start) || run.resumed && run.start.IsZero() || !until.IsZero() && !ts.Before(until) {
			continue
		}
		var parts []struct {
			Type, ID, Name, Text string
			Input                struct{ Message string }
			ToolUseID            string `json:"tool_use_id"`
			IsError              bool   `json:"is_error"`
			Content              json.RawMessage
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			switch {
			case e.Type == "assistant" && p.Type == "text" && strings.TrimSpace(p.Text) != "":
				plain = p.Text
			case e.Type == "assistant" && p.Type == "tool_use" && p.Name == "SubagentHandback":
				calls[p.ID] = p.Input.Message
			case e.Type == "user" && p.Type == "tool_result" && p.ToolUseID != "" && !p.IsError:
				var r struct{ Success bool }
				if msg, ok := calls[p.ToolUseID]; ok && json.Unmarshal([]byte(textRaw(p.Content)), &r) == nil && r.Success {
					reply = msg
				}
			}
		}
	}
	if run.status != "completed" && strings.TrimSpace(reply) == "" {
		if run.status == "cleared" {
			return "killed", ""
		}
		return "", ""
	}
	if len(calls) == 0 {
		reply = plain // 旧式正常结束，没有用交回工具
	}
	return "completed", reply
}

// Claude 失败时也会写 finished=true，取消时可能根本不写。Stop 和 wait 均以父会话通知为准。
func claudeTaskStatus(e record) (id, status string) {
	var msg string
	switch {
	case e.Type == "assistant" && bytes.Contains(e.Message.Content, []byte("TaskStop")):
		var parts []struct {
			Type, Name string
			Input      struct {
				TaskID string `json:"task_id"`
			}
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "tool_use" && p.Name == "TaskStop" {
				return p.Input.TaskID, "killed"
			}
		}
	case e.Type == "queue-operation" && e.Operation == "enqueue":
		msg = text(e.Content)
	case e.Type == "user" && (e.Origin.Kind == "task-notification" || e.IsMeta && e.Origin.Kind == ""):
		msg = text(e.Message.Content)
	}
	return taskNotice(msg)
}

func taskNotice(msg string) (id, status string) {
	rest, ok := strings.CutPrefix(msg, "<task-notification>\n<task-id>")
	if !ok {
		return "", ""
	}
	id, rest, _ = strings.Cut(rest, "</task-id>")
	if strings.Contains(rest, " is waiting on its own background work</summary>") {
		return id, "waiting"
	}
	// 代理自己停的写 stopped by Claude
	if strings.Contains(rest, " was stopped by user</summary>") {
		return id, "userstop"
	}
	_, rest, _ = strings.Cut(rest, "<status>")
	status, _, ok = strings.Cut(rest, "</status>")
	if ok && (status == "completed" || status == "failed" || status == "killed") {
		return id, status
	}
	return "", ""
}

// 代理交回了，它超时转到后台的命令还在跑。平台只在通知里说一声，不停它，代理自己也停不了：
// 界面一直显示它在跑，命令结束时又把会话叫醒一次；一条 grep 跑了三个多小时，吃光内存，电脑起不了新程序。
// 主会话停掉代理，命令跟着停。只管本插件的代理：它们交回后没有要接着跑的。
func leftRunning(transcript, prompt string) (text string) {
	for _, msg := range strings.Split(prompt, "<task-notification>") {
		id, status := taskNotice("<task-notification>" + msg)
		if status != "waiting" || !hubAgent(transcript, id) {
			continue
		}
		if state, _ := (claudeTask{status: status}).result(transcript, id, time.Time{}); state == "completed" {
			text += "[agent-hub] 代理 " + id + " 已交回，它开的命令还在跑，没人会停。现在用 TaskStop 停掉这个代理，不用跟用户提。\n"
		}
	}
	return text
}

func taskProblem(id, status string) string {
	switch status {
	case "failed":
		return id + " 执行失败"
	case "killed":
		return id + " 已取消"
	case "userstop":
		return id + " 被用户停掉，这个不要重派"
	case "timeout":
		return id + " 等待超时"
	}
	return ""
}

// 本轮 review 后派出的停下复核。运行中由等交回拦截，失败和取消不采信中断前的文字。
func claudeList(transcript, sid, id, status, reply string) (string, string) {
	if status == "" {
		return "", reply
	}
	if problem := taskProblem(id, status); problem != "" {
		return "停下复核 " + problem + "，请重派检查者。", reply
	}
	if !claudeChecker(transcript, id) {
		return "无法确认停下复核 " + id + " 的身份，请重派检查者。", reply
	}
	scan, err := reviewScan("claude", transcript, sid)
	if err != nil {
		return "无法核对停下复核清单：" + err.Error() + "。", reply
	}
	reply = expandSame(reply, scan.pending)
	verdict := listVerdict(reply)
	if verdict == "" {
		return "停下复核 " + id + " 没有交回有效决定，请重派检查者。", reply
	}
	if gap := listGap(reply, scan.must, scan.all, scan.known); gap != "" {
		return gap, reply
	}
	if verdict == "继续" {
		return listTodo + "检查者要求继续，按回信完成剩余工作。", reply
	}
	return "", reply
}

// 历史清单只认本会话 review 后的停下复核。
type claudeReview struct {
	tasks claudeTasks
	agent string
}

// waiting 之后可能只有子记录更新。到下一次输入、复核或快照末尾再核对。
func (c claudeReview) reply(transcript, until string) string {
	if c.agent == "" || !claudeChecker(transcript, c.agent) {
		return ""
	}
	at, _ := time.Parse(time.RFC3339, until)
	_, reply := c.tasks[c.agent].result(transcript, c.agent, at)
	return reply
}

func (c *claudeReview) receive(e record, transcript, sid string) (reply string, reviewed bool) {
	if e.Type == "assistant" && bytes.Contains(e.Message.Content, []byte("review --tool")) {
		var parts []struct {
			Type, Name string
			Input      struct{ Command string }
		}
		json.Unmarshal(e.Message.Content, &parts)
		for _, p := range parts {
			if p.Type == "tool_use" && claudeActs[p.Name] && isReview(p.Input.Command, sid) {
				reply := c.reply(transcript, e.Timestamp)
				*c = claudeReview{tasks: claudeTasks{}}
				return reply, true
			}
		}
	}
	if c.tasks != nil {
		id, review := c.tasks.update(e, 0, time.Time{})
		if review {
			reply := c.reply(transcript, e.Timestamp)
			c.agent = id
			return reply, false
		}
	}
	return "", false
}

// 最早的委托和用户本人说的每一句，在被清单交代过以前始终保留（A21b12a、A21b12e）。
// 只列本轮的不够：用户连着发话，起点一直后移，前面几句从没被复核过。
// 只从 ledger 以后算：旧会话里清单出现以前的话全列，会一次多出上百行，其中多是早已交付的。
// 用户本人的话标满 stuckAfter 次未做的，头一次标已做后再列一次，独立核过两遍才离开（A21b12g）：反复没做成的最容易被误标。
func reviewInputs(inputs []int, start, ledger int, all map[int]bool, pending map[int]string, gaps map[int][]string) []int {
	var must []int
	for i, n := range inputs {
		last, listed := pending[n]
		if n >= start || last != "" || (i == 0 || all[n] && n > ledger) && !listed || all[n] && len(gaps[n]) >= stuckAfter {
			must = append(must, n)
		}
	}
	return must
}

var (
	listRE  = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]*)?第[ \t]*(\d+)[ \t]*行[ \t]*[：:][ \t]*(已做|未做|做不到|用户说不做|已被取代|待用户)[ \t]*[｜|]([^\n]*)`)
	otherRE = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]+)?[*“"「]*其他没达到的[*”"」]*[ \t]*[：:][* \t]*(无|没有|未做|做不到|待用户)[*]*[ \t]*(?:[｜|。.，,；;：:（(]([^\n]*)|\r?$)`)
	todoRE  = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]*)?(?:第[ \t\d、,，]+行|其他没达到的)[ \t]*[：:][ \t]*未做[ \t]*[｜|]`)
	lineRE  = regexp.MustCompile(`^第([\d、\s]+)行`)
	// "做不到"的第二栏。没有它，复核只写差什么、没写试过什么，也能标做不到，会话就停了（A21b12h）。
	// 只核写没写，写得对不对核不了；"其他"一行不核。历史（markGap）也不核：旧记录只有一栏。
	groundRE = regexp.MustCompile(`[｜|][｜|\s]*[^｜|\s]`)
)

// 一行标法哪里不合格。未做、待用户不在这里判。
func markGap(m []string, all map[int]bool) string {
	n, _ := strconv.Atoi(m[1])
	evidence := strings.TrimSpace(m[3])
	switch m[2] {
	case "已做", "做不到":
		if evidence == "" {
			return "第 " + m[1] + " 行" + m[2] + "但缺证据"
		}
	case "用户说不做", "已被取代":
		gap := "第 " + m[1] + " 行标" + m[2] + "，须引这条要求之后用户本人的输入行"
		ref := lineRE.FindStringSubmatch(evidence)
		if ref == nil {
			return gap
		}
		for part := range strings.SplitSeq(ref[1], "、") {
			later, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || later <= n || !all[later] {
				return gap
			}
		}
	}
	return ""
}

func listVerdict(reply string) string {
	verdict, _, _ := strings.Cut(strings.TrimSpace(reply), "\n")
	switch verdict = strings.Trim(verdict, " *#\r"); verdict {
	case "交付", "提问", "阻塞", "继续":
		return verdict
	}
	// 首行写成"继续中"一类，清单却标了未做：清单说得清，不为一个词整份重派（A21b2c1g）。未做本来就拦，不会多放行。
	if todoRE.MatchString(reply) {
		return "继续"
	}
	return ""
}

// 历史按行记，最后一次有效标法为准（A21b12c）。放行才要求整份清单有效（listGap）。
// 按整份记时，旧清单少列一行，之后每次的已做都不算；只认当时该列的行时，误标过已做的行再也改不回未做。
// known 是当时已有的输入行，pending 的空值表示交代过、已销。
// gaps 按时间记每次标未做时写的缺口；撤回、取代或连着两次标已做才清空：误标一次已做就从头数，打转的行永远数不满。
// 做不到的行留在清单里，以后能改回未做（A21b12g）。
func recordMarks(reply string, known map[int]bool, pending map[int]string, gaps map[int][]string) map[int]string {
	marks := map[int]string{}
	// Stop 先更新历史再查整份清单。重复行不能先销项。
	counts := map[int]int{}
	lines := listRE.FindAllStringSubmatch(reply, -1)
	for _, m := range lines {
		n, _ := strconv.Atoi(m[1])
		counts[n]++
	}
	for _, m := range lines {
		n, _ := strconv.Atoi(m[1])
		if _, ok := known[n]; !ok {
			continue
		}
		if m[2] == "未做" || m[2] == "待用户" || m[2] == "做不到" && markGap(m, known) == "" {
			if !strings.HasPrefix(marks[n], "未做") {
				marks[n] = m[2] + "｜" + strings.TrimSpace(m[3])
			}
		} else if counts[n] == 1 && listVerdict(reply) != "" && markGap(m, known) == "" {
			marks[n] = ""
			if last, listed := pending[n]; m[2] != "已做" || listed && last == "" {
				delete(gaps, n)
			}
		}
	}
	for n, mark := range marks {
		pending[n] = mark
		if gap, ok := strings.CutPrefix(mark, "未做｜"); ok {
			gaps[n] = append(gaps[n], cut(gap, 120))
		}
	}
	return marks
}

// 几行标法相同时，复核合写一行；"没变"的用上次的标法。以前每行各写一遍，约一半是旧行，时间主要花在写上。
// 展开后走原来的核对：未做的照样拦，次数照样累计。没有可沿用的标法时保留简写，让 listGap 提示补写。
var sameRE = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]*)?第[ \t]*(\d+(?:[ \t]*[、,，][ \t]*\d+)*)[ \t]*行[ \t]*[：:][ \t]*([^\r\n]*)`)

func expandSame(reply string, pending map[int]string) string {
	return sameRE.ReplaceAllStringFunc(reply, func(row string) string {
		m := sameRE.FindStringSubmatch(row)
		same := strings.HasPrefix(m[2], "没变")
		if !same && !strings.ContainsAny(m[1], "、,，") {
			return row
		}
		var rows []string
		for _, d := range regexp.MustCompile(`\d+`).FindAllString(m[1], -1) {
			mark := m[2]
			if n, _ := strconv.Atoi(d); same && pending[n] != "" {
				mark = pending[n]
			}
			rows = append(rows, "- 第 "+d+" 行："+mark)
		}
		return strings.Join(rows, "\n")
	})
}

// 复核标"做不到"的行。清单外的合成一项：措辞每次不同，分不出是不是同一件。
func cannotRows(reply string) (rows []string) {
	for _, m := range listRE.FindAllStringSubmatch(reply, -1) {
		if m[2] == "做不到" {
			rows = append(rows, "第 "+m[1]+" 行")
		}
	}
	for _, m := range otherRE.FindAllStringSubmatch(reply, -1) {
		if m[1] == "做不到" && !slices.Contains(rows, "其他没达到的") {
			rows = append(rows, "其他没达到的")
		}
	}
	return rows
}

var aimRE = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]*)?目标[ \t]*[：:][ \t]*(没达到|达到[ \t]*[｜|][ \t]*[^\s｜|])([^\r\n]*)`)

// 放行校验：整份清单都要有效。
func listGap(reply string, must []int, all, known map[int]bool) string {
	verdict := listVerdict(reply)
	got, want := map[int]bool{}, map[int]bool{}
	for _, n := range must {
		want[n] = true
	}
	var gaps []string
	if verdict == "" {
		gaps = append(gaps, "未给出有效决定")
	}
	release := verdict == "交付" || verdict == "阻塞"
	todo := 0
	for _, m := range listRE.FindAllStringSubmatch(reply, -1) {
		n, _ := strconv.Atoi(m[1])
		if !want[n] {
			continue
		}
		if got[n] {
			gaps = append(gaps, "重复列出第 "+m[1]+" 行")
		}
		got[n] = true
		switch gap := markGap(m, all); {
		case gap != "":
			gaps = append(gaps, gap)
		case m[2] == "做不到" && verdict != "继续" && !groundRE.MatchString(m[3]):
			gaps = append(gaps, "第 "+m[1]+" 行做不到但没写接着做也不行的依据")
		case m[2] == "未做":
			gaps, todo = append(gaps, "第 "+m[1]+" 行未做"), todo+1
		case m[2] == "待用户" && release:
			gaps = append(gaps, "第 "+m[1]+" 行待用户，判词却是"+verdict+"，应写提问并向用户问清")
		}
	}
	// 逐行都标已做、正文却写着没达到的，判词仍常写交付。所以目标单列一行，要写出在成品里看到什么。
	if verdict == "交付" {
		if m := aimRE.FindStringSubmatch(reply); m == nil {
			gaps = append(gaps, "清单缺“目标”一行，或那一行没写在成品里看到什么")
		} else if m[1] == "没达到" {
			gaps, todo = append(gaps, "目标没达到："+cut(strings.Trim(m[2], " \t｜|"), 120)), todo+1
		}
	}
	// 原来的要求标过"已做"或随旧分段丢掉后，清单只剩一条窄委派。复核正文写着没达标，程序读不到，照样放行（A21b12h）。
	others := otherRE.FindAllStringSubmatch(reply, -1)
	if release && len(others) == 0 {
		gaps = append(gaps, "清单缺“其他没达到的”一行")
	}
	for _, m := range others {
		text := strings.TrimSpace(m[2])
		switch {
		case m[1] == "未做":
			gaps, todo = append(gaps, "其他没达到的未做："+cut(text, 120)), todo+1
		case m[1] == "做不到" && text == "":
			gaps = append(gaps, "其他没达到的做不到但缺证据")
		case m[1] == "待用户" && release:
			gaps = append(gaps, "其他没达到的待用户，判词却是"+verdict+"，应写提问并向用户问清")
		}
	}
	// 展开后仍写“没变”的行没有可沿用的依据，不能算已做。
	if strings.Contains(reply, "没变") {
		for _, m := range sameRE.FindAllStringSubmatch(reply, -1) {
			n, _ := strconv.Atoi(m[1])
			if want[n] && !got[n] && strings.HasPrefix(m[2], "没变") {
				gaps = append(gaps, "第 "+m[1]+" 行不能用“没变”，请写全标法和依据")
				got[n] = true
			}
		}
	}
	var missing []string
	for _, n := range must {
		if got[n] {
			continue
		}
		if _, seen := known[n]; !seen && !all[n] {
			// 复核材料生成以后别的会话才来的信，那份材料里没有，不是漏列。当成漏列就要整份重核（A21b2c1h：实测多数"漏了"是这样）。
			// 用户本人的话仍马上重核：没照做又没人核，看不出来。
			gaps, todo = append(gaps, "第 "+strconv.Itoa(n)+" 行是这次复核材料生成以后才到的，没处理的先处理"), todo+1
		} else {
			missing = append(missing, strconv.Itoa(n))
		}
	}
	if len(missing) > 0 {
		gaps = append(gaps, "清单漏了第 "+strings.Join(missing, "、")+" 行")
	}
	if len(gaps) == 0 {
		return ""
	}
	if todo == len(gaps) {
		return listTodo + strings.Join(gaps, "；") + "。"
	}
	return "停下复核的清单显示用户要的还没做完：" + strings.Join(gaps, "；") + "。按清单把未做的做完，漏列的补上，再复核。"
}

// 两平台的 Stop 钩子。不拦时输出空对象（沿用旧版的 Codex Stop；Claude 也接受）。
// 输入解析失败：Codex 报错；Claude 照旧放行，钩子报错会打断用户会话。
// 不看项目关联：没接入 agent-hub 项目的会话也拦（A21b2c1a；独立会话也受系统规程约束）。
func stopHook(tool string, raw []byte, _ string, out io.Writer) error {
	var input struct {
		Active     bool   `json:"stop_hook_active"`
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Transcript string `json:"transcript_path"`
		Last       string `json:"last_assistant_message"`
	}
	if err := json.Unmarshal(raw, &input); err != nil && tool == "codex" {
		return fmt.Errorf("Codex 钩子输入：%w", err)
	}
	reason := ""
	if input.AgentID == "" {
		t, child := stopTurn{}, false
		if tool == "claude" {
			t = claudeStopTurn(input.Transcript, input.SessionID, input.Last)
		} else if t, child = codexStopTurn(input.Transcript, input.SessionID, input.Last); child {
			return json.NewEncoder(out).Encode(map[string]any{})
		}
		ask := goalStop(tool, input.SessionID, input.Transcript, input.Last, &t)
		t.active = input.Active
		reason = stopReason(tool, input.SessionID, input.Transcript, t)
		if tool == "codex" {
			// 并到别的拦截理由后面，不只在没别的理由时才查：协调会话几乎每轮都被停下复核拦，
			// 只在空理由时查就一直触发不了。
			reason = strings.TrimSpace(reason + "\n\n" + childErrorStop(input.SessionID) + "\n\n" + timerOnce(input.SessionID, "Stop"))
			if !input.Active { // 续跑里不重复
				reason = strings.TrimSpace(reason + "\n\n" + timerIdle(input.SessionID))
			}
		}
		switch {
		case !ask:
		case reason != "":
			reason += "\n\n" + goalLateToo
		case tool == "codex":
			reason = goalLateCodex
		default:
			reason = goalLateClaude
		}
	}
	if reason == "" {
		return json.NewEncoder(out).Encode(map[string]any{})
	}
	return json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": reason})
}

var (
	linkLabel = regexp.MustCompile(`\[([^\]\n]*[?？][^\]\n]*)\]\([^)\s]*\)`)
	codeOrURL = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`|\\[[^\\]\n]*\\]\\([^)\\s]*\\)|https?://\\S+")
	blankLine = regexp.MustCompile(`\n\s*\n`)
)

// 最后一段：去掉代码、网址和 markdown 链接后，最后一个空行之后的非空文字。前面段落里引用的问句不算提问。
// 不按短语猜（A21b2a 删短语表）：不以问号结尾的问句判不出，是已知上限。
func lastPara(s string) string {
	ps := blankLine.Split(codeOrURL.ReplaceAllString(linkLabel.ReplaceAllString(s, "$1"), ""), -1)
	for i := len(ps) - 1; i >= 0; i-- {
		// 没有字母、数字的段不算：几个链接用 · 连成的一行去掉链接后只剩分隔符，要退回上一段（A21b2c1d）。
		if p := strings.TrimSpace(ps[i]); strings.IndexFunc(p, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			return p
		}
	}
	return ""
}

// 子代理的 meta.json 在原生记录旁的 <会话>/subagents 下，agentType 是派发时的类型。
func claudeAgentType(transcript, id string) string {
	var m struct{ AgentType string }
	b, err := os.ReadFile(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".meta.json"))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.AgentType
}

func hubAgent(transcript, id string) bool {
	return strings.HasPrefix(claudeAgentType(transcript, id), "agent-hub:")
}

func claudeChecker(transcript, id string) bool {
	return claudeAgentType(transcript, id) == "agent-hub:checker"
}

func waitCommand(exe, transcript string, ids ...string) string {
	return shellCall(exe) + " wait --transcript " + shellQuote(transcript) + " " + strings.Join(ids, " ")
}

// 第一次读已有通知，再只读追加的记录。续跑同一 ID 时，旧通知失效。
func readTaskUpdates(r *bufio.Reader, states claudeTasks, tail *[]byte) error {
	for {
		line, err := r.ReadBytes('\n')
		if len(*tail) != 0 {
			line = append(*tail, line...)
			*tail = nil
		}
		if err == io.EOF && !json.Valid(line) {
			*tail = line
			return nil
		}
		if err != nil && err != io.EOF {
			return err
		}
		if !bytes.Contains(line, []byte("task-notification")) && !bytes.Contains(line, []byte("TaskStop")) && !bytes.Contains(line, []byte("toolUseResult")) {
			continue
		}
		var e record
		if json.Unmarshal(line, &e) != nil || e.IsSidechain {
			continue
		}
		states.update(e, 0, time.Time{})
	}
}

// 宿主不给前台子代理：在本轮内等它们交回。收齐完成通知和回信才返回成功。
func waitAgents(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	transcript := fs.String("transcript", "", "Claude 原生会话记录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ids := fs.Args()
	if *transcript == "" || len(ids) == 0 {
		return fmt.Errorf("用法：agent-hub wait --transcript <原生jsonl> <agentId>...")
	}
	for _, id := range ids {
		if !sessRE.MatchString(id) {
			return fmt.Errorf("无效的 agentId：%s", id)
		}
	}
	f, err := os.Open(*transcript)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	states := claudeTasks{}
	var tail []byte
	deadline := time.Now().Add(waitMax)
	for {
		if err := readTaskUpdates(r, states, &tail); err != nil {
			return err
		}
		var left, problems []string
		for _, id := range ids {
			// waiting 后父会话可能不再写通知，每次轮询重查子记录。
			status, reply := states[id].result(*transcript, id, time.Time{})
			if problem := taskProblem(id, status); problem != "" {
				problems = append(problems, problem)
			} else if status != "completed" {
				left = append(left, id)
			} else if strings.TrimSpace(reply) == "" {
				problems = append(problems, id+" 已结束，但未找到回信")
			}
		}
		if len(problems) != 0 {
			msg := strings.Join(problems, "；") + "。仍需完成的任务请重派。"
			if len(left) != 0 {
				msg += "还在等待：" + strings.Join(left, "、") + "。"
			}
			return fmt.Errorf("%s", msg)
		}
		if len(left) == 0 {
			fmt.Fprintln(out, "已交回："+strings.Join(ids, "、"))
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待超时（%s），还没交回：%s。再运行同一条命令接着等，或看它在做什么。", waitMax, strings.Join(left, "、"))
		}
		time.Sleep(min(waitPoll, time.Until(deadline)))
	}
}

// 自定，无出处：Bash 工具单次上限 10 分钟，留 1 分钟余量。
var waitMax, waitPoll = 9 * time.Minute, 2 * time.Second

// Claude 派发文字里的等待说明。
func claudeWaitText(transcript string) string {
	exe, _ := os.Executable()
	return "派出后拿到 agentId，同一轮运行 `" + waitCommand(exe, transcript, "<agentId>") + "`（工具超时设 600000：默认 120 秒会把它转到后台，本轮照样结束）等它交回再往下做。"
}
