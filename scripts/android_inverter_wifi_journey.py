# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: one tap puts an inverter's Wi-Fi module on the home network, and says so.

On a private emulator, with a lab build, the lab backend and a stand-in module
(scripts/fake_wifi_module.py) on the Mac's loopback:
- Settings offers the inverter screen, which names the home network the Mac gave;
- one tap carries the search, the commands and the restart to the module through the Android
  host's own sockets, and the screen ends on the inverter seen on the home network;
- the module holds the home network's name and passphrase exactly; the device's database, its
  screen and its log never hold the passphrase;
- the rows say which inverter, which step and how it ended;
- a module that answers the search but takes no commands is left untouched, and the screen says
  why and how to go on.

An emulator has no second Wi-Fi to join, so the lab build sends every datagram to the address in
files/lab-local-wifi instead of asking the system for a network (LocalWifi.java). What this does
not show: the system's sheet for joining "Solar-WiFi", and a real module. Run:
    make android-inverter-wifi-lab

On a lab device held with spyder instead (never an owner's device), where the stand-in module is
reached at this Mac's address on the Wi-Fi they share:
    spyder reserve ASUS --as inverter-wifi --ttl 1800 --note "inverter Wi-Fi journey"
    uv run --no-project python -B scripts/android_inverter_wifi_journey.py --device ASUS \
        --as inverter-wifi --module-host 192.168.1.20 --apk <lab apk> --port <its port>
"""

import argparse
import importlib.util
import json
import shutil
import subprocess
import sys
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

# The lab backend's made-up home network (internal/service/wifi.go).
HOME_SSID, HOME_KEY = "Lab Home", "lab-passphrase-0001"
MAC, NAME = "AABBCCDDEEFF", "Solar-WiFi9KEH1234"
LAB_FILE = "files/lab-local-wifi"
OPEN = "Put the inverters back on Wi-Fi…"
# The emulator's name for the Mac's loopback.
MAC_LOOPBACK = "10.0.2.2"
# Where the device reaches the stand-in module, and where the module listens.
module_host, module_bind = MAC_LOOPBACK, "127.0.0.1"
STEP_WAIT = 45.0


def start_module(scratch, name, *flags):
    state = scratch / f"{name}.json"
    # Off loopback, the system's own Python: the Mac's firewall already lets it hear the network,
    # and an interpreter it has not met would put a prompt on the owner's screen.
    python = sys.executable if module_bind == "127.0.0.1" else "/usr/bin/python3"
    module = subprocess.Popen([python, str(ROOT / "scripts" / "fake_wifi_module.py"), "--port", "0", "--bind", module_bind,
                               "--mac", MAC, "--name", NAME, "--expect-ssid", HOME_SSID, "--expect-key", HOME_KEY,
                               "--state", str(state), *flags], stdout=subprocess.PIPE, text=True)
    ready = module.stdout.readline()
    if not ready.startswith("READY"):
        module.kill()
        raise SystemExit("the stand-in module did not start: " + ready)
    port = int(ready.split()[1])
    base.shell("run-as", base.PACKAGE, "sh", "-c", f"'mkdir -p files && echo {module_host}:{port} > {LAB_FILE}'")
    return module, state


def module_state(state):
    return json.loads(state.read_text()) if state.exists() else {"heard": [], "writes": 0}


def tap_text(words, then, timeout=base.UI_TIMEOUT):
    """Taps the control with these words until `then` shows: a sheet still sliding in takes a
    tap where its button is about to be, and does nothing with it."""
    deadline = time.monotonic() + timeout
    while True:
        sending.tap(base.wait_for(f"“{words}”", lambda f: sending.find_text(f, words), timeout=timeout))
        try:
            return base.wait_for(f"“{then}” after tapping “{words}”", lambda f: sending.find_text(f, then), timeout=6)
        except AssertionError:
            if time.monotonic() > deadline:
                raise


def device_rows(scratch, name):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / name)
    modules = sending.query(db, "SELECT mac, name, home_ssid, sent_at, seen_at, address FROM inverter_module")
    setups = sending.query(db, "SELECT mac, step, outcome, reason FROM inverter_setup")
    held = b"".join(p.read_bytes() for p in (scratch / name).iterdir())
    return modules, setups, held


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", help="an emulator, never the owner's device")
    parser.add_argument("--device", help="instead of --serial: a lab device's spyder alias, reserved with --as")
    parser.add_argument("--as", dest="owner", help="the name the lab device is reserved under")
    parser.add_argument("--module-host", help="with --device: this Mac's address on the Wi-Fi the device is on")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    global module_host, module_bind
    if args.device:
        held = json.loads(subprocess.check_output(["spyder", "reservations", "--json"], text=True) or "[]")
        if not args.owner or not any(r.get("device") == args.device and r.get("owner") == args.owner for r in held):
            raise SystemExit(f"{args.device} is not reserved as {args.owner}: reserve it with spyder first")
        if not args.module_host:
            raise SystemExit("--device needs --module-host, this Mac's address on the device's Wi-Fi")
        args.serial = json.loads(subprocess.check_output(["spyder", "resolve", args.device], text=True))["android_serial"]
        module_host, module_bind = args.module_host, "0.0.0.0"
    elif not args.serial or not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is neither an emulator nor a reserved lab device")
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    scratch = Path(tempfile.mkdtemp(prefix="jevons-inverter-wifi-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = module = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        base.adb("logcat", "-c", check=False)

        # 1. The whole way.
        module, state = start_module(scratch, "module")
        started = time.monotonic()
        # The lab's topic card opens by itself over the chat, and what it covers takes no taps.
        time.sleep(3)
        card = base.with_description(base.nodes(), "Dismiss topic")
        if card is not None:
            sending.tap(card)
            time.sleep(1)
        sending.tap(base.wait_for("the Settings button", lambda f: base.with_description(f, "Settings")))
        tap_text("Connections", OPEN)
        tap_text(OPEN, "Inverter Wi-Fi")
        base.wait_for("the home network the Mac gave", lambda f: sending.find_text(f, f"“{HOME_SSID}”"))
        print("PASS the screen names the home network", flush=True)
        sending.tap(base.wait_for("the button that starts", lambda f: sending.find_text(f, "Set up the first inverter")))
        seen = base.wait_for("the inverter seen on the home network",
                             lambda f: sending.find_text(f, "is on “" + HOME_SSID + "” at"), timeout=STEP_WAIT)
        took = time.monotonic() - started
        words = seen.get("text") or seen.get("content-desc")
        assert "…9KEH1234" in words and "192.168.1.77" in words, words
        print(f"PASS one tap to “{words}” in {took:.1f}s", flush=True)
        got = module_state(state)
        assert got["ssid"] == HOME_SSID and got["key"] == "WPA2PSK,AES," + HOME_KEY, {k: got[k] for k in ("ssid", "mode")}
        assert got["restarted"] and got["joined"], got["heard"][:3]
        first_write = next(i for i, t in enumerate(got["heard"]) if t.startswith("AT+") and "=" in t)
        assert got["heard"][:first_write] == ["WIFIKIT-214028-READ", "+ok", "AT+WSSSID\r"], got["heard"][:first_write]
        print("PASS the module holds the home network, asked before it was told", flush=True)
        modules, setups, held = device_rows(scratch, "after-done")
        assert [(m[0], m[1], m[2], m[5]) for m in modules] == [(MAC, NAME, HOME_SSID, "192.168.1.77")], modules
        assert modules[0][3] > 0 and modules[0][4] >= modules[0][3], modules
        assert [(s[0], s[1], s[2]) for s in setups] == [(MAC, "confirming", "done")], setups
        assert HOME_KEY.encode() not in held, "the device's database holds the passphrase"
        log = base.adb("logcat", "-d", "-t", "8000", check=False, timeout=120)
        assert HOME_KEY not in log, "the device's log holds the passphrase"
        assert not any(HOME_KEY in (t or "") for t in base.visible_text(base.nodes())), "the screen shows the passphrase"
        print("PASS the rows name the inverter and its outcome; no row, log or screen holds the passphrase", flush=True)
        module.kill()
        module.wait()

        # 2. A module that answers the search but takes no commands.
        module, state = start_module(scratch, "module-no-at", "--no-at")
        sending.tap(base.wait_for("the button for another", lambda f: sending.find_text(f, "Set up an inverter")))
        problem = base.wait_for("why it failed", lambda f: sending.find_text(f, "Nothing on the inverter was changed"),
                                timeout=STEP_WAIT)
        assert "10.10.100.253" in (problem.get("text") or problem.get("content-desc")), problem.attrib
        got = module_state(state)
        assert got["writes"] == 0 and not got["restarted"], got
        _, setups, _ = device_rows(scratch, "after-refused")
        assert [(s[1], s[2]) for s in setups] == [("sending", "failed")], setups
        base.wait_for("a way to try again", lambda f: sending.find_text(f, "Set up an inverter"))
        print("PASS a module that takes no commands is left untouched, and the screen says how to go on", flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            if module is not None:
                print("module heard:", [t for t in module_state(state)["heard"] if HOME_KEY not in t], flush=True)
            pid = base.shell("pidof", base.PACKAGE, check=False).strip()
            if pid:
                said = base.adb("logcat", "-d", "--pid", pid, check=False, timeout=120).replace(HOME_KEY, "<passphrase>")
                print("the app's log:", *[line[:400] for line in said.splitlines()[-60:]], sep="\n  ", flush=True)
        except Exception as why:  # the failure itself is what matters
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        for proc in (module, lab):
            if proc is not None and proc.poll() is None:
                proc.terminate()
                proc.wait()
        subprocess.run(["adb", "-s", args.serial, "shell", "run-as", base.PACKAGE, "rm", "-f", LAB_FILE],
                       capture_output=True, timeout=30)
        shutil.rmtree(scratch, ignore_errors=True)
    print("Inverter Wi-Fi journey passed")


if __name__ == "__main__":
    main()
