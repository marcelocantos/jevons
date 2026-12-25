# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the owner speaks over a reply in hands-free, and the recogniser gets their words from
the first syllable, by the direct link and by the relay.

The owner, 2026-12-22 on the Fold: "My sentence actually started 'Let me test this by
interrupting you...' When I started talking, the ellipsis icon was on, and it very quickly
switched over to the microphone, but obviously that wasn't in time to pick up the initial set of
words."

On a private emulator (no window, no audio: nothing plays through the Mac), with a lab build and
the lab's own recogniser (`jevons lab --record-voice`), which keeps every byte each stream is sent.
The microphone is two files the lab build reads in its place: lab-mic.pcm for the listen that asks
the question, and lab-barge.pcm for the app's one open microphone (Mic), which plays it from the
moment the reply begins to sound. The second is the room during the reply (what the echo canceller
leaves) and then the owner's interruption, spoken by macOS `say` into a file. The listen that
follows the barge-in reads the same microphone, from a second and a half back, so the test's sound
is one unbroken stretch with nothing handed from one recorder to another.

For each route (direct, relayed):
- the owner holds the microphone for hands-free and asks a question; the lab answers with a long
  reply, which is said;
- while it is said the microphone shows listening (mic_sticky_on), never the busy dots;
- the open microphone hears the owner and the reply stops; the listen that follows starts with
  what the microphone had already heard (the host logs how much);
- the stream the recogniser was sent is one unbroken piece of lab-barge.pcm that begins before the
  owner's first syllable: no word of theirs is lost;
- the reply is not said again (the owner's words are not its echo).

Run: make android-barge-lab

With --device and --as it runs instead on a lab device held with spyder (never the owner's), with
no lab-barge.pcm, so the app opens the device's real microphone: the recorder and its echo
canceller are the device's own. Every stream is muted first and put back after, so the reply is
said with no sound in the room. It checks what an emulator cannot: that the one microphone opens
with the device's echo canceller when hands-free begins, stays open while the question is heard
and the whole reply is said, hears the room all through it (level reports), leaves hands-free live,
and closes when hands-free ends. The question is still lab-mic.pcm and every later listen reads
silence from it, so nothing the lab's room says is sent anywhere.

    spyder reserve S21 --as jevons-voice --ttl 3600 --note "One microphone journey: muted"
    cv -d -pool lab -- make android-mic-real-journey MIC_DEVICE=S21 MIC_AS=jevons-voice
"""

import argparse
import importlib.util
import json
import os
import re
import shutil
import struct
import subprocess
import tempfile
import time
from pathlib import Path

import handsfree_quiet_journey as hq

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("send", ROOT / "scripts" / "android_send_journey.py")
send_journey = importlib.util.module_from_spec(spec)
spec.loader.exec_module(send_journey)
direct, base, replay = hq.direct, hq.base, hq.replay
RATE, FRAME, BYTES = hq.RATE, hq.FRAME, hq.BYTES
MIC, SEND = hq.MIC, hq.SEND
QUESTION = "What is the plan for tonight?"
INTERRUPTION = "Let me test this by interrupting you, because I have changed my mind."
REPLY = ("The plan for tonight is to ship the fix to the voice first, then to test it on both of the "
         "devices in the lab, then to write up everything that we learned along the way, and after that "
         "to take the rest of the evening off, because it has been a very long day for everybody involved. ") * 4
BARGE_FILE = "lab-barge.pcm"
# chosen_source(), the owner's choice of voice (voice.luau).
VOICE_HOSTED = 'function chosen_source(): string?\n\treturn choice(SOURCE_PREF)'
# The room while the reply is said, before the owner speaks: what an echo canceller leaves of the
# device's own voice. Longer than the watch's first second, in which nothing triggers, and short:
# the emulator's voice says a reply far faster than a person hears it.
ROOM_BEFORE = 1.4
HISS, VOICE = 12, 1500
# The stream must begin at least this long before the first syllable: the first word is whole.
MARGIN = 0.3


def speech(text):
    """text as samples of RMS 1, without the silence `say` puts around it."""
    with tempfile.TemporaryDirectory() as folder:
        said = hq.samples(direct.spoken(text, folder))
    loud = [i for i in range(0, len(said), 160) if hq.rms(said[i:i + 160]) > 60]
    said = said[loud[0]:loud[-1] + 160]
    level = hq.rms(said)
    return [v / level for v in said]


def push(name, pcm, folder):
    local = Path(folder) / name
    local.write_bytes(pcm)
    base.adb("push", str(local), "/data/local/tmp/" + name)
    replay.run_as("cp", "/data/local/tmp/" + name, "files/" + name)
    base.shell("rm", "/data/local/tmp/" + name)


def voice_log(folder):
    """The voice module's log lines on the device, oldest first, as text."""
    db = send_journey.pull_bytes(send_journey.DEVICE_DB, Path(folder) / "device")
    out = []
    for (line,) in send_journey.query(db, "SELECT line FROM pad_log ORDER BY pk"):
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        summary = str(entry.get("summary") or entry.get("message") or "")
        if summary.startswith("voice:"):
            out.append(summary + " " + json.dumps(entry.get("detail") or {}))
    return "\n".join(out)


def logcat():
    return subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-d", "-s", "Jevons:*"], capture_output=True,
                          timeout=60).stdout.decode("utf-8", "replace")


# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
STREAMS = (0, 1, 2, 3, 4, 5, 10)


class LabDevice(hq.Android):
    """A lab device held with spyder, muted for as long as the journey runs."""

    def __init__(self, args, folder):
        self.args, self.folder = args, folder
        serial = json.loads(subprocess.check_output(["spyder", "resolve", args.device]))["android_serial"]
        if serial in OWNERS:
            raise SystemExit("Refusing the owner's device")
        leases = json.loads(subprocess.check_output(["spyder", "reservations"]))
        if not any(l["owner"] == args.owner and l["device"] == args.device for l in leases):
            raise SystemExit(f"{args.device} must be reserved as {args.owner}")
        badging = subprocess.check_output(["aapt", "dump", "badging", args.app], text=True)
        if "package: name='" + base.PACKAGE + "'" not in badging:
            raise SystemExit("requires a lab APK")
        args.serial = base.adb_serial = send_journey.base.adb_serial = serial
        self.volumes = {}
        for stream in STREAMS:
            got = base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--get", check=False)
            m = re.search(r"volume is (\d+)", got)
            if m:
                self.volumes[stream] = m.group(1)
            # The voice-call stream's least is 1 on some devices: it goes as low as it goes.
            least = re.search(r"in range \[(\d+)\.\.", got)
            base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set",
                       least.group(1) if least else "0", check=False)
        try:
            base.adb("install", "-r", "-t", args.app, timeout=180)
            base.shell("am", "force-stop", base.PACKAGE, check=False)
            replay.run_as("rm", "-f", "files/" + BARGE_FILE, check=False)
        except BaseException:
            self.close()
            raise

    def close(self):
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        for stream, level in self.volumes.items():
            base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set", level, check=False)


def title():
    out = base.shell("dumpsys", "notification", "--noredact", check=False)
    found = re.findall(r"android\.title=String \((Jevons hands-free is \w+)\)", out)
    return found[-1] if found else ""


class Route(hq.Run):
    def publish(self, code):
        """The modules of this checkout, with Soniox as the recogniser nobody has chosen yet (as
        handsfree_quiet_journey) and the device's own voice for replies, as an owner who chose it:
        the lab's hosted voice is a short silent clip, and the reply must play for as long as its
        words take."""
        def voice(source):
            assert source.count(hq.DEFAULT) == 1 and source.count(VOICE_HOSTED) == 1, "voice.luau no longer holds the marks"
            source = source.replace(hq.DEFAULT, 'then "network" else "hosted"')
            if self.args.hosted_voice:
                return source
            return source.replace(VOICE_HOSTED, 'function chosen_source(): string?\n\treturn "device"')
        made = self.home / "journey-bundle.json"
        made.write_text(json.dumps(hq.bundle(code, voice=voice)))
        made.chmod(0o600)
        old = self.state()["served"]
        self.control(f"publish-file {made}")
        self.until("the app runs the bundle", lambda: self.state()["served"] != old and self.state()["running"] == self.state()["served"])

    def control(self, line):
        self.lab.stdin.write(line + "\n")
        self.lab.stdin.flush()

    def journey(self, question, barge):
        folder = self.home.parent
        (self.home / "voice-level").write_text(f"{max(1.7 * HISS, 0.25 * VOICE):.0f}")
        said = folder / "reply.txt"
        said.write_text(REPLY)
        self.control(f"reply-text {said}")
        if self.args.hosted_voice:
            # The lab's hosted voice says the reply as eight seconds of silence (its own clip is
            # 0.28 s): the reply plays, as on the Fold, for as long as the owner takes to break in.
            clip = folder / "reply.mp3"
            subprocess.run(["ffmpeg", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono",
                            "-t", "8", "-c:a", "libmp3lame", "-b:a", "32k", str(clip)], check=True, timeout=60)
            self.control(f"speech-file {clip}")
        subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-c"], check=False, timeout=30)
        self.device.mic(question)
        push(BARGE_FILE, barge, folder)
        seen = len(self.streams())
        self.device.press(MIC, True)
        self.until("hands-free on screen", lambda: any(("Listening" in w or "Sending" in w) for w in self.device.words()), 20)
        time.sleep(1)
        self.device.mic(bytes(FRAME))  # (read as a listen starts: the listens after this one hear nothing)
        asked = self.until("the question is sent", lambda: [s for s in self.streams()[seen:] if s.finished], 40)
        after = len(self.streams())
        self.until("the reply is being said", lambda: "voice: speaking" in voice_log(folder), 40)
        if self.args.shots:
            time.sleep(0.5)
            self.device.shot(Path(self.args.shots, f"barge-{self.group}-speaking.png"))
        log = self.until("the owner broke in", lambda: (l := logcat()) and "the listen begins with ms=" in l and l, 40)
        handed = int(re.search(r"the listen begins with ms=(\d+)", log).group(1))
        before = log.split("the listen begins with ms=")[0]
        assert "voice: microphone open" in before, "the app's one microphone was never opened"
        assert "voice: microphone closed" not in before.split("voice: microphone open")[-1], \
            "the microphone was closed between hands-free beginning and the owner's listen"
        # The owner breaks in once. The lab's watch reads its file afresh with every reply it
        # watches, so left as it is the interruption would be spoken over each reply to it, for
        # ever (as it was: the hosted reply, eight seconds long, was barged in on again and again,
        # and the microphone showed listening only in the stretches between, when the screen
        # could not be read). The listen has its audio already; the room is silent from here on.
        push(BARGE_FILE, bytes(60 * BYTES), folder)
        got = self.until("the interruption is sent", lambda: [s for s in self.streams()[after:] if s.finished], 60)
        stream = got[0]
        start = stream.lies(barge)
        onset = ROOM_BEFORE * BYTES
        assert start <= onset - MARGIN * BYTES, (
            f"the interruption was sent only from {start / BYTES:.2f} s; the owner began at {ROOM_BEFORE} s")
        assert start + len(stream.pcm) >= onset + 1.5 * BYTES, "the interruption's words after the barge-in were not sent"
        time.sleep(3)
        said = voice_log(folder)
        assert "barge-in: the owner spoke over the reply" in said, "the device did not log the barge-in"
        assert "barge-in was not the owner" not in said, "the owner's words were taken for the reply's echo"
        out = {"route": self.group, "preroll_ms": handed, "sent_from_s": round(start / BYTES, 2),
               "owner_began_s": ROOM_BEFORE, "first_syllable_margin_s": round((onset - start) / BYTES, 2),
               "stream_s": round(len(stream.pcm) / BYTES, 2), "question_streams": len(asked)}
        print(f"PASS barge {self.group}: {json.dumps(out)}", flush=True)
        # The reply to the interruption is said to its end, unbroken (it is ready at once, so it is
        # said before the next listen opens: four parts in the device's voice take most of a
        # minute), and the microphone is the owner's again, listening: the mic offers to send what
        # they said, and a hold on it ends hands-free.
        self.until("the reply to the interruption is said and hands-free listens again", lambda: SEND in self.device.words(), 240)
        self.device.press(SEND, True)
        return out

    def real(self, question):
        """The device's own microphone, through a question and the whole of a reply said muted."""
        folder = self.home.parent
        (self.home / "voice-level").write_text(f"{max(1.7 * HISS, 0.25 * VOICE):.0f}")
        said = folder / "reply.txt"
        said.write_text(REPLY)
        self.control(f"reply-text {said}")
        subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-c"], check=False, timeout=30)
        self.device.mic(question)
        seen = len(self.streams())
        self.device.press(MIC, True)
        self.until("hands-free on screen", lambda: any(("Listening" in w or "Sending" in w) for w in self.device.words()), 20)
        opened = self.until("the microphone opened", lambda: next((l for l in logcat().splitlines() if "voice: microphone open" in l), None), 20)
        assert "echo canceller on" in opened, f"the device's echo canceller is not on: {opened}"
        time.sleep(1)
        self.device.mic(bytes(FRAME))  # (the listens after the question hear nothing: the room is not sent)
        self.until("the question is sent", lambda: [s for s in self.streams()[seen:] if s.finished], 40)
        self.until("the reply is being said", lambda: "voice: speaking" in voice_log(folder), 40)
        began = time.monotonic()
        assert self.until("hands-free live in the notification", lambda: title() == "Jevons hands-free is live", 10)
        if self.args.shots:
            self.device.shot(Path(self.args.shots, "mic-real-speaking.png"))
        # The whole reply is said (four parts), or the room speaks over it: either way hands-free
        # listens again after it, and the watch has logged how much of each part the microphone heard.
        self.until("the reply is over and hands-free listens again", lambda: SEND in self.device.words(), 240)
        lasted = time.monotonic() - began
        pad = voice_log(folder)
        watched = [json.loads(found) for found in re.findall(r'voice: barge-in watched a reply (\{.*?\})', pad)]
        assert watched and all(w["reports"] > 0 for w in watched), f"the open microphone reported nothing through the reply: {watched}"
        reports = {"reports": sum(w["reports"] for w in watched), "floor": min(w.get("floor") or 0 for w in watched),
                   "peak": max(w.get("peak") or 0 for w in watched)}
        log = logcat()
        assert "voice: microphone closed" not in log and "stopped asking for the microphone" not in log, \
            "the microphone was closed while hands-free was on"
        assert log.count("voice: microphone open") == 1, "the microphone was opened more than once"
        assert title() == "Jevons hands-free is live", title()
        barged = "barge-in: the owner spoke over the reply" in pad
        self.device.press(SEND, True)  # (held: hands-free ends)
        self.until("the microphone closed with hands-free", lambda: "voice: microphone closed" in logcat(), 20)
        out = {"route": self.group, "microphone": opened.split("voice: ", 1)[1].strip(), "reply_s": round(lasted, 1),
               "parts_watched": len(watched), "level_reports": reports["reports"], "floor": reports["floor"], "peak": reports["peak"],
               "room_broke_in": barged}
        print(f"PASS real microphone {self.group}: {json.dumps(out)}", flush=True)
        return out


def main():
    global ROOM_BEFORE
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True, help="the lab APK")
    parser.add_argument("--serial", help="an emulator")
    parser.add_argument("--device", help="instead of --serial: a lab device's spyder alias, for the real microphone")
    parser.add_argument("--as", dest="owner", help="with --device: who holds its spyder reservation")
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--routes", default="direct,relayed")
    parser.add_argument("--shots", default="")
    parser.add_argument("--hosted-voice", action="store_true", help="replies in the lab's hosted voice (eight seconds of silence, fetched), as the Fold's are")
    parser.add_argument("--room-before", type=float, default=ROOM_BEFORE, help="seconds of room before the owner speaks over the reply")
    parser.add_argument("--keep", default="", help="a folder to keep each route's lab home in (recordings, log)")
    args = parser.parse_args()
    args.platform = "android"
    if not args.device and not args.serial:
        raise SystemExit("--serial (an emulator) or --device (a lab device held with spyder)")
    send_journey.base.adb_serial = args.serial
    folder = Path(tempfile.mkdtemp(prefix="jevons-barge-"))
    question = hq.clip(speech(QUESTION), 1.5, HISS, VOICE)
    ROOM_BEFORE = args.room_before
    barge = hq.clip(speech(INTERRUPTION), ROOM_BEFORE, HISS, VOICE)
    failed = []
    try:
        device = LabDevice(args, folder) if args.device else hq.Android(args, folder)
        for route in args.routes.split(",")[:1] if args.device else args.routes.split(","):
            run = Route(device, args, folder, route)
            try:
                if args.device:
                    run.real(question)
                else:
                    run.journey(question, barge)
            except AssertionError as problem:
                failed.append(route)
                print(f"FAIL barge {route}: {problem}", flush=True)
                print("\n".join(l for l in logcat().splitlines() if "barge" in l or "hands-free" in l or "microphone" in l or "listen begins" in l)[-3000:], flush=True)
                print(voice_log(run.home.parent)[-4000:], flush=True)
                print((run.home.parent / "lab.err").read_text()[-1500:], flush=True)
            finally:
                run.stop()
                if args.keep:
                    shutil.copytree(run.home.parent, Path(args.keep, route), dirs_exist_ok=True)
    finally:
        if args.device and "device" in locals():
            device.close()
        shutil.rmtree(folder, ignore_errors=True)
    if failed:
        raise SystemExit("failed: " + ", ".join(failed))


if __name__ == "__main__":
    main()
