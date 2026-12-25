# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""The reader's pass in the signed Catalyst lab (MacLab.swift, LAB_READER=1), at an iPad's width.

On a long conversation (JEVONS_LAB_HISTORY): a reaction sits on its reply and moves nothing, and a
reader who has scrolled up keeps the message they are reading in place while three replies arrive
below; then a reply taller than the view stops with its top in view, the next message scrolls on, and
the scroll-to-bottom button goes to the bottom. The app checks all of it and says so; this starts the disposable daemon and keeps the renders.
"""

import json
import os
from pathlib import Path
import re
import secrets
import selectors
import string
import subprocess
import sys
import tempfile

import lab

WANT = ("a reaction moved nothing", "the message being read stayed", "a tall reply kept its top in view")


def run(app, shots):
    root = subprocess.check_output(["scratch-root"], text=True).strip()
    with tempfile.TemporaryDirectory(prefix="jevons-reader-lab.", dir=root) as work:
        code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(8))
        with subprocess.Popen(
            ["../bin/jevons", "lab", "--home", Path(work), "--addr", "127.0.0.1:0"],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
            env={**os.environ, "JEVONS_LAB_HISTORY": "40"},
        ) as daemon:
            try:
                daemon.stdin.write(code + "\n")
                daemon.stdin.flush()
                with selectors.DefaultSelector() as selector:
                    selector.register(daemon.stdout, selectors.EVENT_READ)
                    if not selector.select(15):
                        raise TimeoutError("Lab did not start")
                ready = re.fullmatch(r"READY 127\.0\.0\.1:(\d+)", daemon.stdout.readline().strip())
                if not ready:
                    raise RuntimeError("Missing loopback lab address")
                ticker = os.getenv("LAB_TICKER") == "1"
                if ticker:
                    for change in [dict(op="put", name="beeper", title="Ticker", source=Path("../applets/beeper.luau").read_text()),
                                   dict(op="start", name="beeper", state=dict(topic=True, beeping=False))]:
                        daemon.stdin.write("applet " + json.dumps(change) + "\n")
                daemon.stdin.close()
                lines, _ = lab.launch(app, ready[1], code, shots, env=("LAB_READER=1", "LAB_TICKER=" + str(int(ticker))))
                if ticker:
                    assert "LAB ticker paused" in lines
                    return
            finally:
                daemon.terminate()
    for want in WANT:
        if not any(want in line for line in lines):
            raise SystemExit(f"FAIL the lab did not say: {want}")
    print("PASS a reaction moves nothing and a reader keeps their place (iPad width)", flush=True)


if __name__ == "__main__":
    run(sys.argv[1], sys.argv[2] if len(sys.argv) > 2 else "")
