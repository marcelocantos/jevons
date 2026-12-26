# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private emulator, an agent's live-location request asks the owner for location access.

No permission is granted from outside: the lab APK starts with none, as the Fold did. The Go
hub stand-in (bin/hub-lab) plays the Mac and an agent asking for a share to Signal Note to Self;
the relay is a loopback process and nothing is sent to Signal or anyone else. Positions come from
a file. No sound is played.

1. App in front: Android's own prompt appears (the one the owner never saw). "While using the
   app" is tapped and the share proceeds to "sent". The card then names the one step left, "Allow
   all the time", opens the app's Location page in Settings, and choosing it grants background
   location.
2. Access revoked, app behind: no prompt can appear, so a notice is posted; opening Jevons from it
   brings the prompt; "Don't allow" fails the request at once with what to tap, and the card
   offers Settings.

No location value may reach logcat.

    uv run --no-project scripts/lab_emulator.py -- make android-location-permission-journey
"""

import json
import os
import secrets
import subprocess
import tempfile
import time
from pathlib import Path

import android_live_location_journey as loc

base = loc.base
ROOT = loc.ROOT
pkg = base.PACKAGE
port = 17481
apk = "android/app/build-lab/outputs/apk/debug/app-debug.apk"
FINE = "android.permission.ACCESS_FINE_LOCATION"
ALWAYS = "android.permission.ACCESS_BACKGROUND_LOCATION"
LAT, LON = "-33.8568", "151.2153"


def granted(permission):
    dump = base.shell("dumpsys", "package", pkg)
    return any(permission + ": granted=true" in line for line in dump.splitlines())


def text_node(found, wanted, contains=False):
    for n in found:
        for value in (n.get("text"), n.get("content-desc")):
            if value and (wanted in value if contains else wanted == value):
                return n
    return None


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def wait_text(description, wanted, contains=False, timeout=30):
    return base.wait_for(description, lambda f: text_node(f, wanted, contains), timeout)


def shot(shots, name):
    out = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=30)
    # A foldable has two displays, and screencap then prints a warning ahead of the image.
    start = out.stdout.find(b"\x89PNG")
    assert start >= 0, "no screenshot came back"
    (shots / name).write_bytes(out.stdout[start:])
    print("screenshot", shots / name, flush=True)


def notices(number):
    return base.shell("cmd", "notification", "list").count(f"|{pkg}|{number}|")


def main():
    serial = os.environ.get("ANDROID_SERIAL", "")
    if not serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    base.adb_serial = serial
    shots = Path(os.environ.get("LOCATION_SHOTS") or tempfile.mkdtemp(prefix="location-permission-"))
    shots.mkdir(parents=True, exist_ok=True)
    result = base.adb("install", "-r", "-t", apk, timeout=180)
    assert "Success" in result, result
    code = "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    relay = subprocess.Popen(["node", "relay/serve.mjs", "--port", "0"], cwd=str(ROOT),
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    lab = None
    try:
        relay.stdin.write(key + "\n")
        relay.stdin.close()
        origin = relay.stdout.readline().split()[1]
        relay_port = origin.rsplit(":", 1)[1]
        lab = subprocess.Popen([str(ROOT / "bin/hub-lab"), "-test.run=^TestHubLab$"], cwd=str(ROOT),
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                               env=dict(os.environ, JEVONS_HUB_LAB_CODE=code,
                                        JEVONS_LAB_LOCATION_KEY=key, JEVONS_LAB_LOCATION_RELAY=origin))
        ready = lab.stdout.readline()
        assert ready.startswith("READY http://127.0.0.1:"), ready
        host_port = int(ready.rsplit(":", 1)[1])

        def control(op):
            lab.stdin.write(op + "\n")
            lab.stdin.flush()
            return json.loads(lab.stdout.readline())

        base.adb("reverse", "tcp:" + relay_port, "tcp:" + relay_port)
        base.pair(port, host_port, code)
        # No location grant of any kind: that is the point. (pair() clears the app's data, which
        # also resets every permission the install had.)
        for p in (FINE, ALWAYS):
            assert not granted(p), f"{p} already granted before the request"
        loc.write_lab_fix(float(LAT), float(LON))
        base.shell("pm", "grant", pkg, "android.permission.POST_NOTIFICATIONS", check=False)
        base.adb("logcat", "-c")

        # 1. App in front.
        requested = control("share")
        print("requested:", requested["state"], flush=True)
        prompt = wait_text("Android's location prompt", "While using the app", timeout=45)
        shot(shots, "1-android-location-prompt.png")
        assert control("status")["state"] in ("requested", "sharing"), "the request was claimed behind the prompt"
        tap(prompt)
        deadline = time.monotonic() + 45
        status = control("status")
        while status["state"] not in ("sent", "failed") and time.monotonic() < deadline:
            time.sleep(0.5)
            status = control("status")
        print("after allowing:", status["state"], status.get("problem", ""), flush=True)
        assert status["state"] == "sent", status
        assert granted(FINE) or granted("android.permission.ACCESS_COARSE_LOCATION")

        step = wait_text("the step left", "Allow all the time", contains=True, timeout=30)
        shot(shots, "2-allow-all-the-time-card.png")
        tap(wait_text("the settings button", "Open location settings"))
        option = wait_text("Settings' Allow all the time", "Allow all the time", timeout=30)
        shot(shots, "3-settings-location-page.png")
        tap(option)
        deadline = time.monotonic() + 20
        while not granted(ALWAYS) and time.monotonic() < deadline:
            time.sleep(0.5)
        assert granted(ALWAYS), "Allow all the time did not grant background location"
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("back in Jevons without the step card",
                      lambda f: (base.chat_marker(f) is not None and text_node(f, "Open location settings") is None) or None, 30)
        assert control("stop")["state"] == "ended"

        # 2. Access revoked, app behind.
        for p in (FINE, "android.permission.ACCESS_COARSE_LOCATION", ALWAYS):
            base.shell("pm", "revoke", pkg, p, check=False)
        time.sleep(2)
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after revoking location")
        base.shell("input", "keyevent", "KEYCODE_HOME")
        time.sleep(2)
        control("share")
        deadline = time.monotonic() + 30
        while not notices(7406) and time.monotonic() < deadline:
            time.sleep(0.5)
        assert notices(7406) == 1, "no notice sent the owner into Jevons"
        assert notices(7405) == 0, "the Allow-all-the-time notice was posted for a phone with no access at all"
        assert control("status")["state"] == "requested", "the request must wait, unclaimed, for the owner"
        base.shell("am", "start", "-n", base.ACTIVITY)  # the notice's tap opens Jevons
        deny = wait_text("the prompt when Jevons opens", "t allow", contains=True, timeout=45)
        tap(deny)
        deadline = time.monotonic() + 30
        status = control("status")
        while status["state"] != "failed" and time.monotonic() < deadline:
            time.sleep(0.5)
            status = control("status")
        print("after refusing:", status["state"], status.get("problem", ""), flush=True)
        assert status["state"] == "failed" and "Allow location access" in status["problem"], status
        wait_text("the settings card", "Permissions, then Location", contains=True, timeout=30)
        shot(shots, "4-refused-card.png")

        logs = base.adb("logcat", "-d", check=False)
        assert LAT not in logs and LON not in logs, "a location value reached logcat"
        print("PASS location permission: prompt, share, Allow all the time, notice and refusal", flush=True)
    finally:
        base.shell("am", "force-stop", pkg, check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        if relay.poll() is None:
            relay.terminate()
            relay.wait()


if __name__ == "__main__":
    main()
