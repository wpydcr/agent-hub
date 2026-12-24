# agent-hub

**Your coding agent knew the rule. It broke it anyway.**

We went looking through our own session logs for moments when an agent repeated a mistake it had been told not to make. We found 21. In 20 of them, the rule was already in its context.

So writing more rules wasn't the fix. agent-hub is a plugin for Claude Code and Codex that works on the moments where things go wrong instead. It puts what matters in front of the agent right when it decides. When the agent says it's done, or has been patching the same spot for half an hour, a second agent checks it against your own words and sends it back if something is missing.

```text
Online store: customers can pay on the first try            (example)
├─ A1 [done]     Retry failed charges without charging twice
├─ A2 [failed]   Put payments on a queue: orders vanished on restart
└─ A3 [active]   Tell the customer why a card was declined   ← another session

You, in a new session:  "let's put payments on a queue"
agent-hub, to the agent: A2 already tried this. Read why it failed first.
```

## Install

**Claude Code**

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

**Codex**

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse agents --sparse bin --sparse hooks --sparse rules --sparse skills
codex plugin add agent-hub@agent-hub
```

Then, in a new session, ask the agent to run `agent-hub:setup`. Codex doesn't run a hook until it's trusted, so on Codex this step writes six hooks to `~/.codex/hooks.json` and **marks those six as trusted for you**. Your other hooks stay as they are, and you can revoke the trust in `/hooks`. [Details for Codex](docs/codex.md).

agent-hub also **sets auto-compact in each tool**, once, so that sessions compact automatically at about 400,000 tokens. The session tells you when it does. [What it writes, and how to pick another number](docs/install.md#auto-compact).

It is a single program with nothing else to install, for Windows (x64), macOS (Apple Silicon) and Linux (x64). [Other systems](docs/build.md) can build it with Go.

## Try it

Say this in any project:

> Use agent-hub to manage this project.

If the project already has weeks of work behind it, ask for `agent-hub:import`. It confirms the goal with you, then builds the tree from your session logs, docs and git history.

You don't have to create a project record. The checks also work in sessions without one.

## The problem behind the problems

Sessions that start from zero, agents that patch the same spot all afternoon, work called done when half of it is missing: these look like separate problems. They have the same two halves.

1. **What the agent needed to see wasn't in view when it decided.** It was in another session, or a hundred messages up.
2. **Seeing it isn't enough.** An agent deep in a task will read a rule and still talk itself past it. Someone who isn't deep in the task has to look.

Every feature here is one of those two things, placed at one moment:

| The moment | What usually goes wrong | What agent-hub does |
|---|---|---|
| A session starts | It starts from zero | Shows it the goal, the rules and the state of the tree |
| You mention something | Another session already solved it, or already failed at it | Brings up the entries whose words match yours |
| Before the first change | It starts on its own guess of what you want | Writes your goal back to you in your own words and waits for one yes or one correction. A session that is already under way does it in its next reply. Every later check measures against that goal, not against your last remark |
| New work begins | The agent builds the literal request, from scratch | A scout works out what you need and what "good" looks like, then checks the tree, your files, and GitHub, Hugging Face and forums |
| Work drags on | It keeps patching one spot while the real blocker sits elsewhere | An independent check looks back to the first try, names what is really blocking you, and sends the agent there: go on, change course, or start over |
| Work is split up | Your request shrinks as it is passed along | The main session sees each child session's state and latest answer |
| The agent wants to stop | It calls half the job done, or hands you a question it could answer | A second agent goes through what you asked, line by line, and marks what is and isn't done |

## One tree, many sessions

```mermaid
flowchart TB
    you["What you asked for"] --> tree[("Project tree<br/>goal, rules,<br/>what worked, what failed")]
    tree --> s1["Claude Code session"]
    tree --> s2["Codex session"]
    s1 -->|"results and dead ends"| tree
    s2 -->|"results and dead ends"| tree
    s1 --> check{"Independent check"}
    s2 --> check
    check -->|"something is missing"| s1
    check -->|"it's all there"| done["Back to you"]
```

The tree is a noticeboard for all your sessions, in both tools. Each entry records one piece of work: what it was for, what happened, and what to know before trying it again. Failed attempts stay on the board, because those are the ones worth not repeating.

It is all plain text in your project: `AGENTS.md` for the rules, `.agent/` for the goal, the tree and the lessons. Read it, edit it, commit it. Uninstalling doesn't touch it. `agent-hub web` shows the tree in your browser.

## What it can't do

- **It can't force an agent to be right.** Hooks can remind an agent and send it back a limited number of times. The checker is a model too, and it is sometimes wrong.
- **We have no benchmark yet.** The 21 cases show that the problem is real. They were picked out by hand, so they are not a failure rate, and they don't prove the cure.
- **Bringing up old entries misses a lot.** It matches words, not meaning. Of 34 real messages, 23 had an entry worth showing, and it found the right one for 4. The scout, which reads the tree by meaning, is the better net, but it only goes out when new work begins.
- **Checks cost time and tokens.** A stop check takes a couple of minutes. Turns that only answer a question or look something up skip it.
- **It can't wake an idle session.**
- **The program talks to the agent in Chinese**, and so do the command output and the web page. Agents follow it whatever language you write in, and answer you in yours.

## Works alongside

agent-hub doesn't teach an agent how to code, so keep the tools that do. [Superpowers](https://github.com/obra/superpowers) covers development method. [beads](https://github.com/gastownhall/beads) is stronger if you need a task graph with dependencies. The scout and the checker use [Ponytail](https://github.com/DietrichGebert/ponytail) to look for simpler solutions; setup installs it if it's missing.

## Docs

[Install, update, uninstall](docs/install.md) · [Codex](docs/codex.md) · [How it works](docs/how-it-works.md) · [Build](docs/build.md) · [Changing agent-hub](AGENTS.md)

## License

[MIT](LICENSE)
