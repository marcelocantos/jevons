# A note to the owner's wife at five minutes from home

The owner, from the car on 2026-12-22: "If I can send my wife a note to say
when I'm 5 minutes from home, that'd be awesome."

## What the owner does

On the phone, typed or after "Hey Jevons":

- "Tell my wife when I'm 5 minutes from home." Also "let my wife know…",
  "text / message / notify my wife…", "send my wife a note to say…",
  "…when I'm five minutes away", "…when I'm nearly home", and the clause
  first ("When I'm 5 minutes from home, tell my wife"). The whole of the
  words must be the phrase. Anything said beside it is a message to the
  agent, and starts nothing. `nearhome_test.mjs` holds the list.
- "Don't tell my wife", "cancel the note to my wife", or **Don't tell her**
  under the topic on any device, calls it off.
- Another number of minutes is refused in words. Only five exists.

The pad says "Your wife will be told when you are about 5 minutes from
home." A topic, **Note to your wife**, shows the exact words she will get.
When the note has gone the pad says so and the topic becomes **Your wife
was told**. If it did not go, the topic says why, and so does a notice on
the phone that stays until dismissed.

She gets one Signal message, from the owner's own account:

> I am about 5 minutes from home.

With `near_home_name` in the service's config the note names the owner
instead ("Sam is about 5 minutes from home."). The Signal sender must hold
the same words, since it refuses a request whose hash of them differs. No
position, no link, and no words of the owner's.

A watch is for this drive. It ends when the note goes, when the owner
arrives without it going, when it is called off, or four hours after the
words. The words are needed again for the next drive. At most three notes
go in any 24 hours.

Home is the place the owner named with "This is home" (practice.md). With
no home named, the words start nothing and the pad says what to say.

## Facts

| Fact | Table | Written by | Keyed by |
|---|---|---|---|
| This phone is watching for home, until when | `near_home_watch` (device) | the phone, on the owner's words | the watch's id, 22 random characters |
| How the watch ended: `near`, `cancelled`, `arrived`, `home`, `expired`, `interrupted`, `blocked` | `near_home_end` (device) | the phone; any device for `cancelled` | the watch's id, once |
| The watch as every device sees it: her words, whether it ended and why, whether the note went | `near_home_note` (chat) | the Mac service | the watch's id |

The service keeps its own record in `near-home.json` beside
`location-shares.json`. The device rows are a statement, not a request in a
queue: the first statement of a watch stands, the first end stands, and a
row that arrives twice changes nothing. The phone writes no position, and
none leaves it.

## Who can make a note go

Only this chain, each link checked where it is held:

1. **The owner's words on a pad that can watch** (`nearhome.luau`,
   `M.take`, called from the composer's send and from "Hey Jevons"). No
   button, topic, applet, agent tool or Mac command starts a watch.
2. **A `near_home_watch` row from the configured phone**
   (`Config.LocationDevice`, the same rule as the live share with her). A
   watch from any other device is recorded as refused and can never send.
3. **A `near_home_end` row saying `near`, from that same phone**, for a
   watch that has not ended, within two minutes of the time it states. A
   late one is not sent: a note saying "5 minutes" twenty minutes on is
   worse than none.
4. **The service's count**: three in 24 hours, recorded on disk before the
   sender is called, so a crash cannot cause a second.
5. **The Signal sender** (a local helper outside this repository): the owner's one-time approval
   of her at the Mac must include this note; it sends its own compiled
   words and refuses a request whose hash of the words differs from them;
   one note per watch id; three in 24 hours by its own audit log.

The request carries no text: `{"template":"near_home","recipient":"wife",
"id":…,"words_sha256":…}`. The service's copy of the words is only what
the owner is shown.

At arming the service asks the sender whether it would send (`"check":
true`, which sends and records nothing). If she has not been chosen, the
topic says so then, not at the moment she should have been told.

What this does not stop is the sender's own residual: any process running
as the owner's user on the Mac can ask the sender for the fixed note, up
to its limit (the residual already recorded for the live link).

## Judging five minutes

`nearing.luau`, pure, replayed by `nearing_test.mjs`.

There is no route. A driving-route time would need a routing service: new
credentials, a bill, and the owner's position and home sent to a third
party on every drive (geofences.md ruled that out for the same reasons).
So the time left is estimated from fixes alone:

    time left = last 1.5 km at no more than 9 m/s
              + the 3 km before that at no more than 12 m/s
              + anything further at the closing speed

Closing speed is how fast the straight-line distance to home has shrunk
over the last 100 seconds, stops included. The two caps are a town: nobody
arrives at motorway speed, and a motorway's exit is followed by lights.

- **A red light** closes no distance, so the time left grows while the car
  waits. Nothing is sent while stopped.
- **A detour** opens distance. No closing speed, no estimate.
- **GPS noise**: progress must exceed the two fixes' own error radii; the
  speed is the middle of three baselines, so one wild fix is outvoted; a
  fix that could not have been driven to is set aside; two fixes in a row
  must agree before anything is said; a fix worse than 150 m is not judged
  by at all.
- **Home** is inside the place's radius (200 m). Arriving ends the watch
  with nothing sent.

Fixes come from `host.fix_watch(seconds, every)`, a host primitive that
only delivers fixes at the rate asked. The estimator asks for a fix every
two minutes when far, tightening to every 10 seconds near the five-minute
line; parked near home it looks every 30. At 30 seconds or more Android is
asked for balanced power (Wi-Fi and masts), under that for GPS. The watch
runs in a foreground service with the "Checking location" notice, and
stops when the watch ends.

### Invented drives

Sixty seeded days of each, the estimator given only noisy fixes at the
times it asked for them. "Minutes still to drive" is the truth of the
invented drive at the moment she would be told.

    commute, lights: told on 60/60 days; minutes still to drive when told: least 3.9, middle 5.3, most 7.2; 58/60 within 3.5 to 6.5; about 25 fixes a drive
    motorway then streets: told on 60/60 days; minutes still to drive when told: least 3.0, middle 5.3, most 6.8; 55/60 within 3.5 to 6.5; about 22 fixes a drive
    commute, poor GPS: told on 60/60 days; minutes still to drive when told: least 3.8, middle 5.1, most 7.3; 55/60 within 3.5 to 6.5; about 23 fixes a drive
    motorway, far looks from masts: told on 60/60 days; minutes still to drive when told: least 3.5, middle 5.2, most 6.4; 59/60 within 3.5 to 6.5; about 22 fixes a drive
    red light at five minutes: told on 60/60 days; minutes still to drive when told: least 3.8, middle 4.2, most 4.3; 60/60 within 3.5 to 6.5; about 29 fixes a drive
    detour to the shops: told on 60/60 days; minutes still to drive when told: least 3.9, middle 4.9, most 6.0; 60/60 within 3.5 to 6.5; about 43 fixes a drive
    parked nearby, then home: told on 60/60 days; minutes still to drive when told: least 3.0, middle 3.2, most 3.5; 1/60 within 3.5 to 6.5; about 74 fixes a drive
    tunnel: told on 60/60 days; minutes still to drive when told: least 4.2, middle 5.3, most 6.3; 60/60 within 3.5 to 6.5; about 21 fixes a drive
    asked when nearly home: told on 60/60 days; minutes still to drive when told: least 1.7, middle 2.2, most 2.2; 0/60 within 3.5 to 6.5; about 7 fixes a drive
    walking home: told on 60/60 days; minutes still to drive when told: least 4.3, middle 4.8, most 5.1; 60/60 within 3.5 to 6.5; about 116 fixes a drive
    asked at home: told on 0/60 days
    driving away: told on 0/60 days
    parked 3 km away: told on 0/60 days
    passing 9 km away: told on 0/60 days
    passing 2.5 km from home on a motorway, not going home: told on 60/60 days (a known limit)
    nearing_test: ok

Parked two kilometres from home, and asked two minutes from home, the note
goes as soon as the owner is seen to be on the way: there are not five
minutes left to give.

On a private emulator (`make android-near-home-lab`), with its GPS moved
along an invented road and a stand-in for the sender, the note was asked
for once, with 4.3 minutes of the road left.

### What it cannot do

- **It does not know the road.** A motorway that passes within about 3 km
  of home on the way to somewhere else looks like the way home, and the
  note goes (last line of the replay). The owner arms a watch for a drive
  home, so this needs a drive past home with the watch still on.
- **The roads above are invented.** No drive of the owner's has been
  replayed. A commute with long stretches slower or faster than the caps
  will be told early or late by the difference.
- **Home is kept to a thousandth of a degree** (about 100 m), as practice
  keeps every place.
- **Battery is not measured.** A watch left on while parked near home for
  hours takes a fix every 30 seconds until it lapses.
- **The phone must reach the Mac** within two minutes of the moment. If it
  cannot, she is not told and the pad says the Mac did not answer.
