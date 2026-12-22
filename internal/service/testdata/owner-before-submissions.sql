-- The service's own database, owner.db (docs/sqlpipe-model.md, "What a
-- device says is ephemeral"): what the owner said or chose on a device and
-- must outlive that device's data, written here before anything is done
-- with it. One database for the service, not one a pairing.

-- What the owner wrote, as the device had it, and what became of it. T3
-- keeps a message once it has it, so a landed row is only kept for a day;
-- a refused one, whose words are nowhere else, for a month. revises and was
-- are set when it is new wording for an earlier message. replaced: the owner
-- sent it again.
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
  trying_since INTEGER NOT NULL DEFAULT 0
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
