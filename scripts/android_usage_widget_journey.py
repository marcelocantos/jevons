# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The home-screen usage widget draws the pad's usage replica, and says why when the meter is not up.

Run on a private emulator with the lab APK and service binary (scripts/lab_emulator.py). The lab
service reads a stand-in usage meter: the Mac's real plugin snapshot, served with a fresh
computed_at. The journey pairs the lab app, waits for the pad's own meter (proof the replica holds
the usage rows), puts the widget on the home screen through the launcher's widget picker, then
changes what the meter says:

- a reading: the widget draws it (header "Jevons usage", one bar per served window);
- a meter that is starting (the previous run's snapshot, marked starting): the stored reading stays,
  dimmed, and the header says "meter starting · last reading Nm old";
- a replay failure: "meter cannot start";
- the meter back: the header is the plain title again.

The widget is read the way a screen reader reads it: its text and content descriptions in the
launcher's hierarchy. Screenshots go to --out. The only device used is the isolated emulator.
"""

import argparse
import copy
import json
import os
import tempfile
import threading
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.request import urlopen

import android_resume_journey as j
from usage_trend_journey import screenshot, tap

PLUGIN = "http://127.0.0.1:13707/api/plan-usage"
WAIT_FOR_REFRESH = 150
METER_PREFIX = "Usage: "
TITLE = "Jevons usage"
WIDGET_LABEL = "Jevons usage"
LAUNCHER_PACKAGES = ("com.google.android.apps.nexuslauncher", "com.android.launcher3")


def now_iso(delta=timedelta()):
    return (datetime.now(timezone.utc) + delta).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def dump(out, name):
    j.shell("uiautomator", "dump", j.DUMP_FILE, check=False)
    text = j.adb("exec-out", "cat", j.DUMP_FILE, check=False)
    (Path(out) / f"{name}.xml").write_text(text)


def header(found):
    """The widget's title line: the text starting with the title, from the launcher's window."""
    if not on_home(found):
        return None
    return next((n.get("text") for n in found if (n.get("text") or "").startswith(TITLE)), None)


def widget_bars(found):
    """Content descriptions of the widget's bars: '<provider> <letter>: N% used; resets in ...'."""
    return [n.get("content-desc") for n in found if ": " in (n.get("content-desc") or "")
            and "% used" in (n.get("content-desc") or "") and "resets" in (n.get("content-desc") or "")]


def text_nodes(found, wanted):
    return [n for n in found if wanted.lower() in ((n.get("text") or "") + " " + (n.get("content-desc") or "")).lower()]


def screen_size():
    out = j.shell("wm", "size")
    w, h = out.strip().splitlines()[-1].split(":")[1].strip().split("x")
    return int(w), int(h)


def place_widget(out):
    """Add the widget from the launcher's picker: long-press the home screen, Widgets, Jevons, Add."""
    j.home()
    time.sleep(2)
    width, height = screen_size()
    j.shell("input", "swipe", str(width // 2), str(height // 2), str(width // 2), str(height // 2), "1200")
    time.sleep(2)
    dump(out, "picker-1-menu")
    menu = j.wait_for("the home screen's Widgets entry", lambda found: next(iter(text_nodes(found, "Widgets")), None), 30)
    tap(menu)
    time.sleep(3)
    dump(out, "picker-2-sheet")
    # The sheet lists apps; the app's entry opens its widgets. Search if the list is long.
    search = next(iter([n for n in j.nodes() if "search" in ((n.get("text") or "") + (n.get("content-desc") or "")).lower()]), None)
    if search is not None:
        tap(search)
        time.sleep(3)
        # The first characters can be lost while the keyboard comes up: type until the box reads it.
        for _ in range(4):
            j.shell("input", "text", "Jevons")
            time.sleep(3)
            box = next(iter([n for n in j.nodes() if n.get("class", "").endswith("EditText")]), None)
            if box is not None and (box.get("text") or "") == "Jevons":
                break
            for _ in range(14):
                j.shell("input", "keyevent", "KEYCODE_DEL")
            time.sleep(1)
    dump(out, "picker-3-search")
    def card_of(found):
        return next(iter([n for n in found if (n.get("text") or n.get("content-desc") or "") == WIDGET_LABEL
                          and j.center(n)[0] > width // 3]), None)

    # The list on the left names the app; its row opens the app's widgets on the right. The search
    # box also reads "Jevons", so take rows by class and place, and try the row itself too.
    card = None
    for attempt in range(4):
        found = j.nodes()
        card = card_of(found)
        if card is not None:
            break
        rows = [n for n in found if n.get("class", "").endswith("TextView") and (n.get("text") or "") in ("Jevons", WIDGET_LABEL)
                and j.center(n)[0] < width // 3]
        clickable = [n for n in found if n.get("clickable") == "true" and not n.get("class", "").endswith("EditText")
                     and j.center(n)[0] < width // 3 and bounds_of(n)[1] > 500]
        for target in rows[:1] + clickable[:1] + rows[1:2]:
            tap(target)
            time.sleep(3)
            dump(out, f"picker-4-app-{attempt}")
            card = card_of(j.nodes())
            if card is not None:
                break
        if card is not None:
            break
    if card is None:
        raise AssertionError("the usage widget did not appear in the picker (see the picker-* dumps)")
    left, top, right, bottom = bounds_of(card)
    # The preview is the picture above the widget's name; the launcher drags it from there.
    preview = ((left + right) // 2, top - 250)
    attempts = [
        ("drag", lambda: j.shell("input", "draganddrop", str(preview[0]), str(preview[1]),
                                 str(width // 2), str(height // 3), "1800")),
        ("hold and move", lambda: j.shell("input", "swipe", str(preview[0]), str(preview[1]),
                                          str(width // 2), str(height // 3), "2500")),
        ("tap for Add", lambda: tap_add(preview)),
    ]
    for name, attempt in attempts:
        attempt()
        time.sleep(3)
        dump(out, "picker-6-after-" + name.replace(" ", "-"))
        if on_home(j.nodes()):
            print(f"placed by: {name}", flush=True)
            return
    raise AssertionError("the widget could not be placed from the launcher's picker (see the picker-* dumps)")


def bounds_of(node):
    return tuple(int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(","))


def on_home(found):
    """The picker's sheet is gone: its title is not on screen."""
    return not any((n.get("text") or "") == "Widgets" for n in found)


def tap_add(preview):
    j.shell("input", "tap", str(preview[0]), str(preview[1]))
    time.sleep(2)
    add = next(iter([n for n in j.nodes() if (n.get("text") or "").lower().startswith("add")]), None)
    if add is not None:
        tap(add)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", default=os.environ.get("ANDROID_SERIAL", ""))
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the loopback port built into the lab APK")
    parser.add_argument("--lab", default=str(j.ROOT / "bin" / "jevons"))
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()

    j.adb_serial = args.serial or os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run this journey through scripts/lab_emulator.py")
    args.out.mkdir(parents=True, exist_ok=True)
    j.adb("install", "-r", args.apk, timeout=180)
    with urlopen(PLUGIN, timeout=5) as response:
        snapshot = json.load(response)
    mode = {"now": "reading"}

    def answer():
        body = copy.deepcopy(snapshot)
        if mode["now"] == "reading":
            body["computed_at"] = now_iso()
        elif mode["now"] == "starting":
            # The previous run's snapshot: dated when it was computed, marked starting.
            body["computed_at"] = now_iso(-timedelta(hours=6))
            body["starting"] = True
            body["backends"][0]["windows"][0].update(used_percent=97, remaining_percent=3, band="hot")
        elif mode["now"] == "cannot-start":
            body["computed_at"] = now_iso(-timedelta(hours=6))
            body["starting"] = True
            body["replay_error"] = "replay usage history: disk I/O error"
        return json.dumps(body).encode()

    class Source(BaseHTTPRequestHandler):
        def do_GET(self):
            body = answer()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Source) as source:
        worker = threading.Thread(target=source.serve_forever, daemon=True)
        worker.start()
        try:
            with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
                code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
                with j.subprocess.Popen(
                    [args.lab, "lab", "--home", scratch, "--usage-limits", "--usage-limits-port",
                     str(source.server_port)], stdin=j.subprocess.PIPE, stdout=j.subprocess.PIPE, text=True,
                ) as lab:
                    try:
                        lab.stdin.write(code + "\n")
                        lab.stdin.flush()
                        ready = lab.stdout.readline()
                        assert ready.startswith("READY"), f"lab did not start: {ready}"
                        host_port = int(ready.split()[1].rsplit(":", 1)[1])
                        j.pair(args.port, host_port, code)
                        j.wait_for("the pad's own usage meter", lambda found: next(iter(
                            [n for n in found if (n.get("content-desc") or "").startswith(METER_PREFIX)]), None))
                        print("PASS the replica holds the usage rows (the pad's meter draws them)", flush=True)

                        place_widget(args.out)
                        found = j.wait_for("the widget on the home screen", lambda f: f if header(f) else None, 60)
                        dump(args.out, "home-reading")
                        screenshot(args.out / "widget-reading.png")
                        assert header(found) == TITLE, f"header was {header(found)!r}"
                        bars = widget_bars(found)
                        assert bars, "the widget draws no bar"
                        print(f"PASS the widget draws {len(bars)} bars from the replica: {bars[:3]}", flush=True)
                        first = bars[0]

                        mode["now"] = "starting"
                        found = j.wait_for("the starting meter in the header", lambda f: f if (header(f) or "").startswith(
                            TITLE + " · meter starting · last reading") else None, WAIT_FOR_REFRESH)
                        screenshot(args.out / "widget-starting.png")
                        dump(args.out, "home-starting")
                        assert widget_bars(found)[0] == first, f"a starting snapshot replaced the reading: {widget_bars(found)[0]!r} vs {first!r}"
                        print(f"PASS a starting meter keeps the stored reading: {header(found)}", flush=True)

                        mode["now"] = "cannot-start"
                        found = j.wait_for("the failed replay in the header", lambda f: f if (header(f) or "").startswith(
                            TITLE + " · meter cannot start") else None, WAIT_FOR_REFRESH)
                        screenshot(args.out / "widget-cannot-start.png")
                        assert widget_bars(found)[0] == first
                        print(f"PASS a failed replay says so: {header(found)}", flush=True)

                        mode["now"] = "reading"
                        j.wait_for("the meter back", lambda f: f if header(f) == TITLE else None, WAIT_FOR_REFRESH)
                        screenshot(args.out / "widget-recovered.png")
                        print("PASS the widget returns to the plain title when the meter is back", flush=True)
                    finally:
                        lab.terminate()
        finally:
            source.shutdown()
            worker.join()


if __name__ == "__main__":
    main()
