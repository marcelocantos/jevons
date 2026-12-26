# Home-screen usage widget (Android)

A native host surface, kept small: a launcher draws it, so no Luau module can. It shows what the
pad's own usage meter shows (`usage.luau`): one column per provider, one upright bar per allowance
window, the pace chevron beside each bar.

It ports the old app's widget (`com.canticode.jevons_mobile`, `worker/widget-stale-marker`) onto
`com.canticode.jevons`, with its latest behaviour, and replaces its data path.

## Data: the pad's replica, nothing else

The widget reads `usage_limit_source`, `usage_limit_backend` and `usage_limit` from the pad's
database, which the app already syncs over sqlpipe (`no_backup/jevons-device.db`, `UsageReplica`),
read-only, for the length of one query. It is WAL, so reading beside the app's own handles blocks
nothing. It is opened with the app's own SQLite, never Android's: two libraries with one file open in
a process drop each other's locks.

It therefore has no credential, no network path and no store of its own. The old widget's cookie,
cockpit URL and cached payload in the device database are gone. What outlives the replica is what
Android keeps of the last rendering (the launcher holds the `RemoteViews`) and one memory-only copy
of the last drawn view, used to skip a redraw that would change nothing.

## What it says

`UsageView` decides, from the replica alone:

| replica | header | bars |
|---|---|---|
| no usage rows yet | `Open Jevons to sync usage` | none |
| a reading | `Jevons usage` | the served bands |
| meter starting (`problem` "Usage meter starting.", or `pending`) | `Jevons usage · meter starting · last reading Nm old` | the stored reading, dimmed |
| replay failed (`problem` "Usage meter cannot start: …") | `Jevons usage · meter cannot start · last reading Nm old` | the stored reading, dimmed |
| other outage ("Usage feed unavailable.") | `Jevons usage · feed unavailable · last reading Nm old` | the stored reading, dimmed |
| the replica exists and cannot be read | `Jevons usage · cannot read usage — retrying` | the last drawn rows |

A **starting** meter replays its history and serves its previous run's snapshot, dated when it was
computed and marked `starting`. The service (`planusage.go`) does not take that as a reading: it
records the problem beside the rows it already holds, so the stored reading is never overwritten.
The widget only has to say so. The words are the contract between `planusage.go` and
`UsageView.PROBLEM_*`; `UsageViewTest.theProblemWordsAreTheServices` holds them together.

A stale bar (the served `stale` flag, the served `stale_at` deadline reached by this clock, or a lost
feed) draws its band colour at half strength and **keeps its pace chevron and its minimum fill**:
pace follows the clock, not the reading. The chevron sits at the point of the served `pace_line` at
the device's clock (`UsageRows.paceAt`, the same reading as `usage.luau pace_at`).

## When it redraws

- Each chat sync that changed the replica (`ChatSync.finish` → `UsageWidget.chatChanged`), at most
  once per 20 s however many changes arrive, and never while no widget is placed. The app syncs in
  front, behind, and when woken by the closed-app push (`SyncWake`).
- A periodic job every 15 minutes (`UsageWidgetJob`, persisted): ages, the stale deadline and the
  chevron move with the clock. If the app has no session keeping the replica current it syncs once
  first, through the same path as the push wake (`JevonsApp.syncOnce`).
- Placement, resize, fold/unfold and an APK update.

A replica that exists but cannot be read asks the scheduler to run the job again with exponential
backoff (5 min base). The widget says so in the meantime.

## Layout

One `RemoteViews` per size the host reports (`OPTION_APPWIDGET_SIZES`), so a foldable's outer and
inner screens each get bars sized to the space they have. Tapping opens Jevons.

Not carried over from the old widget: the per-instance badge and accent colour (the replica does not
carry them; the provider's name sits under its mark instead).

## Checks

- JVM: `UsageRowsTest`, `UsageViewTest`, `UsageWidgetDeclarationsTest` (`make -C android test`).
- Service: `TestPlanUsageStartingMeterIsAProblemNotAReading`,
  `TestPlanUsageCollectorReportsStartingThenRecovers`.
- Emulator: `cv -d usage-widget-android-lab` (`scripts/android_usage_widget_journey.py`) places the
  widget through the launcher's picker and watches it follow a reading, a starting meter, a failed
  replay and the meter's return. `RemoteViews` cannot be applied in a JVM test; the launcher is the
  oracle.
