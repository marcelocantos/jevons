# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the end of the transcript: what it follows, and the scroll-to-bottom button.

On a private emulator, with a lab build and the lab backend:
- in a transcript long enough to scroll and at its end, there is no button;
- scrolled up to read, the button is there, inside the transcript at its bottom corner (clear of
  the composer) and a comfortable tap target;
- tapping it takes the transcript to the newest message, and the button is gone;
- scrolling up again brings it back (the state follows the reader, both ways);
- a reply that grows taller than the view stops with its top at the top of the view and never goes
  past it while it is written; its bottom is out of view, so the button is there, with no count;
- that is still the end: the next message, and its answer, scroll on to the bottom;
- the button's tap from there goes to the bottom of the reply, and the next message is followed;
- part way down a tall reply, the owner's own message is followed;
- scrolled away, replies that arrive move nothing and are counted on the button;
- a new bundle taking over in place, after the button had been tapped, moves nothing (the owner,
  2026-12-24: "the view scrolled to the bottom spontaneously");
- and neither does a visit to Settings, after which the transcript is built again;
- the app's process ends, as an update ends it, and a cold start puts the reader back where they
  were: the same lines at the same places, away from the end (view_state "scroll", 2026-12-24).

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/android_scroll_end_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17495 --out DIR
"""

import argparse
import importlib.util
import os
import re
import secrets
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
sending = load("android_send_journey")
bundles = load("bundle_state_journey")

BUTTON = "Scroll to the newest message"
BOUNDS = re.compile(r"\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]")
MIN_TAP_DP = 44
CORNER_DP = 40
LINES = 8
# internal/service/lab.go, answerAtLength: 30 parts, 0.25 s apart.
LONG = "Answer at length"
LONG_START = "The long answer starts here"
LAST_PART = "Part 30 of the long answer"
LONG_WRITTEN = 12
# The reply's first line is within this of the transcript's top: the gap and the bubble's padding.
TOP_WITHIN_DP = 40


def bounds(node):
    return tuple(int(v) for v in BOUNDS.match(node.get("bounds")).groups())


def density():
    out = base.shell("wm", "density")
    return int(re.findall(r"(\d+)", out.splitlines()[-1])[-1]) / 160.0


def button(found):
    return next((n for n in found if (n.get("content-desc") or "").startswith(BUTTON)), None)


def snap(out, name):
    if out:
        remote = "/sdcard/jevons-scroll-end.png"
        base.shell("screencap", "-p", remote)
        base.adb("pull", remote, str(out / f"{name}.png"))


def scroll_up(found):
    l, t, r, b = bounds(base.with_description(found, "chatTranscript"))
    x = (l + r) // 2
    for _ in range(3):
        base.shell("input", "swipe", str(x), str(t + (b - t) // 5), str(x), str(b - (b - t) // 5), "250")
        time.sleep(0.4)


def transcript_box(found):
    return bounds(base.with_description(found, "chatTranscript"))


def shown(found, words):
    """The bounds of the words when any of them is inside the transcript, else None."""
    _, top, _, bottom = transcript_box(found)
    for node in found:
        said = (node.get("text") or "") + (node.get("content-desc") or "")
        if words in said and node.get("class") != "android.widget.EditText":
            box = bounds(node)
            if box[1] < bottom and box[3] > top and box[3] > box[1]:
                return box
    return None


def drag(found, share):
    """A slow drag of the transcript by this share of its height: up the screen when positive."""
    l, t, r, b = transcript_box(found)
    x, middle, half = (l + r) // 2, (t + b) // 2, int((b - t) * share / 2)
    base.shell("input", "swipe", str(x), str(middle + half), str(x), str(middle - half), "700")
    time.sleep(1)


def view_kept(home, binary):
    """What `jevons pad view` says the pad keeps to put back, from the lab backend."""
    done = subprocess.run([binary, "pad", "view"], capture_output=True, text=True, timeout=30,
                          env={**os.environ, "JEVONS_HOME": str(home)})
    lines = [l for l in (done.stdout + done.stderr).splitlines() if l.startswith("Kept") or "error" in l.lower()]
    return lines[0] if lines else f"(pad view said nothing kept; exit {done.returncode})"


def long_reply(scale):
    """Has the lab write a reply taller than the view, watching its top as it grows."""
    sending.send(LONG)
    seen = 0
    deadline = time.time() + 40
    while True:
        found = base.nodes()
        top = transcript_box(found)[1]
        start = shown(found, LONG_START)
        whole = shown(found, "Part 1 of the long answer")
        if start is not None:
            seen += 1
            assert start[1] >= top, f"the reply's first line {start} is below the transcript's top {top}"
        else:
            assert whole is None and shown(found, "Part 2 of the long answer") is None, "the reply's top went off the view while it was written"
        if seen and time.time() > deadline - 40 + LONG_WRITTEN:
            break
        assert time.time() < deadline, "the long reply never showed"
    time.sleep(2)
    found = base.nodes()
    start, (_, top, _, bottom) = shown(found, LONG_START), transcript_box(found)
    assert start is not None and top <= start[1] <= top + TOP_WITHIN_DP * scale, f"the reply's first line {start} is at the top of the transcript ({top}..{bottom})"
    assert shown(found, LAST_PART) is None, "the reply is taller than the view"
    return found, seen


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    args = parser.parse_args()
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    out = Path(args.out) if args.out else None
    if out:
        out.mkdir(parents=True, exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix="jevons-scroll-end-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        lines = [f"Line {k} for the scroll-to-bottom journey {secrets.token_hex(2)}" for k in range(LINES)]
        for line in lines:
            sending.send(line)
            time.sleep(2.5)
        time.sleep(2)
        found = base.nodes()
        scale = density()
        assert sending.find_text(found, lines[0]) is None, "the transcript is long enough that the first message has scrolled away"
        assert sending.find_text(found, lines[-1]) is not None, "the newest message is in view at the end"
        assert button(found) is None, "at the end there is no button"
        snap(out, "1-at-end")
        print("PASS at the end there is no button", flush=True)

        scroll_up(found)
        found = base.wait_for("the button, scrolled up", lambda f: f if button(f) is not None else None)
        node = button(found)
        l, t, r, b = bounds(base.with_description(found, "chatTranscript"))
        bl, bt, br, bb = bounds(node)
        assert bt >= t and bb <= b and bl >= l and br <= r, f"the button {bounds(node)} is inside the transcript {(l, t, r, b)}, clear of the composer"
        assert bb > b - CORNER_DP * scale and br > r - CORNER_DP * scale, f"the button {bounds(node)} is in the bottom right corner of {(l, t, r, b)}"
        assert min(br - bl, bb - bt) >= MIN_TAP_DP * scale - 2, f"the button is a comfortable tap target ({br - bl}x{bb - bt}px)"
        assert sending.find_text(found, lines[-1]) is None, "scrolled up, the newest message is out of view"
        snap(out, "2-scrolled-up")
        print("PASS scrolled up, the button is there, inside the transcript and big enough", flush=True)

        sending.tap(node)
        found = base.wait_for("the transcript at its end again", lambda f: f if button(f) is None and sending.find_text(f, lines[-1]) is not None else None)
        time.sleep(1)
        found = base.nodes()
        assert button(found) is None and sending.find_text(found, lines[-1]) is not None, "after the tap: at the newest message, with no button"
        snap(out, "3-back-at-end")
        print("PASS the tap goes to the newest message and the button goes", flush=True)

        scroll_up(found)
        base.wait_for("the button again", lambda f: f if button(f) is not None else None)
        print("PASS scrolling up again brings it back", flush=True)
        sending.tap(button(base.nodes()))
        base.wait_for("the end", lambda f: button(f) is None or None)

        found, seen = long_reply(scale)
        assert button(found) is not None, "the tall reply's bottom is out of view: the button is there"
        assert button(found).get("content-desc") == BUTTON, f"with no count: {button(found).get('content-desc')}"
        snap(out, "4-tall-reply")
        print(f"PASS a tall reply stops with its top in view (seen {seen} times as it grew), and the button is there", flush=True)

        after = f"After the tall reply {secrets.token_hex(2)}"
        sending.send(after)
        time.sleep(4)
        found = base.nodes()
        assert shown(found, after) is not None and button(found) is None, "the next message is scrolled to, with no button"
        snap(out, "5-next-message")
        print("PASS the next message scrolls on to the bottom", flush=True)

        found, _ = long_reply(scale)
        sending.tap(button(found))
        time.sleep(1.5)
        found = base.nodes()
        assert shown(found, LAST_PART) is not None and button(found) is None, "the tap goes to the bottom of the tall reply"
        snap(out, "6-tapped-to-bottom")
        after = f"After the tap {secrets.token_hex(2)}"
        sending.send(after)
        time.sleep(4)
        found = base.nodes()
        assert shown(found, after) is not None and button(found) is None, "and the next message is followed from there"
        print("PASS the button's tap goes to the bottom of the tall reply, and the next message is followed", flush=True)

        found, _ = long_reply(scale)
        drag(found, 0.5)
        found = base.nodes()
        assert shown(found, LONG_START) is None and button(found) is not None, "part way down the tall reply"
        snap(out, "7-part-way")
        after = f"From part way down {secrets.token_hex(2)}"
        sending.send(after)
        time.sleep(4)
        found = base.nodes()
        assert shown(found, after) is not None and button(found) is None, "the owner's own message is followed from part way down"
        print("PASS the owner's own message is followed from part way down a tall reply", flush=True)

        found = base.nodes()
        sending.send("Answer three times later")
        time.sleep(1)
        scroll_up(found)
        before = base.nodes()
        assert shown(before, "Reply 1 of 3") is None, "scrolled up before the replies"
        time.sleep(8)
        found = base.nodes()
        # Every line in the transcript whose words are there once, before and after.
        said = [n.get("text") for n in before if n.get("text") and n.get("class") != "android.widget.EditText"]
        once = [w for w in said if sum(w in other for other in said) == 1 and shown(before, w)]
        places = [(w, shown(before, w), shown(found, w)) for w in once]
        assert places and all(a == b for _, a, b in places), f"replies moved a reader who had scrolled away: {places}"
        assert button(found).get("content-desc") == f"{BUTTON} (3 new)", f"three are counted: {button(found).get('content-desc')}"
        snap(out, "8-counted")
        print("PASS scrolled away, replies move nothing and are counted", flush=True)

        # A new bundle takes over in place while the owner reads above. The button has been
        # tapped in this process, so the host remembers a to_end_token.
        time.sleep(2)
        before = base.nodes()
        _, top, _, bottom = transcript_box(before)
        said = [n.get("text") for n in before if n.get("text") and n.get("class") != "android.widget.EditText"]
        whole = [w for w in said if sum(w in other for other in said) == 1
                 and (box := shown(before, w)) is not None and box[1] >= top and box[3] <= bottom]
        assert whole, "lines wholly in view to find again"
        for swap in (1, 2):
            served = bundles.state(host_port).get("served")
            bundles.publish(lab)
            changed = bundles.wait_until_served_changes(host_port, served, 20)
            bundles.wait_running(host_port, "the pad did not take the publication", 40, changed["served"])
            time.sleep(4)
            found = base.nodes()
            snap(out, f"8b-after-bundle-{swap}")
            moved = [(w, a, b) for w, a, b in ((w, shown(before, w), shown(found, w)) for w in whole)
                     if b is None or abs(a[1] - b[1]) > 2 * scale]
            assert not moved, f"new bundle {swap} moved the reader: {moved}"
            assert button(found) is not None, f"new bundle {swap}: the reader is away from the end, as they were"
            print(f"PASS new bundle {swap} took over in place and moved nothing ({len(whole)} lines in place)", flush=True)

        # Settings takes the chat's place, so the transcript is built again on the way back.
        settings = base.with_description(base.nodes(), "Settings")
        assert settings is not None, "the Settings button"
        sending.tap(settings)
        base.wait_for("Settings", lambda f: f if base.with_description(f, "chatTranscript") is None else None)
        time.sleep(1)
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("the chat again", lambda f: base.with_description(f, "chatTranscript"))
        time.sleep(3)
        found = base.nodes()
        snap(out, "8c-after-settings")
        moved = [(w, a, b) for w, a, b in ((w, shown(before, w), shown(found, w)) for w in whole)
                 if b is None or abs(a[1] - b[1]) > 2 * scale]
        assert not moved, f"a visit to Settings moved the reader: {moved}"
        assert button(found) is not None, "after Settings the reader is away from the end, as they were"
        print(f"PASS a visit to Settings moves nothing ({len(whole)} lines in place)", flush=True)

        # Longer than the host waits for a scroll to settle before it says where the reader is.
        time.sleep(2)
        before = base.nodes()
        _, top, _, bottom = transcript_box(before)
        said = [n.get("text") for n in before if n.get("text") and n.get("class") != "android.widget.EditText"]
        whole = [w for w in said if sum(w in other for other in said) == 1
                 and (box := shown(before, w)) is not None and box[1] >= top and box[3] <= bottom]
        assert whole, "lines wholly in view to find again"
        kept = view_kept(scratch / "lab", args.lab)
        print(f"kept before the restart: {kept}", flush=True)
        base.shell("am", "force-stop", base.PACKAGE)
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("on a cold start")
        first = min(whole, key=lambda w: shown(before, w)[1])
        base.wait_for("the reader's place after the restart", lambda f: f if shown(f, first) is not None else None)
        time.sleep(3)
        found = base.nodes()
        places = [(w, shown(before, w), shown(found, w)) for w in whole]
        moved = [(w, a, b) for w, a, b in places if b is None or abs(a[1] - b[1]) > 2 * scale]
        snap(out, "9-after-restart")
        assert not moved, f"after the restart the lines the reader saw are not where they were: {moved}"
        assert button(found) is not None, "and the reader is away from the end, as they were"
        print(f"PASS after the app's process ends, the reader is back where they were ({len(places)} lines in place)", flush=True)
        print(f"kept after the restart: {view_kept(scratch / 'lab', args.lab)}", flush=True)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Scroll-to-bottom journey passed")


if __name__ == "__main__":
    main()
