-- The identity survives retirement. A returning id must have its old
-- row even on a pad which missed both its retirement and its return.
CREATE TABLE topic_identity (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE);

CREATE TABLE topic (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  ord INTEGER NOT NULL,
  badge TEXT NOT NULL,
  title TEXT NOT NULL,
  state TEXT NOT NULL,
  summary TEXT NOT NULL,
  ask TEXT NOT NULL,
  ask_hash TEXT NOT NULL,
  options TEXT NOT NULL,
  detail TEXT NOT NULL,
  answered_hash TEXT NOT NULL,
  snoozed_until INTEGER NOT NULL,
  icon TEXT NOT NULL,
  links TEXT NOT NULL,
  asks TEXT NOT NULL,
  thread TEXT NOT NULL,
  repo TEXT NOT NULL,
  push_key TEXT NOT NULL,
  needs TEXT NOT NULL,
  fallback TEXT NOT NULL,
  secret TEXT NOT NULL,
  snoozed_at INTEGER NOT NULL DEFAULT 0,
  kind TEXT NOT NULL DEFAULT '',
  answer_problem TEXT NOT NULL DEFAULT '',
  purpose TEXT NOT NULL DEFAULT '',
  ephemeral INTEGER NOT NULL DEFAULT 0,
  action TEXT NOT NULL DEFAULT '',
  severity TEXT NOT NULL DEFAULT '',
  raised_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE topic_source (
  pk INTEGER PRIMARY KEY,
  configured INTEGER NOT NULL,
  version TEXT NOT NULL,
  error TEXT NOT NULL,
  snooze_options TEXT NOT NULL,
  focus TEXT NOT NULL,
  icons TEXT NOT NULL,
  links TEXT NOT NULL
);

CREATE TABLE topic_selected (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  at INTEGER NOT NULL,
  device_id TEXT NOT NULL,
  cleared_by TEXT NOT NULL,
  how TEXT NOT NULL
);

-- Compatibility for the previous bundle. sqlift upgrades are additive.
-- links is the topic's own links, JSON [{label, url}], the same list kept
-- inside topic_json. Readers name the column and treat it as empty when an
-- older service has not added it. A pad that only reads topic_json never
-- sees the column.
CREATE TABLE topics (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  ord INTEGER NOT NULL,
  topic_json TEXT NOT NULL,
  links TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE topic_list (
  pk INTEGER PRIMARY KEY,
  configured INTEGER NOT NULL DEFAULT 0,
  version TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  snoozed_json TEXT NOT NULL DEFAULT '[]',
  snooze_options_json TEXT NOT NULL DEFAULT '[]',
  focus TEXT NOT NULL DEFAULT '',
  icons_json TEXT NOT NULL DEFAULT '{}',
  links_json TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE topic_selections (
  pk INTEGER PRIMARY KEY,
  device_id TEXT NOT NULL UNIQUE,
  topic_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE ack (pk INTEGER PRIMARY KEY, id TEXT UNIQUE NOT NULL, status INTEGER NOT NULL, result TEXT NOT NULL);
CREATE TABLE conversation (pk INTEGER PRIMARY KEY, value TEXT NOT NULL);

-- The T3 thread this database follows, as it is now (messages.go). One row,
-- written when any of it changes. `conversation` above is the same thing as
-- one JSON page, kept for the bundle before this one until no pad runs it.
-- `idle_since` is when the service last saw the thread's agent stop (Unix
-- ms; 0 while it runs). `messages_rev` is the `rev` of the latest change to
-- any of the thread's `message` rows, a removal included: a reader that has
-- read them at that value has nothing to read again.
CREATE TABLE thread (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  id TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  active_run TEXT NOT NULL DEFAULT '',
  running INTEGER NOT NULL DEFAULT 0,
  editable INTEGER NOT NULL DEFAULT 0,
  idle_since INTEGER NOT NULL DEFAULT 0,
  messages_rev INTEGER NOT NULL DEFAULT 0
);

-- One row per message of a T3 thread, by T3's own id for the item: what is
-- true of that message now. A reply being written updates its row. The
-- rowid is the service's, given once and never moved; nothing is keyed by
-- place in a list. `position` is T3's order. `sender` is who wrote it:
-- owner, agent, edit (the owner's change to an earlier message) or revision
-- (the agent's, JEVONS-AMEND); `revises` then names the message changed, by
-- its T3 message id. `text` is what the message reads now and `original`
-- what it read first when `edited`. `pictures` are image hashes, one a
-- line. `rev` is when the row last changed: a number that only goes up,
-- across the whole table and across restarts (Unix ms, or one more than the
-- last when two changes share a millisecond), so a reader can tell a row it
-- has read from one that has changed since. The service keeps the newest
-- few hundred of a thread; older ones leave.
CREATE TABLE message (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL,
  item_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  message_id TEXT NOT NULL DEFAULT '',
  sender TEXT NOT NULL,
  at TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',
  text TEXT,
  truncated INTEGER NOT NULL DEFAULT 0,
  live INTEGER NOT NULL DEFAULT 0,
  edited INTEGER NOT NULL DEFAULT 0,
  original TEXT NOT NULL DEFAULT '',
  revises TEXT NOT NULL DEFAULT '',
  pictures TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL DEFAULT 0,
  UNIQUE (thread_id, item_id)
);

-- This device's voice settings as the service holds them. One row, JSON,
-- written when a setting changes.
CREATE TABLE voice_settings (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  value TEXT NOT NULL
);

-- Where each of the owner's messages (the pad's owner_message rows) landed
-- in T3, or why T3 refused it, or why it has not landed yet. Keyed by the
-- owner message's rowid on the pad; `owner_message` is its id (its name,
-- and its identity in T3). The service is the only writer.
CREATE TABLE landing (
  pk INTEGER PRIMARY KEY,
  owner_message TEXT NOT NULL UNIQUE,
  t3_message_id TEXT NOT NULL DEFAULT '',
  landed_at INTEGER NOT NULL DEFAULT 0,
  refused TEXT NOT NULL DEFAULT '',
  trying_since INTEGER NOT NULL DEFAULT 0,
  problem TEXT NOT NULL DEFAULT ''
);

-- When the owner last chose each topic, on any of their devices
-- (topicorder.go): one order across the devices, most recent first. The
-- service writes it; each pad writes its own choices in its device table
-- topic_selection.
CREATE TABLE topic_choice (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL UNIQUE,
  selected_at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);

-- The emoji on a message, the latest across the owner's devices
-- (reactions.go). Keyed by the message's own id. An empty emoji is the
-- owner taking it off, and still wins when it is the later one. The
-- service is the only writer. Nothing here is sent to T3.
CREATE TABLE message_reaction (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  emoji TEXT NOT NULL,
  at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);

-- When the owner last used an emoji, on any message, the latest across
-- devices. The rail is a query over it, most recent first, not a stored
-- list. The service is the only writer.
CREATE TABLE emoji_choice (
  pk INTEGER PRIMARY KEY,
  emoji TEXT NOT NULL UNIQUE,
  used_at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);

-- Retired: car choices by hardware address. Kept, and kept empty, because
-- opening a chat database never drops a table (cars.go, car_shared).
CREATE TABLE car_choice (
  pk INTEGER PRIMARY KEY,
  address TEXT NOT NULL UNIQUE,
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);

-- Which paired Bluetooth devices the owner counts as a car, the latest
-- choice across devices (cars.go). Each pad writes its own choices in its
-- device table car_flag. id is the choosing device's keyed hash of the
-- address, which never leaves that device; name is what the Bluetooth
-- device broadcasts, by which the other pads know it. The service is the
-- only writer.
CREATE TABLE car_shared (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);

-- The words the owner has taught the recogniser by correcting what it
-- heard (recognition_learning.go, 🎯T1487): the same list on every device.
-- A word is here once it has been corrected in two messages, and is told
-- to the speech provider while it is. `pk` is the service's own id for the
-- word, never used twice, so a pad names the word it removes by it
-- (learned_term_removal in the device database) and there is no second
-- key to collide. The service is the only writer.
CREATE TABLE learned_term (
  pk INTEGER PRIMARY KEY,
  term TEXT NOT NULL,
  uses INTEGER NOT NULL,
  learned_at INTEGER NOT NULL,
  last_at INTEGER NOT NULL
);

-- How much work each AI provider did in each interval over the last year
-- (usagetrend.go, 🎯T1469): API-equivalent dollars, tokens, and code
-- volume (the owner's commits). Hourly for the last 14 days, a local day
-- before that; `hourly_from` in usage_trend_source is where the two meet.
-- One row per provider and interval, kept in its row while it exists. The
-- service is the only writer.
CREATE TABLE usage_trend (
  pk INTEGER PRIMARY KEY,
  provider TEXT NOT NULL,
  start INTEGER NOT NULL,
  seconds INTEGER NOT NULL,
  dollars REAL NOT NULL DEFAULT 0,
  tokens REAL NOT NULL DEFAULT 0,
  code INTEGER NOT NULL DEFAULT 0,
  UNIQUE (provider, start, seconds)
);

-- The trend's own state: whether its first count has finished, when it was
-- last brought up to date, which providers a measure has no data for
-- (`missing`, JSON: measure → providers), and why a source could not be
-- read (`problem`).
CREATE TABLE usage_trend_source (
  pk INTEGER PRIMARY KEY,
  ready INTEGER NOT NULL DEFAULT 0,
  version INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  hourly_from INTEGER NOT NULL DEFAULT 0,
  missing TEXT NOT NULL DEFAULT '{}',
  problem TEXT NOT NULL DEFAULT ''
);

-- Allowance pools in this chat's replica. A pool that stops appearing is
-- inactive so it keeps the same rowid if it returns.
CREATE TABLE usage_limit_backend (
  pk INTEGER PRIMARY KEY,
  provider TEXT NOT NULL UNIQUE,
  active INTEGER NOT NULL,
  ord INTEGER NOT NULL,
  display_name TEXT NOT NULL,
  driver TEXT NOT NULL,
  -- The meter's own presentation of the provider: its name, and the vendor
  -- whose mark is drawn. The pad keeps no table of either.
  label TEXT NOT NULL DEFAULT '',
  company TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  reason TEXT NOT NULL,
  stale INTEGER NOT NULL,
  stale_reason TEXT NOT NULL,
  as_of INTEGER NOT NULL,
  stale_after INTEGER NOT NULL
);

CREATE TABLE usage_limit (
  pk INTEGER PRIMARY KEY,
  provider TEXT NOT NULL,
  name TEXT NOT NULL,
  model TEXT NOT NULL,
  active INTEGER NOT NULL,
  ord INTEGER NOT NULL,
  used_percent REAL,
  remaining_percent REAL,
  band TEXT NOT NULL,
  resets_at INTEGER NOT NULL,
  limit_seconds REAL NOT NULL,
  -- Retired: pace and gap move with the time of day, so the pad works them
  -- out from pace_line at its own clock (a row is rewritten only for a fact
  -- that changed). Kept NULL so replicas that hold them still sync.
  pace_percent REAL,
  gap_percent REAL,
  -- The meter's own presentation of the pool (usage-states.md): its state
  -- (exhausted, normal, missing), its name, its one-character name for
  -- narrow bars, and the family it shares with a neighbouring pool.
  state TEXT NOT NULL DEFAULT 'missing',
  label TEXT NOT NULL DEFAULT '',
  short_label TEXT NOT NULL DEFAULT '',
  family TEXT NOT NULL DEFAULT '',
  history TEXT NOT NULL,
  pace_line TEXT NOT NULL,
  UNIQUE (provider, name, model)
);

-- The content revision changes only when the reported facts change.
-- A failed read keeps the last reported facts and sets problem.
CREATE TABLE usage_limit_source (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  revision TEXT NOT NULL,
  pending INTEGER NOT NULL,
  problem TEXT NOT NULL,
  problem_since INTEGER NOT NULL
);

-- The bundle the service is serving. One row, written when a bundle is
-- published. Every pad already replicates this database, so a chat sync
-- is how a pad learns the hash. The bytes stay on GET /v1/pad/bundle.
CREATE TABLE served_bundle (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  hash TEXT NOT NULL,
  at INTEGER NOT NULL
);

CREATE TABLE served_apk (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  rev TEXT NOT NULL,
  sha256 TEXT NOT NULL,
  version INTEGER NOT NULL,
  size INTEGER NOT NULL,
  published INTEGER NOT NULL
);

-- A picture staged or sent in this conversation. The key is the SHA-256 of
-- the bytes. The bytes themselves are a file the service holds, named by
-- that hash. message_id is empty while staged for the current draft.
-- Each owner_message records its own pictures, so a hash can be reused.
-- The picture is kept whole; width and height are its pixels (0: not known).
-- crop is what the draft it waits in shows of it, "x,y,w,h" in those pixels,
-- or empty. A sent message carries its own crop with the hash.
CREATE TABLE picture (
  pk INTEGER PRIMARY KEY,
  hash TEXT NOT NULL UNIQUE,
  mime TEXT NOT NULL,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  thread_id TEXT NOT NULL DEFAULT '',
  message_id TEXT NOT NULL DEFAULT '',
  crop TEXT NOT NULL DEFAULT ''
);

-- Loadmon's live status of this Mac (machine.go, loadmon 🎯T99), keyed by
-- the machine and, below it, by metric, workload and incident. The service is
-- the only writer and writes a row only for a change the widget shows (or,
-- for machine_sample, an interval that has ended).
-- `revision` moves with every write, so a pad reads the rest only then.
-- `problem` says Loadmon is not answering; the other rows are the last heard.
CREATE TABLE machine_status (
  pk INTEGER PRIMARY KEY,
  machine TEXT NOT NULL UNIQUE,
  revision INTEGER NOT NULL,
  level TEXT NOT NULL DEFAULT '',
  cpu_state TEXT NOT NULL DEFAULT '',
  memory_state TEXT NOT NULL DEFAULT '',
  disk_state TEXT NOT NULL DEFAULT '',
  advice TEXT NOT NULL DEFAULT '',
  problem TEXT NOT NULL DEFAULT '',
  problem_since INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE machine_metric (
  pk INTEGER PRIMARY KEY,
  machine TEXT NOT NULL,
  metric TEXT NOT NULL,
  value REAL NOT NULL,
  UNIQUE (machine, metric)
);

CREATE TABLE machine_workload (
  pk INTEGER PRIMARY KEY,
  machine TEXT NOT NULL,
  workload TEXT NOT NULL,
  name TEXT NOT NULL,
  cpu_cores REAL NOT NULL,
  written_bytes REAL NOT NULL,
  UNIQUE (machine, workload)
);

-- The Mac's history for the panel's chart (machinehistory.go): the mean of
-- each measure, in percent, over the `seconds` from `start` (Unix seconds).
-- A row is one finished interval and never changes; it goes when it ages out.
-- Intervals of different lengths overlap: the finest covering a time is drawn.
CREATE TABLE machine_sample (
  pk INTEGER PRIMARY KEY,
  machine TEXT NOT NULL,
  start INTEGER NOT NULL,
  seconds INTEGER NOT NULL,
  cpu REAL NOT NULL,
  gpu REAL NOT NULL,
  net REAL NOT NULL,
  disk_io REAL NOT NULL,
  mem REAL NOT NULL,
  UNIQUE (machine, start, seconds)
);

CREATE TABLE machine_incident (
  pk INTEGER PRIMARY KEY,
  machine TEXT NOT NULL,
  incident INTEGER NOT NULL,
  severity TEXT NOT NULL,
  rule TEXT NOT NULL,
  opened INTEGER NOT NULL,
  name TEXT NOT NULL,
  finding TEXT NOT NULL,
  UNIQUE (machine, incident)
);

-- Only the publisher gets other chat pairings' public keys. Each viewer
-- gets only the read capability sealed for its current process.
CREATE TABLE location_viewer (
  pk INTEGER PRIMARY KEY,
  device_id TEXT NOT NULL UNIQUE,
  public_key TEXT NOT NULL
);
CREATE TABLE location_access (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  envelope TEXT NOT NULL
);

-- The owner's live location shares, from whichever device started each
-- (location.go, docs/design/live-location.md): who it is for, from when,
-- until when, and when and where it was stopped early (0: it was not).
-- Whether a share is running is a query: not stopped, and until not yet
-- reached. Keyed by the share's public id on the host. There is no
-- position and no link here. The service is the only writer, and forgets
-- a share an hour after its end.
CREATE TABLE location_sharing (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  recipient TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  until INTEGER NOT NULL,
  stopped_at INTEGER NOT NULL DEFAULT 0,
  stopped_by TEXT NOT NULL DEFAULT ''
);

-- One Signal announcement per share, to Note to Self or the pinned person. An unfinished attempt is
-- ambiguous after restart. Only a finished row without a problem is sent.
CREATE TABLE location_signal_delivery (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  attempted_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  problem TEXT NOT NULL DEFAULT ''
);

-- "Tell my wife when I'm 5 minutes from home" (near_home.go,
-- docs/design/near-home.md): each watch the owner armed at their phone, and
-- what became of it. words is exactly what she is sent. ended_at 0: still
-- watching. reason: near (the phone judged it), cancelled, arrived, home,
-- expired, interrupted, blocked or refused. warning: what the Mac's sender
-- said when the watch was armed, if it would not send. attempted_at,
-- finished_at and problem are the one send: only a finished row without a
-- problem was sent. There is no position here. The service is the only
-- writer, and forgets a watch an hour after its end.
CREATE TABLE near_home_note (
  pk INTEGER PRIMARY KEY,
  arm_id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  words TEXT NOT NULL,
  armed_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  ended_at INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  warning TEXT NOT NULL DEFAULT '',
  attempted_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  problem TEXT NOT NULL DEFAULT ''
);

-- Only in the target pairing's chat master. Only the local account
-- requests or cancels. recipient is self or wife, a role and never a name. The Mac binds the share id at authenticated mint.
CREATE TABLE location_request (
  pk INTEGER PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  recipient TEXT NOT NULL,
  duration_ms INTEGER NOT NULL,
  requested_at INTEGER NOT NULL,
  deadline INTEGER NOT NULL,
  share_id TEXT NOT NULL DEFAULT '',
  until INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT ''
);

-- An agent's secret prompt (T3 request_secret), as the service reads it
-- with t3_secret_request (secretcards.go, docs/design/secret-cards.md):
-- what it asks for and where it stands. Never a value: the owner's answer
-- goes from the device's native host to the service over HTTPS and on to
-- T3, and nowhere else. fields is JSON [{name, label, placeholder?,
-- secret}]. status is pending, saved, declined or cancelled; the pad shows
-- a pending one and nothing else. Keyed by T3's thread and turn item; the
-- service is the only writer, and forgets a finished card after a day.
CREATE TABLE secret_card (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL,
  item_id TEXT NOT NULL,
  thread_title TEXT NOT NULL,
  label TEXT NOT NULL,
  reason TEXT NOT NULL,
  url TEXT NOT NULL,
  delivery TEXT NOT NULL,
  fields TEXT NOT NULL,
  status TEXT NOT NULL,
  at INTEGER NOT NULL,
  topic_id TEXT NOT NULL DEFAULT '',
  UNIQUE (thread_id, item_id)
);

-- The owner's words that T3 does not have, or has only just taken, from
-- every device (ownerwords.go): so a pad that was wiped still shows them,
-- and a refused one can be sent again. A pad's own owner_message row of the
-- same id stands before this one. Answers to cards and new wordings are not
-- here. replaced: the owner sent it again. The service is the only writer.
CREATE TABLE owner_words (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  spoken INTEGER NOT NULL,
  written_at INTEGER NOT NULL,
  pictures TEXT NOT NULL,
  about TEXT NOT NULL,
  about_name TEXT NOT NULL,
  replaced INTEGER NOT NULL,
  t3_message_id TEXT NOT NULL,
  landed_at INTEGER NOT NULL,
  refused TEXT NOT NULL,
  problem TEXT NOT NULL
);

-- What the owner chose on this kind of device before (remembered.go): a pad
-- whose own table `source` has no row for `key` takes this one as its own
-- (facts.luau, restore). The service is the only writer.
CREATE TABLE remembered (
  pk INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE (source, key)
);
