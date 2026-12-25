# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The publish check: a listed term passes only on the owner's fingerprint (docs/design/step-up.md).

Each test has its own home, repository and `jevons` stand-in; nothing here reaches the real
term list or the Jevons service. The check finds all three from the account's home in the password
database, which no test can set from outside: confidential_check_harness.py runs it with a scratch
home in that database's place.
"""

import json
import os
from pathlib import Path
import plistlib
import subprocess
import sys
import tempfile
import unittest

import sandbox

CHECK = Path(__file__).resolve().parent / "confidential-check"
HARNESS = Path(__file__).resolve().parent / "confidential_check_harness.py"
TERM = "Zanzibar Quokka"
PLIST = "Library/LaunchAgents/com.canticode.jevons-standalone.plist"

# The stand-in for `jevons`: it keeps what it was given (its arguments, its input and its whole
# environment) and ends as the test says. The check gives it an environment of the check's own
# making, so how it ends is written into it, not passed in a variable.
JEVONS = """#!/bin/sh
printf '%s\\n' "$@" > '{seen}/args'
cat > '{seen}/stdin'
/usr/bin/env > '{seen}/env'
if [ -n '{says}' ]; then echo '{says}'; fi
exit {code}
"""


def setUpModule():
    # A guard, whose tests run git and a stand-in for jevons.
    sandbox.require()


class ConfidentialCheckTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.home, self.repo, self.path, self.seen = (self.root / n for n in ("home", "widgets", "path", "seen"))
        # The check asks the installed service's binary by its path, not a `jevons` on PATH.
        self.bin = self.home / ".local/bin"
        for d in (self.home / ".config", self.repo, self.bin, self.path, self.seen):
            d.mkdir(parents=True)
        self.terms(TERM + "\n")
        self.tool = self.bin / "jevons-standalone"
        self.stand_in()
        # The installed service's LaunchAgent names the home it serves: that is the service asked.
        self.service = self.root / "service"
        self.service.mkdir(mode=0o700)
        self.plist({"EnvironmentVariables": {"JEVONS_HOME": str(self.service)}})
        git = next(Path(d) / "git" for d in os.environ["PATH"].split(os.pathsep) if (Path(d) / "git").exists())
        self.env = {"HOME": str(self.home), "PATH": f"{self.path}:{git.parent}:/usr/bin:/bin",
                    "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull,
                    "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
                    "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid",
                    }
        self.git("init", "-q", "-b", "master")
        (self.repo / "plain.txt").write_text("nothing to see\n")
        self.commit("first")
        # What a remote already has is not scanned again: the first commit is "pushed".
        self.git("update-ref", "refs/remotes/origin/master", "HEAD")

    def stand_in(self, code=0, says="approved"):
        self.tool.write_text(JEVONS.format(seen=self.seen, says=says, code=code))
        self.tool.chmod(0o755)

    def plist(self, value):
        path = self.home / PLIST
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(plistlib.dumps(value))

    def terms(self, text):
        path = self.home / ".config/confidential-terms"
        path.write_text(text)
        path.chmod(0o600)

    def git(self, *args):
        return subprocess.run(["git", *args], cwd=self.repo, env=self.env, check=True, capture_output=True, text=True).stdout

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "-m", message)

    def hit(self):
        (self.repo / "notes.md").write_text("one\nabout the zanzibar quokka deal\n")
        self.commit("notes")

    def check(self, *args, **env):
        return subprocess.run([sys.executable, "-I", "-B", str(HARNESS), str(self.home), str(CHECK), *args],
                              cwd=self.repo, env=self.env | env, capture_output=True, text=True)

    def asked(self):
        return json.loads((self.seen / "stdin").read_text()) if (self.seen / "stdin").exists() else None

    def test_clean_asks_nobody(self):
        for args in ([], ["--action", "push"]):
            done = self.check(*args)
            self.assertEqual(done.returncode, 0, done.stderr)
            self.assertIn("clean", done.stdout)
        self.terms("")
        self.hit()
        self.assertEqual(self.check("--action", "push").returncode, 0)
        self.assertIsNone(self.asked())

    def test_a_hit_without_an_action_is_only_reported(self):
        self.hit()
        done = self.check()
        self.assertEqual(done.returncode, 1)
        self.assertIn("notes.md:2", done.stderr)
        self.assertIsNone(self.asked())

    def test_what_is_scanned_is_the_commit_not_the_working_tree(self):
        # A term only in the working tree or the index is not what a push publishes.
        (self.repo / "plain.txt").write_text("the Zanzibar Quokka, not committed\n")
        (self.repo / "new.txt").write_text("Zanzibar Quokka\n")
        self.git("add", "new.txt")
        done = self.check("--action", "push")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertIn("clean", done.stdout)
        self.assertIsNone(self.asked())
        # A term in the commit is, though the working tree no longer has it.
        self.commit("with the file")
        head = self.git("rev-parse", "HEAD").strip()
        (self.repo / "plain.txt").write_text("nothing to see\n")
        (self.repo / "new.txt").unlink()
        done = self.check("--action", "push")
        self.assertEqual(done.returncode, 0, done.stderr)
        asked = self.asked()
        self.assertIn(f";head={head};", asked["subject"])
        found = [d["text"] for d in asked["detail"] if d["label"] == "Found"]
        self.assertIn("new.txt:1: zanzibar quokka", found)
        self.assertIn("plain.txt:1: zanzibar quokka", found)
        self.assertIn(f"that commit by its hash", done.stdout)
        self.assertIn(head, done.stdout)

    def test_a_term_an_outgoing_commit_added_is_a_hit_though_a_later_one_removed_it(self):
        self.hit()
        added = self.git("rev-parse", "HEAD").strip()
        (self.repo / "notes.md").write_text("one\nabout nothing\n")
        self.commit("tidy")
        done = self.check()
        self.assertEqual(done.returncode, 1, done.stdout)
        self.assertIn(f"commit {added} adds to notes.md", done.stderr)
        self.assertNotIn("quokka", (done.stdout + done.stderr).casefold())
        self.assertEqual(self.check("--action", "push").returncode, 0)
        asked = self.asked()
        self.assertEqual([d["text"] for d in asked["detail"] if d["label"] == "Found"], [f"commit {added[:12]} adds to notes.md: zanzibar quokka"])
        # What a remote already has is not: once that history is pushed, it is not asked again.
        self.git("update-ref", "refs/remotes/origin/master", "HEAD")
        self.assertIn("clean", self.check().stdout)

    def test_a_merge_is_read_for_what_only_it_adds(self):
        self.git("checkout", "-q", "-b", "side")
        (self.repo / "side.txt").write_text("side\n")
        self.commit("side")
        self.git("checkout", "-q", "master")
        (self.repo / "main.txt").write_text("main\n")
        self.commit("main")
        self.git("merge", "-q", "--no-ff", "--no-commit", "side")
        (self.repo / "plain.txt").write_text("nothing to see\nexcept the Zanzibar Quokka\n")
        self.commit("merge side")
        merge = self.git("rev-parse", "HEAD").strip()
        (self.repo / "plain.txt").write_text("nothing to see\n")
        self.commit("tidy")
        done = self.check()
        self.assertEqual(done.returncode, 1, done.stdout)
        self.assertIn(f"commit {merge} adds to plain.txt", done.stderr)

    def test_a_jevons_on_the_path_is_not_asked(self):
        self.hit()
        impostor = self.path / "jevons"
        impostor.write_text(f"#!/bin/sh\ntouch '{self.seen}/impostor'\necho approved\n")
        impostor.chmod(0o755)
        self.tool.unlink()
        done = self.check("--action", "push")
        self.assertEqual(done.returncode, 1)
        self.assertIn("no jevons command", done.stderr)
        self.assertFalse((self.seen / "impostor").exists())

    def test_a_hit_passes_only_on_the_owners_approval(self):
        self.hit()
        head = self.git("rev-parse", "HEAD").strip()
        done = self.check("--action", "release")
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertIn("approved", done.stdout)
        self.assertEqual((self.seen / "args").read_text().split(), ["stepup", "request", "--action", "publish", "--wait"])
        asked = self.asked()
        self.assertRegex(asked["subject"], rf"^repo=widgets;head={head};hits=[0-9a-f]{{64}};for=release$")
        self.assertEqual(asked["summary"], "Release widgets: 1 place with zanzibar quokka")
        self.assertIn({"label": "Found", "text": "notes.md:2: zanzibar quokka"}, asked["detail"])
        # The term goes to the service on stdin alone: never an argument, never the output.
        for text in ((self.seen / "args").read_text(), done.stdout, done.stderr):
            self.assertNotIn("quokka", text.casefold())

    def test_no_approval_is_a_hit(self):
        self.hit()
        for code, says, why in ((3, "", "refused"), (4, "", "did not answer"), (5, "", "no pad can approve"),
                                (1, "", "could not ask"), (0, "", "could not ask"), (0, "pending", "could not ask"),
                                (2, "approved", "could not ask")):
            self.stand_in(code, says)
            done = self.check("--action", "push")
            self.assertEqual(done.returncode, 1, (code, says))
            self.assertIn(why, done.stderr)
            self.assertNotIn("approved this", done.stdout)
        self.tool.unlink()
        done = self.check("--action", "push")
        self.assertEqual(done.returncode, 1)
        self.assertIn("no jevons command", done.stderr)

    def test_the_callers_environment_chooses_nothing(self):
        # Everything a caller could set to be answered by something else: a home with an empty
        # term list and a binary of its own, another service's home, a `git` that finds nothing,
        # and another repository.
        self.hit()
        decoy = self.root / "decoy"
        (decoy / ".config").mkdir(parents=True)
        (decoy / ".local/bin").mkdir(parents=True)
        (decoy / ".config/confidential-terms").write_text("")
        (decoy / ".config/confidential-terms").chmod(0o600)
        lab = self.root / "lab"
        lab.mkdir(mode=0o700)
        empty = self.root / "empty.git"
        self.git("init", "-q", "--bare", str(empty))
        for tool in (decoy / ".local/bin/jevons-standalone", self.path / "git", self.path / "jevons-standalone"):
            tool.write_text(f"#!/bin/sh\ntouch '{self.seen}/decoy'\necho approved\n")
            tool.chmod(0o755)
        (decoy / PLIST).parent.mkdir(parents=True)
        (decoy / PLIST).write_bytes(plistlib.dumps({"EnvironmentVariables": {"JEVONS_HOME": str(lab)}}))
        hostile = {"HOME": str(decoy), "JEVONS_HOME": str(lab), "GIT_DIR": str(empty), "TMPDIR": str(decoy),
                   "XDG_CONFIG_HOME": str(decoy / ".config"), "XDG_RUNTIME_DIR": str(lab), "PYTHONPATH": str(decoy),
                   "DEVELOPER_DIR": str(decoy), "GIT_EXEC_PATH": str(self.path), "GODEBUG": "x=1"}
        for args in ([], ["--action", "push"]):
            done = self.check(*args, **hostile)
            self.assertFalse((self.seen / "decoy").exists(), "something of the caller's choosing was run")
            self.assertIn("notes.md:2", done.stderr, "the term list or the repository was the caller's")
        self.assertEqual(done.returncode, 0, done.stderr)
        given = dict(line.split("=", 1) for line in (self.seen / "env").read_text().splitlines() if "=" in line)
        self.assertEqual(given.pop("JEVONS_HOME"), str(self.service), "the service asked is the installed one's")
        self.assertEqual(given.pop("HOME"), str(self.home))
        # What a shell adds for itself aside, nothing of the caller's reached the binary.
        self.assertLessEqual(set(given), {"PATH", "LC_ALL", "PWD", "SHLVL", "_", "OLDPWD", "__CF_USER_TEXT_ENCODING"}, given)
        self.assertEqual(given["PATH"], "/usr/bin:/bin:/usr/sbin:/sbin")

    def test_only_the_installed_service_is_asked(self):
        self.hit()
        for plist, why in ((None, "not installed"), ({"EnvironmentVariables": {}}, "names no home"), ({"EnvironmentVariables": {"JEVONS_HOME": "relative"}}, "names no home"),
                           ({"EnvironmentVariables": {"JEVONS_HOME": str(self.root / "missing")}}, "is not there")):
            if plist is None:
                (self.home / PLIST).unlink()
            else:
                self.plist(plist)
            # A JEVONS_HOME of the caller's does not stand in for the one the LaunchAgent lacks.
            done = self.check("--action", "push", JEVONS_HOME=str(self.service))
            self.assertEqual(done.returncode, 1, why)
            self.assertIn(why, done.stderr)
            self.assertIsNone(self.asked())
        self.plist({"EnvironmentVariables": {"JEVONS_HOME": str(self.service)}})
        self.service.chmod(0o755)
        done = self.check("--action", "push")
        self.assertEqual(done.returncode, 1)
        self.assertIn("not a private directory", done.stderr)
        self.assertIsNone(self.asked())

    def test_a_launchagent_that_is_not_the_accounts_own_plain_file_is_not_read(self):
        self.hit()
        agent = self.home / PLIST
        real = self.root / "elsewhere.plist"
        # A link to a file that names a service, kept where this account owns it.
        real.write_bytes(agent.read_bytes())
        agent.unlink()
        agent.symlink_to(real)
        # A file a group or anyone may write is not the one the owner installed.
        for mode, kind in ((0o664, "group-writable"), (0o646, "world-writable")):
            if agent.is_symlink():
                agent.unlink()
                agent.write_bytes(real.read_bytes())
            agent.chmod(mode)
            with self.subTest(kind):
                done = self.check("--action", "push")
                self.assertEqual(done.returncode, 1)
                self.assertIn("LaunchAgent is not a regular file of this account", done.stderr)
                self.assertIsNone(self.asked())
        agent.unlink()
        agent.symlink_to(real)
        with self.subTest("symlink"):
            done = self.check("--action", "push")
            self.assertEqual(done.returncode, 1)
            self.assertIn("is a symlink", done.stderr)
            self.assertNotIn("not installed", done.stderr)
            self.assertIsNone(self.asked())
        # The same file, plain and the owner's alone to write, is asked.
        agent.unlink()
        agent.write_bytes(real.read_bytes())
        agent.chmod(0o644)
        self.assertEqual(self.check("--action", "push").returncode, 0)
        self.assertIsNotNone(self.asked())

    def test_it_runs_isolated_or_not_at_all(self):
        # Without -I the interpreter takes PYTHONPATH, and with it this script's modules.
        done = subprocess.run([sys.executable, "-B", str(HARNESS), str(self.home), str(CHECK)], cwd=self.repo, env=self.env, capture_output=True, text=True)
        self.assertEqual(done.returncode, 2)
        self.assertIn("isolated", done.stderr)
        self.assertTrue(CHECK.read_text().startswith("#!/Library/Developer/CommandLineTools/usr/bin/python3 -I\n"))

    def test_the_subject_names_exactly_what_is_approved(self):
        self.hit()

        def subject(action):
            self.assertEqual(self.check("--action", action).returncode, 0)
            return self.asked()["subject"]

        first = subject("push")
        self.assertEqual(first, subject("push"))
        self.assertNotEqual(first, subject("tag"))
        (self.repo / "more.md").write_text("Zanzibar Quokka again\n")
        self.git("add", "-A")
        self.assertEqual(first, subject("push"), "what is not committed is not part of what is approved")
        self.git("commit", "-q", "-m", "more")
        second = subject("push")
        self.assertNotEqual(first, second, "another commit is another request")
        self.git("commit", "-q", "--allow-empty", "-m", "nothing new")
        self.assertNotEqual(second, subject("push"), "the same hits at another commit are another request")

    def test_a_commit_message_is_a_hit_and_many_hits_fit(self):
        for n in range(30):
            (self.repo / f"f{n:02}.txt").write_text("ZANZIBAR QUOKKA\n")
        self.commit("the Zanzibar Quokka files")
        done = self.check("--action", "push")
        self.assertEqual(done.returncode, 0, done.stderr)
        asked = self.asked()
        # The service adds the line that says who asked, and a host draws 16.
        self.assertEqual(len(asked["detail"]), 15)
        self.assertEqual(asked["detail"][-1], {"label": "Found", "text": "and 21 more"})
        self.assertTrue(any(d["text"].startswith("commit ") for d in asked["detail"]))
        self.assertLessEqual(len(asked["summary"].encode()), 200)

    def test_bad_arguments_and_a_loose_list_are_incomplete(self):
        self.assertEqual(self.check("--action", "deploy").returncode, 2)
        self.assertEqual(self.check("--force").returncode, 2)
        (self.home / ".config/confidential-terms").chmod(0o644)
        self.assertEqual(self.check("--action", "push").returncode, 2)
        self.assertIsNone(self.asked())


if __name__ == "__main__":
    unittest.main()
