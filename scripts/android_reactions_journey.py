# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a long press on a reply and a tap on 👍 puts 👍 on that reply (🎯T1458).

On a private emulator, with a lab build and the lab backend:
- the owner sends a message and the agent answers;
- a long press on the answer shows the rail of recent emoji;
- a tap on 👍 closes the rail, writes the reaction row on the device and shows 👍 under the
  answer, where the owner looks for it;
- a second long press opens the rail again, and 👍 again takes the reaction off;
- every tap on the rail leaves a line in the pad's log saying what it did (the owner, 19 Dec:
  "I tried to add a thumbs up reaction ... it didn't seem to appear after I tapped the emoji",
  and neither the device nor the service held a trace of the tap).

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-reactions-lab
"""

import argparse
import importlib.util
import json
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

THUMBS = "thumbs up"  # reactions.luau names the button by its emoji's name
ALL = "All emoji"
LONG_PRESS_MS = "900"


def rail_open(found):
    return any((n.get("content-desc") or "") == ALL or (n.get("text") or "") == ALL for n in found)


def thumbs(found):
    return [n for n in found if (n.get("content-desc") or "") == THUMBS or (n.get("text") or "") == "👍"]


def long_press(node):
    x, y = base.center(node)
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), LONG_PRESS_MS)


def reaction_rows(scratch, name):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / name)
    return sending.query(db, "SELECT message_id, emoji, at FROM reaction")


def reaction_log(scratch, name):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / name)
    lines = []
    for (line,) in sending.query(db, "SELECT line FROM pad_log ORDER BY at, pk"):
        try:
            e = json.loads(line)
        except ValueError:
            continue
        if isinstance(e, dict) and str(e.get("summary", "")).startswith("reaction"):
            lines.append(e["summary"])
    return lines


def open_rail(reply_words):
    found = base.wait_for("the agent's reply", lambda f: sending.find_text(f, reply_words))
    long_press(found)
    return base.wait_for("the rail after a long press", lambda f: f if rail_open(f) else None)


def tap_thumbs(found):
    # An element with no children is false, so the fallback is by None, not by truth.
    button = next((n for n in thumbs(found) if n.get("clickable") == "true"), None)
    if button is None:
        button = thumbs(found)[0]
    sending.tap(button)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    args = parser.parse_args()
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    out = Path(args.out) if args.out else None
    if out:
        out.mkdir(parents=True, exist_ok=True)

    def snap(name):
        if out:
            base.shell("screencap", "-p", "/sdcard/jevons-react.png")
            base.adb("pull", "/sdcard/jevons-react.png", str(out / f"{name}.png"))

    scratch = Path(tempfile.mkdtemp(prefix="jevons-reactions-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        sending.send("React to this answer, please")
        base.wait_for("the agent's reply", lambda f: sending.find_text(f, sending.AGENT_REPLY))
        time.sleep(2)  # the transcript settles to its end
        assert not thumbs(base.nodes()), "no reaction shows before the owner gives one"

        # 1. A long press shows the rail; a tap on 👍 closes it and 👍 is on the reply.
        found = open_rail(sending.AGENT_REPLY)
        snap("1-rail")
        print("PASS a long press shows the rail", flush=True)
        time.sleep(1.5)  # the finger has lifted and anything the layout does after it has run
        found = base.nodes()
        assert rail_open(found), "the rail stays after the finger that opened it lifts"
        tap_thumbs(found)
        marked = base.wait_for("👍 on the reply after the tap", lambda f: f if not rail_open(f) and thumbs(f) else None, timeout=10)
        snap("2-marked")
        rows = reaction_rows(scratch, "after-tap")
        assert any(emoji == "👍" for _, emoji, _ in rows), f"the device holds the reaction row: {rows}"
        print("PASS 👍 shows on the reply and the device holds the row", rows, flush=True)
        log = reaction_log(scratch, "log-after-tap")
        assert any("reaction: 👍" in line for line in log), f"the pad's log says what the tap did: {log}"
        print("PASS the pad's log says what the tap did", log[-1:], flush=True)

        # 2. A second long press opens the rail again; 👍 again takes the reaction off.
        time.sleep(1)
        found = open_rail(sending.AGENT_REPLY)
        print("PASS a second long press opens the rail again", flush=True)
        time.sleep(1.5)
        tap_thumbs(base.nodes())
        base.wait_for("👍 gone after the second tap", lambda f: f if not rail_open(f) and not thumbs(f) else None, timeout=10)
        rows = reaction_rows(scratch, "after-untap")
        assert any(emoji == "" for _, emoji, _ in rows), f"the device holds the reaction taken off: {rows}"
        snap("3-unmarked")
        print("PASS the same emoji again takes the reaction off", flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            print("reaction log:", reaction_log(scratch, "log-failed"), flush=True)
            snap("failed")
        except Exception as why:  # the failure itself is what matters
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Reactions journey passed")


if __name__ == "__main__":
    main()
