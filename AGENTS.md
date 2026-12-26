# Working on agent-hub

For the people and agents who change this repository. No session gets to read this file through the plugin.

agent-hub is for everybody who uses Claude Code or Codex, whatever the work is: a report, a film, a move to another city, a program. It rests on one cause: a session goes by what is nearest to it, the last message, the last error, what it has just made, and not by what the user wants to end up with. So somebody else looks from the end back, at moments a session cannot get around. There are four parts:

- **The record** (`record.go`, `codex_record.go`, `material.go`, `veil.go`): who said what, what was done, what came of it. Copied by a program, never retold.
- **The outsider** (`think.go`, `brief.go`, `prompts/`): one call to a model that has not followed the session. It says what the user wants, what of it is there and what they set. The way there is the session's own, until it has stopped.
- **The gate** (`gate.go`): the next action, a question to the user, the stop. It does not think.
- **The tree** (`tree.go`, `grow.go`, `past.go`, `page.go`): the parts of the result, where each stands, what was tried, notes between sessions, and what the user has said about the project before.

Whatever differs between the two hosts is in `claude.go` and `codex*.go`. Nothing else knows which one it runs in.

Before you change something:

1. Say which of the four parts it belongs to and what the user gets from it. If you cannot, leave it out.
2. A session went wrong again? Change what the outsider sees or how it is asked. No new gate, no rule for one incident, nothing set off by words, names or counts.
3. Text alone does not hold a session. What matters is held by a hook.
4. What sessions read only gets shorter.
5. Prompts, messages, page and comments are in English. The one line shown to the user is in their language. Quotes stay as they were said.
6. This repository is public. Samples in code, tests, documents and commit messages are made up: no words of real users, no session ids, dates or paths from anybody's work.
7. A protection has a test that fails when you take the protection out. Use samples from more than one line of work, with cases that must pass and cases that must not.

Checks before you hand it on: `go vet .` for the three systems, `go test ./...`, then build the three programs as in [docs/build.md](docs/build.md).
