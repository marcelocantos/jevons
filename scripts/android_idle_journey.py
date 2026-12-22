# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an idle pad does nothing, in front and behind (2026-12-19).

The Fold's pad read its replica every second whether or not anything had changed, and every
callback makes the host build and compare the whole view: about 90 ms twice a second, in front
and behind the lock screen, and views cut off at the pad's time limit under load. The chat now
reads on a change (internal/webpad/luau/idle_test.mjs holds the count on a virtual clock); this is
the same thing seen on an Android host.

On a private emulator, with a lab build and the lab backend: the owner sends a message, the agent
answers, and then nothing happens. The host's own count of updates (UiTiming's minute summary,
"ui timing: N updates") is read over at least a minute in front and over the time behind (Home)
up to the moment of coming back, and must stay under IDLE_UPDATES a minute; the return itself is
counted apart, against RETURN_UPDATES on top of the idle rate. Fewer summaries than cover the
window fail the run: a missing sample is never read as zero. With --compare, an older lab backend (which serves its own bundle,
which the app follows) is measured the same way first, and its numbers are printed beside.

Slow on purpose: each phase waits two summary periods (UiTiming.REPORT_EVERY_MS, 60 s) so that one
whole minute lies inside the window, and the return waits for the summary a period after it. The fast check of the same fault is idle_test.mjs.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-idle-lab
"""

import argparse
import importlib.util
import json
import re
import shutil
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

# Updates a minute an idle pad may cost the host (the backstop read, the usage meter's redraw, a
# few others' own clocks). The one-second read cost about 120.
IDLE_UPDATES = 12
# Updates coming back may cost on top of the idle rate: the lifecycle event, the read it starts, the
# screen's own events and what they redraw, a bounded burst rather than a rate. Measured at 11 over
# the idle rate (cv 5873: 22 in the minute from coming back, 11 a minute idle in front); the one-second
# read cost about 120 in the same minute.
RETURN_UPDATES = 15
SUMMARY_PERIOD = 60
MARK = "idle journey: coming back"
SUMMARY = re.compile(r"ui timing: (\d+) updates, p50 ([\d.]+) ms")
STAMP = re.compile(r"(\d\d)-(\d\d) (\d\d):(\d\d):(\d\d\.\d+)")
BUNDLE = re.compile(r"Bundle\s*: (?:fetching|verified) ([0-9a-f]{64})")


def jevons_log():
    return base.adb("logcat", "-d", "-v", "time", "-s", "Jevons:*")


def handlers_in_last_summary():
    """What started each update in the newest minute summary, from the app's own journal:
    {"luau.callback": n, "luau.on_chat": n, ...}. Empty when it cannot be read."""
    names = base.shell("run-as", base.PACKAGE, "ls", "files/jevons-log", check=False).split()
    newest = sorted(n for n in names if n.endswith(".log"))[-1:] or []
    for name in newest:
        text = base.shell("run-as", base.PACKAGE, "cat", f"files/jevons-log/{name}", check=False)
        for line in reversed(text.splitlines()):
            try:
                row = json.loads(line)
            except ValueError:
                continue
            if str(row.get("message", "")).startswith("ui timing:"):
                stages = (row.get("fields") or {}).get("stages") or {}
                return {k: v.get("n") for k, v in stages.items() if k.startswith("luau.")}
    return {}


class NoMeasure(AssertionError):
    """The host's summaries did not cover the window: there is no number, which is never zero."""


def stamped(line):
    stamp = STAMP.match(line)
    if not stamp:
        return None
    month, day, h, m, sec = stamp.groups()
    return ((int(month) * 31 + int(day)) * 24 + int(h)) * 3600 + int(m) * 60 + float(sec)


def summaries():
    """Each minute summary in the log as (time in seconds, updates, median ms), oldest first."""
    out = []
    for line in jevons_log().splitlines():
        found = SUMMARY.search(line)
        at = stamped(line)
        if found and at is not None:
            out.append((at, int(found.group(1)), float(found.group(2))))
    return out


def mark_return():
    """Writes the moment of coming back into the app's own log, on the device's clock, and
    returns it as read back from there."""
    base.shell("log", "-t", "Jevons", "-p", "i", MARK)
    for line in reversed(jevons_log().splitlines()):
        if MARK in line and stamped(line) is not None:
            return stamped(line)
    raise NoMeasure("the moment of coming back is not in the log")


def wait_for_summary(label, after):
    """The first summary written after `after`, waiting up to two periods for it."""
    deadline = time.monotonic() + 2 * SUMMARY_PERIOD + 8
    while True:
        later = [s for s in summaries() if s[0] > after]
        if later:
            return later[0]
        if time.monotonic() > deadline:
            raise NoMeasure(f"{label}: no summary of the host's updates was written")
        time.sleep(3)


def rate(label, after, until=None):
    """Updates a minute over the span the summaries written after `after` cover. A summary counts
    the updates since the one before it, so the span runs from `after` (a summary's time) to the
    last one. A minute with no update writes none: the update that ends a quiet spell writes one
    covering all of it. Fails when no summary covers the span: a missing sample is not zero."""
    later = [s for s in summaries() if s[0] > after and (until is None or s[0] <= until)]
    if not later:
        raise NoMeasure(f"{label}: no summary of the host's updates covers the window")
    span = later[-1][0] - after
    if span < SUMMARY_PERIOD:
        raise NoMeasure(f"{label}: the summaries cover only {span:.0f}s, under a minute")
    per_minute = sum(n for _, n, _ in later) * 60 / span
    p50 = max(m for _, _, m in later)
    print(f"{label}: {per_minute:.1f} updates a minute idle over {span:.0f}s from {len(later)}"
          f" summaries (median up to {p50:.1f} ms); handlers {handlers_in_last_summary()}", flush=True)
    return per_minute, p50


def front_and_behind(name):
    """Idle in front, then behind (Home), each over at least a minute the host's summaries cover,
    then coming back.

    Behind, the app may write nothing at all. A summary is written at the end of the first update
    once a period has passed (UiTiming.maybeReport), so the one written on coming back counts the
    quiet and exactly one update of the return, the one that wrote it. Behind is read from the
    last summary in front to the moment of coming back, without that update. When a summary was
    written behind less than a period before coming back, the one on coming back may hold more of
    the return; all of it is then counted as behind (an upper bound, never an excuse). The rest of
    the return lands in the next summary, with the minute in front after it: it must stay within
    RETURN_UPDATES on top of the idle rate for that span."""
    base.adb("logcat", "-c")
    time.sleep(2 * SUMMARY_PERIOD + 8)
    marks = summaries()
    if len(marks) < 2:
        raise NoMeasure(f"{name} in front: {len(marks)} summaries in {2 * SUMMARY_PERIOD + 8}s, two needed")
    front = rate(f"{name} in front", marks[0][0])
    went = marks[-1][0]
    base.home()
    time.sleep(2 * SUMMARY_PERIOD + 8)
    back = mark_return()
    base.shell("am", "start", "-n", base.ACTIVITY)
    base.expect_chat("back in front after the quiet")
    resumed = wait_for_summary(f"{name} coming back", back)
    while_behind = [s for s in summaries() if went < s[0] <= back]
    clean = not while_behind or back - while_behind[-1][0] >= SUMMARY_PERIOD
    span = back - went
    if span < SUMMARY_PERIOD:
        raise NoMeasure(f"{name} behind: only {span:.0f}s behind, under a minute")
    count = sum(n for _, n, _ in while_behind) + resumed[1] - (1 if clean else 0)
    behind = count * 60 / span
    print(f"{name} behind: {behind:.1f} updates a minute over {span:.0f}s ({count} updates, "
          f"{len(while_behind)} summaries written behind, the return's first update"
          f" {'left out' if clean else 'counted, a summary was written under a period before'})", flush=True)
    after = wait_for_summary(f"{name} after coming back", resumed[0])
    span = after[0] - back
    came_back = after[1] + (1 if clean else 0)
    allowed = RETURN_UPDATES + IDLE_UPDATES * span / 60
    print(f"{name} coming back: {came_back} updates over the {span:.0f}s from coming back"
          f" (at most {allowed:.0f}: {RETURN_UPDATES} for the return and {IDLE_UPDATES} a minute idle);"
          f" handlers {handlers_in_last_summary()}", flush=True)
    return front, (behind, resumed[2]), (came_back, allowed)


def measure(binary, port, name):
    scratch = Path(tempfile.mkdtemp(prefix="jevons-idle-"))
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(binary, str(scratch / "lab"))
            try:
                base.pair(port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        sending.send("Nothing more after this, thanks")
        base.wait_for("the agent's reply", lambda f: sending.find_text(f, sending.AGENT_REPLY))
        time.sleep(base.SETTLE_SECONDS)
        served = sorted(set(BUNDLE.findall(jevons_log())))
        front, behind, came_back = front_and_behind(name)
        return {"front": front, "behind": behind, "back": came_back, "fetched": served}
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--compare", help="an older lab backend binary, measured first for comparison")
    args = parser.parse_args()
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb("install", "-r", args.apk, timeout=180)
    before = measure(args.compare, args.port, "before") if args.compare else None
    after = measure(args.lab, args.port, "this build")
    if before:
        print(f"before: front {before['front'][0]:.0f}/min, behind {before['behind'][0]:.0f}/min,"
              f" coming back {before['back'][0]} in its first minute,"
              f" bundle fetched {before['fetched']}", flush=True)
    print(f"this build: front {after['front'][0]:.0f}/min, behind {after['behind'][0]:.0f}/min,"
          f" coming back {after['back'][0]} in its first minute", flush=True)
    for where in ("front", "behind"):
        updates = after[where][0]
        assert updates <= IDLE_UPDATES, (
            f"an idle pad {where} cost the host {updates:.0f} updates a minute (at most {IDLE_UPDATES})")
        print(f"PASS an idle pad {where} costs {updates:.0f} updates a minute (at most {IDLE_UPDATES})", flush=True)
    came_back, allowed = after["back"]
    assert came_back <= allowed, (
        f"coming back cost the host {came_back} updates in its first minute (at most {allowed:.0f})")
    print(f"PASS coming back costs {came_back} updates in its first minute (at most {allowed:.0f})", flush=True)
    print("Idle journey passed")


if __name__ == "__main__":
    main()
