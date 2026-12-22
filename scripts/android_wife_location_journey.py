# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private emulator, the owner's words share their live location with their wife.

A stand-in for the Signal sender in the lab service notes who each link was for and reads the
synthetic fix back through the link, as she would. The relay is a loopback process. Nothing
reaches Signal or anyone else, and no sound is played.

1. The phrase typed and sent: a share starts with no card to answer, the sender is asked for
   "wife", the topic says who and how long, and Stop there takes the link off the relay.
2. The sender refuses because she has not been chosen: the phone stops, the relay forgets the
   link, and the topic says why.
3. The Mac asks for her: the service refuses, and nothing starts. Only the owner's words at
   the phone start a share with her.
4. A question about it starts nothing.

    uv run --no-project scripts/lab_emulator.py -- make android-wife-location-journey
"""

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
PORT = 17485
APK = "android/app/build-lab/outputs/apk/debug/app-debug.apk"
GRANTS = ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "ACCESS_BACKGROUND_LOCATION", "POST_NOTIFICATIONS")
PHRASE = "Share my live location with my wife for the next half an hour"


def say(words):
    loc.sendj.send(words)
    time.sleep(1)
    found = base.nodes()
    if loc.sendj.in_composer(found, words):
        loc.sendj.tap(base.wait_for("Send", lambda f: perm.text_node(f, "Send")))
    sent = time.monotonic()
    # The keyboard covers the foot of a topic card, where Stop is.
    if "mInputShown=true" in base.shell("dumpsys", "input_method", check=False):
        base.shell("input", "keyevent", "KEYCODE_BACK")
    return sent


def main():
    base.adb_serial = loc.sendj.base.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    shots = Path(os.environ.get("WIFE_SHOTS") or tempfile.mkdtemp(prefix="wife-location-"))
    shots.mkdir(parents=True, exist_ok=True)
    assert "Success" in base.adb("install", "-r", "-t", APK, timeout=180)
    code = "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    relay = subprocess.Popen(["node", "relay/serve.mjs", "--port", "0"], cwd=str(loc.ROOT),
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    lab = None
    try:
        relay.stdin.write(key + "\n")
        relay.stdin.close()
        origin = relay.stdout.readline().split()[1]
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

        def until(what, test, timeout=45):
            deadline = time.monotonic() + timeout
            while not (got := test()):
                assert time.monotonic() < deadline, "timed out: " + what
                time.sleep(0.3)
            return got

        def latest():
            rows = loc.query(loc.pull_device(Path(tempfile.mkdtemp()) / "db"),
                             "SELECT share_id, recipient, until - started_at, link FROM location_share ORDER BY pk DESC")
            return rows[0] if rows else ("", "", 0, "")

        relay_port = origin.rsplit(":", 1)[1]
        base.adb("reverse", "tcp:" + relay_port, "tcp:" + relay_port)
        base.pair(PORT, int(ready.rsplit(":", 1)[1]), code)
        for g in GRANTS:
            base.shell("pm", "grant", base.PACKAGE, "android.permission." + g, check=False)
        time.sleep(1)
        base.launch_from_launcher()
        base.expect_chat("after granting location")
        loc.write_lab_fix(-33.8568, 151.2153)
        base.adb("logcat", "-c")

        # 1. The words alone.
        said = say(PHRASE)
        until("the sender was asked", lambda: control("recipient") == "wife")
        print(f"PASS the link was sent for her {time.monotonic() - said:.1f} s after Send", flush=True)
        found = base.wait_for("the live topic", lambda f: f if loc.find_text(f, "Live location,") is not None else None, 45)
        assert loc.find_text(found, "Share your location with") is None, "it asked"
        share_id, who, length, link = latest()
        assert who == "your wife" and link == "" and abs(length - 30 * 60000) < 5000, (who, length)
        assert loc.relay_status(origin, share_id) == 200
        seq, _ = until("her link opens the position", lambda: (p := control("position"))[0] > 0 and p)
        perm.tap(loc.find_text(found, "Live location,"))
        found = base.wait_for("who can see it", lambda f: f if loc.find_text(f, "Sharing with your wife") is not None else None)
        assert loc.find_text(found, "Ends ") is not None
        perm.shot(shots, "1-sharing.png")
        perm.tap(base.wait_for("Stop", lambda f: perm.text_node(f, "Stop sharing")))
        pressed = time.monotonic()
        until("Stop took the link off the relay", lambda: loc.relay_status(origin, share_id) == 404, 20)
        print(f"PASS Stop: her link answered 404 {time.monotonic() - pressed:.1f} s later, position {seq}", flush=True)
        base.wait_for("the end topic", lambda f: loc.find_text(f, "Share ended"), 45)

        # 2. She has not been chosen at the Mac.
        control("refuse no_policy")
        say(PHRASE)
        until("the refusal", lambda: control("recipient") == "wife")
        found = base.wait_for("why, on the pad", lambda f: f if loc.find_text(f, "Not shared") is not None else None, 45)
        refused_id = latest()[0]
        assert refused_id != share_id
        until("no link is left on the relay", lambda: loc.relay_status(origin, refused_id) == 404, 20)
        until("the phone stopped", lambda: "LocationService" not in base.shell("dumpsys", "activity", "services", base.PACKAGE, check=False), 20)
        if loc.find_text(base.nodes(), "Choose your wife at the Mac first") is None:
            perm.tap(loc.find_text(found, "Not shared"))
        base.wait_for("the reason", lambda f: loc.find_text(f, "Choose your wife at the Mac first"))
        perm.shot(shots, "2-not-chosen.png")
        print("PASS refused: the reason shows, the phone stopped, the link is gone", flush=True)

        # 3. The Mac asks for her: refused at the service, and nothing starts.
        control("refuse")
        refused = control("share wife")
        assert "your phone" in refused.get("error", ""), refused
        time.sleep(4)
        assert control("recipient") == "" and latest()[0] == refused_id, "a Mac request reached her"
        print("PASS a request from the Mac for her is refused and starts nothing", flush=True)

        # 4. A question is a message.
        until("the phone is idle", lambda: "LocationService" not in base.shell("dumpsys", "activity", "services", base.PACKAGE, check=False), 20)
        say("Can you share my live location with my wife?")
        time.sleep(4)
        assert control("recipient") == "" and latest()[0] == refused_id
        print("PASS a question started nothing", flush=True)

        logs = base.adb("logcat", "-d", check=False)
        assert "/s#" not in logs and "-33.8568" not in logs, "a link or a position reached logcat"
        print("PASS wife location; shots in", shots, flush=True)
    except (Exception, SystemExit):
        perm.shot(shots, "failure.png")
        raise
    finally:
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        for proc in (lab, relay):
            if proc is not None and proc.poll() is None:
                proc.terminate()
                proc.wait()


if __name__ == "__main__":
    main()
