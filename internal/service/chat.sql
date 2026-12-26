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
  raised_at INTEGER NOT NULL DEFAULT 0,
  -- The topic's own symbol (an emoji) where words do not fit: a car's screen.
  symbol TEXT NOT NULL DEFAULT '',
  -- No longer written: what a card waits for other than a time is its hold
  -- rows (hold.sql), in their own words. Kept for replicas that have it.
  waits_on TEXT NOT NULL DEFAULT '',
  -- When a card parked because its work finished goes for good (ms), which
  -- is also its snoozed_until. 0 for every other topic.
  expires_at INTEGER NOT NULL DEFAULT 0,
  -- The context the owner must be in for this topic to be of use: 'mac',
  -- 'car', or '' for none (presence.go). It is the topic file's word; what
  -- keeps the card asleep while they are away is a hold row, and no pad
  -- reads this for that. The car screen reads it to count the cards that
  -- are for the car (car.luau, "things to check here").
  needs_presence TEXT NOT NULL DEFAULT '',
  specialist_id TEXT NOT NULL DEFAULT '',
  specialist_title TEXT NOT NULL DEFAULT '',
  specialist_model TEXT NOT NULL DEFAULT '',
  specialist_provider TEXT NOT NULL DEFAULT '',
  specialist_binding TEXT NOT NULL DEFAULT '',
  specialist_link TEXT NOT NULL DEFAULT '',
  specialist_problem TEXT NOT NULL DEFAULT '',
  -- Why a card that asked to wait for something is not waiting, in words
  -- for the owner: the condition it named cannot be answered (holds.go).
  -- '' for every card whose requests are answered.
  wake_problem TEXT NOT NULL DEFAULT '',
  -- What a dismissal of a service card means (notices.md, "Events and
  -- states"): 'event' is gone for good, 'state' comes back when revision
  -- changes. revision is which event, or which state, this is. '' for a
  -- topic of the Overseer's list. ask_hash is the token of both together.
  notice_kind TEXT NOT NULL DEFAULT '',
  revision TEXT NOT NULL DEFAULT ''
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

-- Retired: `topics`, `topic_list`, `topic_selections` and `conversation`
-- below were what the bundle before `topic` and `message` read. No bundle or
-- service reads them now and nothing writes them (checked 2026-12-23: every
-- paired device runs a bundle that reads `topic` and `message`). They stay
-- declared because sqlift upgrades are additive; a database that has them
-- holds their last rows, which nobody reads.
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
-- written when any of it changes.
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

-- One row per live specialist, alongside the Overseer's singleton.
CREATE TABLE specialist_thread (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  active_run TEXT NOT NULL DEFAULT '',
  running INTEGER NOT NULL DEFAULT 0,
  idle_since INTEGER NOT NULL DEFAULT 0,
  messages_rev INTEGER NOT NULL DEFAULT 0,
  last_activity TEXT NOT NULL DEFAULT '',
  problem TEXT NOT NULL DEFAULT ''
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
  -- The cards a reply is about, one topic id per line, from the marker the
  -- agent ends it with (replycard.go). The pad draws each under the reply
  -- and keeps it at the front of the topic bar while it needs the owner.
  cards TEXT NOT NULL DEFAULT '',
  -- The image files attached to the message in T3, one path per line
  -- (t3attachments.go). Each is drawn from its reply_image row.
  images TEXT NOT NULL DEFAULT '',
  UNIQUE (thread_id, item_id)
);

-- What each of the owner's pad messages is about, by its T3 message id
-- (messagetopic.go): `sent` is the card the pad sent it about, as the
-- agent was told (its id, '' for none, and `sent_name` the badge it had);
-- `agent` is the agent's correction (NULL: none; '': about no topic) and
-- `agent_name` that card's badge. The effective topic is `agent` when it is
-- not NULL, else `sent`. The transcript draws its dividers from these; a
-- divider is never stored.
CREATE TABLE message_topic (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  sent TEXT NOT NULL DEFAULT '',
  sent_name TEXT NOT NULL DEFAULT '',
  agent TEXT,
  agent_name TEXT NOT NULL DEFAULT ''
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

-- The service's answer to each Check status tap (the pad's message_check
-- row of the same message): which tap it answers, and why the message is
-- still unknown ('' when the rows now say what became of it). The service is
-- the only writer.
CREATE TABLE message_checked (
  pk INTEGER PRIMARY KEY,
  owner_message TEXT NOT NULL UNIQUE,
  asked_at INTEGER NOT NULL,
  reason TEXT NOT NULL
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

-- What the owner said that a pad took as a command ("this is home") and
-- what Jevons answered, one row each, shown in the conversation as the
-- owner's message and a reply under it on every device (commandnotes.go).
-- position is where they sit among the thread's messages: the position of
-- the newest one the pad had, and a fraction after it. Nothing here is sent
-- to T3. The service is the only writer. Each pad writes its own in its
-- table command_note.
CREATE TABLE command_note_shared (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  said TEXT NOT NULL,
  reply TEXT NOT NULL,
  at INTEGER NOT NULL,
  position REAL NOT NULL,
  updated INTEGER NOT NULL DEFAULT 0,
  device_id TEXT NOT NULL DEFAULT ''
);

-- Words the owner set aside, to come back to (park.luau, parkeddrafts.go):
-- one row each, keyed by its own id, the same on every device. gone: it was
-- brought back or cleared, kept for a week as the fact that it is, so that a
-- device that has not heard of it yet does not bring it back. The latest
-- `updated` of a row stands. Nothing here is sent to T3. The service is the
-- only writer. Each pad writes its own in its table parked_draft.
CREATE TABLE parked_draft_shared (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  about TEXT NOT NULL DEFAULT '',
  about_name TEXT NOT NULL DEFAULT '',
  parked_at INTEGER NOT NULL,
  gone INTEGER NOT NULL DEFAULT 0,
  updated INTEGER NOT NULL DEFAULT 0,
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

-- Who this device is paired as: its id and the name the owner gave it, as
-- the service's registry has them. One row in this device's own chat
-- database, written when its session opens. A pad shows it ("Paired as ...")
-- and keeps nothing of it on the device. It is a label, not a credential:
-- the token stays in the keystore.
CREATE TABLE pad_device (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  id TEXT NOT NULL,
  name TEXT NOT NULL
);

-- That the service has this device's settings (padsettings.go): the newest
-- time on any of its `setting` rows as the service last read them, how many
-- it has, and when it took them. One row in this device's own chat
-- database. For diagnosis only: a setting is in force on the device the
-- moment its own row is written there, and nothing waits for this.
CREATE TABLE setting_received (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  latest_at INTEGER NOT NULL,
  settings INTEGER NOT NULL,
  received_at INTEGER NOT NULL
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
-- A row is one finished interval and goes when it ages out; a figure is only
-- ever added to one (-1 is no reading), never changed.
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
  disk_io_external REAL NOT NULL DEFAULT -1,
  storage_internal REAL NOT NULL DEFAULT -1,
  storage_external REAL NOT NULL DEFAULT -1,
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

-- A request to open a web page on a pad (openurl.go, docs/design/open-links.md):
-- one row a request, keyed by its own id, only in the target pad's chat
-- master. The service is the only writer. state is requested until the pad's
-- own fact (open_outcome, in its device database) says how it ended: opened,
-- refused (reason says why), or lapsed when no pad took it in two minutes
-- (deadline). An agent's own ask starts as asked instead: the pad shows its
-- url on a card and opens it on the owner's tap alone, for ten minutes. A pad
-- acts on neither after its deadline, so a pad that reconnects later never
-- replays an old open. url is https and
-- carries no credentials; host is what the owner is shown.
CREATE TABLE open_request (
  pk INTEGER PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  url TEXT NOT NULL,
  host TEXT NOT NULL,
  requested_at INTEGER NOT NULL,
  deadline INTEGER NOT NULL,
  state TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT ''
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
-- (facts.luau, restore). Source nickname is what the owner calls people
-- (nicknames.go), on every device: key the name in lower case, value {alias,
-- names, name, approved}, name being who it means when that is plain, and
-- approved true when the owner approved a message to that person by it (a
-- program can enter one that they did not). The service is the only writer.
CREATE TABLE remembered (
  pk INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE (source, key)
);

-- An image an agent's reply shows, written `![alt](src)` (replyimages.go):
-- one row for each src that the newest messages of this database's thread
-- name, by the src exactly as written there, so a pad finds it by what it
-- parses. data is the picture at most 1,280 pixels on its long edge,
-- base64 (JPEG, or PNG where it can be seen through); full is the same at
-- most 2,560, for a close look, and empty when data is already all of it.
-- width and height are data's pixels, full_width and full_height full's.
-- hash is the SHA-256 of the bytes it was made from. problem says why there
-- is no picture (no such file, not an image). A row with neither is still
-- being made. Only files and addresses a reply names are read, and only
-- images. src is not UNIQUE: a row that leaves and comes back is a new row,
-- and a diff that inserts before it deletes must not collide. The service
-- is the only writer.
CREATE TABLE reply_image (
  pk INTEGER PRIMARY KEY,
  src TEXT NOT NULL,
  hash TEXT NOT NULL DEFAULT '',
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  data TEXT NOT NULL DEFAULT '',
  full_width INTEGER NOT NULL DEFAULT 0,
  full_height INTEGER NOT NULL DEFAULT 0,
  full TEXT NOT NULL DEFAULT '',
  problem TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL DEFAULT 0
);

-- A topic's picture (topicart.go): drawn on the Mac by a local image model
-- from the topic's title the first time that title is seen, and kept there by
-- the title's hash, so a title seen again has it at once. One row per topic
-- whose current title has a picture; a topic with none (still being drawn, or
-- the drawing failed) has no row and shows its colour and symbol. data is a
-- JPEG width × height (256 square), base64. title_hash is the SHA-256 of the
-- title it was drawn from, its words spaced singly. Only the Overseer's
-- topics have pictures, never a notice or a context card. topic_id is not
-- UNIQUE, as reply_image's src: a row is changed in place. The service is the
-- only writer.
CREATE TABLE topic_art (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  title_hash TEXT NOT NULL,
  data TEXT NOT NULL DEFAULT '',
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL DEFAULT 0
);

-- A topic's drawings (topicdrawings.go, docs/design/topic-drawings.md): the
-- Otherapp documents the topics file says a topic has (`drawings` on the
-- topic), in the order written (ord, from 0). doc is the document's id in
-- Otherapp; title is what its button says when the topic has more than
-- one ('' for none). The pad opens one in the Otherapp app on the same
-- device, by `otherapp://doc/<doc>` (drawings.luau); nothing of the
-- drawing itself is here. One row a topic and document; only the Overseer's
-- topics have any. The service is the only writer.
CREATE TABLE topic_drawing (
  pk INTEGER PRIMARY KEY,
  topic TEXT NOT NULL,
  doc TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  ord INTEGER NOT NULL DEFAULT 0,
  UNIQUE (topic, doc)
);

-- Open on Mac (terminal.go, docs/design/open-on-mac.md): a shell block of a
-- topic's detail (part '') or of one of its questions' (part: the question's
-- id), numbered n from one in the order written, that this device may ask
-- the Mac to open in a new cmux workspace (or Terminal window). Written only
-- into the chat database of a device named in terminal_devices, and only for
-- topics of the topic file. hash is the SHA-256 of the words and of run, hex.
-- run is 1 when a tap runs the command (a fence naming a shell: sh, bash, zsh,
-- shell, not marked type-only), 0 when a tap only types it in for the owner to
-- read and run (marked type-only, a bare fence, console and the like, or a
-- command with a character that does not show). prompt is the line the
-- fingerprint prompt shows for a block a tap runs; detail is the command
-- whole as the JSON line the host draws under it, and detail_digest its
-- SHA-256, which this device's challenge for the tap must hold. The
-- service is the only writer.
CREATE TABLE terminal_block (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  n INTEGER NOT NULL,
  text TEXT NOT NULL,
  hash TEXT NOT NULL,
  run INTEGER NOT NULL DEFAULT 0,
  prompt TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  detail_digest TEXT NOT NULL DEFAULT '',
  done INTEGER NOT NULL DEFAULT 0,
  completion_ref TEXT NOT NULL DEFAULT '',
  UNIQUE (topic_id, part, n)
);

-- Shell blocks of each card, including on pads that cannot open them.
-- A successful run or the owner's Done settles one position and digest.
CREATE TABLE terminal_command (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  n INTEGER NOT NULL,
  hash TEXT NOT NULL,
  done INTEGER NOT NULL,
  UNIQUE (topic_id, part, n)
);

-- The Mac's answer to this device's terminal_request, by its id: opening
-- (written before the Mac acts), opened, or refused with the owner's words
-- for why in problem. Each request is answered once and never acted on
-- twice. The service is the only writer.
CREATE TABLE terminal_open (
  pk INTEGER PRIMARY KEY,
  request TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL,
  problem TEXT NOT NULL,
  at INTEGER NOT NULL,
  block_key TEXT NOT NULL DEFAULT ''
);

-- Whether this device may open things on the Mac (terminal_devices in the
-- private configuration): the pad offers Open on Mac only while allowed is 1.
-- One row; the service is the only writer.
CREATE TABLE open_on_mac (
  pk INTEGER PRIMARY KEY,
  allowed INTEGER NOT NULL
);

-- The Mac's answer to this device's browse_request (a web address the owner
-- chose to open on the Mac, browse.go), by its id: opening (written before
-- the Mac acts), opened, or refused with the owner's words for why in
-- problem. Each request is answered once and never acted on twice. The
-- service is the only writer.
CREATE TABLE browse_open (
  pk INTEGER PRIMARY KEY,
  request TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL,
  problem TEXT NOT NULL,
  at INTEGER NOT NULL
);

-- Where an opened command went and how it ended (terminal.go): one row for
-- each request the Mac answered opened, written with that answer. via is
-- where its words were typed (cmux, or Terminal), note why it was not cmux
-- when it was not, in the owner's words ('' when none). mode is run when the
-- command was started by the Mac itself (a tap on a block not marked
-- type-only), type when it was only typed in and the owner presses Return,
-- held when it was to run and the shell left it typed instead, nodir when the
-- window could not go to the topic's folder and neither typed nor ran it. A command
-- typed in is run by the owner's Return, so ended is 0 until then; once it
-- has ended, ended is when (milliseconds), code its exit status and took how
-- long it ran (milliseconds). Never the command's output. The service is the
-- only writer.
CREATE TABLE terminal_run (
  pk INTEGER PRIMARY KEY,
  request TEXT NOT NULL UNIQUE,
  via TEXT NOT NULL,
  note TEXT NOT NULL,
  ended INTEGER NOT NULL,
  code INTEGER NOT NULL,
  took INTEGER NOT NULL,
  mode TEXT NOT NULL DEFAULT 'type',
  completion_problem TEXT NOT NULL DEFAULT ''
);

-- A cmux workspace whose UUID was returned by create. Kept independently
-- of the pad's rolling list of requests. The service is the only writer.
-- It is closed on these facts alone (terminal_close.go): closed is when (ms,
-- NULL while it is open), closed_how whether Jevons closed it ('closed') or
-- found it already gone from cmux ('gone').
CREATE TABLE terminal_workspace (
  pk INTEGER PRIMARY KEY,
  workspace_id TEXT NOT NULL UNIQUE,
  request TEXT NOT NULL UNIQUE,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  n INTEGER NOT NULL,
  hash TEXT NOT NULL,
  created INTEGER NOT NULL,
  started INTEGER,
  ended INTEGER,
  code INTEGER,
  closed INTEGER,
  closed_how TEXT NOT NULL DEFAULT ''
);

-- Revoke a device from another (revokerequests.go, docs/security/tailnet-pairing.md,
-- "A lost or stolen device"): the devices paired now, only in the chat database
-- of a device named in revoke_devices, so that device can end another's pairing
-- from its own screen. self is 1 for the row that is this device, which is not
-- offered a Revoke: it is ended from another device or on the Mac. Never a
-- token, a node or anything that could pair. The service is the only writer.
CREATE TABLE paired_device (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  self INTEGER NOT NULL DEFAULT 0
);

-- The Mac's answer to this device's revoke_request, by its id: revoked, or
-- refused with the owner's words for why in problem. Each request is answered
-- once and never acted on twice. device is the one asked about. The service is
-- the only writer.
CREATE TABLE revoke_answer (
  pk INTEGER PRIMARY KEY,
  request TEXT NOT NULL UNIQUE,
  device TEXT NOT NULL,
  state TEXT NOT NULL,
  problem TEXT NOT NULL,
  at INTEGER NOT NULL
);

-- Play (play.go, docs/design/play.md): a game the Mac's spyder streams
-- now, by its catalogue name, which this device may ask to play. Only in
-- the chat database of a device named in play_devices. orientation is the
-- one the game advertises (landscape, portrait, any), '' when it does not
-- say; spyder picks the player by it. The service is the only writer.
CREATE TABLE play_game (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  orientation TEXT NOT NULL
);

-- Why the games can't be listed now, in the owner's words with what to do
-- (one row, pk 1), '' when they can. No row: not read yet, or Play is off.
-- The service is the only writer.
CREATE TABLE play_status (
  pk INTEGER PRIMARY KEY,
  problem TEXT NOT NULL,
  at INTEGER NOT NULL
);

-- The Mac's answer to this device's play_request, by its id: starting
-- (written before spyder is asked), playing, or failed with the owner's
-- words for why and what to do in problem. Each request is answered once
-- and never acted on twice. The service is the only writer.
CREATE TABLE play_launch (
  pk INTEGER PRIMARY KEY,
  request TEXT NOT NULL UNIQUE,
  game TEXT NOT NULL,
  state TEXT NOT NULL,
  problem TEXT NOT NULL,
  at INTEGER NOT NULL
);

-- This month's spend with each voice provider, as the service counts it
-- (voicebudget.go): what the usage pop-up and a budget notice show on
-- demand. Money in US cents. limit_cents is the month's limit in force,
-- base_cents the one the owner set; raised is 1 when they doubled it for
-- the month, stopped 1 when the limit is reached and the provider is no
-- longer used. One row a provider. The service is the only writer.
CREATE TABLE voice_budget (
  pk INTEGER PRIMARY KEY,
  provider TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  does TEXT NOT NULL,
  month TEXT NOT NULL,
  spent_cents INTEGER NOT NULL,
  limit_cents INTEGER NOT NULL,
  base_cents INTEGER NOT NULL,
  raised INTEGER NOT NULL,
  stopped INTEGER NOT NULL
);

-- What the service can do for this pad's voice now (voicefacts.go), one row
-- a capability, by its name: "recognition" (hosted dictation, with the
-- terms and corrections every recogniser is given), "speech" (the hosted
-- voice, in the voice this pad's owner chose), "voices" (the hosted
-- voices to choose among) and "listening" (whether this pad may keep its
-- microphone open for the owner: unavailable, with the reason "Mac
-- dictation", while another app on the Mac has the Mac's microphone,
-- macmic.go), and "replies" (whether a reply may start on this pad:
-- unavailable while the owner dictates on the Mac or another pad,
-- replies.go). available, reason and back_at are the value's
-- own, so a reader can ask without parsing it; value is the whole of it as
-- JSON. Rewritten whenever it changes (the month's budget, a held grant, the
-- chosen voice), never asked for. Never a credential. The service is the
-- only writer.
CREATE TABLE capability (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  available INTEGER NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  back_at INTEGER NOT NULL DEFAULT 0,
  value TEXT NOT NULL
);

-- What the pad should say for each of its speech_wish rows: the spoken form
-- of that reply (or part of one), by the wish's message, or why it is not to
-- be read aloud (refused: another conversation, no spoken paragraph).
-- asked_at is the wish's own `at` this answers: a wish asked again is
-- answered again. A row goes when its wish does. The audio itself is never
-- here: the device fetches it on its direct link, or by the relay request.
-- The service is the only writer.
CREATE TABLE speech_outcome (
  pk INTEGER PRIMARY KEY,
  message TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL DEFAULT '',
  asked_at INTEGER NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  refused TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
);

-- The owner's cars, from Tesla's Fleet Telemetry through the owner's Fly
-- app (teslacar.go, docs/design/tesla.md). One row per car, keyed by its
-- id: an HMAC of the VIN under a key that stays on the Mac, so the id
-- cannot be worked back to the VIN. name is the car's own
-- name; streaming is 1 while the car holds its telemetry connection open;
-- seen_at is when a record from it last arrived (ms, to the minute).
CREATE TABLE car_vehicle (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  streaming INTEGER NOT NULL,
  seen_at INTEGER NOT NULL
);

-- A car's latest value of one telemetry field, by Tesla's field name
-- (DestinationName, MinutesToArrival, Soc, DetailedChargeState, ...) in
-- Tesla's units (minutes, miles, percent; TimeToFullCharge in hours).
-- What reaches here is the allow-list in teslacar.go: the car's name, gear,
-- the destination's NAME, minutes and miles to arrival, the traffic delay,
-- battery at arrival, charge, range and charging state. Never coordinates
-- (no field of kind location is ever copied) and never the VIN.
-- kind is string, int, float, bool, enum (value is the enum's name) or
-- invalid: the car saying the field has no value now, for example no
-- destination set. at is the car's own time for the value (ms).
CREATE TABLE car_fact (
  pk INTEGER PRIMARY KEY,
  car TEXT NOT NULL,
  field TEXT NOT NULL,
  kind TEXT NOT NULL,
  value TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE (car, field)
);

-- Which car to plug in and when (carplan.go), one row a car, keyed by its
-- id as car_vehicle has it. status is learning (days of needed seen; summary
-- says "Learning: N of 14 days") or ready. level is percent. role is 'first'
-- (put it on the charger), 'then' (swap to it after) or ''. at is when to
-- plug the first one in (ms; 0 is now) and swap_at when to swap (ms; 0 is not
-- known). wait is how many nights the car can go without charge, night that
-- night's date, target the charge that makes tomorrow safe. Nothing says
-- where a car is. The service is the only writer.
CREATE TABLE car_plan (
  pk INTEGER PRIMARY KEY,
  car TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  status TEXT NOT NULL,
  summary TEXT NOT NULL,
  days INTEGER NOT NULL,
  needed INTEGER NOT NULL,
  level REAL NOT NULL,
  role TEXT NOT NULL,
  at INTEGER NOT NULL,
  swap_at INTEGER NOT NULL,
  wait INTEGER NOT NULL,
  night TEXT NOT NULL,
  target REAL NOT NULL
);

-- One row for the car feed. A failure leaves the last known facts and
-- sets problem.
CREATE TABLE car_source (
  pk INTEGER PRIMARY KEY CHECK (pk = 1),
  problem TEXT NOT NULL,
  problem_since INTEGER NOT NULL
);

-- Step-up (stepup.go, docs/design/step-up.md): an especially unsafe action
-- that waits for the owner's fingerprint. challenge is the exact text an
-- enrolled device signs; summary is the line of it the owner reads; detail
-- is the requester's own words, a JSON array of {label, text}, blanked when
-- the challenge settles. status is pending, approved, refused, expired or
-- cancelled, and decided_by the name of the device that decided. can_approve is 1
-- when this device is enrolled and may approve this one. The row goes ten
-- minutes after it settles. The service is the only writer, and nothing a
-- pad writes here or anywhere is an approval without a signature that
-- verifies.
CREATE TABLE step_up (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  action TEXT NOT NULL,
  summary TEXT NOT NULL,
  detail TEXT NOT NULL,
  challenge TEXT NOT NULL,
  expires INTEGER NOT NULL,
  status TEXT NOT NULL,
  decided_by TEXT NOT NULL DEFAULT '',
  can_approve INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL,
  topic_id TEXT NOT NULL DEFAULT ''
);

-- Whether this device may approve a step-up: state is enrolled, waiting
-- (listed, and no key of its has been taken), approval (its first key waits
-- for another device's approval), changed (it offers a different key, which
-- waits likewise) or off (not listed). key_name is the SHA-256 of its
-- enrolled public key, hex. approvers names the devices that can approve
-- now. enrol_challenge is what this device's next key must be made for: the
-- host puts it in the key's attestation. problem is why the key it offers
-- was not taken. The service is the only writer.
CREATE TABLE step_up_device (
  pk INTEGER PRIMARY KEY,
  state TEXT NOT NULL,
  key_name TEXT NOT NULL DEFAULT '',
  approvers TEXT NOT NULL DEFAULT '',
  enrol_challenge TEXT NOT NULL DEFAULT '',
  problem TEXT NOT NULL DEFAULT ''
);

-- Why this device's approval of step-up id was not taken, in the owner's
-- words. The service is the only writer.
CREATE TABLE step_up_result (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  problem TEXT NOT NULL
);

-- A message an agent proposed to send to a person (outbound.go,
-- docs/design/outbound-messages.md), as it waits for the owner: exactly
-- what would be sent (body, and the file by name, type and size, with all
-- of its words in file_text when it is text) and to whom (contact, an
-- outbound_contact row; to_name). called is the name they were asked for by,
-- when it is not to_name ("Mum", a first name). teaches is what approving it
-- changes about who such a name means, in the words that are signed, '' for
-- nothing, and moves is 1 when the name has meant someone else, or another
-- Signal account. note and proposer are the proposer's
-- words to the owner and are not sent. rev counts the body's revisions: an
-- edit or a new draft is another. subject, prompt, detail and detail_digest
-- (its SHA-256) are what this device's own challenge for Send must hold
-- (action send-message), '' until the person is known or verified. detail is the
-- JSON lines the host draws before the fingerprint, and holds every byte
-- that is sent: the words as a block, a text file as a block, a picture as
-- an image (base64). status is draft, sending, sent, failed, unsure, or
-- changes (the owner asked the proposer for changes, in changes); problem
-- is why it was not sent. can_approve is 1 when this device's fingerprint
-- approves. The row goes when the message is declined or withdrawn, and,
-- once sent, the moment it is delivered or the owner puts it away
-- (outbound_delivery), or after ten minutes when the Mac cannot ask about
-- its delivery. The service is the only writer, **and writes
-- these rows only to a device enrolled to approve**; nothing a pad writes
-- sends without a signature that verifies.
CREATE TABLE outbound_message (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL,
  channel TEXT NOT NULL,
  contact TEXT NOT NULL,
  to_name TEXT NOT NULL,
  body TEXT NOT NULL,
  file_name TEXT NOT NULL DEFAULT '',
  file_type TEXT NOT NULL DEFAULT '',
  file_size INTEGER NOT NULL DEFAULT 0,
  file_text TEXT NOT NULL DEFAULT '',
  called TEXT NOT NULL DEFAULT '',
  teaches TEXT NOT NULL DEFAULT '',
  moves INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  proposer TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  prompt TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  detail_digest TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT '',
  changes TEXT NOT NULL DEFAULT '',
  edited INTEGER NOT NULL DEFAULT 0,
  sent_by TEXT NOT NULL DEFAULT '',
  can_approve INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL,
  topic_id TEXT NOT NULL DEFAULT ''
);

-- How a send the owner approved with a fingerprint is getting on, keyed by
-- its outbound_message's id (outbound.go, progress). state is sending,
-- sent (Signal has it), late (sent, and the person's device has not said it
-- has it within ten minutes), undelivered (nor within a day: the Mac has
-- stopped asking, and the card stays until the owner puts it away),
-- delivered (their device has it: the Signal sender on the Mac recorded its
-- delivery receipt), failed or unsure, the last two with why in problem. watched is 1 while the Mac is still asking
-- whether it has arrived; a sent row with 0 is one it cannot ask about. at
-- is when the state began (ms). The row outlasts the card: the
-- outbound_message row of a sent message goes the moment it is delivered or
-- the owner puts it away, and this row stays for as long as the Mac keeps
-- the draft (a day). It names nobody and holds no words. The service is the
-- only writer, and writes it only to a device enrolled to approve.
CREATE TABLE outbound_delivery (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT '',
  watched INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL DEFAULT 0
);

-- A person a waiting message is for. name is what the owner approves: by
-- the Signal sender's own record of the account when it has a name for it
-- that can stand at a prompt, else the name the request gave. given is the
-- request's name when name is not it. in_contacts is 1 when the sender
-- found the account among the owner's Signal contacts and known_as their
-- name there. number is their number by the sender's word: the number the
-- request gave when the sender found them by it, else 'ends in' and its
-- last three digits (the sender never says a whole number). number_given is
-- a number the request gave that the sender did not find for this account:
-- nothing checked it.
-- safety_number is the one to compare with them, twelve groups of five.
-- status is resolving, unresolved (with why in problem), known (one of the
-- owner's own Signal contacts: a message needs no verifying first),
-- unverified, verified, or changed (their key is not the one the owner
-- compared). key_changed is 1 for a known person whose safety number is not
-- the one gone by before, and alike when someone else the owner knows has a
-- name that reads like theirs. moved_from is the name the owner approved
-- another Signal account under, when this one has that name or number ending
-- now, '' when none did. The message's card and prompt say all three.
-- avatar is their Signal picture, a small JPEG in base64, '' for none.
-- subject, prompt, detail and detail_digest are what this device's own
-- challenge for Verify must hold (action verify-contact). The service is
-- the only writer, and writes these rows only to a device enrolled to
-- approve.
CREATE TABLE outbound_contact (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  channel TEXT NOT NULL,
  name TEXT NOT NULL,
  given TEXT NOT NULL DEFAULT '',
  in_contacts INTEGER NOT NULL DEFAULT 0,
  known_as TEXT NOT NULL DEFAULT '',
  number TEXT NOT NULL DEFAULT '',
  number_given TEXT NOT NULL DEFAULT '',
  safety_number TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  prompt TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  detail_digest TEXT NOT NULL DEFAULT '',
  can_approve INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL,
  topic_id TEXT NOT NULL DEFAULT '',
  key_changed INTEGER NOT NULL DEFAULT 0,
  alike INTEGER NOT NULL DEFAULT 0,
  avatar TEXT NOT NULL DEFAULT '',
  moved_from TEXT NOT NULL DEFAULT ''
);

-- Which devices' fingerprints the Signal sender takes, beside which approve
-- in Jevons, when the two differ or the sender's list changed (outbound.go,
-- approversView). installed and wanted are JSON lists of {name, key}, key
-- being the SHA-256 of the device's key, which the device's own app shows
-- too; extra is the devices that still approve at the sender and no longer
-- in Jevons, missing the reverse. notice is what changed at the sender
-- since the owner last looked (answered with decision seen and rev
-- notice_rev). subject, prompt, detail and detail_digest are what this
-- device's own challenge must hold to make the sender's list the wanted one
-- (action signal-approvers), '' when no device approves there yet: the
-- first list is installed at the Mac. can_approve is 1 when this device's
-- key approves at the sender. A list with a device in missing is signed
-- here and finished at the Mac (`jevons outbound install-approvers`): the
-- sender lets a key in only at a terminal. pending says that such a list
-- was signed and waits there. One row, pk 1, on a device enrolled to
-- approve; none when the lists agree and nothing changed. The service is
-- the only writer.
CREATE TABLE outbound_approvers (
  pk INTEGER PRIMARY KEY,
  installed TEXT NOT NULL DEFAULT '[]',
  wanted TEXT NOT NULL DEFAULT '[]',
  extra TEXT NOT NULL DEFAULT '[]',
  missing TEXT NOT NULL DEFAULT '[]',
  notice TEXT NOT NULL DEFAULT '',
  notice_rev INTEGER NOT NULL DEFAULT 0,
  problem TEXT NOT NULL DEFAULT '',
  pending TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  prompt TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  detail_digest TEXT NOT NULL DEFAULT '',
  can_approve INTEGER NOT NULL DEFAULT 0,
  topic_id TEXT NOT NULL DEFAULT ''
);

-- Why this device's answer on outbound message or person id was not taken,
-- in the owner's words. The service is the only writer.
CREATE TABLE outbound_result (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  problem TEXT NOT NULL
);

-- A warning that who approves changed, as this device may dismiss it
-- (stepup.go, dismiss): subject and prompt are what the pad's own challenge
-- for the Dismiss must hold (action dismiss-warning), which the host shows
-- and signs after a fingerprint. cannot is why this device's fingerprint
-- does not dismiss it, '' when it does. The warning's own words are its
-- topic's (context:stepup/key-<id>). The row goes when the warning is
-- dismissed. The service is the only writer.
CREATE TABLE step_up_warning (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  subject TEXT NOT NULL,
  prompt TEXT NOT NULL,
  cannot TEXT NOT NULL DEFAULT ''
);

-- The Mac has read this pad's record of a drive (the pad's wake_drive and
-- wake_stretch rows, `jevons pad heard`): the pad deletes the words at
-- forget_at. The service is the only writer.
CREATE TABLE wake_drive_read (
  pk INTEGER PRIMARY KEY,
  drive TEXT NOT NULL UNIQUE,
  forget_at INTEGER NOT NULL
);

-- A scheduled or immediate Jevons software call for this pad.
CREATE TABLE owner_call (
  pk INTEGER PRIMARY KEY,
  call_id TEXT NOT NULL UNIQUE,
  reason TEXT NOT NULL,
  address TEXT NOT NULL,
  scheduled_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('scheduled', 'ringing', 'answered', 'in_call', 'ended', 'declined', 'missed')),
  missed_shown INTEGER NOT NULL DEFAULT 0,
  -- alert speaks and hangs up, ask takes one confirmed answer, talk is an
  -- open conversation (owner_call.go).
  mode TEXT NOT NULL DEFAULT 'talk',
  -- Only critical rings through Do Not Disturb.
  urgency TEXT NOT NULL DEFAULT 'normal',
  -- An ask's expected answers, as a JSON list. Its question is reason.
  expected TEXT NOT NULL DEFAULT '',
  -- How an ask ended: confirmed, unclear, dnd or ''. An answer here is
  -- advice to the Overseer and approves nothing.
  outcome TEXT NOT NULL DEFAULT '',
  answer TEXT NOT NULL DEFAULT '',
  -- 1 once a missed or unclear ask is a topic card, 2 once that card is gone.
  carded INTEGER NOT NULL DEFAULT 0
);
