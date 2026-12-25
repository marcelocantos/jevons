# Closed-app alerts (wake push)

A pad's notifications are a projection of its chat replica, raised by the
bundle (topicnotice.luau, notices.luau). A pad whose app is not running
projects nothing. The service therefore wakes it. On Android, and for an
iOS wake that only takes alerts down, the push says "sync now" and the app
syncs and raises its own notification from the rows. An iOS wake for a new
or changed alert is a visible alert whose notification extension fetches
the alert's words from the service ("Alert wakes", below). No message
text, topic title, name or id passes through Google or Apple.

One rule decides every wake, for every kind of owner-attention event and
every platform: `alertFacts` (what the bundle would alert for) compared
with what the device was last woken for (`wakeBook.decide`). A new kind of
event that needs the owner joins by being one of those rows, not by a wake
path of its own.

## Facts, not a queue

- **The address is the device's own fact.** After the first connection, a
  pad whose status says `remote_notifications` registers with its platform
  and writes `pad_state` key `push`: `{"platform":"android"|"ios","token":…}`,
  and on iOS `"env":"development"|"production"`, the APNs environment its
  build is signed for, read from its own `aps-environment` entitlement
  (`ApsEnvironment.swift`: the embedded profile's, production when there is
  none, development in the simulator).
  `"token":""` withdraws it. A row without a token (a registration error)
  is ignored. The service copies the newest row into the device's settings
  (`device-<digest>.json`, fields `Push`, `PushAt`), so a device that is not
  connected can still be woken.
- **What a device would alert for** is read from that device's chat master
  (`alertFacts`): an ask waiting on the owner, not answered and not snoozed,
  every warning or critical notice, and every card of the service's that
  waits for the owner. A card (`context:` topic) waits when its purpose is
  `answer` or `entry` and its severity is not `info`, or when its severity is
  `warning` or `critical`: a fingerprint approval, a message to send, a
  private or a T3 request, a change to the devices that approve. A device's
  own conditions (`context:pad/`) are not counted: the pad says those itself
  (waitnotice.luau). Such a card is never `waiting_on_owner`, so it has to be
  named here and in topicnotice.luau (`card_waits`);
  `internal/service/testdata/card-alerts.json` holds both to one table. Each
  alert is keyed `id → ask_hash@raised_at`. Only ids and hashes are compared.
  Nothing is sent.
- **The decision** (`wakeBook.decide`) compares those facts with what the
  device was last woken for (`wake-state.json`, which holds an address
  digest and never the token):
  - a new address or a first sighting takes the facts as they stand, since
    the device registered while connected;
  - equal facts mean no wake;
  - a pad in front (holding an `active` read) is not woken, but its facts are
    not taken as seen either: a held read shows the pad is listening, not that
    it has the change (snooze expiry changes the facts with no write at all).
    What counts is the pad's own word that a response arrived: its next
    request on the same replica. A response that carried the data (a live
    changeset, or the last part of a diff; not a handshake round) is noted
    as pending (`wakeBook.delivered`), and the pad's next chat request on that
    replica records its facts as seen (`wakeBook.acknowledged`). A write that
    returned no error is not a delivery, and a sync the pad abandons after a
    handshake round has delivered nothing. For `wakeAckWait` (20 s) the pass
    holds off waking for facts a response carried and no request has yet
    acknowledged; after that, or if the hold ends first, the change wakes it.
    An accepted wake never replaces facts seen after the pass read them;
  - any new or changed alert means a high-priority wake, while only
    removals (an answer elsewhere, a clear) mean a normal-priority wake;
  - wakes are spaced at least 10 s apart, at most 20 per device per hour and
    120 an hour for the whole service, the last 20 of which are kept for
    high-priority wakes. The budgets belong to the device, not
    its address, so registering a new address does not start them over.
    A wake held back is not lost: the next pass (every 3 s) compares again;
  - a device whose wakes fail three times in a row, of any kind, is left
    alone for a minute, then two, doubling, until a wake is accepted or it
    registers a new address. For a refusal (a 4xx other than 408 and 429:
    APNs `BadDeviceToken`, FCM `INVALID_ARGUMENT`, ...) the doubling goes to
    an hour; for a transport error, 408, 429 or 5xx it stops at two minutes,
    so an outage that ends does not leave the device silent. The failure's
    wording only decides what the log says: once when a failure is new and
    once when the backoff starts, not on each retry.
- **Outcome.** A wake the provider accepted records the facts. A failed one
  leaves the old facts, so the next pass retries. Only the provider's own
  "dead address" answer (FCM 404 `UNREGISTERED`, APNs 410 `Unregistered` or
  `ExpiredToken`) retires an address (`PushRetired`). A newer registration
  revives it.

## Credentials

The service holds them, read from the login keychain off the start-up path.
A missing or locked item leaves that platform without wakes and logs which,
and never delays or stops the service. Configure them in `jevons.json` as
`service/account`:

```json
{
  "wake_fcm": "otherapp-fcm/<firebase-project>",
  "wake_apns": "otherapp-apns/<key-id>",
  "wake_apns_team": "<team-id>"
}
```

- `otherapp-fcm` is the base64 service-account JSON of Firebase project
  <firebase-project>, which also holds the Android app `com.canticode.jevons`.
- `otherapp-apns` (account = key ID <key-id>) is the team's APNs auth key
  (base64 PKCS#8). The token is an ES256 JWT, reissued every 45 minutes.
  Each address is sent to the gateway its row's `env` names.
  `"wake_apns_production": true` only decides for a row without `env` (a
  build from before it was sent); unset, those go to the sandbox, which is
  where today's development-signed iPad build registers.
- `jevons-firebase-android` (account `$JEVONS_MAPS_ACCOUNT`, default `jevons`) holds the
  Android client's public Firebase identifiers (app id, api key, sender,
  project). Gradle writes them into generated string resources for shipping
  builds and for lab builds with `-PlabWake`. They are not secrets, but they
  stay out of the tree.

No secret is logged. A refusal logs only the HTTP status and the provider's
one-word reason (`wake refused (HTTP 400 BadDeviceToken)`). A transport
error logs neither the URL nor the address. The HTTP client talks only to
fcm.googleapis.com, oauth2.googleapis.com/token and api(.sandbox).push.apple.com,
over TLS, with no proxy and no redirects.

## Hosts

Luau is unchanged: a woken app runs the same bundle and posts the same
notifications it would post in the background.

- **Android** (`SyncWake.java`): an FCM high-priority data message
  `{"sync":"1"}`, with collapse key `sync` and a TTL of 1 h. The app restores
  its background pad session the way boot recovery does, waits for one
  chat settle (up to 18 s), and returns. Firebase auto-init, analytics and
  delivery-metrics export are off. An app the owner force-stopped in
  Settings gets nothing until it is opened again (Android's rule).
- **iOS, quiet wakes** (`WakeHint.swift`, `SceneModel.wake`): a wake that
  only takes alerts down is an APNs background push
  `{"aps":{"content-available":1}}` with push type `background`, priority 5
  and collapse id `sync`. `didReceiveRemoteNotification` accepts exactly
  that payload, syncs once, waits for the bundle's posts, and completes
  within 25 s. On leaving the front the app ends its held `active` read, as
  Android does. Otherwise the service would count a suspended iPad as
  watching and never wake it.

## iOS reliability

Apple treats background pushes as discretionary. They are low priority,
throttled (Apple suggests no more than two or three an hour), deferred
according to battery, Low Power Mode and app usage, and never delivered
after the user swipes the app away in the app switcher
(https://developer.apple.com/documentation/usernotifications/pushing-background-updates-to-your-app).
In the lab, APNs sandbox accepted every wake (HTTP 200) and the simulator's
push daemon received the first one 0.6 s later, but iOS did not wake the
suspended app. So a background push is only used where nothing needs to
show: a wake that takes alerts down.

## Alert wakes

A high wake to an iOS device (an alert appeared or changed) is an alert
push that iOS shows even after a force-quit:

```json
{"aps":{"alert":{"body":"Jevons needs you"},"mutable-content":1},"ref":"<32 hex>"}
```

with push type `alert`, priority 10, and the ref as the collapse id. No
sound key. `ref` is an opaque name for the alert that changed, the most
recently raised of those new or changed (`wakeBook.lead`):
HMAC-SHA256 of the device id and the topic id under a key the service
keeps in `wake-state.json` (`RefKey`, so a ref sent before a restart still
reads). It is the same for every alert of one topic, so a later one
replaces the earlier in Notification Center, and says nothing to anyone
without the key.

- **The extension** (`ios/JevonsNotify`, App ID `com.canticode.jevons.notify`)
  gets the push before it shows. It reads the pad's token from the app's
  own Keychain item: the extension's only Keychain access group is the
  app's (`<team-id>.com.canticode.jevons`, the app's default group), so
  nothing new is stored and no App Group is needed. It asks
  `GET /v1/pad/alert?ref=` with the token (`wake_alert.go`), which answers
  the topic row the ref names (JSON columns decoded) and the bundle's
  `topicpush` module source, the one the service serves the pad. The
  extension runs `topicpush.alert(row, "ios")` in a Luau VM of its own,
  with no host, and puts its title, body, group, category and level on the
  notification, with the spec's id as `spec_id`. The words are the
  bundle's, not the host's.
- **Failure is visible.** Not paired, no answer within 20 s, a 404 (the
  topic is gone), a module that gives nothing, or iOS's own deadline: the
  fixed line shows, and the extension logs why (an HTTP status or URL
  error code, never the ref or any words) under subsystem
  `com.canticode.jevons`, category `notify`.
- **One notification per alert.** The app reports a notification under its
  `spec_id` (`NotificationRelay.showing`), so the bundle's reconcile sees an
  alert the extension showed as its own: it leaves it when the words match,
  replaces it when they differ (`host.notify` first takes down a wake's
  copy of the same id), and takes it down when the topic no longer needs
  the owner (`cancel` matches `spec_id` too). The extension, in turn, takes
  down the app's own post of the same id.
- **Opening it** goes the way every notification does: its `spec_id`
  (`topic:<id>` or `notice:<id>`) reaches `app.on_notification`, and the
  bundle opens the chat on that topic and writes the selection to the
  replica (`topic_selected`). An alert the extension could not fill in is
  read when it is opened (`AlertWake.resolve`, the same fetch); if that
  fails too, the chat still opens.
- An alert answered while its push was on the way is still shown in its
  own words (the row is found whatever its state), and the bundle takes it
  down when the app next runs. iOS gives the extension no way to drop a
  push without the filtering entitlement.
- Several alerts that change within one pass make one push, for the
  newest; the others show when the app next runs and reconciles.

Signing: the extension's development profile is
`match Development com.canticode.jevons.notify` in the private certificates repository,
made with the team's App Store Connect API key. Today's iPad build is
development-signed (`aps-environment` development), so its tokens are
sandbox tokens and the service sends them to `api.sandbox.push.apple.com`.

Testing: `make ios-alert-wake-lab` (cvfile `alert-wake-ios-lab`) runs a
private simulator against a lab. It proves the push carries only the fixed
line and a ref, and that opening it reads the ref's words over the paired
path (`AlertWake`, the code the extension runs) and selects the topic.
`simctl push` hands its payload to SpringBoard as a local request, so the
service extension itself never runs in a simulator; its wrapper (the
keychain group, the time limit, the rewrite) is proved only by a real push
to a device whose build carries the extension.
