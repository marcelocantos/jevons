# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On private silent labs, both pads see the phone share, and either can stop it.

With SHARE_IPAD_APP the second pairing reads the phone's sealed synthetic
position from the loopback relay. Lab package IDs have no Google keys.
"""

import argparse
import json
import os
import secrets
import subprocess
import tempfile
import time
from pathlib import Path

import android_live_location_journey as loc
import android_location_permission_journey as perm

base = loc.base
PORT = 17483
APK = "android/app/build-lab/outputs/apk/debug/app-debug.apk"

GRANTS = ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "ACCESS_BACKGROUND_LOCATION", "POST_NOTIFICATIONS")
# The least a touch target may be, in dp, and the least from a Stop to the next button.
TOUCH, APART = 48, 24


def box(node):
    left, top, right, bottom = (int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(","))
    return left, top, right, bottom


def heading(found):
    return next((n for n in found if n.get("text") == "Jevons"), None)


def icon(found, word):
    """The heading, once it can be tapped, with `word` in what it says."""
    return next((n for n in found if (n.get("content-desc") or "").startswith("Jevons. ") and word in n.get("content-desc")), None)


def buttons(found, title):
    return [n for n in found if n.get("text") == title and n.get("clickable") == "true"]


def posture(state):
    """Folds or opens the emulator, and waits for the chat to be drawn at the new width."""
    states = base.shell("cmd", "device_state", "print-states")
    number = next(line.split("identifier=")[1].split(",")[0] for line in states.splitlines()
                  if "identifier=" in line and f"name='{state}'" in line)
    base.shell("cmd", "device_state", "state", number)
    time.sleep(3)
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    base.launch_from_launcher()
    base.expect_chat("after " + state)
    time.sleep(1)


def main():
    base.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    shots = Path(os.environ.get("ACTIVE_SHOTS") or tempfile.mkdtemp(prefix="active-"))
    shots.mkdir(parents=True, exist_ok=True)
    assert "Success" in base.adb("install", "-r", "-t", APK, timeout=180)
    code = "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    relay = subprocess.Popen(["node", "relay/serve.mjs", "--port", "0"], cwd=str(loc.ROOT),
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    app = os.environ.get("SHARE_IPAD_APP")
    ipad = lab = None
    try:
        relay.stdin.write(key + "\n")
        relay.stdin.close()
        origin = relay.stdout.readline().split()[1]
        relay_port = origin.rsplit(":", 1)[1]
        lab = subprocess.Popen([str(loc.ROOT / "bin/hub-lab"), "-test.run=^TestHubLab$"], cwd=str(loc.ROOT),
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                               env=dict(os.environ, JEVONS_HUB_LAB_CODE=code, JEVONS_LAB_SECOND_PAD="1" if app else "0",
                                        JEVONS_LAB_LOCATION_KEY=key, JEVONS_LAB_LOCATION_RELAY=origin))
        ready = lab.stdout.readline()
        assert ready.startswith("READY http://127.0.0.1:"), ready

        def control(op):
            lab.stdin.write(op + "\n")
            lab.stdin.flush()
            return json.loads(lab.stdout.readline())

        if app:
            from ios_composer_journey import Journey, Proxy
            args = argparse.Namespace(app=app, device="iPad Pro (12.9-inch) (6th generation)",
                                      shots=shots, mobilecli=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
            ipad = Journey(args, shots)
            ipad.boot()
            ipad.proxy = Proxy(int(control("viewer").rsplit(":", 1)[1]))
            os.environ["SIMCTL_CHILD_LAB_RELAY_PORT"] = relay_port
            def launch():
                try:
                    ipad.launch(code)
                    return True
                except SystemExit as err:
                    if "No such process" not in str(err):
                        raise
                    # SpringBoard can still be restarting after agent install.
                    ipad.cli("io", "button", "HOME", check=False)
                    return False

            ipad.until("the lab app launches", launch, timeout=55)
            ipad.ready()

            def find(words):
                return ipad.until(words, lambda: next((e for e in ipad.elements()
                    if any(words in v for v in ipad.words(e))), None), timeout=35)

        base.adb("reverse", "tcp:" + relay_port, "tcp:" + relay_port)
        base.pair(PORT, int(ready.rsplit(":", 1)[1]), code)
        for g in GRANTS:
            base.shell("pm", "grant", base.PACKAGE, "android.permission." + g, check=False)
        time.sleep(1)
        base.launch_from_launcher()
        base.expect_chat("after granting location")
        loc.write_lab_fix(-33.8568, 151.2153)
        density = int(base.shell("wm", "density").split(":")[-1]) / 160

        posture("CLOSED")
        before = base.wait_for("the heading", lambda f: heading(f))
        assert control("share")["state"] in ("requested", "sharing", "sent")
        deadline = time.monotonic() + 45
        while control("status")["state"] != "sent":
            assert time.monotonic() < deadline, "the loopback viewer has no fix"
            time.sleep(0.5)

        initial = base.wait_for("the live topic", lambda f: f if loc.find_text(f, "Live location,") is not None else None, 45)
        assert box(heading(initial)) == box(before), "the Jevons heading moved when the share started"
        assert not buttons(initial, "Stop sharing"), "Stop is exposed before opening the card"

        def card():
            if not buttons(base.nodes(), "Stop sharing"):
                perm.tap(base.wait_for("countdown", lambda f: loc.find_text(f, "Live location,"), 45))
            found = base.wait_for("latest shared fix", lambda f: f if loc.find_text(f, "±12 m") is not None else None)
            assert icon(found, "Sharing your location") is None
            assert loc.find_text(found, "Ends ") is not None and loc.find_text(found, "Signal Note to Self") is not None
            stop = buttons(found, "Stop sharing")[0]
            left, top, right, bottom = box(stop)
            assert bottom - top >= TOUCH * density - 1
            assert loc.find_text(found, "Map unavailable") is not None
            for sibling in buttons(found, "Snooze"):
                assert top - box(sibling)[3] >= APART * density, "Stop is too close to Snooze"
            return stop

        for state in ("cover", "unfolded"):
            if state == "unfolded":
                posture("OPENED")
            for mode in ("light", "dark"):
                base.shell("cmd", "uimode", "night", "yes" if mode == "dark" else "no")
                time.sleep(1)
                card()
                perm.shot(shots, f"{state}-{mode}.png")
                print("PASS", state, mode, "recipient, time, relay fix, Stop", flush=True)
        if ipad:
            if not ipad.seen("Stop sharing"):
                ipad.tap(find("Live location,"))
            for mode in ("light", "dark"):
                ipad.simctl("ui", ipad.udid, "appearance", mode)
                find("±12 m")
                find("Map unavailable")
                find("Ends ")
                find("Signal Note to Self")
                find("Stop sharing")
                ipad.shot("ipad-" + mode)
                print("PASS iPad", mode, "read the phone's sealed relay fix", flush=True)
            ipad.tap(find("Stop sharing"))
        else:
            perm.tap(card())
        deadline = time.monotonic() + 30
        while control("status")["state"] != "ended":
            assert time.monotonic() < deadline, "Stop did not end the share"
            time.sleep(0.5)
        base.wait_for("the end topic", lambda f: loc.find_text(f, "Share ended"), 45)
        assert not buttons(base.nodes(), "Stop sharing")
        # The same result is readable on either pad, and no longer carries
        # a marker or a Stop command for the now-ended share.
        if ipad:
            ipad.tap(find("Share ended"))
            find("Sharing was stopped early.")
            assert not ipad.seen("Stop sharing") and not ipad.seen("Map unavailable")
            ipad.shot("ipad-ended")
        print("PASS Stop ended the share and raised the result", flush=True)
    except (Exception, SystemExit):
        perm.shot(shots, "android-failure.png")
        if ipad and ipad.udid:
            ipad.shot("failure")
        raise
    finally:
        if ipad:
            ipad.close()
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        for proc in (lab, relay):
            if proc is not None and proc.poll() is None:
                proc.terminate()
                proc.wait()


if __name__ == "__main__":
    main()
