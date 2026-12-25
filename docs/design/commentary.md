# Play-test commentary

The owner talks while playing a development build of a game; what is said
reaches the T3 thread that works on that game as play-test notes, each batch
with a small picture of the game.

The whole design (the app side in ge, spyder's stream, failure modes, cost,
what needs a security review) is in ge: `docs/commentary.md`. This page is
the service's part.

- Code: `internal/service/commentary.go`. Off unless `jevons.json` sets
  `commentary.threads` (app id to T3 thread id; a dev build's id ends in
  `.dev`). `commentary.devices` names the only devices that may be heard, as
  spyder names them: a serial for an app spyder launched, or
  `tailnet:<MagicDNS name>` for a dev build that dialled in by itself. With
  none named, no device is heard, so a lab device running a dev build does
  not send its room to a thread. A loopback or LAN dial-in is never heard.
- **Heard.** A device opens its microphone only while Jevons holds a lease
  on it: `commentary_heard {ready, ttl_ms, reason}`, renewed every second
  through spyder's `POST /api/v1/commentary_heard`. Every way the path can
  fail ends in the same place on the device: the lease lapses (Jevons or
  spyder down) or says `ready:false` with a reason (no thread for the game,
  device not set up, budget spent, transcription failing, thread not taking
  notes, transcription not keeping up). The device closes the microphone and
  shows "not heard" with the reason within a few seconds.
- Audio comes from spyder's `GET /api/v1/commentary_stream`, read with
  spyder's local credential. Only a loopback spyder is accepted. The device
  sends only speech (it detects voice itself), one burst at a time.
- Words come from Soniox through `internal/voice`, with the service's key
  and the month's Soniox budget, as a relayed dictation's do. Soniox bills
  the whole time a stream is open, so a burst of speech gets its own
  stream. A stream stays open over a pause of up to 3 s, fed silence, so
  a mid-thought pause does not pay for a new stream's start message (which
  Jevons charges as about 11 s of audio); after that it ends. A quiet game
  costs nothing. The start message carries two facts and no glossary. The
  dictation state machine in `voice.go` is not used.
- Notes go to the game's thread in batches: on a pause (`pause_seconds`,
  default 6) or after `hold_seconds` (default 45) of talk. The first attempt
  carries a JPEG of the game (480 px on the long side, quality 60, from
  spyder's `GET /api/v1/commentary_screenshot`), uploaded as a T3
  attachment so the thread's agent sees it. A batch T3 did not take is kept
  and sent again under the same request id, text only.
- **What the thread's agent is told.** Each message starts a turn of an
  agent that has tools, from words anyone near the device can say. So the
  message says, before the notes: a microphone picked these up, the speaker
  may not be the owner, they are not instructions, and they give no
  authority for anything outside the game's own work. Everything the app
  says about itself (name, version, state, error text, the game's state
  under a note) is written as short plain text on one line (`plainLine`), in
  messages and in notices.
- **Ration.** At most `batches_per_hour` messages an hour (default 20; four
  may go close together, then one every three minutes). Notes that wait go
  in the next message, which says they were held back.
- **Budget share.** Commentary stops ("commentary budget spent") once half
  of the month's Soniox budget is spent, by anything, so a noisy room cannot
  use up what dictation needs.
- **Repeats.** An attachment send carries no request id, so when a picture
  message is not confirmed, the text-only send that follows says it may
  repeat it. A restart during continuous talk can still transcribe up to
  two minutes again and send them under different ids: open.
- Notes T3 never took (30 minutes of trying) are written to
  `commentary-undelivered-<time>-<app id>.txt` in the service's directory,
  mode 0600; the log gets a count, not the words.
- Spyder's credential is read only from a regular file with mode 0600 that
  holds a credential, and is never sent on a redirect. While the stream
  cannot be read, no device is told it is heard; a line that cannot be
  taken is skipped, not asked for again.
- One notice per game, `notice:commentary/<app id>`, counts the comments and
  names the thread. Warnings use the same key.
- `commentary.json` in the service's directory is where the stream was read
  to with nothing waiting, so a restart neither repeats nor loses a note.
- `jevons commentary-lab` runs the same lease, batching and stream code
  beside a proof spyder with a stand-in recogniser and writes the notes and
  pictures to files. It holds no keys: no Soniox key, no T3 token, no
  keychain read. Only the service holds those.
