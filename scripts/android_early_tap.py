# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Tap the composer while it cannot take input, then type the moment it can.

The words must land in that same field. Nothing is sent. A dim "Message"
or a "Paired as …" line during the gap fails the run.

The lab withholds the conversation row until the tap, so the gap is the
real disabled composer rather than a race with uiautomator. Run:
    uv run --no-project python -B scripts/android_early_tap.py \\
        --serial emulator-5554 --apk <lab.apk> --port <apk-port> \\
        --evidence <dir>
"""

import argparse
import json
import os
import shutil
import sqlite3
import subprocess
import tempfile
import time
from pathlib import Path

WORDS = "earlytap"
DEVICE_DB = "no_backup/jevons-device.db"
CHAT_DB = DEVICE_DB  # (one database; until 2026-12-25 the service's tables had their own)
TIME_LIMIT = "execution time limit"


def composer(found):
    """The message editor, never the row around it or another field."""
    field = next((n for n in found if n.get("content-desc") == "chat.draft"
                  and str(n.get("class", "")).endswith("EditText")), None)
    if field is not None:
        return field
    row = next((n for n in found if n.get("content-desc") == "chatComposer"), None)
    if row is None:
        return None
    fields = [n for n in row.iter("node") if str(n.get("class", "")).endswith("EditText")]
    if len(fields) == 1 and not fields[0].get("content-desc"):
        return fields[0]
    return None


def screen_text(found):
    parts = []
    for node in found:
        for key in ("text", "content-desc"):
            value = node.get(key) or ""
            if value:
                parts.append(value)
    return "\n".join(parts)


def early_tap(evidence, *, nodes, shell, words=WORDS, timeout=45.0, sleep=time.sleep,
              clock=time.monotonic, load=None, on_tapped=None, hold_ready=None):
    """See the editor disabled, tap it once, and type on the first enabled frame.

    on_tapped runs after that tap and before the next look, so a harness can
    release the conversation. hold_ready, when set, must become true while the
    field is still disabled; the tap waits for that, and an enabled field
    before it fails the run. Returns the recorded events.
    """
    folder = Path(evidence)
    folder.mkdir(parents=True, exist_ok=True)
    events = []
    tapped = False
    saw_disabled = False
    saw_held = hold_ready is None
    tapped_at = None
    hint = None
    paired_while_disabled = False
    deadline = clock() + timeout

    def record(event, **details):
        row = {
            "at_ms": time.time_ns() // 1_000_000,
            "load": load() if load else os.getloadavg()[0],
            "event": event,
            **details,
        }
        events.append(row)
        with (folder / "events.jsonl").open("a") as out:
            print(json.dumps(row), file=out)

    while clock() < deadline:
        found = nodes()
        field = composer(found)
        text = "" if field is None else (field.get("text") or "")
        enabled = field is not None and field.get("enabled") == "true"
        blob = screen_text(found)
        record("observe", present=field is not None,
               enabled=None if field is None else field.get("enabled"), text=text,
               paired="Paired as" in blob)
        if field is not None and not enabled:
            saw_disabled = True
            hint = text
            if "Paired as" in blob:
                paired_while_disabled = True
            if hold_ready is not None and not saw_held:
                if not hold_ready():
                    sleep(0.2)
                    continue
                saw_held = True
                record("held")
            if not tapped:
                x, y = _center(field)
                record("tap", x=x, y=y, bounds=field.get("bounds"))
                shell("input", "tap", str(x), str(y))
                tapped = True
                tapped_at = clock()
                if on_tapped:
                    on_tapped()
        elif enabled and tapped:
            gap_ms = None if tapped_at is None else int((clock() - tapped_at) * 1000)
            record("enabled", gap_ms=gap_ms, text=text)
            shell("input", "text", words.replace(" ", "%s"))
            record("typed", text=words)
            found = nodes()
            field = composer(found)
            held = None if field is None else field.get("text")
            record("after", text=held)
            if paired_while_disabled:
                raise AssertionError("Paired as was on screen while the composer could not take input")
            if hint == "Message":
                raise AssertionError("a disabled composer still said Message")
            if not (hint or "").strip():
                raise AssertionError("a disabled composer did not say why")
            if held != words:
                raise AssertionError(f"composer held {held!r} after the early tap; wanted {words!r}")
            return events
        elif enabled and not tapped:
            if not saw_held:
                raise AssertionError("the composer enabled before the conversation was held")
            raise AssertionError("the composer was already enabled; the early tap did not happen during the gap")
        sleep(0.2)
    if not saw_disabled:
        raise AssertionError(f"composer was never seen disabled (evidence {folder})")
    if not saw_held:
        raise AssertionError(f"the conversation was never held (evidence {folder})")
    raise AssertionError(f"composer never became enabled after the tap (evidence {folder})")


def _center(node):
    left, top, right, bottom = [int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(",")]
    return (left + right) // 2, (top + bottom) // 2


def pull_db(base, remote, into):
    """One of the app's databases, with its write-ahead log, read on the Mac."""
    into.mkdir(parents=True, exist_ok=True)
    name = Path(remote).name
    for suffix in ("", "-wal"):
        out = subprocess.run(
            ["adb", "-s", base.adb_serial, "exec-out", "run-as", base.PACKAGE, "cat", remote + suffix],
            capture_output=True, timeout=60)
        target = into / (name + suffix)
        if out.returncode == 0 and out.stdout and not out.stdout.startswith(b"run-as:") and not out.stdout.startswith(b"cat:"):
            target.write_bytes(out.stdout)
        elif target.exists():
            target.unlink()
    return into / name


class AppLog:
    """The device's log from here on, kept in a file as it is written.

    Asking for it afterwards is not evidence: the device keeps the last few hundred kilobytes, and reading
    the screen writes that much in seconds, so the line looked for is gone and "it is not there" passes.
    """

    def __init__(self, path, base, clear=True):
        self.path, self.base = Path(path), base
        if clear:
            base.shell("logcat", "-c", check=False)
        base.shell("logcat", "-G", "16M", check=False)
        self.out = self.path.open("wb")
        self.reader = subprocess.Popen(["adb", "-s", base.adb_serial, "logcat", "-v", "epoch"], stdout=self.out)

    def text(self, only=None):
        """All of it, or the lines naming one of `only`. A log that is not being read says nothing."""
        log = self.path.read_text(errors="replace")
        if self.reader.poll() is not None:
            raise AssertionError(f"the device's log stopped being read ({self.reader.returncode})")
        if self.base.PACKAGE not in log:
            raise AssertionError("the log holds nothing of the app")
        if only is None:
            return log
        return "\n".join(line for line in log.splitlines() if any(word in line for word in only))

    def close(self):
        self.reader.terminate()
        self.reader.wait()
        self.out.close()


class Unreadable(AssertionError):
    """A database that says nothing: never the same as one that says no."""


def read_rows(db, sql, args=()):
    if not Path(db).exists() or Path(db).stat().st_size == 0:
        raise Unreadable(f"{Path(db).name} could not be read from the device")
    con = sqlite3.connect(db)
    try:
        return con.execute(sql, args).fetchall()
    except sqlite3.Error as err:
        raise Unreadable(f"{Path(db).name}: {err}") from err
    finally:
        con.close()


def require_nothing_sent(db, log, words):
    """The run's evidence: the device's own rows say nothing was sent or asked, and no handler was cut off."""
    sent = read_rows(db, "SELECT COUNT(*) FROM owner_message")[0][0]
    if sent:
        raise AssertionError(f"{sent} owner_message rows; the early tap must not send")
    asked = read_rows(db, "SELECT key, value FROM pad_state WHERE key LIKE 'request/%'")
    asked = [key for key, value in asked if "/v1/thread/" in str(value)]
    if asked:
        raise AssertionError(f"requests into the conversation are outstanding: {asked}")
    kept = read_rows(db, "SELECT text FROM thread_draft")
    if kept != [(words,)]:
        raise AssertionError(f"the draft rows hold {kept}, wanted {words!r} once")
    over = [line for line in log.splitlines() if TIME_LIMIT in line]
    if over:
        raise AssertionError("a handler ran past its time limit: " + over[0])


def main():
    import android_resume_journey as base

    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    parser.add_argument("--evidence", required=True)
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb_serial = args.serial
    evidence = Path(args.evidence)
    evidence.mkdir(parents=True, exist_ok=True)
    scratch = tempfile.mkdtemp(prefix="jevons-early-tap-")
    lab = log = None
    try:
        base.adb("install", "-r", args.apk, timeout=180)
        log = AppLog(evidence / "logcat.txt", base)
        lab, host_port, code = base.start_lab(
            args.lab, scratch, env={"JEVONS_LAB_HOLD_CONVERSATION": "1"})
        base.clear_for_pairing()
        base.adb("reverse", f"tcp:{args.port}", f"tcp:{host_port}")
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.shell("wm", "dismiss-keyguard")
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)

        def conversation_held():
            try:
                return read_rows(pull_db(base, CHAT_DB, evidence / "replica"), "SELECT COUNT(*) FROM conversation") == [(0,)]
            except Unreadable:
                return False

        def release():
            lab.stdin.write("release\n")
            lab.stdin.flush()

        def shell(*shell_args, **kw):
            if "Send" in shell_args:
                raise AssertionError("the early tap must not tap Send")
            return base.shell(*shell_args, **kw)

        try:
            events = early_tap(evidence, nodes=base.nodes, shell=shell, on_tapped=release, hold_ready=conversation_held)
        except AssertionError:
            # What the app itself said of it, kept with the run that failed.
            print(log.text(only=("PadSession", TIME_LIMIT)), flush=True)
            raise
        if not any(row["event"] == "held" for row in events):
            raise AssertionError("the run finished without a held conversation")
        # The draft is written as it is typed; the copy can be a moment behind the screen.
        deadline = time.monotonic() + 10
        while True:
            try:
                require_nothing_sent(pull_db(base, DEVICE_DB, evidence / "device"), log.text(), WORDS)
                break
            except AssertionError:
                if time.monotonic() > deadline:
                    raise
                time.sleep(0.5)
        print("early tap passed; nothing was sent", flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        if log is not None:
            log.close()
        shutil.rmtree(scratch, ignore_errors=True)


if __name__ == "__main__":
    main()
