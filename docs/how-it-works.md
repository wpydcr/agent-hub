# How it works

One program, the same for Claude Code and Codex. The host calls it at certain moments (hooks); it answers in milliseconds, unless an action has to wait, and leaves the thinking to a process of its own in the background.

## The record

Whatever the session said about itself is left out of the evidence. A program reads the raw record that the host keeps and copies from it: what you typed, word for word; what the session did and the raw result, whether it wrote a file, ran a command, sent a mail or filled in a page; what helpers handed back; what other sessions sent. Who said something is taken from the fields of the record, never guessed from the text. What another session or the app itself puts into the input box is not taken for yours. A quote that cannot be found in the record is thrown away, and so is every limit that rests on it. In a session that another one launched, a limit can also come from the message it was launched with; then it says so.

A file you name in your words is read along with them, its beginning at least. Keys and passwords are blotted out in all of it, before it is sent and before anything is written down. A short file is left out when you name it as the place of a key.

## The outsider

One call to the model your session uses, with that material and [one question](../prompts/think.md): what do they want to end up with, going by everything they have said? What of it is there, seen by somebody and not just claimed? What did they set?

It has no tools, no memory and no history with the session. That is the point.

- **The goal comes first and stays.** From your words it settles what you gave the session to do, what that ends in and which jobs right beside it are not part of it. When it is more than a question or a few steps, one line tells you what the job is and when it is over, and the session goes on; one word of yours puts it right. The session itself begins with how it means to do it and where, and what of that is a guess; nothing holds it to that. From then on every look is measured against it. Only words of yours can change it: not a complaint about one piece, not a letter from another session, not what the session is busy with by now.
- **When something arrives**, it says what you want, what is still missing, which limits you set, and what is there to be read or found that the session has not looked at yet. How to get there is up to the session, which knows the work, with one exception: when the work begins and has two or more long parts that do not wait for each other, it names them and says who gets each. A helper gets what is over when it hands back, a session of its own a long line of work or a kind that will come up again. For a question, a small thing or one step after the other it says nothing about that. A report from a helper or a letter from another session gets a small question first: does it change anything? Mostly it does not, and that is all it costs.
- **When a session has been at it for ten minutes**, it gets [a shorter question](../prompts/course.md): with the goal in front of it, what is the session at by now? It writes down each thing the session has in hand and says of each by itself what you would miss without it, whether words of yours forbid it, and whether it is still that job. One verdict on everything would let the piece that is right cover up for the others. It sees all your words and the limits you set, but not its own list of what is missing: going down a list is how a session loses its way. When it is all part of the job, [a second question](../prompts/others.md) follows: what does the session do by itself although somebody else could do it meanwhile? It names those pieces: a session that does everything alone fills its memory with detail until it loses the whole. When it has nothing better to say than "go on", nobody hears of it.
- **When a session has stopped**, it also gets the beginning of the files the session wrote, and says what is left to do. Or it says nothing. It is told how often the session was sent back already. In Codex, where nobody hears of it by itself, it is also told whether the session that launched this one was ever written to, and when a timer last rang.
- **When a session looks after others that it has launched**, the outsider also sees how each of them is doing: at work, stopped and what is still missing there, ended with an error, or silent for how long. "Nothing is missing" holds only until one of them stops or goes silent.

What you asked for and did not get stays on a list, and so do the limits you set, also after you turned to something else. The program keeps that list. An entry goes only when the outsider names it as there, taken back or lifted. The session reads the limits, the five things that matter most for the work at hand and the five oldest from before; the outsider sees the whole list each time. What the session has read it does not get in full again until its memory is cut down: of a limit the rule stays, of what is owed the number, and when it stops or asks the names.

What a session refuses for reasons of safety, or because a permission was denied, stays with you: the outsider may not send it round that. When the host has said how you get asked for a yes, the session is sent back to do just that. When a session says that a rule keeps it from going on, the outsider leaves it too: it does not see your rule files.

## Where a session cannot get past

| Moment | What the hook does |
|---|---|
| You have spoken, or the session has just been given its work, and it acts | Everything but the host's own tools for looking waits until it has been thought through, commands and connectors too: each action at most 50 seconds on Claude Code, 25 on Codex. When you have spoken, or the session that gave it the work has, the action is refused once and the session is shown what you want. Nothing waits for what comes of any other letter or report; it is put beside a later action, which goes through, unless something has to stop. Whatever it had started in the same go is refused too, so that it reads first. If nothing has to change, or the time is up, the action goes through. So does a command when you only asked something. |
| Ten minutes of work without a look at what it does | The outsider looks again while the session goes on. Short turns add up, and nothing that comes in puts this off. When one of the things it has in hand has become another job than the one you gave, mends one spot after another or does what you ruled out, the next action is refused once: the session reads what the job is, which of them to go on with and which to come off, with your own words against it. When all of it is the job and some of it could go out to others, it is refused once with those pieces instead, unless the session is just giving work to somebody. You get one line. |
| The session's memory was cut down, or it is opened again | What you want, what is owed and the limits you set are put in front of it again. |
| A helper starts | It gets your last messages, word for word, what you want and the limits you set. So do helpers of its own. What you say while it is at work reaches it at its next command or change. |
| A helper the session waits for writes nothing for ten minutes | Claude Code only: the session is woken and told. |
| Sessions that it opened are at work, and it stops | Claude Code: the app tells it when none of them is at work any more. For one that stops earlier or writes nothing for ten minutes, the session is woken, once. Codex: it is sent back once to set an hourly timer in the app, unless it has one. When that rings and all is well, the session says one word, no model is asked anything besides, and you hear nothing. When one has died, hangs or has stopped without writing to it, it is told, once; when none is at work any more, it is told to delete the timer. One that you talk to yourself or have stopped is left out. |
| A session that another one opened stops | Codex only: the other one sees nothing of the reply, so this one is sent back once to write to it, unless it has done so since that one last wrote. Claude Code does that by itself. |
| The session stops while helpers are out | Codex only: nothing there wakes it when they are done, so it is sent back once to wait for them. One that has been out for more than 45 minutes does not count. |
| The session wants to ask you something | The outsider sees the question first. What can be settled without you goes back to the session, and you get a line with the question. After five of them in a row the next one goes through. |
| The session stops | Claude Code: you have the answer at once, the check runs behind it and wakes the session if something is missing. Codex: the turn stays open for up to 45 seconds. Each new reply is looked at. When the session has done nothing since it was sent back, and nothing new has reached it, it stays stopped and you get one line about what is missing. After five times in a row it stays stopped as well, until you, a timer or the session that launched it gives it something to do. A server or command still running in the background does not put the check off; the outsider is told about it. When you only asked something and it ran nothing to answer, nobody has to look, unless work from before is still owed to you. |
| You press stop | It stays stopped. |

Between two looks no single action is judged: a broken limit can go unnoticed for ten minutes. What cannot be taken back, such as sending or paying, is for the host's own permission check; agent-hub does not guard it.

When a call takes more than a minute, a second one starts and the first good answer counts. When none comes, or your quota is used up, the session goes on without it, and a line tells you so at its next command or change. On Claude Code a check at a stop that failed is tried again, after a minute at first and then less and less often.

## The tree

After a session has stopped, and once an hour while it goes on, the outsider brings the project's tree up to date: the parts of the result, where each stands, what was tried and why it failed. Only what the record shows counts as a result. New sessions get an overview at the start; the outsider reads the map every time, which is how it notices that something was tried before. In a very large one, finished parts are shortened.

The outsider names the parts that the work at hand is about. What is known about them, what was tried and what somebody left there, reaches the session together with what you want, before it acts. The helpers it starts get it too.

Notes hang on the parts, and everybody sees new ones in the overview for three days. When a session leaves one, it reaches the sessions at work on that part like any other message: the outsider weighs it first. When you write something there, a note or a change, it counts as said by you.

## Your words outlast a session

What you say about a project for good, what it is for, how it has to be, what you have ruled out, is there in every later session on it: "the guide is for people who walk slowly". The outsider picks such sentences when it brings the tree up to date. The program copies them, with the day, when it finds them among your own words. They are kept for each project by itself in `~/.agent-hub/words/`, not in the project's folder, which others may get to see. In a session that changed files of two projects, only what you said while it changed files of this one is kept for it.

In a project that was under way before agent-hub came, one older session is read each time the tree is brought up to date, the latest first, from Claude Code and from Codex, 40 at most: your words, and what came of them. It goes along with a call that is made anyway. Sessions that a script has run are left out, and so are those of hosts so old that they did not write down who had typed something.

A few things hold beyond any one project, such as "never send me a table without a one-line answer on top". They are in `~/.agent-hub/words.md`.

Only the outsider reads all these. Delete a line there, or in the browser, and it is gone.

## Does it help?

Each time you say something, the outsider also notes whether you had to correct the session or ask for something again. `agent-hub open` shows how many of your last fifty messages were such corrections, next to the fifty before. That is the only number that matters.
