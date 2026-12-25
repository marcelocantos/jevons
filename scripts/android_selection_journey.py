# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a long press on a reply keeps its selection, and the quote button quotes it.

The owner, 24 Dec: "Text selection no longer works on responses. It seems like it tries to
activate it, but something turns it off immediately." The empty slot of the scroll-to-bottom
button, made as large as the transcript that morning, counted as covering every reply, and the
host ended each selection on the frame after it began (PadViews.releaseCoveredSelection). The
emoji rail opened as before, so the rail looked to blame.

On a private emulator, with a lab build and the lab backend:
- the owner sends a message and the agent answers;
- a long press on the answer selects a word and opens the emoji rail;
- 2.5 s later, well past the frames that ended it, the quote button under the emoji is tapped;
- the draft then holds that word as a quote ("> word"), not the whole answer: the selection was
  still there when it was asked for. A selection that had been ended would quote the whole
  answer, and this fails;
- then, with words still selected in an earlier, longer reply, a long press on the short one-line
  reply (no "more" under it) selects a word there, and 2.5 s later the quote button quotes that
  word. The owner, 24 Dec: "Long pressing a word mostly works, the exception is small messages
  that don't wrap and don't have a 'more' section." It was not their size: the first selection's
  tidying up cleared the focus of whichever text had it by then, the reply pressed second, and
  Android shows no selection in text without focus (PadViews.hideImeUnlessEditing);
- (what was quoted is also in the pad's log, "reaction: quoted the selection"; the device's own copy of
  that log does not keep every line long enough to be read back here, so the draft is the check.)

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-selection-lab
"""

import argparse
import importlib.util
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
reactions = load("android_reactions_journey")

QUOTE = "Quote in your message"  # reactions.luau names the button by what it does
EARLIER_REPLY = "Both routes finish by the river"  # the lab's seeded reply, with more folded under it
HELD_SECONDS = 2.5  # the selection was ended about 300 ms after it began


def quote_button(found):
    return next((n for n in found if (n.get("content-desc") or "") == QUOTE or (n.get("text") or "") == QUOTE), None)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    args = parser.parse_args()
    for module in (base, sending.base, reactions.base):
        module.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    out = Path(args.out) if args.out else None
    if out:
        out.mkdir(parents=True, exist_ok=True)

    def snap(name):
        if out:
            base.shell("screencap", "-p", "/sdcard/jevons-selection.png")
            base.adb("pull", "/sdcard/jevons-selection.png", str(out / f"{name}.png"))

    scratch = Path(tempfile.mkdtemp(prefix="jevons-selection-"))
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

        sending.send("Select some of this answer, please")
        base.wait_for("the agent's reply", lambda f: sending.find_text(f, sending.AGENT_REPLY))
        time.sleep(3)  # the transcript settles to its end, and the draft is empty again
        reply = sending.find_text(base.nodes(), sending.AGENT_REPLY)
        assert sending.composer_text(base.nodes()) in ("", None, "Message"), "the draft is empty before the quote"

        # 1. A long press selects a word and opens the rail; the selection outlasts the frames after.
        reactions.long_press(reply)
        time.sleep(HELD_SECONDS)
        snap("1-held")
        found = base.nodes()
        button = quote_button(found)
        assert button is not None, f"the quote button is under the emoji: {base.visible_text(found)}"
        print("PASS a long press shows the rail with the quote button", flush=True)

        # 2. The quote button quotes the selected word, which is still selected.
        sending.tap(button)
        held = base.wait_for("the quote in the draft",
                             lambda f: (sending.composer_text(f) or "") if (sending.composer_text(f) or "").startswith("> ") else None,
                             timeout=10)
        snap("2-quoted")
        quoted = held.split("\n", 1)[0][2:]
        assert quoted and quoted in sending.AGENT_REPLY and quoted != sending.AGENT_REPLY, (
            f"the draft quotes the selected word, not the whole answer (a selection ended before the tap "
            f"quotes the whole of it): {held!r}")
        print(f"PASS the selection survived the rail and was quoted: {held!r}", flush=True)

        # 3. A long press on a short reply while another reply still has words selected.
        # (The draft is emptied first, so what it holds next is this step's quote alone.)
        base.shell("input", "keycombination", "113", "29")  # Ctrl+A
        base.shell("input", "keyevent", "KEYCODE_DEL")
        base.wait_for("the draft empty again", lambda f: True if sending.composer_text(f) in ("", "Message") else None, timeout=10)
        other = base.wait_for("the earlier, longer reply", lambda f: sending.find_text(f, EARLIER_REPLY))
        reactions.long_press(other)
        time.sleep(1)
        snap("3-other-held")
        short = sending.find_text(base.nodes(), sending.AGENT_REPLY)
        assert short is not None, f"the short reply is still on screen: {base.visible_text(base.nodes())}"
        reactions.long_press(short)
        time.sleep(HELD_SECONDS)
        snap("4-short-held")
        button = quote_button(base.nodes())
        assert button is not None, "the rail is open on the short reply"
        sending.tap(button)
        held = base.wait_for("the quote in the draft",
                             lambda f: (sending.composer_text(f) or "") if (sending.composer_text(f) or "").startswith("> ") else None,
                             timeout=10)
        snap("5-short-quoted")
        quoted = held.split("\n", 1)[0][2:]
        assert quoted and quoted in sending.AGENT_REPLY and quoted != sending.AGENT_REPLY, (
            f"the draft quotes the word selected in the short reply, pressed while another reply had a selection, "
            f"not the whole reply (its selection lost its focus as it began): {held!r}")
        print(f"PASS a short reply pressed while another held a selection kept its own: {held!r}", flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            print("reaction log:", reactions.reaction_log(scratch, "log-failed"), flush=True)
            snap("failed")
        except Exception as why:  # the failure itself is what matters
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Selection journey passed")


if __name__ == "__main__":
    main()
