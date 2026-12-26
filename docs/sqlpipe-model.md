# Jevons on sqlpipe: the fact model

Every exchange between a pad (the Fold, Pippa) and the Jevons service moves
onto sqlpipe as shared state. Each side writes its own facts as rows. Each
side reacts to the state it sees. Convergence of the replicas is the
delivery. No HTTP request or response carries app state. The exceptions are
voice audio, explained under "The voice boundary" below, and the few
requests listed under "HTTP paths this replaces" that carry bytes too large
for a row (a relayed speech clip, a picture) or ask the host's platform
(the notification permission).

The principles are the owner's (2026-12-14). They are written down in
sqlpipe's [docs/principles.md](https://github.com/marcelocantos/sqlpipe/blob/master/docs/principles.md)
and in `~/.claude/AGENTS.md`, "sqlpipe: shared state, not a message queue".
This document applies them to Jevons.

## What went wrong, and the rules that prevent it

On 2026-12-14 both pads showed "Not sent" for messages that had in fact
landed. Three faults combined:

- **Topics were keyed by position.** The `topics` table had
  `pk = position + 1` and `UNIQUE(id)`. When a topic was retired from the
  middle of the list, every id after it moved to another row.
- **The diff hit the UNIQUE constraint.** After the 19:14 service restart,
  each pad caught up by diff. sqlpipe applied the new rows before the
  deletes, so the moved ids collided on `UNIQUE(id)` and the diff failed
  with `diff patchset apply: not an error`.
- **The pad timed out.** The Fold refused 1,964 catch-ups in 7 minutes. No
  ack row could reach it, so its 45 s request timeout said "Not sent", and
  the topic note said "not told".

Two more faults of the same class turned up the same day. Both are about
key shape and schema evolution:

- **Sparse keys hang the first sync.** A row key near 2^52 hung sqlpipe on
  its first sync. The diff walks every bucket between the smallest and the
  largest rowid, so hash-like keys are unusable until sqlpipe changes (see
  below).
- **New tables break installed apps.** The Android replica tracks a fixed
  list of tables compiled into the APK. Adding a table to `chat.sql`
  stopped the chat syncing on every installed device.

Rules:

1. **Each table's key is chosen on its merits, and the tables below say
   why.** Owner, 2026-12-14: a key that identifies the content is usually
   right but not always, and SQLite's rowid is heavily optimised and
   worth using. The library will not constrain the choice: sqlpipe is
   gaining text, composite and WITHOUT ROWID keys, with buckets by a hash
   of the key (protocol 10).
   - **Rowid (`INTEGER PRIMARY KEY`)** where the row has no better
     identity, or where order and locality matter: what the pad writes in
     sequence (owner messages, dictations, its log), and T3 messages in
     thread order. The writer assigns it once and never moves it. Where
     the row also has a natural identity, that goes in a UNIQUE column
     beside the rowid.
   - **A natural key** where the row is its identity and order does not
     matter: a topic by its id, a setting by its name, a picture by the
     SHA-256 of its bytes, a speech wish by message and voice.
   - **Ids that leave the device are stable.** An owner message's id is
     `<device>-<generation>-<rowid>`, and T3's clientRequestId is
     `jevons-pad-<id>`. The generation is a random id chosen when the
     device database is created, so a reinstalled pad that counts from 1
     again never repeats an id.
   - **A fact about the other side's fact shares its key.** For example,
     `landing` is keyed by the owner message's rowid.
   - **Never key by list position or arrival order of a list that
     changes,** and never delete and refill a list. A writer upserts by
     identity.
   - **Until the library work lands,** only rowid keys are possible, so a
     table whose natural key is text uses a writer-assigned rowid with the
     natural key UNIQUE beside it, and switches later.
2. **A UNIQUE natural key beside a rowid is safe when its writer never
   moves an identity to another row.** The 2026-12-14 fault was rows keyed
   by list position, so ids moved between rows, combined with sqlpipe
   applying a diff's inserts before its deletes (sqlpipe change 3).
3. **Each table has exactly one writer.** The pad writes the up tables and
   the service the down tables ("Topology"). A side never writes the other
   side's tables. It writes its own fact about them.
4. **No acks, timeouts or retries between pad and service.** A bubble's
   state is a query over facts. Retries live only where Jevons talks to a
   system that is not sqlpipe (T3, Soniox, Google TTS), and their state is
   written as facts so the owner can see it.
5. **Adding a table or a column never breaks an installed app.**
   - A replica takes its schema from the master, all tables included. It
     never uses a list compiled into the app.
   - The pad's own tables are declared by the bundle, not the APK, through
     one host primitive that applies a DDL with sqlift.
   - Readers name the columns they use, and treat a missing table or
     column as empty.
   - Changes are additive. A column or table is removed only after no
     served bundle reads it.
6. **State comes in two kinds only** (see "Two kinds of state" below).
   Shared state is on sqlpipe and survives every restart and upgrade.
   Local state is held in memory and resets when the app restarts.
   Nothing else is kept on a device, credentials apart. Both databases
   are on disk on the side that writes them. A replica is always
   rebuildable, so it may be thrown away.

7. **The view is a function of the replica, and what the owner has seen
   never leaves it by a guess.** A message of the owner's, once shown, goes
   from the transcript only when the thread's own copy of the same message
   (matched by its id) takes its place, when the transcript no longer
   reaches back to it. Never by a clock, and never because the thread has
   "moved on" (2026-12-17: the Fold lost a dictated message that way). T3
   lists a message sent during a turn only when that turn ends, so one
   absent from the thread may simply be queued (2026-12-19: a question
   hidden for 30 s by a ten-second give-up). When the replica has listed
   the thread's messages of the owner for ten seconds without it and with
   no turn under way, the bubble stays and says it is not in the
   conversation yet. That note is words about the time that has passed, so
   a clock moment makes it; no clock takes a message away or reads anything.

   The transcript is one question asked of the two replicas, and asked
   again whenever either changes (transcript.luau, `assemble` in
   chat.luau): the thread's newest 64 `message` rows in T3's order, then
   the owner's `owner_message` rows that have no copy among them and are
   no older than the oldest row shown. There is no cursor, no window kept
   between reads, no list carried from one read to the next and no timed
   read. What the pad holds besides is a memo of that answer, safe to
   throw away. (A message of the owner's with no copy yet is placed after
   the thread's rows, not by its own time: the pad's clock and T3's are
   two clocks, and it is the newest thing said.)

## Two kinds of state

Rulings by the owner, 2026-12-14: "Topic order is in the grey zone… I'm
inclined towards them being server side… because Pippa and fold are just
two views onto the same conversational flow. Whether a topic is expanded or
collapsed, however, feels local… I wouldn't expect expand/collapse status
to survive an app restart." Then: "the local state is that which stays in
memory and thus doesn't persist anywhere, let alone across devices."

- **Shared state is on sqlpipe.** It survives a restart, an upgrade and a
  reinstall, and every device sees it. The Fold and Pippa are two views of
  one conversation, so a fact about the owner (which topic they chose
  last, how a message was received, their voice and pause settings) is the
  same on both. A fact about one device (its draft, its notification
  permission, its app version) lives in that device's own database, where
  the service and every later version of the app can read it.
- **Local state is held in memory.** It is presentational, resets when
  the app restarts, and is never written anywhere: whether the attach row is open, the
  usage meter's last width. Which topic is selected is not local: the
  selection is shared, so it survives an upgrade and is the same on both
  devices (the Overseer's reading of the owner's rule, 2026-12-15).
  A bundle reload hands it over in memory; an app restart starts it
  afresh.
- **Nothing else.** No SharedPreferences, UserDefaults, files or Luau
  key-value store holds app state on a device. The exceptions are
  credentials (the pairing token, short-lived voice keys), held by the
  host and never by Luau or sqlpipe, and the sqlpipe databases
  themselves.
  The keystore is not a Luau key-value store either: no host function reaches
  it (the `credentials` check fails the gate on one). Something that must
  survive a bundle reload is a fact: a row in the device's own database, with
  the time it was made and
  the time it lapses when it lapses. Car mode's choice to leave or enter
  (`car_override`, 2026-12-23; first kept in the keystore, which was this
  fault) and the cars the Mac names (`car_listed`, as keyed hashes) are such
  rows. What is true of one device is not a queue.
- **The shared-choice pattern.** A fact the owner makes on one device and
  every device must show (topic order and reactions today; settings next)
  is written by each device into its own database, keyed by what it is
  about, with the time and the device. The service keeps the latest per
  key and writes it into every chat database. No device writes another's
  rows, so there is one writer per table (rule 3), and the latest choice
  wins everywhere. Topic order works this way: `topic_selection` (pad) →
  `topic_choice` (service).
- **Settings are rows, watched.** A setting's value is its `setting` row
  and nothing else; whoever shows or uses it watches the rows
  (`facts.watch`, over sqlpipe's query watch) and the Settings sheet
  watches only while it is up. The list of settings, whose each is and how
  the Mac reads them: [design/local-config.md](design/local-config.md).
- **Enforced in code.** `scripts/check.py storage`, part of
  `make check-source` and so of the gate, counts every use of device
  storage in the bundle and both hosts (`host.pref`, `host.set_pref`,
  `host.journal`, SharedPreferences, file writes,
  UserDefaults) per file, and holds the count to
  `scripts/storage-baseline.json` in both directions. A new use fails the
  gate. Removing one means rewriting the baseline in the same commit
  (`scripts/check.py storage --write`), so the count only moves on
  purpose.

### What a device says is ephemeral

The owner, 2026-12-21: "Anything received from a device should be
considered ephemeral. And if it needs to be persistent, it should be
replicated on a core table that the server owns." A pad can be wiped at any
moment, and the service drops its copy of the pad's tables at every start.

- **What lasts is written to a table or file of the service's own before
  the service acts on it or tells the pad.** The owner's words are in
  `owner_words` (`owner.db`) before T3 is asked to take them. Recovered words wait for another tap.
- **A wiped pad paired again is given it back** through its chat database:
  words T3 does not have (`owner_words`), reactions, topics, learned words
  and cars as every pad has them, and its settings (`remembered`).
- **Each setting has its own time.** Pause, hands-free silence, cue,
  recognition, fallback, speech source, hosted voice, recipients and
  inverters are shared. Left-handed layout, mute, muting other media,
  always listen, the fitted voice check and native voice id belong to
  the pad by its pairing name. A removal is a dated choice too.
- **The rest goes with the pad on purpose:** unsent drafts, what it has read
  aloud, its log, and the recordings' numbers behind a fitted voice check.
- **Enforced in code.** `padTables` in `internal/service/padtables_test.go`
  names every table a pad writes as gone with the pad (and why) or kept (and
  where). The gate fails for a table that is not there, and writes a row of
  each kept one, wipes the pad, pairs it again and looks for it.

### Commands the pad answers itself

The owner, 2026-12-22: "As far as the user's concerned, it's just a
conversation." "This is home" saved a place and the message vanished. Words
the pad takes as a command (a place, a location share, a note to the wife,
stop practice, forget trips) stay in the conversation as the owner's
message with a short reply from Jevons under them, on every device, and the
agent hears neither.

- The pad writes a `command_note` row (words, reply, thread, `position`).
  `position` is the newest thread message's and a fraction after it, so the
  pair sits where it was said among T3's messages. The reply is revised in
  place when the outcome is known later ("Saving home…", then "Saved
  home.").
- The service keeps the notes a week in `command-notes.json` (`kept`, in
  `padTables`) and writes them to every pad's chat database (`command_note_shared`),
  as it does reactions. Nothing goes to T3.
- The transcript merges them with the thread's messages by position
  (`acknowledge.luau`, `transcript.luau`), so replies that are spoken are
  spoken by the same rules as any reply.

### Parked drafts

The owner, 2026-12-23: "I often want to park a half completed message to
focus momentarily on something else." A fast swipe right across the message
box sets the draft aside; a fast swipe left clears it, after a question. A
parked draft is a fact, not a message in flight: one row keyed by its own id,
the same on every device, which is never sent and never waits to be
delivered.

- The pad writes a `parked_draft` row (thread, words, the card that was
  selected, when it was parked). Bringing it back or clearing it is a later
  `updated` on the same row with `gone` set, so a restore on the Fold and a
  restore on Pippa converge on one row and it cannot come back twice. The row
  is written before the box gives the words up: they are never in neither
  place, and a failed write leaves them in the box.
- The service keeps the latest row of each id in `parked-drafts.json` (`kept`,
  in `padTables`) and writes them to every pad's chat database
  (`parked_draft_shared`). A parked draft stays until the owner decides, 180 days at
  most; one that is gone stays a week as the fact that it is. Nothing goes
  to T3.
- A pad reads its own rows and the service's together, the later `updated` of
  each id standing, so what was parked is on the screen at once and a pad that
  has been wiped shows what the service kept.
- Only the words are parked. Images staged in the box belong to the
  conversation's stage and stay on it.

### One submission

A pad writes a message with a new id, the thread it was written for, the
words, and the time of the tap. A picture belongs to that submission by
content hash and crop. For an edit the original message and its old words
matter too. For a card answer the question and choice matter. These facts
remain valid independently of the pad's pairing.

The service commits these facts to `owner_words` before calling T3. It
freezes the T3 request id there using the first pairing and the pad's id
for the submission. The order is the service's insertion order within the
conversation, so two pads need no shared clock. An earlier undecided row
holds later submissions until it lands or needs the owner's decision.
The service commits an outcome before updating the conversation, the
pad's landing or the other pad's copy. The indexes used to display a
question, picture or receipt can be rebuilt from disk.

A device exchange can present fresh words. Two minutes leaves room for a
short outage and several slow T3 calls while keeping a tap tied to the
conversation the owner saw. A restart or a gap in contact ends that
permission. Every exchange arms the two-second check that decides what it
left open, so words no pad presents again cannot hold later ones. A
thread change, different original wording or a question
that no longer matches also stops the send. A timer can stop a send. It
cannot start one.

T3 can accept input and lose the reply, and can hide input until a turn
ends. The service searches T3's history by the frozen request id or by
an attachment upload id, back to when the message was written: the whole
of a long conversation cannot be read in one try. A match settles the
row. An absence is inconclusive. The owner sees the words and can choose Send again.
That creates a new submission linked to the old one. One transaction
chooses a single successor across both pads. A withdrawal leaves a
durable record. The service keeps the bytes of a picture while any
submission that can still use it refers to them.

The original
journals and chat databases supply earlier outcomes. An import marker
is written after conversion. If the owner store disappears the service
shows a storage notice and stops taking submissions. That the store was
made is a row of `trust.db` (`service_store`). Restore from a verified
backup with the service stopped. Do not remove that row to make a new,
empty store.

For rollback stop the service and preserve the current store, journals
and picture directories. Install the gated Step A build with
`scripts/install_service.py --rollback <revision> --override "submission rollback"`
from the live checkout. The installer keeps the full databases and
referenced pictures in `schema-backups` before removing unknown columns.
The old build cannot interpret later per-choice clocks or uncertainty
metadata. Keep pads disconnected until the operator checks any
post-upgrade submissions. To return to the migration point use the
pre-migration snapshot only if no newer choices or submissions need
preserving. Otherwise restore the complete matched backup following
`scripts/schema_rollback.py` and account for intervening writes.

### Where each piece of device storage goes

What the 2026-12-14 audit found, and where each piece belongs. Items marked
done have moved; the rest are named for the slices below.

| Today | Kind | Goes to |
|---|---|---|
| Topic MRU order (`topics.memory.mru` in the chat state) | shared | `topic_selection` → `topic_choice` (done) |
| Topic focus mark (`topics.json` `focus`) | shared | `topic_source.focus` (done) |
| Which topic is selected (open) | shared | `topic_pick` → `topic_selected` (done) |
| Whether the topic list is open | this device | `view_state` `topic_strip` (done) |
| When the attach row last opened (`chatAttachOpened`) | local | memory (done) |
| Whether the owner muted this pad's voice (`jevonsOutputMute`) | a fact of the device | `output_mute` (done) |
| Usage meter width (`usage.meter.width`) | local | memory (done) |
| Composer draft (`jevonsChatDraft`) | shared, per device | `thread_draft`, one row per conversation (done, 🎯T1477). The old preference and the one-row `draft` are read once and no longer written |
| Send journal and outbox (`jevonsChatJournal`) | shared | `owner_message` and `landing` (done, 🎯T1477: the journal, the outbox and the send timer are gone). Edits are `owner_message` rows too (`exchange.edit`). The preference is no longer written; one an earlier bundle left is taken up once into the draft (its unsent words) and deleted |
| Whether the owner was asked for notifications (`jevonsPushNotificationsAsked`, `jevonsTopicNotificationsAsked`) | per device | a `setting` row, `notification_permission_asked` (`facts.flag`). The old preferences are taken up into it and deleted |
| Whether the owner was asked for an Android permission (`permission.asked.<name>`, `screenshots.asked`) | per device | a `pad_state` row, `permission_asked/<name>` (`AskedFlags`). The old preferences are taken up on first use and deleted |
| The device this pad paired as (`jevonsPadDevice`: id and the owner's name for it) | the service's | `pad_device`, one row the service writes in the device's chat database when its session opens, so a rename on the Mac reaches the pad. It is a label, not a credential, so it is not in the keystore: the token stays there and nothing else does. The preference is deleted at startup |
| The whole chat screen, saved by Android at every change (`session` in SharedPreferences: transcript, outbox, notes, topic memory) | none: each part is already a row, or local | removed, and the old copy is deleted at startup (done, 🎯T1477) |
| A tap on the composer before it takes input | local | memory, for the conversation and the composer it was made in (done, 🎯T1477) |
| Topics memory: answered, asked, said, finished, attention | shared | `topic.answered_hash` and pad facts; the rest to memory (slice 3) |
| Pause, hands-free silence limit, cue, recognition, fallback, reply source and hosted voice | shared | `setting` rows by preference name (`jevonsVoicePause`, `jevonsHandsFreeQuiet`, `jevonsVoiceCue`, `jevonsVoiceRecognition`, `jevonsVoiceFallback`, `jevonsVoiceSource`, `jevonsVoiceHosted`), each with its own `at`. The service adopts a row whose `at` is newer than its own clock for that choice (`takeVoiceSettings`) into `remembered`, and every pad reads the result in `voice_settings`, which carries each choice's clock (`at`). No dirty, in-flight or stale flag on either side (done, 2026-12-23). |
| Always listen and the fitted voice check | per device | `ears`, `voice_check` |
| Mute other media (`jevonsMuteMedia`), the device's own reply voice | shared, per kind of device | `setting` → `remembered` (done) |
| Left-handed layout (`jevonsLeftHanded`) | shared, per kind of device | `setting` → `remembered` (done). The old preference is read once |
| Reactions (`jevons.reactions`) | shared | `reaction` and `emoji_use` → `message_reaction` and `emoji_choice` (done). The old preference is deleted on startup. |
| Notification permission asked (`jevonsPushNotificationsAsked`, `jevonsTopicNotificationsAsked`) | shared, per device | `device_view.notification_permission` (slice 4) |
| Saved voice clips (`jevonsVoiceClips` and the clip audio files) | removed | the owner, 2026-12-15: no clips. Dictation audio is in memory only and dropped once its words land; the first start of a build deletes the old store (`SavedClips`) and the bundle the old preference. Doubted words are local state in memory (`doubts.luau`). `scripts/check.py voice-audio` fails the gate if the voice path touches storage (done) |
| `host.record_audio` (iOS `AudioDesk.record`: AAC to a temp file, read back, deleted) | removed | it had no caller; no host records audio now (done) |
| Pad device id (`jevonsPadDevice`), install id (Android SharedPreferences) | identity | stays with pairing, beside the credential; named, not moved |
| Pairing token (SecureStore, `PadToken`) | credential | stays host-only |
| Speech mute (`Speech` MUTED_PREFS) | shared | `setting` (slice 4) |
| Bundle cache (`PadSession` CACHE) | code | stays: it is the code to run, not state; the service serves it again on demand |
| Exit report cursor (`ExitReporter`), log staging (`LogJournal`, `HostLog`), busy marker (`BusyState`) | diagnostics | `pad_event`, with the host writing what Luau cannot (slice 4). **Android, done (2026-12-23):** `HostLog` and `ExitReporter` write straight into `pad_log` through the device database's writer (`PadLog`, `DeviceSync`); the prefs queue (`exit.queue`, `exit.runs`, `exit.lastReported`) and the file journal (`filesDir/jevons-log`) are migrated once and deleted. An exit is the row `{"id":"<pid>@<time of death>"}`, written once however many starts read the platform's record. Lines logged before the database opens wait in memory (2,000, oldest first, the count of those turned away written as a line), as on iOS; a crash in that window is told by the platform's own exit record at the next start, with the exception's head in the record's process-state summary. `pad_log` is bounded in three tiers: 2,000 ordinary rows, 400 error and fatal lines, 100 exits (the newest of each), pruned when the table passes their sum by 256. iOS already wrote this way and has no exit report. |
| Shared, picked and captured media (`SharedFiles`, `Media`, `Audio`, `Screenshots`) | transient | temp files that live only until sent |
| `host.files` store (`HostFiles` on both hosts) | removed | it had no caller; `HostFiles` keeps only handles and disk space (done) |
| iOS `host.pref` (`UserDefaults`) | the store above | removed once its last caller moves |

## Facts are written when they change, never because a pad synced

A pad's sync is transport. The service writes a fact when the fact
changes: a device's facts arriving (its database's rows changing), T3's
thread changing, `topics.json` changing, a timer the fact itself sets (a
send's backoff at the T3 boundary). It writes it into every device's
database that should hold it, not only the one that happened to sync. A
sync with nothing new writes nothing (`TestASyncWithNothingNewWritesNothing`
holds this; it watches the chat database's change sequence across
repeated syncs).

Done (2026-12-15): the shared topic order is written to every open
device's database as one device's choice arrives; the owner's messages are
considered in conversation order during a live device exchange;
the usage trend is written when it is counted. Plan limits are written
when a source refresh changes a pool, its provider's freshness or the
feed's health.

The service watches its thread once for all open sessions. It watches
`topics.json` from startup, even before the first pad connects. Each
chat-enabled master gets the topics in file order. A master with no
session opens for the projection and closes again. The first sync and
that projection are mutually exclusive. The pad applies its own display
order (selection, focus, attention, recent choices, then file order).
The chat handler only exchanges link
data. The pad writes `device_view.seen_position` from the foreground
transcript. A page cursor can include items it never showed.

Journey exception for 🎯T1482. Connecting a pad opens its master and
repairs the stale rows, hiding the failure. In the service gate,
`TestTopicMastersFollowTheFileBeforePadsReconnect` reads both SQLite
masters independently after a restart, then checks the replicas as
the pads return. The test uses a stand-in conversation. No conversation
request is needed to project the file.

Slice 4 removes the remaining request rows and their `ack` rows.

## Topology

The owner, 2026-12-25: "it doesn't need to be two databases. We already
implemented the ability to express multiple different channels in either
direction off a single database." So there is **one database per paired
device**, held at both ends, and **one address**, `POST /v1/pipe/sync`.

| End | File | Holds |
|---|---|---|
| the pad | `jevons-device.db` | the pad's own tables (it writes them) and the service's (copies) |
| the service | `chat-<device digest>.db` | the service's tables (it writes them) and that pad's (copies) |

Each file carries two sqlpipe channels: a Master for the tables its own side
writes and a Replica for the other side's, on one connection, each with its
own sequence key (sqlpipe v0.41.0 and later, `tests/test_channels.cpp`; the
pin is v0.46.0).

Where a document says "the device database" it means the pad's own tables in
this file, and "the chat database" the service's: until 2026-12-25 they were
two files.

| Channel | Direction | Tables | Keys (Master, Replica) |
|---|---|---|---|
| up | pad to service | "The pad's facts" below, with `pad_state` and `pad_log` | `seq` on the pad, `up_seq` on the service |
| down | service to pad | "The service's facts" below | `seq` on the service, `down_seq` on the pad |

- **Who sees what.** A pad's rows go up to the Mac and nowhere else: there is
  one file per device on the service, and nothing copies a row of an up table
  into another device's file. What every device shares (topics, the
  conversation, topic order, reactions, notes, parked drafts, settings that
  are global) is a down table, which the service writes in every device's
  file. A choice made on one pad reaches the others only through the service's
  own table for it: `topic_selection` (up) to `topic_choice` (down), `setting`
  to `remembered`, `reaction` to `message_reaction`, `command_note` to
  `command_note_shared`, `parked_draft` to `parked_draft_shared`.
- **A name belongs to one side.** One database has one table of a name, so no
  up table shares a name with a down table
  (`TestNoTableIsWrittenByBothSides`). The service's copies of command notes
  and parked drafts were renamed for this.
- **Neither end has a list compiled in.** Each side says which tables it
  writes, in the header `X-Jevons-Tables`: the pad with everything it sends up
  (so a service that has restarted needs nothing it once knew), the service in
  every answer to a message that opens a round of the down channel, or to none.
  A pad that still has rows opens with what it holds, never asking first, and
  a replica that is missing one of the names matches no schema and stops
  (`TestAPadBehindByATableAndAColumnCatchesUpInOneSync`). The receiver opens
  its Replica over exactly those names, so a table either side adds never
  stops an installed app syncing.
- **A replica is never opened without that list.** sqlpipe reads an empty
  filter as every table, and a replica of every table that adopts the other
  side's schema drops what the other side does not have: on the pad, the
  owner's drafts. `PadChannels.h` and `link.claim` open none until they have
  names, and refuse a name the receiving side writes itself.
- **The names received are kept** in the same file (`_jevons_incoming` on the
  pad, `_device_table` on the service), which is how each end tells its own
  tables from its copies after a restart.
- **Rebuilding.** A down channel that cannot be made to agree drops the
  tables it brought, those only, and converges from empty. The file is never
  deleted: it holds the pad's own facts.
- **What a device says stays ephemeral on the service.** The service drops a
  pad's tables from the file when it opens and when it closes it, with
  `secure_delete` on, and the pad gives them again. Nothing acts on rows a
  pad has not presented since the service started, as when they were in
  memory.

### The exchange

A request carries messages tagged with the role of their sender (sqlpipe's
`PeerMessage`), so one address serves both channels, in one request or in
two at once. A held read (`X-Jevons-Wait`) waits on the down channel alone;
the pad sends its own rows beside it, and neither waits for the other.

| The pad sends | It means |
|---|---|
| `X-Jevons-Tables: a,b,...` and no body | My up channel starts (again) and writes these: converge with me |
| the same, and messages as master | changes to my tables, or answers to the service's round |
| messages as replica | my down channel's round, or acknowledgements |
| nothing, with `X-Jevons-Wait` | tell me when a table of yours changes |
| nothing at all | which tables do you write? (and anything new) |

### Moving from two databases (2026-12-25)

`jevons-device.db` is the pad's file and stays where it is, so drafts, the
selected topic, view state, settings and `pad_log` are not moved at all. The
old replica (`jevons-replica/chat.db`, `jevons-chat.db` on iOS) is copied in
once, table by table in one transaction, so that the conversation is on the
screen before the first sync, and then deleted. A copy that fails is logged
and the tables come from the service instead: everything in it can be
rebuilt.

`/v1/pipe/chat` and `/v1/pipe/device` are gone. An app from before this
cannot sync until it is updated; its facts wait in its own database.

An app rolled back to before this opens the same `jevons-device.db`, and
loses nothing, but takes the service's tables in it for its own.

## The voice boundary

Rulings by the owner, 2026-12-14: voice audio is the one exception,
because of its latency requirements.

- **Audio goes direct where a short-lived credential exists.** Dictation
  audio travels on a direct link between the device and Soniox. The service
  mints a credential that expires for each stream and hands it to the
  device's native host outside sqlpipe. A credential is never staged in a
  replicated database and never reaches Luau, and a key of the service's own
  never leaves the Mac. Google Cloud TTS has no short-lived credential for the
  key the Mac holds, so a spoken reply is made by the Mac and sent as a clip
  (`POST /v1/speech`, 2026-12-25).
  A separate worker builds that transport ("Jevons: direct device links
  to voice providers").
- **Everything around the audio is state.** That covers the dictation
  itself (`dictation`, pad), the transcript as it settles, the topic it
  used, and its outcome with any failure (`transcript`). A restart or
  upgrade in the middle of a dictation keeps the settled text and says
  what happened.
- **Who writes the transcript.** The device hears the provider directly,
  so it writes `transcript` into its own database. The service writes
  allowance and provider status into `capability`.
- **Still running:** `/v1/pipe/mic` and `/v1/pipe/words` are the audio
  relay for a recognition the device does not hear directly. The service
  serves them (http.go, each with its own lock and a throwaway in-memory
  database) and the hosts dial them (Android `VoicePipes`, iOS
  `HostedRecognition`). They are not retired (checked 2026-12-23): no
  dictation of the owner's went by the relay that day, but both hosts'
  direct recognition hands a dictation to it, audio and all, when the
  direct link fails part way or a key cannot be minted for a transient
  reason (credential.go `quiet`), and the lab's hearing (`--relay-voice`)
  and the hands-free journeys run on it. Removing it would turn a
  transient Soniox failure into lost words.
- **Why this matters:** on 2026-12-14 at 19:46 the Fold's dictation failed
  with "voice connection fell behind". The service dialled Soniox inside
  the mic request, under the audio lock, with a 4 s timeout, while the pad
  buffers only 5 s of audio. A direct link removes that hop.

## Device clocks

A fact that two devices can both choose is decided by time: the later choice
stands. The times come from clocks nobody controls, so every reader of a time
knows whose it is. On the pad that is by construction: `clock.luau` has no
function that takes a time without saying its origin (`clock.heard` and
`clock.replicated` for the service's, `clock.kept` and `clock.stray` for a row
the pad wrote itself, `clock.choice_ms` for a new choice), and
`TestPadAndServiceShareOneClockSlack` fails if an origin-blind one comes back.

* **One slack.** A time is "ahead" when it is more than one minute past the
  clock it is tested against: `deviceClockSlack` in the service,
  `clock.SLACK_MS` on the pad, held equal by that test.
* **The service's times are never tested against a pad's clock.** The service
  takes no device time ahead of its own clock (`aheadOfClock`: settings, car
  flags, reactions, remembered rows, topic picks, selections and snoozes,
  command notes, parked drafts, log lines and exits, dictations, removals,
  unnamed speech fetches), and when it starts it holds every time it stored
  to its clock (`heldTime`: selection, snoozes, topic order, cars, reactions,
  command notes, parked drafts, remembered rows). So a time in its replica is
  one it vouches for. A pad whose clock is behind hears it and dates its next
  choice one past it (`clock.choice_ms`): the owner's tap on a slow pad is
  later than what it replaces, and is taken. What the pad has heard is what
  the service holds *now*: each source (a table, a message) is read again as
  it stands and replaces what it said before, so a time the service lowered
  (at its start, `heldTime`) is no longer stamped past; a read of the chat
  replica counts only while the replica is live, because before then it holds
  the copy the device kept (`clock.replicated`); and a lowering is a
  `clock.turned_back` too, so the pad looks for strays again.
* **Every choice is stamped `clock.choice_ms`.** A row that the later of two
  devices stands for (settings, ears, mute, a voice check, a person's place,
  a module, the owner's pitch, a parked draft, reactions, car flags, topic
  picks) takes its time from `clock.choice_ms()` (`facts.choice_ms()`), never
  from the wall clock alone, which a slow pad's choice would lose with.
  `last_writer_test.mjs` reads the bundle and fails when such a statement takes
  `clock.wall_ms()` or `facts.now_ms()`; a statement that is no choice (one
  writer, read back as it stands) is listed there with its reason.
* **A pad's own time is vouched for** while it is no more than the slack past
  the pad's clock or the latest time the service has told it. One further
  ahead is a *stray*: the pad wrote it while its clock ran fast, and the
  service did not take it. A stray is never carried into a later time.
* **What becomes of a stray is the fact's own.** A standing choice (a setting,
  a remembered row or its removal, a reaction, an emoji's use, a car flag) is
  kept and dated again as a choice made now, in the order written
  (`facts.settle`), so the service takes it and a later choice anywhere beats
  it. The price: a choice of the same fact made on another device between
  the stray and its re-dating loses to it. A passing act (a topic pick, a
  snooze wish, a topic selection) is withdrawn: the row is deleted
  (`withdraw_strays`), and the strip shows what the service holds. Replaying
  a tap long after it was made would move the owner somewhere they no longer
  expect.
* **When the pad looks.** At start, and again whenever its wall clock is seen
  put back by more than the slack, or the latest time the service holds goes
  down (`clock.turned_back`), which is how a clock put right by the network, or
  a service that held its times to its clock, looks from inside. A pad that
  cannot read its tables to look says so once and tries again after 30 s,
  not on every change.
* **The pad's wall clock** is `os.time()` plus the uptime's fraction. It is
  anchored again on any read where the uptime count has fallen behind
  `os.time()` (iOS stops its uptime in sleep) or run more than 2 s ahead of
  it (the clock was put back). No host primitive is involved.
* **A pad whose clock is fast now** is not heard until its clock is right:
  the service refuses each row and logs it, at most four lines a kind of row
  a session and then one saying more are not logged. Its rows stay in its
  tables. Once the clock is right the standing choices are re-dated and
  taken at once.
* **Cursors.** A cursor over device times that is past the service's clock is
  brought back to one slack behind it (`settledCursor`), so lines truly
  written since are read. A dictation dated ahead is skipped (its timing and
  outcome are not voiced, and it moves no cursor); it is named in the log
  like any row dated ahead: once a row a session, at most four lines of a
  kind, then one saying more are not logged.
* **What this cannot decide.** A pad that has been offline since it started,
  with a slow clock, has heard nothing from the service: a row it wrote on an
  earlier run to beat a service time looks like a stray until the replica
  arrives. Modules hear the service's rows of a fact before judging their
  own, so this needs the replica to be empty, not merely stale. And a pad
  whose clock stays fast for good is never heard: the service logs it, and
  its choices reach no other device.

## The pad's facts (up channel)

| Table | Key | Why this key | Columns | Meaning |
|---|---|---|---|---|
| `pad_state` | (`pad_id`, `running_apk`) | One installed Android package per device. | `value` (version code, revision and Android installation time), `at` | The native build reporting from this process. |
| `owner_message` | rowid; `id` UNIQUE | Written in sequence, sent in that order; the id (`<device>-<generation>-<rowid>`) is what T3 sees. | `thread_id`, `text`, `spoken`, `written_at`, `draft_no`, `topic_id`, `ask_hash`, `option`, `draft_rev`, `resends`, `pictures`, `about`, `about_name`, `voice_reply`, `voice_cancelled`, `voice_run`, `voice_position`, `began_over`, `began_run` | The owner wrote this message. A dictated send (`spoken`) opens its own `voice_reply` in the same insert. It stays empty until this device has a durable verdict for the answer, then names the agent item. Typed and older rows have NULL. The owner can cancel an outstanding answer. The run and position identify its place in the transcript even after the owner bubble leaves the page. `pictures` names its images, one per line, each `<hash>` or, cropped, `<hash>#x,y,w,h` (the part shown, in the kept picture's own pixels; crop.luau, picturecrop.go). `about` and `about_name` are the card selected when it was written, by id and by the badge it had then (empty when none was); a send again copies them from the refused message, so the agent is told the same whenever it is delivered. `draft_rev` is the revision of the conversation's draft that it is (see `thread_draft`): writing the message spends that revision, in the one statement. `resends` is the refused message this one replaces. `draft_no` is an earlier bundle's count. `topic_id`, `ask_hash` and `option` are set when it is a tapped answer to a topic's question. `speaker` is whether this device's speaker (its reply voice) was on as the owner wrote it: 1 on, 0 off (Jevons muted, hands-free muted, the latch off, or a host that cannot speak), NULL when not known (a bundle without it, or a conversation not yet read); a send again takes it as it is then. The service puts 🔇 in the agent's header when it is 0 (below); the pad shows nothing for it. `began_over` and `began_run` are where the transcript stood when the owner began composing it (copied from the draft as it is sent): the highest position then on the page, and the run then going (empty when none); replies at or below that place from runs that had finished are ones the owner could already have heard, and this message overtakes them, while any other reply before it is still owed (voice.luau). NULL for a message not composed here. Columns are appended in deploy order, never reordered. |
| `owner_revision` | rowid; `id` UNIQUE | As for owner_message. | `thread_id`, `revises` (T3 message id), `was`, `text`, `written_at` | The owner changed the wording of an earlier message. |
| `attachment` | SHA-256 of the bytes | Identical bytes are one picture in a conversation. Any number of messages can use it. | `owner_message`, `mime`, `name`, `data` BLOB | An image sent with a message. |
| `attaching` | rowid; `id` UNIQUE | The id is this device's own for the picture, so an update, a restart, a dead link or another conversation on the screen cannot lose it or put it on the wrong message. | `thread_id`, `request` (the device's row that carries its bytes), `size`, `handle` (the service's name for it), `problem` (why it was refused), `gone` (taken off the draft), `at` | A picture accepted onto a conversation's message, from the pick until its draft names it. A picture is accepted only once its bytes are in the request row and this row is written; one that cannot be kept (no room in a sync beside those already on their way, or a write that failed) is refused where the owner sees it and has no row. The draft takes it in one write that also puts its id in `thread_draft.joined`, so a row is either not yet in the draft or in it, never both or neither. For a ready picture taken off the draft, size zero and gone one keep the removal until both the local draft and the replica stop showing that picture. The copy of the bytes the running bundle holds only serves Retry, and is gone after a restart: Retry then says the image has to be attached again. The bytes are not yet a fact of their own: they live in the request row until sqlpipe carries large values (sqlpipe 🎯T164). |
| `thread_draft` | rowid; `thread_id` UNIQUE | What is being written belongs to a conversation, so each has its own row and no other conversation's words can overwrite it. | `rev`, `text`, `voice`, `heard`, `attachments`, `edit_ref`, `edit_was`, `edit_stash`, `edit_note`, `edit_attachments`, `updated_at` (wall ms), `adopted`, `began_over`, `began_run`, `joined` | What the owner has written there and not sent, written at every change. `rev` only goes up. The row is the composer's text unless an `owner_message` of the same conversation carries its `rev`, which says those words were sent. Nothing else clears it but the owner. `began_over` and `began_run` are where the transcript stood when the words began (the draft went from empty to words) and are NULL while it is empty; the message sent from it copies them. Recovery writes the old draft revision or journal message ID into `adopted` with its words. `joined` holds the ids of the `attaching` rows whose pictures this draft took, one per line, written in the same statement as `attachments`; an id leaves it when its row is deleted. Replaying that source leaves subsequent edits intact. `attachments` names images as `owner_message.pictures` does; `~x,y,w,h` after one is a crop still open on the pad. The open crop can also carry `!` for a picture borrowed from the shared stage and `:x:y` for its viewport. This keeps the rectangle, Cancel behavior and viewport with the conversation across switches and restarts. |
| `draft` | pk 1 | Superseded by `thread_draft`; read once by its own conversation and blanked. | `thread_id`, `text`, `voice`, `heard`, `attachments` (newline-separated), `edit_key`, `edit_ref`, `edit_was`, `edit_stash`, `edit_note`, `edit_attachments`, `drafts`, `rev`, `updated_at` (wall ms) | What is in the compose box, written when it changes (done, slice 2). `drafts` counts the drafts this device has sent; a row whose `drafts` is below `MAX(owner_message.draft_no)` was already sent, so a kill between the message's write and the draft's never brings sent words back. |
| `device_view` | rowid 1 | One per device database. | `foreground`, `seen_position`, `notification_permission`, `app_version`, `bundle_version`, `updated_at` | What this device has seen and can do. Whether the topic list is open and the scroll position are in `view_state`. |
| `topic_pick` | rowid 1 | One per device database: this device's latest selection. | `topic_id` (empty: cleared), `at` (ms), `how` (`tap`, `answer`) | The owner selected or cleared a topic on this device (slice 3). |
| `topic_selection` | rowid; `topic_id` UNIQUE | One row per topic, replaced when it is chosen again. | `topic_id`, `selected_at` (ms) | The owner chose this topic on this device at that time. |
| `setting` | rowid; `name` UNIQUE | A setting is its name; order does not matter. | `value` JSON, `at` (ms) | The owner's choice on this device: left-handed, mute other media, the device's own voice (done). The voice settings are rows here too, under their preference names, adopted by the service into `voice_settings` by their `at` (done, 2026-12-23). |
| `snooze_wish` | topic id | One wish per topic; a newer one replaces it. | `topic_id`, `choice`, `at`, `ask_hash` | A snooze covers the current set of questions. Deleting the originating wish wakes it. An empty choice is a timestamped wake from either device. `after:<topic id>` snoozes until that topic is resolved (retired, gone from the file, or `done`), in place of a time (topicdeps.go). |
| `speech_wish` | rowid; `message` UNIQUE | One wish per reply: asking again for the same reply is the same wish. | `message`, `thread_id`, `at` | The device's own voice wants this reply's spoken words. The service answers in `speech_outcome`; the pad deletes the wish once answered, and gives it up after 15 s with no answer (the Mac away). (done, 2026-12-23) |
| `dictation` | rowid; `id` UNIQUE | Started in sequence; the voice link's session id is `id`. | `thread_id`, `started_at`, `route` (`direct`, `relay`), `warm_key`, `first_words_ms` (done, 2026-12-15); `ended_at`, `outcome` (`listening`, `stopped`, `failed`, `interrupted`), `problem` (done, slice 2); `topic_id`; `raw`, `raw_final`, `composed`, `model`, `cleanup`, `tokens` (2026-12-25) | A new dictation starts as `listening`, and its row is closed as `stopped` when the listening ends however it ends (a send, a quiet limit, a tap, the app leaving the foreground), so an open row means a microphone still streaming. The budget's silent-dictation sign counts a row with no end only until the next dictation began. Timing-only rows from older pads keep an unknown (NULL) outcome. How it ended is written once, the first end winning; one still open when the next starts was cut off (the app stopped) and is closed as `interrupted`. The service logs each end once (`voice outcome: device … dictation … outcome=… problem=…`), so a dictation that fails on a device is never silent. `topic_id` is the topic selected when it started. `first_words_ms` is from the tap to the first word, written once by the pad from the host's measure; the service logs each one (`voice timing: device … route=… warm_key=… first_words_ms=…`). Never shown to the owner. `raw` is the owner's words as the recogniser wrote them, other voices left out and nothing else done (`raw_final` 0: the listen ended on provisional words); `composed` is what the dictation then left in the draft, before any change by hand; `model` the recogniser; `cleanup` the version of the tidying rules that ran over it (`phrase.luau`, `TIDY`; 0: none); `tokens` JSON `{spans: [[words, from ms, to ms]], doubts: [word]}`. Every transform between the recogniser and the draft has its input (`raw`), its output (`composed`) and its version on the row. The words stay 72 hours on the device; the row stays. |
| `reaction` | rowid; `message_id` UNIQUE | One emoji on one message. The message's own id, never its place in the list. | `emoji`, `at` (ms) | The owner put this emoji on this message on this device. An empty emoji is them taking it off, and still takes part in latest-wins. |
| `emoji_use` | rowid; `emoji` UNIQUE | One row per emoji the owner has used. The recent list is a query, most recent first. | `used_at` (ms) | The owner used this emoji. The seed rail is not written. |
| `reply_voice` | rowid; `message_id` UNIQUE | One verdict per agent reply on this device, by the reply's own T3 item id, never its place in the list. | `thread_id`, `state` (`due`, `spoken`, `skipped`, `silent`), `why`, `due_at`, `at`, `position`, `waited_ms`, `seen`, `said` | Whether this device said the reply aloud (voice.luau). `due` is owed aloud; whenever the voice is free the oldest due reply is said. A reply leaves `due` when spoken or with a logged reason (`skipped`, including cancellation by the owner). Whether a reply was spoken is metadata: the pad never shows it (the owner, 2026-12-18). Only a reply never owed is `silent`. Whatever the system does to it (a stop the host reports and the owner did not make, such as iOS's audio interruption; the app going behind or being killed; the conversation changing; a module failing) leaves it due. (Android's host takes no audio focus yet, so a call there that leaves the speech engine running does not stop the voice.) Nothing is decided while the app cannot speak, and a reply owed in one conversation is never judged against another's page. `waited_ms` is time waited while the voice was free (the age limit under the `recent` backlog; car mode's `all` has none). `said` names the first paragraph spoken, so an amendment to it is owed again. Rows below the transcript are pruned, except one still due. `seen` is no longer written or read. Never read by the service. |
| `voice_thread` | rowid; `thread_id` UNIQUE | This device's attention to one conversation, by its T3 thread id. | `upto`, `speaker`, `await_after`, `at`, `await_cancelled`, `hands_free_after` | `upto` excludes history at the first read. Only the speaker control changes the manual latch. Hands-free keeps its own watermark. The two `await` fields cover an outstanding send from an older bundle. New dictated turns are kept individually on `owner_message`. Never read by the service. |
| `transcript` | — | Not built (slice 2 found it redundant). | — | The settled words are the draft's `heard`, a fact already; how the dictation ended is on `dictation`; partial words and doubts are local state in memory (`doubts.luau`). |
| `served_apk` | pk 1 | One current publication. | `rev`, `sha256`, `version`, `size`, `published` (wall ms) | The APK published by the live build. The paired HTTP route serves its bytes by hash. An evictable partial download is a cache of those bytes. |
| `generation` | rowid 1 | One per database. | `id`, `created_at` | This database's random generation id (rule 1). |
| `pad_event` | rowid | A log: order and locality are the point, and a line has no other identity. | `at`, `kind`, `line` | The pad's own log of faults and timings. This is a genuine log, not a queue. The pad keeps it bounded, and the service reads it for its log. |
| `dictation_correction` | rowid; `id` UNIQUE | One row per send or edit that changed dictated words; the id is that send's or edit's own name. | `heard`, `written`, `corrected_at`, `message`, `said` | The owner changed what was dictated before sending it, or edited a message dictated on this device. `heard` is what stood and `written` what was sent; `message` is the sent message an edit is about (empty for a send, whose `id` is the message); `said` is every word dictated into it, so the service can tell a replaced dictated word from a typed one. Rows are evidence, not a queue: the service reads past a cursor and keeps only the pairs that pass its vetting (`recognition_learning.go`, `docs/design/learned-terms.md`). Kept 72 hours and at most 64 rows. |
| `dictation_message` | rowid; (`dictation_id`, `message_id`) UNIQUE | A dictation and the message its words went into, by their own ids. | `ordinal`, `span_from`, `span_to`, `at` | The dictations whose words were in the box when a message (or a new wording of one) was written, in the order heard: `ordinal` from 1, and where each one's words sit, in bytes, in the dictated words of the message (-1: not placed). Written for every dictated message, changed by hand or not: the unchanged ones are the controls. Rows are facts, not a queue: the service copies each, with the dictation's `raw` and `composed` and the words sent, to `dictation_evidence` in its own `owner.db` (`dictationevidence.go`), where the words are kept 30 days, never told to a speech provider. Kept 72 hours here. |
| `learned_term_removal` | the learned word's id (`pk`) | An id is one learned word and is never used twice, so a removal can only ever name that word. | `learned_at`, `at` | The owner took this learned word out, in Settings. It names the `learned_term` row it was shown (`pk` and `learned_at`) and never the word. The pad hides that row at once; the service removes the word on every device. Kept 90 days. |
| `applet_status` | rowid; `name` UNIQUE | One row per applet, by its name in the library. | `hash`, `running`, `shown`, `closed`, `status` JSON, `problem`, `at`, `stopped` | How an agent's applet stands on this device (docs/design/applets.md): the source it runs, whether it runs and its sheet is up, the applet's own report and why it stopped. `closed` is the `shown_at` the owner closed here, and `stopped` the `started_at` the owner stopped here (-1: none). The service reads it for `jevons applet list`. |
| `camera_watch` | rowid; `name` UNIQUE (`watch`) | The one camera watch of this device. | `session`, `state`, `thread`, `started_at`, `ended_at`, `ended_by`, `zoom`, `changes`, `at` | Whether the camera is watching a screen, for which conversation, at what zoom, and why it last ended (docs/design/camera-watch.md). The service reads it for `camera_look`. |
| `camera_frame` | rowid; `name` UNIQUE (`latest`) | The latest picture kept; `frame` is its own id (`<session>/<seq>`), never reused. | `session`, `seq`, `change`, `score`, `captured_at`, `zoom`, `width`, `height`, `bytes`, `mime`, `text`, `text_read`, `image` | The picture the camera kept at its last change, the words read on it, and the JPEG as base64 until sqlpipe carries blobs (🎯T164). Replaced in place. |
| `installed_game` | rowid; `package` UNIQUE | A package (on an iPad, a game's scheme) is one build of one game. | `version`, `version_code`, `installer`, `updated`, `at` | The owner's games installed on this device (docs/design/play.md), rewritten from the system and left as they are when a check fails; only packages and schemes in games.luau. The list and an open sheet watch them. |
| `play_request` | rowid; `id` UNIQUE | One row per tap or "play <game>"; the id is its own. | `game`, `at` | The owner asked to play this game, by its catalogue name, on this device (docs/design/play.md). Never a device. The newest 20 are kept. |
| `revoke_request` | rowid; `id` UNIQUE | One row per confirmed tap; the id is the tap's own. | `device`, `at` | The owner asked to end this paired device's pairing, by its pairing id as the service listed it (`paired_device`). Never a token. The newest 20 are kept (docs/security/tailnet-pairing.md). |
| `terminal_request` | rowid; `id` UNIQUE | One row per tap; the id is the tap's own. | `topic_id`, `part`, `n`, `hash`, `at`, `run`, `challenge`, `signature` | The owner tapped Open on Mac under block `n` of the topic's detail (`part` empty) or of a question's (`part`: its id), shown with digest `hash` (docs/design/open-on-mac.md). Never the words. The newest 20 are kept. `challenge` and `signature` are this device's fingerprint approval of the tap (docs/design/step-up.md); a tap without them is never run. |
| `browse_request` | rowid; `id` UNIQUE | One row per tap; the id is the tap's own. | `url`, `at`, `seen` | The owner chose Open on Mac for a web address (docs/design/open-on-mac.md, "A web address"). `seen` is the pad's own: it has said how it went. The newest 20 are kept. |
| `link_menu` | `pk` = 1 | The one menu up on this device. | `urls`, `at` | The addresses the menu for a held link offers. No row, no menu. |
| `pad_state` | (`pad_id`, `step_up_key`) | One step-up key per device. | `value` (JSON: `public_key`, `challenge`, `attestation`, `platform`), `at` | This device's step-up public key, made in its secure hardware for the challenge the service asked (`step_up_device.enrol_challenge`), with the hardware's certificate chain for it on Android (docs/design/step-up.md, "Enrolment"). The host writes it; `pad_state` is not a bundle's to write, so nothing Luau writes is taken as a key. The private key is the host's and is never a row. |
| `step_up_answer` | rowid; `id` UNIQUE | One row per challenge this device answered. | `decision` (`approve`, `refuse`, `seen`), `signature`, `challenge`, `at` | The owner's decision on step-up challenge `id` on this device; an approval carries the signature the fingerprint released. `seen`, for id `key-<warning>`, is the Dismiss of a warning: `challenge` is the device's own challenge for it and `signature` the fingerprint's over that. The newest 20 are kept. |

## The service's facts (down channel)

| Table | Key | Why this key | Columns | Meaning |
|---|---|---|---|---|
| `generation` | rowid 1 | One per database. | `id`, `created_at` | This database's random generation id (rule 1). |
| `thread` | pk 1 | Each chat database follows one T3 thread; its id is a column. | `id`, `title`, `active_run`, `running`, `editable`, `idle_since` (ms; 0 while it runs), `messages_rev` | The T3 thread this pad talks to, as it is now; written when any of it changes (done). No row: the service has not read the thread, or none is configured. `messages_rev` is the `rev` of the latest change to any `message` row, a removal included. |
| `message_topic` | the service's rowid; `message_id` UNIQUE | One row per pad message of the owner's on the page, by its T3 message id. | `sent`, `sent_name`, `agent` (NULL or text), `agent_name` | What the message is about (messagetopic.go). `sent` is the card it was sent about, read back from the machine line the agent saw (`padTopic`; `''` for none) and `sent_name` the badge it had. `agent` is the agent's correction from the topic file's `message_topics` (record.cjs `message_topic`, keyed by the message's `[id …]` ref or T3 id): NULL when there is none, `''` for no topic. The effective topic is `agent` when not NULL, else `sent`. Which side a divider's name stands on says who caused the change: the right (like something the owner sent) when `sent` names the topic, because a pad sends a card only when the owner chose it (tap or voice), and the left (the system's) for an agent correction to any other topic. The transcript derives its topic dividers from these (chat.luau, `topic_divider`): one before a shown owner message whose effective topic differs from the previous shown owner message's, and one below the last message for a topic the owner has chosen and not yet written about. Dividers are never stored, so a correction moves or removes one. A message typed in T3, an edit, or one whose text T3 cut short has no row and takes no part. Every card the owner can select is a topic in this one namespace: a card the service or a tool raised (`notice:<source>/<key>`, `context:<kind>/<id>`; `ephemeral = 1` in `topic`) is named in `sent` and in the agent's correction like a card of the Overseer's list, and a notice key that could not stand in the `[topic <id>]` line (a space, a bracket, a control character) is refused where it is raised (`validID`). Rows follow the page. |
| `message` | the service's rowid; `(thread_id, item_id)` UNIQUE | T3's own id for the item. Nothing is keyed by place in a list; `position` is a column. | `thread_id`, `item_id`, `position`, `message_id`, `sender` (`owner`, `agent`, `edit`, `revision`), `at`, `run_id`, `text`, `truncated`, `live`, `edited`, `original`, `revises`, `pictures`, `rev`, `cards`, `images` | What is true of one message of the thread now (done; messages.go). A reply being written updates its own row (`live` 1 until it ends). `rev` only goes up, across the table and across restarts (Unix ms, or one more than the last), so a reader knows a row it has read from one changed since. The newest 400 are kept. The owner's copy is matched to the pad's `owner_message` by `message_id`. The one-row `conversation` blob is no longer written (2026-12-23: no pad runs a bundle that reads it); the table stays declared because schema upgrades are additive. `images` is the image files attached to the message in T3 (t3attachments.go: T3's thread read does not carry them), one path per line, each drawn from its `reply_image` row. The owner's own words are shown as T3 stores them, without only its attachment-only placeholder; an image's place in them is left empty when the image is drawn below, and named otherwise (ownertext.go). |
| `landing` | the owner message's rowid | It answers that one message. | `t3_message_id`, `landed_at`, `refused`, `trying_since`, `problem` | Where the owner's message or revision landed in T3, or why T3 refused it. While T3 has not taken it, `trying_since` says since when and `problem` why. No message waits for another, except an edit for the words it rewords; one that a later message has overtaken says so in `problem`. |
| `owner_words` | the service's rowid; `id` UNIQUE | The message's own id, as in `owner_message`. | `device_id`, `thread_id`, `text`, `spoken`, `written_at`, `pictures`, `about`, `about_name`, `replaced`, `t3_message_id`, `landed_at`, `refused`, `problem` | Words of the owner's from any device that T3 does not have, or took within the day (ownerwords.go). A pad shows those it has no `owner_message` row for, and can send a refused one again. The service's own table of the same name in `owner.db` also has answers and new wordings, and every column the send needs. |
| `remembered` | the service's rowid; `(source, key)` UNIQUE | A row of the pad's table `source`, by that table's own key. | `value` (the row as JSON), `at` (ms) | What the owner last chose on this kind of device (remembered.go). A pad with no such row takes it as its own (facts.luau, `restore`). |
| `topic` | topic id | The feed's own id; display order is `ord`. | `id`, `ord`, `badge`, `title`, `state`, `summary`, `ask`, `ask_hash`, `options` JSON, `detail`, `answered_hash`, `answer_problem`, `snoozed_until`, `icon`, `links` JSON, `kind` (optional), `waits_on` (unused), `expires_at` (ms), `needs_presence` (unused), `wake_problem`, `notice_kind` (`event`, `state` or empty), `revision` | A topic in the Overseer's feed, as every pad sees it. `waits_on` and `needs_presence` are no longer written or read by a pad: what keeps a topic asleep besides a time of its own is its `hold` rows. `wake_problem` is the service's words for a topic that asked to wait for something it cannot check (a kind that failed, or one this build does not know): the topic stays up and its card says them. `expires_at` is when a card parked because its work finished leaves every pad for good (its `auto_park.expires` in the topic file, also its `snoozed_until`); the snoozed list says "goes in 2d". Waking it, picking it or editing the card ends the expiry, and once it has passed the row is deleted. 0 otherwise. |
| `presence_fact` | rowid; (`context`, `source`) UNIQUE | One row per source and context: a source writes only its own. | `context`, `source`, `state` (`present`, `away`, `unknown`), `since` (ms), `confidence` (0 to 1), `signal` | What one source sees of where the owner is (presence.go, design/presence.md): `mac` from `mac_input` today. Written only when the state or the signal changes; there is no heartbeat. The service's presence store (`presence.db`) holds the same table, and every pad's is a copy of it. |
| `presence` | rowid; `context` UNIQUE | One row per context. | `context`, `state`, `since` (ms), `source`, `confidence` | Each context's state as the resolver derives it from the facts: the surest claim, where only a source allowed to assert a context may say `present`. What a consumer reads: the hold engine keeps a topic that needs a context asleep while it is `away` (docs/design/holds.md). |
| `hold` | rowid; (`topic`, `kind`, `arg`) UNIQUE | One condition keeping one topic asleep. | `topic`, `kind`, `arg`, `reason`, `back`, `since` (ms), `until` (ms or 0), `waits_for`, `asked` | The service's answer to a card's request to wait (docs/design/holds.md), in words. A pad reads no kind: a topic is asleep while it has a hold whose `until` is 0 or still ahead, and the snoozed list says `reason`. |
| `hold_lifted` | rowid; (`topic`, `kind`, `arg`) UNIQUE | One ended hold. | `topic`, `kind`, `arg`, `back`, `at` (ms), `asked`, `kept` | A hold that ended because what it waited for happened: the card says "Here because `back`". Gone after a day, or when the owner next puts the card away or wakes it. |
| `topic_source` | rowid 1 | One per database. | `configured`, `version`, `error`, `snooze_options` JSON, `focus` | The state of the topic feed. `focus` is the topic the Overseer is discussing, from `topics.json`. |
| `topic_selected` | rowid 1 | One per database: the owner's selection, shared. | `topic_id` (empty: none), `at` (ms), `device_id`, `cleared_by` (`owner`, `agent`), `how` | The latest `topic_pick` from any device, or the agent's clear (slice 3). Every pad shows it as its open topic. `how` is `tap` or `answer` for the owner's picks, and `message` when the service moved the selection to follow the agent's correction of the owner's newest message (`followCorrection`, messagetopic.go): `at` is that message's time, so any later choice of the owner's stands over it, `device_id` is empty, and the agent is not told of it as a pick. A pad takes a `message` row as the selection alone: its card stays shut and the strip as it was. |
| `topic_choice` | rowid; `topic_id` UNIQUE | One row per topic: the owner's latest choice of it on any device. | `topic_id`, `selected_at` (ms), `device_id` | Shared topic order. The service merges every device's `topic_selection`, keeps the latest per topic, and writes it into every chat database. |
| `parked_draft_shared` | rowid; `id` UNIQUE | One parked draft. Its own id (`p<ms>r<random>`), never its place in a list. | `thread_id`, `text`, `about`, `about_name` (the card selected then, by id and badge), `parked_at` (ms), `gone`, `updated` (ms), `device_id` (chat copy only) | The words the owner set aside in this conversation. `gone` is brought back or cleared. The latest `updated` of an id stands, on every side. The words and card of a row never change. The pad writes it; the service keeps it in `parked-drafts.json` and writes it to every chat database. Nothing is sent to T3. |
| `message_reaction` | rowid; `message_id` UNIQUE | One emoji per message, the latest across devices. | `emoji`, `at` (ms), `device_id` | The emoji on this message. Empty means taken off. The service merges every device's `reaction`. Nothing is sent to T3. |
| `emoji_choice` | rowid; `emoji` UNIQUE | One row per emoji, the latest use across devices. | `used_at` (ms), `device_id` | When the owner last used this emoji. The rail is this query, most recent first. |
| `capability` | rowid; `name` UNIQUE | A capability is its name. | `name`, `available`, `reason`, `back_at`, `value` JSON | What the service can do now: `recognition` (hosted dictation and its allowance), `speech` (hosted speech, the voice chosen, why not), `voices` (the voice list) and `listening` (whether this pad may keep its microphone open: unavailable, reason `Mac dictation`, while another app on the Mac has the Mac's microphone — raised at once and cleared after 1.5 s free by `macmic.go`'s probe of CoreAudio, read by the pad as a pause of hands-free; a tap overrides it until the Mac stops). Written when it changes (`writeCapability`, also from the five-minute budget projection and the microphone probe). Never a credential. (done, 2026-12-23) |
| `usage_limit` | rowid, provider + window name + model UNIQUE | One row per allowance pool, kept inactive if it leaves the feed so it can return to its old row. | Used and remaining percent, band, reset time (ms), pace, history | The last reading for a pool. |
| `usage_limit_backend` | rowid, provider UNIQUE | One row per provider instance. | Display name, driver, status, as-of time and stale deadline (ms) | The provider's identity and how current its readings are. |
| `usage_limit_source` | rowid 1 | One row for the plan usage feed. | Content revision, pending, problem, problem since (ms) | Whether the feed is available. A failure leaves the last known readings intact. |
| `car_vehicle` | rowid; `id` UNIQUE | A car is its id: an HMAC of its VIN under a key that stays on the Mac, so the id cannot be worked back to the VIN. | `name` (the car's own), `streaming`, `seen_at` (ms) | One of the owner's cars that streams Fleet Telemetry to the owner's Fly app (teslacar.go, docs/design/tesla.md). The Mac follows that app's `car.db` as its one sqlpipe replica and writes these. |
| `car_fact` | rowid; (`car`, `field`) UNIQUE | One row per car and Tesla field name; rewritten only when the value changes. | `kind` (`string`, `int`, `float`, `bool`, `enum`, `invalid`), `value`, `at` (the car's time, ms) | The car's latest value of a field the pads use: destination's name, minutes and miles to arrival, traffic delay, battery at arrival, state of charge, range, detailed charge state, time to full, charge limit, gear, name. `invalid` is the car saying there is no value now (no destination). No coordinates ever reach a pad: every location-kind row is dropped on the Mac. |
| `car_plan` | rowid; `car` UNIQUE | One row per car; rewritten only when the plan for it changes. | `name`, `status` (`learning`, `ready`), `summary`, `days`, `needed`, `level`, `role` (`first`, `then`, empty), `at`, `swap_at`, `wait`, `night`, `target` | Which car to plug in and when (`carplan.go`). Nothing about where a car is. |
| `car_source` | rowid 1 | One row for the car feed. | `problem`, `problem_since` (ms) | Whether the Mac is following the feed. A failure leaves the last known facts. |
| `speech_outcome` | rowid; `message` UNIQUE | It answers that one wish. | `message`, `asked_at` (the wish's `at`), `text` (the reply's spoken words), `refused`, `at` | What the device should say for a wish, or why it cannot (`refused`: the conversation changed, no spoken paragraph). The device speaks it with its own voice. (done, 2026-12-23) |
| `learned_term` | the service's id for the word, never used twice | The word is not the key: a word removed and taught again is a new row, so an old removal cannot name it, and there is no second key for a diff to collide on. | `term`, `uses`, `learned_at`, `last_at` | A word the owner corrected after dictating it, in two messages or more, which is told to the speech provider (🎯T1487). The same rows are in every chat database, so Settings shows one list on every device. `uses` is how many messages corrected it. The evidence stays in the service's `recognition.db`; only words that are told are written here. |
| `secret_card` | the service's rowid; `(thread_id, item_id)` UNIQUE | T3's own ids for the card: the thread and its `secret_request` turn item. | `thread_id`, `item_id`, `thread_title`, `label`, `reason`, `url`, `delivery` (`secretRef`, `file`), `fields` JSON (`name`, `label`, `placeholder`, `secret`), `status` (`pending`, `saved`, `declined`, `cancelled`), `at` (ms) | An agent's secret prompt as T3 reports it (docs/design/secret-cards.md). Metadata only: no value is ever written here. The pad shows a card while `status` is `pending` and drops it when T3 says otherwise. Finished rows go after a day. Written only while the service's T3 sign-in holds `secrets:answer`. |
| `reply_image` | the service's rowid; `src` beside it, not UNIQUE | A picture is the src a reply names, exactly as written, so the pad finds it by what it parses. A src that leaves and comes back is a new row, and src is not UNIQUE so that a diff applying its insert before its delete cannot collide. | `src`, `hash`, `width`, `height`, `data`, `full_width`, `full_height`, `full`, `problem`, `at` | An image an agent's reply or a topic card's words (summary, ask, detail and its questions') show, `![alt](src)`, or one attached to a message in T3 (`message.images`) (replyimages.go, replyimages.luau): a file on the Mac (an absolute path, `file://`, `~/`, a T3 attachment) or an http(s) address. The service reads only what the messages and cards name, and only images (PNG, JPEG, GIF, WebP, at most 32 MiB), never anything else. `data` is the picture at most 1,280 pixels on its long edge and `full` at most 2,560 for the close look (empty when `data` is all of it), base64, a JPEG unless it can be seen through. `problem` says why there is none (no such file, not an image, a picture format the pad can't show); a row with neither is still being made, and the pad says so with the alt text. At most 16 pictures of the messages', newest first, and 16 of the cards', the open card and those asking first; every other one named has a row whose `problem` says so, so no pad waits for it, and one a pad's own condition card names is never read; a picture no longer named goes. A pad says a picture is loading for a minute at most, then that it didn't arrive (and still draws it if it comes). A changed file is read again. |
| `topic_art` | the service's rowid; `topic_id` beside it, not UNIQUE | A picture belongs to a topic by its id, and is the one drawn from the title the topic has now, by `title_hash`. | `topic_id`, `title_hash`, `data`, `width`, `height`, `at` | A topic's picture (topicart.go, topicart.luau), drawn on the Mac by local models from the title the first time that title is seen (Phi-4-mini makes a wordless description of one picture, FLUX.1 [schnell] draws it; nothing leaves the Mac) and kept there by the title's hash under the service's home (`topic-art/v1/`), so a topic that comes back with a title, or a new topic with the same title, has its picture at once. `title_hash` is the SHA-256 of the title's words spaced singly. `data` is a 256-pixel square JPEG, base64, tens of KB. One row per topic of the Overseer's whose current title has a picture; a notice or context card has none. A topic still being drawn, or whose drawing failed (logged with why, tried again after an hour), has no row and shows its colour and symbol. One generator process at a time, at background priority, loads the models once for whatever is waiting and exits; each picture has a time limit (ten minutes for the first of a run, model loading included, five after: at background priority a busy Mac starves it on purpose). A run stopped early fails only the title it was on, and the rest wait for the next run; one that drew nothing fails them all. A generator an earlier service started holds a lock while it lives, and a service started again waits for it and takes what it drew. Only the serve command draws; a server a test opens never starts a model. The open topic card draws it at its head with the state's symbol on its corner, and the car's tile (nowplaying.luau) is the picture, with the state's disc and the waiting count over it, in place of the topic's colour and symbol. |
| `topic_drawing` | the service's rowid; (`topic`, `doc`) UNIQUE | A document belongs to a topic by both ids. | `title`, `ord` | The Otherapp documents a topic has (topicdrawings.go, drawings.luau, docs/design/topic-drawings.md), from `drawings` on the topic in the topics file, in the order written. The pad shows a Drawing button for each on the topic's card and opens `otherapp://doc/<doc>` on the same device; nothing of the drawing is here. Only the Overseer's topics have any. Changed in place; a pad from before the table has no rows. |
| `applet` | the service's rowid; `name` UNIQUE | An applet is its name in the service's library (`applets.db`). | `title`, `about`, `source`, `hash`, `updated_at`, `running`, `state` JSON, `state_at`, `shown_at`, `hidden_at`, `device`, `started_at` | An agent's applet and its whole wish for it (docs/design/applets.md): its Luau, whether it should run, its desired state, when its sheet was last asked for or put away. Latest wins. On a pad it is not aimed at (`device`), `running` and `shown_at` are 0. A removed applet's row goes. |
| `terminal_block` | rowid; (`topic_id`, `part`, `n`) UNIQUE | A block of a topic of the topic file, by where it is. | `text`, `hash` (SHA-256, hex, of the words and of `run`), `run` (1: a tap runs it; 0: marked type-only, a tap only types it in) | A shell block this device may offer to open on the Mac; only in the chat database of a device named in `terminal_devices` (docs/design/open-on-mac.md). |
| `paired_device` | rowid; `id` UNIQUE | A device is its pairing id. | `name`, `self` (1: this device) | The devices paired now; only in the chat database of a device named in `revoke_devices`, which may end another's pairing from its own screen (docs/security/tailnet-pairing.md). The service is the only writer. |
| `revoke_answer` | rowid; `request` UNIQUE | It answers that one `revoke_request`. | `device`, `state` (`revoked`, `refused`), `problem`, `at` | The Mac's answer, written once; the request is never acted on twice. |
| `play_game` | rowid; `name` UNIQUE | A game is its name in spyder's catalogue. | `orientation` (`landscape`, `portrait`, `any`, `''`) | A game spyder streams now, which this device may ask to play; only in the chat database of a device named in `play_devices` (docs/design/play.md). |
| `play_status` | `pk` 1 | One row. | `problem`, `at` | Why the games can't be listed now, with what to do; `''` when they can. |
| `play_launch` | rowid; `request` UNIQUE | It answers that one `play_request`. | `game`, `state` (`starting`, `playing`, `failed`), `problem`, `at` | Spyder's answer, written once before it is asked and once after; never acted on twice. |
| `terminal_open` | rowid; `request` UNIQUE | It answers that one `terminal_request`. | `state` (`opening`, `opened`, `refused`), `problem`, `at` | The Mac's answer, written once before it acts and once after; a request id is single-use, kept in the service's own ledger. |
| `open_on_mac` | `pk` 1 | One row. | `allowed` | Whether this device is in `terminal_devices`: the pad offers Open on Mac only then. |
| `browse_open` | rowid; `request` UNIQUE | It answers that one `browse_request`. | `state` (`opening`, `opened`, `refused`), `problem`, `at` | The Mac's answer about a web address, written once before it acts and once after; a request id is single-use, kept in the service's own ledger. |
| `step_up` | rowid; `id` UNIQUE | One row per challenge. | `action`, `summary`, `detail`, `challenge`, `expires`, `status`, `decided_by`, `can_approve`, `at`, `topic_id` | An especially unsafe action that waits for the owner's fingerprint, and how it ended (docs/design/step-up.md). `challenge` is the exact text a device signs. |
| `step_up_device` | `pk` 1 | One row: the device this replica is for. | `state` (`enrolled`, `waiting`, `approval`, `changed`, `off`), `key_name`, `approvers`, `enrol_challenge`, `problem` | Whether this device may approve with a fingerprint, which devices can now, what the service asks this device's key to be made for, and why its key was not taken. |
| `step_up_result` | rowid; `id` UNIQUE | One row per approval of this device's that was not taken. | `problem` | Why, in the owner's words, so a rejected signature is never silent. |
| `step_up_warning` | rowid; `id` UNIQUE | One row per warning still up. | `subject`, `prompt`, `cannot` | What this device signs to dismiss a warning that who approves changed, and why its fingerprint does not (`cannot`, `''` when it does). The warning's words are its topic's. |
| `terminal_run` | rowid; `request` UNIQUE | Where that one request's command went and how it ended. | `via` (`cmux` or `Terminal`), `note` (why not cmux), `ended` (0 until it has), `code`, `took`, `mode` (`starting`: not yet reported by the shell; `unheard`: nothing heard; `run`: the shell said it started; `type`: only typed in; `held`: to run, and the shell left it typed) | Written with the `opened` answer; completed once when the command ends and the window's shell reports it. Never the output (docs/design/open-on-mac.md). |
| `terminal_workspace` | rowid; `workspace_id` UNIQUE, `request` UNIQUE | A cmux workspace Jevons made for one request, and what became of it. | `created`, `started`, `ended`, `code` (NULL until the shell reports), `closed` (NULL while open), `closed_how` (`closed` or `gone`) | Written before the command is sent; completed when the command ends; closed on these facts alone (docs/design/open-on-mac.md, "Closing its workspaces"). |

## Pad message forms

The agent reads the owner's pad in T3, and cannot see the screen. No pad
message's meaning may depend on context the agent cannot see: one that is
about a card, or about an earlier message, says which, in two parts.

```
📐 <device> › <card badge>: <words>
[topic <card id>]
```

The first line is for reading. The last line is for matching, and is always
one or more `[<kind> <id>]`, separated by a space, on a line of its own,
whichever message it ends: kind is `topic` (a card's id), `message` (an
earlier message's T3 id), `id` (the message's own ref: ten hex digits of
the digest of the device and the pad's name for the message, `messageRef`,
which the agent gives back to correct the message's topic) or `drawing` (the
owner has drawn on one of the card's Otherapp documents: its id, `@`, and
the event to look from, docs/design/topic-drawings.md). One helper
builds the form (`padMessage`, `machineLine` in `internal/service/padmessage.go`);
nothing else writes it.

When the sending device's speaker was off as the owner wrote the message, a
`🔇` follows the glyphs in the first line: `📐🔇 iPad: …`, `📐🎙🔇 iPad › Mac
dimmer: …`, `📐✏️🔇 iPad: …`. An on speaker, or one not known (no row; the
service logs it), adds nothing. It is in the first line only, never a line of
its own, so the machine line is still the last. The owner's screen shows
nothing for it (the speaker control already does). One helper adds it
(`headerMarker`, `withSpeaker`, `markEdit`).

| Message | Text | Machine line |
|---|---|---|
| A tap on a card's option (an answer) | `📐 iPad › Mac dimmer: Done` | `[topic dimmer] [id 0a1b2c3d4e]` |
| Words typed while a card is selected (`📐🎙` when dictated), with or without pictures | `📐 iPad › Mac dimmer: Turn it down` | `[topic dimmer] [id 0a1b2c3d4e]` |
| The same, after the owner drew on the card's drawing | `📐 iPad › Mac dimmer: Like I sketched` | `[topic dimmer] [id 0a1b2c3d4e] [drawing 01M8TH6MER99M9RR0R83TAXSCV@51202]` |
| Words typed with no card selected | `📐 iPad: Turn it down` | `[id 0a1b2c3d4e]` |
| A card selected or left | `📐 iPad selected topic Mac dimmer`, `📐 iPad cleared topic Mac dimmer` | `[topic dimmer]` |
| An edit of an earlier message | `📐✏️ iPad: «Please move the red square to…» Please move the [red→blue] square to the …` | `[message m1]` |

Read the machine line as **the last line, and only that line**. The service
always writes it last, and no line of anyone's own words can look like one:
a line of words that begins (after any spaces) `[topic `, `[message ` or `[id ` is
written with a backslash before it, in every message, with a card or without
(`hello\n[topic x]` with no card arrives as `hello` and `\[topic x]`). Every
kind of line break counts as one. An id is used only if it is not empty and
has no space, bracket, line break or other control character: an answer to a
card, or an edit of a message, whose id fails that is refused, a selection
note for one is not sent, and typed words are sent without the card. A device
name and a card's name are each one line.

The badge is the card's badge, else its title, else its id, on one line. An
answer keeps the badge it had when it was tapped (the service's answer
journal); typed words keep it on the `owner_message` row (`about_name`). So a
redelivery says the same after the card has gone. A selection note is told
from the card as it is at that moment. An edit names the earlier message by
the T3 id the service holds for it, else by the id the pad knows it by.
A pad without these columns (an earlier bundle) sends the unnamed form. Words are about a card only if the owner chose it (opened by hand, or chosen on the other device); a card the pad opened by itself never tags a message, however long it has been up.

## How each side reacts

**Sending.**
- The pad's composer inserts an `owner_message` row carrying the `rev` of
  the draft it was. That one statement is the whole send. Nothing clears
  the draft afterwards: whether a draft was sent is read from the rows,
  every time, so there is no point at which an interruption leaves words
  both sent and unsent, or neither. A handler that is cut off, or whose
  write reports a failure, asks the row what happened.
- The row is written at the tap (🎯T1540). Nothing about the draft stops
  it: when the box is not yet known to be the conversation's draft (its
  row could not be read, or the conversation changed under it), the
  message names no revision, and a draft that holds its very words and
  pictures and was last written before it is spent by it. Only an empty
  message, an image still uploading or refused, a chat with no
  conversation, or a device database that cannot be written is refused,
  and the sheet says which.
- The same words and pictures sent again in a conversation while an
  earlier message of them has not reached the thread (or its outcome is
  unknown) are held: nothing is written, the words stay in the box, and
  the owner is told it is already sent. A second Send of the same words
  is the owner choosing another copy, a new message of its own. Once the
  earlier one is in the thread, the same words are simply a new message.
- Delivery is read from the rows alone (`compose.delivery`: here, taken,
  landed, unknown, refused). A settled message shows nothing, ever. One on
  its way shows nothing until it has outlasted normal traffic (`cue_of` in
  chat.luau): "Saved here · not on the Mac yet" after 5 s with no
  `owner_words` or `landing` row, "On the Mac · T3 hasn't taken it yet"
  after 9 s once the service holds it, and Check status after 30 s. The
  thresholds sit above the p99 of five days of the owner's sends
  (written → Mac 4.4 s, written → T3 8.6 s, on the Fold). The service
  writes `owner_words` to the pad's chat database when it keeps the words,
  before T3 is asked, so the receipt does not wait on T3. A connection
  coming back moves no cue; only a row does.
- No delivery state is a dead end (2026-12-24: one unanswered send left the
  owner's question "Delivery unconfirmed" for good, and Check status only
  re-read the rows). Every unsettled message either goes out by itself or
  its Check status ends it: in the thread, "Not sent: …" with Send again,
  or the reason it is still unknown.
- Check status writes `message_check` (the message's name and the tap). The
  service tries to settle it and answers in `message_checked` (the same tap,
  and why it is still unknown, or ''). The bubble says "Checking…", then the
  result: "✓ Delivered", "Not sent: …", or "Checked 22:31 · …". A refusal
  keeps its "Not sent: …" and Send again.
- The Jevons heading carries a quiet second line while the pad is out of
  step, never for a blip: "Sync paused · N in Outbox" once the Mac has
  been unreachable for 20 seconds (`S.MAC_AWAY_AFTER`), "Sync delayed"
  once the chat replica has not been live for 15 seconds. It clears
  itself; a healthy heading is plain.
- An attached picture is kept whole by the service, upright, in the
  picture folder of its conversation (at most 10 MiB each; 32 waiting to
  be sent, 100 MiB together, for a day; sent ones stay with the thread).
  A crop is a fact about one use of it, never a change to it. The agent is
  sent a new file made of the cropped pixels at up to 2,048 on the long
  edge, named by its own hash: not the original, its hash or its path.
  `picture.width` and `height` are the kept picture's; `picture.crop` is
  what the draft it waits in shows of it, for the owner's other pads.
  `GET /v1/thread/attachment` draws parts and sizes of it
  (`crop=x,y,w,h`, `thumb=1`, `area=N`), for the pads alone.
- “Send again” writes a new message that names the refused one (`resends`)
  and carries the same picture hashes. A sent picture remains available
  when another draft stages or discards the same bytes.
- The service forwards unsettled rows in primary key order. Text uses
  clientRequestId `jevons-pad-<device>-<id>`; T3 keeps a receipt for it per
  sign-in, so sending it again can never make a second copy. A text T3 did
  not answer therefore stays waiting, and the service sends it again, with
  or without a pad, for six hours (`redeliver.go`). T3's attachment send
  lacks that key, and a new sign-in starts a new key space: those are only
  confirmed by a receipt or an exact upload ID match, and Check status
  settles them.
- Success writes `landing.t3_message_id`. A refusal writes `landing.refused`.
  Temporary failures at the T3 boundary write `trying_since` and `problem`.
  A send that cannot be repeated by name stops after two minutes with a
  visible refusal and later messages proceed.
- The bubble is a query: a landing means sent, a refusal means failed with
  the reason, no landing means sending (and, with no `owner_words` row
  either, not yet received by the Mac). If `trying_since` is older than a
  few seconds, the bubble says what is wrong. The pad has no timer and no
  "Send again" for a message that has not been refused.

**Answers.** A tap writes one `owner_message` in the device replica. The
service names a question by topic id, child id (empty for the card's own
ask), and a digest of the question and the labels and outgoing words of
its options, recursively through follow-ups. The service derives the
opaque button token on ingestion. Headings, summaries, details, state,
links and array positions do not identify a question. Each option carries
its own follow-ups. The service sorts both collections by content at each
level, trims the text, converts CRLF and CR to LF and composes Unicode
to NFC. Internal whitespace stays significant because commands and
multiline labels can depend on it. The sent text stays as written.
The publisher check and the feed reader reject questions beyond the
limits in the pad bundle. A rejected feed leaves the previous cards in
place and records the error in `topic_source.error`.

The service stores one answer per question in the conversation's
`answers-*.jsonl` journal. One lock covers lookup and durable creation.
The winning device, original message name and words never change.
Later records give the result of that same answer. Each pad reads
`topic.answered_hash` or the child answer, even when the originating pad
is offline. An older message-free decision is also final.

T3 deduplicates `thread-send` within one paired client session. The first
send uses `jevons-pad-<winning device>-<original message name>`. Before
reusing a recorded answer, the service searches the conversation by
request key across sessions. It follows `earlierPosition` back to the
time the answer was recorded. A match settles the answer without another
send. If a page cannot be read, the answer stays unconfirmed on both
pads through `topic.answer_problem` or the child's `answer_problem`.

Only startup, a restored T3 connection or a tap can evaluate an unfinished
answer. There is no periodic send. A definite rejection can itself be a
stored T3 receipt. Only a new explicit tap after that refusal can name a
correction. The service first checks the original key, then records the
correction on the same answer before sending with the winning device's
prefix and a digest of the original and correcting message names. A lost
response never changes the key. Storage failure before recording a choice
or correction sends nothing.

**One-time conversion.** Before upgrading a service with a choices
journal, rehearse in a private directory on a copy. Use a stream of the
original topic files from the feed repository, including historical
versions of retired cards. For example, from that repository, with
`$copy` naming the private directory and `$journal` the absolute path to
the copied choices file, run

```sh
git log --format='%H:topics.json' -- topics.json |
  git cat-file --batch | awk '/^[a-f0-9]+ blob [0-9]+$/ {next} 1' > "$copy/history"
jevons migrate-answers --journal "$journal" --history "$copy/history"
```

Inspect the JSON report. An exact historical card with one question
proves that question. With siblings, the original option path must match
exactly one question. Unproved entries stay in the unchanged source as
closed history. The tool publishes the complete new journal once and
refuses to replace it. For the actual cutover, use a final snapshot with
the previous writer stopped. Run the converter before opening the new
service. A legacy journal without a converted book blocks startup.

**Rollback.** The old journal is `choices-<sha256 of thread id>.jsonl` in
the service's home. Conversion leaves it untouched. Stop the new service
and start the earlier binary with the same home. It still opens that
journal. Answers recorded after cutover exist only in `answers-*.jsonl`.
Those questions will show as open again on the earlier binary and a tap
will send again. There is no reverse conversion.

**Topic order and selection.**
- Tapping a topic writes `topic_selection` in the pad's own database.
  The service keeps the latest choice of each topic across devices
  (`topic-order.json` in its home, so a restart keeps it) and writes
  `topic_choice` into every chat database.
- Each pad orders its topics as a query: the open topic, then the
  Overseer's focus, then topics by their latest choice (its own or
  `topic_choice`, whichever is later), then the feed's order. Nothing is
  stored by position, so the order survives an upgrade or restart and is
  the same on the Fold and Pippa.
- The selected topic is shared (slice 3). Each pad writes its own
  `topic_pick`; the service keeps the latest across devices and the
  agent's clear, writes `topic_selected` into every chat database, and is
  the one that tells the agent "selected" or "cleared" when the shared
  selection changes. The agent no longer clears the
  selection: `clear_selection_at` in `topics.json` is read and ignored. A
  topic the owner chose by hand stands until the owner clears it or chooses
  another, or the topic is retired. Nothing else (messages, replies, other
  topics arriving or changing) ends it. A retirement's clear is stamped one
  place after the pick it ends, never with the service's clock, so a pick
  of a live topic made after it is taken even if it arrives late or the
  pad's clock is behind. Typing, dictating and hands-free listening leave
  the open card of a hand-chosen topic up too. The service keeps the latest pick and wishes per thread.
  A panel that opens itself is local. Only a tap or an answer can write
  the device's pick. A rejected pick cannot supersede the shared row.
  `topic_selections` is no longer written (2026-12-23).
  The service watcher tells T3 about changes independently of pad sync.
- A snooze covers the sorted set of question names on that card.
  Reordering children preserves it. Adding or changing a question ends it.
- The chat database keeps `topic_identity` even when a topic is retired.
  Its id takes the same row if it returns. The old bundle can read its
  projection for one upgrade cycle. The new bundle reads the old feed
  only when `topic_source` is absent.
- Whether the topic list is open is the device's own (`view_state`,
  `topic_strip`), put back after an update or a restart. A later feature (deferred)
will compare the selection with what the agent last saw when a message
lands, and carry it in the message. That record is service-owned, keyed by
device and thread.

**Reactions.**
- Putting an emoji on an assistant message, or the same emoji again to
  take it off, writes `reaction` in the pad's own database, keyed by the
  message's id. Using an emoji writes `emoji_use`. Neither is sent to T3
  or to a provider.
- The service keeps the latest of each (`reactions.json` in its home, so a
  restart keeps it while a device is away) and writes `message_reaction`
  and `emoji_choice` into every chat database. An empty emoji is a removal
  and still wins when it is later.
- Each pad shows the later of its own row and the chat row. The rail is
  the shared uses, most recent first, at most six, and the seed fills any
  gap without being written. Nothing is stored by position.

**Dictation.**
- The pad inserts `dictation`, streams audio to the provider on the direct
  link, and sets `stopped_at` or `cancelled_at`.
- As words settle, the pad writes `transcript`, and at the end its
  outcome. The composer shows `transcript.text` and `partial`.
- If anything fails, `outcome = failed` and `problem` says what, in words
  the owner can act on. The draft keeps the settled text.
- If the app restarts mid-dictation, it finds a `listening` transcript
  with no live link, marks it `interrupted` and keeps its text.
- The service counts the allowance from `transcript.audio_seconds`, since
  it no longer sees the audio, and reports it in `capability`. The
  provider key it mints is also capped at the remaining daily allowance,
  so the limit holds even if a report is late.
- The native host holds the credential in memory and opens the provider
  link. Luau starts and stops a dictation, receives the words as events,
  and writes the rows.

**Answers, snoozes, speech and settings.** Each is a pad fact (an
`owner_message` with answer columns, `snooze_wish`, `speech_wish`, `setting`).
The service reacts with its own fact: `topic.answered_hash`,
`topic.snoozed_until`, `speech_outcome`, and `capability` where it applies.

## HTTP paths this replaces

| Path today | Becomes |
|---|---|
| `POST /v1/thread/send` (request row + `ack`) | `owner_message` → `landing`, `message` |
| `POST /v1/thread/edit` | `owner_revision` → `landing`, `message` |
| `POST /v1/thread/attachment` | `attachment` |
| `GET /v1/thread`, the `conversation` blob row | `thread`, `message` |
| `GET /v1/topics`, `topic_list`, `topics` | `topic_source`, `topic`. The service answers none of `GET /v1/topics` or `POST /v1/topics/*` and writes none of the three tables (2026-12-23) |
| `POST /v1/topics/select`, `/deselect`, `topic_selections`, the pad's "selected topic" notes | `topic_pick` → `topic_selected`, told to the agent by the service; `topic_selection` → `topic_choice` for order |
| `POST /v1/topics/answer` | `owner_message` answer columns → `topic.answered_hash` |
| `POST /v1/topics/snooze`, `/wake` | `snooze_wish` → `topic.snoozed_until` |
| `POST /v1/voice/settings` | `setting` (done, 2026-12-23; the service no longer answers the request) |
| `GET /v1/recognition/status`, `/v1/speech/status`, `/v1/speech/voices` | `capability` (done, 2026-12-23) |
| `GET /v1/usage` | Retired on the pad. Limits come from `usage_limit`, `usage_limit_backend`, and `usage_limit_source`. The service temporarily reads the local T3 usage plugin over loopback HTTP pending sqlpipe's relay support (🎯T135). |
| `POST /v1/speech/voice` | `setting` (`jevonsVoiceHosted`, done) |
| `/v1/speech/words` | `speech_wish` → `speech_outcome` (done, 2026-12-23) |
| `POST /v1/speech`, `/v1/speech/sample` | **Stay requests.** They carry a relayed clip's audio, too large for a row until sqlpipe carries large values; the pinned sqlpipe (v0.44.0) does not. A direct fetch needs neither. |
| `POST /v1/speech/direct` | none (`speech_fetch` until 2026-12-25; a pad no longer fetches speech itself) |
| `POST /v1/pipe/mic`, `/v1/pipe/words` | `dictation` and `transcript`, audio on the direct link. The two paths still serve the relay fallback (see "The voice boundary") |
| `POST /v1/pad/notification-permission` | `device_view.notification_permission` |
| `pad_state` `request/<id>` rows, the `ack` table, exchange.luau's 45 s timeout | **Not removed.** What the owner writes (a message, an answer, an edit) and every voice setting, status and wish is rows, never a request. Requests carry only a relayed speech clip and its sample (`/v1/speech`, `/v1/speech/sample`), the picture upload, crop and discard (`/v1/thread/attachment*`) and the notification permission (`/v1/pad/notification-permission`); exchange.luau keeps the outbox, the `ack` table and the 45 s timeout (180 s for a picture) for them. The service answers any other request path with 404 (`requestable`), `/v1/thread/send` and `/v1/thread/edit` included: those are `owner_message` rows only (2026-12-23). An edit's row is posted once; the pad no longer retries it or times it out (turn.luau). |
| `pad_log` | `pad_event` (same fact, kept bounded) |
| Service files `device-*.json` (Selected, Seen, Answered), `messages-*.jsonl` (receipts), `topic-keys-*.json` | `topic_choice`, `device_view`, `landing`, `message.owner_message`, and the key rule |

The earlier paths `/v1/chat/open`, `/v1/chat/close`,
`/v1/chat/messages` and `/v1/chat/send` have no handler in the standalone
service. They are deleted.

**Stays HTTP, because it is not app state:**
- pairing (`/v1/pad/pair`, `/v1/pad/pair/tailnet`), by the host itself: neither
  the code nor the token reaches Luau (docs/design/secret-cards.md, "Pairing");
- the authentication probe (`GET /v1/status`);
- the bundle download (`GET /v1/pad/bundle`), which is code, not state;
- the sqlpipe pipes themselves;
- the handing over of short-lived voice credentials (the voice-link
  worker's design), because a credential is never staged in sqlpipe.

**Never on sqlpipe:** secret answers (`POST /v1/secrets/answer`). A private
value must not be staged in a replicated database: the native host posts it
to the service, which passes it straight to T3 Code. The pending requests
themselves, metadata only, are the `secret_card` fact.

## Schema changes and restarts

- **the service's tables:** the service migrates them with sqlift when it
  opens a device's file. The pad's replica adopts every one of them (rule 5).
  A replica that cannot adopt or apply drops the tables it brought and
  converges from empty, since everything in them can be rebuilt.
- **the pad's tables:** the bundle declares them and the host applies them
  on load. The service's replica adopts them the same way.
- **Mixed versions:** changes are additive (rule 5). A new bundle runs
  against an old service, and the reverse, for at least one release.
- **Service restart:** the master's changeset queue is lost, so replicas
  see a sequence gap and converge by diff. Under rules 1 and 2 that diff
  always applies.
- **The apps installed today** track a fixed table list and hold their
  device schema in the APK. Leaving that takes one APK install on each
  pad (slice 0). After that, schema changes ship with the bundle and the
  service alone.

## Changes needed in sqlpipe

1. **Keys: text, composite and WITHOUT ROWID keys, bucketed by a hash.** `compute_buckets`
   (SQLite) and `pg_all_buckets` (Postgres) step through every bucket from
   the smallest rowid to the largest. A key near 2^52 means about 2^42
   steps, which is the first-sync hang. sqlpipe also accepts only an
   `INTEGER PRIMARY KEY`.
   - Fix (the sqlpipe library worker is on it, protocol 10): bucket by a
     hash of the primary key, and accept text, composite and WITHOUT ROWID
     keys. Key choice then never affects sync cost.
2. **A replica cannot follow a master that gained a table.** A replica
   opened with a fixed table list sees the master's larger schema as a
   mismatch and stops syncing.
   - Fix: `SchemaAdopt` with no table filter adopts the master's full
     table set. The schema fingerprint covers the tables both sides
     replicate, so a master that adds a table does not stop old replicas
     that ignore it.
3. **The diff apply fails on secondary UNIQUE constraints.**
   `apply_diff_rows` applies the inserts with a REPLACE handler before the
   deletes. When an id moves between rows, SQLite reports CONSTRAINT on the
   final pass, and REPLACE there yields SQLITE_MISUSE ("not an error").
   - Fix: apply the deletes first, and treat a CONSTRAINT conflict as a
     reported failure, not MISUSE.
   - Jevons stops depending on this (rule 2), but other users of the
     library still do.
4. **A replica that cannot apply a diff loops.** The Fold refused 1,964
   times in 7 minutes, with no backoff and no recovery.
   - Fix: after a failed diff, the replica clears its tracked tables and
     converges from empty. A replica holds no facts of its own, so this
     is always safe. Back off between attempts.
5. **A master restart looks like a refusal.** A sequence gap after a
   master restart is logged by the replica as "refused a message", which
   reads as a fault.
   - Fix: give the master a generation id (random, chosen at open) that
     changesets carry. A replica that sees a new generation converges
     without calling it a refusal.

## Order of work

Each slice is tested on a lab emulator and a scratch thread, then handed to
the integrator, which deploys jevons/live. The owner's send path comes
first. Dictation follows as soon as the voice-link worker's transport is
ready.

0. **Hosts that follow the master (one APK install per pad).**
   - The chat replica adopts every table the master has, with no list in
     the APK.
   - The bundle declares the device database's tables through one host
     primitive.
   - A replica that fails a diff resets and converges from empty, with
     backoff, until sqlpipe changes 4 and 5 ship.
   - Without this, every later slice that adds a table breaks the
     installed apps.
1. **Send path.** Its tables are rowid-keyed, so it does not wait for
   sqlpipe change 1.
   - `generation`, `owner_message`, `landing`, `thread`,
     `message`. The bubble derives from state, so the pad has no timeout
     and no false "Not sent".
   - The service drops `conversation`, `ack` and request handling for
     sends.
2. **Draft and dictation state.**
   - `thread_draft` (done): what is being written, one row per
     conversation.
   - `dictation` ends (done): `ended_at`, `outcome`, `problem`, logged by
     the service. No `transcript` table: its facts are already elsewhere.
   - The voice-link worker owns the audio transport; the pad writes only
     the dictation's facts around it.
3. **Topics.** `topic` and `topic_source` keyed by topic id (the
   `topic-keys` file is read once for retired rows, with the chat master's
   current keys taking priority), `device_view`, answers and snoozes,
   and the shared selection (`topic_pick` → `topic_selected`).
   Topic order (`topic_selection`, `topic_choice`) and the focus mark
   landed early, on 2026-12-14, to fix the MRU regression.
4. **The rest.**
   - Revisions, attachments, speech, settings, capabilities and
     notification permission.
   - Every remaining host pref and file store in "Where each piece of
     device storage goes" moves to sqlpipe or memory, and `host.pref`
     and `host.set_pref` leave both hosts.
   - `pad_event` is bounded. The `request/` rows, the `ack` table and
     `exchange.request` are removed.

During each slice the service keeps the old request handlers for the paths
that slice replaces until both pads run the new bundle. The service serves
the bundle, so that window is one install.

## Pad storage and bundle trust

Pairing restores shared state through sqlpipe. The app excludes local replicas,
their sidecars and cached bundles from backup and device transfer. An offline
start uses the last running hash in the private replica and verifies the cached
content again. This assumes the operating system protects private app storage.
A party already able to rewrite that storage is outside this protection.
A digest checks content against the service’s own statement. There is no
independent release signature or separate release key.

## Contextual topics (🎯T1498)

The service projects the file and active source assertions together through
`topic_identity` and `topic`. The latter adds purpose, ephemeral, action,
severity and raised_at. The id carries the producer namespace and stable key.
Existing Overseer files need no changes. An optional "purpose": "try" on a
regular waiting_on_owner question gives it the play triangle and “Try it”.
Supply the instruction in ask and the two ordinary options “It works” and
“Still wrong”. The service adds a third to every try card that asks one
question, “Assume it works, check later” (`offerAssumed` in
internal/service/try.go): the card leaves as for a yes, and those words are
what the Overseer receives, so the answer is recorded as unverified and never
as the owner having looked. The option is left out of the question's hash, so
a card written before it keeps its snooze, dismissal or answer. It remains a
regular question through snooze and restart.

A try card whose `asks` each have a `try` is a card of checks
(internal/service/checks.go; the Overseer's `scripts/record.md` has the
shape). The pad shows every check at once with its own trial and three
answers. Each check is a question of its own, so its answer is the shared
fact keyed by the card's id and the check's, and the message is the option's
`send` words, which name the check. Unlike other answers it can be changed
until the card resolves, when every check has one. "Still wrong" also opens
the draft, and a build trial with a failed check stays on the pad.

The service reserves `notice:`
and `context:`. Projected actions are typed destinations. Only a pad's own
Luau can supply a device control, and a tool may supply only an HTTPS link.
The service holds the active set alongside its shared selection and snoozes.
A complete source snapshot can withdraw a missing assertion. A read failure
cannot. The pad's `pad_topic` rows describe current local conditions and are
reconstructed from the host. An ordinary update preserves the snooze. A
critical escalation or a new occurrence has a fresh token. Resolution
retires the shared selection and snooze together. The open subject and
focus stay first. The remaining source and regular topics alternate,
preserving each list's recent choices. Unvisited source topics start with
critical warnings, then requests, warnings and results, oldest first.

## Idle pads and power (🎯T1505)

A live pad leaves one empty chat exchange open. The service releases the
session lock, waits for a master write and flushes again under that lock.
There is no second channel or wake alarm. A new exchange retires an
overlapping read. A lost response may have advanced the master, so the pad
converges from its local rows after loss, resume or a forgotten session.
A rollback service that does not echo X-Jevons-Wait gets a five-second
compatibility delay.

* A change returns immediately, both in front and behind. The 90-second
  renewal bounds a lost path and keeps the HTTP request below the tunnel
  timeout. Reads time out at 110 seconds. Android reopens on a new default
  network or leaving Doze. There is no delivery bound while the OS suspends
  execution or networking. iOS reopens on foreground entry.
* Failed Android reads retry after one second, doubling to 30 seconds in
  front and five minutes behind. Pending device writes back off separately
  to five minutes. Neither replica needs new owner input for recovery.
  Status is checked on connection or retry. Foreground journal maintenance
  checks locally every 30 seconds and only ships pending data.
* The Mac checks file topics and snooze expiry every 250 ms, the conversation
  every second and private prompts every two seconds because those sources
  have no change subscription here. It checks the APK publication file
  every five seconds during Android waits because the installer runs outside
  the service. Loadmon (5 s), plan limits (30 s) and trends (5 min) feed
  visible charts. Behind Home they ride the next chat exchange. Critical
  incidents still change topics immediately. The hourly home Wi-Fi expiry
  sweep is local. Submission retries only run for unresolved work.
* Hands-free microphone capture, speech detection, contention and error
  recovery run locally as before. A busy indicator refreshes its lease
  only during an operation. Voice transport timers and the service's
  30-second stream expiry belong to active dictation. Location checks
  every five seconds enforce an active share's deadlines. Bundle and APK
  retries and operation timeouts apply only to pending work. No such
  operation is started to keep an idle session alive.

Android samples on an existing chat completion at most once per 15 minutes.
The latest power_sample in pad_state is disposable. The Mac retains seven
days of typed pad_power values. Requests count attempted pipe calls and
empty means no outgoing batch, including a held read. Microphone and
recogniser time measure elapsed open sessions, not CPU time. Compare
successive samples for the same device and process start, with increasing
elapsed time and counters. Separate charging, mixed screen or transport
intervals and unavailable charge counters. For like unplugged stretches,
compare charge loss in mAh per screen-off hour, calls and empty calls per
hour, and microphone and recogniser duty. A single snapshot gives no rate.
