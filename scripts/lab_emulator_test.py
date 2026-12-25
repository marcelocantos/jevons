# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""lab_emulator.py against fakes: what it does with Spyder's answer to its idle-halt keep.

Everything it can reach is inside a temporary directory made here: its home, the scratch root it
sweeps and makes its run directory in, its port locks, and a fake SDK, adb and spyder. Nothing
real is started, stopped or removed.
"""

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import sandbox

SCRIPT = Path(__file__).resolve().parent / "lab_emulator.py"


def fake(path, body):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("#!/bin/sh\n" + body)
    path.chmod(0o755)


def setUpModule():
    # The script sweeps and removes run folders, and kills what it started.
    sandbox.require()


class Keep(unittest.TestCase):
    def run_lab(self, keep_status):
        temp = tempfile.TemporaryDirectory(prefix="jevons-lab-emulator-test-")
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        for name in ("home", "scratch", "locks", "bin"):
            (root / name).mkdir()
        sdk, bin_dir = root / "sdk", root / "bin"
        fake(sdk / "cmdline-tools/latest/bin/avdmanager", "exit 0\n")
        # Runs until the fake adb is asked to kill it.
        fake(sdk / "emulator/emulator", 'while [ ! -e "$FAKE_STOP" ]; do sleep 0.05; done\n')
        fake(bin_dir / "adb", 'case "$*" in *getprop*) echo 1;; *"emu kill"*) : > "$FAKE_STOP";; esac\n')
        fake(bin_dir / "scratch-root", 'echo "$FAKE_SCRATCH"\n')
        fake(bin_dir / "spyder", 'echo "$2" >> "$FAKE_CALLS"\n'
             'if [ "$2" = keep ] && [ "$FAKE_KEEP" != 0 ]; then echo "owner_credential_required" >&2; exit "$FAKE_KEEP"; fi\n')
        env = {
            "PATH": f"{bin_dir}:/usr/bin:/bin", "HOME": str(root / "home"), "TMPDIR": str(root / "scratch"),
            "ANDROID_HOME": str(sdk), "JEVONS_EMULATOR_LOCKS": str(root / "locks"),
            "FAKE_SCRATCH": str(root / "scratch"), "FAKE_STOP": str(root / "stop"),
            "FAKE_CALLS": str(root / "calls"), "FAKE_KEEP": str(keep_status),
        }
        done = subprocess.run([sys.executable, str(SCRIPT), "--", "/bin/sh", "-c", "echo journey ran; exit 7"],
                              env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(list((root / "scratch").iterdir()), [], "the run directory is removed")
        return done, (root / "calls").read_text().split()

    def test_a_refused_keep_is_said_and_the_run_goes_on(self):
        done, calls = self.run_lab(1)
        self.assertEqual(done.returncode, 7, done.stdout + done.stderr)
        self.assertIn("journey ran", done.stdout)
        self.assertIn("would not keep", done.stdout)
        self.assertIn("owner_credential_required", done.stdout)
        self.assertEqual(calls, ["keep"], "nothing kept, so nothing to unkeep")

    def test_an_accepted_keep_is_given_back(self):
        done, calls = self.run_lab(0)
        self.assertEqual(done.returncode, 7, done.stdout + done.stderr)
        self.assertNotIn("would not keep", done.stdout)
        self.assertEqual(calls, ["keep", "unkeep"])


if __name__ == "__main__":
    unittest.main()
