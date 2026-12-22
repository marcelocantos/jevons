# What moves under a finger on the Jevons pads

21 December 2026 · 🎯T1501 · Source snapshot 052acf438, including eba49cbab. The owner's observation is uneven topic scrolling on the Air 5 and smooth scrolling on the Fold. Neither was driven. Timings below distinguish the main-thread clock from actual presentation.

## Static trace

All statements in this section are deductions from the snapshot. Line numbers refer to that snapshot. Luau files are in internal/padmod/bundle, Java files in android/app/src/main/java/com/canticode/jevons, and Swift in ios/Jevons (Pad unless otherwise indicated). T counts topics, H all thread headers, M bubbles shown, B the bytes of their content, N view nodes and P the size of the whole view value including drawing ops and text. The two paths to pixels differ importantly.

**Motion alone.** The platform schedules input, scroll physics and view updates on its UI thread. Compositors can reuse retained content and move a clipped viewport. Neither host implements a compositor-only guarantee. A main-thread stall can miss a motion sample. The code does not repaint the entire app or ask Luau for every vertical step. Drawing ops are for individual marks, images and artwork. They are not a display list for the entire screen.

**An event that requests a view.** On both pads this can coincide with any motion. Even if the handler changes nothing, a pull runs jevons.luau:571–602, active.luau:86 and chat.luau:3187–3228,3348–3375,3564. The sheet steps topics and reactions, builds composer, transcript and strip. The bubble loop visits every shown message (chat.luau:2937–2965). Reply bubbles are already memoized by message and drawing inputs (chat.luau:2308–2315,2513–2538). Owner bubbles are built every time. Markdown parse results survive by text (markdown.luau:383–443,866), but node construction, copying strings and nested tables, table measurements on misses (535,616,753) and the bridge still cost work. Expect at least O(T + M + P) for an expanded screen, more for history, queries and rich text. P grows with B. A 64-message window does not bound B or H.

* **iOS.** PadRuntime.swift:125,361–368,400–421,503–534,594–609 runs on MainActor. An action, delivery with pull, or timer callback synchronously calls the VM. Luau/LuauVM.mm:147–190,313–314,672 makes Foundation arrays, dictionaries, strings and boxed values. ViewTree.swift:23–31,65–68,100–115 parses children and later field nodes. The host assigns a new published ChromeTree and sweeps secret fields. ContentView.swift:17–28 observes that tree. SwiftUI reconciles the hierarchy, then layouts and commits changed rendering. Stable IDs help preserve identity. There is no host equality check before publication, and no evidence that every unchanged pixel is repainted.
* **Android.** PadSession.java:394–407,444–467,1105–1121,1163–1167 calls the VM on main. android/app/src/main/cpp/vm.cpp:295–326 copies tables to ArrayList and LinkedHashMap. PadViews.java:565–576 serializes the full tree to JSON on main even to skip an identical result. Changed trees can rebuild the root (667–678), compare sheet outlines and rebind (1190,1244–1325,1562–1620). An identified scroll compares JSON of its contents, can detach and refill its column and keep identical identified child views (1832–1863). This saves some widget work after paying the full bridge and comparison cost. Android retains native Views across an ordinary scroll.
* **Competing events.** SceneModel.swift:142–173,196–212 requests sync every second when well, delivering on changes or initial attach. PadRuntime.swift:652–669,528–534 pulls after callbacks. Chat arms deadlines and a one-second beat during voice work (chat.luau:187,943–977). Usage refreshes at 30 s (usage.luau:33,202–209). The display link in PadRuntime.swift:613–620 is one-shot. The bundle uses next_frame for capture (chat.luau:3684–3691). An idle timer is not the scroll driver.

### Seven interactions

1. **Drag, release and coast through topics.** Luau packs rows at view time (topics.luau:2069–2194,2770–2800,2947–3155). The chevron toggles expansion (3550–3562). One font probe invalidates a width memo. All expanded rows and chips exist, including those behind the clip. The viewport shows two rows and part of the third. On iOS, ViewTree.swift:161–175 uses ScrollView and eager VStack/HStack. No offset binding or geometry callback on this path. Device/HostSurface.swift:148–158,901–952 tracks touches, hit-tests at start, end and once after 12 pt of movement, and gates delivery on a watch. On Android, PadViews.java:2516–2533 builds a plain ScrollView. Its listener (1867–1874) calls HostSurface.java:411–415, normally returning immediately. Reactions enable the pointer watch while a rail is open (reactions.luau:319–344,644,734–754). Dismissing it can cause an update. With the rail closed, no per-offset Luau, tree JSON, new chip tables, SQL or text measurement is commanded. Travel can still expose fresh layers. The retained population scales with T, the overdraw with visible marks and area.
2. **Read chat.** The transcript opts into following and sideways pan (chat.luau:3355–3373). iOS ViewTree.swift:1214–1277 collects a geometry preference per row in content coordinates plus viewport and moving end. Each changed preference sorts all row frames before ReaderAnchor compares and scans them (FollowBottom.swift:81 onward), potentially O(M log M) per offset even though only the end moved. It may correct a changed layout via scrollTo. Android PadViews.java:1959–1974,2045 saves an anchor from child positions and follows layout changes, with no preference sort. Sideways gesture reports are a separate event path on both (ViewTree.swift:1481–1519, PanScrollView.java:33–145, PadViews.java:2521–2524, chat.luau:3576–3613). They can pull full views at drag frequency. A vertical topic drag bypasses all of this reader logic.
3. **Open a chip.** A tap carries an ID (ViewTree.swift:1029–1047, PadViews.java:2298 onward, PadSession.java:452–463). jevons.luau:243–352 and chat.luau:3792 reach topics.luau:3739–3771. Finding a new selection scans the list, writes topic_pick and updates choice order (647–660,1397–1452). An existing selection can toggle without another pick. The strip folds on a new pick. The card sits over the transcript. Its options, Markdown and height depend on text length and width (2230,2362,2597,2732–2740). Rebuilding while open can measure the card again. A measurement crosses back synchronously with a subtree. Android constructs and measures temporary widgets (PadViews.java:159–210). SwiftUI creates a hosting controller, calls sizeThatFits and for named descendants may lay out an offscreen window and flush a transaction (Device/HostSurface.swift:855, ViewTree.swift:1558–1600). Simple text uses cheaper native paths (PadRuntime.swift:1005–1021, PadSession.java:1866–1880).
4. **Type.** iOS binding writes ahead locally then calls action with the whole string (ViewTree.swift:405–410, PadRuntime.swift:361–368,513–519). Android EditText posts the latest matching edit and can separately post selection (PadViews.java:2578–2602, PadSession.java:465–468). chat.luau:3614–3622 and turn.luau:2731 onward take over, compare and adjust the caret. compose.luau:79–87 upserts the draft. Work per accepted edit includes draft length, a synchronous device write and the common view path, even when every bubble and chip stayed the same. Keep local IME state and durable drafts independent of render batching.
5. **A reply arrives.** HTTP awaits off the UI thread. iOS resumes replica apply on MainActor (DaemonClient.swift:157, PadReplica.swift:146–189, SceneModel.swift:196–212). Android posts the exchange result back to main for receive (ChatSync.java:149,185, PadSession.java:1089–1092). jevons.luau:169–176 and chat_events.luau:76–81 call chat.luau:2177,1240–1342. On revision change, transcript.luau:25,157–235,256 onward reuses words by revision but may rebuild and sort H headers from the map on a single change, O(H log H), before taking the newest 64 and reconciling edits. compose.load and two assemble calls surround reconciliation. The view then transports even the old bubbles. Both readers must preserve a scrolled-up anchor.
6. **One unrelated replicated row.** A changed pull conveys state and sequence, not a changed-row subtree. The fast return in chat.luau:1306–1316 can skip the transcript read. Topics still check their replica (topics.luau:1296–1312), other consumers run and the host pulls a view. Reactions invalidate every sheet (reactions.luau:363) and read four sets (230–238). Location cleanup (liveloc.luau:518–523), staged pictures (turn.luau:868), usage (usage.luau:154) and machine status (machine.luau:113) also compete. Cost can grow with all reactions and staged picture bytes. No changed-row bound on this work.
7. **Rotate or fold.** ContentView.swift:42–45, SceneModel.swift:16–19 and Device/HostSurface.swift:384–393 publish changed geometry. Android SystemUi.java:39–76,115–181 also watches the hinge on the main executor. PadViews.java:928–939,374–401 keeps scroll and focus across recreation. chat_events.luau:85 has an empty on_screen, but both hosts still pull. Each distinct size may cause a new packing pass, text wrapping, card measurements, whole-tree transfer and native layout. Cache by actual width, scale, language and style. Do not retain stale frames across window changes.

### Graphics and blocking work

ViewTree.swift:634–678,788–815 uses a continuous rounded background and a separate inset stroke. A radius alone does not mask children. The state circle covers the chip edge and a Canvas paints its icon (1438–1441, DisplayList.swift:420–469). Overlap and translucent antialiasing blend pixels repeatedly. The overflowing scroll has the platform clip and an additional shape clip, while a fitting strip allows animation outside. The pre-052acf438 host applied a one-third-black shadow to every node, even at radius zero. At a partially covered edge a second dark copy can show through. 052acf438 chose clear for absent shadows. A clear modifier might be elided by SwiftUI. Only the renderer can determine actual layer count, intermediate surfaces, caching and fill cost. Explicit drawing shadows use drawLayer and a filter. Android uses a GradientDrawable and conditional elevation/outline clipping (PadViews.java:3146–3159,3707) and Canvas ops (DisplayList.java:172–218). A mark is not evidence of a full-screen redraw.

SQLite prepare, stepping, row conversion and synchronous writes can block (PadRuntime.swift:972–992, PadReplica.swift:208–243, DeviceSync.swift:193–205, PadSession.java:1853–1865, DeviceSync.java:92–104,143–165). iOS ImageCache.swift:56–114 decodes inline Base64 and constructs UIImage synchronously on a miss. It dispatches service loading to a detached task, then publishes generation. UIImage creation need not finish decompression. Android DisplayList.java:285–327 samples and decodes images on the media executor, posting results to main. Symbols and painting remain UI work. Logging has caller-side formatting/redaction and locking. iOS dispatches delivery back to main (Device/HostLog.swift:39–59,162–176). Android also appends through a synchronized journal (HostLog.java:222–244, LogJournal.java:105–122). None is required once per normal topic offset.

## Measured work before the display

* The standalone log at 21:44 Melbourne time contained no UiTiming, frame.total or slow-update entries. Voice latency is a different clock. PadSession.java:1060–1067 writes host journal batches into pad_log. The service's per-pad replica is in memory. internal/service/padfaults.go:36–62 and padvoice.go:33–50 forward selected events, excluding the host timing summaries. No owner pad was queried directly.
* PadViews.java:417–435,706 measures both windows on a HandlerThread. UiTiming.java:24–60,132–193 keeps the last 256 samples per stage for percentiles and all-window counts and maxima. It logs updates ≥50 ms with suppression and emits a summary on update after 60 s. It discards frame samples when no updates happened in the window. There is no per-gesture deadline count. iOS has no matching continuous frame logger.
* I ran the shipped Luau with the repository's in-memory SQLite test fixture. The initial two topics were joined by 23 more, plus 64 alternating messages including multiline Markdown. The test host approximates glyph width. At 744 pt the expanded strip had 8 rows, 213 typed nodes, 50 corner specifications, 25 drawings and **zero requested shadows**. The whole returned value had 551 typed objects and 80,514 bytes as compact JSON. At 384 dp the Android-equivalent fixture had 21 rows, 226 strip nodes and 564 total typed objects (82,419 bytes). These are structural counts, not native heap measurements or JSON on the iOS bridge.
* A repeat view at the same size in the fixture made 10 chat reads, 3 device reads, 1 device DELETE (no expired row necessary) and 1 text probe for the font sample. This includes three staged-picture queries. An edit added a device write. These are calls per pulled view, **not per scroll tick**. The 25-chip view had no reason to measure each title again.

The instrumented WebAssembly Luau bridge also counted work on 387b4904e with the same 744 pt scenario, virtual time frozen and measurement enabled before module load. Three runs gave the same counts. Steps include calls and loop edges. Bytes are allocation requests, not resident memory. These results exclude native layout, GPU and the time SQLite spends in the host. Each row follows the previous row. Selection folds the strip and changes which card is open, so absolute costs are not comparable across UI states.

| Interaction | Handler steps / allocated bytes | Following view steps / allocated bytes |
|---|---:|---:|
| Same expanded view | — | 15,475 / 267,995 |
| One-character edit | 179 / 2,442 | 14,959 / 253,846 |
| Pick plan7 | 176 / 1,155 | 8,538 / 141,577 |
| on_chat after one summary changed without a topic version bump | 2,939 / 165,810 | 8,562 / 142,521 |
| on_chat with one more reply | 3,466 / 158,430 | 8,961 / 157,129 |
| Width changes to 1024 | 56 / 512 | 14,840 / 294,861 |

The unversioned change exercises the notification path only. It does not model a service publication of a new topic version. The reply and row tests call on_chat against the test replica, not a network transport.

## Priorities from the trace

1. **Keep unchanged subtrees out of native layout.** Give the host a cheap, reliable equality decision at the strip, card, composer and identified message boundaries. Start with unchanged view submissions on iOS and a count of avoided commits. Then allow Luau to reuse immutable fragments with stable versions so unchanged children need not cross the bridge. This can remove O(P) native reconstruction from unrelated events and bound ordinary updates by changed bytes. Small for a safe identical-view fast path, large for the protocol. Risks include stale actions or text, lost focus, environment changes, reusing mutated tables and skipping secret-field cleanup. IDs alone cannot establish equality. Preserve whole-tree fallback across reloads.
2. **Make rendering read a prepared snapshot.** Change facts on replica advances and local writes, memoize disposable query results, and move cleanup out of view(). Start with repeated picture, reaction and location work. Use latest-state invalidation per surface and one render opportunity per display interval when multiple updates coincide. Never defer a draft write, input, safety action or reader anchor. Medium effort. Expected saving is most of the 13 reads and the DELETE in a warm pull plus redundant tree passes during bursts. Risks are missing local invalidations, time-based expiry, retry after failed reads and stale privacy state. Keep sqlpipe authoritative.
3. **Keep movement independent of content size.** Preserve the existing native topic path. Separate moving transcript geometry from row layout so iOS sorts or indexes rows only on layout changes, then searches by offset. Keep sideways translation on the host with semantic decisions in Luau. Medium effort. Expected per-step search O(log M) in place of sorting and scanning. Test anchored text across arrival, removal, keyboard, resize, VoiceOver and large rows. Consider lazy rows only if profiling longer lists shows an initial-layout or memory limit. It complicates measured packing, chip travel and anchors.

Fine tuning, in order of diagnostic value, after isolating the source of the missed deadlines

* Trace input, view call, bridge, parse, layout and Core Animation commit separately. Compare the normal Debug build (ios/Makefile:5) with Release on the same device, full and idle replicas, connected and disconnected, speaking and quiet. Include reported refresh rate, scale, thermal state and actual visible marks. A fast mini does not clear a larger M1 surface.
* Inspect render-server offscreen passes and blends for clipping, glyphs, opaque backgrounds and real shadows. Test one change at a time. Do not rasterize an entire long list or remove a viewport clip that keeps the partially visible next row correct.
* Cache bounded measured panel heights by content, font environment and width. Avoid the named-child window when only size is needed. Bound and downsample large inline images off main, then invalidate just their consumers. Keep failure reports, but batch noncritical journal work. Update sorted transcript heads incrementally if H dominates.

### Integration changes during the audit

I rechecked against 5cfddb08d. f0b0a9743 moved empty chat pulls to waiting for change (DaemonClient.swift:154, SceneModel.swift:168,211–217 and ChatSync.java:159). The one-second poll described above belongs to the original snapshot. The UI handlers still get a changed replica on main. Neither ViewTree.swift nor PadViews.java changed between those two snapshots. The expanded repeat now counted 15,488 steps and 268,859 allocation bytes, and the edit view 14,961 and 254,022. The distinct counts are one reason to keep a guard on strip work independent of unrelated changes to the rest of the screen.

## Device replay, cv job 7019

**Measured on hardware, with a replay driver.** I exported the fixture's navigation node from the two Luau runs and rendered it with the corresponding native renderer. The initial Lunch card was open over the long transcript. Width estimates from the fixture truncate a few labels. These are scripted native offsets, not human swipes. The harness replaces the app entry point and does no pairing, live network exchange, logging of individual frames, Luau execution or SQLite work during motion. This isolates host work after a tree exists. Results cannot establish the owner's frequency of identical submissions, end-to-end touch latency, GPU presentation times or the fraction of real gestures that hitch.

* iPad mini A17 Pro, iPadOS 27.2.1, Release, reported 60 Hz. The temporary driver in the native ScrollView wrote a ScrollPosition on CADisplayLink and observed actual movement with onScrollGeometryChange. Travel was 346 points. Each five-second run followed half a cosine per second up and down. A gap over 1.5 periods (25 ms) is one late interval even if it spans several missed refreshes. Each refresh trial assigned a newly parsed ViewNode at seconds 1, 2, 3 and 4. Two runs per treatment, in forward and reverse order, all showed at least 267 offset changes. Mac one-minute load was 26.86 at launch and 18.10 after the runs. The first attempt to find a private UIKit scroll by view traversal found none and contributed no data. The signed original mini app was restored.
* Galaxy S24 SM-S921B, 120 Hz reported, isolated Android debug APK, forced native scrollTo on Choreographer, 3,538 px travel. Three five-second runs, 590–591 observed movements per run. FrameMetrics compared TOTAL_DURATION against the supplied DEADLINE. Mac load 16.36 to 22.11. The lab APK was removed. Both devices were reserved through Spyder, run sequentially in the lab pool and released. No simulator numbers are included.

| iPad treatment | Late / intervals, steady | Worst steady | Late / intervals, 1 Hz replacement | Worst replacement |
|---|---:|---:|---:|---:|
| Original dark shadow even at zero | 0/600 | 16.7 ms | 5/274 + 6/272 = 2.01% | 138.7 ms |
| Clear when omitted (052acf438) | 0/600 | 16.7 ms | 5/275 + 5/275 = 1.82% | 120.9 ms |
| No modifier when omitted | 0/600 | 16.7 ms | 4/274 + 4/275 = 1.46% | 133.4 ms |

The two repetitions do not establish a performance advantage for any shadow choice. Removing the modifier did not remove the stalls. Retain the visual correction. The repeatable trigger here was a new tree during motion, independent of the Luau and database work that can precede it.

| S24 steady trial | Late Choreographer intervals | Worst interval | Drawn frames over deadline | Worst total |
|---|---:|---:|---:|---:|
| 1 | 0/601 | 8.62 ms | 2/589 | 12.42 ms |
| 2 | 0/601 | 8.41 ms | 1/590 | 9.09 ms |
| 3 | 0/601 | 8.52 ms | 4/590 | 12.23 ms |

Android recorded 7/1,769 drawn frames over deadline (0.40%) and no dropped metrics reports. The two clocks have different denominators. Not every callback moves to a different pixel. No Android replacement trial or Fold comparison was made. The S24's 120 Hz gives twice as many motion samples as either iPad at 60 Hz. The mini differs from the Air in chip, pixel area, row packing, lab build and data. On the Air, measure the installed configuration, full card state and update frequency before attributing the owner's exact experience to one mechanism.

At 29ff51473, applets.luau:867–880 also contains a foreground one-second invalidation for a ticking badge. This arrived after the original observation. A changing stopwatch label is a real visible change. The identical-tree optimization cannot address that case.

## Result and fix

**The reproduced iPad hitch came from publishing an unchanged screen to SwiftUI during a native scroll.** The owner's exact trigger remains unmeasured. With a changed label the whole screen can still stall. No topic structure needs rewriting for the first fix.

In PadRuntime.swift, ChromeLayer.present compares the complete new root dictionary to the existing root before parsing or notifying SwiftUI. A different root still publishes, including changes to nested actions. A missing root still clears. SecretFields.sweep stays outside the guard, and the handler and all writes still run. This adds an O(P) comparison in the worst case. It saves parsing and layout on equality but cannot recover VM, SQLite or bridge time already spent. The host already holds the old root for rendering. The change introduces no additional persistent state. Equality relies on the bridge returning fresh Foundation values and the renderer treating numerically equivalent values alike.

**Measured A/B, job 7041.** Release build job 7037, same 346 pt path, iPad mini, 60 Hz, 27.88 load at start and 26.65 at finish. Independent copies of the exported root were decoded before timing. Each five-second trial passed four roots to ChromeLayer, using the same entry point and published tree as the fix. The baseline disabled just the equality branch. Order was before, after, after, before, then two trials with the check enabled and a changed title. Each trial observed 265–295 position changes. The screen showed “Update 4” at the end.

| Case | Late intervals / total | Share | Worst gap |
|---|---:|---:|---:|
| Publish even when equal | 5/270 + 4/275 | 1.65% | 133.4 ms |
| Compare and skip equal | 0/300 + 0/300 | 0% | 16.7 ms |
| Change the title every second | 5/274 + 5/275 | 1.82% | 133.4 ms |

The last row is the next design problem. Keep the transcript and strip independently reusable when a sibling changes. A different title must not require recreating their SwiftUI bodies. Test on genuinely changing content before committing to a new bridge protocol. Neither this count nor an identical-screen optimization can rule out further hitches under real input or during actual sync.

**Standing regression checks.** Run node internal/webpad/luau/jevons_test.mjs with the built WebAssembly VM, or make test-ui. The iOS fixture checks an overflowing, native, non-panning strip of 25 chips above a long conversation, unchanged on the second pull with only the font probe measured. The Mac lab in ios/Jevons/MacLab.swift checks publication count and a changed nested button ID. Run make ios-reader-lab in the lab pool with the verification origin and scratch shots. Job 7041 passed that check and the signed Catalyst journey against the disposable service. A reaction left the answer at 440 points and three new replies kept the reader's anchor at 185. The checks target the measured mechanism. They do not gate GPU performance or late-frame share. The injected on-device drivers were temporary measurement code, excluded from installs.

**Delivery and rollback.** Only the Apple host needs an install. Revert the commit titled “Keep identical iOS views out of SwiftUI while scrolling” on the integration branch, rebuild the Apple host and reinstall the previously verified build or the rebuilt app through scripts/install_pad.py. No service, schema, topic layout or Android rollback is needed.

## Incremental iPad rendering, 22 December

The Apple renderer in 38f56383a keeps one observable object per node. Each
new submission still crosses the bridge as a complete value. Whole-branch
equality stops parsing at unchanged siblings. Along a changed path, a node
publishes when its own properties or the identities or order of its children
change. The same rule covers toolbar groups, icons, button content, sheets
and popovers. Named siblings match within their parent by ID. Anonymous
layout wrappers retain the existing structural slots. Changing parents can
still recreate a view, as when a chip moves between packed rows.

Action dispatch goes through the runtime's current handler. A different
route invalidates a view even if the button looks identical. A removed
field has no cache outside the current tree. The existing secret-field
sweep still runs on every successful submission. The Mac reader lab checks
that changing only a label publishes only that child, that insertion and
reordering keep the right objects, and that a different route or nested
action cannot compare equal.

### Scrolling on the mini

The same iPad mini A17 Pro, 60 Hz, 346 pt of travel and Release renderer
as above. Jobs 7098 (5bb9a6027) and 7184 (final renderer) ran each case
twice, five seconds each, reversing the order on the second pass. Each ran
the actual ContentView and ChromeLayer with an isolated app entry point.
The starting navigation node came from the 744 pt Luau test fixture. The
replay supplied fresh, predecoded dictionaries. The driver changed the
navigation title, appended copies of the last Markdown row with fresh IDs,
grew its last paragraph by 44 characters per chunk, or changed a fixed-width
chip's clock and accessibility label together. Updates came at seconds
1 through 4, except streaming at 10 Hz for 49 chunks. The ticker case models
the live-label fields and does not run the applet itself.

| Case | Late / intervals before | After | Worst ms before | After | Over 33 ms before | After |
|---|---:|---:|---:|---:|---:|---:|
| Steady | 0/600 | 0/600 | 19.0 | 16.7 | 0 | 0 |
| Unchanged | 0/600 | 0/600 | 16.7 | 16.7 | 0 | 0 |
| Title | 8/557 | 0/600 | 116.7 | 16.7 | 8 | 0 |
| Arrival | 8/552 | 13/583 | 114.6 | 55.0 | 8 | 8 |
| Stream | 181/203 | 4/596 | 110.6 | 40.4 | 98 | 2 |
| Ticker | 9/555 | 0/600 | 116.7 | 16.7 | 8 | 0 |

Late means a display-link gap over 25 ms. The minimum observed motion
count per trial went from 100 to 288. Reusing immutable siblings while
still publishing the root (job 7104) left 98 streaming gaps over 33 ms.
Local publication reduced that to two. The 33 ms goal remains open.

Job 7124 also had two streaming gaps over 33 ms. That version used
explicit EquatableView wrappers. In the signed reader lab the message
being read moved from 185 to −92 points. Job 7159 showed the anchor
choosing the same ID three times but the offset never changed. Deferring
the correction and putting the scroll target on a wrapper both failed.
Removing explicit wrappers throughout the tree while keeping observable
nodes and equality on the inputs restored the reader to 185 points after
all three arrivals (job 7176). The table uses the corrected version.

Mac one-minute load ranged from 32 to 38 at the endpoints of the first
run and 55 to 29 on the second. The mini ran the motion on device, with
no Mac interaction during the timed samples. The driver and sample data
are excluded from production. The experiment does not measure Luau,
SQLite, bridge creation, private-field sweeping, real touch input or GPU
presentation. SwiftUI can still lay out dependent ancestors and siblings
when geometry changes. No Android change was tested or made here.
