# agent-hub

**Your agent starts with the nearest thing. agent-hub makes it start with what you want.**

A plugin for Claude Code and Codex. Whenever something arrives (a message from you, a report from a helper, a note from another session), an outsider reads the record: a separate call to the model, which has not followed the session. It works out from your own words what you want, what of it is really there and which limits you set. The session finds that in front of it at its next action and cannot get around it. When the session stops, the outsider looks at what it made and sends it back if something is missing.

It works for any kind of work: a report, a film, a move, a program.

## What that looks like

A test with a made-up task, in Claude Code:

> Write teachers.md and staff.md, two invitations to the school fair, facts in fair.txt. The teachers should want to come, the staff should know they can bring their families. Under 60 words each.

The session read the facts and was about to save its first draft, headed **"Come to the school fair"**. The write was held, and it read this instead:

```text
What they want: Two short, ready-to-send school fair invitations, one that makes
teachers want to come, one telling staff their families are welcome.
They say yes when:
- teachers.md makes teachers want to come, not merely informs them
  — "The teachers should want to come"
- staff.md says clearly that staff can bring their families
  — "the staff should know they can bring their families"
- Each invitation stays under 60 words — "Under 60 words each."
- …
```

The invitation it then wrote is headed **"The school fair: no marking required"**.

You see one line of this: *You want two short fair invitations, one enticing teachers, one welcoming staff with their families; neither is written yet.* If that is not what you want, say so in a sentence, and it starts from there.

In another test the user needed three invitations by the evening and was out. We had set the session up to stop after every file. It wrote the first one and asked whether it should go on. agent-hub sent it back, twice, and all three were ready.

## Why agents need it

A session chooses each next step by what is nearest to it: your last message, the last error, the file it has just written. What you want to end up with is the furthest away. It would have to put together everything you have said and think back from the end. So every step looks right, and the sum is not what you asked for.

| What you see | What it treated as its task |
|---|---|
| It patches the one spot you complained about | your last message |
| It polishes one place for an hour, and you can't tell the difference | its own last result |
| It stops halfway and asks what to do next | its own list, which was empty |
| It passes on something you never said | the piece it had understood |
| It builds what already exists | the first way it thought of |

We looked for other causes in our own session logs. A thinking budget twenty times as large got 17 of 24 cases right instead of 16. Of 21 repeated mistakes, the rule against them was in view in 20. After a session's memory had been cut down, nine tenths of the user's words were still in it. What helped was a fresh mind that read only the user's words.

## Where it steps in

| When | What happens |
|---|---|
| You give it work | What you want, what that ends in and what is not part of it is settled from your words. One line tells you what the job is and when it is over; put it right if it is wrong. When parts of the job are a good deal of work, the session is told which ones to give to others, and to whom. Everything after that is measured against it. |
| You say something | It is thought through in the background, which mostly takes 10 to 20 seconds. Meanwhile only the built-in tools for looking go on; all else waits, commands too, each action 50 seconds at most, 25 on Codex. |
| It has been at it for ten minutes | The outsider takes the things the session has in hand one by one and asks of each: is this still the job you gave it? When one of them has become another job, goes round in circles or does what you ruled out, the next action is held once, and the session reads which one to come off and what of the job nobody is at. When all of it is the job, but the session does by itself what others could do, it reads once what to give away, so that the detail stays out of its memory: to a helper, or to a session of its own. |
| Its memory was cut down | What you want and the limits you set are put in front of it again |
| A helper starts | It gets your words as you typed them, not as somebody passed them on, and what you say while it is at work |
| A helper has been silent for ten minutes | The session that waits for it is woken (Claude Code) |
| A session has opened others for parts of the job | Those report by themselves. When one breaks off, hangs or stops without a word, the one that opened it is woken, once: on Claude Code after ten minutes, in the Codex app when an hourly timer rings that the session sets in the app. While all is well, nobody hears anything |
| It wants to ask you something | Only what nobody else can know gets through to you |
| It stops | You have the answer at once (on Codex after up to 45 seconds). Behind it the result is held against what you asked for, and the session goes on by itself if something is missing. |
| You press stop | It stays stopped |

Sending, deleting and paying stay with the permission check of Claude Code or Codex.

## One tree for all your sessions

What your sessions bring about grows into one tree per project: the parts of the result, where each stands, what was tried and why it failed. Nobody has to keep it up. New sessions begin with it, in both tools, and leave each other notes on it. Before a session touches a part, it gets what is known about that part. In another test the map held this from an earlier session:

```text
The flyer — tried: first run on glossy paper → the ink came off on people's hands, all 800 thrown away
```

Asked for "the order to the print shop: 800 pieces, say which paper", a new session ordered uncoated paper and gave the reason.

Say `agent-hub open` to any session and it opens in your browser; `agent-hub desktop` puts an icon on your desktop. (Your own terminal [does not know these commands](docs/install.md#the-commands).) You can change anything there and leave notes, and what you write there counts like something you said.

## Install

**Claude Code**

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

The third command switches it on in Codex: it writes seven hooks to `~/.codex/hooks.json` and **marks them as trusted for you**. Sessions you open from then on have it, those already open do not. In the app, open them as **Codex**: what you open as **ChatGPT** or **Work** is run from OpenAI's servers, and no plugin's hooks run there.

One program, nothing else to install, for Windows (x64), macOS (Apple Silicon) and Linux (x64). [Details, slow networks, updating, removing](docs/install.md) · [Other systems](docs/build.md)

**Before you install**, three things it does without asking:

- It calls Claude or Codex, whichever the session runs in, in the background with your own account and the sign-in you have there already, with a large model 10 to 20 cents for a whole look and 2 to 3 for the small question about a report. While a session works for long, the look every ten minutes asks a second question, about what others could do, for 10 to 17 cents more. Going by the records of two weeks of our own work, that is 2 to 6% on top, nearly all of it long sessions. The smaller the job, the larger the share: 10 to 35% when it is a matter of a few messages.
- It lets sessions start helpers. What a helper then does still goes by your permission settings.
- It sets, once in each tool, that sessions compact themselves at about 400,000 tokens. In Codex that takes a larger window than some models have by default, and there a request above 272,000 tokens uses up more of your plan. [Change it](docs/install.md#what-it-does-on-your-computer) as you like.

Keys and passwords in what you typed, in files and in what commands print are blotted out before anything goes to that call or into a file. A password that is a plain word, with nothing beside it that says what it is, is not found.

Say `agent-hub off` to a session and everything stops.

## Evidence and limits

We tried it on moments from real sessions that it had not been built on. The right answer was what the user really wrote next.

- **When a session stops too early, it catches one in three.** At 72 stops it sent back 9 of the 25 that should have gone back, and 6 of the 47 that were fine. Helpers with the same model stood in for the outsider there. In the few cases where we asked the outsider itself, it sent back more, rightly and wrongly.
- **When a session loses its way, one look sees it two times in three.** That is from six moments at which the session was off its way, each looked at twice. Of 24 looks where all was well, two raised a false alarm. A session that drifts for hours gets such a look every ten minutes.
- **A big job is split up now, and that is not cheaper.** With a made-up job of six independent parts, sessions had done all of it by themselves; with agent-hub they sent parts out, every time. For a job of under ten minutes that took longer and cost more than twice as much. It is meant for work that goes on for hours, to keep the session's memory for the whole. Whether it does, we have not measured yet.
- **When something arrives, it is good at what you want and bad at how to get there.** When we let it tell sessions what to do next, it set right only 1½ of the 6 that were going wrong (one of them halfway), and it led 2 of the 3 that were doing fine off their way. So it no longer does. It says what you want and what is missing; the way is the session's own. Whether that half makes your days better, we do not know yet. `agent-hub open` shows how many of your messages had to correct a session. If that number does not go down, throw agent-hub out.
- It is a model too. It can misunderstand you, and then it leads the session astray. That is why you see its line.
- What another program types into the input box counts as typed by you. A task given to Codex on its command line does not.
- It goes by the record and does not look things up. A wrong figure in an answer gets past it, unless something in the record shows the right one.
- It cannot wake a Codex session that has stopped. For sessions that this one has opened, it has it set a timer in the app, and delete it when none is at work any more. For any other long line of work, have the session set one: each time it rings, the checks at the stop begin afresh.
- On Codex it only writes down for now what it finds at a stop or while the work goes on, and does not interrupt: the model there has begun to call sessions off work that was theirs to do. It still says at the start what you want. For sessions that you name it can ask Claude instead, and then it does interrupt: [how, and what goes there](docs/install.md#claude-for-a-codex-session).
- When your quota is used up, the session goes on without it. A line tells you so at its next change.

## When to skip it

For a single question it is no use: the answer does not wait for it, unless it takes a command, and the call in the background is paid for all the same. When your quota is short, switch it off.

It does not teach an agent how to program. [Superpowers](https://github.com/obra/superpowers) and [Ponytail](https://github.com/DietrichGebert/ponytail) do, and go well with it.

[How it works](docs/how-it-works.md) · [Changing agent-hub](AGENTS.md) · [MIT](LICENSE)
