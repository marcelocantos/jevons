# Step-up: the owner's fingerprint for an especially unsafe action

Some actions an agent or a pad can start are unsafe enough that the owner
should approve each one, in person. A step-up is that approval: the owner
reads what is asked on a pad (the Fold, Pippa) and approves it with the
device's biometric. Nothing else approves it.

The owner, 2026-12-23: "You can consider the sensitive list a step-up
requirement, so that before you can issue a phrase that you know contains
something that is on a naughty words list or whatever, then you can require
my fingerprint." And: "You could generalize to anything that we consider
especially unsafe actions; for example, some of the cards allow me to run
code on the Mac."

These actions are gated now:

| Action | Gate | Why |
|---|---|---|
| `pair-device`: a paired device getting chat (a delivered code, a tailnet window, `jevons pad chat ID on`, a pairing made again) | The service treats the pairing as having no chat until an enrolled device's fingerprint approves exactly that pairing ("Who is trusted") | A device with chat reads every conversation and sends to agents that have full access to the Mac |
| `enrol-key`: another device's fingerprint key, or a device's changed key | Enrolled only on an enrolled device's fingerprint over that key and its attestation ("Enrolment") | It decides whose fingerprint approves everything else |
| `forget-key`: `jevons stepup forget DEVICE` while another device approves | The key is dropped only when a fingerprint approves dropping that key | It moves who approves toward nobody, which is where the Mac's word is taken |
| `publish`: a push, tag or release of a repo whose committed files or outgoing commits match the owner's sensitive-term list (`confidential-check`) | A hit no longer hard-blocks. The checker asks for a step-up, waits, and passes only on an approval of exactly that repo, commit and set of matches | Publishing is outward-facing and cannot be taken back |
| `run-on-mac`: a tap on **Run on Mac** under a topic's shell block (docs/design/open-on-mac.md) | The service runs the command only when the tap carries the pad's fingerprint signature over that command's digest | It executes code on the Mac as the owner |

Three more are built and wait for their security review
(outbound-messages.md): `send-message`, a message an agent proposed to a
person; `verify-contact`, a person such a message may go to; and
`signal-approvers`, which devices' fingerprints the Signal sender takes. For
these the signature is checked a second time by the program that holds the
Signal credentials, under its own macOS user.

**For every action, the device's host app draws what is signed before it
asks for the fingerprint** ("What the owner sees", below): the summary and
every line of the detail, which for a message is its words and its file and
for Run on Mac is the command whole. The bundle draws the cards; it does not
draw what the fingerprint approves.

Not gated, by what the action can do:

- **Open on Mac** (a `type-only` block, a bare fence, `console`): the words
  are typed at a prompt and nothing runs until the owner presses Return on
  the Mac. The Return is the approval.
- A refusal of a step-up. Refusing is always safe.

The audit of everything else an agent or a pad can do, and which of it
might warrant a step-up, is the last section.

## The shape: action, subject, challenge

One step-up is one **challenge**: a short text the device signs.

```
jevons-step-up/1
action=<publish | run-on-mac | enrol-key | dismiss-warning | pair-device | forget-key | send-message | verify-contact | signal-approvers>
subject=<what exactly is approved, one line>
summary=<the line the owner reads before the fingerprint>
detail=<SHA-256, lowercase hex, of the detail the owner is shown>
nonce=<the challenge's id>
expires=<Unix milliseconds>
```

- Seven lines, in this order, each ended by a line feed, UTF-8, at most
  2,048 bytes. A value has no control or format character. `nonce` is 1 to
  64 of `A-Za-z0-9_-`: random for a challenge the service makes, the
  request's id for a tap.
- `action` is one of the six above and nothing else. The service, both
  hosts and the card refuse any other slug, so a lookalike (`pub1ish`) has
  no heading to pass under and is never signed.
- `subject` is the binding. For `publish` it is
  `repo=<name>;head=<commit>;hits=<digest of the matches>;for=<push, tag or
  release>`.
  For `run-on-mac` it is the block's digest (the SHA-256 of the words, the
  repo and whether a tap runs them). For `enrol-key` it is
  `device=<pairing id>;key=<SHA-256 of the public key>;attest=<SHA-256 of
  the attestation chain as presented, or none>`. For `pair-device` it is
  `device=<pairing id>;cred=<the pairing's credential>;node=<tailnet node, or
  none>`, the credential being a digest of the digest the registry keeps of
  the device's token (never the token or that digest). For `forget-key` it is
  `device=<pairing id>;key=<SHA-256 of the enrolled public key>`.
- `detail` is the digest of the detail's text exactly as the service wrote
  it to the pad (the `step_up.detail` column: `[]` for none, else the JSON
  lines of label and text). **Everything the owner is shown is inside the
  signed bytes or bound by this digest**: the heading comes from `action`,
  the summary is `summary`, when it lapses is `expires`, and the detail
  lines are shown only if their text hashes to `detail`. The host is handed
  the detail text with the challenge and signs nothing when it does not
  match.
- The signature is ECDSA P-256 with SHA-256 over exactly these bytes, DER
  encoded.
- One parser on each side (`stepup.go`, the hosts' `StepUp`) accepts this
  form and nothing else, so the key signs nothing but a step-up. The card
  (`stepup.luau`) draws what is asked out of the challenge text too, not
  from the row's other columns; a row whose challenge it cannot read can
  only be refused.

A new gated action is a new `action` slug added to that list in the service,
the two hosts and the card, with its own rule for `subject`.

## The host primitive

The hosts add three functions and nothing else. Luau starts the prompt and
sees the result. The private key never leaves the device's hardware.

- `host.step_up_key(cb)`: makes the device's step-up key for the
  challenge the service asks, which **the host reads itself** from the
  service's row in the chat replica (`step_up_device.enrol_challenge`). The
  bundle hands it no words: on Android a key made for other words replaces
  the one there, so a bundle that chose them could destroy an enrolled key.
  It **writes
  the key as the host's own fact** (`pad_state`, key `step_up_key`: the
  public key, the challenge, the hardware's certificate chain on Android,
  the platform) and answers `cb({public_key})`; or `cb({problem, code})`
  when the device cannot have one (`no_biometric`, `unavailable`). The
  bundle never writes the key: `pad_state` is not a bundle's to write, and
  nothing a bundle writes is read as a key.
- `host.step_up_sign(challenge, detail, cb)`: checks the challenge's form
  and that `detail` is the text its digest is of, **draws the summary and
  every line of that detail on its own screen**, and only with that screen
  up and all of it shown asks for the biometric and signs the challenge. A detail it
  cannot draw whole is not signed (`code = "invalid"`). `cb({signature})`,
  `cb({cancelled = true})`, or `cb({problem, code})`. `code = "rekeyed"`
  says the key no longer signs (a fingerprint was added, or the app's data
  went); the bundle then asks for a new one.
- `host.step_up_show_key()`: shows the name of this device's key (the
  SHA-256 of its DER, sixteen groups of four) in the host's own dialog. It
  takes nothing from the bundle and tells it nothing. It is what the owner
  compares with a key marked NEW on another device's screen before its
  fingerprint, and with a key a program on the Mac is about to trust
  (outbound-messages.md, "Who approves at the sender"): the one place a key
  hash is shown that nothing on the Mac wrote.

| | Android | iOS / iPadOS |
|---|---|---|
| Key | Android Keystore, EC P-256, `PURPOSE_SIGN`, `setUserAuthenticationRequired(true)`, `setUserAuthenticationParameters(0, AUTH_BIOMETRIC_STRONG)` (every use), `setInvalidatedByBiometricEnrollment(true)`, `setAttestationChallenge(asked)`; StrongBox when the device has one | Secure Enclave, P-256, access control `privateKeyUsage` + `biometryCurrentSet`, `WhenUnlockedThisDeviceOnly` |
| What the owner sees | **The host's own screen first** (`StepUpConfirm`, a full-screen dialog of the activity): heading, summary and every detail line, scrolling, with Cancel and nothing that approves ("One step", below). Over that screen, `BiometricPrompt` with a `CryptoObject` holding the `Signature`: title from the action, description the summary, a face asked to confirm (`setConfirmationRequired(true)`; a fingerprint is unaffected); class 3 biometrics only, no device-credential fallback | **The host's own sheet first** (`StepUpSheet`): heading, summary and every detail line, scrolling, with Cancel and nothing that approves. Over that sheet, `LAContext` with `deviceOwnerAuthenticationWithBiometrics`, then `SecKeyCreateSignature` under that context |
| Stored on the device | The key, in the Keystore. Nothing else: the challenge a key was made for is read from the key's own certificate | The key, in the Secure Enclave and keychain. Nothing else |

### What the owner sees

Neither system prompt can be what the owner reads. Face ID does not show
the reason it is asked with, and Android's `BiometricPrompt` holds a title
and a short description: a summary line, not a message. A summary can also
be honest and still not be the action: "Run on the Mac: make" cut at its
limit, or "a Signal message of 412 bytes", says nothing of the bytes. So
both hosts draw their own screen first, from the bytes about to be signed:

- the heading for the action, by the host's own words;
- the challenge's summary;
- every line of the detail, in order. A line is a label with exactly one
  of a **text** (one line, at most 512 bytes), a **block** (words that run
  over lines, at most 64 KiB, in a fixed-width face, wrapped, never cut) and
  an **image** (a picture's bytes, base64, at most 256 KiB, decoded and
  drawn). At most sixteen lines. The screen scrolls.

The challenge holds the detail's SHA-256, so every line is inside what the
key signs. **What cannot be drawn whole is not signed**: a line of another
shape, a character that does not show (the list is by code point and is the
same in the service, both hosts and the Signal sender:
`testdata/outbound-vectors.json`, `hidden`), a picture that does not decode.
Nothing is tidied for the screen.

What each action puts in its detail:

| Action | Detail the host draws |
|---|---|
| `publish` | "Asked by (not checked)", which the service writes, then the requester's lines (texts, at most fifteen): the matches |
| `run-on-mac` | `Command`: the command whole, as a block |
| `enrol-key` | The device and its key, as the service writes them |
| `dismiss-warning` | None: the summary is the warning |
| `send-message` | To, account, the message's words, the file's text or picture, when it disappears |
| `verify-contact` | Name, where the name is from, account, safety number |
| `signal-approvers` | Each device and its key's hash; a key the Signal sender does not hold yet is marked `NEW: compare with <device>'s own screen`, to be compared with that device's *Show this device's key* before the fingerprint |

A tap on **Run on Mac** draws a second line under the command, `Card`: the
title of the topic or notice that asks, as a text.

**One step** (owner, 2026-12-24: "I don't want that extra prompt, ever").
The words and the fingerprint are on one screen, and there is never a Confirm
or Continue button of the host's before the fingerprint, for any action, on
any platform. A pause is not a prompt, and there is one rule for when the
biometric comes, the same for every action:

> **The prompt is asked for only once the whole detail has been laid out
> clear of the part of the display the system's prompt takes (on Android the
> words' rectangle and the prompt's do not meet, and the end of the words is
> on screen), and has been so, in front and unchanged, for one second
> (`SETTLE_MS`, `StepUpConfirmation.settle`).**

It is held by one gate on each host and by nothing else
(`StepUpConfirm.Gate`, `StepUpGate`), and both the path where everything
fits and the path where the owner scrolls go through it. While the second
runs the screen shows the words and "Asking for your fingerprint…" (iOS:
"Asking you to approve…"), so it is not a screen with only a Cancel on it,
including when several cards are approved in a row. When some of the words
are below, it says "Scroll to the end to approve", and the second starts when
the end comes on screen, so that the scroll is not the answer. A change of
the words' size or place, or leaving the front, starts the second again.

The pause exists because a finger resting on the Fold's side sensor, or a face
that needs no touch, answers a prompt in the frame it appears, before the
words could be read. A face is also asked to confirm: the pause does not
make a glance safe.

**Never under the prompt.** Where the system draws its prompt is the system's
to choose, and it is not always a sheet at the bottom. Measured on the Android
17 emulator of a folding Pixel, which is what the owner's Fold is:

| Display | The system's prompt |
|---|---|
| 600 dp or more on its shorter side (the inner display), any rotation | A sheet against the bottom of the display, 640 dp wide, 487 dp tall with a one-line summary |
| Smaller, upright or upside down (the cover display) | The same sheet, the display's whole width |
| Smaller, on its side | A panel the display's whole height and 640 dp wide, against the left or the right edge: two thirds of the cover display |

The sheet grows with its words: a 200-byte summary at text size 1.3 made it
594 dp on the cover display.

The system's own rule (SystemUI's `PromptViewModel.position`, with
`DisplayStateRepository`) agrees and says more than the emulator showed. A
display of 600 dp or more on its shorter side always gets the bottom sheet.
On a smaller one a quarter turn puts the panel at the right or the left, and
upside down puts the sheet at the **top** where the fingerprint sensor is
under the screen. The emulator's sensor is not, so its sheet stayed at the
bottom there, and an app is not told where the sensor is. So a display that
is not large and is turned at all, as the system counts turns (one quarter on
where the device's `config_reverseDefaultRotation` is set), is given no room:
the cover display upside down is refused as it is on its side.

So the host decides on rectangles, in one function (`StepUpConfirm.place`),
with no list of postures:

- `StepUpConfirm.sheet` gives the rectangle the prompt may take on this
  display for this title and summary: a band across the bottom as tall as
  `sheetDp` (416 dp, plus 33 sp for each line of the title, 21 sp for each of
  the summary and 45 sp of margin; the measured sheets were 28 to 71 dp
  shorter), or the whole display where the prompt is a side panel or may be
  a sheet at the top. The navigation bar's height is added to the band, as
  margin: the sheets were measured with the gesture bar, and three buttons
  are taller.
- The screen keeps that band free at the bottom of the window and lays the
  words out in what is left. Cancel and the hint sit at the top of the band:
  they are for the pause, and the prompt comes over them with a Cancel of its
  own.
- The gate asks only when the words' rectangle, as laid out, and the prompt's
  do not meet, the words have at least 120 dp of height, and the window takes
  the display's whole height (the prompt is placed against the display, not
  the window).

Anything else is refused through one path, each with its own sentence, and
nothing is asked:

| Code | When | The owner is told |
|---|---|---|
| `windowed` | The window does not take the display's whole height: a top-and-bottom split, a pop-up window | "Make Jevons full screen, then tap again." |
| `turned` | The display is turned, or wider than tall, and the prompt leaves the words no room: the cover display on its side or upside down, alone or beside another app | "Turn the device upright, then tap again." |
| `cramped` | The display is upright and there is still no room: text so large that the sheet takes nearly all of it | "This screen has no room for the words above the fingerprint prompt. Use a taller screen or smaller text, then tap again." |

A side-by-side split on the inner display takes the whole height and is
allowed: the sheet is still at the bottom of the display. The step-up journey
measures both rectangles off the screen on both displays, in all four
rotations, before anything else, and again with a 200-byte summary and text
at 1.3; it fails when they meet, and when the prompt is outside the band the
host kept for it.

The screen stays up behind the biometric until it has answered, and goes with
it. `StepUp.sign` is each host's one way to the biometric;
`scripts/approval_one_step_test.py` fails when a path asks for a biometric
anywhere else, its screen grows a button that approves, or a prompt goes
without the pause.

**The screen is what the owner sees, or nothing is asked.** One gate
(`StepUpConfirm.Gate`, `StepUpGate`) stands before every prompt: the screen
is in its window, that window is the one in front, and its end has been on
screen as it is laid out now. A screen that was in front and then was not,
before the biometric was asked for, is **cancelled**: no prompt rises after
whatever came over the words, and there is no button that would raise one.
The owner taps the card again. So do these, with any prompt over the screen:

- the app is left (Home, another app, the screen off);
- the activity is rebuilt or ended (a rotation, a fold or unfold, a change
  of window size). Android does not always rebuild the activity (unfolding
  the emulator with the prompt up changed the display and rebuilt nothing),
  so the screen also ends the approval itself when its configuration changes
  under it;
- a sheet of the app's opens over it, before the prompt or under it.

While an approval is up the host opens nothing over it: `host.open`, an
activity for a result, a permission prompt, the installer's confirmation, the
system's sheet for a Wi-Fi network (`host.wifi_join`), a menu and the key's
own window are refused (`StepUp.showing`). Nothing of the app's alerts over
it either: on Android a notification posted while it is up is held and posted
when the approval ends, and a banner that alerted just before the screen came
up holds the prompt until it has gone (`Notifications.alerting`); on iOS it is
listed and not bannered. `host.step_up_sign` asked for while the app is not in
front answers cancelled with nothing shown. iOS presents nothing a bundle asks
for while its sheet is up, and ends the approval when its scene stops being
active before the biometric was asked for, or goes behind at any time.

**One tap, one prompt.** A module can call `host.step_up_sign` whenever it
likes, end an approval under its prompt (open a sheet; ask for another
orientation) and ask again at once. So each host takes the owner's tap itself,
from **an approval button's own click**: a button the bundle marks
`fingerprint` (`stepup.button`), whose click the host sees begin and end
(`StepUp.clicked`/`clickDone` in `PadViews`; `StepUp.tapped`/`tapDone` in
`ViewTree`). A finger, a keyboard's Enter, TalkBack or VoiceOver, Switch
access and a pointer all make that click, and a module cannot make one. An
approval begins only when `host.step_up_sign` is called while that click is
being handled (`StepUp.claim`, read on the main thread as the call arrives),
with no approval up, and the click is spent by it. A tap on any other button,
a scroll, or a timer's call begins nothing: **refused** with "Tap the button
again to approve", with nothing drawn and nothing asked. The limit: the
bundle says which button is marked, so a module could mark a button that
reads like something else; the host's screen still shows the words of what
would be signed before anything is asked. An approval begun within three
seconds of another's end (`QUIET_MS`) is shown, and its prompt waits out the
three seconds: a finger may still be on the sensor.

On Android a click does not count when **any pointer** of the touch that made
it had another app's window over its own point (`FLAG_WINDOW_IS_OBSCURED`, on
the first finger or a later one, at any event of the gesture;
`StepUp.touched`, fed by `HostSurface.observePointer`). It is refused as
`covered`, saying that another app's window is over the button and to move or
close it. The mark lasts for that gesture only, so a later keyboard or screen
reader click is judged on its own. A window that covers some other part of the
screen (`FLAG_WINDOW_IS_PARTIALLY_OBSCURED`) changes nothing: a dictation
app's bubble marks every touch that way, and on 2026-12-24 that made a Run on
Mac ask for Continue. An accessibility service the owner has enabled can click
a button, as it can any button; the fingerprint and the host's screen still
stand between that and a signature.

**A refusal is seen.** Every refusal of a tap (`covered`, `windowed`,
`turned`, `cramped`, a key that changed, too many attempts) is shown in a
toast for ten seconds (`stepup.sign`), also when the tap was made inside a
command (`acknowledge.absorb` keeps the toast's time), and stays under the
button it is about until the next tap.
A cancel is the owner's own act and says only "Not run.".

What one step gives up, stated plainly:

- **One second is the whole of the reading time the host enforces.** It does
  not tell whether the words were read; a slip on the card's button is stopped
  with Cancel, during the pause or at the prompt.
- **A resting finger still signs as soon as the prompt appears**, after the
  pause. The Fold's sensor is in the side button.
- **A face confirms.** iOS Face ID and Optic ID have no confirm step of the
  system's, and no iPhone or iPad approves yet ("Going live"). Android asks a
  face to confirm, which adds one tap for a face only. No face enrolment on
  the owner's Fold is known: an earlier note here said one was, and nothing
  backed it.

A challenge that
lapses while it is up closes it with nothing signed, and one that claims to
live longer than its action's life is neither drawn nor signed. A pad makes
one for a tap that lives ninety seconds, so Run on Mac, Dismiss, a message,
a contact and the approvers are held to two and a half minutes. The service
makes the other two itself, publish (up to fifteen minutes, ten by default)
and the enrolment of a key (fifteen), so they are held to fifteen minutes and
half a minute for the two clocks. The table is
`internal/service/testdata/step-up-lives.json`; the service's test holds it to
`stepUpLives`, and each host's test holds its own table to the file. A device
whose clock is more than a minute slow sees a tap's own challenge as too far
ahead, and says "check this device's clock" rather than that it is not a
request it can approve. Cancel, back, or the session closing
ends it the same way. On Android no other app's overlay is drawn over the
screen (`setHideOverlayWindows`), and no part of it takes a touch that came
through another app's window. The iOS sheet is used on Touch ID too. While it is up
the host presents nothing a bundle asks for: every such presentation (photo
picker, scanner, share sheet, file dialogs, menus) goes up from
`Presenter.top`, which answers nothing while the sheet is on screen, so the
call is refused as if there were no window.

A PIN or passcode does not approve. On a device with no biometric enrolled
the key cannot be made and the pad says so.

## Enrolment

The service accepts a signature only from a device whose public key it has
enrolled. The rule for enrolling one: **a key is taken only on evidence
that a process on the Mac, or a bundle, cannot make**. That is either the
device hardware's own attestation of the key, or the fingerprint of a
device that already approves. A row is never enough, and neither is being
first.

- `step_up_devices` in `jevons.json` lists the pairing IDs that may approve
  (as `terminal_devices` does for Open on Mac). Empty: no step-up can be
  approved, the checker hard-blocks as before, and Run on Mac only types.
- For each listed device with no key the service publishes a random
  challenge (`step_up_device.enrol_challenge`). The host makes the key for
  it and writes it as its own fact (above). The service reads that fact
  when the device syncs, over the device's authenticated session.
- **Android: key attestation** (`stepup_attest.go`). The attestation is
  what makes a key worth putting to anyone. **It enrols a key by itself only
  while no other device approves** (the bootstrap: the Fold's first key, or
  its first after its own was forgotten). Once a device approves, a further
  device's first key, attested or not, waits for that device's fingerprint
  like any other, as an `enrol-key` challenge that names the key and the
  digest of the attestation it came with. A refusal stands for the key,
  whatever chain it is next presented with. The chain must say all of this,
  each certificate signed by the next:
  - it ends at one of Google's published hardware attestation roots, pinned
    by public key (`testdata/android-attestation-roots.json` is Google's
    list as fetched, and a test holds the pins to it);
  - no certificate but the key's own carries an attestation, so an attested
    key cannot sign a forged one;
  - every issuer says of itself that it is a certificate authority with
    leave to sign certificates (basic constraints CA, key usage
    `keyCertSign`), so a key certified for anything else vouches for nothing;
  - no certificate of the chain, the key's own or an issuer's, is on
    Google's attestation status list (revoked or suspended; see "Revoked
    attestation certificates" below);
  - the attestation challenge is the one the service asked this device;
  - the attestation and the key are in the TEE or StrongBox, not software;
  - and, from the hardware-enforced list alone: it only signs, is EC P-256,
    was generated in the hardware, needs a strong biometric for every use
    (no timeout, no device credential, no "no auth required"), and the
    device's boot is verified and locked;
  - the app that made it is the one named in `jevons.json`,
    `"step_up_app": {"package": "com.canticode.jevons", "signers":
    ["<SHA-256 of the signing certificate>"]}`. With no `step_up_app` no
    Android key is taken, and the pad says why.
  Anything the service cannot read in an attestation refuses it.
- **iOS and iPadOS: not attested.** iOS offers no proof of a Secure Enclave
  key that says what it takes to use it (App Attest proves the app, not
  this key). So an iPhone's or iPad's key is never taken on its own word:
  it waits for the fingerprint of a device that already approves, as an
  `enrol-key` challenge whose card names the device, the key, and that the
  key comes with no proof. With no enrolled device there is nobody to ask,
  and the pad says so. Pippa would be approved on the Fold; for now the
  service puts up no Apple host's key at all, and counts none that is already
  in its book ("Going live", step 4). The card
  says "an iPhone or iPad cannot" only of a device whose host says it is
  one; any other key with no proof is described as one that Jevons on
  Android would have sent proof for, and what the host said is never shown.
- **A key that is put up for approval and refused stays refused** for
  thirty minutes, as a refused request does: the device presents its key at
  every sync, and the owner is not asked again each time. The device says
  so. A device whose name cannot stand at a fingerprint prompt (not one
  plain line of up to 96 bytes, the registry's limit) is told that, once,
  and is not put up at all.
- **A different key from an enrolled device is not taken** either. (Adding
  a fingerprint invalidates the key, so the device makes a new one.) It is
  an `enrol-key` challenge for another enrolled device. With no other
  enrolled device, the owner runs `jevons stepup forget DEVICE` on the Mac;
  the service then asks for a key for a new challenge, and that key needs
  the attestation or a fingerprint like any first key. **`forget` opens no
  way in by itself.**
- **`forget` takes a fingerprint while another device approves.** The
  command then answers that it waits, raises a `forget-key` card (the
  device, its pairing, the key) on the pads, and exits 0 only when an
  enrolled device approved it; the key is dropped by the approval, not by
  the command. Either device may approve: the one forgotten, or the other.
  A refusal stands thirty minutes. The key of the only device that approves
  is still dropped at once: that is the recovery above, it enrols nothing,
  and every pad is warned.
- **Every change to who approves is a warning** that names the device and
  the start of the key's hash: a first enrolment, an enrolment after a
  forget, and the forget itself. It is a topic on every pad
  (`context:stepup/key-<id>`, "Fingerprint approval") that stays until the
  owner dismisses it **with a fingerprint**. Dismiss is a step-up of its
  own, shaped like a tap on Run on Mac: the pad makes a `dismiss-warning`
  challenge whose subject is `warning=<id>;key=<the key's hash>;kind=<enrolled
  or forgotten>` (for a warning about a pairing's chat,
  `warning=<id>;pairing=<the pairing's credential>;kind=<paired or kept>`;
  for fingerprint approval turned off, `warning=<id>;kind=open`) and whose
  summary is the line the service wrote for it
  (`step_up_warning.prompt`: "Dismiss the warning that Fold can now approve
  with key …"), expiring ninety seconds on; the host shows it and signs it;
  the pad writes the challenge and signature in its `seen` row. The service
  takes the warning down only when an enrolled device's key signed exactly
  that, and says why not otherwise (`step_up_result`, id `key-<id>`). **The
  device a warning is about does not dismiss it while another device can
  approve**: a device that got itself enrolled must not be the one to take
  down the notice of it. With no other approver (the Fold alone at first) it
  dismisses its own. **A pad that cannot dismiss has no button, and says
  where to go**: its card's first words are the Mac's
  (`step_up_warning.cannot`), "Dismiss this on Pixel 11 Pro Fold. …", by the
  name of each device that approves. Nothing on the Mac takes a warning down: there is no
  command for it, the notice socket reaches only `notice:` ids, a row with
  no signature is not a dismissal, and time does not. A dismissed warning
  stays in `jevons stepup keys`, with who dismissed it, for 30 days.
- A device that is no longer paired, or no longer listed, loses its key at
  the next start of the service.
- **A key that is not taken is said in both places.** The pad shows why
  under Settings › Devices ("This device is named to approve with your
  fingerprint, and cannot yet. …", in the Mac's words) as well as on any
  approval card and under a Run on Mac block; an enrolled pad's row names
  its key. On the Mac, `jevons stepup keys` lists every device named in
  `step_up_devices` that has no key, with why: refused (the same words),
  waiting for another device's fingerprint, not paired with chat, or no key
  received. It also says how the revocation list stands.
- Enrolments and warnings are rows of `trust.db` in the service's private
  home, which no device is given (`trust.sql`; a `step-up.json` from an
  earlier build is taken once and left as a note of where its facts went;
  when it takes the place of anything already in `trust.db`, every pad is
  warned until a fingerprint dismisses it).
  A decision that cannot be written there changes nothing,
  and neither does a key a device presents: an enrolment, its warning or an
  offer the database does not hold is put back as it was, the device is told
  the Mac could not record it, and it is tried at the next sync. A read
  that fails is never taken for there being nothing: an operation reads the
  whole book first (`factBook.begin`), and one that cannot decides nothing,
  drops nothing, leaves every pad's rows as they are, and says so
  (`notice:jevons/trust` on the pads, an error on the Mac).

What attestation proves, and what it does not:

| Proved by the chain | Not proved |
|---|---|
| The key is in a real device's TEE or StrongBox and was generated there | **Which** device: the chain does not name the Fold. It is tied to the session by the challenge only, so a different real phone, paired and listed, would pass. Listing and pairing are the Mac's files (see Residue) |
| It was made after the service's challenge, for it | That the hardware's certificate was not revoked since the service's copy of Google's list was fetched: a day at most when the refresh works, longer when it fails (the warning then says which copy was used) |
| Every use needs a strong biometric; no PIN, no timeout | That enrolling another fingerprint invalidates the key: the attestation has no field the service can require for it. The app sets it, and the attestation does name the app |
| The device's boot is verified and locked | What the app shows before it asks: an app with the same signing key could word the prompt falsely. It still cannot sign without the fingerprint |
| The app's package and signing certificate | Anything about an iOS device |

### Revoked attestation certificates

Google publishes the attestation certificates it no longer stands behind
(leaked batch keys, mostly: 1,822 entries in December 2026) at
`https://android.googleapis.com/attestation/status`, by serial number
(`stepup_revoked.go`).

- The service fetches it at start and daily, and keeps the copy in its
  private home (`trust.db`). This is the one outside
  call step-up makes; it sends nothing but the request.
- A serial is looked up as lowercase hex and as decimal (the list holds
  both spellings). Any entry for it refuses the chain, whatever its status.
- **A fetch that fails, or an answer that is not the list, leaves the last
  good copy in use, and says so**: in the service log, in `jevons stepup
  keys` ("out of date: …"), and in the warning of any key taken on that
  copy ("checked against the copy of 21 December 2026"). It is tried again
  every fifteen minutes. A copy dated ahead of the clock (by more than ten
  minutes) is no copy, whether it was read from disk or the clock was put
  back since: it would read as fresh until the clock caught up. The kept
  copy is read up to the size a fetch may be (16 MiB).
- **A copy older than thirty days takes no new key**, however it came to be
  that old: the pad says it was fetched over thirty days ago, that no newer
  one could be fetched, and that the key is taken when one can. Keys already
  taken stay, and an old copy still drops a key it names.
- **With no copy ever fetched, no key is taken on its attestation.** The pad
  says the Mac could not fetch the list, and the key is taken when it
  arrives (every open session's key is read again then).
- An enrolled key remembers its chain's serials. When a new copy revokes
  one, the key is dropped at once, every pad is warned ("no longer
  approves: Google has revoked the hardware key that vouches for it"), and
  the same hardware's next key is refused with that reason. A key offered
  with an attestation is checked against the list again when another device
  approves it: a chain revoked in between means the key is not enrolled and
  the offer is withdrawn, with the reason on both pads. A drop the Mac could
  not save to disk still stands, and the pads are still told.

A lab (`jevons lab --step-up`) takes an emulator's software attestation
from any root, because an emulator has no hardware; it still checks the
challenge and the key. The service proper never does.

## Who is trusted

Two grants decide what every other approval is worth: which devices have
chat, and whose fingerprint approves. **Each needs the fingerprint of a
device that already approves, signed over the identity of what is
granted.** Keys are above. This is pairing (`stepup_pairing.go`).

`devices.json` says a pairing *wants* chat; the step-up book says it *has*
it. The service treats a pairing as having chat only while the book holds
an approval of exactly that pairing: its id and its credential. The check
is in the one place the service turns a token into a device (`gateChat`,
from `paired` and `chatDevices`), so every route, session, wake and list
that asks "paired with chat" asks both, and none had to be found
separately.

- Pairing stays as automated as it was. Spyder delivers the code, the app
  pairs, the registry says `chat: true`. Within two seconds the service
  puts the pairing up as a `pair-device` card on the pads: the device's
  name, its pairing id, its tailnet node, and what chat gives it. Approve
  with fingerprint on an enrolled pad gives it chat; until then the device
  is answered as one with chat off.
- The approval is kept with what was signed (`step_up_pairing` in `trust.db`:
  the challenge text and the signature).
- **It is of one pairing.** Chat turned off and on again, a pairing made
  again (a new id and token), or the same id put back under another token
  (a revoke undone by hand) is not the pairing that was approved: the
  approval is dropped and it is asked afresh. A card whose pairing changed
  before it was approved approves nothing.
- **A refusal stands thirty minutes, against the Mac too.** `jevons pad
  trust ID` then answers `refused`, with until when, and makes no card;
  chat turned off and on is the same pairing and the same refusal. After
  that the pairing stays refused until the Mac asks. A card that lapses
  unanswered is put up again half an hour or more after it was, when the
  device next asks for chat or the Mac does, never on a timer. So a process
  that asks in a loop gets one card in half an hour, and does not use up
  the room other approvals need.
- **The card names the pairing by the id the Mac gave it**, in the line the
  fingerprint prompt shows ("Give Pippa (pairing b2c3d4e5f6g7) chat with
  your agents"), because the name is the one the device chose for itself.
  A key's enrolment and a forget say it the same way. The id is in `jevons
  pad list`. See Residue for what this does not settle.
- A pairing's own device cannot approve it, and having chat makes no device
  an approver.
- On the Mac, `jevons pad list` and `jevons stepup keys` say how each
  pairing stands (approved on which device, waiting on which, refused, or
  why it cannot be put up); `pad list --json` gains `ChatApproval` and
  `ChatWaits`. `jevons pad chat ID on` says at once that chat waits for a
  fingerprint and where. `jevons pad trust ID` asks again and waits (exit 0
  approved, 3 refused or a refusal still standing, 4 lapsed, 5 when it
  cannot be asked yet).

**When fingerprint approval is not set up** (`step_up_devices` names no
device) there is no fingerprint to ask for, and pairing is as it was. The
first time a device is named, the pairings that have chat then keep it
(`existing`, each logged); every later one is asked. **Each pairing that
keeps its chat this way, and is not itself a device named to approve, is a
warning on every pad** ("… kept the chat it had when pairings first needed
a fingerprint …") that only a fingerprint dismisses. At the real first time
that is one dismissal for each other pad. It is there for the second time:
`trust.db` deleted and the service started again takes stock afresh,
and a pairing that was still waiting for a fingerprint then keeps chat it
never had. That is now seen on every pad, not only in the log.

**The list emptied.** `step_up_devices` coming to name no device turns the
gate off: every pairing has chat as the registry says, and nothing asks
for a fingerprint. Every pad is warned of it once ("Fingerprint approval
was turned off on the Mac …"), and the warning stays until a device is
named and enrolled again and dismisses it. Stock is then taken afresh,
with the warnings above for whatever has chat by then.

**The bootstrap rule: when nobody can approve.** It is explicit, and it is
the only way chat is given without a fingerprint.

1. The Mac's word for a pairing is taken **only when no other device named
   in `step_up_devices` is paired with chat on**. That is the registry's
   word (`devices.json`), not the book's: a named device whose own chat has
   lost its approval still counts. While one is paired (the Fold with its
   key forgotten, not yet enrolled, or with its chat turned off and on),
   `jevons pad trust` refuses and says what that device needs first: to
   enrol its key when Jevons is next open on it, or to have its own chat
   settled. So neither forgetting the only approver's key nor turning its
   chat off and on is a way to the Mac's word for another device. (A device
   that is itself named is not held up by another named device that has
   lost its approval too, or the two would wait on each other for ever.)
2. **Not within an hour of the last approver going.** When the devices
   that approve go from some to none (the approver's pairing revoked, its
   chat turned off, its key forgotten or revoked, the list emptied), the
   service keeps when (`nobody_since` in `trust.db`), and for an hour
   `jevons pad trust` refuses and says until when. Ending the only
   approver's pairing is how a process on the Mac reaches the Mac's word:
   the owner has that hour to find the Fold dead before another device is
   given chat. A restart does not shorten it. A first setup, where no
   device ever approved, does not wait.
3. The word is a local request to the service with `Confirm` set. `jevons
   pad trust ID` shows the device and the rule and sends it only after the
   owner types the device's id at the terminal (`/dev/tty`, not a pipe or
   an argument). The service cannot see the typing, but it does see where
   the request came from: **`Confirm` is taken only from a process with a
   controlling terminal** (the kernel's word on the socket's peer,
   `noticePeerTTY`). From one with none (an agent's tool, an MCP server, a
   LaunchAgent) the request is answered as if it had no `Confirm`, so it
   gives nothing where nobody can approve (2026-12-24, the audit of agent
   tools). **That is a speed bump, not prevention**: any process of the
   owner's, an agent's tool included, can make itself a terminal (`script`,
   a pty) and send it from there. What stands against that is rules 1 and
   2 and the warning: the word is loud, not prevented.
4. Every pad then shows a warning ("… was given chat on the Mac's word
   alone …") that only a fingerprint dismisses, so it stays until a device
   is enrolled and the owner has seen it. It is in `jevons stepup keys`.

The same shape as a key's bootstrap (the hardware's attestation, with a
warning), and for the same reason: with nobody to ask, the rule is said and
the result is loud, not skipped.

### Every way trust is granted

| Path | What it grants | Needs a fingerprint? |
|---|---|---|
| `jevons pad deliver DEVICE BUNDLE NODE` (a bound code, through Spyder) | A pairing with chat | **Yes** for the chat (`pair-device`). The pairing itself is made as before |
| `jevons pad expect NODE` and `POST /v1/pad/pair/tailnet` (a tailnet window) | A pairing with chat | **Yes**, the same |
| `jevons pad pair` (a typed code) | A pairing without chat | No: without chat it reads and sends nothing |
| `jevons pad chat ID on` | Chat for a pairing | **Yes** |
| A pairing made again (the app reinstalled, a new code for the same node, `REPLACES`) | A new id and token | **Yes**: it is a new pairing. The old approval is of the old credential |
| Chat off, then on | Chat again | **Yes**, afresh |
| A revoke undone (the pairing put back in `devices.json`, by hand or from a backup) | The pairing again | **Yes** if its token changed or the service looked meanwhile (two seconds): the approval was dropped. See Residue for a file put back unchanged within that time |
| `jevons revoke`, `pad revoke`, Revoke on a pad, `pad chat ID off`, `pad withdraw`, `pad close` | Less | No: the safe direction. Revoking the only approver is how the bootstrap rule is reached, an hour later; it also ends that device's own chat |
| A device's first step-up key, hardware-attested, while no device approves | An approver | No: the bootstrap for keys. Warned of on every pad |
| A device's first step-up key while a device approves (attested or not) | An approver | **Yes** (`enrol-key`, over the key and its attestation's digest) |
| A changed key from an enrolled device | That approver's new key | **Yes** (`enrol-key`), by another device; with none, `forget` |
| `jevons stepup forget DEVICE` while another device approves | Fewer approvers | **Yes** (`forget-key`) |
| `jevons stepup forget DEVICE` of the only approver | Nobody approves | No: the recovery for a lone device. It gives nothing (rule 1 above), and is warned of |
| `jevons pad trust ID` while a device approves | Nothing: it asks for the fingerprint | **Yes** |
| `jevons pad trust ID` when nobody can approve | Chat | No: the bootstrap rule (not within an hour of the last approver going), confirmed and warned of. The confirmation is a field any process of the owner's can send: Residue |
| `jevons stepup request`, `status`, `redeem`, `cancel`, `keys` | Nothing. A requester cannot ask for `pair-device`, `forget-key`, `enrol-key`, `run-on-mac` or `dismiss-warning`, and cannot withdraw a pairing's card into an approval | Not applicable |
| `jevons.json` (`step_up_devices`, `step_up_app`, `terminal_devices`, `revoke_devices`, `tailnet_pairing`, …) | Who may approve, run, revoke, pair | No command writes these lists (revoke only takes a node off). They are edited by hand: Residue |
| `devices.json`, `trust.db` written directly | Anything | Residue: the Mac's own files |

## Facts (sqlpipe)

Shared state, each table with one writer. No outbox, ack or retry: the pad
writes that it approved, the service writes what it made of that.

| Table | Database, writer | Key | Meaning |
|---|---|---|---|
| `step_up` | chat, service | rowid; `id` UNIQUE | A challenge the owner is asked to approve: `action`, `summary`, `detail` (JSON lines of label and text, the requester's words), `challenge` (the text to sign), `expires`, `status` (`pending`, `approved`, `refused`, `expired`, `cancelled`), `decided_by` (the device that decided), `can_approve` (whether this device may approve this one), `topic_id`. The detail is blanked when it settles; the row goes ten minutes later |
| `step_up_device` | chat, service | `pk` 1 | Whether this device may approve: `state` (`enrolled`; `waiting`: listed and no key yet; `approval`: its first key waits for another device's fingerprint; `changed`: a different key is offered and waits for approval; `off`: not listed), `key_name` (the start of the SHA-256 of the enrolled key), `approvers` (the devices that can approve now, by name), `enrol_challenge` (what the service asks this device's next key to be made for) and `problem` (why its key was not taken) |
| `step_up_result` | chat, service | rowid; `id` UNIQUE | Why this device's approval of challenge `id` was not taken (`problem`), so a rejected signature is never silent |
| `pad_state`, key `step_up_key` | device, **the host** | (`pad_id`, key) | This device's step-up public key, the challenge it was made for, and on Android its attestation chain. A bundle cannot write `pad_state` |
| `step_up_warning` | chat, service | rowid; `id` UNIQUE | A warning still up, as this device may dismiss it: the `subject` and `prompt` its `dismiss-warning` challenge must hold, and `cannot`, why this device's fingerprint does not dismiss it (`''` when it does) |
| `step_up_answer` | device, pad | rowid; `id` UNIQUE | The owner's decision on challenge `id` on this device: `decision` (`approve`, `refuse`) and, for an approval, the `signature`; or `seen` for id `key-<warning>`, the Dismiss of a warning, with the pad's own `challenge` for it and the `signature`. The newest 20 are kept |
| `terminal_request` (existing) | device, pad | | Gains `challenge` and `signature`: the pad's own challenge for this tap and its signature |
| `terminal_block` (existing) | chat, service | | Gains `prompt`, the summary line for this block, and `detail` with `detail_digest`: the command whole and the card's title, as the lines the host draws before the fingerprint. The service derives all three and the pad copies them into its challenge. A block whose words would not show whole (a hidden character, over 64 KiB) is offered to be typed, never run |

Each pending challenge is also a topic, `context:stepup/<id>`, raised and
cleared by the service with the challenge, so it has a chip, a shade entry
and a snooze like any other waiting thing. The topic says only "Approval
needed": the summary, which for `publish` holds the terms, is on the card
and nowhere a notification shows. The shade entry reads "Approve?" and "Your
fingerprint is asked for.", on every pad, and tapping it opens the card
([wake.md](wake.md), "Facts, not a queue").

## Flow 1: an action something on the Mac wants to take (`publish`)

```
checker ──request──▶ service ──step_up row + topic──▶ pads
                                                     owner reads, taps Approve
                                                     host: fingerprint, signs
service ◀──step_up_answer row (signature)────────── pad
verifies with the device's enrolled key
checker ◀─approved (once)── service
```

1. Something on the Mac asks over the service's local socket
   (`notices.sock`, same user only):
   `jevons stepup request --action A --wait` with the subject, summary and
   detail as JSON on stdin (never in arguments, which other processes can
   read). The service makes the challenge (a random nonce, an expiry ten
   minutes out, fifteen at most), keeps it in `trust.db`, writes the
   `step_up` row to every pad and raises its topic.
2. The pad's card (`stepup.luau`) shows the summary, the requester's detail
   each in a box as the requester's own words, when it lapses, and
   **Approve with fingerprint** and **Refuse**. On a pad that cannot
   approve it says which device can.
3. Approve runs `host.step_up_sign(challenge)`. The signature goes into
   `step_up_answer`. Refuse writes a row with no signature.
4. The service, when that device's facts arrive: a refusal from any paired
   pad with chat refuses the challenge. An approval is taken only if the
   challenge is pending and not lapsed, the device is enrolled, and the
   signature verifies over the challenge's own stored text with that
   device's enrolled key. Anything else is logged, answered in
   `step_up_result`, and changes nothing.
5. The command that asked reads the status once a second from the socket.
   On `approved` it **redeems** the challenge: approved becomes spent in one
   step, and only one caller gets it. It exits 0 on a redeemed approval, 3
   refused, 4 lapsed unanswered, 5 when no device can approve.
   **The approval is its requester's alone.** The reply to a request holds
   a random secret beside the challenge's id, and reading the status,
   redeeming and withdrawing take both; the id is on the pads and proves
   nothing. The service keeps only the secret's digest, `jevons mcp` keeps
   the secret in its own process and never tells the agent, and the log
   names a challenge by a short digest of its id. Every request is a
   challenge of its own, so the same words from somebody else never find an
   approval. The same action, subject, summary and detail, byte for byte,
   take the place of one that still waits: a caller that was killed and
   asks again leaves one card, not two.
6. A refusal stands: the same action and subject asked again within thirty
   minutes is refused at once, so a retrying agent cannot nag.

At most eight challenges wait at once, and twelve may be made in ten
minutes.

### `confidential-check`

The candidate is `scripts/confidential-check` in this repository. It
replaces `~/.local/bin/confidential-check` only after the security review
(see "Going live").

What it scans is what a push of one commit publishes, and that commit is
the one HEAD names when the check starts:

- every file in that commit's tree (`git grep <commit>`), not the working
  tree or the index, which can differ from what is pushed;
- for every outgoing commit (not reachable from a remote-tracking ref), its
  message and the lines it adds, so a term added in one commit and removed
  in a later one is found. A term the file still holds at that commit is
  one place, not two.

`confidential-check --action push|tag|release`: on a hit it prints the
places (never the terms), then asks for a step-up through the installed
service's own binary by its path, `~/.local/bin/jevons-standalone stepup
request --action publish --wait`, not whatever `jevons` is first on PATH:

- subject `repo=<top-level folder>;head=<that commit>;hits=<SHA-256 of the
  sorted matches, each a place and its term>;for=<the action>`;
- summary `<Action> <repo>: N places with <the terms>`;
- detail: the repository, the action, the commit, the terms, then each
  match as its place (a file and line, a commit's message, or a commit and
  the file it adds to) and term, fifteen lines at most with a count of the
  rest. These go to the service on stdin and are shown on the owner's pads
  only. They are not printed, logged or passed as arguments.

**Nothing in the caller's environment chooses what is trusted.** An agent's
shell is the caller, and a variable is not visible in the command it runs:

- The service asked is the installed one. Its home is read from its
  LaunchAgent (`~/Library/LaunchAgents/com.canticode.jevons-standalone.plist`,
  `EnvironmentVariables.JEVONS_HOME`, as `scripts/install_service.py` reads
  it) and must be a private directory of this account. The LaunchAgent
  itself is opened without following a link and must be a regular file of
  this account that neither its group nor anyone else can write. An inherited
  `JEVONS_HOME` is not read: it would let a lab with an emulator's finger, or
  a stand-in, answer "approved". With no LaunchAgent there is nothing to
  ask, and a hit blocks.
- The account's home is the password database's, not `HOME`: the term list,
  the binary and the LaunchAgent are found from it. (`HOME` pointing at a
  directory with an empty list would otherwise pass everything.)
- Git (`/usr/bin/git`) and the service's binary are run by path with an
  environment the checker makes: `HOME`, a fixed `PATH`, `LC_ALL`, and for
  the binary `JEVONS_HOME`. No `GIT_*`, `PATH`, `TMPDIR`, `XDG_*`, `DYLD_*`,
  `DEVELOPER_DIR` or Go variable of the caller's reaches either.
- The interpreter is the Command Line Tools' Python by its path, isolated
  (`-I`: no `PYTHONPATH`, no user site); run any other way the checker
  refuses.

What the caller does choose is the directory it runs in, and so the
repository and commit. The approval names both. `jevons stepup` itself
still takes the service from `JEVONS_HOME`, as every `jevons` command does:
a caller that acts on its answer must name the service as the checker does.

Approved: it prints that the owner approved this action of this repository
at this commit, by its full hash, and exits 0. **Publish that commit by its
hash**: a branch name can move between the check and the push. Refused,
lapsed, no device enrolled, no service binary, the service not running or
too old: it prints why and exits 1, as a hit always did. An empty list
still passes, and an incomplete scan is still 2.

**Run it before the push, never as a pre-push hook.** Git runs pre-push
with the connection to the remote already open, and a hit waits up to ten
minutes for the owner; GitHub drops an idle SSH connection long before
that, so the push would fail after the approval was spent.

Without `--action` a hit is only reported and exits 1, as before. That is
for a caller that looks before it acts (the release skill's discovery): the
owner is asked once, by the call that guards the push or the tag, not by
every look.

The approval is of that repository, commit, set of matches and action, and
is spent by the call that got it. A new commit, a new match or another
action is another request. A release that pushes a branch and then a tag
asks twice.

Not scanned: the names of files and branches, and tags' own messages.

## Flow 2: an action the owner starts on the pad (`run-on-mac`)

The tap is the request, so the pad makes the challenge and one exchange is
enough.

1. The owner taps **Run on Mac**. The pad builds the challenge: action
   `run-on-mac`, subject the block's digest as the service wrote it,
   summary the block's `prompt` as the service wrote it, nonce the request
   id, expires ninety seconds on (the service takes at most two minutes:
   `stepUpRunLife`, the one value every taker of a pad's challenge holds).
   Its detail is one line the service wrote into the block's row, `Command`
   with **the command whole as a block**, and the `detail` line is that
   text's digest. `host.step_up_sign` draws the command on the host's own
   screen and asks for the fingerprint. The prompt's line is a summary and
   may be cut short; the command drawn under it is not.
2. On a signature the pad writes the `terminal_request` row with
   `challenge` and `signature`. On a cancel it writes nothing.
3. The service, after every existing check (allowed device, fresh, the
   ledger, the topic file read again, the digest): it runs the block only
   if the device is enrolled, the challenge parses, its action is
   `run-on-mac`, its subject is the block's digest now, its summary is the
   block's prompt now, its detail is the digest of the command as the
   service holds it now (a challenge over no detail is refused: nothing was
   drawn), its nonce is the request's id, it has not lapsed,
   and the signature verifies with the device's enrolled key. The ledger
   already makes a request id single-use, for thirty days.
4. A tap with no challenge and no signature (an older bundle, or a pad
   that cannot sign) is never run: the command is typed at the prompt for
   the owner to run with Return, and the pad says so, as for a type-only
   block. A tap whose challenge or signature is wrong is refused, with why.

A pad that cannot sign (an older app, no biometric, not enrolled) draws the
button as **Open on Mac** with a line saying why it will not run from here.

## What an agent cannot do

- Approve through any interface: there is no approve command, socket
  request, HTTP route or row an agent can write that the service takes as
  an approval. Only a signature by an enrolled device's key does, and that
  key signs only inside the device's secure hardware after a biometric
  match.
- Reuse an approval: a challenge is redeemed once; its subject names the
  exact thing approved; it lapses in minutes.
- Get another request's approval: every request is its own challenge, and
  its status, its spending and its withdrawal take the secret only its
  requester was given.
- Swap what is approved: the signature is over the challenge text, which
  holds the subject and the digest of the detail, and the service verifies
  it against its own stored text (flow 1) or its own reading of the topic
  file (flow 2).
- Show one thing and sign another: the host shows the heading and summary
  from the bytes it signs and the detail only if it matches their digest;
  the card draws from the same bytes.
- Give a device chat through the product: `pad chat on`, a delivered code
  and a tailnet window only ask; the service gives chat on an enrolled
  device's fingerprint over that pairing. The one exception is the Mac's
  word when nobody can approve and none has for an hour, which a process of
  the owner's can say (Residue): it leaves a warning that stays.
- Enrol a key of its own through the product: a key is taken only with a
  hardware attestation made for the service's challenge while nobody
  approves, and otherwise on an enrolled device's fingerprint. A bundle cannot write the row a key is read from,
  and `jevons stepup forget` changes neither.
- Change who approves unseen: every enrolment that no long-standing key
  vouched for, and every forget, is a warning that only a fingerprint on
  an enrolled device dismisses.

## Residue: what this does not stop

Stated plainly, for the security review.

- **A process running as the owner on the Mac that edits the Mac's own
  files.** It can rewrite `confidential-check`, skip it, edit
  `trust.db`, `jevons.json` (the listed devices, `step_up_app`) or
  `devices.json`, or replace the service. Step-up makes approval impossible
  through the tooling as built; it does not make the Mac tamper-proof
  against its own user. Closing that needs the verifier off the Mac or a
  remote the Mac cannot push to without the device (the audit's
  "pre-receive" recommendation).
- **The bootstrap is the Mac's word, and any process of the owner's can
  say it.** The confirmed request is one message on the notice socket
  (`{Op: "trust", Confirm: true}`), reachable by anything running as the
  same user; the typed id at `/dev/tty` is only what `jevons pad trust`
  does before sending it. Such a process reaches the word through the
  commands as built by ending the only approver's pairing (`jevons revoke`),
  waiting out the hour (rule 2), and sending the request. That cuts the
  Fold off for the whole hour (it must be paired again), and leaves a
  warning on every pad that nothing on the Mac takes down, so it is seen;
  it is not prevented. Prevention needs a secret outside the uid, which
  this design does not have. The same process could write the files instead
  (above). A second enrolled device does not change this: a key needs a
  fingerprint to forget, and a pairing needs none to revoke.
- **Deleting `trust.db`** (weaker than writing it) loses every approval,
  key and warning, and the hour of rule 2 with them. After a restart the
  pairings with chat on keep it, one that was waiting included. That is
  loud (a warning for each that is not a named device, and one when the
  Fold's key enrols again on its attestation) and not prevented.
- **The name on a card is the device's own.** A device that gets hold of a
  pairing code can call itself "Pippa". The signature is over the right
  pairing (id, credential, node), and the line at the prompt now carries
  the pairing's id, so two cards under one name differ; but the owner
  cannot tell from the card which physical device a pairing id is. The
  follow-up is a short code derived from the pairing's credential, shown on
  the new device's own screen and on the card, which the app can compute
  from its token. Not built: it needs both hosts.
- **A refused or lapsed pairing can be put up again by pairing again.** A
  new pairing is a new credential and a new card. That is bounded only by
  the limits every step-up shares (eight waiting, twelve in ten minutes),
  which any local requester can also fill.
- **A pairing put back unchanged.** An approval is of an id and a
  credential. `devices.json` rewritten to drop a pairing and put the very
  same entry back, between two looks of the service (two seconds), keeps
  its approval. It is the same device with the same token, and the Mac's
  own file.
- **Until a new pairing is approved it is paired without chat**, and is told
  what any pairing without chat is told. The app does not yet say "waiting
  for a fingerprint on the Fold"; the Mac's lists do.
- **The bundle is trusted to draw, not to decide.** The pad's Luau is
  served by the service and can write the pad's rows. It cannot forge a
  signature or a key, and what is signed is shown by the host. It can hide
  a card or a warning on the pad it runs on. It cannot dismiss a warning:
  that takes a signature (above), and `jevons stepup keys` lists every
  warning and who dismissed it.
- **The detail lines are the host's on both platforms.** Each host draws
  the summary and every detail line on its own screen (`StepUpConfirm`,
  `StepUpSheet`) from the text whose digest the challenge holds, and signs
  only with that screen up, all of it shown and the pause past ("One step"). A bundle can draw what it
  likes on its own card, but not on that screen, and not lines other than
  the signed ones. What the host cannot vouch for is that the owner read
  them: the screen asks for the end of them to be reached first and waits one
  second, no more.
- **The host app is trusted to show what it signs.** An app built with the
  same signing key, installed on a pad, could word the prompt falsely
  (audit row 16). The debug signing key is a file on the Mac.
- **Attestation's limits**, in the table under Enrolment: it does not name
  the device, revocation is as current as the last fetch of Google's list,
  and iOS has none.
- **The requester's words are the requester's.** The card shows a local
  request's summary and detail as such, under a first line the service
  writes, "Asked by (not checked)": the agent, repo and thread `jevons mcp`
  or the `jevons` command found itself started from. The line cannot be left out or
  forged from the detail (a line labelled so is refused), and the name in it is a claim. Any process of the owner's account
  can ask for a step-up with words of its choosing; the owner's reading is
  the check, and what they read is what is signed.
- **The prompt's place is the system's, and the host's rectangle for it is a
  model.** It is measured on the emulator at every run of the journey ("Never
  under the prompt"), not read from the system, which tells an app nothing of
  where its prompt is. Which side the prompt takes is the system's published
  rule, read from its source and not seen on a device with a sensor under the
  screen. Not measured: the owner's Fold itself (its displays
  are not the emulator's sizes; the rule is in dp and in lines of text, so it
  should carry, and it has not been seen to); three-button navigation but
  for one case on the cover display, measured once and not in the journey
  (the long summary at 1.3: the sheet's top did not move, it gives up room
  of its own to the bar); another maker's prompt (Samsung draws its own); text above 1.3. A prompt
  taller than the model would cover the last of the words. A prompt in a
  place the model does not know (a new Android) is the journey's to catch.
- **Another app's heads-up notification** is a system window over the top of
  the words. It takes no focus and is not hidden, so the gate does not see it.
- **A lost, unlocked, enrolled device** still needs the owner's biometric.
- **Biometric strength** is the platform's (class 3 on Android).

## Tests

- `internal/service/stepup_test.go`: the challenge's form; a real P-256
  key signs; the wrong key, a changed subject, a lapsed or spent challenge,
  an unenrolled or unlisted device and a second redeem are refused; a
  refusal stands; the same subject with another summary or detail is
  another challenge and is not answered by the first one's approval; only
  the three actions are challenges; a first key is taken only on its
  attestation; `forget` opens no way in; a key with no proof needs an
  enrolled device's fingerprint; a changed key with nobody to approve it
  is retried, not stuck; a decision that cannot be kept changes nothing,
  and neither does an enrolment; a refused key is not put up again while
  the refusal stands; a name that cannot be shown is said once; the card
  for a key with no proof says what kind of device sent it;
  a topic says only that an approval waits; a warning stays until an enrolled key signs its dismissal
  (thirteen ways that is not one are refused, an unsigned row among them),
  and the device it is about does not dismiss it while another can.
- `internal/service/stepup_pairing_test.go`: against a real registry in a
  home of its own. A new pairing has no chat from its first request, on its
  own requests and in the service's list alike; the card names the pairing
  and holds neither the token nor the registry's digest of it; no local
  request, no `pad trust` and no withdrawal gives chat; the new device, a
  key that is not enrolled, a signature over another credential and no
  signature do not; the fold's does, and what it signed is kept and is of
  this pairing alone after a restart. Chat off and on, the same id under
  another token, and a card whose pairing changed are asked afresh or
  approve nothing; a revoke leaves nothing. A refusal does not nag and a
  lapsed card waits for the device. The Mac's word is refused while the
  fold is paired with its key forgotten, asks to be confirmed when nobody
  can approve (an hour after the fold went), and leaves a warning no row
  dismisses. With no device named,
  pairing is as it was, and naming one keeps the chat there was. An approval
  the file does not hold does not stand. Forgetting a key waits for a
  fingerprint while another device approves, is refused by a stranger's
  signature, stands refused, is carried out by the approval, and is not
  carried out for a key replaced meanwhile; the only approver's goes at once.
  One test runs the service as it is opened, watchers and all: the new
  pairing's own app is answered `chat: false` and its sync 403 until the
  approval, `pad trust`, `pairings` and `keys` over the real socket know a
  pairing made an instant before, and no request of the socket's gives chat.
- `internal/service/stepup_trust_review_test.go`: what the review of this
  found, each as a test. A snapshot puts back every field of the state,
  whatever is added later (by reflection over the struct). A first look
  that cannot be saved leaves every pairing its chat and the gate off, and
  the next look that can be saved takes stock. A refusal stands against
  twenty `pad trust` in twenty seconds and against chat turned off and on,
  another approval can still be asked for meanwhile, and a lapsed card is
  put up again only half an hour after it was. The fold's chat turned off
  and on does not open the Mac's word for another device. The Mac's word
  waits an hour after the last approver goes, across a restart, and a first
  setup does not wait. A pairing that keeps its chat is warned of, the
  book deleted is warned of for the pairing that was waiting, and only the
  fold's fingerprint dismisses either; a pad with no key is told "Dismiss
  this on Fold". The list emptied is warned of once. Two devices of one
  name differ at the prompt, for a pairing, a key and a forget. A card put
  up again has the registry's name as it is then.
- `internal/service/stepup_attest_test.go`: chains built in the test, with
  a real P-256 key at the end. Each way an attestation can be wrong is
  refused (some thirty-five: the wrong or no challenge, a software or
  unknown security level, a root that is not Google's, a broken or
  over-long chain, an expired issuer, an attestation in an issuer, an
  issuer that is not a certificate authority or may not sign certificates, another
  key, another purpose, curve or origin, no biometric, a device credential,
  a timeout, "no auth required", an unlocked or unverified boot, another
  package or signer, the properties in the software list only), and the
  pinned roots are Google's published ones.
- `internal/service/stepup_revoked_test.go`: a revoked serial refuses the
  chain, as the key's own certificate (hex and decimal), the batch
  certificate or the root, revoked, suspended or merely listed; no list and
  no copy refuse with the reason; the list is kept, read by the next process
  without a fetch, refreshed daily; a failed fetch and an answer that is
  not the list (a sign-in page, `{}`) leave the last good copy in use, marked
  out of date; a key taken on such a copy says so in its warning; an
  enrolled key whose chain is revoked later is dropped, warned of, and not
  taken again. No test asks Google: the fetch was run against the real
  address once by hand (1,822 entries, and a listed serial found).
- `internal/service/terminal_stepup_test.go`: a signed tap runs; unsigned
  only types; a signature over another block, another request or by
  another key is refused, and so is one over no detail or another command
  than the one the row gives the host to draw.
- `internal/cmd/jevons/stepup_test.go`: the command's exit statuses over a
  real socket, and that the socket has no request that approves; `pad
  trust` waits for the fingerprint, takes the Mac's word only on the typed
  id, and `stepup forget` waits when a fingerprint is needed.
- `internal/webpad/luau/stepup_test.mjs`, `terminal_test.mjs`: the card
  drawn from the signed text, Approve and Refuse through a scripted host
  that signs only detail matching the digest, the pad that cannot approve
  and why, the key asked of the host once per challenge and never written
  by the bundle, a warning's Dismiss asking for the fingerprint on a
  challenge for that warning and writing nothing without it, Run on Mac
  asking for the fingerprint.
- Android `StepUpTest`, iOS `tests/StepUp`: each host's challenge parser
  agrees with the service's vectors
  (`internal/service/testdata/step-up-vectors.json`: 8 taken, 56 refused),
  detail is drawn only when it matches the digest and every line of it can
  be shown whole (texts, blocks, pictures; some thirty ways of not being
  that are refused), the characters that do not show are the service's
  list, and on both hosts the gate before every prompt (`StepUpConfirm.Gate`,
  `StepUpGate`): words that fit wait out the pause, words that do not wait
  for their end first, nothing is asked while the screen is not in front, a
  screen that lost the front is over, words that grow below the screen are not
  approved unseen, and (Android) a window that is not the display's whole
  height is refused. One tap, one prompt (`StepUp.Touches`, `StepUpTouches`):
  only an approval button's own click counts, a covered pointer of any finger
  does not, the click is spent by one ask, and an ask soon after an end
  waits. A notification posted
  during an approval is held, not alerted, and posted after it. The settle
  knob is read only in a lab build, only lengthens the wait, and is held to a
  minute at most. The screen's views are
  seen only in the emulator journey below.
- `scripts/confidential_check_test.py`: the checker in a repository and
  home of its own, with a stand-in for the service's binary: a hit passes
  only on `approved` with exit 0; every other ending is a hit; the terms
  are in no argument and no output; the subject changes with the action,
  the commit and the matches; the commit is scanned, not the working tree;
  a term an outgoing commit added and a later one removed is a hit; a
  `jevons` on PATH is not asked; a caller's `HOME`, `JEVONS_HOME`, `PATH`,
  `GIT_DIR`, `TMPDIR`, `XDG_*`, `PYTHONPATH` and `DEVELOPER_DIR` choose
  nothing; without the installed service's LaunchAgent a hit blocks. The
  tests give the checker a scratch home through
  `scripts/confidential_check_harness.py`, which replaces the password
  database's answer inside the process: the checker itself has no switch
  for it.
- `scripts/android_step_up_journey.py` (`cv -d step-up-android-lab`, lab
  pool): on a private emulator with a PIN and one enrolled fingerprint. The
  lab is `jevons lab --step-up`, which answers `jevons stepup` on its own
  socket; its Mac opens nothing. **First, before anything else**
  (`panel_clear`; `STEP_UP_ONLY=panel` runs it alone): on each of the
  emulator's two displays, in each of the four rotations, the Dismiss of the
  enrolment's warning is tapped, the rectangle of the host's words is read
  off the screen during the pause and the rectangle of the system's prompt
  once it is up, and the two must not meet; the host's own account of the
  two (its log line when it asks) must agree with the screen, and the
  prompt must be inside the band the host kept. Where the host refuses
  instead, nothing is asked and the pad says to turn the device upright;
  on the inner display, and on the cover display upright (not upside down),
  a refusal fails the run. The cover display on its side goes first: it is the case the
  check was written for (the prompt is a side panel there). Later
  (`panel_clear_long`) the same with a 200-byte summary, at text 1.0 and
  1.3, where the sheet is at its tallest. The pad's key enrols by itself on the
  Keystore's attestation (software, which only a lab takes), the pad shows
  the warning naming the key, and Dismiss takes it down only on the
  enrolled finger (a cancelled prompt and a strange finger do not). A publish request
  is not approved by a finger that is not enrolled, is approved by the
  enrolled one (`adb emu finger touch`), and the requester exits 0 once.
  Then the publish check itself, `scripts/confidential-check` unchanged, on
  a repository whose outgoing commit holds a listed term: started with a
  `JEVONS_HOME` and `HOME` that point at an empty directory, it asks the
  service its account's LaunchAgent names, which is the lab only because
  the harness above gives it a scratch account (term list, the built
  `jevons` as the installed binary, a LaunchAgent naming the lab's home).
  It waits while nobody answers and exits 0 once the enrolled finger
  approves its card. That is the whole flow, checker to finger and back,
  against a lab; the production path has no way to be pointed at one.
  Refuse ends the requester with 3 and stands. Run on Mac reaches the Mac
  only after the fingerprint; a cancelled prompt reaches nothing. A tap
  through another app's window over the button, by the one finger or by a
  second one while a first rests clear of it, is refused and the pad says why.
  The words are on screen saying the fingerprint is coming, for at least the
  pause, before the prompt. In a split screen that leaves the window short of
  the display's height the tap is refused with the words that say to make
  Jevons full screen, and leaving the split puts it right. Nor does
  an approval whose screen stops being what is in front, each of which ends
  as a cancel with no prompt after it, nothing at the Mac and the app still
  running: Home in the same breath as the tap (the real one-second pause);
  Home with the screen up; Settings started over the screen; the device
  turned during the settle; and the device turned, folded and unfolded with
  the prompt up (the emulator is a folding phone), after each of which the
  enrolled finger signs nothing. It keeps a picture of the system's prompt
  over the host's screen unfolded and folded, taken by the emulator of its
  own panel (the prompt is a secure window, which `screencap` draws black):
  the heading, the summary and the detail stay readable above the prompt,
  and the host's own Cancel is under it. The scenarios with the screen up lengthen
  the settle to twelve seconds through a knob that only a lab build
  reads and that can only lengthen it, to a minute at most
  (`jevons_step_up_settle_ms`), so they do not race a second. A module
  that asks with no tap of the owner's is refused, with nothing shown and no
  prompt; a sheet the module opens over the screen before the prompt ends the
  approval, with nothing asked; a sheet it opens under a raised prompt ends it
  too, and its ask straight after is refused. A pad
  that is not listed is offered Open on Mac, which types; listed again, it
  is asked for a new key and warned of as a first enrolment. A module that
  asks for the fingerprint itself and calls `host.open` in the same breath
  has the open refused, and the prompt that follows is over the host's own
  screen. A module that
  writes an approval of its own, a key of its own as the host's fact, and
  a dismissal of a warning with no fingerprint, has none of them taken, and the requester ends with 4. After `jevons stepup
  forget` the pad's next key is attested again and warned of.

Not tested on a device:

- **A pairing's card on a device.** `pair-device` and `forget-key` are
  tested in the service, the card and the hosts' parsers; neither has been
  approved with a finger on a pad, and a newly paired app has not been
  watched going from no chat to chat when its card is approved. An app that
  predates the two actions cannot sign them: the card says to update it.
- **A real attestation chain.** The policy is tested against chains built
  in the test and an emulator's software chain; no lab phone has a
  fingerprint enrolled, so a chain from real hardware under Google's root
  has not been through it. The first enrolment of the Fold is that test:
  if it is refused, the pad and the service log say which rule refused it
  (and `jevons stepup keys` on the Mac). The rule that every issuer carries
  basic constraints CA and key usage `keyCertSign` is the one most likely
  to meet a real chain it was not written against: it reads "certificate N
  of the proof is not one that may sign certificates".
- **The iOS host** beyond its parser, the sheet's logic and a simulator
  build: the sheet has not been seen on a screen with Face ID or Touch ID
  over it, and the simulator has no Secure Enclave. So the service lists no
  iPhone or iPad as an approver ("Going live").
- Android's StrongBox path (the emulator has none).

## Going live

Nothing here is installed. After the security review:

For the pairing and approver rules ("Who is trusted"), which come after the
steps below were first done:

- At the first start of the new service, the pairings that have chat (the
  Fold, Pippa) keep it, each logged as `existing`. Pippa, which is not
  named to approve, is then a warning on both pads ("Pippa (pairing …) kept
  the chat it had …"): dismiss it once with a fingerprint on the Fold.
  Pippa's own card says "Dismiss this on Pixel 11 Pro Fold" and has no
  button.
- **The Fold's app must be the new one before a pairing can be approved.**
  An app that predates `pair-device` and `forget-key` refuses to sign them;
  the card then says to update it. Install the host on the Fold first.
- From then on a newly paired device shows as a card on the Fold. An
  install flow that waits for the new device to sync waits for that
  fingerprint too: one that delivers another code when the device has not
  synced makes another pairing, and another card (the earlier one is
  withdrawn). Have it read `ChatWaits` from `jevons pad list --json`, or run
  `jevons pad trust ID`, which waits and exits by how it ended.
- A second Android device's attested key is a card on the Fold. An Apple
  host's key is not put up yet (step 4 below), so naming Pippa in
  `step_up_devices` does nothing but make its pad say why.

1. Land the branch on `jevons/live` and install the service.
2. Add to `jevons.json`:
   - `"step_up_app": {"package": "com.canticode.jevons", "signers":
     ["<digest>"]}`, the digest being the SHA-256 of the certificate the
     installed Android app is signed with (`apksigner verify --print-certs
     <the apk>`, "certificate SHA-256 digest"). Without it the Fold's key
     is not taken.
   - `"step_up_devices": ["a2b3c4d5e6f7"]`, **the Fold alone at first**.
     Until a device is listed no step-up can be approved, a hit blocks as
     before, and Run on Mac only types.
3. Install the new host app on the Fold. It needs a fingerprint enrolled in
   the system. At its next start it makes its key, and the service enrols
   it on its attestation: every pad shows the warning "Fold can now approve
   with its fingerprint: key …", which the owner checks against
   `jevons stepup keys` and dismisses. If the attestation is refused the
   Fold says why under any approval card and the service log names the
   rule; nothing is enrolled.
4. **No iPhone, iPad or Mac app approves yet.** The service puts up no key
   from the Apple host (`appleApproves`, off; the host says `ios` on all
   three), whatever `step_up_devices` lists, and the pad says why. Touch ID
   and the Mac's alerts sit in the middle of the screen with nothing reserved
   for the words. Turning it on needs the sheet and the biometric seen
   together on a simulator or a lab device (never the owner's iPad), and the
   words kept clear of it.

   The rule holds for a key already in the book, not only for one being
   offered. What a host says it is is kept with its key (`Platform`,
   `OfferedPlatform`: `ios`, `android`, or `other`), and one test
   (`signerLocked`) says whose fingerprint approves now: the device is
   listed, a key of its is enrolled, and the key is not the Apple host's.
   Everything that takes a signature or names an approver asks it
   (`approversLocked`, an approval, the dismissal of a warning, Run on Mac, a
   message, the Signal sender's list, the pad's own state). A key the Apple
   host put up before the rule is taken down at the next sweep, and when its
   device next presents it. A key kept before the platform was recorded
   approves only if it came with an attestation, which only the Android
   Keystore gives, until its device says what it is at its next sync; what
   it said is not changed by what it says later. `jevons stepup keys` says
   "cannot approve" for such a key, with why.
5. Copy `scripts/confidential-check` over `~/.local/bin/confidential-check`
   (yadm-tracked). Callers that guard a push or a tag pass `--action`, run
   it **before** the push and push the commit it names: the release skill's
   pre-command check (`~/.claude/skills/release`, whose "hard stop" wording
   changes to say a hit needs the owner's fingerprint) and tarnby's
   `scripts/confidential-check.sh`. Not from a pre-push hook. Its discovery
   call stays without `--action`.

## Audit: what else might warrant a step-up

The owner, 2026-12-23: "also do a general audit across the entire
operational and informational surface, and consider other items that might
warrant this kind of step-up."

A step-up costs the owner a pad in the hand and a few seconds. It is worth
that only where the harm is severe or slow to repair and the action is
rare. Routine work (commits, builds, deploys to the owner's own machines,
testing-track builds) gets none.

Read this with one limit in mind. A step-up in the Jevons service stops an
action only when the thing that performs the action checks the approval.
An agent thread with a shell runs as the owner and can do most of what is
below directly. So each "yes" also says **where the check would have to
live** to be more than a rule the agent is asked to follow.

How each row was established: *read* means the code or document was read
for this audit; *brief* means it is taken from the task's description or
the owner's standing instructions and was not inspected.

Ranked by harm and how slowly it is repaired.

| # | Action or information | What it can do or reveal | Worst case | Who can trigger it today | Step-up? | Where the check would live, and why |
|---|---|---|---|---|---|---|
| 1 | Store production: an App Store or Play production release, rollout percentage, listing, price, purchase gate (*brief*) | Ships a build or a price to every player | A bad build or wrong price in production; review cycles and days to repair; cannot be recalled from devices | Any agent thread that can run the release targets with the store credentials on the Mac. Held back by a written rule only | **Yes** | In the release tooling before the store call, and better in a credential broker that hands the store key out only against an approval. A few a month, severe |
| 2 | Driving the owner's own devices through spyder, adb or mobile-mcp (*brief*) | Reads the screen and acts as the owner in every app on the Fold, Pippa or phone | Banking, messages and mail on the owner's phone, operated by an agent | Any agent, when the device is attached and authorised. Held back by "never drive the owner's devices" and spyder reservations | **Yes** | In spyder: a session on a device marked the owner's needs an approval, per session, time-boxed. Legitimate use is rare |
| 3 | Publishing a repository that matches the sensitive-term list | Puts the term on a public remote | Cannot be taken back | Any agent that pushes or releases | **Built** (`publish`) | The checker. Advisory against an agent that pushes without it; a server-side check (a ruleset or pre-receive hook that wants the signed approval) would close that |
| 4 | Run on Mac from a pad card (*read*) | Executes a command on the Mac as the owner | Anything the owner can do | Whoever holds an unlocked listed pad, on a command an agent wrote into the topics file | **Built** (`run-on-mac`) | The service, which is the only thing that runs it. Enforced, not advisory |
| 5 | Pairing a new device with chat, or `pad chat ID on` (*read*: `jevons pad pair`, `pad chat`) | The device reads every conversation and sends messages to agent threads that have full access to the Mac | An attacker's or a wrong device drives the agents | Any process of the owner's on the Mac can make a pairing; it has no chat until approved | **Built** (`pair-device`) | The service, where a token becomes a device. With nobody to approve for an hour, the Mac's confirmed word, warned of and not prevented ("Who is trusted") |
| 6 | A device's step-up key, and `jevons stepup forget` (*read*) | Decides whose fingerprint approves | A device or key the owner did not intend can approve everything above | A listed Android device whose hardware attests the key; any other key only on an enrolled device's fingerprint. `forget` is open to any process of the owner's, and by itself enrols nothing | **Built** (`enrol-key`, `forget-key`): once a device approves, every further key and every forget needs a fingerprint. The first key is taken on its attestation, and the only approver's key is forgotten without one | The service. What remains is the listing in `jevons.json` |
| 7 | Messages to other people in the owner's name with free text: mail (Postie, Gmail connector), Slack, Signal when built (*brief*) | Says anything to anyone as the owner | A wrong or leaked message to a person outside; cannot be unsent | Any agent thread with those tools | **Yes**, for free text or a new recipient | Jevons can gate only senders it runs (the Signal sender in restricted-sending.md, Postie if routed through it). Connector sends are gated by the harness's permission mode, not here |
| 8 | Making a repository public, a new public package name, a force-push to a default branch, deleting a repository (*brief*) | Publishes history, or destroys it on the shared remote | Private history public for good (Go module proxies keep versions forever); lost history | Any agent with `gh` and git | **Yes** for visibility and deletion; branch protection for force-push | `gh` wrappers cannot bind an agent with a shell. Branch protection and an organisation rule on visibility do; a step-up would be the approval those ask for |
| 9 | Live location sharing started by an agent (*read*: `POST /v1/location/create`, the socket's `Location` command, live-location.md) | A link that shows where the owner is until it ends | The owner's whereabouts to whoever holds the link, for up to the share's length | The owner by voice on the phone; an agent through the local socket | **Yes** when an agent starts it; **no** when the owner says it on the phone | The service, on the socket path only. The owner's own spoken request is the approval |
| 10 | Answering an agent's secret card on a pad (*read*: secret-cards.md) | A typed credential goes to the agent thread that asked | A credential typed into a card raised by the wrong thread | Whoever holds the unlocked pad; any thread can raise a card | **Maybe** | The pad, before Save. The owner is already at the pad typing, so it costs little, and it stops a borrowed unlocked pad. Against: the typing is itself deliberate |
| 11 | Keychain items any process of the owner's can read: store keys, signing identities, tokens (*brief*) | Every credential the tools use | All of them copied out | Any agent thread | **Maybe** | macOS itself: the two or three highest-value items (the store keys, the signing identity) can require Touch ID per use. Costs a touch at each release step. Jevons is not the place |
| 12 | Car: any command that unlocks, opens or moves it (*brief*; not read) | Physical access to the car | The car unlocked for someone else | Whatever the car integration exposes to an agent or a pad | **Yes** if such a command exists; reading state **no** | The service, as for Run on Mac |
| 13 | Spending: paid overages, cloud quotas and APIs, ad dashboards (*brief*) | Money | A bill | Any agent with `gcloud` or a dashboard session | **Maybe** | Budgets and caps at the provider bound it better than an approval; a step-up fits a deliberate one-off purchase |
| 14 | Wi-Fi credential delivery to a pad (*read by name only*: `/v1/wifi/credential`) | A network passphrase to a paired pad | The home network's passphrase on a device that should not have it | A paired pad's session | **Maybe**, with row 5 | If only chat-paired devices can ask, gating pairing (row 5) covers it |
| 15 | Geofence and near-home effects that message someone (*read*: near-home.md, geofences.md) | A note to a named person when the owner nears a place | A note at the wrong time | The owner arms each one by voice | **No**; **yes** at arming if a rule could name a new recipient | Arming is the approval. Keep recipients fixed in configuration |
| 16 | Installing a host app on the owner's pads (*brief*: install_pad) | Replaces the code that draws the fingerprint prompt | A host that words the prompt falsely. It still cannot sign without the fingerprint | Any agent, several times a week | **No** | Too frequent. A notice on the pad when its host changes would make it visible |
| 17 | Publishing the pad's Luau bundle (*read*) | Replaces every screen, the approval card included | A card that misdescribes a request; the host's prompt still shows the signed summary | Any agent, many times a day | **No** | Too frequent, and the host prompt is the backstop |
| 18 | Releases of owner tools in the notify set; testing-track uploads (*brief*) | A public minor version; a build for testers | A bad version, repaired by the next | Agents under the standing release rule | **No** | Repairable and routine. The leak case is row 3 |
| 19 | Applets: an agent's Luau on a pad (*read*: applets.md) | A sheet and timers on the pad; no `host` access | A misleading sheet | Any agent | **No** | Cannot reach the step-up primitive or the Mac |
| 20 | Notices and topics from any local process (*read*: the notice socket) | Words on every pad | A misleading notice | Any process of the owner's | **No** | The approval card sets a requester's words apart as the requester's |
| 21 | Commentary and dictation audio to a thread (*read*: commentary.md) | What is said near a device running a development build | Room audio in a thread | Limited by `commentary.devices` | **No** | Continuous; a per-use prompt would end the feature. The device list is the control |
| 22 | Revoking a device (*read*: `pad revoke`) | That pad stops working until paired again | An inconvenience | Any process of the owner's on the Mac | **No** | Safe direction, repaired from the Mac |
| 23 | Deploys and restarts on the owner's own machines: Jevons live, the demo laptop, Loadmon, daemons (*brief*) | Replaces a running program | A broken local service | Agents, by standing order | **No** | Routine and reversible |
| 24 | Attachments the owner adds from a pad; reading sessions, the Drive mirror, local files (*brief*) | Information to an agent thread that already runs as the owner | None beyond what the thread can read anyway | The owner; any agent | **No** | The gate that matters is at the outward transfer (rows 3, 7, 8) |

### What to pick first

- **Rows 5 and 6** are built ("Who is trusted"): a new chat device and a
  new approver each need the fingerprint of a device that already approves.
- **Row 2** is the largest exposure that today rests on a written rule.
- **Row 1** needs a decision about where store credentials live before a
  step-up can be more than a prompt the release script chooses to show.
- Rows 3, 7 and 8 share one gap: an agent with a shell can go around a
  client-side check. The fix is the same for all three, a check on the far
  side (a ruleset, a broker, a sender with the policy compiled in), with
  the step-up as the approval it asks for.
