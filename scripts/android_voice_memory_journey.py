# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: nothing of what the owner dictated is kept on the device, and old clips go.

The owner, 2026-12-15: "Don't keep saved voice clips: keep audio in memory only until the words
land, then drop it, and delete the existing clips on the devices." On a private emulator, with a
lab build and the lab backend (whose synthetic recogniser answers "Hello Jevons." and doubts
"Jevons"):
- clips an earlier build saved (no_backup/voice-clips) are gone after the app starts, and the
  host log says how many, with no content;
- the app's microphone is the lab's injected audio (a file of synthetic tones that the lab build
  reads in place of the microphone), so nothing ever listens to a room and nothing plays through
  the Mac;
- the owner chooses hosted recognition, taps the microphone, taps it again, and the message is sent;
- no file of the app's holds the audio afterwards: nothing named as audio, and no new file as large
  as what was heard;
- the message's edit bar still says which word was doubted, and offers no audio; the settings say
  nothing of clips.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/android_voice_memory_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17467 --shots DIR
"""

import argparse
import importlib.util
import json
import math
import os
import shlex
import shutil
import struct
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

import bundle_state_journey as bundles

ROOT = Path(__file__).resolve().parents[1]

# The resume journey owns the plumbing every lab journey shares: adb, the accessibility dump, pairing.
spec = importlib.util.spec_from_file_location("resume", ROOT / "scripts" / "android_resume_journey.py")
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)

PACKAGE = base.PACKAGE
SAMPLE_RATE = 16000
TONE_SECONDS = 3
TONE_HZ = 220
# What the recogniser is told to hear, in lab: an even, quiet tone (its words are the lab's own).
TONE_AMPLITUDE = 6000
# Where earlier builds kept clips, and what the first start of this one says on deleting them.
CLIP_DIR = "no_backup/voice-clips"
PURGED = "deleted 2 saved voice clips"
MIC_FILE = "lab-mic.pcm"
WAIT = 40.0
# Names a file of audio would have, and the files the app legitimately grows meanwhile.
AUDIO_SUFFIXES = (".wav", ".pcm", ".part", ".m4a", ".aac", ".opus", ".ogg", ".mp3", ".3gp", ".amr")
GROWS = (".db", ".db-wal", ".db-shm", "-journal", ".log")


def tone():
    """TONE_SECONDS of a steady tone, 16 kHz 16-bit mono little-endian: what the lab 'hears'."""
    n = SAMPLE_RATE * TONE_SECONDS
    return b"".join(struct.pack("<h", int(TONE_AMPLITUDE * math.sin(2 * math.pi * TONE_HZ * i / SAMPLE_RATE))) for i in range(n))


def run_as(*args, check=True):
    return base.shell("run-as", PACKAGE, *args, check=check)


def files():
    """Every file the app holds in its private data, with its size."""
    inner = 'find . -type f -exec stat -c "%n %s" {} + 2>/dev/null; true'
    listing = base.shell(f"run-as {PACKAGE} sh -c {shlex.quote(inner)}", check=False)
    out = {}
    for line in listing.splitlines():
        name, _, size = line.rpartition(" ")
        if name and size.isdigit():
            out[name] = int(size)
    return out


def logcat():
    return subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-d"], capture_output=True, timeout=60).stdout.decode("utf-8", "replace")


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def long_press(node):
    x, y = base.center(node)
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), "1200")


def find_text(found, wanted):
    return next((n for n in found if wanted in (n.get("text") or "") or wanted in (n.get("content-desc") or "")), None)


def open_voice_settings():
    """The top Settings button, then the Voice section (unfolded, Settings opens on it)."""
    tap(base.wait_for("the Settings button", lambda found: base.with_description(found, "Settings"), WAIT))

    def opened(found):
        if base.with_description(found, "voiceSettings") is not None:
            return True
        row = base.with_text(found, "Voice")
        if row is not None:
            tap(row)
        return None

    base.wait_for("the voice settings", opened, WAIT)


def wait_text(description, wanted, timeout=WAIT):
    return base.wait_for(description, lambda found: find_text(found, wanted), timeout)


def wait_gone(description, wanted, timeout=WAIT):
    return base.wait_for(description, lambda found: True if find_text(found, wanted) is None else None, timeout)


def scroll_to(description, wanted, attempts=6):
    """Scrolls the voice settings (their own bounded scroller) until the text shows."""
    for _ in range(attempts):
        found = base.nodes()
        hit = find_text(found, wanted)
        if hit is not None:
            return hit
        region = base.with_description(found, "voiceSettings")
        if region is None:
            break
        left, top, right, bottom = [int(v) for v in region.get("bounds").replace("][", ",").strip("[]").split(",")]
        x = (left + right) // 2
        # Inside the scroller only: the keyboard, if it is up, is never swiped.
        base.shell("input", "swipe", str(x), str(bottom - 20), str(x), str(top + 20), "400")
        time.sleep(0.7)
    return wait_text(description, wanted, 5)


def shot(shots, name):
    if not shots:
        return
    shots.mkdir(parents=True, exist_ok=True)
    png = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=60).stdout
    # (A folding device's screencap starts with a warning about its several displays.)
    start = png.find(b"\x89PNG")
    (shots / f"{name}.png").write_bytes(png[start:] if start >= 0 else png)


def main():
    try:
        run()
    except AssertionError:
        # Whatever was on screen when a step failed.
        if SHOTS is not None:
            shot(SHOTS, "failure")
        raise


SHOTS = None


def run():
    global SHOTS
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default=None, help="a directory for screenshots")
    parser.add_argument("--before", action="store_true", help="a build from before this feature: only screenshots, no assertions on it")
    args = parser.parse_args()
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    shots = Path(args.shots) if args.shots else None
    SHOTS = shots
    scratch = tempfile.mkdtemp(prefix="jevons-voice-memory-journey-")
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        lab, host_port, code = base.start_lab(args.lab, scratch)
        base.pair(args.port, host_port, code)

        # Clips an earlier build saved: two files in its store. The next start deletes them.
        base.shell("am", "force-stop", PACKAGE)
        run_as("mkdir", "-p", CLIP_DIR)
        run_as("sh", "-c", shlex.quote(f"printf RIFF > {CLIP_DIR}/0123456789abcdef.wav && printf x > {CLIP_DIR}/fedcba9876543210.part"))
        assert len([n for n in files() if "voice-clips" in n]) == 2, "the old clips were planted"
        base.shell("logcat", "-c", check=False)
        base.launch_from_launcher()
        base.wait_for("the purge logged", lambda _f: PURGED in logcat() or None)
        assert not any("voice-clips" in n for n in files()), f"the old clips remain: {files()}"
        assert run_as("ls", "no_backup", check=False).find("voice-clips") < 0, "the old store remains"

        # The microphone is the lab's: tones from a file in the app's files, never the room.
        base.shell("pm", "grant", PACKAGE, "android.permission.RECORD_AUDIO")
        local = Path(scratch) / MIC_FILE
        heard = tone()
        local.write_bytes(heard)
        base.adb("push", str(local), "/data/local/tmp/" + MIC_FILE)
        run_as("cp", "/data/local/tmp/" + MIC_FILE, "files/" + MIC_FILE)
        base.shell("rm", "/data/local/tmp/" + MIC_FILE)

        # Hosted recognition is the owner's choice in the voice settings; the settings say nothing
        # of clips.
        open_voice_settings()
        tap(wait_text("hosted choice", "With Soniox"))
        # The lab's recogniser answers at once: only the owner's tap ends the turn.
        tap(scroll_to("send only on a tap", "Only when I tap"))
        shot(shots, "0-settings")
        for gone in ("Delete voice clips now", "stay on this device"):
            assert find_text(base.nodes(), gone) is None, f"the settings still say {gone!r}"
        found = base.nodes()
        done = find_text(found, "Done")
        if done is not None:
            tap(done)

        # Dictate: tap the microphone, let the tones play, tap again to send.
        before = files()
        tap(base.wait_for("the microphone", lambda f: base.with_description(f, "Talk; hold for hands-free")))
        wait_text("listening", "Listening")
        # A real publication while the owner's turn is open. The lab sends
        # synthetic words. Spyder must still see recording before replacement.
        old = bundles.state(host_port)["running"]
        bundles.publish(lab)
        held = bundles.wait_status(host_port, "bundle held during dictation", bundles.AFTER_PUBLISH,
                                   lambda s: s["status"] == "held" and s["reason"] == "audio")
        assert held["running"] == old and held["served"] != old, held
        busy = base.shell("cat", f"/sdcard/Android/data/{PACKAGE}/files/spyder-busy")
        assert "state=recording" in busy, busy
        print("Dictation held the bundle and reported recording to Spyder", flush=True)
        tap(base.wait_for("send what I said", lambda f: base.with_description(f, "Send what I said")))
        wait_text("the dictated message in the transcript", "Hello Jevons.")
        bundles.wait_status(host_port, "new bundle after the last words", bundles.AFTER_PUBLISH,
                            lambda s: s["running"] == held["served"] and s["status"] == "current")
        wait_text("the message after the bundle swap", "Hello Jevons.")
        shot(shots, "1-transcript")

        # Nothing of the audio is on the device: no file named as audio but the lab's own
        # microphone, and no file new or grown by as much as was heard.
        after = files()
        named = [n for n in after if n.endswith(AUDIO_SUFFIXES) and not n.endswith("/" + MIC_FILE)]
        assert not named, f"audio files on the device: {named}"
        # This turn deliberately downloaded one large file. Verify every
        # module against the private service before allowing that file alone.
        cached = f"./no_backup/bundle-{held['served']}.json"
        with urllib.request.urlopen(f"http://127.0.0.1:{host_port}/v1/pad/bundle", timeout=5) as response:
            served = json.load(response)
        assert served["hash"] == held["served"]
        assert json.loads(run_as("cat", cached)) == served, "cache differs from the published bundle"
        grown = [n for n, size in after.items() if n != cached
                 if size - before.get(n, 0) >= len(heard) // 2 and not n.endswith(GROWS)]
        assert not grown, f"files that grew by as much as the audio: {grown}"

        # Editing the message: hold it. Its doubted word is named; no audio is offered.
        message = wait_text("the owner's message", "Hello Jevons.")
        long_press(message)
        wait_text("the edit bar", "Editing an earlier message")
        shot(shots, "2-edit-bar")
        if args.before:
            print("Before-build screenshots taken.")
            return
        found = base.nodes()
        assert find_text(found, "Not sure of: Jevons") is not None, "the edit bar names the doubted word"
        assert find_text(found, "Play what I said") is None, "no audio is offered"
        tap(wait_text("cancel the edit", "Cancel"))
        # The old bundle silently disarmed on a tap in the draft. Check
        # the actual Android field, its status line and the owner's toggle.
        mic = "Talk; hold for hands-free"
        long_press(base.wait_for("hands-free control", lambda f: base.with_description(f, mic)))
        wait_text("hands-free listening", "Listening")
        tap(base.wait_for("the draft", lambda f: base.with_description(f, "chat.draft")))
        wait_text("editing pauses hands-free", "Hands-free paused")
        long_press(base.wait_for("turn off while paused", lambda f: base.with_description(f, mic)))
        wait_text("hands-free ended", "Hands-free off")
        print("Voice memory and hands-free journey passed")
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)


if __name__ == "__main__":
    main()
