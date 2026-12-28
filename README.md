# agent-hub

A session can spend an hour fixing the last error and forget what you needed. **agent-hub** helps Claude Code and Codex keep the result in view. It suggests how to divide the work and checks for missing pieces when the session stops.

Suppose you ask for a short film and a printable guide for a museum exhibit. The session keeps adjusting the soundtrack. The guide is still missing.

- The **main session** plans the work, makes decisions and checks that you get both items.
- A **child session** can handle the film, keeping editing decisions and export errors in its own history.
- A **subagent** can check the guide's opening hours against the museum schedule while the film is in progress.

The plugin suggests assignments. The working session chooses and calls the tools your app allows. If delegation is unavailable, work can continue here.

## When the request changes

Keep corrections such as “Add subtitles” in the same chat. For a separate goal, open a new chat in this project and paste just the new request. The new session can use project notes without carrying the whole editing discussion into the next job.

agent-hub can suggest a first message for the new chat. **Work on the original goal can continue even if the app cannot open a chat.** The suggestion never blocks a tool.

## When the session stops

A separate model call compares the reply and recorded results with your instructions. If the guide is missing, the hook can ask the session to finish it within the permissions you already gave. A later question can also reveal missing work. For example, if the answer admits the promised print check was skipped, the reviewer can ask the session to perform that check. Rewording the reply alone does not trigger another review. A session can stop with work still missing.

[How the checks work](docs/how-it-works.md) explains when they run, what they see and when they stay silent.

## Before you install

- Checks and project updates use your app's model access and count toward usage. They can include conversation excerpts, tool output and files you name. Secret masking can miss sensitive text.
- The plugin stores session state, review inputs and answers under `~/.agent-hub`. Sessions in both apps can share a project tree in the project's `.agent-hub/` folder.
- The plugin sets the compaction threshold to 400,000 tokens once per app. It may also increase the Codex context window. [Settings and storage](docs/install.md#what-it-does-on-your-computer)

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

## Inspect or pause

Ask the session to run `agent-hub open` to inspect the project tree or leave a note. Run `agent-hub desktop` to add a desktop icon. Use `agent-hub off` to pause the plugin on this computer and `agent-hub on` to resume. In a terminal, use the [full path](docs/install.md#the-commands).

[Changing agent-hub](AGENTS.md) | [MIT](LICENSE)
