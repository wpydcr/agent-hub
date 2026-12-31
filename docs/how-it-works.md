# How it works

A hook runs when Claude Code or Codex reports an event. It can hand the session a text at its next action, or ask it to go on when it stops. Your app controls tool access.

## Who gives work?

You do, and for a child session the session that launched it does. The program reads that from the app's own record and keeps the two apart. What the launching session writes later counts too. In Claude the desktop app keeps a list of which session writes under which name; where that is missing, only its first message counts. A timer, a letter from another session, the report of a helper and everything agent-hub says itself are not work.

## When does somebody look?

One rule: **when there is something new since the last look, and only while somebody has given it work.** New is a word of yours, a letter, the report of a helper, and what the session did itself. A timer, the words of the app and what agent-hub told it are not new, so the plugin cannot set itself off.

| Look | When |
|---|---|
| [At work](../prompts/course.md) | it has worked for 10 minutes since the last look and done something. It is made when the session goes on after that: a stop takes its place |
| [At a stop](../prompts/stop.md) | somebody spoke or wrote to it since the last such look; or it has worked for 10 minutes since; or it was sent back and used any tool since |
| [Project tree](../prompts/grow.md) | when somebody is about to read it: a session begins in the project or turns to it, `agent-hub tree`, the page. For each other session that got something done since, two at a time and once an hour at most |

Apart from that, reading files is not doing something. A session that waits for its helpers has not really stopped: there a letter alone is not enough. A look at a stop stands for the next one at work. Nobody is asked twice about the same stop. A look that gets no answer does not count; an answer that makes no sense does. A session that only talked and used no tool is not looked at. `~/.agent-hub/log.txt` has the tokens of every call.

## What does whoever looks read?

What you said in this session, what the session did and what came of it, and besides that:

- the rules in your `CLAUDE.md` or `AGENTS.md` files, whole, as the session itself was given them
- what you said about the project in other sessions; where two differ the later one holds, and what you say in this session holds above both

Both are your words: a session can be sent back by them.

## The look at work

It asks where each thing the session has in hand leads: to the result, against your words, or nowhere. What fills its time or its reports and is somebody else's job counts as nowhere. A step that only makes a fault show less, or puts right only the case you named, while nobody knows what causes it, is off its way from the first round on. So is work on a figure that the session measures in place of a fault you found in an earlier version only. It also gets what the session said to you after each of your messages, which shows when every round mends one place and spoils another. It speaks up only when something is off its way. It can also name work that somebody else could do at the same time:

- The main session keeps planning, decisions, putting it together and the last check.
- A child session gets a direction: a part that goes round after round. It gets the goal, what was tried and what came of it, and keeps the part until the goal is met. It hands work to helpers and is never told to open a session of its own.
- A subagent gets a bounded task with a result that can be checked.

The session gets the advice once, at its next action. It is dropped when you write or press stop first. Advice launches nothing and permits nothing. Whoever keeps such work is asked to tell you why, and the next look learns what was named before. A direction for a child session is named once after you have written.

## The look at a stop

The reviewer reads your messages with what the session said to you after each, what was done, what came of it, what it was sent back for since then, the last reply, and which helpers are still out with what each was given. It sees what each session and helper that this one sent out has handed back, how its last turn ended, and whether this one has written to it since. A card that you have not clicked counts as nobody at work. Of what it has said, the first reply after your message always stays, as that is the one that answers you, with the latest ones; where some are left out, the material says how many. It is not asked whether the session may stop. It lists what is still open in the work that you last asked for and shows each gap in two passages: your words that ask for it, and the place in the record that shows it is not there. For each it says who has to move now: the session, you, somebody who is at it, or nobody. A fault that you complained of is still open in a newer version if the session meets it there too, or could try it and has not. A figure that the session measures in place of the fault does not keep it open. The program looks both passages up, and sends the session back only for what the session itself can do now. A step that others would see, that costs money or that cannot be undone is never an order: the session is told to ask you.

In a session that you opened, it also goes through what the last reply asks of you, and says of each thing whose it is: yours, the session's own because you have settled it already or it can find it out, or another session's. The program looks up that the reply asks for it and that you have said so. For what is not yours the session is sent back. It reads what it asked, your words, and that your words and its permissions decide whether it still has to ask. No step is named, so nothing that publishes or pays is ordered. What belongs to another session it is told to leave alone. A session that another one launched is not asked about this: its reply goes to that one, which says itself what it may be asked for.

The reviewer also says of each gap whether one more step may close it, or whether it goes round after round because nobody knows yet what causes it or which way works. For the first kind the session reads the next step. For the second it reads none, because it would do that step itself: it is to give the whole direction to a child session, or back to the one that has been at it, and to check what comes back. This is only for a main session in an app that can open sessions. If it may not open one without you, it is to offer it to you. If you want the work done in this session, it stays there.

It is sent back again only when another round can bring the result nearer. Of a stop that nobody looked at, the log says why.

A session that was launched may stop although something is missing, because what could be tried was tried, or because it waits for a word. What to do then is for the session that gave the work. If that one only passes the report on, nobody would be at it any more. That is why a report counts.

It keeps quiet when you have stopped the session, when you or the session has moved on, and when anything goes wrong. Quiet does not mean that all is there.

| App | Stop behavior |
|---|---|
| Codex | The check has three minutes; it usually takes 25 seconds. Codex does not wake a session when its helpers are done, so a session that stops before that is told once to wait for them. No model is asked for that. If it stops again all the same, that counts as a stop while helpers are out. Without a network the check fails and you read why; the next stop is checked again. Codex runs no hook when an error ends a turn, so nobody looks then. |
| Claude Code | The check runs in the background, for three minutes at most. You may see the reply before the session goes on. Without an answer it asks again after 5 minutes, then after twice as long each time, up to an hour, until there is one or the session goes on; after 12 hours it gives up. A turn that an error of the API has ended is checked the same way. What the app wrote about the error does not count as a reply. |

## What does the session read?

At the start of a project with a map, an overview of at most 800 characters, and again only after its memory was cut down. At its first action, how to go about the work: five sentences, or one if another session has launched it, which says how its result gets there: in the last reply, or in the Codex app, where nobody is given that, by one message. After that nothing, unless there is something to say, and never more than 2,000 characters at once.

A helper gets your latest words in the session that sent it, and later what you have added since.

## What carries over?

The project tree can record the parts of the result, evidence locations, failed attempts, decisions and notes. A session looks up a part with `agent-hub tree <id>`. The looks get a small selection of relevant parts. What it says is background: it gives nobody work. A session that begins while the tree is being written gets the overview at its first action after that. `agent-hub tree` waits for it, 90 seconds at most. Whose work is still not on it stands below it, also when an update has failed.

Codex uses `codex exec` for model calls. Claude Code uses the session connection when available and can fall back to the Claude CLI, which may need a separate login. The first update of the tree can read the project README, recent commit titles, folder names and older `.agent/` notes.

By default, `~/.agent-hub/` holds session state, saved user statements, review records and `log.txt`. The project tree lives in `.agent-hub/tree/` inside the project. [Settings and storage](install.md#what-it-does-on-your-computer)
