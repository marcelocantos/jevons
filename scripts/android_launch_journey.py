# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a card's link starts an installed app (docs/design/app-links.md, "Starting an app").

The owner, 2026-12-25, of a try card for a game: "[Is there a] facility that lets me start an app
while the card is open, or from the card?"

With a lab build and the lab backend, told two apps a link may start (JEVONS_LAB_LAUNCH_APPS): one
that is on the device and one that is not. On the card "Try the game":
- the app that is there is a button, "Open <its name>", and the one that is not is a line saying
  it is not installed, with no button;
- a tap on the button puts that app in front, in a task of its own, listed by its package alone
  (the host finds its launcher activity) and, with --app Name=package/activity, by that activity
  too (the form an older Jevons app also takes);
- the app was started by Jevons' package, with extras (Jevons says where it was opened from);
- Back, from the app's first screen, lands in Jevons with the card still open. An app that eats
  Back fails here: a GE game needs a ge with GeActivity's handleBack.

On a private emulator the app is Android's own Settings (`make android-launch-lab`). On a lab
phone that has the real thing, name it and hold the phone in spyder:
    make android-launch-journey ANDROID_SERIAL=<serial> \
        JOURNEY_FLAGS="--spyder-owner <owner> --app 'Kite Rally Dev=com.squz.kiterally.dev/ge.GeActivity'"
Never the owner's device.
"""

import argparse
import json
import os
import re
import subprocess
import tempfile
import time
from pathlib import Path

import android_send_journey as send

base = send.base

# The owner's Fold and phone: never driven.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
GHOST = "Ghost App"
START_TIMEOUT = 30


def visible(text):
    return base.wait_for(text, lambda nodes: send.find_text(nodes, text))


def on_card(text):
    """A thing on the open card, brought into view: a card with several links is taller than
    the room a phone gives it, and what is scrolled off is not on screen at all."""
    for _ in range(4):
        found = base.nodes()
        node = send.find_text(found, text)
        if node is not None:
            return node
        last = send.find_text(found, "Open ")
        if last is None:
            last = send.find_text(found, "Close topic")
        assert last is not None, f"no card to scroll for {text}; on screen: {base.visible_text(found)}"
        x, y = base.center(last)
        base.shell("input", "swipe", str(x), str(y), str(x), str(max(y - 500, 100)), "400")
        time.sleep(1)
    raise AssertionError(f"{text}: not on the card; on screen: {base.visible_text(base.nodes())}")


def started(title, package):
    button = on_card("Open " + title)
    tapped = time.monotonic()
    send.tap(button)
    deadline = tapped + START_TIMEOUT
    while package + "/" not in base.focus_owner():
        assert time.monotonic() < deadline, f"{package} did not come to the front; focus: {base.focus_owner()}"
        time.sleep(0.3)
    print(f"PASS one tap on Open {title} put {package} in front in {time.monotonic() - tapped:.1f} s: {base.focus_owner()}", flush=True)


def back_to_jevons(title):
    """Back at the app's first screen returns to the card."""
    time.sleep(3)  # a game takes Back once its first screen is up
    base.shell("input", "keyevent", "KEYCODE_BACK")
    deadline = time.monotonic() + START_TIMEOUT
    while send.PACKAGE + "/" not in base.focus_owner():
        assert time.monotonic() < deadline, f"Back did not return to Jevons; focus: {base.focus_owner()}"
        time.sleep(0.3)
    visible("Open " + title)  # only the card has it; a tall card has its header scrolled off
    print(f"PASS Back from {title} landed in Jevons with the card still open", flush=True)


def journey(title, package, named):
    # A chip tapped while the list is still settling after pairing is not always taken: tap it
    # until its card is up (its summary shows only on the card).
    for attempt in range(1, 5):
        found = base.wait_for("the topic's chip", lambda nodes: nodes if send.find_text(nodes, "Try the game") is not None else None)
        chip = next((n for n in found if (n.get("text") or n.get("content-desc") or "") == "Try the game"), None)
        if chip is None:
            chip = send.find_text(found, "Try the game")
        send.tap(chip)
        try:
            base.wait_for("the card", lambda nodes: send.find_text(nodes, "A build to try."), timeout=10)
            break
        except AssertionError as missing:
            print(f"tap {attempt} did not open the card: {missing}", flush=True)
            if attempt == 4:
                raise
    visible("Open " + title)
    found = base.nodes()
    gone = GHOST + " is not installed on this device"
    assert send.find_text(found, gone) is not None, "the card does not say the missing app is not installed"
    assert send.find_text(found, "Open " + GHOST) is None, "the card offers a button for an app that is not there"
    print(f"PASS the card offers Open {title}, and says {GHOST} is not installed", flush=True)

    base.shell("am", "force-stop", package)  # so that Back is pressed on its first screen
    started(title, package)
    tasks = base.shell("dumpsys", "activity", "activities", check=False)
    ours = [line for line in tasks.splitlines() if "* Task{" in line and send.PACKAGE in line]
    assert ours and not any(package in line for line in ours), f"the app was started inside Jevons' own task: {ours}"
    print("PASS it runs in a task of its own, not inside Jevons", flush=True)

    record = base.shell("dumpsys", "activity", "activities", check=False)
    sent = [line for line in record.splitlines() if "launchedFromPackage=" + send.PACKAGE + " " in line]
    assert sent, "Android does not record Jevons as the app that started it"
    assert any("Intent {" in line and package + "/" in line and "(has extras)" in line for line in record.splitlines()), (
        "the app was started with no extras")
    print("PASS it was started by Jevons, with extras", flush=True)

    back_to_jevons(title)
    if named:
        base.shell("am", "force-stop", package)
        started(title + " by its activity", package)
        back_to_jevons(title + " by its activity")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--spyder-owner", default="", help="the spyder reservation holding a physical device")
    parser.add_argument("--app", default="Settings=com.android.settings", help="Name=package of an app that is on the device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(send.ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    if args.serial in OWNERS:
        raise SystemExit("Refusing to drive the owner's device")
    physical = not args.serial.startswith("emulator-")
    if physical:
        held = subprocess.run(["spyder", "reservations"], capture_output=True, text=True, timeout=30).stdout
        aliases = {r["device"] for r in json.loads(held or "[]") if r.get("owner") == args.spyder_owner}
        inventory = json.loads(Path.home().joinpath(".spyder/inventory.json").read_text())
        serials = {str(e.get("android_serial") or e.get("serial") or "") for e in inventory if e.get("alias") in aliases}
        if not args.spyder_owner or args.serial not in serials:
            raise SystemExit("A physical device must be a lab one, reserved through spyder by --spyder-owner")
    title, _, target = args.app.partition("=")
    package, _, activity = target.partition("/")
    base.adb_serial = args.serial
    if "package:" + package not in base.shell("pm", "list", "packages", package).split():
        raise SystemExit(f"{package} is not on this device: the journey needs an app that is")
    base.adb("install", "-r", args.apk, timeout=180)
    # The app that is started may be a game with music: nothing is heard, and a lab phone gets
    # its volume back.
    was = re.search(r"volume is (\d+)", base.shell("cmd", "media_session", "volume", "--stream", "3", "--get", check=False))
    base.shell("cmd", "media_session", "volume", "--stream", "3", "--set", "0", check=False)
    apps = {"the-app": {"name": title, "android": package}, "ghost": {"name": GHOST, "android": "com.canticode.nosuchapp.ghost"}}
    if activity:
        apps["the-app-named"] = {"name": title + " by its activity", "android": target}
    with tempfile.TemporaryDirectory(prefix="jevons-launch-") as directory:
        lab, host_port, code = base.start_lab(args.lab, str(Path(directory) / "lab"), env={"JEVONS_LAB_LAUNCH_APPS": json.dumps(apps)})
        try:
            base.pair(args.port, host_port, code)
            journey(title, package, bool(activity))
        finally:
            lab.terminate()
            lab.wait()
            if physical:
                # Leave a lab phone as it was found: the app this run started, stopped.
                base.shell("am", "force-stop", package, check=False)
                base.shell("input", "keyevent", "KEYCODE_HOME", check=False)
                if was:
                    base.shell("cmd", "media_session", "volume", "--stream", "3", "--set", was.group(1), check=False)


if __name__ == "__main__":
    main()
