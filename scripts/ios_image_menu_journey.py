# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a picture held on the iPad offers save, copy and attach (docs/design/image-menu.md).

On an iPad simulator of its own, made and deleted here. An agent's picture and the Mac's chart (its
Loadmon, read only) are held; what is saved is read from the simulator's own photos and decoded. The
device's question about adding to Photos is answered beforehand: once no, which must be said, then yes.

Run: make ios-image-menu-lab
"""

import argparse
import os
import shutil
import tempfile
import time
from pathlib import Path

from PIL import Image

import android_resume_journey as base
from ios_composer_journey import APP, Proxy
from ios_crop_journey import Crop, smooth

SAVE, COPY, ATTACH = "Save to photos", "Copy", "Attach to message"
PICTURE, CHART = "Sunset. Tap to see it whole", "The Mac's last week"


class Menu(Crop):
    def launch(self, code=None):
        for left in range(4, -1, -1):  # (a loaded Mac: a launch can come to nothing)
            try:
                return super().launch(code)
            except SystemExit as failed:
                if not left or "did not return a process handle" not in str(failed):
                    raise
                time.sleep(5)

    def hold(self, wanted):
        x, y, w, h = self.rect(self.until(wanted, lambda: self.named(wanted)))
        self.cli("io", "longpress", f"{round(x + w / 2)},{round(y + h / 2)}", "--duration", "1500")

    def menu(self, wanted, name):
        self.hold(wanted)
        for item in (SAVE, COPY, ATTACH):
            self.until(item, lambda i=item: self.named(i))
        self.shot(f"menu-{name}")

    def photos(self):
        media = Path.home() / "Library/Developer/CoreSimulator/Devices" / self.udid / "data/Media/DCIM"
        return {p for p in media.rglob("*") if p.is_file()}

    def save(self, wanted, name):
        before = self.photos()
        self.menu(wanted, name)
        self.press(SAVE)
        time.sleep(1)
        self.shot(f"saved-{name}")
        new = self.until("a new photo", lambda: self.photos() - before)
        assert len(new) == 1, new
        img = Image.open(new.pop())
        img.load()
        if self.args.shots:
            img.save(Path(self.args.shots, f"ios-gallery-{name}.png"))
        self.say(f"{name}: saved to Photos at {img.size[0]}×{img.size[1]}")
        return img

    def attach(self, wanted, name):
        self.menu(wanted, name)
        self.press(ATTACH)
        self.until("the picture is on the message", self.draft_hash)
        self.until("its tile", lambda: self.named("Remove image"))
        self.shot(f"attached-{name}")
        self.press("Remove image")
        self.until("the message without it", lambda: self.named("Remove image") is None)
        self.say(f"{name}: on the message, and in the draft")

    def go(self):
        self.boot()
        shown = smooth(900, 600)
        shown.save(self.folder / "sunset.png")
        said = self.folder / "reply.md"
        said.write_text(f"Here is the drawing 🥾:\n\n![Sunset]({self.folder}/sunset.png)\n")
        self.lab, port, code = base.start_lab(self.args.lab, str(self.folder / "lab"), env={"JEVONS_LAB_HISTORY": "4"}, flags=("--machine",))
        self.proxy = Proxy(port)
        self.proxy.upstream = port
        self.launch(code)
        self.ready()
        self.control(f"say {said}")
        x, y, w, h = self.rect(self.until("the picture", lambda: self.named(PICTURE)))
        # A topic's card can be over the chat, which the first touch only puts away.
        self.cli("io", "tap", f"{round(x + w + 60)},{round(y + h - 80)}")
        time.sleep(2)
        x, y, w, h = self.rect(self.until("the picture", lambda: self.named(PICTURE)))
        self.cli("io", "swipe", f"{round(x + w / 2)},{round(y + h / 2)},{round(x + w / 2)},{round(y + h / 2 + 250)}")
        time.sleep(2)
        now = self.named(PICTURE)
        assert now is None or abs(self.rect(now)[1] - y) > 20, "a drag that starts on a picture does not scroll the chat"
        self.cli("io", "swipe", f"{round(x + w / 2)},{round(y + h / 2)},{round(x + w / 2)},{round(y + h / 2 - 450)}")
        time.sleep(2)
        self.say("a drag that starts on a picture scrolls the chat")

        self.simctl("privacy", self.udid, "revoke", "photos-add", APP)
        self.launch()  # (a changed permission ends the app)
        self.menu(PICTURE, "reply")
        self.press(SAVE)
        self.until("said why not", lambda: self.named("Not saved: "))
        self.shot("refused")
        self.say("no permission is said")
        self.simctl("privacy", self.udid, "grant", "photos-add", APP)
        self.launch()

        img = self.save(PICTURE, "reply")
        assert img.size == shown.size, f"saved at {img.size}"
        self.attach(PICTURE, "reply")
        self.menu(PICTURE, "reply")
        self.press(COPY)
        time.sleep(1)
        print("     " + " ".join(self.simctl("pbinfo", self.udid).stdout.split())[:400], flush=True)
        self.shot("copied")  # (what is said goes before a busy Mac can read the screen)
        self.until("an image on the clipboard", lambda: any(k in self.simctl("pbinfo", self.udid).stdout
                                                            for k in ("public.png", "public.jpeg")))
        self.say("reply: copied, an image on the simulator's clipboard")

        self.press("Mac: CPU ")
        img = self.save(CHART, "loadmon")
        assert len(img.convert("RGB").resize((200, 200)).getcolors(40000)) > 4, "the picture is blank"
        self.attach(CHART, "loadmon")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", required=True)
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    parser.add_argument("--device", default="iPad Pro 13-inch (M5)")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    parser.add_argument("--shots", default="")
    args = parser.parse_args()
    if args.shots:
        Path(args.shots).mkdir(parents=True, exist_ok=True)
    # In a folder a reply may show pictures from (replyImageRoots).
    folder = Path(tempfile.mkdtemp(prefix="claude-ios-image-menu-", dir="/private/tmp"))
    journey = Menu(args, folder)
    try:
        journey.go()
    except (AssertionError, SystemExit):
        if journey.udid:
            journey.shot("failure")
        raise
    finally:
        journey.close()
        shutil.rmtree(folder, ignore_errors=True)
    print(f"iOS image menu journey passed in {time.monotonic() - journey.started:.0f} s", flush=True)


if __name__ == "__main__":
    main()
