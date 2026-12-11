# agent-hub

给 Claude Code 和 Codex 用的项目管理系统。它把每个项目的目标、规则、教训和一棵工作节点树存在项目里，在会话的关键时刻自动送给 Agent，并在 Agent 要停下或要动手时拦一下、提醒它核对。人在本机网页上看进展。

目前只支持 Windows。程序是一个 exe（`bin/agent-hub.exe`），不需要装任何运行时。

## 为什么做这个

用 Claude Code、Codex 做一个持续几周的真实项目，会反复遇到这些问题：

- **多个会话协作难。** 每个新会话都从零开始，不知道前面做过什么、定过什么、失败过什么。Agent 反复造轮子，人也很难看清整个项目进展到了哪里。
- **Agent 会跑偏。** 长会话里，规则和技能做着做着就不遵循了。用户要反复纠正，Agent 才回到主线目标。小错误长期积累，任务慢慢漂移，前后决定互相冲突。
- **重要规则反复忘。** 例如"不要打补丁，要找根因"。强调之后好几轮不犯，没多久又犯。
- **不理解需求就动手。** 没分析需求、没找到根因就开始改，被回滚之后才反思重做。
- **把完美当作完成。** 为非核心的细节一直打磨，迟迟交不出用户要的核心结果；或者反过来，核心还没做完就自己停下来。

这些问题有一个共同的原因：Agent 最重视最新的输入，长上下文里的规则文字和事后反思只管一阵子。所以 agent-hub 不靠多写规则文档，而是：

1. **把项目记录放进项目里。** 目标、规则、教训和节点树都是项目目录里的普通文件，任何会话都读得到，人也能直接改。
2. **在关键时刻送到。** 会话开始、每条消息、长时间自主工作、准备结束一轮时，钩子把相关内容和提醒直接送给 Agent。
3. **用专职 Agent 把关。** 开工前、中途和停下前，由独立的检查 Agent 核对这件工作是否偏离目标、是否钻牛角尖、核心结果是否真的达到。
4. **从错误里学。** 一件工作结束后，把踩过的坑原样记下，再从根因提炼成规则，写进项目规则；跨项目通用的，经审核后写进全局规则。

## 它是什么

每个项目有：

- `AGENTS.md`：项目规则，在项目根目录。
- `.agent/goal.md`：项目目标。用户确认过的目标才算数。
- `.agent/lessons.md`：教训的原始记录。
- `.agent/nodes/`：节点树。一个节点是一件工作的记录，有状态、一句话摘要和 README（输入、处理流程、结论）。树同时是系统设计的结构图：从目标推出系统要有哪些功能，每件工作挂在它解决的功能下面。

插件提供：

- **钩子**：会话开始时注入用法、目标、项目规则和树的前两层（加进行中的节点）；每条消息带工作提醒；自主工作满 30 分钟提醒中途反思；每一轮第一次新建文件前拦一次，要求先说清要做什么、先查现成的做法；一轮结束前，如果动了手却没复核，或在结尾向用户提问，要求先跑停下复核。
- **专职 Agent**：挂载（给新工作找上级节点，找出做过的同一件事）、检查（开工检查、中途复查、停下复核）、梳理（把教训提炼成规则）、审核（判断规则是否跨项目通用）。
- **技能**：`agent-hub:setup` 审计你的全局规则；`agent-hub:import` 把已经做了很多工作的项目接入 agent-hub。
- **网页**：`agent-hub web` 在本机打开，只显示事实，人可以改目标、规则和教训，不派任务。

Claude Code 和 Codex 共用同一份目标、节点和角色正文，钩子分别适配两边的事件。

## 安装

### Claude Code

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

新开的会话即生效，会话里可以直接运行 `agent-hub`。

### Codex

```
codex plugin marketplace add wpydcr/agent-hub
```

然后在 Codex 的 Plugins 里安装 agent-hub。用命令行也可以：`codex plugin add agent-hub@agent-hub`。

装好后要在界面上信任插件的钩子，钩子才会运行：点输入框旁的 Review hooks，或打开 Settings > Hooks。没有添加任何项目时 Settings 页是空的，先添加一个项目。这是 Codex 的规定，agent-hub 不绕过它。

### 第一次使用

按 `agent-hub:setup` 审计当前工具的全局规则。它对照 agent-hub 的预设，找出缺失、冲突和重复，按你的决定写规则。之后再装第二个工具时，也对它审计一次。`agent-hub setup-state` 查看审计状态。

## 用法

- 在一个项目里开会话，对 Agent 说"用 agent-hub 管理这个项目"。它运行 `agent-hub init` 建 `.agent/`，再和你一起写目标。
- 项目已经做了很多工作时，用 `agent-hub:import` 接入。它先让你确认目标，再从会话记录、文档和 git 历史写出节点树、规则和教训。
- 会话不在项目目录里时，说清要做哪个项目。Agent 运行 `agent-hub use` 关联当前会话。
- 看进展：运行 `agent-hub web`，浏览器打开本机网页。`agent-hub web --shortcut` 在桌面放一个快捷方式。
- 命令一览：运行 `agent-hub`（不带参数）。

准备结束一轮工作、宣告完成、暂停或转去做非核心完善以前，Agent 先运行提醒里给出的 `agent-hub review` 命令，再派检查 Agent 做停下复核。复核从原生会话记录里取用户和委派方的原话，核对这一轮做的事是否达到了委托的目的。钩子只保证复核被运行，不保证模型判断正确；测试通过本身也不算交付。

## 更新

- Claude Code：`claude plugin update agent-hub@agent-hub`。刚有新提交时，宿主约 30 秒内会直接报"已是最新"，稍等再运行一次。
- Codex：`codex plugin marketplace upgrade`。

每次更新后，Codex 会把 agent-hub 的钩子标成已修改，要在 Review hooks 或 Settings > Hooks 里重新信任一次。这是 Codex 的规定。

## 卸载

- Claude Code：`claude plugin uninstall agent-hub@agent-hub`，再 `claude plugin marketplace remove agent-hub`。
- Codex：在 Plugins 里卸载 agent-hub，或运行 `codex plugin remove agent-hub@agent-hub`。
- 各项目里的 `.agent/` 是项目记录本身，卸载不删，要删请手动删。`~/.agent-hub` 里是项目列表、会话状态和规则审计状态，不用了可以删。

## 构建

装 Go 后，在仓库根目录：

```
go build -trimpath -ldflags "-s -w" -o bin/agent-hub.exe .
go test ./...
```

## 许可证

[MIT](LICENSE)
