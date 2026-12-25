# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: hands-free sends no sound until someone speaks, and then loses none of it (🎯T1519).

On a private emulator or a simulator made here, with the lab's own recogniser (`jevons lab
--record-voice`), which keeps every byte a device sends and when it came. The app's microphone is a
file: a room, a car or a soft voice, with a sentence spoken by macOS `say` into a file. Nothing plays
aloud, no microphone is open, no key is used and nothing leaves this Mac.

Each case holds the microphone button for hands-free and reads what the recogniser was sent:
- nothing at all while nobody speaks (two minutes, in the first case), with "Listening" on screen;
- then one unbroken piece of the microphone's own sound, from at least LEAD before the sentence to
  after its end, whatever the noise and however soft the voice, straight from the first moment too;
- the message is sent 3 s after the last word, and the next turn of the same hands-free waits again;
- a knock opens a stream that closes again, and the sentence after it is whole;
- rumble and rustles (a car): the second connection they open stays open, and the next turn connects
  at once and sends everything, as it always has: one connection more than that, and only once;
- a tap, not held, streams from the first moment, as it always has.
--before runs the same sounds with the module as it was (no wait), for the comparison.

Run: make android-handsfree-quiet-lab, make ios-handsfree-quiet-lab
"""

import argparse
import json
import math
import os
import random
import re
import shutil
import struct
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

import android_voice_direct_journey as direct
from android_composer_journey import bundle

ROOT = Path(__file__).resolve().parents[1]
base, replay = direct.base, direct.replay
RATE, FRAME = 16000, 3200
BYTES = 2 * RATE
MIC = "Talk; hold for hands-free"
SEND = "Send what I said"
SENTENCE = "Please check the weather in Melbourne tomorrow morning."
# The sound before the sentence that must be there (a second is kept; a frame's rounding is not).
LEAD = 0.8
WAITS = "wait = if wait then true else nil,"
DEFAULT = 'then "network" else "device"'


def samples(pcm):
    return struct.unpack(f"<{len(pcm) // 2}h", pcm)


def rms(values):
    return math.sqrt(sum(v * v for v in values) / max(1, len(values)))


def speech():
    """The sentence without the silence `say` puts around it, as samples of RMS 1."""
    with tempfile.TemporaryDirectory() as folder:
        said = samples(direct.spoken(SENTENCE, folder))
    loud = [i for i in range(0, len(said), 160) if rms(said[i:i + 160]) > 60]
    said = said[loud[0]:loud[-1] + 160]
    level = rms(said)
    return [v / level for v in said]


def clip(said, at, hiss, voice, road=0.0, knock=None, rustle=0.0):
    """at seconds of a room (hiss and road are levels), then the sentence at the level voice."""
    rnd = random.Random(5)
    n = int(at * RATE)
    total = n + len(said) + 8 * RATE
    out, low, slow = [], 0.0, 0.0
    for i in range(total):
        x = hiss * rnd.gauss(0, 1)
        if road:  # (a road: most of it low, some of it as high as a voice, rising and falling slowly)
            low = 0.985 * low + 0.17 * rnd.gauss(0, 1)
            slow = 1 + 0.25 * math.sin(i / RATE)
            x += road * slow * (0.9 * low + 0.25 * rnd.gauss(0, 1))
        if n <= i < n + len(said):
            x += voice * said[i - n]
        if rustle:  # (cloth on the microphone, every 7 s)
            x += rustle * math.exp(-12 * ((i / RATE) % 7)) * rnd.gauss(0, 1)
        if knock is not None and 0 <= i / RATE - knock < 0.15:
            x += 4000 * rnd.gauss(0, 1) * math.exp(-(i / RATE - knock) * 12)
        out.append(max(-32768, min(32767, round(x))))
    return struct.pack(f"<{total}h", *out)


class Case:
    def __init__(self, name, at, hiss, voice, turns=1, tap=False, **more):
        self.name, self.at, self.turns, self.tap = name, at, turns, tap
        self.hiss, self.voice, self.more = hiss, voice, more

    def make(self, said):
        self.pcm = clip(said, self.at, self.hiss, self.voice, **self.more)
        self.end = self.at + len(said) / RATE
        noise = rms(samples(self.pcm)[RATE:max(2, int(self.at) - 1) * RATE]) if self.at > 3 else self.hiss
        self.level = max(1.7 * noise, 0.25 * self.voice, 1.05 * self.more.get("rustle", 0))  # (a rustle is no word)


def groups(long):
    """Cases by route, at most three direct keys to a lab (the service's cap within a key's
    life); a noise that opens a stream takes one too."""
    return {
        "direct": [Case("silence", long, 12, 1500), Case("two turns", 5, 12, 1500, turns=2)],
        "direct noise": [Case("car", 10, 20, 900, road=500.0), Case("quiet voice", 6, 12, 80)],
        "direct knock": [Case("knock", 12, 12, 1500, knock=4), Case("at once", 0, 12, 1500)],
        "direct car": [Case("rustles", 19, 0, 2200, turns=2, road=500.0, rustle=1800.0)],
        "relayed car": [Case("rustles", 19, 0, 2200, turns=2, road=500.0, rustle=1800.0)],
        "direct slow": [Case("slow link", 5, 12, 1500, turns=2)],
        "relayed": [Case("silence", 15, 12, 1500, turns=2), Case("knock", 12, 12, 1500, knock=4), Case("at once", 0, 12, 1500),
                    Case("tap", 3, 12, 1500, tap=True)],
        "before car": [Case("rustles", 19, 0, 2200, turns=2, road=500.0, rustle=1800.0)],
        "before": [Case("car", 10, 20, 900, road=500.0), Case("quiet voice", 6, 12, 80), Case("at once", 0, 12, 1500)],
    }


def pad_voice_log(folder):
    """What the voice module logged on an Android device, oldest first: for a failure's report."""
    import importlib.util
    spec = importlib.util.spec_from_file_location("send", ROOT / "scripts" / "android_send_journey.py")
    send = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(send)
    send.base.adb_serial = base.adb_serial
    out = []
    for (line,) in send.query(send.pull_bytes(send.DEVICE_DB, Path(folder) / "device"), "SELECT line FROM pad_log ORDER BY pk"):
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        summary = str(entry.get("summary") or entry.get("message") or "")
        if summary.startswith(("voice:", "turn:", "hands-free")) or entry.get("kind") in ("client.voice", "client.turn"):
            out.append(f"{entry.get('at') or entry.get('time') or ''} {summary} {json.dumps(entry.get('detail') or {})}")
    return "\n".join(out)


class Android:
    name = "android"

    def __init__(self, args, folder):
        self.args, self.folder = args, folder
        base.adb_serial = args.serial
        if not (args.serial or "").startswith("emulator-"):
            raise SystemExit("--serial names an emulator, never the owner's device")
        base.adb("install", "-r", args.app, timeout=180)

    device_port = property(lambda self: self.args.port)

    def pair(self, port, code):
        base.pair(self.args.port, port, code)
        base.shell("pm", "grant", base.PACKAGE, "android.permission.RECORD_AUDIO")

    def mic(self, pcm):
        direct.push_mic(pcm, self.folder)

    def words(self):
        return [w for n in base.nodes() for w in (n.get("text"), n.get("content-desc")) if w]

    def press(self, label, held):
        node = base.wait_for(label, lambda f: base.with_description(f, label))
        (replay.long_press if held else replay.tap)(node)

    def shot(self, path):
        replay.shot(path.parent, path.stem)

    def log(self):
        return replay.logcat()

    def close(self):
        pass


class IOS:
    name = "ios"
    device_port = None

    def __init__(self, args, folder):
        import ios_composer_journey as ios
        self.app = ios.APP
        self.j = ios.Journey(args, folder)
        self.j.boot()
        subprocess.run(["spyder", "reserve", self.j.udid, "--as", "handsfree-quiet", "--ttl", "900"], check=False)

    def pair(self, port, code):
        self.j.simctl("terminate", self.j.udid, self.app, check=False)
        self.j.simctl("uninstall", self.j.udid, self.app)
        self.j.simctl("install", self.j.udid, self.j.args.app)
        env = {**os.environ, "SIMCTL_CHILD_LAB_PORT": str(port), "SIMCTL_CHILD_JEVONS_PAIRING_CODE": code}
        self.j.simctl("launch", self.j.udid, self.app, env=env)
        self.j.ready()

    def mic(self, pcm):
        home = Path(self.j.simctl("get_app_container", self.j.udid, self.app, "data").stdout.strip())
        (home / "Library/Application Support/lab-mic.pcm").write_bytes(pcm)

    def words(self):
        return [w for e in self.j.elements() for w in self.j.words(e)]

    def press(self, label, held):
        node = self.j.until(label, lambda: next((e for e in self.j.elements() if label in self.j.words(e)), None))
        if not held:
            return self.j.tap(node)
        r = node.get("rect") or node["coordinates"]
        self.j.cli("io", "longpress", f"{int(r['x'] + r['width'] / 2)},{int(r['y'] + r['height'] / 2)}", "--duration", "900")

    def shot(self, path):
        self.j.simctl("io", self.j.udid, "screenshot", str(path))

    def log(self):
        return self.j.simctl("spawn", self.j.udid, "log", "show", "--style", "compact", "--last", "30m", "--predicate",
                             'processImagePath ENDSWITH "/Jevons" AND eventMessage CONTAINS "hands-free"').stdout

    def close(self):
        if self.j.udid:
            subprocess.run(["spyder", "release", self.j.udid, "--as", "handsfree-quiet"], check=False)
        self.j.close()


class Stream:
    def __init__(self, path):
        self.name = path.stem
        self.direct = path.stem.endswith("direct")
        lines = [json.loads(line) for line in path.read_text().splitlines()]
        self.finished = "finished" in lines
        self.came = [line for line in lines if line != "finished"]
        self.pcm = path.with_suffix(".pcm").read_bytes()

    def lies(self, sound):
        """Where in the microphone's sound (then silence) this stream is, in bytes: one unbroken piece of it."""
        whole = sound + bytes(max(0, len(self.pcm)))
        at = whole.find(self.pcm)
        while at >= 0 and at % FRAME:
            at = whole.find(self.pcm, at + 1)
        assert at >= 0, f"{self.name}: {len(self.pcm)} bytes that are not one unbroken piece of the microphone's sound"
        return at

    def late(self, start, second):
        """How long after it was spoken a moment of the sound came, beyond this stream's own steady delay."""
        delays = [ms - (start + upto) / (BYTES / 1000) for ms, upto in self.came]
        at = next(i for i, (_, upto) in enumerate(self.came) if start + upto >= second * BYTES)
        return delays[at] - min(delays[at:])


class Run:
    def __init__(self, device, args, folder, group):
        self.device, self.args, self.group = device, args, group
        self.home = Path(tempfile.mkdtemp(prefix=group.replace(" ", "-") + "-", dir=folder))
        flags = ["--record-voice"] + (["--relay-voice"] if group.startswith("relayed") else []) \
            + (["--slow-voice", "1s"] if group == "direct slow" else [])
        if device.device_port:
            flags += ["--device-port", str(device.device_port)]
        self.lab, self.port, code = direct.start_lab(args.lab, self.home, flags)
        self.home /= "home"
        try:
            device.pair(self.port, code)
            self.publish(code)
        except BaseException:
            self.stop()
            raise

    def stop(self):
        self.lab.terminate()
        self.lab.wait()

    def publish(self, code):
        """The modules of this checkout with Soniox as the choice nobody has made yet; --before without the wait."""
        def voice(source):
            assert source.count(DEFAULT) == 1 and source.count(WAITS) == 1, "voice.luau no longer holds the marks"
            source = source.replace(DEFAULT, 'then "network" else "hosted"')
            return source.replace(WAITS, "") if self.group.startswith("before") else source
        made = self.home / "journey-bundle.json"
        made.write_text(json.dumps(bundle(code, voice=voice)))
        made.chmod(0o600)
        old = self.state()["served"]
        self.lab.stdin.write(f"publish-file {made}\n")
        self.lab.stdin.flush()
        self.until("the app runs the bundle", lambda: self.state()["served"] != old and self.state()["running"] == self.state()["served"])

    def state(self):
        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/lab/bundle-state", timeout=10) as reply:
            return json.load(reply)

    def until(self, what, holds, timeout=40.0):
        deadline = time.monotonic() + timeout
        while True:
            value = holds()
            if value:
                return value
            assert time.monotonic() < deadline, f"{what}: not within {timeout:.0f} s; on screen {self.device.words()}"
            time.sleep(0.2)

    def streams(self):
        found = sorted(self.home.glob("hearing-*.json"), key=lambda p: int(p.stem.split("-")[1]))
        return [Stream(p) for p in found]

    def case(self, case):
        (self.home / "voice-level").write_text(f"{case.level:.0f}")
        seen = len(self.streams())
        self.device.mic(case.pcm)
        self.device.press(MIC, not case.tap)
        began = time.monotonic()
        if case.at:
            self.until("Listening on screen", lambda: any("Listening" in w for w in self.device.words()), 20)
        else:  # (the words are on screen before a reading of it can be)
            self.until("sound is sent", lambda: len(self.streams()) > seen, 20)
        if case.turns == 1:
            time.sleep(1)
            self.device.mic(bytes(FRAME))  # (the file is read as a listen starts: the next one hears nothing)
        shown = 0
        waits = not case.tap and not self.group.startswith("before")
        quiet = case.at - 3 if waits and "knock" not in case.more and "road" not in case.more else 0
        while time.monotonic() - began < quiet:
            assert any("Listening" in w for w in self.device.words()), "the screen does not say it is listening"
            assert len(self.streams()) == seen, "sound was sent while nobody spoke"
            shown += 1
            time.sleep(min(5, max(0, quiet - (time.monotonic() - began))))
        if self.args.shots:
            self.device.shot(Path(self.args.shots, f"{self.device.name}-{self.group}-{case.name}.png".replace(" ", "-")))
        done = lambda: [s for s in self.streams()[seen:] if s.finished]
        self.until("the turn is sent", lambda: len(done()) >= case.turns, case.turns * (case.end + 25))
        got = self.streams()[seen:]
        if self.group.startswith("before") or "rustle" in case.more:  # (ending silence it has streamed says voice is off for a while: a lab for each case)
            return self.judge(case, got, shown)
        if not case.tap:
            self.device.press(SEND, True)  # (listening again: held, it ends hands-free)
        self.until("the microphone is off", lambda: MIC in self.device.words(), 20)
        return self.judge(case, got, shown)

    def judge(self, case, got, shown):
        wanted = not self.group.startswith("relayed")
        assert all(s.direct == wanted for s in got), f"{case.name}: by another route: {[s.name for s in got]}"
        whole = [s for s in got if s.finished][:case.turns]
        got = got[:got.index(whole[-1]) + 1]  # (not the listen after)
        rows = []
        for s in whole:
            start = s.lies(case.pcm)
            ends = start + len(s.pcm)
            assert ends >= case.end * BYTES, f"{case.name}: the sentence's end was not sent"
            if case.tap or self.group.startswith("before"):
                assert start == 0, f"{case.name}: the first {start / BYTES:.1f} s was not sent"
            else:
                assert start <= max(0, case.at - LEAD) * BYTES, f"{case.name}: sent only from {start / BYTES:.2f} s; the sentence began at {case.at}"
            rows.append({"from_s": round(start / BYTES, 2), "bytes": len(s.pcm), "first_word_late_ms": round(s.late(start, case.at + 0.5))})
        others = [s for s in got if not s.finished]
        if "knock" in case.more and not self.group.startswith("before"):
            assert others, "the knock opened nothing: this is not the case being tested"
        for s in others:
            s.lies(case.pcm)
        if "rustle" in case.more and not self.group.startswith("before"):
            assert len(others) == 1 and len(got) == case.turns + 1, f"{case.name}: not one connection more than turns: {[s.name for s in got]}"
            assert rows[1]["from_s"] == 0, "the next turn in a noisy room did not connect at once"
        if "road" not in case.more and "knock" not in case.more:
            assert not others, f"{case.name}: streams for nothing: {[(s.name, len(s.pcm)) for s in others]}"
        out = {"sentence_at_s": case.at, "connections": len(got), "turns": rows, "looks": shown, "sent_for_noise_bytes": sum(len(s.pcm) for s in others)}
        print(f"PASS {self.device.name} {self.group}: {case.name} {json.dumps(out)}", flush=True)
        return out


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--platform", choices=("android", "ios"), required=True)
    parser.add_argument("--app", required=True, help="the lab APK, or the app made by make -C ios sim-lab")
    parser.add_argument("--serial", help="android: an emulator")
    parser.add_argument("--port", type=int, help="android: the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--device", default="iPhone 17", help="ios: the kind of simulator")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    parser.add_argument("--long", type=float, default=120, help="seconds of silence in the first case")
    parser.add_argument("--groups", default="direct,direct noise,direct knock,direct car,direct slow,relayed,relayed car")
    parser.add_argument("--before", action="store_true", help="also the module as it was, for the comparison")
    parser.add_argument("--shots", default="", help="a folder for pictures of the screen")
    args = parser.parse_args()
    if args.shots:
        Path(args.shots).mkdir(parents=True, exist_ok=True)
    folder = Path(tempfile.mkdtemp(prefix="jevons-handsfree-quiet-"))
    said = speech()
    device, failed = None, []
    try:
        device = {"android": Android, "ios": IOS}[args.platform](args, folder)
        made = groups(args.long)
        runs = [(name, made[name]) for name in args.groups.split(",") if name]
        if args.before:
            runs += [(name, [case]) for name in ("before", "before car") for case in made[name]]
        for name, cases in runs:
            for case in cases:
                case.make(said)
            run = Run(device, args, folder, name)
            try:
                for case in cases:
                    run.case(case)
                said_ms = re.findall(r"first_words_ms=(\d+)", (run.home.parent / "lab.err").read_text())
                print(f"  first words, ms from the voice (before: from the start of listening): {said_ms}", flush=True)
            except AssertionError as problem:
                failed.append(name)
                print(f"FAIL {device.name} {name}: {problem}", flush=True)
                device.shot(Path(args.shots or folder.parent, f"{device.name}-handsfree-failure.png"))
                print((run.home.parent / "lab.err").read_text()[-1500:], flush=True)
                if device.name == "android":
                    print("  pad log:\n" + pad_voice_log(run.home.parent)[-6000:], flush=True)
            finally:
                run.stop()
        print("\n".join("  host log: " + line[-150:] for line in device.log().splitlines() if "hands-free" in line)[:4000], flush=True)
    finally:
        if device is not None:
            device.close()
        shutil.rmtree(folder, ignore_errors=True)
    if failed:
        raise SystemExit("failed: " + ", ".join(failed))


if __name__ == "__main__":
    main()
