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

### Claude Code

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

It takes effect in new sessions, and you can run `agent-hub` directly inside a session.

### Codex

```
codex plugin marketplace add wpydcr/agent-hub
```

Then install agent-hub from Plugins in Codex, or from the command line: `codex plugin add agent-hub@agent-hub`.

The Codex hooks are not registered by the plugin. They go into your user hooks file, `~/.codex/hooks.json` (under `CODEX_HOME` if you set it), as fixed commands that run the program inside the installed plugin. Codex ties the trust of plugin hooks to the plugin's whole content, so every plugin update would invalidate it and silently stop the hooks. User hooks are trusted by their definition only: updates replace the program, the commands stay the same, and the trust holds.

Set up the hooks once after installing:

1. In a Codex session, run the `agent-hub:setup` skill (or ask the agent to). On Codex it first runs `agent-hub codex-hooks`. The agent runs it; you don't need to. The command adds the agent-hub hooks to `~/.codex/hooks.json` and keeps any hooks you already have there. Then it trusts the six agent-hub hooks for you: it starts a separate `codex app-server`, the same interface that Codex's `/hooks` screen uses, and marks only those six as trusted. It doesn't change the trust of your other hooks. This step confirms Codex's hook trust on your behalf. If you don't want that, you can revoke the trust in `/hooks` (run `codex` in a terminal and type `/hooks`). Trust applies machine-wide, so the hooks also run in desktop chats without a project. It happens once per machine; plugin updates don't need it again. The command needs `codex` on your `PATH`. If it isn't there, the command says so, and you trust the hooks once yourself in `/hooks` (if PowerShell blocks scripts, run `codex.cmd`).
2. If the Codex desktop app was running, quit it completely and reopen it. Threads that were already open don't pick up new hooks.

### First run

Run `agent-hub:setup` to audit the global rules of the tool you're using. It compares them with agent-hub's presets, finds what's missing, conflicting or duplicated, and writes rules as you decide. When you later install agent-hub in the second tool, audit that one too. `agent-hub setup-state` shows the audit status.

## Usage

- Open a session in a project and tell the agent "use agent-hub to manage this project". It runs `agent-hub init` to create `.agent/`, then writes the goal with you.
- For a project that already has a lot of work behind it, use `agent-hub:import`. It has you confirm the goal first, then builds the node tree, rules and lessons from session logs, docs and git history.
- If the session isn't running in the project directory, say which project you mean. The agent runs `agent-hub use` to link the current session to it.
- To follow progress, run `agent-hub web` to open the local page in your browser. `agent-hub web --shortcut` puts a shortcut on your desktop.
- For the full command list, run `agent-hub` with no arguments.

Before the agent ends a turn, declares something done, pauses, or moves on to non-essential polish, it runs the `agent-hub review` command given in the reminder and then sends the checker agent to do a stop review. The review pulls the exact words of the user and of whoever delegated the work from the native session logs, and checks whether this turn achieved what was asked. The hooks only guarantee that the review runs, not that the model judges correctly. Passing tests alone don't count as delivery either.

## Update

- Claude Code: `claude plugin update agent-hub@agent-hub`. Right after a new commit is pushed, the host may report that it's already up to date for about 30 seconds. Wait a moment and run it again.
- Codex: `codex plugin marketplace upgrade`.

Updating doesn't touch the Codex hooks or their trust: the hook commands in `~/.codex/hooks.json` stay the same and run the updated program. Reinstalling the plugin doesn't affect them either.

Upgrading from an earlier version whose plugin registered the hooks itself: after the update the old plugin hooks are gone, so set up the hooks once as described under Install (the agent runs `agent-hub codex-hooks`, which writes and trusts the hooks, then you restart the desktop app). Later updates need nothing.

To confirm that the hooks are running, open a Codex session and have the agent run any agent-hub command, for example `agent-hub tree`. Each hook run records its time and result in `~/.agent-hub/sessions/<session>.hook.<event>.json`. If the session has no hook record, or Codex's own session log shows commands or a new user turn after the last hook run, the command output starts with a line saying the agent-hub hooks are not running and what to do: the agent runs `agent-hub codex-hooks`, which writes and trusts the hooks, and you restart the desktop app. No such line means the hooks are running.

## Uninstall

- Claude Code: `claude plugin uninstall agent-hub@agent-hub`, then `claude plugin marketplace remove agent-hub`.
- Codex: uninstall agent-hub from Plugins, or run `codex plugin remove agent-hub@agent-hub`. Then delete the agent-hub entries (status message `agent-hub: <event>`) from `~/.codex/hooks.json`; otherwise they keep calling the removed program.
- The `.agent/` directory in each project is the project record itself. Uninstalling doesn't delete it; remove it by hand if you want it gone. `~/.agent-hub` holds the project list, session state and rule audit status, and you can delete it once you no longer need it.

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
