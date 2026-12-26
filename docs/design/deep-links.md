# Links to places in the app

The owner, 2026-12-25, from the Fold: "Can we make deep linking expressible
as in-chat links? It'd be good if 'battery expert' was a link instead of a
quote, with a thread emoji prefix that I could just click to open the card
... Also make sure that everything is also available to agents directly
where applicable. Not just being forced to give me a link to click."

One address names a place in the app or a safe action. An agent
writes it in a reply as a link the owner taps, or hands it to the `pad_open`
tool and the pad goes there with no tap.

## Writing a link in a reply

| Form | Use |
|---|---|
| `[[Battery expert]]` | **A topic, by what its chip says.** This is the form for every mention of a topic: write it where you would have written the badge in quotes. Case and spacing do not matter. |
| `[[spec-battery]]` | A topic by its id. |
| `[[settings/voice]]` | Any other address from the table below. |
| `[[topic/spec-battery\|the battery expert]]` | An address, with the words to show if the pad cannot open it. |
| `[the battery expert](jevons:topic/spec-battery)` | The same as a Markdown link, for a reply that is also read where `[[...]]` means nothing. |

The pad draws a link it can open with a glyph for its kind and **its own
words for the place**: a topic's are its chip's, exactly, whatever you wrote.
A link it cannot open now is drawn as plain words: the words you gave, else
the name you wrote (so `[[Battery expert]]` after the card has gone reads
"Battery expert", which is why the chip's words are the form to use, not the
id). Nothing is ever shown as a broken link. Code spans and blocks are left
as typed, and so is `[[ -f x ]]` (a short form does not start or end with a
space). The owner's own messages are shown as typed, with one exception: a
short form in one that names a place here is drawn as its link ("A link
held", below), and one that names nothing stays as they typed it, brackets
and all.

Where nothing can be tapped (a spoken reply, a notification, T3) a short
form is read by its words: `[[Battery expert]]` is said "Battery expert".

## The addresses

| Address | Glyph | Opens | Drawn as |
|---|---|---|---|
| `topic/<id>` or `topic/<chip words>`; a bare name is one too | 🧵 a topic with an expert's thread, 🗂 any other | The topic's card, as a tap on its chip. A topic that is put away opens the snoozed list scrolled to its row, which is tinted for four seconds, and says Wake is there. | The chip's words |
| `topics` | 🗂 | The topic list opened out, from its first row | Topic list |
| `snoozed` | 🗂 | The snoozed list, scrolled to; the button that heads it and the topics under it are tinted | Snoozed topics |
| `usage`, `usage/limits`, `usage/trend` | 📊 | The usage charts, on that tab (the screen's two: Limits, Trend), from the top | Usage, Usage limits, Usage trend |
| `usage/limits/<provider>` | 📊 | The Limits tab scrolled to that provider, its section tinted for four seconds. The provider is its name on the screen in lower case with hyphens (`claude`, `codex`, `claude-canticode`); only one the limits show now is a link. | Usage limits › Claude |
| `usage/trend/dollars\|tokens\|code` | 📊 | The Trend tab in that mode (its three buttons; the trend has no other mode) | Usage trend › Tokens |
| `mac` | 📊 | The Mac's status panel (Loadmon's graphs), from the top | Mac status |
| `mac/now`, `mac/top-cpu`, `mac/top-disk-writes`, `mac/incidents` | 📊 | The panel scrolled to that heading (Now; Top CPU, last 10 min; Top disk writes, last 10 min; Open incidents), the section tinted for four seconds | Mac status › Top CPU |
| `settings` | ⚙️ | Settings | Settings |
| `settings/<page>`: `voice`, `hands-free`, `words`, `layout`, `connections`, `about` | ⚙️ | That page | Settings › Voice |
| `settings/<page>/<part>` | ⚙️ | That page, at that part, marked for four seconds | Settings › Voice › Reply voice |
| `devices` | ⚙️ | The paired devices | Paired devices |
| `car`, `car/on`, `car/off` | 🚗 | Car mode | Car mode: turn on |
| `car/preview` | 🚗 | The car mode screen, to look at: "Next state" steps through what it can show, "Close preview" puts it away. Car mode, the microphone and the phone's sleep are left as they are, and nothing is written. While car mode is on its own screen is up, so this is words. | Car screen preview |
| `car/here` | 🚗 | The car screen as it stands in a car, to look at without driving: the state at rest and "things to check here" with the cards that are for the car now (`needs_presence: "car"`); a tap on it lists them. Car mode stays off, nothing is written and no card is woken. While car mode is on its own screen is up, so this is words. | In-the-car preview |
| `car/low` | 🚗 | A sample of the low-battery card, to try its words and Dismiss without waiting for a car to run down. Each tap raises it again. | Try the low-charge card |
| `dictation-test`, `dictation-test/on`, `dictation-test/off` | 🧪 | A test: the next dictation gives up when it ends, as one does whose transcription never finishes, so its notice, its parked draft and hands-free listening again can be seen without losing the network. It ends one dictation of words that would have been sent, or lapses after ten minutes or a restart, and the notice says it was the test. The give-up comes at once, where a real one follows up to 20 seconds without progress. | Dictation test: turn on |
| `speaker`, `speaker/on`, `speaker/off` | 🔊 | Whether replies are spoken | Speaker: turn off |
| `watch` | 📷 | The camera watch sheet (camera-watch.md). The camera is not started: the sheet has Start watching. | Camera watch |
| `watch/on` | 📷 | Opens the camera watch disclosure. The owner starts the camera from that sheet. `pad_open` refuses this address. | Camera watch: start… |
| `watch/off` | 📷 | Stops the watch. | Camera watch: turn off |
| `play` | 🎮 | The Play sheet, from the top. | Play |
| `play/<id>` | 🎮 | Play scrolled to an installed game, with the row highlighted for four seconds. Use the game ids below. | Play › Kite Rally |
| `play/<id>/details` | 🎮 | The installed game's details sheet, as a tap on its row in Play opens it. | Kite Rally details |
| `play/<id>/dev`, `play/<id>/store`, `play/<id>/release`, `play/<id>/old` | 🎮 | Starts that exact kind of installed Android build. | Open Kite Rally (Dev), Open Kite Rally (Store) |
| `play/<id>/open` | 🎮 | The single Open button on iPhone or iPad, where the OS does not identify which build is installed. | Open GameC |
| `game/<id>`: `kite-rally`, `gamec`, `gameb`, `kite-buggy`, `game-a`, `game-e`, `game-h`, `game-d`, `game-f`, `game-g` (the earlier `gameh`, `gameh2`, `old-game-d`, `old-game-f` still work) | 🎮 | Starts the game on this device, its dev build first (play.md). Held, its sheet: icon, versions, a button a build, Insert link (which writes the name too). Only an installed game is a link; write `[[game/kite-rally\|Kite Rally]]` so it reads as words elsewhere. | The game's name |
| `drawing/<topic id or chip words>`, `drawing/<topic>/<n>` | ✏️ | The topic's drawing (the nth of several) in the Otherapp app on this device (topic-drawings.md). Only a topic that has one is a link. | Drawing: <the chip's words> |

Parts of the Voice page: `recognition`, `silence`, `pause`, `cue`, `mute`,
`reply-voice`, `source`, and `voices` (the list of voices, a page of its
own). The page scrolls to the part and tints its section. A part of any
other page is the heading of one of its sections in lower case with hyphens
(`settings/hands-free/car-mode`, `settings/connections/devices`,
`settings/about/this-build`); its heading is marked with 👉 and its rows are tinted. Those pages are
drawn as forms without reveal requests, so a part below the fold of one
is marked where it sits.

A place that is not on this pad now has no link: the Mac's status before the
Mac has said anything, a Settings page this device does not have (Hands-free
on an iPad with no "Hey Jevons"), the trend with nothing to chart.

## A place opened is in view

The owner, 2026-12-25, of `[[snoozed]]` on the Fold: "Snoozed topics opens
them but doesn't scroll them into view." The rule for every kind: opening a
place brings it into view whatever the scroll was, and a part of a place (a
put-away topic's row, a provider, a heading, a part of a Settings page) is
marked for four seconds.

- A scroll is asked for one of its rows by `reveal` (the row's id) and
  `reveal_token` (a number that changes with each ask). Both hosts take the
  first token they meet on a scroll as shown already, so that a screen put
  back after a restart does not scroll again. A link usually opens the scroll
  and asks in one move, and that ask was the first token: nothing moved. That
  was the fault.
- `intoview.luau` is the one way to ask. A scroll that was in the last view
  drawn is asked at once. One that was not is drawn first with the token it
  had and asked 0.35 seconds after that drawing (not after the ask: a busy pad
  may draw late), which the hosts see as a change. The topic list, the Voice
  page, the usage charts and the Mac's status all ask through it; a new scroll
  a link can open calls `intoview.reveal` where it is built and `intoview.ask`
  when a row is named.
- On Android a change of structure outside a list builds views again (the
  screen, the chat's sheet, or the part of it that changed). Each list is put
  back where it stood (`PadViews.stood` and `standAgain`):
  an agent's `mac/incidents` scrolled to the heading and jumped back to the
  top 2.5 seconds later, when the words saying an agent had opened it left.
- Native forms also accept a reveal request. Play uses it to scroll to a
  game row within its installed-games section and keep the grouped list.
- A page with no part named opens from its top: the charts and the Mac's
  status are asked for their first row, with nothing marked.

## The temporary highlight

The owner, 2026-12-25: "The brief highlight should highlight the entire
section. The heading is good as is. The body highlight should get half the
tint that the heading gets." and "This should apply wherever the temporary
highlight is used, not just the latest example."

`highlight.luau` is the one way to make a temporary mark, for four seconds:

- a heading (or a single row, such as a topic's) is tinted `#2563EB26`, on
  the dark topic strip `#FFFFFF33`;
- what a heading heads, down to the next heading or the end of its group, is
  tinted at half that strength, and both go together;
- a form's section, whose heading is a string the host draws, keeps its 👉
  and has its rows tinted at half (`card_tint`, a key both hosts read).

`internal/webpad/luau/highlight_test.mjs` fails on a highlight tint, a mark
or a timed tint written anywhere else in the bundle.

## A link held

The owner, 2026-12-25: "Another item for the link context menu is insert into
the current message box. We should support the same concept for long-pressing
on topics. And for now the one option can be the same, to insert a deeplink
into the message box."

- Holding a link to a place opens the link menu (`linkmenu.luau`, the same
  menu a held web address opens) with **Insert into message**. So does holding
  a topic's chip, in the bar or the open list, and the heading of a topic's
  card (the open card, and a card under a reply). A tap on any of them does
  what it did.
- Insert into message writes the link as an agent would, `[[topic/<id>]]` or
  `[[settings/voice/pause]]`, where the caret is in the message box (over a
  selection), with a space between it and a word either side and none before
  punctuation; at the end of the draft a space follows it. Nothing else in the
  draft changes, and the box takes the cursor. It is the owner's edit of the
  draft like a quote from the emoji rail (`turn.luau`, `insert`), so it is
  kept in the draft's row (`thread_draft`) and outlives a restart.
- A held web address is offered the same item beside Open on Mac and Copy, and
  goes in as itself.
- Sent, the link is a link in the owner's own message: tapped, it opens the
  place; held, it is offered again. A bubble of the owner's is otherwise one
  button (held to edit), which would take the tap from the link, so a message
  with a link in it is drawn with its words apart and Edit as a button of its
  own in the bubble, as on a desktop.
- A new item is one row of `ITEMS` in `linkmenu.luau`, with `offered(url)` to
  say which addresses it is for (`web(url)` tells a web address from a place).
  A new thing to hold calls `linkmenu.bind_place(id, address)` and sets
  `on_long_press` on its node.
- On Android `on_long_press` was a button's and a link's only; any node takes
  it now (`PadViews`), which is what a chip and a heading need. iOS already
  did.

## Switches

Car mode and the speaker change how the pad behaves, so a tap is never a
surprise:

- A link to a switch says how it stands and what the tap does: "🚗 Car mode:
  turn on". `[[car]]` offers the other way from how it stands; `[[car/on]]`
  only ever turns it on.
- A switch already where the link would put it is words, not a link: "🚗 Car
  mode is on".
- The link's address is the way it was drawn for. If the switch moved
  between the drawing and the tap, the tap does what the link said or
  nothing; it never does the opposite.

## What a link cannot do

There is no kind of address for a send, an answer, an approval, a command
(Run on Mac), a credential, a pairing or the microphone. The camera starts
when the owner taps Start watching on the disclosure sheet. An agent's
`pad_open` can open that sheet or stop a watch (camera-watch.md). Those stay behind
their own buttons and the fingerprint. An address can open a place or a part of
it, invoke an installed game, throw one of the two switches, or run the dictation test (which holds a message
back and sends nothing), and the pad acts only on kinds registered in
`targets.luau`. An address that names nothing, a web address, or anything
malformed is plain words when drawn and "That isn't on this pad now." when
tapped.

## From another app

`jevons://<address>` opens a place from outside the app (`inbound.luau`):
`jevons://topic/spec-battery` is the way back that Otherapp shows on a
topic's drawing. It takes the places (`topic`, `topics`, `snoozed`, `usage`,
`mac`, `settings`, `devices`) and nothing else: any app or web page can open
such a link, so it never throws a switch and never opens a third app. One
that starts the app waits up to 45 seconds for the topics to be read, then
says "That isn’t on this pad now."

## Without a tap: `pad_open`

`pad_open {address, device, wait_seconds, request_id}` (`jevons mcp`) takes
the same addresses.

- The pad acts once, while Jevons is in front, and never under a dictation
  (the request waits for it to end). It answers `opened` (with anything it
  said of it, such as a put-away topic's list) or `refused` with why: nothing
  there by that name, or pairing or a sheet the owner is doing something in
  holds the screen (an applet, Play, the camera watch, the inverter setup, the voice check).
  Settings gives way. Play also accepts Play and game addresses while it is open. No pad took it in two minutes: `lapsed`.
- A switch needs its way: `car/on` or `car/off`. Bare `car` is refused.
- Opening a drawing requires the owner's tap. Both `game/<id>` and the
  explicit build addresses under `play/<id>/...` can launch an installed
  game via `pad_open`. A build address names one kind. If it is unavailable,
  it reads as plain text in a reply and the tool refuses it. An outside
  app cannot invoke these launch addresses.
- A game launch writes the game, build and pad in the conversation before
  asking the system to open it. The note is updated with the result, and
  the tool answers `opened` with the chosen build if the system accepted
  it, or `refused` with the reason if it failed.
- What the owner sees: a place that opens says "Opened by an agent on the
  Mac" in a toast. A switch is said in the conversation, on every device:
  "Car mode on Fold: turned on by an agent on the Mac."
- A later request replaces one the pad has not taken yet. A pad shows one
  place at a time; nothing queues.

Write the link when the owner can simply tap it. Use the tool when they
asked you to do it, or cannot tap.

## How it is built

- **A link is a view-state write.** Opening a place sets the same state a tap
  would (the topic's pick in `topic_pick`; Settings and its page, the sheets
  and the topic strip in `view_state`), so an update or a restart puts the
  owner back there. Nothing new is native: the hosts already report a tapped
  link to the bundle (`app.on_link`).
- **The hosts make a link only of a web address**, so the bundle hands them
  each link as one under a name no site can have,
  `https://jevons.invalid/<address>` (`.invalid` is reserved and never
  resolves), and takes the tap back before the web rule is asked
  (`links.luau`). A host that opened it itself would open nothing. A hold on
  one opens the link menu ("A link held").
- `deeplink.luau` parses, draws and dispatches, and knows no place itself.
  `targets.luau` registers each kind with what it is now (glyph, words,
  whether there is anything to do) and how to open it. A new place is a new
  `deeplink.kind` there and a row in the table above.
- `pad_open` writes the `open_request` row a page to open is
  (`open-links.md`), in its own state, `show`, with `jevons:<address>` as its
  url. The pad claims it in `open_outcome` before it acts and writes how it
  ended (`padopen.luau`); the service reconciles it by the same rule and the
  same clock (`padshow.go`). A bundle from before this leaves the state
  alone, and the request lapses.
- The spoken form is the daemon's (`internal/voice`, `spokenPlace`) and the
  pad's copy of it (`deeplink.luau`, `M.spoken`), held to one table
  (`internal/voice/testdata/spoken.json`).
- Checked by `internal/webpad/luau/deeplink_test.mjs` (the whole bundle in the
  test VM) and, on a private Fold emulator open and folded, by
  `scripts/android_deeplink_journey.py` (`cv -d deeplink-android-lab`): each
  link is tapped, and the lab's `show <address>` makes the request `pad_open`
  makes. The journey has more topics than a screen holds and looks for each
  place on screen after the tap, and again with the place up and scrolled
  elsewhere.

## Not built

| Candidate | Why not |
|---|---|
| The microphone, hands-free, "Always listen" | Opening the microphone is the owner's own act, never a link's or an agent's. |
| Mute Jevons, the voice and recognition choices, left-handed layout | Settings the owner chooses; a link goes to where they are chosen (`settings/voice/reply-voice`). |
| Answers, snooze, Wake, Run on Mac, approvals, secret cards, outbound messages | Acts, not places. They stay behind their buttons and the fingerprint. |
| Pairing, re-pairing, revoking a device | Changes who can reach the Mac. `devices` shows the list; the act is the owner's. |
| Applet sheet | An applet can run code. Existing applets have `applet_show`. |
| Play's Games on the Mac rows | Starting a stream asks the Mac to start the remote player. Play's installed-game addresses use only the installed-game buttons. |
| Inverter setup sheet | Opens a device setup flow. |
| Voice check sheet | Opens a microphone workflow. |
| Pairing sheet | Pairing changes who can reach the Mac. |
| Crop sheet, image menu, and held-link menu | Contextual controls for the current attachment or link. A stable address would need an identity for the current item. |
| Conversation root and active-turn overlay | The conversation is the default destination; the overlay only exists while a turn is active. Topic cards use `topic/<id>`. |
| Private overlays for approvals, secrets and location | The owner's current request or gesture controls these surfaces. |
| Location sharing, practice, places | Private (near-home.md); nothing an agent names. |
| A message in the transcript | No stable address a reply can know: the pad's rows are by position. |
| A web page | `open_url` asks the owner; `jevons open` is theirs. |
| Scrolling to a section of a non-Voice Settings page | These forms mark the section and do not yet send a reveal request. |

## Jevons calls on the Fold

| Address | What opens |
| --- | --- |
| `settings/calls` | Call settings and the test-call button |
| `settings/calls/permissions` | Call access and Android settings |
| `settings/calls/ringtone` | Ringtone choice |
| `settings/calls/test-call` | Test-call section |
| `settings/calls/current-call` | Hang up or change the audio route while a call is active |
| `call/current` | Shows the current answered call with its reason, voice state, and call controls |
| `call/reopen` | Reopens the call screen, as tapping the phone icon in the caption bar does |
| `call/hang-up` | Opens the call screen for the owner to tap Hang up. Holding the phone icon in the caption bar also ends the call |
| `call/resume` | After a call, shows the **Resume hands-free** button while it is offered. The link never opens the microphone: only the owner's tap on the button does |
| `call/test` | Rings this Fold when the owner taps the link in Jevons |
| `call/test-alert` | Rings this Fold with a test alert: said twice, then it hangs up |
| `call/test-ask` | Rings this Fold to ask “Test: tea or coffee?”; a missed or unclear one becomes a card |
| `call/tone` | Opens Android's ringtone picker on the owner's tap |
| `call/fullscreen` | Opens Android's full-screen notification access on the owner's tap |
| `call/channel` | Opens sound and alert settings for the incoming call channel |
| `call/missed` | Opens the call status channel, which carries the missed-call and ongoing-call notifications |
| `call/dnd` | Opens the incoming call channel to allow Jevons calls through Do Not Disturb |
| `call/account` | Registers and checks the Jevons phone account, opening Android call settings if it remains unverified and settings are available |
| `call/notifications` | Opens Android's Jevons notification permissions |

A try card can use `[[call/test|Ring this Fold]]`. From another app, open
`jevons://settings/calls/test-call` and tap **Ring this Fold**. To check the
lock screen, press the Fold's power button after tapping the test link. The call rings
three seconds after the tap. **Answer** opens Jevons and speaks the reason.
**Decline** ends the ring. An unanswered call leaves a missed-call
notification after about 30 seconds.

A call has one of three kinds (`call_owner`'s `mode`). An **alert** says its
words twice and hangs up, and never opens the microphone; answering it is the
acknowledgement. An **ask** puts one question with expected answers: it reads
back what it heard before taking it, a tap on an answer needs no read-back, and
a missed or unclear one becomes a card with those answers as buttons (its
address is `topic/context:call/<call id>`). **Talk** is the open conversation.
An ask's listen ends after a pause, and after 20 seconds however much it
hears; more than 200 characters is no answer. While it asks, the chat
microphone and the wake phrase open no conversation. An answer approves
nothing: every message about a call's card says it is advice (an edit of one
included), a test ask's
card sends none, and a word filter turns away many questions about pushes,
releases, spending, credentials, deletions or messages (a nudge, not a
control). A card goes when it is answered or put away, or after a week. An
ask cannot be scheduled. A call the Overseer ends before the owner acts is
**cancelled**, not acknowledged, and leaves no card; ending a missed or
unclear ask withdraws its card too. A call's status gives back its reason, so
that a reply arriving later can be matched to its question. Only `urgency=critical` rings
during Do Not Disturb; any other is left as a missed-call notice.

Ending a call never opens the microphone. When hands-free was on before the
call, **Resume hands-free** is offered for an hour afterwards. During a call
the call's row decides: Mute, **Jevons, mic off**, **End** on the microphone
notification and a long press all write it muted; a touch on the chat
microphone unmutes it; a row that is missing, unreadable or left by an
earlier bundle reads as muted.

Android 14 and newer can require the owner's **Allow full-screen calls**
grant. Enable **Jevons calls** in Android notifications and choose whether
that channel can interrupt Do Not Disturb. Choose a ringtone in **Settings
→ Calls** to use it for Jevons. The default comes from the Jevons call
channel, initially Android's notification sound.

The Overseer's `call_owner` tool takes a reason, a topic id and an optional
RFC3339 time with its UTC offset. It returns the call id and state. Pass
the id back to see a scheduled call's outcome. One Fold rings and call
times are limited to five in 24 hours, at least five minutes apart.
