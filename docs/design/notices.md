# Notices (🎯T1489)

One notice describes something the owner can act on, or needs to know to
trust the system. Keep routine progress in the originating tool.

## Producer contract

```sh
jevons notify raise --source SOURCE --key KEY --title TITLE [--body BODY] [--action HTTPS_URL] [--severity info|warning|critical] [--run COMMAND]...
jevons notify clear --source SOURCE --key KEY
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
the entry on the next replica update. Only the notice of who one of the owner's
names means has a Dismiss button, since nothing else ends it
([outbound-messages.md](outbound-messages.md)). A suspended or killed client catches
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
