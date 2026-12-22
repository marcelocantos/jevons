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
  wire_text TEXT NOT NULL DEFAULT ''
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
