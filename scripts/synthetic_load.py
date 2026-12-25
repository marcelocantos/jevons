# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run a command while CPU burners keep every core busy, then stop the burners.

    synthetic_load.py [--burners N] -- command [args...]

The machine these tests run on is shared: other workers' gates and emulators put its load average
at 12 to 300, and a test that passes alone can fail there. Real load is not repeatable, so this makes
some: N processes (default two per core) spin at normal priority for as long as the command runs.
The burners are the ones started here and nothing else is touched; they are stopped by pid when the
command ends, however it ends. The exit status is the command's.

scripts/synthetic_load_test.py holds the burners' lifetime to account.
"""

import argparse
import os
import signal
import subprocess
import sys

SPIN = "while True: pass"


def start_burners(count):
    return [subprocess.Popen([sys.executable, "-c", SPIN], stdin=subprocess.DEVNULL) for _ in range(count)]


def stop_burners(burners):
    for burner in burners:
        burner.kill()
    for burner in burners:
        burner.wait()


def run_under_load(command, count):
    """The command's exit status, with `count` burners alive from before it starts to after it ends."""
    burners = start_burners(count)
    # A SIGTERM (cv -cancel) ends this process and not its children, which would burn on: turn it
    # into the same exit path as everything else.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(128 + signal.SIGTERM))
    try:
        return subprocess.run(command).returncode
    finally:
        stop_burners(burners)


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--burners", type=int, default=2 * (os.cpu_count() or 1))
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    command = args.command[1:] if args.command[:1] == ["--"] else args.command
    if not command or args.burners < 1:
        parser.error("a command and at least one burner")
    sys.exit(run_under_load(command, args.burners))


if __name__ == "__main__":
    main()
