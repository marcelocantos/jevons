-- Private per paired device name. The owner database is authoritative,
-- the chat master carries that device's projection. An epoch is the
-- owner's last erasure, including after the observing phone was wiped.
CREATE TABLE practice_fact (
  pk INTEGER PRIMARY KEY,
  device TEXT NOT NULL,
  kind TEXT NOT NULL,
  name TEXT NOT NULL,
  epoch INTEGER NOT NULL,
  at INTEGER NOT NULL,
  value TEXT NOT NULL,
  UNIQUE(device, kind, name)
);
