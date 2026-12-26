-- Commentary sources use their full bundle id, including any dev suffix.
-- A NULL thread inherits the config default. An empty thread unbinds it.
CREATE TABLE commentary_source (
    pk INTEGER PRIMARY KEY,
    bundle TEXT NOT NULL UNIQUE,
    thread TEXT,
    missing_thread TEXT NOT NULL DEFAULT '',
    discovered_day TEXT NOT NULL DEFAULT '',
    arrived INTEGER NOT NULL DEFAULT 0
);

-- One local allowance for unattended Overseer arrivals, across restarts.
CREATE TABLE commentary_arrival_budget (
    pk INTEGER PRIMARY KEY CHECK (pk = 1),
    utc_day TEXT NOT NULL,
    used INTEGER NOT NULL,
    last_ms INTEGER NOT NULL
);
