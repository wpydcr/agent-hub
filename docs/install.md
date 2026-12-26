# Install, update, remove

## Claude Code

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

New sessions have it, without a restart; those already open do not. In the app, **open them as “Codex”**. “ChatGPT” and “Work” run from OpenAI's servers, also when they work on your files. It cannot be installed there: the only hooks are [those that a company's administrator sets up](https://learn.chatgpt.com/docs/hooks#hooks-with-cloud-orchestration), and personal accounts have none.

**Without the third command nothing runs.** Codex runs a hook only after it has been trusted, and for the hooks inside a plugin every update ends that trust without a word. So this command writes seven hooks into your own hooks file, `~/.codex/hooks.json`, and **marks those seven as trusted for you**. Your other hooks stay as they are. You can take the trust back in `/hooks`.

## The download does not finish

Codex gives up after 30 seconds, and there are about 10 MB to fetch. Git has no such limit. Fetch it yourself and install it from the folder:

```
git clone --depth 1 https://github.com/wpydcr/agent-hub
codex plugin marketplace add ./agent-hub
codex plugin add agent-hub@agent-hub
```

Then run the third command from above. Keep the folder, updates come through it.

- Codex says that the marketplace is there already? Run `codex plugin marketplace remove agent-hub`, then go on with the second line.
- For Claude Code the last two lines are `claude plugin marketplace add ./agent-hub` and `claude plugin install agent-hub@agent-hub`.

## Is it running?

When you give a session something to do, one line from agent-hub tells you how it understood you. If that line never comes, it is not running. The page that `agent-hub open` shows says at the bottom when it last heard from each tool.

- **Codex was never heard from:** the third command of the [installation](#codex) is missing, even though Codex says that the plugin is installed. Run it, then open a new session.
- **The session was open before you installed or updated it:** type `/reload-plugins` in it. Codex has no such command: open a new one.
- **A session in the Codex app:** it has to be [opened as “Codex”](#codex).
- **An Intel Mac, or Linux on ARM:** you have to [build the program](build.md#for-another-system).

`~/.agent-hub/log.txt` shows what it did, in which version, how long each call in the background took and what went wrong.

## What it does on your computer

- It calls Claude or Codex in the background, with the account and the model your session uses. You sign in nowhere else for it: in Claude Code the session itself makes the call. Only versions before 2.1.286 cannot, and there it takes the login of the command line. Nothing goes anywhere else, unless you [name a Codex session for Claude](#claude-for-a-codex-session). Keys and passwords are blotted out first, as far as something shows what they are: a word such as “password” beside them, or their own look.
- It lets a session start helpers without asking you. What a helper then wants to do still goes by your permission settings.
- Once in each tool it sets the point at which sessions compact themselves to about 400,000 tokens: `autoCompactWindow` in `~/.claude/settings.json`, `model_auto_compact_token_limit` in `~/.codex/config.toml`. Codex never waits longer than nine tenths of the window, and some models have one of 272,000. So when nobody has set `model_context_window` there and you use OpenAI's own models, it is set to 500,000; Codex cuts that down to what the model can take. With some of them a request above 272,000 tokens uses up more of your plan. It tells you when it does all this and what was there before. Change any of it as you like; it never sets them again, and they stay when you remove agent-hub.
- It keeps its own state, and what you said that holds for longer, in `~/.agent-hub`, and the tree of a project in `.agent-hub/` in that project's folder. The tree stays out of git unless you add it.

## Claude for a Codex session

Nothing of a Codex session goes to Claude unless you name that session. Write its id into `~/.agent-hub/ask-claude.txt`, one on each line: the first long number in the name of its record in `~/.codex/sessions`. It holds for that session and for all that it launches, and for those that they launch, whatever folders the app gives them. A new session that you open yourself is not among them and needs a line of its own. A line can also be a folder, with its whole path: then it holds for every session opened in it or below.

What the outsider reads about such a session then goes to Claude, on your account there: your words, what the session did, and what is known about the project and the sessions around it. An open session of Claude Code asks for it, unseen; with none open, the command line does if you have signed in there. When neither answers, Codex is asked as before. Only bringing the project's map up to date stays with Codex.

Delete the line, and from the next look on nothing goes there any more. `~/.agent-hub/log.txt` says at each look who answered, and why it was not Claude.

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

Run both, even if the first one finds nothing new: the second one completes an update that has stopped halfway. If the update brings different hooks, a line from agent-hub asks you to run the third command of the installation again and open a new session.

Installed from a folder? Run `git pull` in there instead of the first line.

Versions before 25 December 2026 kept their record in `.agent/`. This one reads the goal and the notes in it once, for the project's first tree, and leaves that folder alone. If you copied rules from them into your own `CLAUDE.md` or `AGENTS.md`, delete those rules, or sessions work by both.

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
