# Notices (🎯T1489)

One notice describes something the owner can act on, or needs to know to
trust the system. Keep routine progress in the originating tool.

## Producer contract

```sh
jevons notify raise --source SOURCE --key KEY --title TITLE [--body BODY] [--action HTTPS_URL] [--severity info|warning|critical] [--kind event|state] [--revision REVISION] [--run COMMAND]...
jevons notify clear --source SOURCE --key KEY
jevons notify sample
```

Use the standalone binary (installed as ~/.local/bin/jevons-standalone)
and the service's JEVONS_HOME. The producer endpoint requires review before
activation. A successful command exits zero. Errors go to stderr and exit
nonzero. Surface them in the producer. Nothing waits for a pad.

SOURCE is a lowercase slug starting with a letter, up to 48 ASCII letters,
digits or hyphens. KEY is stable across observations, up to 256 bytes.
For example, Spyder uses source spyder and key device:ID/approval. Give
the device name in the title and the one instruction in the body. Pass
a one-line title (256 bytes) and plain body (4096 bytes), never credentials,
or signed links. A notice that asks the owner to run something passes each
command with `--run` (up to four) and also says it in the body, so it can be
read where there is no button. Each `--run` is drawn under the card with a
Run on Mac button (open-on-mac.md), approved by fingerprint and run in the
home folder. The command has the same limits as a topic's block. Title and
body are never read for commands, so quoted text cannot become a button. Do
not interpolate a name a device or another person chose without
shell-quoting it. `--run` is the producer's word that a tap may run it, with
two limits: `--type-only` offers every `--run` command to be typed on the Mac
for the owner to read and run, and a command matching the destructive table
(`rm -r`, `sudo`, forced pushes and the rest, `terminal_destructive.go`) is
typed, never run, with or without the flag (the table is a lint, not a
security boundary). Any process of the owner's
account can raise a notice with commands, under any source name:
open-on-mac.md's threats say what that gains it.

### Events and states

The owner, 2026-12-25: "If a card is trying to alert to a particular state, and
dismiss permanently removes it, then it becomes impossible to report on that
state again", and "Dismiss should only be permanent for cards that are simply
alerting me to an event that occurred that I simply need to know about and no
other actions are required."

So every notice says what it is:

| `--kind` | What it is | Dismiss | `--revision` |
|---|---|---|---|
| `event` | Something happened. The owner needs to know and nothing more. | For good: also if it is cleared and raised again. | Which event: a build's id, a session's. |
| `state` (the default) | A condition holds. | Until the state changes, or ends and comes back. | Which state: a level band (`80%`), a failure's id. |

- The same revision raised again is the same card, whatever its words. Another
  revision is a new one, and shows.
- A state also shows again when its severity gets worse. A better one does not
  bring it back.
- Without `--revision` the title stands for it, so "Disk 80% full" and "Disk
  95% full" are two states. A title that moves all the time ("81.2%") would
  bring a dismissed notice back at every raise: give the band as the revision.
- An event without `--revision` shows again if it is raised after a clear:
  nothing says it is the same one, and hiding a new event for good is the worse
  mistake.
- An unknown kind is refused, as an unknown severity is.
- A snooze by time ends by itself, so a changed state leaves it running. New
  commands or a rise to critical end it.

An agent gives the same two on the `notice_raise` MCP tool. `jevons why TOPIC`
says a card's kind and revision and whether the owner dismissed it. `jevons
notify sample` shows it on the owner's pads: a sample state at 50% that comes
back at 80% once dismissed, and a sample event that stays gone.

As data: `topic.notice_kind` and `topic.revision` on every pad's chat
database, and `ask_hash`, the token of the occurrence. The pad's dismissal is
its `snooze_wish` row with the token it was showing, so one made of 50% never
hides an 80% the pad had not seen yet. The service keeps the tokens of
dismissed events (`snooze.Gone`); a state needs none, because a changed one has
a new token (`replaceContext`, contexttopics.go).

The service's own cards declare theirs, and `TestEveryOwnCardSaysItsKind` fails
for one that does not. Where a state is a scale (a car's charge, a budget,
memory, the cars' signals) it has a `Level`, and only a rise shows it again.

Cards that would read the same get the time each was raised (`toldApart`), so
dismissing the first of three does not look like nothing happened.

A producer raises again without `--run` only when the refusal says so: the
words `refused the command`, or an older CLI's `flag provided but not
defined: -run`. After a timeout or any other failure it does not: the first
raise may have landed, and the second would take its button away.

A fault in a command never refuses the notice. A command no block could hold
(too long, a character that does not show, a code fence, a fifth command) is
left out, the card says which and why, and the producer gets a warning on
stderr with exit status zero. Characters that do not show are dropped from the
title and body, with the same warning. A body that reads like "run
launchctl …" with no `--run` draws a warning too (`proseCommand` in
notices.go). A raise that changes the commands is a new occurrence: its age
and token change and a snooze or dismissal of the old one ends. The optional
action is an HTTPS context link (2048 bytes) without user information. The
owner opens it explicitly.
A shade tap first opens the relevant notice in Jevons.

The service imports open rows from the old notices database once, then
keeps each assertion with the shared selection and snoozes. Its topic id
is `notice:SOURCE/KEY`. An edit keeps the rowid and occurrence. Crossing
into critical severity wakes a snoozed topic. A clear removes the topic,
including its snooze and selection. The identity survives a later raise.
The old chat table remains in the migration schema for older installations.

The service listens on notices.sock (0600) inside its own 0700 home.
Both peers check the kernel's effective user ID before exchanging data.
Any process under that account can assert any external source. Source
names identify tools and do not grant authority. An agent raises notices
through `jevons mcp`'s notice tools, whose source is always `agent-<repo>`
from the server's own launch: an agent cannot pose as a tool or another
repo's agent there (the socket itself still takes any source from the
owner's processes). The network listener
used by pads has no producer route. No credential enters
the bundle. The service raises cards itself under loadmon, car, commentary,
jevons, lab, signal and voice (`ownNoticeSources` in notices.go), and refuses a
producer that raises or clears under one of those names.

## What the owner sees

Luau shows these in the topic strip. Opening, closing and snoozing work as for a discussion. Info is for trust
changes in the pad only. Warning (the default) and critical also appear
silently in the shade. The existing Android and Apple primitives replace
and cancel by tag. A dismissal leaves the fact open. Snoozing or clearing it removes
the entry on the next replica update.

Every card, a notice or not, has Dismiss on it (the owner, 2026-12-25: "I have
no way to dismiss it without talking to you"). The pad writes `dismiss` in its
`snooze_wish` row, naming the card and the occurrence (`ask_hash`), and the
service drops that occurrence from every pad. The same one raised again stays
gone; a changed state, another event, changed commands or a new question shows
("Events and states" above). One function decides the control
(`dismiss_button` in topics.luau), and a test holds it for every source in
`contextSources`. The one card a tap cannot dismiss is the warning that who
approves changed, which takes a fingerprint ([step-up.md](step-up.md)). A suspended or killed client catches
up when it runs again. This slice has no remote push or wake guarantee.

The first source is the Mac panel's Loadmon feed. Each open critical
incident has key incident:ID and leads back to Mac status. An outage
or incomplete list cannot prove that an incident ended. Run
`cv -d -wait notices-android-lab` for the private emulator check.

## Next sources

1. Spyder raises an approval only while a person can act. Clear it on
   approval, expiry or withdrawal. A missed prompt needs recovery guidance.
2. Sentinel owns disk exhaustion and actionable allowance limits. Reuse
   the affected volume or pool key. Keep Loadmon hints out of the shade
   when the corresponding incident already explains them.
3. cv exposes jobs that need intervention and clears them when recovered.
   Keep successful completion traffic in cv.
4. The Overseer uses the existing question identity to open the exact
   ask. Retire the parallel topic alert when that mapping is complete.

## A condition that waits on the owner is also said in the shade

A card is passive. The Fold sat on build 521 for hours (22 Dec 2026)
because "Install unknown apps" was never granted and the only sign was the
"Update Jevons" card. waitnotice.luau posts one notification, id
`wait:<name>`, for a pad-local condition that cannot go on without the
owner. The in-app updater's three states (grant, confirm, retry) use it. It
speaks after 30 seconds, only while the owner is out of the app, and
re-checks every 30 seconds while they are in it. A tap opens straight to
the action (the grant screen, the installer's review, a retry) once the
window is in front. It goes when the condition does, when the app comes to
the front, and while the owner has snoozed the topic ("pad:update"). It
has its own group, because Android bundles notifications of one app and a
tap on a bundle opens the app, not the ask. Nothing is stored; a restart
starts the 30 seconds again. The card is already a shared topic
(contexttopics.go): the other pad shows it with "open Jevons on that
device". iOS has no in-app updater, so no equivalent state exists there.
`cv -d -wait apk-lab` covers it on the Fold emulator.
