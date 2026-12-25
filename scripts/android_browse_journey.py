# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a held address offers Open on Mac, and the Mac is asked to open exactly it.

On a private emulator, with a lab build and the lab backend (whose Open on Mac opens nothing and
prints the address it was given):
- the owner's own message holds an address: holding the bubble puts up the menu with Open on Mac;
- a reply's link held does the same, and choosing Open on Mac closes the menu, asks the lab's Mac
  for that address once, shows "Opened on Mac", and nothing opens on the pad itself;
- holding shows the menu and no more: nothing is asked until the item is tapped.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Its scratch directory (printed)
is left in the system's temporary folder. Run:
    make android-browse-lab
"""

import argparse
import importlib.util
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
sending = load("android_send_journey")
opening = load("android_open_journey")

MINE = "https://example.com/mine"
REPLY = "https://browse.example.com/jevons-browse"
REPLY_HOST = "browse.example.com"
LONG = "https://accounts.google.com.security-check.a-very-long-subdomain-that-goes-on-and-on.and-on-again.example-attacker-domain.net/signin?x=1"
ASKED = "Open on Mac would open a page on "


def node_with(found, wanted):
    return sending.find_text(found, wanted)


def hold(node):
    x, y = base.center(node)
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), "900")


def asked(log):
    return [line.split(ASKED, 1)[1].strip() for line in log.read_text().splitlines() if ASKED in line]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    for module in (base, sending.base, opening.base):
        module.adb_serial = args.serial
    sending.SHOTS = Path(args.out) if args.out else None

    scratch = Path(tempfile.mkdtemp(prefix="jevons-browse-"))
    print("scratch:", scratch, flush=True)
    log = scratch / "lab.log"
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"), stderr=log.open("w"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        sending.send("Look at " + MINE)
        base.wait_for("the agent's reply", lambda f: node_with(f, sending.AGENT_REPLY))
        words = scratch / "reply.txt"
        words.write_text(REPLY + "\n")
        lab.stdin.write(f"say {words}\n")
        lab.stdin.flush()
        base.wait_for("the reply's link", lambda f: node_with(f, "jevons-browse"))
        time.sleep(2)

        mine = base.wait_for("the owner's message", lambda f: node_with(f, "example.com/mine"))
        hold(mine)
        base.wait_for("the menu for my message", lambda f: node_with(f, "Open on Mac"))
        base.wait_for("the address in the menu",
                      lambda f: any((n.get("text") or "") == "example.com" for n in f) or None)
        sending.shot("1-menu-own-message")
        # Back puts the menu away, and the chat stays.
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("the menu gone", lambda f: None if node_with(f, "Open on Mac") or not f else True)
        assert opening.focused_package() == base.PACKAGE, "back closed the menu, not the app"
        print("PASS holding my own message offered Open on Mac, and back put it away", flush=True)

        link = base.wait_for("the reply's link", lambda f: node_with(f, "jevons-browse"))
        hold(link)
        item = base.wait_for("the menu for the link", lambda f: node_with(f, "Open on Mac"))
        sending.shot("2-menu-link")
        assert asked(log) == [], f"holding asked nothing: {asked(log)}"
        sending.tap(item)
        base.wait_for("Opened on Mac", lambda f: node_with(f, "Opened on Mac"), timeout=30)
        sending.shot("3-opened")
        assert asked(log) == [REPLY_HOST], f"the Mac was asked for the link's host, once: {asked(log)}"
        assert opening.focused_package() == base.PACKAGE, "nothing opened on the pad"
        print("PASS a held link was asked of the Mac, once, and the pad said so", flush=True)

        words.write_text(LONG + "\n")
        lab.stdin.write(f"say {words}\n")
        lab.stdin.flush()
        hold(base.wait_for("the long link", lambda f: node_with(f, "signin")))
        base.wait_for("the menu for the long link", lambda f: node_with(f, "Open on Mac"))
        host = LONG.split("/")[2]
        base.wait_for("the whole host", lambda f: any((n.get("text") or "") == host for n in f) or None)
        sending.shot("4-menu-long-host")
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("the menu gone", lambda f: None if node_with(f, "Open on Mac") or not f else True)

        lab.stdin.write("mac-off\n")
        lab.stdin.flush()
        time.sleep(3)
        hold(base.wait_for("the long link", lambda f: node_with(f, "signin")))
        base.wait_for("Copy alone", lambda f: node_with(f, "Copy"))
        assert node_with(base.nodes(), "Open on Mac") is None, "a pad without permission offers no Open on Mac"
        sending.shot("5-menu-no-permission")
        sending.tap(base.wait_for("Copy", lambda f: node_with(f, "Copy")))
        base.wait_for("Link copied", lambda f: node_with(f, "Link copied"))
        print("PASS a long host shows whole, and a pad without permission offers Copy alone", flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            sending.shot("failed")
            sending.diagnose(scratch)
            print(log.read_text()[-4000:], flush=True)
        except Exception as why:  # the failure itself is what matters
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
    print("Browse journey passed")


if __name__ == "__main__":
    main()
