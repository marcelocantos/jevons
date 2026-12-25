# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Replace Jevons underneath the owner on demand, to watch an app update happen.

Counts down (time to close the card and scroll the chat up), then reinstalls the very APK the
Fold already has, over itself, with Jevons in front. Nothing is built and no version changes;
data is kept. The install is recorded as the app's own, as after a self-update, so Jevons
takes its self-update path: the process is replaced and it reopens itself.

What this does not do: the download, hashing and staging a self-update does inside the running
app before the install.

    make fold-update-test [DELAY=30]
    uv run --no-project scripts/fold_update_drill.py --serial emulator-5556   # a lab device

With --when-present it starts by itself, when the owner can watch: they are at the Mac (the
service's presence, docs/design/presence.md) and the Fold has Jevons in front with no card open
and the chat scrolled up. It waits for that for up to WAIT, tells the Fold what is about to happen,
counts down, and goes back to waiting if the owner moved on meanwhile.

    make fold-update-test WHEN_PRESENT=8h     # as a cv job, so the wait outlives the turn
"""

import argparse
import json
import os
import re
import subprocess
import sys
import time

from install_pad import ANDROID_APP, say
from install_service import PROGRAM, service_home, wait_for_dictation

OWNER = "fold-update-test"
REOPEN_LIMIT = 90
# The notice the Fold shows from the countdown until the app is back.
NOTICE = ("--source", "fold-update-test", "--key", "watch")
DURATION = re.compile(r"(\d+)([smh])")


class Failed(Exception):
    pass


def run(*args: str, timeout: int = 30, check: bool = True) -> str:
    result = subprocess.run(args, capture_output=True, text=True, timeout=timeout)
    if check and result.returncode:
        raise Failed(f"{' '.join(args)}: {(result.stderr or result.stdout).strip()}")
    return result.stdout.strip()


def fold() -> tuple[str, str]:
    """The Fold's hardware id from Spyder's inventory, and an adb transport that answers as it."""
    hardware = json.loads(run("spyder", "resolve", "Fold", "--json"))["android_serial"]
    for line in run("adb", "devices").splitlines()[1:]:
        fields = line.split()
        if len(fields) == 2 and fields[1] == "device":
            answered = run("adb", "-s", fields[0], "shell", "getprop", "ro.serialno", check=False)
            if answered == hardware:
                return hardware, fields[0]
    raise Failed("the Fold is not reachable over adb (USB or wireless debugging)")


class Device:
    def __init__(self, serial: str):
        self.serial = serial

    def shell(self, *args: str, timeout: int = 30, check: bool = True) -> str:
        return run("adb", "-s", self.serial, "shell", *args, timeout=timeout, check=check)

    def package(self) -> dict[str, str]:
        dump = self.shell("dumpsys", "package", ANDROID_APP)
        found = {}
        for key, pattern in (("version", r"versionCode=(\d+)"), ("updated", r"lastUpdateTime=(.+)"),
                             ("installer", r"installerPackageName=(\S+)")):
            match = re.search(pattern, dump)
            found[key] = match[1].strip() if match else ""
        return found

    def pid(self) -> str:
        return self.shell("pidof", ANDROID_APP, check=False)

    def front(self) -> str:
        """The activity on top, as Android names it; empty when none is resumed."""
        activities = self.shell("dumpsys", "activity", "activities")
        match = re.search(r"topResumedActivity=.*? (\S+/\S+)", activities)
        return match[1] if match else ""

    def in_front(self) -> bool:
        return self.front().startswith(ANDROID_APP + "/")


def installed_apk(device: Device) -> str:
    paths = device.shell("pm", "path", ANDROID_APP, check=False).splitlines()
    if len(paths) != 1 or not paths[0].startswith("package:"):
        raise Failed(f"expected one installed APK of {ANDROID_APP}, found {paths or 'none'}")
    return paths[0].removeprefix("package:")


def service(*args: str) -> dict:
    """What the installed service answers a command of its own that prints JSON."""
    home = service_home()
    if not home:
        raise Failed("the service's LaunchAgent names no JEVONS_HOME, so it cannot be asked")
    result = subprocess.run([str(PROGRAM), *args], capture_output=True, text=True, timeout=30,
                            env={**os.environ, "JEVONS_HOME": home})
    if result.returncode:
        raise Failed(f"jevons {' '.join(args)}: {(result.stderr or result.stdout).strip()}")
    return json.loads(result.stdout) if result.stdout.strip() else {}


def not_watching() -> str:
    """Why the owner could not watch an update now; empty when they can.

    Both facts are the service's own rows: presence (the Mac's input), and what the Fold says of
    its own screen (in front, the card it has open, where the chat is scrolled to)."""
    if service("presence").get("state") != "present":
        return "the owner is not at the Mac"
    view = service("pad", "view", "fold", "--json")
    kept = view.get("kept") or {}
    if not view.get("connected") or not view.get("front"):
        return "Jevons is not in front on the Fold"
    if kept.get("topic_card"):
        return "a card is open on the Fold"
    if not kept.get("scroll"):
        return "the Fold's chat is at its end, not scrolled up"
    return ""


def wait_until_watching(wait: int, delay: int) -> None:
    """Returns once the owner can watch, has been told, and could still watch after the countdown."""
    deadline = time.monotonic() + wait
    said = None
    while True:
        why = not_watching()
        if why:
            if why != said:
                say(f"waiting: {why}")
                said = why
            if time.monotonic() > deadline:
                raise Failed(f"nothing was installed: after the whole wait, {why}")
            time.sleep(2)
            continue
        say("the owner is at the Mac and the Fold is ready; telling the Fold")
        service("notify", "raise", *NOTICE, "--severity", "info", "--title", f"App update test in {delay} s",
                "--body", "Jevons reinstalls itself here in a moment. Leave the chat as it is and watch: "
                "it should not freeze, and the chat should come back where it is now.")
        time.sleep(delay)
        why = not_watching()
        if not why:
            return
        service("notify", "clear", *NOTICE)
        say(f"not now: {why}")
        said = why


def replace(device: Device, delay: int) -> None:
    before = device.package()
    staged = f"/data/local/tmp/jevons-update-test-{os.getpid()}.apk"
    try:
        # Copied on the device before the countdown, so the install starts when it ends.
        device.shell("cp", installed_apk(device), staged, timeout=60)
        say(f"Jevons build {before['version']} is installed; the same APK goes over it.")
        if delay:
            say("Now close the card and scroll the chat up.")
        for left in range(delay, 0, -1):
            print(f"  updating in {left:2d} s", end="\r", flush=True)
            time.sleep(1)
        print(" " * 24, end="\r")
        wait_for_dictation()
        if not device.in_front():
            raise Failed(f"Jevons is not in front (on top: {device.front() or 'nothing, screen off or locked'}). "
                         "Nothing was installed. Open it and run this again.")
        old = device.pid()
        say("installing now")
        started = time.monotonic()
        # -i: the app stays its own installer, which is what makes it reopen itself.
        out = device.shell("pm", "install", "-r", "-i", ANDROID_APP, staged, timeout=180)
        if "Success" not in out:
            raise Failed(f"install failed: {out}")
        say(f"installed in {time.monotonic() - started:.1f} s; waiting for Jevons to reopen itself")
        deadline = time.monotonic() + REOPEN_LIMIT
        while not (device.pid() not in ("", old) and device.in_front()):
            if time.monotonic() > deadline:
                raise Failed(f"installed, but Jevons did not come back to the front within {REOPEN_LIMIT} s")
            time.sleep(0.5)
        say(f"Jevons is back in front, {time.monotonic() - started:.1f} s after the install began")
        after = device.package()
        if after["updated"] == before["updated"] or after["version"] != before["version"]:
            raise Failed(f"unexpected package state after the install: {before} then {after}")
    finally:
        device.shell("rm", "-f", staged, check=False)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--delay", type=int, default=20, help="seconds before the install (default 20)")
    parser.add_argument("--serial", help="adb serial of a lab device; without it, the owner's Fold")
    parser.add_argument("--when-present", metavar="WAIT", help="start by itself when the owner is at the Mac and the Fold "
                        "has Jevons in front, no card open and the chat scrolled up; wait up to WAIT for that (90s, 30m, 8h)")
    args = parser.parse_args()
    wait = DURATION.fullmatch(args.when_present or "")
    if args.when_present and (not wait or args.serial):
        parser.error("--when-present takes a time such as 30m or 8h, and is for the owner's Fold (no --serial)")
    reserved = None
    watching = False
    try:
        if args.serial:
            serial = args.serial
        else:
            if wait:
                fold()  # Not reachable: say so now, not hours from now.
                wait_until_watching(int(wait[1]) * {"s": 1, "m": 60, "h": 3600}[wait[2]], args.delay)
                watching, args.delay = True, 0
            hardware, serial = fold()
            # Keeps Spyder's standing order and other workers off the Fold meanwhile.
            run("spyder", "reserve", hardware, "--as", OWNER, "--ttl", str(args.delay + 300),
                "--note", "Owner's app update test")
            reserved = hardware
        replace(Device(serial), args.delay)
    except (Failed, subprocess.TimeoutExpired) as failure:
        say(f"FAILED: {failure}")
        return 1
    finally:
        if watching:
            cleared = subprocess.run([str(PROGRAM), "notify", "clear", *NOTICE], capture_output=True, text=True,
                                     env={**os.environ, "JEVONS_HOME": service_home() or ""})
            if cleared.returncode:
                say(f"the Fold's notice was not cleared: {(cleared.stderr or cleared.stdout).strip()}")
        if reserved:
            released = subprocess.run(["spyder", "release", reserved, "--as", OWNER], capture_output=True, text=True)
            if released.returncode:
                say(f"the Fold's reservation was not released and lapses by itself: {released.stderr.strip()}")
    say("OK: the update happened. Check that the app is not frozen and the chat is where you left it.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
