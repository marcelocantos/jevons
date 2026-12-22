-- An agent's applet (applets.go, docs/design/applets.md): a small Luau
-- program the pad runs in a sandbox of its own, kept by name in the
-- service's library (applets.db) and copied into every chat master. The
-- service is the only writer. The row is the agent's whole wish for the
-- applet, latest wins: no queue, no acks.
-- name is NAME, or NAME/RUN for one of several runs of NAME at once, which
-- has its own row while it runs and NAME's source.
--   running   1 while the agent wants it running on the pads (headless).
--   state     the agent's desired state, a JSON object the applet reads.
--   state_at  when state last changed (Unix ms, the service's clock).
--   started_at when the agent last started it (0: before this was kept). The
--             owner can stop one on a pad (applet_status.stopped); a later
--             start runs it again.
--   shown_at  when the agent last asked for its sheet to pop up (0: never).
--   hidden_at when the agent last put the sheet away.
-- In a chat master, running and shown_at are 0 when the agent aimed the
-- applet at another device. Rowids never move; a removed applet's row goes.
CREATE TABLE applet (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  about TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL,
  hash TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  running INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT '{}',
  state_at INTEGER NOT NULL DEFAULT 0,
  shown_at INTEGER NOT NULL DEFAULT 0,
  hidden_at INTEGER NOT NULL DEFAULT 0,
  device TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0
);
