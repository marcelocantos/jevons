# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A build number never goes down when jevons/live moves forward."""

import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import build_number

SCRIPT = Path(__file__).resolve().parent / "build_number.py"


class BuildNumberTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name) / "repo"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        self.env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                        GIT_AUTHOR_NAME="t", GIT_AUTHOR_EMAIL="t@example.com",
                        GIT_COMMITTER_NAME="t", GIT_COMMITTER_EMAIL="t@example.com")
        subprocess.run(["git", "init", "-q", "-b", "live", str(self.root)], check=True, env=self.env)

    def git(self, *args):
        return subprocess.check_output(["git", "-C", str(self.root), *args], text=True, env=self.env).strip()

    def commit(self, times=1):
        for _ in range(times):
            self.git("commit", "-q", "--allow-empty", "-m", "c")

    def test_it_rises_when_live_fast_forwards_to_a_branch_that_merged_live(self):
        self.commit()
        self.git("branch", "side")
        self.commit(5)  # live's own first-parent chain is now the longer one
        before = build_number.build_number(self.root)
        first_parents = int(self.git("rev-list", "--first-parent", "--count", "HEAD"))
        self.git("switch", "-q", "side")
        self.commit()
        self.git("merge", "-q", "--no-ff", "-m", "merge live", "live")
        self.git("switch", "-q", "live")
        self.git("merge", "-q", "--ff-only", "side")
        # The shape that stopped every publish: the old count went down.
        self.assertLess(int(self.git("rev-list", "--first-parent", "--count", "HEAD")), first_parents)
        self.assertGreater(build_number.build_number(self.root), before)

    def test_a_shallow_checkout_is_refused(self):
        self.commit(3)
        clone = self.root.parent / "shallow"
        subprocess.run(["git", "clone", "-q", "--depth", "1", self.root.as_uri(), str(clone)],
                       check=True, env=self.env)
        with self.assertRaises(SystemExit):
            build_number.build_number(clone)

    def test_the_command_the_builds_run_prints_both_forms(self):
        self.commit(3)
        run = lambda *args: subprocess.check_output(
            [sys.executable, "-I", "-B", str(SCRIPT), *args, str(self.root)], text=True, env=self.env).strip()
        self.assertEqual(run(), "3")
        self.assertEqual(run("--apple"), "1.0.3")
        self.assertEqual(build_number.apple_version(1412), "1.14.12")


if __name__ == "__main__":
    unittest.main()
