# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Opening and closing a topic's card leaves every message where it was on the screen.

The owner, 2026-12-25, on the Fold: "Why does opening a card change the vertical scroll position of
the chat view slightly?" The chat is left part way up, a few points short of its end, and at its
end; at each, cards are opened and closed, one of them with a name of three lines, which makes the
strip above the chat taller. Every message still on screen is where it was, to the pixel.

On a private emulator, or a lab phone held in spyder (never the owner's device):
    uv run --no-project python -B scripts/android_card_scroll_journey.py --serial SERIAL
        --spyder-owner NAME --apk <lab apk> --port 17523 --shots <dir>
"""

import argparse
import json
import re
import subprocess
import tempfile
import time
from pathlib import Path

import android_resume_journey as base
from android_launch_journey import OWNERS
from android_send_journey import find_text
from topic_layout_journey import BADGES
from usage_trend_journey import screenshot, tap

SETTLE = 1.2
WITHIN = 1  # px: rows' heights are each rounded
LONG_NAME = "A topic with a name so long that two lines will not hold it and its chip has to take a third line in the strip"


def box(node):
    return tuple(map(int, re.findall(r"-?\d+", node.get("bounds"))))


def messages(found):
    """Top of each line of the conversation that is wholly inside the transcript, by its words."""
    _, top, _, bottom = box(base.with_description(found, "chatTranscript"))
    out = {}
    for node in found:
        words = node.get("text") or ""
        if re.search(r"Earlier (question|answer)|Riverside loop|Which walks", words):
            at = box(node)
            if at[1] >= top and at[3] <= bottom:
                out[words[:60]] = at[1]
    return out


def held(alias_owner, serial):
    out = subprocess.run(["spyder", "reservations"], capture_output=True, text=True, timeout=30).stdout
    aliases = {r["device"] for r in json.loads(out or "[]") if r.get("owner") == alias_owner}
    inventory = json.loads(Path.home().joinpath(".spyder/inventory.json").read_text())
    return serial in {str(e.get("android_serial") or e.get("serial") or "") for e in inventory if e.get("alias") in aliases}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--spyder-owner", default="", help="the spyder reservation holding a physical device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default="bin/jevons")
    parser.add_argument("--shots", required=True, type=Path)
    parser.add_argument("--only", choices=("mid-way", "near-end", "at-end"), help="one place to stand, not all three")
    args = parser.parse_args()
    if args.serial in OWNERS:
        raise SystemExit("Refusing to drive the owner's device")
    if not args.serial.startswith("emulator-") and not (args.spyder_owner and held(args.spyder_owner, args.serial)):
        raise SystemExit("A physical device must be a lab one, reserved through spyder by --spyder-owner")
    args.shots.mkdir(parents=True, exist_ok=True)
    base.adb_serial = args.serial
    base.adb("install", "-r", args.apk, timeout=180)
    moved = []
    with tempfile.TemporaryDirectory(prefix="jevons-card-scroll-") as scratch:
        lab, port, code = base.start_lab(args.lab, str(Path(scratch) / "lab"), env={"JEVONS_LAB_HISTORY": "8"})
        try:
            def find(words):
                return base.wait_for(words, lambda nodes: find_text(nodes, words))

            def shut():
                base.wait_for("the card shut", lambda nodes: True if nodes and find_text(nodes, "Close topic") is None else None)

            def chip(name):
                return next((n for n in reversed(base.nodes()) if (n.get("content-desc") or "").startswith(name + ": ")), None)

            def pick(name):
                """Taps a topic's chip, in the open list when the strip has no room for it."""
                there = chip(name)
                if there is None:
                    tap(find("More topics"))
                    find("Fewer topics")
                    there = chip(name)
                tap(there)

            base.pair(args.port, port, code)
            find("Lunch")
            if (close := find_text(base.nodes(), "Close topic")) is not None:
                tap(close)
                shut()
            lab.stdin.write("badges " + "|".join([*BADGES.replace("*", "").split("|")[:8], LONG_NAME]) + "\n")
            lab.stdin.flush()
            find("Solar")
            time.sleep(SETTLE)
            _, top, right, bottom = box(base.with_description(base.nodes(), "chatTranscript"))
            density = int(re.findall(r"\d+", base.shell("wm", "density").splitlines()[-1])[-1]) / 160

            def drag(distance):
                middle = (top + bottom) // 2
                base.shell("input", "swipe", str(right // 2), str(middle), str(right // 2), str(middle + int(distance)), "900")
                time.sleep(SETTLE)

            for stand, distance in (("mid-way", (bottom - top) * 0.45), ("near-end", 22 * density), ("at-end", 0)):
                if args.only and stand != args.only:
                    continue
                if (newest := find_text(base.nodes(), "Scroll to the newest message")) is not None:
                    tap(newest)
                    time.sleep(SETTLE)
                if distance:
                    drag(distance)
                found = base.nodes()
                before, edge = messages(found), box(base.with_description(found, "chatTranscript"))[1]
                assert before, f"{stand}: no message is on screen"
                if stand == "mid-way":
                    assert any((n.get("content-desc") or "").startswith("Scroll to the newest") for n in found), "away from the end"
                screenshot(args.shots / f"{stand}-1-before.png")

                def same(what, picture):
                    time.sleep(SETTLE)
                    found = base.nodes()
                    now, edged = messages(found), box(base.with_description(found, "chatTranscript"))[1]
                    screenshot(args.shots / f"{stand}-{picture}.png")
                    both = before.keys() & now.keys()
                    by = sorted({now[k] - before[k] for k in both})
                    ok = bool(both) and all(abs(d) <= WITHIN for d in by)
                    print("PASS" if ok else "FAIL", stand, what, f"moved by {by} px ({len(both)} lines compared; the chat's top edge by {edged - edge})", flush=True)
                    if not ok:
                        moved.append((stand, what, by))

                pick("Solar")
                find("Close topic")
                same("card opened", "2-open")
                tap(find("Close topic"))
                shut()
                same("card closed", "3-closed")
                # Its chip comes into the strip, which grows a line; the next stand opens Solar, and it shrinks.
                pick(LONG_NAME)
                find("Close topic")
                same("three-line topic opened", "4-three-line")
                tap(find("Close topic"))
                shut()
                same("three-line topic closed", "5-three-line-closed")
        except BaseException:
            screenshot(args.shots / "failure.png")
            raise
        finally:
            lab.terminate()
            lab.wait()
            base.shell("input", "keyevent", "KEYCODE_HOME", check=False)
    if moved:
        raise SystemExit(f"The chat moved: {moved}")
    print("Card scroll journey passed")


if __name__ == "__main__":
    main()
