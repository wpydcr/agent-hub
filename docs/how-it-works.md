# How it works

Claude Code and Codex call agent-hub at specific points in a session. A separate model call, the outsider, reads a selection from the session record. The hook decides what to pass back to the app.

## Where the goal comes from

The [first check](../prompts/start.md) asks what result you want and what would show that you got it. The plugin checks the quote against the original message in this session. A greeting or a status question alone leaves the goal open. A goal you set in the app can count when the record identifies you as the author. The plugin keeps its own goal for the session. It never creates a native `/goal`.

A helper's report, the session's own reply and a message from another session each have a different source. A session can receive an assignment from another session without treating that assignment as your words. The distinction depends on how the app records the message.

[Later messages](../prompts/arrived.md) can add conditions, examples or corrections to the same job. To flag a different job, the outsider must quote a new request from you or, for a delegated task, from the session that assigned it. Once the plugin verifies that source, it blocks further changes in the old session and asks you to open a new one. The check runs in the background, so an action may have started before the decision arrives.

## While the session works

- A tool call can carry a short reminder. The plugin leaves permission decisions to the app.
- After about ten minutes of work, [one check](../prompts/course.md) compares current work with the goal. It can flag a detour or suggest handing a large independent piece to someone else.
- Helpers can receive recent user messages and the goal. A session that resumes after its context was shortened can receive the goal again.

## When the session stops

The [stop check](../prompts/stop.md) compares the current reply and recent recorded actions with the session goal and your messages. If the first check is still running, the stop needs a decision of its own. An earlier reminder cannot send the session back.

If the result is ready, the session stops. If the check identifies a missing condition and a next step, the hook can ask the session to continue. The next reply gets its own decision. The plugin limits repeated attempts.

| App | How the decision reaches the session |
|---|---|
| Codex | The `Stop` hook waits up to 52 seconds. It can block the stop while the turn is open. Once the turn ends, a late decision cannot wake it. |
| Claude Code desktop | The app can show the reply while the check runs. The asynchronous `Stop` hook can wake the session to finish the work. |

When the app reports a manual interruption, agent-hub leaves the session stopped. The `Interrupt` hook requires Claude Code 2.1.335 or later.

The outsider can miss a problem or mistake a complete reply for an incomplete one. Its evidence is limited to the material it receives. If a check fails or runs out of time, an incomplete result can still reach you.

## What carries over between sessions

The [project tree](../prompts/grow.md) records parts of the result, progress, previous attempts and notes. A new session can read an overview. Open the tree with `agent-hub open` to inspect it or leave a note.

The tree lives in the project's `.agent-hub/` folder. The plugin keeps session state and selected user statements under `~/.agent-hub`. [Settings and storage](install.md#what-it-does-on-your-computer)
