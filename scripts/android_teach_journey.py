# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: "Hey Jevons" in your voice, from the first take to the counts, and the check in use.

Needs the device's own recogniser and its own voices. It runs on a private emulator or a lab
device reserved with spyder, never the owner's. No sound is made anywhere: a lab build's
microphone for takes is a file (files/lab-take.pcm), the always-open microphone's is another
(files/lab-wake.pcm), and what is "said" into them is speech `say` wrote to a file on the Mac.
One Mac voice stands in for the person, at a spread of speeds and loudness, with noise for the
noisy places.

    record   the first sitting is recorded through the screen opened from Hands-free:
             the phrase near and far, each near-miss, a minute of talk; each line shows its count
    test     "Check how well it works" plays the recordings to the device's recogniser, learns
             the voice on the device, and shows both rules' counts; they are printed. No sound
             is left on the device after it
    check    (when the counts pass) the check is switched on: the phrase in the same voice
             still brings the app forward from behind, and what it turns away is counted
    later    another place is recorded and checked again, adding to what was learned
    forget   "Start again" forgets the numbers and the check

Needs the lab APK built with LAB_ORIGIN http://127.0.0.1:PORT and the lab backend (bin/jevons):
    make android-teach-journey ANDROID_SERIAL=<the emulator or reserved lab device>

For a physical device, export SPYDER_OWNER with the reservation holder's name.

It records at the speed of speech: about ten minutes in all. --takes N records N a line
instead, with at least eight per positive line (three fit and five held out)
and at most five per near-miss. The minute of talk and Check's real-time playback
cannot be shortened without changing the input to the recogniser.
"""

import argparse
import array
import functools
import importlib.util
import os
import random
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

import uiautomator2

ROOT = Path(__file__).resolve().parents[1]
# The owner's own devices are never driven.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
RATE = 16000
OWNER_VOICE = "Daniel"
FIRST = [
    # (what the line says, loudness, noise)
    ("Phone within reach", 1.0, 0),
    ("Phone across the room", 0.3, 0),
]
LATER = ("In the car", 0.8, 500)
NEAR = ["Hey Kevin's", "Hey Devon", "Hey Bevans", "they jevons"]
SCREEN = "“Hey Jevons” in your voice"
VERDICT = "~^(On these recordings,|Not ready to switch on)"
ACTIVE = "~^(Getting ready…|Listening to recording |Learning your voice…|Counting…)"
TALK = ("The weather tomorrow looks fine for a long walk by the river. I think we should move the "
        "meeting to Thursday afternoon. Could you pass me the salt and the pepper please. Seven of "
        "the eleven tests passed before the build broke again. Remind me to call Kevin about the "
        "Devon trip next week. Heavens, that is a clever answer to an old question. The train "
        "leaves at a quarter past nine from platform four. We need eggs, bread, coffee and a "
        "lemon. Have you seen where I left my keys this morning. ")
COUNT = re.compile(r": (\d+) of (\d+)$")
RESULT = re.compile(r": (\d+) of (\d+) now, (\d+) of \2 with your voice check")


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
rng = random.Random(19)


@functools.cache
def spoken(words, voice, rate, folder):
    """The words as 16 kHz 16-bit mono samples. Nothing is played: `say -o` writes a file."""
    aiff, wav = folder / "say.aiff", folder / "say.wav"
    subprocess.run(["say", "-v", voice, "-r", str(rate), "-o", str(aiff), words], check=True)
    subprocess.run(["afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", str(aiff), str(wav)], check=True)
    data = wav.read_bytes()
    samples = array.array("h")
    samples.frombytes(data[data.index(b"data") + 8:][: (len(data) - data.index(b"data") - 8) // 2 * 2])
    return samples


def placed(samples, gain, noise):
    """As a place makes it: quieter from across the room, with the room's noise under it."""
    return array.array("h", (max(-32768, min(32767, int(s * gain + (rng.gauss(0, noise) if noise else 0))))
                             for s in samples))


def quiet(seconds, noise=0):
    return array.array("h", (int(rng.gauss(0, noise)) if noise else 0 for _ in range(int(seconds * RATE))))


def takes(words, count, gain, noise, folder):
    """The words said `count` times with a pause between, each at its own speed."""
    out = quiet(1.0, noise)
    for i in range(count):
        out += placed(spoken(words, OWNER_VOICE, 150 + (i * 37 + len(words) * 11) % 70, folder), gain, noise)
        out += quiet(1.7, noise)
    return out


def put(samples, name, folder):
    """The lab microphone called `name` hears the samples once."""
    local = folder / (name + ".pcm")
    local.write_bytes(samples.tobytes())
    remote = f"/data/local/tmp/jevons-{folder.name}-{name}.pcm"
    try:
        base.adb("push", str(local), remote, timeout=120)
        base.shell("run-as", base.PACKAGE, "sh", "-c",
                   f"'cp {remote} files/{name}.pcm.tmp && mv files/{name}.pcm.tmp files/{name}.pcm'")
    finally:
        base.shell("rm", "-f", remote)


def words_of(node):
    return (node.get("text") or "") or (node.get("content-desc") or "")


def containing(fragment):
    """The node with these words in it; with a leading "=", the node that says exactly
    them; with a leading "~", the node they match as a pattern."""
    def found(nodes):
        if fragment.startswith("="):
            return next((n for n in nodes if words_of(n) == fragment[1:]), None)
        if fragment.startswith("~"):
            return next((n for n in nodes if re.search(fragment[1:], words_of(n))), None)
        return next((n for n in nodes if fragment in words_of(n)), None)
    return found


@functools.cache
def screen_height():
    return int(base.shell("wm", "size").strip().rsplit("x", 1)[1])


def on_screen(node, lower=0.83):
    height = screen_height()
    return node is not None and height * 0.18 < base.center(node)[1] < height * lower


def recording_controls(label, progress):
    """Inspect one dump without scrolling a missing control back into view."""
    midway = base.nodes()
    status, stop = progress(midway), containing("=Stop")(midway)
    for name, node in (("progress", status), ("Stop", stop)):
        assert on_screen(node), (
            f"{label} {name} off screen: {node.get('bounds') if node is not None else 'missing'}"
            f" (height {screen_height()})")
    return status


def reach(fragment, timeout=65, lower=0.83):
    """The node with these words, scrolled to where it can be tapped."""
    height = screen_height()
    deadline = time.monotonic() + timeout
    seen = []
    direction = 1
    stuck = 0
    last = None
    while time.monotonic() < deadline:
        seen = base.nodes()
        node = containing(fragment)(seen)
        if node is not None:
            if on_screen(node, lower):
                # A live dump can catch the row still moving after a swipe.
                time.sleep(0.2)
                settled = containing(fragment)(base.nodes())
                if settled is not None and base.center(settled) == base.center(node):
                    return settled
                continue
            direction = 1 if base.center(node)[1] >= height * lower else -1
        texts = base.visible_text(seen)
        stuck = stuck + 1 if texts == last else 0
        last = texts
        if node is None and stuck >= 2:
            direction, stuck = -direction, 0
        mid = height // 2
        base.shell("input", "swipe", "300", str(mid + direction * height // 8), "300", str(mid - direction * height // 8), "550")
        time.sleep(0.5)
    raise AssertionError(f"“{fragment}” was not found on the screen; on screen: {base.visible_text(seen)}")


def tap(fragment, lower=0.83):
    x, y = base.center(reach(fragment, lower=lower))
    base.shell("input", "tap", str(x), str(y))



def teaching(nodes):
    # Navigation stays in place when the first section is off screen.
    return next((n for n in nodes if n.get("content-desc") == "teach.done" or words_of(n) == SCREEN
                 or (n.get("content-desc") or "").startswith("teach.record.")), None)


def open_teach():
    """From the chat or the open Hands-free section, go to the voice check."""
    base.shell("am", "start", "-n", base.ACTIVITY)
    time.sleep(3)
    nodes = base.nodes()
    if teaching(nodes) is not None:
        return
    row = containing("~^(Teach it your voice|Your voice check)")
    if row(nodes) is None:
        if containing("=Hands-free")(nodes) is None:
            node = base.wait_for("Settings", lambda ns: base.with_description(ns, "Settings"))
            base.shell("input", "tap", *map(str, base.center(node)))
        node = base.wait_for("Hands-free", containing("=Hands-free"))
        base.shell("input", "tap", *map(str, base.center(node)))
    node = base.wait_for("the voice check", row)
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))
    base.wait_for("the screen", teaching)


def record_group(title, words, count, gain, noise, folder):
    """One sitting through the screen: Record, the takes said, its count shown."""
    # The room is there before the first word, as it is in a car: the place's sound is playing
    # when Record is tapped, and the takes follow it once the sitting is seen to be recording.
    samples = takes(words, count, gain, noise, folder)
    put(quiet(0.8, noise), "lab-take", folder)
    tap(title + ": ", lower=0.68)
    listening = containing("Listening. " + title + ": ")
    base.wait_for("recording " + title, listening, 20)
    put(samples, "lab-take", folder)
    # The microphone consumes one frame every 20 ms. Check the controls while
    # the count changes, without scrolling them back into view.
    time.sleep(len(samples) / RATE / 2)
    recording_controls(title, listening)
    row = base.wait_for(f"{title}: {count} takes", containing(f"{title}: {count} of "), len(samples) / RATE + 15)
    got, capacity = map(int, COUNT.search(words_of(row)).groups())
    if got < capacity:
        tap("=Stop")
        base.wait_for("the line stopped", containing(f"={title}: {got} of {capacity}"))
    print(f"  {title}: {got} takes", flush=True)


def phase_record(folder, count):
    for title, gain, noise in FIRST:
        record_group(title, "Hey Jevons", max(8, count) if count else 15, gain, noise, folder)
    for words in NEAR:
        record_group(f"“{words}”", words, min(count, 5) if count else 5, 0.9, 0, folder)
    # Normal talk, for the minute the screen asks: it stops by itself.
    seconds = 62
    talk = array.array("h")
    while len(talk) < seconds * RATE:
        talk += spoken(TALK, OWNER_VOICE, 175, folder)
    put(quiet(0.5), "lab-take", folder)
    tap("Normal talk: ", lower=0.68)
    base.wait_for("the talk recording", containing("Listening: "), 20)
    put(talk[: seconds * RATE], "lab-take", folder)
    time.sleep(seconds // 2)
    timer = recording_controls("Normal talk", containing("~^Listening: 0:[1-5]"))
    print("  timer and Stop visible:", words_of(timer), flush=True)
    base.wait_for("a minute of talk held", containing("Normal talk: 1:00"), seconds)
    print("  normal talk recorded", flush=True)


def sound_kept():
    """Every file the app holds that could be a recording: there must be none but the lab's own."""
    listed = base.shell("run-as", base.PACKAGE, "find", ".", "-type", "f")
    return [path for path in listed.splitlines()
            if path not in ("./files/lab-take.pcm", "./files/lab-wake.pcm")
            and (path.lower().endswith((".pcm", ".wav", ".m4a", ".mp3", ".pcm.tmp"))
                 or path.startswith(("./no_backup/voice-takes/", "./no_backup/voice-clips/")))]


def phase_test(folder, count, groups=2):
    put(quiet(0.5), "lab-take", folder)
    button = reach("Check how well it works", lower=0.68)
    assert button.get("enabled") == "true", "Check is disabled"
    start = time.monotonic()
    base.shell("input", "tap", *map(str, base.center(button)))
    base.wait_for("Check in progress", containing(ACTIVE), 30)
    def finished(nodes):
        problem = base.with_description(nodes, "teach.note")
        if problem is not None:
            raise AssertionError(words_of(problem))
        return containing("Check how well it works")(nodes)

    base.wait_for("Check finished", finished, 240)
    print(f"  Check took {time.monotonic() - start:.1f}s", flush=True)
    counts = []
    for label in ("Your “Hey Jevons” caught", "Near-misses ignored"):
        line = words_of(reach(label))
        print("  " + line, flush=True)
        match = RESULT.search(line)
        assert match, line
        counts.append(tuple(map(int, match.groups())))
    # The S24 has three local English voices. Don't silently lose synthesis.
    extra = containing("Other near-misses ignored")(base.nodes())
    if extra is None and base.shell("getprop", "ro.product.model").strip().startswith("SM-S921"):
        extra = reach("Other near-misses ignored")
    if extra is not None:
        line = words_of(extra)
        print("  " + line, flush=True)
        counts.append(tuple(map(int, RESULT.search(line).groups())))
    else:
        counts.append((0, 0, 0))
    (before, held, caught), (ignored, near, after), (other, synthetic, checked) = counts
    n = max(8, count) if count else 15
    assert held == groups * (n - (n + 1) // 3), "wrong held-out phrase count"
    assert near == len(NEAR) * ((min(count, 5) if count else 5) // 2), "wrong near-miss count"
    assert 0 < before <= held and 0 <= caught <= before, "deaf recogniser or impossible catches"
    assert 0 <= ignored <= after <= near and 0 <= other <= checked <= synthetic
    expected = (caught >= 10 and caught == before and after == near and after >= 4
                and (after > ignored or checked > other) and (other == synthetic or checked > other))
    verdict = words_of(reach(VERDICT))
    print("  " + verdict, flush=True)
    assert verdict.startswith("On these recordings,") == expected, "verdict disagrees with counts"
    switch = reach("Use my voice check")
    assert switch.get("enabled") == str(expected).lower() and switch.get("checked") == "false", switch.attrib
    kept = sound_kept()
    assert not kept, f"sound was left on the device: {kept}"
    print("  no recording is left on the device", flush=True)
    return expected


def logged(fragment):
    return base.adb("logcat", "-d", "--pid=" + base.shell("pidof", base.PACKAGE).strip(), "-s", "Jevons:*", check=False).count(fragment)


def phase_check(folder, passes):
    if not passes:
        tap("Use my voice check")
        switch = reach("Use my voice check")
        assert switch.get("checked") == "false" and switch.get("enabled") == "false", switch.attrib
        print("  failed counts stayed off after a tap", flush=True)
        return
    tap("Use my voice check")
    reach("No wake blocked yet.")
    base.home()
    # The phrase in the voice it was taught: the app comes forward.
    put(quiet(1.0) + spoken("Hey Jevons", OWNER_VOICE, 180, folder) + quiet(1.5), "lab-wake", folder)
    deadline = time.monotonic() + 40
    while time.monotonic() < deadline and not base.in_app():
        time.sleep(1)
    assert base.in_app(), "with the check on, the phrase no longer brought the app forward"
    assert logged("check: the phrase passed") >= 1, "the check was not asked"
    print("  the phrase passed the check and brought the app forward", flush=True)
    # The phrase as nobody says it. Whatever the recogniser and the check make of it, a wake
    # that is turned away is counted where the owner will see it.
    base.home()
    for voice in ("Whisper", "Zarvox", "Bubbles"):
        put(quiet(1.0) + spoken("Hey Jevons", voice, 180, folder) + quiet(1.5), "lab-wake", folder)
        time.sleep(9)
    rejected = logged("check: the phrase was rejected")
    put(quiet(0.5), "lab-wake", folder)
    time.sleep(2)
    open_teach()
    if rejected:
        reach("blocked")
        shown = words_of(containing("blocked")(base.nodes()))
        assert shown.startswith(f"{rejected} wake"), f"{rejected} wakes were turned away but the screen says: {shown}"
        print(f"  {rejected} odd-voiced wakes turned away, and the screen says: {shown}", flush=True)
    else:
        print("  no odd-voiced phrase was both heard by the rule and turned away by the check", flush=True)
    tap("Use my voice check")
    time.sleep(2)


def phase_later(folder, count):
    title, gain, noise = LATER
    record_group(title, "Hey Jevons", max(8, count) if count else 15, gain, noise, folder)
    phase_test(folder, count, groups=3)


def phase_forget(folder):
    tap("Start again…")
    tap("Forget it")
    reset = reach("Start again…")
    assert reset.get("enabled") == "false", "the app still has recordings or a model"
    reach("Phone within reach: 0 of ")
    print("  everything learned is forgotten", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="a reserved lab device, never the owner's")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--takes", type=int, default=0, help="record this many a group, for a quick pass")
    parser.add_argument("--keep", action="store_true", help="leave what was learned on the device at the end")
    args = parser.parse_args()
    if args.serial in OWNERS:
        raise SystemExit("Refusing to drive the owner's device")
    if args.takes and not 2 <= args.takes <= 15:
        parser.error("--takes must be between 2 and 15")
    base.adb_serial = args.serial
    scratch = tempfile.mkdtemp(prefix="jevons-teach-journey-")
    folder = Path(tempfile.mkdtemp(prefix="jevons-teach-audio-"))
    failures = []
    if args.serial.startswith("emulator-"):
        base.adb("install", "-r", args.apk, timeout=300)
    else:
        subprocess.run(["spyder", "install", args.serial, str(Path(args.apk).resolve()),
                        "--as", os.environ["SPYDER_OWNER"]], check=True, timeout=300)
    # The shell dumper waits for an idle second. The talk timer ticks every
    # second, so a failed dump can leave the pre-tap XML on disk indefinitely.
    server = f"/data/local/tmp/{folder.name}.jar"
    os.environ["U2_APK_PATH"] = server
    device = None
    lab = None
    try:
        base.adb("push", str(Path(uiautomator2.__file__).parent / "assets/u2.apk"), server)
        device = uiautomator2.connect(args.serial)

        def current_nodes():
            xml = device.dump_hierarchy(root_in_active=True)
            return list(base.ET.fromstring(xml).iter("node"))

        base.nodes = current_nodes
        lab, host_port, code = base.start_lab(args.lab, scratch)
        base.clear_for_pairing()
        base.shell("run-as", base.PACKAGE, "sh", "-c",
                   "'mkdir -p no_backup/voice-clips no_backup/voice-takes cache && "
                   "touch no_backup/voice-clips/old.wav no_backup/voice-takes/old.pcm cache/take-spoken.wav'")
        base.shell("appops", "set", base.PACKAGE, "SYSTEM_ALERT_WINDOW", "allow")
        # Both lab microphones are files from the first moment.
        base.shell("run-as", base.PACKAGE, "sh", "-c", "'mkdir -p files && touch files/lab-wake files/lab-take'")
        base.adb("reverse", f"tcp:{args.port}", f"tcp:{host_port}")
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.shell("wm", "dismiss-keyguard")
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
        base.expect_chat("after pairing", base.PAIRING_TIMEOUT)
        assert not sound_kept(), "legacy audio survived startup"
        open_teach()
        passes = False
        phases = [("record", lambda: phase_record(folder, args.takes)), ("test", None),
                  ("check", None), ("later", lambda: phase_later(folder, args.takes))]
        if not args.keep:
            phases.append(("forget", lambda: phase_forget(folder)))
        for name, run in phases:
            try:
                if name == "test":
                    passes = phase_test(folder, args.takes)
                elif name == "check":
                    phase_check(folder, passes)
                else:
                    run()
                print("PASS", name, flush=True)
            except AssertionError as failed:
                print("FAIL", name, "-", failed, flush=True)
                # What the app said of it, for whoever reads the failure.
                said = base.adb("logcat", "-d", "-s", "Jevons:V", check=False, timeout=120)
                print("\n".join("    " + line[:400] for line in said.splitlines()[-80:]), flush=True)
                failures.append(name)
                if name in ("record", "test"):
                    break
                open_teach()
    finally:
        if device is not None:
            device.stop_uiautomator()
        base.shell("rm", "-f", server)
        base.adb("reverse", "--remove", f"tcp:{args.port}", check=False)
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-take.pcm", "files/lab-wake.pcm",
                   "files/lab-take.pcm.tmp", "files/lab-wake.pcm.tmp")
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
        shutil.rmtree(folder, ignore_errors=True)
    if failures:
        raise SystemExit("Teach journey failed: " + ", ".join(failures))
    print("Teach journey passed")


if __name__ == "__main__":
    main()
