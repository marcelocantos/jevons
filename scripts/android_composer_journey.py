# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the owner's words are in the composer or sent, whatever interrupts them (🎯T1477).

On a private emulator, with a lab build, the lab backend and a proxy between them that can hand the
app another bundle, or leave its database unsynced:
- Send is cut off by the app's own time limit, just before and just after the message is written;
- a keystroke is cut off before the bundle has taken it;
- a new bundle arrives with a draft in the box and a message on its way;
- the app is killed with a draft, and starts on another conversation;
- the app is in the background while the conversation is found;
- the device is paired again with a draft in the box.

Each check reads the app's databases as well as the screen, and fails when either cannot be read.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project python -B scripts/android_composer_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17473
"""

import argparse
import http.client
import json
import shutil
import subprocess
import tempfile
import threading
import time
import urllib.request
import xml.etree.ElementTree as ET
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import android_early_tap as tap
import android_resume_journey as base

TIME_LIMIT = "module exceeded its execution time limit"
INTERRUPTED = "Action interrupted"
NOT_SENT = "Not sent"
CONNECTING = "Connecting…"
OTHER = "another-lab"
# How long nothing must happen before "it never goes by itself" is said.
QUIET = 6.0
WAIT = 60.0

# Where a bundle of the journey's own runs past the app's real time limit, for a message holding the word.
SEND = "	local ok, n = facts.exec([[INSERT INTO owner_message (id, thread_id, text, spoken, written_at, draft_rev)"
SENT = "		{ id, words, if spoken then 1 else 0, facts.now_ms(), thread, rev })\n"
STALL = '	if string.find(string.lower(words), "%s", 1, true) then while true do end end\n'

# And once for a keystroke: the box holds these words, the bundle has not taken them.
EDIT = '		local text = tostring(ev.text or "")\n		local old: string = c.draft or ""\n'
DEAF = '		if string.lower(ev.text) == "stalltyp" and not S.deaf then S.deaf = true while true do end end\n'


# What a pad writes, as Handler.about names it: a proxy "offline" for these turns the pad's own rows
# away while the service's still come down. (An app from before 2026-12-25 used the first.)
OWN_ROWS = ("/v1/pipe/device", "/v1/pipe/sync/own")


class Proxy(ThreadingHTTPServer):
    """The address the app reaches: the lab's, but for what it holds back."""

    daemon_threads = True

    def __init__(self, upstream):
        super().__init__(("127.0.0.1", 0), Handler)
        self.upstream = upstream
        self.offline = ()
        threading.Thread(target=self.serve_forever, daemon=True).start()

    def handle_error(self, request, client_address):
        pass  # the app went away in the middle of a request


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def answer(self, status, body, headers=()):
        self.send_response(status)
        for name, value in headers:
            self.send_header(name, value)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def read_body(self):
        return self.rfile.read(int(self.headers.get("Content-Length") or 0))

    def about(self):
        """The path asked for, and at the one sync address which side's rows the request is about."""
        path = self.path.partition("?")[0]
        if path == "/v1/pipe/sync":
            path += "/own" if self.headers.get("X-Jevons-Tables") else "/service"
        return path

    def forward(self):
        server = self.server
        body = self.read_body()
        if any(self.about().startswith(p) for p in server.offline):
            return self.answer(503, b"")
        # The fault proxy must outlast the phone's 110-second held read.
        timeout = 120 if self.headers.get("X-Jevons-Wait") else 60
        up = http.client.HTTPConnection("127.0.0.1", server.upstream, timeout=timeout)
        try:
            up.request(self.command, self.path, body, {k: v for k, v in self.headers.items() if k.lower() != "host"})
            reply = up.getresponse()
            data = reply.read()
            skip = ("content-length", "transfer-encoding", "connection")
            self.answer(reply.status, data, [(k, v) for k, v in reply.getheaders() if k.lower() not in skip])
        finally:
            up.close()

    do_GET = do_POST = do_PUT = do_DELETE = forward


def bundle(note, **patches):
    """The modules of this checkout, some of them changed, and one that always differs: a bundle of its own."""
    modules = {p.stem: p.read_text() for p in (base.ROOT / "internal/padmod/bundle").glob("*.luau")}
    for name, change in patches.items():
        modules[name] = change(modules[name])
    modules["jevons"] += f"-- the composer journey's: {note}\n"
    return modules


def publish(journey, modules):
    """Has the lab serve these modules; their hash, once it does."""
    def served():
        with urllib.request.urlopen(f"http://127.0.0.1:{journey.proxy.upstream}/lab/bundle-state", timeout=10) as reply:
            return json.load(reply)["served"]
    before = served()
    into = journey.folder / "bundle.json"
    into.write_text(json.dumps(modules))
    into.chmod(0o600)
    journey.control(f"publish-file {into}")
    journey.until("the lab serves the new bundle", lambda: served() != before, timeout=10)
    return served()


def stalling(source):
    for mark in (SEND, SENT):
        assert source.count(mark) == 1, f"compose.luau no longer holds {mark!r}"
    return source.replace(SEND, STALL % "stallbefore" + SEND).replace(SENT, SENT + STALL % "stallafter")


def deaf_once(source):
    assert source.count(EDIT) == 1, f"turn.luau no longer holds {EDIT!r}"
    return source.replace(EDIT, DEAF + EDIT)


class Journey:
    def __init__(self, args, folder):
        self.args, self.folder = args, folder
        self.lab = self.proxy = self.log = None
        self.started = time.monotonic()

    def say(self, what):
        print(f"PASS {what} ({time.monotonic() - self.started:.0f} s in)", flush=True)

    # --- the lab

    def serve(self):
        """A fresh lab backend behind the app's one address, and its pairing code."""
        if self.lab is not None:
            self.lab.terminate()
            self.lab.wait()
        self.lab, port, code = base.start_lab(self.args.lab, str(self.folder / "lab"))
        if self.proxy is None:
            self.proxy = Proxy(port)
        self.proxy.upstream = port
        return code

    def control(self, line):
        self.lab.stdin.write(line + "\n")
        self.lab.stdin.flush()

    def swap(self, made):
        """Offers a bundle and waits until it is the one running."""
        wanted = publish(self, made)
        self.until("the new bundle runs", lambda: any(wanted in value for (value,) in self.device(
            "SELECT value FROM pad_state WHERE key = 'running_bundle'")))

    # --- what the app holds

    def device(self, sql, *args):
        return tap.read_rows(tap.pull_db(base, tap.DEVICE_DB, self.folder / "device"), sql, args)

    def chat(self, sql, *args):
        return tap.read_rows(tap.pull_db(base, tap.CHAT_DB, self.folder / "chat"), sql, args)

    def messages(self, text):
        return self.device("SELECT id FROM owner_message WHERE text = ?", text)

    def draft(self, thread="mac-lab"):
        """The words that conversation's draft row still holds for the owner, sent ones not counted."""
        rows = self.device("""SELECT d.text FROM thread_draft AS d WHERE d.thread_id = ? AND NOT EXISTS
            (SELECT 1 FROM owner_message AS m WHERE m.thread_id = d.thread_id AND m.draft_rev = d.rev)""", thread)
        return rows[0][0] if rows else ""

    def landed(self, text):
        rows = self.messages(text)
        assert len(rows) == 1, f"{len(rows)} messages hold {text!r}"
        return bool(self.chat("SELECT 1 FROM landing WHERE owner_message = ? AND t3_message_id != ''", rows[0][0]))

    def overruns(self):
        return self.log.text().count(TIME_LIMIT)

    def stopped(self, before):
        self.until("the time limit stops it (else this is not the case being tested)", lambda: self.overruns() > before, timeout=5)

    # --- the screen

    def until(self, what, holds, timeout=WAIT):
        deadline = time.monotonic() + timeout
        while True:
            try:
                value, unread = holds(), ""
            except tap.Unreadable as err:  # not written yet, or copied mid-write
                value, unread = None, f" ({err})"
            if ET.iselement(value) or value:  # (a node with no children counts as false)
                return value
            assert time.monotonic() < deadline, f"{what}: not within {timeout:.0f} s{unread}; on screen: {base.visible_text(base.nodes())}"
            time.sleep(0.5)

    def box(self, found=None):
        return tap.composer(base.nodes() if found is None else found)

    def ready(self):
        return self.until("the composer takes input", lambda: next(
            (f for f in [self.box()] if f is not None and f.get("enabled") == "true"), None))

    def box_is(self, text):
        # An empty field reports its hint.
        held = ("", "Message") if text == "" else (text,)
        return self.until(f"the composer holds {text!r}", lambda: (self.box() is not None and self.box().get("text") in held))

    def shown(self, text):
        """How often the transcript shows these words."""
        return sum(1 for n in base.nodes() if not str(n.get("class", "")).endswith("EditText") and text in (n.get("text") or ""))

    def tap(self, node):
        x, y = base.center(node)
        base.shell("input", "tap", str(x), str(y))

    def shot(self, name):
        """What the owner would see now, for a person to look at (--shots)."""
        if self.args.shots:
            picture = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, check=True, timeout=60).stdout
            Path(self.args.shots, f"android-{name}.png").write_bytes(picture[picture.index(b"\x89PNG"):])  # (a folding emulator warns first)

    def type(self, text):
        # (The composer starts a message with a capital, so the journey does too.)
        self.tap(self.ready())
        if self.box().get("text") not in ("", "Message"):
            base.shell("input", "keycombination", "113", "29")  # Ctrl+A
        # Once, and it must be whole: typing again would hide a keystroke the app lost.
        base.shell("input", "text", text.replace(" ", "%s"))
        self.box_is(text)
        # Kept as it is typed: that is what a kill at any moment relies on.
        self.until("the draft is kept", lambda: self.draft(self.thread) == text)

    def send(self):
        self.tap(base.wait_for("Send", lambda f: next((n for n in f if "Send" in (n.get("text"), n.get("content-desc"))), None)))

    def restart(self):
        base.shell("am", "force-stop", base.PACKAGE)
        base.shell("am", "start", "-n", base.ACTIVITY)

    # --- the cases

    thread = "mac-lab"

    def cut_typing(self):
        self.swap(bundle("deaf", turn=deaf_once))
        before = self.overruns()
        # (The keystroke before a pause: the app gives the bundle only the newest of those that came together.)
        self.type("Stalltyp")
        self.stopped(before)
        base.shell("input", "text", "%sand%son")
        self.box_is("Stalltyp and on")
        self.send()
        self.until("it lands", lambda: self.messages("Stalltyp and on") and self.landed("Stalltyp and on"))
        self.box_is("")
        # And Send pressed with nothing typed since.
        self.swap(bundle("deaf again", turn=deaf_once))
        before = self.overruns()
        self.type("Stalltyp")
        self.send()
        self.until("it lands", lambda: self.messages("Stalltyp") and self.landed("Stalltyp"))
        self.stopped(before)
        self.box_is("")
        self.say("a keystroke cut off half way costs no letter, and Send sends what is on screen")

    def cut_before(self):
        self.swap(bundle("stalls", compose=stalling))
        words = "Stallbefore one"
        self.type(words)
        before = self.overruns()
        self.send()
        self.until("the app says it was interrupted", lambda: any(INTERRUPTED in t for t in base.visible_text(base.nodes())))
        self.stopped(before)
        self.box_is(words)
        self.shot("interrupted")
        time.sleep(QUIET)
        assert self.messages(words) == [], "an interrupted send went by itself"
        assert self.draft() == words
        assert self.shown(words) == 0, "words that were not sent are in the transcript"
        # The same press under a bundle that does not stall: once.
        self.swap(bundle("plain"))
        self.box_is(words)
        self.send()
        self.until("it lands", lambda: self.messages(words) and self.landed(words))
        self.box_is("")
        assert self.shown(words) == 1
        self.say("Send cut off before the message is written: the words stay, and go once when sent again")

    def cut_after(self):
        self.swap(bundle("stalls", compose=stalling))
        words = "Stallafter two"
        self.type(words)
        before = self.overruns()
        self.send()
        self.until("the message is written", lambda: self.messages(words))
        self.stopped(before)
        self.box_is("")
        self.until("it lands", lambda: self.landed(words))
        self.until("the transcript shows it", lambda: self.shown(words) == 1)
        assert not any(NOT_SENT in t for t in base.visible_text(base.nodes()))
        assert self.draft() == ""
        self.say("Send cut off after the message is written: it is sent, shown once, and the box is empty")

    def reload(self):
        self.swap(bundle("plain"))
        self.type("On its way")
        self.proxy.offline = OWN_ROWS
        self.send()
        self.until("the message is written", lambda: self.messages("On its way"))
        self.type("Half a thought")
        self.shot("on-its-way")
        self.swap(bundle("newer"))
        self.box_is("Half a thought")
        assert self.shown("On its way") == 1
        assert not any(NOT_SENT in t for t in base.visible_text(base.nodes()))
        self.proxy.offline = ()
        self.until("it lands", lambda: self.landed("On its way"))
        self.box_is("Half a thought")
        assert self.shown("On its way") == 1
        assert self.draft() == "Half a thought"
        self.say("a new bundle with a draft and a message on its way keeps both, and the message lands once")

    def another_conversation(self):
        self.type("For the first")
        base.shell("am", "force-stop", base.PACKAGE)
        self.control("thread " + OTHER)
        base.shell("am", "start", "-n", base.ACTIVITY)
        self.until("the other conversation is shown", lambda: f'"thread_id":"{OTHER}"' in self.chat("SELECT value FROM conversation")[0][0])
        self.ready()
        self.box_is("")
        assert self.draft() == "For the first"
        self.thread = OTHER
        self.type("For the second")
        self.send()
        self.until("it lands", lambda: self.landed("For the second"))
        assert self.device("SELECT thread_id FROM owner_message WHERE text = 'For the second'") == [(OTHER,)]
        self.control("thread mac-lab")
        self.thread = "mac-lab"
        self.box_is("For the first")
        assert self.messages("For the first") == []
        self.say("a draft is shown only in its own conversation, across a kill and back")

    def background(self):
        self.type("Found later")
        self.control("hold")
        self.until("the conversation is gone from the device", lambda: self.chat("SELECT COUNT(*) FROM conversation") == [(0,)])
        self.restart()
        held = self.until("the composer waits", lambda: next(
            (f for f in [self.box()] if f is not None and f.get("enabled") == "false"), None))
        assert any(CONNECTING in t for t in base.visible_text(base.nodes())), "a field that takes no input does not say why"
        self.shot("waiting")
        self.tap(held)
        base.home()
        self.control("release")
        time.sleep(QUIET)
        at = time.monotonic()
        base.launch_from_launcher()
        self.ready()
        took = time.monotonic() - at
        self.box_is("Found later")
        self.say(f"the conversation is found although the app was put away while looking ({took:.1f} s after it came back)")

    def pair_again(self):
        self.type("Kept through pairing")
        sent = self.device("SELECT COUNT(*) FROM owner_message")
        code = self.serve()
        self.until("the app sees it is no longer paired", lambda: "Pair this device" in base.visible_text(base.nodes()))
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
        self.until("the app is paired", lambda: self.box() is not None and self.paired())
        self.ready()
        self.box_is("Kept through pairing")
        assert self.device("SELECT COUNT(*) FROM owner_message") == sent
        self.say("pairing again keeps what was being written")

    def paired(self):
        prefs = base.shell("run-as", base.PACKAGE, "cat", "shared_prefs/jevons_secure.xml")
        assert "<map" in prefs, "the app's stored names cannot be read"
        assert 'name="session"' not in prefs, "the app keeps its whole state on the device again"
        return 'name="pad-token"' in prefs

    def run(self):
        base.adb("install", "-r", self.args.apk, timeout=180)
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.shell("wm", "dismiss-keyguard")
        code = self.serve()
        base.clear_for_pairing()
        base.adb("reverse", f"tcp:{self.args.port}", f"tcp:{self.proxy.server_port}")
        self.log = tap.AppLog(self.folder / "logcat.txt", base)
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
        self.ready()
        self.until("the token is kept", self.paired, timeout=15)  # (after the pairing is used: the Keystore is slow)
        wanted = self.args.only.split(",") if self.args.only else None
        cut = (self.cut_typing, self.cut_before, self.cut_after)
        for case in (*cut, self.reload, self.another_conversation, self.background, self.pair_again):
            if wanted and case.__name__ not in wanted:
                continue
            before = self.overruns()
            case()
            if case not in cut:
                assert self.overruns() == before, f"a handler ran past its time limit during {case.__name__}"
        refused = self.device("SELECT line FROM pad_log WHERE line LIKE '%not authorized%' OR line LIKE '%prohibited%'")
        assert refused == [], f"the host refused the bundle's SQL: {refused[:3]}"
        # (The process has been stopped and started throughout: nothing but the rows carried the words.)
        assert self.paired()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default="", help="a folder for pictures of the screen")
    parser.add_argument("--only", default="", help="some of the cases, by method name, comma-separated")
    args = parser.parse_args()
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    base.adb_serial = args.serial
    folder = Path(tempfile.mkdtemp(prefix="jevons-composer-journey-"))
    journey = Journey(args, folder)
    try:
        journey.run()
    except AssertionError:
        if journey.log is not None:
            print(journey.log.text(only=("PadSession", "Luau", TIME_LIMIT))[-6000:], flush=True)
        raise
    finally:
        if journey.lab is not None and journey.lab.poll() is None:
            journey.lab.terminate()
            journey.lab.wait()
        if journey.log is not None:
            journey.log.close()
        shutil.rmtree(folder, ignore_errors=True)
    print(f"Composer journey passed in {time.monotonic() - journey.started:.0f} s", flush=True)


if __name__ == "__main__":
    main()
