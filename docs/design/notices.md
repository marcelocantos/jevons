# Notices (🎯T1489)

One notice describes something the owner can act on, or needs to know to
trust the system. Keep routine progress in the originating tool.

## Producer contract

```sh
jevons notify raise --source SOURCE --key KEY --title TITLE [--body BODY] [--action HTTPS_URL] [--severity info|warning|critical]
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
signed links or shell commands. The optional action is an HTTPS context
link (2048 bytes) without user information. The owner opens it explicitly.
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
names identify tools and do not grant authority. The network listener
used by pads has no producer route. No credential enters
the bundle. The service reserves loadmon for its own Mac status reader.

## What the owner sees

Luau shows these in the topic strip. Opening, closing and snoozing work as for a discussion. Info is for trust
changes in the pad only. Warning (the default) and critical also appear
silently in the shade. The existing Android and Apple primitives replace
and cancel by tag. A dismissal leaves the fact open. Snoozing or clearing it removes
the entry on the next replica update. A suspended or killed client catches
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
