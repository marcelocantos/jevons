# Review mode: the conductor

A test build of a squz game walks its reviewer through the game's review
checklist by voice: it reads out one step, and the reviewer moves with a
small pill on the screen. The whole design is ge's
`docs/design/review-mode.md`. This page says what of it Jevons has.

Status (2026-12-23): slice 1. The reviewer hears each step and moves with
the pill's buttons. Nothing is heard by the Mac: findings are still dictated
to Jevons on the game's topic, as the checklist says.

## What Jevons holds

The place in the checklist is held on the Mac, not in the app. The app can
be killed, reinstalled or put in the background by a step, and the review
carries on at the same step. `internal/review` is that conductor:

- **It reads the checklist as data** (`checklist.go`): the game's own
  Markdown, steps written `- [ ] action → expected`, with a short id and
  optional words in a trailing comment (`<!-- r:p9d on=pippa restart -->`).
  It adds ids to steps that lack one. A duplicate id, a word it does not
  know, or a device the configuration does not name stops a run from
  starting, with the line.
- **It keeps facts** (`store.go`): a run, a verdict per step and device, and
  each device's place. Rows are keyed by step id, never by line or text.
- **It writes ticks from the facts** (`conduct.go`, `reconcile`): a step's
  line shows `[x]` exactly when it has passed on every device it names. Only
  the three characters of the box change. It unticks only what it ticked. A
  box ticked by hand is read as passed. A write that fails is owed and is
  tried at every look; `jevons review status` says how many are owed and
  why.
- **It attends each device** (`attend.go`): through spyder's `app_call` and
  `app_state` it shows the app its pill, reads the pill's taps five times a
  second, and answers each with the next thing to say.

## Running it

It is a command beside the service, the way the commentary lab is. It talks
only to spyder on this Mac, with spyder's own local credential
(`~/.spyder/local-auth`), which spyder asks for before it calls an app.

```
jevons review start com.squz.gamea     # open a run and conduct it
jevons review conduct com.squz.gamea   # carry on after the command stopped
jevons review status com.squz.gamea
jevons review close com.squz.gamea
jevons review check com.squz.gamea     # read the checklist, add ids, count steps per device
```

The command must stay running while the checklist is walked. Stopping it
loses nothing: the pill turns grey ("Jevons not answering") within three
seconds, and `conduct` carries on at the same step.

`--fresh` on `start` clears every box first. `--device NAME=SPYDER`
(repeatable) says where a configured device is found in spyder, or adds a
device; `--checklist FILE` replaces the configured checklist. `--home DIR` is where the facts (`review.db`) and the optional
`review.json` live; the default is `jevons-review` in the user's config
directory.

`review.json` is the design's `review` object:

```json
{
  "devices": [
    {"name": "fold",   "spyder": "Fold",   "tailnet": "pixel-fold",   "label": "Fold",   "say": "the Fold"},
    {"name": "pippa",  "spyder": "Pippa",  "tailnet": "ipad-air",  "label": "Pippa",  "say": "Pippa"},
    {"name": "iphone", "spyder": "Quillfern Test iPhone", "label": "iPhone", "say": "an iPhone"}
  ],
  "checklists": {"com.squz.gamea": "~/work/github.com/squz/gamea2/docs/review-checklist.md"}
}
```

That is also what the command uses when there is no file. The first device
is the one a step is done on when it names none. `tailnet` is the device's node name there: a
build the reviewer opens by hand connects to spyder by itself, and spyder
knows its device only by that name.

**Sound.** Spyder mutes an app that connected by itself as soon as anyone
calls it, a state read included. So the conductor calls such an app only when
its device is one of the review's, and then lifts the mute again every couple
of seconds. A self-connected app on any other device is left alone and named
once in the log. The credential goes with `app_call` only; spyder's other
verbs used here are open.

**Proof that it is armed.** A build on the device and a running conductor
prove nothing: the pill needs the app connected, its device known, and spyder
willing to call it. The conductor's log says "spyder lets this conductor call
apps" or "NO PILL CAN BE SHOWN" as it starts, and "Fold pill: ..." once the
app shows one. `jevons review status` asks the same of the app now.

## What moves later

- **Slice 3** moves the conductor into the service, with the facts in the
  service's database on sqlpipe, and adds voice: the four command words
  from the transcript, findings tagged with their step, one message per
  section to the game's thread. The reply path to the device is then the
  service's, and that slice goes through the security review.
- The facts here are already shaped for that move: state keyed by identity,
  nothing "sent" and nothing acknowledged. The ticks in the file are worked
  out from the rows, and so will the notes in the thread be.
