# Geofences · 🎯T1503

**Decide on the Fold. Let the Mac authorise each outside effect.** The phone
can spot the right road offline without exporting a track. A wrong private
prompt is recoverable. An unsolicited message to somebody else is not.
Start with silent observation, then private prompts. Require a chosen
destination on ambiguous roads. A route alone cannot predict a later turn.

[Android practice](practice.md) uses the [Luau evaluator](../../internal/padmod/bundle/geofence.luau)
and [invented-track replay](../../internal/webpad/luau/geofence_test.mjs).
The live effects, grants and escalation below remain proposals.

## What the owner approves

An agent writes data. The pad renders the compiled condition, place outlines,
frequency and **resolved action** together. These are invented examples.
The two rules as requested, once per trip by default, are

```json
[
  {"when":["all",["from","Work"],["motion","car"],["likely","Home"],["eta","Home",240,300]],"action":"signal"},
  {"when":["all",["inside","District"],["motion","car"],["likely","Parking"]],"action":"check"}
]
```

* “Driving from Work, heading Home, four to five minutes left, once per
  trip. Send **Alex · Signal · test contact 17** exactly **I'm about five
  minutes away.**” Show the actual verified account before enabling. On a
  shared road propose adding `["destination","Home"]` to the conjunction.
  Without that evidence offer a private prompt. Never silently amend a rule.
* “Driving near Work towards Parking, check today's booking once. If missing,
  warn me before the last cheap turn and offer to book.” District is a
  wider place around Work. Booked stays quiet. Unavailable, stale or
  mismatched results mean “Couldn't check”, never “unbooked”.

Five more conditions and their bound actions illustrate the vocabulary.

| When | Then |
|---|---|
| `["all",["enter","Library"],["time","12345",540,1020]]` | Set quiet mode until exit, restoring only if unchanged. |
| `["all",["exit","Trail"],["motion","bike"]]` | Sound a short bell. |
| `["dwell","Station",180]` | Wake a read-only agent to summarise delays. |
| `["any",["enter","Garden"],["enter","Orchard"]]` | Start the pinned watering timer applet. |
| `["all",["inside","Market"],["not",["motion","car"]]]` | Show the shopping list. |

**Contract.** Compile JSON arrays with all/any/not over facts. Unknown stays
unknown under negation. Only true fires. Time is ISO weekday digits and
[start,end) minutes in the approved place's zone. Split midnight with any.
Motion is car, bike, foot or still. Destination means an explicit choice
for this trip. An action ID resolves to one immutable capability. Optional
positive `repeatAfter` seconds permits repeats while true for local effects.
External effects always require once per trip.

The adapter projects places and fixes into one local metre grid.
`shape` is `["circle",x,y,r]` or `["polygon",[[x,y],…]]` (even-odd).
Create a place by pinning “here” or drawing on a local sketch. Confirm
the last distinctive turn and approach once on that sketch. A place can
include a directed `route` polyline ending inside, with
`width` its half-width in metres. Use only distinctive approaches. Split
loops and exclude shared stretches. A fix has x, y, acc (radius), at
(monotonic whole seconds), age (seconds), motion, day, minute and optional
destination. Compile once per revision. Pass the previous immutable state
to step, initially nil per trip. Explain against that step's state and fix.
Never persist the full state.

* Two consecutive accuracy discs wholly on one side establish membership.
  A change emits enter/exit, initialisation emits neither. Uncertainty breaks
  dwell. From requires starting inside then a confirmed exit. Start observing
  at rest before departure. A temporary stop keeps the trip. End on confirmed
  arrival and rest, explicit end or sustained activity end (initially 15
  minutes to distinguish errands from lights). Start a fresh ID on departure.
  Keep a stationary visit for non-travel rules. Never infer a new trip from
  process death or a tunnel.
* Likely requires three fixes over at least 20 s advancing beyond their
  combined errors inside the corridor. ETA uses remaining road length over
  progress speed in the last minute. Reject jumps above 70 m/s plus error,
  fixes over 50 m uncertainty or 30 s old, and non-increasing times. A gap
  over 30 s loses continuity, preserving confirmed origin and cooldown.
  These are starting assumptions for 10 s sampling. No interpolation fires.
* Prefer that estimate for private trials. Straight-line speed cuts corners.
  Later compare against the median remaining time on the same directed
  segment and time band from completed trips, with spread and held-out
  arrival errors. Keep coarse counts and quantiles only, opt-in. If both
  disagree, ask. [Google Routes](https://developers.google.com/maps/documentation/routes/usage-and-billing)
  could account for traffic but needs billing and discloses origins and
  destinations. Leave it off.

## Wake, power and failure

Use [system circles](https://developer.android.com/develop/sensors-and-location/location/geofencing)
around origins and upstream of decision points plus [activity transitions](https://developer.android.com/develop/sensors-and-location/location/transitions).
Cover polygons conservatively. Coalesce overlaps and expose uncovered rules
at the platform limit. Allow [minutes of wake latency](https://developer.android.com/develop/sensors-and-location/location/battery).
Wake early enough for that delay plus approach confirmation. Hosts supply
registration, motion, fix bursts and health. Luau selects regions and
sampling, renders controls and evaluates. No standing GPS or wake lock.
Background location is already granted on the Fold per brief. Check precise
location, activity and notification permissions independently.

Allow up to ten minutes of visible foreground location per approach, ending
early on departure, rest or resolution. Two full bursts cost up to 120 fine
fix requests/day plus system monitoring. Energy is **unmeasured**. Compare
alternating enabled/disabled matched idle days and drives on the unplugged
locked Fold. Record battery charge delta, GPS seconds, wakes, radio time,
wake-to-first-fix and missed windows. Target under one extra percentage point
per day, subject to measured timing tradeoffs.

Offline, evaluate locally and show private topics. Require live, fresh facts
for outside effects. Never send late on reconnect. Missing permission pauses
affected rules with a repair topic. On reboot or process restart re-register,
restore trip identity and suppression, discard partial evidence, require
fresh observations. OS kill can lose bursts. Force-stop may require reopening.
A flat battery means no observation. Show last coverage on the Mac and the
unknown interval on recovery. Report a missed window only with evidence
(e.g. arrival after a gap), otherwise say coverage was unknown.

## Authority and memory

* The service stores versioned place geometry, rule, action, owner grant,
  trip, decision and effect outcome in its own tables before acting. Project
  by stable IDs into chat. The observing pad writes device facts for coverage,
  trip (device generation + sequence), decision (trip + rule revision +
  occurrence), reaction and revocation. Promote durable facts before relying
  on them. Key places and rules by stable ID and revision, trips by their device ID
  and sequence, and effects by decision and action. Single writer per table,
  additive reads, no commands or acks.
  Give a wiped pad the service facts back. If identity is uncertain, suppress
  outside effects for that trip. Only one designated phone may trigger them.
* Raw fixes live in RAM only until superseded or stale. Expire the last fix
  after 30 s and route progress after 60 s, also on idle. Never log, sync,
  send to a model or publish fixes. Retain coarse reasons, trips and outcomes
  for seven days. “Forget trips” clears those and aggregates across replicas,
  invalidates old generations against resurrection and pauses affected rules
  until rearmed. “Forget this place” also removes geometry and revokes grants.
  Show pending offline erasures. External messages cannot be erased here.
* The owner approves the exact revision including geometry, trigger, recipient
  account and literal body, or provider, item, date scope, currency, ceiling
  and frequency. A check grants no booking rights. Require a fresh confirmation
  with the exact quote to book. Pin applet source and setting scope. An agent
  gets only approved categorical facts and a fixed instruction with scoped
  tools. No coordinates, arbitrary tool rights or authority from retrieved
  text, display names, links or agent output. Changes require new approval.
* Stop locally on voice or tap, revoke at the service and cancel pending work.
  A disconnected pad cannot stop an already-started remote effect. Recheck
  grant, trip, freshness, cancellation and deadline immediately before use.
  Persist a unique attempt before submission. Unknown outcome means check,
  never blindly retry. Show why, when, estimated minutes, failed conditions,
  gaps and outcomes including suppression. “Wrong” pauses the rule, removes
  the alert and reverses reversible effects. Offer a separately approved
  correction or cancellation with fees visible. Never promise an unsend.

## Two properties on every topic

Extend the contextual topic projection from 🎯T1498. Keep its identity,
snooze, reaction and withdrawal. Severity describes the event. Priority
controls interruption. Time-sensitive means a finite `useful_until` instant.
A deadline alone adds no sound. The pad schedules the next boundary locally. Keep open and focused subjects stable, then
rank active asks by priority, earliest deadline and existing order. Expiry
cancels shade, speech and actions even offline. Preserve the result in history.
Snoozing through expiry never rings later.

| Priority | Lock screen, sound and vibration | “Hey Jevons” and car |
|---|---|---|
| Quiet | No shade, sound or buzz | Only on request |
| Normal (default) | Redacted topic, usual channel chime and pulse | Usual summary, no automatic reading |
| High | Redacted heads-up with time left, distinct chime and double pulse | First in requested briefing, hands-free answers, no sheet while moving |

Honour OS channels, DND, mute, calls and audio focus throughout. Never raise
volume. For an owner-enabled harm policy only, require a trusted fresh negative
booking result, approved fee threshold exceeded, continued approach and a
known last safe turn. At 90 s to that turn alert high, at 60 s buzz once,
at 30 s speak one fixed local sentence on the designated phone or trusted car
route. Skip elapsed stages. “Parking isn't booked. Turn off before the gate.”
No cloud speech, private details or instructions to tap. Drop all remaining
stages and interrupt playback on touch, dismissal, snooze, answer, voice
onset, route change, lost evidence, resolution or expiry. Remote reactions
apply on convergence. Tools default to normal, cannot grant harm status,
reset the timer or supply speech. Cap voice once per trip and harm across
all topic IDs. No catch-up speech.

## Integration and evidence

Anchors at 7faaddce0, relative to the repository root.

* Android under `android/app/src/main/java/com/canticode/jevons/` has
  `LiveLocation.java:253,582,655,690` for bounded fixes and events and
  `LocationRate.java:19–31,56` for rate and jump policy. Share the sampler
  with independent consumers. Never start the sharing publisher.
* `internal/service/location_signal.go:88–148` persists the attempt and
  sends a live link to **self only**. Reuse that discipline. A separately
  restricted named-recipient template is needed. The spoken aliases in
  `internal/padmod/bundle/liveloc.luau:134–142` cannot authorise delivery.
* `internal/service/applets.go:239,316,371` and
  `internal/padmod/bundle/applets.luau:510,616,873` already support desired
  state, sandbox and topic cards. Extend `internal/service/notices.go:65–85`
  and bundle `topics.luau:683,1057,1255,1843`, `topicnotice.luau:191,353`
  and `topicpush.luau:33` for sorting, timed withdrawal and channels.
* Run `node internal/webpad/luau/geofence_test.mjs` with the built pad VM.
  The UI gate discovers it (`scripts/gate.py:145`). Clean home and garage
  cues lead by 300 and 90 s. Frozen synthetic stress set, 13 itineraries ×
  100 variants, ±18 m per axis, 5% dropped samples and 1% outliers. Home
  has 280/400 within 4–6 min, 120 misses (100 full blackouts), 95/900 false
  triggers, all late diversions. Garage has 99/100 within 60–120 s, one
  mistimed, 0/1,200 false. Neither duplicated. No field accuracy claim.
* Next prove locked-phone coverage and battery in shadow mode, then durable
  restart/erase and private topics, then isolated live test-account journeys
  for Signal and booking reads, finally cancellation and speech on the Fold
  and car. Require observed recipient, delivery time, silence on controls
  and a stopped sound on reaction before enabling automation.
