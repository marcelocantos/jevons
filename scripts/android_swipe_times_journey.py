# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# /// script
# dependencies = ["pillow"]
# ///

"""Journey: dragging the transcript left slides the bubbles and shows each message's time.

On a private emulator, with a lab build and the lab backend:
- the owner sends a message and the agent answers, so the transcript holds two bubbles, each with
  its time behind it (drawn, but covered, so the dump lists it at the bubble's right end);
- a finger put down on the transcript and moved left by more than the reveal slides every bubble
  left by the reveal (and no further) while the times stay where they were;
- the finger lifting springs the bubbles back to where they were;
- a vertical drag is the scroll's own: no bubble moves sideways;
- a long press on the owner's message still opens its edit, as before;
- a one-word message (the narrowest bubble there is) hides its time at rest, judged from what is
  drawn: the pixels of the time, as they look when revealed, are not there with the bubble at rest;
- the same with the text at 1.3 times its size;
- in a transcript long enough to scroll, a drag left leaves everything above the transcript (the
  topic strip) pixel for pixel as it was: nothing slid is drawn outside the transcript.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/android_swipe_times_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17491 --out DIR
"""

import argparse
import importlib.util
import re
import secrets
import shutil
import tempfile
import time
from collections import Counter
from pathlib import Path

from PIL import Image

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# The resume journey owns the plumbing every lab journey shares; the send journey, typing and sending.
base = load("android_resume_journey")
sending = load("android_send_journey")

REVEAL_DP = 64  # chat.luau TIME_REVEAL
STATUS_BAR_PX = 120  # the clock in the status bar changes by itself
TOLERANCE_PX = 6
TIME = re.compile(r"^(\d\d:\d\d|\d\d [A-Z][a-z]{2}\n\d\d:\d\d)$")
BOUNDS = re.compile(r"\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]")


def bounds(node):
    return tuple(int(v) for v in BOUNDS.match(node.get("bounds")).groups())


def density():
    out = base.shell("wm", "density")
    match = re.findall(r"(\d+)", out.splitlines()[-1])
    return int(match[-1]) / 160.0


def bubble_of(found, words):
    """The node whose text holds the words: a bubble's own text."""
    return next((n for n in found if words in (n.get("text") or "")), None)


def times(found):
    return [n for n in found if TIME.match(n.get("text") or "")]


def touch(action, x, y):
    base.shell("input", "motionevent", action, str(int(x)), str(int(y)))


def snap(out, name):
    if out:
        remote = "/sdcard/jevons-swipe.png"
        base.shell("screencap", "-p", remote)
        base.adb("pull", remote, str(out / f"{name}.png"))


def shot(scratch, name):
    """What is drawn now, as an image."""
    remote = "/sdcard/jevons-swipe-now.png"
    base.shell("screencap", "-p", remote)
    path = scratch / f"{name}.png"
    base.adb("pull", remote, str(path))
    return Image.open(path).convert("RGB")


def hold_left(x, y, travel, steps=10):
    touch("DOWN", x, y)
    for step in range(1, steps + 1):
        touch("MOVE", x - travel * step / steps, y)
        time.sleep(0.03)
    time.sleep(0.5)


def release(x, y):
    touch("UP", x, y)
    time.sleep(1.2)


def near(a, b, limit=24):
    return sum(abs(p - q) for p, q in zip(a, b)) <= limit


def showing_through(rest, revealed, rect):
    """Of the pixels the time is drawn with when revealed, the share that look the same at rest."""
    l, t, r, b = rect
    points = [(x, y) for y in range(max(t, 0), min(b, revealed.height)) for x in range(max(l, 0), min(r, revealed.width))]
    ground = Counter(revealed.getpixel(p) for p in points).most_common(1)[0][0]
    drawn = [p for p in points if not near(revealed.getpixel(p), ground, 120)]
    assert len(drawn) >= 8, f"the time is not drawn when revealed ({len(drawn)} pixels in {rect}): the check would prove nothing"
    return sum(1 for p in drawn if near(rest.getpixel(p), revealed.getpixel(p))) / len(drawn)


def time_beside(found, node):
    """The time on the same row as a bubble's text."""
    _, t, _, b = bounds(node)
    return next((n for n in times(found) if bounds(n)[1] < b and bounds(n)[3] > t), None)


def hidden_at_rest(scratch, label, words, x, y, reveal):
    found = base.nodes()
    node = next(n for n in found if (n.get("text") or "") == words)
    stamp = time_beside(found, node)
    assert stamp is not None, f"{label}: the message {words!r} has a time"
    rect = bounds(stamp)
    rest = shot(scratch, f"{label}-rest")
    hold_left(x, y, reveal * 2)
    revealed = shot(scratch, f"{label}-revealed")
    release(x - reveal * 2, y)
    again = shot(scratch, f"{label}-back")
    share = showing_through(rest, revealed, rect)
    print(f"{label}: {share:.0%} of the time's pixels show through the bubble at rest (rect {rect})", flush=True)
    assert share <= 0.1, f"{label}: the time shows past its bubble at rest ({share:.0%} of its pixels)"
    assert showing_through(again, revealed, rect) <= 0.1, f"{label}: the time shows after the bubbles spring back"
    return rest, revealed


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    parser.add_argument("--reveal-dp", type=float, default=REVEAL_DP, help="how far the bubbles slide (chat.luau TIME_REVEAL) in the build under test")
    args = parser.parse_args()
    reveal_dp = args.reveal_dp
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    out = Path(args.out) if args.out else None
    if out:
        out.mkdir(parents=True, exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix="jevons-swipe-times-"))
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

        mine = f"Swipe for times {secrets.token_hex(3)}"
        sending.send(mine)
        found = base.wait_for("the message and the agent's reply", lambda f: f if sending.find_text(f, mine) is not None and sending.find_text(f, sending.AGENT_REPLY) is not None else None)
        time.sleep(2)  # the transcript settles to its end
        found = base.nodes()
        scale = density()
        reveal = reveal_dp * scale
        owner, agent = bubble_of(found, mine), bubble_of(found, sending.AGENT_REPLY)
        stamps = times(found)
        assert owner is not None and agent is not None, "both bubbles are on screen"
        if len(stamps) < 2:
            chat = sending.pull_bytes(sending.CHAT_DB, scratch / "chat")
            print("conversation:", sending.query(chat, "SELECT substr(value, 1, 1500) FROM conversation"), flush=True)
            print("descriptions:", [n.get("content-desc") for n in found if (n.get("content-desc") or "").startswith("chat.")], flush=True)
        assert len(stamps) >= 2, f"each message has its time behind it: {[n.get('text') for n in stamps]}"
        before = {"owner": bounds(owner), "agent": bounds(agent), "times": sorted(bounds(t) for t in stamps)}
        snap(out, "1-rest")

        transcript = base.with_description(found, "chatTranscript")
        l, t, r, b = bounds(transcript)
        y = (t + b) // 2
        x = r - (r - l) // 6

        # 1. Held part-way: every bubble is left by how far the finger went; the times have not moved.
        # (A bubble's right edge is measured: a dump clips the left of what slides past the viewport.)
        move = reveal * 0.5
        touch("DOWN", x, y)
        for step in range(1, 11):
            touch("MOVE", x - move * step / 10, y)
            time.sleep(0.03)
        time.sleep(0.5)
        snap(out, "2-half")
        half = base.nodes()
        shifted = {"owner": bounds(bubble_of(half, mine)), "agent": bounds(bubble_of(half, sending.AGENT_REPLY))}
        for who in ("owner", "agent"):
            moved = before[who][2] - shifted[who][2]
            print(who, "rest", before[who], "half", shifted[who], "scale", scale, flush=True)
            assert abs(moved - move) <= TOLERANCE_PX, f"{who} bubble slid {moved}px for a finger travel of {move}px"
        assert sorted(bounds(t) for t in times(half)) == before["times"], "the times stay where they were"
        print("PASS the bubbles follow the finger, the times stay", flush=True)

        # 2. Held past the limit: no further than the time is wide.
        for step in range(1, 11):
            touch("MOVE", x - move - reveal * 2 * step / 10, y)
            time.sleep(0.03)
        time.sleep(0.5)
        full = base.nodes()
        for who, words in (("owner", mine), ("agent", sending.AGENT_REPLY)):
            moved = before[who][2] - bounds(bubble_of(full, words))[2]
            print(who, "full", bounds(bubble_of(full, words)), flush=True)
            assert abs(moved - reveal) <= TOLERANCE_PX, f"{who} bubble slid {moved}px, the reveal is {reveal}px"
        snap(out, "3-full")
        print("PASS the slide stops at the width of the time", flush=True)

        # 3. Lifting the finger springs everything back.
        touch("UP", x - move - reveal * 2, y)
        time.sleep(1.2)
        after = base.nodes()
        assert bounds(bubble_of(after, mine)) == before["owner"], "the owner's bubble is back"
        assert bounds(bubble_of(after, sending.AGENT_REPLY)) == before["agent"], "the reply is back"
        snap(out, "4-released")
        print("PASS the bubbles spring back", flush=True)

        # 4. A vertical drag is the scroll's: nothing slides sideways.
        touch("DOWN", x, y)
        for step in range(1, 11):
            touch("MOVE", x - 4 * step / 10, y + 40 * step)
            time.sleep(0.03)
        vertical = base.nodes()
        assert bounds(bubble_of(vertical, mine))[2] == before["owner"][2], "a vertical drag moved a bubble sideways"
        touch("UP", x, y + 400)
        time.sleep(0.8)
        print("PASS a vertical drag does not slide the bubbles", flush=True)

        # 5. A long press on the owner's message still opens its edit.
        found = base.nodes()
        mine_node = bubble_of(found, mine)
        bx, by = base.center(mine_node)
        base.shell("input", "swipe", str(bx), str(by), str(bx), str(by), "900")
        base.wait_for("the edit opened by a long press", lambda f: next((n for n in f if "Cancel" in ((n.get("text") or "") + (n.get("content-desc") or ""))), None))
        snap(out, "5-edit")
        print("PASS a long press still opens Edit", flush=True)
        cancel = next(n for n in base.nodes() if "Cancel" in ((n.get("text") or "") + (n.get("content-desc") or "")))
        sending.tap(cancel)
        time.sleep(1)

        # 6. The narrowest bubble: judged from what is drawn.
        sending.send("ok")
        base.wait_for("the short message", lambda f: next((n for n in f if (n.get("text") or "") == "ok"), None))
        time.sleep(2.5)
        transcript = base.with_description(base.nodes(), "chatTranscript")
        l, t, r, b = bounds(transcript)
        y = (t + b) // 2
        x = r - (r - l) // 6
        hidden_at_rest(scratch, "6-short", "ok", x, y, reveal)
        print("PASS a short message's time is hidden at rest", flush=True)

        # 7. The text 1.3 times its size: the same, and the dated times of the seeded messages too.
        base.shell("settings", "put", "system", "font_scale", "1.3")
        time.sleep(3)
        base.wait_for("the short message at the larger size", lambda f: next((n for n in f if (n.get("text") or "") == "ok"), None))
        time.sleep(2)
        scale = density()
        reveal = reveal_dp * scale
        transcript = base.with_description(base.nodes(), "chatTranscript")
        l, t, r, b = bounds(transcript)
        y = (t + b) // 2
        x = r - (r - l) // 6
        hidden_at_rest(scratch, "7-large", "ok", x, y, reveal)
        print("PASS the same at 1.3 times the text size", flush=True)

        # 8. A transcript long enough to scroll: a drag left leaves everything above it as it was.
        for k in range(6):
            sending.send(f"A longer line to fill the transcript, number {k}")
            time.sleep(2.5)
        time.sleep(2)
        found = base.nodes()
        assert sending.find_text(found, mine) is None, "the transcript is long enough that the first message has scrolled away"
        transcript = base.with_description(found, "chatTranscript")
        l, t, r, b = bounds(transcript)
        assert t > 200, f"there is a strip above the transcript to check (it starts at {t}px)"
        y = (t + b) // 2
        x = r - (r - l) // 6
        rest = shot(scratch, "8-long-rest")
        hold_left(x, y, reveal * 2)
        held = shot(scratch, "8-long-held")
        release(x - reveal * 2, y)
        strip = (0, 0, rest.width, t)
        differs = sum(1 for yy in range(STATUS_BAR_PX, t) for xx in range(0, rest.width, 3) if not near(rest.getpixel((xx, yy)), held.getpixel((xx, yy)), 30))
        print(f"8-long: {differs} sampled pixels above the transcript changed while it was dragged (strip {strip})", flush=True)
        assert differs == 0, "a drag on the transcript changed what is drawn above it"
        print("PASS nothing slid is drawn outside the transcript", flush=True)
        base.shell("settings", "put", "system", "font_scale", "1.0")
    except BaseException:
        print(base.adb('logcat','-d','-s','JevonsPan', check=False)[-3000:], flush=True)
        raise
    finally:
        base.shell("settings", "put", "system", "font_scale", "1.0", check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Swipe times journey passed")


if __name__ == "__main__":
    main()
