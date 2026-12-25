# Opening a web page on the owner's pad

The owner, 2026-12-24, from the Fold, after a topic asked them to open Vellum
(a tailnet page) and try something: "Can Jevons open web links, not just show
me a link that I click?"

There are two ways a page comes to open, and who wanted it decides which.

| Who wants it | How | What the pad does |
|---|---|---|
| The owner asked for the page | `jevons open` (below), or a topic link with `"open": true` that they choose | Opens it in the default browser at once |
| An agent wants the owner to see one | the `open_url` tool of `jevons mcp` | Shows a card with the whole address. It opens when the owner taps **Open**, and otherwise nothing does |

Either way the conversation says what opened.

The service cannot tell the two apart by itself: `jevons open` is for a page
the owner asked for, and an agent with a shell can still run it. The tool
cannot: it only ever asks.

## When an agent asks (`open_url`)

- The card says an agent on the Mac asks, names the site, and shows the whole
  address exactly as it would be opened, however long. It has two answers,
  **Open** and **Don't open**. The page opens on the first and never by itself.
- The card stays ten minutes. Untapped, it goes, the request lapses and the
  tool says so. **Don't open** ends it as refused.
- One card waits on a pad at a time. A second ask is refused, with the time
  the first ends. A card never holds up a page the owner asked for.
- The address must be plain visible ASCII, on top of the rules below. What the
  owner reads must be what opens, so a letter of another script that passes
  for one of these is refused; an international name goes in its `xn--` form.
- The tool waits for the answer as long as it is told to, and gives a
  `request_id` to go on waiting with.
- A pad whose bundle is from before the card shows nothing, and the request
  lapses.

## When the owner asked: `jevons open`

Use the installed service's own binary and its home (the LaunchAgent names
both; never inherit `JEVONS_HOME`):

```sh
JEVONS_HOME=~/.local/share/jevons-standalone \
  ~/.local/bin/jevons-standalone open "https://vellum.example.ts.net/view?path=..."
```

- With no `--device` it goes to the paired, chat-enabled pad the owner used
  most recently. `--device ID|NAME` names one (an id wins over a name).
- It waits for the pad (up to two minutes) and exits **0 only when the pad
  opened the page**. It prints `Opened <host> on <pad>.` and the request id.
  Exit **3**: the pad refused (the reason is printed). Exit **4**: no pad took
  it in two minutes (Jevons was not in front, or the pad was offline). Exit
  **1**: anything else (the address was refused, no pad is paired, an earlier
  open is still waiting).
- `--no-wait` prints the request id and returns. `jevons-standalone open
  status REQUEST_ID` asks how it stands. `--json` prints the request.
- Only `https`. A user name or password in the address is refused, and so is
  anything with a space. **Never put a credential in an address.** The command
  and the logs name the host, never the address.
- One such open waits on a pad at a time; a second is refused until the first
  ends.

A topic link can say `"open": true` in the topics file
(`{"label": "Vellum", "url": "https://…", "open": true}`): choosing that topic
by hand then opens the page on that pad. Use it sparingly. A tap on the link
still works as it always did. The address must be https; a link that cannot open
is dropped, with the reason in the service log.

## The facts (docs/sqlpipe-model.md)

The request is a row, not a message. There is no ack or retry.

| Table | Where | Writer | What |
|---|---|---|---|
| `open_request` | the target pad's chat database | the service | one row per request, keyed by its own id: address, host, time, deadline (two minutes on; ten for an agent's ask), `state` (`requested` or, from an agent, `asked`; then `opened`, `refused`, `lapsed`) and `reason` |
| `open_outcome` | the pad's device database | the pad | its account of one request, keyed by the same id: `claimed`, then `opened` or `refused` with a reason |
| `command_note` | the pad's device database, shared by the service | the pad | the line "Opened <host> on <pad>." in the conversation, on every device |

- The pad acts on a `requested` row **before its deadline**, while Jevons is in
  front (Android and iOS refuse to start a page from behind another app, and
  say nothing). A request that cannot start waits for the app to come in front,
  up to the deadline; after that the pad leaves it alone. A pad that reconnects
  hours later replays nothing.
- An `asked` row the pad only shows (openlink.luau, `M.card`). The owner's tap
  claims it and opens it as below; the button names the request it was drawn
  for, so a tap that lands as one card gives way to another answers neither.
- It **claims** the row in `open_outcome` before it touches the host, so a
  repeated sync, a bundle reload or a restart cannot open the page twice. A
  wiped pad paired again within the window finds the row already `opened` (the
  service copied the outcome onto it) and does not open it again.
- The service copies the pad's outcome onto the row, so the request says how it
  stands to every reader. An outcome that arrives after the row lapsed still
  counts. A request nothing decided by its deadline lapses. Finished requests
  are forgotten after a day.
- "Most recently used" is the pad's own `device_view` row: in front now, or
  when it last left the front (`observeUse`, persisted beside the pad's other
  settings so an offline pad can be ranked).
- The host primitive is the existing `host.open(url, cb)`: `ACTION_VIEW` on
  Android (the default browser), `UIApplication.open` on iOS. Luau decides when
  to call it; nothing new is native.
- The line in the conversation is state the owner needs to trust what
  happened, not commentary: it is written when the host answers, whether the
  page opened or the pad could not open it. It has no words of the owner's
  before it (`acknowledge.say`) and goes nowhere near T3.

The other direction (the owner holds an address on a pad and the Mac opens
it) is Open on Mac: docs/design/open-on-mac.md, "A web address".
