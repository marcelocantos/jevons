# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The keyboard stays up while the bar's widgets change, on a private Android emulator.

The owner, 2026-12-19: "the keyboard keeps spontaneously dismissing … whenever the widgets in
the Jevons bar update." The Mac's bars in the chat's bar are redrawn every few seconds, and each
new reading changed the widget's spoken label, which the host took for a new sheet: it built the
whole chat again and the message box left the window, which closes the keyboard.

The lab reads this Mac's Loadmon, read only, as the machine journey does. The journey opens the
keyboard on the message box, then watches the widget take UPDATES new readings. After each it
types a letter. The keyboard must be up at every look, the box must hold the focus, and every
letter must be in the box at the end. The only device used is the isolated emulator.
"""

import argparse
import os
import re
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.error import URLError
from urllib.request import urlopen

import android_resume_journey as j
from usage_trend_journey import screenshot, tap

LOADMON = "http://127.0.0.1:18746"
METER = "Mac: CPU "
# New readings the widget must take with the keyboard up, and how long to wait for each.
UPDATES = 4
UPDATE_TIMEOUT = 60
LETTERS = "abcdefgh"


def meter_label(nodes):
    return next((label for n in nodes if (label := n.get("content-desc", "")).startswith(METER)), None)


def box(nodes):
    return next((n for n in nodes if n.get("class", "").endswith("EditText")), None)


def keyboard_up():
    """Whether the input method's window is showing, as the system itself reports it."""
    out = j.shell("dumpsys", "input_method", check=False)
    for pattern in (r"mInputShown=(true|false)", r"\binputShown=(true|false)", r"mIsInputViewShown=(true|false)"):
        found = re.search(pattern, out)
        if found:
            return found.group(1) == "true"
    raise AssertionError("dumpsys input_method does not say whether the keyboard is shown")


def input_sessions():
    """How many times the system has started input on a view, by its own history's last number.

    A field taken out of its window and put back starts a new session with the keyboard. That is
    what loses a letter in flight and, on the owner's device, closes the keyboard, so a new
    reading in the bar must start none.
    """
    out = j.shell("dumpsys", "input_method", check=False)
    numbers = [int(n) for n in re.findall(r"StartInput #(\d+)", out)]
    if not numbers:
        raise AssertionError("dumpsys input_method has no StartInput history: " + out[:600])
    return max(numbers)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the loopback port built into the lab APK")
    parser.add_argument("--lab", default=str(j.ROOT / "bin" / "jevons"))
    parser.add_argument("--out", type=Path, default=j.ROOT / "build" / "keyboard-journey")
    args = parser.parse_args()

    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run this journey through scripts/lab_emulator.py")
    args.out.mkdir(parents=True, exist_ok=True)
    j.adb("install", "-r", args.apk, timeout=180)
    # The emulator has a hardware keyboard; the owner's device does not.
    j.shell("settings", "put", "secure", "show_ime_with_hard_keyboard", "1")

    class Relay(BaseHTTPRequestHandler):
        def do_GET(self):
            try:
                with urlopen(LOADMON + self.path, timeout=4) as response:
                    body = response.read()
            except URLError:
                self.send_error(503)
                return
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Relay) as relay:
        worker = threading.Thread(target=relay.serve_forever, daemon=True)
        worker.start()
        try:
            with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
                code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
                with j.subprocess.Popen(
                    [args.lab, "lab", "--home", scratch, "--usage-limits", "--machine", "--machine-port",
                     str(relay.server_port)], stdin=j.subprocess.PIPE, stdout=j.subprocess.PIPE, text=True,
                ) as lab:
                    try:
                        lab.stdin.write(code + "\n")
                        lab.stdin.flush()
                        ready = lab.stdout.readline()
                        assert ready.startswith("READY"), f"lab did not start: {ready}"
                        host_port = int(ready.split()[1].rsplit(":", 1)[1])
                        j.pair(args.port, host_port, code)
                        j.wait_for("the Mac's bars in the chat's bar", meter_label)
                        tap(j.wait_for("the message box", box))
                        deadline = time.monotonic() + 20
                        while not keyboard_up():
                            assert time.monotonic() < deadline, "the keyboard did not come up for the message box"
                            time.sleep(0.5)
                        screenshot(args.out / "0-keyboard-up.png")
                        print("PASS the keyboard is up on the message box", flush=True)

                        typed = ""
                        time.sleep(2)
                        sessions = input_sessions()
                        label = j.wait_for("the widget", meter_label)
                        for update in range(1, UPDATES + 1):
                            deadline = time.monotonic() + UPDATE_TIMEOUT
                            while True:
                                assert keyboard_up(), (
                                    f"the keyboard went away while waiting for reading {update} "
                                    f"(the widget last said {label!r}; the box held {typed!r})")
                                now = meter_label(j.nodes())
                                if now is not None and now != label:
                                    label = now
                                    break
                                assert time.monotonic() < deadline, f"the widget took no new reading in {UPDATE_TIMEOUT}s"
                                time.sleep(0.3)
                            # The frame after the new reading: a keyboard closed by it is closed by now.
                            time.sleep(1)
                            assert keyboard_up(), (
                                f"the keyboard went away at reading {update}: {label!r} (the box held {typed!r})")
                            started = input_sessions() - sessions
                            assert started == 0, (
                                f"reading {update} started input on the message box again ({started} new "
                                f"sessions): the box was taken out of its window and put back")
                            field = box(j.nodes())
                            assert field is not None and field.get("focused") == "true", (
                                f"the message box lost the focus at reading {update}")
                            typed += LETTERS[update - 1]
                            j.shell("input", "text", LETTERS[update - 1])
                            screenshot(args.out / f"{update}-after-reading.png")
                            time.sleep(1)
                            sessions = input_sessions()
                            print(f"PASS reading {update}: keyboard up, box focused, no new input session; "
                                  f"widget: {label}", flush=True)

                        held = j.wait_for("the letters in the box",
                            lambda nodes: typed if (f := box(nodes)) is not None and f.get("text") == typed else None)
                        assert keyboard_up(), "the keyboard went away after the last letter"
                        print(f"PASS the box holds {held!r} after {UPDATES} readings, keyboard up", flush=True)
                    except AssertionError:
                        # What the owner saw: the screen as it stood when the keyboard was missed.
                        screenshot(args.out / "failed.png")
                        raise
                    finally:
                        lab.terminate()
        finally:
            relay.shutdown()
            worker.join()
    print("Keyboard journey passed")


if __name__ == "__main__":
    main()
