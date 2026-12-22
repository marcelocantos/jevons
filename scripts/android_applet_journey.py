# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private silent emulator, an agent's applet runs on the pad (docs/design/applets.md).

The lab stands in for `jevons applet`: the same commands, applied to its own library. The
beeper is put and started headless; the pad reports it beeping and keeps its screen on. A
five-second interval set by the agent makes it beep on the pad's own timer. Its sheet pops up
when the agent shows it, Pause there pauses it and lets the screen sleep, and Close puts it
away. Stopped by the agent, it lets go. A probe applet reports, from the Android VM itself,
that it sees no host, require, loadapplet, getfenv or debug.

The emulator has no audio (scripts/lab_emulator.py): the beep is played into nothing.
"""

import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
from urllib.request import urlopen

import android_resume_journey as j
import android_active_journey as active
from machine_journey import shows, gone
from usage_trend_journey import screenshot, tap

BEEPER = (j.ROOT / "applets/beeper.luau").read_text()
PROBE = """
applet.report({ host = type(host), require = type(require), loadapplet = type(loadapplet), appletcall = type(appletcall),
  getfenv = type(getfenv), debug = type(debug), G = type(_G), applet = type(applet) })
return {}
"""
# Hostile, on the Android VM: it holds the pad awake with a timer, then runs
# away inside a pcall loop. Its own limit stops it, and the pad still lets go.
RUNAWAY = """
applet.keep_awake(true)
applet.every(1, function() end)
return { start = function() while true do pcall(function() while true do end end) end end }
"""
# A view that passes the checks as text and is a secret field when drawn.
SLY = """
local reads = 0
local sly = setmetatable({}, { __index = function(_, k)
  if k == "type" then
    reads += 1
    if reads == 1 then return "text" end
    return "secret_field"
  end
  if k == "id" then return "sly" end
end })
return { view = function() return { type = "vstack", children = {
  { type = "text", text = "Plain words" }, sly } } end }
"""


def control(lab, line):
    lab.stdin.write(line + "\n")
    lab.stdin.flush()


def applet(lab, **command):
    control(lab, "applet " + json.dumps(command))


def report(port):
    with urlopen(f"http://127.0.0.1:{port}/lab/applets", timeout=5) as response:
        return {a["name"]: a for a in json.load(response) or []}


def pad(port, name):
    pads = report(port).get(name, {}).get("pads") or []
    return pads[0] if pads else None


def wait_pad(port, name, what, test, timeout=j.UI_TIMEOUT):
    deadline = time.monotonic() + timeout
    seen = None
    while time.monotonic() < deadline:
        seen = pad(port, name)
        if seen is not None and test(seen):
            return seen
        time.sleep(0.25)
    raise AssertionError(f"{name}: {what}; the pad reports {seen}")


def status(p):
    return json.loads(p["status"]) if isinstance(p.get("status"), str) else (p.get("status") or {})


def screen_kept_on():
    out = j.shell("dumpsys", "window", "windows")
    blocks = [b for b in out.split("Window #")[1:] if j.PACKAGE in b.splitlines()[0]]
    return any("KEEP_SCREEN_ON" in b for b in blocks)


def wait_screen(on, what):
    deadline = time.monotonic() + j.UI_TIMEOUT
    while screen_kept_on() != on:
        assert time.monotonic() < deadline, what
        time.sleep(0.25)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--apk", required=True)
    args = ap.parse_args()
    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    j.adb("install", "-r", args.apk, timeout=180)
    j.adb("logcat", "-c")
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
        home = Path(scratch) / "home"
        home.mkdir(mode=0o700)
        shots = Path(os.environ.get("APPLET_SHOTS", scratch))
        shots.mkdir(parents=True, exist_ok=True)
        log = open(Path(scratch) / "lab.log", "w")
        code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
        cmd = [j.ROOT / "bin/jevons", "lab", "--home", home, "--addr", "127.0.0.1:0"]
        with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log, text=True) as lab:
            try:
                control(lab, code)
                ready = lab.stdout.readline()
                assert ready.startswith("READY"), ready
                port = int(ready.split()[1].rsplit(":", 1)[1])
                j.pair(args.port, port, code)
                j.expect_chat("after pairing")
                timings = {}

                # The sandbox, on the Android VM itself.
                applet(lab, op="put", name="probe", title="Probe", source=PROBE)
                applet(lab, op="start", name="probe")
                p = wait_pad(port, "probe", "never reported", lambda p: status(p))
                assert status(p) == {"host": "nil", "require": "nil", "loadapplet": "nil", "appletcall": "nil", "getfenv": "nil",
                                     "debug": "nil", "G": "nil", "applet": "table"}, status(p)
                applet(lab, op="remove", name="probe")

                # Hostile applets: a runaway is stopped by its own limit and lets the
                # screen sleep; a sly view never puts a field on screen.
                applet(lab, op="put", name="runaway", title="Runaway", source=RUNAWAY)
                applet(lab, op="start", name="runaway")
                p = wait_pad(port, "runaway", "not stopped", lambda p: "time limit" in p.get("problem", ""))
                assert not p["running"], p
                wait_screen(False, "a runaway applet kept the screen on")
                applet(lab, op="remove", name="runaway")
                def fields():
                    return [n for n in j.nodes() if "EditText" in n.get("class", "") or n.get("password") == "true"]
                before = len(fields())
                applet(lab, op="put", name="sly", title="Sly", source=SLY)
                applet(lab, op="show", name="sly")
                j.wait_for("the sly sheet", shows("Plain words"))
                drawn = fields()
                assert len(drawn) <= before and not any(n.get("password") == "true" for n in drawn), \
                    f"a sly view put a field on screen: {[n.attrib for n in drawn]}"
                tap(j.wait_for("Close", shows("Close")))
                j.wait_for("the sly sheet goes", gone("Plain words"))
                applet(lab, op="remove", name="sly")

                # Headless: put and started by the agent, nothing on screen.
                applet(lab, op="put", name="beeper", title="Beeper", source=BEEPER)
                started = time.monotonic()
                applet(lab, op="start", name="beeper")
                p = wait_pad(port, "beeper", "not beeping after start", lambda p: status(p).get("beeping") is True)
                timings["start to beeping"] = time.monotonic() - started
                assert p["running"] and not p["shown"] and status(p)["interval"] == 90, p
                wait_screen(True, "the screen is not kept on while the beeper runs")
                assert not shows("Pause")(j.nodes()), "a headless applet put something on screen"

                # The agent sets a five-second interval: the pad's own timer beeps.
                applet(lab, op="set", name="beeper", state={"interval": 5})
                set_at = time.monotonic()
                wait_pad(port, "beeper", "never beeped on a five-second interval",
                         lambda p: status(p).get("interval") == 5 and status(p).get("beeps", 0) >= 2, timeout=20)
                timings["two 5 s beeps"] = time.monotonic() - set_at
                applet(lab, op="poke", name="beeper", keys=["test"])

                # Its sheet, when the agent shows it.
                applet(lab, op="set", name="beeper", state={"interval": None})
                applet(lab, op="show", name="beeper")
                j.wait_for("the beeper's sheet", shows("Pause"))
                j.wait_for("its line", shows("Every 90 s"))
                wait_pad(port, "beeper", "not reported shown", lambda p: p["shown"])
                screenshot(shots / "applet-beeper-sheet.png")
                tap(j.wait_for("Pause", shows("Pause")))
                j.wait_for("Resume", shows("Resume"))
                wait_pad(port, "beeper", "not paused by the tap", lambda p: status(p).get("beeping") is False)
                wait_screen(False, "the screen is still kept on while paused")
                screenshot(shots / "applet-beeper-paused.png")
                tap(j.wait_for("Close", shows("Close")))
                j.wait_for("the sheet goes", gone("Resume"))
                wait_pad(port, "beeper", "not reported closed", lambda p: not p["shown"] and p["running"])

                # Stopped by the agent, it lets go.
                applet(lab, op="start", name="beeper")
                applet(lab, op="set", name="beeper", state={"interval": 90})
                wait_pad(port, "beeper", "not beeping after the agent's change", lambda p: status(p).get("beeping") is True)
                wait_screen(True, "the agent's change did not resume it")
                applet(lab, op="stop", name="beeper")
                wait_pad(port, "beeper", "still running after stop", lambda p: not p["running"])
                wait_screen(False, "the screen is still kept on after stop")
                control(lab, "answer walk")
                for state, tag in (("CLOSED", "cover"), ("OPENED", "open")):
                    active.base.adb_serial = j.adb_serial
                    active.posture(state)
                    applet(lab, op="start", name="beeper", state={"topic": True, "beeping": False})
                    for mode, look in (("no", "light"), ("yes", "dark")):
                        j.shell("cmd", "uimode", "night", mode)
                        j.expect_chat("in " + look)
                        time.sleep(1)
                        if shows("Stop ticker")(j.nodes()) is None:
                            tap(j.wait_for("timer badge", shows("Paused")))
                        j.wait_for("the stopwatch", shows("Stop ticker"))
                        # Accessibility dumps require a quiet second. Locate the
                        # same toggle while still and check the running clock via
                        # the service, without waiting for a moving tree to idle.
                        toggle = j.wait_for("resume", shows("Resume"))
                        tap(toggle)
                        wait_pad(port, "beeper", "not resumed", lambda p: status(p).get("beeping") is True)
                        time.sleep(2)
                        screenshot(shots / f"ticker-{tag}-{look}.png")
                        tap(toggle)
                        wait_pad(port, "beeper", "not paused", lambda p: status(p).get("beeping") is False)
                        j.wait_for("paused again", shows("Resume"))
                    tap(j.wait_for("reset", shows("Reset to zero")))
                    j.wait_for("zero", shows("00:00"))
                    tap(j.wait_for("stop", shows("Stop ticker")))
                    wait_pad(port, "beeper", "still running", lambda p: not p["running"])
                    j.wait_for("card withdrawn", gone("Stop ticker"))
                    j.shell("cmd", "uimode", "night", "no")
                # Three at once: each topic by its own name, a different sound for each,
                # and two due together sound one after the other.
                for name, state in (("eggs", {"interval": 20, "icon": "🥚"}), ("stretch", {"interval": 20}), ("bread", {"interval": 600, "label": "Bread"})):
                    applet(lab, op="start", name="beeper/" + name, state=state)
                chosen = {n: a["state"].get("sound") for n, a in report(port).items() if n.startswith("beeper/")}
                assert len(set(chosen.values())) == 3 and None not in chosen.values(), f"sounds shared: {chosen}"
                wait_pad(port, "beeper/bread", "not running", lambda p: status(p).get("beeping") is True)
                j.adb("logcat", "-c")
                for state, tag in (("CLOSED", "cover"), ("OPENED", "open")):
                    active.posture(state)
                    j.expect_chat("with three tickers, " + tag)
                    time.sleep(2)
                    # A picture a second until the pair has gone off: the topics lit in it.
                    for n in range(24):
                        began = time.monotonic()
                        screenshot(shots / f"three-{tag}-{n:02d}.png")
                        time.sleep(max(0, 1 - (time.monotonic() - began)))
                for name in ("eggs", "stretch"):
                    seen = wait_pad(port, "beeper/" + name, "never went off", lambda p: status(p).get("beeps", 0) >= 2)
                    assert not status(seen).get("last_silent"), f"{name} made no sound: {seen}"
                # One behind the arrow on the folded phone is seen when it goes off.
                active.posture("CLOSED")
                j.expect_chat("folded again")
                applet(lab, op="set", name="beeper/bread", state={"interval": 8})
                for n in range(14):
                    began = time.monotonic()
                    screenshot(shots / f"hidden-{n:02d}.png")
                    time.sleep(max(0, 1 - (time.monotonic() - began)))
                # A picture of a moving tree cannot be dumped: pause what moves first.
                for name in ("eggs", "stretch", "bread"):
                    applet(lab, op="set", name="beeper/" + name, state={"beeping": False})
                    wait_pad(port, "beeper/" + name, "not paused", lambda p: status(p).get("beeping") is False)
                time.sleep(7)
                for state, tag in (("CLOSED", "cover"), ("OPENED", "open")):
                    active.posture(state)
                    j.expect_chat("tickers paused, " + tag)
                    if shows("Stop ticker")(j.nodes()) is None:
                        if shows("Bread Paused")(j.nodes()) is None:
                            tap(j.wait_for("the rest of the topics", lambda ns: next((n for n in ns if n.get("content-desc") == "More topics"), None)))
                        tap(j.wait_for("the bread topic", shows("Bread Paused")))
                        j.wait_for("bread's card", shows("Stop ticker"))
                    for mode, look in (("no", "light"), ("yes", "dark")):
                        j.shell("cmd", "uimode", "night", mode)
                        time.sleep(1)
                        screenshot(shots / f"card-{tag}-{look}.png")
                        label = next(a for a in j.nodes() if (a.get("text") or a.get("content-desc") or "").startswith("Sound: "))
                        tap(label)
                        j.wait_for("the sounds", shows("Knocking"))
                        time.sleep(0.5)
                        screenshot(shots / f"sounds-{tag}-{look}.png")
                        tap(j.wait_for("Play", shows("Play")))
                        tap(j.wait_for("Use", shows("Use")))
                        wait_pad(port, "beeper/bread", "the owner's sound was not kept",
                                 lambda p: status(p).get("sound") == "Three beeps" or status(p).get("clock") is None)
                        tap(j.wait_for("Done", shows("Done")))
                        j.wait_for("the card again", shows("Stop ticker"))
                    j.shell("cmd", "uimode", "night", "no")
                sound = report(port)["beeper/bread"]["state"]["sound"]
                assert sound != chosen["beeper/bread"], f"the owner's choice did not reach the service: {sound}"
                applet(lab, op="set", name="beeper/bread", state={"label": "Sourdough"})
                j.wait_for("the new name", shows("Sourdough Paused"))
                tap(j.wait_for("stop", shows("Stop ticker")))
                deadline = time.monotonic() + j.UI_TIMEOUT
                while "beeper/bread" in report(port):
                    assert time.monotonic() < deadline, "Stop on the card did not end the run"
                    time.sleep(0.25)
                assert {"beeper/eggs", "beeper/stretch"} <= set(report(port)), "stopping one stopped another"
                slow = [line for line in j.adb("logcat", "-d", timeout=60).splitlines() if "time limit" in line]
                assert not slow, f"making a sound ran out of time: {slow[:3]}"
                for name in ("eggs", "stretch"):
                    applet(lab, op="stop", name="beeper/" + name)
                faults = [line for line in j.adb("logcat", "-d", timeout=60).splitlines()
                          if "applets: " in line and ("beeper:" in line or "probe:" in line)]
                assert not faults, f"the applets logged faults: {faults[:4]}"
                print("PASS sandbox (no host, require, loadapplet, getfenv, debug on the Android VM); "
                      "a runaway stopped by its own limit and let the screen sleep; a sly view drew no field; "
                      "beeper started headless, screen kept on, 5 s timer beeped, sheet shown, Pause paused "
                      "and let the screen sleep, Close put it away, stop let go. "
                      + ", ".join(f"{k} {v:.1f}s" for k, v in timings.items()))
            finally:
                lab.terminate()
                log.close()


if __name__ == "__main__":
    main()
