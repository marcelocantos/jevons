# Private practice on Android · 🎯T1503

Only observation is available. No address lookup, recipient, booking provider,
speech, message body, purchase authority or live switch exists in this feature.
Never send a real location or route to an agent. Never put one in a chat,
command line, log, screenshot, repository or example.

## Owner

On the observing phone, dictate or type “this is home”, “this is my work
parking” or “save this place as orchard” and submit. Use a short alias.
The phone consumes those exact phrases locally at submission. Existing
dictation and draft handling still apply. Use neutral aliases. The phone
needs a fresh fix with at most 50 m reported uncertainty. It rounds the
centre to thousandths of a degree and uses a 200 m circle. Allow precise
location, location all the time, physical activity and notifications in
Android app settings, and turn on Google Location Accuracy. Android shows a quiet sampling indicator.

Open **Practice** in the topic strip. A rule shows its condition, current
watch status, latest decision, observed arrival if available, earlier trips
and feedback. The decision time is when the phone judged the condition.
Arrival means the second clear inside observation, not parking or opening
a door. A wrong vote pauses the rule. Use Resume to restart. “Stop
practice” pauses all rules. “Forget trips” removes the history and pauses
rules. Keep the phone paired until the service has seen the erasure.
A missing result is not a successful prediction. While a rule says Watching,
a period with no decision is unknown coverage. Fine sampling is bounded
each local day: a motion wake or a recheck stops at 80 fixes, and the last
40 are kept for a circle crossing, so a busy morning cannot take the evening
arrival. The topic says which is paused. Naming a place is never refused.
Closing the app leaves the circles with Play services so a crossing can still
start it; pausing, forgetting, removing a place, unpairing, turning chat off
or a refused pairing removes them. When Play says the circles are not
available, the card says to turn on location accuracy.
**Remove** beside a saved place erases its position from the phone and the
service. Tap **Report a missed trip**
when Android never woke the app. Review misses alongside votes before considering any change of authority.

## Agent

Use the local service's private home and same-user socket. Pass exactly
one JSON object to `jevons practice` on stdin. Use the exact paired device
name. Do not paste private inputs into a shell or log its output. For
places prefer the owner's on-phone pin. Otherwise let the owner supply
the private definition through redirected input. These examples describe
an invented island in open water.

```json
{"op":"place","device":"Test","name":"Island","place":{"north":0,"east":0,"radius":300,"route":[[-6000,0],[-3000,0],[0,0]],"width":100}}
```

North and east are **integer thousandths of degrees**, radius is metres
(100–50000). The optional approach contains 2–128 distinct consecutive
[east, north] offsets in metres from the rounded centre, ending inside.
Width is the half-width in metres. Supply a distinctive final approach,
never recorded fixes. Do not invent an approach for a real place. A new
definition with the same name replaces the previous one.

```json
{"op":"rule","device":"Test","name":"Arrival","rule":{"when":["all",["motion","car"],["likely","Island"],["eta","Island",240,300]],"action":"signal"}}
```

The command checks references and returns the condition in words. Read
it back privately. Use `signal` to practise a message and `check` to
practise a booking check. Both fire at most once per trip. Use the
[predicate grammar](geofences.md), including at least one place.
Times use the phone's local zone. Split midnight ranges. Dwell must be
shorter than the ten-minute burst. Place IDs are case-sensitive ASCII
letters, digits, underscores and hyphens beginning with a letter. Spoken
pins use lowercase and replace spaces with underscores.

```json
{"op":"forget","device":"Test"}
```

This clears history for that paired name and pauses existing rules.
It preserves definitions. A disconnected phone receives the change at
the next sync. Delay rearming until then.

## Limits and verification

Service-owned practice_fact rows in owner.db project into each matching
chat master. The device's practice_observation rows supply pins, coverage,
day counts, coarse membership, trip identity, decisions, feedback, pauses
and the last erasure. Places, rules, pauses and the erasure survive history
collection. The service sweeps at startup and once per minute. Device
collection occurs when practice refreshes. An offline or powered-off
device can still hold old rows until it runs and converges. This is logical
deletion, not secure overwriting of storage. Exact samples never enter
these tables. No app-managed side file is needed. Android and Google Play
services hold registered system circles and motion subscriptions.

Run `cv -d -wait -label practice practice-lab` for the isolated Android
journey. Only a real locked wake counts. A manual rearm is a separate
control. Run `cv -d -wait -label practice-gate gate` on a clean commit
for the full project gate. See the design for the invented-track replay
and the field protocol. Do not authorise effects from emulator evidence.
