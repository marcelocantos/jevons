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
4. The new device is paired with chat on. Where fingerprint approval is set
   up (`step_up_devices`), it has chat only once an enrolled device's
   fingerprint approves that pairing (docs/design/step-up.md, "Who is
   trusted"); until then it is answered as a pairing without chat. Any earlier pairing from the same node, and the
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
- The extra is taken off the intent and kept by the host: Luau hears only that
  a code came (docs/design/secret-cards.md, "Pairing"). It is ignored when it
  is replayed from Recents.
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

**Treat a lost or stolen paired device as urgent.** What a paired device
sends into the conversation reaches the Overseer thread, and that thread
runs with full access on the Mac: it can run commands, change files and use
whatever the owner's account can. So a paired device's token, or the
unlocked device itself, is as good as a session on the Mac. Revoke it the
moment it is missing, before looking for it. (An earlier version of this
note said the Mac was out of a paired device's reach; that is wrong, and
none of the Open on Mac limits, which apply to the topic buttons, apply to
a message typed into the conversation.)

### Revoking fast

Any one of these ends a device in one step; use whichever is to hand.

1. **On the Mac:** `jevons revoke` lists the paired devices (id, name, tailnet
   node); `jevons revoke DEVICE` ends one. DEVICE is its id, its tailnet node
   id (that ends every session from the node) or its name when only one
   device has it. The older `jevons pad revoke <device id or node id>` does
   the same by id.
2. **From another paired device:** Settings, Devices, Paired devices lists
   them, and Revoke (then Revoke again, to confirm) on the lost one ends it.
   This works only from a device named in `revoke_devices` in `jevons.json`
   (pairing ids, as for `terminal_devices`), and never on the device in your
   hand: it cannot end itself. The service acts on a fresh tap only, and
   answers under the device ("Revoked." or why not).

   **List as few devices in `revoke_devices` as you can, ideally one that
   stays with you.** A device named there can end every other device's
   pairing, so a stolen one that is named there can revoke the others and keep
   itself paired: the owner's own phone is then the one cut off. Only the
   Mac's `jevons revoke` recovers from that: run it for the stolen device first. The list is the pairing
   ids a lost device is cut off *from*; treat a device on it as being as
   trusted as the Mac's own command line.
3. **In Tailscale:** remove the node in the admin console. That cuts it off
   from the tailnet altogether, so it cannot reach the service at all, but it
   does not end the pairing; do it as well, not instead.

What a revoke does, at once (the first two together under the registry lock):

- The device's token stops working. Every request is checked against
  `devices.json`, nothing is cached, so its **very next request** is refused
  (401); there is nothing to restart and no delay. A request that was already
  in flight when the revoke landed is not cut short: it may still be answered
  from the session it had found, until the service drops that session, which
  it does within two seconds (or at once, for a revoke made from a pad); it
  then answers 410, and the device is given no new session or conversation
  file again.
- Its tailnet node leaves the allow-list, keeps no session (a node off the
  list has none) and loses any open pairing window, and any live pairing code
  is withdrawn, so the device cannot pair itself again, even with a pairing
  request or a delivered code in flight. Revoking the device a delivered code
  was to replace also takes that code's node off the list. A device paired
  with an unbound (typed) code has no node on record; revoke its node by id as
  well when it is on the allow-list.
- Its conversation (`chat-<hash>.db` and the files sqlite keeps beside it) is
  deleted, so the history and pictures it was shown are not left on the Mac for
  a device that is gone. A running service closes the device's session within
  two seconds and deletes the file again if it was written meanwhile. Only an
  explicit revoke deletes it: a device that merely pairs again from the same
  node leaves the old file where it is.

To bring a device back after a revoke, pair it again the usual way; a node
that was on the allow-list has to be added to it again.

Tokens are not rotated by a revoke because nothing else shares one: each
device has its own, so revoking one never touches another.

**What it can reach until then:**
- the one configured conversation: it can read it and send into it as the
  owner, and what it sends is run by an agent with full access (above);
- the topics and their answers;
- hosted dictation and speech, within the daily and monthly caps;
- the home Wi-Fi's name and passphrase, only if it is named in
  `wifi_devices` (otherwise the service answers 403).

**What it cannot reach directly:**
- other T3 threads, except through the agent it can instruct;
- T3 itself, except through that agent;
- the service's credentials (the T3 token and provider keys stay in the
  Mac's login keychain), except through that agent, which runs as the owner.

The common thread: the agent the conversation reaches is the weak point. A
paired device does not need to break anything to use it; it only needs to be
unlocked, or its token copied. Whether messages from a paired device should
reach the agent with less authority than the owner's own is a decision this
note does not make.

## Scope

The service only reaches the tailnet through `tailscale serve`. Nothing
listens publicly, and Funnel is never used.
