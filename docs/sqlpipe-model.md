# Jevons on sqlpipe: the fact model

Every exchange between a pad (the Fold, Pippa) and the Jevons service moves
onto sqlpipe as shared state. Each side writes its own facts as rows. Each
side reacts to the state it sees. Convergence of the replicas is the
delivery. No HTTP request or response carries app state. The one exception
is voice audio, explained under "The voice boundary" below.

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
3. **Each table has exactly one writer.** The pad masters the device
   database and the service masters the chat database. A side never
   writes the other side's tables. It writes its own fact about them.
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
  the app restarts, and is never written anywhere: whether the topic strip
  is expanded, the scroll position, whether the attach row is open, the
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
- **The shared-choice pattern.** A fact the owner makes on one device and
  every device must show (topic order and reactions today; settings next)
  is written by each device into its own database, keyed by what it is
  about, with the time and the device. The service keeps the latest per
  key and writes it into every chat database. No device writes another's
  rows, so there is one writer per table (rule 3), and the latest choice
  wins everywhere. Topic order works this way: `topic_selection` (pad) →
  `topic_choice` (service).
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
moment, and the service's copy of its database is in memory.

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

On upgrade the service takes a SQLite snapshot in
`owner.before-submissions` before migrating `owner.db`. The original
journals and chat databases supply earlier outcomes. An import marker
is written after conversion. If the owner store disappears the service
shows a storage notice and stops taking submissions. Restore from a
verified backup with the service stopped. Do not remove the creation
marker to make a new, empty store.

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
| Whether the topic strip is expanded | local | memory (done) |
| When the attach row last opened (`chatAttachOpened`) | local | memory (done) |
| Whether the owner muted this pad's voice (`jevonsOutputMute`) | a fact of the device | `output_mute` (done) |
| Usage meter width (`usage.meter.width`) | local | memory (done) |
| Composer draft (`jevonsChatDraft`) | shared, per device | `thread_draft`, one row per conversation (done, 🎯T1477). The old preference and the one-row `draft` are read once and no longer written |
| Send journal and outbox (`jevonsChatJournal`) | shared | `owner_message` and `landing` (done, 🎯T1477: the journal, the outbox and the send timer are gone; edits and attachments still use the request path) |
| The whole chat screen, saved by Android at every change (`session` in SharedPreferences: transcript, outbox, notes, topic memory) | none: each part is already a row, or local | removed, and the old copy is deleted at startup (done, 🎯T1477) |
| A tap on the composer before it takes input | local | memory, for the conversation and the composer it was made in (done, 🎯T1477) |
| Topics memory: answered, asked, said, finished, attention | shared | `topic.answered_hash` and pad facts; the rest to memory (slice 3) |
| Pause, hands-free silence limit, cue, recognition, fallback, reply source and hosted voice | shared | Each choice has its own clock in `remembered`. Pads read `voice_settings` continuously. |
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
| Exit report cursor (`ExitReporter`), log staging (`LogJournal`, `HostLog`), busy marker (`BusyState`) | diagnostics | `pad_event`, with the host writing what Luau cannot (slice 4) |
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

There are two databases per paired device. Both already exist, and the
transport stays as it is.

| Database | Written by | Stored | Replica | Pipe |
|---|---|---|---|---|
| device (`jevons-device`) | the pad | on the pad's disk | in the service's memory, rebuilt by converge | `POST /v1/pipe/device` |
| chat (`chat-<device digest>.db`) | the service | on the service's disk | on the pad's disk (`jevons-replica`) | `POST /v1/pipe/chat` |

sqlpipe's `Peer` (one database with each side owning some tables) would do
the same job. Two directed master/replica pipes already work, so the
migration keeps them. Moving to `Peer` later would change no table.

## The voice boundary

Rulings by the owner, 2026-12-14: voice audio is the one exception,
because of its latency requirements.

- **Audio goes direct.** Dictation and speech audio travel on a direct
  link between the device and the provider (Soniox, Google TTS). The
  service mints short-lived credentials and hands them to the device
  outside sqlpipe. A credential is never staged in a replicated database.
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
- **Retired:** `/v1/pipe/mic`, `/v1/pipe/words` and their throwaway
  in-memory databases.
- **Why this matters:** on 2026-12-14 at 19:46 the Fold's dictation failed
  with "voice connection fell behind". The service dialled Soniox inside
  the mic request, under the audio lock, with a 4 s timeout, while the pad
  buffers only 5 s of audio. A direct link removes that hop.

## The pad's facts (device database)

| Table | Key | Why this key | Columns | Meaning |
|---|---|---|---|---|
| `pad_state` | (`pad_id`, `running_apk`) | One installed Android package per device. | `value` (version code, revision and Android installation time), `at` | The native build reporting from this process. |
| `owner_message` | rowid; `id` UNIQUE | Written in sequence, sent in that order; the id (`<device>-<generation>-<rowid>`) is what T3 sees. | `thread_id`, `text`, `spoken`, `written_at`, `draft_no`, `topic_id`, `ask_hash`, `option`, `draft_rev`, `resends`, `pictures`, `about`, `about_name`, `voice_reply`, `voice_cancelled`, `voice_run`, `voice_position` | The owner wrote this message. A dictated send (`spoken`) opens its own `voice_reply` in the same insert. It stays empty until this device has a durable verdict for the answer, then names the agent item. Typed and older rows have NULL. The owner can cancel an outstanding answer. The run and position identify its place in the transcript even after the owner bubble leaves the page. `pictures` names its images, one per line, each `<hash>` or, cropped, `<hash>#x,y,w,h` (the part shown, in the kept picture's own pixels; crop.luau, picturecrop.go). `about` and `about_name` are the card selected when it was written, by id and by the badge it had then (empty when none was); a send again copies them from the refused message, so the agent is told the same whenever it is delivered. `draft_rev` is the revision of the conversation's draft that it is (see `thread_draft`): writing the message spends that revision, in the one statement. `resends` is the refused message this one replaces. `draft_no` is an earlier bundle's count. `topic_id`, `ask_hash` and `option` are set when it is a tapped answer to a topic's question. `speaker` is whether this device's speaker (its reply voice) was on as the owner wrote it: 1 on, 0 off (Jevons muted, hands-free muted, the latch off, or a host that cannot speak), NULL when not known (a bundle without it, or a conversation not yet read); a send again takes it as it is then. The service puts 🔇 in the agent's header when it is 0 (below); the pad shows nothing for it. Columns are appended in deploy order, never reordered. |
| `owner_revision` | rowid; `id` UNIQUE | As for owner_message. | `thread_id`, `revises` (T3 message id), `was`, `text`, `written_at` | The owner changed the wording of an earlier message. |
| `attachment` | SHA-256 of the bytes | Identical bytes are one picture in a conversation. Any number of messages can use it. | `owner_message`, `mime`, `name`, `data` BLOB | An image sent with a message. |
| `thread_draft` | rowid; `thread_id` UNIQUE | What is being written belongs to a conversation, so each has its own row and no other conversation's words can overwrite it. | `rev`, `text`, `voice`, `heard`, `attachments`, `edit_ref`, `edit_was`, `edit_stash`, `edit_note`, `edit_attachments`, `updated_at` (wall ms), `adopted` | What the owner has written there and not sent, written at every change. `rev` only goes up. The row is the composer's text unless an `owner_message` of the same conversation carries its `rev`, which says those words were sent. Nothing else clears it but the owner. Recovery writes the old draft revision or journal message ID into `adopted` with its words. Replaying that source leaves subsequent edits intact. `attachments` names images as `owner_message.pictures` does; `~x,y,w,h` after one is a crop still open on the pad, so an update or a restart does not lose it. |
| `draft` | pk 1 | Superseded by `thread_draft`; read once by its own conversation and blanked. | `thread_id`, `text`, `voice`, `heard`, `attachments` (newline-separated), `edit_key`, `edit_ref`, `edit_was`, `edit_stash`, `edit_note`, `edit_attachments`, `drafts`, `rev`, `updated_at` (wall ms) | What is in the compose box, written when it changes (done, slice 2). `drafts` counts the drafts this device has sent; a row whose `drafts` is below `MAX(owner_message.draft_no)` was already sent, so a kill between the message's write and the draft's never brings sent words back. |
| `device_view` | rowid 1 | One per device database. | `foreground`, `seen_position`, `notification_permission`, `app_version`, `bundle_version`, `updated_at` | What this device has seen and can do. Whether the topic strip is expanded and the scroll position are local state, held in memory. |
| `topic_pick` | rowid 1 | One per device database: this device's latest selection. | `topic_id` (empty: cleared), `at` (ms), `how` (`tap`, `answer`) | The owner selected or cleared a topic on this device (slice 3). |
| `topic_selection` | rowid; `topic_id` UNIQUE | One row per topic, replaced when it is chosen again. | `topic_id`, `selected_at` (ms) | The owner chose this topic on this device at that time. |
| `setting` | rowid; `name` UNIQUE | A setting is its name; order does not matter. | `value` JSON, `at` (ms) | The owner's choice on this device: left-handed, mute other media, the device's own voice (done). The voice settings go by a request and are the service's (`voice_settings`). |
| `snooze_wish` | topic id | One wish per topic; a newer one replaces it. | `topic_id`, `choice`, `at`, `ask_hash` | A snooze covers the current set of questions. Deleting the originating wish wakes it. An empty choice is a timestamped wake from either device. |
| `speech_wish` | (message id, voice) | Asking again for the same words in the same voice is the same wish. | `message_id`, `voice`, `at` | The owner asked to hear this message. |
| `dictation` | rowid; `id` UNIQUE | Started in sequence; the voice link's session id is `id`. | `thread_id`, `started_at`, `route` (`direct`, `relay`), `warm_key`, `first_words_ms` (done, 2026-12-15); `ended_at`, `outcome` (`listening`, `stopped`, `failed`, `interrupted`), `problem` (done, slice 2); `topic_id` | A new dictation starts as `listening`. Timing-only rows from older pads keep an unknown (NULL) outcome. How it ended is written once, the first end winning; one still open when the next starts was cut off (the app stopped) and is closed as `interrupted`. The service logs each end once (`voice outcome: device … dictation … outcome=… problem=…`), so a dictation that fails on a device is never silent. `topic_id` is the topic selected when it started. `first_words_ms` is from the tap to the first word, written once by the pad from the host's measure; the service logs each one (`voice timing: device … route=… warm_key=… first_words_ms=…`). Never shown to the owner. |
| `reaction` | rowid; `message_id` UNIQUE | One emoji on one message. The message's own id, never its place in the list. | `emoji`, `at` (ms) | The owner put this emoji on this message on this device. An empty emoji is them taking it off, and still takes part in latest-wins. |
| `emoji_use` | rowid; `emoji` UNIQUE | One row per emoji the owner has used. The recent list is a query, most recent first. | `used_at` (ms) | The owner used this emoji. The seed rail is not written. |
| `reply_voice` | rowid; `message_id` UNIQUE | One verdict per agent reply on this device, by the reply's own T3 item id, never its place in the list. | `thread_id`, `state` (`due`, `spoken`, `skipped`, `silent`), `why`, `due_at`, `at`, `position`, `waited_ms`, `seen`, `said` | Whether this device said the reply aloud (voice.luau). `due` is owed aloud; whenever the voice is free the oldest due reply is said. A reply leaves `due` when spoken or with a logged reason (`skipped`, including cancellation by the owner). Whether a reply was spoken is metadata: the pad never shows it (the owner, 2026-12-18). Only a reply never owed is `silent`. Whatever the system does to it (a stop the host reports and the owner did not make, such as iOS's audio interruption; the app going behind or being killed; the conversation changing; a module failing) leaves it due. (Android's host takes no audio focus yet, so a call there that leaves the speech engine running does not stop the voice.) Nothing is decided while the app cannot speak, and a reply owed in one conversation is never judged against another's page. `waited_ms` is time waited while the voice was free (the age limit under the `recent` backlog; car mode's `all` has none). `said` names the first paragraph spoken, so an amendment to it is owed again. Rows below the transcript are pruned, except one still due. `seen` is no longer written or read. Never read by the service. |
| `voice_thread` | rowid; `thread_id` UNIQUE | This device's attention to one conversation, by its T3 thread id. | `upto`, `speaker`, `await_after`, `at`, `await_cancelled`, `hands_free_after` | `upto` excludes history at the first read. Only the speaker control changes the manual latch. Hands-free keeps its own watermark. The two `await` fields cover an outstanding send from an older bundle. New dictated turns are kept individually on `owner_message`. Never read by the service. |
| `transcript` | — | Not built (slice 2 found it redundant). | — | The settled words are the draft's `heard`, a fact already; how the dictation ended is on `dictation`; partial words and doubts are local state in memory (`doubts.luau`). |
| `served_apk` | pk 1 | One current publication. | `rev`, `sha256`, `version`, `size`, `published` (wall ms) | The APK published by the live build. The paired HTTP route serves its bytes by hash. An evictable partial download is a cache of those bytes. |
| `generation` | rowid 1 | One per database. | `id`, `created_at` | This database's random generation id (rule 1). |
| `pad_event` | rowid | A log: order and locality are the point, and a line has no other identity. | `at`, `kind`, `line` | The pad's own log of faults and timings. This is a genuine log, not a queue. The pad keeps it bounded, and the service reads it for its log. |
| `dictation_correction` | rowid; `id` UNIQUE | One row per send or edit that changed dictated words; the id is that send's or edit's own name. | `heard`, `written`, `corrected_at`, `message`, `said` | The owner changed what was dictated before sending it, or edited a message dictated on this device. `heard` is what stood and `written` what was sent; `message` is the sent message an edit is about (empty for a send, whose `id` is the message); `said` is every word dictated into it, so the service can tell a replaced dictated word from a typed one. Rows are evidence, not a queue: the service reads past a cursor and keeps only the pairs that pass its vetting (`recognition_learning.go`, `docs/design/learned-terms.md`). Kept 72 hours and at most 64 rows. |
| `learned_term_removal` | the learned word's id (`pk`) | An id is one learned word and is never used twice, so a removal can only ever name that word. | `learned_at`, `at` | The owner took this learned word out, in Settings. It names the `learned_term` row it was shown (`pk` and `learned_at`) and never the word. The pad hides that row at once; the service removes the word on every device. Kept 90 days. |
| `applet_status` | rowid; `name` UNIQUE | One row per applet, by its name in the library. | `hash`, `running`, `shown`, `closed`, `status` JSON, `problem`, `at`, `stopped` | How an agent's applet stands on this device (docs/design/applets.md): the source it runs, whether it runs and its sheet is up, the applet's own report and why it stopped. `closed` is the `shown_at` the owner closed here, and `stopped` the `started_at` the owner stopped here (-1: none). The service reads it for `jevons applet list`. |

## The service's facts (chat database)

| Table | Key | Why this key | Columns | Meaning |
|---|---|---|---|---|
| `generation` | rowid 1 | One per database. | `id`, `created_at` | This database's random generation id (rule 1). |
| `thread` | pk 1 | Each chat database follows one T3 thread; its id is a column. | `id`, `title`, `active_run`, `running`, `editable`, `idle_since` (ms; 0 while it runs), `messages_rev` | The T3 thread this pad talks to, as it is now; written when any of it changes (done). No row: the service has not read the thread, or none is configured. `messages_rev` is the `rev` of the latest change to any `message` row, a removal included. |
| `message` | the service's rowid; `(thread_id, item_id)` UNIQUE | T3's own id for the item. Nothing is keyed by place in a list; `position` is a column. | `thread_id`, `item_id`, `position`, `message_id`, `sender` (`owner`, `agent`, `edit`, `revision`), `at`, `run_id`, `text`, `truncated`, `live`, `edited`, `original`, `revises`, `pictures`, `rev` | What is true of one message of the thread now (done; messages.go). A reply being written updates its own row (`live` 1 until it ends). `rev` only goes up, across the table and across restarts (Unix ms, or one more than the last), so a reader knows a row it has read from one changed since. The newest 400 are kept. The owner's copy is matched to the pad's `owner_message` by `message_id`. The one-row `conversation` blob is still written for a pad running a bundle from before this, and goes when none does. |
| `landing` | the owner message's rowid | It answers that one message. | `t3_message_id`, `landed_at`, `refused`, `trying_since`, `problem` | Where the owner's message or revision landed in T3, or why T3 refused it. If T3 is unreachable, `trying_since` and `problem` say so. |
| `owner_words` | the service's rowid; `id` UNIQUE | The message's own id, as in `owner_message`. | `device_id`, `thread_id`, `text`, `spoken`, `written_at`, `pictures`, `about`, `about_name`, `replaced`, `t3_message_id`, `landed_at`, `refused`, `problem` | Words of the owner's from any device that T3 does not have, or took within the day (ownerwords.go). A pad shows those it has no `owner_message` row for, and can send a refused one again. The service's own table of the same name in `owner.db` also has answers and new wordings, and every column the send needs. |
| `remembered` | the service's rowid; `(source, key)` UNIQUE | A row of the pad's table `source`, by that table's own key. | `value` (the row as JSON), `at` (ms) | What the owner last chose on this kind of device (remembered.go). A pad with no such row takes it as its own (facts.luau, `restore`). |
| `topic` | topic id | The feed's own id; display order is `ord`. | `id`, `ord`, `badge`, `title`, `state`, `summary`, `ask`, `ask_hash`, `options` JSON, `detail`, `answered_hash`, `answer_problem`, `snoozed_until`, `icon`, `links` JSON, `kind` (optional) | A topic in the Overseer's feed, as every pad sees it. |
| `topic_source` | rowid 1 | One per database. | `configured`, `version`, `error`, `snooze_options` JSON, `focus` | The state of the topic feed. `focus` is the topic the Overseer is discussing, from `topics.json`. |
| `topic_selected` | rowid 1 | One per database: the owner's selection, shared. | `topic_id` (empty: none), `at` (ms), `device_id`, `cleared_by` (`owner`, `agent`) | The latest `topic_pick` from any device, or the agent's clear (slice 3). Every pad shows it as its open topic. |
| `topic_choice` | rowid; `topic_id` UNIQUE | One row per topic: the owner's latest choice of it on any device. | `topic_id`, `selected_at` (ms), `device_id` | Shared topic order. The service merges every device's `topic_selection`, keeps the latest per topic, and writes it into every chat database. |
| `message_reaction` | rowid; `message_id` UNIQUE | One emoji per message, the latest across devices. | `emoji`, `at` (ms), `device_id` | The emoji on this message. Empty means taken off. The service merges every device's `reaction`. Nothing is sent to T3. |
| `emoji_choice` | rowid; `emoji` UNIQUE | One row per emoji, the latest use across devices. | `used_at` (ms), `device_id` | When the owner last used this emoji. The rail is this query, most recent first. |
| `capability` | name | A capability is its name. | `name`, `available`, `reason`, `back_at`, `value` JSON | What the service can do now: recognition, speech, the voice list, the dictation allowance and its use. Never a credential. |
| `usage_limit` | rowid, provider + window name + model UNIQUE | One row per allowance pool, kept inactive if it leaves the feed so it can return to its old row. | Used and remaining percent, band, reset time (ms), pace, history | The last reading for a pool. |
| `usage_limit_backend` | rowid, provider UNIQUE | One row per provider instance. | Display name, driver, status, as-of time and stale deadline (ms) | The provider's identity and how current its readings are. |
| `usage_limit_source` | rowid 1 | One row for the plan usage feed. | Content revision, pending, problem, problem since (ms) | Whether the feed is available. A failure leaves the last known readings intact. |
| `speech_outcome` | (message id, voice) | It answers that one wish. | `message_id`, `voice`, `text` (the paragraph to speak), `problem`, `at` | What the device should speak for a wish, or why it cannot. The audio itself comes over the direct provider link. |
| `learned_term` | the service's id for the word, never used twice | The word is not the key: a word removed and taught again is a new row, so an old removal cannot name it, and there is no second key for a diff to collide on. | `term`, `uses`, `learned_at`, `last_at` | A word the owner corrected after dictating it, in two messages or more, which is told to the speech provider (🎯T1487). The same rows are in every chat database, so Settings shows one list on every device. `uses` is how many messages corrected it. The evidence stays in the service's `recognition.db`; only words that are told are written here. |
| `secret_card` | the service's rowid; `(thread_id, item_id)` UNIQUE | T3's own ids for the card: the thread and its `secret_request` turn item. | `thread_id`, `item_id`, `thread_title`, `label`, `reason`, `url`, `delivery` (`secretRef`, `file`), `fields` JSON (`name`, `label`, `placeholder`, `secret`), `status` (`pending`, `saved`, `declined`, `cancelled`), `at` (ms) | An agent's secret prompt as T3 reports it (docs/design/secret-cards.md). Metadata only: no value is ever written here. The pad shows a card while `status` is `pending` and drops it when T3 says otherwise. Finished rows go after a day. Written only while the service's T3 sign-in holds `secrets:answer`. |
| `applet` | the service's rowid; `name` UNIQUE | An applet is its name in the service's library (`applets.db`). | `title`, `about`, `source`, `hash`, `updated_at`, `running`, `state` JSON, `state_at`, `shown_at`, `hidden_at`, `device`, `started_at` | An agent's applet and its whole wish for it (docs/design/applets.md): its Luau, whether it should run, its desired state, when its sheet was last asked for or put away. Latest wins. On a pad it is not aimed at (`device`), `running` and `shown_at` are 0. A removed applet's row goes. |

## Pad message forms

The agent reads the owner's pad in T3, and cannot see the screen. No pad
message's meaning may depend on context the agent cannot see: one that is
about a card, or about an earlier message, says which, in two parts.

```
📐 <device> › <card badge>: <words>
[topic <card id>]
```

The first line is for reading. The last line is for matching, and is always
`[<kind> <id>]` on a line of its own, whichever message it ends: kind is
`topic` (a card's id) or `message` (an earlier message's T3 id). One helper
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
| A tap on a card's option (an answer) | `📐 iPad › Mac dimmer: Done` | `[topic dimmer]` |
| Words typed while a card is selected (`📐🎙` when dictated) | `📐 iPad › Mac dimmer: Turn it down` | `[topic dimmer]` |
| Words typed with no card selected | `📐 iPad: Turn it down` | none |
| A card selected or left | `📐 iPad selected topic Mac dimmer`, `📐 iPad cleared topic Mac dimmer` | `[topic dimmer]` |
| An edit of an earlier message | `📐✏️ iPad: «Please move the red square to…» Please move the [red→blue] square to the …` | `[message m1]` |

Read the machine line as **the last line, and only that line**. The service
always writes it last, and no line of anyone's own words can look like one:
a line of words that begins (after any spaces) `[topic ` or `[message ` is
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
  clientRequestId `jevons-pad-<device>-<id>` for deduplication. T3's
  attachment send lacks that key. Once a send might have reached T3,
  only a receipt or an exact upload ID match confirms it. Otherwise the
  service refuses the message and asks the owner to check the conversation.
- Success writes `landing.t3_message_id`. A refusal writes `landing.refused`.
  Temporary failures at the T3 boundary write `trying_since` and `problem`.
  After two minutes the service stops trying, records a visible refusal
  and proceeds to later messages.
- The bubble is a query: a landing means sent, a refusal means failed with
  the reason, no landing means sending. If `trying_since` is older than a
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
  The previous bundle reconciles its own `topic_selections` mirror only.
  A new bundle on the previous service saves its pick for the upgrade.
  The service watcher tells T3 about changes independently of pad sync.
- A snooze covers the sorted set of question names on that card.
  Reordering children preserves it. Adding or changing a question ends it.
- The chat database keeps `topic_identity` even when a topic is retired.
  Its id takes the same row if it returns. The old bundle can read its
  projection for one upgrade cycle. The new bundle reads the old feed
  only when `topic_source` is absent.
- Whether the topic strip is expanded is local state, reset by an app
  restart. A later feature (deferred)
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
| `GET /v1/topics`, `topic_list`, `topics` | `topic_source`, `topic` |
| `POST /v1/topics/select`, `/deselect`, `topic_selections`, the pad's "selected topic" notes | `topic_pick` → `topic_selected`, told to the agent by the service; `topic_selection` → `topic_choice` for order |
| `POST /v1/topics/answer` | `owner_message` answer columns → `topic.answered_hash` |
| `POST /v1/topics/snooze`, `/wake` | `snooze_wish` → `topic.snoozed_until` |
| `POST /v1/voice/settings` | `setting` |
| `GET /v1/recognition/status`, `/v1/speech/status`, `/v1/speech/voices` | `capability` |
| `GET /v1/usage` | Retired on the pad. Limits come from `usage_limit`, `usage_limit_backend`, and `usage_limit_source`. The service temporarily reads the local T3 usage plugin over loopback HTTP pending sqlpipe's relay support (🎯T135). |
| `POST /v1/speech/voice` | `setting` (voice) |
| `POST /v1/speech`, `/v1/speech/words`, `/v1/speech/sample` | `speech_wish` → `speech_outcome`, audio on the direct link |
| `POST /v1/pipe/mic`, `/v1/pipe/words` | `dictation` and `transcript`, audio on the direct link |
| `POST /v1/pad/notification-permission` | `device_view.notification_permission` |
| `pad_state` `request/<id>` rows, the `ack` table, exchange.luau's 45 s timeout | removed |
| `pad_log` | `pad_event` (same fact, kept bounded) |
| Service files `device-*.json` (Selected, Seen, Answered), `messages-*.jsonl` (receipts), `topic-keys-*.json` | `topic_choice`, `device_view`, `landing`, `message.owner_message`, and the key rule |

The earlier paths `/v1/chat/open`, `/v1/chat/close`,
`/v1/chat/messages` and `/v1/chat/send` have no handler in the standalone
service. They are deleted.

**Stays HTTP, because it is not app state:**
- pairing (`/v1/pad/pair`, `/v1/pad/pair/tailnet`);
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

- **chat database:** the service migrates it with sqlift when it opens it.
  The pad's replica adopts every table the master has (rule 5). A replica
  that cannot adopt or apply throws itself away and converges from empty,
  since everything in it can be rebuilt.
- **device database:** the bundle declares the pad's tables and the host
  applies them with sqlift on load. The service's in-memory replica adopts
  the pad's schema the same way.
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
“Still wrong”. It remains a regular question through snooze and restart.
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
