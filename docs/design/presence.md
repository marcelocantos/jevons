# Presence

The owner, 2026-12-25: "opportunistically detect when I'm near my laptop and
trigger awaiting steps that need me to be there, rather than just saying,
'Hey, you need to be at your laptop for this one.'" And the same day: "This
probably should become a generalized presence engine that detects when I'm
at the laptop or in one of my cars and/or in and out of the house, work,
work parking, driving, etc." And: "presence data should be surfaced as data
in the Jevons sqlpipe store. Any Jevons subsystem should be able to consume
it, replicate it (e.g. to device apps) and trigger behaviour off it."

Built so far: the model, the store, two sources (the Mac's own input, and
a phone's Bluetooth connection to one of the owner's cars), cards that wait
for the owner to be at the Mac or in the car, the car screen's "things to
check here", and a chime on getting into the car. The other sources are
designed below and not built, and so is the spoken sentence.

## The model

A **context** is a place or a situation the owner can be in. Its id is a
short word, with a colon before the name of one of several:

| Context | Means | Source today |
|---|---|---|
| `mac` | At this Mac's keyboard. | `mac_input` (built) |
| `car` | In one of the owner's cars, whichever. | `car_bluetooth:<phone>` (built) |
| `car:<car>` | In that car. | none |
| `driving` | Moving in a vehicle. | none |
| `home`, `work`, `work_parking` | Inside that place. | none |

A **source** says what it sees of one context as one **fact** of its own:
`state` (`present`, `away`, `unknown`), `since` (ms), `confidence` (0 to
1), and `signal` (what it saw). A source writes only its own row, keyed by
(`context`, `source`), and only when the state or the signal changes: there
is no heartbeat, so an unchanged fact costs nothing to keep or to sync.

The **resolver** (`resolvePresence`, presence.go) derives each context's
state from its facts. The surest claim holds, where a claim is a `present`
from a source allowed to assert that context (`presenceAsserts`, by the
source's kind: its name up to any colon) or an `away` from any source. Equally sure claims resolve to away: away only
keeps a card back, and present may start something. So a phone-side signal
can say the owner is probably away from the Mac and can never say they are
at it.

## The store

`presence.db` in the service's folder is a sqlpipe database (`factStore`)
with the two tables of `internal/service/presence.sql`: `presence_fact`
(the sources' rows) and `presence` (one row a context, the resolver's). It
is the only place presence lives. (The same store holds the cards' requests
to wait and the holds that answer them: holds.md.) Nothing is called
because presence changed. A consumer **subscribes to a query** over the
tables (`factStore.subscribe`, sqlpipe's `QueryWatch`), is told the rows as
they stand, and is told again whenever they change:

- the **resolver** subscribes to `presence_fact` and writes `presence`. A
  source's write resolves in the same transaction (`changeFacts`), so no
  question is ever answered with a new fact beside the old state: that held
  a card for an instant on the way back from a quiet spell, and the card
  then said it had come back when it had never left;
- the **hold engine** asks one standing question of `presence` for every
  card that needs a context (the `needs_presence` kind, holds.md), and
  its answer is the `hold` rows that keep such a card asleep;
- the **topic feed** subscribes to both tables and to the holds. It
  projects every pad's topics again, and copies the tables as they stand
  into every pad's chat database (`writePresence`, `writeHolds`);
- the **log** subscribes to `presence` and says each change once
  (`presence: mac is present since 14:02:11 (mac_input)`);
- on a **pad**, a card back from such a hold says why it is there ("Here
  because you're at the Mac", from the `hold_lifted` row), and comes to the
  owner (below);
- the **socket** (`jevons presence`, the `presence` MCP tool) reads the
  rows when asked.

A new consumer is one more subscription. A new source is one more writer
of its own rows (`factStore.put`); nothing else changes.

## The Mac source

`mac_input` reads three things from macOS, none of which needs a
permission prompt (no Accessibility, no Input Monitoring: they are times
and states, never the input itself):

- seconds since the last **hardware** input
  (`CGEventSourceSecondsSinceLastEventType` on the HID system state). Keys,
  the trackpad and a mouse count. Events a program posts do not, so an
  agent driving the screen, dictation typing for the owner, or a remote
  session is not the owner's hands. IOKit's `HIDIdleTime` and the combined
  session state do count posted events: on 2026-12-25, with the screen
  locked, they said 24 minutes while the hardware state said 39.
- whether the screen is locked (`CGSessionCopyCurrentDictionary`);
- whether the display is asleep (`CGDisplayIsAsleep`).

The owner is **present** when the screen is unlocked, the display on and
the last hardware input recent. Arriving takes input within the last two
minutes (`macArriveWithin`; in practice the input of the moment). Leaving
takes five minutes without input (`macLeaveAfter`), or the screen locking
or the display going off, which are away at once. The two differ so that
reading, thinking or talking at the desk does not put a card away and bring
it back: each return can buzz the phone.

The fact's `signal` says which away it is. `idle` is a guess: nothing was
heard, and the owner may still be at the desk. `locked` and `display_off`
are known. An owner away as `idle` who then locks the screen, or whose
display goes off, becomes `locked` or `display_off`; it never goes the
other way, since a locked Mac that wakes untouched has no likelier an owner
at it.

Cost, measured on the M4 Max: the idle time is 0.08 µs of CPU a read, the
lock 95 µs, the display 20 µs. The Mac is asked once a second
(`macPresencePoll`). While the owner is known to be away (`locked`,
`display_off`) only the idle time is read; the lock and display are read
when there has been input, while the owner is present, and while they are
away only as `idle` (the screen can lock and the display go off with no
input: Touch ID, the lid, the display's timer), which is about 0.01 % of
one core.

Not used, by the owner's rule (2026-12-25): Bluetooth range between the
Fold and the Mac, and the two being on the same Wi-Fi. The Fold reaches the
Mac from other rooms, downstairs and outside, so neither says the owner is
at the keyboard.

## The car source

The owner, 2026-12-25: "the snoozed state should be level triggered, not
event triggered, such that whenever I am in the car, it's unsnoozed, and
whenever I'm not in the car, it's snoozed."

`car_bluetooth` is the phone's own account of one thing: whether one of
the owner's cars is connected to it over Bluetooth. The pad writes it
(car.luau, `report`) as a row of its device database, `presence_report`
(context, source, state, since, confidence, signal), and the service copies
the row into the store as a fact named for the phone, `car_bluetooth:<device
id>` (`takePresenceReports`): two phones never write one row. A pad may
speak only of what a pad can see (`padSources`): a row of any other source
or context is not taken, so no pad can say the owner is at the Mac. A phone
that is no longer paired has its fact deleted with it.

| State | Signal | When | Confidence |
|---|---|---|---|
| `present` | `bluetooth` | A device that counts as one of the owner's cars is connected (car mode's own rule for which devices those are: a car stereo by its Bluetooth class, a list the Mac named, the owner's switches in Settings). | 0.9 |
| `away` | `disconnected` | None has been for 30 s (car mode's grace period: a connection that drops for a moment does not put the cards away and bring them back). At once at the app's start, if none is connected then. | 0.6 |
| `unknown` | `unreadable` | Bluetooth could not be read when the app started (no "Nearby devices" permission, the adapter off) and no car has connected since. It keeps no card back. | 0 |

"In the car" is the Bluetooth connection alone, not car mode: car mode
also wants the wireless charger, and the owner is in the car with the phone
in a pocket too. Car mode entered by hand with no car connected is not
being in a car.

Away is the weaker claim on purpose. A phone left at home, or with its
Bluetooth off, says `away` at 0.6 while another phone in the car says
`present` at 0.9, and the surest claim holds: one phone in the car is
enough, and the card sleeps only when every phone that speaks says away.

**What it costs.** Nothing is polled and no wake lock is taken. The row
follows the two broadcasts car mode already listens for (a Bluetooth device
connected, disconnected) and one read of the connections when the app
starts. While connected, the phone renews a three-minute presence lease
once a minute. Renewal preserves when the stay started. The disconnect
grace period is 30 seconds.

**Where it is wrong.**

- Says present, owner not in the car: the phone is within the car's
  Bluetooth reach while the car is awake with someone else in it or nobody
  (a partner driving off from the garage, until out of range; the car woken
  from an app while the phone is nearby); a device the owner switched on in
  Settings as a car that is not one. The card is shown when it need not
  be, which is the visible failure.
- Says away, owner in the car: the phone's Bluetooth is off, or the car
  connected to another phone and not this one; the app was not running when
  the car connected (it reads the connections when it next starts); the
  phone has no network (the fact arrives when it has; the car screen's own
  cue needs none, below). A phone that cannot read Bluetooth at all says
  unknown, not away.
- A phone that falls silent stops contributing its positive claim when
  the lease expires. Another phone's away claim can then take effect.

The Tesla feed (`car_fact`, the gear) is not read for this yet: it could
confirm the fact or say `away` for that car, and cannot by itself say the
owner is the one in it.

## Cards that need the owner somewhere

A topic takes `"needs_presence": "mac"` or `"car"` in the topic file (the
Overseer's `scripts/record.cjs`). It is a request like `snooze_until_resolved`, of
kind `needs_presence`, answered by the same engine (holds.md):

- while the context's row says `away`, the topic has a hold with no time
  to wake at. The snoozed list says the hold's reason, "until you're at
  the Mac";
- when the row says `present` the hold is lifted, the pad raises the card's
  alert as for any snooze ending (a closed app is woken, wake.md), and the
  open card says "Here because you're at the Mac";
- and it comes to them (topics.luau, "Arrivals"): it goes to the front of
  the strip until they next choose a topic, and it comes up on the screen.
  Not over a card they opened themselves (theirs stays, and this one is
  beside it), not after a quiet spell alone (they may never have left, and
  it would pop up after every pause), and not where the pad hears of it
  more than ten minutes late. When a sleeping card leaves the screen,
  nothing else comes up in its place. The owner, 2026-12-25: "Locking the
  Mac dismisses the card. But apparently it's supposed to bring the card
  back when I unlock it, and I haven't seen that happen once yet." What had
  happened: the lock took the card, the next waiting card opened by itself
  in its place, and the returning card then found the screen taken.
  `presence_arrival_test.mjs` runs the pad over the rows the service gives
  from the facts (`TestPresenceArrivalRowsGivenToAPad`);
- when the owner leaves it is snoozed again, and so on for as long as the
  request stands: it is the context's state that holds the card, not their
  arriving once;
- for the car the words are "until you're in the car" and "Here because
  you're in the car";
- **Wake** on a pad ends the wait for good, as for any Overseer snooze;
- the card the owner has open is not taken from under them for going
  quiet: an away that is only `idle` leaves it where it is. Locking the
  screen, or the display going off, takes it like any other, to the
  snoozed list with "until you're at the Mac". The owner, 2026-12-25,
  locked the Mac with the card open on the Fold and it stayed: "open" is
  the last card tapped on any pad, however long ago, so it cannot stand
  for "they are looking at it now";
- with a `snooze_until` as well, the card comes back at the first of the
  two: the time is a deadline;
- a context nothing reports (a mistyped one, a Mac that cannot be read) is
  `unknown`, which keeps no card back. Failing towards showing the card is
  the visible failure.

## Cards for where the owner is, at the front

The owner: "Can we auto-advance cards that are relevant to when I'm at the
Mac?" While a context's row has a current `present` lease, the pad stands these at the front
of its strip (topics.luau, `here_cards`):

- every card whose `needs_presence` is that context;
- at the Mac, also a card with no tag whose detail, or a question's detail,
  holds a shell block (`sh`, `bash`, `zsh`, `shell`, marked `run`,
  `type-only` or not at all). Each block is tracked by topic, question,
  position, and digest. A confirmed successful run or Done settles that
  block across pads. Answered questions leave the count.

The open card stays first, so a card the owner picked by hand is not passed.
Then come the cards just back, then these (those that need the owner first),
then the rest as before. The order is read from the presence and topic rows
on each build, so picking another card does not end it, and it ends when the
context stops saying `present` or its lease expires, even on a disconnected
pad. A pressed chip keeps its place until the touch ends. The ranking applies
to the strip. Automatic opening and the snooze picker use the ordinary topic
order, and an arrival respects a hand selection while its panel is hidden.

## In the car: things to check here

The owner, 2026-12-25: "some kind of a clear visual notification in Car
mode that conveys the notion, 'Hey, there's some stuff we need to pay
attention to right now,' and it should be limited to things that are
relevant to my presence in the car."

While the car screen is up (car.luau) and one or more cards are for the
car, the screen has one more thing on it: a button under the state,
"2 things to check here". The big word is still the state and still the
only thing that changes with what Jevons is doing; the button stands for
as long as there is such a card (it is not what just happened, so it is
not the aside and does not fade), and is absent when there is none.

- **Which cards.** Those whose topic says `needs_presence: "car"`, not
  done, not put away by the owner until a time, and not waiting for another
  card. Never any other card. It is read from the phone's own replica, so
  it shows with no network, and whether or not the service has yet heard
  that the car connected.
- **One tap** lists them by name, large, with "Back". The list goes by
  itself after 30 s, and at once when Jevons starts listening, thinking or
  speaking. The names are not buttons: a card is read when parked.
- **One spoken command**, "Hey Jevons, what's here" (also "what's to
  check", "car checks"), has them said in one sentence: "2 things to check
  in the car: Car screen and Driver's seat mic."
- **Without driving:** `[[car/here]]` shows the car screen as it stands in
  a car, with the cue and the real cards, car mode off. As `car/preview`,
  nothing else is as in the car: the microphone and the phone's sleep are
  left alone, nothing is written, and no card is woken.

## A spoken reminder on getting into the car (chime built, sentence not)

The owner, 2026-12-25: "some sort of a preemptive proactive voice prompt
that comes from you when I get in the car to remind me of the things that
we planned to test ... It could be tricky to get proactive voice to work
cleanly and unobtrusively."

Jevons speaking unasked is new: today every word it says aloud answers
something the owner said. The design is to make the one exception small
enough that it cannot be a nuisance, and to give it away entirely whenever
anything else wants the owner's ears.

**What it says.** One sentence, at most, and never a question: "Two things
to check while you're here: car screen, and the driver's seat mic." Names
only (the cards' badges, which the owner chose to be short), two at most;
with more, the count alone ("Five things to check here."). Then nothing:
the microphone is not opened, no answer is waited for. The cue on the
screen stays, and "what's here" says it again when asked.

**When it may speak.** All of these, or it stays silent:

- the car context has just become present after being away for ten
  minutes or more (an arrival, not a reconnection), and it has not spoken
  for this presence (below);
- car mode is on: the phone is on the charger, the car has the audio, and
  Jevons's voice is already expected there. In a pocket it says nothing;
- at least one card is for the car (the same list as the cue);
- ten seconds have passed since car mode came up (the car's own chimes,
  and the play/pause a car sends as it connects: KEY_SETTLE);
- Jevons is idle: not listening, thinking, speaking, nor owed a reply;
- the speaker is on (the owner's mute, `output_mute`, silences this too);
- the audio is free. It asks for the audio as a reply does
  (`gain_transient_may_duck`), so music ducks under it. It speaks only
  when it is given.

**Never** during a call (the microphone is elsewhere, the audio mode is a
call's), and never over a navigation prompt: if another app holds the
audio, or takes it mid-sentence, the sentence stops at once (`voice.yield`,
as for a reply) and is **not** said again from its start, unlike a reply:
a reminder cut off is dropped. If the audio is not free it waits for a
quiet moment for up to two minutes, then gives up for this drive. The cue
is still on the screen.

**How to suppress it.**

- Any way a reply is stopped stops it: "stop", the wheel's pause or next.
  Stopped, it is done for this drive.
- "Not now" or "don't remind me" while it speaks or just after: the first
  ends it for this drive, the second turns the setting off.
- A setting, Settings > Hands-free > Car mode: "Say what's waiting when I
  get in" (off, a chime, a sentence).
- A card said on three arrivals with nothing done about it is not named
  again (the count is, and the cue): the reminder must not become the
  sound of getting in.
- With someone else in the car the names are heard by them. Jevons cannot
  tell; the chime setting is for that.

**It is state, not an event.** "Said" is a fact on the phone's own
database keyed by the presence it was said for (the `since` of the present
row), so a bundle reload, an app restart or a Bluetooth blip mid-drive
does not say it twice, and nothing is queued: on any change the pad asks
"is there a presence I have not spoken for, and may I speak now?".

**Step 1, as built** (carchime.luau). An arrival is a row of the phone's
own database, `car_arrival`, keyed by the `since` of the present report and
written by car.luau only when the report before it said away for ten minutes
or more. The chime sounds once for it, ten seconds after car mode comes up,
if Jevons is on screen and idle, nothing is owed, no call or navigation
prompt is sounding (`playing` in `host.facts("audio")`; a host from before
it sees calls only, by the audio mode) and the audio is given. Otherwise it
waits two minutes from car mode coming up, then gives up for this stay. Cut
off, it is not said again. The arrival's own cards for the car are posted on
a silent channel; while car mode is not up they wait twenty seconds and then
alert as ever. The setting is `jevonsCarReminder` (off, chime; default
chime), one of the owner's on every device, under Settings > Hands-free >
Car mode. `[[car/here]]` says in words what arriving would do. A topic's
alert that the service pushes to a closed app is not folded.

**Recommendation.** Build it in two steps, each behind the setting.
First the chime: one short, soft sound as the cue appears on arriving
(sounds.luau has the means), with the per-card alerts of that arrival
folded into it, so getting in with three cards is one sound and not three
buzzes. It carries no words, so it cannot leak a card's name to a
passenger, collide with a navigation sentence, or be wrong in an
embarrassing way, and it tells the owner the one thing they need: look at
the screen, there is something for here. Then the sentence, as designed
above, once the chime has been lived with for a week and the owner still
wants words. Not the sentence first: the conditions above are all
individually checkable, but the cost of one wrong utterance in the car
(over a call, with a passenger, every single morning) is much higher than
the cost of a missed one, and the cue plus "what's here" already gives the
words on demand.

## Steps that start when the owner arrives

Some waiting steps need the owner only to watch. `jevons presence --wait
4h --fresh 2m && step` (and the `presence` MCP tool with `wait_seconds`)
waits for the owner to sit down and then lets the step run; an owner who
does not come fails the command, so the step does not run. Run it as a cv
job so the wait survives the agent's turn.

Presence starts nothing that is the owner's to decide: credentials, sudo,
spending, a message to anyone else. Those are cards with `needs_presence`,
which presence only brings back.

## The other sources (not built)

Every one is a writer of its own `presence_fact` rows. A pad source writes
a device-side table (a row the device writes for its own id, as every pad
fact), and the service copies it into the store with the device in the
source's name. Nothing below needs a new channel.

| Context | Source and signal on this hardware | Costs | What the owner does |
|---|---|---|---|
| `car:<car>` | Which car: the same connection as `car` (built, above), told apart by the bonded device. Android Auto being connected says the same. | No polling: Android broadcasts the connection. | Once a car: with the phone connected to it, say "this is my car" so the bonded device has a name. |
| `car:<tesla>` | The Tesla feed the service already keeps (`car_fact`, tesla.md): the car's gear. It says the car is in use, not that the owner is the one in it, so it may confirm the Bluetooth fact and may say `away`; alone it does not say `present`. | None: the rows already arrive. | Nothing more than the pairing in tesla.md. |
| `driving` | Android's activity recognition transitions (in a vehicle, entered and left), which RegionWatch.java already subscribes to for practice. Confirmed by `car:<car>` when a known car is connected. | The transitions API is batched by the system and made for all-day use. | "Physical activity" permission, already asked for by practice. |
| `home`, `work`, `work_parking` | Geofences on the Fold from its own location, judged on the device (geofence.luau, practice.md): the phone writes only `present` or `away` for a place it has a name for. No position, track or address leaves the phone. | A system geofence is serviced by Google Play services; the phone samples finely only near a boundary. | Stand in each place once and say "this is home", "this is my work parking" (practice.md), and allow precise location all the time. |

Where the owner is, is theirs. The `presence` socket operation answers
only for `mac`, which any program on this Mac could read for itself; no
agent is told any other context, and no log line or notice names one that
a source on a phone reported (`logPresence` says the Mac's changes only;
`jevons why` withholds the facts of any other context). An agent that asks
for a card to wait for the car can see that the card is asleep or back,
which is what it asked to be told. The facts about the owner's employer (`work`,
`work_parking`) stay on the owner's devices and this Mac: they are in the
presence store and the pads' replicas, and nowhere a provider, T3 or the
relay sees.

Would a geofence add to the Mac's own signal? Not to `present`: being at
home is not being at the keyboard. It could say `away` sooner, in the five
minutes after the owner walks out with the Mac unlocked; the car's
Bluetooth would say it more surely.
