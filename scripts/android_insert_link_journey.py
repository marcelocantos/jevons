# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a held link, topic chip or card heading puts the place's link in the message box.

The owner, 2026-12-25: "Another item for the link context menu is insert into the current message
box. We should support the same concept for long-pressing on topics." (docs/design/deep-links.md,
"A link held"; linkmenu.luau.) On a private emulator (a Fold, open), with a lab build and the lab
backend:
- a link the owner typed in their own message is drawn as a link, and a tap on it opens the card;
  a name that is no place stays as typed;
- a topic's chip, held, puts up the menu with Insert into message and does not open the card; the
  item writes `[[topic/<id>]]` in the message box, which then has the cursor (the hold on a node
  that is not a button is new in the Android host: PadViews, on_long_press);
- a link in a reply, held, does the same, after what the box already held;
- the message, sent, shows both as links, and a tap on the first opens its card;
- an open card's heading, held, offers the same.

Every step is tried, whatever an earlier one did, and a screenshot of each is kept. Needs an
emulator (never the owner's device), the lab APK built with LAB_ORIGIN http://127.0.0.1:PORT, and
the lab backend (bin/jevons). Run:
    make android-insert-link-lab
"""

import argparse
import datetime
import importlib.util
import json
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


places = load("android_deeplink_journey")
base = places.base
sending = places.sending

EXPERT = places.EXPERT
INSERT = "Insert into message"
OWN = "is the one I meant"
TYPED = "[[No such place]] as I typed it"
HOLD_MS = "900"
REPLY = "\n".join(["Places in the app:", "", f"- [[{EXPERT}]]", "- [[Lunch]]", ""])
LINK = r"\[\[topic/[^\]\s]+\]\]"


def hold(x, y):
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), HOLD_MS)


def held_in(found):
    """What the message box holds (an empty one reads as its placeholder)."""
    text = sending.composer_text(found) or ""
    return "" if text == "Message" else text


def box():
    return held_in(base.nodes())


def menu_item(found):
    return places.exactly(INSERT)(found)


def choose(what):
    """The menu is up with the item; tapped, the menu goes and the box has the cursor."""
    item = base.wait_for(f"{INSERT}, after a hold on {what}", menu_item, timeout=20)
    sending.tap(item)
    base.wait_for("the menu put away", lambda f: True if f and menu_item(f) is None else None, timeout=15)


def own_link(found):
    """The owner's own message with its link drawn: the glyph, then the chip's words."""
    return next((n for n in found if OWN in places.text_of(n) and "🗂" in places.text_of(n)
                 and n.get("class") != "android.widget.EditText"), None)


def typed_link(label):
    found = base.wait_for("the owner's own link drawn as one", lambda f: f if own_link(f) is not None else None, timeout=60)
    node = own_link(found)
    assert "[[" not in places.text_of(node), places.text_of(node)
    assert any(TYPED in places.text_of(n) for n in found), f"a name that is no place stays as typed; on screen: {base.visible_text(found)}"
    assert places.exactly("Edit")(found) is not None, f"Edit is a button of its own in that bubble; on screen: {base.visible_text(found)}"
    places.shot(label)
    places.chosen = "Lunch"
    places.tap_link(node, places.seen(places.LUNCH_CARD), "Lunch's card after a tap on the owner's own link")


def chip_held(label):
    assert box() == "", f"the box starts empty, not {box()!r}"
    chip = base.wait_for("the expert's chip", lambda f: places.chip(f, EXPERT), timeout=30)
    hold(*base.center(chip))
    found = base.wait_for(f"{INSERT}, after a hold on the chip", lambda f: f if menu_item(f) is not None else None, timeout=20)
    places.shot(label + "-menu")
    assert places.seen(places.EXPERT_CARD)(found) is None, "a hold on a chip does not open its card"
    assert any("🧵" in places.text_of(n) and EXPERT in places.text_of(n) and menu_item([n]) is None for n in found), "the menu names the topic"
    choose("the chip")
    held = base.wait_for("the link in the box", lambda f: held_in(f) if re.fullmatch(LINK + " ", held_in(f)) else None, timeout=15)
    focused = next((n for n in base.nodes() if n.get("class", "").endswith("EditText")), {})
    assert focused.get("focused") == "true", "the box has the cursor"
    print("the box after the chip:", repr(held), flush=True)
    places.shot(label)


def reply_link_held(label):
    before = box()
    node = places.find_link("Lunch", "🗂")
    left, top, _right, bottom = places.bounds(node)
    hold(left + 40, (top + bottom) // 2)
    choose("the reply's link")
    held = base.wait_for("the second link in the box", lambda f: held_in(f) if held_in(f) != before else None, timeout=15)
    assert re.fullmatch(f"({LINK} )?" + r"\[\[topic/picnic\]\] ", held), repr(held)
    assert held.startswith(before), f"what the box held is kept: {before!r} then {held!r}"
    assert places.seen(places.LUNCH_CARD)(base.nodes()) is None, "a hold on a link does not open it"
    print("the box after the reply's link:", repr(held), flush=True)
    places.shot(label)


def sent(label):
    held = box()
    if not re.search(LINK, held):
        raise AssertionError(f"nothing to send: the box holds {held!r}")
    # What the message is drawn as: each link by its glyph and the chip's words.
    words = {"battery": "🧵 " + EXPERT, "picnic": "🗂 Lunch"}
    expected = re.sub(r"\[\[topic/([^\]]+)\]\]", lambda m: words.get(m.group(1), m.group(0)), held).strip()
    button = base.wait_for("Send", lambda f: next((n for n in f if n.get("text") == "Send" or n.get("content-desc") == "Send"), None))
    sending.tap(button)

    def drawn(found):
        # The newest such line: the reply's own list may hold the same words higher up.
        same = [n for n in found if n.get("class") != "android.widget.EditText"
                and (n.get("text") or "").replace("\u00a0", " ").strip() == expected]
        return max(same, key=lambda n: places.bounds(n)[1]) if same else None
    node = base.wait_for("the sent message with its links drawn", drawn, timeout=40)
    print("the sent message as drawn:", repr(node.get("text")), flush=True)
    places.shot(label)
    base.shell("input", "keyevent", "KEYCODE_BACK")  # the keyboard
    time.sleep(1.5)
    node = base.wait_for("the sent message", drawn, timeout=20)
    places.chosen = EXPERT if "🧵" in places.text_of(node) else "Lunch"
    expect = places.EXPERT_CARD if places.chosen == EXPERT else places.LUNCH_CARD
    places.tap_link(node, places.seen(expect), "the card after a tap on the sent link")
    places.shot(label + "-opened")


def heading_held(label):
    chip = base.wait_for("Lunch's chip", lambda f: places.chip(f, "Lunch"), timeout=30)
    sending.tap(chip)
    places.chosen = "Lunch"
    found = base.wait_for("Lunch's card", lambda f: f if places.seen(places.LUNCH_CARD)(f) is not None else None, timeout=25)
    summary = places.bounds(places.seen(places.LUNCH_CARD)(found))
    # The heading: the title's words just above the card's summary (the chip is higher).
    titles = [n for n in found if n.get("text") == "Lunch" and places.bounds(n)[3] <= summary[1] + 4]
    assert titles, f"the card's heading; on screen: {base.visible_text(found)}"
    title = max(titles, key=lambda n: places.bounds(n)[1])
    before = box()
    hold(*base.center(title))
    choose("the card's heading")
    held = base.wait_for("the heading's link in the box", lambda f: held_in(f) if held_in(f) != before else None, timeout=15)
    assert "[[topic/picnic]]" in held, repr(held)
    places.shot(label)
    base.shell("input", "keyevent", "KEYCODE_BACK")  # the keyboard
    time.sleep(1.5)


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
    if args.out:
        places.shots = Path(args.out)
        places.shots.mkdir(parents=True, exist_ok=True)

    scratch = Path(tempfile.mkdtemp(prefix="jevons-insert-link-"))
    base.adb("install", "-r", args.apk, timeout=180)
    for stream in ("1", "2", "3", "4", "5"):
        base.shell("cmd", "media_session", "volume", "--stream", stream, "--set", "0", check=False)
    base.adb("emu", "unfold", check=False)
    at = datetime.datetime.now(datetime.UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    transcript = scratch / "transcript.json"
    transcript.write_text(json.dumps([
        {"from": "owner", "id": "i0", "message_id": "q0", "text": TYPED, "position": 0, "at": at},
        {"from": "owner", "id": "i1", "message_id": "q1", "text": f"[[picnic]] {OWN}", "position": 1, "at": at},
        {"from": "agent", "id": "i2", "message_id": "a1", "text": REPLY, "position": 2, "at": at},
    ]))
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            places.lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"), stderr=(scratch / "lab.log").open("w"),
                                                         flags=("--transcript", str(transcript)))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                places.lab.terminate()
                places.lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        places.control("snooze walk")
        places.control(f"expert battery {EXPERT}")
        time.sleep(3)
        base.dismiss_topic_card()
        base.wait_for("the reply with its links", lambda f: f if places.link(EXPERT, "🧵")(f) is not None else None, timeout=60)

        places.step("open", "01-own-typed-link", typed_link)
        places.step("open", "02-chip-held", chip_held)
        places.step("open", "03-reply-link-held", reply_link_held)
        places.step("open", "04-sent", sent)
        places.step("open", "05-card-heading-held", heading_held)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            places.shot("stopped")
            sending.diagnose(scratch)
        except Exception as why:
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if places.lab is not None and places.lab.poll() is None:
            places.lab.terminate()
            places.lab.wait()
        log = scratch / "lab.log"
        if log.exists():
            print("lab log (end):", *log.read_text().splitlines()[-15:], sep="\n  ", flush=True)
        shutil.rmtree(scratch, ignore_errors=True)
    if places.failures:
        print("FAILED steps:", *places.failures, sep="\n  ", flush=True)
        raise SystemExit(1)
    print("Insert link journey passed")


if __name__ == "__main__":
    main()
