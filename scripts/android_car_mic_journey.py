# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: hands-free opens a car's mic in voice-recognition mode, and falls back to a call by itself.

With one of the owner's cars connected, or car mode on, hands-free asks the host to open the car's
microphone in Bluetooth voice-recognition mode (voice.luau car_mic, CarMic.java), so the car shows
no call. When the car refuses, or opens no audio in time, the host routes as a call instead, as
before, and the pad logs which route it used and why ("car mic: voice-recognition" or "car mic:
call fallback"), which the service log carries.

No car or Bluetooth hands-free device can be connected to a lab phone, so a lab file
(files/lab-car-mic) stands a car in for the phone's own route and forces each way it can go:

- refuse: the phone refuses voice recognition at once;
- silent: it is asked, but no audio opens within the timeout;
- real: the real Bluetooth stack is asked (its headset service on this Android), and finds no
  hands-free connection;
- none: no lab file: no car route, and nothing changes from before.

Each case: hands-free on (the mic held), then car mode by hand, which turns the request on
mid-session. It checks the pad's line, that hands-free stays live in the notification, and that
the communication device is still set (the call route: here the phone's speaker).

On a lab device held with spyder (never the owner's Fold), with the lab build. The device is muted
first and its volumes are put back after; nothing here is heard.

    spyder reserve S24 --as jevons-carmic --ttl 3600 --note "Car mic journey"
    make -C android lab LAB_ORIGIN=http://127.0.0.1:17491 && make build
    uv run --no-project python -B scripts/android_car_mic_journey.py --device S24 --as jevons-carmic \\
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17491
"""

import argparse
import importlib.util
import json
import os
import shlex
import re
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
memory = load("android_voice_memory_journey")

# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
STREAMS = (0, 1, 2, 3, 4, 5, 10)
MIC = "Talk; hold for hands-free"
LAB_FILE = "files/lab-car-mic"
# CarMic.OPEN_MS, and margin for the pad's line to reach its database.
OPEN_S = 4
WAIT = 25.0
CASES = {
    "refuse": "the lab refused voice recognition",
    "silent": f"the car opened no audio within {OPEN_S} s",
    "real": "no hands-free connection matches the route",
    "none": None,
}


def until(why, check, timeout=WAIT):
    end = time.monotonic() + timeout
    while True:
        value = check()
        if value:
            return value
        if time.monotonic() >= end:
            raise AssertionError(why)
        time.sleep(0.5)


def pad_lines(scratch):
    """The pad's car-mic lines, oldest first, as (summary, detail)."""
    device = sending.pull_bytes(sending.DEVICE_DB, scratch / "device")
    out = []
    for (line,) in sending.query(device, "SELECT line FROM pad_log ORDER BY pk"):
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        summary = str(entry.get("summary") or "")
        if entry.get("kind") == "client.voice" and summary.startswith("car mic"):
            out.append((summary, entry.get("detail") or {}))
    return out


def title():
    out = base.shell("dumpsys", "notification", "--noredact", check=False)
    found = re.findall(r"android\.title=String \((Jevons hands-free is \w+)\)", out)
    return found[-1] if found else ""


def communication_device():
    audio = base.shell("dumpsys", "audio", check=False)
    return next((line.strip() for line in audio.splitlines() if "Active communication device:" in line), "")


def requested_route():
    """The device this app asks communication audio to go to, as AudioService keeps its route client
    ("spe" the speaker, "bt" a Bluetooth headset...), whether or not it is applied right now: Android
    applies it only while the app's voice stream is active, and the earpiece otherwise."""
    audio = base.shell("dumpsys", "audio", check=False)
    found = re.findall(r"\d+\(lab\)\|([a-z_]+)\|", audio)
    return found[-1] if found else ""


def service():
    out = base.shell("dumpsys", "activity", "services", base.PACKAGE, check=False)
    return next((row for row in out.split("* ServiceRecord{") if "ConversationService" in row.partition("\n")[0]), "")


def car_mode(on):
    """Car mode by hand, on or off, from wherever the screen is."""
    want, other = ("Leave car mode", "Car mode") if on else ("Car mode", "Leave car mode")
    for _ in range(4):
        nodes = base.nodes()
        if memory.find_text(nodes, want) is not None and (on or memory.find_text(nodes, MIC) is not None):
            return
        # (An Element with no children is falsy: compare with None.)
        node = base.with_description(nodes, other)
        if node is None:
            node = base.with_text(nodes, other)
        if node is not None:
            base.shell("input", "tap", *map(str, base.center(node)))
        time.sleep(2)
    base.wait_for("car mode " + ("on" if on else "off"), lambda ns: memory.find_text(ns, want))


def run_case(case, scratch):
    print(f"--- case {case}", flush=True)
    base.shell("am", "force-stop", base.PACKAGE)
    if case == "none":
        memory.run_as("rm", "-f", LAB_FILE, check=False)
    else:
        inner = f"echo {case} > {LAB_FILE}"
        base.shell(f"run-as {base.PACKAGE} sh -c {shlex.quote(inner)}")
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    base.shell("am", "start", "-n", base.ACTIVITY)
    base.expect_chat("for case " + case)
    car_mode(False)
    before = len(pad_lines(scratch))
    # A relaunch can take hands-free up again by itself (the owner had it on): then it is not asked.
    def resumed_or_mic():
        if "isForeground=true" in service():
            return "resumed"
        node = base.with_description(base.nodes(), MIC)
        return ("mic", node) if node is not None else None  # (a childless Element is falsy)
    found = until("neither hands-free nor the mic", resumed_or_mic)
    if found != "resumed":
        memory.long_press(found[1])
    until("hands-free did not start (no foreground service)", lambda: "isForeground=true" in service())
    until("hands-free is not live", lambda: title() == "Jevons hands-free is live")
    print("hands-free on:", title(), "|", communication_device(), flush=True)
    car_mode(True)
    expected = CASES[case]
    if expected is None:
        time.sleep(OPEN_S + 2)
        lines = pad_lines(scratch)[before:]
        assert not lines, f"no car route, yet a car-mic line: {lines}"
    else:
        lines = until(f"no car-mic line for {case}", lambda: pad_lines(scratch)[before:], OPEN_S + WAIT)
        print("pad:", lines, flush=True)
        summary, detail = lines[-1]
        assert summary == "car mic: call fallback", lines
        assert detail.get("reason") == expected, (detail, expected)
    # Hands-free goes on, on the call route: the communication device is still set.
    time.sleep(1)
    assert "isForeground=true" in service(), "hands-free ended"
    assert title() == "Jevons hands-free is live", title()
    requested = requested_route()
    print("after car mode:", title(), "| requested route:", requested, "|", communication_device(), flush=True)
    assert requested.startswith("spe"), requested
    car_mode(False)
    lines = pad_lines(scratch)[before:]
    return lines


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--device", required=True)
    parser.add_argument("--as", dest="owner", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--cases", default=",".join(CASES))
    args = parser.parse_args()
    serial = json.loads(subprocess.check_output(["spyder", "resolve", args.device]))["android_serial"]
    if serial in OWNERS:
        raise SystemExit("Refusing the owner's device")
    leases = json.loads(subprocess.check_output(["spyder", "reservations"]))
    if not any(l["owner"] == args.owner and l["device"] == args.device for l in leases):
        raise SystemExit(f"{args.device} must be reserved as {args.owner}")
    base.adb_serial = serial
    sending.base.adb_serial = serial
    memory.base.adb_serial = serial
    badging = subprocess.check_output(["aapt", "dump", "badging", args.apk], text=True)
    if "package: name='" + base.PACKAGE + "'" not in badging:
        raise SystemExit("requires a lab APK")
    scratch = Path(tempfile.mkdtemp(prefix="jevons-car-mic-"))
    volumes = {}
    for stream in STREAMS:
        got = base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--get", check=False)
        m = re.search(r"volume is (\d+)", got)
        if m:
            volumes[stream] = m.group(1)
        # The voice-call stream's least is 1 on some devices (S24: 1..15): it goes as low as it goes.
        least = re.search(r"in range \[(\d+)\.\.", got)
        base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set",
                   least.group(1) if least else "0", check=False)
    for stream in (0, 3):
        got = base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--get", check=False)
        print(f"stream {stream}:", got.strip().splitlines()[-1] if got.strip() else got, flush=True)
    lab = None
    results = {}
    try:
        base.adb("install", "-r", "-t", args.apk, timeout=180)
        lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
        base.pair(args.port, host_port, code)
        base.shell("pm", "grant", base.PACKAGE, "android.permission.BLUETOOTH_CONNECT", check=False)
        for case in args.cases.split(","):
            results[case] = run_case(case, scratch)
        for case, lines in results.items():
            print("PASS", case, lines, flush=True)
        print("Car mic journey passed", flush=True)
    finally:
        try:
            base.shell("am", "force-stop", base.PACKAGE, check=False)
            memory.run_as("rm", "-f", LAB_FILE, check=False)
        finally:
            if lab is not None and lab.poll() is None:
                lab.terminate()
                lab.wait()
            for stream, level in volumes.items():
                base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set", level, check=False)


if __name__ == "__main__":
    main()
