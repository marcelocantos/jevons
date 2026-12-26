-- Holds (holds.go, docs/design/holds.md): what keeps a card asleep, in
-- words. The engine in the service's store derives these two tables from
-- the cards' requests (wake_when) and one standing question for each kind
-- of condition; they are copied as they stand into every pad's chat
-- database. A pad reads no kind: a card is asleep while it has a hold whose
-- until is 0 or still ahead, and the rows say why in their own words.

-- hold is one condition keeping one card asleep. reason is what it waits
-- for ("until you're at the Mac"); back is what to say once that has
-- happened ("you're at the Mac"); since is when the hold began (ms); until
-- is a deadline at which it ends whatever the facts say (ms), or 0 for
-- none; waits_for is the other card it waits for, or '' when it waits for
-- no card. kind and arg name the request (wake_when), and asked is when
-- that request was made: they are the row's identity, and no pad reads them.
CREATE TABLE hold (
  pk INTEGER PRIMARY KEY,
  topic TEXT NOT NULL,
  kind TEXT NOT NULL,
  arg TEXT NOT NULL,
  reason TEXT NOT NULL,
  back TEXT NOT NULL DEFAULT '',
  since INTEGER NOT NULL,
  until INTEGER NOT NULL DEFAULT 0,
  waits_for TEXT NOT NULL DEFAULT '',
  asked INTEGER NOT NULL DEFAULT 0,
  UNIQUE (topic, kind, arg)
);

-- hold_lifted is a hold that ended because what it waited for happened: why
-- the card is back (back, the hold's own words) and when (at, ms). A hold
-- that was only withdrawn (the owner woke the card, the request was taken
-- off it) leaves no row here. The row goes when the same request holds the
-- card again, and with the card.
CREATE TABLE hold_lifted (
  pk INTEGER PRIMARY KEY,
  topic TEXT NOT NULL,
  kind TEXT NOT NULL,
  arg TEXT NOT NULL,
  back TEXT NOT NULL,
  at INTEGER NOT NULL,
  asked INTEGER NOT NULL DEFAULT 0,
  -- kept is 1 when the request went in the same breath as its condition
  -- was met (the Overseer's script takes a met dependency off the card as
  -- it finishes the other one): the row then outlives its request.
  kept INTEGER NOT NULL DEFAULT 0,
  UNIQUE (topic, kind, arg)
);
-- Older shell completions used the fence number. Keep reading them.
CREATE TABLE terminal_completion (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  n INTEGER NOT NULL,
  hash TEXT NOT NULL,
  UNIQUE (topic_id, part, n, hash)
);
-- Shell completions from the Mac, independent of any pad's request history.
CREATE TABLE terminal_block_completion (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  hash TEXT NOT NULL,
  occurrence INTEGER NOT NULL CHECK (occurrence > 0),
  UNIQUE (topic_id, part, hash, occurrence)
);
