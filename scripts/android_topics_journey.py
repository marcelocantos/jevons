# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The open topic outlives the app. An answer lands once, on its card alone."""

import argparse
import tempfile
import time
from pathlib import Path

import android_send_journey as send

base = send.base

# The first tap on a topic once took about 23 s to show its card on an
# emulator (16 Dec), unexplained. Twice that of a quick run is still a pass;
# what the owner saw is not.
FIRST_TAP_LIMIT = 20


def visible(text):
    return base.wait_for(text, lambda nodes: send.find_text(nodes, text))


def journey(scratch):
    # A detail, unlike a chip, is visible only when its topic is open.
    detail = "Looking for a table near the river."
    visible("Where shall we start?")
    device = send.pull_bytes(send.DEVICE_DB, scratch / "device")
    assert send.query(device, "SELECT COUNT(*) FROM topic_pick") == [(0,)]
    print("PASS the automatic question made no selection", flush=True)
    chip = visible("Lunch")
    tapped = time.monotonic()
    send.tap(chip)
    visible(detail)
    took = time.monotonic() - tapped
    assert took < FIRST_TAP_LIMIT, f"the first topic tap took {took:.1f} s to show its card"
    print(f"PASS the first topic tap showed its card in {took:.1f} s", flush=True)
    base.shell("am", "force-stop", send.PACKAGE)
    device = send.pull_bytes(send.DEVICE_DB, scratch / "device")
    assert send.query(device, "SELECT topic_id, how FROM topic_pick") == [("picnic", "tap")]
    base.shell("am", "start", "-n", base.ACTIVITY)
    base.expect_chat("after the restart")
    visible(detail)
    print("PASS Lunch is still open after a force-stop", flush=True)

    # The open card drops no control the owner can reach: Settings opens over
    # it and its Done closes it (the card once swallowed Done, 2026-12-19).
    # (Where it was in the dump before, too: a window that is still sliding in has it elsewhere.)
    was = [None]

    def settings_button(nodes):
        button = base.with_description(nodes, "Settings")
        if button is None or button.get("clickable") != "true":
            return None
        stood = button.get("bounds") == was[0]
        was[0] = button.get("bounds")
        return button if stood else None

    gear = base.wait_for("the clickable Settings button", settings_button)
    send.tap(gear)
    try:
        layout = visible("Layout")
    except AssertionError as error:
        device = send.pull_bytes(send.DEVICE_DB, scratch / "device")
        settings = send.query(device, "SELECT value FROM view_state WHERE name = 'settings'")
        raise AssertionError(f"Settings tap at {gear.get('bounds')} left view_state at {settings}: {error}") from error
    send.tap(layout)
    visible("Left-handed")
    base.shell("am", "force-stop", send.PACKAGE)
    base.shell("am", "start", "-n", base.ACTIVITY)
    visible("Left-handed")
    print("PASS Settings is still open on Layout after a force-stop", flush=True)
    send.tap(visible("Done"))
    base.wait_for("Settings closed", lambda nodes: None if send.find_text(nodes, "Left-handed") is not None else nodes)
    visible(detail)
    print("PASS Settings opens and closes with a topic card up", flush=True)

    send.tap(visible("Sunday"))
    visible("Where shall we start?")
    transcript = "SELECT item_id, sender, text FROM message WHERE thread_id = (SELECT id FROM thread WHERE pk = 1) ORDER BY position, item_id"
    before = send.query(send.pull_bytes(send.CHAT_DB, scratch / "chat"), transcript)
    assert before
    send.tap(visible("under the bridge after lunch"))
    name, landing = send.wait_landed(scratch, "Meet under the bridge.")
    assert landing[0].endswith(name) and not landing[1], landing
    found = base.wait_for("the chat after answering", lambda nodes: nodes if base.chat_marker(nodes) is not None else None)
    assert not send.count_text(found, "Meet under the bridge.")
    assert not send.count_text(found, send.AGENT_REPLY)
    device = send.pull_bytes(send.DEVICE_DB, scratch / "device")
    answers = send.query(device, "SELECT id, topic_id, ask_hash, option FROM owner_message")
    assert len(answers) == 1 and answers[0][:3] == (name, "walk", "walk-1"), answers
    assert "under the bridge" in answers[0][3], answers
    chat = send.pull_bytes(send.CHAT_DB, scratch / "chat")
    assert send.query(chat, "SELECT answered_hash FROM topic WHERE id='walk'") == [("walk-1",)]
    assert send.query(chat, transcript) == before, "the answer changed the transcript"
    send.tap(visible("Sunday"))
    visible("Answered")
    print("PASS one answer landed on its card and the transcript stayed unchanged", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--lab", default=str(send.ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("This journey requires a lab emulator")
    base.adb_serial = args.serial
    base.adb("install", "-r", args.apk, timeout=180)
    with tempfile.TemporaryDirectory(prefix="jevons-topics-") as directory:
        scratch = Path(directory)
        lab, port, code = base.start_lab(args.lab, str(scratch / "lab"))
        try:
            base.pair(args.port, port, code)
            journey(scratch)
        except AssertionError:
            send.diagnose(scratch)
            raise
        finally:
            lab.terminate()
            lab.wait()


if __name__ == "__main__":
    main()
