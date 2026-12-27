# Install, update, remove

## Claude Code

Use Claude Code 2.1.335 or later for the `Interrupt` hook. It tells agent-hub when you stop the session.

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

New sessions have it. In those already open, type `/reload-plugins`.

## Codex

On Windows, in PowerShell:

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse bin --sparse hooks
codex plugin add agent-hub@agent-hub
& "$HOME\.codex\plugins\cache\agent-hub\agent-hub\0.1.0\bin\agent-hub.exe" codex
```

On macOS and Linux:

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse bin --sparse hooks
codex plugin add agent-hub@agent-hub
~/.codex/plugins/cache/agent-hub/agent-hub/0.1.0/bin/agent-hub codex
```

Open a new session after the third command. In the app, choose **Codex** so the session runs local hooks.

The third command writes seven hooks to `~/.codex/hooks.json` and **marks them as trusted for you**. It preserves other hooks. You can review or revoke trust in `/hooks`.

## The download does not finish

If the marketplace download times out, install from a local clone.

```
git clone --depth 1 https://github.com/wpydcr/agent-hub
codex plugin marketplace add ./agent-hub
codex plugin add agent-hub@agent-hub
```

Then run the third command from above. Keep the folder, updates come through it.

- Codex says that the marketplace is there already? Run `codex plugin marketplace remove agent-hub`, then go on with the second line.
- For Claude Code the last two lines are `claude plugin marketplace add ./agent-hub` and `claude plugin install agent-hub@agent-hub`.

## Is it running?

A check can finish silently. Run `agent-hub open` in a session to see when the plugin last heard from each app. Look in `~/.agent-hub/log.txt` for the latest checks and any errors.

- In Codex, check that you ran the third [installation command](#codex). Review the hooks in `/hooks`. Open a new local Codex session.
- In Claude Code, use `/reload-plugins` or open a new session.
- On Intel Macs and Linux on ARM, [build the program](build.md#for-another-system).

## What it does on your computer

- Each app uses its own account for background model calls. Claude Code can use the Claude CLI if the session cannot make the call. These calls count toward usage. The plugin masks recognizable keys and passwords, but it can miss secrets.
- The plugin leaves tool permissions to the app, including permission to start helpers.
- Once per app, the plugin sets the compaction threshold to about 400,000 tokens. Claude Code uses `autoCompactWindow` in `~/.claude/settings.json`. Codex uses `model_auto_compact_token_limit` in `~/.codex/config.toml`. For OpenAI models, the plugin can also set `model_context_window` to 500,000 if unset. Long requests can use more of your plan. You can edit these settings. Removing the plugin leaves them in place.
- It keeps its own state, and what you said that holds for longer, in `~/.agent-hub`, and the tree of a project in `.agent-hub/` in that project's folder. The tree stays out of git unless you add it.

## The commands

Say them to any session, and it runs them:

- `agent-hub open` shows the project in your browser, `agent-hub desktop` puts an icon for that on your desktop.
- `agent-hub off` stops all of it on this computer, `agent-hub on` starts it again.
- `agent-hub` alone says which version it is and lists all commands.

Your own terminal does not know the name `agent-hub`. There you need the full path, such as the one in the third command for Codex.

## Update

Claude Code:

```
claude plugin marketplace update agent-hub
claude plugin update agent-hub@agent-hub
```

New sessions have it. In those already open, type `/reload-plugins`. Or switch on automatic updates for the marketplace in `/plugin`.

Codex:

```
codex plugin marketplace upgrade agent-hub
codex plugin add agent-hub@agent-hub
```

Run both update commands. Then run the third command from the [Codex installation](#codex) to refresh the hooks and their trust. Open a new session.

Installed from a folder? Run `git pull` in there instead of the first line.

If you used an older version with a `.agent/` folder, the plugin can read that material when building the first project tree. It leaves the old folder in place.

## Remove

Claude Code:

```
claude plugin uninstall agent-hub@agent-hub
```

Codex on Windows, in PowerShell:

```
& "$HOME\.codex\plugins\cache\agent-hub\agent-hub\0.1.0\bin\agent-hub.exe" codex off
codex plugin remove agent-hub@agent-hub
```

Codex on macOS and Linux:

```
~/.codex/plugins/cache/agent-hub/agent-hub/0.1.0/bin/agent-hub codex off
codex plugin remove agent-hub@agent-hub
```

The first line takes the seven hooks and their trust out again and leaves yours alone. Without it Codex reports a failed hook at every step. Is the plugin gone already? Install it once more, then run both. After that, open new sessions.

`~/.agent-hub` and the `.agent-hub/` folders in your projects stay until you delete them.
