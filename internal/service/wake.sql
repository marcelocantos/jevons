-- What the hold engine reads (holds.go, docs/design/holds.md). These tables
-- are in the service's store only (presence.db); the holds they yield
-- (hold.sql) are what a pad is given.

-- card is each card on the board as the conditions need it: its name in
-- words, whether it is resolved (done, or dismissed by the owner; a card
-- that is gone has no row), whether it is the one the owner has open, and
-- when the owner last put it away or woke it (acted, ms, or 0). The topic
-- feed writes it (topicFeed.publish).
CREATE TABLE card (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  resolved INTEGER NOT NULL DEFAULT 0,
  open INTEGER NOT NULL DEFAULT 0,
  acted INTEGER NOT NULL DEFAULT 0
);

-- wake_when is a card's request: keep it asleep while the condition of
-- this kind holds for this argument. asker is who asked ('overseer' for the
-- topic file, 'owner' for a snooze made on a pad); until is a deadline at
-- which the request stops holding the card whatever the facts say (ms, 0
-- for none); asked is when it was made (ms, 0 when the file does not say);
-- ended is '' while it stands, and otherwise why it no longer asks
-- ('woken by the owner'). The topic feed writes it; nothing else does.
CREATE TABLE wake_when (
  pk INTEGER PRIMARY KEY,
  topic TEXT NOT NULL,
  kind TEXT NOT NULL,
  arg TEXT NOT NULL,
  asker TEXT NOT NULL DEFAULT '',
  until INTEGER NOT NULL DEFAULT 0,
  asked INTEGER NOT NULL DEFAULT 0,
  ended TEXT NOT NULL DEFAULT '',
  UNIQUE (topic, kind, arg)
);

-- wake_kind is each kind of condition the service has registered: the
-- subsystem that owns its facts, its standing question as the engine runs
-- it, and, while the question cannot be prepared or run, the problem and
-- when it began (ms). A kind with a problem holds nothing.
CREATE TABLE wake_kind (
  pk INTEGER PRIMARY KEY,
  kind TEXT NOT NULL UNIQUE,
  owner TEXT NOT NULL,
  question TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT '',
  problem_since INTEGER NOT NULL DEFAULT 0
);
