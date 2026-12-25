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

Hosted recognition and output each require their provider's key (`soniox`,
`speech`, or the keychain). Each has a monthly budget, US$30 for Soniox and
US$10 for Google speech, with one in-app raise a month
(internal/service/voicebudget.go). The budget bounds what the Mac hands out
or relays. A direct speech grant gives the pad the Google key itself, which
does not expire, so a pad that keeps it can speak past the Google budget
until the key is rotated; only Google's own quotas bound that. `daily_seconds`,
`monthly_characters` and `daily_characters` are ignored. Keep configuration and device files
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

Only a device named in `wifi_devices` in `jevons.json` (by pairing ID, as `terminal_devices`
is) is told the network or its passphrase; to anyone else the service answers 403 whatever the
request says of its host.

The device's native host fetches the passphrase at `POST /v1/wifi/credential` only when a setup
starts, holds it in memory for at most ten minutes, and alone decides where it goes: into the
one command that gives it to a module, on a joined "Solar-WiFi" network, to a private address on
that network's subnet, port 48899. The pad's Luau names a purpose and gets a typed answer; it,
its logs and sqlpipe never hold the passphrase.
`scripts/fake_wifi_module.py` stands in for a module in tests.

### Revoking a device from another

`bin/jevons revoke` (no argument) lists the paired devices and `bin/jevons revoke DEVICE`
ends one at once (docs/security/tailnet-pairing.md, "A lost or stolen device"). Set
`revoke_devices` in the private `jevons.json` to the pairing IDs of the pads that may do the
same from their own Settings ("Devices", then "Paired devices…", Revoke and a second tap to
confirm); a pad cannot revoke itself. List as few pads as you can: a stolen one that is
listed can revoke the others and keep itself, and only `bin/jevons revoke` on the Mac recovers.

### Open on Mac

Holding any web address on a pad (a link, a link button, or a message of
yours that has one) offers **Copy** and, for the pads in `terminal_devices`
below, **Open on Mac**: the Mac's default browser opens it. Only `http` and
`https` without a user name.

Set `terminal_devices` in the private `jevons.json` to the pairing IDs
(from `bin/jevons pad list --json`) of the pads that may open a topic's
command in a new cmux workspace on this Mac, in the topic's repo when the
topic names one. A tap on the pad's "Run on Mac" button, under a block fenced
as a shell (`sh`, `bash`, `zsh`, `shell`), runs the command there, focused,
and the pad is told how it ended; a block the Overseer marked `type-only` (a
word after the fence's language), a bare fence, or any other language is only
typed in at the prompt for the owner to read and run. A topic whose repo is
not on the Mac refuses the tap. Unset leaves the feature off.
cmux need not be running: if it is installed but not running, the service
starts it in the background and waits up to 8 s for its socket. Its socket must
be open to other programs of the owner's
account (`automation.socketControlMode` set to `automation` in
`~/.config/cmux/cmux.json`, or Settings › Automation); otherwise (not installed,
not up in time, or the socket refuses the service) the command
goes to Terminal, the first use of which asks on the Mac whether Jevons may
control Terminal, and the pad says why it was not cmux. The design and its
threat analysis are in [docs/design/open-on-mac.md](docs/design/open-on-mac.md).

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
are the total commit count of HEAD (`scripts/build_number.py`), which rises
whenever `jevons/live` moves forward, by merge or fast-forward. A rebuild of the same commit keeps its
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

**A dismissed confirmation is not a refusal.** Android sometimes asks the owner to confirm the
self-update (for instance a second self-update soon after the first). Jevons opens that
confirmation only while it is in front, never from behind another app and not in car mode. An
app switch or Back reports it as an abort. That is offered again: when Jevons comes back to the
front after an app switch, after 2, then 10, then 30 minutes if it was dismissed from inside
Jevons. Nothing says "cancelled"; real failures still show a Retry card. `cv -d -wait
apk-confirm-lab` runs it on the emulator, with the first build installed with update ownership,
which makes Android ask.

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

A pad starts a new interface before it swaps to it, and stays on the one it has
when the start fails. The start-up calls (load, init, restore, first view) are
cold work done once and end at the 2.5 s clock ceiling. The next view is the
test of a frame: it has the 0.25 s of CPU every later call has while the pad is
on screen. Off screen a call ends at the clock ceiling alone, because Android
runs a background process on its slow cores (Android; iOS is 🎯T1551). A start
that ran out of time is tried again after 1 s, doubling to 5 minutes, and at
once when the pad is opened. The service log says `bundle is timeout` or
`refused` with the stage, and the pad's own line `Bundle started in N ms, next
frame M ms` says how near the limits a good start came. A pad that goes on
declining for three minutes raises the notice `<device> is on an old pad
interface` (`internal/service/bundlewatch.go`), cleared when it takes the bundle.

`jevons open URL [--device ID|NAME] [--no-wait]` asks the pad the owner used most
recently to open an https page in its browser, and says in the conversation that it
did (docs/design/open-links.md has the exit codes and the facts behind it).

`bin/jevons pad pair` displays one code in the local terminal. The code expires
in five minutes and gives no chat access. Inspect paired devices with
`bin/jevons pad list`. Grant chat to a named ID using `bin/jevons pad chat ID on`,
withdraw it with `off`, or revoke the device with `bin/jevons revoke` (no argument lists them; a lost device is urgent, see docs/security/tailnet-pairing.md).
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
