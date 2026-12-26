-- Where the owner is (presence.go, docs/design/presence.md). A context is a
-- place or situation the owner can be in: 'mac' (at this Mac's keyboard),
-- and in time 'car:<car>', 'driving', 'home', 'work', 'work_parking'.
--
-- These two tables are the service's presence store (presence.db), where
-- every part of the service reads them and subscribes to them, and they are
-- copied as they stand into every pad's chat database.

-- presence_fact is what one source sees of one context. state is present,
-- away or unknown; since is when that began (ms); confidence is 0 to 1;
-- signal is what the source saw (for mac_input: input, idle, locked,
-- display_off, unreadable). A source writes only its own rows.
CREATE TABLE presence_fact (
  pk INTEGER PRIMARY KEY,
  context TEXT NOT NULL,
  source TEXT NOT NULL,
  state TEXT NOT NULL,
  since INTEGER NOT NULL,
  confidence REAL NOT NULL,
  signal TEXT NOT NULL DEFAULT '',
  expires INTEGER NOT NULL DEFAULT 0,
  UNIQUE (context, source)
);

-- presence is each context's state as the resolver derives it from the
-- facts (resolvePresence), and the source of the fact it rests on. It is
-- what a consumer reads: a topic that needs the owner somewhere
-- (topic.needs_presence) is snoozed while that context's row says away.
CREATE TABLE presence (
  pk INTEGER PRIMARY KEY,
  context TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL,
  since INTEGER NOT NULL,
  source TEXT NOT NULL,
  confidence REAL NOT NULL,
  expires INTEGER NOT NULL DEFAULT 0
);
