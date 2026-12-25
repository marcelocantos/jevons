# A topic's drawings

The owner, 2026-12-25, from the Fold: "I want to be able to get you to send
content to Otherapp. Create pages in Otherapp, probably topics are the
right thing to associate them with ... And then be able to point me across so
that I can fiddle with the drawings or diagrams or whatever you've sent
across there, and then come back and talk to you about it. The 2 possible
pathways are deep linking or server to server communication. Feels like deep
linking is the right way to go."

A topic can have one or more Otherapp documents. The owner goes to one from
the topic's card, draws, comes back by a button in Otherapp, and the next
thing they say about the topic tells the Overseer that they drew.

## The parts

| Part | Where | What it is |
|---|---|---|
| Which documents a topic has | `drawings` on the topic in the Overseer's topics file, projected by the service into each pad's replica as `topic_drawing` rows (`topicdrawings.go`, `chat.sql`) | A fact keyed by topic id and document id. Not words in a card. |
| There | `drawings.luau`: Otherapp's mark in the corner of the topic's card, and the address `drawing/<topic>` for a link in a reply | Opens `otherapp://doc/<id>` with `host.open`: the Otherapp app on the same device, at that document. |
| Back | Otherapp's bundle (`doclink.luau` there): a **Jevons** button first in its top bar, on a document whose `jevons.topic` property names the topic | Opens `jevons://topic/<id>`, which `inbound.luau` takes to the topic's card. |
| The drawing itself | Otherapp, through its MCP tools (`otherapp_diagram`, `otherapp_create`, `otherapp_push_image`, `otherapp_render`, `otherapp_recent`, ...) | Nothing of a drawing passes through Jevons. |
| "The owner drew" | `[drawing <doc>@<seq>]` on the machine line of the owner's next message about the topic (`topicdrawings.go`, `padmessage.go`) | So the Overseer knows to look, and from where. |

Navigation is by link, content is Otherapp's own state, and there is no
channel between the two services for content. The one thing the Jevons
service asks Otherapp's daemon is a yes or no (below).

## For an agent: the recipe

The Overseer keeps the records, so it attaches drawings. Another agent draws
into a document and gives the Overseer its id.

1. **The topic's document.** `node scripts/drawing.cjs <topic-id>` in the
   Overseer's folder. It answers `{"doc": "<id>", "link": "[[drawing/<topic>|the drawing]]", ...}`.
   The first time it makes the document (titled as the topic), sets its way
   back, and writes it on the topic; after that it only answers the id. The
   id is also on the topic in the topics file (`drawings[0].doc`).
2. **Draw.** Any `otherapp_*` tool with `doc_id: "<id>"`:
   `otherapp_diagram {doc_id, mermaid}`, `otherapp_create`,
   `otherapp_push_image`. Do not call `otherapp_push`: that asks every
   pad to switch document, and the owner goes there by the link.
3. **Point the owner across.** The card shows Otherapp's mark by itself. In a
   reply write `[[drawing/<topic-id>|the drawing]]` (the words after `|` are
   what a voice says and what shows if the pad cannot open it).
4. **When the owner comes back.** A message about the topic that ends
   `[drawing <doc>@<seq>]` means the owner has drawn on that document since
   you were last told. Look with `otherapp_recent {doc_id: "<doc>", since_seq: <seq>}`
   (their edits, with a picture of that part) or `otherapp_render {doc_id}`
   (the whole page). No tag means no pen has touched it since; your own edits
   never raise one.

To attach a document that already exists: `node scripts/drawing.cjs <topic-id> --doc <id>`.
To take the drawings off a topic: a `record.cjs` call with `"drawings": null`
on the topic (the documents stay in Otherapp).

## The fact

In the topics file a topic may carry

```json
"drawings": [{ "doc": "01M8TH6MER99M9RR0R83TAXSCV", "title": "Roof" }]
```

`doc` is the document's id in Otherapp (letters, digits, `_`, `.`, `-`;
up to 128). `title` is optional and is what tells several apart on the card.
A bare id in the list, and a lone `"drawing": "<id>"`, are read too. At most
six a topic. What is not a document id is left out and logged once by the
service (`topic drawings: ...`).

Each pad's replica gets `topic_drawing (topic, doc, title, ord)`, one row a
topic and document, written by the service alone and changed only where it
differs. A pad from before the table has no rows and no mark.

## On the pad

- Otherapp's own mark (the ring and square of its app icon), bare, 26 points
  wide in a 48-point touch target, labelled "Open drawing". It was a filled
  button across the card; the owner, 2026-12-25: "A big button taking up the
  full screen eats up valuable real estate ... maybe just the Otherapp icon
  bare. Somewhere in a corner. Out of the way."
- On a wide card it is in the top row, before Snooze and Close, and costs no
  height. On a phone or a folded Fold that would take a third of the title's
  width, so it is under Close, still beside the title.
- Several drawings: the same one mark, and a tap lists them by title ("Roof",
  or "Drawing 2" for one with none). A mark each would be the same picture
  repeated, with nothing to say which is which.
- The mark is drawn as shapes (`drawings.luau`), so it is sharp at any
  density and needs nothing new of the hosts.
- The mark opens the document it showed when it was drawn, and only while
  the topic still has it; otherwise it says "That drawing is no longer on
  this topic."
- The address is built on the pad from the id. Nothing else of the row is
  ever opened.
- If no app takes the link: "Otherapp did not open. Is it installed on
  this device?" Never silent.
- `drawing/<topic>` (and `drawing/<topic>/2` for the second of several) is a
  place a reply can link to, drawn "✏️ Drawing: <chip words>". `pad_open`
  refuses it: another app opens on the owner's tap, never an agent's call.

## A document that belongs to no topic

`app:otherapp/doc/<id>` is a link to any Otherapp document, in the form
every other app's link has (app-links.md): a card's link (`"url":
"app:otherapp/doc/<id>"`) or a Markdown link in a reply (`[the
sketch](app:otherapp/doc/<id>)`). It opens the same `otherapp://doc/<id>`.
It has no place on the web, so where the app does not take it the pad says
"Otherapp did not open the link" and opens nothing else. `drawings.luau`
registers it with `applink.register`, and `topicdrawings.go` with the
service's `appLinkKinds`. For a topic's own drawing use `drawing/<topic>`:
it follows the topic when its document changes.

## Coming back

Otherapp's **Jevons** button opens `jevons://topic/<id>`. Both apps
register their schemes already (pairing uses them), so nothing is native.

`inbound.luau` takes `jevons://<address>` for the places a link in a reply
can name (`topic`, `topics`, `snoozed`, `usage`, `mac`, `settings`,
`devices`). Any app or web page can open such a link, so from outside it only
ever shows a place: the switches (`car`, `speaker`) and a drawing (which
would open a third app) are not taken. A link that starts the app arrives
before the topics are read; it is kept and tried again every 0.4 s for 45 s,
and then says "That isn’t on this pad now."

## "The owner drew"

When the owner sends words about a topic that has drawings, the service asks
Otherapp's daemon on this Mac one thing for each: has a person edited this
document since event `seq`? (`POST /v1/tools/call`, the daemon's own
`otherapp_recent` with `include_render: false`, so what counts as a
person's edit is Otherapp's rule, not a copy of it.) For each that has, the
message's machine line carries `[drawing <doc>@<seq>]`, where `seq` is the
event to look from.

- It is decided once a message and kept (`owner_word_drawing` in owner.db),
  so a later try of the same message says exactly what the first said.
- "Since" is the newest event an earlier message was checked up to, counting
  a message that carried a tag only once it landed in the conversation. A
  tagged message that is refused or withdrawn told the Overseer nothing, so
  the next message about the topic carries the tag again.
- A message about no card, or a card with no drawing, asks nothing and is
  byte for byte what it was before this.
- Otherapp not running, slow (800 ms) or answering an error: the message
  goes at once without a tag, the service logs `drawing tags: could not ask
  Otherapp about <doc>` once a document, and the next message asks again
  from the same event. The owner's words are never held for it.
- Where the daemon is: `otherapp` in `jevons.json` (an origin, or `off`),
  else the address in `~/.otherapp/daemon.json`, and only ever `127.0.0.1`.

This is the one place the design goes past "deep links only". The other way
to know (the way back carrying the revision in its link) misses every return
by the app switcher, which on a folding phone is most of them, and it would
make the tag depend on which button the owner happened to press.

## Not built

| Candidate | Why not |
|---|---|
| A drawing for a T3 thread | The owner: "we've kind of gravitated towards topics as the central theme". A specialist's thread has a topic, and so can have a drawing. |
| Opening at a part of a document (`?view=`, `?object=`) | Otherapp's link takes the document only today (its 🎯T104). |
| A preview of the drawing on the card | The card says where to go; Otherapp shows it. |
| Making the document from the pad | The Overseer makes it when it has something to put there. |
| Telling the Overseer without a message | Nothing is sent on the owner's behalf; the tag rides on what they say next. |
