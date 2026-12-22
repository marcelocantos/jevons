# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Settings keeps the open page through a live resize, with both ways in and Back.

Run the settings-android-lab or settings-ios-lab cv target. Only private,
silent devices, each paired to its own loopback service. No message is sent.
"""

import argparse
import os
import tempfile
import time
from pathlib import Path

import android_resume_journey as base
from android_layout_journey import DRAFT, composer, type_draft
from android_wiped_journey import labelled, left_handed, press
from ios_composer_journey import Journey
from usage_trend_journey import screenshot


def android(args):
    base.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Use lab_emulator.py")
    base.adb("install", "-r", args.apk, timeout=180)

    # A lab topic arriving at launch can leave a notification over the gear.
    base.shell("settings", "put", "global", "heads_up_notifications_enabled", "0")
    base.shell("settings", "put", "secure", "show_ime_with_hard_keyboard", "1")

    def tap(label, nodes=None):
        press(labelled(label)(nodes) if nodes is not None else base.wait_for(label, labelled(label)))

    def check(name, *visible, absent=()):
        def ready(nodes):
            return nodes if all(labelled(w)(nodes) is not None for w in visible) and all(
                labelled(w)(nodes) is None for w in absent) else None

        nodes = base.wait_for(name, ready, timeout=25)
        screenshot(args.shots / (name + ".png"))
        print("PASS", name, flush=True)
        return nodes

    def back():
        base.shell("input", "keyevent", "KEYCODE_BACK")

    contents = "Layout"
    voice = "voiceSettings"
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
        lab, port, code = base.start_lab(args.lab, scratch)
        try:
            base.pair(args.port, port, code)
            base.adb("emu", "fold")
            for mode, night in (("light", "no"), ("dark", "yes")):
                base.shell("cmd", "uimode", "night", night)
                # Only a gear still visible on the chat can be retried. A second
                # tap at its old position on the open sheet could hit Done.
                for attempt in range(3):
                    tap("Settings")
                    nodes = base.nodes()
                    if labelled("Settings")(nodes) is None or labelled(contents)(nodes) is not None:
                        break
                nodes = check(f"cover-contents-{mode}", contents, "Voice", absent=(voice,))
                tap("Voice", nodes)
                check(f"cover-voice-{mode}", voice, "Back", absent=(contents,))
                back()
                check(f"cover-back-{mode}", contents, absent=(voice,))
                back()
                base.expect_chat("after Back from contents")
                if mode == "light":
                    type_draft()
                    screenshot(args.shots / "cover-keyboard.png")
                tap("Settings")
                tap("Voice")
                check(f"voice-{mode}", voice, "Back", absent=(contents,))
                base.adb("emu", "unfold")
                nodes = check(f"unfolded-voice-{mode}", voice, contents, absent=("Back",))
                tap(contents, nodes)
                check(f"unfolded-layout-{mode}", "Left-handed", "Voice", absent=(voice,))
                if mode == "light":
                    press(base.wait_for("the hand switch", left_handed))
                    base.wait_for("left-handed", lambda ns: True if (s := left_handed(ns)) is not None
                                  and s.get("checked") == "true" else None)
                base.adb("emu", "fold")
                check(f"folded-layout-{mode}", "Left-handed", "Back", absent=("Voice",))
                tap("Back")
                tap("Voice")
                base.adb("emu", "unfold")
                check(f"sidebar-{mode}", voice, contents)
                base.shell("wm", "size", "2560x1920")
                time.sleep(1)
                check(f"tablet-voice-{mode}", voice, contents)
                base.shell("wm", "size", "reset")
                base.adb("emu", "fold")
                check(f"refolded-voice-{mode}", voice, "Back", absent=(contents,))
                if mode == "dark":
                    base.shell("settings", "put", "system", "font_scale", "1.5")
                    time.sleep(1)
                    check("cover-large", voice, "Back")
                tap("Done")
                base.expect_chat("after Done")
                base.wait_for("the draft after Settings", lambda ns: True if (field := composer(ns)) is not None
                              and field.get("text") == DRAFT else None)
        except BaseException:
            screenshot(args.shots / "android-failure.png")
            raise
        finally:
            lab.terminate()
            lab.wait()


def ipad(args):
    with tempfile.TemporaryDirectory(dir=args.shots) as scratch:
        j = Journey(args, Path(scratch))
        try:
            j.boot()
            j.launch(j.serve())
            j.ready()

            def tap(words):
                j.tap(j.until(words, lambda: next((e for e in j.elements() if words in j.words(e)), None)))

            for mode in ("light", "dark"):
                j.simctl("ui", j.udid, "appearance", mode)
                tap("Settings")
                j.until("sidebar and Voice", lambda: j.seen("Layout") and j.seen("Send after a pause"))
                j.shot("ipad-voice-" + mode)
                tap("Layout")
                j.until("sidebar and Layout", lambda: j.seen("Left-handed") and j.seen("Connections"))
                j.shot("ipad-layout-" + mode)
                tap("Done")
                j.ready()
                j.say("Settings on iPad in " + mode)
        except BaseException:
            if j.udid:
                j.shot("ipad-failure")
            raise
        finally:
            j.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--lab", default="bin/jevons")
    parser.add_argument("--shots", type=Path, default=Path.home() / ".local/share/jevons-shots/settings-toc")
    parser.add_argument("--apk", default="android/app/build-lab/outputs/apk/debug/app-debug.apk")
    parser.add_argument("--port", type=int, default=17509)
    parser.add_argument("--app")
    parser.add_argument("--device", default="iPad Pro 11-inch (M5)")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    args = parser.parse_args()
    args.shots.mkdir(parents=True, exist_ok=True)
    if args.app:
        ipad(args)
    else:
        android(args)
