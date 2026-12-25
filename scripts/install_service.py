# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Update the existing local LaunchAgent, preserving its previous executable.

An install must never replace the live build with a tree that is missing a commit the live
build has: that silently undoes someone else's landed work (two workers installed from separate
branches on 2026-12-18 and the second took out the first's commit). The live commit is read
from the installed executable itself (Go's vcs.revision), so it cannot drift from what runs.
The candidate must contain it as an ancestor; otherwise the install is refused, naming the
missing commits. A deliberate rollback is the explicit, logged override:

    python3 scripts/install_service.py                     # install bin/jevons built from HEAD
    python3 scripts/install_service.py --override "why"    # same, knowingly dropping live commits
    python3 scripts/install_service.py --rollback <hash> --override "why"
        # reinstall the retained ~/.local/bin/jevons-standalone.<hash>

A build that goes back cannot open a database a newer one has added a table or column to. Any
install that drops live commits therefore copies each such database aside and takes out what the
older build does not know (schema_rollback.py), with the service stopped.

One lock covers the whole install, so two installs never overlap: the second waits, and is then
judged against what the first installed. Every decision is appended to LOG.
"""

import argparse
import contextlib
import fcntl
import getpass
import json
import os
from pathlib import Path
import plistlib
import re
import select
import shutil
import sqlite3
import subprocess
import tempfile
import time
from http.client import HTTPConnection, HTTPException

import schema_rollback

DOMAIN = f"gui/{os.getuid()}"
LABEL = "com.canticode.jevons-standalone"
TARGET = f"{DOMAIN}/{LABEL}"
PLIST = Path.home() / "Library/LaunchAgents" / (LABEL + ".plist")
PROGRAM = Path.home() / ".local/bin/jevons-standalone"
LOCK = Path.home() / ".local/var/lock/jevons-standalone-install.lock"
LOG = Path.home() / ".local/var/log/jevons-standalone-install.log"
# How long a second install waits for the first before it gives up. Preflight and a cold start
# take seconds, so this is generous, not a retry loop.
LOCK_WAIT = 180
MAX_LISTED = 50
ADDRESS = "127.0.0.1:13741"
# Allow for load but stop before the installed agent's 10 second retry.
START_TIMEOUT = 8
MAX_BUNDLE_BYTES = 4 << 20
NO_SUCH_SERVICE = 113


class InstallRefused(RuntimeError):
    """An install the guard will not perform; nothing was changed."""


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def head():
    return run("git", "rev-parse", "HEAD")


# Git with nothing from outside the repository: a GIT_* variable could name another index, tree or
# configuration, and the account's own configuration could hide a file from status.
GIT_ENV = {"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_NO_REPLACE_OBJECTS": "1"}
# Untracked files .gitignore does not name but that no build reads: Finder's, Python's own, and the
# workspace file every build turns off (GOWORK=off).
UNREAD = {".DS_Store", "__pycache__", "go.work", "go.work.sum"}


def live_checkout(root="."):
    """The full revision of the clean checkout of jevons/live's head at root, or InstallRefused.

    It may be the jevons/live checkout or a detached one of the same commit (jevons mcp's publish
    builds in one). What counts is that every file a build reads is that commit's, so this also
    refuses what `git status` alone is told not to show: an entry marked assume-unchanged or
    skip-worktree, and an untracked file hidden by an exclude outside .gitignore.
    """
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")} | GIT_ENV

    def git(*args):
        return subprocess.check_output(["git", "-c", "core.fsmonitor=false", *args], cwd=root, env=env, text=True)

    rev = git("rev-parse", "HEAD").strip()
    live = git("rev-parse", "--verify", "refs/heads/jevons/live").strip()
    if rev != live:
        raise InstallRefused(f"this checkout is at {rev[:9]} and jevons/live is at {live[:9]}")
    hidden = [line[2:] for line in git("ls-files", "-v").splitlines() if line[0].islower() or line[0] == "S"]
    others = [path for path in git("ls-files", "-z", "--others", "--exclude-per-directory=.gitignore").split("\0")
              if path and not UNREAD.intersection(path.split("/"))]
    # An untracked file inside a pinned library marks the library changed; one of this repository's own is in others.
    changed = [line for line in git("status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none").splitlines()
               if not line.startswith("??")]
    odd = [f"{path} (marked so git does not look at it)" for path in hidden] + changed + \
          [f"{path} (untracked)" for path in others]
    if odd:
        raise InstallRefused("the checkout is not clean: " + "; ".join(odd[:5]))
    return rev


def require_live_checkout():
    """Refuse an install from anything but a clean checkout of jevons/live's head.

    Several workers install: one from a side branch undoes the others' landed work
    (AGENTS.md, "Pad and owner-facing work"). A deliberate exception is --override,
    which is logged; a rollback reinstalls a retained build and is not a checkout's.
    """
    try:
        live_checkout()
    except InstallRefused as refused:
        raise InstallRefused(f"install only from a clean jevons/live checkout (or say why with --override): {refused}") from None


@contextlib.contextmanager
def hold(path):
    """Own the install lock until the block ends, waiting up to LOCK_WAIT for the holder."""
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a+") as lock:
        until = time.monotonic() + LOCK_WAIT
        while True:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                if time.monotonic() >= until:
                    lock.seek(0)
                    holder = lock.read().strip() or "unknown"
                    raise InstallRefused(
                        f"another install is running ({holder}); gave up after {LOCK_WAIT}s") from None
                time.sleep(0.05)
        lock.seek(0)
        lock.truncate()
        lock.write(f"pid {os.getpid()} since {time.strftime('%H:%M:%S')}")
        lock.flush()
        yield


def missing_commits(live, candidate):
    """Commits the live build has that the candidate tree lacks, newest first, as `hash subject`.

    Empty exactly when `live` is an ancestor of (or equal to) `candidate`.
    """
    for commit in (live, candidate):
        known = subprocess.run(["git", "rev-parse", "--verify", "--quiet", commit + "^{commit}"],
                               capture_output=True)
        if known.returncode != 0:
            raise InstallRefused(
                f"commit {commit[:12]} is not in this repository, so it cannot be compared "
                "with the live build; fetch it, or install from the repository it was built in")
    listing = subprocess.run(["git", "log", "--format=%H %s", f"{candidate}..{live}"],
                             capture_output=True, text=True, check=True).stdout.splitlines()
    return [line[:12] + line[40:] for line in listing]


def record(**fields):
    """Append one decision to LOG. An install that cannot be logged does not go ahead."""
    LOG.parent.mkdir(parents=True, exist_ok=True)
    entry = {"time": time.strftime("%Y-%m-%dT%H:%M:%S%z"), "user": getpass.getuser(),
             "pid": os.getpid(), "cwd": os.getcwd(), **fields}
    with LOG.open("a") as log:
        log.write(json.dumps(entry) + "\n")


def guard(old, new, override):
    """Refuse a candidate that lacks the live commit, unless knowingly overridden.

    Returns the outcome to log: "installed", or "override" when commits are being dropped.
    """
    unverifiable = None
    try:
        missing = missing_commits(old, new)
    except InstallRefused as cannot_compare:
        unverifiable = str(cannot_compare)
        missing = [unverifiable]
    if override is not None and not override.strip():
        record(outcome="refused", previous=old, revision=new, missing=missing,
               reason="override without a reason")
        raise InstallRefused("an override needs a reason; say why the live commits may be dropped")
    if not missing:
        return "installed", missing
    if override is None:
        record(outcome="refused", previous=old, revision=new, missing=missing)
        if unverifiable:
            raise InstallRefused(f"refusing to install: {unverifiable}. "
                                 "If the install is deliberate, pass --override \"reason\".")
        listed = "\n".join("  " + line for line in missing[:MAX_LISTED])
        more = f"\n  … and {len(missing) - MAX_LISTED} more" if len(missing) > MAX_LISTED else ""
        raise InstallRefused(
            f"refusing to install {new[:12]}: it lacks {len(missing)} commit(s) of the live build "
            f"{old[:12]}:\n{listed}{more}\n"
            "Merge or rebase onto the live commit and rebuild. For a deliberate rollback, "
            "pass --override \"reason\" (it is logged).")
    print(f"OVERRIDE: dropping {len(missing)} live commit(s): {override}", flush=True)
    return "override", missing


def service_home():
    """The service's JEVONS_HOME from its LaunchAgent; None when it names none or cannot be read."""
    try:
        return plistlib.loads(PLIST.read_bytes()).get("EnvironmentVariables", {}).get("JEVONS_HOME")
    except (OSError, plistlib.InvalidFileException):
        return None


def schema_changes(revision, skip=None):
    """The service's home, and what in its databases the build at `revision` does not know.

    A build that cannot be compared with the databases may not open them, and chat then fails while
    the service looks healthy. So the install is refused unless `skip` (a reason, logged) says to
    go on without the check.
    """
    home = service_home()
    known = subprocess.run(["git", "rev-parse", "--verify", "--quiet", revision + "^{commit}"],
                           capture_output=True).returncode == 0
    if not home or not known:
        why = "the LaunchAgent names no JEVONS_HOME" if not home else \
            f"commit {revision[:12]} is not in this repository"
        if skip is None:
            raise InstallRefused(
                f"refusing to go back: the databases cannot be checked against the older build ({why}), "
                "so it may not open them and chat would fail while the service looks healthy. "
                "Run it from the repository the build came from, or pass --skip-schema-check \"reason\" "
                "to go back without the check (logged).")
        if not skip.strip():
            raise InstallRefused("--skip-schema-check needs a reason")
        print(f"WARNING: the databases are not checked against the older build ({why}); "
              f"it may not open them: {skip}", flush=True)
        return None, []
    try:
        changes, warnings = schema_rollback.plan(home, schema_rollback.at_revision(revision))
    except schema_rollback.CannotTakeOut as refused:
        raise InstallRefused(f"refusing to go back: {refused}") from refused
    for warning in warnings:
        print("WARNING: " + warning, flush=True)
    return home, changes


def roll_forward_notice(revision):
    """When this build is the one an earlier rollback went back from, what putting its copies back would lose.

    The newer build opens the databases as the older one left them: its tables empty, its columns at
    their defaults. The copy taken at the rollback has the rows. It is offered, never put back
    unasked, since it lacks what the older build wrote since.
    """
    home = service_home()
    folder = schema_rollback.latest_backup(home, revision) if home else None
    if folder is None:
        return None
    try:
        lost = schema_rollback.lost_by_restoring(home, folder)
    except sqlite3.Error as unreadable:
        lost = [f"(not worked out: {unreadable})"]
    return (f"the databases were taken back from this build and copied to {folder}.\n"
            "Going forward leaves its tables empty and its columns at their defaults. Putting the copies back, "
            "with the service stopped, would lose:\n" + "\n".join("  " + line for line in lost) +
            f"\nTo put them back: {schema_rollback.restore_command(home, folder)}")


def rollback_candidate(prefix):
    """The retained build ~/.local/bin/jevons-standalone.<hash> that `prefix` names."""
    found = sorted(PROGRAM.parent.glob(PROGRAM.name + "." + prefix + "*"))
    if len(found) != 1:
        raise InstallRefused(f"{prefix!r} names {len(found)} retained builds beside {PROGRAM}, want 1")
    return found[0]


def revision(path):
    run("codesign", "--verify", "--strict", path)
    metadata = run("go", "version", "-m", path)
    match = re.search(r"vcs.revision=([a-f0-9]{40})\b", metadata)
    if not match or "vcs.modified=false" not in metadata or "github.com/marcelocantos/jevons/internal/cmd/jevons" not in metadata:
        raise ValueError("Expected a clean, signed Jevons build")
    return match[1]


def bundle(address):
    conn = HTTPConnection(address, timeout=2)
    try:
        conn.request("GET", "/v1/pad/bundle")
        response = conn.getresponse()
        if response.status != 200:
            raise RuntimeError(f"Bundle HTTP {response.status}")
        raw = response.read(MAX_BUNDLE_BYTES + 1)
        if len(raw) > MAX_BUNDLE_BYTES:
            raise ValueError("Oversized Jevons bundle")
        data = json.loads(raw)
    finally:
        conn.close()
    if data["entry"] != "jevons" or not re.fullmatch("(?:[0-9a-f]{16}|[0-9a-f]{64})", data["hash"]):
        raise ValueError("Invalid Jevons bundle")
    return data["hash"]


def preflight(staged):
    """Start the exact candidate in lab mode, with only synthetic data."""
    with tempfile.TemporaryDirectory(dir=staged.parent) as home:
        with subprocess.Popen([staged, "lab", "--home", home], stdin=subprocess.PIPE,
                              stdout=subprocess.PIPE, text=True) as proc:
            try:
                proc.stdin.write("SYNTHLAB\n")
                proc.stdin.close()
                if not select.select([proc.stdout], [], [], START_TIMEOUT)[0]:
                    raise RuntimeError("Lab launch timed out")
                ready = proc.stdout.readline().strip()
                if not re.fullmatch(r"READY 127\.0\.0\.1:[0-9]+", ready):
                    raise RuntimeError("Lab did not start on loopback")
                return bundle(ready.split()[1])
            finally:
                proc.terminate()


def registered():
    job = subprocess.run(["launchctl", "print", TARGET], capture_output=True)
    if job.returncode == NO_SUCH_SERVICE:
        return False
    job.check_returncode()
    return True


# Compatibility with a service predating the deployment check. The pad's
# event lines are ordered per device. Wake listening has no voice turn.
def logged_dictation():
    active = set()
    try:
        with LOG.with_name("jevons-standalone.log").open(errors="replace") as lines:
            for line in lines:
                match = re.match(r"^\S+ \S+ device (\S+) pad \S+ voice: listening( ended:| \{)", line)
                if match:
                    device, event = match.groups()
                    if event.startswith(" ended"):
                        active.discard(device)
                    else:
                        active.add(device)
    except FileNotFoundError:
        return False
    return bool(active)


def dictating():
    conn = HTTPConnection(ADDRESS, timeout=2)
    try:
        conn.request("GET", "/v1/deployment/dictation")
        status = conn.getresponse().status
        if status in (204, 409):
            return status == 409
        if status != 404:
            print(f"Dictation check returned HTTP {status}. Checking the service log.", flush=True)
    except (OSError, HTTPException) as error:
        print(f"Dictation check unavailable ({error}). Checking the service log.", flush=True)
    finally:
        conn.close()
    return logged_dictation()


def wait_for_dictation(limit=120):
    deadline = time.monotonic() + limit
    announced = False
    while dictating():
        if not announced:
            print(f"Waiting up to {limit}s for dictation and the owner's sends in flight to finish.", flush=True)
            announced = True
        left = deadline - time.monotonic()
        if left <= 0:
            print("Dictation still open at the deadline. Proceeding with the update.", flush=True)
            return
        time.sleep(min(1, left))


def stop():
    wait_for_dictation()
    run("launchctl", "bootout", TARGET)
    # bootout can return before launchd removes the job. During that
    # interval a new bootstrap fails with EIO, even with a valid plist.
    until = time.monotonic() + START_TIMEOUT
    while time.monotonic() < until:
        if not registered():
            return
        time.sleep(0.05)
    raise RuntimeError("launchd has not removed the old job")


def start(expected):
    run("launchctl", "bootstrap", DOMAIN, PLIST)
    # A healthy cold start takes well under the LaunchAgent's 10 s throttle.
    until = time.monotonic() + START_TIMEOUT
    while time.monotonic() < until:
        try:
            actual = bundle(ADDRESS)
        except OSError:
            time.sleep(0.1)
            continue
        job = run("launchctl", "print", TARGET)
        pid = re.search(r"(?m)^\s*pid = (\d+)$", job)
        if actual != expected or not pid or not re.search(r"(?m)^\s*runs = 1$", job):
            raise RuntimeError("Unexpected bundle or launch attempt count")
        print(f"pid={pid[1]} first_start=yes bundle={actual}", flush=True)
        return
    raise RuntimeError("Jevons did not start on its first attempt")


def install(candidate, *, override=None, expect_head=True, skip_schema_check=None):
    # Never change an executable under a registered launch constraint.
    # Verify and stage first, unload, replace atomically, then register anew.
    # `expect_head` is false only for reinstalling a retained build (--rollback).
    with hold(LOCK):
        args = json.loads(run("plutil", "-extract", "ProgramArguments", "json", "-o", "-", PLIST))
        if args != [str(PROGRAM), "serve", "--addr", ADDRESS] or run("plutil", "-extract", "Label", "raw", PLIST) != LABEL:
            raise ValueError("Unexpected standalone LaunchAgent")
        job = run("launchctl", "print", TARGET)
        if f"program = {PROGRAM}\n" not in job or "state = running" not in job:
            raise ValueError("Unexpected running service")
        old = revision(PROGRAM)
        previous = bundle(ADDRESS)
        backup = PROGRAM.with_suffix("." + old[:8])
        if not backup.exists():
            os.link(PROGRAM, backup)
        # One commit published twice, from two checkouts, builds two sets of bytes. Any clean,
        # signed build of the running commit is a rollback build.
        if not os.path.samefile(PROGRAM, backup) and revision(backup) != old:
            raise ValueError("Existing rollback build differs from the installed build")
        with tempfile.TemporaryDirectory(dir=PROGRAM.parent) as directory:
            staged = Path(directory) / PROGRAM.name
            shutil.copy2(candidate, staged)
            new = revision(staged)
            if expect_head and new != head():
                raise ValueError("Candidate differs from HEAD")
            # The same build again restarts the service for nothing: every pad's
            # link drops and comes back. Installs that queued on the lock behind
            # one that installed their commit end here (2026-12-22 21:41: three
            # restarts in 10 s, the last of 3cc610b0d over itself).
            if new == old and staged.read_bytes() == PROGRAM.read_bytes():
                record(outcome="unchanged", previous=old, revision=new, candidate=str(candidate))
                print(f"revision={new} is already running: nothing to install.", flush=True)
                return
            outcome, missing = guard(old, new, override)
            record(outcome=outcome, previous=old, revision=new, missing=missing,
                   reason=override, candidate=str(candidate))
            expected = preflight(staged)
            # Read while the service still runs, so a fault here changes nothing.
            try:
                home, changes = schema_changes(new, skip_schema_check) if missing else (None, [])
            except InstallRefused as refused:
                record(outcome="refused", previous=old, revision=new, reason=str(refused))
                raise
            if missing and skip_schema_check is not None and home is None:
                record(outcome="schema-unchecked", previous=old, revision=new, reason=skip_schema_check)
            notice = None if missing else roll_forward_notice(new)
            print(f"revision={new} previous={old} rollback={backup}", flush=True)
            kept = None
            try:
                stop()
                if changes:
                    kept = schema_rollback.backup_folder(home, f"{old[:8]}-to-{new[:8]}")
                    dropped = [schema_rollback.describe(change) for change in changes]
                    record(outcome="schema", previous=old, revision=new, dropped=dropped, kept=str(kept))
                    print("\n".join("taken out for the older build: " + line for line in dropped), flush=True)
                    print(f"the databases as they were are in {kept}", flush=True)
                    schema_rollback.apply(changes, kept)
                os.replace(staged, PROGRAM)
                start(expected)
                if notice:
                    print(notice, flush=True)
            except BaseException as error:
                record(outcome="failed", previous=old, revision=new, error=repr(error))
                if registered():
                    stop()
                if kept:
                    try:
                        # apply() copies a database before it changes it, so one with no copy was never
                        # touched; restore() itself refuses a listed database that has none.
                        schema_rollback.restore([c for c in changes if (kept / c["path"].name).exists()], kept)
                    except BaseException as unrestored:
                        # The old build must still go back; the databases stay as they are, and the
                        # copies are where they were put.
                        record(outcome="restore-failed", previous=old, revision=new, error=repr(unrestored), kept=str(kept))
                        print(f"WARNING: the databases were not put back ({unrestored}); the copies are in {kept}", flush=True)
                os.link(backup, Path(directory) / "restore")
                os.replace(Path(directory) / "restore", PROGRAM)
                start(previous)
                raise


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("candidate", nargs="?", type=Path, default=Path("bin/jevons"),
                        help="the build to install; it must be built from HEAD")
    parser.add_argument("--rollback", metavar="HASH",
                        help="reinstall the retained ~/.local/bin/jevons-standalone.<hash>")
    parser.add_argument("--override", metavar="REASON",
                        help="install although the candidate lacks live commits; logged")
    parser.add_argument("--skip-schema-check", metavar="REASON",
                        help="go back although the databases cannot be checked against the older build; logged")
    args = parser.parse_args()
    try:
        if args.rollback:
            install(rollback_candidate(args.rollback), override=args.override, expect_head=False,
                    skip_schema_check=args.skip_schema_check)
        else:
            if not args.override:
                require_live_checkout()
            install(args.candidate, override=args.override, skip_schema_check=args.skip_schema_check)
    except (InstallRefused, schema_rollback.CannotTakeOut) as refused:
        raise SystemExit(f"install_service: {refused}")


if __name__ == "__main__":
    main()
