# agent-hub

**Did the session deliver what you asked for?** agent-hub checks the reply against your request in Claude Code and Codex. If the session stops early, it can send the session back to finish the work.

A separate model call reads your words and the work recorded by the app. It identifies the result you want and what would show that you have it. That becomes the goal for this session. If you set a goal in the app, agent-hub can use it when the record identifies you as its author. The plugin never sets a native `/goal` for you.

## One job per session

Suppose you ask for two invitations to a school fair, one for teachers and one for staff.

- **"Keep each under 60 words."** Carry on in the same session. The word limit applies to both invitations.
- **The session hands back only the teachers' invitation.** The stop check can ask it to write the staff invitation. When it replies again, the check uses the new reply.
- **"Plan my move to another city."** Start a new session for the move. Once agent-hub detects the change of job and verifies it against your new words, it blocks further changes in the old session and asks you to open a new one.

## When it steps in

| When | What happens |
|---|---|
| You send a message | The check runs in the background. Work can start before it finishes. |
| The session uses a tool | The hook can pass along a short reminder. Your app still decides whether the tool may run. |
| Work has taken about ten minutes | One check looks for work outside the goal and large pieces that others could take on. |
| The session stops | Codex waits up to 52 seconds for a decision. In the Claude Code desktop app you see the reply immediately. A background check can wake the session if work is missing. |
| You interrupt the session | When the app reports the interruption, agent-hub leaves the session stopped. |

Checks can miss a problem or misunderstand a correction. They use the session record and cannot verify facts outside it. A check that comes too late cannot undo a tool call or wake a Codex session that has already stopped. Keep your app's permission checks in place for sending, deleting and paying.

## One tree for your project

Claude Code and Codex sessions can share a project tree. It records the parts of the work, where each stands and what was tried. New sessions get an overview. You can edit the tree and leave notes.

Ask a session to run `agent-hub open` to see the tree in your browser or `agent-hub desktop` to add a desktop icon. [Running the commands in your terminal](docs/install.md#the-commands) takes the full path.

## Install

**Claude Code**

Use Claude Code 2.1.335 or later for the `Interrupt` hook.

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

New sessions have it. In those already open, type `/reload-plugins`.

**Codex** on Windows, in PowerShell

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse bin --sparse hooks
codex plugin add agent-hub@agent-hub
& "$HOME\.codex\plugins\cache\agent-hub\agent-hub\0.1.0\bin\agent-hub.exe" codex
```

**Codex** on macOS and Linux

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse bin --sparse hooks
codex plugin add agent-hub@agent-hub
~/.codex/plugins/cache/agent-hub/agent-hub/0.1.0/bin/agent-hub codex
```

The third command writes seven hooks to `~/.codex/hooks.json` and **marks them as trusted for you**. Open a new session to load the hooks. In the app, open the session as **Codex** so it runs local hooks.

The plugin includes binaries for Windows (x64), macOS (Apple Silicon) and Linux (x64). [Install, update or remove](docs/install.md) | [Other systems](docs/build.md)

## Before you install

- Background calls use your account in the app where you work. They count toward usage, even on a short task.
- The plugin reads session records and can read excerpts of files you name. It masks recognizable keys and passwords, but can miss secrets. It stores session state in `~/.agent-hub` and the project tree in the project's `.agent-hub/` folder.
- The plugin sets the compaction threshold to about 400,000 tokens once in each app. In Codex it can also raise the context window. Long requests can use more of your plan. [Settings and storage](docs/install.md#what-it-does-on-your-computer)

Ask a session to run `agent-hub off` to switch it off on this computer.

[How it works](docs/how-it-works.md) | [Changing agent-hub](AGENTS.md) | [MIT](LICENSE)
