# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a freshly wiped Android device pairs even when its Keystore is cold (🎯T1461).

On a wiped device the first Keystore calls take about half a second (486 ms measured on a Pixel
Fold), and the pad stops a Luau handler after 250 ms. Pairing stored its token through a host call
that waited for the Keystore inside the handler, so the handler was stopped part way and the sheet
stayed on "Pairing..." until the app was relaunched: two pairings in three stuck.

The lab build reads files/lab-keystore-delay-ms and makes every Keystore call that much slower
(SecureStore.LAB_DELAY_FILE), which makes a cold Keystore the same on every run. Each attempt wipes
the app, pairs with a fresh backend and code, and must reach the chat the first time (no retries:
the resume journey's pairing retries hid this fault). It then ends the process once the delayed
write has had time to finish and requires the app to still be paired on the next launch.

Needs an emulator (never the owner's device), the lab APK built with a LAB_ORIGIN of
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/lab_emulator.py -- make android-cold-pairing-journey
"""

import argparse
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import android_resume_journey as journey  # noqa: E402

ATTEMPTS = 3
KEYSTORE_DELAY_MS = 600  # above the pad's 250 ms limit, as 486 ms was on the Fold
PAIR_TIMEOUT = 30.0
RELAUNCH_TIMEOUT = 30.0
STUCK_TEXT = "Pairing…"
DELAY_FILE = "files/lab-keystore-delay-ms"


def make_cold():
    """Wipe the app, then give its Keystore the cold-device delay."""
    journey.clear_for_pairing()
    journey.shell("run-as", journey.PACKAGE, "sh", "-c",
                  f"'mkdir -p files && echo {KEYSTORE_DELAY_MS} > {DELAY_FILE}'")  # adb joins its arguments


def pair_once(port, host_port, code):
    make_cold()
    journey.adb("reverse", f"tcp:{port}", f"tcp:{host_port}")
    journey.shell("input", "keyevent", "KEYCODE_WAKEUP")
    journey.shell("wm", "dismiss-keyguard")
    # A delivered code pairs by itself: no sheet, nothing to tap.
    journey.shell("am", "start", "-n", journey.ACTIVITY, "--es", journey.PAIRING_EXTRA, code)
    try:
        journey.expect_chat("after pairing on a cold Keystore", PAIR_TIMEOUT)
    except AssertionError as failed:
        stuck = journey.with_text(journey.nodes(), STUCK_TEXT) is not None
        raise AssertionError(("stuck on " + STUCK_TEXT + ": " if stuck else "") + str(failed))


def still_paired():
    """The token reached the Keystore: the next process is paired, not asking for a code."""
    time.sleep(KEYSTORE_DELAY_MS / 1000 * 3 + 2)  # the delayed write finishes in the background
    journey.shell("am", "force-stop", journey.PACKAGE)
    journey.shell("am", "start", "-n", journey.ACTIVITY)
    journey.expect_chat("on the next launch after pairing", RELAUNCH_TIMEOUT)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(journey.ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    journey.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = tempfile.mkdtemp(prefix="jevons-cold-pairing-journey-")
    journey.adb("install", "-r", args.apk, timeout=180)
    failures = []
    try:
        for attempt in range(1, ATTEMPTS + 1):
            lab, host_port, code = journey.start_lab(args.lab, scratch)
            try:
                pair_once(args.port, host_port, code)
                still_paired()
                print(f"PASS pairing attempt {attempt} of {ATTEMPTS}", flush=True)
            except AssertionError as failed:
                print(f"FAIL pairing attempt {attempt} of {ATTEMPTS} - {failed}", flush=True)
                failures.append(attempt)
            finally:
                lab.terminate()
                lab.wait()
    finally:
        shutil.rmtree(scratch, ignore_errors=True)
        subprocess.run(["adb", "-s", args.serial, "shell", "run-as", journey.PACKAGE, "rm", "-f", DELAY_FILE],
                       capture_output=True)
    if failures:
        raise SystemExit(f"Cold pairing journey failed on attempts {failures} of {ATTEMPTS}")
    print(f"Cold pairing journey passed: {ATTEMPTS} of {ATTEMPTS} first-time pairings")


if __name__ == "__main__":
    main()
