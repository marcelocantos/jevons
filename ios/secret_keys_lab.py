# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""Real keys at a secret card on the signed Mac Catalyst lab: the keyboard stays in the card's secret fields.

Opens the lab app behind everything else (open -g: no window comes to the front, no sound, no
pasteboard, no service) with --secret-keys-fixture. SecretKeysFixture (Jevons/MacLab.swift) puts a
two-field card above the message box and sends real key events through the app's own event queue
(MacInput.labRawKey): Tab, Shift+Tab, Return, the arrows, each followed by a typed key, then moves
of the first responder as the system's focus engine makes them, then touches on the message box and
on the card's other field. Prints the fixture's lines; fails unless it ends "pass".

    make -C ios secret-keys-lab
"""

import os
import secrets
import signal
import subprocess
import sys
import tempfile
from pathlib import Path


def main(app):
    with tempfile.TemporaryDirectory(prefix="jevons-keys.") as folder:
        stdin, stdout, stderr = (Path(folder) / n for n in ("in", "out", "err"))
        stdin.write_text("")
        try:
            subprocess.run(
                ["/usr/bin/open", "-n", "-W", "-g", "--env", "LAB_PORT=49152",
                 "--env", "LAB_RUN=" + secrets.token_hex(8), "--stdin", stdin,
                 "--stdout", stdout, "--stderr", stderr, app, "--args", "--secret-keys-fixture"],
                timeout=90, check=True)
        except subprocess.TimeoutExpired:
            for pid in subprocess.run(["pgrep", "-f", "--secret-keys-fixture"], capture_output=True,
                                      text=True).stdout.split():
                os.kill(int(pid), signal.SIGKILL)
            print(stdout.read_text() if stdout.exists() else "")
            sys.exit("the fixture did not finish in 90 s")
        lines = stdout.read_text().splitlines() if stdout.exists() else []
        print("\n".join(lines))
        if "pass" not in lines or any(line.startswith("fail") for line in lines):
            sys.exit("the secret card keys fixture failed")


if __name__ == "__main__":
    main(sys.argv[1])
