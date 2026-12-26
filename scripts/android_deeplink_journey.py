# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: a reply's links to places in the app, and an agent's request to show one.

On a private emulator (a Fold, open and then folded), with a lab build and the lab backend
(docs/design/deep-links.md). One reply names every kind of place; for each posture:
- the reply is drawn with a link for each place the pad can open, a glyph before its words, and
  plain words for a name it does not know; the owner's own typed [[…]] that names nothing stays
  as typed;
- a tap on each link opens its place: an expert's card, another card, the snoozed list, the
  usage charts, the Mac's status, Settings, a page of it and a part of a page;
- the two switches say how they stand and which way a tap goes, and a tap throws them;
- a place a link opens is brought into view, whatever the scroll (the owner, 2026-12-25, of the
  snoozed list: "opens them but doesn't scroll them into view"): there are more topics than the
  screen holds, so the snoozed list, a put-away topic's row, a provider of the usage limits, a
  heading of the Mac's status and a part of a Settings page are each below the first screenful,
  and each is looked for on screen after the tap; and again with the place already up and
  scrolled elsewhere, asked for by the lab's `show`;
- the lab's `show ADDRESS` (the request pad_open makes) opens a place with no tap, the pad
  answers opened, a switch thrown that way is said in the conversation, and an address that
  names no way for a switch is refused.

Every step is tried, whatever an earlier one did, and a screenshot of each is kept: one run says
all that is wrong. Needs an emulator (never the owner's device; the emulator has no sound), the
lab APK built with LAB_ORIGIN http://127.0.0.1:PORT, and the lab backend (bin/jevons). Run:
    make android-deeplink-lab
"""

import argparse
import datetime
import importlib.util
import json
import shutil
import tempfile
import time
import traceback
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
sending = load("android_send_journey")

EXPERT = "Battery expert"
EXPERT_CARD = "An expert’s thread is behind this card."
LUNCH_CARD = "Looking for a table near the river."
UNKNOWN = "No such place"
TYPED = "[[No such place]] as I typed it"  # (one that names a place is a link: android_insert_link_journey.py)
AGENT_DID = "by an agent on the Mac"
# More topics than a screen holds, open or folded, so that the snoozed list starts below the
# first screenful of the topic list, and its later rows below the first screenful of it.
FILLERS = 48
AWAY = 24
WALK = "Wake Sunday walk"  # the first snoozed topic's Wake button, by its label


def filler(i):
    return f"Filler topic number {i:02d} of many"


def away(i):
    return f"Put away {i:02d}"


AWAY_NAMED = away(AWAY - 2)
# The reply: a list, so each link is a line of its own to tap.
REPLY = "\n".join([
    "Places in the app:",
    "",
    f"- [[{EXPERT}]]",
    "- [[Lunch]]",
    "- [[snoozed]]",
    f"- [[{AWAY_NAMED}]]",
    "- [[topics]]",
    "- [[usage]]",
    "- [[usage/limits/grok]]",
    "- [[usage/trend]]",
    "- [[usage/trend/tokens]]",
    "- [[mac]]",
    "- [[mac/top-disk-writes]]",
    "- [[settings]]",
    "- [[settings/voice/pause]]",
    "- [[settings/layout/controls]]",
    "- [[settings/connections/devices]]",
    "- [[settings/hands-free/car-mode]]",
    "- [[devices]]",
    "- [[car]]",
    "- [[speaker]]",
    f"- [[{UNKNOWN}]]",
    "",
])

failures = []
shots = None
lab = None
only = None  # --only: the steps to run, by the start of their names


GLYPHS = "🧵🗂📊⚙🚗🔊"
chosen = None  # the topic whose card a step opened


def text_of(node):
    return (node.get("text") or "") + (node.get("content-desc") or "")


def seen(words):
    """Shown somewhere other than in the reply's own lines (a link's words name what it opens)."""
    return lambda found: next((n for n in found if words in text_of(n) and "[[" not in text_of(n)
                               and not any(g in (n.get("text") or "") for g in GLYPHS)), None)


def exactly(words):
    return lambda found: next((n for n in found if words in (n.get("text"), n.get("content-desc"))), None)


def chip(found, title):
    """A topic's chip in the strip: its title, with no glyph of a link before it."""
    return next((n for n in found if not any(g in text_of(n) for g in GLYPHS)
                 and (n.get("text") == title or (n.get("content-desc") or "").startswith(title + ":"))), None)


def bounds(node):
    return [int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(",")]


def says(node):
    """What a node says: its words and its label (a button's label is its description)."""
    return [v for v in (node.get("text"), node.get("content-desc")) if v]


def on_screen(match, least=24):
    """A node `match` accepts that is in view: the dump leaves out what is scrolled out of sight
    and gives the part of a node that shows, so one in view has some height (`least` pixels)."""
    def find(found):
        for n in found:
            if n.get("class") != "android.widget.EditText" and any(match(v) for v in says(n)):
                left, top, right, bottom = bounds(n)
                if bottom - top >= least and right > left:
                    return n
        return None
    return find


def starts(words):
    return lambda v: v.startswith(words)


def heading(words):
    """A form section's heading (the host draws it in capitals), marked or not."""
    return lambda v: v.replace("👉", "").strip() == words.upper()


def gone(shown):
    return lambda found: True if found and shown(found) is None else None


def asked(address, shown, what, timeout=40):
    """The lab asks the pad to open an address, as pad_open does; `shown` is then on screen."""
    control("show " + address)
    return base.wait_for(f"{what}, after show {address}", shown, timeout=timeout)


def shot(name):
    if shots is not None:
        sending.SHOTS = shots
        sending.shot(name)


def control(line):
    lab.stdin.write(line + "\n")
    lab.stdin.flush()


def outcomes(scratch):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / "device")
    return sending.query(db, "SELECT outcome, reason FROM open_outcome ORDER BY pk")


def link(words, glyph=None):
    """The drawn line that holds these words (and this glyph before them), or None."""
    def find(found):
        for n in found:
            if n.get("class") == "android.widget.EditText":
                continue
            text = (n.get("text") or "").replace("\u00a0", " ").strip()
            # The glyph, its variation mark and a space, and then exactly the words.
            if text.endswith(words) and len(text) - len(words) <= 4 and (glyph is None or glyph in text):
                return n
        return None
    return find


def tap_link(node, shown, what, timeout=25, at_once=None):
    """Taps a link's words: a line's words start at its left edge. Answers what `shown` finds."""
    left, top, right, bottom = bounds(node)
    y = (top + bottom) // 2
    last = None
    for x in (left + 40, left + 130, (left + right) // 2):
        base.shell("input", "tap", str(x), str(y))
        if at_once:
            time.sleep(1.2)
            shot(at_once)
            at_once = None
        try:
            return base.wait_for(what, shown, timeout=timeout)
        except AssertionError as missed:
            last = missed
            timeout = 8
    raise last


def reply_line(found):
    """A line of the reply's list: a link's (its glyph first) or the plain name's."""
    for n in found:
        text = n.get("text") or ""
        if n.get("class") != "android.widget.EditText" and (text.strip() == UNKNOWN or (text[:1] and text[0] in GLYPHS)):
            return n
    return None


def folded_reply(found):
    """The reply's "More", when a later message has folded it."""
    return next((n for n in found if (n.get("text") or "").strip() in ("▸ More", "▸\u00a0More")), None)


def panel_over(found):
    """A panel a link left over the conversation (the charts, the Mac's status): back puts it away."""
    mac = exactly("Close Mac status")(found)
    return mac if mac is not None else exactly("Close usage")(found)


def home_screen(found):
    """The conversation with the reply's list in it, and nothing over it."""
    if exactly("Dismiss topic")(found) is not None or exactly("Leave car mode")(found) is not None or exactly("Done")(found) is not None:
        return None
    if panel_over(found) is not None:
        return None
    return reply_line(found)


def find_link(words, glyph=None, timeout=40):
    """The link's line, with the conversation moved until it is on screen (a folded screen is short).
    words: the link's words, or several a link may have (a switch's, either way)."""
    any_of = (words,) if isinstance(words, str) else tuple(words)
    moves = iter(("down",) * 3 + ("up",) * 7 + ("down",) * 7)
    deadline = time.monotonic() + timeout
    found = []
    while time.monotonic() < deadline:
        found = base.nodes()
        node = next((n for n in (link(w, glyph)(found) for w in any_of) if n is not None), None)
        if node is not None:
            return node
        pane = next((n for n in found if n.get("content-desc") == "chatTranscript"), None)
        way = next(moves, None)
        if pane is not None and way is not None and reply_line(found) is not None:
            left, top, right, bottom = bounds(pane)
            x, a, b = (left + right) // 2, top + (bottom - top) * 35 // 100, top + (bottom - top) * 65 // 100
            if way == "up":
                a, b = b, a
            base.shell("input", "swipe", str(x), str(a), str(x), str(b), "400")
        time.sleep(1)
    raise AssertionError(f"the link {glyph or ''} {words}: not on screen within {timeout}s; on screen: {base.visible_text(found)}")


def restore():
    """Back to the conversation with the reply on screen, whatever a step left up."""
    global chosen
    for _ in range(8):
        if not base.in_app():
            base.shell("am", "start", "-n", base.ACTIVITY)
            time.sleep(3)
        found = base.nodes()
        if home_screen(found) is not None:
            chosen = None
            return
        if panel_over(found) is not None:
            # A step that failed with its panel up: the next one starts from the conversation.
            base.shell("input", "keyevent", "KEYCODE_BACK")
            time.sleep(2)
            continue
        card = exactly("Dismiss topic")(found)
        mine = chip(found, chosen) if chosen else None
        if card is not None and mine is not None:
            # A second tap on the chosen topic's chip ends the choice (and an expert's
            # thread gives the conversation back); the card's own scrim only hides the card.
            sending.tap(mine)
        elif card is not None:
            sending.tap(card)
        elif exactly("Leave car mode")(found) is not None:
            sending.tap(exactly("Leave car mode")(found))
        elif exactly("Done")(found) is not None:
            sending.tap(exactly("Done")(found))
        elif folded_reply(found) is not None:
            # A message after the reply folded it: opened again, its list is back.
            sending.tap(folded_reply(found))
        elif base.chat_marker(found) is not None and mine is not None:
            # The conversation, but an expert's: its chip brings the card back, to be ended above.
            sending.tap(mine)
        elif found and base.chat_marker(found) is None:
            # (Never from the conversation itself: back there leaves the app.)
            base.shell("input", "keyevent", "KEYCODE_BACK")
        time.sleep(2)
    raise AssertionError(f"the conversation did not come back; on screen: {base.visible_text(base.nodes())}")


def step(posture, name, run):
    """One check: its failure is kept and the next still runs."""
    label = f"{posture}-{name}"
    if only and not any(name.startswith(prefix) for prefix in only):
        return
    try:
        restore()
        run(label)
        print(f"PASS {posture}: {name}", flush=True)
    except Exception as failed:  # every step is reported, so this one's failure is kept
        failures.append(f"{posture}: {name}: {failed}")
        print(f"FAIL {posture}: {name}: {failed}", flush=True)
        traceback.print_exc()
        try:
            shot(label + "-FAILED")
        except Exception as why:
            print("no screenshot of the failure:", why, flush=True)


def opens(words, glyph, expect, after=None, early=False, topic=None, over=False):
    """A step: the link with these words opens what shows `expect`. over: it lies over the
    conversation, and back puts it away."""
    def run(label):
        global chosen
        node = find_link(words, glyph)
        if topic:
            chosen = topic
        # (What marks a part of a page fades after a few seconds: early looks at once.)
        tap_link(node, expect if callable(expect) else seen(expect), f"{expect!r} after the tap on {words}",
                 at_once=label + "-at-once" if early else None)
        shot(label)
        if after:
            after(label)
        if over:
            base.shell("input", "keyevent", "KEYCODE_BACK")
            base.wait_for(f"back puts {words} away", lambda f: True if f and (expect if callable(expect) else seen(expect))(f) is None else None)
    return run


def switch(title, glyph, scratch, plain=None):
    """A step: the switch's link says how it stands, a tap throws it, and the link then says the other way."""
    def run(label):
        # Either way at once: looking for one way and then the other moved the conversation
        # about for the whole of the first wait, and left it away from its end.
        try:
            was = find_link((f"{title}: turn on", f"{title}: turn off"), glyph, timeout=40 if not plain else 15)
        except AssertionError:
            was = None
        if was is None:
            assert plain, f"no {title} link"
            find_link(plain)
            print(f"{label}: {plain} is not a switch on this pad now, so it is plain words", flush=True)
            return
        way = "on" if "turn on" in was.get("text") else "off"
        other = "off" if way == "on" else "on"
        shot(label + "-before")
        if title == "Car mode":
            assert way == "on", "car mode is off before the tap"
            tap_link(was, exactly("Leave car mode"), "the car screen")
            shot(label + "-car-screen")
            # An agent turns it off again, with no tap, and the conversation says who did.
            before = outcomes(scratch)
            control("show car/off")
            base.wait_for("the car screen gone", lambda f: True if f and exactly("Leave car mode")(f) is None else None, timeout=40)
            base.wait_for("the conversation says an agent turned car mode off", seen("turned off " + AGENT_DID))
            shot(label + "-agent-off")
            rows = outcomes(scratch)
            assert len(rows) == len(before) + 1 and rows[-1][0] == "opened", f"the pad answered the agent: {rows}"
            # (The line the pad wrote is a message after the reply, which folds it.)
            restore()
            find_link(f"{title}: turn on", glyph)
            return
        tap_link(was, link(f"{title}: turn {other}", glyph), f"the {title} link offering {other}")
        shot(label + "-after")
    return run


def tour(posture, scratch):
    def drawn(label):
        lines = set()
        for words, glyph in ((EXPERT, "🧵"), ("Lunch", "🗂"), ("Snoozed topics", "🗂"), ("Topic list", "🗂"), ("Usage", "📊"),
                             ("Settings", "⚙"), ("Settings › Voice › Send after a pause", "⚙"), ("Settings › Layout › Controls", "⚙"),
                             ("Car mode: turn on", "🚗")):
            lines.add(find_link(words, glyph).get("text"))
        # A name the pad does not know is plain words: the line is the name and nothing else.
        unknown = find_link(UNKNOWN)
        assert unknown.get("text").strip() == UNKNOWN, repr(unknown.get("text"))
        print(f"{posture}: the reply as drawn:", sorted(lines), flush=True)
        shot(label)

    step(posture, "00-reply", drawn)
    step(posture, "01-expert-card", opens(EXPERT, "🧵", EXPERT_CARD, topic=EXPERT))
    step(posture, "02-card", opens("Lunch", "🗂", LUNCH_CARD, topic="Lunch"))
    # The snoozed list starts below the first screenful of the topic list: its first row is in
    # view after the tap. (This is the step that failed for the owner.)
    step(posture, "03-snoozed", opens("Snoozed topics", "🗂", on_screen(starts(WALK)), over=True))
    # A put-away topic: its own row, which is below the first screenful of the snoozed list.
    step(posture, "03a-put-away-topic", opens(AWAY_NAMED, "🗂", on_screen(starts("Wake " + AWAY_NAMED)), over=True))

    def list_scrolled_elsewhere(label):
        # The list is up and at the snoozed topics; asked for itself, it goes to its first row;
        # asked for the snoozed again, and for one of them, it goes back there.
        asked("snoozed", on_screen(starts(WALK)), "the snoozed list")
        asked("topics", lambda f: gone(on_screen(starts(WALK)))(f) if on_screen(starts(filler(0)))(f) is not None else None,
              "the topic list from its first row")
        shot(label + "-top")
        asked("snoozed", on_screen(starts(WALK)), "the snoozed list, from the top of the list")
        shot(label + "-snoozed")
        asked("topic/" + AWAY_NAMED, on_screen(starts("Wake " + AWAY_NAMED)), "the put-away topic's row")
        shot(label)
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("back puts the list away", gone(on_screen(starts("Wake "))))

    step(posture, "03b-list-scrolled-elsewhere", list_scrolled_elsewhere)
    step(posture, "04-usage", opens("Usage", "📊", exactly("Close usage"), over=True))

    def optional(name, words, glyph, expect, plain, over=True):
        """A place this lab may not have: then its name is plain words, and that is what is checked."""
        try:
            restore()
            find_link(words, glyph, timeout=12)
        except AssertionError:
            def said(label):
                node = find_link(plain)
                assert not any(g in node.get("text") for g in GLYPHS), node.get("text")
                print(f"{posture}: {plain} is not on this pad now, so it is plain words", flush=True)
            step(posture, name + "-plain", said)
        else:
            step(posture, name, opens(words, glyph, expect, over=over))

    optional("05-usage-trend", "Usage trend", "📊", exactly("Close usage"), "usage/trend")
    # The lab reads this Mac's own usage: a provider and a mode it has are links, and each is in
    # view after the tap (the last provider's charts are below the first screenful).
    grok = on_screen(starts("Usage limits: Grok "), least=60)
    tokens = on_screen(starts("Usage trend: tokens a day"))
    optional("05a-usage-provider", "Usage limits › Grok", "📊", grok, "usage/limits/grok")
    optional("05b-usage-mode", "Usage trend › Tokens", "📊", tokens, "usage/trend/tokens")

    def usage_scrolled_elsewhere(label):
        try:
            find_link("Usage limits › Grok", "📊", timeout=12)
        except AssertionError:
            print(f"{posture}: no usage provider or trend on this pad now: nothing to scroll between", flush=True)
            return
        try:
            find_link("Usage trend › Tokens", "📊", timeout=12)
            trend = True
        except AssertionError:
            trend = False
            print(f"{posture}: no usage trend on this pad now: only the limits are asked for", flush=True)
        # The charts are up on another tab; asked for a provider, they change tab and go to it.
        if trend:
            asked("usage/trend/code", on_screen(starts("Usage trend: commits a day")), "the trend by commits")
        else:
            asked("usage/limits", exactly("Close usage"), "the limits")
        asked("usage/limits/grok", grok, "the limits at Grok")
        shot(label)
        # (Open, every provider fits on the screen: the first one in view is the top.)
        asked("usage/limits", on_screen(starts("Usage limits: Claude "), least=60), "the limits from the top")
        if trend:
            asked("usage/trend/tokens", tokens, "the trend by tokens")
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("back puts the charts away", gone(exactly("Close usage")))

    step(posture, "05c-usage-scrolled-elsewhere", usage_scrolled_elsewhere)
    optional("06-mac", "Mac status", "📊", "Top CPU", "mac")
    writes = on_screen(starts("Top disk writes"))
    optional("06a-mac-heading", "Mac status › Top disk writes", "📊", writes, "mac/top-disk-writes")

    def mac_scrolled_elsewhere(label):
        try:
            find_link("Mac status › Top disk writes", "📊", timeout=12)
        except AssertionError:
            print(f"{posture}: the Mac has said nothing of itself: nothing to scroll between", flush=True)
            return
        incidents = on_screen(lambda v: v == "No open incidents" or v.startswith("Open incidents ("))
        asked("mac/incidents", incidents, "the Mac's incidents")
        shot(label + "-incidents")
        # It stays there: the words saying an agent opened it leave after 2.5 seconds, which
        # rebuilt the panel at its top (the check above had passed on the moment it was in view).
        time.sleep(6)
        assert incidents(base.nodes()) is not None, f"the incidents did not stay in view: {base.visible_text(base.nodes())}"
        shot(label + "-incidents-stayed")
        asked("mac/incidents", incidents, "the Mac's incidents, asked again with the panel up")
        asked("mac/now", on_screen(lambda v: v == "Now"), "the Mac's status at Now")
        asked("mac/top-disk-writes", writes, "the Mac's disk writes")
        shot(label)
        base.shell("input", "keyevent", "KEYCODE_BACK")
        base.wait_for("back puts the Mac's status away", gone(exactly("Close Mac status")))

    step(posture, "06b-mac-scrolled-elsewhere", mac_scrolled_elsewhere)
    step(posture, "07-settings", opens("Settings", "⚙", exactly("Done")))
    step(posture, "08-settings-part", opens("Settings › Voice › Send after a pause", "⚙", "Send after a pause", early=True))

    def marked(label):
        found = base.nodes()
        assert seen("Left-handed")(found) is not None, base.visible_text(found)

    step(posture, "09-settings-form-part", opens("Settings › Layout › Controls", "⚙", "Left-handed", after=marked, early=True))
    # A part of a page the hosts draw as a form: its section is in view after the tap.
    optional("09a-settings-form-part-below", "Settings › Connections › Devices", "⚙", on_screen(heading("Devices")),
             "settings/connections/devices", over=False)
    optional("09b-settings-form-part-below", "Settings › Hands-free › Car mode", "⚙", on_screen(heading("Car mode")),
             "settings/hands-free/car-mode", over=False)
    optional("10-devices", "Paired devices", "⚙", "A paired device can talk", "devices", over=False)
    step(posture, "11-speaker", switch("Speaker", "🔊", scratch, plain="speaker"))
    step(posture, "12-car", switch("Car mode", "🚗", scratch))

    def agent_place(label):
        before = outcomes(scratch)
        control("show settings/layout")
        # What says an agent did it shows for a few seconds: look at once.
        time.sleep(2.5)
        shot(label + "-at-once")
        base.wait_for("Settings › Layout, with no tap", seen("Left-handed"), timeout=40)
        shot(label)
        deadline = time.monotonic() + 30
        rows = before
        while time.monotonic() < deadline and len(rows) == len(before):
            time.sleep(1)
            rows = outcomes(scratch)
        assert len(rows) == len(before) + 1 and rows[-1][0] == "opened", f"the pad answered opened: {rows}"

    step(posture, "13-agent-opens-a-place", agent_place)

    def agent_card(label):
        global chosen
        chosen = EXPERT
        control(f"show topic/{EXPERT}")
        base.wait_for("the expert's card, with no tap", seen(EXPERT_CARD), timeout=40)
        shot(label)

    step(posture, "14-agent-opens-a-card", agent_card)

    def agent_refused(label):
        before = outcomes(scratch)
        control("show car")
        deadline = time.monotonic() + 40
        rows = before
        while time.monotonic() < deadline and len(rows) == len(before):
            time.sleep(1)
            rows = outcomes(scratch)
        assert len(rows) == len(before) + 1 and rows[-1][0] == "refused" and "car/on" in rows[-1][1], f"a switch with no way named is refused: {rows}"
        assert exactly("Leave car mode")(base.nodes()) is None, "and car mode is not on"

    step(posture, "15-agent-switch-needs-a-way", agent_refused)


def main():
    global shots, lab, only
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    parser.add_argument("--only", help="run only the steps whose names start with one of these, comma-separated (03,05a)")
    args = parser.parse_args()
    only = [p for p in (args.only or "").split(",") if p] or None
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    if args.out:
        shots = Path(args.out)
        shots.mkdir(parents=True, exist_ok=True)

    scratch = Path(tempfile.mkdtemp(prefix="jevons-deeplink-"))
    base.adb("install", "-r", args.apk, timeout=180)
    # The emulator has no sound device; the volumes are at nothing as well.
    for stream in ("1", "2", "3", "4", "5"):
        base.shell("cmd", "media_session", "volume", "--stream", stream, "--set", "0", check=False)
    base.adb("emu", "unfold", check=False)
    # The conversation: the owner's own words with [[…]] in them, and the reply. (Nothing is
    # typed, so no keyboard covers the reply.)
    at = datetime.datetime.now(datetime.UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    transcript = scratch / "transcript.json"
    transcript.write_text(json.dumps([
        {"from": "owner", "id": "i0", "message_id": "q0", "text": TYPED, "position": 0, "at": at},
        {"from": "agent", "id": "i1", "message_id": "a1", "text": REPLY, "position": 1, "at": at},
    ]))
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"), stderr=(scratch / "lab.log").open("w"),
                                                  flags=("--machine", "--usage-limits", "--transcript", str(transcript)))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        # The waiting topic is put away (a snoozed list to open, and no card opening itself),
        # and one topic has an expert's thread behind it.
        control("snooze walk")
        control(f"expert battery {EXPERT}")
        for i in range(FILLERS):
            control(f"expert filler{i:02d} {filler(i)}")
        for i in range(AWAY):
            control(f"expert away{i:02d} {away(i)}")
            control(f"snooze away{i:02d}")
        time.sleep(3)
        base.dismiss_topic_card()
        found = base.wait_for("the reply with its links", lambda f: f if link(EXPERT, "🧵")(f) is not None else None, timeout=60)
        # (The reply is longer than a screen: the owner's line above it may need a move to see.)
        typed = None
        for _ in range(5):
            typed = next((n for n in found if TYPED in text_of(n)), None)
            pane = next((n for n in found if n.get("content-desc") == "chatTranscript"), None)
            if typed is not None or pane is None:
                break
            left, top, right, bottom = bounds(pane)
            base.shell("input", "swipe", str((left + right) // 2), str(top + (bottom - top) * 35 // 100),
                       str((left + right) // 2), str(top + (bottom - top) * 65 // 100), "400")
            time.sleep(1)
            found = base.nodes()
        assert typed is not None, f"the owner's own [[…]] stays as typed; on screen: {base.visible_text(found)}"
        print("PASS the owner's own words are as typed:", typed.get("text"), flush=True)

        tour("open", scratch)

        try:
            restore()
        except AssertionError as failed:
            failures.append(f"before folding: {failed}")
        base.adb("emu", "fold")
        time.sleep(4)
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.shell("wm", "dismiss-keyguard")
        time.sleep(3)
        tour("folded", scratch)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            shot("stopped")
            sending.diagnose(scratch)
        except Exception as why:
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        try:
            print("pad outcomes:", outcomes(scratch), flush=True)
        except Exception as why:
            print("no outcomes read:", why, flush=True)
        base.adb("emu", "unfold", check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        log = scratch / "lab.log"
        if log.exists():
            print("lab log (end):", *log.read_text().splitlines()[-25:], sep="\n  ", flush=True)
        shutil.rmtree(scratch, ignore_errors=True)
    if failures:
        print("FAILED steps:", *failures, sep="\n  ", flush=True)
        raise SystemExit(1)
    print("Deep link journey passed")


if __name__ == "__main__":
    main()
