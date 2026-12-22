# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: platform facts and events reach Luau under the platform's own names (🎯T1483).

On a private emulator (never the owner's device), with a probe bundle published by the lab that
watches the broadcasts by name and logs what it hears through host.log:
- the facts at start: what the battery is plugged into, the keyguard, BLUETOOTH_CONNECT granted
  at install, the wake lock the probe asked for, and the Bluetooth facts read with a callback;
- unplug, a wireless charger, a cable, simulated with `dumpsys battery`: the power broadcasts by
  name, and app.on_power with `plugged` none, wireless and ac;
- the screen off and on, and the keyguard dismissed: SCREEN_OFF, SCREEN_ON, USER_PRESENT;
- the fold closed and opened, where the emulator can: a window event;
- a reload to a bundle that never asks for the wake lock: the host has let it go;
- reloads that fail after init: the failed bundle's wake lock goes with it, the survivor's
  is kept, and the survivor still hears the broadcasts it watches.

Bluetooth links (ACL_CONNECTED and the profile broadcasts) need a real peer; this journey proves
only that the facts are read and the watch is accepted. Run:
    make android-host-events-lab
"""

import argparse
import importlib.util
import json
import os
import re
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("resume", ROOT / "scripts" / "android_resume_journey.py")
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)
spec = importlib.util.spec_from_file_location("early_tap", ROOT / "scripts" / "android_early_tap.py")
tap = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tap)

PACKAGE = base.PACKAGE
PROBE = "hostbus"
LINE = re.compile(PROBE + r" (\w+) (\S+) (.*)$")
EVENT_WAIT = 20.0
# PadSession's line when a new bundle fails after init and the running one is kept.
ROLLED_BACK = "this bundle fails after init"
WAKE_LOCK_TAG = "Jevons:module"
ACTIONS = [
    "android.intent.action.ACTION_POWER_CONNECTED",
    "android.intent.action.ACTION_POWER_DISCONNECTED",
    "android.intent.action.SCREEN_ON",
    "android.intent.action.SCREEN_OFF",
    "android.intent.action.USER_PRESENT",
    "android.bluetooth.device.action.ACL_CONNECTED",
    "android.bluetooth.device.action.ACL_DISCONNECTED",
    "android.bluetooth.a2dp.profile.action.CONNECTION_STATE_CHANGED",
    "android.bluetooth.headset.profile.action.CONNECTION_STATE_CHANGED",
    "android.bluetooth.adapter.action.STATE_CHANGED",
]

# Appended to jevons.luau: the app as it is, with every event it hears logged first.
PROBE_LUAU = """
do
	local MARK, HOLD, FAIL = "%(mark)s", %(hold)s, %(fail)s
	local KEYS_AFTER = 0.5
	local ACTIONS = %(actions)s
	local init, on_system, on_power, on_key = app.init, app.on_system, app.on_power, app.on_hardware_key
	function app.init(env)
		init(env)
		for _, action in ACTIONS do
			host.watch("broadcast", action, true)
		end
		host.watch("window", true)
		local p = host.facts("power")
		local held = if HOLD then host.wake_lock(true) else host.facts("power").wake_lock
		local focus = nil
		if HOLD then
			-- Every hold a state can ask for, so each is seen to go with it or stay.
			host.media_session({ title = "%(probe)s " .. MARK, state = "playing", actions = { "play", "pause" } })
			focus = host.audio_session({ focus = "gain", usage = "media", content_type = "music" })
			-- The bundle's own talk key replaces the capture set as it restores; the probe asks
			-- again once that is done, adding its own key (a failing probe never gets there).
			local keys = { "volume_up", "volume_down" }
			host.capture_keys(keys)
			host.after(KEYS_AFTER, function()
				host.capture_keys(keys)
			end)
		end
		host.log("%(probe)s", "ready", MARK, {
			plugged = p.plugged, battery = p.battery, charging = p.charging, interactive = p.interactive,
			wake_lock = held, focus = focus, keyguard = host.facts("keyguard"),
			bluetooth_permission = host.facts("permissions")["android.permission.BLUETOOTH_CONNECT"],
			capabilities = { bluetooth = env.capabilities.bluetooth, wake_lock = env.capabilities.wake_lock,
				facts_callback = env.capabilities.facts_callback },
		})
		host.facts("bluetooth", function(f)
			host.log("%(probe)s", "bluetooth", MARK, f)
		end)
		if FAIL then
			-- Init has run and asked for what it wanted; the reload then fails and is rolled back.
			app.restore = function()
				error("%(probe)s: this bundle fails after init")
			end
		end
	end
	function app.on_system(ev)
		local data = ev.data
		if ev.source == "window" then
			data = { fold = type(data) == "table" and data.fold or "none" }
		end
		host.log("%(probe)s", "event", MARK, { source = ev.source, name = ev.name, data = data })
		return on_system(ev)
	end
	function app.on_hardware_key(ev)
		host.log("%(probe)s", "key", MARK, ev)
		return true
	end
	function app.on_power(state)
		host.log("%(probe)s", "power", MARK, state)
		return on_power(state)
	end
end
"""


def luau_list(items):
    return "{ " + ", ".join(json.dumps(i) for i in items) + " }"


def probe_bundle(mark, hold, fail=False):
    modules = {p.stem: p.read_text() for p in (ROOT / "internal/padmod/bundle").glob("*.luau")}
    source = modules["jevons"]
    at = source.rindex("return app")
    probe = PROBE_LUAU % {"mark": mark, "hold": "true" if hold else "false",
                          "fail": "true" if fail else "false",
                          "actions": luau_list(ACTIONS), "probe": PROBE}
    modules["jevons"] = source[:at] + probe + "\n" + source[at:]
    return modules


class Journey:
    def __init__(self, folder, log, lab):
        self.folder, self.log, self.lab = folder, log, lab
        self.since = 0

    def step(self):
        """Before an action: only what is heard after this counts as its effect."""
        self.since = len(self.lines())

    def lines(self, kind=None, mark=None, since=0):
        found = []
        for line in self.log.text([PROBE]).splitlines()[since:]:
            m = LINE.search(line)
            if not m or (kind and m.group(1) != kind) or (mark and m.group(2) != mark):
                continue
            try:
                found.append(json.loads(m.group(3)))
            except json.JSONDecodeError as bad:
                raise AssertionError(f"an unreadable probe line: {line[:300]}") from bad
        return found

    def wait(self, what, kind, mark, test, timeout=EVENT_WAIT):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            for item in self.lines(kind, mark, self.since):
                if test(item):
                    print(f"  heard {what}: {json.dumps(item)[:400]}", flush=True)
                    return item
            time.sleep(0.5)
        heard = [json.dumps(i)[:200] for i in self.lines(kind, mark, self.since)][-8:]
        raise AssertionError(f"did not hear {what} within {timeout:.0f}s; last {kind} lines: {heard}")

    def publish(self, mark, hold, fail=False):
        into = self.folder / f"bundle-{mark}.json"
        into.write_text(json.dumps(probe_bundle(mark, hold, fail)))
        into.chmod(0o600)
        rolled_back = len(self.log.text([ROLLED_BACK]).splitlines())
        self.step()
        self.lab.stdin.write(f"publish-file {into}\n")
        self.lab.stdin.flush()
        ready = self.wait(f"the probe {mark} running", "ready", mark, lambda r: True, timeout=90)
        if fail:
            deadline = time.monotonic() + EVENT_WAIT
            while len(self.log.text([ROLLED_BACK]).splitlines()) <= rolled_back:
                if time.monotonic() > deadline:
                    raise AssertionError(f"the probe {mark} was not rolled back")
                time.sleep(0.5)
            print(f"  the probe {mark} failed in view and was rolled back", flush=True)
        return ready


def broadcast(name):
    return lambda e: e.get("source") == "broadcast" and e.get("name") == name


def held_wake_locks(dump):
    """The lines of dumpsys power's held "Wake Locks:" list; the tag also appears in its history."""
    held, inside = [], False
    for line in dump.splitlines():
        if line.strip().startswith("Wake Locks: size="):
            inside = True
            continue
        if inside:
            if not line.strip():
                break
            held.append(line.strip())
    return held


def wake_lock_held():
    held = held_wake_locks(base.shell("dumpsys", "power", check=False))
    print(f"  held wake locks: {[h for h in held if WAKE_LOCK_TAG in h] or 'none of ours'}", flush=True)
    return any(WAKE_LOCK_TAG in h for h in held)


def media_sessions():
    """Our package's media sessions in dumpsys media_session: [(active, description)]."""
    found, ours = [], None
    dump = base.shell("dumpsys", "media_session", check=False)
    for line in dump.splitlines():
        text = line.strip()
        if text.startswith("package="):
            ours = {"active": False, "description": ""} if text == "package=" + PACKAGE else None
            if ours is not None:
                found.append(ours)
        elif ours is not None and text.startswith("active="):
            ours["active"] = text == "active=true"
        elif ours is not None and text.startswith("metadata:") and "description=" in text:
            ours["description"] = text.split("description=", 1)[1]
    print(f"  media sessions of ours: {found or 'none'}", flush=True)
    if not found:
        lines = dump.splitlines()
        near = [i for i, l in enumerate(lines) if "jevons" in l.lower()]
        for i in near[:3]:
            print("    | " + "\n    | ".join(lines[max(0, i - 3):i + 14]), flush=True)
    return [(s["active"], s["description"]) for s in found]


def media_session_of(mark):
    """Whether our one media session is up and is the probe `mark`'s."""
    ours = media_sessions()
    return len(ours) == 1 and ours[0][0] and ours[0][1].startswith(f"{PROBE} {mark},")


def audio_focus_held():
    """Whether our package is in dumpsys audio's focus stack."""
    held, inside = False, False
    for line in base.shell("dumpsys", "audio", check=False).splitlines():
        if "Audio Focus stack entries" in line:
            inside = True
            continue
        if inside:
            if not line.strip():
                break
            held = held or f"pack: {PACKAGE} " in line + " "
    print(f"  audio focus: {'ours' if held else 'not ours'}", flush=True)
    return held


faults = []


def check(ok, fault):
    """A reload check: every one runs, and each that fails is reported, not just the first."""
    if not ok:
        print(f"  FAULT {fault}", flush=True)
        faults.append(fault)


def heard(j, what, mark, kind="key", test=lambda e: True):
    try:
        j.wait(what, kind, mark, test)
        return True
    except AssertionError as missing:
        print(f"  {missing}", flush=True)
        return False


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    folder = Path(tempfile.mkdtemp(prefix="jevons-host-events-"))
    home = folder / "lab"
    base.adb("install", "-r", args.apk, timeout=180)
    base.shell("cmd", "bluetooth_manager", "enable", check=False)
    log = tap.AppLog(folder / "logcat.txt", base)
    lab = None
    passed = []
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(home))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                lab = None
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        # Grant Bluetooth access on the lab device without a prompt.
        # After pairing, because pairing here starts from cleared app data, which revokes it.
        base.shell("pm", "grant", PACKAGE, "android.permission.BLUETOOTH_CONNECT")
        j = Journey(folder, log, lab)

        ready = j.publish("one", hold=True)
        assert ready["capabilities"] == {"bluetooth": True, "wake_lock": True, "facts_callback": True}, ready
        assert ready["plugged"] in ("ac", "usb", "wireless", "dock", "none"), ready
        assert ready["bluetooth_permission"] == "granted", "BLUETOOTH_CONNECT was not granted at install"
        assert set(ready["keyguard"]) == {"locked", "device_locked", "secure", "device_secure"}, ready
        assert ready["wake_lock"] is True and wake_lock_held(), "the wake lock the probe asked for is not held"
        assert media_session_of("one"), "the probe's media session is not up"
        # Some emulator images refuse audio focus to every app; there the focus checks are
        # skipped and said so, never passed.
        focus = ready["focus"] == {"ok": True}
        if not focus:
            print(f"  SKIP audio focus: this emulator refused it ({ready['focus']}); its focus dump:", flush=True)
            dump = base.shell("dumpsys", "audio", check=False)
            at = dump.find("Audio Focus stack entries")
            print("   ", dump[max(0, at - 1500):at + 1500].replace("\n", "\n    "), flush=True)
        else:
            assert audio_focus_held(), "the probe's audio focus is not held"
        passed.append("facts at start: plugged, keyguard, BLUETOOTH_CONNECT granted, wake lock held")
        bt = j.wait("the Bluetooth facts", "bluetooth", "one", lambda f: "permission" in f)
        assert bt["permission"] == "granted", bt
        passed.append(f"Bluetooth facts by callback: present={bt.get('present')} state={bt.get('state')} "
                      f"bonded={len(bt.get('bonded', []))} connected={sorted(bt.get('connected', {}))}")

        j.step()
        base.shell("dumpsys", "battery", "unplug")
        j.wait("the cable taken away", "event", "one", broadcast("android.intent.action.ACTION_POWER_DISCONNECTED"))
        j.wait("on_power plugged none", "power", "one", lambda p: p.get("plugged") == "none")
        j.step()
        base.shell("dumpsys", "battery", "set", "wireless", "1")
        j.wait("a wireless charger", "event", "one", broadcast("android.intent.action.ACTION_POWER_CONNECTED"))
        j.wait("on_power plugged wireless", "power", "one", lambda p: p.get("plugged") == "wireless")
        j.step()
        base.shell("dumpsys", "battery", "set", "level", "37")
        j.wait("on_power battery 0.37", "power", "one",
               lambda p: p.get("plugged") == "wireless" and abs(p.get("battery", 0) - 0.37) < 0.001)
        j.step()
        base.shell("dumpsys", "battery", "set", "wireless", "0")
        j.wait("the wireless charger taken away", "power", "one", lambda p: p.get("plugged") == "none")
        j.step()
        base.shell("dumpsys", "battery", "set", "ac", "1")
        j.wait("on_power plugged ac", "power", "one", lambda p: p.get("plugged") == "ac")
        passed.append("charging: POWER_CONNECTED/DISCONNECTED by name; plugged none, wireless, ac; level")

        j.step()
        base.shell("input", "keyevent", "KEYCODE_SLEEP")
        j.wait("the screen off", "event", "one", broadcast("android.intent.action.SCREEN_OFF"))
        j.step()
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        j.wait("the screen on", "event", "one", broadcast("android.intent.action.SCREEN_ON"))
        # With no keyguard USER_PRESENT comes with the wake itself; with one, on its dismissal.
        base.shell("wm", "dismiss-keyguard")
        j.wait("the owner present", "event", "one", broadcast("android.intent.action.USER_PRESENT"))
        passed.append("screen: SCREEN_OFF, SCREEN_ON, USER_PRESENT by name")

        j.step()
        folded = subprocess.run(["adb", "-s", args.serial, "emu", "fold"], capture_output=True, text=True)
        if folded.returncode == 0 and "KO" not in folded.stdout:
            # Shut, the app is on the outer screen, which has no FoldingFeature.
            j.wait("the fold closed", "event", "one",
                   lambda e: e.get("source") == "window" and e["data"].get("fold") == "none")
            j.step()
            subprocess.run(["adb", "-s", args.serial, "emu", "unfold"], capture_output=True, text=True)
            j.wait("the fold opened", "event", "one",
                   lambda e: e.get("source") == "window" and isinstance(e["data"].get("fold"), dict))
            passed.append("fold: a window event with no FoldingFeature when shut, and with it when open")
        else:
            print("  the emulator would not fold:", folded.stdout.strip(), folded.stderr.strip(), flush=True)


        j.publish("two", hold=False)
        deadline = time.monotonic() + 10
        while wake_lock_held() and time.monotonic() < deadline:
            time.sleep(0.5)
        check(not wake_lock_held(), "a reloaded bundle that never asked still holds the wake lock")
        check(not media_sessions(), "a reloaded bundle that never asked has the last one's media session")
        check(not focus or not audio_focus_held(), "a reloaded bundle that never asked holds the last one's audio focus")
        j.step()
        base.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
        time.sleep(2)
        check(not j.lines("key", since=j.since), "a reloaded bundle that never asked captures the last one's keys")
        passed.append("reload: the host let the wake lock, media session, keys" + (", audio focus" if focus else "")
                      + " go unasked")

        # A reload that fails after init is rolled back, and what the failed bundle asked for goes
        # with it: the survivor ("two") never asked for the wake lock, and still hears its watches.
        j.publish("three", hold=True, fail=True)
        time.sleep(2)
        check(not wake_lock_held(), "a failed reload left the wake lock its init took")
        check(not media_sessions(), "a failed reload left the media session its init began")
        check(not focus or not audio_focus_held(), "a failed reload left the audio focus its init took")
        j.step()
        base.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
        time.sleep(2)
        check(not j.lines("key", since=j.since), "a failed reload left its key capture")
        j.step()
        base.shell("dumpsys", "battery", "unplug")
        check(heard(j, "the survivor still hearing its broadcasts", "two", "event",
                    broadcast("android.intent.action.ACTION_POWER_DISCONNECTED")),
              "a failed reload lost the survivor's broadcasts")
        base.shell("dumpsys", "battery", "set", "ac", "1")
        passed.append("failed reload: its wake lock, media session, keys" + (", audio focus" if focus else "")
                      + " let go; the survivor's broadcasts still heard")
        # The other way: the survivor ("four") holds everything, and the failed bundle asks for nothing.
        j.publish("four", hold=True)
        check(wake_lock_held(), "the committed bundle's wake lock is not held")
        time.sleep(1)  # the probe's key capture, after the bundle's own (KEYS_AFTER)
        j.step()
        base.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
        check(heard(j, "the committed bundle's captured key", "four"), "the committed bundle's key capture is not live")
        check(media_session_of("four"), "the committed bundle's media session")
        check(not focus or audio_focus_held(), "the committed bundle's audio focus is not held")
        j.publish("five", hold=False, fail=True)
        time.sleep(2)
        check(wake_lock_held(), "a failed reload lost the wake lock the surviving bundle holds")
        check(media_session_of("four"), "a failed reload lost the surviving bundle's media session")
        check(not focus or audio_focus_held(), "a failed reload lost the audio focus the surviving bundle holds")
        j.step()
        base.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
        check(heard(j, "the survivor's captured key", "four"), "a failed reload lost the surviving bundle's key capture")
        passed.append("failed reload: the surviving bundle's wake lock, media session, keys"
                      + (", audio focus" if focus else "") + " kept")
        if not focus:
            passed.append("SKIPPED audio focus: the emulator refused it")

        if faults:
            raise AssertionError("holds not owned by their state:\n  " + "\n  ".join(faults))
        for line in passed:
            print("PASS", line, flush=True)
        print("evidence", folder, flush=True)
    finally:
        base.shell("dumpsys", "battery", "reset", check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        log.close()


if __name__ == "__main__":
    main()
