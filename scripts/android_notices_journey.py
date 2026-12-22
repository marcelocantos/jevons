# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private silent Fold emulator, a critical incident reaches the chat and shade.
Use the Mac's read-only Loadmon feed with a controlled incident, never fill its disk.
The only intentional wait for data is Loadmon's five-second sampling interval.
"""

import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.request import urlopen

import android_resume_journey as j
from machine_journey import LOADMON, shows, gone
from usage_trend_journey import screenshot, tap

TAG = "notice:loadmon/incident:520"
TITLE = "loadmon · go-build-cache"
FINDING = "Free space on the build drive."


def in_shade():
    return any(TAG in line and j.PACKAGE in line for line in
               j.shell("cmd", "notification", "list").splitlines())


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--apk", required=True)
    args = ap.parse_args()
    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    j.adb("install", "-r", args.apk, timeout=180)
    opened = threading.Event()
    opened.set()
    when = int(time.time())

    class Feed(BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path.startswith("/v1/incidents?"):
                item = dict(id=520, severity="critical", rule="storage", opened=when,
                            workload="location:go-build-cache", evidence=dict(finding=FINDING))
                data = dict(incidents=[item] if opened.is_set() else [], truncated=False)
            else:
                with urlopen(LOADMON + self.path, timeout=4) as response:
                    data = json.load(response)
                if self.path == "/v1/ui/status":
                    data["incidents_open"] = int(opened.is_set())
            body = json.dumps(data).encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Feed) as feed, tempfile.TemporaryDirectory(
        dir=os.environ["JEVONS_EMULATOR_DIR"]
    ) as home:
        shots = Path(os.environ.get("NOTICE_SHOTS", home))
        worker = threading.Thread(target=feed.serve_forever, daemon=True)
        worker.start()
        cmd = [j.ROOT / "bin/jevons", "lab", "--home", home, "--machine", "--machine-port", str(feed.server_port)]
        code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
        with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as lab:
            try:
                lab.stdin.write(code + "\n")
                lab.stdin.flush()
                ready = lab.stdout.readline()
                assert ready.startswith("READY"), ready
                j.pair(args.port, int(ready.split()[1].rsplit(":", 1)[1]), code)
                strip = j.wait_for("the incident above chat", shows("go-build-cache"))
                screenshot(shots / "strip.png")
                assert in_shade(), "missing Android tag"
                tap(strip)
                j.wait_for("the finding", shows(FINDING))
                screenshot(shots / "panel.png")
                tap(j.wait_for("the action", shows("Open Mac status")))
                j.wait_for("Mac status", shows("Now"))
                j.shell("input", "keyevent", "KEYCODE_BACK")
                j.home()
                j.shell("cmd", "statusbar", "expand-notifications")
                tap(j.wait_for("the shade title", shows(TITLE)))
                j.wait_for("the tapped notice", shows(FINDING))
                assert j.in_app()
                opened.clear()
                j.wait_for("the closed notice leaves", gone(FINDING))
                j.expect_chat("after automatic close")
                assert not in_shade()
                # Tapping auto-cancels. Prove independent background cancellation too.
                opened.set()
                j.wait_for("the reopened notice", shows("go-build-cache"))
                assert in_shade()
                j.home()
                opened.clear()
                until = time.monotonic() + j.UI_TIMEOUT
                while in_shade() and time.monotonic() < until:
                    time.sleep(0.25)
                assert not in_shade(), "clear did not reach the background shade"
                print("PASS chat, action, shade tap, automatic close and background cancellation")
            finally:
                lab.terminate()
                feed.shutdown()
                worker.join()


if __name__ == "__main__":
    main()
