# Install, update, uninstall

The checker uses [Ponytail](https://github.com/DietrichGebert/ponytail) to look for simpler solutions before work starts. Both hosts install the full plugin from its author's repository. It includes Node.js hooks that can activate Ponytail in every session and a Claude Code task board. You can also invoke the skill directly with `/ponytail:ponytail` in Claude Code or `$ponytail:ponytail` in Codex.

## Claude Code

```
claude plugin marketplace add wpydcr/agent-hub
claude plugin install agent-hub@agent-hub
```

Start a new session to use it. During setup, `agent-hub:setup` runs `claude plugin install ponytail@agent-hub` if no marketplace has installed Ponytail yet. It leaves disabled plugins alone. agent-hub works without Ponytail. You can run `agent-hub` directly inside a session.

## Codex

See [codex.md](codex.md).

## First run

Run `agent-hub:setup` to audit the global rules of the tool you're using. It compares them with agent-hub's presets, finds what's missing, conflicting or duplicated, and writes rules as you decide. When you later install agent-hub in the second tool, audit that one too. `agent-hub setup-state` shows the audit status. If your rules or agent-hub's presets change after an audit, new sessions tell you in one line and don't audit until you ask.

## Everyday use

- If a session isn't running in the project directory, say which project you mean. The agent runs `agent-hub use` to link the session to it.
- `agent-hub web` opens the tree in your browser. You can edit the goal, rules and lessons there. `agent-hub web --shortcut` puts a shortcut on your desktop.
- For the full command list, run `agent-hub` with no arguments.

## Auto-compact

agent-hub makes sessions compact automatically at about 400,000 tokens. The first session you start in a tool writes that tool's setting once, and tells you the file, the value and what was there before.

- **Claude Code**, `~/.claude/settings.json` (under `CLAUDE_CONFIG_DIR` if you set it): `autoCompactWindow` becomes 400000, and so does every `modelSettings.<model>.autoCompactWindow`, because those win over the top-level value. Claude Code leaves room for the summary, so it compacts a little earlier than the number says.
- **Codex**, `~/.codex/config.toml` (under `CODEX_HOME` if you set it): `model_auto_compact_token_limit` becomes 400000. Codex compacts at that number or at 90% of the context window, whichever is smaller. With a 272,000 window that is still about 245,000, so unless your config already sets a large enough `model_context_window`, agent-hub sets that to 500000 too. **Models with a smaller default window then carry more per request, which uses up your quota faster.** The value applies to every model, so agent-hub writes it only if your current model is in Codex's own model list, every model in that list can take it, and you don't use a custom provider. Otherwise the session tells you that Codex will compact earlier. This needs `codex` on your `PATH`. Quit the Codex desktop app completely and reopen it, or sessions that were already open keep the old values.

To use another number, change the value or delete it. agent-hub doesn't touch it again. To go above 450,000 in Codex, raise `model_context_window` too.

The environment variable `CLAUDE_CODE_AUTO_COMPACT_WINDOW` wins over the Claude Code setting. agent-hub doesn't change it.

## Update

Each host manages Ponytail separately. Updates can lag upstream commits.

- In Claude Code, [enable auto-update](https://code.claude.com/docs/en/plugins/install#keep-plugins-updated) for the agent-hub marketplace in `/plugin`. To update manually, run `claude plugin update agent-hub@agent-hub` and `claude plugin update ponytail@agent-hub`. If you installed Ponytail from another marketplace, use its original plugin ID. Run `/reload-plugins` or start a new session. Claude Code can reuse cached files until the author changes the plugin version.
- In Codex, run `codex plugin marketplace upgrade agent-hub`. If it times out, run `codex plugin marketplace remove agent-hub`, then [install again](codex.md#install). If you're upgrading from a release without Ponytail or only Ponytail changed, run `codex plugin add ponytail@agent-hub`, then open a new thread. If you installed Ponytail from another marketplace, use its original plugin ID.

The agent-hub hook commands in `~/.codex/hooks.json` stay trusted across updates and reinstalls. Codex may ask you to trust Ponytail's own hooks again.

Upgrading from an earlier version whose plugin registered the hooks itself: after the update the old plugin hooks are gone, so set up the hooks once as described under Install (the agent runs `agent-hub codex-hooks`, which writes and trusts the hooks, then you restart the desktop app). Later updates need nothing.

To confirm that the hooks are running, open a Codex session and have the agent run any agent-hub command, for example `agent-hub tree`. Each hook run records its time and result in `~/.agent-hub/sessions/<session>.hook.<event>.json`. If the session has no hook record, or Codex's own session log shows commands or a new user turn after the last hook run, the command output starts with a line saying the agent-hub hooks are not running and what to do: the agent runs `agent-hub codex-hooks`, which writes and trusts the hooks, and you restart the desktop app. No such line means the hooks are running.

## Uninstall

- In Claude Code, run `claude plugin uninstall agent-hub@agent-hub`. If you also want to remove Ponytail, uninstall `ponytail@agent-hub` before running `claude plugin marketplace remove agent-hub`.
- In Codex, uninstall agent-hub from Plugins or run `codex plugin remove agent-hub@agent-hub`. Delete the agent-hub entries (status message `agent-hub: <event>`) from `~/.codex/hooks.json` so they stop calling the removed program. To remove the copy of Ponytail installed by setup, run `codex plugin remove ponytail@agent-hub`.
- The [auto-compact](#auto-compact) values stay in `settings.json` and `config.toml`. Delete them there to go back to the defaults.
- The `.agent/` directory in each project is the project record itself. Uninstalling doesn't delete it; remove it by hand if you want it gone. `~/.agent-hub` holds the project list, session state and rule audit status, and you can delete it once you no longer need it.
