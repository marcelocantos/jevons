# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the owner's message is a fact of the device's own database, and lands once.

On a private emulator, with a lab build and the lab backend:
- the owner types a message the lab's T3 turns away once ("Please keep both routes"), and taps Send;
- the device's own database holds it as one owner_message row, under the send's name, and no
  request row for it (docs/sqlpipe-model.md: no request, no acknowledgement, no timeout);
- the service tries again by itself and it lands: the transcript shows it once with the agent's
  reply, it is never shown as "Not sent", and the chat replica holds a landing row naming the
  T3 message it became;
- a second message, with the app killed the moment it is sent, still lands once, and the app
  started again shows it, once;
- from the tap the bubble is there, and quiet: a message on its way carries no cue until it has
  taken longer than normal traffic does (🎯T1540; chat.luau, cue_of), and a landed one never does.
With --shots DIR it keeps a screenshot of each stage there.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/android_send_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17467
"""

import argparse
import json
import importlib.util
import secrets
import shutil
import sqlite3
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

# The resume journey owns the plumbing every lab journey shares: adb, the accessibility dump, pairing.
spec = importlib.util.spec_from_file_location("resume", ROOT / "scripts" / "android_resume_journey.py")
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)

PACKAGE = base.PACKAGE
WAIT = 60.0
DEVICE_DB = "no_backup/jevons-device.db"
CHAT_DB = DEVICE_DB  # (one database; until 2026-12-25 the service's tables had their own)
AGENT_REPLY = "I’ll keep that in the notes."
# The lab's T3 answers "Try again." (503) to the first message carrying this, once.
TURNED_AWAY_ONCE = "Please keep both routes"
NOT_SENT = "Not sent"
# The cues a bubble on its way may carry once it is slow (chat.luau, DELIVERY_LINE).
ON_ITS_WAY = ("Saved here · not on the Mac yet", "On the Mac · T3 hasn't taken it yet", "Delivery unconfirmed")
# Under the first cue threshold (chat.luau, CUE_HERE_AFTER_MS = 5 s), a bubble shows no cue.
QUIET_FOR = 3
SHOTS: Path | None = None


def shot(name):
    """A screenshot of the emulator, kept with --shots."""
    if SHOTS is None:
        return
    SHOTS.mkdir(parents=True, exist_ok=True)
    out = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "screencap", "-p"], capture_output=True, timeout=60)
    # screencap may print a warning (several displays) before the image: keep from the PNG signature.
    start = out.stdout.find(b"\x89PNG")
    if out.returncode == 0 and start >= 0:
        (SHOTS / f"{name}.png").write_bytes(out.stdout[start:])


def find_text(found, wanted):
    return next((n for n in found if wanted in (n.get("text") or "") or wanted in (n.get("content-desc") or "")), None)


def count_text(found, wanted):
    """How often the transcript shows it (the composer's own text is not the transcript)."""
    return sum(1 for n in found if n.get("class") != "android.widget.EditText"
               and (wanted in (n.get("text") or "") or wanted in (n.get("content-desc") or "")))


def in_composer(found, wanted):
    return any(n.get("class") == "android.widget.EditText" and wanted in (n.get("text") or "") for n in found)


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def pull_bytes(path, into):
    """A copy of one of the app's databases, with its write-ahead log, read on the Mac."""
    into.mkdir(parents=True, exist_ok=True)
    for suffix in ("", "-wal"):
        out = subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "run-as", PACKAGE, "cat", path + suffix],
                             capture_output=True, timeout=60)
        target = into / (Path(path).name + suffix)
        if out.returncode == 0 and out.stdout and not out.stdout.startswith(b"run-as:") and not out.stdout.startswith(b"cat:"):
            target.write_bytes(out.stdout)
        elif target.exists():
            target.unlink()
    return into / Path(path).name


def query(db, sql, args=()):
    con = sqlite3.connect(db)
    try:
        return con.execute(sql, args).fetchall()
    except sqlite3.OperationalError as missing:
        # A table the other side has not written yet (or never will: said on failure).
        if "no such table" in str(missing):
            return []
        raise
    finally:
        con.close()


def diagnose(scratch):
    """What the device holds and said, when the journey fails."""
    for name, path in (("device", DEVICE_DB), ("chat", CHAT_DB)):
        db = pull_bytes(path, scratch / name)
        print(name, "tables:", [r[0] for r in query(db, "SELECT name FROM sqlite_master WHERE type='table'")], flush=True)
    device = scratch / "device" / Path(DEVICE_DB).name
    print("owner_message:", query(device, "SELECT pk, id, thread_id, text FROM owner_message"), flush=True)
    print("landing:", query(scratch / "chat" / Path(CHAT_DB).name, "SELECT * FROM landing"), flush=True)
    print("on screen:", base.visible_text(base.nodes()), flush=True)
    print("pad_state keys:", query(device, "SELECT key FROM pad_state"), flush=True)
    print("recent pad_log:", query(device, "SELECT line FROM pad_log WHERE line NOT LIKE '%UiTiming%' AND line NOT LIKE '%voices installed%' ORDER BY pk DESC LIMIT 25"), flush=True)
    log = base.adb("logcat", "-d", "-t", "400", check=False)
    print("\n".join(l for l in log.splitlines() if "jevons" in l.lower() or "Luau" in l or "pad" in l.lower())[-6000:], flush=True)


# Tries at typing a message before the journey gives up on the emulator's keyboard.
TYPING_TRIES = 3


def composer_text(nodes):
    """What the composer's text field holds, or None when it is not on screen."""
    for n in nodes:
        if n.get("class", "").endswith("EditText"):
            return n.get("text", "")
    return None


def type_in_composer(text):
    composer = base.wait_for("the composer", lambda f: base.with_description(f, "chatComposer"))
    tap(composer)
    # The tap may come while the conversation is still being found: it is focus once the field
    # can take it. Keys sent before that go to whatever Android focuses first, and a space presses it.
    base.wait_for("the composer focused", lambda f: next((n for n in f if n.get("class", "").endswith("EditText")
                                                          and n.get("focused") == "true" and n.get("enabled") == "true"), None))
    # `input text` drops characters when the app is busy ("Plee keep both routes", cv 3883),
    # so the composer is read back and retyped until it holds exactly the words.
    for attempt in range(1, TYPING_TRIES + 1):
        # (input text takes %s for a space.)
        base.shell("input", "text", text.replace(" ", "%s"))
        time.sleep(1)
        held = composer_text(base.nodes())
        if held == text:
            break
        print(f"typing attempt {attempt}: the composer holds {held!r}; typing again", flush=True)
        base.shell("input", "keycombination", "113", "29")  # Ctrl+A
        base.shell("input", "keyevent", "KEYCODE_DEL")
        time.sleep(1)
    else:
        raise AssertionError(f"the emulator's keyboard could not type {text!r} in {TYPING_TRIES} tries")


def send(text):
    type_in_composer(text)
    button = base.wait_for("Send", lambda f: next((n for n in f if (n.get("text") == "Send" or n.get("content-desc") == "Send")), None))
    tap(button)


def wait_landed(scratch, name_part, timeout=WAIT):
    """The chat replica's landing row for the message whose text holds name_part, once it landed."""
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        device = pull_bytes(DEVICE_DB, scratch / "device")
        chat = pull_bytes(CHAT_DB, scratch / "chat")
        rows = query(device, "SELECT id FROM owner_message WHERE text LIKE ?", (f"%{name_part}%",))
        if rows:
            landed = query(chat, "SELECT t3_message_id, refused, problem FROM landing WHERE owner_message = ?", (rows[0][0],))
            last = landed
            if landed and (landed[0][0] or landed[0][1]):
                return rows[0][0], landed[0]
        time.sleep(2)
    raise AssertionError(f"the message with {name_part!r} did not land within {timeout:.0f}s; landing: {last}")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", help="a directory to keep a screenshot of each stage in")
    args = parser.parse_args()
    global SHOTS
    SHOTS = Path(args.shots) if args.shots else None
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = Path(tempfile.mkdtemp(prefix="jevons-send-journey-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        base.shell("logcat", "-c", check=False)
        # 1. Turned away once by T3, then landed by the service on its own.
        nonce = secrets.token_hex(3)
        first = f"{TURNED_AWAY_ONCE} {nonce}"
        send(first)
        # From the tap: the bubble is there at once, with no cue while it is not yet slow.
        tapped = time.monotonic()
        bubble = base.wait_for("the bubble", lambda f: f if count_text(f, first) == 1 else None, timeout=QUIET_FOR)
        assert not any(find_text(bubble, w) for w in ON_ITS_WAY), "a cue before the send was slow"
        assert find_text(bubble, NOT_SENT) is None, "shown as not sent"
        print(f"bubble quiet {time.monotonic() - tapped:.1f}s after the tap", flush=True)
        shot("1-just-sent")
        name, landing = wait_landed(scratch, nonce)
        assert landing[0].endswith(name), f"landed as {landing[0]!r}, not under its own name {name!r}"
        assert not landing[1], f"refused: {landing[1]!r}"
        device = pull_bytes(DEVICE_DB, scratch / "device")
        rows = query(device, "SELECT COUNT(*) FROM owner_message WHERE text = ?", (first,))
        assert rows[0][0] == 1, f"{rows[0][0]} owner_message rows for one send"
        requests = query(device, "SELECT key FROM pad_state WHERE key LIKE 'request/%' AND value LIKE '%/v1/thread/send%'")
        assert requests == [], f"the send also went as a request: {requests}"
        found = base.wait_for("the message and the agent's reply", lambda f: f if find_text(f, first) is not None and find_text(f, AGENT_REPLY) is not None else None)
        assert count_text(found, first) == 1, "the message shows once"
        assert find_text(found, NOT_SENT) is None, "never shown as not sent"
        assert not any(find_text(found, w) for w in ON_ITS_WAY), "the label went once it landed"
        shot("2-landed-and-answered")
        print("PASS turned away once, then landed by the service", flush=True)

        # 2. Killed the moment it is sent: it still lands, once, and shows once.
        nonce2 = secrets.token_hex(3)
        second = f"Kept through a restart {nonce2}"
        send(second)
        base.shell("am", "force-stop", PACKAGE)
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after the restart")
        name2, landing2 = wait_landed(scratch, nonce2)
        assert landing2[0].endswith(name2) and not landing2[1], f"landing {landing2}"
        found = base.wait_for("the second message after the restart", lambda f: f if find_text(f, second) is not None else None)
        time.sleep(3)
        found = base.nodes()
        assert count_text(found, second) == 1, f"the message shows {count_text(found, second)} times"
        assert find_text(found, NOT_SENT) is None, "never shown as not sent"
        print("PASS killed on send, landed once, shown once", flush=True)
        # The message names the draft revision it spent (owner_message.draft_rev): writing it is the
        # whole send, so no kill brings the sent words back.
        assert not in_composer(found, second), "the composer holds the sent words again after the kill"
        print("PASS the sent words stay out of the composer after the kill", flush=True)

        # 3. A draft outlives a kill: the compose box is a fact of the device, not memory.
        draft = f"Half a thought {secrets.token_hex(3)}"
        type_in_composer(draft)
        base.shell("am", "force-stop", PACKAGE)
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after the second restart")
        base.wait_for("the draft in the composer after the restart", lambda f: f if in_composer(f, draft) else None, timeout=20)
        device = pull_bytes(DEVICE_DB, scratch / "device")
        rows = query(device, "SELECT COUNT(*) FROM owner_message WHERE text = ?", (draft,))
        assert rows[0][0] == 0, "the draft was sent"
        print("PASS a draft outlives a kill", flush=True)
    except AssertionError:
        diagnose(scratch)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
        # How long the owner's Send waited on the device database, as the app measured it.
        device = pull_bytes(DEVICE_DB, scratch / "device")
        for (line,) in query(device, "SELECT line FROM pad_log WHERE line LIKE '%ui timing:%' ORDER BY pk DESC LIMIT 1"):
            stages = json.loads(line).get("fields", {}).get("stages", {})
            print("timing", {k: v for k, v in stages.items() if k.startswith("host.device_") or k == "luau.on_action"}, flush=True)
    print("Send journey passed")


if __name__ == "__main__":
    main()
