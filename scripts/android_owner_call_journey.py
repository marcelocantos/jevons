# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A scheduled call on a locked Fold, its answer and hang-up, and a missed test call.

The emulator is an isolated -no-audio instance. The lab only sends a
call fact; Android Telecom and the installed bundle produce the rest.
"""

import argparse
import json
import os
import re
import tempfile
import time
from pathlib import Path

import android_resume_journey as pad
import android_send_journey as sending


REASON = "Your scheduled 13:17 reminder"
TEST_REASON = "This is a Jevons test call."
EXPIRED_REASON = "A reminder that ran out while Jevons was closed"
# Android's card for a call under way: CallStyle's ongoing type.
ONGOING_CALL = r"android\.callType=(?:Integer \()?2\b"
STATE_TIME = 15


def eventually(check, description, seconds=STATE_TIME):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        result = check()
        if result:
            return result
        time.sleep(0.3)
    raise AssertionError(description)


def click(text, timeout=15):
    item = pad.wait_for(text, lambda nodes: next((node for node in nodes if text in (node.get("text"), node.get("content-desc"))), None), timeout)
    x, y = pad.center(item)
    pad.shell("input", "tap", str(x), str(y))


def pad_events(folder):
    """What the pad itself recorded about its microphone and calls, oldest first."""
    sending.base.adb_serial = pad.adb_serial
    db = sending.pull_bytes(sending.DEVICE_DB, Path(folder) / "device")
    if not db.exists():
        raise OSError("the pad's database could not be copied")
    lines = [line for (line,) in sending.query(db, "SELECT line FROM pad_log ORDER BY pk")]
    return [line[:400] for line in lines
            if re.search(r'(?i)hands|listen|audio|call|\bmic|draft|"level":"error"|PadSession', line)]


def settings(page="calls"):
    pad.shell("am", "start", "-a", "android.intent.action.VIEW", "-d", "jevons://settings/" + page, "-n", pad.ACTIVITY)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", required=True)
    parser.add_argument("--port", required=True, type=int)
    parser.add_argument("--apk", required=True)
    args = parser.parse_args()
    # Only lab_emulator.py owns this AVD and disables its audio output.
    if (not args.serial.startswith("emulator-") or os.environ.get("ANDROID_SERIAL") != args.serial
            or not os.environ.get("JEVONS_EMULATOR_DIR")):
        raise SystemExit("Use the isolated, muted caller journey emulator")
    pad.adb_serial = args.serial
    pad.adb("install", "-r", args.apk, timeout=180)
    with tempfile.TemporaryDirectory(prefix="jevons-owner-call-") as directory:
        root = Path(directory)
        log = root / "lab.log"
        with log.open("w") as stream:
            lab, port, code = pad.start_lab(str(pad.ROOT / "bin" / "jevons"), root / "backend", stderr=stream)
        try:
            pad.pair(args.port, port, code)
            pad.shell("cmd", "appops", "set", pad.PACKAGE, "USE_FULL_SCREEN_INTENT", "allow")
            settings()
            click("Fix Jevons phone account")
            ready = pad.wait_for("phone account ready after in-app registration", lambda nodes: pad.with_text(nodes, "Jevons phone account is ready."))
            assert ready is not None
            permission_nodes = pad.nodes()
            for label in ("Fix Jevons phone account", "Allow full-screen calls", "Allow Jevons notifications",
                          "Turn on missed-call alerts"):
                assert pad.with_text(permission_nodes, label) is None, f"Satisfied permissions still offer {label}"
            # The disposable AVD has no on-device recogniser installed. The lab's
            # hosted recogniser keeps the real (muted) AudioRecord path open.
            settings("voice/recognition")
            click("With Soniox")

            def issue(text):
                lab.stdin.write(text + "\n")
                lab.stdin.flush()

            def dump_notes():
                return pad.shell("dumpsys", "notification", "--noredact")

            def mic_open():
                services = pad.shell("dumpsys", "activity", "services", pad.PACKAGE)
                return any(
                    "ConversationService" in block.partition("\n")[0] and "isForeground=true" in block
                    for block in services.split("* ServiceRecord{")
                )

            def mic_label(label):
                pad.wait_for(label, lambda nodes: pad.with_description(nodes, label))

            def stays_closed(when, seconds=5):
                eventually(lambda: not mic_open(), f"The microphone is open {when}")
                until = time.monotonic() + seconds
                while time.monotonic() < until:
                    assert not mic_open(), f"The microphone reopened {when}"
                    time.sleep(0.5)

            def bundles_taken_up():
                return len(re.findall(r"Bundle: accepted ", pad.shell("logcat", "-d")))

            def hold(label):
                node = pad.wait_for(label, lambda nodes: pad.with_description(nodes, label))
                x, y = map(str, pad.center(node))
                pad.shell("input", "swipe", x, y, x, y, "900")

            def state(id_, want):
                issue("owner-call-status " + id_)
                return f"owner-call-status {id_} {want}" in log.read_text()

            # Park the pad at the lock screen before the scheduled time.
            pad.shell("input", "keyevent", "KEYCODE_SLEEP")
            issue("owner-call " + json.dumps({"Reason": REASON, "Delay": 4}))
            match = eventually(lambda: re.search(r"lab: owner-call (\w+)", log.read_text()), "Lab did not record the call")
            id_ = match.group(1)
            eventually(lambda: REASON in dump_notes(), "Android did not post the scheduled call")
            telecom = pad.shell("dumpsys", "telecom")
            assert "PadCallService" in telecom and "RINGING" in telecom, "Telecom has no ringing Jevons call"
            pad.wait_for("locked incoming call reason", lambda nodes: pad.with_text(nodes, REASON), timeout=10)
            def call_buttons(nodes):
                answer = pad.with_text(nodes, "Answer")
                decline = pad.with_text(nodes, "Decline")
                if answer is not None and decline is not None:
                    return answer, decline

            answer, decline = pad.wait_for("Answer and Decline", call_buttons)
            answer_box = list(map(int, re.findall(r"\d+", answer.get("bounds", ""))))
            decline_box = list(map(int, re.findall(r"\d+", decline.get("bounds", ""))))
            assert pad.center(answer)[1] == pad.center(decline)[1] and answer_box[2] < decline_box[0], (
                "The lock-screen call actions must be side by side with a gap"
            )
            click("Answer")
            pad.wait_for("the in-call screen over the keyguard", lambda nodes: pad.with_text(nodes, "Jevons call"))
            pad.wait_for("the call reason on the in-call screen", lambda nodes: pad.with_text(nodes, REASON))
            eventually(lambda: state(id_, "in_call"), "Answer did not reach the call fact")
            eventually(mic_open, "Answer did not start the microphone service")
            pad.wait_for("Listening on the in-call screen", lambda nodes: pad.with_text(nodes, "Listening"))
            ongoing = dump_notes()
            call_fields = [line.strip() for line in ongoing.splitlines()
                           if any(key in line.lower() for key in ("calltype", "callstyle", "hang up", "jevons call"))]
            assert re.search(ONGOING_CALL, ongoing) and "hang up" in ongoing.lower(), (
                f"No ongoing Android CallStyle with Hang up: {call_fields}"
            )
            click("Mute microphone")
            pad.wait_for("microphone muted", lambda nodes: pad.with_text(nodes, "Microphone muted"))
            eventually(lambda: not mic_open(), "Mute left the microphone service running")
            click("Unmute microphone")
            pad.wait_for("listening again", lambda nodes: pad.with_text(nodes, "Listening"))
            eventually(mic_open, "Unmute did not reopen the microphone")
            pad.shell("wm", "dismiss-keyguard")
            click("Dismiss")
            icon_label = "Current Jevons call. Hold to hang up"
            pad.wait_for("phone icon replacing the title", lambda nodes: pad.with_description(nodes, icon_label))
            eventually(mic_open, "Dismissing the call screen closed the microphone")
            click(icon_label)
            pad.wait_for("reopened call screen", lambda nodes: pad.with_text(nodes, REASON))
            click("Dismiss")

            # Car mode has no caption of its own, and the call still needs a way back.
            click("Car mode")
            pad.wait_for("car mode's screen", lambda nodes: pad.with_text(nodes, "Leave car mode"))
            pad.wait_for("phone icon in car mode", lambda nodes: pad.with_description(nodes, icon_label))
            click(icon_label)
            pad.wait_for("call screen from car mode", lambda nodes: pad.with_text(nodes, REASON))
            click("Dismiss")
            click("Leave car mode")
            icon = pad.wait_for("phone icon before holding it", lambda nodes: pad.with_description(nodes, icon_label))
            x, y = map(str, pad.center(icon))
            pad.shell("input", "swipe", x, y, x, y, "900")
            eventually(lambda: state(id_, "ended"), "Holding the phone icon did not end the call")
            eventually(lambda: not mic_open(), "Hang-up left the microphone service running")

            pad.shell("wm", "dismiss-keyguard")
            pad.expect_chat("after hanging up")

            # Hands-free on before a call: muting, a new bundle and hanging up never
            # reopen the microphone, and the owner is offered one tap to have it back.
            hold("Talk; hold for hands-free")
            eventually(mic_open, "A hold on the microphone did not start hands-free")
            settings()
            click("Ring this Fold")
            pad.shell("input", "keyevent", "KEYCODE_SLEEP")
            click("Answer")
            pad.wait_for("listening on the call taken with hands-free on", lambda nodes: pad.with_text(nodes, "Listening"))
            click("Mute microphone")
            pad.wait_for("microphone muted", lambda nodes: pad.with_text(nodes, "Microphone muted"))
            stays_closed("after Mute", seconds=1)
            taken = bundles_taken_up()
            issue("publish")
            eventually(lambda: bundles_taken_up() > taken, "The pad did not take up the new bundle", seconds=90)
            pad.wait_for("still muted on the new bundle", lambda nodes: pad.with_text(nodes, "Unmute microphone"))
            pad.wait_for("the new bundle's call screen", lambda nodes: pad.with_text(nodes, "Microphone muted"))
            stays_closed("after a new bundle in a muted call")
            click("Hang up")
            eventually(lambda: not re.search(ONGOING_CALL, dump_notes()), "Hang up did not end the call")
            pad.shell("wm", "dismiss-keyguard")
            pad.wait_for("the offer to resume hands-free", lambda nodes: pad.with_text(nodes, "Resume hands-free"))
            stays_closed("after hanging up with hands-free on before the call")
            click("Resume hands-free")
            eventually(mic_open, "Resume hands-free did not open the microphone")
            pad.wait_for("the offer gone once taken", lambda nodes: pad.with_text(nodes, "Resume hands-free") is None)
            # (Hands-free stays on into the next call, which the app then crashes in.)
            settings()
            click("Ring this Fold")
            pad.shell("input", "keyevent", "KEYCODE_SLEEP")
            click("Answer")
            pad.wait_for("listening on the test call", lambda nodes: pad.with_text(nodes, "Listening"))
            eventually(mic_open, "The second answer did not start the microphone service")
            eventually(lambda: re.search(ONGOING_CALL, dump_notes()), "The test call has no ongoing card")
            # A crash, unlike a force-stop, leaves the process's notifications up.
            pad.shell("settings", "put", "global", "hide_error_dialogs", "1")
            pad.shell("am", "crash", pad.PACKAGE)
            time.sleep(2)
            print("ongoing card after the crash:", bool(re.search(ONGOING_CALL, dump_notes())))
            pad.shell("wm", "dismiss-keyguard")
            pad.shell("am", "start", "-n", pad.ACTIVITY)
            pad.expect_chat("after restarting in a call")
            eventually(lambda: not re.search(ONGOING_CALL, dump_notes()),
                       "A crash left a call card with a dead Hang up")
            mic_label("Talk; hold for hands-free")
            stays_closed("after a restart in a call")
            pad.wait_for("hands-free offered after the crash", lambda nodes: pad.with_text(nodes, "Resume hands-free"))

            settings()
            click("Ring this Fold")
            eventually(lambda: TEST_REASON in dump_notes(), "The owner's next test call did not ring")
            eventually(lambda: "Missed Jevons call" in dump_notes(), "A timed-out call left no missed notification", seconds=35)

            # A call that comes and goes while the app is not running.
            issue("owner-call " + json.dumps({"Reason": EXPIRED_REASON, "Delay": 3, "Window": 4}))
            eventually(lambda: len(re.findall(r"lab: owner-call \w+", log.read_text())) > 1, "Lab did not record the call")
            pad.shell("am", "force-stop", pad.PACKAGE)
            time.sleep(8)
            assert EXPIRED_REASON not in dump_notes(), "The stopped app posted something"
            pad.shell("am", "start", "-n", pad.ACTIVITY)
            eventually(lambda: EXPIRED_REASON in dump_notes(), "A call that expired while closed left no notice")
            assert not re.search(r"android\.callType=(?:Integer \()?1\b", dump_notes()), "An expired call rang"
            print("PASS locked Telecom call, microphone closed after mute, a new bundle, hang-up and restart with hands-free "
                  "offered back, and missed test call")
        except Exception:
            try:
                print("The pad's last events:", *pad_events(root)[-80:], sep="\n  ")
            except Exception as error:  # The failure above is the one to report.
                print("The pad's events could not be read:", error)
            raise
        finally:
            lab.terminate()
            lab.wait(timeout=10)


if __name__ == "__main__":
    main()
