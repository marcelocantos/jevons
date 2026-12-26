-- Everything the cars have said, one row per value, kept for good
-- (carhistory.go, docs/design/tesla.md "History"). car-history.db is this
-- Mac's own: it holds places, no pad is ever given a row of it, and nothing
-- replicates it.
CREATE TABLE car_reading (
  pk INTEGER PRIMARY KEY,
  -- The car's id as the pads know it (carKey.id), never its VIN.
  car TEXT NOT NULL,
  -- Tesla's field name, or "vehicle.connected" and "vehicle.seen" for what
  -- the receiver says of the car.
  field TEXT NOT NULL,
  -- As in the feed: string, int, float, bool, location, enum or invalid
  -- (the car saying the field has no value now).
  kind TEXT NOT NULL,
  value TEXT NOT NULL,
  -- The car's own time for the value (unix ms).
  at INTEGER NOT NULL,
  -- When this Mac wrote it down (unix ms). Well after at when the Mac was
  -- away: values between the two may be missing.
  heard INTEGER NOT NULL,
  UNIQUE (car, field, at)
);
