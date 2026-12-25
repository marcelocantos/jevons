# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a restart of the service in the middle of a hands-free dictation is not seen and loses nothing.

On a private emulator, with the lab's own recogniser (`jevons lab --record-voice --relay-voice`): the
dictation goes through the relay on the Mac, which a restart takes down. The app's microphone is a file
(two sentences spoken by macOS `say`), so nothing plays aloud and no microphone is open.

Hands-free is held on; while the owner is mid-sentence the lab drops every connection and answers
nothing for OUTAGE seconds, as the service does while a new build starts (`outage` lab control). Then:
- the microphone never closes: hands-free is never paused, and the turn is not ended or sent early;
- the relay is dialled again, and the new stream starts where the old one's final words ended:
  the two streams together are one unbroken piece of the microphone's sound (no gap: nothing lost)
  through the end of the speech;
- one message is sent, after the pause, with the words of both streams;
- the host says it mended the relay ("relay lost mid-dictation, mending", "relay mended").

Run: make android-handsfree-restart-lab
"""

import argparse
import re
import shutil
import tempfile
import time
from pathlib import Path

import handsfree_quiet_journey as quiet

OUTAGE = 4
SENTENCES = "Please check the weather in Melbourne tomorrow morning. Then tell me whether the build on the Mac went green."


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True, help="the lab APK")
    parser.add_argument("--serial", required=True, help="an emulator")
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(quiet.ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default="")
    args = parser.parse_args()
    args.platform, args.mobilecli = "android", ""
    folder = Path(tempfile.mkdtemp(prefix="jevons-handsfree-restart-"))
    quiet.SENTENCE = SENTENCES
    said = quiet.speech()
    device = quiet.Android(args, folder)
    run = None
    try:
        run = quiet.Run(device, args, folder, "relayed")
        case = quiet.Case("restart", 2, 12, 1500)
        case.make(said)
        (run.home / "voice-level").write_text(f"{case.level:.0f}")
        device.mic(case.pcm)
        device.press(quiet.MIC, True)
        quiet.base.shell("logcat", "-c")
        began = time.monotonic()
        # Mid-speech: the stream has had the second before the voice and two seconds of it.
        run.until("the dictation is streaming", lambda: run.streams() and len(run.streams()[-1].pcm) >= 3 * quiet.BYTES, 30)
        print(f"outage at {time.monotonic() - began:.1f} s into the case, {len(run.streams()[-1].pcm) / quiet.BYTES:.1f} s sent", flush=True)
        run.lab.stdin.write(f"outage {OUTAGE}s\n")
        run.lab.stdin.flush()
        time.sleep(1)
        device.mic(bytes(quiet.FRAME))  # (a listen opened after this one hears nothing)
        # Through the outage the screen goes on saying it listens, and nothing says paused.
        deadline = time.monotonic() + OUTAGE + 1
        while time.monotonic() < deadline:
            words = " ".join(device.words())
            assert "paused" not in words.lower(), f"hands-free said it paused: {words}"
            assert "unreachable" not in words.lower(), f"the Mac was said to be unreachable: {words}"
            time.sleep(0.5)
        done = lambda: [s for s in run.streams() if s.finished]
        run.until("the turn is sent", lambda: done(), case.end + 40)
        streams = run.streams()
        assert len(streams) >= 2, f"the relay was not dialled again: {[s.name for s in streams]}"
        first, second = streams[0], streams[1]
        assert second.finished, f"the stream after the outage did not end the turn: {[s.name for s in streams]}"
        a = first.lies(case.pcm)
        # (The new stream starts where the final words ended: on a sample, not always on a frame.)
        whole = case.pcm + bytes(len(second.pcm))
        b = whole.find(second.pcm)
        while b >= 0 and b % 2:
            b = whole.find(second.pcm, b + 1)
        if b < 0:
            keep = Path(args.shots or folder.parent, "handsfree-restart-streams")
            keep.mkdir(parents=True, exist_ok=True)
            for s in streams:
                (keep / (s.name + ".pcm")).write_bytes(s.pcm)
            (keep / "mic.pcm").write_bytes(case.pcm)
            raise AssertionError(f"{second.name} is not one unbroken piece of the microphone's sound (kept in {keep})")
        end_a = a + len(first.pcm)
        assert b <= end_a, f"{(b - end_a) / quiet.BYTES:.2f} s of the owner's voice were lost in the restart"
        assert b + len(second.pcm) >= case.end * quiet.BYTES, "the speech's end was not sent"
        print(f"first stream {a / quiet.BYTES:.2f}-{end_a / quiet.BYTES:.2f} s, second from {b / quiet.BYTES:.2f} s"
              f" (heard again: {(end_a - b) / quiet.BYTES:.2f} s), to {(b + len(second.pcm)) / quiet.BYTES:.2f} s", flush=True)
        log = device.log()
        assert "relay lost mid-dictation, mending" in log and "relay mended" in log, "the host did not mend the relay"
        assert not re.search(r"hands-free paused|listening ended: the Mac", log), "hands-free paused or ended over the restart"
        run.until("one message with the words of both streams", lambda: any(w.count("word") >= 4 for w in device.words()), 20)
        sent = [w for w in device.words() if w.count("word") >= 4]
        print(f"sent: {sent[-1][:160]!r}", flush=True)
        if args.shots:
            device.shot(Path(args.shots, "android-handsfree-restart.png"))
        device.press(quiet.SEND, True)  # (hands-free off)
        print("PASS android hands-free over a service restart", flush=True)
    except AssertionError as problem:
        print(f"FAIL android hands-free restart: {problem}", flush=True)
        if run:
            print((run.home.parent / "lab.err").read_text()[-2500:], flush=True)
        print("\n".join("  host log: " + line[-170:] for line in device.log().splitlines()
                        if re.search(r"hands-free|relay|listening|mending", line))[-5000:], flush=True)
        raise SystemExit(1)
    finally:
        if run:
            run.stop()
        shutil.rmtree(folder, ignore_errors=True)


if __name__ == "__main__":
    main()
