# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A publish installs the commit it was told to, and removes only its own checkout.

Nothing here builds or installs: what publish.py runs is recorded, and git works in repositories
the test makes.
"""

import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import publish

HEAD = "a" * 40


class PublishTest(unittest.TestCase):
    def main(self, *args, head=(HEAD, 508)):
        self.ran = []
        with (patch("sys.argv", ["publish.py", *args]),
              patch.object(publish, "run", side_effect=lambda *a, **k: self.ran.append(a)),
              patch.object(publish.install_pad, "live_origin", return_value="https://x.example"),
              patch.object(publish.install_pad, "live_head", side_effect=head if isinstance(head, list) else lambda want=None: head) as asked,
              patch.object(publish.install_pad, "publish_android") as android,
              patch.object(publish, "remove_checkout") as removed):
            self.asked, self.android, self.removed = asked, android, removed
            publish.main()

    def test_the_expected_head_is_what_is_checked(self):
        self.main("service", "--expect-head", HEAD, "--remove-checkout")
        self.asked.assert_called_with(HEAD)
        self.assertEqual(self.ran, [("make", "install-service")])
        self.removed.assert_called_once_with(publish.ROOT)
        with self.assertRaises(SystemExit):
            self.main("service", "--expect-head", "jevons/live")
        self.assertEqual(self.ran, [])

    def test_a_head_that_moved_during_the_build_installs_nothing_and_leaves_nothing(self):
        with self.assertRaises(SystemExit):
            self.main("android", "--hardware-id", "ABCD1234", "--expect-head", HEAD, "--remove-checkout",
                      head=[(HEAD, 508), SystemExit("jevons/live moved on")])
        self.assertEqual(len(self.ran), 1)
        self.android.assert_not_called()
        self.removed.assert_called_once_with(publish.ROOT)

    def test_only_a_publishs_own_checkout_is_removed(self):
        with tempfile.TemporaryDirectory() as scratch:
            base = Path(scratch).resolve()
            repo, own, other = base / "repo", base / "jevons-publish-aaaaaaaaa-abcdefgh", base / "jevons-live"

            def git(*args):
                subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args], check=True)
            git("init", "-q", str(repo))
            git("-C", str(repo), "commit", "-q", "--allow-empty", "-m", "first")
            for tree in (own, other):
                git("-C", str(repo), "worktree", "add", "-q", "--lock", "--detach", str(tree))
            (own / "built").write_text("x")
            named = base / "sub" / own.name
            named.mkdir(parents=True)
            for wrong in (repo, other, named):
                with self.assertRaises(SystemExit):
                    publish.remove_checkout(wrong)
                self.assertTrue(wrong.is_dir())
            with patch.object(publish.os, "chdir"):
                publish.remove_checkout(own)
            self.assertFalse(own.exists())


if __name__ == "__main__":
    unittest.main()
