# Review mode

A test build of an app walks its reviewer through the app's review checklist,
a step at a time, by a small pill on its screen. **Spyder conducts it.** The
checklist, the facts, the machine's pass over the steps it can judge, the one
lock on a phone's sound and the rule about the owner's own phone are all
Spyder's (its `docs/review.md`; `spyder review --help`). Jevons held the
conductor until 2026-12-26 (`internal/review`, `jevons review`), and no longer
does.

What is left here:

- **A card for each open review** (`internal/service/reviewcards.go`). The
  service waits on Spyder's `review_watch`, which answers with how every open
  review stands, and puts up a card of the notices' kind: how many steps are
  left on each device, the step it is on, and why a machine pass stopped. A
  review with nothing left and nothing wrong has no card. The cards are worked
  out from the whole answer each time, so nothing about a review is kept here.
  If Spyder is away for a minute they are taken down, and come back with it.
  A card is a state whose revision is the run (`notices.md`, "Events and
  states"): Dismiss holds until the review goes wrong or another is opened.
- **The game's microphone.** What the owner says while playing is still
  transcribed and sent by commentary (`commentary.md`).

Turned on in `jevons.json`:

```json
"review_cards": {"show": true}
```

A step is passed only on the device, by its reviewer. The card shows and does
not steer; Spyder's `review_press` (back, repeat, skip, end) is there for when
a pad gets buttons.
