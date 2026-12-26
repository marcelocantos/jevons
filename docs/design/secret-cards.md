# Answering an agent's secret prompt from the pad

When an agent thread calls T3's `request_secret`, T3 shows a private card in
T3 Code. Jevons shows the same card on the paired pads (Fold, Pippa), so the
owner can answer it there without going to the Mac.

## Sign-in

T3's `t3_secret_request` MCP tool (list, read, respond) needs the
`secrets:answer` scope. T3 grants it only when the owner signs in through the
browser and ticks "Also let it answer secret prompts", and only with access
beyond read only. A pairing code never gets it.

`jevons connect --browser` does that sign-in. It registers a loopback
redirect (`http://127.0.0.1/jevons`, any port, RFC 8252), opens the T3
approval page with PKCE, and asks for the access level's scopes plus
`secrets:answer`. The token answer's `scope` says what was granted, and it is
kept in `jevons.json` as `connection.scopes`. If `secrets:answer` is missing,
the service logs `secret prompts: off` and works exactly as before.

## What is shared

The service polls the configured thread every two seconds
(`t3_secret_request list`, then `read` for each new card and for each card
that left the list). It writes one `secret_card` row per card in every chat
database, keyed by `(thread_id, item_id)`: thread title, label, reason, link,
delivery, the field list (name, label, placeholder, secret) and status. It
never writes a value. A card no longer pending stays a day with its final
status, then goes. A pending row left from before a restart is read again and
settled.

The pad's Luau (`secrets.luau`) draws the selected pending request inside its topic. It shows the thread, the agent's label and reason, and one input
per field. Save and Decline sit apart. The card goes when the row's status
changes, whoever answered it. There is no Done button.

## The value path

1. **Input.** Each input is a `secret_field` node. The native host (Android
   `PadViews`, iOS `SecretFields`) keeps what is typed in its own memory. Luau
   is told only whether the field is filled (a boolean action). The input
   offers no suggestions, autofill or keyboard learning. On Android the
   window is `FLAG_SECURE` while a field is on screen. On both hosts,
   `host.capture_view` refuses while one is.

   Typing must survive whatever the pad redraws:
   - The host never writes into a secret field. Its node has no value.
   - The private topic always has a scroll window (`topics.card.scroll`),
     no taller than 55% of the viewport. The keyboard shortens the window,
     not the card, so the field keeps its height and its focus.
   - A fold, a rotation or a change of appearance makes the Android screen again.
     What was typed is not carried over: the field is empty and Save is off.
   - On Android a scroll whose height alone changed is resized where it is,
     not refilled.
   - On Android a sheet's child that states its height keeps it. It used to
     be given half the sheet whatever it asked for, which cut off Save and,
     with the keyboard up, left the field no height.
   - With the keyboard up on the Fold, Save sits just below the window: a
     scroll or closing the keyboard shows it.
   - On Android, while a secret field has focus, in the activity's window or a
     sheet's, no module is given any key but one that types nothing (volume,
     mute, the headset button, media keys), whatever it captured or watches
     (`SecretKeys`). Delete, modifiers and shortcuts go to the field alone.
   - On both hosts no `host.field` command reaches a secret field, so a module
     can neither focus nor blur one. While one has the keyboard, a module's
     `focus` or `blur` of any other field (and on Android its request to take
     the keyboard) is dropped.
   - On Android, Enter, Tab, Up and Down reach only the card's other secret
     fields: in a card with one field they do nothing. Left and Right move the
     caret and nothing else.
   - On iOS no other text field takes the keyboard from a secret field, whichever
     key or focus move asks (Tab, Shift+Tab, the arrows, the system's focus engine
     on an iPad or Mac with a hardware keyboard): the message box and every other
     text field are not enabled while one has the keyboard (`FieldCommands`), and a
     text field that begins editing in the turn a secret field gave the keyboard up,
     with no touch of the owner's, hands it back at once (`SecretKeyboard`). What is
     typed meanwhile is not reported to the module. A touch on another text field is
     the owner's own move and works. Tab does nothing; Return ends editing. While a
     secret field has the keyboard no module is given a raw hardware key
     (`HostSurface.key`), as on Android.
   - On both hosts `host.clipboard` gives no text while a secret field is on
     screen, since it may be what is about to go into the field: it answers
     `{error = "a private request is on screen"}` without reading it. A
     clipboard image is still given, so pasting a picture keeps working.
2. **Save.** Luau calls `host.secret_answer({thread_id, item_id, fields =
   {{name, field}}}, cb)`. This names fields by id and holds no value.
3. **Post.** The host reads its fields and posts `{thread_id, item_id,
   values}` to `POST /v1/secrets/answer`. It uses the pad session's HTTPS
   transport and token, with the native-client header. It does not go
   through sqlpipe or the device outbox.
4. **Service.** The handler checks the device is paired and has chat on, and
   refuses unknown keys. It checks the card is pending and every field is
   filled. Then it calls `t3_secret_request respond` with the values, and
   clears the map afterwards.
5. **T3** saves the secret and gives the agent a one-use reference (or, for a
   `file` delivery, writes the file the agent reads. The card asks the owner
   to confirm that one before sending).
6. **Answer.** The service answers `{status}` or `{problem}`. A problem that
   repeats a value is replaced, both in the log and on the pad. The host
   clears its fields once the service took the answer, and gives Luau the
   same `{status}` or `{problem}`.

The value never touches:

- a sqlpipe row, on either database;
- the device outbox;
- device storage of any kind;
- Luau state (Luau gets field ids and booleans only);
- the service log or the host log;
- the transcript;
- the spoken brief or the speech path;
- a screenshot the pad takes or offers (see below for the hardware buttons).

The service logs the card id, the device and the outcome. One answer a card
is sent to T3 at a time: a second, from the same pad or another, is turned
away while the first is on its way.

## Pairing

The pairing code and the token it is traded for are held the same way
(2026-12-25; until then the module read the code, posted it and was handed the
token). `Pairing.java` and `Pairing.swift` keep them; the module says when to
pair and hears what came of it.

- `host.pair({via}, cb, stored)`. `via` is `field` (the code typed into the
  `secret_field` named `pairing.code`, the only field this reads), `link`,
  `delivered` or `tailnet` (no code). `cb` hears `{status = "paired", device =
  {id, name}}` or `{status = "failed", http, reason}`; a reason that repeats
  the code, or comes with a token, is dropped. `stored` hears `{stored}` when
  the Keystore or Keychain has answered: the token is in use before that.
- `host.unpair()` forgets the token.
- `app.on_pairing({via, filled})`: a code came by a link or from a device tool.
  The host takes it off the intent, URL or launch environment before the
  module, `app.on_intent` or a log can see it. A link's code waits for the
  owner's tap on Pair, and is dropped once the service has judged it. A
  delivered one is tried once, and dropped if the stored token turns out to work.

The code's field is not masked (`secret = false`): it is copied from the Mac's
screen, works once and lasts five minutes. `submit = true` makes the keyboard's
Done act as `pairing.code.submit`.

A bundle from before this cannot pair on a new host, so a host that has to pair
replaces it with the one in the app, and follows the served bundle once paired.
A new bundle on an old host says to update the app; that host cannot pair until
it is updated.

What a launch brought is acted on once. Android gives the same intent again to
the activity it rebuilds for a fold or a rotation, to one it restores after
ending the process, and from Recents; none of those offers the code or link
again (`MainActivity.acceptLaunch`, `LaunchOnceTest`). A link with no code asks
nothing of a paired device.

What modules kept in the Keystore or Keychain before 2026-12-25 is deleted at
the start (`SecureStore.retireModules`, `ModuleLeftovers.swift`). The one entry
with a reader yet is a car list from before 2026-12-23: no tool delivers it
again, so Android hands it to car mode first, and deletes it then.

No module has a keystore of its own, or a request of its own making: the
`credentials` check (`scripts/check.py`) fails the gate if a credential's name
reaches a host function, an answer to Luau, the bundle, a sqlpipe column or a
log line.

## Screenshots taken by hand

A field the agent marks `secret = false` shows what is typed, and iOS cannot
stop the hardware buttons photographing it. (Android's `FLAG_SECURE` does,
and a masked field photographs as bullets.) The pad will not offer such a
photo back. Each host's `SecretShots` keeps the wall-clock intervals in which
a secret field was on screen, and every screenshot a module gets from the
photo library goes through it:

- While a field is on screen, `host.latest_screenshot` and
  `host.read_screenshot` answer `a private request is on screen`, as
  `host.capture_view` does, with no image.
- Afterwards, `latest_screenshot` offers no screenshot whose creation time is
  in one of those intervals (or within 2 s before or 5 s after), and
  `read_screenshot` refuses it, also by an id the module already holds.
- When the newest screenshot is withheld, no older one is offered in its
  place: the attach row calls it "the screenshot you just took".
- A screenshot the library gives no time for is taken to be from an interval.
- On Android an interval closes while the app is stopped. On iOS it stays
  open, because the app switcher goes on showing the field. So on the iPad a
  screenshot taken in another app while a card waited is not offered by the
  attach row either.

`host.pick_photo` is unchanged: it is the owner deliberately choosing a
photo, so a photo of a visible field can still be attached that way.

The intervals are in memory only, since nothing persists on a device outside
sqlpipe. The first time a field shows after a launch, the hour before the
launch is withheld as well, which covers a card that was already waiting
when the app restarted. It does not cover this: a screenshot of a visible
field, the card then answered, and the app restarted within the hour. The
attach row would offer that screenshot, with its picture, and send it only
on a tap.

## Limits

- Only the configured thread is polled, not topic threads.
- Go strings and Java/Swift strings cannot be wiped. The service clears its
  map and the hosts drop their references, but copies may stay in memory
  until collected.
- iOS cannot block a system screenshot. The field is `privacySensitive` and
  `capture_view` refuses, but the OS screenshot is not blocked: a visible
  field can be photographed with the hardware buttons (the pad will not offer
  that photo back).
- A screenshot is matched by the time the photo library gives it. A copy or
  an edit saved later as a new picture has a new time.
- A pad bundle on an old host (no `host.secret_answer`) shows the card with
  no inputs and says to answer it in T3 Code.

## Tests

- `internal/service/secretcards_test.go` runs a stand-in T3 and a paired
  device. It answers with the marker `SYNTHETIC-pass-7f3a9c21`, then scans
  every place the marker must never be: the log, every row of both
  databases, the transcript, the spoken brief, and every file under the
  service's home.
- `internal/webpad/luau/jevons_test.mjs` drives the real bundle with a
  scripted host. It scans:
  - everything passed into Luau;
  - every host call (log, speech, requests, rows);
  - the device rows and the chat replica;
  - the screen and saved state.

  Seeded faults show it catches a leak.
- `android/.../SecretAnswerTest.java` and `ios/tests/SecretAnswer` test the
  host's body and outcome: only the named secret fields are read, a decline
  reads none, and a reply that repeats a value is not passed on. They also
  test which card links open (https, a host, no userinfo).
- `android/.../SecretShotsTest.java` and `ios/tests/SecretShots` test that a
  synthetic screenshot from an interval is neither offered nor read, and its
  bytes are never loaded.
- `scripts/android_secret_card_journey.py` (`cv secret-card-android-lab`)
  types a synthetic value into the real card on a private emulator, checks
  the digest the service received and that the value is in no log, file or
  row, saves synthetic screenshots and watches the real attach row withhold
  and offer them.
- The lab session has `secret`, `secret-cancel` and `secret-answered`
  Control lines and `GET /lab/secrets`, for a journey on a lab device. The
  lab keeps only the SHA-256 of an answered value.

## Private input as a topic

A pending request owns one topic keyed by the digest of its thread and
turn item. Its title is fixed. The label, reason, field descriptors and
unverified HTTPS link stay in the existing request metadata. The topic
joins that row by topic_id and offers the native editor only while open.
Every field is masked, even one the requesting agent describes as public.
Closing or snoozing removes the editors from the native tree. Both hosts
clear their contents and Luau drops its filled flags and file confirmation.
A file confirmation keeps the editors mounted, disabled, until the decision.
Only the authenticated native answer path carries values. A settled or
expired request loses its topic and any snooze on the next projection.

T3 stops waiting after ten minutes unless the agent asked for longer, an hour
at most, and a snooze does not change that. The card says so. While a request
waits, its chip has the waiting border and the folded strip says something
waits. One that ends unanswered (T3's `cancelled`) raises a "Request ended"
topic, with none of the agent's words, for a day or until it is dismissed.
One answered or declined anywhere raises nothing.
