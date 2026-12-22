-- sqlpipe requires an integer rowid. Never delete a notice or move its key.
CREATE TABLE notice (
  pk INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  notice_key TEXT NOT NULL,
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  action TEXT NOT NULL,
  severity TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
  raised_at INTEGER NOT NULL,
  cleared_at INTEGER,
  UNIQUE (source, notice_key)
);
