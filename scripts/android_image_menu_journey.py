# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a picture held on the pad offers save, copy and attach (docs/design/image-menu.md).

On a private emulator of the Fold, with the lab build. An agent's reply holds a picture and a badge;
the bar has this Mac's Loadmon and plan usage, read only. The picture, the one attached with it, the
Mac's chart, the usage limits' and the trend's are each held, and what the menu does is checked where
it lands: the file in the gallery, decoded; the draft's row; the picture on the message. A badge, an
emoji, the bar's meters and an icon button are held too, and offer nothing.

Run: make android-image-menu-lab
"""

import argparse
import io
import subprocess
import tempfile
import time
from pathlib import Path

from PIL import Image, ImageDraw

import android_early_tap as early
import android_resume_journey as base

SAVE, COPY, ATTACH = "Save to photos", "Copy", "Attach to message"
ITEMS = (SAVE, COPY, ATTACH)
GALLERY = "/sdcard/Pictures/Jevons"
HOLD_MS = 2000  # (a stalled emulator reads a shorter one as a tap)


def words(n):
    return n.get("content-desc") or n.get("text") or ""


def bounds(n):
    return [int(v) for v in n.get("bounds").replace("][", ",").strip("[]").split(",")]


def starts(prefix):
    # (Folded words have a name of their own, and are still there as text.)
    return lambda found: next((n for n in found if words(n).startswith(prefix) or n.get("text", "").startswith(prefix)), None)


class Journey:
    def __init__(self, args, folder):
        self.args, self.folder, self.begun = args, folder, time.monotonic()
        self.saved, self.told = set(), set()

    def say(self, what):
        print(f"PASS {what} ({time.monotonic() - self.begun:.0f} s in)", flush=True)
        self.failures()

    def failures(self):
        """The app's own account of handlers that failed. One cut off by its time limit is a busy Mac's
        (2.5 s by the clock alone, whatever CPU it had) and is printed; any other is a fault."""
        for line in base.adb("logcat", "-d", "-s", "Jevons:E", check=False).splitlines():
            if "PadSession" in line and line not in self.told:
                self.told.add(line)
                print("     the app: " + line, flush=True)
                assert "execution time limit" in line, "a handler failed"

    def shot(self, name):
        raw = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=30).stdout
        at = raw.find(b"\x89PNG")
        if at >= 0:
            (self.args.out / f"{name}.png").write_bytes(raw[at:])

    def see(self, prefix, timeout=60):
        return base.wait_for(prefix, starts(prefix), timeout=timeout)

    def tap(self, prefix, timeout=60):
        x, y = base.center(self.see(prefix, timeout))
        base.shell("input", "tap", str(x), str(y))

    def hold(self, node):
        x, y = (str(v) for v in base.center(node))
        base.shell("input", "swipe", x, y, x, y, str(HOLD_MS))

    def menu(self, prefix, name):
        """Holds the picture; the three items are whole and stand apart."""
        self.hold(self.see(prefix))
        found = base.wait_for(f"the menu on {name}", lambda f: f if all(starts(i)(f) is not None for i in ITEMS) else None, timeout=20)
        boxes = [bounds(starts(i)(found)) for i in ITEMS]
        d = self.density
        for (_, _, _, low), (_, top, _, _) in zip(boxes, boxes[1:]):
            assert (top - low) / d >= 16, f"{name}: items {(top - low) / d:.0f} pt apart"
        self.shot(f"menu-{name}")

    def nothing(self, node, what, back=False):
        self.hold(node)
        time.sleep(1.5)
        found = base.nodes()
        assert found and starts(SAVE)(found) is None, f"{what} offered the menu"
        self.shot("nothing-" + what.replace(" ", "-"))
        if back:
            base.shell("input", "keyevent", "KEYCODE_BACK")  # (whatever the hold opened, or the app itself)
            time.sleep(1)
            base.shell("am", "start", "-n", base.ACTIVITY)
            time.sleep(1)
        self.say(f"{what}, held, has no menu")

    def files(self):
        return {line.strip() for line in base.shell("ls", "-1", GALLERY, check=False).splitlines() if line.strip().startswith("jevons")}

    def save(self, name):
        self.tap(SAVE)
        at = time.monotonic()
        while not (new := self.files() - self.saved):
            assert time.monotonic() - at < 45, f"{name}: nothing new in the gallery"
            time.sleep(0.1)
        took = time.monotonic() - at
        time.sleep(0.8)
        self.shot(f"saved-{name}")  # (what is said goes in 2.5 s, before a busy Mac can read the screen)
        assert len(new) == 1, f"{name}: the gallery has {new}"
        self.saved |= new
        file = new.pop()
        for left in range(9, -1, -1):  # (seen by name a moment before its bytes are given to a reader)
            here = self.folder / "pulled"
            base.adb("pull", f"{GALLERY}/{file}", str(here), check=False)
            data = here.read_bytes() if here.exists() else b""
            here.unlink(missing_ok=True)
            try:
                img = Image.open(io.BytesIO(data))
                break
            except OSError:
                assert left, f"{name}: {file} is no picture: {data[:120]!r}"
                time.sleep(0.5)
        img.load()
        (self.args.out / f"gallery-{name}{Path(file).suffix}").write_bytes(data)
        listed = base.shell("content", "query", "--uri", "content://media/external/images/media", "--projection", "_display_name:is_pending")
        assert any(file in line and "is_pending=0" in line for line in listed.splitlines()), f"{name}: the gallery does not list {file}"
        self.say(f"{name}: saved as {file}, {img.size[0]}×{img.size[1]}, {len(data)} bytes, there {took:.1f} s after the tap")
        return img

    def copy(self, name):
        self.tap(COPY)
        time.sleep(0.7)
        self.shot(f"copied-{name}")

    def paste(self, name):
        """What was copied is on the clipboard: pasted into the message, it is an attachment."""
        box = base.wait_for("the message box", lambda f: next((n for n in f if n.get("class", "").endswith("EditText")), None))
        base.shell("input", "tap", *(str(v) for v in base.center(box)))
        time.sleep(1.5)
        base.shell("input", "keyevent", "KEYCODE_PASTE")
        self.see("Remove image", 40)
        self.shot(f"pasted-{name}")
        self.say(f"{name}: copied, and pasted into the message")
        self.clear()
        base.shell("input", "keyevent", "KEYCODE_BACK")  # (the keyboard, or the app itself)
        time.sleep(1)
        base.shell("am", "start", "-n", base.ACTIVITY)
        time.sleep(1)

    def draft(self):
        """The draft's revision and the pictures it names. (A sent one keeps its row: its number is used up.)"""
        rows = early.read_rows(early.pull_db(base, early.DEVICE_DB, self.folder / "device"), "SELECT rev, attachments FROM thread_draft")
        return rows[0] if rows else (0, "")

    def attach(self, name):
        before, _ = self.draft()
        self.tap(ATTACH)
        self.see("Remove image", 40)
        end = time.monotonic() + 30
        while not ((now := self.draft())[0] > before and now[1]):
            assert time.monotonic() < end, f"{name}: the draft's row is {now}, was at {before}"
            time.sleep(0.5)
        self.shot(f"attached-{name}")
        self.say(f"{name}: on the message, and in the draft's row")

    def clear(self):
        self.tap("Remove image")
        base.wait_for("the message without it", lambda f: True if f and starts("Remove image")(f) is None else None)

    def panel(self, meter, chart, name, check=(), tab=None, timeout=60):
        for left in range(2, -1, -1):  # (a tap as the app comes back to the front can come to nothing)
            self.tap(meter)
            try:
                self.see(tab or chart, 15)
                break
            except AssertionError:
                print(f"     {name}: a tap on the meter opened nothing", flush=True)
                if not left:
                    raise
        if tab:
            self.tap(tab)
        self.see(chart, timeout)
        time.sleep(1)
        self.menu(chart, name)
        img = self.save(name)
        assert min(img.size) > 200, f"{name}: saved at {img.size}"
        assert len(img.convert("RGB").resize((200, 200)).getcolors(40000)) > 4, f"{name}: the picture is blank"
        self.menu(chart, name)
        self.copy(name)
        self.menu(chart, name)
        self.attach(name)
        self.clear()
        self.paste(name)

    def chat(self, picture, right, low):
        shown = (900, 600)
        x, y = base.center(self.see(picture))
        top = bounds(self.see(picture))[1]
        base.shell("input", "swipe", str(x), str(y), str(x), str(y + 500), "250")
        time.sleep(1.5)
        moved = starts(picture)(base.nodes())
        assert moved is None or bounds(moved)[1] != top, "a drag that starts on a picture does not scroll the chat"
        base.shell("input", "swipe", str(x), str(y), str(x), str(y - 1500), "250")
        time.sleep(2)
        self.say("a drag that starts on a picture scrolls the chat")
        self.menu(picture, "reply")
        img = self.save("reply")
        r, g, b = img.convert("RGB").getpixel((img.size[0] // 2, img.size[1] * 45 // 100))
        assert abs(r - 0xD9) < 12 and abs(g - 0x57) < 12 and abs(b - 0x3F) < 12, f"the saved picture has {(r, g, b)} at its middle"
        assert img.size == shown, f"the reply's picture was saved at {img.size}, not whole"
        self.menu(picture, "reply")
        self.copy("reply")
        self.paste("reply")
        # Opened whole, and held there.
        self.tap(picture)
        node = base.wait_for("the picture opened whole", lambda f: next((n for n in f if "Pinch to come closer" in words(n)), None))
        time.sleep(1)
        self.hold(node)
        self.see(SAVE, 20)
        self.shot("menu-whole")
        self.save("whole")
        base.shell("input", "keyevent", "KEYCODE_BACK")
        time.sleep(1)

        for _ in range(4):  # (the badge is under the picture, below the edge of the screen)
            if starts("Badge")(base.nodes()) is not None:
                break
            base.shell("input", "swipe", str(right + 100), str(low), str(right + 100), str(low - 400), "300")
            time.sleep(1.5)
        self.nothing(self.see("Badge"), "a small badge", back=True)
        self.menu(picture, "reply")
        self.attach("reply")

        # The one now on the message, then the same one sent: the owner's own attachment.
        tile = "Image. Tap to crop"
        self.hold(self.see(tile))
        self.see(SAVE, 20)
        self.shot("menu-staged")
        self.save("staged")
        self.tap("Send")
        sent = "Image 1 of 1"
        self.see(sent)
        time.sleep(1)
        self.menu(sent, "sent")
        self.save("sent")
        self.menu(sent, "sent")
        self.attach("sent")
        self.clear()

    def decor(self):
        """What is not content."""
        self.nothing(self.see("Here is the drawing"), "words with an emoji", back=True)
        self.nothing(self.see("Attach an image"), "an icon button", back=True)
        self.nothing(self.see("Mac: CPU "), "the Mac's meter in the bar", back=True)

    def charts(self):
        self.panel("Usage: ", "Usage limits: ", "limits", tab="Limits")
        self.panel("Mac: CPU ", "The Mac's last week", "loadmon")
        self.panel("Usage: ", "Usage trend: ", "trend", tab="Trend", timeout=400)

    def run(self):
        art = self.folder / "art"
        art.mkdir()
        shown = Image.new("RGB", (900, 600), "#F4E9D8")
        pen = ImageDraw.Draw(shown)
        pen.ellipse((300, 120, 600, 420), fill="#D9573F")
        pen.rectangle((0, 440, 900, 600), fill="#3E7C6B")
        shown.save(art / "sunset.png")
        Image.new("RGB", (110, 20), "#3E7C6B").save(art / "badge.png")
        said = art / "reply.md"
        said.write_text(f"Here is the drawing 🥾:\n\n![Sunset]({art}/sunset.png)\n\n![Badge]({art}/badge.png)\n")

        base.adb("install", "-r", self.args.apk, timeout=180)
        lab, port, code = base.start_lab(self.args.lab, str(self.folder / "lab"),
                                         env={"JEVONS_LAB_HISTORY": "4"}, flags=("--machine", "--usage-limits", "--usage-trend"))
        try:
            base.pair(self.args.port, port, code)
            self.density = int(base.shell("wm", "density").split()[-1]) / 160
            lab.stdin.write(f"say {said}\n")
            lab.stdin.flush()

            picture = "Sunset. Tap to see it whole"
            _, _, right, y = bounds(self.see(picture))
            # The lab can open with a topic's card over the chat, which the first touch only puts away.
            base.shell("input", "tap", str(right + 100), str(y - 200))
            time.sleep(2)
            if self.args.only != "charts":
                self.chat(picture, right, y)
            if self.args.only != "chat":
                self.decor()
                self.charts()
        finally:
            lab.terminate()
            lab.wait(timeout=10)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    parser.add_argument("--only", choices=("chat", "charts"), help="one half: the chat's pictures, or what has no menu and the charts")
    parser.add_argument("--out", type=Path, required=True, help="where the screenshots go")
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    args.out.mkdir(parents=True, exist_ok=True)
    base.adb_serial = args.serial
    # In a folder a reply may show pictures from (replyImageRoots).
    with tempfile.TemporaryDirectory(prefix="claude-image-menu-", dir="/private/tmp") as folder:
        journey = Journey(args, Path(folder))
        try:
            journey.run()
        except (AssertionError, SystemExit):
            journey.shot("failure")
            print(base.adb("logcat", "-d", "-t", "300", "-s", "Jevons:V", "AndroidRuntime:E", check=False)[-5000:], flush=True)
            raise
    print("Image menu journey passed; screenshots in", args.out, flush=True)


if __name__ == "__main__":
    main()
