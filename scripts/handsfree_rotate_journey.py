# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: turning the phone, or folding it, while the microphone is open is not seen by the dictation.

Android rebuilds the activity for a change of configuration (rotation, fold, window size, light or
dark). That is the host's own doing. Reported to the module as the app leaving the foreground, it
ended a dictation; and the draft getting its caret back in the rebuilt window was read as the
owner reaching in to edit, which paused hands-free (the Fold, 2026-12-23 07:25).

On a private emulator of a folding phone, with the lab's own recogniser and a file for a
microphone (nothing plays aloud, no microphone is open):
- tap: a dictation begun by a tap is turned mid-sentence. One stream holds the whole sentence,
  through the turn, and it is sent; nothing says the app left the foreground.
- caret: words dictated into a draft that already holds some (an edit of it, so it is not sent), with
  the phone turned, folded and unfolded in the middle of the sentence: the caret is at the end of the
  words being said after every change, and at the end of all of them when it is done. (It was left where
  it was when the window was rebuilt, and new words went in after it.)
- hands-free: the caret is put in the draft, hands-free is held on, and the phone is turned back,
  then folded and unfolded, before anyone speaks. Hands-free is never paused, the sentence spoken
  afterwards is heard whole and sent. Each change is seen to reach the app: the host says it
  rebuilt its window, or the window changed size.

Run: make android-handsfree-rotate-lab
"""

import argparse
import re
import shutil
import tempfile
import time
from pathlib import Path

import handsfree_quiet_journey as quiet
from android_early_tap import composer

REBUILT = "configuration changed: the window is rebuilt"
# turn.luau's FOCUS_CLAIM is 3 s: a caret wrongly reported pauses hands-free that long after.
CLAIM = 6
# Long enough that the turn lands in the middle of it, however slowly the emulator turns.
LONG = " ".join(["Please check the weather in Melbourne tomorrow morning. Then tell me whether the build on the Mac went green."] * 8)
BROKEN = r"left the foreground|hands-free paused|Hands-free off|editing the draft"


def draft():
    """The draft's attributes (an element with no children is false to Python: a dict is not)."""
    node = composer(quiet.base.nodes())
    return None if node is None else dict(node.attrib)


def caret():
    """Where the platform says the caret is in the field with the keyboard: (start, end) in UTF-16 units."""
    found = re.search(r"mCursorSelStart=(-?\d+) mCursorSelEnd=(-?\d+)", quiet.base.shell("dumpsys input_method | grep -m1 mCursorSelStart"))
    return (int(found.group(1)), int(found.group(2))) if found else None


def draft_words():
    """What the draft holds, as the words of it."""
    return ((draft() or {}).get("text") or "").split()


def lab_words(stream, level, seconds=0.0):
    """The words the lab's recogniser has answered for the sound this stream was sent, less its last
    `seconds` of it: one for every 25 pieces of 20 ms louder than the level (labhearing.go). The
    draft shows them a moment after the lab has said them, so what is a few seconds old is surely in it."""
    data = quiet.samples(stream.pcm[:max(0, len(stream.pcm) - int(seconds * quiet.BYTES))])
    unit = quiet.RATE // 50
    return sum(1 for i in range(0, len(data) - unit + 1, unit) if quiet.rms(data[i:i + unit]) > level) // 25


def dictated(count):
    """The draft after the word typed in it and `count` words dictated after it."""
    return " ".join(["Note"] + [f"word{i}" for i in range(1, count + 1)])


# How far behind the lab the draft may be, in seconds of sound, before the caret must be in it.
BEHIND = 5.0


def follows(what, run, seen, level):
    """The caret is at the end of the words, which keep coming: past every word that was said a few
    seconds ago, whatever the window has been through since. (The platform's own report of the text lags
    too far behind a sentence being said to read the draft by; the caret it gives is the field's.)"""
    time.sleep(6)  # (long enough that a caret left behind at the change is words behind)
    stream = run.streams()[seen:][-1]
    floor = len(dictated(lab_words(stream, level, BEHIND)))
    at = caret()
    assert at is not None and at[0] == at[1], f"{what}: no caret in the draft ({at})"
    assert at[0] >= floor, f"{what}: the caret is at {at[0]}, behind where the words were {BEHIND:.0f} s ago ({floor}): it was left where it was"
    print(f"{what}: caret at {at[0]}, past the {floor} characters said {BEHIND:.0f} s ago", flush=True)


def rebuilds(device):
    return device.log().count(REBUILT)


def window():
    root = quiet.base.nodes()
    return root[0].get("bounds") if root else None


def change(run, device, what, *command, strict=True):
    """One change of configuration, seen to reach the app: Android rebuilds the window, or
    (as this emulator does on unfolding) resizes the one it has. With strict=False, an unfolding the
    window shows no sign of (it was already as wide as it gets, with a sentence being said and the
    keyboard up) is taken as made once the device says it is in that state."""
    before, was = rebuilds(device), window()
    quiet.base.shell(*command)
    if not strict and command[:3] == ("cmd", "device_state", "state"):
        run.until(f"the device is {command[3]} ({what})", lambda: f"identifier={command[3]}," in quiet.base.shell("cmd", "device_state", "state"), 20)
        time.sleep(3)
        print(f"{what}: device state {command[3]}, window {'rebuilt' if rebuilds(device) > before else 'resized' if window() != was else 'as it was'}", flush=True)
        return
    run.until(f"the window is rebuilt or resized ({what})", lambda: rebuilds(device) > before or window() not in (None, was), 60)
    print(f"{what}: window {'rebuilt' if rebuilds(device) > before else 'resized'}", flush=True)


def states():
    """The fold states the device has, as {NAME: identifier} (cmd device_state print-states)."""
    out = quiet.base.shell("cmd", "device_state", "print-states")
    return {name.upper(): number for number, name in re.findall(r"identifier=(\d+), name='?([A-Za-z_]+)", out)}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True, help="the lab APK")
    parser.add_argument("--serial", required=True, help="an emulator")
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(quiet.ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default="")
    args = parser.parse_args()
    args.platform, args.mobilecli = "android", ""
    folder = Path(tempfile.mkdtemp(prefix="jevons-handsfree-rotate-"))
    short = quiet.speech()
    quiet.SENTENCE = LONG
    said = quiet.speech()
    # Long enough that four changes of configuration, each followed by a look at the caret, land inside it.
    quiet.SENTENCE = " ".join([LONG] * 3)
    said_long = quiet.speech()
    device = quiet.Android(args, folder)
    shell = quiet.base.shell
    run = None
    try:
        shell("settings", "put", "system", "accelerometer_rotation", "0")
        shell("settings", "put", "system", "user_rotation", "0")
        run = quiet.Run(device, args, folder, "relayed")
        # A sentence said for a minute logs enough to push a rebuild out of the default buffer.
        quiet.base.adb("logcat", "-G", "16M", check=False)
        shell("logcat", "-c")

        # A tap, turned mid-sentence.
        case = quiet.Case("tap, turned", 2, 12, 1500, tap=True)
        case.make(said)
        (run.home / "voice-level").write_text(f"{case.level:.0f}")
        device.mic(case.pcm)
        device.press(quiet.MIC, False)
        began = time.monotonic()
        run.until("the dictation is streaming", lambda: run.streams() and len(run.streams()[-1].pcm) >= 3 * quiet.BYTES, 30)
        change(run, device, "turned to landscape mid-sentence", "settings", "put", "system", "user_rotation", "1")
        turned = time.monotonic() - began
        assert turned < case.end - 3, f"turned {turned:.1f} s after the tap, too late to be mid-sentence (it ends at {case.end:.1f} s)"
        assert not [s for s in run.streams() if s.finished], "the dictation had ended before the turn: this is not the case being tested"
        device.mic(bytes(quiet.FRAME))
        run.until("the turn is sent", lambda: [s for s in run.streams() if s.finished], case.end + 40)
        streams = run.streams()
        assert len(streams) == 1, f"the turn took the microphone away: {[(s.name, len(s.pcm)) for s in streams]}"
        start = streams[0].lies(case.pcm)
        assert start == 0 and len(streams[0].pcm) >= case.end * quiet.BYTES, "the sentence was not sent whole"
        log = device.log()
        assert not re.search(BROKEN, log), f"the turn was taken for the owner: {re.search(BROKEN, log).group(0)}"
        run.until("the microphone is off", lambda: quiet.MIC in device.words(), 20)
        print(f"PASS tap: turned {turned:.1f} s into a sentence ending at {case.end:.1f} s; one stream of {len(streams[0].pcm) / quiet.BYTES:.1f} s through the turn", flush=True)
        if args.shots:
            device.shot(Path(args.shots, "android-rotate-tap-landscape.png"))

        # Words dictated into a draft that holds some, the phone turned, folded and unfolded in the middle
        # of the sentence: the caret is always at the end of the words being said.
        change(run, device, "turned to portrait", "settings", "put", "system", "user_rotation", "0")
        field = run.until("the draft is on screen", draft, 20)
        quiet.replay.tap(field)
        run.until("the caret is in the draft", lambda: (draft() or {}).get("focused") == "true", 10)
        shell("input", "text", "Note")
        run.until("the draft holds a word", lambda: draft_words() == ["Note"], 10)
        seen = len(run.streams())
        case = quiet.Case("tap, caret", 2, 12, 1500, tap=True)
        case.make(said_long)
        (run.home / "voice-level").write_text(f"{case.level:.0f}")
        device.mic(case.pcm)
        device.press(quiet.MIC, False)
        dictating = lambda: run.streams()[seen:] and run.streams()[seen:][-1]
        run.until("the sentence is coming into the draft", lambda: dictating() and lab_words(dictating(), case.level) >= 10 and caret() is not None, 60)
        known = states()
        shut = next((n for name, n in known.items() if name in ("CLOSED", "CLOSE", "FOLDED")), None)
        opened = next((n for name, n in known.items() if name in ("OPENED", "OPEN", "UNFOLDED")), None)
        assert shut is not None and opened is not None, f"this emulator does not fold: its states are {known}"
        follows("before any change", run, seen, case.level)
        for what, command in (
            ("turned to landscape", ("settings", "put", "system", "user_rotation", "1")),
            ("turned back to portrait", ("settings", "put", "system", "user_rotation", "0")),
            ("folded", ("cmd", "device_state", "state", shut)),
            ("unfolded", ("cmd", "device_state", "state", opened)),
        ):
            change(run, device, what + " while the sentence is said", *command, strict=what != "unfolded")
            assert not [s for s in run.streams()[seen:] if s.finished], f"{what}: the sentence had ended: this is not the case being tested"
            time.sleep(1)  # (the rebuilt window and the words that came meanwhile)
            follows(what, run, seen, case.level)
        device.mic(bytes(quiet.FRAME))
        # (Words said into a draft that holds some are an edit of it: the turn ends and nothing is sent.)
        # The sentence is said to its end, whatever the window went through: the file was read as the
        # listen began, so the words are counted from the stream once it is over, not while it runs.
        run.until("the sentence is said to its end", lambda: run.streams()[seen:][-1].finished, case.end + 120)
        run.until("the microphone is off", lambda: quiet.MIC in device.words(), 60)
        count = lab_words(run.streams()[seen:][-1], case.level)
        finished = dictated(count)
        run.until("every word is in the draft, in order, once", lambda: " ".join(draft_words()) == finished, 60)
        assert caret() == (len(finished), len(finished)), f"the caret is at {caret()}, not at the end of the {len(finished)} characters"
        assert not re.search(BROKEN, device.log()), f"the changes were taken for the owner: {re.search(BROKEN, device.log()).group(0)}"
        change(run, device, "turned to landscape after the sentence", "settings", "put", "system", "user_rotation", "1")
        time.sleep(2)
        assert caret() == (len(finished), len(finished)), f"after the window was rebuilt the caret is at {caret()}, not at the end of the {len(finished)} characters"
        print(f"PASS caret: at the end of {count} dictated words through four changes of configuration and after them", flush=True)
        # (an empty draft for the next case)
        shell("input", "keycombination", "CTRL_LEFT", "A")
        shell("input", "keyevent", "KEYCODE_DEL")
        run.until("the draft is empty", lambda: draft_words() == ["Message"] or draft_words() == [], 10)

        # Hands-free with the caret in the draft, turned back, folded and unfolded before anyone speaks.
        seen = len(run.streams())
        field = run.until("the draft is on screen", draft, 20)
        quiet.replay.tap(field)
        run.until("the caret is in the draft", lambda: (draft() or {}).get("focused") == "true", 10)
        case = quiet.Case("hands-free, turned and folded", 90, 12, 1500)
        case.make(short)
        (run.home / "voice-level").write_text(f"{case.level:.0f}")
        device.mic(case.pcm)
        device.press(quiet.MIC, True)
        began = time.monotonic()
        run.until("Listening on screen", lambda: any("Listening" in w for w in device.words()), 20)
        known = states()
        shut = next((n for name, n in known.items() if name in ("CLOSED", "CLOSE", "FOLDED")), None)
        opened = next((n for name, n in known.items() if name in ("OPENED", "OPEN", "UNFOLDED")), None)
        assert shut is not None and opened is not None, f"this emulator does not fold: its states are {known}"
        for what, command in (
            ("turned back to portrait", ("settings", "put", "system", "user_rotation", "0")),
            ("folded", ("cmd", "device_state", "state", shut)),
            ("unfolded", ("cmd", "device_state", "state", opened)),
        ):
            change(run, device, what, *command)
            deadline = time.monotonic() + CLAIM
            while time.monotonic() < deadline:
                words = " ".join(device.words())
                assert "paused" not in words.lower() and "tap the microphone" not in words, f"{what}: hands-free said it paused: {words}"
                time.sleep(0.5)
            log = device.log()
            assert not re.search(BROKEN, log), f"{what} was taken for the owner: {re.search(BROKEN, log).group(0)}"
            assert any("Listening" in w for w in device.words()), f"{what}: the screen no longer says it is listening"
            assert (draft() or {}).get("focused") == "true", f"{what}: the caret left the draft"
        assert time.monotonic() - began < case.at - 2, "the changes took longer than the silence before the sentence"
        assert len(run.streams()) == seen, "sound was sent while nobody spoke"
        if args.shots:
            device.shot(Path(args.shots, "android-rotate-handsfree.png"))
        run.until("the sentence is sent", lambda: [s for s in run.streams()[seen:] if s.finished], case.end + 40)
        got = [s for s in run.streams()[seen:] if s.finished][0]
        start = got.lies(case.pcm)
        assert start <= (case.at - quiet.LEAD) * quiet.BYTES and start + len(got.pcm) >= case.end * quiet.BYTES, \
            "the sentence after the changes was not sent whole"
        assert not re.search(BROKEN, device.log()), "hands-free paused or ended after the changes"
        device.press(quiet.SEND, True)  # (hands-free off)
        print("PASS hands-free: turned, folded and unfolded with the caret in the draft; the sentence after was sent whole", flush=True)
    except AssertionError as problem:
        print(f"FAIL android rotate: {problem}", flush=True)
        if run:
            print((run.home.parent / "lab.err").read_text()[-2500:], flush=True)
        print("\n".join("  host log: " + line[-170:] for line in device.log().splitlines()
                        if " Jevons  : " in line and re.search(r"voice: |MainActivity", line))[-6000:], flush=True)
        raise SystemExit(1)
    finally:
        try:
            shell("cmd", "device_state", "state", "reset")
        except Exception:
            pass
        if run:
            run.stop()
        shutil.rmtree(folder, ignore_errors=True)


if __name__ == "__main__":
    main()
