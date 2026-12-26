--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- This device's own facts (docs/sqlpipe-model.md): tables of the device
-- database, written only here, which the service's replica adopts. The
-- bundle declares every one of them in one place, in a call of its own at
-- load: reopening the database over a new table is slow on a busy phone,
-- and no tap may carry it into its time limit. A failed declaration is not
-- remembered; the next use declares again. A host without the device
-- database (an older app) has no facts, and each caller says what it does
-- instead.

local clock = require("clock")
local json = require("json")
local S = require("state")
local M = {}

-- Everything here is ephemeral: this device can be wiped. What must outlast
-- it the service keeps in a table of its own (docs/sqlpipe-model.md, "What a
-- device says is ephemeral"), and a new table says which kind it is in
-- internal/service/padtables_test.go, or the gate fails.
local TABLES = {
	-- One row a call. All of a live call that the owner would notice is here,
	-- so a new bundle or process takes it up as it was (owner_call.luau):
	-- muted; greeted (the reason was said through, or passed over);
	-- hands_free_before (what hands-free was before the voice took the call:
	-- -1 not yet, 0 off, 1 on, 2 on with the draft held); panel_hidden (0 the
	-- call screen, 1 dismissed, 2 behind the call's settings). mode (alert,
	-- ask, talk), urgency and expected (an ask's answers, JSON) are the
	-- service's; outcome and answer are what an ask came to here.
	[[CREATE TABLE owner_call_state (
  pk INTEGER PRIMARY KEY,
  call_id TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL,
  at INTEGER NOT NULL,
  ring_until INTEGER NOT NULL,
  reason TEXT NOT NULL,
  address TEXT NOT NULL,
  missed_shown INTEGER NOT NULL DEFAULT 0,
  panel_hidden INTEGER NOT NULL DEFAULT 0,
  muted INTEGER NOT NULL DEFAULT 0,
  greeted INTEGER NOT NULL DEFAULT 0,
  hands_free_before INTEGER NOT NULL DEFAULT -1,
  mode TEXT NOT NULL DEFAULT 'talk',
  urgency TEXT NOT NULL DEFAULT 'normal',
  expected TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT '',
  answer TEXT NOT NULL DEFAULT ''
)]],
    [[CREATE TABLE practice_observation (
  pk INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  name TEXT NOT NULL,
  epoch INTEGER NOT NULL,
  at INTEGER NOT NULL,
  value TEXT NOT NULL,
  UNIQUE(kind, name)
)]],
	-- What the owner wrote, keyed by its rowid, named by the send's own
	-- stable name (its identity in T3 too). The service forwards it and says
	-- where it landed in its own `landing` table. draft_rev is the revision
	-- of the conversation's draft this message is (thread_draft): writing the
	-- message is what spends that revision, so there is no second write that
	-- an interruption could part from the first. resends is the id of the
	-- refused message this one takes the place of. about and about_name: the
	-- card selected when the words were written, by id and by its badge then
	-- (the service says so to the agent, and a send again keeps them). (draft_no:
	-- an earlier bundle's count of sends. Columns are only ever appended.)
	-- speaker: whether the device's speaker (its reply voice) was on as the
	-- words were written, 1 or 0, NULL when that was not known. The service
	-- tells the agent when it was off; the owner's screen shows nothing for it.
	-- voice_cancelled: the owner stopped output after it, so its answer is
	-- not asked for aloud any more. (voice_reply, voice_run and
	-- voice_position, which tied a dictated send to its reply, are no
	-- longer read: the replies owed follow the latest message, voice.luau.)
	-- began_over, began_run: where the transcript stood when the owner began
	-- composing it (the draft's, below), copied as it is sent: replies at or
	-- below that place from runs that had finished are ones the owner could
	-- already have heard, and this message overtakes them; any other reply
	-- before it landed while they were composing and is still owed.
	[[CREATE TABLE owner_message (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  spoken INTEGER NOT NULL DEFAULT 0,
  written_at INTEGER NOT NULL,
  draft_no INTEGER,
  topic_id TEXT NOT NULL DEFAULT '',
  ask_hash TEXT NOT NULL DEFAULT '',
  option TEXT NOT NULL DEFAULT '',
  draft_rev INTEGER,
  resends TEXT,
  pictures TEXT NOT NULL DEFAULT '',
  about TEXT NOT NULL DEFAULT '',
  about_name TEXT NOT NULL DEFAULT '',
  voice_reply TEXT,
  voice_cancelled INTEGER NOT NULL DEFAULT 0,
  voice_run TEXT,
  voice_position INTEGER,
  speaker INTEGER,
  revises TEXT NOT NULL DEFAULT '',
  was TEXT NOT NULL DEFAULT '',
  withdrawn INTEGER NOT NULL DEFAULT 0,
  began_over INTEGER,
  began_run TEXT NOT NULL DEFAULT '',
  binding TEXT NOT NULL DEFAULT ''
)]],
	-- A hand-back belongs to the exact grant, a stop to one run.
	[[CREATE TABLE specialist_choice (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL,
  binding TEXT NOT NULL,
  run_id TEXT NOT NULL,
  UNIQUE (binding, run_id)
)]],
	[[CREATE TABLE expert_voice (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL UNIQUE,
  voice TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	[[CREATE TABLE conversation_seen (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL
)]],
	-- What the owner has written in each conversation and not sent: one row
	-- a conversation, keyed by it, written at every change (compose.luau).
	-- rev goes up with every write and never back. The row is the composer's
	-- text unless an owner_message carries its rev, which says those words
	-- were sent. Nothing else clears it but the owner. Attachment handles are
	-- one per line. edit_*: the earlier message open in the composer, and
	-- what was being written before it was opened. adopted names the legacy
	-- sources taken up here, one per line, even after later edits and sends.
	-- began_over, began_run: where the transcript stood when the words began
	-- (the draft went from empty to words): the highest position then on the
	-- page and the run then going, '' when none. NULL while the draft is
	-- empty. Replies that finish after that are the owner's to hear after
	-- they send (voice.luau).
	-- joined: the ids of the attaching rows this draft has taken, one a line,
	-- for as long as those rows are there (compose.luau, tidy_joined).
	[[CREATE TABLE thread_draft (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  voice INTEGER NOT NULL DEFAULT 0,
  heard TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '',
  edit_ref TEXT,
  edit_was TEXT,
  edit_stash TEXT,
  edit_note TEXT,
  edit_attachments TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  adopted TEXT NOT NULL DEFAULT '',
  began_over INTEGER,
  began_run TEXT NOT NULL DEFAULT '',
  joined TEXT NOT NULL DEFAULT ''
)]],
	-- A picture put on a conversation's message and not part of its draft yet,
	-- from the moment it is accepted (compose.luau): id is this device's name
	-- for it. request names the device's row that holds its bytes and carries
	-- them to the service, written before this row is; size is their length.
	-- handle is what the service named it, once it has it; problem is why it
	-- would not. gone: the owner took it off the message before that was known.
	-- The draft takes it by naming this row's id in thread_draft.joined, in the
	-- statement that puts the picture in the draft; the row goes after that, or
	-- when the picture is let go.
	-- A ready picture taken off the draft has size 0 and gone = 1. That
	-- removal stands until neither the local draft nor the replica shows it.
	[[CREATE TABLE attaching (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  request TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL,
  handle TEXT NOT NULL DEFAULT '',
  problem TEXT NOT NULL DEFAULT '',
  gone INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL
)]],
	-- An earlier bundle's one draft (pk 1), whatever conversation it was for.
	-- Read once, by its own conversation, and blanked (compose.luau, adopt).
	[[CREATE TABLE draft (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT,
  text TEXT NOT NULL DEFAULT '',
  voice INTEGER NOT NULL DEFAULT 0,
  heard TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '',
  edit_key TEXT,
  edit_ref TEXT,
  edit_was TEXT,
  edit_stash TEXT,
  edit_note TEXT,
  edit_attachments TEXT NOT NULL DEFAULT '',
  drafts INTEGER NOT NULL DEFAULT 0,
  rev INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
)]],
	-- What the recogniser heard and what the owner submitted from that
	-- composer. The service compares the fields to learn vetted words
	-- (🎯T1487). The submission's own id makes the evidence immutable.
	-- message: the message the row is about when it is not the row's own
	-- (an edit of a sent message has an id of its own). said: every word
	-- dictated into that message, so a change to a typed word is not taken
	-- for a mishearing.
	[[CREATE TABLE dictation_correction (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  heard TEXT NOT NULL,
  written TEXT NOT NULL,
  corrected_at INTEGER NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  said TEXT NOT NULL DEFAULT ''
)]],
	-- The owner took a learned word out (Settings, learned.luau). The row
	-- names the word by the chat replica's learned_term row, its id and the
	-- time on it, never by its letters: the service takes it off every
	-- device, and an id that has since come to mean nothing removes nothing.
	[[CREATE TABLE learned_term_removal (
  pk INTEGER PRIMARY KEY,
  learned_at INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- When the owner last chose each topic on this device. The strip's order
	-- is a query over it (most recent first), so it survives an upgrade, a
	-- restart and a new bundle. Keyed by the topic's own id.
	[[CREATE TABLE topic_selection (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL UNIQUE,
  selected_at INTEGER NOT NULL
)]],
	-- A hosted dictation the owner started, keyed by its own id (the voice
	-- link's session id). How quickly words came: milliseconds from the tap
	-- to the first word, by which route (direct to the provider, or relayed
	-- through the Mac) and whether the direct key was kept warm. Metadata
	-- for the service, never shown to the owner. NULL means the old
	-- bundle only recorded timing. A new row starts as listening, then:
	-- outcome stopped (the listen ended: its final came, or it ended with nothing sent), failed
	-- (problem is the host's words for what failed) or interrupted (problem
	-- says by what: a module failure, or the app went away mid-listen,
	-- marked when the next dictation starts).
	-- What the recogniser wrote, kept so that the owner's later changes can
	-- be read against it (voice.luau, dictationevidence.go): raw is the
	-- owner's words as the recogniser gave them, other voices left out and
	-- nothing else done to them (raw_final 1: its final words; 0: the listen
	-- ended on words still provisional); composed is what the dictation then
	-- left in the draft, before any change by hand; model is the recogniser;
	-- cleanup is the version of the tidying rules that ran over it
	-- (phrase.TIDY, 0: none ran); tokens is JSON, {spans: [[words, from ms,
	-- to ms]], doubts: [word]}, the owner's spans of speech and the words
	-- the recogniser was unsure of. The words stay 72 hours on the device
	-- (the service keeps its own copy, owner.db); the row and its timing
	-- stay. NULL: an earlier bundle, or a dictation with no words.
	[[CREATE TABLE dictation (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  route TEXT,
  warm_key INTEGER,
  first_words_ms INTEGER,
  ended_at INTEGER,
  outcome TEXT,
  problem TEXT,
  raw TEXT,
  raw_final INTEGER,
  composed TEXT,
  model TEXT,
  cleanup INTEGER,
  tokens TEXT
)]],
	-- Which dictations went into which message (turn.luau): one row for
	-- each dictation whose words were in the box when the message, or the
	-- new wording of an earlier one, was written, keyed by the two ids.
	-- ordinal: its place among that message's dictations, from 1. span_from,
	-- span_to: where its words sit, in bytes, in the dictated words of the
	-- message in the order heard (the message itself when it went as
	-- dictated); -1 when they could not be placed. A message sent with no
	-- change has its rows too: those are the controls. Kept 72 hours here.
	[[CREATE TABLE dictation_message (
  pk INTEGER PRIMARY KEY,
  dictation_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  ordinal INTEGER NOT NULL,
  span_from INTEGER NOT NULL,
  span_to INTEGER NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE (dictation_id, message_id)
)]],
	-- The owner's voice as heard in their dictations (owner.luau): the
	-- median pitch of the words judged theirs, or put back as theirs, and how
	-- many seconds were voiced. One row a dictation in one of a fixed number
	-- of slots (a dictation's id always picks the same one), so the newest
	-- win. Every device shares it (remembered.go). Numbers only: no sound.
	[[CREATE TABLE owner_pitch (
  pk INTEGER PRIMARY KEY,
  slot INTEGER NOT NULL UNIQUE,
  hz REAL NOT NULL,
  seconds REAL NOT NULL,
  at INTEGER NOT NULL
)]],
	-- The emoji on a message, keyed by the message's own id. An empty emoji
	-- is the owner taking it off. The service keeps the latest across
	-- devices in message_reaction (docs/sqlpipe-model.md).
	[[CREATE TABLE reaction (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  emoji TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	-- What the owner said that this pad took as a command, and what Jevons
	-- answered: shown in the conversation as the owner's message and a reply
	-- under it, on every device (acknowledge.luau, commandnotes.go). position:
	-- where they sit among the thread's messages, the newest one's and a
	-- fraction after it. The reply may be revised (updated) once the outcome
	-- is known. Nothing here goes to T3.
	[[CREATE TABLE command_note (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  said TEXT NOT NULL,
  reply TEXT NOT NULL,
  at INTEGER NOT NULL,
  position REAL NOT NULL,
  updated INTEGER NOT NULL
)]],
	-- Words the owner parked, to come back to (park.luau, parkeddrafts.go): a
	-- draft set aside to write something else, one fact keyed by its own id,
	-- the same on every device. about, about_name: the card selected when it
	-- was parked, by id and by its badge then ('' when none). gone: it was
	-- brought back or cleared, which is a later `updated` on the same row,
	-- so that a restore here and a restore there can never bring it back
	-- twice. The latest `updated` of a row stands. Nothing here goes to T3.
	[[CREATE TABLE parked_draft (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  about TEXT NOT NULL DEFAULT '',
  about_name TEXT NOT NULL DEFAULT '',
  parked_at INTEGER NOT NULL,
  gone INTEGER NOT NULL DEFAULT 0,
  updated INTEGER NOT NULL
)]],
	-- When the owner last used an emoji. The recent rail is a query over
	-- this, most recent first, not a list stored by position.
	[[CREATE TABLE emoji_use (
  pk INTEGER PRIMARY KEY,
  emoji TEXT NOT NULL UNIQUE,
  used_at INTEGER NOT NULL
)]],
	[[CREATE TABLE topic_pick (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  at INTEGER NOT NULL,
  how TEXT NOT NULL
)]],
	-- Conditions this pad can act on. The service owns their shared identity.
	[[CREATE TABLE pad_topic (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  summary TEXT NOT NULL,
  purpose TEXT NOT NULL
)]],
	-- The alerts this device has raised (alerted.luau): one row a
	-- notification id ("topic:<id>", "notice:<id>"), the revision it raised
	-- (a short hash of its words) and when. An alert buzzes once per id and
	-- revision, across restarts; the row goes when the alert no longer needs
	-- the owner, so the next time it does it alerts again.
	[[CREATE TABLE alert_raised (
  pk INTEGER PRIMARY KEY,
  alert_id TEXT NOT NULL UNIQUE,
  revision TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	-- An empty choice is a wake.
	[[CREATE TABLE snooze_wish (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL UNIQUE,
  choice TEXT NOT NULL,
  at INTEGER NOT NULL,
  ask_hash TEXT NOT NULL DEFAULT ''
)]],
	-- How each agent reply ended on this device (voice.luau), keyed by the
	-- reply's id within its specialist thread or its original id in the
	-- Overseer conversation: spoken, or skipped with why in words. A reply after
	-- the owner's latest message with no row is still owed. position is the
	-- reply's place in the conversation (rows below the transcript are
	-- pruned); said names the first paragraph that was spoken, so an
	-- amendment to it is owed again. (due_at, waited_ms and seen are no
	-- longer read. Columns are only ever appended.)
	[[CREATE TABLE reply_voice (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  state TEXT NOT NULL,
  why TEXT NOT NULL DEFAULT '',
  due_at INTEGER NOT NULL,
  at INTEGER NOT NULL,
  position INTEGER,
  waited_ms INTEGER NOT NULL DEFAULT 0,
  seen INTEGER NOT NULL DEFAULT 0,
  said TEXT NOT NULL DEFAULT ''
)]],
	-- This device's attention to each conversation (voice.luau), keyed by
	-- its thread: upto, before which no reply is this device's to decide (its
	-- first read of the thread); speaker, the manual latch. The facts stand
	-- while the conversation or app is away. (await_after, await_cancelled
	-- and hands_free_after are no longer read.)
	-- at is when it was written. (Columns are only ever appended.)
	[[CREATE TABLE voice_thread (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL UNIQUE,
  upto INTEGER NOT NULL,
  speaker INTEGER NOT NULL DEFAULT 0,
  await_after INTEGER,
  at INTEGER NOT NULL,
  await_cancelled INTEGER NOT NULL DEFAULT 0,
  hands_free_after INTEGER
)]],
	-- Whether this device listens all the time for "Hey Jevons" (ears.luau):
	-- one row, the owner's choice and when they made it. No row: it listens.
	[[CREATE TABLE ears (
  pk INTEGER PRIMARY KEY,
  listening INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- One drive's record of what "Hey Jevons" heard (wakedrive.luau; the owner
	-- agreed to it on 2026-12-25). wake_drive is that drive's one row, by its
	-- name; once it ended with words in it, no other is recorded (a time with
	-- none has why beginning "no words heard", and the next reopens the row):
	-- when it began and ended (0: under way),
	-- when it was last seen under way, why it ended and when its words went.
	[[CREATE TABLE wake_drive (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  began_at INTEGER NOT NULL,
  seen_at INTEGER NOT NULL,
  ended_at INTEGER NOT NULL DEFAULT 0,
  why TEXT NOT NULL DEFAULT '',
  forgotten_at INTEGER NOT NULL DEFAULT 0
)]],
	-- The stretches of speech in that drive, one row each, by when each began
	-- (ms): how long (ms) and how long the ears were then deaf waiting for the
	-- words (answer_ms), what the recogniser wrote (readings, looked at for a
	-- phrase, one a line; written, its last words as given; partials, its words
	-- on the way, each "ms words|words"), what became of them (match: matched,
	-- near, none, or '' when nothing was looked at; matched and said, which
	-- phrase and the words taken for it; trouble, why nothing was looked at;
	-- near and checked, whether the Mac's second hearing was asked and its
	-- answer), the microphone, and the level, its peak and the room's level
	-- before and after (root mean square of 16-bit samples). They hold the
	-- owner's words: gone seven days after they were said, or an hour after the
	-- drive was read on the Mac (wake_drive_read), whichever is first.
	[[CREATE TABLE wake_stretch (
  pk INTEGER PRIMARY KEY,
  drive TEXT NOT NULL,
  at INTEGER NOT NULL,
  ms INTEGER NOT NULL,
  answer_ms INTEGER NOT NULL,
  ended TEXT NOT NULL,
  busy INTEGER NOT NULL,
  readings TEXT NOT NULL,
  written TEXT NOT NULL,
  partials TEXT NOT NULL,
  match TEXT NOT NULL,
  matched TEXT NOT NULL,
  said TEXT NOT NULL,
  trouble TEXT NOT NULL,
  near TEXT NOT NULL,
  checked TEXT NOT NULL,
  mic TEXT NOT NULL,
  level INTEGER NOT NULL,
  peak INTEGER NOT NULL,
  room INTEGER NOT NULL,
  room_after INTEGER NOT NULL
)]],
	-- The sound's route in that drive, a row a change: what is 'car mic' (how
	-- the car's microphone was opened, or why it was refused) or 'audio' (where
	-- what Jevons says goes, the call link or not); detail is that in words.
	-- Kept and deleted with the stretches.
	[[CREATE TABLE wake_route (
  pk INTEGER PRIMARY KEY,
  drive TEXT NOT NULL,
  at INTEGER NOT NULL,
  what TEXT NOT NULL,
  detail TEXT NOT NULL
)]],
	-- An earlier bundle's car choices, by hardware address: moved to car_flag
	-- and deleted (car.luau), since no address belongs on sqlpipe.
	[[CREATE TABLE car_mark (
  pk INTEGER PRIMARY KEY,
  address TEXT NOT NULL UNIQUE,
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- Whether the owner counts a paired Bluetooth device as one of their
	-- cars (car.luau): one row a device they switched in Settings, with when.
	-- id is this device's keyed hash of its address, name what the device
	-- broadcasts. The service keeps the latest across devices.
	[[CREATE TABLE car_flag (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- Whether the owner has left car mode, or entered it by hand, on this device
	-- (car.luau): at most one row, the choice ("off" or "on"), when it was made
	-- and when it lapses (eight hours on). The device is the key: this is its
	-- own database, and the choice is about its own drive. with_car: a car was
	-- connected when the choice was made (1) or not (0). One made with a car
	-- ends sooner, when the car's Bluetooth connection ends, which deletes the
	-- row; one made without (car mode entered by hand) holds until the owner
	-- leaves it. A row past expires_at is no choice.
	-- The owner's latest tap on "try the low-charge card" (targets.luau,
	-- car/low): one row, which the service answers with a sample card.
	[[CREATE TABLE car_sample (
  pk INTEGER PRIMARY KEY,
  at INTEGER NOT NULL
)]],
	-- The owner's latest tap on "try the charge plan" (targets.luau,
	-- car/plan): one row, which the service answers with a preview card.
	[[CREATE TABLE car_plan_try (
  pk INTEGER PRIMARY KEY,
  at INTEGER NOT NULL
)]],
	[[CREATE TABLE car_override (
  pk INTEGER PRIMARY KEY,
  choice TEXT NOT NULL,
  with_car INTEGER NOT NULL,
  set_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
)]],
	-- The cars the owner's Mac named for this device (car.luau): each one's id,
	-- this device's keyed hash of its hardware address, never the address. All
	-- rows are one list: the Mac naming the cars again keeps those still named and deletes the rest.
	[[CREATE TABLE car_listed (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  at INTEGER NOT NULL
)]],
	-- Where the owner is, as this device sees it (presence.md): one row for
	-- each context it has a source of its own for. Today that is one: 'car'
	-- by 'car_bluetooth' (car.luau), present while one of the owner's cars is
	-- connected to this phone over Bluetooth, away once none is, unknown
	-- where Bluetooth cannot be read. since is when the state began (ms),
	-- confidence 0 to 1, signal what was seen. Written only when the state
	-- or the signal changes; the service copies it into its presence store
	-- under this device's name (presence_fact).
	[[CREATE TABLE presence_report (
  pk INTEGER PRIMARY KEY,
  context TEXT NOT NULL,
  source TEXT NOT NULL,
  state TEXT NOT NULL,
  since INTEGER NOT NULL,
  confidence REAL NOT NULL,
  signal TEXT NOT NULL DEFAULT '',
  expires INTEGER NOT NULL DEFAULT 0,
  UNIQUE (context, source)
)]],
	-- The owner's latest arrival in a car (car.luau writes it when the car
	-- was away ten minutes or more): one row, keyed by the `since` of the
	-- presence_report stay it was. cards is the ids, one a line, of the
	-- cards for the car it stands for, up_at when car mode first came up
	-- for it (ms, 0: not yet), and outcome what became of its chime
	-- (carchime.luau): '' not yet, 'chime', 'dropped', 'gave_up', 'none' (no
	-- card), 'off', 'muted'.
	[[CREATE TABLE car_arrival (
  pk INTEGER PRIMARY KEY,
  since INTEGER NOT NULL UNIQUE,
  cards TEXT NOT NULL DEFAULT '',
  up_at INTEGER NOT NULL DEFAULT 0,
  outcome TEXT NOT NULL DEFAULT ''
)]],
	-- The owner's one tap that doubles a voice provider's limit for a month
	-- (voicebudget.luau). The service keeps the raise in its own record and
	-- shows it on every pad (voice_budget); this row is only the tap, and is
	-- taken only if the service first saw it once the limit was reached
	-- (voicebudget.go, raiseBudget).
	[[CREATE TABLE voice_budget_raise (
  pk INTEGER PRIMARY KEY,
  provider TEXT NOT NULL,
  month TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE (provider, month)
)]],
	-- What this device shows, in words, for agents on the Mac to read
	-- (onscreen.luau; jevons pad view): "screen" is the sheet in front and
	-- what it holds, "settings" every Settings page as it would show now.
	-- Replaced in place, and written only once a change has held a moment.
	[[CREATE TABLE screen_shown (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  body TEXT NOT NULL,
  bundle TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
)]],
	-- Camera watch (watch.luau, docs/design/camera-watch.md): the watch as it
	-- stands and the latest picture it kept, together so a stop withdraws
	-- the whole picture and each new picture carries its own change count.
	[[CREATE TABLE camera_watch (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  session TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'off',
  thread TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  ended_at INTEGER NOT NULL DEFAULT 0,
  ended_by TEXT NOT NULL DEFAULT '',
  zoom REAL NOT NULL DEFAULT 1,
  changes INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL,
  frame TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL DEFAULT 0,
  score REAL NOT NULL DEFAULT 0,
  captured_at INTEGER NOT NULL DEFAULT 0,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  bytes INTEGER NOT NULL DEFAULT 0,
  mime TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  text_read INTEGER NOT NULL DEFAULT 0,
  image TEXT NOT NULL DEFAULT ''
)]],
	-- Older bundles wrote pictures here. The watch clears any row left by
	-- those bundles before starting a new session.
	[[CREATE TABLE camera_frame (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  frame TEXT NOT NULL,
  session TEXT NOT NULL,
  seq INTEGER NOT NULL,
  change INTEGER NOT NULL DEFAULT 0,
  score REAL NOT NULL DEFAULT 0,
  captured_at INTEGER NOT NULL,
  zoom REAL NOT NULL DEFAULT 1,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  bytes INTEGER NOT NULL DEFAULT 0,
  mime TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  text_read INTEGER NOT NULL DEFAULT 0,
  image TEXT NOT NULL DEFAULT ''
)]],
	-- Where the owner is in the app (viewstate.luau), by fact: Settings and
	-- its page, a sheet over it, the topic card put away, the cursor, the
	-- message at the top of the transcript. Put back after an update, a
	-- restart or a new bundle.
	[[CREATE TABLE view_state (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  value TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	[[CREATE TABLE device_view (
  pk INTEGER PRIMARY KEY,
  seen_position INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  foreground INTEGER NOT NULL DEFAULT 0
)]],
	-- What is true of an inverter's module: who it is, which network it was
	-- last told to join and when, and where and when it was last seen there.
	[[CREATE TABLE inverter_module (
  pk INTEGER PRIMARY KEY,
  mac TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  home_ssid TEXT NOT NULL DEFAULT '',
  sent_at INTEGER NOT NULL DEFAULT 0,
  seen_at INTEGER NOT NULL DEFAULT 0,
  address TEXT NOT NULL DEFAULT ''
)]],
	-- What a device is doing about one: the step it is on, or how it ended.
	[[CREATE TABLE inverter_setup (
  pk INTEGER PRIMARY KEY,
  pad_id TEXT NOT NULL UNIQUE,
  mac TEXT NOT NULL DEFAULT '',
  step TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL DEFAULT 0
)]],
	-- The check on how the wake phrase sounds in this person's voice
	-- (teach.luau), one row a phrase: the fitted weights (base64 of float32s)
	-- with their offset, line and shape, when they were fitted, whether the
	-- person has it in use, the last counts as JSON, and the wakes the check
	-- has turned away since it was switched on (rejected, and when last).
	-- collecting, kept and kept_ms are no longer written. Numbers only: no
	-- sound is here.
	[[CREATE TABLE voice_check (
  pk INTEGER PRIMARY KEY,
  phrase TEXT NOT NULL UNIQUE,
  weights TEXT NOT NULL DEFAULT '',
  bias REAL NOT NULL DEFAULT 0,
  threshold REAL NOT NULL DEFAULT 0,
  span INTEGER NOT NULL DEFAULT 0,
  dim INTEGER NOT NULL DEFAULT 0,
  fitted_at INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 0,
  collecting INTEGER NOT NULL DEFAULT 0,
  tested TEXT NOT NULL DEFAULT '',
  rejected INTEGER NOT NULL DEFAULT 0,
  rejected_at INTEGER NOT NULL DEFAULT 0,
  kept INTEGER NOT NULL DEFAULT 0,
  kept_ms INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL DEFAULT 0
)]],
	-- What a recording the person made for that check came to, one row a
	-- take: the speech model's rows for it (base64 of float32s) and where its
	-- voice ends, its length, and whether today's rule woke on it (1, 0, or
	-- -1 where it was not asked). The sound itself is kept nowhere.
	[[CREATE TABLE voice_take (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  numbers TEXT NOT NULL,
  voice_end INTEGER NOT NULL DEFAULT 0,
  seconds REAL NOT NULL DEFAULT 0,
  heard INTEGER NOT NULL DEFAULT -1,
  at INTEGER NOT NULL DEFAULT 0
)]],
	-- Whether the owner muted this device's voice by a hold on the speaker
	-- (voice.luau): one row. No row: not muted.
	[[CREATE TABLE output_mute (
  pk INTEGER PRIMARY KEY,
  muted INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- The owner's Check status on a message of theirs that has not settled,
	-- the latest tap of each (chat.luau). The service answers in
	-- message_checked, naming the tap.
	[[CREATE TABLE message_check (
  pk INTEGER PRIMARY KEY,
  owner_message TEXT NOT NULL UNIQUE,
  asked_at INTEGER NOT NULL
)]],
	-- A live location share the owner started on this device
	-- (docs/design/live-location.md): who it is for, from when and until
	-- when, keyed by the share's public id on the host. The link and its
	-- secret are never a row: the host holds them for as long as the
	-- process lives. A restart ends publishing; the next Luau start writes
	-- location_stop if this host is no longer sharing. The position is never
	-- a row either: it goes sealed from this device to the host.
	[[CREATE TABLE location_share (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  recipient TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  until INTEGER NOT NULL,
  link TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
)]],
	-- The request this device has already acted on, even across a VM
	-- reload. Failure is a code, never a host exception or a link.
	-- seen is 1 once the owner put away the line saying it failed.
	[[CREATE TABLE location_attempt (
  pk INTEGER PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  failure TEXT NOT NULL DEFAULT '',
  seen INTEGER NOT NULL DEFAULT 0
)]],
	-- This device's account of one request to open a web page (openlink.luau,
	-- docs/design/open-links.md), one row a request, keyed by the service's id.
	-- A row with outcome 'claimed' is the claim made before the host is
	-- touched, so a repeated sync, a reload or a restart can never open the
	-- page twice; it then becomes 'opened', or 'refused' with the reason in
	-- words. The service copies the end onto its own row (open_request).
	-- No address is here: the request holds it, and only until it lapses.
	[[CREATE TABLE open_outcome (
  pk INTEGER PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  outcome TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
)]],
	-- The menu a held web address opens (linkmenu.luau): the one that is up,
	-- as a JSON list of the addresses it is for. No row, no menu.
	[[CREATE TABLE link_menu (
  pk INTEGER PRIMARY KEY,
  urls TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	-- The owner chose Open on Mac for a web address: one row a tap, keyed by
	-- this device's own id. Answered once in the service's browse_open; the
	-- newest few are kept. seen is 1 once this device has said how it went.
	[[CREATE TABLE browse_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  url TEXT NOT NULL,
  at INTEGER NOT NULL,
  seen INTEGER NOT NULL DEFAULT 0
)]],
	-- A viewer process publishes its public key. Only it can open the
	-- phone's wrapped capability for a running share.
	[[CREATE TABLE location_reader (
  pk INTEGER PRIMARY KEY,
  public_key TEXT NOT NULL
)]],
	[[CREATE TABLE location_grant (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL,
  reader TEXT NOT NULL,
  envelope TEXT NOT NULL,
  UNIQUE (share_id, reader)
)]],
	[[CREATE TABLE location_interruption (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  cause TEXT NOT NULL
)]],
	-- The owner chose Note to Self for this share. Only the Mac that
	-- minted it can open the host's envelope. No address or message body.
	[[CREATE TABLE location_signal (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  sealed_secret TEXT NOT NULL
)]],
	-- The owner stopped a share early, on this device, whichever device
	-- started it. The service shows every device (location_sharing).
	[[CREATE TABLE location_stop (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  at INTEGER NOT NULL
)]],
	-- "Tell my wife when I'm 5 minutes from home" (nearhome.luau,
	-- docs/design/near-home.md). The owner said it at this phone: one row a
	-- watch, by an id made here, and until when it runs. No position.
	[[CREATE TABLE near_home_watch (
  pk INTEGER PRIMARY KEY,
  arm_id TEXT NOT NULL UNIQUE,
  armed_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
)]],
	-- How a watch ended, written once: near (this phone judged the owner
	-- about 5 minutes from home, which is what has her told), cancelled (on
	-- any device), arrived, home, expired, interrupted or blocked.
	[[CREATE TABLE near_home_end (
  pk INTEGER PRIMARY KEY,
  arm_id TEXT NOT NULL UNIQUE,
  at INTEGER NOT NULL,
  reason TEXT NOT NULL
)]],
	-- Who a spoken name is, asked once and remembered on every device
	-- through the service's replica of these facts. channel is how the
	-- owner reaches them; Signal until they say otherwise.
	[[CREATE TABLE location_person (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  spoken TEXT NOT NULL,
  channel TEXT NOT NULL DEFAULT 'signal',
  at INTEGER NOT NULL
)]],
	-- How each of an agent's applets stands on this device (applets.luau,
	-- docs/design/applets.md), one row an applet, by its name: the source
	-- it runs (hash), whether it is running and its sheet up, the applet's
	-- own report for the agent (status, JSON) and why it stopped (problem).
	-- closed is the agent's shown_at the owner closed here, and stopped the
	-- agent's started_at the owner stopped here (-1: neither). The service
	-- reads these for `jevons applet list`.
	[[CREATE TABLE applet_status (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  hash TEXT NOT NULL,
  running INTEGER NOT NULL,
  shown INTEGER NOT NULL,
  closed INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT '{}',
  problem TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  stopped INTEGER NOT NULL DEFAULT -1
)]],
	-- A setting the owner made on this device, by its name; value is JSON.
	[[CREATE TABLE setting (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  value TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	[[CREATE TABLE setting_removal (
  pk INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  key TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE(source, key)
)]],
	-- The settings this bundle has (settings.luau), one row a setting by the
	-- name its `setting` row has: whose it is (scope "device": this device's
	-- alone; "global": the owner's, the same on every device), where Settings
	-- shows it (section and title, '' where it is not shown) and the value
	-- that stands while it has no row (fallback, JSON). With `setting` it is
	-- everything Settings holds, so the service can say what a device's
	-- settings are while the screen is shut.
	[[CREATE TABLE setting_known (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  scope TEXT NOT NULL,
  section TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  fallback TEXT NOT NULL DEFAULT 'null',
  at INTEGER NOT NULL
)]],
	-- The owner tapped Open on Mac under block n of a topic's detail (part
	-- '') or of one of its questions' (part: the question's id), shown with
	-- the digest hash (terminal.luau). It names the block and never holds its
	-- words: the service types the topic file's own. run is 1 when the button
	-- the owner tapped said it runs the command, 0 when it said "not run";
	-- the service runs it only on a 1 (a bundle that predates the column
	-- only ever types). Answered once in the service's terminal_open; the
	-- newest few are kept. challenge and signature are the owner's
	-- fingerprint on this tap (stepup.luau): the step-up text this device
	-- made for it, naming the block's digest and this request's id, and the
	-- host's signature over it. The service runs the command only when the
	-- signature verifies; with neither it only types.
	[[CREATE TABLE terminal_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  n INTEGER NOT NULL,
  hash TEXT NOT NULL,
  at INTEGER NOT NULL,
  run INTEGER NOT NULL DEFAULT 0,
  challenge TEXT NOT NULL DEFAULT '',
  signature TEXT NOT NULL DEFAULT ''
)]],
	-- The owner's decision on this device about the step-up the service
	-- names id (its step_up row): approve, with the host's signature over
	-- that row's challenge, or refuse. The service takes an approval only
	-- when the signature verifies with this device's enrolled key, and says
	-- why not in step_up_result. The newest few are kept. For id key-<warning>
	-- the decision is seen, the Dismiss of a warning that who approves
	-- changed: challenge is the step-up text this device made for it and
	-- signature the host's over that, without which nothing is dismissed.
	[[CREATE TABLE step_up_answer (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  decision TEXT NOT NULL,
  signature TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  challenge TEXT NOT NULL DEFAULT ''
)]],
	-- The owner's decision on this device about an outbound message or a
	-- person to verify (outbound.luau), by the id of its outbound_message or
	-- outbound_contact row: send or verify, with the step-up text this
	-- device made for it (challenge) and the host's signature over that,
	-- without which nothing is sent or trusted; dont, reject; edit (text is
	-- the owner's words for the message) or changes (text is what the owner
	-- asks the proposer to change). rev is the revision of the message the
	-- owner was looking at. The newest few are kept.
	[[CREATE TABLE outbound_answer (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL DEFAULT 0,
  decision TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  challenge TEXT NOT NULL DEFAULT '',
  signature TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
)]],
	-- The owner asked to end another paired device's pairing (devices.luau):
	-- the device's pairing id as the service listed it (paired_device), never
	-- a token. Answered once in the service's revoke_answer; the newest few
	-- are kept.
	[[CREATE TABLE revoke_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	-- The owner asked to play a game the service listed (play.luau): the
	-- game's catalogue name, never a device. Answered once in the service's
	-- play_launch; the newest few are kept.
	[[CREATE TABLE play_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  game TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	-- The owner's games installed on this device (games.luau): one row a
	-- package in its catalogue that the system says is here, with its version
	-- and who installed it. Rewritten from the system, never kept elsewhere.
	[[CREATE TABLE installed_game (
  pk INTEGER PRIMARY KEY,
  package TEXT NOT NULL UNIQUE,
  version TEXT NOT NULL,
  version_code INTEGER NOT NULL,
  installer TEXT NOT NULL,
  updated INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- This device wants an agent reply read aloud in its own voice
	-- (voice.luau): the reply's id and thread, and when it asked. The
	-- service answers each in its chat table speech_outcome, keyed by the
	-- same message, with the words to speak or why not. A row for the same
	-- reply asked again replaces at. Rows older than a day are pruned.
	[[CREATE TABLE speech_wish (
  pk INTEGER PRIMARY KEY,
  message TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
}

-- "new" until the tables are declared, "asking" while a host that can do it
-- off its main thread is declaring them, "ready", or "none" on a host with no
-- device database.
local standing = "new"
local problem: string? = nil
local waiting: { () -> () } = {}

local function settled()
	standing, problem = "ready", nil
	local fns = waiting
	waiting = {}
	for _, fn in fns do
		fn()
	end
end

local function failed(err: any)
	standing = "new"
	local why = tostring(err)
	if why ~= problem and host.event then
		host.event("client.error", "could not declare the device's tables: " .. why, {})
	end
	problem = why
end

local function declare()
	if standing ~= "new" then return end
	local h: any = host
	if not (h.device_schema and h.device_exec and h.device_query) then
		standing = "none"
		return
	end
	if S.can ~= nil and S.can("device_schema_async") then
		-- Opening the database over new tables is the host's slowest call. It
		-- is never waited for inside a handler.
		standing = "asking"
		local ok, err = pcall(h.device_schema, TABLES, function(done: any, why: any)
			if done == true then
				settled()
			else
				failed(why)
			end
			host.invalidate()
		end)
		if not ok then
			failed(err)
		end
		return
	end
	local ok, err = pcall(h.device_schema, TABLES)
	if ok then
		settled()
	else
		failed(err)
	end
end
if host.after then
	host.after(0, declare)
end

-- Whether this device's facts can be read and written now.
function M.ready(): boolean
	if standing == "new" then
		declare()
	end
	return standing == "ready"
end

-- A host with no device store can only keep facts in memory. A store that
-- failed to open may still hold facts and must be read once it opens.
function M.unsupported(): boolean
	return standing == "none"
end

-- Runs fn now if the facts are ready, else once they are.
function M.when_ready(fn: () -> ())
	if M.ready() then
		fn()
	elseif standing ~= "none" then
		table.insert(waiting, fn)
	end
end

-- Runs fn now if the facts are ready, else once they are, without asking
-- for them: the tables are declared in a call of their own at load, and
-- whatever only wants to follow them (a watch) waits for that.
function M.once_ready(fn: () -> ())
	if standing == "ready" then
		fn()
	elseif standing ~= "none" then
		table.insert(waiting, fn)
	end
end

-- Why the facts are not ready: words for the owner, or nil while they are or
-- are on their way.
function M.problem(): string?
	if standing == "none" then
		return "This app cannot keep messages. Update it."
	end
	return if standing ~= "ready" and problem ~= nil then "This device could not open its storage." else nil
end

-- Tells the watches of an older host that a statement was written (Watches, below).
local wrote: (sql: string) -> ()

-- A write to this device's facts: ok, and the changed row count or the error.
function M.exec(sql: string, args: { any }): (boolean, any)
	if not M.ready() then
		return false, "no device database"
	end
	local h: any = host
	local ok, n = pcall(h.device_exec, sql, args)
	if ok then wrote(sql) end
	return ok, n
end

-- Rows of this device's facts, or nil when there are none to read.
function M.query(sql: string, args: { any }): { any }?
	if not M.ready() then
		return nil
	end
	local h: any = host
	local ok, rows = pcall(h.device_query, sql, args)
	if ok and type(rows) == "table" then
		return rows
	end
	return nil
end

-- MARK: Watches
-- A watch is a subscription to a question asked of this device's facts
-- (docs/design/local-config.md): fn is given the rows soon after, and again
-- whenever they change, whoever changed them (this bundle, the host, a
-- choice of another device put back). It is how a part of the app that
-- shows or acts on a fact learns of a change to it: nobody who writes a row
-- tells anybody, and a screen watches for as long as it is up (M.unwatch
-- when it goes). A host with host.device_watch keeps the subscription in
-- sqlpipe (a query watch on the device database). On an older host the
-- question is asked again after each write here that names one of its
-- tables, and fn is called when the answer differs.
local known_tables: { string } = {}
for _, ddl in TABLES do
	local name = string.match(ddl, "^%s*CREATE TABLE ([%w_]+)")
	if name then table.insert(known_tables, name) end
end

type Watch = { sql: string, fn: (rows: { any }) -> (), id: any, last: string?, tables: { string }?, live: boolean }
local watches: { [number]: Watch } = {}
local watch_n = 0
local sweep_due: { [string]: boolean }? = nil
local sweeping = false
local watch_said: { [string]: boolean } = {}

local function names_in(sql: string): { string }
	local found = {}
	for _, name in known_tables do
		if string.find(sql, "%f[%w_]" .. name .. "%f[^%w_]") then
			table.insert(found, name)
		end
	end
	return found
end

-- A row set as one string, to tell two answers apart.
local function signature(rows: { any }): string
	local parts = {}
	for _, r in rows do
		local names = {}
		for k in r do table.insert(names, tostring(k)) end
		table.sort(names)
		for _, k in names do
			local v = r[k]
			table.insert(parts, k .. "=" .. type(v) .. ":" .. tostring(v))
		end
		table.insert(parts, ";")
	end
	return table.concat(parts, "\31")
end

-- Some hosts (and tests) have no log: saying is then a no-op, never a failure of the watch.
local function say(kind: string, text: string, detail: any)
	local h: any = host
	if h.event then h.event(kind, text, detail) end
end

local function deliver(w: Watch, rows: any)
	if not w.live or type(rows) ~= "table" then return end
	local ok, err = pcall(w.fn, rows)
	if not ok and not watch_said[w.sql] then
		watch_said[w.sql] = true
		say("client.error", "a watch on this device's facts failed: " .. tostring(err), { sql = w.sql })
	end
end

-- The older host's turn: asks again the questions a write may have changed.
local function sweep()
	local due = sweep_due
	sweep_due = nil
	if due == nil or next(due) == nil then return end
	for _, w in watches do
		if not w.live or w.tables == nil then continue end
		local touched = false
		for _, name in w.tables do
			touched = touched or due[name] == true or due["*"] == true
		end
		if not touched then continue end
		local rows = M.query(w.sql, {})
		if rows == nil then continue end
		local now = signature(rows)
		if now ~= w.last then
			w.last = now
			deliver(w, rows)
		end
	end
end

function wrote(sql: string)
	local any = false
	for _, w in watches do
		any = any or (w.live and w.tables ~= nil)
	end
	if not any then return end
	local due = sweep_due or {}
	sweep_due = due
	for _, name in names_in(sql) do
		due[name] = true
	end
	-- Now, inside the write: the watchers have heard before the writer goes
	-- on, as on a host that keeps the watch. A watcher that writes is swept
	-- for after this pass, not inside it.
	if sweeping then return end
	sweeping = true
	for _ = 1, 8 do
		if sweep_due == nil then break end
		sweep()
	end
	sweeping = false
end

-- The watch kept here: the question is asked now, and again after each
-- write that names one of its tables (sweep).
local function start_here(w: Watch)
	w.id = nil
	w.tables = names_in(w.sql)
	local rows = M.query(w.sql, {})
	if rows ~= nil then
		w.last = signature(rows)
		deliver(w, rows)
	end
end

-- Said once a bundle, for whoever reads the pad's log: which of the two keeps the watches here.
local kept_said = false
local function say_kept(by_host: boolean)
	if kept_said then return end
	kept_said = true
	say("client.settings", if by_host then "watches on this device's facts are kept by the host (sqlpipe)"
		else "watches on this device's facts are kept by the bundle: this app has no host.device_watch", {})
end

local function start(w: Watch)
	if not w.live then return end
	local h: any = host
	local by_host = h.device_watch ~= nil and h.device_unwatch ~= nil and S.can ~= nil and S.can("device_watch") == true
	say_kept(by_host)
	if by_host then
		local ok, id = pcall(h.device_watch, w.sql, function(rows: any, why: any)
			if rows == nil then
				-- The host could not keep it (it has ended it): said once, and kept here instead.
				say("client.error", "this device could not watch its facts: " .. tostring(why), { sql = w.sql })
				if w.live then start_here(w) end
				return
			end
			deliver(w, rows)
			host.invalidate()
		end)
		if ok and id ~= nil then
			w.id = id
			return
		end
		say("client.error", "this device could not watch its facts: " .. tostring(id), { sql = w.sql })
	end
	start_here(w)
end

-- Watches the rows sql gives (a SELECT with no arguments, over this
-- device's own tables). Returns the watch, for M.unwatch.
function M.watch(sql: string, fn: (rows: { any }) -> ()): number
	watch_n += 1
	local w: Watch = { sql = sql, fn = fn, id = nil, last = nil, tables = nil, live = true }
	watches[watch_n] = w
	M.once_ready(function()
		start(w)
	end)
	return watch_n
end

-- Ends a watch: fn is not called again.
function M.unwatch(n: number?)
	local w = if n then watches[n] else nil
	if not w then return end
	w.live = false
	watches[n :: number] = nil
	if w.id ~= nil then
		local h: any = host
		pcall(h.device_unwatch, w.id)
	end
end

-- How many watches stand.
function M.watching(): number
	local n = 0
	for _ in watches do n += 1 end
	return n
end

-- MARK: What this device had before it was wiped

local on_restored: { () -> () } = {}

-- Runs fn whenever rows of this device's own tables were put back: what was
-- read of them before is out of date.
function M.on_restored(fn: () -> ())
	table.insert(on_restored, fn)
end

-- Only explicit removals survive a wipe. Absence from a new replica
-- says nothing about another pad's choices.
local keys: { [string]: string } = {
	setting = "name", ears = "pk", output_mute = "pk", voice_check = "phrase",
	location_person = "name", inverter_module = "mac", owner_pitch = "slot", expert_voice = "thread_id",
}

function M.remove(source: string, key: string): boolean
	local column = keys[source]
	if not column then return false end
	local at = clock.choice_ms()
	local ok = M.exec([[INSERT INTO setting_removal (source, key, at) VALUES (?, ?, ?)
	ON CONFLICT(source, key) DO UPDATE SET at = excluded.at]], { source, key, at })
	if not ok then return false end
	return M.exec("DELETE FROM " .. source .. " WHERE " .. column .. " = ?", { key })
end

-- MARK: Strays
-- A row of this device's own whose time is a stray (clock.luau, "Whose time it
-- is": further ahead than this device's clock or the service can vouch for,
-- because the clock ran fast when the row was written) holds a standing choice
-- of the owner's that the service never took. Left, it would stand on this
-- device over every later choice until its time came, and the service would
-- take it then, over what every device chose in between. Its true time is not
-- known, only that it is past, so the choice is kept and dated now: the
-- strays of the columns given are stamped again in the order they were
-- written, each later than everything this device has heard. (The trade: a
-- choice of the same fact made on another device while this clock was wrong
-- loses to it. docs/sqlpipe-model.md, "Device clocks".) The caller has heard
-- the service's rows of the same facts first. It looks once, and again when
-- the clock has been put back (clock.turned_back). what is the caller's word
-- for them. Returns how many it dated.
--
-- A query that fails is not a pass: it says so once (host.event, per what,
-- until one succeeds) and is tried again after SETTLE_RETRY_S, not on every
-- change of the chat, which would fail the same way each time and say
-- nothing.
local SETTLE_RETRY_S = 30
local settled: { [string]: number } = {}
local settle_failed: { [string]: number } = {}
local settle_said: { [string]: boolean } = {}
local function settle_failure(what: string, step: string): number
	settle_failed[what] = clock.uptime() + SETTLE_RETRY_S
	if not settle_said[what] then
		settle_said[what] = true
		host.event("client.error", "could not date the " .. what .. " choices that are ahead of this device's clock: " .. step .. " failed; trying again in " .. SETTLE_RETRY_S .. " s", {})
	end
	return 0
end
function M.settle(what: string, columns: { { string } }): number
	if settled[what] == clock.turned_back() or not M.ready() then return 0 end
	local retry = settle_failed[what]
	if retry ~= nil and clock.uptime() < retry then return 0 end
	local limit = clock.vouched()
	local strays: { any } = {}
	for _, c in columns do
		local rows = M.query("SELECT rowid AS id, " .. c[2] .. " AS at FROM " .. c[1] .. " WHERE " .. c[2] .. " > ?", { limit })
		if rows == nil then return settle_failure(what, "reading " .. c[1]) end
		for _, r in rows do
			table.insert(strays, { source = c[1], column = c[2], id = r.id, at = r.at })
		end
	end
	table.sort(strays, function(x: any, y: any): boolean
		return x.at < y.at
	end)
	for _, r in strays do
		if not M.exec("UPDATE " .. r.source .. " SET " .. r.column .. " = ? WHERE rowid = ?", { clock.choice_ms(), r.id }) then return settle_failure(what, "writing " .. r.source) end
	end
	settled[what] = clock.turned_back()
	settle_failed[what], settle_said[what] = nil, nil
	if #strays > 0 then
		host.event("client.clock", "dated " .. #strays .. " " .. what .. " choices again: they were dated ahead of this device's clock", {})
	end
	return #strays
end

-- The tables the service remembers for this device, and its removals.
local REMEMBERED_TIMES = {
	{ "setting", "at" }, { "ears", "at" }, { "output_mute", "at" }, { "voice_check", "at" },
	{ "location_person", "at" }, { "owner_pitch", "at" }, { "expert_voice", "at" }, { "setting_removal", "at" },
	{ "inverter_module", "sent_at" }, { "inverter_module", "seen_at" },
}
function M.settle_remembered()
	if M.settle("remembered", REMEMBERED_TIMES) > 0 then
		for _, fn in on_restored do
			fn()
		end
	end
end

-- Every change to a chat replica can include a newer choice. Compare
-- the time of this row only, including local removals still converging.
-- The service's times are heard first, and this device's strays dated again
-- (M.settle), so every time compared here is one that can be compared.
function M.restore()
	local h: any = host
	if not h.chat_query or not h.chat_info or not M.ready() then return end
	local info = h.chat_info()
	if type(info) ~= "table" or info.state ~= "live" then return end
	local ok, rows = pcall(h.chat_query, "SELECT source, key, value FROM remembered", {})
	if not ok or type(rows) ~= "table" then return end
	local held: { any } = {}
	local top = 0
	for _, r in rows do
		local key = keys[r.source]
		local row = if key then json.decode(r.value) else nil
		if type(row) ~= "table" then continue end
		local at = tonumber(row.at) or math.max(tonumber(row.sent_at) or 0,tonumber(row.seen_at) or 0)
		if at > top then top = at end
		table.insert(held, { r = r, key = key, row = row, at = at })
	end
	clock.replicated("remembered", top)
	M.settle_remembered()
	local n = 0
	for _, have in held do
		local r, key, row, at = have.r, have.key, have.row, have.at
		local age = if r.source == "inverter_module" then "max(sent_at,seen_at)" else "at"
		local sql, args
		if row.removed then
			sql = "DELETE FROM " .. r.source .. " WHERE " .. key .. " = ? AND " .. age .. " <= ?"
			args = {r.key, at}
		else
			local names, marks, updates = {}, {}, {}
			args = {}
			for name, value in row do
				if string.match(name, "^[%l_]+$") then
					table.insert(names, name)
					table.insert(marks, "?")
					table.insert(args, value)
					table.insert(updates, name .. " = excluded." .. name)
				end
			end
			if #names == 0 or row[key] == nil then continue end
			sql = "INSERT INTO " .. r.source .. " (" .. table.concat(names, ", ") .. ") SELECT "
				.. table.concat(marks, ", ") .. " WHERE NOT EXISTS (SELECT 1 FROM setting_removal WHERE source=? AND key=? AND at>=?)"
				.. " ON CONFLICT DO UPDATE SET " .. table.concat(updates, ", ") .. " WHERE " .. age .. " < ?"
			table.insert(args,r.source)
			table.insert(args,r.key)
			table.insert(args,at)
			table.insert(args,at)
		end
		local wrote, count = M.exec(sql,args)
		if wrote then
			n += tonumber(count) or 0
		else
			host.event("client.error","could not apply a remembered " .. r.source,{})
		end
	end
	if n > 0 then
		host.event("client.settings", "put back " .. n .. " remembered choices", {})
		for _, fn in on_restored do
			fn()
		end
		host.invalidate()
	end
end

-- MARK: Settings

-- What the `setting` rows say, by name: a memo of the watch's last answer
-- (below), dropped at each write here so the next read asks the rows, and
-- never the source of a value.
local settings: { [string]: any }? = nil
M.on_restored(function()
	settings = nil
end)

local setting_heard: { () -> () } = {}
local unkept: { [string]: boolean } = {}

-- Runs fn whenever the `setting` rows have changed, whoever wrote them: for
-- a part that keeps something made from a setting (a layout, a route) and
-- must make it again.
function M.on_settings(fn: () -> ())
	table.insert(setting_heard, fn)
end

local function decoded(rows: { any }): { [string]: any }
	local now: { [string]: any } = {}
	for _, r in rows do
		now[r.name] = json.decode(r.value)
	end
	return now
end

-- Every reader of a setting reads these rows, for as long as the bundle
-- runs: the watch gives them again at each change.
local function watch_settings()
	M.watch("SELECT name, value FROM setting", function(rows: { any })
		settings = decoded(rows)
		for _, fn in setting_heard do
			fn()
		end
		host.invalidate()
	end)
end
watch_settings()

-- A setting is on or off, a number or a name.
local function encoded(value: any): string
	if type(value) == "string" then
		return '"' .. string.gsub(value, '[%c"\\]', function(c: string): string
			return string.format("\\u%04x", string.byte(c))
		end) .. '"'
	end
	return tostring(value)
end

-- Writes the owner's choice. False when it could not be kept: it lasts
-- until the app restarts.
-- at is when the choice was made, now unless given (clock.choice_ms: later than
-- every time this device has heard): a choice the service holds is written
-- with its own time (voice.luau's apply_settings).
function M.set_setting(name: string, value: any, at: number?): (boolean, any)
	if settings then
		settings[name] = value
	else
		settings = { [name] = value }
	end
	local ok, err = M.exec([[INSERT INTO setting (name, value, at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, at = excluded.at]], { name, encoded(value), at or clock.choice_ms() })
	settings = if ok then nil else settings
	unkept[name] = if ok then nil else true
	return ok, err
end

-- Whether a choice of the owner's is held only in memory, because its row
-- could not be written: it stands until the app restarts, and Settings says so.
function M.unkept(): boolean
	return next(unkept) ~= nil
end

-- When the setting's row was written (ms), or nil for none.
function M.setting_at(name: string): number?
	local rows = M.query("SELECT at FROM setting WHERE name = ?", { name })
	local row = if rows then rows[1] else nil
	return if row then tonumber(row.at) else nil
end

-- The owner's choice, or nil for none. pref is where an earlier bundle kept
-- it, taken up once.
function M.setting(name: string, pref: string): any
	if settings == nil then
		local rows = M.query("SELECT name, value FROM setting", {})
		if rows == nil then
			return host.pref(pref)
		end
		settings = decoded(rows)
	end
	local value = (settings :: any)[name]
	if value == nil then
		value = host.pref(pref)
		if value ~= nil then
			M.set_setting(name, value)
		end
	end
	return value
end

-- A flag this device has earned once (the owner was asked, told or shown
-- something): a `setting` row, true. prefs are where earlier bundles kept it
-- on the device: any of them still set is taken up into the row, and every
-- one is then deleted, so nothing outside the database holds it. Before the
-- tables can be read the old preference still answers, and is left alone.
function M.flag(name: string, prefs: { string }): boolean
	local held = false
	for _, pref in prefs do
		held = held or host.pref(pref) == true
	end
	local rows = M.query("SELECT value FROM setting WHERE name = ?", { name })
	if rows == nil then
		return held
	end
	local row: any = rows[1]
	local have = row ~= nil and json.decode(row.value) == true
	if not have and held then
		have = M.set_setting(name, true)
	end
	if have then
		for _, pref in prefs do
			if host.pref(pref) ~= nil then
				host.set_pref(pref, nil)
			end
		end
	end
	return have or held
end

-- The time something happened on this device: the wall clock in milliseconds
-- (clock.luau). A choice that the later of two stands for is stamped M.choice_ms.
function M.now_ms(): number
	return clock.wall_ms()
end

-- The time of a choice the owner makes here, now: later than every time this
-- device has heard from the service or kept of its own (clock.choice_ms), so it
-- stands as the latest on a slow clock as on a right one.
function M.choice_ms(): number
	return clock.choice_ms()
end

return M
