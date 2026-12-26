# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Opening the "N snoozed" list scrolls the topic strip to it. Use only disposable labs.

The open list floats over the chat, as tall as its rows or the room there is; the snoozed topics
follow the topics. Tapping "N snoozed" must bring them into view, with the header at the top when they
overflow and the end of the list at the bottom when they fit, and closing the list must not move
the view.
"""

import argparse
import os
from pathlib import Path
import re
import tempfile
import time

import android_resume_journey as base
from android_send_journey import find_text
from ios_composer_journey import Journey
from usage_trend_journey import screenshot, tap

# Few enough chips that the "N snoozed" button is on the first two rows of the strip, folded or not.
CHIPS = ("Solar", "Home model", "Faster", "Tarnby at work", "Big rocks", "Focus", "storetool", "Topic bar", "Game A", "Log gaps")
SLEEPERS = ("Maps", "Notices", "Settings", "Safe data", "sqlpipe", "Voice gaps")
SETTLE = 1.2


def setup(control, count, chips):
    """`chips` topics are awake; `count` more are asleep. Returns the ids of the snoozed rows."""
    control("badges " + "|".join(CHIPS[:chips] + SLEEPERS[:count]))
    for i in range(chips, chips + count):
        control(f"snooze label-{i}")
    return [f"topics.snoozed.row.label-{i}" for i in range(chips, chips + count)]


def inside(box, strip, what):
    """Wholly in the strip's window: the owner can read it without scrolling."""
    left, top, right, bottom = box
    assert strip[1] - 1 <= top and bottom <= strip[3] + 1, f"{what} is outside the strip: {box} in {strip}"


def check_opened(strip, header, rows, closed_header, count, what):
    """What the strip shows after the list is opened (boxes are (left, top, right, bottom))."""
    assert rows, f"{what}: no snoozed topic is in the tree"
    first = rows[0]
    inside(first, strip, what + ": the first snoozed topic")
    top_room = header[1] - strip[1]
    print(what, "strip", strip, "header", header, "first", first, "was at", closed_header, flush=True)
    assert header[3] > strip[1] - 1, f"{what}: the header is scrolled out of the strip"
    visible = [w for w in rows if strip[1] - 1 <= w[1] and w[3] <= strip[3] + 1]
    assert visible, f"{what}: none of the snoozed topics is in the strip"
    if rows[-1][3] > strip[3] + 1:
        # They overflow the strip: the header is at the top.
        assert top_room <= (strip[3] - strip[1]) / 2, f"{what}: the header is not at the top ({top_room} below it)"
    else:
        # They fit: the last one is the bottom of the view.
        inside(rows[-1], strip, what + ": the last snoozed topic")


def android(args):
    base.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Use lab_emulator.py")
    base.adb("install", "-r", args.apk, timeout=180)
    base.shell("settings", "put", "global", "heads_up_notifications_enabled", "0")
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
        lab, port, code = base.start_lab(args.lab, str(Path(scratch) / "lab"))
        try:
            def find(words):
                return base.wait_for(words, lambda nodes: find_text(nodes, words))

            def box(node):
                return tuple(map(int, re.findall(r"-?\d+", node.get("bounds"))))

            def control(line):
                lab.stdin.write(line + "\n")
                lab.stdin.flush()

            def maybe(words):
                return find_text(base.nodes(), words)

            base.pair(args.port, port, code)
            asleep = setup(control, args.snoozed, 4)
            find(f"{args.snoozed} snoozed")
            for size in ("unfold", "fold"):
                base.adb("emu", size)
                time.sleep(SETTLE)
                if (more := maybe("More topics")) is not None:
                    tap(more)
                    time.sleep(SETTLE)
                if (open_list := maybe(f"{args.snoozed} snoozed ▴")) is not None:
                    tap(open_list)
                    time.sleep(SETTLE)
                header = find(f"{args.snoozed} snoozed")
                closed = box(header)
                screenshot(args.shots / f"android-{size}-{args.snoozed}-closed.png")
                tap(header)
                time.sleep(SETTLE)
                find("▴")
                screenshot(args.shots / f"android-{size}-{args.snoozed}-open.png")
                strip = box(find("over/topics.strip"))
                rows = [box(row) for row in (maybe(name) for name in asleep) if row is not None]
                check_opened(strip, box(find("▴")), rows, closed, args.snoozed, f"android {size}")
                tap(find("▴"))
                time.sleep(SETTLE)
                screenshot(args.shots / f"android-{size}-{args.snoozed}-shut.png")
        except BaseException:
            screenshot(args.shots / "android-failure.png")
            raise
        finally:
            lab.terminate()
            lab.wait()


def ios(args):
    with tempfile.TemporaryDirectory(dir=args.shots) as scratch:
        j = Journey(args, Path(scratch))
        try:
            j.boot()
            code = j.serve()
            def launch():
                try:
                    j.launch(code)
                    return True
                except SystemExit as err:
                    if "No such process" not in str(err):
                        raise
                    # SpringBoard can still be restarting after the agent install.
                    j.cli("io", "button", "HOME", check=False)
                    return False

            j.until("the lab app launches", launch, timeout=55)
            if not args.topic_scroll:
                j.ready()

            def find(words):
                return j.until(words, lambda: next((e for e in j.elements()
                    if any(words in v for v in j.words(e))), None), timeout=60 if args.topic_scroll else 25)

            def maybe(words):
                return next((e for e in j.elements() if any(words in v for v in j.words(e))), None)

            def box(e):
                r = e.get("rect") or e["coordinates"]
                return r["x"], r["y"], r["x"] + r["width"], r["y"] + r["height"]

            if args.topic_scroll:
                # Start on a live chip. Its press gesture must let the list
                # scroll, and lifting the finger must not open a topic.
                chip_count = 132
                j.control("badges " + "|".join(f"Scroll topic {i:03d}" for i in range(chip_count)))
                find("Scroll topic 000")
                j.tap(find("More topics"))
                arrow = box(find("Fewer topics"))

                def chip_rows():
                    rows = {}
                    for element in j.elements():
                        row = next((m for word in j.words(element)
                                    if (m := re.fullmatch(r"over/topics\.row\.(\d+)", word))), None)
                        if row is not None and any(word.startswith("Scroll topic ") for word in j.words(element)):
                            rect = box(element)
                            if rect[3] > rect[1]:
                                rows.setdefault(int(row[1]), rect)
                    return rows

                before = j.until("the third topic row is drawn", lambda: rows if 3 in (rows := chip_rows()) else None)
                left, top, right, bottom = before[3]
                x, y = round((left + right) / 2), round((top + bottom) / 2)
                end = round((arrow[1] + arrow[3]) / 2)
                composer = box(j.box())
                last_chip = maybe(f"Scroll topic {chip_count - 1:03d}")
                assert last_chip is None or box(last_chip)[3] > composer[3] + bottom - top, "the fixture fits without scrolling"
                assert y - end >= bottom - top, f"topic rows are too close for a swipe: {before}"
                j.cli("io", "drag", f"{x},{y},{x},{end}")

                def scrolled():
                    after = chip_rows()
                    return after if any(i in before and before[i][1] - rect[1] >= (bottom - top) / 2
                                        for i, rect in after.items()) else None

                after = j.until("dragging a chip scrolls the open topic list", scrolled)
                print("PASS iOS topic list scrolls when a drag starts on a chip", flush=True)
                assert maybe("Fewer topics") is not None, "the drag folded the topic list"
                assert maybe("Close topic") is None, "the drag opened a topic"
                left, top, right, bottom = next(rect for rect in after.values() if end <= rect[1] <= y)
                j.cli("io", "tap", f"{round((left + right) / 2)},{round((top + bottom) / 2)}")
                find("Close topic")
                print("PASS a drag on an iOS topic chip scrolls the list and a subsequent tap opens a topic", flush=True)
                return

            asleep = setup(j.control, args.snoozed, 10)
            for orientation in ("portrait", "landscape"):
                j.cli("device", "orientation", "set", orientation)
                if (more := maybe("More topics")) is not None:
                    j.tap(more)
                    time.sleep(SETTLE)
                header = find(f"{args.snoozed} snoozed")
                closed = box(header)
                j.shot(f"ios-{orientation}-{args.snoozed}-closed")
                j.tap(header)
                time.sleep(SETTLE)
                j.shot(f"ios-{orientation}-{args.snoozed}-open")
                strip = box(find("over/topics.strip"))
                rows = [box(row) for row in (maybe(name) for name in asleep) if row is not None]
                check_opened(strip, box(find("Hide snoozed topics")), rows, closed, args.snoozed, f"ios {orientation}")
                j.tap(find("Hide snoozed topics"))
                time.sleep(SETTLE)
        except BaseException:
            if j.udid:
                j.shot("failure")
            raise
        finally:
            j.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--lab", default="bin/jevons")
    parser.add_argument("--shots", required=True, type=Path)
    parser.add_argument("--apk")
    parser.add_argument("--app")
    parser.add_argument("--snoozed", type=int, default=5)
    parser.add_argument("--topic-scroll", action="store_true")
    parser.add_argument("--port", type=int, default=17509)
    parser.add_argument("--device", default="iPad Pro (12.9-inch) (6th generation)")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    args = parser.parse_args()
    args.shots.mkdir(parents=True, exist_ok=True)
    ios(args) if args.app else android(args)
