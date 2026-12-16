# agent-hub

A project management layer for Claude Code and Codex. It keeps each project's goal, rules, lessons and a tree of work nodes inside the project itself, feeds them to the agent at the moments that matter, and steps in when the agent is about to stop or start changing things, so it checks its work first. You follow progress on a local web page.

## Why it exists

Run Claude Code or Codex on a real project for a few weeks and the same problems keep coming back:

- **Sessions don't add up.** Every new session starts from scratch. It doesn't know what was done, what was decided or what already failed. The agent reinvents things, and you lose track of where the project actually stands.
- **The agent drifts.** In long sessions it gradually stops following its rules and skills. You keep correcting it to get it back to the main goal. Small mistakes pile up, the task slowly wanders off, and later decisions contradict earlier ones.
- **Important rules don't stick.** Take "find the root cause, don't patch the symptom." Remind the agent and it behaves for a few turns, then slips again.
- **It acts before it understands.** It starts editing before analyzing the request or finding the root cause, and only rethinks after the change gets reverted.
- **It mistakes polish for done.** It keeps refining side details and never delivers the core result you asked for. Or the opposite: it stops on its own before the core is finished.

These share one cause: an agent pays most attention to its latest input. Rule text buried in a long context, and reflection after the fact, only work for a while. So instead of writing more rule documents, agent-hub does four things:

1. **Keeps the project record in the project.** The goal, rules, lessons and node tree are plain files in the project directory. Any session can read them, and you can edit them directly.
2. **Delivers it at the right moment.** At session start, on every message, during long stretches of autonomous work, and before a turn ends, hooks put the relevant context and reminders right in front of the agent.
3. **Uses dedicated agents as gatekeepers.** Before work starts, midway, and before stopping, an independent checker agent asks whether the work has drifted from the goal, gone down a rabbit hole, or really delivered the core result.
4. **Learns from mistakes.** When a piece of work ends, the pitfalls are recorded as they happened, then distilled into rules by root cause and added to the project rules. Rules that apply across projects go through a review before they reach your global rules.

## What it is

Each project gets:

- `AGENTS.md`: the project rules, in the project root.
- `.agent/goal.md`: the project goal. Only a goal you have confirmed counts.
- `.agent/lessons.md`: the raw record of lessons learned.
- `.agent/nodes/`: the node tree. A node records one piece of work: a status, a one-line summary, and a README (input, process, conclusion). The tree doubles as the system's design map: the goal determines which features the system needs, and each piece of work hangs under the feature it serves.

The plugin provides:

- **Hooks.** At session start they inject the usage guide, the goal, the project rules and the top two levels of the tree (plus any nodes in progress). Every message carries a work reminder. After 30 minutes of autonomous work the agent is prompted to reflect midway. Both list the nodes created or updated since the last one, including those changed by other sessions on the same project, and then the other nodes in progress. Before the first new file of each turn, the agent is stopped once and asked to state what it is about to do and look for an existing solution first. Before a turn ends, if the agent changed things without a review, or ends by asking you a question, it is asked to run a stop review first.
- **Dedicated agents.** The mounter finds the parent node for new work and turns up earlier attempts at the same thing, plus related work already in the project files (diagnostics, test output, research notes), flagging any that no node records. The checker runs the pre-work check, the midway check and the stop review. The curator distills lessons into rules. The reviewer decides whether a rule applies across projects.
- **Skills.** `agent-hub:setup` audits your global rules. `agent-hub:import` brings a project with a lot of existing work into agent-hub.
- **A web page.** `agent-hub web` opens it locally. It shows facts only. You can edit the goal, rules and lessons there; it never assigns work.

Claude Code and Codex share the same goal, nodes and agent role definitions. The hooks are adapted to each host's events.

## Platform

agent-hub is a single Go program with no runtime to install. The plugin ships prebuilt binaries for Windows (x64), macOS (Apple Silicon) and Linux (x64); the hooks pick the right one for your system. Intel Macs and ARM Linux are not prebuilt yet: build from source (see Build) and name the binary `bin/agent-hub-<os>-<arch>`, e.g. `agent-hub-darwin-amd64`.

## Install

The checker uses [Ponytail](https://github.com/DietrichGebert/ponytail) to look for simpler solutions before work starts. Both hosts install the full plugin from its author's repository. It includes Node.js hooks that can activate Ponytail in every session and a Claude Code task board. You can also invoke the skill directly with `/ponytail:ponytail` in Claude Code or `$ponytail:ponytail` in Codex.

### Claude Code

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

Start a new session to use it. During setup, `agent-hub:setup` runs `claude plugin install ponytail@agent-hub` if no marketplace has installed Ponytail yet. It leaves disabled plugins alone. agent-hub works without Ponytail. You can run `agent-hub` directly inside a session.

### Codex

```
codex plugin marketplace add wpydcr/agent-hub
```

Then install agent-hub from Plugins in Codex, or from the command line: `codex plugin add agent-hub@agent-hub`.

During setup, `agent-hub:setup` runs `codex plugin add ponytail@agent-hub` if the plugin is missing. It leaves disabled plugins alone. You can use the skill in a new thread. If you want Ponytail's automatic activation, review its hooks separately in `/hooks`.

The Codex hooks are not registered by the plugin. They go into your user hooks file, `~/.codex/hooks.json` (under `CODEX_HOME` if you set it), as fixed commands that run the program inside the installed plugin. Codex ties the trust of plugin hooks to the plugin's whole content, so every plugin update would invalidate it and silently stop the hooks. User hooks are trusted by their definition only: updates replace the program, the commands stay the same, and the trust holds.

Set up the hooks once after installing:

1. In a Codex session, run the `agent-hub:setup` skill (or ask the agent to). On Codex it first runs `agent-hub codex-hooks`. The agent runs it; you don't need to. The command adds the agent-hub hooks to `~/.codex/hooks.json` and keeps any hooks you already have there. Then it trusts the six agent-hub hooks for you: it starts a separate `codex app-server`, the same interface that Codex's `/hooks` screen uses, and marks only those six as trusted. It doesn't change the trust of your other hooks. This step confirms Codex's hook trust on your behalf. If you don't want that, you can revoke the trust in `/hooks` (run `codex` in a terminal and type `/hooks`). Trust applies machine-wide, so the hooks also run in desktop chats without a project. It happens once per machine; plugin updates don't need it again. The command needs `codex` on your `PATH`. If it isn't there, the command says so, and you trust the hooks once yourself in `/hooks` (if PowerShell blocks scripts, run `codex.cmd`).
2. If the Codex desktop app was running, quit it completely and reopen it. Threads that were already open don't pick up new hooks.

### First run

Run `agent-hub:setup` to audit the global rules of the tool you're using. It compares them with agent-hub's presets, finds what's missing, conflicting or duplicated, and writes rules as you decide. When you later install agent-hub in the second tool, audit that one too. `agent-hub setup-state` shows the audit status. If your rules or agent-hub's presets change after an audit, new sessions tell you in one line and don't audit until you ask.

## Usage

- Open a session in a project and tell the agent "use agent-hub to manage this project". It runs `agent-hub init` to create `.agent/`, then writes the goal with you.
- For a project that already has a lot of work behind it, use `agent-hub:import`. It has you confirm the goal first, then builds the node tree, rules and lessons from session logs, docs and git history.
- If the session isn't running in the project directory, say which project you mean. The agent runs `agent-hub use` to link the current session to it.
- To follow progress, run `agent-hub web` to open the local page in your browser. `agent-hub web --shortcut` puts a shortcut on your desktop.
- For the full command list, run `agent-hub` with no arguments.

Before ending a turn, declaring completion, pausing or moving on to polish, the agent runs `agent-hub review` and sends an independent checker to compare the result with the original request. The review separates user messages from delegated instructions in the native session log. Encrypted delegation text stays unreadable.

Codex Stop checks the command's exit code and the review material and dispatch lines for this session. It follows the generated checker name through the native start and completion events and checks the final reply from that agent. The first line must be 交付 (deliver), 继续 (continue), 提问 (ask) or 阻塞 (blocked). A missing decision or 继续 prompts the executor to finish the work. Later commands, edits or worker activity require fresh review. Older records without output or exit status only support checking the command text.

The input index points to the preceding assistant answer so the checker can recover what the user was responding to. The checker compares the full request with actual results. Stop tracks review reminders by the unique checker name. Waiting for a checker, an invalid reply and an explicit 继续 can each prompt once per review, including on a resumed Codex turn. Commands and edits preserve an outstanding decision until a fresh review replaces it. Question and handoff reminders remain limited to once per turn. Stop cannot judge the answer itself, prevent a native Goal update or force a stopped host to resume.

For independent steps, pass a fresh worker the node path, the user's words and the necessary scope and interfaces. Ordinary Codex workers get the project goal and entry point without the node tree or the coordinator's instructions. Replace a worker whose premise is wrong. A new worker should check the original input before relying on previous conclusions.

For Codex session handoffs, `handoff <node> -` leaves a pending request with the coordinator. After `handoff <node> <new-id> --thread <old-id>`, the replacement must update the same node with `set <node> --status 进行中` or a progress summary from its own session. The request survives reminder delivery and can be recovered at session start or the next user message. Confirm the actual outcome separately. The coordinator still needs a host event to receive a reminder.

In the local project page, **打开主会话** opens the current coordinator in Codex Desktop. Refresh the page after a handoff. `agent-hub -C <project> coordinator` lists the same contacts and recent child replies. Independent groups have separate entries. Handoffs pause the old Goal and leave the previous chat visible unless you request archiving. Check existing global rules for older instructions to archive automatically.

Child chats get a link to include in their replies. Coordinators get short excerpts of their children's latest answers on resume, on user input and when tool activity picks up a change. A new turn invalidates the preceding answer. The review asks for a consolidated outcome and any remaining work. The plugin cannot wake an idle chat or send messages on its own.

When a project has work in progress, a message or tool event can trigger a midway check after 30 minutes. If a Codex Goal identifies one project node by its full README path and that node is already complete, other sessions' work will not trigger a midway check for this thread. An ambiguous Goal keeps the usual check. If reading the log or saving the digest fails, the next eligible event retries. The Codex digest points to the last eight commands and four file change events by log line, with exit codes and up to three paths per change.

The final review still runs. It includes excerpts and log line numbers for checker replies since the latest input. The checker verifies the current scope and reuses unchanged evidence, focusing on gaps, conflicting evidence and later changes. A previous reply cannot authorize the current stop.

## Update

Each host manages Ponytail separately. Updates can lag upstream commits.

- In Claude Code, [enable auto-update](https://code.claude.com/docs/en/plugins/install#keep-plugins-updated) for the agent-hub marketplace in `/plugin`. To update manually, run `claude plugin update agent-hub@agent-hub` and `claude plugin update ponytail@agent-hub`. If you installed Ponytail from another marketplace, use its original plugin ID. Run `/reload-plugins` or start a new session. Claude Code can reuse cached files until the author changes the plugin version.
- In Codex, run `codex plugin marketplace upgrade agent-hub`. If you're upgrading from a release without Ponytail or only Ponytail changed, run `codex plugin add ponytail@agent-hub`, then open a new thread. If you installed Ponytail from another marketplace, use its original plugin ID.

The agent-hub hook commands in `~/.codex/hooks.json` stay trusted across updates and reinstalls. Codex may ask you to trust Ponytail's own hooks again.

Upgrading from an earlier version whose plugin registered the hooks itself: after the update the old plugin hooks are gone, so set up the hooks once as described under Install (the agent runs `agent-hub codex-hooks`, which writes and trusts the hooks, then you restart the desktop app). Later updates need nothing.

To confirm that the hooks are running, open a Codex session and have the agent run any agent-hub command, for example `agent-hub tree`. Each hook run records its time and result in `~/.agent-hub/sessions/<session>.hook.<event>.json`. If the session has no hook record, or Codex's own session log shows commands or a new user turn after the last hook run, the command output starts with a line saying the agent-hub hooks are not running and what to do: the agent runs `agent-hub codex-hooks`, which writes and trusts the hooks, and you restart the desktop app. No such line means the hooks are running.

## Uninstall

- In Claude Code, run `claude plugin uninstall agent-hub@agent-hub`. If you also want to remove Ponytail, uninstall `ponytail@agent-hub` before running `claude plugin marketplace remove agent-hub`.
- In Codex, uninstall agent-hub from Plugins or run `codex plugin remove agent-hub@agent-hub`. Delete the agent-hub entries (status message `agent-hub: <event>`) from `~/.codex/hooks.json` so they stop calling the removed program. To remove the copy of Ponytail installed by setup, run `codex plugin remove ponytail@agent-hub`.
- The `.agent/` directory in each project is the project record itself. Uninstalling doesn't delete it; remove it by hand if you want it gone. `~/.agent-hub` holds the project list, session state and rule audit status, and you can delete it once you no longer need it.

Changing agent-hub itself? Read [AGENTS.md](AGENTS.md) first: what the plugin does and does not do, and how its text is kept short and project-neutral.

## Build

With Go installed, from the repository root:

```
go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/agent-hub.exe .
GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o bin/agent-hub-darwin-arm64 .
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/agent-hub-linux-amd64 .
```

For another system, build `bin/agent-hub-<os>-<arch>` the same way (`<os>` and `<arch>` as Go names them, e.g. `darwin`/`amd64`).

## License

[MIT](LICENSE)
