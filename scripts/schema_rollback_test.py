# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""schema_rollback: all databases as they were or all changed, and a clear word when sqlite refuses."""

import contextlib
import io
import hashlib
import json
import os
import shlex
import shutil
import signal
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

import sandbox
import schema_rollback as rollback

OLDER = "CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT);"
NEWER = "CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT, seen INTEGER);\n" \
        "CREATE TABLE secret_card (pk INTEGER PRIMARY KEY, label TEXT);"
SYNC = "package service\n\n//go:embed chat.sql\nvar chatDDL string\n"
META = "CREATE TABLE _sqlpipe_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);"  # as sqlpipe makes it


def setUpModule():
    # The tool rewrites, replaces and removes a home's databases.
    sandbox.require()


class SchemaRollbackTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix="schema-rollback."))
        self.addCleanup(lambda: shutil.rmtree(self.root, ignore_errors=True))
        self.home, self.tree = self.root / "home", self.root / "tree"
        (self.tree / "internal/service").mkdir(parents=True)
        self.home.mkdir()
        # The machine's real service may be running; the tests are about copies.
        patcher = patch.object(rollback, "service_running_on", return_value=False)
        patcher.start()
        self.addCleanup(patcher.stop)
        (self.tree / "internal/service/chat.sql").write_text(OLDER)
        (self.tree / "internal/service/sync.go").write_text(SYNC)
        for name in ("chat-a.db", "chat-b.db"):
            db = sqlite3.connect(self.home / name)
            db.executescript(NEWER + f"\nINSERT INTO message VALUES (1, '{name}', 9);"
                             "\nINSERT INTO secret_card VALUES (1, 'a card');")
            db.close()

    def test_unchanged_owner_and_referenced_picture_survive_rollback(self):
        key = hashlib.sha256(b"image").hexdigest()
        path = self.home / ("pictures-" + hashlib.sha256(b"scratch").hexdigest()) / key
        path.parent.mkdir()
        path.write_bytes(b"image")
        with contextlib.closing(sqlite3.connect(self.home / "owner.db")) as db:
            db.execute("CREATE TABLE owner_words (thread_id TEXT, pictures TEXT)")
            db.execute("INSERT INTO owner_words VALUES ('scratch',?)", (key + "#1,2,3,4",))
            db.commit()
        kept = rollback.backup_folder(self.home, "test")
        rollback.apply(self.plan(), kept)
        self.assertTrue(rollback.verified(kept / "owner.db"))
        path.unlink()
        rollback.keep_pictures(kept / "owner.db", kept, self.home)
        self.assertEqual(path.read_bytes(), b"image")

    def rows(self, name, sql):
        db = sqlite3.connect(self.home / name)
        try:
            return db.execute(sql).fetchall()
        finally:
            db.close()

    def plan(self):
        changes, _ = rollback.plan(self.home, rollback.in_tree(self.tree))
        return changes

    def test_a_failure_in_a_later_database_puts_the_earlier_ones_back(self):
        changes = self.plan()
        self.assertEqual([c["path"].name for c in changes], ["chat-a.db", "chat-b.db"])
        folder = rollback.backup_folder(self.home, "t")
        real = rollback.take_out

        def fail_on_the_second(db, change):
            real(db, change)
            if change["path"].name == "chat-b.db":
                raise RuntimeError("disk full")
        with patch.object(rollback, "take_out", fail_on_the_second):
            with self.assertRaisesRegex(RuntimeError, "disk full"):
                rollback.apply(changes, folder)
        for name in ("chat-a.db", "chat-b.db"):
            self.assertEqual(self.rows(name, "SELECT * FROM message"), [(1, name, 9)])
            self.assertEqual(self.rows(name, "SELECT * FROM secret_card"), [(1, "a card")])

    def test_a_column_sqlite_will_not_drop_is_said_plainly_before_anything_changes(self):
        db = sqlite3.connect(self.home / "chat-b.db")
        db.execute("CREATE INDEX message_seen ON message(seen)")
        db.commit()
        db.close()
        before = (self.home / "chat-b.db").read_bytes(), (self.home / "chat-a.db").read_bytes()
        with self.assertRaises(rollback.CannotTakeOut) as refused:
            self.plan()
        message = str(refused.exception)
        self.assertIn("chat-b.db", message)
        self.assertIn("message.seen", message)
        self.assertIn("Nothing was changed", message)
        self.assertEqual(((self.home / "chat-b.db").read_bytes(), (self.home / "chat-a.db").read_bytes()), before)

    def test_restore_says_what_it_would_lose_and_puts_the_whole_database_back(self):
        changes = self.plan()
        folder = rollback.backup_folder(self.home, "t")
        rollback.apply(changes, folder)
        db = sqlite3.connect(self.home / "chat-a.db")
        db.execute("INSERT INTO message VALUES (2, 'written since')")
        db.commit()
        db.close()
        lost = rollback.lost_by_restoring(self.home, folder)
        self.assertEqual(lost, ["chat-a.db: 1 of 2 rows of message are not in the copy (added or changed since)"])
        before = rollback.put_back(self.home, folder)
        self.assertEqual(self.rows("chat-a.db", "SELECT * FROM message"), [(1, "chat-a.db", 9)])
        self.assertEqual(self.rows("chat-a.db", "SELECT * FROM secret_card"), [(1, "a card")])
        self.assertEqual(self.rows("chat-a.db", "SELECT count(*) FROM message")[0][0], 1)
        self.assertEqual(sqlite3.connect(before / "chat-a.db").execute("SELECT count(*) FROM message").fetchone()[0], 2)
        self.assertEqual(rollback.latest_backup(self.home), folder.parent / max(p.name for p in folder.parent.iterdir()))

    def test_by_hand_a_refusal_is_a_message_not_a_traceback(self):
        db = sqlite3.connect(self.home / "chat-a.db")
        db.execute("CREATE INDEX message_seen ON message(seen)")
        db.commit()
        db.close()
        with patch("sys.argv", ["schema_rollback.py", "--home", str(self.home), "--tree", str(self.tree), "--apply"]):
            with self.assertRaisesRegex(SystemExit, "will not drop column message.seen"):
                with contextlib.redirect_stdout(io.StringIO()):
                    rollback.main()
        self.assertFalse((self.home / "schema-backups").exists())

    def hashes(self):
        return {name: self.rows(name, "SELECT * FROM message") for name in ("chat-a.db", "chat-b.db")}

    def test_a_copy_that_fails_after_writing_part_of_it_leaves_the_live_databases_untouched(self):
        changes = self.plan()
        folder = rollback.backup_folder(self.home, "t")
        real_fsync = rollback.fsync

        def disk_full_on_the_second(path, directory=False):
            if "chat-b.db" in str(path):
                # What a full disk does: a header is on disk under the temporary name, then it raises.
                Path(path).write_bytes(b"SQLite format 3\x00" + b"\0" * 100)
                raise OSError("no space left on device")
            return real_fsync(path, directory)
        with patch.object(rollback, "fsync", disk_full_on_the_second):
            with self.assertRaisesRegex(OSError, "no space"):
                rollback.apply(changes, folder)
        self.assertEqual(self.hashes(), {"chat-a.db": [(1, "chat-a.db", 9)], "chat-b.db": [(1, "chat-b.db", 9)]})
        for name in ("chat-a.db", "chat-b.db"):
            self.assertEqual(self.rows(name, "SELECT * FROM secret_card"), [(1, "a card")])
        self.assertFalse((folder / "chat-b.db").exists())
        self.assertEqual(list(folder.glob("*.partial")), [])

    def test_recording_a_database_before_its_copy_exists_would_restore_garbage_over_it(self):
        # The fault Grok found, seeded: the database is "done" and a torn file stands under the
        # backup's name. The restore must refuse it and leave the live database alone.
        changes = self.plan()
        folder = rollback.backup_folder(self.home, "t")
        (folder / "chat-a.db").write_bytes(b"SQLite format 3\x00" + b"\0" * 100)
        live = (self.home / "chat-a.db").read_bytes()
        with self.assertRaisesRegex(rollback.CannotTakeOut, "not a whole database"):
            rollback.restore(changes[:1], folder)
        self.assertEqual((self.home / "chat-a.db").read_bytes(), live)

    def test_put_back_refuses_a_torn_copy_too(self):
        folder = rollback.backup_folder(self.home, "t")
        (folder / "chat-a.db").write_bytes(b"SQLite format 3\x00" + b"\0" * 100)
        live = (self.home / "chat-a.db").read_bytes()
        with self.assertRaisesRegex(rollback.CannotTakeOut, "not a whole database"):
            rollback.put_back(self.home, folder)
        self.assertEqual((self.home / "chat-a.db").read_bytes(), live)

    def test_a_failure_in_take_out_after_a_complete_copy_restores_that_database(self):
        changes = self.plan()
        folder = rollback.backup_folder(self.home, "t")

        def fail_at_once(db, change):
            db.execute("DROP TABLE secret_card")
            raise RuntimeError("boom")
        with patch.object(rollback, "take_out", fail_at_once):
            with self.assertRaisesRegex(RuntimeError, "boom"):
                rollback.apply(changes, folder)
        self.assertTrue(rollback.verified(folder / "chat-a.db"))
        self.assertEqual(self.rows("chat-a.db", "SELECT * FROM secret_card"), [(1, "a card")])
        self.assertEqual(self.rows("chat-a.db", "SELECT * FROM message"), [(1, "chat-a.db", 9)])
        self.assertEqual(self.rows("chat-b.db", "SELECT * FROM secret_card"), [(1, "a card")])

    def test_restoring_keeps_the_live_database_aside_so_the_restore_can_be_undone(self):
        changes = self.plan()
        folder = rollback.backup_folder(self.home, "t")
        rollback.apply(changes, folder)
        db = sqlite3.connect(self.home / "chat-a.db")
        db.execute("INSERT INTO message VALUES (2, 'written since')")
        db.commit()
        db.close()
        before = rollback.restore(changes, folder)
        self.assertEqual(sqlite3.connect(before / "chat-a.db").execute("SELECT count(*) FROM message").fetchone()[0], 2)

    def test_restoring_reports_a_changed_row_and_quotes_the_command(self):
        changes = self.plan()
        folder = rollback.backup_folder(self.home, "t")
        rollback.apply(changes, folder)
        db = sqlite3.connect(self.home / "chat-a.db")
        db.execute("UPDATE message SET text = 'edited since' WHERE pk = 1")
        db.commit()
        db.close()
        lost = rollback.lost_by_restoring(self.home, folder)
        self.assertEqual(lost, ["chat-a.db: 1 of 1 rows of message are not in the copy (added or changed since)"])
        odd = Path("/a dir/it's here")
        self.assertEqual(shlex.split(rollback.restore_command(odd, odd / "f g"))[2:5],
                         ["--home", str(odd), "--restore"])

    def test_by_hand_apply_refuses_while_the_service_runs_unless_overridden(self):
        argv = ["schema_rollback.py", "--home", str(self.home), "--tree", str(self.tree), "--apply"]
        with patch.object(rollback, "service_running_on", return_value=True):
            with patch("sys.argv", argv):
                with self.assertRaisesRegex(SystemExit, "service is running"):
                    rollback.main()
            self.assertEqual(self.rows("chat-a.db", "SELECT count(*) FROM secret_card"), [(1,)])
            with patch("sys.argv", argv + ["--even-if-running"]), contextlib.redirect_stdout(io.StringIO()):
                rollback.main()
        self.assertEqual(self.rows("chat-a.db", "SELECT name FROM sqlite_master WHERE name = 'secret_card'"), [])


class FailingBackup:
    """sqlite3.connect() for a test: the Nth backup() of the run fails, after `pages` pages if given."""

    def __init__(self, fail_on, pages=None):
        self.fail_on, self.pages, self.calls = fail_on, pages, 0
        self.real_connect = sqlite3.connect

    def __call__(self, *args, **kwargs):
        return self.Connection(self, self.real_connect(*args, **kwargs))

    class Connection:
        def __init__(self, owner, real):
            self.owner, self.real = owner, real

        def __getattr__(self, name):
            return getattr(self.real, name)

        def backup(self, target, **kwargs):
            owner = self.owner
            owner.calls += 1
            target = getattr(target, "real", target)
            if owner.calls != owner.fail_on:
                return self.real.backup(target, **kwargs)
            if owner.pages:
                self.real.backup(target, pages=owner.pages)  # some of it is written, then:
            raise sqlite3.OperationalError("database or disk is full")


class LiveDatabaseIsNeverOverwrittenWithoutACopyTest(unittest.TestCase):
    """Grok r3: a safety copy that fails while the live database is readable must stop the restore."""

    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix="schema-rollback-wal."))
        self.addCleanup(lambda: shutil.rmtree(self.root, ignore_errors=True))
        self.home, self.folder = self.root / "home", self.root / "copies"
        self.home.mkdir()
        self.folder.mkdir()
        self.holders = []
        for name in ("chat-a.db", "chat-b.db"):
            db = sqlite3.connect(self.home / name)
            db.execute("PRAGMA journal_mode = WAL")
            db.execute("PRAGMA wal_autocheckpoint = 0")
            db.execute("CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT)")
            db.execute("INSERT INTO message VALUES (1, 'checkpointed')")
            db.execute(META)
            db.execute("INSERT INTO _sqlpipe_meta VALUES ('seq', '7')")
            db.commit()
            db.execute("PRAGMA wal_checkpoint(TRUNCATE)")
            sqlite3.connect(self.folder / name).executescript(  # the older copy to be put back
                "CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT); INSERT INTO message VALUES (9, 'old copy');"
                + META + "INSERT INTO _sqlpipe_meta VALUES ('seq', '4');")
            db.execute("INSERT INTO message VALUES (2, 'only in the wal')")
            db.commit()  # committed, but not in the main file: it lives in -wal while `db` stays open
            self.holders.append(db)
            self.addCleanup(db.close)
        self.assertGreater((self.home / "chat-a.db-wal").stat().st_size, 0)

    def rows(self, name):
        db = sqlite3.connect(self.home / name)
        try:
            return db.execute("SELECT pk, text FROM message ORDER BY pk").fetchall()
        finally:
            db.close()

    both = [(1, "checkpointed"), (2, "only in the wal")]

    def put_back_failing(self, fail_on, pages=None):
        failing = FailingBackup(fail_on, pages)
        with patch.object(sqlite3, "connect", failing):
            with self.assertRaisesRegex(rollback.CannotTakeOut, "was not replaced"):
                rollback.put_back(self.home, self.folder)

    def test_a_safety_copy_that_fails_leaves_the_live_database_with_its_wal_rows(self):
        # backup() #1 and #2 make the two copies ready; #3 is the safety copy of chat-a.db.
        self.put_back_failing(3)
        self.assertEqual(self.rows("chat-a.db"), self.both)
        self.assertEqual(self.rows("chat-b.db"), self.both)

    def test_a_safety_copy_that_fails_after_one_page_does_the_same(self):
        self.put_back_failing(3, pages=1)
        self.assertEqual(self.rows("chat-a.db"), self.both)
        self.assertEqual(self.rows("chat-b.db"), self.both)

    def test_a_refusal_on_a_later_database_puts_the_earlier_one_back(self):
        # backup() #3 copies chat-a aside, #4 replaces it, #5 is the copy of chat-b, which fails.
        self.put_back_failing(5)
        self.assertEqual(self.rows("chat-a.db"), self.both)
        self.assertEqual(self.rows("chat-b.db"), self.both)

    def test_a_file_that_is_not_a_database_is_kept_whole_with_its_log_and_can_be_put_back(self):
        live = self.home / "chat-a.db"
        for holder in self.holders:
            holder.close()
        raw = {suffix: bytes([65 + len(suffix)]) * 700 for suffix in ("", "-wal", "-shm")}
        for suffix, data in raw.items():
            (self.home / ("chat-a.db" + suffix)).write_bytes(data)
        calls = []
        real_overwrite = rollback.overwrite

        def second_fails(kept, target):
            calls.append(target.name)
            if len(calls) == 2:
                raise RuntimeError("boom")
            return real_overwrite(kept, target)
        with patch.object(rollback, "overwrite", second_fails):
            with self.assertRaisesRegex(RuntimeError, "boom"):
                rollback.put_back(self.home, self.folder, sequence_unknown=True)
        # The undo found the raw set and put the files back. (The -shm is only an index that sqlite
        # rebuilds from the log, and merely looking at the database touches it, so it is not compared.)
        for suffix in ("", "-wal"):
            self.assertEqual((self.home / ("chat-a.db" + suffix)).read_bytes(), raw[suffix])
        self.assertTrue((self.home / "chat-a.db-shm").is_file())
        self.assertTrue(live.is_file())

    def test_a_file_that_is_not_a_database_is_replaced_once_its_raw_set_is_kept(self):
        for holder in self.holders:
            holder.close()
        (self.home / "chat-a.db").write_bytes(b"not a database" * 100)
        (self.home / "chat-a.db-wal").write_bytes(b"w" * 300)
        before = rollback.put_back(self.home, self.folder, sequence_unknown=True)
        self.assertEqual(self.rows("chat-a.db"), [(9, "old copy")])
        self.assertEqual((before / "chat-a.db.unreadable").read_bytes(), b"not a database" * 100)
        self.assertEqual((before / "chat-a.db.unreadable-wal").read_bytes(), b"w" * 300)

    def test_restore_names_a_listed_database_that_has_no_copy_and_changes_nothing(self):
        (self.folder / "chat-b.db").unlink()
        changes = [{"path": self.home / "chat-a.db"}, {"path": self.home / "chat-b.db"}]
        with self.assertRaisesRegex(rollback.CannotTakeOut, "no copy of chat-b.db"):
            rollback.restore(changes, self.folder)
        self.assertEqual(self.rows("chat-a.db"), self.both)

    def test_copy_leaves_no_partial_files_of_any_kind(self):
        (self.root / "x.db.partial-wal").write_bytes(b"stale")
        rollback.copy(self.home / "chat-a.db", self.root / "x.db")
        self.assertEqual(sorted(p.name for p in self.root.glob("x.db*")), ["x.db"])

    def test_the_same_directory_by_another_spelling_is_the_same_place(self):
        link = self.root / "link"
        link.symlink_to(self.home)
        self.assertTrue(rollback.same_place(link, self.home))
        self.assertFalse(rollback.same_place(self.root / "nowhere", self.home))
        swapped = Path(str(self.home).swapcase())
        if swapped.exists():  # a case-insensitive volume
            self.assertTrue(rollback.same_place(swapped, self.home))


class ReadsTheBuildsOwnDDLTest(unittest.TestCase):
    """What a build opens its databases with is read from its Go source, whichever way it is put together."""

    def read(self, sync, **files):
        files = {f"internal/service/{name.replace('_', '.')}": text for name, text in files.items()}
        files["internal/service/sync.go"] = "package service\n\n" + sync
        return files.get

    def ddl(self, sync, name="chatDDL", **files):
        return rollback.ddl(self.read(sync, **files), "internal/service/sync.go", name)

    joined = ("//go:embed chat.sql\nvar chatBaseDDL string\n\n//go:embed applet.sql\nvar appletDDL string\n\n"
              'var chatDDL = chatBaseDDL + "\\n" + appletDDL\n')

    def test_every_part_of_a_joined_ddl_is_read(self):
        self.assertEqual(self.ddl(self.joined, chat_sql="A;", applet_sql="B;"), "A;\nB;")
        self.assertEqual(self.ddl("const chatDDL = `A;\nB;`\n"), "A;\nB;")
        self.assertEqual(self.ddl("//go:embed chat.sql\nvar chatDDL string\n", chat_sql="A;"), "A;")
        self.assertIsNone(self.ddl("const other = `A;`\n"))

    def test_a_ddl_it_cannot_read_whole_is_refused_and_never_read_in_part(self):
        for sync, files in (("var chatDDL = chatBaseDDL + parts()\n" + self.joined.split("var chatDDL")[0], {"chat_sql": "A;", "applet_sql": "B;"}),
                            ("var chatDDL = `A;` + missingDDL\n", {}),
                            (self.joined, {"chat_sql": "A;"})):
            with self.subTest(sync), self.assertRaises(rollback.CannotTakeOut):
                self.ddl(sync, **files)

    def test_the_build_before_sqlpipe_0_42_knows_the_applets(self):
        # Going back from 0.42 to this build proposed dropping `applet` from both chat databases.
        if subprocess.run(["git", "cat-file", "-e", "d658ef370^{commit}"], capture_output=True).returncode:
            self.skipTest("revision d658ef370 is not in this history: the public one starts at the import")
        read = rollback.at_revision("d658ef370")
        tables = {}
        for pattern, source, name in rollback.DATABASES:
            db = sqlite3.connect(":memory:")
            self.addCleanup(db.close)
            text = rollback.ddl(read, source, name)
            if pattern in ("owner.db", "presence.db", "car-history.db", "trust.db"):
                self.assertIsNone(text, "that build has no such database, so a rollback leaves it alone")
                continue
            db.executescript(text)
            tables[pattern] = set(rollback.shape(db))
        self.assertLessEqual({"applet", "notice", "landing", "secret_card"}, tables["chat-*.db"])
        self.assertEqual(tables["applets.db"], {"applet"})
        self.assertEqual(tables["notices.db"], {"notice"})
        self.assertIn("learned_term", tables["recognition.db"])

    def test_a_pads_own_tables_are_nothing_of_the_services_to_take_out(self):
        # The service keeps a copy of a pad's tables in that pad's database, and drops them at every open.
        home = Path(tempfile.mkdtemp(prefix="schema-rollback-copies."))
        self.addCleanup(lambda: shutil.rmtree(home, ignore_errors=True))
        db = sqlite3.connect(home / "chat-a.db")
        db.executescript("CREATE TABLE message (pk INTEGER PRIMARY KEY); CREATE TABLE newer (pk INTEGER PRIMARY KEY);"
                         "CREATE TABLE draft (pk INTEGER PRIMARY KEY); CREATE TABLE _device_table (name TEXT PRIMARY KEY);"
                         "INSERT INTO _device_table VALUES ('draft');")
        db.close()
        message = "CREATE TABLE message (pk INTEGER PRIMARY KEY);"
        def planned(ddl):
            changes, warnings = rollback.plan(home, self.read(f"const chatDDL = `{ddl}`\n"))
            self.assertEqual(warnings, [])
            return [set(change["tables"]) for change in changes]
        self.assertEqual(planned(message + "CREATE TABLE _device_table (name TEXT PRIMARY KEY);"), [{"newer"}])
        # A build from before them does not drop them, and would be stopped by them.
        self.assertEqual(planned(message), [{"newer", "draft", "_device_table"}])

    def test_a_database_it_does_not_list_is_said_and_not_passed_over(self):
        home = Path(tempfile.mkdtemp(prefix="schema-rollback-unlisted."))
        self.addCleanup(lambda: shutil.rmtree(home, ignore_errors=True))
        sqlite3.connect(home / "later.db").close()
        _, warnings = rollback.plan(home, self.read(self.joined, chat_sql="A;", applet_sql="B;"))
        self.assertEqual(len(warnings), 1)
        self.assertIn("later.db: not a database this tool knows", warnings[0])


class SequenceNeverGoesBackTest(unittest.TestCase):
    """A restored database goes on past what the pads hold, wherever the restore is interrupted."""

    COPY, LIVE = 10, 500  # the sequences of the copy, and of the live database, which the pads have reached

    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix="schema-rollback-sequence."))
        self.addCleanup(lambda: shutil.rmtree(self.root, ignore_errors=True))
        self.fresh()

    def fresh(self, live="whole"):
        self.home, self.folder, made = self.root / "home", self.root / "copies", self.root / "made"
        if not made.exists():
            made.mkdir()
            self.database(made / "copy", "copy", self.COPY)
            self.database(made / "live", "live", self.LIVE)
        for folder, text in ((self.home, "live"), (self.folder, "copy")):
            shutil.rmtree(folder, ignore_errors=True)
            folder.mkdir()
            for name in ("chat-a.db", "chat-b.db"):
                shutil.copyfile(made / text, folder / name)
        if live == "gone":
            (self.home / "chat-a.db").unlink()
        elif live == "unreadable":
            (self.home / "chat-a.db").write_bytes(b"not a database" * 100)

    def database(self, path, text, seq, meta=META):
        path.unlink(missing_ok=True)
        with contextlib.closing(sqlite3.connect(path)) as db:
            db.execute("PRAGMA journal_mode = WAL")
            db.executescript("CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT);" + meta)
            # Several pages, so that a kill can fall between two of them.
            db.executemany("INSERT INTO message (text) VALUES (?)", [(text + "." * 1000,)] * 8)
            if seq is not None:
                db.execute("INSERT INTO _sqlpipe_meta VALUES ('seq', ?)", (str(seq),))
            db.commit()

    def holds(self, name="chat-a.db"):
        """Whose rows the live database has ('live' or 'copy', never both) and its sequence."""
        with contextlib.closing(sqlite3.connect(self.home / name)) as db:
            self.assertEqual(db.execute("PRAGMA integrity_check").fetchall(), [("ok",)])
            [(text, count)] = db.execute("SELECT rtrim(text, '.'), count(*) FROM message GROUP BY 1").fetchall()
            self.assertEqual(count, 8)
            return text, int(db.execute("SELECT value FROM _sqlpipe_meta WHERE key = 'seq'").fetchone()[0])

    def command(self, *options):
        return subprocess.run([sys.executable, "-B", rollback.__file__, "--home", self.home,
                               "--restore", self.folder, "--sequence-unknown", *options],
                              text=True, capture_output=True)

    def test_command_preserves_damage_before_sqlite_can_touch_the_side_files(self):
        for damage in ("header", "table"):
            with self.subTest(damage=damage):
                self.fresh()
                path = self.home / "chat-a.db"
                with contextlib.closing(sqlite3.connect(path)) as db:
                    page, = db.execute("SELECT rootpage FROM sqlite_master WHERE name = 'message'").fetchone()
                    size, = db.execute("PRAGMA page_size").fetchone()
                with path.open("r+b") as file:
                    file.seek(0 if damage == "header" else (page - 1) * size)
                    file.write(b"broken")
                raw = {"": path.read_bytes(), "-wal": b"bad wal" * 100, "-shm": b"bad index" * 100}
                for suffix in ("-wal", "-shm"):
                    (self.home / (path.name + suffix)).write_bytes(raw[suffix])
                preview = self.command()
                self.assertEqual(preview.returncode, 0, preview.stderr)
                self.assertIn("cannot compare", preview.stdout)
                for suffix, data in raw.items():
                    self.assertEqual((self.home / (path.name + suffix)).read_bytes(), data)
                result = self.command("--apply")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn("cannot compare", result.stdout)
                self.assertEqual(self.holds()[0], "copy")
                before = rollback.latest_backup(self.home)
                for suffix, data in raw.items():
                    self.assertEqual((before / (path.name + ".unreadable" + suffix)).read_bytes(), data)

    def test_command_repeated_loss_and_a_recreated_database_pass_the_pad(self):
        previous = self.LIVE
        for recreated in (False, False, True):
            self.fresh("gone")
            if recreated:
                self.database(self.home / "chat-a.db", "live", 0)
            result = self.command("--apply")
            self.assertEqual(result.returncode, 0, result.stderr)
            text, seq = self.holds()
            self.assertEqual(text, "copy")
            self.assertGreater(seq, previous + 5)  # the pad saw five edits after the last restore
            previous = seq

    def test_command_uses_a_higher_bound_kept_with_the_backups(self):
        path = self.home / "chat-a.db"
        self.database(path, "live", time.time_ns() // 1_000)
        result = self.command("--apply")
        self.assertEqual(result.returncode, 0, result.stderr)
        previous = self.holds()[1]
        path.unlink()
        (self.home / rollback.MARKS).unlink()
        result = self.command("--apply")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertGreater(self.holds()[1], previous + 5)

    def test_command_undo_removes_a_database_that_was_missing(self):
        self.fresh("gone")
        second = self.home / "chat-b.db"
        second.chmod(0o400)  # sqlite can copy it but cannot overwrite it
        result = self.command("--apply")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("readonly", result.stderr)
        self.assertTrue((rollback.latest_backup(self.home) / second.name).is_file())
        self.assertEqual(self.holds(second.name), ("live", self.LIVE))
        self.assertEqual(list(self.home.glob("chat-a.db*")), [])

    def killed_at(self, event, **options):
        """Runs the restore in a process that is killed at its `event`th step; False when it got to the end first.

        A step is each side of every call that writes, and each page of every database written.
        """
        child = os.fork()
        if child == 0:
            left = [event]

            def step(*_):
                left[0] -= 1
                if left[0] == 0:
                    os.kill(os.getpid(), signal.SIGKILL)

            def stepped(real):
                def call(*args, **kwargs):
                    step()
                    result = real(*args, **kwargs)
                    step()
                    return result
                return call

            class Paged(sqlite3.Connection):
                def backup(self, target, **kwargs):
                    super().backup(target, pages=1, progress=step)

                def commit(self):
                    step()
                    super().commit()
                    step()
            try:
                sqlite3.connect = lambda *args, **kwargs: self.unflushed(*args, factory=Paged, **kwargs)
                os.replace = stepped(os.replace)
                for name in ("copy", "fsync", "overwrite", "keep_aside", "backup_folder"):
                    setattr(rollback, name, stepped(getattr(rollback, name)))
                rollback.put_back(self.home, self.folder, **options)
            except BaseException as failed:
                print("the restore failed by itself:", repr(failed), flush=True)
                os._exit(1)
            os._exit(0)
        _, status = os.waitpid(child, 0)
        if os.WIFSIGNALED(status):
            return True
        self.assertEqual(os.waitstatus_to_exitcode(status), 0)
        return False

    def test_a_restore_killed_at_any_step_leaves_the_pads_behind_and_a_retry_finishes_it(self):
        self.killed_everywhere("whole")

    def test_so_does_one_over_a_live_database_that_cannot_be_read(self):
        self.killed_everywhere("unreadable", sequence_unknown=True)

    def test_so_does_one_with_the_live_database_gone(self):
        self.killed_everywhere("gone", sequence_unknown=True)

    connect = staticmethod(sqlite3.connect)

    def unflushed(self, *args, **kwargs):
        db = self.connect(*args, **kwargs)
        db.execute("PRAGMA synchronous = OFF")
        return db

    def killed_everywhere(self, live, **first):
        # What a killed process has written, the next one reads, flushed to the disk or not. So nothing
        # here waits for the disk, which was nine tenths of the time; the order of the writes is the same.
        for patcher in (patch.object(os, "fsync", lambda _: None), patch.object(sqlite3, "connect", self.unflushed)):
            patcher.start()
            self.addCleanup(patcher.stop)
        event = 1
        while True:
            self.fresh(live)
            killed = self.killed_at(event, **first)
            if killed:
                for name in ("chat-a.db", "chat-b.db"):
                    if live != "whole" and name == "chat-a.db":
                        continue  # (it may still be gone)
                    text, seq = self.holds(name)
                    self.assertGreaterEqual(seq, self.LIVE, f"{live}, step {event}: {name} holds the {text}'s rows")
                    if text == "copy":
                        self.assertGreater(seq, self.LIVE, f"{live}, step {event}")
                try:
                    rollback.put_back(self.home, self.folder)  # as it was asked for, with no special option
                except rollback.CannotTakeOut as refused:
                    # Right only while nothing has been written down or replaced: nothing is lost by asking again.
                    self.assertNotEqual(live, "whole", refused)
                    self.assertFalse((self.home / rollback.MARKS).exists())
                    rollback.put_back(self.home, self.folder, sequence_unknown=True)
            for name in ("chat-a.db", "chat-b.db"):
                text, seq = self.holds(name)
                self.assertEqual(text, "copy", f"{live}, step {event}")
                self.assertGreater(seq, self.LIVE, f"{live}, step {event}")
            if not killed:
                break
            event += 1
        self.assertGreater(event, 50, "the steps were not found")

    def test_with_nothing_to_say_how_far_the_pads_are_it_refuses_and_changes_nothing(self):
        for live in ("gone", "unreadable"):
            self.fresh(live)
            before = {p.name: p.read_bytes() for p in self.home.iterdir()}
            with self.assertRaisesRegex(rollback.CannotTakeOut, "--sequence-unknown"):
                rollback.put_back(self.home, self.folder)
            self.assertEqual({p.name: p.read_bytes() for p in self.home.iterdir()}, before)
            floor = time.time_ns() // 1_000
            rollback.put_back(self.home, self.folder, sequence_unknown=True)
            for name in ("chat-a.db", "chat-b.db"):
                text, seq = self.holds(name)
                self.assertEqual(text, "copy")
                self.assertGreaterEqual(seq, floor)

    def test_a_live_database_lost_after_a_restore_is_bounded_by_what_that_restore_wrote_down(self):
        rollback.put_back(self.home, self.folder)
        first = self.holds()[1]
        (self.home / "chat-a.db").unlink()
        rollback.put_back(self.home, self.folder)
        self.assertEqual(self.holds(), ("copy", first + rollback.SEQUENCE_STEP))

    def test_a_live_sequence_that_is_missing_or_nonsense_is_not_taken_for_zero(self):
        for meta, seq in ((META, None), (META + "INSERT INTO _sqlpipe_meta VALUES ('seq', 'x');", None), ("", None)):
            self.fresh()
            self.database(self.home / "chat-a.db", "live", seq, meta)
            with self.assertRaisesRegex(rollback.CannotTakeOut, "not known"):
                rollback.put_back(self.home, self.folder)
        self.fresh()
        (self.home / "chat-a.db").write_bytes(b"")  # sqlite opens an empty file as a database
        with self.assertRaisesRegex(rollback.CannotTakeOut, "not known"):
            rollback.put_back(self.home, self.folder)

    def test_a_copy_without_its_sequence_row_gets_one_and_a_copy_without_the_table_is_refused(self):
        self.database(self.folder / "chat-a.db", "copy", None)
        rollback.put_back(self.home, self.folder)
        self.assertEqual(self.holds(), ("copy", self.LIVE + rollback.SEQUENCE_STEP))
        self.fresh()
        self.database(self.folder / "chat-a.db", "copy", None, meta="")
        with self.assertRaisesRegex(rollback.CannotTakeOut, "no sqlpipe sequence"):
            rollback.put_back(self.home, self.folder, sequence_unknown=True)
        self.assertEqual(self.holds(), ("live", self.LIVE))

    def test_a_copy_ahead_of_the_live_database_is_moved_on_from_its_own_place(self):
        self.database(self.folder / "chat-a.db", "copy", 900)
        rollback.put_back(self.home, self.folder)
        self.assertEqual(self.holds()[1], 900 + rollback.SEQUENCE_STEP)

    def test_a_record_that_cannot_be_read_is_not_taken_for_none(self):
        (self.home / rollback.MARKS).write_text("{")
        with self.assertRaisesRegex(rollback.CannotTakeOut, "cannot be read"):
            rollback.put_back(self.home, self.folder)
        self.assertEqual(self.holds(), ("live", self.LIVE))
        rollback.put_back(self.home, self.folder, sequence_unknown=True)
        self.assertEqual(json.loads((self.home / rollback.MARKS).read_text())["chat-a.db"], self.holds()[1])

    def test_undoing_a_failed_rollback_needs_no_live_database_for_its_bound(self):
        # The copies were taken a moment ago with the service stopped, so they are the bound themselves.
        (self.home / "chat-a.db").unlink()
        rollback.restore([{"path": self.home / "chat-a.db"}], self.folder)
        self.assertEqual(self.holds(), ("copy", self.COPY + rollback.SEQUENCE_STEP))

    def test_nothing_private_is_left_beside_the_copies(self):
        before = rollback.put_back(self.home, self.folder)
        self.assertEqual(sorted(p.name for p in before.iterdir() if not p.name.endswith(("-wal", "-shm"))), ["chat-a.db", "chat-b.db"])


if __name__ == "__main__":
    unittest.main()
