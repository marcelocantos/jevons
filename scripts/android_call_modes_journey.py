# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The three kinds of call on a muted Fold emulator: an alert that says itself and hangs up with
the microphone closed, a question answered by its button, a call kept quiet by Do Not Disturb
(and a critical one that rings anyway), a missed question's card, and the owner's two test calls.
"""

import argparse
import json
import os
import re
import tempfile
from pathlib import Path

import android_owner_call_journey as call
import android_resume_journey as pad


ALERT = "Your tea is ready."
QUESTION = "Test: tea or coffee?"
QUIET = "A quiet reminder"
CRITICAL = "A critical reminder"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", required=True)
    parser.add_argument("--port", required=True, type=int)
    parser.add_argument("--apk", required=True)
    parser.add_argument("--shots", default="")
    args = parser.parse_args()
    if (not args.serial.startswith("emulator-") or os.environ.get("ANDROID_SERIAL") != args.serial
            or not os.environ.get("JEVONS_EMULATOR_DIR")):
        raise SystemExit("Use the isolated, muted caller journey emulator")
    pad.adb_serial = args.serial
    pad.adb("install", "-r", args.apk, timeout=180)
    shots = Path(args.shots) if args.shots else None

    def shot(name):
        if shots:
            shots.mkdir(parents=True, exist_ok=True)
            pad.shell("screencap", "-p", "/sdcard/shot.png")
            pad.adb("pull", "/sdcard/shot.png", str(shots / (name + ".png")))

    with tempfile.TemporaryDirectory(prefix="jevons-call-modes-") as directory:
        root = Path(directory)
        log = root / "lab.log"
        with log.open("w") as stream:
            lab, port, code = pad.start_lab(str(pad.ROOT / "bin" / "jevons"), root / "backend", stderr=stream)
        try:
            pad.pair(args.port, port, code)
            pad.shell("cmd", "appops", "set", pad.PACKAGE, "USE_FULL_SCREEN_INTENT", "allow")
            call.settings()
            call.click("Fix Jevons phone account")
            pad.wait_for("phone account ready", lambda n: pad.with_text(n, "Jevons phone account is ready."))
            call.settings("voice/recognition")
            call.click("With Soniox")
            call.click("Done")

            def issue(text):
                lab.stdin.write(text + "\n")
                lab.stdin.flush()

            def notes():
                return pad.shell("dumpsys", "notification", "--noredact")

            def mic_open():
                services = pad.shell("dumpsys", "activity", "services", pad.PACKAGE)
                return any("ConversationService" in b.partition("\n")[0] and "isForeground=true" in b
                           for b in services.split("* ServiceRecord{"))

            def ongoing():
                return bool(re.search(call.ONGOING_CALL, notes()))

            def place(**request):
                # A short life of its own skips the five-minute spacing between calls.
                request.setdefault("Window", 45)
                count = len(re.findall(r"lab: owner-call \w+", log.read_text()))
                if request.pop("Asleep", True):
                    sleep()
                issue("owner-call " + json.dumps(request))
                found = call.eventually(
                    lambda: re.findall(r"lab: owner-call (\w+)", log.read_text())[count:], "Lab did not record the call")
                return found[0]

            def status(id_, want):
                def check():
                    issue("owner-call-status " + id_)
                    return f"owner-call-status {id_} {want}" in log.read_text()
                call.eventually(check, f"The call never came to {want}", seconds=40)

            # A locked, dark Fold, as the owner's usually is when a call comes: asleep before it
            # rings, so the call's own screen wakes it.
            def sleep():
                pad.shell("input", "keyevent", "KEYCODE_SLEEP")

            def answer():
                call.click("Answer")

            # Answered and under way, so that "over" below is not true before it began.
            def under_way():
                call.eventually(ongoing, "The answered call has no ongoing card")

            def unlock():
                pad.shell("wm", "dismiss-keyguard")

            def seen(text):
                pad.wait_for(text, lambda n: pad.with_text(n, text))

            # Alert: said, never listened for, hung up by itself.
            alert = place(Reason=ALERT, Mode="alert")
            call.eventually(lambda: ALERT in notes(), "The alert did not ring")
            answer()
            under_way()
            shot("alert")
            assert not mic_open(), "An alert opened the microphone"
            try:
                call.eventually(lambda: not ongoing(), "", seconds=30)
                print("The alert hung itself up once said")
            except AssertionError:
                # No voice on this image: the words stay up to be read.
                assert not mic_open(), "An alert opened the microphone"
                seen("Jevons alert")
                call.click("Hang up")
                print("The alert could not be spoken here and stayed up to be read")
            status(alert, "ended")
            unlock()

            # Ask: the question and its answers on the call; a tap answers.
            ask = place(Reason=QUESTION, Mode="ask", Answers=["tea", "coffee"])
            call.eventually(lambda: QUESTION in notes(), "The question did not ring")
            answer()
            pad.wait_for("the answer buttons", lambda n: pad.with_text(n, "coffee"))
            shot("ask")
            call.click("coffee")
            status(ask, 'ended "confirmed" "coffee"')
            call.eventually(lambda: not ongoing(), "An answered question did not hang up", seconds=30)
            assert not mic_open(), "The microphone stayed open after the question"
            unlock()

            # Do Not Disturb: a normal call waits as a notice, a critical one rings.
            pad.shell("cmd", "notification", "set_dnd", "priority")
            quiet = place(Reason=QUIET, Mode="ask", Answers=["tea", "coffee"], Asleep=False)
            status(quiet, 'missed "dnd"')
            assert not ongoing(), "A normal call rang during Do Not Disturb"
            call.eventually(lambda: QUIET in notes(), "The quiet call left no notice")
            critical = place(Reason=CRITICAL, Mode="alert", Urgency="critical", Window=30)
            call.eventually(lambda: re.search(r"android\.callType=(?:Integer \()?1\b", notes()),
                            "A critical call did not ring during Do Not Disturb")
            status(critical, "missed")
            pad.shell("cmd", "notification", "set_dnd", "off")

            # The card a missed question becomes.
            pad.shell("input", "keyevent", "KEYCODE_WAKEUP")
            unlock()
            pad.shell("am", "start", "-n", pad.ACTIVITY)
            issue("owner-call-card " + QUESTION)
            pad.shell("am", "start", "-a", "android.intent.action.VIEW", "-d", "jevons://topic/context:call/lab",
                      "-n", pad.ACTIVITY)
            pad.wait_for("the card's buttons", lambda n: pad.with_text(n, "coffee"))
            shot("card")

            # The owner's two test calls.
            for button, screen, name in (("Try an alert call", "Test alert: your tea is ready.", "test-alert"),
                                         ("Try a question call", QUESTION, "test-ask")):
                call.settings()
                call.click(button)
                sleep()
                call.eventually(lambda: screen in notes(), button + " did not ring")
                answer()
                under_way()
                if name == "test-ask":
                    call.click("tea")
                call.eventually(lambda: not ongoing(), button + " did not hang up", seconds=30)
                shot(name)
                assert not mic_open(), f"The microphone stayed open after {button}"
                unlock()
            print("PASS alert, question, Do Not Disturb, missed-question card and both test calls")
        except Exception:
            shot("failure")
            try:
                print("The pad's last events:", *call.pad_events(root)[-80:], sep="\n  ")
            except Exception as error:
                print("The pad's events could not be read:", error)
            raise
        finally:
            lab.terminate()
            lab.wait(timeout=10)


if __name__ == "__main__":
    main()
