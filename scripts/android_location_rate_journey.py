# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a live share with the screen off keeps to the send rule (LocationRate).

Android's own location service delivers made-up fixes (a test provider under "fused"), so the
request, its interval, the wake lock and the sends are the shipped path. The phone rests for
over five minutes, drives off, and then the app is killed. An observer reads the share as
the recipient's page does.

The phone reaches the relay through a stand-in that behaves as the public host does at its
strictest: 70 seconds without a request from the phone and the share is gone. The observer goes
round it, so only the phone's own requests keep the share up.

It proves: rest sends about every five minutes and keeps the share up; driving off shows
within the limit; a working phone is never shown as late, and a killed one soon is.

Needs a reserved lab device or a private emulator (never the owner's), the lab APK and
bin/jevons. --pin sets a PIN first, for an emulator only. The screen is put off by its own
timeout, never by the power key (which locks a PIN phone on the spot), and the lock-after-screen-off
delay is stretched past the run and put back, so a phone that was unlocked is left unlocked. A phone
that is already locked is refused: nobody here can unlock it. Samsung takes a mock provider away
every so often; it is put straight back, and a real fix that gets in anyway fails the run (and its
position is blanked in the evidence). Deep sleep is forced where the phone allows it; the line printed
after the screen goes off says whether it did.
About 9 minutes, and it cannot be less: one real five-minute gap, a minute's drive, and the
two minutes in which a killed phone may still be thought well. LocationReplayTest holds
every other journey in a second. No sound is played.

    uv run --no-project scripts/android_location_rate_journey.py --serial <serial> \\
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17484
"""

import argparse
import http.client
import json
import math
import re
import secrets
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import android_live_location_journey as loc

base, ROOT, PACKAGE = loc.base, loc.ROOT, loc.PACKAGE
LAT, LON = -33.8568, 151.2153
RELAY_FORGETS_S = 70
DRIVE_MPS = 13.0
# (what, seconds, metres a second)
LEGS = (("rest", 335, 0.0), ("drive", 60, DRIVE_MPS))
LATE_LIMIT_S = 150
NOTICE_LIMIT_S = 45  # an emulator or a resting phone has no motion for the sensor to feel
REAL_FIX_M = 50000  # a fix this far from the made-up place is the phone's own
KEEP_UNLOCKED_MS = 30 * 60 * 1000  # lock-after-screen-off, stretched well past the ~10 minute run
SCREEN_TIMEOUT_MS = 15000
SETTLE_S = 60


class HostStandIn(BaseHTTPRequestHandler):
    """The relay as Cloudflare runs it at its strictest: quiet for 70 s, and it has forgotten."""

    relay_port = 0
    heard = None
    forgot = False
    calls = []

    def pass_on(self):
        now = time.time()
        if type(self).heard and now - type(self).heard > RELAY_FORGETS_S:
            type(self).forgot = True
        type(self).heard = now
        type(self).calls.append((now, self.command))
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        status, answer = 404, b"gone\n"
        if not type(self).forgot:
            relay = http.client.HTTPConnection("127.0.0.1", self.relay_port, timeout=10)
            relay.request(self.command, self.path, body, {k: v for k, v in self.headers.items() if k.lower() != "host"})
            got = relay.getresponse()
            status, answer = got.status, got.read()
        self.send_response(status)
        if status != 204:
            self.send_header("Content-Length", str(len(answer)))
        self.end_headers()
        if status != 204:
            self.wfile.write(answer)

    do_GET = do_PUT = do_POST = do_DELETE = pass_on

    def log_message(self, *_):
        pass


def location(*args):
    return base.shell("cmd", "location", "providers", *args)


def mock():
    # "already exists" is fine when the provider survived.
    base.shell("cmd", "location", "providers", "add-test-provider", "fused", check=False)
    location("set-test-provider-enabled", "fused", "true")


def locked():
    """Whether the phone is behind its lock screen now."""
    return "deviceLocked=1" in base.shell("dumpsys", "trust") or "isKeyguardShowing=true" in base.shell("dumpsys", "window")


def setting(namespace, key):
    return base.shell("settings", "get", namespace, key).strip()


class Phone(threading.Thread):
    """Moves the phone: one fix a second into Android's location service."""

    def __init__(self):
        super().__init__(daemon=True)
        self.speed = self.x = 0.0
        self.going = True
        self.retaken = 0  # times the system took the mock provider away and it was put back

    def place(self):
        return LAT + math.degrees(self.x / 6371000)

    def run(self):
        was, moving = time.monotonic(), 0.0
        while self.going:
            now = time.monotonic()
            moving += max(-2.5, min(1.5, self.speed - moving)) * min(1, now - was)
            self.x += moving * (now - was)
            was = now
            try:
                location("set-test-provider-location", "fused", "--location", f"{self.place():.6f},{LON}", "--accuracy", "8")
            except (SystemExit, subprocess.TimeoutExpired) as missed:
                # Samsung's system takes a mock provider away every so often, and while it is gone the
                # phone's own fix gets in. Put it back at once and deliver this second's fix again.
                self.retaken += 1
                try:
                    mock()
                    location("set-test-provider-location", "fused", "--location", f"{self.place():.6f},{LON}", "--accuracy", "8")
                except (SystemExit, subprocess.TimeoutExpired) as again:
                    print("a fix was not delivered:", again, flush=True)
            time.sleep(max(0, 1 - (time.monotonic() - now)))


def metres(fix):
    return math.radians(fix["lat"] - LAT) * 6371000


def real(fix):
    """A fix the phone made itself, not one of ours. Blanked records have no position left."""
    if "lat" not in fix:
        return True
    east = math.radians(fix["lon"] - LON) * 6371000 * math.cos(math.radians(LAT))
    return math.hypot(metres(fix), east) > REAL_FIX_M


def blank_real_positions(path):
    """Take any real position out of the evidence file; the timing stays."""
    rows = [json.loads(line) for line in path.read_text().splitlines()]
    n = 0
    for row in rows:
        fix = row.get("fix")
        if fix and "lat" in fix and real(fix):
            del fix["lat"], fix["lon"]
            fix["redacted"] = "real position removed"
            n += 1
    path.write_text("".join(json.dumps(row, separators=(",", ":")) + "\n" for row in rows))
    return n


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--pin", action="store_true", help="lock an emulator with a PIN set here")
    args = parser.parse_args()
    if args.serial in loc.OWNERS or args.pin and not args.serial.startswith("emulator-"):
        raise SystemExit("refusing to drive or lock that device")
    base.adb_serial = loc.sendj.base.adb_serial = args.serial
    key = secrets.token_hex(32)
    scratch = Path(tempfile.mkdtemp(prefix="location-rate-lab-"))
    print("evidence:", scratch, flush=True)
    relay = subprocess.Popen(["node", str(ROOT / "relay" / "serve.mjs"), "--port", "0"], stdin=subprocess.PIPE,
                             stdout=subprocess.PIPE, text=True, cwd=ROOT)
    relay.stdin.write(key + "\n")
    relay.stdin.close()
    origin = relay.stdout.readline().split()[1]
    HostStandIn.relay_port = int(origin.rsplit(":", 1)[1])
    host = ThreadingHTTPServer(("127.0.0.1", 0), HostStandIn)
    threading.Thread(target=host.serve_forever, daemon=True).start()
    lab = observer = None
    phone = Phone()
    problems = []
    put_back = {}  # settings to put back
    started_unlocked = False
    try:
        if locked():
            raise SystemExit("refusing to start: the phone is locked, and a lab run cannot unlock it")
        started_unlocked = True
        base.adb("install", "-r", "-t", args.apk)
        lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"),
                                              {"JEVONS_LAB_LOCATION_RELAY": origin, "JEVONS_LAB_LOCATION_KEY": key})
        base.pair(args.port, host_port, code)
        base.adb("reverse", f"tcp:{HostStandIn.relay_port}", f"tcp:{host.server_address[1]}")
        for name in ("ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION"):
            base.shell("pm", "grant", PACKAGE, "android.permission." + name)
        base.shell("appops", "set", "com.android.shell", "android:mock_location", "allow")
        mock()
        phone.start()
        sheet = loc.start_share_from_chat()
        links = [m.group(0) for n in sheet or [] for m in [re.search(r"http://127\.0\.0\.1:\d+/s#[\w-]{43}", n.get("text") or "")] if m]
        if not links:
            raise SystemExit("the share sheet did not show the lab link: " + str(base.visible_text(sheet or [])))
        (scratch / "link").write_text(links[0])
        seen = open(scratch / "seen.jsonl", "w+")
        observer = subprocess.Popen(["node", str(ROOT / "scripts" / "location_observer.mjs")], stdin=subprocess.PIPE,
                                    stdout=seen, text=True)
        observer.stdin.write(links[0])
        observer.stdin.close()

        if args.pin:
            base.shell("locksettings", "set-pin", "2468")
        # The screen goes off by its own timeout, and the lock waits far longer than the run does:
        # the power key would lock a PIN phone at once and leave it for someone with the PIN.
        for namespace, key, value in (("secure", "lock_screen_lock_after_timeout", KEEP_UNLOCKED_MS),
                                      ("system", "screen_off_timeout", SCREEN_TIMEOUT_MS)):
            put_back[(namespace, key)] = setting(namespace, key)
            base.shell("settings", "put", namespace, key, str(value))
        base.shell("dumpsys", "battery", "unplug")
        off = time.time()
        while time.time() < off + SCREEN_TIMEOUT_MS / 1000 + 30 and "mWakefulness=Awake" in base.shell("dumpsys", "power"):
            time.sleep(2)
        time.sleep(4)
        if locked():
            problems.append("the phone locked when the screen went off; it needs unlocking by hand")
        base.shell("dumpsys", "deviceidle", "force-idle")
        power = base.shell("dumpsys", "power")
        state = base.shell("dumpsys", "deviceidle", "get", "deep").strip()
        print("screen:", re.search(r"mWakefulness=\w+", power).group(0),
              "| locked:", "deviceLocked=1" in base.shell("dumpsys", "trust"),
              "| deep sleep:", state,
              "| wake lock:", "Jevons:live-location" in power, flush=True)
        if "mWakefulness=Awake" in power or "Jevons:live-location" not in power:
            problems.append("the screen was on or the share held no wake lock")

        began = {}
        for what, seconds, speed in LEGS:
            began[what] = (time.time(), phone.x)
            phone.speed = speed
            print(f"{what}: {seconds} s", flush=True)
            time.sleep(seconds)
        power = base.shell("dumpsys", "power")
        if "mWakefulness=Awake" in power:
            problems.append("the screen came on during the run")
        killed = time.time()
        base.shell("am", "force-stop", PACKAGE)
        print("app killed", flush=True)

        def read():
            return [json.loads(line) for line in (scratch / "seen.jsonl").read_text().splitlines()]

        while time.time() < killed + LATE_LIMIT_S and not any(l.get("late") and l["t"] / 1000 >= killed for l in read()):
            time.sleep(1)
        lines = read()
        fixes = [(l["t"] / 1000, l["fix"]) for l in lines if "fix" in l]
        at, x = began["drive"]
        shown = next((t - at for t, f in fixes if t > at and metres(f) > x + 40), None)
        print(f"setting off showed after {shown and round(shown)} s, and up to 5 s more for the page's poll", flush=True)
        if shown is None or shown > NOTICE_LIMIT_S:
            problems.append("setting off showed too late")
        for what, seconds, _ in LEGS:
            at, _ = began[what]
            sends = [round(t - at) for t, _ in fixes if at <= t < at + seconds]
            print(f"{what}: {len(sends)} sends at {sends}", flush=True)
        kept = [c for t, c in HostStandIn.calls if c == "GET"]
        times = [t for t, _ in HostStandIn.calls if t < killed]
        quiet = max(b - a for a, b in zip(times, times[1:]))
        print(f"keep-alives: {len(kept)}; longest quiet at the host: {quiet:.0f} s; forgotten: {HostStandIn.forgot}", flush=True)
        strays = sum(1 for _, f in fixes if real(f))
        print(f"mock provider taken away and put back: {phone.retaken} times; real fixes that got in: {strays}", flush=True)
        if strays:
            blanked = blank_real_positions(scratch / "seen.jsonl")
            problems.append(f"the phone's own location got in {strays} time(s) because the system removed the mock "
                            f"provider {phone.retaken} time(s) (their positions are blanked in the evidence); "
                            "the send counts above are not the rule's")
        gap = max(b[0] - a[0] for a, b in zip(fixes, fixes[1:]))
        print(f"longest gap between sends: {gap:.0f} s", flush=True)
        if gap < 240:
            problems.append("no long gap was exercised")
        late = [l["t"] / 1000 for l in lines if l.get("late")]
        early = [t for t in late if t < killed]
        after = next((round(t - killed) for t in late if t >= killed), None)
        print(f"shown as late while working: {len(early)}; after the kill, late in {after} s", flush=True)
        if early or after is None or quiet > RELAY_FORGETS_S or any(l.get("gone") for l in lines):
            problems.append("late or gone when it should not be, or not late when killed")
        if problems:
            raise SystemExit("FAIL: " + "; ".join(problems))
        print("PASS location rate on", args.serial, flush=True)
    finally:
        phone.going = False
        time.sleep(1.5)
        # Wake first: that cancels a pending lock, and only then are the settings put back.
        for undo in (("dumpsys", "deviceidle", "unforce"), ("dumpsys", "battery", "reset"),
                     ("cmd", "location", "providers", "remove-test-provider", "fused"),
                     ("appops", "set", "com.android.shell", "android:mock_location", "default"),
                     ("am", "force-stop", PACKAGE), ("input", "keyevent", "KEYCODE_WAKEUP")):
            base.shell(*undo, check=False)
        # Samsung locked a phone about 15 s after these were put back 2 s after the wake (seen once on the S24),
        # but not when they were put back minutes after it: let the phone settle awake first.
        time.sleep(SETTLE_S)
        for (namespace, key), value in put_back.items():
            if value in ("", "null"):
                base.shell("settings", "delete", namespace, key, check=False)
            else:
                base.shell("settings", "put", namespace, key, value, check=False)
        if args.pin:
            base.shell("locksettings", "clear", "--old", "2468", check=False)
        try:
            time.sleep(SETTLE_S / 2)
            if locked():
                print("LEFT LOCKED: the phone locked after the run and needs unlocking by hand", flush=True)
                problems.append("the phone was left locked")
                if started_unlocked:
                    raise SystemExit("FAIL: " + "; ".join(problems))
            else:
                print("left unlocked: True", flush=True)
        except subprocess.TimeoutExpired:
            print("could not read the lock state at the end", flush=True)
        for child in (observer, lab, relay):
            if child is not None and child.poll() is None:
                child.terminate()
                child.wait()
        host.shutdown()


if __name__ == "__main__":
    main()
