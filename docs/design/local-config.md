# Local config: rows, watched

The owner's design (2026-12-24): all local config uses sqlpipe as its
source of truth, not just as a copy. The app changes its own config by
writing rows, and whatever cares about a row has a subscription on it and
is told at once. The flow is wholly local: nothing waits for the Mac.
The same tables sync to the service one way, so the Mac can read what any
device's Settings holds at any time, screen open or not.

This note says how that is built. `docs/sqlpipe-model.md` holds the wider
fact model it sits in.

## The rule

1. **A setting's value is its row.** Nothing else holds it: no host
   preference, no file, no Luau variable that outlives a read. What a
   module keeps in memory is a memo of the last answer to a question asked
   of the rows, dropped at every write.
2. **A change is a write to the row,** made on the device, in force when
   the write returns. No request, no acknowledgement, no wait.
3. **Whoever shows or uses a fact watches it.** A watch is a subscription
   to a query (`facts.watch(sql, fn)`): `fn` gets the rows soon after, and
   again whenever they change, whoever changed them. Nobody who writes a
   row tells anybody.
4. **A watch lasts as long as its interest.** A screen watches while it is
   up and stops when it goes (`facts.unwatch`). A part that needs a fact
   for the life of the app (the voice engine's pause, the layout's
   handedness) keeps one standing watch.
5. **A credential is never a row.** The pairing token, voice keys and the
   fingerprint key stay in the host's keystore. Only that a key is
   enrolled is said.

This is the rule for every device fact, not only Settings: `facts.watch`
takes any query over the device's own tables.

## Schema

All in the device's own database, which the pad masters.

| Table | Key | Holds |
|---|---|---|
| `setting` | `name` (UNIQUE beside the rowid) | One row a setting the owner has chosen: `value` (JSON), `at` (ms, when chosen). No row: the default stands. Unchanged by this work. |
| `setting_known` | `name` | One row a setting this bundle has: `scope` (`device` or `global`), `section` and `title` as Settings shows it (`''`: not shown), `fallback` (JSON: the value with no row). Written at every start, only where it differs. |
| `setting_removal` | `(source, key)` | A dated removal of a remembered row. Unchanged. |
| `ears`, `output_mute`, `voice_check`, `car_flag`, `car_override`, `location_person`, `inverter_module` | their own | Config with a shape of its own. Unchanged. |

The device's id is not a column: the database is the device's, and the
service holds one replica per device. A global setting is keyed by its
name alone in the service's `remembered` store (`device = ''`).

In the device's chat database, which the service masters:

| Table | Key | Holds |
|---|---|---|
| `voice_settings`, `remembered` | as before | The owner's global choices and what this kind of device chose before, for the pad to take into its own rows. Unchanged. |
| `setting_received` | one row | `latest_at` (the newest `at` on the device's setting rows as the service read them), `settings` (how many), `received_at`. Diagnosis only. |

## Sync direction

sqlpipe gives direction by database, not by table: a database has one
master and its replicas only read. So there was nothing to add to sqlpipe.

- **Device database: out only.** The pad writes, the service reads. Every
  table above the line syncs this way, device-local and global alike.
- **Chat database: in only.** The service writes, the pad reads.
- **A global setting goes round by state, not by message.** The pad writes
  its `setting` row. The service adopts the row when it is later than the
  choice it holds (`takeVoiceSettings`) and writes the result to every
  device's chat database (`voice_settings`). Each pad takes a value later
  than its own into its own `setting` row (`voice.luau`,
  `apply_settings`), where its watchers hear of it like any other write.
  Each choice has its own time; the later wins; no pad writes another's
  rows.
- **A device-local setting** leaves the device only to be read, and to be
  given back to a wiped pad paired again under the same name
  (`remembered`, by pairing name).

## Subscriptions

sqlpipe already had the engine: a query watch over a SQLite connection
(`sqlpipe_query_watch_*`), which tracks changes with a session, knows
which tables each query reads and suppresses a result that has not
changed. The hosts did not offer it to Luau. Each now adds one primitive
pair, and nothing else:

- `host.device_watch(sql, fn) -> token`: `fn(rows)` soon, and at every
  change to the rows; `fn(nil, why)` once if it cannot be watched.
- `host.device_unwatch(token)`.
- Capability `device_watch`.

The watch is on the connection that writes (Android: the writer thread's;
iOS: the one connection), so a write by the module, by the host or by a
remembered choice put back is seen alike. The statement is first prepared
under the module's read scope (`PadSQL.h`): a module can watch only what
it may query. Notification runs after each write, before the writer goes
on, so the callback reaches Luau before the next frame. A database opened
again over a new table subscribes every watch again. A bundle's watches
end when it is replaced.

`facts.watch` is the only caller. On a host without the capability (an app
not yet updated) it keeps the watch itself: after each write through
`facts.exec` that names one of the query's tables, it asks again and calls
`fn` if the answer differs. Same API, same behaviour for the bundle's own
writes, so a new bundle works on an old app.

Lifecycle, as built:

- **Standing:** `facts.luau` watches `SELECT name, value FROM setting` for
  the life of the bundle. Its answer is the memo `facts.setting` reads, and
  `facts.on_settings` tells parts that keep something made from a setting.
- **Settings sheet:** `settings.shown(up)` is called from `app.view` with
  whether the sheet is up. Going up starts six watches (the setting rows,
  ears, output mute, voice check, car flags, car override); going away ends
  them. Wherever `S.settings` is cleared, the next view ends them: there is
  one place, not one per way out.

Cost: one extra session on the writer's connection, and a re-run of the
few watched queries after a write that touches their tables. A watch with
unchanged rows calls nothing. Sync traffic is unchanged by a watch;
`setting_known` adds about fifteen small rows once per bundle change, and
`setting_received` one row per settings change.

## Migration

Run at every start by `settings.luau`, and safe to run any number of times:

1. `setting` rows are left exactly as they are. They were already the
   truth for every setting an owner could change.
2. For each catalogue entry with an old host preference: if the setting has
   no row, the preference's value is written as its row, read back, and
   only then is the preference deleted. If it has a row, the row stands
   (it is the later) and the stale preference is deleted. A preference
   that cannot be moved stays, is still read, and is tried again next
   start.
3. `setting_known` is written where it differs from the catalogue.

Deleting the preference closes a real hole: a setting whose row was
removed used to come back from the stale preference.

## Failure

- A row that cannot be written: the choice holds in memory until the app
  restarts, `client.error` is logged, and Settings shows a "Settings
  storage" section saying so.
- A preference that cannot be moved: the same section; the value is not
  lost.
- A watch the host cannot keep: logged once, and kept in Luau instead.
- A watcher that throws: logged once per query; other watchers still run.
- The Mac's copy behind: `jevons pad settings` prints when the service
  last received the rows and the newest setting time it has.

## Reading it on the Mac

`jevons pad settings DEVICE` (id or pairing name) prints every setting the
device's bundle has, its scope, its value, whether that is a choice or the
default, and when it was chosen; then the config tables; then facts of the
device. `jevons pad settings` prints the global settings as the service
holds them. `--json` on either. Both read files the service writes when
the rows change (`padsettings-<digest>.json`, `settings-global.json`), so
they answer with the device asleep or the service stopped.

## The list

Global (the same on every device):

| Row name | What it is |
|---|---|
| `jevonsVoiceRecognition` | Where speech is recognised |
| `jevonsVoiceFallback` | What happens when the hosted recogniser fails |
| `jevonsVoicePause` | The pause that sends a dictated message |
| `jevonsHandsFreeQuiet` | How much quiet ends hands-free |
| `jevonsVoiceCue` | The sound when listening starts and a message is sent |
| `jevonsVoiceSource` | Where the reply voice comes from |
| `jevonsVoiceHosted` | Which hosted reply voice |
| (tables) | People a location can be shared with, inverter modules, cars, learned words, the owner's voice pitch, a voice budget raise |

Device (this device's alone):

| Row name | What it is |
|---|---|
| `device_voice` | The device's own reply voice |
| `mute_media` | Listening also mutes media sound (Android) |
| `left_handed` | Left-handed layout |
| `jevonsHandsFree` | Hands-free mode as it was left |
| `barge_in` | The owner may break in on a spoken reply |
| `jevonsVoiceMicOverBluetooth` | The microphone stays open through replies over Bluetooth |
| `jevonsVoiceMicRaw` | The microphone without echo cancelling |
| `notification_permission_asked` | The owner was asked to allow notifications |
| (tables) | Always listening, reply voice muted, the voice check, car mode entered or left by hand |

Never leaves the device: the pairing token, voice keys, the fingerprint
key (host keystore), a car's hardware address (only a keyed hash is a
row), the install id.

Not config, and left where it is: the bundle cache, the APK being
installed, the busy marker, and Android's note of which sound streams the
app muted (read before any database opens, to give them back after a
crash).

## Not done here

- The sheet's sections that have tables of their own (ears, the voice
  check, cars) still read through their modules' own code. The sheet's
  watches redraw it when those rows change; the modules were another
  worker's at the time.
- `remembered` is keyed by pairing name, so two devices paired under one
  name share device-local settings. That predates this work.
