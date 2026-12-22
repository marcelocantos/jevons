# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an attached picture is cropped on the pad, and the agent is sent that part alone.

On a private emulator of the Fold, with the lab build. Pictures whose every pixel says where it is
are shared to the app; each is opened by a tap on its tile, cropped by dragging, and sent. What the
lab service cut for the agent (agent-<sha> beside the kept pictures) is then decoded and compared,
pixel by pixel, with the part of the picture as it is shown: right place, right way up, nothing of
the original in it. Also: a crop being made outlives the app being killed; the screen folds and
opens mid-crop; Cancel leaves what was; a sent picture opens whole.

Run: make android-crop-lab
"""

import argparse
import io
import subprocess
import tempfile
import time
from pathlib import Path

from PIL import Image

import android_early_tap as tap
import android_resume_journey as base

ROOT = base.ROOT
SIDE, ABOVE, BELOW = 40, 28, 44  # crop.luau
ON_DEVICE = "/sdcard/Pictures/jevons-crop"
THUMB = "Image. Tap to crop"
CROPPED = "Image, cropped. Tap to change the crop"


def pixel(x, y):
    return x & 255, y & 255, (x >> 8 << 4 | y >> 8) & 255


def mapped(w, h, alpha=False):
    img = Image.new("RGBA" if alpha else "RGB", (w, h))
    img.putdata([(*pixel(x, y), 0 if alpha and (x // 40 + y // 40) % 2 else 255) if alpha else pixel(x, y)
                 for y in range(h) for x in range(w)])
    return img


def smooth(w, h):
    """As mapped, in steps a JPEG keeps: red grows across, green down."""
    img = Image.new("RGB", (w, h))
    img.putdata([(x * 255 // w, y * 255 // h, 90) for y in range(h) for x in range(w)])
    return img


def until(what, holds, timeout=60):
    end = time.monotonic() + timeout
    while True:
        value = holds()
        if value or hasattr(value, "tag"):  # (a node without children is false)
            return value
        if time.monotonic() > end:
            raise AssertionError(f"{what}: not within {timeout} s; on screen {base.visible_text(base.nodes())}")
        time.sleep(0.3)


class Journey:
    def __init__(self, args, folder):
        self.args, self.folder = args, folder
        self.home = folder / "lab"
        self.kept = folder / "kept"  # where the lab puts its pictures: its temporary folder
        self.kept.mkdir()
        self.begun = time.monotonic()
        self.seen = set()

    def say(self, what):
        print(f"PASS {what} ({time.monotonic() - self.begun:.0f} s in)", flush=True)

    def shot(self, name):
        raw = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=30).stdout
        at = raw.find(b"\x89PNG")
        if self.args.shots and at >= 0:
            Path(self.args.shots, f"crop-android-{name}.png").write_bytes(raw[at:])

    def named(self, wanted, last=False):
        found = [n for n in base.nodes() if (n.get("content-desc") or n.get("text") or "").startswith(wanted)]
        return (found[-1] if last else found[0]) if found else None

    def press(self, wanted, last=False):
        x, y = base.center(until(wanted, lambda: self.named(wanted, last)))
        base.shell("input", "tap", str(x), str(y))

    def draft(self):
        rows = tap.read_rows(tap.pull_db(base, tap.DEVICE_DB, self.folder / "device"), "SELECT attachments FROM thread_draft")
        return rows[0][0] if rows else ""

    def share(self, name, mime):
        base.shell("am", "broadcast", "-a", "android.intent.action.MEDIA_SCANNER_SCAN_FILE", "-d", f"file://{ON_DEVICE}/{name}", check=False)

        def listed():
            out = base.shell("content", "query", "--uri", "content://media/external/images/media", "--projection", "_id:_display_name", check=False)
            return next((line.split("_id=")[1].split(",")[0] for line in out.splitlines() if f"_display_name={name}" in line), None)
        ident = until("the gallery lists " + name, listed)
        base.shell("am", "start", "-a", "android.intent.action.SEND", "-t", mime, "--eu", "android.intent.extra.STREAM",
                   f"content://media/external/images/media/{ident}", "--grant-read-uri-permission", "-n", base.ACTIVITY)

    def canvas(self, size):
        """Where the picture lies on the crop screen, in screen pixels: left, top and pixels to one of the picture's."""
        node = until("the crop screen", lambda: self.named("Crop: "))
        left, top, right, bottom = [int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(",")]
        d = self.density
        w, h = (right - left) / d, (bottom - top) / d
        k = min((w - 2 * SIDE) / size[0], (h - ABOVE - BELOW) / size[1], 6)
        x = left + (SIDE + (w - 2 * SIDE - size[0] * k) / 2) * d
        y = top + (ABOVE + (h - ABOVE - BELOW - size[1] * k) / 2) * d
        return x, y, k * d

    def drag(self, a, b, ms=500):
        base.shell("input", "swipe", *(str(round(v)) for v in (*a, *b)), str(ms))

    def crop(self, size, box):
        """Drags the first corner and then the last to box, (l, t, r, b) in the picture's pixels."""
        x, y, k = self.canvas(size)
        l, t, r, b = box
        self.drag((x + 4, y + 4), (x + 4 + l * k, y + 4 + t * k))
        self.drag((x + size[0] * k - 4, y + size[1] * k - 4), (x + r * k - 4, y + b * k - 4))

    def standing(self):
        mark = self.draft().split("~")
        return tuple(int(v) for v in mark[1].split(",")) if len(mark) > 1 else None

    def sent(self):
        """What the lab service cut for the agent, in the newest message."""
        def fresh():
            now = {p for p in self.kept.rglob("agent-*") if p.is_file()}
            new = now - self.seen
            self.seen |= new
            return new
        return until("the service cut a file for the agent", fresh).pop()

    def check(self, name, shown, crop, tolerance, original):
        path = self.sent()
        data = path.read_bytes()
        img = Image.open(io.BytesIO(data))
        x, y, w, h = crop
        assert img.size == (w, h), f"{name}: the agent got {img.size}, not {(w, h)}"
        got, want = img.convert("RGBA").load(), shown.convert("RGBA").load()
        worst = 0
        for j in range(0, h, max(1, h // 60)):
            for i in range(0, w, max(1, w // 60)):
                a, b = got[i, j], want[x + i, y + j]
                if a[3] == 0 and b[3] == 0:
                    continue
                worst = max(worst, *(abs(p - q) for p, q in zip(a, b)))
        assert worst <= tolerance, f"{name}: a pixel is {worst} off"
        assert not img.getexif() and b"Exif" not in data and b"EXTRA" not in data, f"{name}: more than the picture was sent"
        assert original not in path.name, f"{name}: the agent was told the original's hash"
        kept = [p for p in self.kept.rglob(original) if p.is_file()]
        assert kept, f"{name}: the whole picture was not kept"
        # The same pixels as the picture taken whole, so its size there is the picture's own.
        assert Image.open(kept[0]).size == shown.size, f"{name}: kept as {Image.open(kept[0]).size}"
        if self.args.shots:
            Path(self.args.shots, f"crop-agent-{name}{path.suffix}").write_bytes(data)
        self.say(f"{name}: the agent got {w}×{h} from ({x}, {y}) of {shown.size[0]}×{shown.size[1]}, {len(data)} bytes, worst pixel {worst} off")

    def one(self, name, mime, shown, box, tolerance, during=None):
        self.share(name, mime)
        at = time.monotonic()
        self.press(THUMB)
        self.canvas(shown.size)
        print(f"     {name}: on the message and open {time.monotonic() - at:.1f} s after sharing", flush=True)
        self.crop(shown.size, box)
        crop = until("the crop is in the draft", self.standing)
        k = self.canvas(shown.size)[2]
        for got, want in zip((crop[0], crop[1], crop[0] + crop[2], crop[1] + crop[3]), box):
            assert abs(got - want) <= 3 + 3 / k, f"{name}: cropped to {crop}, wanted {box}"
        if during:
            crop = during(crop) or crop
        self.shot(name.split(".")[0])
        self.press("Done")
        until("the tile is marked cropped", lambda: self.named(CROPPED))
        ref = self.draft()
        assert ref.endswith("#" + ",".join(map(str, crop))), ref
        self.shot(name.split(".")[0] + "-tile")
        self.press("Send")
        self.check(name.split(".")[0], shown, crop, tolerance, ref.split("#")[0])

    # --- what is done half way through a crop

    def killed(self, crop):
        base.shell("am", "force-stop", base.PACKAGE)
        base.shell("am", "start", "-n", base.ACTIVITY)
        self.canvas((1080, 2600))
        assert self.standing() == crop, "the crop was lost with the app"
        self.say("a crop being made is there after the app is killed")

    def folded(self, crop):
        subprocess.run(["adb", "-s", base.adb_serial, "emu", "fold"], check=True, capture_output=True, timeout=30)
        time.sleep(3)
        self.canvas(self.photo.size)
        self.shot("folded")
        assert self.standing() == crop, "the crop was lost as the pad folded"
        subprocess.run(["adb", "-s", base.adb_serial, "emu", "unfold"], check=True, capture_output=True, timeout=30)
        time.sleep(3)
        self.canvas(self.photo.size)
        assert self.standing() == crop, "the crop was lost as the pad opened"
        self.say("folding and opening mid-crop keeps it")

    def cancelled(self, crop):
        base.shell("input", "keyevent", "KEYCODE_BACK")
        until("back leaves the crop", lambda: self.named(THUMB))
        assert "#" not in self.draft() and "~" not in self.draft(), self.draft()
        self.press(THUMB)
        self.crop((90, 60), (20, 10, 80, 50))
        self.say("back leaves the picture as it was")
        return until("the crop is in the draft", self.standing)

    # --- the ways in from the attach menu

    def ways(self):
        """Each way in leaves a picture that opens to be cropped."""
        def pick():
            self.press("Photos")
            self.press("Photo taken")
            node = until("the picker's Add", lambda: self.named("Add") or self.named("Done"))
            base.shell("input", "tap", *(str(v) for v in base.center(node)))

        def camera():
            self.press("Camera")
            for _ in range(20):  # (the first run asks about location, then shows the shutter)
                node = next((n for w in ("Done", "Shutter", "NEXT", "Next", "While using", "Only this time") if (n := self.named(w)) is not None), None)
                if node is not None:
                    done = (node.get("content-desc") or node.get("text")) == "Done"
                    base.shell("input", "tap", *(str(v) for v in base.center(node)))
                    if done:
                        return
                time.sleep(1.5)
            raise AssertionError(f"the camera took nothing; on screen {base.visible_text(base.nodes())}")

        def latest():
            self.press("Add the screenshot")

        def screen():
            self.press("Screenshot")

        for name, way in (("the photo picker", pick), ("the camera", camera), ("this screen", screen), ("the latest screenshot", latest)):
            if name == "the latest screenshot":
                base.shell("input", "keyevent", "KEYCODE_SYSRQ")
                time.sleep(4)
            self.press("Attach an image")
            time.sleep(1)
            way()
            self.press(THUMB)
            until("the crop screen", lambda: self.named("Crop: "))
            time.sleep(1.5)
            self.shot("way-" + name.split()[-1])
            self.press("Cancel")
            self.press("Remove image")
            until("the message is without it", lambda: self.named("Remove image") is None)
            self.say(f"{name}: attached, opened to crop, and removed")

    def run(self):
        base.adb("install", "-r", self.args.apk, timeout=180)
        pictures = self.folder / "pictures"
        pictures.mkdir()
        shot = mapped(1080, 2600)
        shot.save(pictures / "screen.png")
        self.photo = smooth(1600, 1200)
        exif = Image.Exif()
        exif[0x0112] = 6  # kept on its side, shown a quarter turn clockwise
        exif[0x010E] = "EXTRA words in the file"
        self.photo.rotate(90, expand=True).save(pictures / "photo.jpg", quality=95, exif=exif)
        clear = mapped(900, 700, alpha=True)
        clear.save(pictures / "clear.png")
        tall = mapped(1080, 9000)
        tall.save(pictures / "tall.png")
        small = mapped(90, 60)
        small.save(pictures / "small.png")
        base.shell("rm", "-rf", ON_DEVICE)
        base.adb("push", str(pictures), ON_DEVICE)
        lab, port, code = base.start_lab(self.args.lab, str(self.home), env={"TMPDIR": str(self.kept)})
        try:
            base.pair(self.args.port, port, code)
            # The shell cannot grant another app a picture as the share sheet does: the app is let see them all.
            base.shell("pm", "grant", base.PACKAGE, "android.permission.READ_MEDIA_IMAGES")
            self.density = int(base.shell("wm", "density").split()[-1]) / 160
            for case in (("screen.png", "image/png", shot, (200, 300, 900, 1500), 0, self.killed),
                         ("photo.jpg", "image/jpeg", self.photo, (400, 200, 1400, 900), 10, self.folded),
                         ("clear.png", "image/png", clear, (100, 100, 500, 420), 0),
                         ("tall.png", "image/png", tall, (0, 3000, 1080, 4500), 0),
                         ("small.png", "image/png", small, (30, 5, 85, 55), 0, self.cancelled)):
                if not self.args.only or case[0].split(".")[0] in self.args.only.split(","):
                    self.one(*case)
            if not self.args.only or "ways" in self.args.only.split(","):
                self.ways()
            if self.args.only == "ways":
                return
            self.press("Image 1 of 1", last=True)
            until("the sent picture opens whole", lambda: self.named("Attach again"))
            time.sleep(1)
            self.shot("sent")
            self.press("Attach again")
            until("open to be cropped again", lambda: self.named("Done"))
            self.press("Cancel")
            until("it is on the message", lambda: self.named(CROPPED))
            self.say("a sent picture opens whole and is attached again with its crop")
        finally:
            lab.terminate()
            lab.wait(timeout=10)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default="")
    parser.add_argument("--only", default="", help="some of the pictures, by name, comma-separated")
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb_serial = args.serial
    with tempfile.TemporaryDirectory(prefix="jevons-crop-journey-") as folder:
        journey = Journey(args, Path(folder))
        try:
            journey.run()
        except (AssertionError, SystemExit):
            journey.shot("failure")
            print(base.adb("logcat", "-d", "-t", "300", "-s", "Jevons:V", "AndroidRuntime:E", check=False)[-5000:], flush=True)
            raise
    print("Crop journey passed", flush=True)


if __name__ == "__main__":
    main()
