# Jevons

Jevons brings a private conversation, voice and topics to a phone, tablet or Mac.

## Install

Jevons is a local service for a Mac with Apple silicon. It serves the Jevons
pads (the Android, iPad and Mac apps in this repository) and relays one
[T3 Code](https://github.com/pingdotgg/t3code) conversation to them.

```sh
brew install marcelocantos/tap/jevons
jevons version
```

Before the service can start, connect it to a T3 Code conversation. It keeps
its data in `~/Library/Application Support/Jevons` (mode 0700), or in
`JEVONS_HOME` when that is set:

```sh
jevons connect --browser --url T3_ADDRESS --access LEVEL --thread THREAD_ID
brew services start jevons
```

The service listens on `127.0.0.1:13741` only and logs to
`$(brew --prefix)/var/log/jevons.log`. Until `jevons connect` has run, the
service writes what to do to that log and stays stopped. Pair a pad with
`jevons pad pair` (see [Private service](#private-service)). The pads are not
in any app store: build them from this checkout for your own service's HTTPS
origin, as described under [Build and test](#build-and-test). Hosted speech,
live location and the other optional parts each need their own configuration,
described below; without it they stay off.

### Upgrading from 0.19

Versions up to 0.19 installed a different program, the agent-fleet daemon
`jevonsd`, whose history remains in this repository. From 0.20 the formula
installs the standalone `jevons` service instead:

- `brew upgrade jevons` removes `jevonsd`. Stop its service first if it runs:
  `brew services stop jevons`.
- Nothing the old daemon kept is read, moved or deleted. Its data stays where
  it was; delete it yourself if you no longer want it.
- The new service starts only once `jevons connect` has run, as above.

### Uninstall

```sh
brew services stop jevons
brew uninstall jevons
```

This leaves your data in `~/Library/Application Support/Jevons`, the service
log, and the login keychain items Jevons made (services beginning
`com.canticode.jevons`, and `jevons-live-location-create-key` if you set up
live location). Remove those by hand if you want them gone.

Licence notices for the parts compiled into the binary are installed as
`$(brew --prefix jevons)/THIRD_PARTY_NOTICES`.

## Source checkout

Run `make deps` to obtain the pinned Luau runtime and sqlpipe library.
The repository carries the launcher artwork in [assets/icon](assets/icon).
The native targets and the local service build from this checkout.

## Build and test

Use Go 1.26 with cgo, a C++23 compiler, Emscripten, Node and uv. Run `make build` for
the daemon, or `make gate` for the daemon, protocol checks and Luau journeys.
The source build uses only the pinned Luau runtime and the published Go and Swift
packages in sqlpipe. The two native clients share the same C interface.

Run `make verify-clean` from a clean checkout on a signing Mac to prepare the
libraries, build both Android variants, sign the iOS and Mac apps, build the
simulator app and inspect their contents. It requires Xcode, the matching Apple
development profile, a Developer ID application identity, the Android 36 SDK and
build tools on PATH, and the NDK and CMake versions declared by Gradle. Set
`JEVONS_EXCLUDE` to a comma-separated list of forbidden names for the source and
package checks. Verification builds deliberately use a non-routing HTTPS address.
Never install those builds on a personal device.

Run `make -C ios lab LAB_FLAGS=--interrupt-first-sync` to exercise a separate
Mac test app against disposable data. For an emulator, run `bin/jevons lab --home
<empty-directory>` with eight synthetic uppercase letters followed by a newline
on standard input. Forward the announced loopback port to the emulator and run
`make -C android lab LAB_ORIGIN=http://127.0.0.1:<port>`. The lab server listens
only on loopback, uses in-memory databases, and needs no external account.
`--transcript FILE` shows a JSON array of messages instead of the two seeded
ones, and `--stream` adds to a reply still being written every second, to
measure a long conversation on a device.

## Private service

Choose a new absolute directory with mode 0700 as `JEVONS_HOME`. The service
expects a private `jevons.json` file with a conversation ID in `thread` and an
independently authorized T3 connection in `connection`. There is no automatic
sign-in. `bin/jevons connect --url T3_ADDRESS --access LEVEL --thread ID <
code-file` spends a one-time T3 pairing code read from standard input, keeps
the token in the login keychain (service `com.canticode.jevons.t3`, account the
T3 client ID) and writes the rest of the connection to `jevons.json`. A message
sent into the conversation runs at no more than LEVEL, so it must be at least
the conversation's own. `--topics PATH` reads topics from an absolute path kept
elsewhere instead of a private `topics.json` here.

`bin/jevons connect --browser --url T3_ADDRESS --access LEVEL --thread ID` signs in through the
browser on this Mac instead of with a code, and also asks T3 Code to let Jevons answer agents'
secret prompts (the `secrets:answer` scope). Tick "Also let it answer secret prompts" on the
approval page. T3 Code grants it only to a browser sign-in with access beyond read only. With it,
the paired pads show each pending prompt of the conversation as a private card and send what
is typed straight to T3 Code (docs/design/secret-cards.md). Without it, everything else works as
before and the cards are off. Restart the service after signing in again.

Hosted recognition and output require their own provider configuration
and positive `daily_seconds` and `monthly_characters` limits respectively.
Absent limits leave those providers off. Keep configuration and device files
out of the checkout. The optional private `topics.json` contains a `topics`
array. Each topic needs a unique string ID. A topic may carry `links`, an
array of `{"label", "url"}` objects whose `url` is http or https. The first
is the result button. A topic in `result_ready` or `done` needs at least one.
`bin/jevons topics check PATH` fails when it does not, and says which entries
it dropped.

`bin/jevons wifi set --ssid NAME [--days N]` keeps the home network's name and passphrase in
the login keychain (service `com.canticode.jevons.wifi`) for seven days unless told otherwise,
so the paired Android device can set an inverter's Wi-Fi module up to join it (Settings, "Put
the inverters back on Wi-Fi…"). At a terminal it prompts for the passphrase without showing it;
otherwise it reads it from standard input. It is never printed. `bin/jevons wifi show` names the
network and when it lapses, and removes one that already has; the service also removes it when it
starts and hourly. `bin/jevons wifi clear` forgets it.

The device's native host fetches the passphrase at `POST /v1/wifi/credential` only when a setup
starts, holds it in memory for at most ten minutes, and alone decides where it goes: into the
one command that gives it to a module, on a joined "Solar-WiFi" network, to a private address on
that network's subnet, port 48899. The pad's Luau names a purpose and gets a typed answer; it,
its logs and sqlpipe never hold the passphrase.
`scripts/fake_wifi_module.py` stands in for a module in tests.

### Live location

To allow Mac-initiated sharing, set `location_device` in the private
`jevons.json` to the Fold's pairing ID from `bin/jevons pad list --json`.
Check the ID against the trusted pairing. The display name alone is
insufficient. Leaving it unset disables this feature. The Fold needs the
request-aware Android build, location permission and a chat grant.
With `JEVONS_HOME` set to the service's private home, run

```sh
bin/jevons location share --for 30m --to self
bin/jevons location status
bin/jevons location stop
```

Any process running as the service account can start this share without
a tap. Only Signal Note to Self is supported. A share lasts five minutes
to 24 hours. An offline phone has two minutes to start. Read the JSON
`state` to distinguish `requested`, `sharing`, `sent`, `ended` and `failed`.
Only `sent` means the Signal sender confirmed submission. A failure
includes a `problem`. A quiet Fold gets immediate `advice` to open Jevons,
including its last contact if known. The request remains valid until its
deadline. Stop cancels the pending or active Mac request.
A locked Android phone needs Jevons running and Settings > Apps > Jevons >
Permissions > Location > Allow all the time. While using the app lets a
share continue behind the lock but cannot start a new one there.
If `relay_stop_pending` is true, the relay has yet to confirm removal.

`relay/` is the public host of a live location share and the page a link opens
([docs/design/live-location.md](docs/design/live-location.md)). It is a Cloudflare Worker on the
free plan. The family address is `https://share-relay.open-share-host.workers.dev/s`.
The family rule is that one HTTPS address ending in `/s`, with only
the fragment changing. The page never asks for sign-in, input, permissions,
downloads or installation. A confirmed stop or expiry leaves no position in
relay storage. An object restart ends the share early. A failed stop can leave
it accessible until a retry succeeds or it expires.

Run `make test-relay` for the Node tests. For a synthetic walk on loopback,
generate a disposable **lab-only** key once from the repository root. This
command refuses to overwrite an existing file.

```sh
node -e 'require("node:fs").writeFileSync("relay/.dev.vars", "CREATE_KEY=" + require("node:crypto").randomBytes(32).toString("hex") + "\n", {flag:"wx", mode:0o600})'
cd relay && npx wrangler@4 dev --local --port 18787 --ip 127.0.0.1
```

In a second terminal at the repository root, run the replay. Treat its local
viewing link as private. A lab create key may go through standard input.

```sh
sed -n 's/^CREATE_KEY=//p' relay/.dev.vars | bin/jevons location replay --relay http://127.0.0.1:18787 --track internal/liveloc/testdata/park-walk.json --loop
```

The production Worker secret is 32 cryptographically random bytes as 64
lowercase hex digits, kept separately from the lab key. Never reuse the
lab key or choose a password. The Worker checks format, not randomness.
On the Mac, keep that production key in the login keychain (service
`jevons-live-location-create-key`). `bin/jevons location replay` reads it
from there when nothing is piped on standard input.

`location_relay` in `jevons.json` names the deployed host's origin,
`https://share-relay.open-share-host.workers.dev`. The service asks only that
host to stop a share, and none when it is absent.

`bin/jevons serve --addr 127.0.0.1:0` prints the bound local address. Provide an
independent private HTTPS origin before building clients. Set `JEVONS_ORIGIN` to
that origin without a path, then use `make -C android build`, `make -C ios device`
or `make -C ios build`. These builds leave running services and installed clients alone.

Builds need full Git history. Android's `versionCode` and Apple's `CFBundleVersion`
derive from the first-parent commit count, which advances on `jevons/live`
even when a topic branch is merged. A rebuild of the same commit keeps its
version. Publish only clean builds from `jevons/live` to a Spyder standing
order's build directory. The Android pad also follows the same publication
on its paired service connection.
For Android, use `uv run --no-project scripts/install_pad.py --publish
--hardware-id <id> android/app/build/outputs/apk/debug/app-debug.apk`.
Spyder installs even behind a locked screen. Its pending launch waits for
an unlock and leaves another app in front.

The first Android build with the updater still needs Spyder. On the next
publication, tap **Open settings** and allow installs from Jevons once.
Android decides if an individual install also needs confirmation. A routine
update has no progress UI. After two failures the chat shows the reason and
**Retry**. Keep notifications enabled to return when Android closes the window.
The service installer and pad publishers ask the local service about
dictation before replacement. They wait at most two minutes. Both pads
also hold bundle swaps and report recording to Spyder through the last
words, even after microphone capture stops. Passive Hey Jevons listening
does not delay deployment. Android may require reopening the app to
restart its microphone after a background update.
An active share needs background location permission to resume unattended.
Without that permission Jevons waits for the share to finish.

The publisher writes the private APK and atomically replaces
`$JEVONS_HOME/builds/android/current.json` in the LaunchAgent's home. It
hard-links the same file into Spyder's standing order on the same volume.
No service restart is needed for subsequent APK publications. Look for
`Android update:` in the service log. Each pad reports its running version,
the offered version and publication time in Unix milliseconds. A withdrawn
selector clears the offer on the next chat sync. To withdraw both offers,
run `uv run --no-project scripts/install_pad.py --withdraw <published-rev>`.
This cannot recall an install already underway. Publication retains the
current APK and three predecessors per directory, skipping open files.
For a native rollback,
publish a clean revert on the live branch with a higher version code.
Rolling the daemon back across the new chat table uses the normal service
rollback with its schema backup.

Run `cv -d -wait -label android-update apk-lab` for an isolated update from
the preceding lab version. Set `APK_SHOTS` to an unsynced evidence directory
for screenshots. The journey pays for a cold emulator boot, two deliberately
corrupted transfers to trigger the failure UI, and a resumed transfer. It
checks an original viewer can open a newer location before tapping back in.
The only installer after bootstrap is Android's PackageInstaller.

**Always-on recovery rule.** After an update or reboot, resume what the
system allows. For anything requiring a foreground window, show one silent
notice with the action that restores it. Jevons resumes chat sync while
Android allows the process to run. Tap the notice to restore listening if
Spyder cannot reopen Jevons. Keep notifications enabled for this fallback.

If a manual install is necessary, pass the exact published artifact to
`uv run --no-project scripts/install_pad.py --hardware-id <id> <artifact>`.
The script checks the build's service origin, then asks Spyder to install and
relaunch it. On a fresh Android setup, enable any permissions you need in
Android settings. An upgrade keeps permissions already granted.

On the Mac that runs the existing standalone LaunchAgent, use
`make install-service` from a clean checkout to update the service and its embedded
Luau bundle. It checks the staged executable on a private lab port, saves the
old binary beside the installed one, removes the job, waits for removal, switches
the binary atomically and registers the same plist again. A failed first start
restores the previous build. Replacing a binary under a registered job and
asking launchd to restart it can leave a launch requirement bound to the old build.

`bin/jevons pad list --json` reports each device's last observed
`Running.hash` and `Running.loaded_at` (device Unix milliseconds) from sqlpipe.
This is when that device loaded its interface. A later connection or a new
version offered by the service does not change it. Older clients may have no report.

`bin/jevons pad pair` displays one code in the local terminal. The code expires
in five minutes and gives no chat access. Inspect paired devices with
`bin/jevons pad list`. Grant chat to a named ID using `bin/jevons pad chat ID on`,
withdraw it with `off`, or revoke the device with `bin/jevons pad revoke ID`.
The clients synchronize device actions, acknowledgements, chat and voice through
sqlpipe. Capture and transcript streams are temporary. A stopped stream does not
resume automatically. The isolated tests do not exercise live accounts, provider
billing, or remote notification delivery.

### Amend a reply from the Overseer

Read the conversation with `t3_thread_read` and copy the earlier assistant
reply's `messageId`. Send your next final response with this exact first line
(using the actual ID), followed by the full corrected reply.

```text
JEVONS-AMEND <messageId>
The square goes on the right.
```

The pad updates the original bubble in place, labels it **amended**, and
shows the difference from the first version. For further corrections, use
the same original ID. T3 retains both replies in its transcript. Amend a
completed reply among the 100 messages Jevons currently reads. If the
reference cannot be resolved, the response appears as a regular reply.

## Licence

Apache 2.0 — see [LICENSE](LICENSE).
