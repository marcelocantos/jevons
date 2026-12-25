# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: in car mode the phone's media session says what Jevons is doing, for a car's screen.

A car shows the phone's media session (title, artist, album, art) over Bluetooth and sends its
wheel's buttons back to it (nowplaying.luau, car.luau). No car can be connected to a lab phone, so
this drives what a car would read and press: car mode started by hand (the bar's car button), the
session read back with `dumpsys media_session`, the art seen where Android itself shows it (the
media player in the shade, screenshotted), and media keys sent as a car's wheel sends them.

On a lab device held with spyder (never the owner's Fold), with the lab build. The device is muted
first and its volumes are put back after; nothing here is heard.

    spyder reserve S21 --as jevons-car --ttl 3600 --note "Car display journey"
    make -C android lab LAB_ORIGIN=http://127.0.0.1:17491 && make build
    uv run --no-project python -B scripts/android_car_display_journey.py --device S21 --as jevons-car \\
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17491 --shots <dir>
"""

import argparse
import importlib.util
import json
import os
import re
import subprocess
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

# Owner devices this journey refuses outright, whatever is reserved: the Fold, by serial.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
# The streams muted for the run (voice call, system, ring, music, alarm, notification, accessibility).
STREAMS = (0, 1, 2, 3, 4, 5, 10)
# A car's own play as it connects, or as our session is taken, is ignored for this long (car.luau).
KEY_SETTLE = 10
WAIT = 30.0


def session():
    """Our media session as dumpsys media_session prints it: {active, state, description, size}, or None."""
    out = base.shell("dumpsys", "media_session", check=False)
    lines = out.splitlines()
    for i, line in enumerate(lines):
        if base.PACKAGE + "/jevons" in line:
            block = []
            for follow in lines[i + 1:]:
                if follow.strip() and not follow.startswith("      ") and not follow.startswith("    "):
                    break
                if re.match(r"^\s{4}\S", follow) and "/" in follow and "userId" in follow:
                    break
                block.append(follow.strip())
            text = "\n".join(block)
            found = {"active": "active=true" in text}
            m = re.search(r"state=PlaybackState \{state=(\w+)\((\w+)\)", text) or re.search(r"state=(\d+)", text)
            found["state"] = (m.group(2) if m and m.lastindex == 2 else (m.group(1) if m else ""))
            m = re.search(r"metadata: size=(\d+), description=(.*)", text)
            found["size"] = int(m.group(1)) if m else 0
            found["description"] = m.group(2) if m else ""
            return found
    return None


def labelled(ns, label):
    """The node with this text or content description, or None (an Element with no children is falsy)."""
    found = base.with_text(ns, label)
    return found if found is not None else base.with_description(ns, label)


def key_target():
    """Android's media button session: the one wheel and headset keys reach.
    It is the session of the app that last played audio, so Jevons holds it
    after it has spoken (or in hands-free, which keeps audio open), and not
    while it has played nothing since the music app did."""
    out = base.shell("dumpsys", "media_session", check=False)
    m = re.search(r"Media button session is (.*)", out)
    return m.group(1).strip() if m else ""


def wait_session(what, ok, timeout=WAIT):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        last = session()
        if ok(last):
            return last
        time.sleep(0.5)
    raise AssertionError(f"the media session {what}; it is {last}")


def pad_lines(scratch):
    """The pad's own log lines about the car's screen and its keys, oldest first."""
    device = sending.pull_bytes(sending.DEVICE_DB, scratch / "device")
    out = []
    for (line,) in sending.query(device, "SELECT line FROM pad_log ORDER BY pk"):
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        summary = str(entry.get("summary") or entry.get("message") or "")
        if entry.get("kind") == "client.nowplaying" or summary == "media key":
            out.append(summary + " " + json.dumps(entry.get("detail") or {}, ensure_ascii=False))
    return out


def screenshot(device, owner, path):
    subprocess.run(["spyder", "screenshot", device, "--as", owner, "--output", str(path)], check=True,
                   capture_output=True, text=True)
    print("screenshot:", path, flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--device", required=True, help="a spyder alias for a lab Android device")
    parser.add_argument("--as", dest="owner", required=True, help="the spyder reservation's owner")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default="", help="a directory for the shade screenshots")
    args = parser.parse_args()
    serial = json.loads(subprocess.check_output(["spyder", "resolve", args.device]))["android_serial"]
    if serial in OWNERS:
        raise SystemExit("Refusing the owner's device")
    leases = json.loads(subprocess.check_output(["spyder", "reservations"]))
    if not any(l["owner"] == args.owner and l["device"] == args.device for l in leases):
        raise SystemExit(f"{args.device} must be reserved as {args.owner}")
    base.adb_serial = serial
    sending.base.adb_serial = serial
    badging = subprocess.check_output(["aapt", "dump", "badging", args.apk], text=True)
    if "package: name='" + base.PACKAGE + "'" not in badging:
        raise SystemExit("requires a lab APK")
    shots = Path(args.shots) if args.shots else Path(tempfile.mkdtemp(prefix="jevons-car-shots-"))
    shots.mkdir(parents=True, exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix="jevons-car-journey-"))
    volumes = {}
    for stream in STREAMS:
        got = base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--get", check=False)
        m = re.search(r"volume is (\d+)", got)
        if m:
            volumes[stream] = m.group(1)
        base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set", "0", check=False)
    music = base.shell("cmd", "media_session", "volume", "--stream", "3", "--get", check=False)
    assert re.search(r"volume is 0\b", music), "the device is not muted: " + music
    lab = None
    try:
        base.adb("install", "-r", "-t", args.apk, timeout=180)
        lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
        base.pair(args.port, host_port, code)
        base.shell("pm", "grant", base.PACKAGE, "android.permission.BLUETOOTH_CONNECT", check=False)
        # The topic the conversation is on: the owner opens the lab's waiting one (Sunday).
        # (A waiting topic may have opened itself: then it is already the one on.)
        def card(ns):
            return next((n for n in ns if "Where shall we start" in ((n.get("text") or "") + (n.get("content-desc") or ""))), None)
        for _ in range(3):
            time.sleep(2)
            if card(base.nodes()) is not None:
                break
            chip = base.wait_for("the Sunday chip", lambda ns: labelled(ns, "Sunday"))
            base.shell("input", "tap", *map(str, base.center(chip)))
        base.wait_for("the Sunday card", card)
        before = session()
        print("before car mode:", before, flush=True)
        # Car mode by hand, as the owner can with no car seen.
        # (The first tap may only put the card away, if it lands on its scrim.)
        for _ in range(3):
            nodes = base.nodes()
            if labelled(nodes, "Leave car mode") is not None:
                break
            car = base.with_description(nodes, "Car mode")
            if car is not None:
                base.shell("input", "tap", *map(str, base.center(car)))
            time.sleep(2)
        held = wait_session("is not held in car mode", lambda s: s is not None and s["active"] and "Jevons · Sunday" in s["description"])
        print("car mode, idle:", held, flush=True)
        assert "1 topic waiting on you" in held["description"], held
        assert held["size"] >= 4, f"title, artist, album and art: {held}"
        base.shell("cmd", "statusbar", "expand-notifications", check=False)
        time.sleep(2)
        screenshot(args.device, args.owner, shots / "car-idle-shade.png")
        print("pad so far:", pad_lines(scratch), flush=True)
        base.shell("cmd", "statusbar", "collapse", check=False)
        # The wheel's play, after the car's own would have settled: it listens.
        time.sleep(KEY_SETTLE + 1)
        target = key_target()
        print("media button session:", target or "(none)", flush=True)
        keys_reach = base.PACKAGE in target
        base.shell("input", "keyevent", "KEYCODE_MEDIA_PLAY")
        if keys_reach:
            moved = wait_session("did not leave idle after the wheel's play",
                                 lambda s: s is not None and "Say “Hey Jevons”" not in s["description"])
            print("after the wheel's play:", moved, flush=True)
            base.shell("cmd", "statusbar", "expand-notifications", check=False)
            time.sleep(2)
            screenshot(args.device, args.owner, shots / "car-after-play-shade.png")
            base.shell("cmd", "statusbar", "collapse", check=False)
            base.shell("input", "keyevent", "KEYCODE_MEDIA_NEXT")
            time.sleep(2)
        else:
            time.sleep(3)
            still = session()
            assert still is not None and "Say “Hey Jevons”" in still["description"], still
            print("RESIDUE: Jevons has played no audio here, so Android routes media keys"
                  " elsewhere; the wheel keys are proven by the webpad tests and the Fold's logs", flush=True)
        # Leaving car mode lets the session go: the owner's music would show.
        leave = base.wait_for("Leave car mode", lambda ns: labelled(ns, "Leave car mode"))
        base.shell("input", "tap", *map(str, base.center(leave)))
        gone = wait_session("is still held after car mode ended", lambda s: s is None or not s["active"])
        print("after leaving car mode:", gone, flush=True)
        lines = pad_lines(scratch)
        for line in lines:
            print("pad:", line, flush=True)
        assert any("car tile" in l and '"topic": true' in l for l in lines), "the tile was drawn for the topic"
        if keys_reach:
            assert any("media key" in l and '"name": "play"' in l for l in lines), "the play key reached the pad"
            assert any("media key" in l and '"name": "next"' in l for l in lines), "the next key reached the pad"
        else:
            assert not any("media key" in l for l in lines), "keys Android did not route here reached the pad"
        assert any("media session let go" in l for l in lines), "the session was let go"
        print("Car display journey passed; screenshots in", shots, flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        base.shell("cmd", "statusbar", "collapse", check=False)
        for stream, level in volumes.items():
            base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set", level, check=False)


if __name__ == "__main__":
    main()
