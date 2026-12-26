# A picture, held: save, copy, attach

The owner, 2026-12-26, on the Fold: "Long pressing most images/svgs should
offer a context menu with save, copy, and attach. ... It should not include
small stuff like emoji, button icons, inline icons, or badge tags."

## Which pictures have it

One rule, `imagerole.luau`, asked of every node on its way to the host
(`icons.resolve` is the one pass they all go through). A `drawing` is
**content** when all of these hold:

- it has an id, so there is something to hold;
- it does not say `role = "decor"`;
- it does not follow the finger itself (`on_pointer`) or let touches through
  (`passthrough`);
- it is big enough to be a picture: at least 56 × 56 points of area, and at
  least 24 points on its short side;
- it is not what a button is drawn with. (A picture with a tap of its own inside
  one is content: the owner's newest message is a button round its pictures.)

Emoji are text, icons are `image` nodes or have no id, and a README badge is
20 points high, so none of them needs naming. A new chart gets the menu by
being drawn; it opts out with `role = "decor"` (the meters in the bar, which
open a panel when tapped, and a chart's legend do).

## What the menu does

`imagemenu.luau` draws the menu and says how each action went. It finds the
picture by the id that was held:

| Held | Picture handed over | Attach |
|---|---|---|
| an agent's picture, or one opened whole | the largest copy the service keeps | uploads it |
| the owner's own attachment, sent or staged | the kept file, by its handle, with its crop | by handle, no upload |
| a chart with more to it (`figure` in its own module) | title, chart and legend, drawn | uploads the PNG |
| any other content drawing | its own display list, drawn, with the time | uploads the PNG |

A panel over the chat closes on Attach, so the message is in view. What was
attached is the draft's row, as for any attachment: a sent picture goes on
with its crop in one write, and one that has to be uploaded is an `attaching`
row of its conversation until the draft names it, so a restart keeps it. The
menu itself is a gesture under way: held in memory, gone with the app.

Attach means the message of the conversation the menu was opened in. If another
conversation is there by the tap, or by the time the picture is, nothing is
attached and the menu says that the conversation changed.

A picture that takes over a second says so, and after 40 seconds it is given
up and said. No permission, a full disk, an older app: each is said in words.

## How much is ever decoded

A file's size says nothing about its pixels: 260 KB of PNG can be 64 million
of them, 244 MB as a bitmap. On both hosts:

- `fetch_image` (Save, Copy) hands over a JPEG, PNG, GIF or WebP as the bytes
  it came in. No pixel is decoded.
- Anything that must be decoded (a turn, a scale, another format, the viewer)
  is decoded at most 16 million pixels large (`Media.decode`, `Media.decoded`).
- A header claiming more than 268 million pixels is refused, "the image is too
  large"; on iOS, which decodes PNG and WebP whole, more than 100 million for
  those.

A dismiss scrim lies beside its card, never around it (`overlay.scrimmed`,
held by `dismiss_label_test.mjs`).

## What the hosts add

| Function | Does |
|---|---|
| `host.fetch_image(path, done)` | GETs a picture from the service: `{image = media}` or `{error}` |
| `host.draw_image({ops, width, height, scale, background}, done)` | a display list to a PNG |
| `host.save_image(media, done)` | puts it in the gallery (Android: Pictures/Jevons; iOS: Photos, add-only, asked at first use) |

Each is a capability of the same name; without it the action says that it
needs a newer version of the app. Copy is `host.set_clipboard({image = media})`,
which was there.

`make android-image-menu-lab` holds each kind on a private emulator.
