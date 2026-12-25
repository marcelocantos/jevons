# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the screen stays on while the owner speaks, as it does while they type, and only then.

The owner, 2026-12-22: "The phone tried to go to sleep while I'm in the middle of having a
conversation. It should keep the phone awake when it's currently awake and I'm using voice
dictation. It should have the same effect as if I'm typing. I don't want it to wake the phone up
if we're in hands-free mode and the app is dismissed or the device is locked." On a private
emulator with a lab build and the lab backend (whose synthetic recogniser answers "Hello Jevons."
to the lab's injected microphone, so nothing listens to a room and nothing plays through the Mac),
with the system's screen timeout set short:

- control: with nothing happening the screen sleeps after its timeout, and nothing holds it;
- hands-free in front: speech keeps arriving, the window holds the screen on, and the screen is
  awake well past the timeout; once hands-free is off the hold ends and the screen sleeps one
  timeout after the last speech, not two (the host's release restarts the system's timer);
- hands-free in the owner's pocket (screen off): speech keeps arriving, and the screen stays off
  and nothing holds it, for several timeouts, with the app behind or the device locked.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/android_voice_awake_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17467
"""

import argparse
import importlib.util
import math
import re
import shutil
import struct
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

spec = importlib.util.spec_from_file_location("resume", ROOT / "scripts" / "android_resume_journey.py")
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)

PACKAGE = base.PACKAGE
WAIT = 40.0
SAMPLE_RATE = 16000
TONE_SECONDS = 3
TONE_HZ = 220
TONE_AMPLITUDE = 6000
MIC_FILE = "lab-mic.pcm"
# The system's own screen timeout for the run, in seconds, and how long the voice's hold outlasts
# the last speech (voice.luau AWAKE_HANGOVER) plus slack for polling and the emulator.
TIMEOUT = 10
HANGOVER = 3
SLACK = 4
# How long hands-free is watched, in seconds: several timeouts.
WATCH = 40
POLL = 0.5
# How long after the screen goes off a window may still be up, in seconds.
LOCKING = 3


def tone():
    n = SAMPLE_RATE * TONE_SECONDS
    return b"".join(struct.pack("<h", int(TONE_AMPLITUDE * math.sin(2 * math.pi * TONE_HZ * i / SAMPLE_RATE))) for i in range(n))


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def long_press(node):
    x, y = base.center(node)
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), "1200")


def find_text(found, wanted):
    return next((n for n in found if wanted in (n.get("text") or "") or wanted in (n.get("content-desc") or "")), None)


def mic_button(found):
    """The microphone, whatever it says while it listens."""
    for name in ("Talk; hold for hands-free", "Send what I said"):
        node = base.with_description(found, name)
        if node is not None:
            return node
    return None


def wait_text(description, wanted, timeout=WAIT):
    return base.wait_for(description, lambda found: find_text(found, wanted), timeout)


def awake():
    """Whether the system calls the device awake (not asleep or dozing)."""
    return "mWakefulness=Awake" in base.shell("dumpsys", "power")


def held():
    """Whether a window holds the screen on (FLAG_KEEP_SCREEN_ON on a visible window)."""
    out = base.shell("dumpsys", "window")
    match = re.search(r"mHoldScreenWindow=(\S+)", out)
    return bool(match) and match.group(1) != "null"


def logcat():
    return subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-d"], capture_output=True, timeout=60).stdout.decode("utf-8", "replace")


def watch(seconds):
    """(time, awake, held) every POLL seconds, for the given seconds."""
    start = time.monotonic()
    rows = []
    while time.monotonic() - start < seconds:
        rows.append((round(time.monotonic() - start, 1), awake(), held()))
        time.sleep(POLL)
    return rows


def until_asleep(limit):
    """Seconds until the screen sleeps (None if it does not within limit), and when it was last held."""
    start = time.monotonic()
    last_held = None
    while time.monotonic() - start < limit:
        now = time.monotonic() - start
        if held():
            last_held = now
        if not awake():
            return now, last_held
        time.sleep(POLL)
    return None, last_held


def wake():
    """The screen on and the app in front: past the swipe lock if it is showing."""
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    deadline = time.monotonic() + 15
    while not awake() and time.monotonic() < deadline:
        time.sleep(0.2)
    assert awake(), "the screen did not wake"
    base.shell("wm", "dismiss-keyguard", check=False)
    base.shell("input", "keyevent", "KEYCODE_MENU", check=False)
    time.sleep(1)
    if not in_app():
        base.launch_from_launcher()


def in_app():
    return mic_button(base.nodes()) is not None


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = tempfile.mkdtemp(prefix="jevons-voice-awake-journey-")
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        lab, host_port, code = base.start_lab(args.lab, scratch)
        base.pair(args.port, host_port, code)
        base.shell("pm", "grant", PACKAGE, "android.permission.RECORD_AUDIO")
        base.shell("pm", "grant", PACKAGE, "android.permission.POST_NOTIFICATIONS", check=False)
        local = Path(scratch) / MIC_FILE
        local.write_bytes(tone())
        base.adb("push", str(local), "/data/local/tmp/" + MIC_FILE)
        base.shell(f"run-as {PACKAGE} cp /data/local/tmp/{MIC_FILE} files/{MIC_FILE}")
        base.shell("rm", "/data/local/tmp/" + MIC_FILE)
        base.shell("settings", "put", "global", "stay_on_while_plugged_in", "0")
        base.shell("am", "force-stop", PACKAGE)
        base.launch_from_launcher()
        wait_text("the chat", "Talk; hold for hands-free")

        # Hosted recognition: the lab's synthetic recogniser answers to the lab's microphone.
        tapped = [0.0]

        def voice_row(found):
            if base.with_description(found, "voiceSettings") is not None:
                return True
            row = base.with_text(found, "Voice")
            if row is not None:
                tap(row)
                return None
            # (A topic card may take the first tap: try the Settings button again now and then.)
            settings = base.with_description(found, "Settings")
            if settings is not None and time.monotonic() - tapped[0] > 6:
                tapped[0] = time.monotonic()
                tap(settings)
            return None
        base.wait_for("the voice settings", voice_row, WAIT)
        tap(wait_text("hosted choice", "With Soniox"))
        done = find_text(base.nodes(), "Done")
        if done is not None:
            tap(done)
        mic = "Talk; hold for hands-free"

        # The system's screen timeout, short for the rest of the run.
        base.shell("settings", "put", "system", "screen_off_timeout", str(TIMEOUT * 1000))

        # Control: a quiet screen sleeps after its timeout, and nothing holds it.
        wake()
        tap(base.wait_for("the transcript", lambda f: base.with_description(f, "chatTranscript")))
        asleep, last_held = until_asleep(TIMEOUT + SLACK * 2)
        print(f"control: asleep after {asleep}s (timeout {TIMEOUT}s), hold {'last seen at ' + str(last_held) if last_held is not None else 'never held'}", flush=True)
        assert asleep is not None and TIMEOUT - SLACK <= asleep <= TIMEOUT + SLACK, f"the quiet screen slept after {asleep}s"
        assert last_held is None, "a quiet screen is held by nothing"

        # Hands-free in front: speech keeps coming and keeps the screen on past several timeouts.
        wake()
        long_press(base.wait_for("hands-free control", mic_button))
        wait_text("hands-free listening", "Listening")
        base.shell("logcat", "-c", check=False)
        rows = watch(WATCH)
        sleeps = [r for r in rows if not r[1]]
        holds = sum(1 for r in rows if r[2])
        print(f"hands-free in front: {len(rows)} looks over {WATCH}s, asleep in {len(sleeps)}, held in {holds}", flush=True)
        assert not sleeps, f"the screen slept while the owner was speaking: first at {sleeps[0][0]}s"
        assert holds > len(rows) // 2, "the window held the screen for most of it"
        # Hands-free in the pocket: screen off, speech keeps coming, and nothing wakes or holds it.
        base.shell("input", "keyevent", "KEYCODE_SLEEP")
        deadline = time.monotonic() + 15
        while awake() and time.monotonic() < deadline:
            time.sleep(0.2)
        assert not awake(), "the screen did not turn off"
        base.shell("logcat", "-c", check=False)
        print(f"pocket window begins {time.strftime('%H:%M:%S')}", flush=True)
        rows = watch(WATCH)
        print(f"pocket window ends {time.strftime('%H:%M:%S')}", flush=True)
        woke = [r for r in rows if r[1]]
        # (The window may still be up for the moment the screen takes to go off and the app to hear of it.)
        held_rows = [r for r in rows if r[2] and r[0] > LOCKING]
        print(f"hands-free in the pocket: {len(rows)} looks over {WATCH}s, awake in {len(woke)}, held in {len(held_rows)}"
              f" (held at {[r[0] for r in rows if r[2]]})", flush=True)
        assert not woke, f"the screen woke at {woke[0][0]}s with hands-free running behind the lock"
        assert not held_rows, "a window held the screen on behind the lock"
        # (Speech does keep coming behind the lock: the lab backend logs each dictation it answers,
        # with the time, in this run's own output, between the two times printed here.)

        # The owner stops speaking, without a touch: the lab backend goes, and with it the words.
        # The hold ends a hangover after the last speech, and the screen's own timeout then runs
        # from that moment: the screen is not put to sleep at once, and not a second timeout late.
        wake()
        time.sleep(POLL * 4)
        lab.terminate()
        lab.wait()
        asleep, last_held = until_asleep(TIMEOUT + HANGOVER + SLACK * 3)
        print(f"speech stopped at 0s: last held at {last_held}s, asleep at {asleep}s", flush=True)
        assert asleep is not None, "the screen never went to sleep after the owner stopped"
        assert last_held is not None, "the hold was never seen"
        assert last_held <= HANGOVER + SLACK, f"the hold outlasted the speech by {last_held}s"
        assert asleep - last_held >= TIMEOUT - SLACK, f"the screen slept {asleep - last_held}s after the hold ended, not a timeout"
        assert asleep <= TIMEOUT + HANGOVER + SLACK * 2, f"the screen slept {asleep}s after the last speech"
        print("Voice keeps the screen awake journey passed")
    finally:
        base.shell("settings", "put", "system", "screen_off_timeout", "60000", check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)


if __name__ == "__main__":
    main()
