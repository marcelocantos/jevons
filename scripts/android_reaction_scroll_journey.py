# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a reaction never moves the conversation (2026-12-19).

The owner, on the Fold: a tap on 👍 under the Overseer's latest reply "jumped up several screens,
as if I had swiped hard". The scroll rules (a62fa9671, settleTarget): at the end, stay at the end;
scrolled up, the message being read keeps its place. A reaction is a change to one message and
must keep both.

On a private emulator, with a lab build and the lab backend seeded with a long conversation
(JEVONS_LAB_HISTORY): the owner sends a message and the agent answers. Then
- at the end: a long press on the answer and a tap on 👍; the answer stays where it was, at the
  end, give or take the reaction's own room;
- scrolled up a screen: a long press on an earlier answer and a tap on 👍; that answer's first
  line stays where it was.
Positions are the answer's text bounds, read before and after from the screen's own layout.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-reaction-scroll-lab
"""

import argparse
import importlib.util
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
reacting = load("android_reactions_journey")
# One set of helpers, so the device chosen below is the one every step drives.
reacting.base, reacting.sending, sending.base = base, sending, base

HISTORY = 12
# A reaction may take its own room under the answer, never more: the emoji's line.
ROOM = 140
# Scrolled up, the answer under the finger keeps its place to within a few pixels.
STILL = 12
BOUNDS = re.compile(r"\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]")


def top_of(node):
    found = BOUNDS.match(node.get("bounds", ""))
    if not found:
        raise AssertionError(f"no bounds on {node}")
    return int(found.group(2)), int(found.group(4))


def where(words):
    node = sending.find_text(base.nodes(), words)
    if node is None:
        return None
    return top_of(node)


def react(words):
    reacting.open_rail(words)
    time.sleep(1.5)  # the finger has lifted
    reacting.tap_thumbs(base.nodes())
    base.wait_for("👍 after the tap", lambda f: f if not reacting.rail_open(f) and reacting.thumbs(f) else None, timeout=10)
    time.sleep(2)  # anything the layout and the next read do after it has run


def hide_keyboard():
    """Puts the keyboard away if it is up (a device with one keeps it up after a send): the long press
    that opens the reactions puts it away too, which moves the end of the transcript by itself."""
    if "mInputShown=true" in base.shell("dumpsys", "input_method"):
        base.shell("input", "keyevent", "KEYCODE_BACK")
        time.sleep(2)


def screen_height():
    out = base.shell("wm", "size")
    found = re.search(r"(\d+)x(\d+)", out)
    return int(found.group(2)) if found else 2000


def measure(binary, name):
    """The two reactions on a fresh lab backend; what moved, as failures, empty when nothing did."""
    scratch = Path(tempfile.mkdtemp(prefix="jevons-reaction-scroll-"))
    lab = None
    failures = []
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(binary, str(scratch / "lab"), env={"JEVONS_LAB_HISTORY": str(HISTORY)})
            try:
                base.pair(PORT[0], host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        sending.send("React to this answer, please")
        base.wait_for("the agent's reply", lambda f: sending.find_text(f, sending.AGENT_REPLY))
        time.sleep(3)  # the transcript settles to its end
        hide_keyboard()

        # 1. At the end: the answer stays at the end.
        before = where(sending.AGENT_REPLY)
        react(sending.AGENT_REPLY)
        after = where(sending.AGENT_REPLY)
        print(f"{name}, at the end: the answer's text at {before} before, {after} after", flush=True)
        if after is None:
            failures.append(f"at the end: the answer left the screen after 👍 (it was at {before})")
        elif abs(after[0] - before[0]) > ROOM:
            failures.append(f"at the end: the answer moved {after[0] - before[0]} px after 👍 (at most {ROOM})")

        # 2. Scrolled up a screen: the earlier answer under the finger keeps its place.
        height = screen_height()
        base.shell("input", "swipe", "500", str(height // 3), "500", str(height * 3 // 4), "600")
        time.sleep(2)
        found = base.nodes()
        earlier = next((t for t in base.visible_text(found) if t.startswith("Earlier answer") and "first paragraph" in t), None)
        if earlier is None:
            failures.append(f"scrolled up: no earlier answer on screen: {base.visible_text(found)[:12]}")
        else:
            words = earlier[:30]
            before = where(words)
            react(words)
            after = where(words)
            print(f"{name}, scrolled up: {words!r} at {before} before, {after} after", flush=True)
            if after is None:
                failures.append(f"scrolled up: {words!r} left the screen after 👍 (it was at {before})")
            elif abs(after[0] - before[0]) > STILL:
                failures.append(f"scrolled up: {words!r} moved {after[0] - before[0]} px after 👍 (at most {STILL})")
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    return failures


PORT = [0]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--compare", help="an older lab backend binary (it serves its own bundle), measured first")
    args = parser.parse_args()
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    PORT[0] = args.port
    base.adb("install", "-r", args.apk, timeout=180)
    if args.compare:
        earlier = measure(args.compare, "before")
        print("before: " + ("; ".join(earlier) if earlier else "nothing moved"), flush=True)
    failures = measure(args.lab, "this build")
    if failures:
        raise SystemExit("Reaction scroll journey failed:\n" + "\n".join(failures))
    print("PASS a reaction moves nothing, at the end or scrolled up", flush=True)
    print("Reaction scroll journey passed")


if __name__ == "__main__":
    main()
