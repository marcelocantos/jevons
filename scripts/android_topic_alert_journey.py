# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a topic alert tracks the replica while the app is backgrounded.

On a private emulator (never the owner's device):
- the lab's open ask posts one notification, tagged topic:<id>;
- Home leaves the process alive, and an answer written into the lab (another session)
  takes that notification down within one sync;
- a new ask on the same topic posts again, same tag;
- a snooze (snoozed_until in the topic's row) takes it down, though the topic stays listed.
- swiped away from recents (task removed, activity destroyed) with listening keeping the
  process alive, asks still post and answers still take them down;
- an answer while the app is dead clears the surviving notification on the next launch;
- an alert the owner dismissed stays dismissed when the app is stopped and started again
  in a fresh process (the owner, 2026-12-24: "Every time I stop Jevons, I get a flurry of
  notifications"), and a changed ask still alerts after that.

Needs the lab APK built with LAB_ORIGIN http://127.0.0.1:PORT and bin/jevons. Run:
    uv run --no-project scripts/android_topic_alert_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17471
"""

import argparse
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

import android_wake_journey as wake
from bundle_state_journey import start_lab, state, wait_running, wait_status

base = wake.base
PACKAGE = base.PACKAGE
TAG = "topic:walk"
SHOTS = Path(os.environ.get("TOPIC_ALERT_SHOTS", "/tmp/jevons-topic-alert-shots"))
SYNC_WAIT = 30.0


def tell(lab, line):
    """One line on the lab's stdin: the other session writing the shared topics."""
    lab.stdin.write(line + "\n")
    lab.stdin.flush()


def pid():
    return base.shell("pidof", PACKAGE, check=False).strip()


def notification_dump():
    return base.shell("dumpsys", "notification", "--noredact", check=False)


def active_text(dump):
    """The live shade, not the archive of notifications already taken down."""
    for marker in ("\n  Archive", "\n  mArchive", "\n  historical"):
        at = dump.find(marker)
        if at != -1:
            dump = dump[:at]
    return dump


def topic_tags(dump=None):
    text = active_text(dump if dump is not None else notification_dump())
    tags = set()
    lines = text.splitlines()
    for i, line in enumerate(lines):
        window = "\n".join(lines[i:i + 6])
        if PACKAGE not in line and PACKAGE not in window:
            continue
        for found in re.findall(r"(?:tag=|\|)(topic:[A-Za-z0-9_.:-]+)", window if PACKAGE in window else line):
            if PACKAGE in window:
                tags.add(found)
    return tags


def wait_tag(present, description):
    deadline = time.monotonic() + SYNC_WAIT
    last = ""
    while time.monotonic() < deadline:
        last = notification_dump()
        has = TAG in topic_tags(last)
        if has == present:
            return last
        time.sleep(1)
    raise AssertionError(f"{description}: tag {TAG} present={TAG in topic_tags(last)}; tags {topic_tags(last)}")


def dismiss_shade():
    """The owner clears the shade, as a swipe or Clear all does."""
    base.shell("cmd", "statusbar", "expand-notifications", check=False)
    try:
        clear = base.wait_for("Clear all in the shade", lambda nodes: next(
            (n for n in nodes if (n.get("text") or n.get("content-desc") or "").lower() in ("clear all", "clear all notifications")), None))
        x, y = base.center(clear)
        base.shell("input", "tap", str(x), str(y))
    finally:
        base.shell("cmd", "statusbar", "collapse", check=False)


def kill_background():
    """The system ends the background process; the shade outlives it."""
    base.shell("am", "kill", PACKAGE)
    deadline = time.monotonic() + SYNC_WAIT
    while pid() and time.monotonic() < deadline:
        time.sleep(0.25)
    assert not pid(), "background app did not exit"


def swipe_away():
    """Remove the app's task as swiping it from recents does, and wait until its activity is gone."""
    recents = base.shell("dumpsys", "activity", "recents", check=False)
    task = re.search(r"Task\{[0-9a-f]+ #(\d+) type=standard A=\d+:" + re.escape(PACKAGE) + r"\}", recents)
    assert task, "the app has no task in recents"
    base.shell("cmd", "activity", "stack", "remove", task.group(1))
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        if PACKAGE + "/com.canticode.jevons.MainActivity" not in base.shell("dumpsys", "activity", "activities", check=False):
            return
        time.sleep(0.5)
    raise AssertionError("the activity survived removing its task")


def shot(name):
    SHOTS.mkdir(parents=True, exist_ok=True)
    base.shell("cmd", "statusbar", "expand-notifications", check=False)
    time.sleep(1)
    out = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"],
                         capture_output=True, timeout=30)
    path = SHOTS / f"{name}.png"
    # Folding displays can print a warning before the first image.
    offset = out.stdout.find(b"\x89PNG")
    if out.returncode == 0 and offset >= 0:
        path.write_bytes(out.stdout[offset:])
        print("shot", path, flush=True)
    else:
        print("shot failed", name, out.returncode, out.stderr[:200], flush=True)
    base.shell("cmd", "statusbar", "collapse", check=False)
    return path


def idle(port, baseline, foreground=False):
    # Real time is the property here. Measure a full renewal on this
    # build, and a dozen periods on the old one. The server counts
    # arrivals, independent of whether the pad got the response.
    fields = ("pulls", "empty", "status_reads", "device")
    time.sleep(base.SETTLE_SECONDS)
    if baseline or foreground:
        before = state(port)
    else:
        before = wait_status(port, "no held read behind Home", SYNC_WAIT,
                             lambda s: s["waiting"] and s["background"])
    start = time.monotonic()
    if baseline or foreground:
        time.sleep(6 if foreground else 12)
        after = state(port)
    else:
        after = wait_status(port, "no renewal", 120, lambda s: s["waiting"] and s["pulls"] > before["pulls"])
    elapsed = time.monotonic() - start
    if not baseline and not foreground:
        elapsed = (after["last_pull"] - before["last_pull"]) / 1000
    diff = {key: after[key] - before[key] for key in fields}
    print(f"{'before' if baseline else 'after'} {'foreground' if foreground else 'screen off'} {elapsed:.2f}s: {diff}, "
          f"{3600 * diff['pulls'] / elapsed:.1f} chat requests/hour", flush=True)
    if baseline:
        assert diff["empty"] > 0, "the baseline did not run"
    else:
        assert diff["status_reads"] == 0 and diff["pulls"] == diff["empty"] == int(not foreground), diff
        if not foreground:
            assert after["renewals"] == before["renewals"] + 1 and not diff["device"], diff


def recovery(port, lab):
    # The emulator's loopback forwarding survives both transitions. Only
    # the OS callback can replace a still healthy held read before expiry.
    def settled():
        return wait_status(port, "background read", SYNC_WAIT, lambda s: s["background"] and s["waiting"])

    def resumed(before, reason):
        start = time.monotonic()
        after = wait_status(port, reason, SYNC_WAIT, lambda s:
                            s["background"] and s["waiting"] and s["pulls"] > before["pulls"]
                            and s["device"] > before["device"])
        print(f"PASS {reason} in {time.monotonic()-start:.2f}s, {after['pulls']-before['pulls']} chat, "
              f"{after['device']-before['device']} device", flush=True)

    settled()
    try:
        base.shell("dumpsys", "battery", "unplug")
        base.shell("dumpsys", "deviceidle", "force-idle")
        assert base.shell("dumpsys", "deviceidle", "get", "deep").strip() == "IDLE"
        before = state(port)
    finally:
        base.shell("dumpsys", "deviceidle", "unforce", check=False)
        base.shell("dumpsys", "battery", "reset")
    resumed(before, "Doze exit")
    try:
        base.shell("cmd", "connectivity", "airplane-mode", "enable")
        wake.wait_until("default network gone", lambda:
                        "Active default network: none" in base.shell("dumpsys", "connectivity"), 15)
        before = settled()
    finally:
        base.shell("cmd", "connectivity", "airplane-mode", "disable")
    resumed(before, "network return")
    before = settled()
    start = time.monotonic()
    tell(lab, "refuse-chat")
    wait_status(port, "three failed exchanges", SYNC_WAIT, lambda s:
                s["pulls"] >= before["pulls"] + 3 and not s["refusals"])
    after = settled()
    elapsed = time.monotonic() - start
    assert elapsed >= 1 + 2 + 4, elapsed
    print(f"PASS three refusals and backoff in {elapsed:.2f}s, {after['pulls']-before['pulls']} chat", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    parser.add_argument("--baseline", action="store_true")
    args = parser.parse_args()
    if old := os.environ.pop("JEVONS_COMPARE_APK", ""):
        subprocess.run([sys.executable, "-B", __file__, "--serial", args.serial, "--lab", args.lab,
                        "--apk", old, "--port", str(args.port), "--baseline"], check=True)
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = tempfile.mkdtemp(prefix="jevons-topic-alert-")
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = start_lab(args.lab, scratch, "127.0.0.1:0")
            try:
                wake.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                lab = None
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        wait_tag(True, "the open ask posts topic:walk")
        posted = notification_dump()
        assert "Where shall we start?" in active_text(posted), "the alert does not carry the ask"
        shot("01-posted")
        alive = pid()
        assert alive, "the app is not running"
        idle(host_port, args.baseline, foreground=True)
        assert wake.listening(), "the comparison needs the microphone service keeping the process alive"
        base.home()
        assert not base.in_app(), "Home did not leave the app"
        base.shell("input", "keyevent", "KEYCODE_SLEEP")
        wake.wait_until("screen off", lambda: not wake.awake(), 10)
        idle(host_port, args.baseline)
        assert not wake.awake() and wake.listening()
        print("Screen remained off with the microphone service in front", flush=True)
        if args.baseline:
            return
        changed = time.monotonic()
        tell(lab, "answer walk")
        wait_tag(False, "an answer from the other session takes the alert down while backgrounded")
        assert pid() == alive, f"the process died (was {alive}, now {pid()}); this was not a background sync"
        print(f"PASS screen-off alert cleared within {time.monotonic()-changed:.2f}s", flush=True)
        recovery(host_port, lab)
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.shell("wm", "dismiss-keyguard")
        shot("02-answered")
        tell(lab, "ask walk Sunday | Where tomorrow?")
        wait_tag(True, "a new ask on the same topic posts again while backgrounded")
        again = notification_dump()
        assert "Where tomorrow?" in active_text(again), "the replaced alert does not carry the new ask"
        shot("03-asked-again")
        tell(lab, "snooze walk")
        wait_tag(False, "a snooze takes the alert down while the topic stays in the replica")
        shot("04-snoozed")
        print("PASS topic alert tracks the replica while backgrounded", flush=True)
        # Kill the server with its chat read held. The synthetic pairing
        # is checkpointed by publish-slow. Nothing touches a real thread.
        tell(lab, "publish-slow")
        wait_status(host_port, "download and held read", SYNC_WAIT, lambda s: s["blocked"] and s["waiting"])
        # Settle the publication before timing the restart alone. The
        # interrupted-download case belongs to bundle_state_journey.
        tell(lab, "release")
        wait_running(host_port, "publication before restart", SYNC_WAIT)
        wait_status(host_port, "background before restart", SYNC_WAIT, lambda s: s["background"])
        restart = time.monotonic()
        lab.kill()
        lab.wait(timeout=5)
        lab, _, _ = start_lab(args.lab, scratch, f"127.0.0.1:{host_port}")
        recovered = wait_status(host_port, "reconnect without opening the app", SYNC_WAIT,
                                lambda s: s["waiting"] and s["background"] and s["device"])
        wait_tag(True, "the restarted lab's unanswered ask appears")
        print(f"PASS background restart within {time.monotonic()-restart:.2f}s, {recovered['pulls']} chat and {recovered['device']} device requests", flush=True)
        tell(lab, "answer walk")
        wait_tag(False, "answer after restart")
        # The owner swipes the app away from recents while listening keeps the process
        # alive: the task is removed as a swipe removes it ("remove task"), the activity is
        # destroyed for good, and the session must keep syncing with no window.
        base.launch_from_launcher()
        base.expect_chat("before the task is removed")
        before = pid()
        base.home()
        swipe_away()
        assert wake.listening(), "the microphone service should keep the process alive"
        assert pid() == before, f"removing the task killed the process (was {before}, now {pid()})"
        tell(lab, "ask walk Sunday | Where after the swipe?")
        wait_tag(True, "an ask posts after the app was swiped away")
        assert "Where after the swipe?" in active_text(notification_dump()), "the alert does not carry the new ask"
        tell(lab, "answer walk")
        wait_tag(False, "an answer takes the alert down with no activity")
        assert pid() == before, f"the process died (was {before}, now {pid()}); this was not a windowless sync"
        base.launch_from_launcher()
        base.expect_chat("the next launch adopts the windowless session")
        assert pid() == before, "the next launch did not adopt the running session"
        print("PASS alerts keep posting after the app is swiped away", flush=True)
        # am kill only kills cached apps. Finish the listening scenarios
        # before switching it off on this disposable emulator.
        base.launch_from_launcher()
        base.expect_chat("before simulating process death")
        wake.toggle_listening("true")
        wake.wait_until("microphone service stopped", lambda: not wake.listening())
        base.home()
        wait_status(host_port, "background before death", SYNC_WAIT, lambda s: s["background"])
        tell(lab, "ask walk Sunday | Where next week?")
        wait_tag(True, "an open ask before process death")
        # Force-stop would clear the notification itself. Kill the background
        # process only, then prove the stale notification survived the kill.
        base.shell("am", "kill", PACKAGE)
        deadline = time.monotonic() + SYNC_WAIT
        while pid() and time.monotonic() < deadline:
            time.sleep(0.25)
        assert not pid(), "background app did not exit"
        tell(lab, "answer walk")
        assert TAG in topic_tags(), "the OS removed the alert before Jevons restarted"
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after an answer while closed")
        wait_tag(False, "the answered alert is removed on cold start")
        assert pid() and pid() != alive, "expected a fresh Jevons process"
        print("PASS cold start cleared the stale alert after an answer while closed", flush=True)
        # The owner's report: an alert already received and dismissed is raised again by every
        # fresh process. What the device raised is its own fact (alert_raised), so it is not.
        base.home()
        tell(lab, "ask walk Sunday | Where on Boxing Day?")
        wait_tag(True, "an open ask before the owner dismisses it")
        dismiss_shade()
        wait_tag(False, "the owner dismissed the alert")
        for turn in (1, 2):
            first = pid()
            kill_background()
            base.shell("am", "start", "-n", base.ACTIVITY)
            base.expect_chat(f"a fresh process, turn {turn}")
            assert pid() and pid() != first, "expected a fresh Jevons process"
            base.home()
            wait_status(host_port, f"synced behind Home, turn {turn}", SYNC_WAIT,
                        lambda s: s["background"] and s["waiting"])
            time.sleep(base.SETTLE_SECONDS)
            assert TAG not in topic_tags(), f"a fresh process raised the dismissed alert again (turn {turn})"
        print("PASS a dismissed alert stays dismissed across fresh processes", flush=True)
        tell(lab, "ask walk Sunday | Where on New Year's Day?")
        wait_tag(True, "a changed ask alerts after the restarts")
        assert "Where on New Year" in active_text(notification_dump()), "the alert does not carry the changed ask"
        print("PASS a changed ask still alerts after a restart", flush=True)
        print("shots", SHOTS, flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)


if __name__ == "__main__":
    main()
