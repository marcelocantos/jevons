# Tailnet pairing

An unpaired Jevons app on one of the owner's own devices pairs with no code
and no tap. This note says why that is safe enough, what it trusts, and what
it does not.

## What happens

1. The app finds itself unpaired and calls `POST /v1/pad/pair/tailnet` on the
   service's built-in origin, `https://<mac>.<tailnet>.ts.net:13741`.
2. That origin is `tailscale serve` (tailnet only, never Funnel), which
   terminates TLS and proxies to the service on `127.0.0.1:13741`.
3. The service grants a pairing only if all of these hold:
   - the loopback TCP peer of the request is Tailscale's own proxy process
     (see "Header trust");
   - `X-Forwarded-For` is a single tailnet address (100.64.0.0/10 or
     fd7a:115c:a1e0::/48);
   - `tailscale whois` for that address names an untagged node whose stable
     node id is on the allow-list in `jevons.json` (`tailnet_pairing.nodes`),
     signed in as the owner's login (`tailnet_pairing.user`). Both must match;
   - a pairing window is open for that node. The Mac opens one with
     `jevons pad expect NODE [DURATION]` (ten minutes by default, at most
     24 hours). The install flows open one when they put Jevons on a
     device, naming the device they expect back
     (`jevons pad expect NODE 24h DEVICE`); the service itself closes it on
     that device's first authenticated request, so it is open only until
     the app has been opened once, at most 24 hours, and no watcher has to
     be alive to close it. The device named must be paired and not from
     another node. If the window lapses with the device not back, the flow
     delivers a code instead (at most three times, only while the device
     has still not synced) and never reopens the window or revokes a
     session; that code is bound to the device's node (see "Delivered
   codes"). A window is used once.
   The allow-list and the window are checked under the registry lock after
   the identity checks, so a revoke that lands meanwhile wins.
4. The new device gets chat. Any earlier pairing from the same node, and the
   session the window was waiting for (which may have been paired by code),
   is revoked in the same step, so each device holds one session.

Anything else gets 403, and the app falls back to the code sheet. Every
refusal and grant is logged with the node.

Before any of that, the endpoint refuses what a web page could send: a body
not marked `application/json`, a request without the native clients'
`X-Jevons-Client` header, or one carrying an `Origin` or
`Sec-Fetch-Site: cross-site`. Such a request would need a CORS preflight,
which the service never answers. Tailnet pairing and code pairing each run
at most four checks at once, and take at most ten requests a minute from
any one caller (the caller key is not trusted, so the set of callers is
bounded too). A wrong code guess counts against its caller: three per
caller, and twenty in all before the code is withdrawn. One tailnet peer
cannot burn the code meant for another device; a local process that varies
its claimed address can still use up the twenty, which only withdraws the
code (it has 50 bits, so nobody guesses it).

## Header trust

`tailscale serve` sets `X-Forwarded-For` and `Tailscale-User-*`. The service
also listens on loopback TCP, where any local process could send the same
headers, so headers alone are never trusted.

- **Peer process.** For each pairing request the service finds the one
  process holding the client end of this exact connection, matched on all
  four parts (127.0.0.1:client port to 127.0.0.1:service port; IPv4 only).
  It then checks that *running process*, by pid, with
  `codesign --verify -R`: Apple-anchored, identifier
  `io.tailscale.ipn.macos.network-extension`, signed by the App Store or by
  team `W5364U7YZB`, and its team id is `W5364U7YZB`. A first version read
  the path with `ps -o comm`, which reports a process's own `argv[0]`: a
  local process naming itself after Tailscale's extension passed. Checking
  the running code by pid closes that, and was confirmed against both the
  real extension and such a spoof. The process must also be the one the
  system runs: launchd's child, neither stopped nor traced, and the oldest
  process carrying the extension's signature (a tie fails). That stops a
  freshly spawned copy of the signed extension around a socket someone else
  opened. It does not stop a same-user process that already ran as
  launchd's child from before the current extension started, and then
  execs the extension around its socket: exec keeps the old start time.
  That is inside the accepted same-user risk below.
  `TestTailnetPairingRefusesForgedHeaders` sends forged headers from the test
  process and requires a refusal.
- **Why not a Unix socket.** On this Mac, Tailscale runs as a sandboxed
  network extension, and `tailscale serve` to a Unix socket answers 502 even
  for a world-writable socket in /tmp. It cannot reach one.
- **Headers forged by another tailnet node.** `tailscale serve` overwrites
  them: a caller that sent `X-Forwarded-For: <Pippa's address>` and
  `Tailscale-User-Login: attacker@…` arrived with its own address and the
  owner's login (checked 2026-12-14). The service also takes the user from
  `whois`, never from a header, and refuses a multi-valued
  `X-Forwarded-For`.
- **Any app on an allowed device.** Tailnet identity names the device, not
  the Jevons app on it, so any app on Pippa or the Fold that knows the
  service's address could ask to pair. The pairing window confines that to
  the time between an install and the device's first sync, and the first pairing in a
  window uses it up. The remaining race: a rogue app on that same device,
  already running and polling the endpoint, could take the window before
  Jevons does. Install windows stay open until Jevons next syncs, at most
  24 hours, so the race lasts from the install until the owner first opens
  Jevons. It would get the node's one session and leave Jevons
  unpaired, and nothing in `jevons pad list` would tell the two apart (the
  name is the caller's own). The sign is Jevons left unpaired after an
  install flow ran; `jevons pad revoke NODE` ends the rogue session.
- **Sandboxed apps on the Mac.** A sandboxed app running as the owner
  cannot read jevons.json or the keychain items, but can reach the loopback
  port. It cannot pass the peer check (the sandbox stops it running the
  extension's binary), so the most it can do is use up rate limits.
- **Residual local risk.** A local process running as the owner can already
  read `jevons.json`, run `jevons pad pair` and use the keychain items, so
  forging a pairing would give it nothing new. The peer check stops a local
  process from posing as a tailnet device, not the owner's account from
  acting as itself.

## Delivered codes

A code that Spyder delivers pairs at once with no tap. On iOS it arrives in
the launch environment, which only a developer launch can set; it is read
once and removed. On Android it arrives as an intent extra, and here the
limits are:
- Any app on the device can send that extra. It is honoured only while the
  device is unpaired (or its stored token has been refused), and a forged
  code fails, because only the owner's Mac issues codes.
- The extra is stripped before Luau sees the intent, and ignored when it is
  replayed from Recents.
- Spyder passes it through `adb shell am start`, so a code is briefly
  visible in the Mac's process list and stays in Android's task record.
  A delivered code is therefore **bound to the device's tailnet node**
  (`jevons pad deliver HW BUNDLE NODE [REPLACES]`, which refuses a node off
  the allow-list, and a session to replace that is no longer paired or is
  from another node). Without `NODE`, a delivered code is unbound like a
  typed one and pairs without chat. It is redeemed only by a request that passes the same
  peer check as tailnet pairing (see "Header trust") and whose `whois`
  names that node and the owner's login, checked again under the registry
  lock. Such a pairing gets chat and becomes the node's one session: the
  session it replaces and any earlier one from that node are revoked. The
  right code arriving from anywhere else, a local process or another node,
  has leaked: it is withdrawn at once and the attempt logged. A code that
  is not bound (`jevons pad pair`, shown for typing) pairs without chat
  until the Mac grants it. Either way a code works once, for five minutes.
- After an install, the flow delivers a code only once the device's pairing
  window has lapsed without the device coming back, at most three times,
  and only while the device is still paired and not back. It treats state
  it cannot read as unknown and waits; it withdraws a code that was not
  used by the time it expires, or when the device comes back or is revoked
  meanwhile.

Code pairing has the same web-page guard and per-caller limits as tailnet
pairing, so no page or tailnet peer can burn a live code by guessing.

## Node identity and key rotation

The allow-list holds Tailscale **stable node ids** (`n…CNTRL`), not names or
addresses.

- **Node key rotation and key expiry.** The stable id survives node key
  rotation, so a listed device keeps pairing. An expired node key cannot reach
  the tailnet, so it cannot reach the service either.
- **Re-registering a device** (logging out of Tailscale and back in, or a
  reinstall) creates a new node with a new stable id. It then falls off the
  allow-list and gets the code sheet until the owner adds the new id.
- **Tagged nodes** belong to no user and are always refused.
- **Another user's node** on a shared tailnet is refused even if listed,
  because the login must match.

## A lost or stolen device

**One step:** `jevons pad revoke <device id or node id>`, with ids listed
by `jevons pad list`. Given a device it ends that session; given a node
it ends every session from that node. Either way the node leaves the
allow-list, keeps no session (a node off the list has none) and loses any open window, and any live pairing code is
withdrawn, all under the registry lock, so the device cannot pair again,
even before a restart and even with a pairing request or a delivered code
in flight; revoking the device a delivered code was to replace also takes
that code's node off the list. A device paired with an unbound (typed) code has no node on record;
revoke its node by id as well when it is on the allow-list. Removing the node in the Tailscale admin console also
cuts it off from the tailnet altogether.

**What it can reach until then:**
- the one configured conversation: it can read it and send into it as the
  owner;
- the topics and their answers;
- hosted dictation and speech, within the daily and monthly caps.

**What it cannot reach:**
- other T3 threads;
- T3 itself;
- the service's credentials (the T3 token and provider keys stay in the
  Mac's login keychain);
- the Mac.

## Scope

The service only reaches the tailnet through `tailscale serve`. Nothing
listens publicly, and Funnel is never used.
