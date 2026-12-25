# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a fast swipe across the message box parks the draft; a fast swipe left clears it.

On a private emulator, with a lab build and the lab backend:
- words are typed in the composer; a swipe right across it that is slow, and one that is fast but
  short, do nothing (the words stay in the box and nothing is parked): a caret placed, or words
  selected, is never mistaken for it;
- a fast swipe right across most of the composer's width sets the words aside: the box is empty,
  the top of the chat shows one chip holding the start of the words, the device's own database
  holds one parked_draft row, and nothing was sent;
- a tap on the chip brings the words back to the box, and the chip goes;
- words in the box when a parked draft is brought back are parked in its place: neither is lost;
- a fast swipe left asks "Clear this draft?" with Keep it and Clear it side by side, a clear gap
  apart, each whole; Keep it leaves the words, Clear it empties the box, with nothing parked or sent;
- parking with nothing written does nothing.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-park-lab
"""

import argparse
import importlib.util
import re
import shutil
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

BOUNDS = re.compile(r"\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]")
FAST_MS = 150  # chat.luau SWIPE_MAX_MS is 300
SLOW_MS = 1500
CHIP_PREFIX = "park.restore."
GAP_DP = 16  # decide.GAP


def bounds(node):
    return tuple(int(v) for v in BOUNDS.match(node.get("bounds")).groups())


def density():
    out = base.shell("wm", "density")
    return int(re.findall(r"(\d+)", out.splitlines()[-1])[-1]) / 160.0


def composer_box(found):
    return next((n for n in found if (n.get("content-desc") or "") == "chatComposer"), None)


def swipe(found, from_share, to_share, ms):
    """One finger across the composer, from one share of its width to another, taking ms."""
    l, t, r, b = bounds(composer_box(found))
    y = (t + b) // 2
    x1, x2 = int(l + (r - l) * from_share), int(l + (r - l) * to_share)
    base.shell("input", "swipe", str(x1), str(y), str(x2), str(y), str(ms))
    time.sleep(1.5)


def chips(found):
    return [n for n in found if (n.get("text") or "").startswith("“") or (n.get("content-desc") or "").startswith("Bring back the parked draft")]


def plus(found):
    """The plus button, which says how many are parked (and is there only while some are, on a host that attaches nothing)."""
    return next((n for n in found if "parked draft (" in (n.get("content-desc") or "")), None)


def open_menu():
    """Taps the plus, and waits for the parked drafts it lists above the places to attach from."""
    sending.tap(plus(base.nodes()))
    return base.wait_for("the parked drafts in the plus menu", lambda f: f if chips(f) else None, timeout=15)


def parked_rows(scratch, name):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / name)
    return sending.query(db, "SELECT text, gone FROM parked_draft ORDER BY parked_at, id")


def sent_rows(scratch, name):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / name)
    return sending.query(db, "SELECT text FROM owner_message ORDER BY pk")


def holds(words):
    return lambda f: f if sending.composer_text(f) == words else None


def empty_box():
    # (An empty field says its hint, "Message", as its text on some versions.)
    return lambda f: f if (sending.composer_text(f) or "") in ("", "Message") else None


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

    def snap(name):
        if out:
            base.shell("screencap", "-p", "/sdcard/jevons-park.png")
            base.adb("pull", "/sdcard/jevons-park.png", str(out / f"{name}.png"))

    scratch = Path(tempfile.mkdtemp(prefix="jevons-park-"))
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

        # A conversation to write in: one message sent and answered.
        sending.send("Here is where the conversation starts")
        base.wait_for("the agent's reply", lambda f: sending.find_text(f, sending.AGENT_REPLY))
        time.sleep(2)
        sent_before = sent_rows(scratch, "sent-0")
        words = "Can you also check the logs from last night"
        sending.type_in_composer(words)
        found = base.nodes()
        snap("1-written")

        # 1. A slow drag across it, and a fast one that is short, are not the swipe.
        swipe(found, 0.05, 0.95, SLOW_MS)
        assert sending.composer_text(base.nodes()) == words, "a slow drag across the box left the words where they were"
        swipe(base.nodes(), 0.40, 0.70, FAST_MS)
        assert sending.composer_text(base.nodes()) == words, "a fast but short swipe left the words where they were"
        assert not chips(base.nodes()), "nothing is parked by either"
        assert not parked_rows(scratch, "none-yet"), "and none is written"
        print("PASS a slow drag and a short swipe leave the words where they are", flush=True)

        # 2. A fast swipe right across most of the width parks it.
        swipe(base.nodes(), 0.05, 0.95, FAST_MS)
        found = base.wait_for("the box empty and the plus counting one", lambda f: f if empty_box()(f) and plus(f) else None, timeout=15)
        assert "(1 parked)" in plus(found).get("content-desc"), "the plus carries the number parked"
        assert not chips(found), "no permanent list of them on the screen"
        snap("2-parked")
        found = open_menu()
        snap("2-menu")
        chip = chips(found)[0]
        label = (chip.get("text") or "") + (chip.get("content-desc") or "")
        assert "Can you also check" in label, f"the chip holds the start of the words: {label!r}"
        assert bounds(chip)[3] - bounds(chip)[1] >= 48 * density() - 2, "the row is a thumb tall"
        rows = parked_rows(scratch, "parked")
        assert rows == [(words, 0)], f"the device holds the parked draft: {rows}"
        assert sent_rows(scratch, "sent-1") == sent_before, "nothing was sent"
        print("PASS a fast swipe right parks the draft: chip, row, nothing sent", flush=True)

        # 3. A tap on the chip brings the words back.
        sending.tap(chip)
        found = base.wait_for("the words back", holds(words), timeout=15)
        assert not chips(base.nodes()) and not plus(base.nodes()), "the menu closes and the number goes once the draft is back"
        assert parked_rows(scratch, "back") == [(words, 1)], "the row says it is gone"
        snap("3-back")
        print("PASS a tap on the chip brings the words back", flush=True)

        # 4. Words in the box when one is brought back are parked in its place.
        swipe(base.nodes(), 0.05, 0.95, FAST_MS)
        base.wait_for("parked again", lambda f: f if empty_box()(f) and plus(f) else None, timeout=15)
        second = "A second thought entirely"
        sending.type_in_composer(second)
        sending.tap(chips(open_menu())[0])
        base.wait_for("the first words back", holds(words), timeout=15)
        again = chips(open_menu())
        assert again and second in ((again[0].get("text") or "") + (again[0].get("content-desc") or "")), "the words that were in the box are parked now"
        print("PASS words in the box are parked when another comes back", flush=True)

        # 5. A fast swipe left asks first.
        swipe(base.nodes(), 0.95, 0.05, FAST_MS)
        found = base.wait_for("the question", lambda f: f if sending.find_text(f, "Clear this draft?") is not None else None, timeout=15)
        snap("4-asked")
        keep = next(n for n in found if (n.get("text") == "Keep it" or n.get("content-desc") == "Keep it"))
        clear = next(n for n in found if (n.get("text") == "Clear it" or n.get("content-desc") == "Clear it"))
        kl, kt, kr, kb = bounds(keep)
        cl, ct, cr, cb = bounds(clear)
        assert abs(kt - ct) < 8 * density(), "side by side, not one under the other"
        gap = (cl - kr) if cl > kr else (kl - cr)
        assert gap >= GAP_DP * density() - 2, f"a clear gap between them: {gap}px"
        assert sending.composer_text(base.nodes()) == words, "asking cleared nothing"
        sending.tap(keep)
        base.wait_for("the question gone", lambda f: f if sending.find_text(f, "Clear this draft?") is None else None, timeout=15)
        assert sending.composer_text(base.nodes()) == words, "Keep it left the words"
        swipe(base.nodes(), 0.95, 0.05, FAST_MS)
        found = base.wait_for("the question again", lambda f: f if sending.find_text(f, "Clear it") is not None else None, timeout=15)
        sending.tap(next(n for n in found if (n.get("text") == "Clear it" or n.get("content-desc") == "Clear it")))
        base.wait_for("the box empty", empty_box(), timeout=15)
        assert sent_rows(scratch, "sent-2") == sent_before, "nothing was sent"
        snap("5-cleared")
        print("PASS a fast swipe left asks, and Clear it clears", flush=True)

        # 6. Nothing written, nothing to park.
        before = parked_rows(scratch, "before-empty")
        swipe(base.nodes(), 0.05, 0.95, FAST_MS)
        assert empty_box()(base.nodes()) and parked_rows(scratch, "after-empty") == before, "parking an empty box does nothing"
        print("PASS parking an empty box does nothing", flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            sending.diagnose(scratch)
            snap("failed")
        except Exception as why:  # the failure itself is what matters
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Park journey passed")


if __name__ == "__main__":
    main()
