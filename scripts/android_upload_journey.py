# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private silent emulator: the topic warns when a live share's positions are not getting out.

The owner: while a live location share runs, if the phone is offline or its uploads keep failing,
the icon beside the "Jevons" heading must say so, and say why; it must clear by itself when
uploads resume; and one retry must not raise it.

A share is started as the active journey does (the Go hub stand-in plays the Mac and a stand-in
plays Signal; nothing is sent to anyone, no sound is played). The phone reaches the relay through
an adb reverse, which this journey takes away and puts back to make uploads fail and succeed:
- a short break (one retry's worth) never raises the warning;
- a long break raises it, with the reason "the location server is not answering";
- with the phone also offline (airplane mode) the reason is "the phone is offline";
- when uploads resume, it clears by itself.

    uv run --no-project scripts/lab_emulator.py -- make android-upload-journey
"""

import json
import os
import secrets
import subprocess
import tempfile
import time
from pathlib import Path

import android_active_journey as active
import android_live_location_journey as loc
import android_location_permission_journey as perm

base = loc.base
PORT = 17511
SHORT_BREAK_S = 25
WARNING_LIMIT_S = 150
CLEAR_LIMIT_S = 90


def warning(found):
    return loc.find_text(found, "Live location, ⚠")


def calm(found):
    return loc.find_text(found, "Live location,") if warning(found) is None else None


def main():
    base.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    shots = Path(os.environ.get("UPLOAD_SHOTS") or tempfile.mkdtemp(prefix="upload-"))
    shots.mkdir(parents=True, exist_ok=True)
    assert "Success" in base.adb("install", "-r", "-t", active.APK, timeout=180)
    code = "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    relay = subprocess.Popen(["node", "relay/serve.mjs", "--port", "0"], cwd=str(loc.ROOT),
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    lab = None
    try:
        relay.stdin.write(key + "\n")
        relay.stdin.close()
        origin = relay.stdout.readline().split()[1]
        relay_port = origin.rsplit(":", 1)[1]
        lab = subprocess.Popen([str(loc.ROOT / "bin/hub-lab"), "-test.run=^TestHubLab$"], cwd=str(loc.ROOT),
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                               env=dict(os.environ, JEVONS_HUB_LAB_CODE=code,
                                        JEVONS_LAB_LOCATION_KEY=key, JEVONS_LAB_LOCATION_RELAY=origin))
        ready = lab.stdout.readline()
        assert ready.startswith("READY http://127.0.0.1:"), ready

        def control(op):
            lab.stdin.write(op + "\n")
            lab.stdin.flush()
            return json.loads(lab.stdout.readline())

        def reach(on):
            """Uploads can reach the relay (the reverse is there) or cannot (it is taken away)."""
            if on:
                base.adb("reverse", "tcp:" + relay_port, "tcp:" + relay_port)
            else:
                base.adb("reverse", "--remove", "tcp:" + relay_port, check=False)

        reach(True)
        base.pair(PORT, int(ready.rsplit(":", 1)[1]), code)
        for g in active.GRANTS:
            base.shell("pm", "grant", base.PACKAGE, "android.permission." + g, check=False)
        time.sleep(1)
        base.launch_from_launcher()
        base.expect_chat("after granting location")
        loc.write_lab_fix(-33.8568, 151.2153)

        assert control("share")["state"] in ("requested", "sharing", "sent")
        base.wait_for("the topic", lambda f: calm(f), 60)
        perm.shot(shots, "1-sharing-calm.png")
        print("PASS a running share with uploads working shows the normal countdown", flush=True)

        # One retry's worth of failing: never a warning.
        reach(False)
        deadline = time.monotonic() + SHORT_BREAK_S
        while time.monotonic() < deadline:
            assert warning(base.nodes()) is None, "a short break in uploads raised the warning"
            time.sleep(2)
        reach(True)
        time.sleep(5)
        assert warning(base.nodes()) is None, "the warning appeared after a short break"
        print(f"PASS {SHORT_BREAK_S} s without uploads raised nothing", flush=True)

        # Keep failing: the warning, and why.
        reach(False)
        base.wait_for("the warning badge", lambda f: warning(f), WARNING_LIMIT_S)
        perm.shot(shots, "2-server-not-answering-icon.png")
        perm.tap(warning(base.nodes()))
        base.wait_for("the reason", lambda f: perm.text_node(f, "the location server is not answering", True), 30)
        perm.shot(shots, "3-server-not-answering-sheet.png")
        print("PASS uploads failing for a minute: warning, with the server reason", flush=True)
        base.shell("input", "keyevent", "KEYCODE_BACK")

        # Offline as well: the reason changes to the phone.
        base.shell("cmd", "connectivity", "airplane-mode", "enable")
        perm.tap(base.wait_for("the topic", lambda f: warning(f), 30))
        base.wait_for("the offline reason", lambda f: perm.text_node(f, "the phone is offline", True), 60)
        perm.shot(shots, "4-offline-sheet.png")
        print("PASS the phone offline: the warning says so", flush=True)
        base.shell("input", "keyevent", "KEYCODE_BACK")

        # Uploads resume: it clears by itself.
        base.shell("cmd", "connectivity", "airplane-mode", "disable")
        reach(True)
        base.wait_for("the warning clears", lambda f: calm(f), CLEAR_LIMIT_S)
        perm.shot(shots, "5-cleared.png")
        print("PASS when uploads resume the warning clears by itself", flush=True)
        perm.tap(base.wait_for("the topic", lambda f: calm(f)))
        perm.tap(base.wait_for("Stop", lambda f: (active.buttons(f, "Stop sharing") or [None])[0]))
        base.wait_for("rest again", lambda f: loc.find_text(f, "Share ended"))
    finally:
        base.shell("cmd", "connectivity", "airplane-mode", "disable", check=False)
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        for proc in (lab, relay):
            if proc is not None and proc.poll() is None:
                proc.terminate()
                proc.wait()


if __name__ == "__main__":
    main()
