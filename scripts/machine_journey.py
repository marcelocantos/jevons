# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The Mac's status widget (loadmon 🎯T99) on a private Android emulator.

The lab reads this Mac's Loadmon, read only, through a loopback relay that can
be made to stop answering. The journey waits for the four bars in the chat's
bar, opens the panel, closes it by back and by a tap outside it, takes the
relay away, and looks at the folded screen too. The only device used is the
isolated emulator.
"""

import argparse
import os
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


def meter(extra=""):
    return lambda nodes: next((n for n in nodes
        if (label := n.get("content-desc", "")).startswith(METER) and extra in label), None)


def recovered(nodes):
    node = meter()(nodes)
    return node if node is not None and "last heard" not in node.get("content-desc", "") else None


def shows(words):
    return lambda nodes: next((n for n in nodes if words in n.get("text", "")), None)


def gone(words):
    return lambda nodes: True if nodes and not any(words in n.get("text", "") for n in nodes) else None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the loopback port built into the lab APK")
    parser.add_argument("--lab", default=str(j.ROOT / "bin" / "jevons"))
    parser.add_argument("--out", type=Path, default=j.ROOT / "build" / "machine-journey")
    args = parser.parse_args()

    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run this journey through scripts/lab_emulator.py")
    args.out.mkdir(parents=True, exist_ok=True)
    j.adb("install", "-r", args.apk, timeout=180)
    away = threading.Event()

    class Relay(BaseHTTPRequestHandler):
        def do_GET(self):
            try:
                if away.is_set():
                    raise URLError("away")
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
                        widget = j.wait_for("the Mac's bars in the chat's bar", meter("Storage "))
                        print(f"PASS widget: {widget.get('content-desc')}", flush=True)
                        time.sleep(2)
                        screenshot(args.out / "widget.png")
                        tap(j.wait_for("the widget", meter()))
                        j.wait_for("the drives in the panel", shows("Storage, external"))
                        j.wait_for("the top CPU list", shows("Top CPU, last 10 min"))
                        j.wait_for("the week's chart", lambda nodes: next((n for n in nodes
                            if n.get("content-desc", "").startswith("The Mac's last week")), None))
                        screenshot(args.out / "panel.png")
                        j.shell("input", "swipe", "900", "1700", "900", "500", "300")
                        time.sleep(1)
                        screenshot(args.out / "panel-scrolled.png")
                        print("PASS panel opens with the chart, the drives and the top lists", flush=True)
                        j.shell("input", "keyevent", "KEYCODE_BACK")
                        j.wait_for("back closes the panel", gone("Top CPU, last 10 min"))
                        tap(j.wait_for("the widget again", meter()))
                        j.wait_for("the panel again", shows("GiB free"))
                        # The scrim round the card: a few points in from the left edge.
                        height = int(j.shell("wm", "size").split()[-1].split("x")[1])
                        j.shell("input", "tap", "12", str(height // 2))
                        j.wait_for("a tap outside closes the panel", gone("Top CPU, last 10 min"))
                        print("PASS back and a tap outside both close it", flush=True)

                        away.set()
                        j.wait_for("the widget says Loadmon is silent", meter("Loadmon isn't answering"))
                        screenshot(args.out / "widget-away.png")
                        away.clear()
                        j.wait_for("the widget recovers", recovered)
                        print("PASS an outage shows and clears", flush=True)

                        j.shell("cmd", "device_state", "state", "0", check=False)
                        time.sleep(4)
                        j.shell("input", "keyevent", "KEYCODE_WAKEUP")
                        j.shell("wm", "dismiss-keyguard")
                        j.wait_for("the widget on the folded screen", meter())
                        time.sleep(2)
                        screenshot(args.out / "folded.png")
                        tap(j.wait_for("the widget, folded", meter()))
                        j.wait_for("the panel, folded", shows("GiB free"))
                        time.sleep(1)
                        screenshot(args.out / "folded-panel.png")
                        print("PASS folded screen", flush=True)
                    finally:
                        lab.terminate()
        finally:
            relay.shutdown()
            worker.join()


if __name__ == "__main__":
    main()
