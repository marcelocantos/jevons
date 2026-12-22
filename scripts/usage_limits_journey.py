# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The Android usage bar and Limits reflect the same pools as the live plugin.

Run on a private emulator with the lab APK and service binary. Start with
the plugin's real readings, then change one pool and stop the lab source
from answering so the pad has to distinguish last-known data from current
data. The only device used is the isolated emulator.
"""

import argparse
import copy
import json
import math
import os
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.request import urlopen

import android_resume_journey as j
from usage_trend_journey import screenshot, tap

PLUGIN = "http://127.0.0.1:13707/api/plan-usage"
WAIT_FOR_REFRESH = 50
METER_PREFIX = "Usage: "
CHARTS_PREFIX = "Usage limits: "


def labels(snapshot):
    for backend in snapshot["backends"]:
        if backend["provider"].lower() == "bedrock":
            continue
        provider = backend["display_name"] or backend["provider"]
        for window in backend["windows"]:
            used = window["used_percent"]
            if used is None and window["remaining_percent"] is not None:
                used = 100 - window["remaining_percent"]
            if used is not None:
                name = {"weekly": "week", "monthly": "month"}.get(window["name"], window["name"])
                yield f'{provider} {window["model"] or name} {math.floor(used + 0.5)}%'


def labelled(prefix, words):
    return lambda nodes: next((node for node in nodes
        if (label := node.get("content-desc", "")).startswith(prefix)
        and all(word in label for word in words)), None)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the loopback port built into the lab APK")
    parser.add_argument("--lab", default=str(j.ROOT / "bin" / "jevons"))
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()

    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run this journey through scripts/lab_emulator.py")
    args.out.mkdir(parents=True, exist_ok=True)
    j.adb("install", "-r", args.apk, timeout=180)
    with urlopen(PLUGIN, timeout=5) as response:
        snapshot = json.load(response)
    expected = list(labels(snapshot))
    assert expected, "the live plugin reported no measured pools"
    updated = copy.deepcopy(snapshot)
    window = updated["backends"][0]["windows"][0]
    changed = 83 if window["used_percent"] != 83 else 76
    window.update(used_percent=changed, remaining_percent=100 - changed, band="hot")
    changed_label = next(labels(updated))

    answer = json.dumps(snapshot).encode()

    class Source(BaseHTTPRequestHandler):
        def do_GET(self):
            body = answer
            if self.path != "/api/plan-usage" or body is None:
                self.send_error(503)
                return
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
                        meter = j.wait_for("all live plugin numbers in the meter", labelled(METER_PREFIX, expected))
                        print(f"PASS {len(expected)} live plugin readings on the meter", flush=True)
                        screenshot(args.out / "meter-live.png")
                        tap(meter)
                        j.wait_for("all live plugin numbers in Limits", labelled(CHARTS_PREFIX, [*expected, "resets"]))
                        print(f"PASS {len(expected)} live plugin readings in Limits", flush=True)
                        screenshot(args.out / "limits-live.png")

                        j.shell("input", "keyevent", "KEYCODE_BACK")
                        answer = json.dumps(updated).encode()
                        meter = j.wait_for("changed meter without relaunch", labelled(METER_PREFIX, [changed_label]), WAIT_FOR_REFRESH)
                        screenshot(args.out / "meter-updated.png")
                        tap(meter)
                        j.wait_for("changed usage and band in Limits", labelled(CHARTS_PREFIX, [changed_label + ", hot"]))
                        screenshot(args.out / "limits-updated.png")
                        print(f"PASS refresh reached both views: {changed_label}, hot", flush=True)

                        answer = None
                        j.wait_for("visible source outage", lambda nodes: j.with_text(nodes, "Last known · Usage feed unavailable."), WAIT_FOR_REFRESH)
                        j.wait_for("last known numbers in Limits", labelled(CHARTS_PREFIX, [changed_label + " last known"]))
                        screenshot(args.out / "limits-unavailable.png")
                        j.shell("input", "keyevent", "KEYCODE_BACK")
                        j.wait_for("last known numbers in the meter", labelled(METER_PREFIX, [changed_label + " (last known"]))
                        screenshot(args.out / "meter-stale.png")
                        print("PASS feed outage marks the last readings in both views", flush=True)
                    finally:
                        lab.terminate()
        finally:
            source.shutdown()
            worker.join()


if __name__ == "__main__":
    main()
