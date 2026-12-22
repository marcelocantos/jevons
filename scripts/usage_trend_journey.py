# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The year-long usage trend on a lab build (🎯T1469): the meter in the chat's bar (the lab serves
no limits, so the meter reports them unavailable) opens the usage pop-up, whose Trend tab
draws the trend from the lab's chat replica, and each measure button switches it. A screenshot of the
bar, of each tab and of each measure is saved.

The lab backend counts the owner's real usage from mnemo and git, read only (`jevons lab
--usage-trend`), so this runs on the owner's Mac. It drives an emulator only, never the owner's
devices. Run on a private emulator:
    uv run --no-project scripts/lab_emulator.py -- uv run --no-project scripts/usage_trend_journey.py \
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17781 --out /tmp/trend
"""

import argparse
import os
import shutil
import tempfile
import time
from pathlib import Path

import android_resume_journey as j

# The first count reads a year of transcripts and commits.
COUNT_TIMEOUT = 600.0
MEASURES = ("Dollars", "Tokens", "Code")
METER = "Usage unavailable"
TAB_LIMITS = "Limits"
TAB_TREND = "Trend"
COUNTING = "Counting the last year…"


def start_counting_lab(binary, scratch):
    """A lab backend counting the real usage trend from nothing: its first count takes a while."""
    shutil.rmtree(scratch, ignore_errors=True)
    os.makedirs(scratch)
    code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
    lab = j.subprocess.Popen([binary, "lab", "--home", scratch, "--addr", "127.0.0.1:0", "--usage-trend"],
                             stdin=j.subprocess.PIPE, stdout=j.subprocess.PIPE, text=True)
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    ready = lab.stdout.readline()
    if not ready.startswith("READY"):
        lab.kill()
        raise SystemExit("lab backend did not start: " + ready)
    return lab, int(ready.split()[1].rsplit(":", 1)[1]), code


def first_found(*nodes):
    """The first node that is there. (An ElementTree node with no children is
    false, so `a or b` passes over a node that was found.)"""
    return next((n for n in nodes if n is not None), None)


def bounds(node):
    """A node's left, top, right and bottom, in pixels."""
    left, top, right, bottom = (int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(","))
    return left, top, right, bottom


def tap(node):
    x, y = j.center(node)
    j.shell("input", "tap", str(x), str(y))


def screenshot(path):
    png = j.subprocess.run(["adb", "-s", j.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=30).stdout
    # A foldable has two displays, and screencap then prints a warning ahead of the image.
    start = png.find(b"\x89PNG")
    if start < 0:
        raise AssertionError("no screenshot came back")
    Path(path).write_bytes(png[start:])


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", default=os.environ.get("ANDROID_SERIAL", ""), help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(j.ROOT / "bin" / "jevons"))
    parser.add_argument("--out", required=True, help="where the screenshots go")
    args = parser.parse_args()
    j.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    os.makedirs(args.out, exist_ok=True)
    scratch = tempfile.mkdtemp(prefix="jevons-trend-journey-")
    j.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        lab, host_port, code = start_counting_lab(args.lab, scratch)
        j.pair(args.port, host_port, code)
        meter = j.wait_for("the usage bar", lambda found: j.with_description(found, METER))
        # Nothing of the trend is on the bar beside the speaker.
        if j.with_description(j.nodes(), "Usage trend over the last year") is not None:
            raise AssertionError("the trend is on the bar")
        screenshot(Path(args.out) / "usage-bar.png")
        tap(meter)
        # Both tabs, side by side; the trend is the one open where there are no limits.
        j.wait_for("the Limits tab", lambda found: first_found(j.with_text(found, TAB_LIMITS), j.with_description(found, TAB_LIMITS)))
        j.wait_for("the Trend tab", lambda found: first_found(j.with_text(found, TAB_TREND), j.with_description(found, TAB_TREND)))
        # While the service is still counting, the pop-up says so.
        j.wait_for("the trend saying it is counting", lambda found: j.with_text(found, COUNTING))
        screenshot(Path(args.out) / "usage-trend-counting.png")
        print("PASS counting", flush=True)
        # Then, with no tap, relaunch or reconnect, the count the service
        # writes when it finishes converges onto the pad by itself.
        started = time.monotonic()
        j.wait_for("the counted trend, untouched", lambda found: None if j.with_text(found, COUNTING) is not None else next(
            (n for n in found if (n.get("content-desc") or "").startswith("Usage trend: ")), None), timeout=COUNT_TIMEOUT)
        print(f"PASS converged untouched after {time.monotonic() - started:.0f} s", flush=True)
        for measure in MEASURES:
            button = j.wait_for(f"the {measure} button", lambda found: first_found(j.with_description(found, measure), j.with_text(found, measure)))
            tap(button)
            time.sleep(2)
            chart = j.wait_for("the trend chart", lambda found: next(
                (n for n in found if (n.get("content-desc") or "").startswith("Usage trend: ")), None))
            # The chart fills the pop-up: well over half the screen's height.
            _, top, _, bottom = bounds(chart)
            screen = int(j.shell("wm", "size").splitlines()[0].strip().rsplit("x", 1)[1])
            if (bottom - top) < 0.5 * screen:
                raise AssertionError(f"the chart is {bottom - top} px of a {screen} px screen")
            screenshot(Path(args.out) / f"usage-trend-{measure.lower()}.png")
            print("PASS", measure, flush=True)
        limits = j.wait_for("the Limits tab", lambda found: first_found(j.with_text(found, TAB_LIMITS), j.with_description(found, TAB_LIMITS)))
        tap(limits)
        time.sleep(1)
        screenshot(Path(args.out) / "usage-limits.png")
        print("PASS limits tab", flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Usage trend journey passed; screenshots in", args.out)


if __name__ == "__main__":
    main()
