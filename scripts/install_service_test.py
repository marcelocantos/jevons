# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Exercise the replacement order without touching a registered service."""

import json
import os
from pathlib import Path
import plistlib
import sqlite3
import subprocess
import tempfile
import threading
import unittest
from unittest.mock import patch

import install_service as service
import sandbox
import schema_rollback


def _tripwire(name):
    def refuse(*args, **kwargs):
        raise AssertionError(f"install_service.{name}{args!r} would reach the real service or "
                             "its files; the test must patch it")
    return refuse


# These tests must never reach the live service. On 2026-12-18 a thread from a failed test
# outlived its patches, found the real names again, and ran `launchctl bootout` on the owner's
# service. So the real names are removed from the module for good, here, before any test runs:
# the label, paths and address point at nothing, and everything that touches launchd, the
# network, the disk image or the codesign tools raises until a test patches it. Patches restore
# to these tripwires, never to the real thing, so a late thread cannot get through either.
service.LABEL = "test.invalid.jevons-standalone"
service.TARGET = f"{service.DOMAIN}/{service.LABEL}"
for _name in ("PLIST", "PROGRAM", "LOCK", "LOG"):
    setattr(service, _name, Path("/nonexistent/install-service-tripwire") / _name.lower())
service.ADDRESS = "127.0.0.1:1"
for _name in ("run", "registered", "preflight", "HTTPConnection"):
    setattr(service, _name, _tripwire(_name))


def setUpModule():
    # The installer stops, replaces and restores a service.
    sandbox.require()


class ServiceInstallTest(unittest.TestCase):
    def test_wait_for_final_or_deadline(self):
        with patch.object(service, "dictating", side_effect=[True, True, False]), patch.object(service.time, "sleep") as pause:
            service.wait_for_dictation()
            self.assertEqual(pause.call_count, 2)
        with patch.object(service, "dictating", return_value=True), patch.object(service.time, "sleep") as pause:
            service.wait_for_dictation(0)
            pause.assert_not_called()

    def test_deployment_check_and_legacy_service(self):
        with tempfile.TemporaryDirectory() as root, patch.object(service, "LOG", Path(root) / "install.log"), patch.object(service, "HTTPConnection") as client:
            response = client.return_value.getresponse.return_value
            response.status = 404
            log = Path(root) / "jevons-standalone.log"
            log.write_text("date time device a pad time always listening on\n")
            self.assertFalse(service.dictating())
            log.write_text("date time device a pad time voice: listening {}\ndate time device b pad time voice: listening ended: done\n")
            self.assertTrue(service.dictating())
            response.status = 204
            self.assertFalse(service.dictating())
            response.status = 409
            self.assertTrue(service.dictating())
            response.status = 404
            log.write_text(log.read_text() + "date time device a pad time voice: listening ended: done\n")
            self.assertFalse(service.dictating())

    def test_current_and_rollback_hashes(self):
        import io
        import json
        with patch.object(service, "HTTPConnection") as client:
            for n in (64, 16, 32):
                reply = io.BytesIO(json.dumps({"entry": "jevons", "hash": "a"*n}).encode())
                reply.status = 200
                client.return_value.getresponse.return_value = reply
                if n == 32:
                    with self.assertRaises(ValueError):
                        service.bundle("synthetic")
                else:
                    self.assertEqual(service.bundle("synthetic"), "a"*n)

    def test_oversized_bundle_is_not_a_healthy_service(self):
        import io
        with patch.object(service, "HTTPConnection") as client:
            reply = io.BytesIO(b'{"entry":"jevons","hash":"' + b'a'*64 + b'"}' + b' '*(4 << 20))
            reply.status = 200
            client.return_value.getresponse.return_value = reply
            with self.assertRaises(ValueError):
                service.bundle("synthetic")

    def test_waits_until_registration_disappears(self):
        with patch.object(service, "wait_for_dictation") as wait, patch.object(service, "run") as run, \
             patch.object(service, "registered", side_effect=[True, True, False]) as registered:
            service.stop()
            wait.assert_called_once()
            run.assert_called_once_with("launchctl", "bootout", service.TARGET)
            self.assertEqual(registered.call_count, 3)

    def test_does_not_accept_a_retried_start(self):
        with patch.object(service, "run", return_value="pid = 100\nruns = 2\n"), \
             patch.object(service, "bundle", return_value="expected"):
            with self.assertRaises(RuntimeError):
                service.start("expected")

    def test_failed_start_restores_executable_before_registering_again(self):
        with tempfile.TemporaryDirectory() as root:
            program = Path(root) / "jevons-standalone"
            program.write_bytes(b"old")
            candidate = Path(root) / "candidate"
            candidate.write_bytes(b"new")
            plist = Path(root) / "agent.plist"
            plist.touch()
            history = []

            def start(expected):
                history.append(("start", program.read_bytes(), expected))
                if expected == "new-bundle":
                    raise RuntimeError("failed start")

            def stop():
                history.append(("stop", program.read_bytes()))

            def run(*args):
                if "ProgramArguments" in args:
                    return service.json.dumps([str(program), "serve", "--addr", service.ADDRESS])
                if "Label" in args:
                    return service.LABEL
                if "print" in args:
                    return f"program = {program}\nstate = running"
                if "rev-parse" in args:
                    return "new"
                self.fail(args)

            with patch.multiple(service, PROGRAM=program, PLIST=plist, run=run,
                                LOCK=Path(root) / "install.lock", LOG=Path(root) / "install.log",
                                missing_commits=lambda live, new: [],
                                revision=lambda path: path.read_text(),
                                preflight=lambda _: "new-bundle", bundle=lambda _: "old-bundle",
                                stop=stop, start=start, registered=lambda: True):
                with self.assertRaisesRegex(RuntimeError, "failed start"):
                    service.install(candidate)
            self.assertEqual(history, [
                ("stop", b"old"), ("start", b"new", "new-bundle"),
                ("stop", b"new"), ("start", b"old", "old-bundle"),
            ])
            self.assertEqual(program.read_bytes(), b"old")


class InstallGuardTest(unittest.TestCase):
    """An install must never replace the live build with a tree that lacks the live commit.

    Everything is scratch: a throwaway git repository, a fake executable and a fake launchd.
    Each commit's build is a file holding its own hash, so the "binary" names its revision.
    """

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.repo, text=True).strip()

    def commit(self, message, parent):
        self.git("checkout", "-q", "--detach", parent)
        self.git("commit", "-q", "--allow-empty", "-m", message)
        return self.git("rev-parse", "HEAD")

    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.root = Path(root.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.git("init", "-q")
        self.git("config", "user.name", "t")
        self.git("config", "user.email", "t@example.invalid")
        self.git("config", "commit.gpgsign", "false")
        self.git("commit", "-q", "--allow-empty", "-m", "base")
        self.base = self.git("rev-parse", "HEAD")
        # live is what the owner runs; later is a descendant; other branched from base and
        # lacks live, the way a second worker's branch lacked the first worker's commit.
        self.live = self.commit("live: the build the owner is running", self.base)
        self.later = self.commit("later: built on live", self.live)
        self.other = self.commit("other: a sibling branch", self.base)
        cwd = os.getcwd()
        os.chdir(self.repo)
        self.addCleanup(os.chdir, cwd)

        self.program = self.root / "jevons-standalone"
        self.program.write_text(self.live)
        self.plist = self.root / "agent.plist"
        self.home = self.root / "home"
        self.home.mkdir()
        self.plist.write_bytes(plistlib.dumps({"EnvironmentVariables": {"JEVONS_HOME": str(self.home)}}))
        self.lock = self.root / "install.lock"
        self.log = self.root / "install.log"
        self.history = []
        patcher = patch.multiple(
            service, PROGRAM=self.program, PLIST=self.plist, LOCK=self.lock, LOG=self.log,
            LOCK_WAIT=0.3, run=self.run_command, revision=lambda path: path.read_text().strip(),
            preflight=lambda _: "bundle", bundle=lambda _: "bundle",
            stop=lambda: self.history.append(("stop", self.program.read_text())),
            start=lambda expected: self.history.append(("start", self.program.read_text())),
            registered=lambda: True)
        patcher.start()
        self.addCleanup(patcher.stop)

    def run_command(self, *args):
        if "ProgramArguments" in args:
            return json.dumps([str(self.program), "serve", "--addr", service.ADDRESS])
        if "Label" in args:
            return service.LABEL
        if "print" in args:
            return f"program = {self.program}\nstate = running"
        return subprocess.check_output(args, cwd=self.repo, text=True).strip()

    def candidate_for(self, commit):
        """Check `commit` out and build it, as a worker does before installing."""
        self.git("checkout", "-q", "--detach", commit)
        path = self.root / ("candidate-" + commit[:8])
        path.write_text(commit)
        return path

    def entries(self):
        return [json.loads(line) for line in self.log.read_text().splitlines()]

    def test_tree_missing_the_live_commit_is_refused_and_names_it(self):
        candidate = self.candidate_for(self.other)
        with self.assertRaises(service.InstallRefused) as refused:
            service.install(candidate)
        message = str(refused.exception)
        self.assertIn(self.live[:8], message)
        self.assertIn("live: the build the owner is running", message)
        self.assertNotIn(self.base[:8], message)
        self.assertEqual(self.program.read_text(), self.live)
        self.assertEqual(self.history, [])
        self.assertEqual([e["outcome"] for e in self.entries()], ["refused"])

    def test_descendant_of_the_live_commit_proceeds(self):
        service.install(self.candidate_for(self.later))
        self.assertEqual(self.program.read_text(), self.later)
        self.assertEqual(self.history, [("stop", self.live), ("start", self.later)])
        entry = self.entries()[-1]
        self.assertEqual((entry["outcome"], entry["previous"], entry["revision"]),
                         ("installed", self.live, self.later))

    def test_override_proceeds_and_is_logged_with_what_it_dropped(self):
        service.install(self.candidate_for(self.other), override="rolling back the sibling work")
        self.assertEqual(self.program.read_text(), self.other)
        entry = self.entries()[-1]
        self.assertEqual(entry["outcome"], "override")
        self.assertEqual(entry["reason"], "rolling back the sibling work")
        self.assertEqual(entry["previous"], self.live)
        self.assertEqual(entry["revision"], self.other)
        self.assertTrue(any(self.live[:8] in line for line in entry["missing"]))

    def test_override_needs_a_reason(self):
        for reason in ("", "   "):
            with self.assertRaises(service.InstallRefused):
                service.install(self.candidate_for(self.other), override=reason)
        self.assertEqual(self.program.read_text(), self.live)

    def test_rollback_reinstalls_a_retained_build_through_the_same_guard(self):
        service.install(self.candidate_for(self.later))
        service.install(service.rollback_candidate(self.live[:8]), override="later is broken",
                        expect_head=False)
        self.assertEqual(self.program.read_text(), self.live)
        self.assertEqual(self.entries()[-1]["outcome"], "override")
        self.assertEqual(self.entries()[-1]["missing"][0][:8], self.later[:8])

    def test_rollback_without_a_reason_is_refused(self):
        service.install(self.candidate_for(self.later))
        with self.assertRaises(service.InstallRefused):
            service.install(service.rollback_candidate(self.live[:8]), expect_head=False)
        self.assertEqual(self.program.read_text(), self.later)

    def test_a_live_commit_this_repository_lacks_is_refused(self):
        self.program.write_text("f" * 40)
        with self.assertRaisesRegex(service.InstallRefused, "not in this repository"):
            service.install(self.candidate_for(self.later))

    def test_a_rollback_to_a_build_this_repository_lacks_goes_ahead_when_overridden(self):
        self.program.write_text("f" * 40)
        service.install(self.candidate_for(self.later), override="live build predates this clone")
        self.assertEqual(self.program.read_text(), self.later)
        self.assertEqual(self.entries()[-1]["outcome"], "override")

    def schema_history(self):
        """A live build that added a table and a column to the older build's chat database, and a
        chat database as it left it."""
        def build(message, parent, sql):
            self.git("checkout", "-q", "--detach", parent)
            path = self.repo / "internal/service/chat.sql"
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(sql)
            path.with_name("sync.go").write_text("package service\n\n//go:embed chat.sql\nvar chatDDL string\n")
            self.git("add", "-A")
            self.git("commit", "-q", "-m", message)
            return self.git("rev-parse", "HEAD")
        older = build("older", self.base, "CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT);")
        newer_sql = ("CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT, seen INTEGER);\n"
                     "CREATE TABLE secret_card (pk INTEGER PRIMARY KEY, label TEXT);")
        newer = build("newer", older, newer_sql)
        db = sqlite3.connect(self.home / "chat-scratch.db")
        db.executescript(newer_sql + """
            INSERT INTO message VALUES (1, 'kept words', 7);
            INSERT INTO secret_card VALUES (1, 'a card');
            CREATE TABLE _sqlift_state (key TEXT PRIMARY KEY, value TEXT);
            INSERT INTO _sqlift_state VALUES ('schema_hash', 'newer');""")
        db.close()
        self.program.write_text(newer)
        return older, newer

    def rows(self, path, sql):
        db = sqlite3.connect(path)
        try:
            return db.execute(sql).fetchall()
        finally:
            db.close()

    def test_going_back_takes_out_what_the_older_build_does_not_know_and_keeps_a_copy(self):
        older, newer = self.schema_history()
        chat = self.home / "chat-scratch.db"
        service.install(self.candidate_for(older), override="newer is broken", expect_head=False)
        self.assertEqual(self.rows(chat, "SELECT * FROM message"), [(1, "kept words")])
        self.assertEqual(self.rows(chat, "SELECT name FROM sqlite_master WHERE name = 'secret_card'"), [])
        self.assertEqual(self.rows(chat, "SELECT * FROM _sqlift_state"), [])
        [kept] = self.home.glob("schema-backups/*/chat-scratch.db")
        self.assertEqual(self.rows(kept, "SELECT * FROM message"), [(1, "kept words", 7)])
        self.assertEqual(self.rows(kept, "SELECT * FROM secret_card"), [(1, "a card")])
        self.assertEqual(kept.stat().st_mode & 0o777, 0o600)
        [entry] = [e for e in self.entries() if e["outcome"] == "schema"]
        self.assertEqual(entry["dropped"], ["chat-scratch.db: table secret_card (1 rows), column message.seen"])
        self.assertEqual(self.history, [("stop", newer), ("start", older)])

    def test_going_back_is_refused_when_the_databases_cannot_be_checked(self):
        # The build to go back to is in no repository this install can read: the older build might not
        # open the databases, and chat would fail while the service looked healthy.
        unknown = self.root / "candidate-unknown"
        unknown.write_text("e" * 40)
        with self.assertRaisesRegex(service.InstallRefused, "databases cannot be checked"):
            service.install(unknown, override="newer is broken", expect_head=False)
        self.assertEqual(self.program.read_text(), self.live)
        self.assertEqual(self.history, [])
        self.assertEqual(self.entries()[-1]["outcome"], "refused")
        with self.assertRaisesRegex(service.InstallRefused, "needs a reason"):
            service.install(unknown, override="newer is broken", expect_head=False, skip_schema_check=" ")
        # Only the explicit flag goes on, and it is logged.
        service.install(unknown, override="newer is broken", expect_head=False,
                        skip_schema_check="the databases are scratch")
        self.assertEqual(self.program.read_text(), "e" * 40)
        [entry] = [e for e in self.entries() if e["outcome"] == "schema-unchecked"]
        self.assertEqual(entry["reason"], "the databases are scratch")

    def test_going_back_is_refused_when_the_service_names_no_home(self):
        self.plist.write_bytes(plistlib.dumps({}))
        with self.assertRaisesRegex(service.InstallRefused, "names no JEVONS_HOME"):
            service.install(self.candidate_for(self.other), override="rolling back the sibling work")
        self.assertEqual(self.program.read_text(), self.live)
        self.assertEqual(self.history, [])
        service.install(self.candidate_for(self.other), override="rolling back the sibling work",
                        skip_schema_check="the home is not in the agent")
        self.assertEqual(self.program.read_text(), self.other)

    def test_going_back_is_refused_when_a_column_cannot_be_taken_out(self):
        older, newer = self.schema_history()
        chat = self.home / "chat-scratch.db"
        db = sqlite3.connect(chat)
        db.execute("CREATE INDEX message_seen ON message(seen)")
        db.commit()
        db.close()
        before = chat.read_bytes()
        with self.assertRaisesRegex(service.InstallRefused, r"will not drop column message\.seen"):
            service.install(self.candidate_for(older), override="newer is broken", expect_head=False)
        self.assertEqual(self.history, [])
        self.assertEqual(self.program.read_text(), newer)
        self.assertEqual(chat.read_bytes(), before)

    def test_going_forward_again_says_what_putting_the_copies_back_would_lose(self):
        older, newer = self.schema_history()
        chat = self.home / "chat-scratch.db"
        service.install(self.candidate_for(older), override="newer is broken", expect_head=False)
        [kept] = self.home.glob("schema-backups/*")
        # The older build goes on writing.
        db = sqlite3.connect(chat)
        db.execute("INSERT INTO message VALUES (2, 'written since')")
        db.commit()
        db.close()
        import contextlib
        import io
        said = io.StringIO()
        with contextlib.redirect_stdout(said):
            service.install(self.candidate_for(newer))
        text = said.getvalue()
        self.assertIn(str(kept), text)
        self.assertIn("1 of 2 rows of message are not in the copy", text)
        self.assertIn(schema_rollback.restore_command(self.home, kept), text)
        # The databases were not touched by saying so.
        self.assertEqual(self.rows(chat, "SELECT text FROM message ORDER BY pk"), [("kept words",), ("written since",)])
        # Putting them back is the whole database as it was, secret card and column included.
        schema_rollback.put_back(self.home, kept)
        self.assertEqual(self.rows(chat, "SELECT * FROM message"), [(1, "kept words", 7)])
        self.assertEqual(self.rows(chat, "SELECT * FROM secret_card"), [(1, "a card")])
        [before] = [p for p in self.home.glob("schema-backups/*") if p.name.endswith("before-restore")]
        self.assertEqual(self.rows(before / "chat-scratch.db", "SELECT text FROM message ORDER BY pk"),
                         [("kept words",), ("written since",)])

    def test_going_back_that_fails_to_start_puts_the_databases_back(self):
        older, newer = self.schema_history()
        chat = self.home / "chat-scratch.db"

        def start(expected):
            if self.program.read_text() == older:
                raise RuntimeError("failed start")
        with patch.object(service, "start", start):
            with self.assertRaisesRegex(RuntimeError, "failed start"):
                service.install(self.candidate_for(older), override="newer is broken", expect_head=False)
        self.assertEqual(self.program.read_text(), newer)
        self.assertEqual(self.rows(chat, "SELECT * FROM message"), [(1, "kept words", 7)])
        self.assertEqual(self.rows(chat, "SELECT * FROM secret_card"), [(1, "a card")])
        self.assertEqual(self.rows(chat, "SELECT value FROM _sqlift_state"), [("newer",)])

    def test_a_restore_that_cannot_be_done_still_puts_the_old_build_back_and_says_so(self):
        older, newer = self.schema_history()

        def start(expected):
            if self.program.read_text() == older:
                raise RuntimeError("failed start")
        with patch.object(service, "start", start), \
                patch.object(schema_rollback, "restore", side_effect=schema_rollback.CannotTakeOut("torn copy")):
            with self.assertRaisesRegex(RuntimeError, "failed start"):
                service.install(self.candidate_for(older), override="newer is broken", expect_head=False)
        self.assertEqual(self.program.read_text(), newer)
        self.assertIn("restore-failed", [e["outcome"] for e in self.entries()])

    def test_going_forward_leaves_the_databases_alone(self):
        older, newer = self.schema_history()
        self.program.write_text(older)
        chat = self.home / "chat-scratch.db"
        before = chat.read_bytes()
        service.install(self.candidate_for(newer))
        self.assertEqual(chat.read_bytes(), before)
        self.assertFalse((self.home / "schema-backups").exists())

    def test_the_build_already_running_is_not_installed_again(self):
        """2026-12-22 21:41:21: an install of the running build restarted the service anyway."""
        service.install(self.candidate_for(self.later))
        self.history.clear()
        service.install(self.candidate_for(self.later))
        self.assertEqual(self.history, [], "the same build restarted the service")
        self.assertEqual(self.entries()[-1]["outcome"], "unchanged")

    def test_a_second_build_of_the_live_commit_does_not_block_later_installs(self):
        """2026-12-25 10:56: one commit published from two checkouts gave two sets of bytes, and
        every later install refused the retained one as a rollback build."""
        retained = self.program.with_suffix("." + self.live[:8])
        retained.write_text(self.live + "\n")
        service.install(self.candidate_for(self.later))
        self.assertEqual(self.program.read_text(), self.later)
        self.assertEqual(retained.read_text(), self.live + "\n", "a retained build was overwritten")

    def test_a_retained_build_of_another_commit_is_refused(self):
        self.program.with_suffix("." + self.live[:8]).write_text(self.other)
        with self.assertRaisesRegex(ValueError, "rollback build"):
            service.install(self.candidate_for(self.later))
        self.assertEqual(self.history, [])

    def test_second_install_refuses_while_the_first_holds_the_lock(self):
        with service.hold(self.lock):
            with self.assertRaisesRegex(service.InstallRefused, "another install"):
                service.install(self.candidate_for(self.later))
        self.assertEqual(self.program.read_text(), self.live)
        self.assertEqual(self.history, [])

    def test_second_install_waits_then_is_judged_against_what_the_first_installed(self):
        """The incident: two branches install at once. The loser must see the winner's commit."""
        first_stopped = threading.Event()
        release = threading.Event()
        heads = threading.local()
        outcomes = {}

        def stop():
            first_stopped.set()
            self.assertTrue(release.wait(5))

        def install(name, commit):
            heads.commit = commit
            try:
                service.install(self.root / ("candidate-" + commit[:8]))
                outcomes[name] = "installed"
            except service.InstallRefused as error:
                outcomes[name] = str(error)

        for commit in (self.later, self.other):
            (self.root / ("candidate-" + commit[:8])).write_text(commit)
        threads = []

        def finish():
            """Always runs before the patches are undone, whether or not the test passed."""
            release.set()
            for thread in threads:
                thread.join(10)
                self.assertFalse(thread.is_alive(), "a thread outlived its test")
        self.addCleanup(finish)
        with patch.multiple(service, LOCK_WAIT=10, stop=stop,
                            head=lambda: heads.commit):
            winner = threading.Thread(target=install, args=("winner", self.later))
            threads.append(winner)
            winner.start()
            self.assertTrue(first_stopped.wait(5))
            loser = threading.Thread(target=install, args=("loser", self.other))
            threads.append(loser)
            loser.start()
            loser.join(0.3)
            self.assertTrue(loser.is_alive(), "the second install did not wait for the lock")
            release.set()
            winner.join(5)
            loser.join(5)
        self.assertEqual(outcomes["winner"], "installed")
        self.assertIn(self.later[:8], outcomes["loser"])
        self.assertEqual(self.program.read_text(), self.later)


class LiveCheckoutTest(unittest.TestCase):
    """An install is from a clean jevons/live checkout, or says why with --override."""

    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name).resolve() / "repo"
        self.root.mkdir()
        self.git("init", "-q", "-b", "master")
        for name in ("x.go", ".gitignore"):
            (self.root / name).write_text("ignored\n")
        self.git("add", ".")
        self.git("commit", "-qm", "first")
        self.git("switch", "-qc", "jevons/live")

    def git(self, *args, cwd=None):
        env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")} | service.GIT_ENV
        return subprocess.check_output(["git", "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
                                       cwd=cwd or self.root, env=env, text=True).strip()

    def refused(self, *words, root=None):
        with self.assertRaises(service.InstallRefused) as why:
            service.live_checkout(root or self.root)
        for word in words:
            self.assertIn(word, str(why.exception))

    def test_the_clean_live_head_installs_from_its_checkout_or_a_detached_one(self):
        (self.root / "scripts/__pycache__").mkdir(parents=True)
        for name in ("ignored", ".DS_Store", "go.work", "scripts/__pycache__/x.pyc"):
            (self.root / name).write_text("not a build's")
        head = self.git("rev-parse", "HEAD")
        self.assertEqual(service.live_checkout(self.root), head)
        export = self.root.parent / "export"
        self.git("worktree", "add", "-q", "--detach", str(export), head)
        self.assertEqual(service.live_checkout(export), head)
        # jevons/live moves on: what was checked out before is no longer it.
        self.git("commit", "-q", "--allow-empty", "-m", "second")
        self.refused("jevons/live is at", root=export)

    def test_another_commit_is_refused(self):
        self.git("switch", "-qc", "worker/x")
        self.git("commit", "-q", "--allow-empty", "-m", "side")
        self.refused("jevons/live is at")

    def test_changes_are_refused_however_git_is_told_to_hide_them(self):
        (self.root / "x.go").write_text("changed")
        self.refused("x.go")
        for flag in ("assume-unchanged", "skip-worktree"):
            with self.subTest(flag=flag):
                self.git("update-index", "--" + flag, "x.go")
                self.assertEqual(self.git("status", "--porcelain"), "")
                self.refused("x.go", "marked")
                self.git("update-index", "--no-" + flag, "x.go")
        (self.root / "x.go").write_text("ignored\n")
        (self.root / "zz.go").write_text("extra")
        self.git("config", "status.showUntrackedFiles", "no")
        self.refused("zz.go")
        (self.root / ".git/info/exclude").write_text("zz.go\n")
        self.refused("zz.go")
        with patch.dict(os.environ, {"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.worktree",
                                     "GIT_CONFIG_VALUE_0": "/nonexistent", "GIT_INDEX_FILE": "/nonexistent/index"}):
            self.refused("zz.go")

    def test_the_installer_says_how_to_do_it_anyway(self):
        with patch.object(service, "live_checkout", side_effect=service.InstallRefused("why")):
            with self.assertRaisesRegex(service.InstallRefused, "--override.*why"):
                service.require_live_checkout()


if __name__ == "__main__":
    unittest.main()
