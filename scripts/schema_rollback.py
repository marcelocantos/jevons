# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Make the service's databases openable by an older build (a rollback).

A build opens each of its sqlpipe databases with the DDL it was compiled with, and sqlpipe
refuses a migration that would drop anything. So a database that a newer build has added a
table or a column to stops the older build: chat fails while the service looks healthy.

This takes those tables and columns out of the database, after copying the whole database
aside, so nothing is lost: rows of every table and column the older build knows stay where
they are, and the rest are in the copy. install_service.py does it for any install that goes
back. By hand, on a stopped service or on copies:

    python3 scripts/schema_rollback.py --home DIR --revision HASH             # say what would go
    python3 scripts/schema_rollback.py --home DIR --revision HASH --apply     # take it out

Going forward again, the newer build opens the databases as the older one left them: its tables
come back empty and its columns hold their defaults. The copy taken before is the only place
the rows were, and it also lacks whatever the older build wrote since. To put it back, on a
stopped service (the whole database, not a merge; the databases as they are now are kept too):

    python3 scripts/schema_rollback.py --home DIR --restore FOLDER            # say what would be lost
    python3 scripts/schema_rollback.py --home DIR --restore FOLDER --apply    # put the copy back

A restored chat database goes on from a sequence past any a pad can hold (next_sequence), or the
pads would ignore its changes. With the replaced database missing or unreadable and no earlier
restore on record, nothing says what they hold, and the restore is refused; --sequence-unknown
uses the clock as a sequence floor even if a newly created database has a readable sequence.
Check the clock before using that option after losing both the database and the restore record.
"""

import argparse
import contextlib
from collections import Counter
import fnmatch
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import shlex
import shutil
import sqlite3
import subprocess
import tempfile
import time


class CannotTakeOut(Exception):
    """The older build cannot be made able to open a database; nothing has been changed."""


# Each database under JEVONS_HOME, and the Go file and name of the DDL a build opens it with. The
# DDL itself is read from the build's own Go source, so it cannot drift from what the build does;
# plan() says so when a database is not listed here (schemarollback_test.go holds both to account).
# A build that does not declare the name does not open that database, which is then left alone.
CHAT = "chat-*.db"  # the ones the pads replicate
DATABASES = (
    (CHAT, "internal/service/sync.go", "chatDDL"),
    ("notices.db", "internal/service/sync.go", "noticeDDL"),
    ("applets.db", "internal/service/sync.go", "appletDDL"),
    ("recognition.db", "internal/service/recognition_learning.go", "learnedDDL"),
    ("owner.db", "internal/service/ownerwords.go", "ownerDDL"),
    ("presence.db", "internal/service/sync.go", "presenceDDL"),
    ("car-history.db", "internal/service/carhistory.go", "carHistoryDDL"),
    ("trust.db", "internal/service/sync.go", "trustDDL"),
)
# sqlite's own tables, and those sqlpipe and sqlift keep, which no migration looks at.
SERVICE_LABEL = "com.canticode.jevons-standalone"
OWN = ("sqlite_", "_sqlpipe_", "_sqlift_")


def quoted(name):
    return '"' + name.replace('"', '""') + '"'


def at_revision(revision):
    """Reads a file as `revision` has it; None when it has no such file."""
    def read(path):
        shown = subprocess.run(["git", "show", f"{revision}:{path}"], capture_output=True, text=True)
        return shown.stdout if shown.returncode == 0 else None
    return read


def in_tree(root):
    def read(path):
        found = Path(root) / path
        return found.read_text() if found.is_file() else None
    return read


GO_TERM = re.compile(r'\s*(?:`(?P<raw>[^`]*)`|"(?P<text>(?:[^"\\\n]|\\n)*)"|(?P<name>[A-Za-z_]\w*))[ \t]*')


def ddl(read, path, name):
    """The DDL a build keeps under the Go name `name`; None when the build declares no such name.

    It is an embedded file, or strings and other such names added together. Anything else is refused
    rather than read in part: a table missed here is one a rollback drops.
    """
    source = read(path) or ""
    embedded = re.search(rf"^//go:embed (\S+)\nvar {name} string$", source, re.MULTILINE)
    if embedded:
        text = read(str(Path(path).parent / embedded[1]))
        if text is None:
            raise CannotTakeOut(f"the older build's {name} embeds {embedded[1]}, which it does not have")
        return text
    declared = re.search(rf"^(?:const|var) {name} = ", source, re.MULTILINE)
    if not declared:
        return None
    unreadable = CannotTakeOut(f"cannot read the older build's {name} in {path}, so what it knows is not known")
    whole, at = "", declared.end()
    while True:
        term = GO_TERM.match(source, at)
        if not term:
            raise unreadable
        at = term.end()
        if term["name"]:
            text = ddl(read, path, term["name"])
            if text is None:
                raise unreadable
        else:
            text = term["raw"] if term["raw"] is not None else term["text"].replace("\\n", "\n")
        whole += text
        if source[at:at + 1] == "+":
            at += 1
        elif source[at:at + 1] in ("", "\n"):
            return whole
        else:
            raise unreadable


# In a chat database, the names of the tables that are copies of the device's own. A build that keeps
# the list drops them whenever it opens the file, so they are nothing of its for a rollback to take out.
DEVICE_TABLES = "_device_table"


def device_copies(db, known):
    """The device's own tables in `db`, when the build that will open it (`known`) drops them itself."""
    if DEVICE_TABLES not in known or DEVICE_TABLES not in shape(db):
        return set()
    return {name for (name,) in db.execute(f"SELECT name FROM {DEVICE_TABLES}")}


def shape(db):
    """The application's tables and their columns."""
    names = [name for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table'")
             if not name.startswith(OWN)]
    return {name: [row[1] for row in db.execute(f"PRAGMA table_info({quoted(name)})")] for name in names}


def open_read_only(path):
    return sqlite3.connect(Path(path).resolve().as_uri() + "?mode=ro", uri=True)


def plan(home, read):
    """What a build reading its DDL through `read` does not know, database by database.

    Returns (changes, warnings). Nothing is changed. A change is {path, tables: {name: rows},
    columns: {table: [name]}}.
    """
    changes, warnings = [], []
    for path in sorted(Path(home).glob("*.db")):
        if not any(fnmatch.fnmatch(path.name, pattern) for pattern, _, _ in DATABASES):
            warnings.append(f"{path.name}: not a database this tool knows, so it was not compared; add it to DATABASES")
    for pattern, source, name in DATABASES:
        found = sorted(Path(home).glob(pattern))
        if not found:
            continue
        text = ddl(read, source, name)
        if text is None:
            warnings.append(f"{pattern}: the older build has no {name} in {source} to compare with; left as it is")
            continue
        scratch = sqlite3.connect(":memory:")
        scratch.executescript(text)
        known = shape(scratch)
        scratch.close()
        for path in found:
            db = open_read_only(path)
            try:
                copies = device_copies(db, known)
                live = {name: columns for name, columns in shape(db).items() if name not in copies}
                tables = {name: db.execute(f"SELECT count(*) FROM {quoted(name)}").fetchone()[0]
                          for name in live if name not in known}
                columns = {name: [c for c in live[name] if c not in known[name]]
                           for name in live if name in known}
                columns = {name: extra for name, extra in columns.items() if extra}
            finally:
                db.close()
            if live and not set(live) & set(known):
                # Nothing in common is a comparison gone wrong, not a newer schema.
                warnings.append(f"{path.name}: the older build knows none of its tables; left as it is")
            elif tables or columns:
                change = {"path": path, "tables": tables, "columns": columns}
                check_droppable(path, change)
                changes.append(change)
    return changes, warnings


def take_out(db, change):
    """Drops what the older build does not know, in a transaction the caller owns."""
    for name in change["tables"]:
        db.execute(f"DROP TABLE {quoted(name)}")
    for table, extra in change["columns"].items():
        for column in extra:
            try:
                db.execute(f"ALTER TABLE {quoted(table)} DROP COLUMN {quoted(column)}")
            except sqlite3.OperationalError as refused:
                raise CannotTakeOut(
                    f"{change['path'].name}: sqlite will not drop column {table}.{column} ({refused}). "
                    "An index, a trigger, a view, a key or a constraint uses it. Nothing was changed. "
                    "Take that out by hand on a copy of the database, or go back to a build that has "
                    "the column, and try again.") from refused


def check_droppable(path, change):
    """Takes `change` out of a copy of the database, in memory, so a refusal comes before anything is changed."""
    scratch = sqlite3.connect(":memory:")
    source = open_read_only(path)
    try:
        source.backup(scratch)
        scratch.execute("BEGIN")
        take_out(scratch, change)
    finally:
        source.close()
        scratch.close()


def describe(change):
    gone = [f"table {name} ({rows} rows)" for name, rows in sorted(change["tables"].items())]
    gone += [f"column {table}.{column}" for table, extra in sorted(change["columns"].items()) for column in extra]
    return f"{change['path'].name}: {', '.join(gone)}"


def verified(path):
    """True when `path` is a whole, readable database: it opens, passes sqlite's own check, and counts."""
    try:
        if not Path(path).is_file() or Path(path).stat().st_size == 0:
            return False
        db = open_read_only(path)
        try:
            if db.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
                return False
            for name in shape(db):
                db.execute(f"SELECT count(*) FROM {quoted(name)}").fetchone()
            return True
        finally:
            db.close()
    except sqlite3.Error:
        return False


def fsync(path, directory=False):
    descriptor = os.open(path, os.O_RDONLY | (os.O_DIRECTORY if directory else 0))
    try:
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def copy(source, destination):
    """The whole of one database into a new file, with what is still in its write-ahead log.

    The copy is written under a temporary name, synced, checked, and only then renamed to
    `destination`. So `destination` exists only if it is complete: a copy that fails partway (a full
    disk) leaves nothing under the name that anything trusts.
    """
    destination = Path(destination)
    if destination.exists():
        raise FileExistsError(destination)
    partial = destination.with_name(destination.name + ".partial")
    partial.unlink(missing_ok=True)
    os.close(os.open(partial, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600))
    try:
        into = sqlite3.connect(partial)
        source_db = sqlite3.connect(source)
        try:
            source_db.backup(into)
        finally:
            source_db.close()
            into.close()
        if not verified(partial):
            raise CannotTakeOut(f"the copy of {Path(source).name} did not verify; it was not kept")
        fsync(partial)
        os.replace(partial, destination)
        fsync(destination.parent, directory=True)
    except BaseException:
        partial.unlink(missing_ok=True)
        raise
    finally:
        # sqlite leaves these beside the temporary name if it was in WAL mode; they mean nothing
        # once the file has been renamed away from them.
        for suffix in ("-wal", "-shm", "-journal"):
            partial.with_name(partial.name + suffix).unlink(missing_ok=True)


def overwrite(kept, live):
    """Replaces the database at `live` with the verified copy `kept`, in one sqlite transaction.

    The copy is checked first, so a torn one is refused before anything is touched. sqlite holds one
    transaction on the live file from the first page to the last, so whoever opens it after a process
    killed part way finds the old database whole or the new one, never a mixture, and a connection
    still open on it sees the change (a file renamed over it would leave that one on the old file).
    """
    if not verified(kept):
        raise CannotTakeOut(f"{kept} is not a whole database; it was not put back")
    into = sqlite3.connect(live)
    source_db = sqlite3.connect(kept)
    try:
        source_db.backup(into)
    finally:
        source_db.close()
        into.close()


def backup_folder(home, label):
    """A new folder, whose name sorts after those made before it (a second one within a second included)."""
    made = f"{time.strftime('%Y%m%d-%H%M%S')}-{os.getpid()}"
    for again in ("", *(f".{n}" for n in range(1, 10))):
        folder = Path(home) / "schema-backups" / f"{made}{again}-{label}"
        with contextlib.suppress(FileExistsError):
            folder.mkdir(parents=True, mode=0o700)
            return folder
    raise FileExistsError(folder)


def keep_pictures(database, source, destination):
    """A picture is immutable. Restore missing content without replacing any other file."""
    with contextlib.closing(open_read_only(database)) as db:
        if not {"thread_id", "pictures"} <= set(shape(db).get("owner_words", [])):
            return
        for thread, pictures in db.execute("SELECT DISTINCT thread_id, pictures FROM owner_words WHERE pictures != ''"):
            directory = "pictures-" + hashlib.sha256(thread.encode()).hexdigest()
            for ref in pictures.splitlines():
                key = ref.partition("#")[0]
                if not re.fullmatch("[0-9a-f]{64}", key):
                    raise CannotTakeOut("Invalid owner picture reference")
                old, new = source / directory / key, destination / directory / key
                if any(path.is_symlink() or path.parent.is_symlink() for path in (old, new)):
                    raise CannotTakeOut("Unexpected link in owner pictures")
                if new.exists():
                    if hashlib.sha256(new.read_bytes()).hexdigest() != key:
                        raise CannotTakeOut("Owner picture does not match its name")
                    continue
                if not old.is_file() or hashlib.sha256(old.read_bytes()).hexdigest() != key:
                    raise CannotTakeOut(f"Missing or damaged owner picture {key}")
                new.parent.mkdir(mode=0o700, exist_ok=True)
                with tempfile.NamedTemporaryFile(dir=new.parent) as temp:
                    with old.open("rb") as reader:
                        shutil.copyfileobj(reader, temp)
                    temp.flush()
                    os.fsync(temp.fileno())
                    os.link(temp.name, new)


def apply(changes, folder):
    """Copies each database into `folder`, then takes out what the older build does not know.

    The service must be stopped. If any database fails, those already changed are put back from
    `folder` before the error goes on, so the databases are all as they were or all changed. A
    database counts as done only once its copy is whole and checked.
    """
    if changes:
        owner = changes[0]["path"].parent / "owner.db"
        if owner.is_file():
            kept_owner = Path(folder) / owner.name
            copy(owner, kept_owner)
            keep_pictures(kept_owner, owner.parent, Path(folder))
    done = []
    try:
        for change in changes:
            path = change["path"]
            kept = Path(folder) / path.name
            if path.name != "owner.db":
                copy(path, kept)  # `kept` exists only once complete
            if counts(kept) != counts(path):
                raise CannotTakeOut(f"{path.name}: the copy does not hold what the database holds; nothing was changed")
            done.append(change)
            db = sqlite3.connect(path, isolation_level=None)
            try:
                db.execute("BEGIN IMMEDIATE")
                take_out(db, change)
                # sqlift records the schema it left and refuses one changed behind its back. With no
                # record it takes the database as it finds it, and records it again.
                if db.execute("SELECT 1 FROM sqlite_master WHERE name = '_sqlift_state'").fetchone():
                    db.execute("DELETE FROM _sqlift_state WHERE key = 'schema_hash'")
                db.execute("COMMIT")
            finally:
                db.close()  # (an open transaction is rolled back)
    except BaseException as error:
        try:
            restore(done, folder)
        except BaseException as second:
            raise CannotTakeOut(f"{error!r}; and putting the databases back failed too: {second}. "
                                f"The copies are in {folder}.") from error
        raise


def restore(changes, folder):
    """Puts back every database that apply() copied into `folder`; returns where the ones it replaced went.

    A database listed in `changes` with no copy in `folder` is an error (apply() records one before it
    touches it), so it is refused, naming it, and nothing is replaced; so is a copy that is not whole.
    """
    missing = [change["path"].name for change in changes if not (Path(folder) / change["path"].name).exists()]
    if missing:
        raise CannotTakeOut(f"no copy of {', '.join(missing)} in {folder}, so nothing was put back")
    pairs = [(Path(folder) / change["path"].name, change["path"]) for change in changes]
    return replace_all(pairs, pairs[0][1].parent if pairs else None, just_taken=True)


def replace_all(pairs, home, *, just_taken=False, sequence_unknown=False):
    """Replaces each live database with its copy, as (copy, live) pairs; the live ones are kept aside first.

    Each copy is first made ready under a private name, whole, checked and with its sequence already
    moved on, and that is what replaces the live database, in one transaction: there is no moment at
    which the live file holds the copy's rows and the copy's old sequence. How far each will have got
    is written down (MARKS) before any is replaced, for a retry that finds the live one gone.

    Nothing is touched until every copy is ready, and a failure part way puts back what was already
    replaced, so the whole is done or none of it. Returns the folder holding the replaced databases
    (None when there was nothing to do), so that a restore can itself be undone.
    """
    pairs = list(pairs)
    if not pairs:
        return None
    unfit = [str(kept) for kept, _ in pairs if not verified(kept)]
    if unfit:
        raise CannotTakeOut("not a whole database, so not put back: " + ", ".join(unfit))
    marks = read_marks(home, sequence_unknown)
    # A known-sequence restore may have stepped ahead of the clock. Keep a copy
    # of the bounds with the backups in case the live files are lost together.
    archive = Path(home) / "schema-backups"
    saved = read_marks(archive, unknown=True)
    if sequence_unknown:
        for name, value in saved.items():
            marks[name] = max(value, marks.get(name, 0))
    targets, damaged = {}, set()
    for kept, live in pairs:
        with inspect_live(live) as db:
            if db is None:
                damaged.add(live)
            reached = read_sequence(db) if db is not None else None
            targets[live] = next_sequence(kept, reached, marks.get(live.name), just_taken=just_taken,
                                          unknown=sequence_unknown)
    before = backup_folder(home, "before-restore")
    ready = {live: before / (live.name + ".ready") for _, live in pairs}
    done = []
    try:
        for kept, live in pairs:
            if live.name == "owner.db":
                keep_pictures(kept, kept.parent, live.parent)
                if live not in damaged:
                    keep_pictures(live, live.parent, before)
            prepare(kept, ready[live], targets[live])
        moved = {live.name: target for live, target in targets.items() if target is not None}
        if moved:
            write_marks(home, marks | moved)
            for name, value in moved.items():
                saved[name] = max(value, saved.get(name, 0))
            write_marks(archive, saved)
        try:
            for _, live in pairs:
                keep_aside(live, before, raw=live in damaged)
                done.append(live)
                if live in damaged:
                    # Only remove originals once the whole raw set is durable and undo is armed.
                    for suffix in SIDE_FILES:
                        (live.parent / (live.name + suffix)).unlink(missing_ok=True)
                overwrite(ready[live], live)
                if targets[live] is not None and sequence(live) != targets[live]:
                    raise CannotTakeOut(f"{live.name}: its sequence did not move on, so it was not kept")
        except BaseException:
            for live in done:
                put_aside_back(before, live)
            raise
    finally:
        for path in ready.values():
            for suffix in SIDE_FILES:
                path.with_name(path.name + suffix).unlink(missing_ok=True)
    return before


# A restored database's sequence is moved on by a step, more than any database will ever count
# through between two restores. With no reliable history, Unix microseconds advance faster
# than a pad can receive edits and remain exact in a Luau number (2**53) until 2255.
SEQUENCE_STEP = 1_000_000_000
# How far each restored database was moved on, in JEVONS_HOME: the bound when the live one is gone.
MARKS = "restored-sequences.json"
UNSYNCED = object()


def sequence(path):
    """How far a database's sqlpipe sequence has got.

    UNSYNCED when sqlpipe never kept one in it, so no pad follows it; None when that cannot be told:
    the file is missing or unreadable, or its sequence is.
    """
    if not path.is_file():
        return None
    try:
        with contextlib.closing(open_read_only(path)) as db:
            return read_sequence(db)
    except sqlite3.Error:
        return None


def read_sequence(db):
    try:
        if not db.execute("SELECT 1 FROM sqlite_master WHERE name = '_sqlpipe_meta'").fetchone():
            # (sqlite opens an empty file as a database: that is a database lost, not one unsynced)
            return UNSYNCED if shape(db) else None
        row = db.execute("SELECT value FROM _sqlpipe_meta WHERE key = 'seq'").fetchone()
        return int(row[0]) if row else None
    except (sqlite3.Error, TypeError, ValueError):
        return None


def next_sequence(kept, reached, mark, *, just_taken=False, unknown=False):
    """The sequence a restored database must go on from: past any a pad can have seen. None if no pad follows it.

    The copy's sequence is older than the one a pad that kept syncing holds. To that pad every new
    change is then one it already has: it skips them, says it is live, and shows none of them until
    it next converges. A sequence ahead of the pad's is a gap instead, and a gap makes it converge.
    What the pads can hold is bounded by the live database, and by the `mark` an earlier restore
    left, which covers one interrupted, or a live database lost since. A copy `just_taken`, with
    nothing served in between, is itself such a bound. With none of them this refuses, unless told
    to go on from far enough ahead that it cannot matter.
    """
    own = sequence(kept)
    if own is UNSYNCED:
        if not fnmatch.fnmatch(kept.name, CHAT) or (reached is UNSYNCED and mark is None):
            return None
        raise CannotTakeOut(f"{kept.name}: the copy has no sqlpipe sequence, so the pads would ignore what the service "
                            "wrote after it was put back; nothing was changed. Use another copy.")
    bounds = [n for n in (reached, mark, own if just_taken else None) if isinstance(n, int)]
    if bounds or unknown:
        target = max([*bounds, own or 0]) + SEQUENCE_STEP
        return max(target, time.time_ns() // 1_000) if unknown else target
    raise CannotTakeOut(
        f"{kept.name}: the live database is missing or unreadable, or has no sequence, so how far the pads have got "
        "is not known, and they would ignore what a database behind them says; nothing was changed. "
        "To put the copy back from far enough ahead that every pad compares its whole chat copy with "
        "the service's, pass --sequence-unknown.")


def prepare(kept, ready, target):
    """A private copy of `kept` at `ready`, whole and checked, its sequence at `target` (None: left alone)."""
    copy(kept, ready)
    if target is None:
        return
    with contextlib.closing(sqlite3.connect(ready)) as db:
        changed = db.execute("INSERT INTO _sqlpipe_meta (key, value) VALUES ('seq', ?) "
                             "ON CONFLICT (key) DO UPDATE SET value = excluded.value", (str(target),)).rowcount
        if changed != 1:
            raise CannotTakeOut(f"{kept.name}: moving its sequence on changed {changed} rows, not 1; nothing was changed")
        db.commit()
    if sequence(ready) != target or not verified(ready):
        raise CannotTakeOut(f"{kept.name}: its sequence could not be moved on; nothing was changed")
    fsync(ready)


def read_marks(home, unknown=False):
    """What write_marks() wrote. One that cannot be read is not taken for none, unless told the sequence is unknown."""
    path = Path(home) / MARKS
    try:
        marks = json.loads(path.read_text())
        if not isinstance(marks, dict) or not all(isinstance(n, int) for n in marks.values()):
            raise ValueError("not a table of sequences")
        return marks
    except FileNotFoundError:
        return {}
    except (OSError, ValueError) as unread:
        if unknown:
            return {}
        raise CannotTakeOut(f"{path} cannot be read ({unread}), so how far an earlier restore moved the databases on is "
                            "not known; nothing was changed. --sequence-unknown goes on without it.") from unread


def write_marks(home, marks):
    path = Path(home) / MARKS
    partial = path.with_name(path.name + ".partial")
    partial.write_text(json.dumps(marks, indent=1, sort_keys=True) + "\n")
    fsync(partial)
    os.replace(partial, path)
    fsync(path.parent, directory=True)


RAW = ".unreadable"
SIDE_FILES = ("", "-wal", "-shm", "-journal")


@contextlib.contextmanager
def inspect_live(live):
    """Yield a connection, or None for a missing or damaged database.

    Even a read-only connection can rewrite the shared-memory index. With no log,
    SQLite's immutable mode touches no side files. Otherwise let SQLite recover a
    private copy and rebuild its own index. Only corruption permits raw replacement.
    """
    try:
        size = live.stat().st_size
    except FileNotFoundError:
        size = 0
    if not size:
        yield None
        return
    logs = []
    for suffix in ("-wal", "-journal"):
        path = live.parent / (live.name + suffix)
        try:
            path.stat()
        except FileNotFoundError:
            continue
        logs.append(path)
    with contextlib.ExitStack() as stack:
        if logs:
            folder = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="jevons-inspect-")))
            for source in (live, *logs):
                shutil.copyfile(source, folder / source.name)
            source = (folder / live.name).as_uri()
        else:
            source = live.resolve().as_uri() + "?immutable=1"
        try:
            db = sqlite3.connect(source, uri=True)
            stack.callback(db.close)
            intact = db.execute("PRAGMA integrity_check").fetchall() == [("ok",)]
        except sqlite3.DatabaseError as error:
            # SQLite stores the primary result code in the low byte.
            primary = getattr(error, "sqlite_errorcode", 0) & 0xff
            if primary not in (sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB):
                raise
            intact = False
        yield db if intact else None


def keep_aside(live, before, *, raw):
    """Keep a verified backup, or preserve every original byte when SQLite cannot read it."""
    if not raw:
        try:
            copy(live, before / live.name)
        except sqlite3.Error as failed:
            raise CannotTakeOut(f"{live.name}: a copy of it could not be kept ({failed}), so it was not replaced; "
                                "nothing was changed. Free some disk space and try again.") from failed
        return
    for suffix in SIDE_FILES:
        source, kept = live.parent / (live.name + suffix), before / (live.name + RAW + suffix)
        try:
            source.stat()
        except FileNotFoundError:
            continue
        shutil.copyfile(source, kept)
        fsync(kept)
        if kept.stat().st_size != source.stat().st_size:
            raise CannotTakeOut(f"{live.name}: the raw copy of {source.name} is incomplete, so it was not replaced")
    fsync(before, directory=True)


def put_aside_back(before, live):
    """Undoes keep_aside() and the overwrite after it: the live database as it was."""
    if (before / live.name).is_file():
        overwrite(before / live.name, live)
        return
    raw = [suffix for suffix in SIDE_FILES if (before / (live.name + RAW + suffix)).is_file()]
    # No saved files means none existed. Remove everything the failed restore created.
    for suffix in SIDE_FILES:
        (live.parent / (live.name + suffix)).unlink(missing_ok=True)
    for suffix in raw:
        target = live.parent / (live.name + suffix)
        shutil.copyfile(before / (live.name + RAW + suffix), target)
        fsync(target)


def latest_backup(home, revision=None):
    """The newest folder of copies under `home`; with `revision`, the newest taken going back from it."""
    found = sorted(path for path in (Path(home) / "schema-backups").glob("*")
                   if path.is_dir() and (revision is None or f"-{revision[:8]}-to-" in path.name))
    return found[-1] if found else None


def counts(path):
    db = open_read_only(path)
    try:
        return {name: db.execute(f"SELECT count(*) FROM {quoted(name)}").fetchone()[0] for name in shape(db)}
    finally:
        db.close()


def rows_by_content(db, table, columns):
    """How many times each distinct row of `table` appears, by a hash of its `columns`."""
    held = Counter()
    for row in db.execute(f"SELECT {', '.join(map(quoted, columns))} FROM {quoted(table)}"):
        held[hashlib.sha256(repr(row).encode()).digest()[:12]] += 1
    return held


def lost_by_restoring(home, folder):
    """What putting the copies in `folder` back would lose: rows the databases hold now that the copies do not.

    Rows are compared by content, so a row updated since the copy is reported as well as one added.
    """
    lines = []
    for kept in sorted(Path(folder).glob("*.db")):
        live = Path(home) / kept.name
        if not live.is_file():
            lines.append(f"{kept.name}: the database is gone; the copy would be put back")
            continue
        if not verified(kept):
            lines.append(f"{kept.name}: the copy is not a whole database and would NOT be put back")
            continue
        with contextlib.ExitStack() as stack:
            now_db = stack.enter_context(inspect_live(live))
            if now_db is None:
                lines.append(f"{kept.name}: cannot compare the damaged database; loss is unknown. "
                             "Restoring will keep the original files as raw bytes.")
                continue
            then_db = stack.enter_context(contextlib.closing(open_read_only(kept)))
            now, then = shape(now_db), shape(then_db)
            for name in sorted(now):
                if name not in then:
                    total = now_db.execute(f"SELECT count(*) FROM {quoted(name)}").fetchone()[0]
                    lines.append(f"{kept.name}: table {name} ({total} rows) is not in the copy")
                    continue
                for column in now[name]:
                    if column not in then[name]:
                        lines.append(f"{kept.name}: column {name}.{column} is not in the copy")
                common = [c for c in now[name] if c in then[name]]
                if not common:
                    continue
                here, there = rows_by_content(now_db, name, common), rows_by_content(then_db, name, common)
                missing = sum((here - there).values())
                if missing:
                    lines.append(f"{kept.name}: {missing} of {sum(here.values())} rows of {name} "
                                 "are not in the copy (added or changed since)")
    return lines or ["nothing: every row the databases hold now is in the copies"]


def restore_command(home, folder):
    return shlex.join(["python3", "scripts/schema_rollback.py", "--home", str(home), "--restore", str(folder), "--apply"])


def put_back(home, folder, sequence_unknown=False):
    """Replaces each database with its copy in `folder`; the databases as they are go to a folder of their own."""
    copies = sorted(Path(folder).glob("*.db"))
    if not copies:
        raise CannotTakeOut(f"{folder} holds no database copies")
    return replace_all([(kept, Path(home) / kept.name) for kept in copies], home, sequence_unknown=sequence_unknown)


def same_place(a, b):
    """Whether two paths are the same directory, by what the filesystem says (case-insensitive volumes included)."""
    try:
        return os.path.samefile(a, b)
    except OSError:
        return False


def service_running_on(home):
    """Whether the installed service is running with `home` as its JEVONS_HOME (best effort: False
    where launchctl or the LaunchAgent is absent). A copy of the home is not the service's."""
    try:
        plist = Path.home() / "Library/LaunchAgents" / (SERVICE_LABEL + ".plist")
        named = plistlib.loads(plist.read_bytes()).get("EnvironmentVariables", {}).get("JEVONS_HOME")
        if not named or not same_place(named, home):
            return False
        job = subprocess.run(["launchctl", "print", f"gui/{os.getuid()}/{SERVICE_LABEL}"],
                             capture_output=True, text=True)
    except (OSError, plistlib.InvalidFileException):
        return False
    return job.returncode == 0 and "state = running" in job.stdout


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--home", required=True, type=Path, help="the service's JEVONS_HOME, or a copy of it")
    target = parser.add_mutually_exclusive_group(required=True)
    target.add_argument("--revision", help="the older build's commit")
    target.add_argument("--tree", type=Path, help="a checkout of the older build")
    target.add_argument("--restore", type=Path, metavar="FOLDER",
                        help="put back the copies in a schema-backups folder (going forward again)")
    parser.add_argument("--apply", action="store_true", help="change the databases (the service must be stopped)")
    parser.add_argument("--even-if-running", action="store_true",
                        help="--apply although the service is running on --home")
    parser.add_argument("--sequence-unknown", action="store_true",
                        help="--restore although nothing says how far the pads have got: they compare their whole chat copies")
    args = parser.parse_args()
    if args.apply and not args.even_if_running and service_running_on(args.home):
        raise SystemExit("schema_rollback: the service is running, and its databases must not change under it. "
                         "Stop it first, or pass --even-if-running to override.")
    if args.restore:
        print("would be lost by restoring " + str(args.restore) + ":")
        try:
            print("\n".join("  " + line for line in lost_by_restoring(args.home, args.restore)), flush=True)
            if args.apply:
                before = put_back(args.home, args.restore, args.sequence_unknown)
                print(f"put back; the databases as they were are in {before}")
        except (CannotTakeOut, sqlite3.Error, OSError) as refused:
            raise SystemExit(f"schema_rollback: {refused}") from None
        return
    if args.revision and subprocess.run(["git", "rev-parse", "--verify", "--quiet", args.revision + "^{commit}"],
                                        capture_output=True).returncode != 0:
        raise SystemExit(f"schema_rollback: {args.revision} is not a commit in this repository")
    try:
        changes, warnings = plan(args.home, at_revision(args.revision) if args.revision else in_tree(args.tree))
    except CannotTakeOut as refused:
        raise SystemExit(f"schema_rollback: {refused}")
    for warning in warnings:
        print("warning: " + warning)
    for change in changes:
        print(describe(change))
    if not changes:
        print("nothing the older build does not know")
    elif args.apply:
        folder = backup_folder(args.home, "by-hand")
        try:
            apply(changes, folder)
        except CannotTakeOut as refused:
            raise SystemExit(f"schema_rollback: {refused}")
        print(f"taken out; the databases as they were are in {folder}")
        print("to put them back: " + restore_command(args.home, folder))


if __name__ == "__main__":
    main()
