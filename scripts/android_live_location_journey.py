# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a live location share from a lab phone, with a fake fix.

The owner types "send Solomon my live location for an hour", confirms, and
the pad shows the card. The share sheet opens with the family wording; the
journey dismisses it and never sends the link to anyone. sqlpipe holds the
share fact and never the link. A 15-minute share can then be left running
to measure battery.

Needs a reserved lab device (never the owner's Fold), the lab APK, and
bin/jevons. No sound is played.

    uv run --no-project scripts/android_live_location_journey.py --serial <serial> \\
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17480
"""

import argparse
import importlib.util
import json
import os
import secrets
import sqlite3
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)

spec = importlib.util.spec_from_file_location("resume", ROOT / "scripts" / "android_resume_journey.py")
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)

send_spec = importlib.util.spec_from_file_location("send", ROOT / "scripts" / "android_send_journey.py")
sendj = importlib.util.module_from_spec(send_spec)
send_spec.loader.exec_module(sendj)

PACKAGE = base.PACKAGE
PHRASE = "send Solomon my live location for an hour"
DEVICE_DB = "no_backup/jevons-device.db"


def find_text(found, wanted):
    return next((n for n in found if wanted in (n.get("text") or "") or wanted in (n.get("content-desc") or "")), None)


def find_button(found, wanted):
    return next((n for n in found if n.get("class", "").endswith("Button") and (
        wanted in (n.get("text") or "") or wanted in (n.get("content-desc") or ""))), None)


def tap_text(wanted):
    def seen(found):
        button = find_button(found, wanted)
        return button if button is not None else find_text(found, wanted)

    node = base.wait_for(wanted, seen)
    sendj.tap(node)


def write_lab_fix(lat, lon):
    payload = json.dumps({"lat": lat, "lon": lon, "acc": 12}) + "\n"
    subprocess.run(
        ["adb", "-s", base.adb_serial, "shell", "run-as", PACKAGE, "tee", "files/lab-location.json"],
        input=payload.encode(), check=True, timeout=30, capture_output=True,
    )


def pull_device(into):
    into.mkdir(parents=True, exist_ok=True)
    for suffix in ("", "-wal"):
        out = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "run-as", PACKAGE, "cat", DEVICE_DB + suffix],
                             capture_output=True, timeout=60)
        target = into / (Path(DEVICE_DB).name + suffix)
        if out.returncode == 0 and out.stdout and not out.stdout.startswith(b"run-as:"):
            target.write_bytes(out.stdout)
        elif target.exists():
            target.unlink()
    return into / Path(DEVICE_DB).name


def query(db, sql):
    con = sqlite3.connect(db)
    try:
        return con.execute(sql).fetchall()
    except sqlite3.OperationalError:
        return []
    finally:
        con.close()


def relay_status(origin, share_id):
    try:
        with urllib.request.urlopen(origin.rstrip("/") + "/b/" + share_id, timeout=10) as response:
            return response.status
    except urllib.error.HTTPError as failed:
        return failed.code


def wait_relay(origin, share_id, wanted, timeout=30):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        last = relay_status(origin, share_id)
        if last == wanted:
            return last
        time.sleep(0.5)
    raise SystemExit(f"relay {share_id} stayed {last}, wanted {wanted}")


def start_share_from_chat():
    sendj.send(PHRASE)
    time.sleep(1)
    if sendj.in_composer(base.nodes(), PHRASE):
        button = base.wait_for("Send", lambda f: next((n for n in f if (n.get("text") == "Send" or n.get("content-desc") == "Send")), None))
        sendj.tap(button)
    deadline = time.monotonic() + 20
    while time.monotonic() < deadline:
        found = base.nodes()
        remember = base.with_description(found, "liveloc.remember")
        if remember is not None:
            sendj.tap(remember)
            break
        if find_text(found, "Share your location") is not None:
            break
        time.sleep(0.4)
    share = base.wait_for("Share", lambda f: next((n for n in (base.with_description(f, "liveloc.share"), find_button(f, "Share")) if n is not None), None))
    sendj.tap(share)
    # The sheet follows the mint, which a loaded emulator takes some seconds over.
    deadline = time.monotonic() + 20
    sheet = []
    while time.monotonic() < deadline and find_text(sheet, "My live location") is None:
        time.sleep(0.5)
        sheet = base.nodes()
    if find_text(sheet, "My live location") is not None:
        print("share sheet opened with the family wording", flush=True)
    base.shell("input", "keyevent", "KEYCODE_BACK")
    base.wait_for("the sharing topic", lambda f: find_text(f, "Live location,"), timeout=30)
    return sheet


def battery():
    dump = base.shell("dumpsys", "battery")
    level, status = None, None
    for line in dump.splitlines():
        line = line.strip()
        if line.startswith("level:"):
            level = int(line.split(":", 1)[1])
        if line.startswith("status:"):
            status = int(line.split(":", 1)[1])
    return {"level": level, "status": status, "raw": dump}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--battery-minutes", type=float, default=0)
    args = parser.parse_args()
    if args.serial in OWNERS:
        raise SystemExit("refusing to drive the owner's device")
    base.adb_serial = args.serial
    sendj.base.adb_serial = args.serial

    key = secrets.token_hex(32)
    scratch = Path(tempfile.mkdtemp(prefix="live-location-lab-"))
    relay_port_file = scratch / "relay.port"
    relay = subprocess.Popen(
        ["node", str(ROOT / "relay" / "serve.mjs"), "--port", "0"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        cwd=str(ROOT),
    )
    relay.stdin.write(key + "\n")
    relay.stdin.close()
    line = relay.stdout.readline()
    if not line.startswith("listening "):
        relay.kill()
        raise SystemExit("relay did not start: " + line + relay.stderr.read())
    relay_origin = line.split()[1].strip()
    relay_port = int(relay_origin.rsplit(":", 1)[1])

    env = {
        "JEVONS_LAB_LOCATION_RELAY": relay_origin,
        "JEVONS_LAB_LOCATION_KEY": key,
    }
    lab = None
    try:
        base.adb("install", "-r", "-t", args.apk)
        lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"), env)
        paired = False
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            try:
                base.pair(args.port, host_port, code)
                paired = True
                break
            except Exception as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"), env)
        if not paired:
            raise SystemExit("Could not pair the lab build")
        base.adb("reverse", f"tcp:{relay_port}", f"tcp:{relay_port}")
        for perm in (
            "android.permission.ACCESS_FINE_LOCATION",
            "android.permission.ACCESS_COARSE_LOCATION",
            "android.permission.POST_NOTIFICATIONS",
        ):
            base.shell("pm", "grant", PACKAGE, perm, check=False)
        write_lab_fix(-33.8568, 151.2153)
        found = base.nodes()
        closer = next((n for n in found if (n.get("content-desc") or "") in ("Close", "Dismiss") or (n.get("text") or "") == "×"), None)
        if closer:
            sendj.tap(closer)
            time.sleep(0.5)

        start_share_from_chat()

        db = pull_device(scratch / "device")
        rows = query(db, "SELECT share_id, recipient, until, link FROM location_share")
        print("location_share:", rows, flush=True)
        if not rows:
            raise SystemExit("the share fact was not written")
        if any(row[3] for row in rows):
            raise SystemExit("the link secret was written to sqlpipe")
        share_id = rows[-1][0]
        live = relay_status(relay_origin, share_id)
        print("relay before kill:", live, flush=True)
        if live != 200:
            raise SystemExit("the relay did not hold the share")
        logs = base.adb("logcat", "-d", "-t", "300", check=False)
        if "#/" in logs or "My live location: http" in logs:
            # The share sheet may appear in dumpsys; logcat of the app must not hold the fragment.
            app_logs = "\n".join(l for l in logs.splitlines() if "canticode.jevons" in l or "LiveLocation" in l)
            if "My live location:" in app_logs:
                raise SystemExit("the link appeared in the app log")

        start = battery()
        print("battery at share start:", start["level"], "status", start["status"], flush=True)
        if args.battery_minutes > 0:
            # A moving fake fix: walk a few metres every interval.
            end = time.monotonic() + args.battery_minutes * 60
            step = 0
            while time.monotonic() < end:
                write_lab_fix(-33.8568 + step * 0.0002, 151.2153)
                step += 1
                time.sleep(15)
            stop = battery()
            print("battery at share end:", stop["level"], "status", stop["status"], flush=True)
            print(json.dumps({"start": start["level"], "end": stop["level"],
                              "minutes": args.battery_minutes, "status_start": start["status"],
                              "status_end": stop["status"]}), flush=True)
            tap_text("Live location,")
            tap_text("Stop sharing")
            time.sleep(1)
            print("PASS live location share on", args.serial, flush=True)
            return

        # Process death: the host is gone, the relay still holds the last point
        # until Luau starts again and writes location_stop.
        base.shell("am", "force-stop", PACKAGE)
        time.sleep(1)
        after_kill = relay_status(relay_origin, share_id)
        print("relay after force-stop, before relaunch:", after_kill, flush=True)
        if after_kill != 200:
            raise SystemExit("force-stop already removed the relay share; the recovery path was not exercised")
        write_lab_fix(-33.8568, 151.2153)
        base.adb("reverse", f"tcp:{relay_port}", f"tcp:{relay_port}")
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.wait_for("chat after relaunch", lambda f: any((n.get("content-desc") or "") in base.CHAT_MARKERS or (n.get("text") or "") in base.CHAT_MARKERS for n in f) or None, timeout=45)
        wait_relay(relay_origin, share_id, 404, timeout=45)
        print("relay after relaunch:", relay_status(relay_origin, share_id), flush=True)
        time.sleep(1)
        visible = base.visible_text(base.nodes())
        print("after relaunch:", visible, flush=True)
        if any(text and "Live location," in text and "Share ended" not in text for text in visible):
            raise SystemExit("the card still said Sharing after process death")
        db = pull_device(scratch / "device-after-kill")
        stops = query(db, "SELECT share_id FROM location_stop")
        print("location_stop after relaunch:", stops, flush=True)
        if not any(row[0] == share_id for row in stops):
            raise SystemExit("Luau start did not write location_stop")

        start_share_from_chat()
        db = pull_device(scratch / "device-close")
        rows = query(db, "SELECT share_id, recipient, until, link FROM location_share ORDER BY started_at DESC")
        close_id = rows[0][0]
        print("relay before close:", relay_status(relay_origin, close_id), flush=True)
        if relay_status(relay_origin, close_id) != 200:
            raise SystemExit("the second share was not on the relay")
        # Home and Back leave the share running on purpose (the foreground
        # service). Close means the owner swipes the task away from recents.
        base.shell("input", "keyevent", "KEYCODE_APP_SWITCH")
        time.sleep(1.5)
        card = base.wait_for("Jevons in recents", lambda f: next((n for n in f if (n.get("content-desc") or "") == "Jevons"), None))
        left, top, right, bottom = [int(v) for v in card.get("bounds").replace("][", ",").strip("[]").split(",")]
        cx, cy = (left + right) // 2, (top + bottom) // 2
        base.shell("input", "swipe", str(cx), str(cy), str(cx), "200", "300")
        time.sleep(2)
        wait_relay(relay_origin, close_id, 404, timeout=20)
        print("relay after close:", relay_status(relay_origin, close_id), flush=True)
        services = base.shell("dumpsys", "activity", "services", PACKAGE, check=False)
        if "LocationService" in services:
            raise SystemExit("LocationService was still running after close")
        print("PASS live location share on", args.serial, flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        if relay.poll() is None:
            relay.terminate()
            relay.wait()


if __name__ == "__main__":
    main()
