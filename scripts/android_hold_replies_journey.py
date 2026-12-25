# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a reply that arrives while the owner is dictating waits, and takes nothing from them.

The owner, 2026-12-24, on the Fold, testing Wispr Flow suppression: "a response from you started
coming through, and it disconnected my microphone, and then treated it as if I'd edited the text.
So I had to tap on it to start transcription again."

On a private emulator (no window, no audio: nothing plays through the Mac), with a lab build and
the lab backend. The microphone is a file of silence the lab build reads in its place.
- words are in the box, the owner holds the microphone for hands-free, and a reply arrives: nothing
  is said and the listen goes on, and hands-free never pauses as after an edit;
- left long enough, the reply is said, and the listen comes back over the same words by itself;
- while the Mac takes dictation a reply is not said; it is said once the Mac stops.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-hold-replies-lab
"""

import argparse
import importlib.util
import shutil
import tempfile
import time
from pathlib import Path

import android_voice_memory_journey as mic

ROOT = Path(__file__).resolve().parents[1]

spec = importlib.util.spec_from_file_location("queue", ROOT / "scripts" / "android_reply_queue_journey.py")
queue = importlib.util.module_from_spec(spec)
spec.loader.exec_module(queue)
send_journey, base = queue.send_journey, queue.base

TALK = "Talk; hold for hands-free"
WORDS = "words left in the box"
# How long a reply that must not be said is watched for, and the longest one that must be said
# may take (voice.luau, QUIET_OVER_WORDS, is 20 s).
HELD = 6
SAID = 60


def log(scratch):
    device = send_journey.pull_bytes(send_journey.DEVICE_DB, scratch / "device")
    return [summary for summary, _ in queue.voice_log(device)]


def count(lines, start):
    return sum(1 for line in lines if line.startswith(start))


def listens(lines):
    """Listens begun. Exactly this line: "voice: listening ended: ..." is one over."""
    return sum(1 for line in lines if line == "voice: listening")


def wait_count(scratch, start, wanted, what, counted=None):
    deadline = time.monotonic() + SAID
    while True:
        lines = log(scratch)
        if (counted(lines) if counted else count(lines, start)) >= wanted:
            return lines
        assert time.monotonic() < deadline, f"{what}: {lines[-20:]}"
        time.sleep(1)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    base.adb_serial = mic.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = Path(tempfile.mkdtemp(prefix="jevons-hold-replies-journey-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
        base.pair(args.port, host_port, code)

        def control(line):
            lab.stdin.write(line + "\n")
            lab.stdin.flush()

        def reply(text, command="say"):
            words = scratch / "reply.txt"
            words.write_text(text)
            control(f"{command} {words}")

        base.shell("pm", "grant", base.PACKAGE, "android.permission.RECORD_AUDIO")
        audio = scratch / mic.MIC_FILE
        audio.write_bytes(bytes(mic.SAMPLE_RATE * 2))
        remote = "/data/local/tmp/" + mic.MIC_FILE
        base.adb("push", str(audio), remote)
        mic.run_as("cp", remote, "files/" + mic.MIC_FILE)
        base.shell("rm", remote)

        def exact(label):
            return base.wait_for(label, lambda found: base.with_description(found, label))

        # The emulator has no recogniser of its own, so a listen there ends at once: the owner's
        # choice of the hosted one keeps it open, waiting for a voice.
        mic.open_voice_settings()
        send_journey.tap(mic.wait_text("hosted recognition", "With Soniox"))
        send_journey.tap(mic.scroll_to("send only on a tap", "Only when I tap"))
        send_journey.tap(mic.wait_text("close voice settings", "Done"))

        send_journey.type_in_composer(WORDS)
        base.shell("input", "keyevent", "KEYCODE_BACK")
        before = log(scratch)
        mic.long_press(exact(TALK))
        wait_count(scratch, None, listens(before) + 1, "hands-free did not listen", listens)

        # Words in the box, the listen gone quiet, and a reply.
        reply("A reply that arrives while words wait.")
        time.sleep(HELD)
        lines = log(scratch)
        assert count(lines, "voice: speaking (") == 0, f"a reply was said over the owner: {lines[-20:]}"
        assert count(lines, "voice: listening ended") == count(before, "voice: listening ended"), f"the listen was taken: {lines[-20:]}"
        print(f"PASS held: nothing said in {HELD} s, the listen went on", flush=True)

        begun = listens(lines)
        lines = wait_count(scratch, "voice: speaking (", 1, "the waiting reply was never said")
        lines = wait_count(scratch, None, begun + 1, "the listen did not come back", listens)
        assert count(lines, "voice: hands-free paused") == 0, f"stopping was treated as an edit: {lines[-20:]}"
        found = base.visible_text(base.nodes())
        assert any(WORDS in text for text in found), f"the words left the box: {found}"
        print("PASS said later: the listen came back over the same words, no edit pause", flush=True)

        said = count(lines, "voice: speaking (")
        control("mac-dictation on")
        wait_count(scratch, "voice: the Mac is taking dictation", 1, "the pad did not hear of the Mac's dictation")
        reply("A second reply, while the Mac dictates.", "say-new")
        time.sleep(HELD)
        lines = log(scratch)
        assert count(lines, "voice: speaking (") == said, f"a reply was said during the Mac's dictation: {lines[-20:]}"
        control("mac-dictation off")
        lines = wait_count(scratch, "voice: speaking (", said + 1, "the reply was not said once the Mac stopped")
        assert count(lines, "voice: hands-free paused") == 0, f"stopping was treated as an edit: {lines[-20:]}"
        print("PASS Mac dictation: the reply waited for it", flush=True)
    except AssertionError:
        send_journey.diagnose(scratch)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Hold replies journey passed")


if __name__ == "__main__":
    main()
