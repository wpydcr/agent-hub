# Install, update, remove

## Claude Code

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

Sessions you start from then on use it.

## Codex

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse bin --sparse hooks
codex plugin add agent-hub@agent-hub
```

Keep the `--sparse` options. Without them Codex downloads every past release too, which can take longer than the 30 seconds it allows.

Then run this once, in PowerShell on Windows:

```
& "$HOME\.codex\plugins\cache\agent-hub\agent-hub\0.1.0\bin\agent-hub.exe" codex
```

or on macOS and Linux:

```
~/.codex/plugins/cache/agent-hub/agent-hub/0.1.0/bin/agent-hub codex
```

Codex runs a hook only after it has been trusted. For the hooks inside a plugin, every update of the plugin ends that trust, and they stop without a word. That is why this command writes seven hooks into your own hooks file, `~/.codex/hooks.json`, and **marks those seven as trusted for you**. Your other hooks stay as they are. You can take the trust back in `/hooks`.

If you use the desktop app, quit it completely and open it again. Threads that were already open do not pick up new hooks.

## Is it running?

When you give a session something to do, one line from agent-hub tells you how it understood you. If that line never comes, it is not running. `~/.agent-hub/log.txt` shows what it did, how long each call in the background took and what went wrong.

## What it does on your computer

- It calls Claude or Codex in the background, with the account and the model your session uses. Nothing goes anywhere else.
- It lets a session start helpers without asking you. What a helper then wants to do still goes by your permission settings.
- Once in each tool it sets the point at which sessions compact themselves to about 400,000 tokens: `autoCompactWindow` in `~/.claude/settings.json`, `model_auto_compact_token_limit` in `~/.codex/config.toml`. It tells you when it does and what was there before. Change either as you like; it never sets them again, and they stay when you remove agent-hub.
- It keeps its own state in `~/.agent-hub`, and the tree of a project in `.agent-hub/` in that project's folder. The tree stays out of git unless you add it.

## The commands

Say them to any session, and it runs them:

- `agent-hub open` shows the project in your browser, `agent-hub desktop` puts an icon for that on your desktop.
- `agent-hub off` stops all of it on this computer, `agent-hub on` starts it again.

Your own terminal does not know the name `agent-hub`. There you need the full path, such as the one in the Codex step above.

## Update

- Claude Code: `claude plugin update agent-hub@agent-hub`, or switch on automatic updates for the marketplace in `/plugin`.
- Codex: `codex plugin marketplace upgrade agent-hub`. If the update brings different hooks, your next session runs the command from the install step again and asks you to restart Codex.

Versions before 25 December 2026 kept their record in `.agent/`. This one leaves that folder alone. It reads the goal and the notes in it once, when it makes the project's first tree.

## Remove

- Claude Code: `claude plugin uninstall agent-hub@agent-hub`
- Codex: `codex plugin remove agent-hub@agent-hub`, then delete the entries named `agent-hub: …` from `~/.codex/hooks.json`.

`~/.agent-hub` and the `.agent-hub/` folders in your projects stay until you delete them.
