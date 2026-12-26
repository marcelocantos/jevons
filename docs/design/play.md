# Play: the owner's games on the pad that asks

The owner, 2026-12-22: "A simple model would just be to kick off the player
on request from inside Jevons. It could offer a nice value add by choosing
the correct player based on the form factor of the game, whether it's a
landscape, portrait, or flexible layout." And: "I also want it to start the
right game."

## Installed games

The owner, 2026-12-26, from the Fold: "The play icon should list known
installed dev games and open them on click. If the store version is
installed, make it easy to distinguish and run both, maybe treating them as
a single entry with two launch buttons."

The Play button shows while one of the owner's games is installed on the
pad (or Play from the Mac is on there). Its first section, **On this
device**, has one row a game (the owner, 2026-12-26: "Compactify the play
list. The open buttons should just say Store and Dev and be side by side on
the right hand side of the row"): the game's icon and name (the icon full size
at the left on a screen 600 points wide or more, such as the Fold open, and a
small one before the name on a narrower one, such as the Fold shut; an iPad or
iPhone cannot read another app's icon, so its rows have none), and at the right
end its buttons in two fixed columns ("so that all dev buttons align, as do
all store buttons"): **Dev** in the first, **Store** (or **Release**) in the
second, a column left empty where that build is not installed. An iPad has the
one **Open** column. A tap (or a hold) anywhere on the row but a button opens the
game's sheet, and a chevron after the name says so. Versions, and a game's
earlier id while the current one is installed, are in that sheet. A game with neither build installed is not listed. A failed start is a
notice saying which build and why.

`games.luau` is the one list of games (name, link id, dev and store package).
Every package in it is declared in the Android manifest's `<queries>`;
`play_test.mjs` holds the two together, so a new game needs an app build.
Which label a build gets:

| Installed package | Installed by Google Play | Label |
|---|---|---|
| a `.dev` id | either | Dev (Store if from Play) |
| a store id of a game with a `.dev` id | yes | Store |
| the same | no | Release (put on by hand) |
| a game with one id (Quillfern) | yes | Store |
| the same | no | Dev |

Game H has two Android ids, `com.quillfern.GameH2` and the earlier
`com.quillfern.GameH`, listed as one game; the earlier one is labelled **Old**.

What is installed is the pad's own state: rows of `installed_game` in its
device database, on Android and iPad alike, rewritten from the system at
start, when the list or a game's sheet opens, when Jevons comes to the front,
and at each install or removal the system tells of. The list, the links and an
open sheet follow a watch on those rows (local-config.md), whoever wrote them.
A check that fails (the system would not say, or the rows could not be read or
written) leaves the last rows in place and says **Can't check which games are
installed just now**; it never reads as none installed. The Android host adds
`packages` (what of these is installed: version, installer, update time) and
`app_icon`; starting one is `host.open` with the launcher intent.

**A game's name is a link**: `[[game/kite-rally|Kite Rally]]`
(deep-links.md). A tap starts the preferred installed build (Dev, then Release, then the available Store, Old or Open build). Held, in a
reply, it opens the game's sheet (in the list a tap does too): icon, name, each build's
version, when it was updated and who installed it, a button a build, and
**Insert link**, which writes `[[game/<id>|Name]]`. A game not installed on
the pad is plain words. An agent can start an installed game with
`pad_open`, either by its game link or by an exact build address such as
`play/kite-rally/dev`. The conversation records the game, build and pad
before the launch and then shows the host's result. For the iOS Open
button, the build remains unidentified.

**iPad and iPhone** let no app list the others. The section says so, and
offers only the games that register their own scheme, each as one **Open**
button, since the system cannot say which build answers: GameC, Kite Trainer
Racing, Game D, Game F and Game H. Each scheme is in
`games.luau` and in the app's `LSApplicationQueriesSchemes`, so a new one
needs an app build.

## What the owner does: streamed games


On a pad named in `play_devices` (the Fold and Pippa), a game-controller
button sits beside Settings. It opens **Play**: the games spyder streams on
the Mac now. A tap on one starts the spyder player on that same pad, straight
into that game. Saying "play <game>" does the same ("play kite buggy" finds
`kitebuggy`: spaces don't count). Under the game the pad shows *Starting…*,
*Playing … on this device*, or, in red, why it didn't start and what to do.

## How

```
pad: play_request (id, game, at)            device database, the pad writes
Mac: play_game, play_status, play_launch    chat database, the service writes
Mac: spyder launch-player <device> --server <game> --as jevons-play
```

- The games are spyder's relay catalogue (`GET http://127.0.0.1:3030/stream/servers`),
  read every 4 s and written only into the chat database of a device named
  in `play_devices`. `play_status.problem` says why there are none (spyder
  not answering), with the fix.
- A tap is a fact naming a game, never a device: `play_devices` maps the
  pairing to spyder's alias for the device (`{"<pairing id>": "Fold"}`). No
  credential, address or pairing ever reaches Luau.
- The service answers each request once in `play_launch`: `starting` before
  spyder is asked, then `playing` or `failed`. A game not in the catalogue
  now, a tap older than a minute, or a second tap while one is starting is
  refused without asking spyder. A `starting` answer the next process finds
  was interrupted, and is told so, never retried (as Open on Mac).
- Spyder's refusals are mapped to the owner's words and a fix by its exit
  code (`internal/cliexit`) and message: device not reachable, reserved by a
  lab run, not trusted, locked, Developer Mode off, player not built, game
  stopped, spyder down, timeout.

## Form factor

The game declares its orientation in its ge session config
(`SessionConfig.orientation`). The game server advertises it to spyder in its
sideband hello (`"orientation": "landscape" | "portrait" | "any"`), spyder's
relay keeps it per server, and `launch_player` picks the player from it:

| Orientation | iOS (Pippa)                           | Android (Fold)                          |
|-------------|---------------------------------------|-----------------------------------------|
| landscape   | PlayerLand (`com.spyder.player.land`) | the one player; locks landscape per session |
| portrait    | PlayerPort (`com.spyder.player.port`) | the one player; locks portrait per session  |
| any / unsaid| Player (`com.spyder.player`)          | the one player; follows the device      |

iPadOS ignores a running app's orientation request in a windowing mode, so a
fixed-orientation game needs the variant whose Info.plist allows only that
orientation. Android honours the player's request at run time, so one APK
serves every game; on the Fold the posture needs no choice of its own: the
inner screen is near square, and the request rotates the outer screen as on
any phone.

## Lab

`JEVONS_LAB_PLAY_DEVICE=<spyder alias of a reserved lab device>` gives a lab
session Play on spyder's real catalogue and launches, standing for that
device. Unset, the lab has no Play.
