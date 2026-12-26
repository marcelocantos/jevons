# Jevons

Agent instructions for this repository. The README covers building,
the labs and the private service.

## Labs

- **Launch the Mac lab app only through `make -C ios lab`, a
  `make ios-*-lab` target or `ios/lab.py`.** Never open the lab app by
  hand, from a hand-written script, or after re-signing or replacing its
  bundle, and never point it at the live service's port (13741). macOS
  kills a lab app started outside lab.py's signed build at spawn (Code
  Signature Invalid, "Launch Constraint Violation"), and the lab app
  refuses a live origin and exits with the reason. Both leave crash
  reports that look like product faults. Origin: 2026-12-14, ten Jevons
  crash reports, all from lab launches that bypassed lab.py.
- Lab runs that drive a device or play sound go in cv's `lab` pool
  (`cv -d -pool lab …`).

## Tests

- One failing check never hides the others. `make gate`, `check-source`,
  `test-ui`, `gate-hosts`, `bundle-state-gate` and the iOS unit tests run every
  step whatever fails, print each failure where it happened and close with
  `FAILED (n): a; b` and a non-zero exit (`scripts/gate.py`, held by
  `scripts/gate_test.py`). A new check chain goes through the runner, or says
  `-k` or loops with an accumulated status; never `set -e` or a bare list of
  recipe lines, which stop at the first failure and leave the gate's record
  useless as evidence of anything after it.
- **A guard broken on purpose runs only under `scripts/sandbox.py --strict`.** That is any hand
  mutation, and any test of an executor, a deny or safe list, a kill or a cleanup whose check is
  removed or changed to see the test fail: `uv run --no-project python -B scripts/sandbox.py
  --strict -- COMMAND`. There it can write its own temporary folder and nothing in the home folder,
  this checkout included. Never by `go test` or a script run bare, and never through `cv -d`, an
  emulator or `tmux` from inside, which run outside it. `scripts/context_mutations.py`
  does this for itself. Origin: 2026-12-24, a mutant of the root helper's deny list ran `rm -rf` on the
  owner's home folder.
- Every recipe that runs a test starts it with `$(SANDBOX)` (`scripts/sandbox.mk`), and
  `gate_test.py` fails one that does not. A test of something that removes, runs or refuses commands
  calls `testsandbox.Require(t)` (Go; `testsandbox.Main(m)` for a whole package) or
  `sandbox.require()` in `setUpModule` (Python), so that run bare it fails and says how to run it.
  What the sandbox does not hold (signals, the network, daemons that act for it) is listed at the
  top of `scripts/sandbox.py`.
- The gate's steps run side by side, not one after another (`GATE_JOBS=1` puts them back; the
  summary names each step's wall and cpu seconds). The service package's tests run in chunks
  of a dozen, eight processes at a time, under the race detector only (`make test-go`; `make
  test-service` is the plain run): `scripts/gotest_shards.py` fails if any test it listed did not
  run. The composer rules' two exhaustive checks, and the three rollback tests that kill a restore
  at every step, run in processes of their own (`scripts/gate.py` holds the three composer runs to
  all 47 checks; `scripts/unittest_shards.py` counts the rollback tests). Steps in one lane never overlap: android and ios build the same
  `build/sqlpipe-host`. A new step shares no file it writes with another, or joins its lane.
  When a gate is slow, compare the cpu seconds, not the wall: the machine is shared, and a gate
  takes three to ten times its cpu time when other workers' gates and emulators are running.
- A test passes or fails by what it checks, never by how busy the machine is (the gate's own runs at
  load 100 to 300). Wait for the event, with `patience` (internal/service/patience_test.go) as the
  bound, never for a fixed time; give each test its own data so they can run at once. A Go test's
  `time.Sleep`, `time.After` and `time.Tick` are counted per file in `scripts/test_clocks.json` by
  `check.py test-clocks` (part of check-source), and the count moves only by a deliberate commit, up or
  down. `make load-gate` (`cv -d load-gate`, not part of the gate) runs the service package, the UI tests
  and the iOS VM test beside 128 CPU burners (`scripts/synthetic_load.py`); a test that fails there and
  not on a quiet machine is a load flake, and gets fixed, not retried. The three Luau VMs stop a call at
  2.5 s by the clock alone, which a busy machine reaches with 250 ms of work: a test that is not about
  that ceiling sets a longer one (`clockCeilingMs`, `JEVONS_VM_CLOCK_CEILING_MS`, `clockCeilingSeconds`,
  `setClockCeiling`).
- A test or journey that reads or writes the login keychain, or runs
  `security`, skips unless `JEVONS_KEYCHAIN_TESTS=1`. `make gate`,
  `make test-service` and `go test ./...` do not set it and do not pass
  `-skip` to keep those tests off the keychain. `TestTrustedBinaryIsTheOnlyReader`
  is not in the tree: it always skipped, and the keychain package it
  lived in is gone.

## Jevons tools

Use the tools, not the code. `jevons-standalone mcp` is one stdio MCP server
with everything Jevons offers an agent. It talks to the installed service over
its owner-only socket and finds that service's home itself (`--home DIR` names
a lab); it does not read `JEVONS_HOME`. Who calls (agent, thread, repo) comes
from how the server was started, never from arguments: a notice's source is
`agent-<repo>`, and a message's card names the agent, labelled as unchecked.
Each tool describes itself in `tools/list`. Every answer is redacted in one
place (internal/service/redact.go): places, map and live location links, phone
numbers, email addresses, tokens and tailnet names are replaced by what they
are. An applet's source is not, and neither is the picture `camera_look` hands
over when asked (its words are).

| Tool | What it does |
|---|---|
| `devices` | Paired pads: id, name, node, chat, last sync, bundle run. |
| `pad_view {device}` | What a pad shows now, in words. |
| `camera_look {device, image, after, wait_seconds}` | What a pad's camera sees while the owner has it watching a screen (docs/design/camera-watch.md): words by default (whether it watches, the change count, the text read on the latest picture); `image` adds the picture, a JPEG of about a megapixel; `after` with `wait_seconds` waits for the next change. Only the owner starts a watch. |
| `pad_settings {device \| global}` | A pad's Settings, or the shared ones. |
| `notice_raise {key, title, body, severity, action}`, `notice_clear {key}` | This repo's notices on the pads. |
| `message_propose {to, spoken, number, address, text, file, note, wait_seconds}` | A Signal message for the owner to approve with a fingerprint. States: `pending`, `approved`, `delivered`, `failed` (not final), `refused` (final, withdrawn). `to` may be `self`, `me` or `Note to Self` (any number or address is dropped): it goes under a first line saying an agent wrote it, and its last state is `sent` (no delivery receipt is expected there). |
| `message_status {id, wait_seconds}`, `message_revise`, `message_withdraw {id}`, `message_list` | The same requests. |
| `nicknames`, `nickname_set {nickname, name \| remove}` | What the owner calls people. `message_propose` takes such a name as `to`. They are learned from the messages the owner approves; set one only on the owner's word: every change raises a notice to them that says who made it. The prompt says when approving a message would change who a name means. A name that could be several people proposes nothing and lists them: ask which, then propose to the full name with `spoken` as the name they used. Also `jevons outbound nickname`. |
| `approval {action, subject, summary, detail, ttl_seconds, wait_seconds}` | A fingerprint approval, asked, waited on and spent in one call: `approved`, `refused`, `lapsed`, `unavailable`, or `pending` with an id to call again with. `approval_withdraw {id}`. |
| `commentary_routes {op, app_id, flavour, thread_id}` | Overseer only. List known commentary sources and bindings, bind a source to a T3 thread, or unbind it. Use the base app id and `dev` or `release`. |
| `publish {component, hardware_id}` | `service` (with the bundle), `android` or `ios`, as a cv job of `scripts/publish.py`, only while `jevons/live` is checked out clean. It builds a fresh checkout of that commit, with a fixed environment, and installs nothing if `jevons/live` moves on first. `publish_status {job, wait_seconds}`. |
| `state {view, device, limit}` | `messages`, `topics`, `devices` or `bundles` from a pad's replica. No view shows where anyone is. |
| `log {since_minutes, match, device, faults_only, limit}` | The service's log. `match` looks at the lines as shown. |
| `location_share {minutes}`, `location_status`, `location_stop` | A live location share to the owner's Note to Self; never where anyone is. |
| `applet_put`, `applet_start`, `applet_set`, `applet_show`, `applet_stop`, `applet_remove`, `applet_list`, `applet_get` | Applets (docs/design/applets.md). |
| `open_url {url, device, wait_seconds, request_id}` | A card with the link's whole address on a pad. It opens on the owner's tap, or lapses. |
| `pad_open {address, device, wait_seconds, request_id}` | A place in the app shown on a pad, or car mode or the speaker switched, with no tap: `topic/<id>`, `settings/voice`, `usage/trend`, `mac`, `car/on` (docs/design/deep-links.md). |
| `memory` | What the service and its programs hold. |
| `presence {wait_seconds}` | Whether the owner is at this Mac now (`present`, `away`, `unknown`), from its own keyboard and pointer alone; with `wait_seconds`, waits for them. For a step that needs the owner watching, never one that needs their consent. A topic that needs them here takes `"needs_presence": "mac"` instead (docs/design/presence.md). |
| `why {topic}` | Why a card is asleep or awake: its requests to wait, what holds it, what lifted a hold, and each kind of condition's question with the facts that answer it (docs/design/holds.md). Also `jevons why <topic>`. |

A topic can have Otherapp drawings the owner opens from its card and comes
back from (docs/design/topic-drawings.md has the recipe: the Overseer's
`scripts/drawing.cjs <topic-id>`, the `otherapp_*` tools with that `doc_id`,
`[[drawing/<topic-id>|the drawing]]` in a reply, and `[drawing <doc>@<seq>]`
on the owner's next message when they drew).

Every operation the socket takes is a tool's or has a written reason for none
(`mcpNoTool` in internal/cmd/jevons/mcp_tools.go); `go test ./cmd/jevons`
fails otherwise. The command line (`jevons signal`, `jevons outbound`,
`jevons stepup`, ...) stays for people and scripts.

## Links in a reply to places in the app

A reply can link to a place on the pad, and the owner taps it instead of
hunting for it (docs/design/deep-links.md has every address).

- **Name a topic as `[[Battery expert]]`**: its chip's words in double
  square brackets, wherever you would have written the badge in quotes. The
  pad draws it as a link with the chip's own words (🧵 for an expert's
  thread, 🗂 for any other card), and a tap opens the card. A topic that has
  gone since reads as the plain words.
- Other places: `[[settings/voice]]`, `[[settings/voice/pause]]`,
  `[[usage/trend]]`, `[[usage/trend/tokens]]`, `[[usage/limits/claude]]` (a
  provider of the limits), `[[mac]]`, `[[mac/top-cpu]]` (a heading of the
  Mac's status), `[[snoozed]]`, `[[devices]]`. Opening a place scrolls it
  into view, and a part of one is marked for a few seconds.
- Switches: `[[car]]` and `[[speaker]]` are drawn with how they stand and
  what the tap does ("Car mode: turn on").
- `[[car/preview]]` shows the car screen's states and `[[car/here]]` the car
  screen as in the car, with the cards that wait for it; neither turns car
  mode on.
- To do it with no tap, when the owner asked you to: `pad_open` with the same
  address.
- A link cannot send, answer, approve, run a command or open the microphone.

## Links to a thing in another app

A link to something in another app is written as an app address, not a web
URL that forwards and forgets where it was going (docs/design/app-links.md
has what each app takes and the evidence).

- **A Gmail draft, message or conversation: `app:gmail/thread/<threadId>`**
  (the Gmail API's thread id), as a topic link's `url` or a Markdown link,
  `[the draft](app:gmail/thread/1a2b3c4d5e6f7a8b)`. On Android the Gmail app
  opens on that conversation; where the app takes no such link (iOS) the
  same conversation opens in the browser and the pad says so.
- **Start an installed app: `app:launch/app/<name>`**, as a card's link or
  `[Open Kite Rally Dev](app:launch/app/kite-rally-dev)` in a reply. The
  names are the keys of `launch-apps.json` in jevons-overseer
  (`{"name": "Kite Rally Dev", "android": "<package>/<launcher
  activity>", "ios": "<a link in the app's own scheme>"}`); add an app there, no build needed. A card that
  names an app (`"app": "<name>"` through record.cjs) gets the "Open ..."
  link by itself. Where the app is not installed the card says so in place
  of the button. No game has an `ios` link yet: on an iPad the card says the
  app cannot be started there. On Android, Back at the app's first screen
  returns to the card (a `ge` game needs a build with `GeActivity.handleBack`),
  and the app is told `jevons.return_to` (docs/design/app-links.md, "Coming
  back").
- Ids only: never an account's address in a link. `app_accounts` in
  `jevons.json` says whose mailbox.
- Gmail's folders (Drafts, the inbox, a label) cannot be linked: its app
  lets no other app open one. Link the draft's own thread.

## Pad and owner-facing work

These rules apply to every change the owner can see or hold. They are here so no brief has to repeat them.

- Give every new screen, sheet, list entry and safe action a deep-link address when you build it, and document it in docs/design/deep-links.md. Opening a link brings its destination into view. Sending, approvals, commands, credentials and microphone access stay behind their own controls.
- Luau defines the pad UI and its behaviour. The Android and iOS hosts add only the low-level primitives Luau needs.
- sqlpipe is the only channel between pad and daemon. Design it as shared state keyed by stable identity, never as a queue, outbox, ack or retry. Nothing persists on a device outside sqlpipe.
- sqlpipe is the store and the bus for everything else too (the owner, 2026-12-25: "I want to steadily move towards all interactions using sqlpipe as a universal data store and event bus"). A new fact that more than one part of Jevons could use goes in a sqlpipe database as rows, not in a private file or in memory. A part that reacts to it subscribes to a query over those rows and is told when they change; nobody calls it because the fact changed. The same rows are what a pad is given. Presence is the worked example (`factStore` in internal/service/presence.go, docs/design/presence.md), and a card waiting for something is the second (docs/design/holds.md: a request row, one standing question a kind, hold rows as the answer): move existing state the same way when you touch it.
- Lasting device state (which notifications a device shows and at what revision, what it has installed or enrolled) is a row the device writes on sqlpipe for its own id, so the server can see what state each device is in. Devices reconcile by asking what is not up to date, never by replaying events.
- Install pad APKs, bundles and the service only from `jevons/live` after merging, never from a side branch: with several workers publishing, a side-branch install undoes the others.
- Publish an authorised feature to the owner's devices as soon as it is written, then build tests and run the gate. Test first only for credentials, auth, data that cannot be rebuilt, or a daemon every thread depends on.
- Check on the Fold or Pippa only on a scratch thread or an idle device. Never send into the owner's real threads or play sound.
- A fingerprint approval is one step: the words and the fingerprint on one screen, never a Confirm step before it (owner, 2026-12-24); the prompt waits until the words have been readable for a second (docs/design/step-up.md, "One step"). The words are never laid out where the system's prompt is drawn: one test on rectangles (`StepUpConfirm.place`) refuses any display or window where they would be ("Never under the prompt"). Each host has one way to the biometric (`StepUp.sign`); `scripts/approval_one_step_test.py` holds it there.
- A tappable label is never truncated. Buttons with different outcomes sit well apart.
- Show nothing on screen for its own sake, only state the owner needs in order to act or to trust.
- Settled states show nothing. A transient state shows a cue only once it outlasts a measured perceptual threshold (set above p99 of normal latency).
