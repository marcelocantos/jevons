# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The app's data is wiped and it pairs again, as after losing or replacing the device.

What the owner wrote and T3 had not taken, what T3 refused, and a setting come
back, though the service restarted as the data went (docs/sqlpipe-model.md,
"What a device says is ephemeral"). Private emulator only:
    make android-wiped-lab
"""

import argparse
import json
import os
import subprocess
import time
from pathlib import Path

import android_early_tap as tap
import android_resume_journey as base

WAITING = "Meet at the river"
REFUSED = "Bring the blue kite"


class Lab:
    """TestWipedPadLab: a whole service with a stand-in for T3."""

    def __init__(self, binary):
        self.proc = subprocess.Popen([Path(binary).resolve(), "-test.run=^TestWipedPadLab$"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                     text=True, env=dict(os.environ, JEVONS_WIPED_LAB="1"),
                                     cwd="internal/service")  # (where its test data is)
        ready = self.proc.stdout.readline()
        assert ready.startswith("READY http://127.0.0.1:"), ready
        self.port = int(ready.rsplit(":", 1)[1])

    def __call__(self, line):
        self.proc.stdin.write(line + "\n")
        self.proc.stdin.flush()
        return json.loads(self.proc.stdout.readline())

    def close(self):
        self.proc.stdin.close()
        said = self.proc.stdout.read()
        assert self.proc.wait(timeout=20) == 0, "the lab service failed: " + said


def until(what, holds, timeout=45):
    deadline = time.monotonic() + timeout
    while not (value := holds()):
        assert time.monotonic() < deadline, f"{what}: not within {timeout} s; on screen: {base.visible_text(base.nodes())}"
        time.sleep(0.5)
    return value


def press(node):
    base.shell("input", "tap", *map(str, base.center(node)))


def labelled(wanted):
    return lambda found: next((n for n in found if wanted in (n.get("text"), n.get("content-desc"))), None)


def pair(lab, port):
    base.clear_for_pairing()
    base.adb("reverse", f"tcp:{port}", f"tcp:{lab.port}")
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    paired = lab("allow")
    base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, lab("code"))
    until("the app pairs", lambda: lab("allow") > paired, 90)
    until("the composer takes input", lambda: next((True for n in [tap.composer(base.nodes())] if n is not None and n.get("enabled") == "true"), False), 90)


def say(words):
    press(until("the composer", lambda: tap.composer(base.nodes()) is not None and [tap.composer(base.nodes())])[0])
    base.shell("input", "text", words.replace(" ", "%s"))
    press(base.wait_for("Send", labelled("Send")))


def hand():
    """Whether Settings says left-handed, leaving Settings open."""
    press(base.wait_for("Settings", labelled("Settings")))
    press(base.wait_for("Layout", labelled("Layout")))
    return base.wait_for("the hand switch", left_handed)


def left_handed(found):
    """The switch on the row that says Left-handed."""
    label = labelled("Left-handed")(found)
    if label is None:
        return None
    if label.get("checkable") == "true":
        return label
    y = base.center(label)[1]
    return next((n for n in found if n.get("checkable") == "true" and abs(base.center(n)[1] - y) < 60), None)


def shot(folder, name):
    if folder:
        raw = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, check=True, timeout=60).stdout
        Path(folder, f"android-wiped-{name}.png").write_bytes(raw[raw.index(b"\x89PNG"):])  # (a folding emulator warns first)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default="bin/hub-lab")
    parser.add_argument("--shots", help="a folder for pictures of the screen")
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb_serial = args.serial
    base.adb("install", "-r", args.apk, timeout=180)
    lab = Lab(args.lab)
    try:
        pair(lab, args.port)
        press(hand())
        until("the service has the setting", lambda: any(r.startswith("setting left_handed") and '\\"true\\"' not in r and '"true"' in r for r in lab("status")["remembered"]))
        base.shell("input", "keyevent", "KEYCODE_BACK")
        lab("t3 refuse")
        say(REFUSED)
        base.wait_for("the refusal", lambda f: any("Not sent" in t for t in base.visible_text(f)) or None)
        lab("t3 down")
        say(WAITING)
        until("the service has the words", lambda: WAITING in lab("status")["kept"])
        shot(args.shots, "before")
        # The data and the process that held a copy of it go together.
        base.shell("am", "force-stop", base.PACKAGE)
        lab("restart")
        pair(lab, args.port)
        base.wait_for("what T3 has not taken", lambda f: any(WAITING in t for t in base.visible_text(f)) or None)
        base.wait_for("what T3 refused, still not sent", lambda f: (any(REFUSED in t for t in base.visible_text(f)) and any("Not sent" in t for t in base.visible_text(f))) or None)
        shot(args.shots, "after")
        assert not any(WAITING in m for m in lab("status")["sent"])
        print("PASS both messages are on screen after the wipe", flush=True)
        lab("t3 up")
        found = base.nodes()
        buttons = [n for n in found if "Send again" in (n.get("text") or n.get("content-desc") or "")]
        assert len(buttons) == 2, base.visible_text(found)
        assert not any(WAITING in m for m in lab("status")["sent"])
        press(max(buttons, key=lambda n: base.center(n)[1]))
        until("T3 has it", lambda: any(WAITING in m for m in lab("status")["sent"]))
        time.sleep(5)
        assert sum(WAITING in m for m in lab("status")["sent"]) == 1, lab("status")["sent"]
        until("it is shown once", lambda: sum(WAITING in t for t in base.visible_text(base.nodes())) == 1)
        shot(args.shots, "landed")
        print("PASS T3 took the waiting message once, and it is shown once", flush=True)
        assert hand().get("checked") == "true", "left-handed did not come back"
        shot(args.shots, "settings")
        print("PASS the setting came back", flush=True)
    finally:
        lab.close()
    print("Wiped journey passed")


if __name__ == "__main__":
    main()
