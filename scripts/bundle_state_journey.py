# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A background pad takes a bundle published while it is away (T1478).

Android: an emulator (never the owner's device), the lab APK, and a lab
backend. The script starts and stops the backend. iOS: a simulator this
run creates and deletes, and a lab build that refuses any port but its own.

Nothing is played on the Mac. The Android emulator is started with no audio
by scripts/lab_emulator.py. This script does not start speech.

Run:
    uv run --no-project scripts/bundle_state_journey.py android --serial emulator-5554 \\
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17469
    uv run --no-project scripts/bundle_state_journey.py ios
"""

import argparse
import json
import os
import secrets
import shutil
import socket
import string
import sqlite3
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
ANDROID_PACKAGE = "com.canticode.jevons.lab"
ANDROID_ACTIVITY = ANDROID_PACKAGE + "/com.canticode.jevons.MainActivity"
IOS_BUNDLE = "com.canticode.jevons.simlab"
CODE_LENGTH = 8
# A fresh Android install can spend the entire first deadline in the OS
# and installed UI before the service even sees a pairing request (cv 4627).
# Measure that separately. No extra wait once the pairing exchange succeeds.
COLD_START = 45.0
CATCH_UP = 20.0
AFTER_PUBLISH = 15.0

adb_serial = ""


def adb(*args, check=True, timeout=180):
    result = subprocess.run(["adb", "-s", adb_serial, *args], capture_output=True, text=True, timeout=timeout)
    if check and result.returncode != 0:
        raise SystemExit("adb " + " ".join(args) + " failed: " + (result.stderr or result.stdout).strip())
    return result.stdout


def shell(*args, **kw):
    return adb("shell", *args, **kw)


def start_lab(binary, scratch, addr):
    os.makedirs(scratch, exist_ok=True)
    code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(CODE_LENGTH))
    lab = subprocess.Popen(
        [binary, "lab", "--bundle-journey", "--home", scratch, "--addr", addr],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
    )
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    ready = lab.stdout.readline()
    if not ready.startswith("READY"):
        lab.kill()
        raise SystemExit("lab backend did not start: " + ready)
    port = int(ready.split()[1].rsplit(":", 1)[1])
    return lab, port, code


def state(port):
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/lab/bundle-state", timeout=5) as response:
        return json.load(response)


def publish(lab, command="publish"):
    lab.stdin.write(command + "\n")
    lab.stdin.flush()


def wait_status(port, description, timeout, want):
    deadline = time.monotonic() + timeout
    last = {}
    while time.monotonic() < deadline:
        try:
            last = state(port)
        except Exception as problem:
            last = {"error": str(problem)}
        else:
            if want(last):
                return last
        time.sleep(0.3)
    raise AssertionError(f"{description}: last {last}")


def first_publication(port, platform, started):
    paired = wait_status(port, platform + " never completed pairing", COLD_START, lambda s: s["paired"])
    connected = time.monotonic()
    print(f"{platform} cold launch to pairing {connected - started:.2f}s", flush=True)
    taken = wait_running(port, platform + " missed the first publication", CATCH_UP, paired["served"])
    assert not taken["unpaired_download"] and taken["downloads"] > 0 and taken["status"] == "current", taken
    print(f"{platform} paired on {taken['running']} after {time.monotonic() - connected:.2f}s", flush=True)
    return taken


def wait_running(port, description, timeout, want_served=None):
    deadline = time.monotonic() + timeout
    last = {}
    while time.monotonic() < deadline:
        try:
            last = state(port)
        except Exception as problem:
            last = {"error": str(problem)}
        else:
            served, running = last.get("served") or "", last.get("running") or ""
            if served and running == served and not last.get("silent") and (want_served is None or served == want_served):
                return last
        time.sleep(0.5)
    raise AssertionError(f"{description}: last {last}")


def wait_until_served_changes(port, previous, timeout):
    """The publish has landed in the replica the service is serving."""
    deadline = time.monotonic() + timeout
    last = {}
    while time.monotonic() < deadline:
        last = state(port)
        if last.get("served") and last["served"] != previous:
            return last
        time.sleep(0.2)
    raise AssertionError(f"publish did not change the served hash from {previous}: {last}")


def android_background():
    shell("input", "keyevent", "KEYCODE_HOME")
    deadline = time.monotonic() + 10
    focus = ""
    while time.monotonic() < deadline:
        focus = ""
        for line in shell("dumpsys", "activity", "activities", check=False).splitlines():
            if "topResumedActivity" in line:
                focus = line
        if ANDROID_PACKAGE not in focus:
            break
        time.sleep(0.4)
    else:
        raise AssertionError("Home did not leave the app: " + focus)
    # The process stays. A held chat read takes the bundle.
    if not shell("pidof", ANDROID_PACKAGE, check=False).strip():
        raise AssertionError("the app process ended when it left the foreground")


def android_pair(apk_port, host_port, code):
    shell("pm", "clear", ANDROID_PACKAGE)
    if int(shell("getprop", "ro.build.version.sdk")) >= 33:
        shell("pm", "grant", ANDROID_PACKAGE, "android.permission.POST_NOTIFICATIONS", check=False)
    adb("reverse", f"tcp:{apk_port}", f"tcp:{host_port}")
    shell("input", "keyevent", "KEYCODE_WAKEUP")
    shell("wm", "dismiss-keyguard")
    shell("am", "start", "-n", ANDROID_ACTIVITY, "--es", "JEVONS_PAIRING_CODE", code)


def run_android(args):
    global adb_serial
    adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = tempfile.mkdtemp(prefix="jevons-bundle-state-", dir=str(ROOT))
    lab = None
    code = "[unpaired]"
    completed = False
    try:
        adb("install", "-r", args.apk, timeout=180)
        lab, host_port, code = start_lab(args.lab, scratch, "127.0.0.1:0")
        before_pair(lab, host_port)
        started = time.monotonic()
        android_pair(args.port, host_port, code)
        caught = first_publication(host_port, "android", started)
        android_background()
        previous = caught["served"]
        started = time.time()
        publish(lab)
        changed = wait_until_served_changes(host_port, previous, 10)
        taken = wait_running(host_port, "background pad did not take the publication", AFTER_PUBLISH, changed["served"])
        if taken["served"] != changed["served"] or taken["running"] != changed["served"]:
            raise AssertionError(taken)
        elapsed = time.time() - started
        print(
            f"android publish {changed['served']} at service {changed['at']} "
            f"running after {elapsed:.2f}s (from the publish command)",
            flush=True,
        )

        def hold(reason):
            shell("am", "start", "-n", ANDROID_ACTIVITY, "--es", "lab_hold", reason)

        def relaunch():
            shell("am", "force-stop", ANDROID_PACKAGE)
            shell("am", "start", "-n", ANDROID_ACTIVITY)

        def running():
            # Only the disposable emulator's synthetic device database.
            db = Path(scratch) / "local.db"
            for suffix in ["", "-wal"]:
                data = subprocess.run(["adb", "-s", adb_serial, "exec-out", "run-as", ANDROID_PACKAGE,
                                       "cat", "no_backup/jevons-device.db" + suffix], capture_output=True, check=True).stdout
                if data.startswith((b"SQLite format", b"\x37\x7f\x06")):
                    Path(str(db) + suffix).write_bytes(data)
            return local_running(db)

        hold("off")
        stress(lab, host_port, "android", hold, relaunch, running, scratch, args.lab)
        completed = True
        return elapsed
    finally:
        if lab is not None and lab.poll() is None:
            lab.kill()
            lab.wait(timeout=5)
        shutil.rmtree(scratch, ignore_errors=True)
        if not completed:
            log = adb("logcat", "-d", "-s", "Jevons:D", check=False)
            for line in log.splitlines()[-120:]:
                if "Bundle: " in line or "PadSession: " in line or "DeviceSync: " in line:
                    print(line.replace(code, "[code]"), flush=True)


def free_ephemeral_port():
    for _ in range(20):
        sock = socket.socket()
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.close()
        if port >= 49152:
            return port
    raise SystemExit("could not bind an ephemeral port at or above 49152")


def simctl(*args, check=True, timeout=180):
    result = subprocess.run(["xcrun", "simctl", *args], capture_output=True, text=True, timeout=timeout)
    if check and result.returncode != 0:
        raise SystemExit("simctl " + " ".join(args) + " failed: " + (result.stderr or result.stdout).strip())
    return result.stdout


def ios_runtime():
    listing = json.loads(subprocess.run(["xcrun", "simctl", "list", "runtimes", "-j"], capture_output=True, text=True, check=True).stdout)
    found = [r for r in listing.get("runtimes", []) if r.get("isAvailable") and r.get("name", "").startswith("iOS")]
    if not found:
        raise SystemExit("no iOS simulator runtime")
    return found[-1]["identifier"]


def ios_device_type():
    listing = json.loads(subprocess.run(["xcrun", "simctl", "list", "devicetypes", "-j"], capture_output=True, text=True, check=True).stdout)
    types = listing.get("devicetypes", [])
    for name in ("iPhone 17", "iPhone 16", "iPhone 15", "iPhone SE (3rd generation)"):
        for item in types:
            if item.get("name") == name:
                return item["identifier"]
    for item in types:
        if str(item.get("name", "")).startswith("iPhone"):
            return item["identifier"]
    raise SystemExit("no iPhone simulator device type")


def build_sim_app(derived):
    subprocess.run(
        ["xcodebuild", "-quiet", "-project", "ios/Jevons.xcodeproj", "-scheme", "Jevons",
         "-configuration", "Debug", "-destination", "generic/platform=iOS Simulator",
         "-derivedDataPath", derived,
         "SWIFT_ACTIVE_COMPILATION_CONDITIONS=$(inherited) JEVONS_SIM_LAB",
         "PRODUCT_BUNDLE_IDENTIFIER=" + IOS_BUNDLE,
         "CODE_SIGNING_ALLOWED=NO", "CODE_SIGN_IDENTITY=",
         "build"],
        cwd=ROOT, check=True,
    )
    apps = list(Path(derived).glob("Build/Products/Debug-iphonesimulator/*.app"))
    if len(apps) != 1:
        raise SystemExit(f"expected one simulator app, found {apps}")
    return apps[0]


def run_ios():
    port = free_ephemeral_port()
    scratch = tempfile.mkdtemp(prefix="jevons-bundle-state-ios-", dir=str(ROOT))
    derived = str(ROOT / "build" / "simlab")
    udid = None
    lab = None
    try:
        app = build_sim_app(derived)
        udid = simctl("create", "jevons-bundle-state", ios_device_type(), ios_runtime()).strip()
        simctl("boot", udid)
        simctl("bootstatus", udid, "-b")
        # The simulator stays headless. No speech is started.
        simctl("install", udid, str(app))
        lab, host_port, code = start_lab(str(ROOT / "bin" / "jevons"), scratch, f"127.0.0.1:{port}")
        if host_port != port:
            raise SystemExit(f"lab bound {host_port}, asked for {port}")
        before_pair(lab, port)
        env = os.environ.copy()
        env["SIMCTL_CHILD_LAB_PORT"] = str(port)
        env["SIMCTL_CHILD_JEVONS_PAIRING_CODE"] = code
        started = time.monotonic()
        subprocess.run(["xcrun", "simctl", "launch", udid, IOS_BUNDLE], check=True, env=env, capture_output=True, text=True)
        try:
            caught = first_publication(port, "ios", started)
        except AssertionError:
            container = Path(simctl("get_app_container", udid, IOS_BUNDLE, "data").strip())
            print("Local running fact", local_running(container / "Library" / "Application Support" / "jevons-device.db"))
            raise
        # Leave the app without ending it. Preferences comes forward; Jevons stays alive.
        simctl("launch", udid, "com.apple.Preferences")
        previous = caught["served"]
        started = time.time()
        publish(lab)
        changed = wait_until_served_changes(port, previous, 10)
        wait_running(port, "background simulator did not take the publication", AFTER_PUBLISH, changed["served"])
        elapsed = time.time() - started
        print(
            f"ios publish {changed['served']} at service {changed['at']} "
            f"running after {elapsed:.2f}s (from the publish command)",
            flush=True,
        )
        def ios_hold(reason):
            # Arm the hold before the app is woken. A suspended app does not
            # poll, and a URL can land after the publish has already loaded.
            container = Path(simctl("get_app_container", udid, IOS_BUNDLE, "data").strip())
            hold = container / "Library" / "Application Support" / "lab-hold"
            hold.parent.mkdir(parents=True, exist_ok=True)
            hold.write_text(reason)
            simctl("launch", udid, IOS_BUNDLE)
        ios_hold("off")
        container = Path(simctl("get_app_container", udid, IOS_BUNDLE, "data").strip())
        db = container / "Library" / "Application Support" / "jevons-device.db"

        def relaunch():
            simctl("terminate", udid, IOS_BUNDLE)
            env.pop("SIMCTL_CHILD_JEVONS_PAIRING_CODE")
            subprocess.run(["xcrun", "simctl", "launch", udid, IOS_BUNDLE], env=env, check=True, capture_output=True)

        subprocess.run(["xcrun", "swift", "ios/tests/Backup.swift", str(db.parent)], check=True)
        stress(lab, port, "ios", ios_hold, relaunch, lambda: local_running(db), scratch, str(ROOT / "bin" / "jevons"))
        return elapsed
    finally:
        if lab is not None and lab.poll() is None:
            lab.kill()
            lab.wait(timeout=5)
        if udid:
            subprocess.run(["xcrun", "simctl", "shutdown", udid], capture_output=True)
            subprocess.run(["xcrun", "simctl", "delete", udid], capture_output=True)
        shutil.rmtree(scratch, ignore_errors=True)


def local_running(db):
    with sqlite3.connect(db.as_uri() + "?mode=ro", uri=True, timeout=1) as conn:
        row = conn.execute("SELECT value FROM pad_state WHERE key='running_bundle'").fetchone()
        return json.loads(row[0]) if row else {}


def before_pair(lab, port):
    # Force the first authenticated publication to differ from the installed pairing UI.
    initial = state(port)
    publish(lab)
    first = wait_until_served_changes(port, initial["served"], 5)
    assert first["downloads"] == 0 and not first["running"], first


def stress(lab, port, platform, hold, relaunch, running, scratch, binary):
    def changed(command):
        old = state(port)["served"]
        publish(lab, command)
        return wait_until_served_changes(port, old, 5)

    def blocked():
        target = changed("publish-slow")
        return wait_status(port, "partial download", AFTER_PUBLISH,
                           lambda s: s["served"] == target["served"] and s["blocked"] == 1)

    def current(target):
        result = wait_running(port, platform + " did not take the publication", AFTER_PUBLISH, target["served"])
        assert result["gaps"] == 0, result
        return result

    # Give each primitive its own VM call. Combining every exception and
    # writer handoff hit Android's 250 ms execution limit in cv 4654.
    for cmd in ("publish-device_exec", "publish-device_query", "publish-chat_query", "publish-check-swap"):
        target = changed(cmd)
        result = wait_status(port, cmd, AFTER_PUBLISH, lambda s: s["status"] in ("current", "refused"))
        assert result["running"] == target["served"], result
    print(f"{platform} host SQL boundaries and pending send through swap verified", flush=True)

    current(changed("publish-transient"))
    stuck = changed("publish-timeout")
    diagnostic = wait_status(port, "startup limit not counted", AFTER_PUBLISH, lambda s: (
        s["served"] == stuck["served"] and s["running"] == stuck["running"]
        and s["status"] == "timeout" and s["count"] >= 2 and s["stage"] == "restore"))
    assert diagnostic["gaps"] == 1, diagnostic
    assert diagnostic["downloads"] <= stuck["downloads"] + 1 and not diagnostic["silent"], diagnostic
    current(changed("publish"))
    print(f"{platform} recovered from one failure, reported {diagnostic['count']} time limits and took the next publish", flush=True)

    # A real chat change must get through while a download is blocked.
    # No release signal ends this hold.
    slow = blocked()
    hold("expiring")
    publish(lab, "warning During download")
    held = wait_status(port, "audio began while downloading", 8, lambda s: s["status"] == "held")
    assert held["reason"] == "audio" and held["running"] == slow["running"], held
    assert 0 < held["until"] - time.time() * 1000 <= 5000, held
    progress = wait_status(port, "chat stalled behind download", 5, lambda s: s["pulls"] >= slow["pulls"] + 2)
    assert progress["blocked"] and progress["until"] == held["until"], progress
    publish(lab, "release")
    finished = wait_status(port, "download did not finish", 5, lambda s: not s["blocked"])
    assert finished["status"] == "held" and finished["downloads"] == slow["downloads"], finished
    while time.time() * 1000 < held["until"] - 100:
        observed = state(port)
        assert observed["running"] == slow["running"] and observed["until"] == held["until"], observed
        time.sleep(0.1)
    taken = current(slow)
    assert taken["downloads"] == slow["downloads"], taken
    print(f"{platform} chat advanced while downloading; held at swap, expired at {held['until']}, one download", flush=True)
    hold("off")

    # The second publication must win before the response for the first is released.
    slow = blocked()
    newest = changed("publish")
    during = wait_status(port, "latest download while first stalled", 8,
                         lambda s: s["downloads"] > slow["downloads"])
    assert during["running"] == slow["running"], during
    publish(lab, "release")
    current(newest)
    print(f"{platform} rapid publishes {slow['served']} then {newest['served']}", flush=True)

    # The lab serves wrong envelopes until explicitly released. No invented
    # refusal, no change of VM, and the same publication can still recover.
    for kind in ("label", "manifest", "oversize", "deep"):
        bad = changed("publish-" + kind)
        observed = wait_status(port, "did not reconsider " + kind, 8,
                               lambda s: s["downloads"] >= bad["downloads"] + 2)
        assert observed["running"] == bad["running"] and observed["status"] == "behind", observed
        publish(lab, "release")
        current(bad)
    current(changed("publish-identity"))
    print(f"{platform} invalid label, manifest, oversized and deep responses discarded; generated identity rebuilt", flush=True)
    phase_refuse(lab, port, platform)

    slow = blocked()
    lab.kill()
    lab.wait(timeout=5)
    restarted, _, _ = start_lab(binary, scratch, f"127.0.0.1:{port}")
    try:
        recovered = current(slow)
        assert recovered["at"] == slow["at"] and recovered["downloads"] > 0, recovered
        print(f"{platform} recovered the same publication after a service restart mid-download", flush=True)
    finally:
        restarted.kill()
        restarted.wait(timeout=5)

    old = running()
    assert old["hash"] == recovered["served"], old
    relaunch()
    deadline = time.monotonic() + AFTER_PUBLISH
    while time.monotonic() < deadline:
        try:
            fresh = running()
        except sqlite3.Error:
            fresh = {}
        if fresh.get("loaded_at", 0) > old["loaded_at"]:
            assert fresh["hash"] == recovered["served"], fresh
            print(f"{platform} offline relaunch verified {fresh['hash']} at {fresh['loaded_at']}", flush=True)
            return
        time.sleep(0.3)
    raise AssertionError(f"{platform} did not start offline: {old} {fresh}")


def phase_refuse(lab, port, platform):
    """A bundle that does not compile is refused, and a later good one still loads."""
    running = state(port)["running"]
    previous = state(port)["served"]
    started = time.time()
    publish(lab, "publish-bad")
    changed = wait_until_served_changes(port, previous, 10)
    refused = wait_status(port, f"{platform} refused the bad bundle", AFTER_PUBLISH, lambda s: (
        s.get("served") == changed["served"] and s.get("status") == "refused"
        and s.get("running") == running and s.get("module") == "jevons" and s.get("stage") == "load" and s.get("error")))
    print(
        f"{platform} refused {refused['served']} module {refused.get('module')!r} "
        f"after {time.time() - started:.2f}s: {refused.get('error')}",
        flush=True,
    )
    assert refused["gaps"] == 1, refused
    assert "jevons:1:" in refused["error"] and "Incomplete statement" in refused["error"], refused
    publish(lab, "warning During refusal")
    stable = wait_status(port, "chat stopped on refusal", 6, lambda s: s["pulls"] >= refused["pulls"] + 2)
    assert stable["downloads"] == refused["downloads"] and stable["status"] == "refused", stable
    publish(lab)
    nxt = wait_until_served_changes(port, changed["served"], 10)
    taken = wait_running(port, f"{platform} did not recover from refusal", AFTER_PUBLISH, nxt["served"])
    print(f"{platform} after refusal, running {taken['running']} after {time.time() - started:.2f}s", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("platform", choices=("android", "ios"))
    parser.add_argument("--serial", default="")
    parser.add_argument("--apk", default="")
    parser.add_argument("--port", type=int, default=0)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    if args.platform == "android":
        if not args.serial or not args.apk or not args.port:
            raise SystemExit("android needs --serial, --apk and --port")
        run_android(args)
    else:
        run_ios()


if __name__ == "__main__":
    main()
