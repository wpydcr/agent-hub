# How it works

A hook runs when Claude Code or Codex reports an event. It can pass advice to the session or ask it to continue at a stop. Your app controls tool access.

## What belongs to this session?

The [first check](../prompts/start.md) runs in the background. It asks a model to quote the assignment and describe what would show delivery. The program checks the quote against this session's record. The model can still misunderstand the request.

A goal you set in the app can count if the record identifies you as its author. A child session can take an assignment from the session that launched it. The record keeps those sources distinct. agent-hub never sets a native `/goal`.

[Later messages](../prompts/arrived.md) can correct the work without replacing the original goal. A question about progress can end with an answer. A separate job calls for a fresh chat.

The hook can offer the latest request and relevant project node IDs as a first message. It may suggest a tool for opening a chat. The session should check permission and availability, try once and verify that the chat opened. If it cannot, paste the request into a fresh chat. Authorized work on the original goal can continue here.

## Who does the work?

The first reminder asks the session to state the result and how to check it. It recommends parallel work with only the context each worker needs.

- Keep decisions, integration, quick steps and final checks in the main session.
- Give a child session a complex part that needs its own history. Keep dependent steps together.
- Give a subagent a bounded task with a clear result. Where the app permits, subagents can take smaller pieces if a child session is unavailable.

After about ten minutes of active work, a tool event can trigger a [progress check](../prompts/course.md). It asks whether repeated fixes address the real obstacle and what work still needs an owner. The reviewer can see recorded launches, failures and reports. A suggestion alone launches nothing.

## When can the hook ask for more work?

At the [stop check](../prompts/stop.md), a separate model call reads the current reply, instructions and selected evidence. To request more work, the reviewer must quote an assignment, identify a missing result and propose a step the session can take now. Until a new instruction arrives, the program suppresses repeat requests tied to the same assignment or the same description of a gap. Advice gives no new permission.

New input, a helper report or a recorded tool result can justify a fresh review. A timer, a plan or another reply alone cannot. If the only change is a reply supplying the missing text, the hook lets it through without checking it again. Silence gives no assurance that the text is correct or that a promised file exists.

A pause, a need for outside input or an inconclusive review can also end the turn. An interruption reported by the app or a newer turn invalidates a pending verdict. A failed or late check can miss unfinished work.

| App | Stop behavior |
|---|---|
| Codex | The plugin budgets 52 seconds for pending analysis and review together. It can ask for more work while the turn is open. It cannot reopen a closed turn. |
| Claude Code | The stop hook runs in the background. You may see the reply before the app wakes the session. Each review call has a 60-second limit. |

## What carries over?

The [project tree](../prompts/grow.md) can record the intended result, checks, evidence locations, failed attempts, decisions and notes. A new session can see an overview. Reviews draw on a small selection of relevant parts, their parents and direct prerequisites. Indirect dependencies can fall outside that selection. Follow the `needs` links with `agent-hub tree <id>`. Project history provides context and grants no authority.

Codex uses `codex exec` for model calls. Claude Code uses the session connection when available and can fall back to the Claude CLI, which may need a separate login. The first tree update can read the project README, recent commit titles, folder names and older `.agent/` notes.

By default, `~/.agent-hub/` holds session state, saved user statements, review records and `log.txt`. The project tree lives in `.agent-hub/tree/` inside the project. [Settings and storage](install.md#what-it-does-on-your-computer)
