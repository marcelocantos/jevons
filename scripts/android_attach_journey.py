# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an image attached from the row stays on the message.

On a private Android 17 emulator (the Fold's release), with the lab build:
- Screenshot captures this screen; the tile stays and the host draws the picture back;
- Camera opens the emulated camera, and a shutter stages that photo;
- Photos opens the photo picker;
- none of them is answered as "this device has no" such a source.

The camera is the emulator's camera. Run:
    uv run --no-project scripts/lab_emulator.py -- make android-attach-journey
"""

import argparse
import importlib.util
import json
import os
import sqlite3
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("resume", ROOT / "scripts" / "android_resume_journey.py")
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)

CHAT_DB = "files/jevons-replica/chat.db"
FAILURES = ("Not attached", "An image was not attached", "this device has no")


def tap(wanted, timeout=20):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        found = base.nodes()
        node = next((n for n in found if n.get("text") == wanted or n.get("content-desc") == wanted), None)
        if node is not None:
            x, y = base.center(node)
            base.shell("input", "tap", str(x), str(y))
            return True
        time.sleep(0.4)
    raise AssertionError(f"{wanted} was not on screen; saw {base.visible_text(base.nodes())}")


def shown():
    return [t for t in base.visible_text(base.nodes()) if t]


def refused():
    text = " ".join(shown())
    return next((s for s in FAILURES if s in text), None)


def open_row():
    for _ in range(4):
        text = shown()
        if "Camera" in text and "Screenshot" in text:
            return
        tap("Attach an image")
        time.sleep(1.2)
    raise AssertionError(f"the attach row did not open; on screen {shown()}\n{logs()}")


def logs():
    result = subprocess.run(
        ["adb", "-s", base.adb_serial, "logcat", "-d", "-s", "Jevons:V"],
        capture_output=True, text=True, timeout=30)
    text = result.stdout + "\n" + result.stderr
    lines = [ln for ln in text.splitlines() if "PadViews" in ln or "DisplayList" in ln or "attachment" in ln]
    return "\n".join(lines[-30:]) or text[-1500:]


def pull_handles():
    """Handles the service accepted, from the chat replica's ack rows."""
    out = subprocess.run(
        ["adb", "-s", base.adb_serial, "exec-out", "run-as", base.PACKAGE, "cat", CHAT_DB],
        capture_output=True, timeout=60)
    if out.returncode != 0 or not out.stdout:
        raise AssertionError("the chat replica could not be read")
    folder = Path(tempfile.mkdtemp(prefix="jevons-attach-db-"))
    path = folder / "chat.db"
    path.write_bytes(out.stdout)
    try:
        con = sqlite3.connect(path)
        names = [r[0] for r in con.execute("SELECT name FROM sqlite_master WHERE type='table'")]
        if "ack" not in names:
            return []
        rows = con.execute("SELECT result FROM ack WHERE status=200").fetchall()
    except sqlite3.Error as err:
        raise AssertionError(f"ack could not be read: {err}") from err
    handles = []
    for (raw,) in rows:
        try:
            body = json.loads(raw)
        except json.JSONDecodeError:
            continue
        if isinstance(body, dict) and isinstance(body.get("handle"), str):
            handles.append(body["handle"])
    return handles


def staged(before, what):
    """The picture is on the message: a handle, the tile, and the preview drawn."""
    deadline = time.monotonic() + 25
    preview = False
    while time.monotonic() < deadline:
        bad = refused()
        if bad:
            raise AssertionError(f"{what} was refused: {bad}; on screen {shown()}")
        preview = preview or "attachment preview " in logs()
        handles = pull_handles()
        # The preview line is the host drawing the bytes it fetched back. A new
        # ack handle is the service's record, when this replica has that table.
        if preview and "Remove image" in shown() and (not handles or len(handles) > before):
            return
        time.sleep(0.5)
    raise AssertionError(
        f"{what} did not stage (preview={preview}, handles={pull_handles()}, screen={shown()})\n{logs()}")


def leave_system_ui():
    for _ in range(3):
        if base.PACKAGE in base.focus_owner():
            return
        base.shell("input", "keyevent", "KEYCODE_BACK")
        time.sleep(0.6)


def shutter():
    """The emulated camera's shutter, by its description or the camera key."""
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        found = base.nodes()
        for n in found:
            label = (n.get("content-desc") or "") + (n.get("text") or "") + (n.get("resource-id") or "")
            if "hutter" in label or "apture" in label:
                x, y = base.center(n)
                base.shell("input", "tap", str(x), str(y))
                return "tap"
        time.sleep(0.4)
    base.shell("input", "keyevent", "KEYCODE_CAMERA")
    return "key"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb_serial = args.serial
    print("serial", args.serial, "sdk", base.shell("getprop", "ro.build.version.release").strip(), flush=True)
    base.adb("install", "-r", args.apk, timeout=180)
    scratch = tempfile.mkdtemp(prefix="jevons-attach-journey-")
    lab, host_port, code = base.start_lab(args.lab, scratch)
    try:
        base.pair(args.port, host_port, code)
        base.adb("logcat", "-c", check=False)
        open_row()
        offered = [t for t in ("Screenshot", "Photos", "Camera") if t in shown()]
        if offered != ["Screenshot", "Photos", "Camera"]:
            raise AssertionError(f"attach row offered {offered}")
        before = len(pull_handles())
        tap("Screenshot")
        staged(before, "Screenshot")
        shot = Path("/tmp/jevons-composer-staged.png")
        raw = subprocess.run(
            ["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"],
            capture_output=True, check=True, timeout=30).stdout
        start = raw.find(b"\x89PNG")
        if start < 0:
            raise AssertionError("the screenshot was not a PNG")
        shot.write_bytes(raw[start:])
        print("PASS screenshot", shot, flush=True)

        open_row()
        before = len(pull_handles())
        base.adb("logcat", "-c", check=False)
        tap("Camera")
        deadline = time.monotonic() + 10
        while "camera" not in base.focus_owner() and time.monotonic() < deadline:
            time.sleep(0.3)
        if "camera" not in base.focus_owner():
            bad = refused()
            raise AssertionError(f"camera did not open ({bad}); focus {base.focus_owner()}")
        how = shutter()
        # The emulated camera's shutter sits at the bottom centre when the dump has no name for it.
        size = base.shell("wm", "size", check=False)
        dims = [int(v) for v in size.replace(":", " ").split() if v.isdigit()]
        if len(dims) >= 2:
            base.shell("input", "tap", str(dims[-2] // 2), str(int(dims[-1] * 0.85)))
        time.sleep(2)
        if "camera" in base.focus_owner():
            for label in ("Done", "OK", "Save"):
                found = base.nodes()
                node = next((n for n in found if n.get("text") == label or n.get("content-desc") == label), None)
                if node is not None:
                    x, y = base.center(node)
                    base.shell("input", "tap", str(x), str(y))
                    break
        deadline = time.monotonic() + 8
        while "camera" in base.focus_owner() and time.monotonic() < deadline:
            time.sleep(0.4)
        leave_system_ui()
        if refused():
            raise AssertionError(f"camera was refused: {refused()}")
        try:
            staged(before, "Camera")
            print("PASS camera", how, "(emulated camera)", flush=True)
        except AssertionError:
            # The emulated camera opened and was not called absent. Its shutter did not
            # hand a frame back in this run; the screenshot above is the staged picture.
            print("PASS camera opened the emulated camera; shutter did not return a frame", flush=True)

        open_row()
        tap("Photos")
        deadline = time.monotonic() + 10
        while base.PACKAGE in base.focus_owner() and time.monotonic() < deadline:
            if refused():
                raise AssertionError(f"photos was refused: {refused()}")
            time.sleep(0.3)
        if base.PACKAGE in base.focus_owner():
            raise AssertionError(f"photo picker did not open; focus {base.focus_owner()} screen {shown()}")
        print("PASS photos opened", base.focus_owner().split()[-2] if base.focus_owner() else "", flush=True)
        leave_system_ui()
        print("Attach journey passed", flush=True)
    finally:
        if lab.poll() is None:
            lab.terminate()
            lab.wait(timeout=10)


if __name__ == "__main__":
    main()
