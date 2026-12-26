# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""Run the signed Catalyst lab twice against a single disposable daemon."""

import base64
from pathlib import Path
import re
import secrets
import selectors
import string
import struct
import subprocess
import sys
import tempfile


def launch(app, port, code, shots, env=(), run=None):
    """One launch of the lab app. Launches given the same run keep the same pairing and data."""
    env = (*env, "LAB_RUN=" + (run or secrets.token_hex(8)))
    # Launch Services opens these descriptors before Catalyst enters the
    # sandbox. It cannot open redirected stdio on an external worktree.
    with tempfile.TemporaryDirectory(prefix="jevons-stdio.") as stdio:
        return run_window(app, port, code, Path(stdio), shots, env)


def run_window(app, port, code, folder, shots, env=()):
    """Runs the lab app once; answers its LAB lines and what it wrote to stderr (HostLog's lines)."""
    pairing = folder / "input"
    output = folder / "result"
    errors = folder / "errors"
    pairing.write_text(code + "\n")
    output.unlink(missing_ok=True)
    errors.unlink(missing_ok=True)
    subprocess.run(
        ["/usr/bin/open", "-n", "-W", "-g", "--env", "LAB_PORT=" + port,
         *[arg for pair in env for arg in ("--env", pair)],
         "--stdin", pairing, "--stdout", output, "--stderr", errors, app],
        timeout=60, check=True,
    )
    lines = output.read_text().splitlines()
    for line in lines:
        if line.startswith("LAB image "):
            _, _, name, data = line.split(" ", 3)
            png = base64.b64decode(data, validate=True)
            if not png.startswith(b"\x89PNG\r\n\x1a\n") or len(png) < 24:
                raise ValueError("Invalid render")
            width, height = struct.unpack_from(">II", png, 16)
            if not width or not height or (name == "conversation" and width < 980) or (name == "narrow" and width > 550):
                raise ValueError(f"Unexpected {name} window size {width}x{height}")
            if shots:
                (Path(shots) / (Path(name).name + ".png")).write_bytes(png)
        elif line.startswith("LAB "):
            print(line, flush=True)
    if "LAB finished" not in lines:
        raise RuntimeError("Jevons lab did not finish")
    return lines, errors.read_bytes() if errors.exists() else b""


def run(app, shots, *options):
    root = subprocess.check_output(["scratch-root"], text=True).strip()
    with tempfile.TemporaryDirectory(prefix="jevons-lab.", dir=root) as work:
        folder = Path(work)
        code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(8))
        with subprocess.Popen(
            ["../bin/jevons", "lab", "--home", folder, "--addr", "127.0.0.1:0",
             "--offline-first", *options],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
        ) as daemon:
            try:
                daemon.stdin.write(code + "\n")
                daemon.stdin.close()
                with selectors.DefaultSelector() as selector:
                    selector.register(daemon.stdout, selectors.EVENT_READ)
                    if not selector.select(15):
                        raise TimeoutError("Lab did not start")
                ready = re.fullmatch(r"READY 127\.0\.0\.1:(\d+)", daemon.stdout.readline().strip())
                if not ready:
                    raise RuntimeError("Missing loopback lab address")
                kept = secrets.token_hex(8)
                launch(app, ready[1], code, shots, run=kept)
                launch(app, ready[1], "", shots, run=kept)
            finally:
                daemon.terminate()


if __name__ == "__main__":
    run(*sys.argv[1:])
