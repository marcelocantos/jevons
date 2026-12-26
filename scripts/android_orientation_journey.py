# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a phone-size screen stays in portrait; a large one follows the device.

On a folding emulator, folded and unfolded, turns the device and requires the chat to be drawn
portrait on the outer screen however it is held, and to turn with the device on the inner one.
Then folds and unfolds with the device held sideways, and opens the app cold that way, so the
choice is remade without anything being turned.

Needs a folding emulator (never a device), the lab APK built with a LAB_ORIGIN of
http://127.0.0.1:PORT, and the lab backend binary. `make android-orientation-lab` runs it on a
private emulator. Screenshots go to --shots.
"""

import argparse
import re
import shutil
import tempfile
import time
from pathlib import Path

import android_resume_journey as base

# How the device is held, as gravity on its accelerometer (x:y:z). Auto-rotate is on, so the
# platform turns the screen as it does in a hand. A rotation lock would not stand in for that:
# folding with a portrait app in front writes upright into the lock, whatever it held.
HELD = {"upright": "0:9.81:0", "turned-left": "9.81:0:0", "turned-right": "-9.81:0:0"}
SETTLE = 3


def hold(how):
    base.shell("settings", "put", "system", "accelerometer_rotation", "1")
    base.adb("emu", "sensor", "set", "acceleration", HELD[how])
    time.sleep(SETTLE)


def posture(state):
    states = base.shell("cmd", "device_state", "print-states")
    number = next((line.split("identifier=")[1].split(",")[0] for line in states.splitlines()
                   if "identifier=" in line and f"name='{state}'" in line), None)
    if number is None:
        raise SystemExit(f"this emulator has no {state} posture; a folding profile is needed:\n{states}")
    base.shell("cmd", "device_state", "state", number)
    time.sleep(SETTLE)
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    base.launch_from_launcher()


def window_size():
    """The app window's size, once its chat is drawn."""
    def drawn(found):
        if base.chat_marker(found) is None or found[0].get("package") != base.PACKAGE:
            return None
        left, top, right, bottom = map(int, re.findall(r"\d+", found[0].get("bounds")))
        return right - left, bottom - top
    return base.wait_for("the chat", drawn)


def screenshot(path):
    """The screen in use: a folding emulator has two, and the dark one is the smaller PNG."""
    ids = re.findall(r"^Display (\d+)", base.adb("shell", "dumpsys", "SurfaceFlinger", "--display-id"), re.M)
    pictures = []
    for display in ids:
        remote = "/sdcard/jevons-orientation.png"
        base.shell("screencap", "-d", display, "-p", remote, check=False)
        base.adb("pull", remote, str(path), check=False)
        if path.exists():
            pictures.append(path.read_bytes())
            path.unlink()
        base.shell("rm", "-f", remote)
    path.write_bytes(max(pictures, key=len))


def screen_size():
    """The screen in use, as it is built: width and height with the device upright."""
    return tuple(map(int, re.findall(r"(\d+)x(\d+)", base.shell("wm", "size"))[-1]))


def expect(shots, failures, name, turned):
    """The chat is drawn turned (the screen's height across) or upright (its width across).

    Judged by width against the screen's own two sides, not by which of the window's is the
    longer: the inner screen is nearly square, and upright its window between the system bars is
    wider than it is tall.
    """
    try:
        width, height = window_size()
        time.sleep(1)
        screenshot(shots / f"{name}.png")
        screen = screen_size()
        assert width == screen[turned], (
            f"window is {width}x{height} on a {screen[0]}x{screen[1]} screen, wanted "
            f"{screen[turned]} across")
        print(f"PASS {name}: {width}x{height}", flush=True)
    except AssertionError as failed:
        print(f"FAIL {name}: {failed}", flush=True)
        failures.append(name)


def expect_rig_turns_outer_screen(failures):
    """The control: another app does turn there, so the chat staying upright is the chat's doing."""
    base.shell("am", "start", "-W", "-a", "android.settings.SETTINGS")
    try:
        def turned(found):
            if not found or found[0].get("package") == base.PACKAGE:
                return None
            left, _, right, _ = map(int, re.findall(r"\d+", found[0].get("bounds")))
            return True if right - left > screen_size()[0] else None
        base.wait_for("Settings drawn sideways on the outer screen", turned)
        print("PASS folded-control-another-app-turns", flush=True)
    except AssertionError as failed:
        print(f"FAIL folded-control-another-app-turns: {failed}", flush=True)
        failures.append("folded-control-another-app-turns")
    base.shell("am", "force-stop", "com.android.settings")
    base.launch_from_launcher()


def journey(shots, failures):
    # Folded: the outer screen, phone size. Portrait however it is held.
    posture("CLOSED")
    hold("turned-left")
    expect_rig_turns_outer_screen(failures)
    for how in HELD:
        hold(how)
        expect(shots, failures, f"folded-{how}", False)
    # Unfolded: the inner screen follows the device.
    hold("upright")
    posture("OPENED")
    for step, how in enumerate(("upright", "turned-left", "turned-right", "upright"), 1):
        hold(how)
        expect(shots, failures, f"unfolded-{step}-{how}", how != "upright")
    # The choice is remade by folding and unfolding alone, the device held sideways throughout.
    hold("turned-left")
    expect(shots, failures, "sideways-before-folding", True)
    posture("CLOSED")
    expect(shots, failures, "sideways-then-folded", False)
    posture("OPENED")
    expect(shots, failures, "sideways-then-unfolded", True)
    # Opened cold with the outer screen held sideways.
    posture("CLOSED")
    base.shell("am", "force-stop", base.PACKAGE)
    base.launch_from_launcher()
    expect(shots, failures, "folded-cold-start-sideways", False)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="a folding emulator")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", required=True, help="directory for the screenshots")
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb_serial = args.serial
    shots = Path(args.shots)
    shots.mkdir(parents=True, exist_ok=True)
    scratch = tempfile.mkdtemp(prefix="jevons-orientation-journey-")
    failures = []
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, scratch)
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        journey(shots, failures)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    if failures:
        raise SystemExit("Orientation journey failed: " + ", ".join(failures))
    print("Orientation journey passed")


if __name__ == "__main__":
    main()
