# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The open list of topics floats over the chat, on a private Android emulator (a Fold, both screens).

The owner: "The chat itself shouldn't move when I expand and collapse", and "I don't want the
collapse expand chevron to scroll up as I scroll up through the topics." The chat is left part way
up its conversation; then the list is opened, scrolled, shut by a tap beside it, by its arrow, by
picking a topic and by a tap on the composer, and kept through a restart of the app. After each,
every message on screen, the transcript, the bar and the composer are where they were, to the pixel.

    uv run --no-project scripts/lab_emulator.py -- uv run --no-project python -B \\
        scripts/android_topic_list_journey.py --apk <lab apk> --shots <dir>
"""

import argparse
import os
from pathlib import Path
import re
import tempfile
import time

import android_resume_journey as base
from android_send_journey import find_text
from topic_layout_journey import BADGES
from usage_trend_journey import screenshot, tap

SETTLE = 1.2
LINES = 40


def box(node):
    return tuple(map(int, re.findall(r"-?\d+", node.get("bounds"))))


def layout():
    """Where the chat's parts are: the numbered lines of the reply, the composer."""
    found = {}
    for node in base.nodes():
        for words in (node.get("text", ""), node.get("content-desc", "")):
            line = re.match(r"Line (\d+) of the walk", words)
            if line:
                found["line " + line[1]] = box(node)
            elif words in ("chat.draft", "chatTranscript"):
                found[words] = box(node)
    assert sum(k.startswith("line") for k in found) >= 3, f"too little of the conversation is on screen: {found}"
    return found


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--lab", default="bin/jevons")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--shots", required=True, type=Path)
    parser.add_argument("--port", type=int, default=17523)
    args = parser.parse_args()
    args.shots.mkdir(parents=True, exist_ok=True)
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

            def gone(words):
                base.wait_for("no " + words, lambda nodes: True if nodes and find_text(nodes, words) is None else None)

            def control(line):
                lab.stdin.write(line + "\n")
                lab.stdin.flush()

            def shot(name):
                screenshot(args.shots / f"{name}.png")

            def drag(x, y, to):
                base.shell("input", "swipe", str(x), str(y), str(x), str(to), "600")
                time.sleep(SETTLE)

            base.pair(args.port, port, code)
            find("Lunch")
            if (close := find_text(base.nodes(), "Close topic")) is not None:
                tap(close)
            reply = Path(scratch) / "reply.md"
            reply.write_text("\n\n".join(f"Line {i} of the walk." for i in range(1, LINES + 1)))
            control(f"say {reply}")
            # (More than either screen has room for, so the list scrolls on both.)
            control("badges " + "|".join([BADGES] * 3))
            find("Solar")
            for size, surface, mode, night in (("unfold", "inner", "light", "no"), ("fold", "cover", "dark", "yes")):
                base.adb("emu", size)
                base.shell("cmd", "uimode", "night", night)
                time.sleep(2 * SETTLE)
                find("Line ")
                name = f"{surface}-{mode}"
                draft = box(find("chat.draft"))
                middle = (draft[0] + draft[2]) // 2
                drag(middle, draft[1] // 2, draft[1] // 2 + 500)
                before, arrow = layout(), box(find("More topics"))
                shot(name + "-1-collapsed")

                def same(what):
                    time.sleep(SETTLE)
                    now = layout()
                    assert now == before, f"{name}: {what} moved the chat: {before} then {now}"
                    print("PASS", name, what, "- the chat did not move", flush=True)

                tap(find("More topics"))
                open_arrow = box(find("Fewer topics"))
                same("opening the list")
                shot(name + "-2-expanded")
                line = next(k for k in sorted(before) if k.startswith("line"))
                print(f"{name}: {line} y {before[line][1]} shut, {layout()[line][1]} open; arrow {arrow} shut, {open_arrow} open", flush=True)
                # (A pixel: a chip's three heights are each rounded, the arrow's column once.)
                assert all(abs(a - b) <= 1 for a, b in zip(open_arrow, arrow)), f"the arrow moved: {arrow} then {open_arrow}"

                panel = box(find("over/topics.strip"))
                assert panel[3] < draft[1], f"the list {panel} covers the composer {draft}"
                assert panel[2] <= arrow[0], f"the topics {panel} run under the arrow {arrow}"
                def chips():
                    return [box(n) for n in base.nodes() if n.get("content-desc", "").startswith("Solar: ")]

                unscrolled = chips()
                drag((panel[0] + panel[2]) // 2, panel[3] - 40, panel[3] - 340)
                assert chips() != unscrolled, "the list did not scroll"
                after = box(find("Fewer topics"))
                print(f"{name}: arrow {after} with the list scrolled; list {panel}, composer {draft}", flush=True)
                assert after == open_arrow, f"the arrow scrolled: {open_arrow} then {after}"
                shot(name + "-3-scrolled")
                same("scrolling the list")

                # Beside it, on top of a message: only the list goes.
                base.shell("input", "tap", str(middle), str(before["chatTranscript"][3] - 30))
                gone("Fewer topics")
                same("a tap beside the list")
                tap(find("More topics"))
                tap(find("Fewer topics"))
                gone("Fewer topics")
                same("the arrow")
                tap(find("More topics"))
                find("Fewer topics")
                # (The bar's own copy of a chip, where it has one, is first in the dump.)
                tap([n for n in base.nodes() if n.get("content-desc", "").startswith("Focus: ")][-1])
                gone("Fewer topics")
                find("Close topic")
                shot(name + "-4-picked")
                same("picking a topic")
                tap(find("Close topic"))
                gone("Close topic")
                same("closing its card")
            # Kept through a restart (view_state), and a tap on the composer shuts it and types.
            tap(find("More topics"))
            find("Fewer topics")
            time.sleep(2 * SETTLE)
            base.shell("am", "force-stop", base.PACKAGE)
            base.shell("am", "start", "-n", base.ACTIVITY)
            find("Fewer topics")
            shot("cover-dark-5-restarted")
            print("PASS the list is still open after a restart", flush=True)
            tap(find("chat.draft"))
            gone("Fewer topics")
            base.shell("input", "text", "typed")
            find("typed")
            print("PASS a tap on the composer shuts the list and types", flush=True)
        except BaseException:
            shot("failure")
            raise
        finally:
            lab.terminate()
            lab.wait()


if __name__ == "__main__":
    main()
