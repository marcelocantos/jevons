-- The service's own database, owner.db (docs/sqlpipe-model.md, "What a
-- device says is ephemeral"): what the owner said or chose on a device and
-- must outlive that device's data, written here before anything is done
-- with it. One database for the service, not one a pairing.

-- Keep each identity and its outcome. The pad only needs the previous
-- day of landed messages, but a refusal remains a choice until replaced.
CREATE TABLE owner_words (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  device_name TEXT NOT NULL,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  spoken INTEGER NOT NULL,
  speaker INTEGER,
  written_at INTEGER NOT NULL,
  pictures TEXT NOT NULL,
  about TEXT NOT NULL,
  about_name TEXT NOT NULL,
  topic_id TEXT NOT NULL,
  ask_hash TEXT NOT NULL,
  option TEXT NOT NULL,
  resends TEXT NOT NULL,
  revises TEXT NOT NULL,
  was TEXT NOT NULL,
  replaced INTEGER NOT NULL DEFAULT 0,
  t3_message_id TEXT NOT NULL DEFAULT '',
  landed_at INTEGER NOT NULL DEFAULT 0,
  refused TEXT NOT NULL DEFAULT '',
  trying_since INTEGER NOT NULL DEFAULT 0,
  accepted_at INTEGER NOT NULL DEFAULT 0,
  attempted_at INTEGER NOT NULL DEFAULT 0,
  withdrawn INTEGER NOT NULL DEFAULT 0,
  successor TEXT NOT NULL DEFAULT '',
  request_id TEXT NOT NULL DEFAULT '',
  uploads TEXT NOT NULL DEFAULT '',
  question TEXT NOT NULL DEFAULT '',
  wire_text TEXT NOT NULL DEFAULT '',
  -- Why T3 has not taken it, in words, and whether a later message of the
  -- thread has landed since it failed (it then holds nothing back).
  waiting_why TEXT NOT NULL DEFAULT '',
  passed INTEGER NOT NULL DEFAULT 0,
  binding TEXT NOT NULL DEFAULT '',
  -- T3 accepted the attempt after Jevons had already decided this submission.
  late_t3_message_id TEXT NOT NULL DEFAULT ''
);

-- What the owner chose on a kind of device (device: the name it pairs
-- under, "iPad"; empty: every device), the latest. source and key are the
-- pad's table and the row's own key there, value that row as JSON.
CREATE TABLE remembered (
  pk INTEGER PRIMARY KEY,
  device TEXT NOT NULL,
  source TEXT NOT NULL,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE (device, source, key)
);

-- Cumulative counters from one Android process. No device contents.
CREATE TABLE pad_power (
  pk INTEGER PRIMARY KEY,
  device_id TEXT NOT NULL,
  at INTEGER NOT NULL,
  started_ms INTEGER NOT NULL,
  elapsed_ms INTEGER NOT NULL,
  charge_uah INTEGER NOT NULL,
  charging INTEGER NOT NULL,
  screen_on INTEGER NOT NULL,
  screen_off_ms INTEGER NOT NULL,
  transport TEXT NOT NULL,
  requests INTEGER NOT NULL,
  empty INTEGER NOT NULL,
  mic_ms INTEGER NOT NULL,
  recogniser_ms INTEGER NOT NULL,
  UNIQUE (device_id, at)
);

CREATE TABLE owner_import (pk INTEGER PRIMARY KEY, thread_id TEXT NOT NULL UNIQUE);

-- A month of each voice provider as the service counted it
-- (voicebudget.go): Soniox's recognition audio in samples (units) and the
-- characters of the start messages it was sent (context); Google's spoken
-- characters (units). raised_at is when the owner doubled that provider's
-- limit for the month, 0 when they did not. It mirrors the voice usage
-- file, so that a lost or reset file never forgets what a month has spent.
CREATE TABLE voice_month (
  pk INTEGER PRIMARY KEY,
  month TEXT NOT NULL,
  provider TEXT NOT NULL,
  units INTEGER NOT NULL,
  context INTEGER NOT NULL DEFAULT 0,
  raised_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  UNIQUE (month, provider)
);

-- What the recogniser wrote for a dictation, what the dictation left in the
-- draft and what the owner then sent (dictationevidence.go): one row a
-- dictation and message, from the pad's dictation and dictation_message
-- rows. Private to this Mac and never told to a speech provider. changed:
-- the words the dictation left are not in what was sent. withheld: why the
-- row has no words ('' when it has them; 'sensitive', 'long', or 'expired'
-- after 30 days). cleanup: the version of the tidying rules that ran over
-- the dictation (0: none).
CREATE TABLE dictation_evidence (
  pk INTEGER PRIMARY KEY,
  device_id TEXT NOT NULL,
  dictation_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  ordinal INTEGER NOT NULL,
  span_from INTEGER NOT NULL,
  span_to INTEGER NOT NULL,
  started_at INTEGER NOT NULL,
  sent_at INTEGER NOT NULL,
  route TEXT NOT NULL,
  model TEXT NOT NULL,
  cleanup INTEGER NOT NULL,
  raw_final INTEGER NOT NULL,
  changed INTEGER NOT NULL,
  raw TEXT NOT NULL,
  composed TEXT NOT NULL,
  sent TEXT NOT NULL,
  tokens TEXT NOT NULL,
  withheld TEXT NOT NULL DEFAULT '',
  UNIQUE (device_id, dictation_id, message_id)
);

-- A stop is a choice about one actual T3 run, made at most once.
CREATE TABLE specialist_stopped_run (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL,
  run_id TEXT NOT NULL,
  UNIQUE (thread_id, run_id)
);

-- Hand back revokes one grant even across a change of Overseer thread.
CREATE TABLE specialist_handback (
  pk INTEGER PRIMARY KEY,
  binding TEXT NOT NULL UNIQUE
);

-- What an owner's message was decided to say of its topic's drawings
-- (topicdrawings.go, docs/design/topic-drawings.md), one row a document
-- asked about, and one with doc '' so that a message with nothing to say is
-- decided too. id is owner_words.id. Otherapp was asked whether the owner
-- drew on doc between its events since and upto; drew is its answer, and a
-- drew row is the message's `[drawing <doc>@<since>]` tag. A later try of
-- the message reads its rows and says the same. The next message about the
-- topic asks from the newest upto of a row that drew nothing or whose
-- message landed.
CREATE TABLE owner_word_drawing (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL,
  doc TEXT NOT NULL DEFAULT '',
  since INTEGER NOT NULL DEFAULT 0,
  upto INTEGER NOT NULL DEFAULT 0,
  drew INTEGER NOT NULL DEFAULT 0,
  UNIQUE (id, doc)
);
