# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The chat follows the window's insets, on a private Android emulator (a Fold, open and folded).

The owner: with Jevons open, switching Android between light and dark could leave the message
box below the bottom of the screen, and switching back did not repair it. The chat is a window
of its own, sized and placed from the activity's insets when it is built; an activity recreated
by the change builds it before the new bars' sizes have arrived, and nothing placed it again.

This journey makes every kind of change to the bars and the configuration while the chat is open
with a draft typed, the message box focused and the keyboard up: light/dark, font size, display
size, rotation, fold and unfold, a different window size. After each change, and after each
change back, it requires: the message box is on screen and between the system bars (or above the
keyboard when it is up), it holds the draft, it has the focus, and the keyboard is up again when
it was. The only device used is the isolated emulator.

Run through scripts/lab_emulator.py: make android-layout-lab
"""

import argparse
import os
import re
import sys
import tempfile
import time
from pathlib import Path

import android_resume_journey as j
from usage_trend_journey import screenshot

DRAFT = "layoutdraft"
SETTLE = 12.0


def composer(found=None):
    found = j.nodes() if found is None else found
    return next((n for n in found if n.get("content-desc") == "chat.draft"), None)


def rect(text):
    return tuple(int(v) for v in re.findall(r"-?\d+", text))


def bounds(node):
    return rect(node.get("bounds"))


def sheet_area():
    """The room the chat's window has, as the system laid it out: [left, top, right, bottom]."""
    out = j.shell("dumpsys", "window", "windows", check=False)
    for block in re.split(r"\n  Window #", out):
        if "com.canticode.jevons" in block and "ty=APPLICATION" in block:
            found = re.search(r"Frames: parent=(\[[^ ]*\]\[[^ ]*\])", block)
            if found:
                return rect(found.group(1))
    raise AssertionError("the chat's window is not on screen")


def keyboard_up():
    out = j.shell("dumpsys", "input_method", check=False)
    found = re.search(r"mInputShown=(true|false)", out)
    return bool(found) and found.group(1) == "true"


def looks_right(expect_keyboard):
    """Why the chat is laid out wrongly now, or None."""
    field = composer()
    if field is None:
        return "the message box is not on screen"
    left, top, right, bottom = bounds(field)
    area_left, area_top, area_right, area_bottom = sheet_area()
    if bottom > area_bottom or top < area_top or left < area_left or right > area_right:
        return (f"the message box {bounds(field)} is outside the room between the system bars"
                f" and the keyboard {(area_left, area_top, area_right, area_bottom)}")
    if field.get("text") != DRAFT:
        return f"the draft is {field.get('text')!r}, not {DRAFT!r}"
    if field.get("focused") != "true":
        return "the message box lost the focus"
    if expect_keyboard and not keyboard_up():
        return "the keyboard did not come back"
    return None


def settled(what, expect_keyboard, out):
    """Waits for the change to settle, then requires the chat to be right and to stay right."""
    deadline = time.monotonic() + SETTLE
    time.sleep(1.5)
    wrong = looks_right(expect_keyboard)
    while wrong and time.monotonic() < deadline:
        time.sleep(1)
        wrong = looks_right(expect_keyboard)
    if not wrong:
        time.sleep(1.5)
        wrong = looks_right(expect_keyboard)
    name = re.sub(r"[^a-z0-9]+", "-", what.lower()).strip("-")
    screenshot(out / f"{name}.png")
    assert wrong is None, wrong
    print(f"PASS {what}", flush=True)


def type_draft():
    for attempt in range(3):
        field = j.wait_for("the message box", composer)
        x, y = j.center(field)
        j.shell("input", "tap", str(x), str(y))
        time.sleep(1)
        # Whatever an earlier run left in the box.
        j.shell("input", "keyevent", "KEYCODE_MOVE_END", *["KEYCODE_DEL"] * 80)
        j.shell("input", "text", DRAFT)
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and not (keyboard_up() and (f := composer()) is not None and f.get("text") == DRAFT):
            time.sleep(0.5)
        # A tap that landed while the window was still settling is tried again.
        if keyboard_up():
            return
        j.restore_precondition()
    raise AssertionError("the keyboard did not come up for the message box")


# Each change: its name, what it does, and what puts it back.
def changes(start):
    fold = ("folded", lambda: j.adb("emu", "fold"), lambda: j.adb("emu", "unfold"))
    unfold = ("unfolded", lambda: j.adb("emu", "unfold"), lambda: j.adb("emu", "fold"))
    return [
        ("light to dark", lambda: j.shell("cmd", "uimode", "night", "yes"), lambda: j.shell("cmd", "uimode", "night", "no")),
        ("larger font", lambda: j.shell("settings", "put", "system", "font_scale", "1.5"),
         lambda: j.shell("settings", "put", "system", "font_scale", "1.0")),
        ("larger display size", lambda: j.shell("wm", "density", "520"), lambda: j.shell("wm", "density", "reset")),
        ("rotated", lambda: (j.shell("settings", "put", "system", "accelerometer_rotation", "0"),
                             j.shell("settings", "put", "system", "user_rotation", "1")),
         lambda: j.shell("settings", "put", "system", "user_rotation", "0")),
        ("a smaller window", lambda: j.shell("wm", "size", "900x1600"), lambda: j.shell("wm", "size", "reset")),
        unfold if start == "folded" else fold,
    ]


def scrolled_texts(name):
    """What the scroll view named `name` shows now: the texts of the nodes inside it."""
    found = j.nodes()
    area = next((n for n in found if n.get("content-desc") == name), None)
    if area is None:
        return None
    left, top, right, bottom = bounds(area)
    seen = []
    for n in found:
        text = n.get("text")
        if text and n.get("class", "").endswith("TextView"):
            l, t, r, b = bounds(n)
            if l >= left and r <= right and t >= top and b <= bottom:
                seen.append(text)
    return seen


def scroll_survives(out, name, finger_up, snooze=False):
    """A scroll view of the chat scrolled away from its start is where it was after light/dark and back."""
    j.restore_precondition()
    # Large type on a short window makes the lab conversation longer than the screen.
    j.shell("settings", "put", "system", "font_scale", "1.5")
    j.shell("wm", "size", "1080x1300")
    time.sleep(3)
    j.expect_chat("at large type")
    if snooze:
        # The ask's card, if it is up, lies over the transcript and takes its swipes: put it aside.
        card = j.with_text(j.nodes(), "Snooze")
        if card is not None:
            x, y = j.center(card)
            j.shell("input", "tap", str(x), str(y))
            def one_hour(found):
                return next((n for n in found if n.get("content-desc", "").startswith("One hour,")), None)

            x, y = j.center(j.wait_for("the snooze choices", one_hour))
            j.shell("input", "tap", str(x), str(y))
            time.sleep(2)
    area = j.wait_for(name + " on screen", lambda found: next((n for n in found if n.get("content-desc") == name), None))
    left, top, right, bottom = bounds(area)
    x = (left + right) // 2
    at_end = scrolled_texts(name)
    for _ in range(3):
        a, b = top + (bottom - top) // 4, bottom - (bottom - top) // 4
        j.shell("input", "swipe", str(x), str(b if finger_up else a), str(x), str(a if finger_up else b), "200")
        time.sleep(0.5)
    time.sleep(1)
    before = scrolled_texts(name)
    assert before, f"nothing in {name}"
    assert before != at_end, (f"{name} did not scroll (it fits the screen), so this proves"
                              f" nothing: {at_end}")
    j.shell("cmd", "uimode", "night", "yes")
    time.sleep(4)
    j.expect_chat("after light to dark at large type")
    time.sleep(1.5)
    after = scrolled_texts(name)
    screenshot(out / f"scrolled-{name}-after-dark.png")
    j.shell("cmd", "uimode", "night", "no")
    time.sleep(4)
    j.expect_chat("after dark to light at large type")
    time.sleep(1.5)
    back = scrolled_texts(name)
    j.shell("settings", "put", "system", "font_scale", "1.0")
    j.shell("wm", "size", "reset")
    assert after == before, f"{name} moved with light/dark: {before} became {after}"
    assert back == before, f"{name} moved with light/dark and back: {before} became {back}"
    print(f"PASS {name}, scrolled, stays where it was through light/dark and back", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(j.ROOT / "bin" / "jevons"))
    parser.add_argument("--out", type=Path, default=j.ROOT / "build" / "layout-journey")
    parser.add_argument("--start", default="open", choices=("open", "folded"), help="the fold's state at the start")
    parser.add_argument("--only", default="", help="only the change with this name, e.g. 'light to dark', or 'scroll'")
    args = parser.parse_args()
    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run this journey through scripts/lab_emulator.py")
    args.out.mkdir(parents=True, exist_ok=True)
    j.adb("install", "-r", args.apk, timeout=180)
    j.shell("settings", "put", "secure", "show_ime_with_hard_keyboard", "1")
    failures = []
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
        lab, host_port, code = j.start_lab(args.lab, scratch)
        try:
            j.pair(args.port, host_port, code)
            if args.start == "folded":
                j.adb("emu", "fold")
                time.sleep(4)
            try:
                if args.only == "scroll":
                    for view, up, snooze in (("topics.card.scroll", True, False), ("chatTranscript", False, True)):
                        try:
                            scroll_survives(args.out, view, up, snooze)
                        except AssertionError as failed:
                            print(f"FAIL scroll {view}: {failed}", flush=True)
                            failures.append("scroll " + view)
                for name, make, undo in changes(args.start):
                    if args.only and args.only != name or args.only == "scroll":
                        continue
                    for keyboard in (True, False):
                        mode = "keyboard up" if keyboard else "keyboard down"
                        try:
                            j.restore_precondition()
                            type_draft()
                            if not keyboard:
                                j.shell("input", "keyevent", "KEYCODE_BACK")
                                time.sleep(1.5)
                                assert not keyboard_up(), "Back did not close the keyboard"
                            make()
                            settled(f"{args.start} {name} {mode}", keyboard, args.out)
                            undo()
                            settled(f"{args.start} {name} back {mode}", keyboard, args.out)
                        except AssertionError as failed:
                            print(f"FAIL {args.start} {name} {mode}: {failed}", flush=True)
                            failures.append(f"{name} ({mode})")
                            screenshot(args.out / f"failed-{name.replace(' ', '-')}-{mode.replace(' ', '-')}.png")
                            undo()
                            time.sleep(2)
            finally:
                # The emulator is thrown away after, but leave nothing set for a second run on it.
                j.shell("cmd", "uimode", "night", "auto", check=False)
                j.shell("settings", "put", "system", "font_scale", "1.0", check=False)
                j.shell("wm", "density", "reset", check=False)
                j.shell("wm", "size", "reset", check=False)
                j.shell("settings", "put", "system", "user_rotation", "0", check=False)
                j.shell("settings", "put", "system", "accelerometer_rotation", "1", check=False)
                j.adb("emu", "unfold", check=False)
        finally:
            lab.terminate()
            lab.wait()
    if failures:
        raise SystemExit("Layout journey failed: " + "; ".join(failures))
    print("Layout journey passed")


if __name__ == "__main__":
    sys.exit(main())
