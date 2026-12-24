# agent-hub on Codex

## Install

```
codex plugin marketplace add wpydcr/agent-hub --sparse .agents --sparse .codex-plugin --sparse agents --sparse bin --sparse hooks --sparse rules --sparse skills
```

Keep the `--sparse` options. Without them Codex downloads every past release too, and its 30-second limit can run out first.

Then install agent-hub from Plugins in Codex, or from the command line: `codex plugin add agent-hub@agent-hub`.

During setup, `agent-hub:setup` runs `codex plugin add ponytail@agent-hub` if the plugin is missing. It leaves disabled plugins alone. You can use the skill in a new thread. If you want Ponytail's automatic activation, review its hooks separately in `/hooks`.

The Codex hooks are not registered by the plugin. They go into your user hooks file, `~/.codex/hooks.json` (under `CODEX_HOME` if you set it), as fixed commands that run the program inside the installed plugin. Codex ties the trust of plugin hooks to the plugin's whole content, so every plugin update would invalidate it and silently stop the hooks. User hooks are trusted by their definition only: updates replace the program, the commands stay the same, and the trust holds.

Set up the hooks once after installing:

1. In a Codex session, run the `agent-hub:setup` skill (or ask the agent to). On Codex it first runs `agent-hub codex-hooks`. The agent runs it; you don't need to. The command adds the agent-hub hooks to `~/.codex/hooks.json` and keeps any hooks you already have there. Then it trusts the six agent-hub hooks for you: it starts a separate `codex app-server`, the same interface that Codex's `/hooks` screen uses, and marks only those six as trusted. It doesn't change the trust of your other hooks. This step confirms Codex's hook trust on your behalf. If you don't want that, you can revoke the trust in `/hooks` (run `codex` in a terminal and type `/hooks`). Trust applies machine-wide, so the hooks also run in desktop chats without a project. It happens once per machine; plugin updates don't need it again. The command needs `codex` on your `PATH`. If it isn't there, the command says so, and you trust the hooks once yourself in `/hooks` (if PowerShell blocks scripts, run `codex.cmd`).
2. If the Codex desktop app was running, quit it completely and reopen it. Threads that were already open don't pick up new hooks.
