# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: with the speaker on, every reply is said, in order, even when they come close together.

The owner, 2026-12-17, from the Fold: "the voice response doesn't always come through even when
I've got sticky microphone and speaker on", and: "be more aggressive about queuing them up rather
than dropping them". The pad said only the newest reply after the last one it had dealt with, so
replies that came while one was being said were dropped without a word.

On a private emulator (no window, no audio: nothing plays through the Mac), with a lab build and
the lab backend:
- with the lab's topic card up, the owner turns the speaker on (it sits above the card, and a tap
  on it used to be dropped as if behind it) and sends a message that the lab answers three
  times, 0.3 s apart, so later replies land while the first is being said, each the finished
  last message of a run of its own;
- the device's own database says, for each of the three replies by its id, that it was spoken,
  and in the order the replies came (reply_voice);
- the device's voice log says it finished speaking three times (checked first: what the owner
  hears). The bundle from before this fix finished 2 of 3 here;
- then the owner sends "Answer three times later" and puts the app behind (Home) before the lab
  answers; the replies land while it is away, and when it is brought back each is said, in
  order, as the owner had the speaker on when it went (review of 33828c042: the bundle before
  that fix decided them while away, as never owed);
- then the same with the app killed (force-stop) before the lab answers, and started again from
  the launcher: the replies finish while nothing of the app runs, and on the new start each is
  said, by the choice the owner had made, kept as the conversation's fact (voice_thread; review
  of round 2: the bundle before kept it in memory, so the new start decided nothing).
- with the speaker unlatched, the owner dictates twice and switches conversations while the
  lab is working. The lab finishes both runs in the old conversation. On return the device
  finishes speaking each reply once and records both as spoken.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons) with the bundle under test. Run:
    make android-reply-queue-lab
"""

import argparse
import importlib.util
import json
import secrets
import shutil
import tempfile
import time
from pathlib import Path
from urllib.request import urlopen

import android_voice_memory_journey as mic

ROOT = Path(__file__).resolve().parents[1]

# The send journey has the plumbing for typing, sending and reading the device's database; the
# resume journey under it has adb and pairing.
spec = importlib.util.spec_from_file_location("send", ROOT / "scripts" / "android_send_journey.py")
send_journey = importlib.util.module_from_spec(spec)
spec.loader.exec_module(send_journey)
base = send_journey.base

# What makes the lab answer three times (internal/service/lab.go, labReplyBurst), and how many.
BURST = "Answer three times"
REPLIES = 3
# The same, starting AWAY_DELAY after the send (lab.go, labReplyLater, labLaterBy); the app is
# brought back AWAY_MARGIN after that, when all three have landed.
LATER = "Answer three times later"
AWAY_DELAY = 5
AWAY_MARGIN = 3
# Three short replies said one after another by the device's voice, with the reads between them.
WAIT = 60.0
SPEAKER_ON = "Stop speaking to me"
SPEAKER_WAIT = 30
CARD_CLOSE = "Close topic"
SPEAKER_OFF = "Speak to me"


def voice_log(device):
    """The voice module's log lines on the device, oldest first: (summary, fields)."""
    out = []
    for (line,) in send_journey.query(device, "SELECT line FROM pad_log ORDER BY pk"):
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        summary = str(entry.get("summary") or entry.get("message") or "")
        if summary.startswith("voice:"):
            out.append((summary, entry.get("detail") or {}))
    return out


def heard(scratch):
    """The device's reply_voice rows and the voice log's spoke lines, read now."""
    device = send_journey.pull_bytes(send_journey.DEVICE_DB, scratch / "device")
    rows = send_journey.query(device, "SELECT message_id, state, why, at FROM reply_voice ORDER BY at")
    spoke = [s for s, _ in voice_log(device) if s.startswith("voice: spoke:")]
    return rows, spoke


def burst(scratch, away=None):
    """Sends a message the lab answers three times and checks that each reply is said, in order.
    away: "home" or "killed": the lab answers AWAY_DELAY later, while the app is behind (Home) or
    not running at all (force-stop); it is brought back, or started again, from the launcher."""
    rows, spoke = heard(scratch)
    known = {r[0] for r in rows}
    finished_before = spoke.count("voice: spoke: finished")
    nonce = secrets.token_hex(3)
    send_journey.send(f"{LATER if away else BURST} {nonce}")
    if away == "home":
        base.home()
    elif away == "killed":
        base.shell("am", "force-stop", base.PACKAGE)
    if away:
        time.sleep(AWAY_DELAY + AWAY_MARGIN)
        base.launch_from_launcher()
    started = time.monotonic()
    mine = []
    while time.monotonic() - started < WAIT:
        rows, spoke = heard(scratch)
        mine = [r for r in rows if r[0] not in known]
        if sum(1 for r in mine if r[1] == "spoken") >= REPLIES:
            break
        if rows == [] and spoke.count("voice: spoke: finished") - finished_before >= REPLIES:
            break
        time.sleep(2)
    what = away or "together"
    print(f"reply_voice ({what}):", mine, flush=True)
    print(f"spoke ({what}):", spoke, flush=True)
    # What the owner hears first: every reply said through to the end.
    finished = spoke.count("voice: spoke: finished") - finished_before
    assert finished >= REPLIES, f"{what}: the voice finished {finished} of {REPLIES} replies; reply_voice {mine}"
    # Then the fact behind it: each reply's row says it was spoken, in order.
    spoken = [r for r in mine if r[1] == "spoken"]
    assert len(spoken) == REPLIES, f"{what}: {len(spoken)} of {REPLIES} replies marked spoken; reply_voice {mine}"
    positions = [int(r[0].lstrip("i")) for r in spoken]
    assert positions == sorted(positions), f"{what}: spoken out of order: {[r[0] for r in spoken]}"
    print(f"PASS {what}: {REPLIES} replies each spoken in order, in {time.monotonic() - started:.1f}s", flush=True)


def set_speaker(on):
    """Taps the speaker until it reports the requested state. The app may still swap bundles after
    pairing, which rebuilds the screen, so one tap is not trusted. The lab opens with a topic card
    up; the speaker sits above it and is tapped with it up."""
    deadline = time.monotonic() + SPEAKER_WAIT
    while True:
        speaker = base.wait_for("the speaker", lambda f: next((n for n in f if (n.get("content-desc") or "").startswith((SPEAKER_OFF, SPEAKER_ON))), None))
        if speaker.get("content-desc").startswith(SPEAKER_ON if on else SPEAKER_OFF):
            return
        assert time.monotonic() < deadline, f"the speaker did not reach the requested state: {speaker.get("content-desc")!r}"
        send_journey.tap(speaker)
        time.sleep(2)


def dictated_switch(lab, scratch):
    """Dictate twice, then leave while the lab holds both replies."""
    mic.base.adb_serial = base.adb_serial
    base.shell("pm", "grant", base.PACKAGE, "android.permission.RECORD_AUDIO")
    audio = scratch / mic.MIC_FILE
    audio.write_bytes(mic.tone())
    remote = "/data/local/tmp/" + mic.MIC_FILE
    base.adb("push", str(audio), remote)
    mic.run_as("cp", remote, "files/" + mic.MIC_FILE)
    base.shell("rm", remote)

    def exact(label):
        return base.wait_for(label, lambda found: base.with_description(found, label))

    mic.open_voice_settings()
    send_journey.tap(mic.wait_text("hosted recognition", "With Soniox"))
    send_journey.tap(mic.scroll_to("send only on a tap", "Only when I tap"))
    send_journey.tap(mic.wait_text("close voice settings", "Done"))
    set_speaker(False)
    _, spoke = heard(scratch)
    finished_before = spoke.count("voice: spoke: finished")

    def control(line):
        lab.stdin.write(line + "\n")
        lab.stdin.flush()

    def conversation():
        # The thread as the chat replica has it: the thread row and its
        # message rows (the one-row conversation blob is no longer written).
        chat = send_journey.pull_bytes(send_journey.CHAT_DB, scratch / "chat")
        thread = send_journey.query(chat, "SELECT id, running FROM thread")
        if not thread:
            return {}
        rows = send_journey.query(chat, "SELECT item_id, sender, text, run_id FROM message WHERE thread_id=? ORDER BY position",
                                  (thread[0][0],))
        return {"thread_id": thread[0][0], "running": bool(thread[0][1]),
                "messages": [{"id": item, "from": sender, "text": text, "run": run} for item, sender, text, run in rows]}

    control("hold-reply")
    for count in (1, 2):
        send_journey.tap(exact("Talk; hold for hands-free"))
        # Both listens return identical words. An earlier bubble cannot prove
        # that the second draft is ready, or that the page has advanced.
        base.wait_for("new dictation", lambda nodes:
                      sum("Hello" in text for text in base.visible_text(nodes)) >= count or None)
        send_journey.tap(exact("Send what I said"))
        deadline = time.monotonic() + WAIT
        while True:
            first = conversation()
            owners = [m for m in first["messages"] if m["from"] == "owner" and m["text"] == "Hello Jevons."]
            if len(owners) == count:
                break
            assert time.monotonic() < deadline, f"expected {count} dictated sends in the transcript: {first}"
            time.sleep(0.2)
        assert first["running"] and first["messages"][-1]["from"] == "owner", first
    runs = [m["run"] for m in owners]
    assert len(set(runs)) == 2, owners
    device = send_journey.pull_bytes(send_journey.DEVICE_DB, scratch / "device")
    assert send_journey.query(device, "SELECT spoken FROM owner_message WHERE text = 'Hello Jevons.'") == [(1,), (1,)]

    other = "voice-switch-other"
    control("thread " + other)
    mic.wait_gone("the pad left the original conversation", "Hello Jevons.")
    assert conversation().get("thread_id") == other
    control("finish-reply")
    control("thread " + first["thread_id"])
    mic.wait_text("the finished reply in the original conversation", send_journey.AGENT_REPLY)
    replies = [m for m in conversation()["messages"] if m["from"] == "agent" and m.get("run") in runs]
    assert [m["run"] for m in replies] == runs, replies
    ids = [m["id"] for m in replies]
    deadline = time.monotonic() + WAIT
    while True:
        rows, spoke = heard(scratch)
        verdicts = [r for r in rows if r[0] in ids]
        finished = spoke.count("voice: spoke: finished") - finished_before
        if any(r[1] in ("silent", "skipped") for r in verdicts):
            break
        if len(verdicts) == 2 and all(r[1] == "spoken" for r in verdicts):
            break
        if time.monotonic() >= deadline:
            break
        time.sleep(0.5)
    print(f"Dictated switch: replies {ids}, verdicts {verdicts}, finished speech {finished}", flush=True)
    assert finished == 2 and [(r[0], r[1]) for r in verdicts] == [(i, "spoken") for i in ids], verdicts


def publish_baseline(lab, port, source):
    """Verify the isolated lab is serving the requested baseline before pairing."""
    modules = json.loads(source.read_text())
    lab.stdin.write(f"publish-file {source.resolve()}\n")
    lab.stdin.flush()
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        with urlopen(f"http://127.0.0.1:{port}/v1/pad/bundle", timeout=2) as response:
            served = json.load(response)
        served["modules"].pop("bundle_hash", None)
        if served["modules"] == modules:
            print(f"Baseline bundle {served['hash']}", flush=True)
            return
        time.sleep(0.1)
    raise AssertionError(f"The lab did not publish {source}")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--close-card", action="store_true",
                        help="put the lab's topic card away first, for a build from before the speaker answered with it up")
    parser.add_argument("--switch-only", action="store_true", help="run only the dictated conversation switch")
    parser.add_argument("--bundle", type=Path, help="publish these module sources from the isolated lab before pairing")
    args = parser.parse_args()
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = Path(tempfile.mkdtemp(prefix="jevons-reply-queue-journey-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
            if args.bundle:
                publish_baseline(lab, host_port, args.bundle)
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        if args.switch_only:
            dictated_switch(lab, scratch)
            return

        if args.close_card:
            send_journey.tap(base.wait_for("the topic card", lambda f: base.with_description(f, CARD_CLOSE)))
        set_speaker(True)
        burst(scratch)
        # The app goes behind (Home) before the replies land, and comes back: what the owner had
        # asked for when it went decides them, and they are said on return.
        burst(scratch, away="home")
        # The speaker stays latched after Home. The same choice covers replies that
        # arrive after the app is killed.
        burst(scratch, away="killed")
        dictated_switch(lab, scratch)
    except AssertionError:
        send_journey.diagnose(scratch)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Reply queue journey passed")


if __name__ == "__main__":
    main()
