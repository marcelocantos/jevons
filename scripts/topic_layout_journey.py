# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The open card grows down from the strip. Use only disposable labs."""

import argparse
import calendar
import datetime
import os
from pathlib import Path
import re
import tempfile

import android_resume_journey as base
from android_send_journey import find_text
from android_composer_journey import bundle
from ios_composer_journey import Journey
from usage_trend_journey import screenshot, tap

DETAIL = "Looking for a table near the river."


def check_calendar(frames, scale=1):
    """The entire month is reachable without a swipe at the current font size."""
    today = None
    dates = {}
    for label, box in frames:
        match = re.search(r"([A-Z][a-z]+day \d+ [A-Z][a-z]+ \d{4}), ([68]) am$", label)
        if not match or label.startswith(("One hour", "Four hours")):
            continue
        day = datetime.datetime.strptime(match[1], "%A %d %B %Y").date()
        assert int(match[2]) == (8 if day.weekday() >= 5 else 6), label
        if label.startswith("Tomorrow,"):
            today = day - datetime.timedelta(days=1)
        dates[day] = box
    assert today, f"missing tomorrow: {dates}"
    following = today.replace(day=28) + datetime.timedelta(days=4)
    end = following.replace(day=min(today.day, calendar.monthrange(following.year, following.month)[1]))
    expected = {today + datetime.timedelta(days=n) for n in range(1, (end - today).days + 1)}
    assert expected <= dates.keys(), f"off screen: {expected - dates.keys()}"
    smallest = min(min(w, h) for w, h in dates.values()) / scale
    print(f"Through {end}, smallest date target {smallest:.1f} points", flush=True)
    assert smallest >= 48 - 1 / scale, f"undersized date: {dates}"


def check(frames):
    # Compare the first control of the card to the bottom of a badge,
    # in units of that badge. A centred short card leaves several rows.
    chip, close = frames
    gap = (close[1] - chip[3]) / (chip[3] - chip[1])
    print("strip", chip, "close", close, "gap in rows", round(gap, 2), flush=True)
    assert -0.5 <= gap <= 1, "the card is detached from its strip"


# Same order and label lengths as the reported 2048-pixel iPad.
BADGES = ("Solar|*Tide chart|*Archive|*Faster|Brix @ work|*Brix|Big rocks|Focus|Paper maps|Shipyard|"
          "Topic bar|Widgets|Maps|Notices|Settings|Safe data|sqlpipe|*Notices|Log gaps|T3+ upstream|"
          "Voice gaps|*Brix rewrites|Jevons rel|Release emails|Image attach|*Game revenue")


def expand(control, tap_label, find, capture):
    control("badges " + BADGES)
    find("Solar")
    tap_label("More topics")
    find("Fewer topics")
    capture()


def ipad_fit(j):
    # SwiftUI exposes each labelled badge as its parts. Unite the drawn
    # rectangles, preserving the two different Notices (one is a theme).
    frames = {}
    for e in j.elements():
        words = j.words(e)
        if not words:
            continue
        label = words[0]
        if label not in ("topics.strip", "Fewer topics") and ": In progress" not in label:
            continue
        r = e.get("rect") or e["coordinates"]
        x, y, w, h = r["x"], r["y"], r["width"], r["height"]
        a, b, c, d = frames.get(label, (x, y, x+w, y+h))
        frames[label] = (min(a, x), min(b, y), max(c, x+w), max(d, y+h))
    print("drawn frames", frames, flush=True)
    left, top, right, bottom = frames.pop("topics.strip")
    arrow = frames.pop("Fewer topics")
    rows = []
    for name, r in sorted(frames.items(), key=lambda pair: (pair[1][1], pair[1][0])):
        if r[1] >= bottom:
            continue
        if not rows or r[1] >= rows[-1][0][1][3]:
            rows.append([])
        rows[-1].append((name, r))
    assert len(rows) >= 2, "need at least one drawn wrap"
    for i, (row, following) in enumerate(zip(rows, rows[1:])):
        row.sort(key=lambda pair: pair[1][0])
        label, next_chip = min(following, key=lambda pair: pair[1][0])
        # Six points separate neighbours, including the chevron.
        edge = arrow[0] - 6 if i == 0 else right - (row[0][1][0] - left)
        available = edge - row[-1][1][2] - 6
        print("first wrap", label, "available", available, "width", next_chip[2]-next_chip[0], flush=True)
        assert available < next_chip[2] - next_chip[0], f"{label} fits one row earlier"


def mixed(control):
    control("ask later Station | Which train?")
    control("snooze later")
    control("warning Less than 5 GB free on the Mac.")
    control("secret card-1 Home Wi-Fi | To join the lab network | *key:Passphrase")


def ipad(args):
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
                    # SpringBoard can still be restarting after agent install.
                    j.cli("io", "button", "HOME", check=False)
                    return False

            j.until("the lab app launches", launch, timeout=55)
            j.ready()

            def find(words):
                return j.until(words, lambda: next((e for e in j.elements()
                    if any(words in v for v in j.words(e))), None), timeout=25)

            def rect(words):
                e = find(words)
                r = e.get("rect") or e["coordinates"]
                return r["x"], r["y"], r["x"] + r["width"], r["y"] + r["height"]

            j.tap(find("Lunch"))
            find("Snooze")
            if args.compare:
                j.shot("before")
                print("before", rect("topics.strip"), rect("Snooze"), flush=True)
                j.swap(bundle("topic placement"))
                find("Snooze")
            for mode in ("light", "dark"):
                j.simctl("ui", j.udid, "appearance", mode)
                find("Snooze")
                j.shot("topics-" + mode)
                check([rect("topics.strip"), rect("Snooze")])

            if not args.mixed:
                j.tap(find("Snooze"))
                find("Tomorrow, ")
                find("Saturday ")
                j.shot("snooze")
                frames = []
                for element in j.elements():
                    box = element.get("rect") or element["coordinates"]
                    for label in j.words(element):
                        frames.append((label, (box["width"], box["height"])))
                check_calendar(frames)
                j.tap(find("Saturday "))
                j.tap(find("1 snoozed"))
                find("until Sat 08:00")
                j.tap(find("Wake Lunch"))
                find("Lunch:")
            else:
                mixed(j.control)
                find("Storage")
                find("snoozed")
                j.tap(find("Private request"))
                find("Home Wi-Fi")
                for mode in ("dark", "light"):
                    j.simctl("ui", j.udid, "appearance", mode)
                    find("Home Wi-Fi")
                    # This fixture never types anything into the simulator.
                    j.shot("mixed-" + mode)
                j.control("secret-answered card-1")
                j.control("warning")
                j.until("answered on another pad", lambda: not j.seen("Home Wi-Fi"))

            def capture():
                for mode in ("dark", "light"):
                    j.simctl("ui", j.udid, "appearance", mode)
                    find("Fewer topics")
                    j.shot("list-" + mode)
                j.cli("device", "orientation", "set", "landscape")
                find("Fewer topics")
                j.shot("list-landscape")
                j.cli("device", "orientation", "set", "portrait")
                find("Fewer topics")
                j.shot("list-portrait")
                ipad_fit(j)

            expand(j.control, lambda label: j.tap(find(label)), find, capture)
        except BaseException:
            if j.udid:
                j.shot("failure")
            raise
        finally:
            j.close()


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

            def rect(words):
                return tuple(map(int, re.findall(r"-?\d+", find(words).get("bounds"))))

            def control(line):
                lab.stdin.write(line + "\n")
                lab.stdin.flush()

            base.pair(args.port, port, code)
            tap(find("Lunch"))
            for size in ("fold", "unfold"):
                base.adb("emu", size)
                for mode, night in (("light", "no"), ("dark", "yes")):
                    base.shell("cmd", "uimode", "night", night)
                    find(DETAIL)
                    screenshot(args.shots / f"{size}-{mode}.png")
                    check([rect("Lunch"), rect("Close topic")])

            if not args.mixed:
                tap(find("Snooze"))
                find("Tomorrow, ")
                density = int(base.shell("wm", "density").split()[-1]) / 160
                for size, mode, scale in (("unfold", "yes", "1"), ("fold", "yes", "1"),
                                          ("fold", "no", "1"), ("fold", "no", "1.5")):
                    base.adb("emu", size)
                    base.shell("cmd", "uimode", "night", mode)
                    base.shell("settings", "put", "system", "font_scale", scale)
                    find("Saturday ")
                    find("Tomorrow, ")
                    name = "large" if scale != "1" else ("dark" if mode == "yes" else "light")
                    screenshot(args.shots / f"{size}-snooze-{name}.png")
                    frames = []
                    for node in base.nodes():
                        assert node.get("content-desc") != "topics.card.scroll", "the calendar should fit"
                        l, t, r, b = map(int, re.findall(r"-?\d+", node.get("bounds")))
                        frames.append((node.get("content-desc", ""), (r-l, b-t)))
                    check_calendar(frames, density)
                tap(find("Saturday "))
                find("1 snoozed")
                base.shell("settings", "put", "system", "font_scale", "1")
                tap(find("1 snoozed"))
                find("until Sat 08:00")
                tap(find("Wake Lunch"))
                find("Lunch:")
            else:
                from android_secret_card_journey import window_secure
                mixed(control)
                find("Storage")
                find("snoozed")
                tip = find("Private request")
                tap(tip)
                find("Home Wi-Fi")
                assert window_secure(), "the native field must protect its window"
                control("secret-answered card-1")
                base.wait_for("answered on another pad", lambda nodes: True if nodes and
                              find_text(nodes, "Private request") is None else None)
                control("secret card-2 Test Wi-Fi | To join the lab network | *key:Passphrase")
                find("Private request")
                tap(find("Storage"))
                find("Less than 5 GB")
                for size in ("unfold", "fold"):
                    base.adb("emu", size)
                    for mode, night in (("light", "no"), ("dark", "yes")):
                        base.shell("cmd", "uimode", "night", night)
                        find("Less than 5 GB")
                        more = find_text(base.nodes(), "More topics")
                        if more is not None:
                            tap(more)
                        find("Private request")
                        find("snoozed")
                        assert not window_secure()
                        screenshot(args.shots / f"{size}-mixed-{mode}.png")
                control("secret-cancel card-2")
                control("warning")
                return

            def capture():
                for size in ("fold", "unfold"):
                    base.adb("emu", size)
                    for mode, night in (("light", "no"), ("dark", "yes")):
                        base.shell("cmd", "uimode", "night", night)
                        find("Fewer topics")
                        screenshot(args.shots / f"{size}-list-{mode}.png")

            expand(control, lambda label: tap(find(label)), find, capture)
        except BaseException:
            screenshot(args.shots / "android-failure.png")
            raise
        finally:
            lab.terminate()
            lab.wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--lab", default="bin/jevons")
    parser.add_argument("--shots", required=True, type=Path)
    parser.add_argument("--apk")
    parser.add_argument("--app")
    parser.add_argument("--mixed", action="store_true")
    parser.add_argument("--compare", action="store_true")
    parser.add_argument("--port", type=int, default=17509)
    parser.add_argument("--device", default="iPad Pro (12.9-inch) (6th generation)")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    args = parser.parse_args()
    args.shots.mkdir(parents=True, exist_ok=True)
    if args.app:
        ipad(args)
    else:
        android(args)
