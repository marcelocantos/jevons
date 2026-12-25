# Applets: an agent's one-off Luau on the pad (🎯T1494)

The owner, 2026-12-21: "I'd like to be able to ask Jevons to do something like
that directly and have some kind of a UI pop up in the app, and give the app
the ability to keep itself awake… There's probably no harm in making each one
of these one-offs a permanent feature that simply isn't part of the
surface-level UI, but available to agents to trigger." And then: "all the
interaction, like start, stop, test, could be just through the agent."

An applet is a small Luau program an agent hands the pad. It needs no app
release and no bundle release. It runs headless or with a sheet of its own,
and stays in a library by name, so any agent can run it again.

## Commands

On the Mac, with the service's home (the standalone binary is installed as
`~/.local/bin/jevons-standalone`, with `JEVONS_HOME=$HOME/.local/share/jevons-standalone`):

```sh
jevons applet put NAME --title TITLE [--about TEXT] --file PATH|-   # save or replace its source
jevons applet start NAME [--show] [--device NAME] [KEY=VALUE ...]   # run it on the pads
jevons applet set NAME KEY=VALUE ...      # change its state (VALUE is JSON, else a string; KEY=null removes)
jevons applet poke NAME KEY ...           # set KEY to the service's time in ms ("do it now")
jevons applet show NAME [--device NAME]   # pop up its sheet
jevons applet hide NAME                   # put the sheet away
jevons applet stop NAME                   # stop it (and put its sheet away)
jevons applet list                        # the library, with each connected pad's report
jevons applet get NAME                    # one applet, with its source
jevons applet remove NAME
```

A change exits zero with no output. `list` and `get` print JSON. Errors go to
stderr and exit nonzero. Nothing waits for a pad: the pad acts when its
replica catches up, and `list` shows what each connected pad reports.

`--device` takes a pad's name or id, any case. Empty means every pad. On a pad
it is not aimed at, the applet is in the library but does not run or show.

`--device` also takes a part of one paired pad's name (`fold` for "Pixel 11 Pro
Fold"). A name that fits no pad, or more than one, is refused with the list.

### Several runs of one applet

`NAME/RUN` is another run of the applet NAME, beside any others: its own row,
state, start, topic, countdown and report, with NAME's source and about.

- `start NAME/RUN` makes the row. It has a topic (unless `topic=false`), and
  its `label` is RUN with a capital unless one is given. `label` is what the
  owner sees it called: the topic's title.
- `set`, `poke` and `stop` take the same name. `stop` takes the row away, so
  a stopped run leaves nothing behind.
- `put NAME` gives every run the new source and stops none. `remove NAME`
  takes the runs too. At most 8 runs of one applet.
- A run with a topic has a `sound` in its state. Unless the agent names one,
  the service gives it the first that no other running one has, and the run
  keeps it. The owner's choice on the card replaces it.

Plain `NAME` is still a run by itself, as before.

### Tickers

The source is `applets/beeper.luau`. One line for each thing:

```sh
J=~/.local/bin/jevons-standalone; export JEVONS_HOME=$HOME/.local/share/jevons-standalone
$J applet start beeper/eggs --device fold label=Eggs icon=🥚 interval=60   # start (sound= is optional)
$J applet set beeper/eggs label="Soft eggs"                                # relabel
$J applet set beeper/eggs interval=45                                      # change; starts the count over
$J applet set beeper/eggs sound=cuckoo                                     # change its sound
$J applet set beeper/eggs beeping=false                                    # pause; true resumes
$J applet stop beeper/eggs                                                 # stop
$J applet list                                                             # all, with what each pad says
```

The topic shows the icon, the label and the time to the next bleep. As it goes
off the topic turns orange and says `BEEP!` for six seconds; if it could not
sound, it says `silent` and the card says why. Pause freezes both clocks, Reset
to zero preserves the pause state, and Stop ticker withdraws the topic. Closing
or snoozing leaves the clock running. The service keeps the origin, pause
instant and sound in the library. The pad reports an edited clock or a chosen
sound against the revision it saw. A later start or another accepted change
supersedes that report. A moving badge requests foreground redraws with
`ticking = true`. Only the tone timer survives backgrounding.

## Sounds

`sounds.luau` is one small synthesiser: a run of notes at 48 kHz, each swelling
in a few milliseconds and dying away below hearing. A sound is described by
what an ear picks out: `notes` (1 to 8), `rhythm` (even, lead, pairs, gallop,
long), `direction` (level, up, down, seesaw), `character` (pure, bell, wood),
`pace` (quick, medium, slow, or ms), `pitch` (low, middle, high, or a number)
and `volume` (0 to 1). The named ones:

| name | id | what tells it apart |
|---|---|---|
| Three beeps | `three` | three even notes, level |
| Rising | `rising` | four quick notes going up |
| Bell | `bell` | two slow bell strokes |
| Knocking | `knocking` | one wood tap, a wait, then four quick |
| Cuckoo | `cuckoo` | high-low, a wait, high-low |
| Long, short, short | `long` | one long note, then two short |
| Gallop | `gallop` | short-short-long, twice |
| Falling | `falling` | four slow notes going down |

"Three beeps" is the sound the owner approved on the Fold (2026-12-22) and is
held to the sample by a test. The others sit within 3.5 dB of it. No two differ
only in pitch (`sounds_test.mjs` finds the notes in the samples and compares
number, rhythm and direction). The phone shakes in the same rhythm.

An agent gives a name, `sound=bell`, or makes one:
`sound='{"notes":5,"rhythm":"pairs","direction":"down","character":"wood"}'`.
The service refuses a name it does not know, reading the names from
`sounds.luau`. The owner chooses by ear from "Sound: ..." on the card.

## Taking turns

One rule for everything Jevons plays, in `soundturn.luau`:

1. While the owner dictates (a dictation, the voice check), nothing sounds
   or shakes, and a listen they begin stops whatever is sounding. Hands-free
   listening that has heard nothing yet is the exception. On a host with the
   one echo-cancelled microphone (Android: `mic_stream`,
   `docs/design/voice-simplification.md` step 3) an alert that falls due
   simply sounds over the open microphone. On any other host it closes the
   microphone, sounds, and hands-free opens it again afterwards
   (`soundturn.recorder`'s `give_way`). Once words are being said it holds the
   alert like any recording.
2. Otherwise one sound at a time, each to its end, with half a second after an
   alert. Only the owner cuts a sound off: Stop, mute, the microphone. The one
   thing an alert itself stops is a sound the owner asked to hear (Play and Use
   on a ticker's card): a ticker sounds as it falls due, whatever is open, and
   a preview never leaves the half second after it.
3. An alert waits for the reply being spoken, though the phone shakes on time.
   The next reply, and hands-free opening the microphone again, wait for the
   alerts already due, for at most five seconds.
4. An alert that has waited five seconds is not played: its topic says so. Each
   applet has at most one waiting; a newer one takes its place. An alert the
   host will not play, or that throws, is the same: `silent`, with why. No
   alert ends without its raiser being told, sounding or missed.

A voice cue (sent, microphone closed) belongs to its moment: with an alert
sounding it is dropped and the tap stands alone. "Hey Jevons" listening is not
recording, or no alert would ever sound: the host keeps nothing it hears unless
the phrase is in it, and playing a sound neither closes nor restarts it.
"Mute Jevons" silences replies and cues, not alerts: pause the ticker.

Hands-free has one tone that sounds beside the open microphone, so a phone in
a pocket says when it starts listening: a single sine of 40 ms, which the
recogniser does not write down. It is a cue: off with the cue setting and under
"Mute Jevons". (The pause before a turn sends itself was once counted aloud
with ticks too. The owner found them more annoying than useful, 2026-12-22, and
only the dots on the screen count it now.)

The owner's speech comes first: a reply or an alert never closes a microphone
that has just heard a voice begin, judged by its level, before any word of it
is back. Sound that lasts eight seconds with no word is a noise, and a reply
stops waiting behind it.

This is playback order in the app's memory. None of it is stored or sent.

## Shared state

The service is the only writer of `applet` rows (`internal/service/applet.sql`).
It keeps them in `applets.db` in its home and copies them into every chat
master. The row is the agent's whole wish for the applet: its source and hash,
whether it should run (`running`), its desired state (`state`, a JSON object,
with `state_at`), and when its sheet was last asked for or put away
(`shown_at`, `hidden_at`). Latest wins. There is no queue and no ack. A "do it
now" (the beeper's test) is a state key holding a time, which the applet acts
on when it sees a new value.

Each pad writes its own `applet_status` rows (device database, `facts.luau`).
A row says which source the pad runs, whether the applet is running there,
whether its sheet is up, the applet's own report (`status`, up to 4 KB of
JSON), and why it stopped (`problem`). `closed` is the `shown_at` the owner
closed on that pad. It is that pad's own fact: closing the sheet on the Fold
leaves it up on Pippa. `stopped` is the row's `started_at` the owner stopped on
that pad (below). The service reads these rows for `jevons applet list`.

Nothing else persists. An applet's own variables are local state: an app
restart starts a running applet afresh from its row.

## On the pad

`applets.luau` reads the rows whenever the chat replica changes. It runs an
applet while `running` is set (unless the owner stopped that start: `stopped`
is not before the row's `started_at`), or while its sheet is shown (`shown_at` later
than `hidden_at` and later than this pad's `closed`). A new hash restarts it.
While one runs with no sheet up, the
icon beside the Jevons heading (`active.luau`) shows, and its sheet has a Stop.
That stops it on that pad until the agent's next `start`; `list` then says
`stopped_by_owner`. A new `state_at` calls its `state` function. When neither holds, the applet
is stopped. The sheet on screen is the applet the agent showed last. It sits
in front of the chat like Settings. Close, Back and Escape close it.

An applet's source returns a table of optional functions: `start(state)`,
`state(state)`, `stop()`, `view()` (the sheet's content) and
`action(id, value)` (a tap on one of its buttons or toggles).

## What an applet can reach

An applet is compiled by the VM's `loadapplet(source, name, env)` (Android
`vm.cpp`, iOS `LuauVM.mm`, the test VM `bridge.cpp`), with `env` as its only
globals. It sees:

- the standard libraries, all read-only: `math`, `string`, `table`, `utf8`,
  `bit32`, `buffer`, `coroutine`, `os.time`/`date`/`clock`/`difftime` (the pad's own clocks), and
  the base functions apart from those below;
- `applet`, a frozen table:
  - `now()`, wall-clock milliseconds;
  - `after(s, fn)`, `every(s, fn)` and `cancel(id)`. These are timers, at
    most 16 waiting, none sooner than 50 ms and none later than a day. A
    delay that is not a finite number stops the applet;
  - `alert({sound, buzz}, heard)`, a named or made sound when its turn comes
    (above). `heard("sounding")` or `heard("missed", why)` says what became of
    it. `hush()` drops it, `try(sound)` plays one for the owner to hear, and
    `sounds()` and `sound(s)` give the plain names. `beep{hz, ms, volume,
    times, every}` is a tone in numbers, or up to five of them `every` ms
    apart, and takes its turn the same way. One per call of the applet's
    functions; the rest of a burst is dropped;
  - `vibrate(kind)`, where kind is tick, buzz or long;
  - `keep_awake(on)`. This keeps the screen on while the app is in front,
    plus a partial wake lock where the host has one. It is held per applet
    beside car mode's hold, so one letting go never puts another to sleep;
  - `report(table)`, its status for the agent;
  - `refresh()`, `log(...)` (also `print`) and `json.encode`/`decode`.

It does not see `host`, `require`, `loadapplet`, `appletcall`, `getfenv`, `setfenv`, `debug`,
`_G` or any bundle module. So it cannot reach the replicas, the device
database, secret cards or their fields, screenshots or photos, the camera,
the microphone, speech, notifications, the clipboard, the network, the
keychain or any credential, or the conversation. It cannot send into a
thread. Its sheet is cleaned before it is drawn: only stacks, text, buttons,
toggles, spacers, dividers and progress survive, with plain styling. There are
no input fields, secret fields or images. Every id goes under
`applet.do.<name>.`, so a tap reaches only that applet and can never pose as
a control of the app's own. The secret card's gates are untouched.

The loader resolves a chunk's global imports ahead, from the globals of the
thread that loads it (not from the `env` it is given), and a safe environment
uses what it resolved. So two walls keep `host` and the rest out of an
applet's imports: it is loaded on a thread of its own whose globals are `env`,
and `env` is never a "safe" environment (`lua_setsafeenv(false)`). Either
alone holds; `applets_test.mjs` shows `host` reachable only with both removed.

An error in an applet stops it, and the error goes on its sheet and in its
row. It is never thrown at the pad. A broken applet stays stopped until its
source changes or the agent stops it.

## Limits and what is rough

- **Time.** Every function of an applet (its top level, `start`, `state`,
  `stop`, `view`, `action`, its timers) runs through the VM's
  `appletcall(fn, ...)`: a pcall with a limit of its own, 100 ms, ending at
  least 60 ms before the pad's own 250 ms limit for that handler. A limit
  is spent when the clock has passed it and the thread has also used that
  much CPU, so time the app was not scheduled (a busy device) is not the
  applet's. A call that mostly waits spends no CPU, so each limit also has a
  ceiling by the clock alone, 2.5 s for the handler (the applet's ends 60 ms
  before it), well before Android's 5 s input limit and iOS's watchdog. Both
  limits stay armed until their calls return, so a `pcall` in a loop cannot
  catch its way past either. An applet that runs away is stopped, and the host
  still has time to cancel its timers, let the pad sleep and say why. When
  an earlier applet in the same handler has used the time up, the next does
  not run (`appletcall` answers nil, "had no time left to run", apart from a
  failure's false). That is no fault of the applet: its start or state is
  done again in a refresh of its own, a one-shot timer fires again, a tap
  is delivered and the sheet drawn again, each shortly after in a call of
  the host's own. A failure in the VM's own answer (out of memory making
  it) is caught too, and stops the applet. A function may answer at most
  8 values; more is a failure.
- **Memory.** An applet's heap may grow by at most 32 MB in one call, and
  all applets together, with whatever they keep between calls, may fill the
  VM's 128 MB heap only to 96 MB: the host keeps 32 MB for itself. Before an
  applet runs with less than a call's 32 MB of room, garbage is collected;
  with under 1 MB left after that it is not run ("not enough memory left for
  applets") and is stopped. An applet that keeps memory call after call is
  stopped when its own allocation reaches that ceiling. Which applet holds
  what is not measured, so when one applet has kept the heap at the
  ceiling, another's call can be the one that fails first.
- A stopped applet is not started again until its source changes or the
  agent stops and starts it.
- **Hostile applets.** Applets are written by cooperating agents, so the
  risk is a bug, but the host never trusts what an applet hands it. Outside
  `appletcall` an applet's code has no limit of its own, so the host never
  runs it there: its tables are read with `rawget`, a view node or table
  with a metatable is dropped whole, each field is read once, and what it
  throws is never passed to `tostring`. A failure anywhere, its top level
  included, lets go of its timers and the pad's wake. Numbers in a view are
  finite and within ±10000; beeps of NaN play the default, and at most 10
  made sounds are kept.
- **Car mode.** No applet sheet shows while driving.
- **Restarts.** A sheet shows only once this pad's closes have been read
  from its facts, and a close is never written back smaller.
- **Background.** Timers and beeps run while the app runs. Android keeps the
  screen on while the app is in front, and the wake lock keeps the CPU while
  the screen is off. iOS suspends an app in the background, so an iPad beeper
  is silent until the app is in front again.
- **Old apps.** Applets need the app build with `loadapplet`. On an older app
  the sheet says to update it, and a headless applet reports that as its
  problem.
- **Closes are per pad**, as noted above.

## Tests

- `internal/service/applets_test.go` covers the socket, the projection into
  two pads' chat masters with `--device`, the state merge and poke, and
  `list`/`get` with a pad's report. `TestAppletInput` covers what is refused.
- `internal/cmd/jevons/applet_test.go` covers the CLI's parsing.
- `internal/service/appletruns_test.go` covers several runs at once, their
  sounds, the owner's choice, and pad names.
- `internal/webpad/luau/sounds_test.mjs` judges each sound from its samples
  (`SOUNDS_OUT=DIR` also writes the WAVs) and holds the rule for taking turns.
- `internal/webpad/luau/applets_test.mjs` covers the sandbox, broken applets,
  and the beeper headless (beep at start and every 90 s, poke, new interval,
  pause, stop with no timer left). It also covers the sheet: prefixed ids, a
  per-pad close, and a sly view stripped of fields, images and foreign ids.
- `internal/webpad/luau/applets_hostile_test.mjs` runs hostile applets:
  runaways in pcall, xpcall and coroutine loops, at the top level, in a
  timer and three in one refresh; a thrown table with a runaway
  `__tostring`; an applet table whose `__index` runs away; huge, infinite and
  NaN delays; failing chunks; NaN and many distinct beeps, and a burst in
  one call; 7999 values answered; a healthy applet started or told its state
  after two runaways spent the refresh; a wake the pad failed to let go; a view whose
  `__index` answers "text" to the check and "secret_field" to the copy;
  `__iter`/`__len` traps and non-finite numbers in a view; car mode; and a
  restart before the facts open.
- `internal/webpad/luau/applet_vm_cases.luau` holds the VM's own cases
  (runaways in every kind of loop, memory, a thrown table, three in one call,
  a module's pcall loop, too many values, a call with no time left, a runaway
  inside a nested `appletcall`, the host's garbage before an applet runs, and
  an applet that keeps 20 MB a call). The same file runs on the test VM (in the hostile
  test), on Android's `vm.cpp` built for the Mac (`AppletVmTest`, from
  `make -C android test`) and on iOS's `LuauVM.mm` (`make -C ios vm-test`).
- `make android-applet-lab` (`cv -d applet-android-lab`) runs on a private
  silent emulator. It checks the sandbox on the Android VM and runs the beeper
  headless: screen kept on, and a 5 s interval beeping on the pad's own timer.
  Then it checks the sheet: Pause pauses and lets the screen sleep, and Close
  closes. Last, stop lets go. It also runs a runaway applet (stopped by its
  own limit, screen let sleep) and a sly view (no field drawn) on the Android
  VM itself.

## A running applet's topic

Set `topic: true` in the applet state and start it without requesting a
sheet. The existing sandboxed `view()` supplies the body and `action(id,
value)` handles its controls. Return a table from `badge()` with a short
`icon` (one glyph), a live `label` and a fixed `reserve` string as wide as
the widest label, with `alert = true` for the few seconds it is going off. Compute the label locally from the shared start time and
interval. Use the applet timer and `applet.refresh()` for redraws. Never
write a report or state each second just to redraw. Closing, snoozing and
selection leave the run alone. Stopping the run withdraws its topic.
