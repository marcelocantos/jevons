# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a closed Jevons is woken by FCM and raises its own alert (docs/design/wake.md).

Real FCM, real credentials, a real Android device with Play services reserved through spyder
(never the owner's own). The lab service holds the Firebase service account; the push carries
only {"sync": "1"}.

- paired and in front, the app hands the lab its FCM address (the lab's status offers wakes);
- the process is killed as Android kills a cached app (am kill, after Home) and stays dead;
- a new ask in the lab wakes the device: a fresh process starts, syncs, and the bundle posts
  topic:walk with the ask's words, read from the replica (the push carried none);
- killed again, an answer in the lab wakes it again and the alert is taken down;
- and once more with the task swiped from recents before the kill.

Build the lab APK with the Firebase client: make -C android lab LAB_ORIGIN=http://127.0.0.1:PORT
GRADLE='./gradlew --no-watch-fs -PlabWake'. Run:
    uv run --no-project scripts/android_closed_app_journey.py --serial <serial> \\
        --spyder-owner jevons-wake-push --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17491
"""

import argparse
import json
import os
import re
import shutil
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

import android_wake_journey as wake
import android_topic_alert_journey as alerts

base = wake.base
alerts.SHOTS = Path(os.environ.get("CLOSED_APP_SHOTS", "/tmp/jevons-closed-app-shots"))
PACKAGE = base.PACKAGE
TAG = alerts.TAG
# FCM high priority normally arrives in seconds; a cold process, a bundle load and a sync on top.
WOKEN_WITHIN = 60.0
SHOTS = alerts.SHOTS
FCM_ITEM = os.environ.get("JEVONS_FCM_ITEM", "")  # keychain service/account of the lab's FCM item


def wake_report(port):
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/lab/wake", timeout=5) as response:
        return json.load(response)


def wait_report(port, description, want, timeout=60.0):
    deadline = time.monotonic() + timeout
    last = {}
    while time.monotonic() < deadline:
        last = wake_report(port)
        if want(last):
            return last
        time.sleep(0.5)
    raise AssertionError(f"{description}: {last}")


def pid():
    return base.shell("pidof", PACKAGE, check=False).strip()


def kill_closed(swipe=False):
    """The app as Android leaves it closed: behind Home (or swiped from recents), then its
    cached process killed. Not force-stop, which Android treats as the owner disabling the app
    until its next launch (no push reaches a force-stopped app, by design)."""
    base.home()
    if swipe:
        alerts.swipe_away()
    base.shell("am", "kill", PACKAGE)
    deadline = time.monotonic() + 20
    while pid() and time.monotonic() < deadline:
        time.sleep(0.25)
        base.shell("am", "kill", PACKAGE, check=False)
    assert not pid(), "the app's process did not die"


def wait_tag_within(present, description, timeout):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if (TAG in alerts.topic_tags()) == present:
            return
        time.sleep(0.5)
    raise AssertionError(f"{description}: {TAG} present={not present} after {timeout:.0f}s")


def woken_by(port, lab, line, present, words, description, sent_before):
    dead = not pid()
    assert dead, "the process must be dead before the change"
    start = time.monotonic()
    alerts.tell(lab, line)
    report = wait_report(port, "the lab sent a wake", lambda r: r["sent"] > sent_before, 30)
    sent_at = time.monotonic() - start
    wait_tag_within(present, description, WOKEN_WITHIN)
    took = time.monotonic() - start
    now = pid()
    assert now, "no process after the alert changed: it was not the app that changed it"
    if words:
        assert words in alerts.active_text(alerts.notification_dump()), "the alert does not carry the ask's words"
    print(f"PASS {description}: wake sent {sent_at:.1f}s after the change (high={report['high']}), "
          f"shade changed {took:.1f}s after it, by fresh process {now}", flush=True)
    return report["sent"]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--spyder-owner", default="", help="the spyder reservation holding a physical device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    if args.serial in wake.OWNERS:
        raise SystemExit("Refusing to drive the owner's device")
    if not args.serial.startswith("emulator-"):
        held = subprocess.run(["spyder", "reservations"], capture_output=True, text=True, timeout=30).stdout
        mine = [r for r in json.loads(held or "[]") if r.get("owner") == args.spyder_owner]
        aliases = {r["device"] for r in mine}
        inv = json.loads(Path.home().joinpath(".spyder/inventory.json").read_text())
        serials = {str(e.get("android_serial") or e.get("serial") or "") for e in inv if e.get("alias") in aliases}
        if not args.spyder_owner or args.serial not in serials:
            raise SystemExit("A physical device must be reserved through spyder by --spyder-owner")
    base.adb_serial = args.serial
    kept = wake.silence()
    scratch = tempfile.mkdtemp(prefix="jevons-closed-app-")
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        lab, host_port, code = base.start_lab(args.lab, scratch, flags=("--wake-fcm", FCM_ITEM))
        wake.pair(args.port, host_port, code)
        wait_report(host_port, "the app registered its FCM address",
                    lambda r: r["enabled"] and "android" in r["senders"] and r["registered"] and r["platform"] == "android")
        print("PASS paired; the app gave the lab its FCM address", flush=True)
        alerts.wait_tag(True, "the open ask posts while the app is in front")
        if wake.listening():
            wake.toggle_listening("true")
            wake.wait_until("microphone service stopped", lambda: not wake.listening())
            wake.tap(base.wait_for("Done", lambda nodes: base.with_text(nodes, "Done")))
            base.expect_chat("after turning listening off")
        alerts.tell(lab, "answer walk")
        alerts.wait_tag(False, "the answer takes the alert down in front")
        sent = wake_report(host_port)["sent"]

        kill_closed()
        sent = woken_by(host_port, lab, "ask walk Sunday | Where after the kill?", True, "Where after the kill?",
                        "a new ask reaches a killed app", sent)
        alerts.shot("closed-01-asked")
        kill_closed()
        sent = woken_by(host_port, lab, "answer walk", False, "", "an answer elsewhere clears it on a killed app", sent)

        base.launch_from_launcher()
        base.expect_chat("before the swipe")
        kill_closed(swipe=True)
        sent = woken_by(host_port, lab, "ask walk Sunday | Where after the swipe?", True, "Where after the swipe?",
                        "a new ask reaches an app swiped away and killed", sent)
        alerts.shot("closed-02-swiped")
        print(f"PASS closed-app wake: {sent} wakes sent; shots in {SHOTS}", flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
        base.adb("reverse", "--remove-all", check=False)
        wake.unsilence(kept)


if __name__ == "__main__":
    main()
