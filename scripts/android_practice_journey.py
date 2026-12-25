# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Exercise private practice on one silent disposable emulator. No mock receiver.

Stale: it finds the review under a "Practice" topic, which the pad no longer
raises. It cannot pass until the review has another surface.
"""

import json
import os
from pathlib import Path
import tempfile
import time

import android_send_journey as send
import usage_trend_journey as ui

j = send.base
PORT = 17514
# The emulator's fused provider discards (0, 0). Park well inside the
# invented 300 m circle without using that sentinel.
PARKED = -50


def move(east):
    # Invented east-west drive across the equator, in open water.
    j.adb("emu", "geo", "fix", str(east / 111195), "0", "0", "12")


def visible(text):
    return j.wait_for(text, lambda nodes: send.find_text(nodes, text))


def main():
    serial = os.environ.get("ANDROID_SERIAL", "")
    if not serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Use scripts/lab_emulator.py")
    j.adb_serial = ui.j.adb_serial = serial
    shots = Path(os.environ["PRACTICE_SHOTS"])
    shots.mkdir(parents=True, exist_ok=True)
    j.adb("install", "-r", str(j.ROOT / "android/app/build-lab/outputs/apk/debug/app-debug.apk"), timeout=180)
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as work:
        root = Path(work)
        lab, port, code = start(root)
        try:
            j.pair(PORT, port, code)
            for perm in ("ACCESS_COARSE_LOCATION", "ACCESS_FINE_LOCATION", "ACCESS_BACKGROUND_LOCATION", "ACTIVITY_RECOGNITION"):
                j.shell("pm", "grant", j.PACKAGE, "android.permission." + perm)
            move(-3500)
            for definition in (
                dict(op="place", name="Island", place=dict(north=0, east=0, radius=300)),
                dict(op="rule", name="Arrival", rule=dict(when=["inside", "Island"], action="signal")),
            ):
                lab.stdin.write("practice " + json.dumps(definition) + "\n")
                lab.stdin.flush()

            def observations():
                db = send.pull_bytes(send.DEVICE_DB, root / "device")
                return {k: json.loads(v) for k, v in send.query(db, "SELECT kind,value FROM practice_observation")}

            send.tap(visible("Practice"))
            ui.screenshot(shots / "start.png")
            visible("Watching")
            print("Registered", flush=True)
            ui.screenshot(shots / "watching.png")
            j.shell("input", "keyevent", "KEYCODE_HOME")
            j.shell("input", "keyevent", "KEYCODE_SLEEP")
            deadline = time.monotonic() + 15
            while "mWakefulness=Asleep" not in j.shell("dumpsys", "power"):
                assert time.monotonic() < deadline, "display did not sleep"
                time.sleep(0.5)
            began = time.monotonic()
            first = edge = None
            while time.monotonic() - began < 300:
                elapsed = time.monotonic() - began
                east = min(PARKED, -3500 + 25 * max(0, elapsed - 45))
                move(east)
                state = observations()
                if first is None and state.get("day", {}).get("wakes"):
                    first = elapsed
                if edge is None and state.get("day", {}).get("edges"):
                    edge = elapsed
                print(round(elapsed), state.get("day"), state.get("coverage"), state.get("decision", {}).get("reason"), flush=True)
                if state.get("decision", {}).get("fired"):
                    break
                time.sleep(5)
            print("First wake after lock (s)", first, "first region event relative to outer crossing (s)",
                  None if edge is None else edge - 93, "decision after inner edge (s)",
                  elapsed - 173 if state.get("decision", {}).get("fired") else None, flush=True)
            j.shell("input", "keyevent", "KEYCODE_WAKEUP")
            j.shell("wm", "dismiss-keyguard")
            j.launch_from_launcher()
            j.wait_for("practice after the drive", lambda found: send.find_text(found, "Practice"))
            if send.find_text(j.nodes(), "Watching") is None:
                send.tap(visible("Practice"))
            if not state.get("decision", {}).get("fired"):
                # Separate positive control. This must never count as an OS wake.
                print("No locked decision. Exercising foreground rearm separately.", flush=True)
                send.tap(visible("Pause"))
                send.tap(visible("Resume"))
                for _ in range(12):
                    move(PARKED)
                    if observations().get("decision", {}).get("fired"):
                        break
                    time.sleep(5)
            visible("Would have messaged")
            ui.screenshot(shots / "result.png")
            # Revocation kills the process. The app must recover the previous
            # result and show the gap without pretending monitoring survived.
            j.shell("pm", "revoke", j.PACKAGE, "android.permission.ACCESS_BACKGROUND_LOCATION")
            j.launch_from_launcher()
            visible("Practice")
            if send.find_text(j.nodes(), "Allow location all the time") is None:
                send.tap(visible("Practice"))
            visible("Allow location all the time")
            visible("Not watching")
            visible("Would have messaged")
            ui.screenshot(shots / "denied.png")
            j.shell("pm", "grant", j.PACKAGE, "android.permission.ACCESS_BACKGROUND_LOCATION")
            send.tap(visible("Retry"))
            visible("Watching")
            send.tap(visible("That was wrong"))
            visible("Paused")
            ui.screenshot(shots / "paused.png")
            send.tap(visible("Forget trips"))
            visible("Paused")
            assert "decision" not in observations()
            print("Denial, recovery, feedback and erasure passed", flush=True)
            assert first is not None and state.get("decision", {}).get("fired"), "no automatic locked decision"
        finally:
            try:
                ui.screenshot(shots / "last.png")
            finally:
                lab.terminate()
                lab.wait(timeout=10)


def start(root):
    home = root / "home"
    home.mkdir(mode=0o700)
    code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
    lab = j.subprocess.Popen([j.ROOT / "bin/jevons", "lab", "--home", home, "--addr", "127.0.0.1:0"],
                             stdin=j.subprocess.PIPE, stdout=j.subprocess.PIPE, text=True)
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    ready = lab.stdout.readline()
    assert ready.startswith("READY"), ready
    return lab, int(ready.split()[1].rsplit(":", 1)[1]), code


if __name__ == "__main__":
    main()
