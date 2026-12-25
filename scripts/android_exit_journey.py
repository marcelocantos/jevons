# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a crash and the logs before it reach the service through the device's own database.

On a lab device held with spyder (never an owner's device), with a lab build and the lab backend:
- an earlier build's leftovers (a file journal with one shipped and one unshipped line, and a
  preferences queue holding one exit) are moved into pad_log once at the first start and deleted;
- an uncaught exception (am crash) leaves its fatal line in the device's pad_log before the process
  dies, with nothing staged in a file or in preferences;
- the next start writes the platform's record of that death into pad_log as one exit row, naming
  the build that died and what the crash said, and the service log carries it once, at the time
  the process died;
- another start (a force-stop) writes its own exit and not the crash again, in the table or in the
  service log.

The device is muted first; nothing here plays sound. Run:
    spyder reserve Pixel --as jevons-exit --ttl 3600 --note "exit journey"
    LAB_ORIGIN=http://127.0.0.1:17481 make -C android lab
    uv run --no-project python -B scripts/android_exit_journey.py --device Pixel --as jevons-exit \
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17481
"""

import argparse
import importlib.util
import json
import os
import re
import secrets
import shutil
import string
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
sending = load("android_send_journey")

PACKAGE = base.PACKAGE
# Owner devices this journey refuses outright, whatever is reserved.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
WAIT = 90.0
PLANTED_LINE = "legacy journal line that the daemon never took"
SHIPPED_LINE = "legacy journal line already in pad_log"
PLANTED_EXIT = "111@1700000000000"
JOURNAL = "files/jevons-log"
PREFS = "shared_prefs/jevons_preferences.xml"


def run_as(*args, stdin=None):
    return subprocess.run(["adb", "-s", base.adb_serial, "exec-in" if stdin is not None else "exec-out", "run-as", PACKAGE, *args],
                          input=stdin, capture_output=True, timeout=60)


def compact(value):
    """JSON as the journal wrote it: no spaces."""
    return json.dumps(value, separators=(",", ":"))


def exists(path):
    out = run_as("ls", "-d", path)
    return bool(out.stdout.strip()) and b"No such file" not in out.stdout + out.stderr


def plant_legacy(now_ms):
    """What the build before this one left on a device: a journal the daemon took one line of, and a queue."""
    run_as("sh", "-c", f"mkdir -p {JOURNAL} shared_prefs")
    segment = "\n".join([
        compact({"seq": 1, "t": now_ms - 2000, "level": "info", "tag": "Planted", "message": SHIPPED_LINE}),
        compact({"seq": 2, "t": now_ms - 1000, "level": "error", "tag": "Planted", "message": PLANTED_LINE}),
    ]) + "\n"
    run_as("sh", "-c", f"cat > {JOURNAL}/state.json", stdin=b"planted-journal\n1\n0\n0\n")
    run_as("sh", "-c", f"cat > {JOURNAL}/000000000001.log", stdin=segment.encode())
    queue = json.dumps([{"id": PLANTED_EXIT, "reason": "LOW_MEMORY", "process": PACKAGE, "description": "planted"}])
    xml = ("<?xml version='1.0' encoding='utf-8' standalone='yes' ?>\n<map>\n    <string name=\"exit.queue\">"
           + queue.replace("&", "&amp;").replace("<", "&lt;").replace('"', "&quot;") + "</string>\n</map>\n")
    run_as("sh", "-c", f"cat > {PREFS}", stdin=xml.encode())
    assert run_as("cat", f"{JOURNAL}/state.json").stdout.startswith(b"planted-journal"), "the journal was not planted"


def start_lab(scratch, binary, log):
    shutil.rmtree(scratch, ignore_errors=True)
    os.makedirs(scratch)
    code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(base.CODE_LENGTH))
    lab = subprocess.Popen([binary, "lab", "--home", scratch, "--addr", "127.0.0.1:0"], stdin=subprocess.PIPE,
                           stdout=subprocess.PIPE, stderr=log, text=True)
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    ready = lab.stdout.readline()
    if not ready.startswith("READY"):
        lab.kill()
        raise SystemExit("lab backend did not start: " + ready)
    return lab, int(ready.split()[1].rsplit(":", 1)[1]), code


def pair_with_legacy(port, host_port, code):
    base.clear_for_pairing()
    plant_legacy(int(time.time() * 1000))
    base.adb("reverse", f"tcp:{port}", f"tcp:{host_port}")
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
    base.expect_chat("after pairing", base.PAIRING_TIMEOUT)


def pad_log(scratch, where="1 = 1"):
    """The device's pad_log as the app holds it now, as dicts."""
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / "device")
    return [dict(zip(("pk", "at", "source", "line"), r)) for r in sending.query(
        db, f"SELECT pk, at, source, line FROM pad_log WHERE {where} ORDER BY pk")]


def wait_for_rows(scratch, what, where, enough, timeout=WAIT):
    deadline = time.monotonic() + timeout
    rows = []
    while time.monotonic() < deadline:
        rows = pad_log(scratch, where)
        if enough(rows):
            return rows
        time.sleep(2)
    raise AssertionError(f"{what}: not in pad_log after {timeout:.0f}s; rows: {[r['line'][:160] for r in rows][-6:]}")


def pid():
    return base.shell("pidof", PACKAGE, check=False).strip()


def wait_for_log(path, pattern, timeout=WAIT):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        found = re.findall(pattern, Path(path).read_text(errors="replace"))
        if found:
            return found
        time.sleep(2)
    raise AssertionError(f"the service log has no line matching {pattern!r} after {timeout:.0f}s:\n"
                         + "\n".join(l for l in Path(path).read_text(errors="replace").splitlines() if "pad exit" in l or "device" in l)[-1500:])


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--device", required=True, help="a lab device's spyder alias, reserved with --as")
    parser.add_argument("--as", dest="owner", required=True, help="the name the lab device is reserved under")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    held = json.loads(subprocess.check_output(["spyder", "reservations", "--json"], text=True) or "[]")
    if not any(r.get("device") == args.device and r.get("owner") == args.owner for r in held):
        raise SystemExit(f"{args.device} is not reserved as {args.owner}: reserve it with spyder first")
    serial = json.loads(subprocess.check_output(["spyder", "resolve", args.device], text=True)).get("android_serial", "")
    if not serial or serial in OWNERS:
        raise SystemExit(f"Refusing {args.device}: not an Android lab device")
    base.adb_serial = serial
    sending.base.adb_serial = serial
    for stream in (1, 2, 3, 4, 5, 10):
        base.shell("cmd", "audio", "adj-mute", str(stream), check=False)
    assert base.shell("cmd", "audio", "is-stream-mute", "3", check=False).strip().endswith("true"), "the device is not muted"
    scratch = Path(tempfile.mkdtemp(prefix="jevons-exit-"))
    service_log = scratch / "service.log"
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        with open(service_log, "w") as log:
            for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
                lab, host_port, code = start_lab(str(scratch / "lab"), args.lab, log)
                try:
                    pair_with_legacy(args.port, host_port, code)
                    break
                except AssertionError as failed:
                    print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                    lab.terminate()
                    lab.wait()
                    if attempt == base.PAIRING_ATTEMPTS:
                        raise SystemExit("Could not pair the lab build; the journey did not run")

            # 1. What an earlier build left is moved into pad_log once and deleted.
            rows = wait_for_rows(scratch, "the journal's unshipped line and the queued exit", "1 = 1",
                                 lambda r: any(PLANTED_LINE in x["line"] for x in r) and any(PLANTED_EXIT in x["line"] for x in r))
            assert not any(SHIPPED_LINE in x["line"] for x in rows), "a line the daemon had already taken was written again"
            moved = next(x for x in rows if PLANTED_LINE in x["line"])
            assert moved["source"] == "host" and '"level":"error"' in moved["line"][:60], moved
            assert next(x for x in rows if PLANTED_EXIT in x["line"])["source"] == "exit"
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline and (exists(JOURNAL) or b"exit.queue" in run_as("cat", PREFS).stdout):
                time.sleep(1)
            assert not exists(JOURNAL), "the journal folder is still on the device"
            assert b"exit.queue" not in run_as("cat", PREFS).stdout, "the preferences queue is still on the device"
            print("PASS an earlier build's journal and exit queue moved into pad_log once and are gone", flush=True)

            # 2. An uncaught exception: its fatal line is in the database before the process is.
            before = pid()
            assert before, "the app is not running"
            crashed_after = int(time.time() * 1000)
            for _ in range(3):
                print(base.shell("am", "crash", PACKAGE, check=False).strip(), flush=True)
                deadline = time.monotonic() + 15
                while time.monotonic() < deadline and pid() == before:
                    time.sleep(0.5)
                if pid() != before:
                    break
            assert pid() != before, "the app did not die"
            fatal = pad_log(scratch, "source = 'host' AND line LIKE '%\"level\":\"fatal\"%'")
            assert fatal and "uncaught on" in fatal[-1]["line"], f"no fatal line in pad_log: {fatal}"
            print("PASS the uncaught exception's fatal line was committed to pad_log before the process died:",
                  json.loads(fatal[-1]["line"])["message"][:110].replace("\n", " "), flush=True)

            # 3. The next start writes the platform's record of that death, once, and the service has it.
            base.shell("am", "start", "-n", base.ACTIVITY)
            base.expect_chat("after the crash")
            crashes = wait_for_rows(scratch, "the exit row for the crash", f"source = 'exit' AND at > {crashed_after} AND line LIKE '%\"reason\":\"CRASH\"%'", lambda r: len(r) >= 1)
            exit_row = json.loads(crashes[-1]["line"])
            print("exit row:", {k: exit_row.get(k) for k in ("id", "reason", "process", "importance", "app_version", "app_commit", "crash")}, flush=True)
            assert len(crashes) == 1, f"the crash is in pad_log {len(crashes)} times"
            assert exit_row["reason"] == "CRASH" and exit_row["process"] == PACKAGE
            assert exit_row["app_version"] and exit_row["app_commit"], "the exit does not name the build that died"
            assert exit_row["crash"], "the exit does not say what the crash was"
            assert crashes[-1]["at"] == exit_row["at"], "the row is not about the time the process died"
            print("PASS the crash is one exit row naming the build and what the crash said", flush=True)
            # Earlier runs' deaths are in the platform's history, so they are in the table and the log too:
            # this crash is the one with its own id.
            crash_id = re.escape(exit_row["id"])
            logged = wait_for_log(service_log, rf"pad exit [0-9: .-]+ CRASH[^\n]*id {crash_id}[^\n]*")
            assert len(logged) == 1, logged
            print("PASS the service log has it once:", logged[0][:240], flush=True)

            # 4. Another start does not write the crash again.
            base.shell("am", "force-stop", PACKAGE)
            base.shell("am", "start", "-n", base.ACTIVITY)
            base.expect_chat("after a force-stop")
            exits = wait_for_rows(scratch, "the force-stop's exit", f"source = 'exit' AND at > {crashed_after}",
                                  lambda r: len(r) >= 2 and any("USER_REQUESTED" in x["line"] for x in r))
            assert len([x for x in exits if '"reason":"CRASH"' in x["line"]]) == 1, "the crash was written again"
            ids = [json.loads(x["line"])["id"] for x in exits]
            assert len(ids) == len(set(ids)), f"an exit is in pad_log twice: {ids}"
            time.sleep(8)  # the sync after it
            text = service_log.read_text(errors="replace")
            assert len(re.findall(rf"pad exit [0-9: .-]+ CRASH[^\n]*id {crash_id}", text)) == 1, "the service logged the crash again"
            assert "USER_REQUESTED" in text, "the service did not log the force-stop's exit"
            print("PASS another start writes its own exit and not the crash again, in the table or the service log", flush=True)
            print("PASS android exit journey", flush=True)
    except AssertionError:
        print("service log tail:\n" + "\n".join(service_log.read_text(errors="replace").splitlines()[-25:]), flush=True)
        print("device pad_log (latest):", [r["line"][:200] for r in pad_log(scratch)][-12:], flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        base.shell("am", "force-stop", PACKAGE, check=False)
        shutil.rmtree(scratch, ignore_errors=True)


if __name__ == "__main__":
    main()
