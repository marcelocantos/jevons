# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run one command against a private, disposable Android emulator.

Each run gets its own emulator and nothing it shares with another run:
- its console port is taken under an exclusive lock that is held for the whole run, and only
  after checking that no other process is listening on the port or the adb port beside it;
- its virtual device and all its data live in a new directory made for this run alone, so two
  runs never share a device name or a fixture directory;
- the emulator runs in this process's own process group, and on exit (including cancellation)
  only that emulator is stopped. Nothing is ever stopped by name, serial pattern or port.

The emulator has no window and no audio, so nothing plays through the Mac.

The command runs with ANDROID_SERIAL set to the emulator's serial and JEVONS_EMULATOR_DIR set to
the run directory. Run:
    uv run --no-project scripts/lab_emulator.py -- make android-resume-journey
"""

import argparse
import fcntl
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path

SDK = Path(os.environ.get("ANDROID_HOME", Path.home() / "Library/Android/sdk"))
EMULATOR = SDK / "emulator/emulator"
AVDMANAGER = SDK / "cmdline-tools/latest/bin/avdmanager"
DEFAULT_IMAGE = "system-images;android-37.1;google_apis_ps16k;arm64-v8a"
DEFAULT_DEVICE = "pixel_10_pro_fold"
# The emulator's console takes an even port and adb the odd one after it (emulator docs).
FIRST_PORT, LAST_PORT = 5554, 5682
LOCK_DIR = Path(os.environ.get("JEVONS_EMULATOR_LOCKS", Path.home() / ".cache/jevons-emulator-ports"))
BOOT_TIMEOUT = 300
STOP_TIMEOUT = 30


def port_free(port):
    """True when nothing on this machine is listening on the port."""
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            s.bind(("127.0.0.1", port))
        except OSError:
            return False
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.settimeout(0.3)
        return s.connect_ex(("127.0.0.1", port)) != 0


def take_port():
    """Lock a console port for the life of this process and return (port, held lock file).

    The lock is an flock on a per-port file, so it is released when this process ends however it
    ends, and a second run cannot take the same port while this one holds it. A port some process
    outside these runs already listens on is skipped, never taken over.
    """
    LOCK_DIR.mkdir(parents=True, exist_ok=True)
    for port in range(FIRST_PORT, LAST_PORT + 1, 2):
        lock = open(LOCK_DIR / f"{port}.lock", "a+")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            lock.close()
            continue
        if port_free(port) and port_free(port + 1):
            lock.seek(0)
            lock.truncate()
            lock.write(f"{os.getpid()}\n")
            lock.flush()
            return port, lock
        fcntl.flock(lock, fcntl.LOCK_UN)
        lock.close()
    raise SystemExit("no free emulator port between %d and %d" % (FIRST_PORT, LAST_PORT))


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def sweep(base):
    """Remove run directories whose run has ended without cleaning up.

    A cancelled job can be killed before it removes its own directory (a virtual device is about
    a gigabyte). Each run records its pid in its directory; one whose process is gone is stale.
    A directory with no pid yet is still being made, and is left alone.
    """
    for old in base.glob("jevons-emulator-*"):
        try:
            pid = int((old / "owner").read_text())
        except (OSError, ValueError):
            continue
        if not alive(pid):
            shutil.rmtree(old, ignore_errors=True)
            print(f"lab emulator: removed {old.name}, left by an ended run", flush=True)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--image", default=DEFAULT_IMAGE, help="sdkmanager system image path")
    ap.add_argument("--device", default=DEFAULT_DEVICE, help="avdmanager hardware profile")
    ap.add_argument("--keep", action="store_true", help="keep the run directory afterwards")
    ap.add_argument("--no-sweep", action="store_true", help="leave run directories from earlier runs alone")
    ap.add_argument("--emulator-arg", action="append", default=[], metavar="ARG",
                    help="one more argument for the emulator itself (--emulator-arg=-camera-back --emulator-arg=virtualscene)")
    ap.add_argument("command", nargs=argparse.REMAINDER)
    args = ap.parse_args()
    command = args.command[1:] if args.command[:1] == ["--"] else args.command
    if not command:
        raise SystemExit("name the command to run after --")

    spyder = shutil.which("spyder")
    if spyder is None:
        raise SystemExit("spyder is not on PATH: without an idle-halt keep, its watcher stops this emulator mid-run")
    port, lock = take_port()
    serial = f"emulator-{port}"
    base = Path(subprocess.run(["scratch-root"], capture_output=True, text=True).stdout.strip() or tempfile.gettempdir())
    if not args.no_sweep:
        sweep(base)
    run_dir = Path(tempfile.mkdtemp(prefix=f"jevons-emulator-{port}-", dir=base))
    (run_dir / "owner").write_text(str(os.getpid()))
    # Unique across runs: Spyder's idle-halt watcher keys its keeps on the AVD name.
    avd = "jevons-lab-" + run_dir.name.removeprefix("jevons-emulator-")
    env = dict(os.environ, ANDROID_AVD_HOME=str(run_dir / "avd"), ANDROID_SERIAL=serial, JEVONS_EMULATOR_DIR=str(run_dir))
    print(f"lab emulator: {serial}, run directory {run_dir}", flush=True)

    emulator = None
    stopped = False
    kept = False

    def stop(*_):
        nonlocal stopped
        if stopped:
            return
        stopped = True
        if kept:
            subprocess.run([spyder, "idle-halt", "unkeep", avd], capture_output=True, timeout=60)
        # Only this run's emulator: by its own serial, then by its own pid.
        if emulator is not None and emulator.poll() is None:
            subprocess.run(["adb", "-s", serial, "emu", "kill"], capture_output=True, timeout=STOP_TIMEOUT)
            try:
                emulator.wait(timeout=STOP_TIMEOUT)
            except subprocess.TimeoutExpired:
                emulator.kill()
                emulator.wait()
        if not args.keep:
            shutil.rmtree(run_dir, ignore_errors=True)
        fcntl.flock(lock, fcntl.LOCK_UN)
        lock.close()

    def cancelled(signum, _frame):
        stop()
        sys.exit(128 + signum)

    signal.signal(signal.SIGTERM, cancelled)
    signal.signal(signal.SIGINT, cancelled)
    signal.signal(signal.SIGHUP, cancelled)
    try:
        (run_dir / "avd").mkdir()
        subprocess.run([str(AVDMANAGER), "--silent", "create", "avd", "--name", avd, "--package", args.image,
                        "--device", args.device], input="no\n", text=True, env=env, check=True, capture_output=True)
        emulator = subprocess.Popen(
            [str(EMULATOR), "-avd", avd, "-port", str(port), "-no-window", "-no-audio", "-no-snapshot",
             "-no-boot-anim", "-gpu", "swiftshader_indirect", *args.emulator_arg],
            env=env, stdout=open(run_dir / "emulator.log", "w"), stderr=subprocess.STDOUT)
        deadline = time.monotonic() + BOOT_TIMEOUT
        while True:
            if emulator.poll() is not None:
                raise SystemExit(f"the emulator exited during boot; see {run_dir / 'emulator.log'}")
            booted = subprocess.run(["adb", "-s", serial, "shell", "getprop", "sys.boot_completed"],
                                    capture_output=True, text=True, timeout=30).stdout.strip()
            if booted == "1":
                break
            if time.monotonic() > deadline:
                raise SystemExit(f"{serial} did not boot within {BOOT_TIMEOUT} s")
            time.sleep(2)
        print(f"lab emulator: {serial} booted", flush=True)
        # Spyder halts emulators it thinks are idle (🎯T308); keep this one for the run.
        # Refused (Spyder asks for the owner's credential), the run goes on: an emulator a journey
        # is driving is not idle. Said, so a run that is halted anyway is explained.
        keep = subprocess.run([spyder, "idle-halt", "keep", avd, "--for", "3h", "--reason", "jevons lab run " + run_dir.name],
                              capture_output=True, text=True, timeout=60)
        kept = keep.returncode == 0
        if not kept:
            print(f"lab emulator: Spyder would not keep {avd} from its idle halt: {(keep.stderr or keep.stdout).strip()}", flush=True)
        return subprocess.run(command, env=env).returncode
    finally:
        stop()


if __name__ == "__main__":
    sys.exit(main())
