# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Practice geofences with the app left, the screen off, doze, location off and a reboot (🎯T1503).

One private emulator (scripts/lab_emulator.py), invented places in open water, a scratch service.
It never touches the live service or the owner's phones. Usage, inside lab_emulator:

    python scripts/android_geofence_confirm_journey.py APK SHOTS [phase ...]

Phases: cross (app swiped away, screen off), answer, location, doze, reboot. Times are seconds from
the first fix inside the circle to the first observation the phone recorded.
"""

import json
import os
import sys
import tempfile
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import android_practice_journey as pj  # noqa: E402
import android_send_journey as send  # noqa: E402
import usage_trend_journey as ui  # noqa: E402

j = send.base
INNER = -50  # metres west of a centre, well inside its 300 m circle
FAR = -3500
CENTRES = {"Island": 0, "Hill": 22239, "Ridge": 44478}  # metres east; thousandths of a degree 0, 200, 400
RULES = {"Arrival": "Island", "Visit": "Hill", "Later": "Ridge"}
LIMIT = 300


def stamp(what):
    print(f"[{time.strftime('%H:%M:%S')}] {what}", flush=True)


def snapshot(root):
    db = send.pull_bytes(send.DEVICE_DB, root / "device")
    rows = send.query(db, "SELECT kind,name,value FROM practice_observation")
    out = {"decision": {}, "outcome": {}, "day": {}, "coverage": None, "place": {}}
    for kind, name, value in rows:
        data = json.loads(value)
        if kind == "decision":
            out["decision"][data.get("rule", name)] = data
        elif kind == "outcome":
            out["outcome"][name] = data
        elif kind == "day":
            out["day"] = data
        elif kind == "coverage":
            out["coverage"] = data
        elif kind == "place":
            out["place"][name] = data
    return out


def screen_off():
    j.shell("input", "keyevent", "KEYCODE_HOME")
    j.shell("input", "keyevent", "KEYCODE_SLEEP")
    deadline = time.monotonic() + 15
    while "mWakefulness=Asleep" not in j.shell("dumpsys", "power"):
        assert time.monotonic() < deadline, "display did not sleep"
        time.sleep(0.5)


def swipe_away():
    """What the owner does to close the app: the task leaves recents and its window is destroyed."""
    j.shell("input", "keyevent", "KEYCODE_HOME")
    time.sleep(1)
    j.shell("input", "keyevent", "KEYCODE_APP_SWITCH")
    time.sleep(2)
    j.shell("input", "swipe", "1422", "800", "1422", "60", "150")
    time.sleep(2)
    assert j.PACKAGE not in "".join(
        line for line in j.shell("dumpsys", "activity", "activities").splitlines() if "Hist" in line), "task still there"
    j.shell("input", "keyevent", "KEYCODE_HOME")


def wake_screen():
    j.shell("input", "keyevent", "KEYCODE_WAKEUP")
    j.shell("wm", "dismiss-keyguard")


def settle(root, why, limit=150):
    """Let the phone's own start-up samples finish, so a later decision is the crossing's."""
    began = time.monotonic()
    last, since = None, began
    while time.monotonic() - began < limit:
        pj.move(FAR)  # the emulator only reports a fix when it is told one
        state = snapshot(root)
        if (state["coverage"] or {}).get("reason") == "ended":
            break
        # Closing the window ends a burst without a row saying so: no new fix for 40 s is quiet.
        if state["day"].get("fixes") != last:
            last, since = state["day"].get("fixes"), time.monotonic()
        elif time.monotonic() - since > 40:
            break
        time.sleep(5)
    state = snapshot(root)
    stamp(f"quiet after {time.monotonic() - began:.0f}s ({why}): day={state['day']} coverage={state['coverage']}")
    return state


def cross(root, centre, rule, label):
    """Put the fix inside the circle and time how long the rule takes to decide with nobody looking."""
    before = snapshot(root)
    edges0, wakes0 = before["day"].get("edges", 0), before["day"].get("wakes", 0)
    east = CENTRES[centre] + INNER
    began = time.monotonic()
    t_edge = t_wake = t_decision = None
    pj.move(east)
    while time.monotonic() - began < LIMIT:
        time.sleep(3)
        pj.move(east)
        state = snapshot(root)
        elapsed = time.monotonic() - began
        if t_wake is None and state["day"].get("wakes", 0) > wakes0:
            t_wake = elapsed
        if t_edge is None and state["day"].get("edges", 0) > edges0:
            t_edge = elapsed
        if (state["decision"].get(rule) or {}).get("fired"):
            t_decision = elapsed
            break
    state = snapshot(root)
    stamp(f"{label}: first wake {t_wake and round(t_wake)}s, first circle edge {t_edge and round(t_edge)}s, "
          f"decision {t_decision and round(t_decision)}s; day={state['day']} decision={state['decision'].get(rule)}")
    return state, t_decision


def card_words():
    keep = ("Watching", "watching", "Starting", "Paused", "location", "Location", "registration", "Coverage", "Sampling",
            "Last check", "Would have", "No decision", "unknown", "paused", "Retry", "Remove", "Saved")
    return [n.get("text") for n in j.nodes() if n.get("text") and any(k in n.get("text") for k in keep)]


def open_card(shots, name):
    wake_screen()
    j.launch_from_launcher()
    node = j.wait_for("Practice entry", lambda found: send.find_text(found, "Practice"))
    if send.find_text(j.nodes(), "Arrival") is None and send.find_text(j.nodes(), "Visit") is None:
        send.tap(node)
    time.sleep(2)
    words = card_words()
    ui.screenshot(shots / f"{name}.png")
    stamp(f"card {name}: {words}")
    return words


def main():
    apk, shots, phases = sys.argv[1], Path(sys.argv[2]), sys.argv[3:] or ["cross", "answer", "location", "doze", "reboot"]
    serial = os.environ["ANDROID_SERIAL"]
    j.adb_serial = ui.j.adb_serial = serial
    shots.mkdir(parents=True, exist_ok=True)
    subprocess_run = __import__("subprocess").run
    subprocess_run(["adb", "-s", serial, "uninstall", j.PACKAGE], capture_output=True)
    j.adb("install", "-r", apk, timeout=180)
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as work:
        root = Path(work)
        lab, port, code = pj.start(root)
        try:
            j.pair(pj.PORT, port, code)
            for perm in ("ACCESS_COARSE_LOCATION", "ACCESS_FINE_LOCATION", "ACCESS_BACKGROUND_LOCATION", "ACTIVITY_RECOGNITION"):
                j.shell("pm", "grant", j.PACKAGE, "android.permission." + perm)
            pj.move(FAR)
            for name, east in (("Island", 0), ("Hill", 200), ("Ridge", 400)):
                lab.stdin.write("practice " + json.dumps(dict(op="place", name=name, place=dict(north=0, east=east, radius=300))) + "\n")
            for rule, place in RULES.items():
                lab.stdin.write("practice " + json.dumps(dict(op="rule", name=rule, rule=dict(when=["inside", place], action="signal"))) + "\n")
            lab.stdin.flush()
            send.tap(pj.visible("Practice"))
            pj.visible("Arrival")
            began = time.monotonic()
            try:
                j.wait_for("Watching", lambda found: send.find_text(found, "Watching"), timeout=240)
                stamp(f"watching after {time.monotonic() - began:.0f}s; card={card_words()}")
            except AssertionError:
                stamp(f"NOT watching 240s after the rules arrived; card={card_words()}")
                raise
            ui.screenshot(shots / "watching.png")

            if "cross" in phases:
                swipe_away()
                screen_off()
                settle(root, "app swiped away, screen off")
                cross(root, "Island", "Arrival", "Island, app swiped away, screen off")
            if "answer" in phases:
                words = open_card(shots, "decision")
                send.tap(pj.visible("That was right"))
                time.sleep(2)
                state = snapshot(root)
                stamp(f"answered: {[o['reason'] for o in state['outcome'].values()]}")
            if "location" in phases:
                words = open_card(shots, "before-location-off")
                j.shell("cmd", "location", "set-location-enabled", "false")
                began = time.monotonic()
                try:
                    j.wait_for("Turn on location", lambda found: send.find_text(found, "Turn on location"), timeout=60)
                    stamp(f"location off shown after {time.monotonic() - began:.1f}s: {card_words()}")
                except AssertionError as e:
                    stamp(f"location off NOT shown: {card_words()}")
                ui.screenshot(shots / "location-off.png")
                j.shell("cmd", "location", "set-location-enabled", "true")
                began = time.monotonic()
                try:
                    j.wait_for("watching again", lambda found: (send.find_text(found, "Turn on location") is None
                                              and send.find_text(found, "Not watching") is None) or None, timeout=90)
                    stamp(f"watching again after {time.monotonic() - began:.1f}s: {card_words()}")
                except AssertionError:
                    stamp(f"NOT watching again 90s after location came back: {card_words()}")
                ui.screenshot(shots / "location-on.png")
            if "doze" in phases:
                pj.move(CENTRES["Island"] + FAR)
                swipe_away()
                screen_off()
                j.shell("dumpsys", "battery", "unplug")
                j.shell("dumpsys", "deviceidle", "force-idle")
                stamp("deep doze: " + j.shell("dumpsys", "deviceidle", "get", "deep").strip())
                time.sleep(60)
                cross(root, "Hill", "Visit", "Hill, app swiped away, screen off, forced doze")
                stamp("deep doze after: " + j.shell("dumpsys", "deviceidle", "get", "deep").strip())
                j.shell("dumpsys", "deviceidle", "unforce")
                j.shell("dumpsys", "battery", "reset")
            if "reboot" in phases:
                pj.move(CENTRES["Hill"] + FAR)
                time.sleep(3)
                stamp("rebooting")
                j.adb("reboot")
                j.adb("wait-for-device", timeout=300)
                began = time.monotonic()
                while j.shell("getprop", "sys.boot_completed", check=False).strip() != "1":
                    assert time.monotonic() - began < 300, "no boot"
                    time.sleep(2)
                stamp(f"booted after {time.monotonic() - began:.0f}s; app not opened")
                time.sleep(90)
                screen_off()
                cross(root, "Ridge", "Later", "Ridge, after reboot, app never opened, screen off")
                open_card(shots, "after-reboot")
        finally:
            try:
                ui.screenshot(shots / "last.png")
            finally:
                lab.terminate()
                lab.wait(timeout=10)


if __name__ == "__main__":
    main()
