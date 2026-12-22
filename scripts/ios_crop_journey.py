# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an attached picture is cropped on the iPad, and the agent is sent that part alone.

On an iPad simulator of its own, made and deleted here. A photo stored on its side is picked from
the library, and this screen is captured; each is cropped with a finger and sent, and what the lab
service cut for the agent is compared, pixel by pixel, with the part of the picture as it is shown.
Two fingers come closer and do not move the crop. The device is turned in the middle of one.

Run: make ios-crop-lab
"""

import argparse
import io
import os
import shutil
import tempfile
import time
from pathlib import Path

from PIL import Image

from android_crop_journey import ABOVE, BELOW, SIDE, smooth
from ios_composer_journey import ROOT, Journey

CROPPED, WHOLE = "Image, cropped. Tap to change the crop", "Image. Tap to crop"


class Crop(Journey):
    def __init__(self, args, folder):
        super().__init__(args, folder)
        self.seen_files = set()

    def rect(self, element):
        r = element.get("rect") or element["coordinates"]
        return r["x"], r["y"], r["width"], r["height"]

    def named(self, wanted):
        return next((e for e in self.elements() if any(w.startswith(wanted) for w in self.words(e))), None)

    def press(self, wanted, timeout=30):
        self.tap(self.until(wanted, lambda: self.named(wanted), timeout=timeout))

    def attached(self):
        rows = self.device("SELECT attachments FROM thread_draft")
        return rows[0][0] if rows else ""

    def standing(self):
        mark = self.attached().split("~")
        return tuple(int(v) for v in mark[1].split(",")) if len(mark) > 1 else None

    def canvas(self, size):
        x, y, w, h = self.rect(self.until("the crop screen", lambda: self.named("Crop: ")))
        k = min((w - 2 * SIDE) / size[0], (h - ABOVE - BELOW) / size[1], 6)
        return x + SIDE + (w - 2 * SIDE - size[0] * k) / 2, y + ABOVE + (h - ABOVE - BELOW - size[1] * k) / 2, k

    def drag(self, a, b):
        self.cli("io", "drag", f"{round(a[0])},{round(a[1])},{round(b[0])},{round(b[1])}")

    def crop(self, size, box):
        x, y, k = self.canvas(size)
        l, t, r, b = box
        self.drag((x + 3, y + 3), (x + 3 + l * k, y + 3 + t * k))
        self.drag((x + size[0] * k - 3, y + size[1] * k - 3), (x + r * k - 3, y + b * k - 3))
        got = self.until("the crop is in the draft", self.standing)
        for a, want in zip((got[0], got[1], got[0] + got[2], got[1] + got[3]), box):
            assert abs(a - want) <= 4 + 4 / k, f"cropped to {got}, wanted {box}"
        return got

    def agent(self):
        def fresh():
            now = {p for p in (self.folder / "kept").rglob("agent-*") if p.is_file()} - self.seen_files
            self.seen_files |= now
            return now
        return self.until("the service cut a file for the agent", fresh).pop()

    def kept(self):
        """The picture on the message, as the service keeps it, and its hash."""
        name = self.until("the picture is on the message", self.draft_hash)
        return Image.open(next(p for p in (self.folder / "kept").rglob(name) if p.is_file())), name

    def draft_hash(self):
        rows = self.chat("SELECT hash FROM picture WHERE message_id = ''")
        return rows[-1][0] if rows else None

    def finish(self, name, shown, crop, tolerance, original):
        self.press("Done")
        self.until("the tile is marked cropped", lambda: self.named(CROPPED))
        self.shot(name + "-tile")
        self.press("Send")
        path = self.agent()
        data = path.read_bytes()
        img = Image.open(io.BytesIO(data))
        x, y, w, h = crop
        assert img.size == (w, h), f"{name}: the agent got {img.size}, not {(w, h)}"
        got, want = img.convert("RGB").load(), shown.convert("RGB").load()
        worst = max(max(abs(p - q) for p, q in zip(got[i, j], want[x + i, y + j]))
                    for j in range(0, h, max(1, h // 60)) for i in range(0, w, max(1, w // 60)))
        assert worst <= tolerance, f"{name}: a pixel is {worst} off"
        assert not img.getexif() and b"Exif" not in data and b"EXTRA" not in data, f"{name}: more than the picture was sent"
        assert original not in path.name
        self.say(f"{name}: the agent got {w}×{h} from ({x}, {y}) of {shown.size[0]}×{shown.size[1]}, {len(data)} bytes, worst pixel {worst} off")

    def screen_capture(self):
        self.press("Attach an image")
        self.press("Screenshot")
        self.press(WHOLE)
        shown, name = self.kept()
        # Two fingers come closer; the crop does not move, and one finger then sets it finely.
        x, y, k = self.canvas(shown.size)
        self.pinch(x + shown.size[0] * k / 2, y + shown.size[1] * k / 2)
        self.shot("closer")
        assert self.standing() == (0, 0, *shown.size), f"the pinch moved the crop to {self.standing()}"
        self.press("Reset")
        w, h = shown.size
        crop = self.crop(shown.size, (w // 4, h // 4, w * 3 // 4, h // 2))
        self.shot("screen")
        self.finish("screen", shown, crop, 0, name)

    def pinch(self, x, y):
        self.cli("io", "pinch", f"{round(x)},{round(y)}", *self.args.pinch.split())

    def photo(self):
        self.press("Attach an image")
        self.press("Photos")
        # The picker is another process, which mobilecli reads nothing of: the newest
        # photo and the tick are found by where they are on a 13-inch iPad held upright.
        time.sleep(8)
        self.shot("picker")
        for x, y in ((403, 674), (893, 434)):
            self.cli("io", "tap", f"{x},{y}")
            time.sleep(2)
        self.press(WHOLE)
        shown, name = self.kept()
        assert shown.size == (1600, 1200), f"the photo is kept as {shown.size}: on its side"
        crop = self.crop(shown.size, (400, 200, 1400, 900))
        self.shot("photo")
        self.finish("photo", self.shown_photo, crop, 12, name)

    def go(self):
        self.boot()
        self.shown_photo = smooth(1600, 1200)
        exif = Image.Exif()
        exif[0x0112] = 6
        exif[0x010E] = "EXTRA words in the file"
        self.shown_photo.rotate(90, expand=True).save(self.folder / "photo.jpg", quality=95, exif=exif)
        self.simctl("addmedia", self.udid, str(self.folder / "photo.jpg"))
        (self.folder / "kept").mkdir()
        code = self.serve(TMPDIR=str(self.folder / "kept"))  # (the lab keeps its pictures there)
        for left in range(4, -1, -1):  # (a loaded Mac: the first launches on a new simulator can come to nothing)
            try:
                self.launch(code)
                break
            except SystemExit as failed:
                if not left or "did not return a process handle" not in str(failed):
                    raise
                time.sleep(5)
        self.ready()
        for case in (self.screen_capture, self.photo):
            if not self.args.only or case.__name__ in self.args.only.split(","):
                case()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--device", default="iPad Pro 13-inch (M5)")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    parser.add_argument("--pinch", default="--direction out")
    parser.add_argument("--shots", default="")
    parser.add_argument("--only", default="")
    args = parser.parse_args()
    folder = Path(tempfile.mkdtemp(prefix="jevons-ios-crop-"))
    journey = Crop(args, folder)
    try:
        journey.go()
    except (AssertionError, SystemExit):
        if journey.udid:
            journey.shot("crop-failure")
        raise
    finally:
        journey.close()
        shutil.rmtree(folder, ignore_errors=True)
    print(f"iOS crop journey passed in {time.monotonic() - journey.started:.0f} s", flush=True)


if __name__ == "__main__":
    main()
