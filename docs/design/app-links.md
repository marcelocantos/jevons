# Links that open another app at one thing in it

The owner, 2026-12-25, from the Fold, of a card whose link was
`https://mail.google.com/mail/#drafts`: "Are you able to deep link directly
into the Gmail app? The link that you gave me takes me to the web app, and by
the time it forwards, I click the link through to the Gmail app. It's lost
the fact that it was about drafts. Also, with the deep linking, can it be for
that specific draft to be opened, not just the drafts folder? I'm happy for
you to build low-level tooling that makes this easy for agents to specify."

An agent writes one address for a thing in another app, the same for every
device. The pad that is tapped turns it into what that device's app takes,
and where the app takes nothing, into the same thing on the web, saying so.

## The address

    app:<app>/<kind>/<id>

| Address | Opens |
|---|---|
| `app:gmail/thread/<threadId>` | A Gmail conversation, by the Gmail API's thread id (up to 16 hex digits, as `1a2b3c4d5e6f7a8b`). A draft is opened by the thread it is in: its `threadId`. |
| `app:otherapp/doc/<id>` | An Otherapp document, by its id, in the Otherapp app on the same device (topic-drawings.md). No web form: where the app does not take it, the pad says so. |

| `app:launch/app/<name>` | Starts an installed app, by the name it is listed under ("Starting an app" below). Nothing in the app is named: it comes to the front as it was left. |

It is used in two places:

- a topic's link: `"links": [{"label": "Open the draft in Gmail", "url": "app:gmail/thread/1a2b3c4d5e6f7a8b"}]`
- a Markdown link in a reply or a card's text: `[the draft](app:gmail/thread/1a2b3c4d5e6f7a8b)`

The address holds ids only. Whose mailbox a Gmail link opens in is the
service's to say: `"app_accounts": {"gmail": "<the account's address>"}` in
`jevons.json`. It goes to the pads in `topic_source.links` (`apps`), beside
where Markdown paths open, and is never part of a link, a card or a log line.

## What the owner gets

| Device | A tap on `app:gmail/thread/<id>` |
|---|---|
| Android | The Gmail app opens on that conversation. A draft in it shows as "Draft" with the pencil that opens the editor. Back from there is Gmail's inbox, not Jevons (Gmail keeps the conversation in its own task). |
| iPad, iPhone | The conversation opens in the browser (`https://mail.google.com/mail/u/<account>/#all/<id>`), and a line says "Opened in the browser: Gmail on this device takes no link to a conversation". |
| Android, when Gmail does not take it (not installed, disabled) | The same web address, and "Opened in the browser: the Gmail app did not take the link". |
| Android, when the service has no `app_accounts.gmail` | The web address under `/u/0/`, and "Opened in the browser: the Mac is not told which Gmail account to open (app_accounts in jevons.json)". |
| A pad that does not know the app | "This version of Jevons does not know that app. Update it". Nothing opens. |

A held link (a card's button or a link in a reply) offers the web address,
to copy or to open on the Mac.

A link never does nothing, and never claims the app when it opened a browser.
Two things Gmail does itself are not in the pad's hands:

- **A conversation that is no longer there** (the draft was sent, or
  deleted): Gmail opens on the inbox and says nothing.
- **An account Gmail on that device is not signed in to**: Gmail shows a
  blank screen until the owner goes back. `app_accounts.gmail` must be an
  account the owner's phone has in Gmail.

## Starting an app

The owner, 2026-12-25, from the Fold, of a try card for the game Kite
Rally Dev: "[Is there a] facility that lets me start an app while the card
is open, or from the card?"

    app:launch/app/kite-rally-dev

The name is one in a list, and the list is data, not code: what starts each
app on each kind of device.

    "kite-rally-dev": { "name": "Kite Rally Dev", "android": "com.squz.kiterally.dev" }

| Field | Says |
|---|---|
| `name` | What the owner reads: "Open Kite Rally Dev", "Kite Rally Dev is not installed on this device". |
| `android` | The app's package and its launcher activity, `package/activity` (`com.squz.kiterally.dev/ge.GeActivity`; `adb shell cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER <package>` prints it). The pad sends what a home-screen icon does: `MAIN`/`LAUNCHER`, a new task. The package alone is enough on a Jevons app built from 2026-12-25 on, whose host finds the launcher activity itself; an older one answers that the app is not installed, so the list names the activity. |
| `ios` | A link in a scheme of the app's own (`kiterally://`), for an app that declares one. iOS has no other way to start another app. Never a web address or a system scheme. |

Where the list lives and how it travels:

- The Overseer keeps it in `launch-apps.json` beside `topics.json`
  (jevons-overseer). Its clerk (`scripts/record.cjs`) copies it into
  `topics.json` as the file's own `links.launch` on every write, and refuses
  a link or a card's `app` that names an app it does not list.
- The service takes `links.launch` from the topics file, keeps the entries
  that are well formed (`launchApps` in `internal/service/applinks.go`; the
  rest are named in its log and by the clerk's check of the file, `CheckTopicFile`), and sends it to
  the pads in `topic_source.links`, the row on sqlpipe that already carries
  `apps`. It also names a card's link to an app that is not listed.
- The pad reads it there (`applink.luau`, `M.configure`). Nothing about any
  one app is in the bundle or in a host: adding an app is one line of JSON
  and the clerk's next write.

No host gained a verb. Android's `host.open` already builds any intent a
module describes, and its manifest already lets it see every app with a
launcher icon (`<queries>` for `MAIN`/`LAUNCHER`), which is what
`host.can_open` answers from. One thing in it was mended: an intent that is
what a launcher sends for a package, with no activity named, is now aimed at
that package's launcher activity (`getLaunchIntentForPackage`, in
`HostSurface.intent`). Left alone Android finds nothing for it, because it
resolves an intent that names no activity only against filters with the
`DEFAULT` category, which a launcher's filter lacks. The first run on a lab
S24 (cv 9362) showed "Kite Rally Dev is not installed on this device"
for the installed game for that reason.

What the owner gets:

| Device | A card with `app:launch/app/<name>` |
|---|---|
| Android, the app installed | A button with the link's words ("Open Kite Rally Dev"). One tap and the app is in front, in its own task, as from its icon. Jevons keeps the card open behind it, and Back from the app's first screen returns to it ("Coming back" below). |
| Android, the app not installed | No button: a line in its place, "Kite Rally Dev is not installed on this device". |
| iPad, iPhone, an app with an `ios` link | The button; the tap opens that link. iOS does not say beforehand whether the app is there, so a tap that fails says "Kite Rally Dev did not start. Is it installed on this device?". |
| iPad, iPhone, an app with no `ios` link | No button: "Kite Rally Dev has nothing that starts it on this iPad or iPhone". |
| A name no list has (a pad sent an older list) | The button; the tap says "Cannot open it: no app is listed under that name on this pad". |
| A pad whose bundle is older than this | "That is not something ... links can open" or "does not know that app. Update it". |

The same address as a Markdown link in a reply is always drawn as a link
(the hosts draw it); tapped where the app is not, it says the same words as
a toast and opens nothing.

**A card that names an app.** A topic with `"app": "<name>"` (through
record.cjs) gets the link, first among its links, labelled "Open <the app's
name>", without the agent writing it. It follows the field: another app
replaces it, `"app": null` takes it away.

Seen on a lab S24 (the Jevons lab app and Kite Rally Dev installed),
2026-12-25: `scripts/android_launch_journey.py`, which also runs on a private
emulator against Android's own Settings (`cv -d launch-android-lab`).

### Coming back, and knowing it was Jevons

The owner, 2026-12-25: "When I've opened an app with this option, is there a
way for the app to be aware that it came from Jevons and for the back button
to take me back there?"

**Back is the app's.** The app runs in its own task, above Jevons'. When Back
on its first screen finishes it or moves its task to the back, Android shows
the task underneath, which is Jevons with the card open. Jevons cannot do
this for an app: an app that takes Back and does nothing with it keeps it.

Every `ge` game did that on Android 13 and later: `GeActivity` registered a
system Back callback and ignored the engine's answer "no handler", so Back
was dead (measured on a lab S24, 2026-12-25, button and gesture, the game
just started and already running). `ge`'s `GeActivity.handleBack` now moves
the task to the back when the game has no use for Back. A game gets it when
it is built against that `ge`; a game installed before still eats Back.

**For app authors.** An app started from a card is told so:

| What | Value |
|---|---|
| `getIntent().getStringExtra("jevons.return_to")` | `topic/<id>`, the card it was opened from (tapped on, or open when a link in a reply was tapped); `chat` with no card open. Present only when Jevons started it. |
| `getReferrer()` | `android-app://com.canticode.jevons` (a lab build: `com.canticode.jevons.lab`). |

- An app that is already running is handed the new intent in `onNewIntent`
  when its root activity is on top (`singleTop`, or any `singleTask` or
  `singleInstance` activity). Call `setIntent(intent)` there, or both reads
  above keep answering about the start before. A home-screen start afterwards
  carries neither.
- Android leaves `getReferrer()` empty when package visibility hides the
  caller from the app, which it does here unless the app declares Jevons in
  `<queries>`. Jevons therefore names itself in
  `Intent.EXTRA_REFERRER_NAME`, which `getReferrer()` reads first. Any app
  can write that extra, so neither value proves who is calling.
- To come back without doing anything: let Back at your first screen finish
  the activity or `moveTaskToBack(true)`.

**Not built:**

- **A way back on iOS.** iOS has no Back, and its own "‹ Jevons" breadcrumb
  is all there is.
- **iOS for the games.** None of the owner's games declares a URL scheme
  yet, so no entry has an `ios` link and an iPad says so on the card. An app
  gains one by declaring `CFBundleURLSchemes`; then its entry gains `ios`.
- **A thing inside the app** (a level, a document). That is an address of
  the app's own, as `app:otherapp/doc/<id>` is.
- **Whether the app is installed, on iOS, before the tap.** iOS answers
  that only for schemes this app's own manifest names
  (`LSApplicationQueriesSchemes`), which would put a list of apps in a host.

## What Gmail takes from another app, and how that was found

Read from the Gmail APK's manifest and code (2026.06.01 from a lab S24,
2026.12.07 on a lab ASUS phone), then tried from the shell and from the
Jevons lab app on lab phones, on a throwaway draft.

| Way in | What happens |
|---|---|
| `https://mail.google.com/mail/#drafts` (what the card had) | Android gives it to the browser: Gmail 2026.06 declares no filter for the host. Gmail 2026.12 adds one (`InterceptedAppLinkAlias`), and Android then offers Gmail or the browser; sent to Gmail it opens the **inbox**: the `#drafts` is dropped. This is what the owner saw. |
| `gmail://label/Drafts` (`PublicLabelDeepLinkV2`) | Refused. Gmail checks who launched it (`getLaunchedFromPackage`) and takes only apps Google signed: "TrampolineActivity: Unsupported calling package for PublicLabelDeepLink". |
| `com.google.android.gm.intent.VIEW_MESSAGE_DEEPLINK` (a message by id) | The same check, and an account object only Google's own apps can build. |
| `VIEW_PLID` | Needs `READ_GMAIL`, a permission only Google-signed apps hold. |
| `https://gmail.app.goo.gl/?link=<a mail.google.com address>` (`SearchDeepLinkTrampolineActivity`) | **Taken from any app.** The inner address is `https://mail.google.com/mail/?tf=cv&account=<address>#th=%23thread-f%3A<thread id in decimal>`, and Gmail opens that conversation. It also takes a few searches (`category:purchases`, `category:reservations`, `rfc822msgid:`) and its settings pages; anything else opens the inbox. No folder. |

So a thread is the one thing another app can open, and a draft is reached as
its thread. The intent must name the Gmail package: without it Android asks
which app (Google Play services and the browser also claim the host).
`thread-f:<decimal>` is the API's hex thread id written in decimal
(`1a2b3c4d5e6f7a8b` is `1885667171979197067`); the pad converts it digit by
digit, since the number is wider than a Luau number holds exactly.

Seen on the lab ASUS phone (Gmail 2026.12.07), 2026-12-25: a reply in the
Jevons lab app carrying `[the test draft in Gmail](app:gmail/thread/1a2b3c4d5e6f7a8c)`;
one tap; Android logged `START ... dat=https://gmail.app.goo.gl/...
pkg=com.google.android.gm cmp=.../SearchDeepLinkTrampolineActivity from uid
<the Jevons lab app> result code=0`, and Gmail showed the conversation "Jevons
link test, safe to delete" with "Draft" and the edit pencil.

**Not found, and said plainly:**

- **The Drafts folder, the inbox, a label.** Gmail lets no other app open
  one. Its public Labels API (`PublicGmailActivity`) might, with a label's
  own address read from Gmail's content provider; that needs the owner to
  grant Jevons the "read Gmail" permission and a host primitive that reads
  another app's provider. Not built: a link to the draft itself is what was
  asked for.
- **The draft's editor directly.** The conversation is as near as another app
  gets; the pencil is one tap.
- **iOS.** Gmail publishes no universal links for `mail.google.com` (its
  `apple-app-site-association` has no entry for the Gmail app), and its
  `googlegmail://` scheme is documented only for composing a new message. No
  lab iPad or iPhone has Gmail, so nothing was tried on a device. The web
  address is the fallback, and it says so.
- **The owner's Fold.** Its Gmail version was not read and nothing was
  tapped on it. The way in exists in both versions read (2026.06, 2026.12).

## How it is built

- `internal/padmod/bundle/applink.luau` holds every decision: the grammar,
  each app's plan per device (`APPS`), the fallback and what it says.
  `links.luau` hands it a tap on such a link; `topics.luau` accepts one as a
  card's link. No host changed: `host.open` already takes a structured
  target (on Android `{url, package}` becomes a `VIEW` intent for that
  package).
- The hosts draw only web addresses as links, so a Markdown link's target is
  handed to them as `https://app.jevons.invalid/<app>/<kind>/<id>` (a name
  no site can have) and comes back to `applink` on a tap.
- Starting an app is one more entry in `APPS` (`launch`), whose plan reads
  the list the service sent instead of knowing any app.
- `internal/service/applinks.go` lets such an address through as a topic's
  link (`appLinkKinds`), refuses one no pad can open with what to write
  instead, and sends `app_accounts` to the pads.
- The Overseer's clerk checks the same grammar where the link is written
  (`scripts/app-links.cjs`, `scripts/record.md` in jevons-overseer).
- A lab session takes accounts from `JEVONS_LAB_APP_ACCOUNTS` (the same JSON
  object), for a journey on a device that has that account.

## Adding an app

1. Find what the app really takes from an app its maker did not sign, on a
   device, before writing anything. A documented scheme may check its caller.
2. Pad: add it to `APPS` in `applink.luau`, or from the module that owns it
   call `applink.register("<app>", { name = "...", plan = function(kind, id,
   account, platform) ... end })`. A plan answers `{ native = <what host.open
   takes>, web = <the same thing on the web>, missing = <why there is no way
   in> }`, or nil for a kind or id it does not take. `web` may be nil for a
   thing that is nowhere on the web: the pad then says it could not open,
   and opens nothing else.
3. Service: add its kinds and the shape of their ids to `appLinkKinds` (a
   file that owns the app may do it in an `init`), and notes for the kinds
   people will try that cannot work.
4. The clerk: the same entry in `APP_LINKS` (jevons-overseer
   `scripts/app-links.cjs`), and a row in `record.md`.
5. Tests: `internal/webpad/luau/applink_test.mjs`, `internal/service/applinks_test.go`.

An app that only needs starting needs none of this: add it to
`launch-apps.json` (jevons-overseer) and it is `app:launch/app/<name>`.
