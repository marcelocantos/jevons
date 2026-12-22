# Restricted sending over Signal

A design to think with, not a build. Nothing was installed, linked or
registered. Facts marked *(unverified)* are reasoned from the protocol or
remembered, not tested or read today.

## Recommendation

**Build our own small sender on Signal's open-source library, with the
policy compiled into it. Link it first to a test account, then to the
owner's account.**

- One Rust program on the Mac, "the sender". It links as a Signal device
  and sends only messages built from an approved template to an approved
  recipient. It has no call that takes text.
- It uses `libsignal` (Signal's own Rust library) for all cryptography and
  `libsignal-service-rs` (about 490 KB of Rust, the library under
  Whisperfish) for the wire protocol. We write no cryptography.
- The same program can link to the owner's account or to a separate Jevons
  account. That is a setup choice and can change later.
- When the sender fails or refuses, the pad falls back to the share sheet
  (two taps) and says why.

One thing can't be designed away. **A device linked to the owner's account
holds the account's private identity key and is sent every message the
owner receives.** Our code can decline to keep or show them, but "cannot
read" is then a property of our code, not of the key. Only a separate
account makes it true cryptographically.

## 1. The sending mechanism

### What "just what I need" requires

| Piece | Needed? | Notes |
|---|---|---|
| Linking by QR code | Yes, once | The phone sends the account's identity keys (ACI and PNI), the profile key, and the keys to the owner's backups and contact storage. The sender keeps the identity keys and profile key and discards the rest at once. |
| Its own prekeys | Yes | Uploaded at linking, topped up, rotated. |
| Fetching the recipient's prekeys, building a session | Yes | One `libsignal` call for each of the recipient's devices. |
| Session and identity store | Yes | A small encrypted SQLite file. |
| A copy to the owner's own devices | Yes | So the message shows in the owner's Signal chat. It is the same send, to our own account. |
| Sealed sender | Later | A plain send works *(unverified)* but shows Signal's server who wrote to whom. Sealed sending needs the recipient's profile key, taken once at setup. |
| Connecting and emptying its queue | **Can't skip** | Signal unlinks a device after 45 days idle, and the queue fills with everything sent to the owner. |
| Decrypting what arrives | **Should not skip** | See below. |
| Groups, attachments, stories, calls, history, usernames, registration | No | Left out entirely. |

**Receiving.** The sender could acknowledge incoming messages without
decrypting them, and sending would mostly still work *(unverified)*. But
it would never see a request to resend, and would run on a path no Signal
client tests. I recommend **decrypt and drop**: decrypt in memory so
sessions stay healthy; act only on delivery receipts, resend requests and
changed keys; write no content to disk, log or sqlpipe.

### Size, effort, upkeep

- **Size:** about 2,000 lines of our Rust on `libsignal-service-rs`. On
  `libsignal` alone, about 5,000, since we would write the websocket,
  linking and message framing ourselves. Start with the first.
- **Effort:** about a week of worker time to a slice tested against a test
  account. The risk is in the receiving edge cases, not in sending.
- **Upkeep:** signal-cli made 14 releases in 2026, about one a month, and
  its README says releases "older than two months may not work correctly".
  Most of that churn is in features we leave out. Expect a few forced
  updates a year, mostly a `libsignal` version bump *(unverified)*.
- **So breakage must be loud.** The sender connects daily and publishes its
  health, so a break shows on the pad before the owner needs it.

### Licence

Both libraries are AGPL-3.0, which asks for source to be offered to people
the program is distributed to or who use it over a network. A tool used
only by the owner triggers neither. To keep it clean, the sender is its own
AGPL program and repository, never compiled into the Jevons service or pad
app. This is my reading, not legal advice.

### Signal's terms and the account

- The terms don't mention third-party clients. They forbid "bulk messaging,
  auto-messaging, and auto-dialing" and use "in unauthorized manners", and
  Signal may end access "anytime for any reason".
- No official statement on signal-cli was found, and no documented ban for
  low-volume personal use. The documented friction is a captcha challenge
  after bursts.
- One message to a relative, on a spoken request, is not what that clause
  is aimed at, but Signal has not said so.
- **Risk to the real account: unlikely, but the loss would be the owner's
  main channel.** A separate account cuts that to nothing.

### Compared

| | Our sender (recommended) | signal-cli behind a policy layer | Separate Jevons account |
|---|---|---|---|
| Set-up | Scan one QR code | Install Java 25 and signal-cli, scan one QR code | A second number that takes SMS, a captcha, then as column 1 or 2 |
| Keys | The owner's identity key, in an encrypted store under its own macOS user | The same key, in plain base64 files | Its own key only |
| Can read the owner's messages | Able to, built not to | Yes: it is a full client and keeps contacts and groups | **No** |
| Policy | Built in: no free-text call exists | Bolted on: its socket has no authentication, so any local process can send anything | Either |
| Fails when | Signal changes the protocol; unlinked after 45 idle days | The same, and when a release goes stale | The same; the number can lapse |
| What the recipient sees | A message from the owner | A message from the owner | A message request from a stranger, to accept once |
| Risk to the real account | Low | Low | None |

Rejected: accessibility automation, which can read and press everything on
the phone. The official Android app offers no send without its screen.

**Mac or Fold?** The Mac first: it is always on and simpler. A send then
needs the Mac reachable for a moment (the share itself still does not).
The Fold can follow, since `libsignal` builds for Android.

## 2. The policy layer

**Representation.** A template is fixed text with typed slots:

```
live_location(link, until)
  text:       "My live location until {until}: {link}"
  link:       https://<share host>/s/<id>#<key>, exact shape
  until:      a time, at most 24 hours ahead
  recipients: solomon
  limit:      3 a day for each recipient
```

- The owner's "patterns" apply to slot values, never to message text.
- **No slot type holds language.** Slots are links of an exact shape,
  times, bounded numbers and fixed choices. Free text is unsendable because
  nothing represents it.
- A recipient is a Signal account id with its identity key pinned, never a
  name or number. Names map onto the list, so a misheard name can only
  reach someone already approved.

**Enforcement.** In the sender, the only process holding the key. Luau, the
model and the Jevons service can only state that a share should be
announced. The sender checks template, slots, recipient and limit, and
builds the text itself.

**Changing the policy.** The policy is a document signed by a key in the
Fold's secure hardware that works only after a fingerprint. The host, not
Luau, shows the exact change. The sender accepts only a signed policy with
a higher version. For the first slice, a command on the Mac behind Touch ID
is enough.

**Audit.** One fact for each send and each refusal: when, template, slot
values (the share id, not the secret link), recipient, policy version and
outcome. The owner also sees each message in their own Signal chat.

## 3. Threat model

| Threat | Answer |
|---|---|
| Prompt injection from a message or web page | The worst outcome is an approved template to an approved recipient within the limit: an unwanted location link to Solomon. The spoken confirmation stays. |
| Compromised Luau module | The same bound. It could hide about 256 bits a message in a link's random part, only to an approved recipient. |
| Other programs on the Mac, including coding agents | The sender runs as its own macOS user and offers templates only. |
| Stolen Mac or key | The disk and store are encrypted. Remedy: remove the device in Signal's linked devices. If the identity key may have been copied, the full remedy is re-registering Signal, which changes the safety number with every contact. |
| Policy drift | The policy is signed and versioned, and each audit row names its version. A mismatch with the sqlpipe mirror is reported. |
| Impersonation | Messages come from the owner's account, so templates must read as the owner's words. A separate account would teach contacts to trust a second sender. |
| Wrong recipient | Pinned account ids, per-template lists, spoken confirmation. If a recipient's key changes, the sender refuses until the owner approves the new one. |

## 4. Credentials

Linking, the key store and the connection to Signal are a service feature,
in the sender. Luau never holds a key, a session or an account id. It can
start a send, stop a share and see results.

## 5. State

sqlpipe holds facts, not a queue.

- **The request is state.** The share fact says "announce to solomon by
  signal". The sender compares shares with its audit and sends what is
  missing, once for each share and recipient.
- **Policy:** a read-only mirror, republished by the sender.
- **Audit and health:** facts written by the sender. Its own append-only
  log is the source of truth, so a tampered row is found.
- Keys, sessions and message content never enter sqlpipe.

## 6. The smallest first slice

One template (`live_location`), one recipient, on the Mac, linked to a
**test account on a lab device**, not the owner's.

The owner's cost for that: allow the test account. Then, to go live:

1. In Signal on the phone, Settings → Linked devices: scan a QR code on the
   Mac. About 30 seconds.
2. Approve the first policy with Touch ID.
3. Pick Solomon from the contacts the phone sends once. The sender keeps
   her row only.

What they'd see: "Jevons sender" under linked devices; after the phrase and
a spoken yes, the message in their own chat with Solomon, and a card on the
pad: "Sent to Solomon 14:02 · delivered". On failure the card gives the
reason and opens the share sheet.

## 7. For the owner to decide

1. **The owner's account, or a separate Jevons account?** I recommend the
   owner's, after a test account. Solomon sees the owner, and the cost is
   that the sender holds the account's key.
2. **Mac first, or wait for the Fold?** I recommend the Mac, with the share
   sheet as fallback.
3. **Decrypt and drop, or never decrypt?** I recommend decrypt and drop.
   Never decrypting is purer and more fragile.

Sources: [signal-cli](https://github.com/AsamK/signal-cli),
[libsignal](https://github.com/signalapp/libsignal),
[libsignal-service-rs](https://github.com/whisperfish/libsignal-service-rs),
[Signal's terms](https://signal.org/legal/),
[linked devices](https://support.signal.org/hc/en-us/articles/360007320551-Linked-Devices).
