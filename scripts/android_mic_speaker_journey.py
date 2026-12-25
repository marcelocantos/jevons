# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: what the pad shows of its microphone and its voice is what they are doing.

On a private Fold emulator (no window, no sound: nothing plays through the Mac), with a lab build
that reads its microphone from a file and the lab's own recogniser. The owner taps the microphone
in a quiet room, coughs, and then asks a question; the reply's sound starts late.

- the room's quiet: the microphone has its ring of fourteen dots going round and nothing spikes, the line says
  nothing of it, and the button is where and as large as it was;
- the cough: spikes, outwards only (what is inside the ring does not change), nothing in the draft;
- the question: spikes, and the words come to the draft; then nothing more enters and the
  ring empties as the pause runs out;
- the reply, while its sound has yet to start: never "Speaking", and after a second "Preparing";
  once the host is playing it, "Speaking";
- a second reply is stopped by a tap on the line while it is being prepared, and never sounds.

Run: make android-mic-speaker-lab
"""

import argparse
import io
import math
import random
import re
import shutil
import struct
import subprocess
import tempfile
import time
from pathlib import Path

from PIL import Image

import android_barge_journey as barge

hq, base, replay = barge.hq, barge.base, barge.replay
QUESTION = "What is the plan for tonight?"
SEND = hq.SEND
QUIET, COUGH = 5.0, 0.35
COUGH_AT, SPEECH_AT = QUIET, 2 * QUIET
# How late the Mac's answer with the reply's clip comes, in seconds.
LATE = 14
ASKED = '\t\t\t\trequest("POST", "/v1/speech", body, function(ok, res, status)\n'
SLOW = f"""\t\t\t\tlocal asked_of = request
\t\t\t\tlocal function request(m: string, p: string, b: any, cb: any)
\t\t\t\t\tasked_of(m, p, b, function(...)
\t\t\t\t\t\tlocal got = table.pack(...)
\t\t\t\t\t\thost.after({LATE}, function() cb(table.unpack(got, 1, got.n)) end)
\t\t\t\t\tend)
\t\t\t\tend
"""
ACCENT_NEAR = 60
# How long the screen is filmed from the tap, and how many of its frames a second are read.
FILMED, FPS = 45, 6
MIC_LABELS = {"Talk; hold for hands-free", "Send what I said", "The microphone is opening. Tap to stop",
              "Stop speaking and listen"}
# The dots' inner edge from the button's middle, in dp (voice.luau, RING_INNER).
RING_INNER = 12


def sound(said):
    """A quiet room, a cough, the room again, the question, the room."""
    rnd = random.Random(7)
    start = int(SPEECH_AT * hq.RATE)
    total = start + len(said) + 8 * hq.RATE
    out = []
    for i in range(total):
        x = 12 * rnd.gauss(0, 1)
        if 0 <= i / hq.RATE - COUGH_AT < COUGH:
            x += 3000 * rnd.gauss(0, 1) * math.exp(-(i / hq.RATE - COUGH_AT) * 6)
        if start <= i < start + len(said):
            x += 1500 * said[i - start]
        out.append(max(-32768, min(32767, round(x))))
    return struct.pack(f"<{total}h", *out)


def screen():
    raw = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=30).stdout
    return Image.open(io.BytesIO(raw[raw.index(b"\x89PNG"):])).convert("RGB")


def box(node):
    return [int(v) for v in re.findall(r"-?\d+", node.get("bounds"))]


class Shown(barge.Route):
    def publish(self, code):
        whole = hq.bundle

        def late(code, voice):
            def both(source):
                source = voice(source)
                assert source.count(ASKED) == 1, "voice.luau no longer holds the mark"
                return source.replace(ASKED, SLOW + ASKED)
            return whole(code, voice=both)
        hq.bundle = late
        try:
            super().publish(code)
        finally:
            hq.bundle = whole

    def line(self):
        """The status line's words and where it is on the screen."""
        for n in base.nodes():
            text = n.get("text") or ""
            if re.search(r"Listening|on pause|Sending|Preparing|Speaking|Starting|Waiting|Working", text):
                return text, box(n)
        return "", None

    def mic(self):
        """Where the microphone button is on the screen."""
        for n in base.nodes():
            if n.get("content-desc") in MIC_LABELS:
                return box(n)
        return None

    def levels(self):
        """What the ring was given: samples a second, and how many of the sounding ones would spike."""
        out = subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-d", "-v", "epoch", "-s", "Jevons"],
                             capture_output=True, text=True, timeout=30).stdout
        got = [(float(m[1]), float(m[2])) for m in re.finditer(r"^\s*(\d+\.\d+).*lab level=([0-9.E-]+)", out, re.M)]
        assert got, "no levels were logged"
        rate = (len(got) - 1) / max(0.001, got[-1][0] - got[0][0])
        voiced = [v for _, v in got if v >= 0.05]
        shown = [v for v in voiced if v > 1.2 * 0.01]
        print(f"levels: {len(got)} samples, {rate:.1f} a second; {len(voiced)} sounding (>= 0.05), "
              f"{len(shown)} of them spike; all: {' '.join(f'{v:.3f}' for _, v in got)}", flush=True)

    def split(self, picture, mic):
        """The button's accent pixels outside the dots' inner edge, and what is inside it."""
        if not self.density:
            raw = subprocess.run(["adb", "-s", base.adb_serial, "shell", "wm", "density"], capture_output=True,
                                 text=True, timeout=30).stdout
            self.density = int(re.findall(r"\d+", raw)[-1]) / 160
        cut = picture.crop(tuple(mic))
        cx, cy, inner = cut.width / 2, cut.height / 2, (RING_INNER - 0.5) * self.density
        r, g, b = self.accent
        outside = 0
        for y in range(cut.height):
            for x in range(cut.width):
                p = cut.getpixel((x, y))
                if math.hypot(x + 0.5 - cx, y + 0.5 - cy) >= inner and abs(p[0] - r) + abs(p[1] - g) + abs(p[2] - b) < ACCENT_NEAR:
                    outside += 1
        return outside

    density = 0

    def record(self):
        """The screen, filmed by the emulator itself: screenshots are too slow to see a three-second pause."""
        return subprocess.Popen(["adb", "-s", base.adb_serial, "shell", "screenrecord", "--time-limit", str(FILMED),
                                 "/sdcard/ring.mp4"])

    def film(self, recording, mic):
        """The ring in the film: it rests, spikes, and after the words empties."""
        folder = Path(tempfile.mkdtemp(prefix="ring-film-", dir=self.home.parent))
        recording.wait(timeout=FILMED + 60)
        subprocess.run(["adb", "-s", base.adb_serial, "pull", "/sdcard/ring.mp4", str(folder / "ring.mp4")],
                       check=True, capture_output=True, timeout=120)
        if self.args.shots:
            shutil.copy(folder / "ring.mp4", Path(self.args.shots, "mic-speaker-ring.mp4"))
        subprocess.run(["ffmpeg", "-loglevel", "error", "-i", str(folder / "ring.mp4"), "-vf", f"fps={FPS}",
                        str(folder / "%04d.png")], check=True, timeout=300)
        # The film is letterboxed: the screen sits in the middle of it.
        width, height = screen().size
        frames = []
        for i, path in enumerate(sorted(folder.glob("*.png"))):
            picture = Image.open(path).convert("RGB")
            dx, dy = (picture.width - width) // 2, (picture.height - height) // 2
            picture = picture.crop((dx, dy, dx + width, dy + height))
            frames.append((i / FPS, self.split(picture, mic), picture))
        print("frames: " + " ".join(f"{t:.1f}s:{n}" for t, n, _ in frames), flush=True)
        opened = next((i for i, f in enumerate(frames) if f[1]), None)
        assert opened is not None, "no ring round the microphone while it listens"
        began = frames[opened][0]
        # (The microphone's own foot reaches past the dots' inner edge: that is what an empty ring leaves.)
        icon = min(f[1] for f in frames[opened:] if f[1])
        frames = [(t, n - icon if n > icon * 1.5 else 0, p) for t, n, p in frames]
        quiet = sorted(f[1] for f in frames if began + 0.5 < f[0] < began + COUGH_AT - 1 and f[1])
        assert quiet, "no frame of the quiet room"
        rest = quiet[len(quiet) // 2]
        loud = sorted((f for f in frames if f[1] > rest * 1.15), key=lambda f: f[1])
        assert loud, "the ring never spiked"
        self.shot("1-quiet", next(f for f in frames if f[0] > began + 1)[2])
        self.shot("2-mid", loud[len(loud) // 2][2])
        self.shot("3-max", loud[-1][2])
        # From the last full ring on: it only loses dots, until none is left.
        full = max(i for i, f in enumerate(frames) if f[1] >= rest * 0.9)
        after = frames[full:]
        empty = next((f for f in after if f[1] == 0), None)
        assert empty, "the ring never emptied"
        falling = [f for f in after if f[0] < empty[0] and f[1] < rest * 0.9]
        assert falling, "the ring vanished at once"
        # (Ink, not a time: a ring with spikes can be emptying and still hold more than the resting one.)
        print("countdown, ink left: " + " ".join(str(f[1]) for f in after if f[0] <= empty[0]), flush=True)
        self.shot("4-countdown", min(falling, key=lambda f: abs(f[1] - rest / 2))[2])

    def shot(self, name, picture=None):
        if self.args.shots:
            (picture or screen()).save(Path(self.args.shots, f"mic-speaker-{name}.png"))

    def shown(self, said):
        folder = self.home.parent
        (self.home / "voice-level").write_text("400")
        words = folder / "reply.txt"
        words.write_text("The plan is to ship the fix, and then to test it on both of the devices.")
        self.control(f"reply-text {words}")
        clip = folder / "reply.mp3"
        subprocess.run(["ffmpeg", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "anullsrc=r=24000:cl=mono",
                        "-t", "12", "-c:a", "libmp3lame", "-b:a", "32k", str(clip)], check=True, timeout=60)
        self.control(f"speech-file {clip}")
        idle = self.until("the microphone", self.mic, 30)
        self.shot("0-idle")
        self.device.mic(sound(said))
        recording = self.record()
        self.device.press(hq.MIC, False)
        self.until("the words sent", lambda: any(n.get("content-desc") != "chat.draft" and "word1" in (n.get("text") or "")
                                                  for n in base.nodes()) or "Preparing" in self.line()[0], 60)
        assert self.mic() == idle, "the button moved or changed size while listening"
        self.reply()
        self.levels()
        self.film(recording, idle)

    def reply(self):
        """The reply to what was sent: prepared for LATE seconds, then heard."""
        text = self.until("Preparing on the line", lambda: (l := self.line()[0]) and "Preparing" in l and l, 60)
        self.shot("5-preparing")
        assert "tap to stop" in text
        self.until("Speaking once it sounds", lambda: "Speaking" in self.line()[0], LATE + 8)
        self.shot("6-heard")

    def stopped(self):
        """Another question; its reply is stopped while it is prepared, and never sounds."""
        self.until("the first reply ends", lambda: hq.MIC in self.device.words(), 40)
        self.device.press(hq.MIC, False)
        # A list, because an XML node with no children counts as false.
        found = self.until("Preparing on the line", lambda: [n for n in base.nodes() if "Preparing" in (n.get("text") or "")], 60)
        self.shot("7-stopping")
        replay.tap(found[0])
        ends = time.monotonic() + LATE + 3
        while time.monotonic() < ends:
            text = self.line()[0]
            assert "Speaking" not in text and "Preparing" not in text, f"a stopped reply came back: {text}"
        self.shot("8-stopped")

    def sizes(self):
        """The ring with large text, unfolded and folded: the layout is checked by eye."""
        def adb(*args):
            return subprocess.run(["adb", "-s", base.adb_serial, "shell", *args], capture_output=True, text=True,
                                  check=True, timeout=30).stdout
        for name, size, font in (("unfolded-large", None, "1.3"), ("folded", "1080x2424", "1.0"),
                                 ("folded-large", "1080x2424", "1.3")):
            adb("settings", "put", "system", "font_scale", font)
            adb("wm", "size", size or "reset")
            time.sleep(4)
            before = self.until(f"the microphone, {name}", self.mic, 30)
            if not any(n.get("content-desc") == "Send what I said" for n in base.nodes()):
                self.device.press(hq.MIC, False)
            time.sleep(3)
            self.shot(f"9-{name}")
            assert self.mic() == before, f"the button changed while listening, {name}"
        adb("settings", "put", "system", "font_scale", "1.0")
        adb("wm", "size", "reset")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True, help="the lab APK")
    parser.add_argument("--serial", required=True, help="an emulator")
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(hq.ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default="")
    args = parser.parse_args()
    args.platform, args.device, args.hosted_voice = "android", None, True
    if args.shots:
        Path(args.shots).mkdir(parents=True, exist_ok=True)
    barge.send_journey.base.adb_serial = args.serial
    source = (hq.ROOT / "android/app/src/main/java/com/canticode/jevons/PadViews.java").read_text()
    accent = int(re.search(r"\bACCENT = (?:0x([0-9a-fA-F]{8}))", source).group(1)[2:], 16)
    folder = Path(tempfile.mkdtemp(prefix="jevons-mic-speaker-"))
    device = hq.Android(args, folder)
    run = Shown(device, args, folder, "relayed")
    run.accent = (accent >> 16 & 255, accent >> 8 & 255, accent & 255)
    try:
        run.shown(barge.speech(QUESTION))
        run.stopped()
        run.sizes()
    except AssertionError:
        run.shot("failed")
        print(barge.voice_log(run.home.parent)[-3000:], flush=True)
        raise
    finally:
        run.stop()
    print("PASS mic and speaker", flush=True)


if __name__ == "__main__":
    main()
