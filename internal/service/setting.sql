-- The service's own settings, one row a setting, in the service's store
-- (presence.db). Not copied to pads.
--
-- car_warn_below: a car's low-charge card is raised at or below this
-- percentage (carlow.go); 30 when there is no row.
-- car_sample_at: the newest "try the low-charge card" tap already answered.
-- car_plan_card: the "plug this car in" card as raised (carplan.go).
-- car_plan_dismissed: when it was last dismissed and whether it was urgent.
-- car_plan_try_at: the newest car/plan preview tap already answered.
-- car_signals_shown: the projection the free-limit card says (carsignals.go).
CREATE TABLE service_setting (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  value TEXT NOT NULL
);
