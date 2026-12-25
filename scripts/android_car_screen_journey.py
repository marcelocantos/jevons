# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the car mode screen says what Jevons is doing, and only that.

The owner, 2026-12-25, of a car screen whose one large line read "Hands-free off: the owner said
“mic off”": "I don't need to be told what I said, and the message should be an aside that fades
away, while the current status takes centre stage immediately."

On a private emulator, with a lab build and the lab backend:
- the lab's `show car/preview` (the request pad_open makes) puts the car screen up with car mode
  off; "Next state" steps through every state it can show, each one large word;
- what just happened ("Hands-free off") is a small line under the word, and is gone a few
  seconds later with the word unmoved; a pause's reason stands;
- nothing on it speaks of "the owner" or quotes what was said;
- "Close preview" brings the conversation back;
- car mode itself, entered by hand, shows the word and the way out, and nothing about why.

And "things to check here" (the owner, the same day: "some kind of a clear visual notification
in Car mode ... limited to things that are relevant to my presence in the car"):
- `show car/here` puts the car screen up as it stands in a car, car mode off, with one button
  that counts the cards that are for the car; a tap lists them by name, and no other card;
- car mode itself shows the same button between the word and the way out, and it goes when the
  last such card does;
- a car connecting (the host's own Bluetooth broadcast, fed to the bundle by an address only
  this journey's bundle has) makes the pad write that the owner is in a car, and the car going
  makes it take that back after the grace period. The emulator has no car: nothing else here
  stands for one.

A screenshot of each state is kept (--out). Needs an emulator (never the owner's device; the
emulator has no sound), the lab APK built with LAB_ORIGIN http://127.0.0.1:PORT, and the lab
backend (bin/jevons). Run:
    make android-car-screen-lab
"""

import argparse
import importlib.util
import json
import re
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

# The preview's states, in order: the word, and the small line under it (car.luau, PREVIEW).
# fades: the line is what just happened, and goes; otherwise it stands.
STATES = [
    ("hey-jevons", "Hey Jevons", None, False),
    ("listening", "Listening", None, False),
    ("thinking", "Thinking", None, False),
    ("speaking", "Speaking", None, False),
    ("hands-free-off", "Hey Jevons", "Hands-free off", True),
    ("hands-free-off-why", "Hey Jevons", "Hands-free off: nothing said for 30 s", True),
    ("paused", "Paused", "Another app is using the microphone", False),
    ("mic-in-use", "Mic in use", None, False),
    ("not-listening", "Not listening", None, False),
]
NEXT, CLOSE, LEAVE = "Next state", "Close preview", "Leave car mode"
# An aside is shown for 4 s and gone 1.2 s later (car.luau); looked for this long after.
GONE_AFTER = 7
# Nothing on the screen speaks of the owner as someone else, or quotes what was said.
FORBIDDEN = re.compile(r"owner|[“”\"]|turned it on", re.IGNORECASE)


# The screen's containers, which the host names by their ids for accessibility: not words.
CONTAINERS = ("carMode", "car.head", "car.aside.slot", "car.checks.list")

# "Things to check here": the lab's card "Lunch" is made one for the car; "Sunday" never is.
CUE, HERE, LIST, BACK, CARD, OTHER = "1 thing to check here", "Preview: as in the car", "To check in the car", "Back", "Lunch", "Sunday"
# A car, as Android's broadcast names one: a made-up address (locally administered), car audio.
SIM_CAR = ('{ address = "02:00:00:AA:BB:01", name = "Journey car", bond_state = "bonded", '
           'class = { device_value = 0x0420 } }')
# The two addresses this journey's own bundle adds: each feeds the bundle the broadcast the host
# would (system.dispatch), and nothing else. No shipped bundle has them.
SIM_LUAU = """
	if rest == "journey-in" or rest == "journey-out" then
		return {
			glyph = GLYPH.car, label = "Journey car", address = "car/" .. rest,
			act = function(): (boolean, string?)
				require("system").dispatch({
					source = "broadcast", t = 0,
					name = "android.bluetooth.device.action.ACL_" .. (if rest == "journey-in" then "CONNECTED" else "DISCONNECTED"),
					data = { extras = { ["android.bluetooth.device.extra.DEVICE"] = %s } },
				})
				return true, nil
			end,
		}
	end
""" % SIM_CAR
SIM_AT = 'deeplink.kind("car", function(rest: string, by: string): any?\n'
REPORT = re.compile(r"lab: presence report car car_bluetooth (\S+) (\S+)")
# The grace period before a car that went is said to have gone (car.luau, GRACE), in seconds.
GRACE = 30


def sim_bundle():
    modules = {p.stem: p.read_text() for p in (ROOT / "internal/padmod/bundle").glob("*.luau")}
    assert modules["targets"].count(SIM_AT) == 1, "targets.luau no longer registers the car's addresses as this journey expects"
    modules["targets"] = modules["targets"].replace(SIM_AT, SIM_AT + SIM_LUAU)
    return modules


def texts(found):
    return [t for t in base.visible_text(found) if t and t not in CONTAINERS]


def labelled(found, label):
    node = base.with_text(found, label)
    return node if node is not None else base.with_description(found, label)


def top(node):
    return int(node.get("bounds").replace("][", ",").strip("[]").split(",")[1])


def clean(found, where):
    shown = texts(found)
    bad = [t for t in shown if FORBIDDEN.search(t)]
    assert not bad, f"{where}: {bad}"
    return shown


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
        sending.SHOTS = Path(args.out)

    scratch = Path(tempfile.mkdtemp(prefix="jevons-car-screen-"))
    base.adb("install", "-r", args.apk, timeout=180)
    # The emulator has no sound device; the volumes are at nothing as well.
    for stream in ("1", "2", "3", "4", "5"):
        base.shell("cmd", "media_session", "volume", "--stream", stream, "--set", "0", check=False)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"), stderr=(scratch / "lab.log").open("w"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        time.sleep(3)
        base.dismiss_topic_card()

        # The preview, with no tap: the request an agent's pad_open makes.
        lab.stdin.write("show car/preview\n")
        lab.stdin.flush()
        base.wait_for("the car screen preview", lambda f: labelled(f, NEXT), timeout=60)
        for n, (name, word, line, fades) in enumerate(STATES, 1):
            found = base.wait_for(f"{word!r} as state {n}", lambda f: f if labelled(f, word) is not None
                                  and labelled(f, f"Preview {n} of {len(STATES)}") is not None
                                  and (line is None or labelled(f, line) is not None) else None, timeout=20)
            sending.shot(f"{n:02d}-{name}")
            shown = clean(found, f"state {n}")
            others = [t for t in shown if t not in (word, line, NEXT, CLOSE, f"Preview {n} of {len(STATES)}", "Jevons")]
            assert not others, f"state {n} shows more than its word: {others}"
            assert top(labelled(found, NEXT)) + 150 < top(labelled(found, CLOSE)), "the two buttons sit well apart"
            if fades:
                at = top(labelled(found, word))
                time.sleep(GONE_AFTER)
                later = base.nodes()
                assert labelled(later, line) is None, f"{line!r} is still shown {GONE_AFTER} s on"
                assert labelled(later, word) is not None and top(labelled(later, word)) == at, \
                    "the word stays where it was when the aside goes"
                sending.shot(f"{n:02d}-{name}-faded")
            elif line:
                time.sleep(GONE_AFTER)
                assert labelled(base.nodes(), line) is not None, f"a pause's reason stands: {line!r} went"
            print(f"PASS state {n}: {word}" + (f" / {line}" if line else ""), flush=True)
            base.shell("input", "tap", *map(str, base.center(labelled(base.nodes(), NEXT))))
        base.wait_for("round to the first state again", lambda f: labelled(f, f"Preview 1 of {len(STATES)}"), timeout=20)
        base.shell("input", "tap", *map(str, base.center(labelled(base.nodes(), CLOSE))))
        base.wait_for("the conversation, after the preview", lambda f: f if labelled(f, NEXT) is None
                      and labelled(f, "Car mode") is not None else None, timeout=20)
        sending.shot("10-closed")
        print("PASS the preview closes to the conversation, car mode never on", flush=True)

        # Car mode itself, by hand: the word and the way out, nothing about why it is on.
        for _ in range(3):
            found = base.nodes()
            if labelled(found, LEAVE) is not None:
                break
            car = base.with_description(found, "Car mode")
            if car is not None:
                base.shell("input", "tap", *map(str, base.center(car)))
            time.sleep(2)
        found = base.wait_for("car mode's own screen", lambda f: f if labelled(f, LEAVE) is not None else None, timeout=20)
        sending.shot("11-car-mode")
        shown = [t for t in clean(found, "car mode") if t != "Jevons"]
        assert len(shown) == 2 and LEAVE in shown, f"car mode shows its word and the way out only: {shown}"
        print("PASS car mode itself:", shown, flush=True)
        base.shell("input", "tap", *map(str, base.center(labelled(found, LEAVE))))
        base.wait_for("the conversation, after car mode", lambda f: f if labelled(f, LEAVE) is None
                      and labelled(f, "Car mode") is not None else None, timeout=20)

        def control(line):
            lab.stdin.write(line + "\n")
            lab.stdin.flush()

        def tap(label):
            base.shell("input", "tap", *map(str, base.center(labelled(base.nodes(), label))))

        def all_of(*labels):
            return lambda f: f if all(labelled(f, label) is not None for label in labels) else None

        def the_list(where):
            tap(CUE)
            found = base.wait_for(f"the cards for the car, {where}", all_of(LIST, CARD, BACK), timeout=20)
            shown = [t for t in clean(found, f"the list, {where}") if t != "Jevons"]
            assert sorted(shown) == sorted([LIST, CARD, BACK]), f"the list names the card for the car and no other: {shown}"
            return found

        # Things to check here. One card is for the car; the other never is.
        control("needs-presence picnic car")
        control("show car/here")
        found = base.wait_for("the car screen as in the car", all_of("Hey Jevons", CUE, HERE, CLOSE), timeout=60)
        sending.shot("12-here")
        shown = [t for t in clean(found, "the in-the-car preview") if t != "Jevons"]
        # What the listening is doing, and when the phrase was last heard (ears.luau, M.hearing).
        ears = [t for t in shown if re.match(r"(Listening for|Not listening:)", t)]
        assert len(ears) == 1, f"the preview says whether Hey Jevons is heard: {shown}"
        shown.remove(ears[0])
        assert sorted(shown) == sorted(["Hey Jevons", CUE, HERE, CLOSE]), f"the in-the-car preview shows more than its own: {shown}"
        assert top(labelled(found, "Hey Jevons")) < top(labelled(found, CUE)), "the state is first, the cue under it"
        assert top(labelled(found, CUE)) + 150 < top(labelled(found, CLOSE)), "the two buttons sit well apart"
        the_list("in the preview")
        sending.shot("13-here-list")
        tap(BACK)
        base.wait_for("the preview again, after the list", all_of("Hey Jevons", CUE, CLOSE), timeout=20)
        tap(CLOSE)
        base.wait_for("the conversation, after the in-the-car preview", lambda f: f if labelled(f, CLOSE) is None
                      and labelled(f, "Car mode") is not None else None, timeout=20)
        print("PASS the in-the-car preview: the cue, its one card, and back; car mode never on", flush=True)

        # Car mode itself: the word, the cue, the way out. The cue goes with the last card for the car.
        for _ in range(3):
            found = base.nodes()
            if labelled(found, LEAVE) is not None:
                break
            car = base.with_description(found, "Car mode")
            if car is not None:
                base.shell("input", "tap", *map(str, base.center(car)))
            time.sleep(2)
        found = base.wait_for("car mode with a card for the car", all_of(LEAVE, CUE), timeout=20)
        sending.shot("14-car-mode-cue")
        shown = [t for t in clean(found, "car mode with a cue") if t != "Jevons"]
        assert len(shown) == 3 and CUE in shown and LEAVE in shown and OTHER not in shown, f"car mode shows its word, the cue and the way out: {shown}"
        assert top(labelled(found, CUE)) + 150 < top(labelled(found, LEAVE)), "the cue and the way out sit well apart"
        the_list("in car mode")
        tap(BACK)
        base.wait_for("car mode again, after the list", all_of(LEAVE, CUE), timeout=20)
        control("needs-presence picnic")
        found = base.wait_for("the cue gone with the last card for the car", lambda f: f if labelled(f, CUE) is None
                              and labelled(f, LEAVE) is not None else None, timeout=30)
        shown = [t for t in clean(found, "car mode, no card for the car") if t != "Jevons"]
        assert len(shown) == 2 and LEAVE in shown, f"with no card for the car, the word and the way out only: {shown}"
        tap(LEAVE)
        base.wait_for("the conversation, after car mode", lambda f: f if labelled(f, LEAVE) is None
                      and labelled(f, "Car mode") is not None else None, timeout=20)
        print("PASS car mode: the cue between the word and the way out, and gone with the last card", flush=True)

        # A car connects and goes. What the pad says of it reaches the lab as rows of its own.
        log = scratch / "lab.log"

        def said(want, what, timeout, nudge=None):
            """Waits for the pad's row to say one of `want` (states), asking the lab to read it out."""
            deadline = time.monotonic() + timeout
            last = None
            while time.monotonic() < deadline:
                since = len(log.read_text())
                if nudge:
                    control(nudge)
                control("presence-reports")
                time.sleep(2)
                heard = REPORT.findall(log.read_text()[since:])
                if heard:
                    last = heard[-1]
                    if last[0] in want:
                        return last
            raise AssertionError(f"{what}: the pad's row says {last}, want one of {want}")

        # No car is here, or the emulator's Bluetooth cannot be read: either way, not present.
        first = said(("away", "unknown"), "before any car", 60)
        print(f"PASS before any car the pad says {first[0]} ({first[1]})", flush=True)
        into = scratch / "bundle-sim.json"
        into.write_text(json.dumps(sim_bundle()))
        into.chmod(0o600)
        control(f"publish-file {into}")
        # (The address is unknown until the journey's bundle has loaded: asked again until it acts.)
        assert said(("present",), "a car connected", 120, nudge="show car/journey-in") == ("present", "bluetooth")
        print("PASS a car connects: the pad says the owner is in a car (present, bluetooth)", flush=True)
        control("show car/journey-out")
        gone = said(("away", "unknown"), "the car gone for longer than the grace period", GRACE + 90)
        print(f"PASS the car goes: after the grace period the pad says {gone[0]} ({gone[1]})", flush=True)
        print("Car screen journey passed" + (f"; screenshots in {args.out}" if args.out else ""), flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            sending.shot("stopped")
        except Exception as why:
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()


if __name__ == "__main__":
    main()
