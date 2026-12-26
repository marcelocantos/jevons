# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the owner's words are in the composer or sent, on iOS too (🎯T1477).

On a simulator of its own, made and deleted here, with no window and no sound. First the host's half
alone (FocusFixture in JevonsApp.swift): which field takes the focus Luau asks for, and whose words
it shows. Then the whole app against the lab backend, behind the Android journey's proxy:
- a tap while the conversation is still being found is focus once it is, and a word typed then is whole;
- a keystroke and a Send are cut off by the app's own time limit;
- a new bundle arrives with a draft in the box and a message on its way;
- the app is killed with a draft, and starts on another conversation;
- the app is in the background while the conversation is found;
- the device is paired again with a draft in the box.

Taps and typing go through mobilecli (MOBILECLI names it). Run:
    make ios-composer-lab
"""

import argparse
import json
import os
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

import android_early_tap as tap
import android_resume_journey as base
from android_composer_journey import OTHER, OWN_ROWS, QUIET, Proxy, bundle, deaf_once, publish, stalling

APP = "com.canticode.jevons.simlab"
ROOT = base.ROOT
WAIT = 60.0
LIMIT = "time limit exceeded"


def run(*args, check=True, env=None, timeout=240):
    out = subprocess.run(args, capture_output=True, text=True, timeout=timeout, env=env)
    if check and out.returncode != 0:
        raise SystemExit(" ".join(map(str, args)) + " failed: " + (out.stderr or out.stdout).strip()[-2000:])
    return out


def newest(kind, wanted):
    listed = json.loads(run("xcrun", "simctl", "list", kind, "-j").stdout)[kind]
    found = [item for item in listed if item.get("isAvailable", True) and wanted(item)]
    if not found:
        raise SystemExit(f"no simulator {kind} to run on")
    return found[-1]["identifier"]


class Journey:
    def __init__(self, args, folder):
        self.args, self.folder = args, folder
        self.lab = self.proxy = self.udid = None
        self.thread = "mac-lab"
        self.started = time.monotonic()

    def say(self, what):
        print(f"PASS {what} ({time.monotonic() - self.started:.0f} s in)", flush=True)

    def simctl(self, *args, **kw):
        return run("xcrun", "simctl", *args, **kw)

    def cli(self, *args, check=True, timeout=90):
        return run(*self.args.mobilecli.split(), *args, "--device", self.udid, check=check, timeout=timeout).stdout

    # --- the simulator, the lab and the app

    def boot(self):
        kind = newest("devicetypes", lambda d: d["name"] == self.args.device)
        runtime = newest("runtimes", lambda r: r["name"].startswith("iOS"))
        self.udid = self.simctl("create", "jevons-composer", kind, runtime).stdout.strip()
        self.simctl("boot", self.udid)
        self.simctl("bootstatus", self.udid, "-b", timeout=600)
        self.simctl("install", self.udid, self.args.app)
        self.cli("agent", "install", timeout=300)
        self.cli("dump", "ui", timeout=300)  # (starts the agent, which comes to the front once; minutes on a busy Mac)
        self.say("a private simulator is up")

    def fixture(self):
        env = {**os.environ, "SIMCTL_CHILD_LAB_PORT": "49152"}
        out = run("xcrun", "simctl", "launch", "--console", "--terminate-running-process", self.udid, APP,
                  "--focus-fixture", env=env, check=False, timeout=120).stdout
        lines = [line.strip() for line in out.splitlines()]
        print("\n".join("  " + line for line in lines if line.startswith(("ok ", "fail "))), flush=True)
        assert "pass" in lines, f"the focus fixture did not pass: {out[-800:]}"
        self.say("focus goes to the field that can take it, once, and typed words stay in it")

    def serve(self, **env):
        if self.lab is not None:
            self.lab.terminate()
            self.lab.wait()
        self.lab, port, code = base.start_lab(self.args.lab, str(self.folder / "lab"), env=env or None)
        if self.proxy is None:
            self.proxy = Proxy(port)
        self.proxy.upstream = port
        return code

    def control(self, line):
        self.lab.stdin.write(line + "\n")
        self.lab.stdin.flush()

    def launch(self, code=None):
        env = {**os.environ, "SIMCTL_CHILD_LAB_PORT": str(self.proxy.server_port)}
        if code:
            env["SIMCTL_CHILD_JEVONS_PAIRING_CODE"] = code
        self.simctl("launch", self.udid, APP, env=env)

    def swap(self, made):
        wanted = publish(self, made)
        self.until("the new bundle runs", lambda: any(wanted in value for (value,) in self.device(
            "SELECT value FROM pad_state WHERE key = 'running_bundle'")))

    # --- what the app holds

    def copy(self, name):
        """One of the app's databases, with its write-ahead log."""
        home = Path(self.simctl("get_app_container", self.udid, APP, "data").stdout.strip())
        into = self.folder / name
        for suffix in ("", "-wal"):
            source = home / "Library/Application Support" / (name + suffix)
            copy = Path(str(into) + suffix)
            copy.unlink(missing_ok=True)
            if source.exists():
                shutil.copyfile(source, copy)
        return into

    def rows(self, name, sql, args):
        return tap.read_rows(self.copy(name), sql, args)

    def device(self, sql, *args):
        return self.rows("jevons-device.db", sql, args)

    def chat(self, sql, *args):
        return self.rows("jevons-device.db", sql, args)

    def messages(self, text):
        return self.device("SELECT id FROM owner_message WHERE text = ?", text)

    def draft(self, thread=None):
        rows = self.device("""SELECT d.text FROM thread_draft AS d WHERE d.thread_id = ? AND NOT EXISTS
            (SELECT 1 FROM owner_message AS m WHERE m.thread_id = d.thread_id AND m.draft_rev = d.rev)""", thread or self.thread)
        return rows[0][0] if rows else ""

    def landed(self, text):
        rows = self.messages(text)
        assert len(rows) == 1, f"{len(rows)} messages hold {text!r}"
        return bool(self.chat("SELECT 1 FROM landing WHERE owner_message = ? AND t3_message_id != ''", rows[0][0]))

    def overruns(self):
        """Handlers the app's time limit stopped, as its own log says."""
        log = self.simctl("spawn", self.udid, "log", "show", "--style", "compact", "--last", "20m",
                          "--predicate", f'processImagePath ENDSWITH "/Jevons" AND eventMessage CONTAINS "{LIMIT}"').stdout
        return sum(1 for line in log.splitlines() if LIMIT in line and "predicate" not in line)

    # --- the screen

    def elements(self):
        answer = json.loads(self.cli("dump", "ui"))
        out = []

        def walk(value):
            if isinstance(value, dict):
                if "type" in value and ("rect" in value or "coordinates" in value):
                    out.append(value)
                for child in value.values():
                    walk(child)
            elif isinstance(value, list):
                for child in value:
                    walk(child)
        walk(answer)
        refuse = next((e for e in out if "Don’t Allow" in self.words(e)), None)
        if refuse is not None:  # (the system's question about notifications, over whatever is in front)
            self.tap(refuse)
            time.sleep(1)
            return self.elements()
        return out

    @staticmethod
    def words(element):
        return [str(element[k]) for k in ("text", "label", "name", "value", "placeholder") if element.get(k)]

    def until(self, what, holds, timeout=WAIT):
        deadline, look = time.monotonic() + timeout, time.monotonic() + 5
        while True:
            try:
                value, unread = holds(), ""
            except tap.Unreadable as err:
                value, unread = None, f" ({err})"
            if value:
                return value
            assert time.monotonic() < deadline, \
                f"{what}: not within {timeout:.0f} s{unread}; on screen: {[w for e in self.elements() for w in self.words(e)]}"
            if time.monotonic() > look:
                look = time.monotonic() + 5
                self.elements()  # (the app is not active while a question of the system's is over it)
            time.sleep(0.3)

    def seen(self, text):
        return any(text in w for e in self.elements() for w in self.words(e))

    def box(self):
        return next((e for e in self.elements() if e["type"] in ("TextField", "TextView", "SecureTextField")), None)

    def box_is(self, text):
        def holds():
            box = self.box()
            return box is not None and (text in self.words(box) if text else not (box.get("value") or box.get("text")) or "Message" in self.words(box))
        self.until(f"the composer holds {text!r}", holds)

    def shown(self, text):
        """Whether the transcript shows these words (a bubble is read out as one element or two)."""
        return any(text in w for e in self.elements() if e["type"] not in ("TextField", "TextView", "Other") for w in self.words(e))

    def newest_in_view(self):
        """The end of the transcript is above the composer, not behind it. (A bubble is read out by
        its name, not its words; the one lowest down is the newest.)"""
        def holds():
            rect = lambda e: e.get("rect") or e["coordinates"]
            bubbles = [rect(e) for e in self.elements() if any(w.startswith("chat.message.") for w in self.words(e))]
            box = self.box()
            return bubbles and box is not None and max(r["y"] + r["height"] for r in bubbles) <= rect(box)["y"]
        self.until("the newest message is in view", holds, timeout=10)

    def tap(self, element):
        rect = element.get("rect") or element["coordinates"]
        self.cli("io", "tap", f"{int(rect['x'] + rect['width'] / 2)},{int(rect['y'] + rect['height'] / 2)}")

    def ready(self):
        # The bundle's own word for it: the line beside a field that takes no input has gone.
        self.until("the composer takes input", lambda: self.box() is not None and not self.seen("Connecting…") and not self.seen("Pair to type"))

    def shot(self, name):
        """What the owner would see now, for a person to look at (--shots)."""
        if self.args.shots:
            self.simctl("io", self.udid, "screenshot", str(Path(self.args.shots, f"ios-{name}.png")))

    def type(self, text, tapped=False):
        self.ready()
        if not tapped:
            self.tap(self.box())
        self.cli("io", "text", text)
        self.box_is(text)
        self.until("the draft is kept", lambda: self.draft() == text)

    def send(self):
        self.tap(self.until("Send", lambda: next((e for e in self.elements() if "Send" in self.words(e)), None)))

    # --- the cases

    def early_tap(self):
        code = self.serve(JEVONS_LAB_HOLD_CONVERSATION="1")
        self.launch(code)
        self.until("the conversation is held", lambda: self.chat("SELECT COUNT(*) FROM conversation") == [(0,)])
        self.until("the field says why it waits", lambda: self.box() is not None and self.seen("Connecting…"))
        for _ in range(3):  # (one look at the screen at a time: both, in the same one, is the fault)
            words = [w for e in self.elements() for w in self.words(e)]
            assert not (any("Connecting…" in w for w in words) and any("Paired as" in w for w in words)), \
                f"a ready-looking notice while the field takes no input: {words}"
        self.tap(self.box())
        self.control("release")
        self.type("early", tapped=True)
        assert self.device("SELECT COUNT(*) FROM owner_message") == [(0,)], "the early tap sent something"
        self.send()
        self.until("it lands", lambda: self.messages("early") and self.landed("early"))
        self.box_is("")
        self.say("a tap while the conversation is found is focus once it is, and the word typed then is whole")

    def cut_typing(self):
        self.swap(bundle("deaf", turn=deaf_once))
        self.type("stalltyp")
        self.send()
        self.until("it lands", lambda: self.messages("stalltyp") and self.landed("stalltyp"))
        self.newest_in_view()
        self.box_is("")
        self.say("a keystroke cut off half way costs no letter, and Send sends what is on screen")

    def cut_before(self):
        self.swap(bundle("stalls", compose=stalling))
        words = "stallbefore one"
        self.type(words)
        self.send()
        self.until("the app says it was interrupted", lambda: self.seen("Action interrupted"))
        self.box_is(words)
        self.newest_in_view()
        self.shot("interrupted")
        time.sleep(QUIET)
        assert self.messages(words) == [], "an interrupted send went by itself"
        assert self.draft() == words
        self.swap(bundle("plain"))
        self.box_is(words)
        self.send()
        self.until("it lands", lambda: self.messages(words) and self.landed(words))
        self.box_is("")
        self.say("Send cut off before the message is written: the words stay, and go once when sent again")

    def cut_after(self):
        self.swap(bundle("stalls", compose=stalling))
        words = "stallafter two"
        self.type(words)
        self.send()
        self.until("the message is written", lambda: self.messages(words))
        self.box_is("")
        self.until("it lands", lambda: self.landed(words))
        self.newest_in_view()
        assert not self.seen("Not sent")
        assert self.draft() == ""
        self.say("Send cut off after the message is written: it is sent, and the box is empty")

    def reload(self):
        self.swap(bundle("plain"))
        self.type("on its way")
        self.proxy.offline = OWN_ROWS
        self.send()
        self.until("the message is written", lambda: self.messages("on its way"))
        self.type("half a thought")
        self.newest_in_view()
        self.shot("on-its-way")
        self.swap(bundle("newer"))
        self.box_is("half a thought")
        assert self.shown("on its way")
        assert not self.seen("Not sent")
        self.proxy.offline = ()
        self.until("it lands", lambda: self.landed("on its way"))
        self.box_is("half a thought")
        assert self.draft() == "half a thought"
        self.say("a new bundle with a draft and a message on its way keeps both, and the message lands once")

    def another_conversation(self):
        first = self.draft() or "for the first"
        if not self.draft():
            self.type(first)
        self.simctl("terminate", self.udid, APP)
        self.control("thread " + OTHER)
        self.launch()
        self.until("the other conversation is shown", lambda: f'"thread_id":"{OTHER}"' in self.chat("SELECT value FROM conversation")[0][0])
        self.ready()
        self.box_is("")
        assert self.draft() == first
        self.thread = OTHER
        self.type("for the second")
        self.send()
        self.until("it lands", lambda: self.landed("for the second"))
        assert self.device("SELECT thread_id FROM owner_message WHERE text = 'for the second'") == [(OTHER,)]
        self.control("thread mac-lab")
        self.thread = "mac-lab"
        self.box_is(first)
        assert self.messages(first) == []
        self.say("a draft is shown only in its own conversation, across a kill and back")

    def background(self):
        first = self.draft()
        self.control("hold")
        self.until("the conversation is gone from the device", lambda: self.chat("SELECT COUNT(*) FROM conversation") == [(0,)])
        self.simctl("terminate", self.udid, APP)
        self.launch()
        self.until("the composer waits", lambda: self.seen("Connecting…"))
        self.shot("waiting")
        self.simctl("launch", self.udid, "com.apple.Preferences")
        self.control("release")
        time.sleep(QUIET)
        at = time.monotonic()
        self.launch()
        self.ready()
        self.box_is(first)
        self.say(f"the conversation is found although the app was put away while looking ({time.monotonic() - at:.1f} s after it came back)")

    def pair_again(self):
        first, sent = self.draft(), self.device("SELECT COUNT(*) FROM owner_message")
        self.simctl("terminate", self.udid, APP)
        self.launch(self.serve())
        self.ready()
        self.box_is(first)
        assert self.device("SELECT COUNT(*) FROM owner_message") == sent
        self.say("pairing again keeps what was being written")

    def run(self):
        self.boot()
        wanted = self.args.only.split(",") if self.args.only else None
        if not wanted or "fixture" in wanted:
            self.fixture()
        if wanted == ["fixture"]:
            return
        cut = (self.cut_typing, self.cut_before, self.cut_after)
        for case in (self.early_tap, *cut, self.reload, self.another_conversation, self.background, self.pair_again):
            if wanted and case.__name__ not in wanted and case != self.early_tap:
                continue
            before = self.overruns()
            case()
            over = self.overruns() - before
            if case in cut:
                assert over > 0, f"the time limit did not stop anything during {case.__name__}: this is not the case being tested"
            else:
                assert over == 0, f"{over} handlers ran past their time limit during {case.__name__}"

    def close(self):
        if self.lab is not None and self.lab.poll() is None:
            self.lab.terminate()
            self.lab.wait()
        if self.udid:
            self.simctl("shutdown", self.udid, check=False)
            self.simctl("delete", self.udid, check=False)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True, help="the app built for the simulator with JEVONS_SIM_LAB")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--device", default="iPhone 17")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    parser.add_argument("--shots", default="", help="a folder for pictures of the screen")
    parser.add_argument("--only", default="", help="some of the cases, by method name, comma-separated")
    args = parser.parse_args()
    folder = Path(tempfile.mkdtemp(prefix="jevons-ios-composer-"))
    journey = Journey(args, folder)
    try:
        journey.run()
    except (AssertionError, SystemExit):
        if journey.udid:
            shot = Path(subprocess.check_output(["scratch-root"], text=True).strip()) / "jevons-ios-composer-failure.png"
            journey.simctl("io", journey.udid, "screenshot", str(shot), check=False)
            print(f"the screen as it failed: {shot}", flush=True)
        raise
    finally:
        journey.close()
        shutil.rmtree(folder, ignore_errors=True)
    print(f"iOS composer journey passed in {time.monotonic() - journey.started:.0f} s", flush=True)


if __name__ == "__main__":
    main()
