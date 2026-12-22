# Live location for a fixed time (🎯T1486)

The owner says "Hey Jevons, send Solomon my live location for the next
hour." Solomon gets a link. It opens a web page that shows where the owner
is until the hour ends, then stops.

The owner's rulings, all from the Fold on 2026-12-19:

- A web page for now. Jevons-to-Jevons comes later.
- "The page needs to be both zero authentication required, but also
  internet accessible and secure from random eavesdroppers."
- "You can't have a dependency on something like Tailscale."

Built so far: the public host, the page, the sealing and the share fact,
with tests. Not built: anything on the Fold. The public host is on the
internet at the family address below. The section "What is built" lists
both.

## How it works

```
Fold ── sealed position, as it moves, over HTTPS ──► public host ◄── page polls, every 5 s ── recipient
  │                                                (ciphertext only)
  └─ share fact (who, from, until) ── sqlpipe ──► Mac service ── sqlpipe ──► Pippa
```

1. The Fold makes a secret of 256 random bits. The link is
   `https://<host>/s#<secret>`.
2. The Fold starts the share on the host and publishes each position to
   it, encrypted with a key that comes from the secret. The Mac is not on
   that path.
3. The recipient's browser loads the page. The page reads the secret from
   the fragment, asks the host for the share's blob, and decrypts it in
   the browser.
4. The host refuses reads and updates at the deadline. A confirmed stop
   removes the share immediately. If the host loses its in-memory state
   the share ends early. Starting again requires a fresh link.

### The rule the family can rely on

Only open a location link at the one exact HTTPS address agreed in
advance. Every link uses that same origin and `/s` path. Only the part
after `#` changes. Never follow a shortener, redirect, alternate host or
lookalike. The sender must pin that address before the first public share.
The family address is `https://share-relay.open-share-host.workers.dev/s`.

The page never asks for anything. No sign-in, download, input, permission
prompt or install banner. If the address differs or the page asks for
anything, close it and check with the sender through the usual channel.

## 1. The share page

### Where it runs

The owner approved Cloudflare Workers Free. One SQLite-backed Durable
Object coordinates all shares. SQLite is the only backend on the
[free plan](https://developers.cloudflare.com/durable-objects/platform/pricing/).
It uses **only instance memory**. No blob, key, hash, id, expiry or alarm
is written to its database.

[Point-in-time recovery](https://developers.cloudflare.com/durable-objects/api/sqlite-storage-api/)
covers 30 days of SQL **and** key-value writes, including `put()`. Deleting
a row would leave old positions recoverable with the link. Keeping even
the active write grant in SQLite could let a restore resume publishing
under a stopped link. Here a restart starts empty and PUT cannot create.
A stop drops the entry and cancels its timer. Expiry has a timer per
share and an independent time check on every read and update. The
guarantee concerns relay recovery, not physical RAM erasure or copies
already obtained by a viewer or hostile operator.

**Availability cost.** A scheduled timer prevents normal ten-second
hibernation. [Cloudflare documents eviction](https://developers.cloudflare.com/durable-objects/concepts/durable-object-lifecycle/)
after 70–140 idle seconds in this state. The same page says a pending
timer holds the object for up to 15 minutes from when it was set, so a
young share may outlast that and an older one does not. Positions can be
five minutes apart, so the phone also reads its own blob back
(`GET /b/<id>`, no token, no position) after 45 seconds without an answer
from the host, and every 10 seconds until one comes. A visible page polls
every five. A phone with no signal and no page open, a runtime restart,
a migration or a deployment can still end every active share. The viewer
sees “ended” and the publisher gets “gone”. Never recreate that link
automatically. The sender must show that sharing ended and offer to start
a new share. A lost blob cannot mean “waiting” here because restoring the
right to write is itself unsafe.

**Why not Workers KV?** [Free limits](https://developers.cloudflare.com/kv/platform/limits/)
are 1,000 writes per day and one per second to the same key. A share on
the highway uses about 240 updates per hour. The daily allowance covers
about 4 h 10 min of that before creation and other writes. A static page alone
cannot hold an update. Hosting on the Mac would make availability depend
on the Mac.

[Workers Free](https://developers.cloudflare.com/workers/platform/limits/)
and [Durable Objects Free](https://developers.cloudflare.com/durable-objects/platform/pricing/)
each allow 100,000 requests per day. One moving share with one viewer
uses at most 240 updates and 720 polls an hour plus setup, assets and
stop. One at rest uses about 12 updates and 70 keep-alives.
One continuously resident 128 MiB object uses about 450 GB-s an hour,
10,800 per day against 13,000 free, shared across all eight shares.
These are account limits. There is no paid fallback.

### The link

- The secret is 32 bytes from the system's random source, in the URL
  fragment. A browser never sends a fragment, so the secret is in no
  request line, server log or Referer header.
- A credential travels only with the bound it was minted for, and dies
  with that bound. Two values come from the secret by HKDF-SHA256. The
  write token does not: it is a separate 32 random bytes from `New` /
  `LiveLocSeal.create`. None of the three gives the secret or another
  value. The create key is sent only to the origin it was issued for,
  and the login keychain holds it only for the production origin. On
  the phone, the last fix and the cadence drawn from it are cleared when
  a share stops and when the next one starts.

| Value | Size | Who holds it | What it does |
|---|---|---|---|
| Public id | 128 bits | The host, and anyone who sees a request | Names the share. It fetches ciphertext only. |
| Read key | 256 bits | Only someone with the link | Opens a position (AES-256-GCM). |
| Write token | 256 bits | The Mac, from the mint, and the publishing phone in memory with a brief encrypted handoff during self-update. Not derivable from the link. The relay keeps its hash in RAM. | Updates or deletes the share. It cannot open a position. |

- A blob is one version byte, a 12-byte random nonce and the ciphertext.
  The public id is bound in, so the host cannot answer one share with
  another's blob. The sealed JSON includes `seq`, zero for the initial wait
  and strictly increasing positive safe integers for fixes. The sender
  must continue the counter across loops and restarts or start a fresh
  share. Every blob is 189 bytes, whatever it holds.
- `relay/vectors.json` fixes the bytes. The Go code, the page and (later)
  the Android host are all held to it.

### Should the host see the position? No.

The Go publisher uses standard-library AES-GCM and the browser uses
Web Crypto. Android will use `javax.crypto`. A passive observer of
the relay sees ciphertext and metadata. The browser needs a secure
context and trusts the host to serve the reviewed page.

### What the host does

| Request | Who may | Result |
|---|---|---|
| `GET /s`, `HEAD /s` | Anyone | The page. The same bytes for everyone. |
| `GET /b/<id>` | Anyone | The blob, or the one "gone" answer. |
| `POST /b/<id>` | The owner's create key | Starts a share: end time, write-token hash, first blob. |
| `PUT /b/<id>` | The share's write token | Replaces the blob. |
| `DELETE /b/<id>` | The share's write token | Removes the share from memory. |

- Unknown, ended and stopped shares, wrong tokens and every other path get
  a byte-identical 404.
- A share lasts 24 hours at most. The host holds 8 at most.
- Provision `CREATE_KEY` from 32 random bytes encoded as 64 lowercase
  hex digits. The Worker rejects missing, malformed and short keys.
  The format check cannot establish entropy. Never choose the digits
  by hand. Every create failure, including duplicate, capacity and
  throttling, has the same 404 response. A successful create necessarily
  confirms authorization. The random key protects against guessing.
- Per Worker isolate, each second admits up to eight POSTs (one full
  set of shares) and 32 blob GETs (four simultaneous viewers per share)
  before the object. A POST is counted only after the create key checks
  out, so an unauthenticated request cannot fill the burst or wake the
  object. A PUT or DELETE whose bearer is missing or not 43 characters
  of base64url is refused the same way, before the object. Excess GETs
  get 429 and the page retries. These counters are shared by callers
  and reset on isolate replacement. Well-formed PUT and DELETE do not
  compete for the burst slots.

### Rotating the create key

The create key is bound to the production origin
`https://share-relay.open-share-host.workers.dev`. There is no overlap
window: the Worker holds one key, and replacing it restarts the Durable
Object, which drops every live share.

1. Generate 32 random bytes and keep them as 64 lowercase hex digits.
   Do not put the digits on a shell command line, in a log, or in the repo.
2. From `relay/`, run `npx wrangler secret put CREATE_KEY` and paste the
   digits at the prompt. That replaces the Worker's key. Shares that
   were only in the object's memory are gone.
3. On the Mac, replace the login-keychain item
   `jevons-live-location-create-key` (account `create-key`) with the same
   digits. `jevons location replay` against the production origin reads
   that item. A lab or loopback origin does not: it needs its own key
   on standard input.
4. Start a new share. An old link still opens the page, and still does
   not grant a write token. The share it named died with the object.

### What the page shows

- Position on a map, accuracy, time of the last update, and when the share
  ends. Nothing else: no name, no contacts, no history, no trail.
- If no update has come for three intervals (45 seconds at least), the dot
  goes grey and the page says how old the position is. The interval is in
  the blob, and the phone sets it so that three of them is when it is
  really late ("Rate and battery").
- On local expiry or the first successful poll after a stop, the map and position leave the screen
  and the page says "This share has ended."
- If the host cannot be reached, the page says so and keeps trying.
- Once the page has read the fragment, it replaces the address with `/s`.
  A reload has no secret, so the recipient opens the Signal link again.
  The secret is not left in the address bar.

### Map tiles

**The fallback** since 21 Dec 2026, and before that the only map. The page
asks OpenStreetMap's own server for tiles by number.

- A tile request carries the tile's number, the viewer's IP address, and
  this host's origin as Referer. It carries no token, no share id, no
  cookie and no path.
- OpenStreetMap's tile policy requires a Referer from web pages, so the
  page sends the origin only. I read the policy on 2026-12-19.
- What the tile server can learn: the viewer's IP, this host's origin as
  Referer, and the tile numbers. At zoom 16 a tile is on the order of
  100–300 m across; at zoom 19, about 35 m. A trail of tiles is the
  movement. Referer is the origin only, the same origin for every share,
  so the tile server can link every share from this family as one owner.
  The Worker's name says nothing further, and the request carries no
  share id.
- A hostile tile server can return a backdrop that is not the real map.
  The page draws the position on whatever image comes back. The position
  itself stays sealed; the picture under it is not.
- The other choice is to serve tiles from the host itself. Then the host
  would learn the area, which undoes the encryption above. Rejected.
- The page draws the map itself. There is no
  map library and no third-party script.

### Google Maps on the share page (live since 2026-12-21)

**Jevons** is the shared Google Cloud project for
Jevons services. Billing is linked. The project enables Map Tiles, Maps SDK
for Android and Maps SDK for iOS, plus the administration APIs for service
usage, API keys and budgets. The A$1 monthly [budget](https://docs.cloud.google.com/billing/docs/how-to/budgets)
covers this project alone. It alerts the billing account's default recipients
at 50% and 100% of actual spend, with no extra channels. It cannot stop charges.

An unused test project was taken off billing to make room; it still exists.
Do not take another project off billing automatically.

An older unbilled Maps project had only the project and service
registrations in Asset Inventory, no API keys and no service accounts.
Google accepted deletion. The other four billed projects are unchanged.
Cloud Monitoring's consumed API request counts over the preceding 30 days
showed one Geocoding request and no tile or native Maps requests across
those four. Geocoding does not consume the 2D tile allowance. This is a
traffic check, not a reconciliation against an invoice.

**The website restriction works.** Google returned 200 for session, viewport
and 2D tile requests with the family origin, and 403 for all three with
either a different origin or no referrer. Keep the Map Tiles API restriction
and `https://share-relay.open-share-host.workers.dev/*`. A copied key is
public and an HTTP client can supply a referrer. Keep the quota even with
the website restriction. All three keys were refused by Text-to-Speech.

The login Keychain account for all three is `$JEVONS_MAPS_ACCOUNT` (default `jevons`).

| Service | Google restrictions |
|---|---|
| `jevons-google-maps-web` | Map Tiles API and the family website |
| `jevons-google-maps-android` | Maps SDK for Android, `com.canticode.jevons` and the SHA-1 of the Android Debug signing certificate the published APKs carry |
| `jevons-google-maps-ios` | Maps SDK for iOS and bundle `com.canticode.jevons` |

The published APKs are debug-signed, so the one certificate on the key is the
one they all carry. Checked 2026-12-22: `apksigner verify --print-certs` on
`jevons-debug-2054c36b3.apk` and on the three earlier published APKs gives that
fingerprint; the key (API key resource `jevons-maps-android` in the Jevons
project) allows exactly it and `maps-android-backend` only; the
APK carries that key. An emulator run showed real tiles with no authorization
error. A release or Play-signed build has a different certificate and needs its
SHA-1 added to the key first. A key that rejects the app is not expected to show "Map
unavailable" (not observed here): the Maps view draws a blank grid under its logo and the
fallback text stays hidden beneath it.

Neither native key is served by the relay. Device builds embed each restricted key in its own signed app.
A future Android signing change needs its own certificate review.

The project has these [daily quotas](https://developers.google.com/maps/documentation/tile/usage-and-billing).
The [global prices](https://developers.google.com/maps/billing-and-pricing/pricing)
are in USD per 1,000 after each monthly allowance at the first paid tier.

| Use | Daily limit | Free per month | Then |
|---|---:|---:|---:|
| 2D tiles | 3,000 | 100,000 | $0.60 |
| Street View tiles | 0 | 100,000 | $2 |
| 3D root tilesets | 0 | 1,000 | $6 |
| Ordinary native maps | Unlimited | Unlimited | Free |
| Paid mobile map loads, each SDK | 0 | 10,000 Dynamic Maps loads shared | $7 |
| Mobile Street View, each SDK | 0 | 5,000 Dynamic Street View loads shared | $14 |

At 3,000 tiles a day the page can ask for 93,000 tiles in 31 days.
That costs $0 if at least that much allowance remains on the **billing
account**. Other projects share it. With none left those tiles could
cost $55.80 at the first paid rate. [Google warns of differences between
quota and billing counts](https://developers.google.com/maps/billing-and-pricing/manage-costs).
Do not promise a zero invoice on the strength of a project quota.

**Browser behaviour.** On opening the first authenticated fix the page
creates a [roadmap session](https://developers.google.com/maps/documentation/tile/session_tokens).
The session request contains rendering options only (English, AU region,
display density, optional dark style), with the site key in the query.
Dense screens use 512-pixel images in 256 CSS pixels. The initial zoom
remains 16. The viewer can zoom from 3 to 19. No library or third-party
script runs. With a valid `MAP_TILES_KEY` Worker secret, only the HTML gains
the public key and permission to contact `https://tile.googleapis.com` for
images and connections. Without it the page uses OpenStreetMap alone.

Google sees the viewer IP, request headers, origin, site key, session,
rendering options, request times, zoom, tile numbers and
[viewport](https://developers.google.com/maps/documentation/tile/2d-tiles-overview#viewport-information-requests).
The viewport covers **whole visible tiles**. It contains coordinates of tile
edges, never the numeric fix or exact screen edges whose midpoint would give
it away. A sequence of tiles can reveal a street, building or trail, even
across IP changes. The page keeps the dot, accuracy, fix time, share id,
fragment and link path out of provider requests. No viewer location is
requested. The relay sees IPs, timing, public ids, deadlines, write
authorisation and sealed blobs. It serves the same page to every viewer.
It receives neither tile numbers nor a position. Trust in the served script
remains essential.

The page fetches visible images and attribution concurrently. It withholds
new Google tiles until the corresponding copyright arrives. The two
[official Google Maps logos](https://developers.google.com/static/maps/documentation/images/Google_Maps_Attribution_Assets.zip)
are embedded locally with 18 px height and clear space on solid backgrounds.
The browser handles HTTP caching under the
[tile policy](https://developers.google.com/maps/documentation/tile/policies).
There is no prefetch or offline store. A failed session, missing credit,
failed tile, 429 or six-second timeout discards Google imagery and credits
together and uses OpenStreetMap for the rest of this viewing. A fallback tile
that fails, or takes 30 seconds, leaves a hole in the map. The page asks for
the lost tiles again after 15 seconds, then less often, or when the viewer
taps Retry. The position status stays visible. Attribution requests bypass
the browser cache, where Google would let their tile bounds stay for 14 days.
Tiles keep Google's one-day private cache. Stop
and expiry remove the map and invalidate outstanding work.

**Before deployment.** Review the [terms](https://cloud.google.com/maps-platform/terms),
including notices, location consent and separation of maps. Run these gates
at the repository root. The second uses the web Keychain item, local Wrangler,
the synthetic Central Park publisher and live providers. Install Playwright's
matching Chromium headless shell first if absent. The browser routes every
family request to loopback to exercise the real origin restriction without
contacting production. The failure checks inject refusals and delays.

```sh
make test-relay
JEVONS_KEYCHAIN_TESTS=1 make test-relay-maps
```

**Deploy only after review, with no active shares.** A Worker update or
rollback can reset the Durable Object, irreversibly ending all its shares.
[Deferred updates](https://developers.cloudflare.com/durable-objects/deployments/durable-objects-code-updates/)
are a small mitigation. The flag below extends the default five minutes
to the maximum 24 hours, the longest possible existing share. Timers keep
the object active. Deferral is best effort and a share started during
deferral can still be cut short. To isolate future page-only releases,
split the public Worker from a separately deployed Durable Object and
bind to it across scripts. That needs a reviewed migration, including a
quiet window for the initial cutover. Do not persist shares to survive it.

From the repository root, record the currently serving version from the
first command as `PREVIOUS_VERSION`. Use a single deploy to add the binding
and code together, preserving `CREATE_KEY`. Keep shell tracing off.

```sh
cd relay
npx wrangler@4 deployments list
(
  set -euo pipefail
  umask 077
  dir=$(mktemp -d "$(scratch-root)/jevons-maps.XXXXXXXX")
  trap 'rm -f "$dir/maps.json" && rmdir "$dir"' EXIT
  security find-generic-password -s jevons-google-maps-web -a "${JEVONS_MAPS_ACCOUNT:-jevons}" -w |
    jq -eR 'select(test("^AIza[A-Za-z0-9_-]{35}$")) | {MAP_TILES_KEY: .}' > "$dir/maps.json"
  npx wrangler@4 deploy --secrets-file "$dir/maps.json" --durable-objects-code-update-mode 'deferred 86400s'
)
```

For rollback, in the same directory, run
`npx wrangler@4 rollback "$PREVIOUS_VERSION"`. Check the active version,
response headers and a fresh synthetic share after either operation.
Rollback cannot restore lost shares. Do not print the configured HTML.

**Existing services.** Hosted voice and speech synthesis are one Cloud
Text-to-Speech integration. The live service enables `speech_keychain`
(service `com.canticode.jevons.speech`, account `google`). Its key
belongs to an older Google Cloud project and is limited to Text-to-Speech. For a future move, review cost and quotas, enable that API
in Jevons, issue a dedicated restricted key, rotate the Keychain entry,
restart consumers and test direct, relayed and sample speech before
retiring anything. Review the current device grant path before rotation.
Recognition and dictation use Soniox (`soniox_keychain`), outside Google
Cloud. No other Google Cloud credential was configured in the standalone
service. No existing credentials moved.

### A map in a topic card (🎯T1512)

Luau places a native Google map, camera, zoom, theme and marker in a
fixed-height area. Gestures scroll the card. The SDK draws its logo and
attribution inside the map, with no Jevons overlays. The facts and Stop
are separate controls even without a key, SDK, tiles or a first fix.
Measuring the card never creates a map. Closing it or hiding the app
releases the map and cancels the iPad read.

The phone shows the last fix accepted by the relay. An iPad advertises
a per-process P-256 public key in its device replica. The service shows
the publisher the public keys of its other chat-enabled pairings. For
each reader the phone wraps only the read key using an ephemeral P-256
key, ECDH, HKDF-SHA256 with the pad-reader context, and AES-GCM bound to
the share id and original deadline. The service projects an envelope
only to its intended reader. The native reader opens the existing sealed
relay blob in memory, with no cache or redirects. Luau follows increasing
sequences while the card is open. It never asks the iPad for a fix.

The viewer tables hold public keys and ciphertext. They carry no fix,
link or plaintext key. Replacing a reader, stopping or expiring withdraws
access. Anyone with the app package can extract its Maps SDK key. The
package, signing certificate and SDK restrictions are essential. Google
receives the viewport when the map loads. The SDK and the operating
system are outside Jevons’ storage and logging guarantees.

| Cost | Native view | Draw 2D tiles in the host |
|---|---|---|
| Money | Ordinary [Android](https://developers.google.com/maps/documentation/android-sdk/usage-and-billing) and [iOS](https://developers.google.com/maps/documentation/ios-sdk/usage-and-billing) maps have no load charge. Omit [map IDs](https://developers.google.com/maps/documentation/maps-static/map-ids/mapid-over), cloud styling and Street View. | Every new tile competes with friends opening the link. At 12 tiles per fresh phone view, 250 views use the day's allowance before panning or following. |
| App size | Android adds a Play services dependency. [Google estimates](https://developers.google.com/maps/documentation/ios-sdk/config) 5.7 MB extra per device-specific IPA on average. Measure the signed APK and thinned IPA deltas before shipping. | Reuse the host's networking and image decoder. Smaller expected binary, but both hosts need projection, gestures, session renewal, attribution and error handling. |
| Battery | Camera animation and continuous GPU work can be expensive. Pause offscreen and when backgrounded. Move the marker without animating every fix. | A still card can redraw only on changes. Following a moving fix costs radio time and image decoding. A 512-pixel square uses four times the decoded memory of a 256-pixel square. |
| Privacy | The SDK runs in the app and receives the camera position. [Android](https://developers.google.com/maps/documentation/android-sdk/play-data-disclosure) collects device and diagnostic data and a pseudonymous identifier. [iOS](https://developers.google.com/maps/documentation/ios-sdk/overview) sends app details and an identifier. | No additional SDK in the process. The same tile and viewport disclosures apply. A mobile client needs its own tested app restriction. Never reuse the website key. |

The separate Keychain items above hold SDK-only keys, bound
to the shipping Android package and signing certificate fingerprints
or the iOS bundle id (both apps use `com.canticode.jevons`). Exclude lab
ids. Keep keys in the host. Disable the SDK's own location layer. Draw
only an authorised fix already available on this device. No extra GPS
subscription. Check the privacy disclosure before loading the SDK and
measure power with the same still and moving replays. The private lab checks the fallback with synthetic fixes. It cannot
verify Google tile access or measure physical battery drain.

## 2. Location on the Fold

**The host primitive, and nothing more:**

- `host.location_start({until_ms})` and `host.location_stop()`.
- Each fix goes to Luau as an event: latitude, longitude, accuracy, time.
- The host runs it in a foreground service of type `location`, so it
  continues with the screen off. Android shows its own notification.
- The host chooses the rate ("Rate and battery"). `LocationRate.java`
  holds the rule and every constant.
- Random bytes are a host primitive. Seal (HKDF and AES-GCM) matches
  `internal/liveloc/seal.go` and `relay/vectors.json`. Luau does not
  call seal: the secret would then be in Luau.
- The create key never reaches the phone. The Mac mints each share
  (`POST /v1/location/create`) with the key from the login keychain,
  puts the share on the public host, and keeps the write token so any
  device can stop it. The phone holds the secret, the write token and
  the link in memory for the life of the process. A lost phone cannot
  start a new share. Ordinarily process death ends publication. Only at
  self-install commit, Android saves a Keystore-encrypted credential for
  the target version with the derived position key, write token, public
  share metadata and last sequence. The link secret and fixes never cross
  this boundary. While committing, no further position consumes a sequence.
  Only the replacement broadcast can resume, within the relay's 70-second
  lifetime and the original deadline, with background location permission.
  The host consumes the credential before requesting fixes. Failure,
  cancellation or Stop discards it. A resumed share cannot offer the link
  again. It can continue to publish and stop.

  The next Luau start, finding the host idle and this
  device's share still open, writes `location_stop` so the Mac takes the
  frozen share off the relay. The pad says Sharing only while the host
  is publishing.

**Luau owns the rest:** the phrase, the confirmation, when to start and
stop, and the card on the pad. The host seals and publishes each fix.

**The fix is never a sqlpipe row.** It goes sealed from the Fold to the
host. So no position is ever on the Mac, and the share runs with the Mac
or the tailnet down. This departs from the brief ("results going to Luau
or sqlpipe") on purpose: results go to Luau only.

**Rate and battery**

The owner, 2026-12-21: "the further from the most recently sent location I
go, the shorter the time threshold is for the next send", with no fence
round that place, and five minutes the longest.

*Sending.* A fix is sent once the time since the last send reaches

    T(d) = 300 s × 20 m / (20 m + d), and never less than 10 s

where d is the distance from the last position **sent**. There is no fence
and no still or moving state. The first position goes at once, and
stopping the share takes it off the host at once.

- **Noise.** With n twice the two fixes' combined accuracy, d is
  √(distance² − n²), and nothing within n. Noise hides a short move whole
  and a long one hardly at all. A fix much sharper than the one sent
  counts as distance too, so a rough first position is soon replaced.
- **A failed send** changes nothing: it is still due, and the next try
  carries the newest fix.
- **Late.** T alone would let a phone lost on a highway look well for
  over five minutes. So each send also promises the next, within four
  times the interval its recent speed calls for (300 s at rest, about 55 s
  on a highway), and the phone keeps the promise even if it has stopped.
  The blob's interval is a third of that promise plus the age of the fix
  and one failed try. A dead phone shows as late in about 95 s on a
  highway, two minutes or so in town and 6½ minutes at rest. After a drive
  ends, two or three sends come sooner than T alone would have them.

*Looking.* From the recent speed, which fades over a minute so that a red
light does not end a drive and is never believed over 70 m/s (one wild fix
can imply any speed), the phone works out when the next send will
fall due and looks three times before then: every 5 s driving fast, 30 s
at rest. At rest it asks Android's fused provider for a balanced fix
(Wi-Fi and masts), and on the move for a precise one. At rest it also arms
the significant-motion sensor, which costs next to nothing and starts
close looking when the phone sets off. If the sensor misses, the 30 s look
catches it.

A partial wake lock is held for the length of the share. Without it a
sleeping phone runs neither the timer nor a request in flight, and the host
forgets the share.

*Old and new*, from `LocationReplayTest`: the shipped rule over made-up
journeys, 200 runs each with drifting noise. Error is between the phone and
the last position on the host. The largest leaves out the tunnel itself,
where neither rule has a fix. "Setting off shows" allows five seconds for
the page's poll and assumes the sensor fires ten seconds after moving.

| Journey | Rule | Sends/h | Fixes/h | Mean error, m | Largest error, m | Longest gap, s | Setting off shows, s |
|---|---|---|---|---|---|---|---|
| Still, indoors | old | 89 | 89 | 16 | 74 | 60 |  |
| Still, indoors | new | 12 | 120 | 17 | 74 | 327 |  |
| Walk | old | 138 | 138 | 30 | 101 | 60 |  |
| Walk | new | 51 | 141 | 58 | 153 | 122 |  |
| Town, with lights | old | 175 | 175 | 129 | 642 | 60 |  |
| Town, with lights | new | 116 | 445 | 101 | 380 | 66 |  |
| Highway | old | 240 | 240 | 209 | 439 | 15 |  |
| Highway | new | 240 | 716 | 236 | 573 | 22 |  |
| Train, 3 min tunnel | old | 209 | 209 | 382 | 298 | 195 |  |
| Train, 3 min tunnel | new | 177 | 519 | 392 | 470 | 185 |  |
| Drive, stop, drive | old | 161 | 161 | 53 | 789 | 60 | 40 (worst 71) |
| Drive, stop, drive | new | 89 | 312 | 76 | 367 | 327 | 25 (worst 35) |
| Drive, stop, drive | new, no motion sensor | 88 | 306 | 77 | 460 | 326 | 28 (worst 45) |

`make -C android test` prints it again and writes what was sent to
`android/app/build/location-replay/`, for `jevons location replay`.

*Battery.* These are estimates, not measurements.

| State | Looks every | Sends every | Accuracy mode | Estimated cost |
|---|---|---|---|---|
| Rest | 30 s | 5 min, keep-alive between | Balanced | 1 to 2% an hour |
| Walk | 20 to 30 s | about 70 s | High (GPS) | 2 to 4% an hour |
| Town | 5 to 10 s | 20 to 30 s | High (GPS) | 4 to 6% an hour |
| Highway | 5 s | 15 s | High (GPS) | 4 to 6% an hour |

At rest the keep-alive now costs more radio than the positions do.

Lab measurement, 19 Dec 2026, under the old rule: a 15-minute moving share
on a reserved lab S24 with a fake fix. The phone was USB-powered
and full (status 5) the whole time, so the level stayed 100% to 100% and
the charge counter did not move. That run does not measure drain. The Fold
figure is still to take, off the charger.

**What the pad shows while a share runs.** Both pads have one map
topic per share. Its countdown uses the local clock and reserves the same
width across ticks. A warning marks late or failed uploads, missing fixes
and Signal problems. The card shows who, the end time, age and accuracy,
and a separated Stop button. Android keeps its foreground notification.
An early stop remains pending until the relay confirms removal or the
deadline passes. The service projects a distinct result even when it
first sees the share and stop together. An update interruption can be
reported before the first window draws. No duration extension is offered.

## 3. "How I normally communicate with Solomon"

**Recommendation: a mapping the owner sets once, by answering a question
the first time.**

| Source | Verdict |
|---|---|
| **A mapping in sqlpipe: name, spoken forms, channel** | Chosen. The first time: "How do you reach Solomon? Signal?" Then it is remembered on every device. The default channel is Signal. |
| Android contacts | Later, for telling two people of one name apart. It needs the contacts permission. It can say that someone has Signal, not that the owner uses it with them. |
| Signal's own data | No. It is encrypted and private to Signal. |
| Watching notifications to learn habits | No. It reads every message on the phone. |

## 4. Sending over Signal

### Two people, by role

A link goes by Signal to two roles and no one else: `self`, the owner's Note
to Self, and `wife`, the one person the owner chose at the Mac (the owner,
22 Dec 2026: "for now it should be only live location and only to my wife").
Jevons knows the role. It never knows her name, number or Signal id.
The Signal sender, a local helper (`/usr/local/libexec/jevons-signal-helper`)
kept outside this repository, holds those,
and enforces the limit itself: two roles compiled in, one template, no text.

| Step | How the role is held |
|---|---|
| The words, on the phone | `M.parse_wife` matches a whole message of plain words: letters, digits, spaces, and `, . - !`. A question, any quote mark or bracket, any other character, or a longer message is left for the agent. |
| Request from the Mac | `--to self` only. There is no Mac, CLI or socket path to her: the service, the pad and the phone each refuse a request for her. |
| Mint | The phone states `to`. The service keeps it with the share, takes `wife` only from the configured phone and never on a Mac request, and sends to her only a share minted that way. |
| Envelope | The sealing key is derived with the role, so an envelope for one does not open for the other. |
| Topic | Says "your wife" from the minted role, whatever a pad's row says. |
| The Signal sender | Looks up that role's own approval, or refuses. One message per share, whatever the role: a link already sent to Note to Self is not sent to her. |

**The rule.** Only the owner's words at their phone cause a message to her.
Each place a request could come from refuses one for her: the socket and
`jevons location`, a `location_request` row, a mint that answers one, and a
pad other than the configured phone.

**What it does not stop.** Every process of the owner's uid on the Mac is
equal to the Jevons service. Such a process can read the create key from the
login keychain, mint a share at the relay, seal its own envelope and pipe
JSON to `jevons-signal-helper send`, which runs without a password. The
sender cannot tell it from the service. What would close it is a key only
the phone holds, pinned in the Signal sender when the owner chooses her and
checked on every send to her, with the phone signing only for words it has
itself read as a request (🎯T1524).

A request for her, said or typed at the phone, starts at once, with nothing
to tap: the owner's own words are the request, and the only person it can
reach is one the owner approved. With no time given it lasts one hour. A time
outside five minutes to a day starts nothing, and says so. "My location"
without "live" starts one only if a time is given. On a pad that cannot share,
the words go to the agent, which can ask the phone.

If the link does not go, or may not have gone, the service ends the share and
the topic says why. Note to Self keeps running with a warning, as before.
Until the owner has chosen her, every request for her ends this way: "Choose
your wife at the Mac first."

### Note to Self

“Send me my live location for an hour” offers **Send to my Signal** and
Cancel. The same Signal choice on a named share sends only to the owner.
Share keeps the Android chooser for other people.

Android encrypts the 32-byte secret with AES-GCM under a separate HKDF
key derived from the existing mint's write token. The public id and
deadline are authenticated. Only the encrypted value enters sqlpipe.
The Mac now has the ability to read a Signal share for its lifetime.
It reconstructs the fixed family link in memory after the envelope opens
under the minted write token and the opened secret's id is that share.
The token is the one stored at mint. It is not derived again from the
secret. It submits the link on stdin to the restricted sender. Only its
self policy accepts this request.

The service saves an attempt before calling the sender. An interrupted or
uncertain result tells the owner to check Signal. The tradeoff is a
possible missed message if the Mac dies before submission. The service
never retries. A confirmed send means the sender returned “sent”, without
claiming the phone has received it.

**Options for other people**

| Option | Owner's cost each time | Setup | Risk |
|---|---|---|---|
| **Share intent to Signal, message filled in** | Two taps: pick Solomon in Signal's list, then send. The phone must be unlocked. | None | Low. A person checks the recipient before anything leaves. |
| signal-cli as a linked device on the Mac | None | Link once by QR code | High. The linked device can read all the owner's Signal messages from then on, and its keys sit on the Mac. It is unofficial and breaks when Signal changes. It needs the Mac, which the owner ruled out for the share itself. A misheard name sends the owner's location with no human check. |
| Accessibility automation | None | Grant the service | High. An accessibility service can read and press everything on the phone. It breaks when Signal's screens change. |
| Copy the link, open the chat | Three actions | None | Low, but slower than the share intent. |

Not yet known: whether Signal accepts a message for a named person without
showing its list. That needs a test on a lab device with a test Signal
account, which is the owner's to allow. If it does, the cost falls to one
tap.

### Requests from the Mac (🎯T1491)

The local service account may request a share to the owner's own Signal
without a tap, and to no one else: a share with the owner's wife starts only
from the owner's words at the phone. This grants that authority to every process with the same uid.
The private notice socket checks both peer uids. There is no HTTP
operation to create a request. The service writes one keyed request to
the configured pairing's chat master, including while the Fold is away.
The ID comes from the pairing registry and is independent of Android's
local pad ID. A new pairing requires an explicit configuration change.

The Fold records the attempt before starting. The host passes the request
ID with the mint and waits for authorisation before collecting fixes.
The Mac checks the pairing, chat grant, duration and two-minute start
deadline before contacting the relay and again before binding the share.
Cancellation or a second mint loses that race and the Mac stops the
unwanted relay share. Only the usual sealed envelope goes back. The
existing Signal sender determines the delivery outcome. A failed
delivery ends the unattended share. The phone and the CLI can both stop it.

## 5. The voice phrase

"send \<name\> my live location for \<duration\>"

- **Parsed on the Fold, in Luau.** It must work with the Mac down. A new
  module holds the parser. `ears.luau` gets one line that offers it the
  turn's words. That keeps clear of the wake-rule work in `ears.luau` and
  `voice.luau`.
- **Durations:** "an hour", "the next hour", "30 minutes", "half an hour",
  "two hours". None given: one hour, and the confirmation says so. Five
  minutes at least, 24 hours at most.
- **Always confirmed**, except for the owner's wife (section 4). The pad says "Share your location with Solomon for
  one hour?" and shows a card with Share and Cancel. "Yes" or a tap
  starts it. Nothing starts on the phrase alone, because a misheard name
  would give the owner's location to the wrong person.
- **Name not known:** the card lists the people it knows and offers "new
  person".
- **Name ambiguous:** the pad asks "Which Solomon?" and lists them. It
  never picks.
- **Phrase misheard altogether:** the words stay as dictation, as any
  unrecognised command does today.
- **Stopping:** "Hey Jevons, stop sharing my location", or the Stop button
  on any device.

## The share fact

A share is a fact, not a message. Nothing is queued, acknowledged or
retried between pad and service.

| Table | Database | Writer | Holds |
|---|---|---|---|
| `location_share` | device | The pad that started it | Share id, recipient, from, until. The link column stays empty. |
| `location_request` | chat | The local service | Request id, pairing, role, duration, deadline, bound share and status |
| `location_attempt` | device | The selected pad | Request id, any failure code, and whether the owner put the failure away (`seen`) |
| `location_signal` | device | The starting pad | Share id and sealed secret for the minted role |
| `location_signal_delivery` | chat | The service | Share id, attempt and finish times, any problem |
| `location_stop` | device | Any pad | Share id, when |
| `location_person` | device | The pad | Spoken name, the name remembered, channel |
| `location_sharing` | chat | The service | Each share for every device: id, device, recipient, from, until, stopped when and where |

- Whether a share is running is a query: not stopped, and `until` not yet
  reached. No row changes at the end time.
- The plaintext link secret is never in sqlpipe or any log. A restart ends
  the share except for the version-bound Android self-update described above.
  A new share needs a fresh link.
- The service's copy of device rows is in memory. It writes no link and no
  position to disk. It learns the write token from the mint, not from a
  link in sqlpipe.

**What each side does on seeing the facts:**

| Seen | By | Reaction |
|---|---|---|
| Own share running | The Fold | Publishes positions to the host |
| Share stopped, or host answers "gone" | The Fold | Stops location updates, empties the link |
| Share stopped | The service | Deletes the share on the host with its write token, until the host confirms or the end time passes |
| Any share running | Every pad | Shows the active icon beside the heading; its sheet has the Stop button |

The service deletes on a stop in case the Fold is out of reach. It asks
only the host named in its own configuration (`location_relay`), so a
device row cannot send it elsewhere. It keeps the write token only until
the host confirms or the deadline passes. Until then, a requested stop
must be shown as pending.

## Threat model

**Assets:** where the owner is, now and over time. That a share exists,
and with whom.

**Trusted:** the Fold, the owner's other paired devices, the Mac service,
the recipient, and the recipient's device and browser.

**Trust boundary.** The network, tile server, request logs and relay
storage need no decryption key. We rely on Cloudflare to serve the
reviewed page and enforce the relay logic.

| Requirement | How it is met | Evidence |
|---|---|---|
| The token cannot be guessed | 256-bit secret. The public id is 128 bits. | `TestABlobGivesNothingAway` |
| TLS everywhere | Use the fixed HTTPS origin. The page sets HSTS. Web Crypto requires a secure context. The Android host must refuse a non-https origin. | Headers test. The Android part is not built. |
| The token is in no log, analytics, Referer or third-party request | It is in the fragment. Requests carry the derived public id. Worker logging is off. Referrer policy is origin only. | Relay tests. Browser run: the page asked for `/s`, `/s.css`, `/s.js`, `/seal.js`, `/b/<id>` and tiles, and nothing else. |
| No third-party script, no CDN that sees the token | The policy allows scripts from this host only, and images from the allowed tile providers only. | Relay test reads every address in the page's files |
| Old links cannot recover a position from relay storage | The object never writes share data. A timer and request checks enforce expiry. | Node rejects any access to object storage and tests expiry and late reads. Local Wrangler restart with the same storage. |
| Stop takes effect when the relay accepts it | DELETE removes the entry. A pending PUT rechecks it before updating. | Node race test and browser poll after stop. |
| Unknown and ended links look the same | One 404, byte for byte. | Relay response comparisons. |
| A passive observer cannot read a position | AES-256-GCM with a key derived from the fragment. | Go and page interoperability vectors. |

**Residual risks**

1. A forwarded link works. A holder can derive the read key and open any
   ciphertext saved while the share was active. The link does not yield
   the write token, so it cannot publish a position or delete the share.
   Send only through a trusted channel to a trusted recipient.
2. History and Signal may retain the link. It cannot retrieve a position
   from a stopped, expired or restored relay. It can still decrypt any
   ciphertext someone saved while the share was active. Screenshots,
   data already in flight and compromised endpoints cannot be recalled.
3. An open page ignores equal or lower sequences, older fix times and a
   changed deadline. It uses the viewer's clock and sealed timestamps,
   never the HTTP Date header. Clock errors can distort age or expiry.
   A new page has no prior sequence. A host can withhold data or replay
   a captured first response. A hostile host could also replace the
   script to steal the fragment. We trust it to serve the reviewed code.
4. The relay sees timing, public ids and IP addresses. Updates go out
   sooner the further the phone has gone, from about 14 seconds on a
   highway to five minutes at rest, and a keep-alive is a GET between
   them. So the relay can tell roughly how fast the phone is moving
   without reading a position. Before, it could tell only moving from
   still. The tile server learns the
   viewed trail (about 100–300 m at zoom 16, about 35 m at zoom 19),
   the viewer IP and the origin, and can link every share by that one
   Referer. A hostile tile server can spoof the backdrop. Local Wrangler
   request lines can include public ids. Keep production request logging off.
5. Burst limits protect the object only. Requests already count against
   Workers quota, and callers can exhaust either daily allowance or crowd
   out legitimate reads and creates. A rejected DELETE is **not a stop**.
   Updates and reads may fail, then resume before the deadline. The Mac
   retries failed stops until confirmation or expiry. A disconnected
   page may keep the last fix until it reconnects or reaches local expiry.
6. A leaked create key can mint shares on the family origin, not only
   fill the eight slots. A recipient who trusts that origin will open
   the attacker's link as if it were ours. The key still cannot open
   someone else's position. Rotate it (see above). There is no overlap:
   the old key dies when the secret is replaced, and the object restart
   ends every live share.
7. Runtime loss ends a share early. This is intentional. Local tests
   cannot exercise Cloudflare's production eviction policy or PITR,
   which [is unavailable locally](https://developers.cloudflare.com/durable-objects/api/sqlite-storage-api/).

## What is built

| Part | Where | State |
|---|---|---|
| Public host | `relay/relay.js`, `relay/worker.js`, `relay/wrangler.toml` | Deployed on Cloudflare Workers Free at `https://share-relay.open-share-host.workers.dev`. |
| Page | `relay/client/` | Built. Seen live, stale and ended in a browser. |
| Sealing and link | `internal/liveloc/`, `relay/client/seal.js`, `relay/vectors.json` | Built. Go and browser code agree on fixed bytes. |
| A stand-in for the Fold | `jevons location replay`, `internal/liveloc/testdata/park-walk.json` | Built. It plays a made-up walk through the real protocol. |
| Share fact | `facts.luau`, `chat.sql`, `internal/service/location.go` | Built: tables, the service's mirror to every device, and the stop on the host. |
| The relay on a loopback port | `relay/serve.mjs` | Built, for tests and labs. It is not the public host. |
| Fold: location primitive, seal primitive, Mac mint | `LiveLocation.java`, `LiveLocSeal.java`, `POST /v1/location/create` | Built. The create key stays on the Mac. |
| Luau: phrase, confirmation, card | `liveloc.luau` | Built. Share opens the sheet and Send to my Signal bypasses it. |
| Signal share intent, the mapping of people | `location_person` | Automatic delivery is limited to Note to Self and the owner's wife. |
| Deployment | `https://share-relay.open-share-host.workers.dev/s` | Deployed on the free plan. Workers Logs and observability are off. |

On 2026-12-20 Cloudflare deployed Worker version
`f346de2a-8577-4340-b1e6-61b2ee75fe58` from Jevons commit
`ca8df787465b55976dec56e3175b174d430c6321` to 100% of traffic. Wrangler
reported `has_preview: false`. A public GET of `/s` returned the Live location
page with HTTP 200, no-store, HSTS, CSP, strict-origin, nosniff and a
permissions policy disabling geolocation, camera and microphone.

**Local verification**

- `node --test relay/` checks the relay, response equivalence, expiry,
  delayed writes, page policy, ordering and fixed vectors.
- From `internal/`, run `go test ./liveloc` and `go test -run Location ./service`
  for the reference publisher, device facts and stop path.
- Follow the [local replay instructions](../../README.md#live-location)
  to exercise the Worker and page with a synthetic walk. Before rollout,
  check a short key, failed creates, request bursts, expiry, a restart
  with unchanged storage, a spoofed Date and a replayed earlier blob.
  Local checks do not certify Fold behaviour. Production smoke on
  2026-12-19 opened a park-walk share at the family address, saw the
  position update, and saw "This share has ended." after stop.

## For the owner to decide or do

1. Agree the one permanent HTTPS address with the family:
   `https://share-relay.open-share-host.workers.dev/s`.
2. The production create key is in the Mac login keychain (service
   `jevons-live-location-create-key`) and as the Worker secret `CREATE_KEY`.
3. The Worker is deployed on the free plan. Verify the public HTTPS
   address with the family before sharing a live link.
4. Accept two taps in Signal for each share, or ask for the zero-tap
   options and their risks to be looked at again.
5. Allow a test Signal account on a lab device, to find out whether Signal
   can open a named chat with the message filled in.
6. Review the Google Maps page and rollout above before switching the live
   site. The native card remains a separate integration.
