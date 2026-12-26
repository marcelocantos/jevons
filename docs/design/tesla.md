# The owner's car, from Tesla's own API

The owner chose Tesla's Fleet API over third-party services (2026-12-23):
the car's trip and battery reach Jevons with nothing in between but the
owner's own Fly app. Research: `~/work/research/2026-12-23-tesla-api/report.md`.

## What Jevons gets

While the owner drives: the nav destination, minutes and distance to
arrival, the traffic delay, and the battery expected at arrival. Any
time: state of charge, range, the detailed charge state, time to full and
the charge limit. A notice when a car runs low. Sending places to the
car's nav comes later (below).

## The path

```
car ─mTLS─▶ issuepipe on Fly (car.db, sqlpipe master)
                 │ POST /v1/pipe/car, bearer token, long poll
                 ▼
         Jevons service on the Mac (car-replica.db, the one replica)
                 │ chat database rows (car_vehicle, car_fact, car_source)
                 ▼
               pads (tesla.luau)
```

- **issuepipe** (the owner's GitHub-webhook app on Fly; its `docs/tesla.md`)
  terminates the car's mutual TLS itself, on a raw TCP port, and keeps each
  field's latest value as a row keyed by VIN and field.
- **The Mac** follows that master over HTTPS as a sqlpipe replica
  (`teslacar.go`, `followCar`). A request with nothing to say waits up to
  25 s on the server, so a change arrives within a second without polling
  every second. The token is in the login keychain (service
  `com.canticode.jevons.tesla`, account `car-pipe`); `jevons.json` names the
  origin (`tesla_pipe`). No tailnet path is involved: the Mac dials out.
- **The pads** get only what they use, as chat-database facts keyed by the
  car's id and Tesla's field name. The car's id is an HMAC-SHA256 of the VIN
  under a random 32-byte key made on first use and kept on the Mac
  (`car-id.key`, 0600, in the service's private directory), so the id
  cannot be computed from a VIN, or checked against a guessed one, by
  anyone who holds a pad's database. A field the car reports as having no
  value (no destination set) is a row of kind `invalid`, so "no
  destination" is a fact, not a gap.
- **Exactly what reaches the pads.** The car's name, its gear, the
  destination's *name*, the minutes and miles to arrival, the traffic delay,
  the battery expected at arrival, state of charge, battery level, range,
  the detailed charge state, time to full and the charge limit. The pads are
  the owner's own devices, and the spoken answer needs the destination's
  name ("Home in 12 minutes"). **No coordinates reach a pad, and neither
  does the VIN.** The rule is structural: every row of kind `location` (the
  car's position, the destination's coordinates) is dropped when the
  Mac reads its replica, whatever its field name, and a field not on the
  allow-list in `teslacar.go` (`carPadFields`) is never copied. The rows
  are also input from outside the Mac: a row with an unknown kind, a value
  over 256 bytes or with control characters, a number that is not a finite
  number, or a car beyond the first eight is left out. The pads' tables
  mirror the feed: a car or field the feed no longer holds is deleted from
  them.
- **When the feed fails**, the last facts stay and `car_source.problem`
  says so; the spoken answer adds how long ago the car was last heard.
- **One follower at a time.** `car.db` has one queue of changes, so the
  feed serves one follower (the Mac's process, which names itself in an
  `X-Follower` header) at a time; a second one holding the token is refused
  with HTTP 409 and the refusal is logged, not served half of the changes.
  Every way the Mac's round can fail (transport, a message the replica
  refuses, an error state) waits a doubling backoff, 2 s to 2 min, before
  starting again.
- **A low car** raises the one car notice (`notice:car/<id>/low`, warning;
  `carlow.go`): the battery is at or below the level (30%, above the 20%
  where the car starts limiting features), nothing is plugged in and it is
  not in a driving gear. No fact says a car is at home yet, so parked stands
  for that. It works from the facts as they are, so a car already low at a
  restart is warned about. It clears when the car is plugged in, or is 3
  points above the level. The level is the row `car_warn_below` of
  `service_setting` in `presence.db`. Its words change only when the battery
  falls, or rises 2 points, so a dismissal holds and a jittering reading
  does not notify again. The link `car/low` raises a sample.
- Nothing else about a car is a notice: finishing charging asks nothing of
  the owner (a card for it was removed, 2026-12-25). The battery level is
  data, asked about in conversation.

## History

Neither `car.db` nor the replica keeps a past: a new value replaces the old
one. So the service writes every value it is sent into `car-history.db`
(`car_reading`, `carhistory.go`): every field, unfiltered and append-only,
with the car's time and the Mac's, from the replica's changes rather than its
state, so no value in a reply is passed over. It is never thinned or expired.

- **It stays on this Mac.** It holds places. No pad is given a row of it and
  nothing replicates it; anything a pad is told is worked out from it first.
- **What it misses.** The relay appends every value to `car.db`'s `reading`
  table (the newest 60,000 rows, more than a day of both cars at their
  busiest), and the Mac writes those down when it comes back. Away longer
  than that holds, only the newest rows and the last values are caught up.
- **If it cannot be written**, a notice says so and it is tried again at the
  next value.

## Which car to plug in

Two cars share one charger, at home. `chargeplan` learns each car's days from
`car_reading` (charge, charge port and the car's own "at home"; no places),
and needs 14 whole days of a car before it advises on it. `carplan.go` runs
it at each change and every minute, writes `car_plan` for the pads, and keeps
one card: what to plug in, why, and what can wait. It appears when a car is
home and unplugged and the time to plug in has come; it goes when the car is
plugged in, leaves or no longer needs it. Dismiss holds until the next day
(04:00), unless it becomes urgent. It is not newly raised from 23:00 to 07:00
unless urgent. While it shows, the low-charge card says nothing of the cars it
speaks for. `[[car/plan]]` shows what it would say now.

## Tesla's free signals

1.5 million signals a month are free. `carsignals.go` projects the month from
`car_reading` (the last seven days, or what there is, at least one) and raises
a card past 80%. It never changes a billing limit.

## On the pad

`tesla.luau` reads the rows; `voicecmd.luau` has one template: "trip
status", "car status", "how long to go", "how far to go", "will I make
it". The answer comes first: "Home in 12 minutes, 8 km, 3 minutes of it
traffic. You'll arrive with 41% battery." With no trip it gives charge and
range. Distances are in kilometres (Tesla sends miles). The command is
offered only once a car has reported. Car mode's screen is unchanged:
nothing to read while driving.

## Keys and secrets

| Secret | Kept in | Used by |
|---|---|---|
| Fleet API private key (prime256v1) | login keychain, service `com.tesla.auth`, account `vehicleCommandKey.jevons-fleet` (made by Tesla's `tesla-keygen`, never on disk) | `tesla-http-proxy` on the Mac, to sign commands and the telemetry config |
| Its public key | issuepipe, `/.well-known/appspecific/com.tesla.3p.public-key.pem` | Tesla, at registration and pairing |
| Telemetry server key and certificate | login keychain, `com.marcelocantos.issuepipe.tesla` / `telemetry-key`, `telemetry-cert`; Fly secrets | issuepipe's listener |
| Car pipe token | login keychain, `com.canticode.jevons.tesla` / `car-pipe`; Fly secret `JEVONS_CAR_TOKEN` | this service, issuepipe |
| Allowed VINs | login keychain, `com.marcelocantos.issuepipe.tesla` / `vins`; Fly secret `TESLA_VINS` | issuepipe |
| OAuth refresh token (later) | login keychain | the Mac's Fleet API calls |

The private key is not a Fly secret: nothing on Fly signs anything.

## A car left on an old config

Tesla holds a car's config until the car takes it (`synced`), and nothing
the car sends says it has not: on 2026-12-26 one car sent 16 fields against
the other's 234, its new config still untaken 100 minutes after it was sent,
while online. Sending it again was taken within a minute. So while a car is
connected the service runs `tesla-auth -reconcile` (hourly while a car lacks
the config, six-hourly otherwise), which sends it again to each online,
paired car that lacks it. A car still lacking it after a drive, or without
the paired key, raises a car card (`carconfig.go`). `tesla-auth -status`
prints what Tesla holds for each car. After changing the field list, copy
`deploy/fleet-telemetry-config.json` to `~/.local/share/tesla-auth/deploy/`.

## Polling, and a sleeping car

Telemetry carries the destination and ETA, so the trip needs no polling.
A sleeping car sends nothing; `car.db` keeps what it last said (charge at
sleep), and the answer says when that was. A later step can ask the Fleet
API from the Mac (`vehicle_data_cached`, which never wakes the car) when
the owner asks and the facts are old. Never a wake on its own initiative:
wakes are the expensive meter (US$0.02 each).

## Later

- Sending a place to the car's nav: `navigation_request` through
  `tesla-http-proxy` on the Mac, confirmed by voice first.
- Geofence and near-home rules can read the car's own ETA (Location and
  DestinationLocation are already in the Mac's replica).
