# Camera watch

The owner, 2026-12-26, from the Fold while setting up a PC: "What would be
really cool is if Jevons could point the camera at the screen and just watch
what's going on."

The owner props the pad up facing a screen (a BIOS page, an installer) and
starts a watch from the conversation. The agent in that conversation can
then look at what the camera sees, as it changes, without the owner taking
and sending photos. Android first; the iPad is a filed target.

## What the owner sees

- **Start:** the attach row of the conversation (where Camera is) has "Watch
  a screen". It opens a sheet that says the agent in this conversation can
  see the picture and its text. A tap on `[[watch/on]]` opens the same
  sheet. The camera starts only when the owner taps Start watching there.
  When an agent opens the sheet, Start becomes available after the disclosure
  has been visible for a second. Android asks for the camera the first time.
- **While it watches:** the live picture, "🔴 Watching. The agent in “Conversation name”
  can see the picture.", and "Stop watching". The screen is
  kept on. Android's own green camera dot is up as well.
- **Zoom:** a pinch on the picture zooms the camera itself (the lens changes
  where the phone has one), so the part that matters fills the picture. What
  the agent gets is taken at that zoom: the picture shown is the picture
  kept. The zoom is kept across a restart.
- **Stop:** "Stop watching", Done, dismissing the sheet, or `[[watch/off]]`.
  It also ends by itself when Jevons leaves the foreground, when the camera
  fails, a call or another sheet covers it, or ten minutes pass without a new
  picture being kept. The sheet then says which ("Stopped: Jevons was no longer
  in front."). The camera runs only while its picture is on the screen:
  there is no watching behind a closed sheet or during a call.
- After a restart the sheet comes back (it is view state) and says "Stopped:
  Jevons restarted." The camera never starts by itself.

## The facts on sqlpipe

The device's `camera_watch` table has one row, with `name = watch`. The
row binds a new `session` to its conversation's `thread`. It has the on/off
state, start and end times, stop reason, zoom and change count. It also
contains the current frame, if any, including its id (`<session>/<seq>`),
score, capture time, dimensions, text and JPEG.

Saving a picture updates the frame and change count together. Ending a
watch updates the state and clears all frame fields in one write. An older
bundle's separate `camera_frame` row is deleted when the watch state is
restored. Whether the sheet is open remains a `view_state` fact.

The JPEG crosses sqlpipe as base64 text, sized for about a megapixel. Only
the latest shared frame is retained. An agent may already have received a
picture it asked for before the watch ended.

## Who decides what

- **Luau (`watch.luau`)** owns the sheet, the watch's state, when a frame is
  taken, what counts as a change, when the watch ends, the zoom that is kept,
  and the row.
- **The host** adds two primitives and no policy (Android: `CameraNode`,
  `TextReader`):
  - a `camera` node: the back camera's picture in the layout, at the node's
    `zoom`. It opens the camera while the node is in a visible window and
    closes it when it is not. It tells the module `<id>.ready` (with how far
    the zoom goes), `<id>.zoom` (the ratio a pinch ended on) and
    `<id>.failed` (why).
  - `host.camera_frame(options, cb)`: one frame of the camera that is
    showing. Always `grid`, a 32 by 24 grid of brightness as hex. With
    `image`, the JPEG at `max_pixels` and `quality`; with `text`, the lines
    read on the frame with where each is (ML Kit's Latin recogniser, whose
    model ships in the app: nothing leaves the phone).
  - Capabilities: `camera_view`, `camera_text`.
- Credentials are nowhere in this.

## When a picture is taken

Nothing is streamed. Once a second the module asks for the grid alone (a
frame the camera was showing anyway, averaged to 768 numbers) and compares
it with the grid of the picture it kept, each against its own mean so that
the camera's exposure settling is not a change.

- **Changed** (3% of the cells or more, by more than 14 of 255: a dialog, a
  new page, a highlighted row that moved): the picture is taken once two
  samples in a row agree (the screen has finished drawing), or after four
  seconds if it never settles, and never within three seconds of the last.
  `changes` goes up.
- **Changed a little** (0.4% of the cells: a counter, a progress bar): the
  picture is refreshed once the one kept is 15 seconds old. `changes` goes up
  only if the words read differently by two rows or a tenth of them.
- **Not changed:** nothing is taken or written.

So a still screen costs one small callback a second and no writes, and a
film playing costs a picture every few seconds at most.

## For the agent: `camera_look`

`camera_look {device, image, session, after, wait_seconds}` (`jevons mcp`):

- By default the answer is **words**: whether it is watching, the change
  count, the picture's id, age and size, and the text read on it. A setup
  screen is mostly text, and this is about a hundred tokens.
- `image: true` adds the picture as an image block: a JPEG of about a
  megapixel. Asked for only when the words are not enough.
- Pass the previous answer's `session` and `after` change count with
  `wait_seconds` to wait for another change. The wait stays with the first
  selected device and session. A replacement or service error interrupts
  the wait. The picture crosses the socket once, when requested.
- The service shares frames only with the conversation that started the
  watch, storing the thread id without its MCP prefix. The MCP server takes the caller's thread identity from its launch
  environment. This is a same-user convention and provides no cryptographic
  authentication.
- A watch that is off says why and gives no text or JPEG from the picture.
  An on row stops sharing when its newest capture or start is more than ten
  minutes old plus one minute of clock slack, or if the pad has not made an
  accepted sync request in two minutes. The tool says the pad has gone quiet.
- The words pass the redactor like any answer. The picture is not text and
  is not read by it: it is handed over only where the owner pointed a camera
  for an agent to see.

Nothing posts frames into the T3 thread. The agent pulls.

## Addresses

| Address | By a link | By `pad_open` |
|---|---|---|
| `watch` | Opens the sheet. The camera is not started. | The same. |
| `watch/on` | Opens the disclosure sheet. The owner taps Start watching there. | Refused: only the owner's tap starts the camera. |
| `watch/off` | Stops the watch. | Stops the watch. |

While the watch sheet is up, `pad_open` to any other place is refused (the
owner is doing something in it), as for Play.

## Testing

- `internal/webpad/luau/watch_test.mjs`: the module against a camera whose
  grid, words and failures the test sets.
- `internal/service/camerawatch_test.go`, `internal/cmd/jevons/cameralook_test.go`:
  the rows read, and the tool's words, picture and wait.
- `make android-watch-lab` (`cv -d watch-android-lab`): a private emulator
  whose back camera plays a film of two made-up setup screens, a minute each
  in turn; the journey starts a watch from the conversation, looks through the
  lab's own `jevons mcp`, and waits for the screen to change.

Measured on that emulator (cv job 10471): a look in words was 356 bytes
(about 90 tokens) for a screen of twelve lines; the picture was a
52 KB JPEG, 866 by 1154 (about 1,300 tokens as an image); a look that found
nothing new was 60 bytes.

## Not built yet

- **iPad and iPhone.** The module is shared; the iOS host needs the `camera`
  node (AVCaptureSession) and `camera_frame` (Vision for the words).
- **Framing off-centre.** The zoom is about the middle of the picture. A
  crop the owner drags would be a rectangle in `camera_watch`.
- **Watching beside the conversation.** The watch is a sheet over the
  conversation. A strip above the composer would let the owner read replies
  while it watches.
- **The agent told of a change** without asking. Another design: an analyser
  on the Mac that follows `camera_frame`.
