# Play: start a streamed game on the pad that asks

The owner, 2026-12-22: "A simple model would just be to kick off the player
on request from inside Jevons. It could offer a nice value add by choosing
the correct player based on the form factor of the game, whether it's a
landscape, portrait, or flexible layout." And: "I also want it to start the
right game."

## What the owner does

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
