# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private emulator, "tell my wife when I'm 5 minutes from home" has her told once.

The drive is invented: the emulator's GPS is moved along a straight road to a "home" in open
water. A stand-in for the Signal sender in the lab service counts what it was asked; there is no
Signal in it, nothing reaches anyone, and no sound is played.

1. Before the owner has said where home is, the words start nothing.
2. "This is home", then the words from 4.2 km away: the phone watches, the sender is asked
   whether it would send (and sends nothing), and the topic shows the exact words she will get.
3. The drive, with a stop at a red light: the sender is told to send once, at about five
   minutes from home, and not again on the way in. The phone stops watching.
4. She has not been chosen at the Mac: the topic says so when the words are said, not at the
   moment she should have been told. "Do not tell my wife" calls it off, and nothing is sent.
5. A question about it is a message, and starts nothing.

    uv run --no-project scripts/lab_emulator.py -- make android-near-home-journey
"""

import json
import math
import os
import re
import secrets
import subprocess
import tempfile
import time
from pathlib import Path

import android_live_location_journey as loc
import android_location_permission_journey as perm

base = loc.base
PORT = 17496
APK = "android/app/build-lab/outputs/apk/debug/app-debug.apk"
GRANTS = ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "ACCESS_BACKGROUND_LOCATION", "POST_NOTIFICATIONS")
# adb types no apostrophe; nearhome_test.mjs holds the phrasings with one.
PHRASE = "Tell my wife when I am 5 minutes from home"
WORDS = "I am about 5 minutes from home."  # the service default (Config.NearHomeName)
# Invented, in open water. The pad keeps home to a thousandth of a degree.
HOME_LAT, HOME_LON = 10.432, 20.877
METRES = 111195
# The road: 12 m/s to 1.5 km from home and 9 m/s from there, which is what the estimate
# assumes of a town (nearing.luau). On this road its five minutes are five minutes.
TOWN_MPS, LOCAL_MPS, LOCAL_M = 12, 9, 1500
START_M = 4200
LIGHT_AT_M, LIGHT_S = 3600, 20
WATCHING = "FixWatching"


def remaining(d):
    return min(d, LOCAL_M) / LOCAL_MPS + max(0, d - LOCAL_M) / TOWN_MPS


def move(north_m):
    base.adb("emu", "geo", "fix", str(HOME_LON), f"{HOME_LAT + north_m / METRES:.6f}", "0", "12")


def say(words):
    loc.sendj.send(words)
    time.sleep(1)
    found = base.nodes()
    if loc.sendj.in_composer(found, words):
        loc.sendj.tap(base.wait_for("Send", lambda f: perm.text_node(f, "Send")))
    if "mInputShown=true" in base.shell("dumpsys", "input_method", check=False):
        base.shell("input", "keyevent", "KEYCODE_BACK")


def main():
    base.adb_serial = loc.sendj.base.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    shots = Path(os.environ.get("NEAR_HOME_SHOTS") or tempfile.mkdtemp(prefix="near-home-"))
    shots.mkdir(parents=True, exist_ok=True)
    assert "Success" in base.adb("install", "-r", "-t", APK, timeout=180)
    code = "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    # The lab service wants a loopback relay for location shares. This journey shares none.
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
                time.sleep(0.5)
            return got

        def device(sql):
            return loc.query(loc.pull_device(Path(tempfile.mkdtemp()) / "db"), sql)

        def watching():
            return WATCHING in base.shell("dumpsys", "activity", "services", base.PACKAGE, check=False)

        def ends():
            return device("SELECT reason FROM near_home_end ORDER BY pk")

        base.pair(PORT, int(ready.rsplit(":", 1)[1]), code)
        for g in GRANTS:
            base.shell("pm", "grant", base.PACKAGE, "android.permission." + g, check=False)
        time.sleep(1)
        base.launch_from_launcher()
        base.expect_chat("after granting location")
        move(0)
        base.adb("logcat", "-c")

        # 1. No home yet.
        say(PHRASE)
        time.sleep(4)
        assert device("SELECT count(*) FROM near_home_watch") in ([], [(0,)]) and not watching()
        assert control("notes") == [0, 0]
        print("PASS with no home named, the words start nothing", flush=True)

        # 2. Home, then the words from 4.2 km out.
        say("This is home")
        until("home is saved", lambda: device("SELECT 1 FROM practice_observation WHERE kind = 'place' AND name = 'home'"), 90)
        move(START_M)
        time.sleep(3)
        say(PHRASE)
        until("the phone is watching", lambda: device("SELECT 1 FROM near_home_watch") and watching())
        until("the sender was asked whether it would send", lambda: control("notes") == [1, 0])
        found = base.wait_for("the topic", lambda f: f if loc.find_text(f, "Note to your wife") is not None else None, 45)
        if loc.find_text(found, WORDS) is None:
            perm.tap(loc.find_text(found, "Note to your wife"))
        base.wait_for("the exact words she will get", lambda f: loc.find_text(f, WORDS))
        base.wait_for("the way to call it off", lambda f: loc.find_text(f, "Don’t tell her"))
        perm.shot(shots, "1-waiting.png")
        print("PASS armed: watching, the sender asked and sent nothing, the topic shows her words", flush=True)

        # 3. The drive, in real time, with a red light.
        d, waited, told_at, last = float(START_M), 0.0, None, time.monotonic()
        while d > 0:
            time.sleep(2)
            now = time.monotonic()
            step, last = now - last, now
            if d <= LIGHT_AT_M and waited < LIGHT_S:
                waited += step
            else:
                d = max(0.0, d - step * (TOWN_MPS if d > LOCAL_M else LOCAL_MPS))
            move(d)
            checks, sends = control("notes")
            assert sends <= 1, "she was told twice"
            if sends and told_at is None:
                told_at = remaining(d) + (LIGHT_S - waited if d <= LIGHT_AT_M else 0)
                print(f"told with {told_at / 60:.1f} minutes of this road left, {d:.0f} m out", flush=True)
            if told_at is None and d < 1000:
                break
        assert told_at is not None, "she was never told"
        assert 3.5 * 60 <= told_at <= 6 * 60, f"told with {told_at / 60:.1f} minutes to go"
        assert control("notes") == [1, 1]
        until("the phone stopped watching", lambda: not watching(), 20)
        assert ends() == [("near",)], ends()
        base.wait_for("she was told, on the pad", lambda f: next((n for n in (loc.find_text(f, "Your wife was told"), loc.find_text(f, "Sent")) if n is not None), None), 45)
        perm.shot(shots, "2-told.png")
        print("PASS the drive: told once, at about five minutes; the phone stopped watching", flush=True)

        # 4. She has not been chosen at the Mac. Said at once; then called off by words.
        control("refuse no_policy")
        move(START_M)
        time.sleep(3)
        say(PHRASE)
        until("the phone is watching again", lambda: watching())
        found = base.wait_for("why she will not be told", lambda f: f if loc.find_text(f, "Note to your wife") is not None else None, 45)
        if loc.find_text(found, "Choose your wife at the Mac first") is None:
            perm.tap(loc.find_text(found, "Note to your wife"))
        base.wait_for("the reason", lambda f: loc.find_text(f, "Choose your wife at the Mac first"))
        perm.shot(shots, "3-not-chosen.png")
        say("Do not tell my wife")
        until("the phone stopped watching", lambda: not watching(), 20)
        assert ends() == [("near",), ("cancelled",)], ends()
        assert control("notes") == [1, 1], "a refused or cancelled note was sent"
        print("PASS not chosen: said when armed; called off by words; nothing sent", flush=True)

        # 5. A question is a message.
        control("refuse")
        say("Should I tell my wife when I am 5 minutes from home?")
        time.sleep(4)
        assert not watching() and len(device("SELECT 1 FROM near_home_watch")) == 2
        assert control("notes") == [1, 1]
        print("PASS a question started nothing", flush=True)

        logs = base.adb("logcat", "-d", check=False)
        assert not re.search(r"\b10\.4[3-7]\d{2,}|\b20\.87[67]\d*", logs), "a position reached logcat"
        rows = json.dumps(device("SELECT * FROM near_home_watch") + device("SELECT * FROM near_home_end"))
        assert not re.search(r"10\.4|20\.8", rows), "a position was written"
        assert math.isfinite(told_at)
        print("PASS near home; shots in", shots, flush=True)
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
