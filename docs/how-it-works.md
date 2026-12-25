# How it works

One program, the same for Claude Code and Codex. The host calls it at certain moments (hooks); it answers in milliseconds, unless an action has to wait, and leaves the thinking to a process of its own in the background.

## The record

Whatever the session said about itself is left out of the evidence. A program reads the raw record that the host keeps and copies from it: what you typed, word for word; what the session did and the raw result, whether it wrote a file, ran a command, sent a mail or filled in a page; what helpers handed back; what other sessions sent. Who said something is taken from the fields of the record, never guessed from the text. What another session or the app itself puts into the input box is not taken for yours. A quote that cannot be found in the record is thrown away, and so is every limit that rests on it. In a session that another one launched, a limit can also come from the message it was launched with; then it says so.

A file you name in your words is read along with them, its beginning at least. Keys and passwords are blotted out in all of it, before it is sent and before anything is written down. A short file is left out when you name it as the place of a key.

## The outsider

One call to the model your session uses, with that material and [one question](../prompts/think.md): what do they want to end up with, going by everything they have said? What of it is there, seen by somebody and not just claimed? What did they set?

It has no tools, no memory and no history with the session. That is the point.

- **When something arrives**, it says what you want, what is still missing, which limits you set, and what is there to be read or found that the session has not looked at yet. How to get there is up to the session, which knows the work. A report from a helper or a letter from another session gets a small question first: does it change anything? Mostly it does not, and that is all it costs.
- **When a session has been at it for ten minutes**, it may also say what to stop, and what you can have right now.
- **When a session has stopped**, it also gets the beginning of the files the session wrote, and says what is left to do. Or it says nothing. It is told how often the session was sent back already. In Codex, where nobody hears of it by itself, it is also told whether the session that launched this one was ever written to, and when a timer last rang.
- **When a session looks after others that it has launched**, the outsider also sees how each of them is doing: at work, stopped and what is still missing there, ended with an error, or silent for how long. "Nothing is missing" holds only until one of them stops or goes silent. The next time the session stops, it is looked at again.

What you asked for and did not get stays on a list, and so do the limits you set, also when you have turned to something else since. The program keeps that list. An entry goes only when the outsider names it as there, taken back or lifted. The session reads the five things that matter most for the work at hand and the five oldest from before; the outsider sees the whole list each time.

"Nothing has to change" is an answer too. The session does not notice it then.

What a session refuses for reasons of safety, or because a permission was denied, is closed: the outsider is not allowed to send it round that. That stays with you. When the host has said how you get asked for a yes, the session is sent back to do just that, so that you do not get a chore instead. When a session says that a rule keeps it from going on, the outsider leaves it too: it does not see your rule files and cannot check.

## Where a session cannot get past

| Moment | What the hook does |
|---|---|
| Something has arrived (from you, a helper, another session or a timer) and the session wants to change something, write to another session or send somebody out | The action waits until it has been thought through: at most 50 seconds on Claude Code, 25 on Codex. If there is something the session has to know, the action is refused once and the session is shown it. Whatever it had started in the same go is refused too, so that it reads first. If nothing has to change, or the time is up, the action goes through. Reading and looking around never waits. |
| An action looks as if it breaks a limit you set | A second, short look, with the latest results: does this really break it, or has what it waited for come about? If it breaks it, it is refused, with your own words, however often it is tried. If nobody can look, it goes ahead and a line tells you. |
| Three or more open pieces on the session's own list, and nobody sent out | Refused once: look at the list as a whole, what on it does not wait for anything else? |
| A helper starts | It gets your last messages, word for word, and what you want. So do the helpers it starts itself. What you say while it is at work reaches it at its next change, and the limits you set hold for it too. |
| A helper the session waits for writes nothing for ten minutes | Claude Code: the session is woken and told. Codex offers no way to do that. |
| The session wants to ask you something | The outsider sees the question first. What can be settled without you goes back to the session. |
| The session stops | Claude Code: you have the answer at once, the check runs behind it and wakes the session if something is missing. Codex: the turn stays open for up to 45 seconds. After three times without anything being done about it, or five in all, it stays stopped until you, another session or a timer give it something to do. A server or a command that is still running in the background does not put the check off; the outsider is told about it. When you only asked something, nobody has to look at the answer, unless work from before is still owed to you. |
| You press stop | It stays stopped. |

When a call takes more than 30 seconds, a second one starts and the first good answer counts. When none comes, or your quota is used up, the session goes on without it, and a line tells you so at its next change.

## The tree

After a session has stopped, the outsider brings the project's tree up to date: the parts of the result, where each stands, what was tried and why it failed. Only what the record shows counts as a result. New sessions get an overview at the start; the outsider reads the map every time, which is how it notices that something was tried before. In a very large one, finished parts are shortened.

The outsider names the parts that the work at hand is about. What is known about them, what was tried and what somebody left there, reaches the session together with what you want, before it acts. The helpers it starts get it too.

Notes hang on the parts, and everybody sees new ones in the overview for three days. When a session leaves one, it reaches the sessions at work on that part like any other message: the outsider weighs it first, and it is not simply obeyed. When you write something there, a note or a change, it counts as said by you.

`agent-hub open` shows it all in the browser.

## Your words outlast a project

A few things you say hold beyond the work at hand, such as "never send me a table without a one-line answer on top". They are kept word for word in `~/.agent-hub/words.md`, and only the outsider reads them. Delete a line there, or in the browser, and it is gone.

## Does it help?

Each time you say something, the outsider also notes whether you had to correct the session or ask for something again. `agent-hub open` shows how many of your last fifty messages were such corrections, next to the fifty before. That is the only number that matters.
