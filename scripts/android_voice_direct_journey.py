# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: dictation and spoken replies go straight to the voice providers, and the credential
that lets them never lands anywhere it could leak.

On a private emulator, with a lab build and the lab backend using the real Soniox and Google keys
from this Mac's login keychain (`jevons lab --live-voice`):
- the app's microphone is the lab's injected audio: sentences spoken by macOS `say` into a file
  (never through the speakers), which the lab build reads in place of the microphone;
- direct: each dictation reaches Soniox from the device itself (the host's "dictation direct"
  timing lines) with the key the service kept warm on the Mac before the tap and a start message
  (the owner's context) made at the tap, its words land in the transcript, and no key comes to
  the device ahead of a tap; a hosted voice sample is fetched from Google by the device ("speech
  direct");
- relayed: the same with the lab refusing every direct credential (`--relay-voice`); the words
  still land, through the Mac, and the owner is shown why ("Direct voice link failed");
- direct, last: the owner leaves the app mid-dictation (Home) and comes back; that is the fourth
  dictation within a key's life, so the service says to use the relay and the host does,
  quietly: the owner is shown nothing, since nothing failed;
- refused-socket and refused-start: the lab grants each dictation's credential only at the tap
  (`--refuse-voice`), for a provider of its own that refuses the socket or the stream's start; the
  host says why, gives the grant's hold back, and the relay takes the dictation with its words;
- refused-start-slow: the same, with the lab slow to answer the credential and to refuse
  (`--slow-voice`), so the audio the host keeps for the relay is far more than the relay's old
  50-frame queue held: the relay takes all of it, and the words still land;
- afterwards no provider key (the primary keys or any temporary "snx_temp" key) is in logcat,
  the app's files (its replicas included) or the lab's home and output;
- direct: the service charged the day's allowance with what the host reported for every
  dictation, the one left by going Home included: no grant's hold is still standing, and the
  seconds charged are the audio sent, not the 300 s each grant could have run.

It prints the latency of each route: from the tap to the first words, from the second tap to the
final words, and the time to fetch a spoken sample.

This costs a few cents of real provider use (about half a minute of Soniox and two Google samples a
run). Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    uv run --no-project scripts/android_voice_direct_journey.py --serial emulator-5554
        --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17467 --shots DIR
"""

import argparse
import importlib.util
import json
import math
import os
import re
import secrets
import shutil
import sqlite3
import statistics
import string
import subprocess
import sys
import tarfile
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

spec = importlib.util.spec_from_file_location("replay", ROOT / "scripts" / "android_voice_memory_journey.py")
replay = importlib.util.module_from_spec(spec)
spec.loader.exec_module(replay)
base = replay.base

PACKAGE = base.PACKAGE
SAMPLE_RATE = 16000
MIC_FILE = "lab-mic.pcm"
WAIT = 40.0
# Silence after the sentence before the owner taps again, so the last word is in.
TAIL_SECONDS = 1.5
# What the owner says, and a word each must come back with.
SENTENCES = [
    ("Please check the weather in Melbourne tomorrow morning.", "Melbourne"),
    ("Remind me to call the bank about the invoice on Friday.", "invoice"),
    ("Book a table for four at the Italian place near the station.", "table"),
]
# Keychain entries the service reads its provider keys from (internal/service/credential.go).
KEYCHAIN = [("com.canticode.jevons.soniox", "soniox"), ("com.canticode.jevons.speech", "google")]
TEMPORARY_KEY = b"snx_temp"
TIMING = re.compile(r"voice timing: (dictation|speech) (\w+) (.*)")
# How late the slow route's lab answers a dictation's credential, and refuses its start: under the
# host's 5 s wait for a credential, and together well past the 50 frames (5 s) the relay's queue
# once held.
SLOW_SECONDS = 3
# The fewest frames the slow route's host must hand the relay: more than that old queue.
SLOW_FRAMES = 51
# What the host says when the lab's provider refuses, by --refuse-voice mode.
REFUSALS = {"socket": "Soniox refused the dictation (403)", "start": "Soniox refused the dictation's start (400)"}


def spoken(text, scratch):
    """The sentence as 16 kHz 16-bit mono PCM, made by `say` into a file: nothing plays aloud."""
    aiff, wav = Path(scratch) / "said.aiff", Path(scratch) / "said.wav"
    subprocess.run(["say", "-o", str(aiff), text], check=True, timeout=60)
    subprocess.run(["afconvert", "-f", "WAVE", "-d", f"LEI16@{SAMPLE_RATE}", "-c", "1", str(aiff), str(wav)], check=True, timeout=60)
    raw = wav.read_bytes()
    at = raw.find(b"data")
    assert at >= 0, "afconvert wrote no data chunk"
    size = int.from_bytes(raw[at + 4:at + 8], "little")
    return raw[at + 8:at + 8 + size]


def start_lab(binary, scratch, flags):
    """base.start_lab with flags, its output kept in a file to be searched for keys afterwards."""
    home = Path(scratch) / "home"
    home.mkdir()
    code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(base.CODE_LENGTH))
    err = open(Path(scratch) / "lab.err", "w")
    lab = subprocess.Popen([binary, "lab", "--home", str(home), "--addr", "127.0.0.1:0", *flags],
                           stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=err, text=True)
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    ready = lab.stdout.readline()
    if not ready.startswith("READY"):
        lab.kill()
        raise SystemExit("lab backend did not start: " + ready + (Path(scratch) / "lab.err").read_text())
    return lab, int(ready.split()[1].rsplit(":", 1)[1]), code


def push_mic(pcm, scratch):
    local = Path(scratch) / MIC_FILE
    local.write_bytes(pcm)
    base.adb("push", str(local), "/data/local/tmp/" + MIC_FILE)
    replay.run_as("cp", "/data/local/tmp/" + MIC_FILE, "files/" + MIC_FILE)
    base.shell("rm", "/data/local/tmp/" + MIC_FILE)


def settings_choose(*wanted):
    tap = replay.tap
    # Settings, then Voice: opened only when they are closed.
    if not settings_open(base.nodes()):
        replay.open_voice_settings()
    for text in wanted:
        tap(replay.scroll_to(text, text, 12))
        time.sleep(0.5)


def settings_open(found):
    """The settings, or the list of voices in their place."""
    return base.with_description(found, "voiceSettings") is not None or replay.find_text(found, "Back to the voice settings") is not None


def settings_done():
    """Closes the settings, from the list of voices too."""
    for _ in range(4):
        found = base.nodes()
        if not settings_open(found):
            return
        back = replay.find_text(found, "Back to the voice settings")
        replay.tap(back if back is not None else replay.find_text(found, "Done"))
        time.sleep(1)
    raise AssertionError("the settings did not close")


def logcat():
    """Everything logged since the route began, as bytes (a log line need not be UTF-8)."""
    return subprocess.run(["adb", "-s", base.adb_serial, "logcat", "-d"], capture_output=True, check=True, timeout=60).stdout


def timings(log):
    """The host's voice timing lines, as (kind, route, {name: ms})."""
    out = []
    for line in log.decode("utf-8", "replace").splitlines():
        m = TIMING.search(line)
        if m:
            fields = dict(kv.split("=", 1) for kv in m.group(3).split() if "=" in kv)
            out.append((m.group(1), m.group(2), fields))
    return out


def dictate(sentence, word, seconds, toast=None, ready=None):
    """Dictates one sentence; answers the window its stream lies within, in seconds (charge_bound).
    ready, if given, is waited for just before the tap."""
    tap = replay.tap
    mic = base.wait_for("the microphone", lambda f: base.with_description(f, "Talk; hold for hands-free"))
    if ready:
        ready()
    began = time.monotonic()
    tap(mic)
    replay.wait_text("listening", "Listening")
    time.sleep(seconds + TAIL_SECONDS)
    tap(base.wait_for("send what I said", lambda f: base.with_description(f, "Send what I said")))
    replay.wait_text(f"the dictated words ({word}) in the transcript", word, WAIT)
    window = time.monotonic() - began
    if toast:
        # On voice's own line once the microphone is quiet, for a while.
        replay.wait_text("the owner told why", toast, 10)
    return window


# How long the owner dictates before leaving the app with Home, and stays away.
AWAY_AFTER_SECONDS = 3
AWAY_SECONDS = 3


def leave_mid_dictation(pcm, scratch):
    """The owner leaves the app with Home while dictating, then comes back to it. Answers the window
    the dictation's stream lies within, in seconds (charge_bound)."""
    push_mic(pcm, scratch)
    mic = base.wait_for("the microphone", lambda f: base.with_description(f, "Talk; hold for hands-free"))
    began = time.monotonic()
    replay.tap(mic)
    replay.wait_text("listening", "Listening")
    time.sleep(AWAY_AFTER_SECONDS)
    base.home()
    time.sleep(AWAY_SECONDS)
    base.launch_from_launcher()
    base.wait_for("the microphone again", lambda f: base.with_description(f, "Talk; hold for hands-free"))
    return time.monotonic() - began


# How many times one dictation's audio can be charged: once, or on the slow route twice, since the
# audio the lab's provider heard before it refused is reported as sent to it (the host cannot know
# a provider did not bill it) and the relay carries it again.
CHARGES_PER_DICTATION = {False: 1, True: 2}


def charge_bound(windows, slow):
    """The most the service may charge for the dictations whose stream windows are given.

    A stream lies within its window: from the tap on the microphone to the moment its words show in
    the transcript (or, left by going Home, to the app being back), measured by this journey. A
    direct dictation is charged what its host reports, the seconds of audio it sent (captured from
    the tap on), rounded up to a whole second (reportDictation's math.ceil), so at most
    ceil(window); the relay charges the audio it received, at most the window. keyLife plays no part: it bounds how many keys a device holds, not what a
    stream costs."""
    return sum(math.ceil(w) for w in windows) * CHARGES_PER_DICTATION[bool(slow)]


WARM_READY = re.compile(r"voice: warm key ready for device ")


def warm_key_made(scratch):
    """A wait for the service to make a new warm key for the device (on its next note, about every
    20 s), so the tap that follows at once finds one fresh: the service hands a warm key over only
    with 15 s of its open window left, so a tap later in the 20 s between notes gets a fresh key by
    design, and an oracle that tapped at an arbitrary moment would be a coin toss."""
    log = Path(scratch) / "lab.err"

    def ready():
        seen = len(WARM_READY.findall(log.read_text()))
        deadline = time.monotonic() + 30
        while len(WARM_READY.findall(log.read_text())) == seen:
            assert time.monotonic() < deadline, "no warm key was made within 30 s of notes"
            time.sleep(0.2)
    return ready


def charged_seconds(scratch, most):
    """The seconds the service charged for direct dictation, once every host report is in."""
    usage = json.loads((Path(scratch) / "home" / "voice-usage.json").read_text())
    standing = [g.get("Session", "") for g in (usage.get("Grants") or {}).values() if g.get("Held")]
    assert not standing, f"dictations whose end was never reported: {standing}"
    charged = usage.get("Samples", 0) / SAMPLE_RATE
    assert 0 < charged <= most, f"charged {charged:.0f} s for at most {most:.0f} s of audio"
    return charged


def hear_sample():
    """Plays the first hosted voice's sample from the settings; the emulator has no audio out."""
    settings_choose("Hosted voice")
    # The voice in use opens the list of voices, each with a control to hear it.
    replay.tap(replay.scroll_to("the voice picker", "›", 12))
    replay.tap(replay.scroll_to("a voice to hear", "Hear this voice", 12))
    time.sleep(8)
    settings_done()


def app_files(scratch):
    """Every file in the app's private storage, as {path: bytes}."""
    tar = Path(scratch) / "app.tar"
    with open(tar, "wb") as out:
        subprocess.run(["adb", "-s", base.adb_serial, "exec-out", "run-as", PACKAGE, "tar", "cf", "-", "."],
                       stdout=out, check=True, timeout=120)
    files = {}
    with tarfile.open(tar) as t:
        for member in t.getmembers():
            if member.isfile():
                files[member.name] = t.extractfile(member).read()
    return files


def module_ms(files, scratch, what):
    """The ms the voice module logged for `what` (pad_log in the app's device replica)."""
    dbs = {k: v for k, v in files.items() if Path(k).name.startswith("jevons-device.db")}
    if not dbs:
        return []
    where = Path(scratch) / "replica"
    where.mkdir(exist_ok=True)
    for name, data in dbs.items():
        (where / Path(name).name).write_bytes(data)
    found = []
    with sqlite3.connect(where / "jevons-device.db") as db:
        for (value,) in db.execute("SELECT line FROM pad_log"):
            if what in value:
                ms = re.search(r'"ms":\s*(\d+)', value)
                if ms:
                    found.append(int(ms.group(1)))
    return found


def secrets_in(blobs, keys):
    """Where any key (or a temporary Soniox key) shows up: names only, never the key."""
    leaks = []
    for where, data in blobs.items():
        if TEMPORARY_KEY in data:
            leaks.append(f"{where}: a temporary Soniox key")
        for name, key in keys.items():
            if key and key.encode() in data:
                leaks.append(f"{where}: the {name} key")
    return leaks


def run_route(args, route, keys, shots):
    scratch = tempfile.mkdtemp(prefix=f"jevons-voice-direct-{route}-")
    refused = route.removeprefix("refused-").removesuffix("-slow") if route.startswith("refused-") else None
    slow = route.endswith("-slow")
    flags = ["--live-voice"] + (["--relay-voice"] if route == "relayed" else []) + (["--refuse-voice", refused, "--device-port", str(args.port)] if refused else []) \
        + (["--slow-voice", f"{SLOW_SECONDS}s"] if slow else [])
    lab = None
    try:
        lab, host_port, code = start_lab(args.lab, scratch, flags)
        base.pair(args.port, host_port, code)
        base.shell("pm", "grant", PACKAGE, "android.permission.RECORD_AUDIO")
        base.adb("logcat", "-c")
        settings_choose("With Soniox", "Only when I tap")
        replay.shot(shots, f"{route}-0-settings")
        settings_done()
        said, windows = [], []
        for i, (sentence, word) in enumerate(SENTENCES):
            pcm = spoken(sentence, scratch)
            said.append(pcm)
            push_mic(pcm, scratch)
            # The owner is told once why the Mac stood in.
            told = "Direct voice link failed" if route != "direct" and i == 0 else None
            ready = warm_key_made(scratch) if route == "direct" else None
            windows.append(dictate(sentence, word, len(pcm) / (2 * SAMPLE_RATE), told, ready))
            time.sleep(1)
            replay.shot(shots, f"{route}-{i + 1}-dictated")
        if not refused:
            hear_sample()
            replay.shot(shots, f"{route}-8-after-sample")
            settings_done()
        if route == "direct":
            windows.append(leave_mid_dictation(said[-1], scratch))
            time.sleep(2)
        most = charge_bound(windows, slow)
        replay.shot(shots, f"{route}-9-after")
        log = logcat()
        lines = timings(log)
        text = log.decode("utf-8", "replace")
        files = app_files(scratch)
        lab.terminate()
        lab.wait()
        lab = None
        charged = charged_seconds(scratch, most) if route == "direct" or refused else None
        blobs = {"logcat": log}
        blobs.update({"app:" + k: v for k, v in files.items()})
        for path in Path(scratch).rglob("*"):
            if path.is_file() and path.suffix not in (".pcm", ".aiff", ".wav", ".tar"):
                blobs["lab:" + str(path.relative_to(scratch))] = path.read_bytes()
        leaks = secrets_in(blobs, keys)
        assert not leaks, "a provider key was found: " + "; ".join(leaks)
        dictation = [f for kind, r, f in lines if kind == "dictation"]
        # How each dictation ended is a fact the pad writes and the service logs once (slice 2).
        outcomes = re.findall(r"voice outcome: device \w+ dictation \S+ outcome=(\w+)", (Path(scratch) / "lab.err").read_text())
        assert len(outcomes) >= len(SENTENCES), f"the service logged {len(outcomes)} dictation ends for {len(SENTENCES)} sentences: {outcomes}"
        if route == "direct" and not refused:
            assert "failed" not in outcomes, f"a direct dictation was logged as failed: {outcomes}"
        if route == "direct":
            # No key came to the device ahead of a tap: the service handed over exactly one key per
            # sentence's tap (its own log of every key it hands over), each the one it kept warm on
            # the Mac (each tap follows a new warm key at once), and the host saw the same; the
            # fourth tap, at the cap, was given none.
            early = [f.get("ahead") for f in dictation if "credential_ms" in f]
            handed = re.findall(r"voice: key \w+ handed to device \w+ \((warm|fresh), ", (Path(scratch) / "lab.err").read_text())
            assert early == ["1"] * len(SENTENCES), f"a tap just after a warm key was made did not get it: ahead={early}"
            assert handed == ["warm"] * len(SENTENCES), f"the keys handed over do not match the taps: {handed}"
            assert any(r == "direct" and "first_words_ms" in f for kind, r, f in lines if kind == "dictation"), \
                "no direct dictation reached Soniox"
            assert any(kind == "speech" and r == "direct" for kind, r, f in lines), "no spoken sample came direct"
            # The dictation left by going Home is the fourth within a key's life: the service said to
            # use the relay, and the host did, quietly (no notice, nothing failed). No other relay.
            relays = re.findall(r"relayed through the Mac( quietly)?", text)
            assert relays == [" quietly"], f"the relay stood in other than quietly at the key cap: {relays}"
            assert "three direct dictations" in text, "the quiet relay was not for the key cap"
        elif refused:
            # Each dictation's grant was made at the tap and held its seconds; the provider refused
            # it, the host gave the hold back, and the relay took the dictation, its words intact.
            early = [f.get("ahead") for f in dictation if "credential_ms" in f]
            assert early == ["0"] * len(SENTENCES), f"expected a grant made at each tap: ahead={early}"
            assert text.count(REFUSALS[refused]) >= len(SENTENCES), f"the host did not say why: {REFUSALS[refused]}"
            assert text.count("relayed through the Mac") >= len(SENTENCES), "the relay did not stand in every time"
            if refused == "start":
                # The start each host sent the lab's provider was the service's brief, as made.
                sent = json.loads((Path(scratch) / "home" / "lab-provider.json").read_text())
                assert sent["Starts"] >= len(SENTENCES) and sent["Brief"] == sent["Starts"], \
                    f"a host's start was not the service's brief: {sent}"
            kept = [int(n) for n in re.findall(r"voice: the relay takes the dictation with (\d+) frames kept", text)]
            assert len(kept) >= len(SENTENCES), f"the relay did not take every dictation: {kept}"
            assert "fell behind" not in text and "could not take over" not in text, "the hand-over failed"
            if slow:
                # Each hand-over was more than the relay's old queue held, and all of it went.
                assert min(kept) >= SLOW_FRAMES, f"a slow hand-over kept too little to test the queue: {kept}"
        else:
            assert "relayed through the Mac" in text, "the relay did not stand in"
            assert not any(kind == "speech" and r == "direct" for kind, r, f in lines), "speech went direct"
        # The routes are compared on the sentences alone, not the dictation left by going Home.
        first = [int(f["first_words_ms"]) for f in dictation if "first_words_ms" in f][:len(SENTENCES)]
        final = [int(f["stop_to_final_ms"]) for f in dictation if "stop_to_final_ms" in f][:len(SENTENCES)]
        credential_all = [int(f["credential_ms"]) for f in dictation if "credential_ms" in f][:len(SENTENCES)]
        if route == "direct":
            speech = [int(f["credential_ms"]) + int(f["provider_ms"]) for kind, r, f in lines if kind == "speech"]
        elif refused:
            speech = []
        else:
            speech = module_ms(files, scratch, "hosted voice sample answered")
        # Where a direct dictation's first moments go: the credential, then the provider's socket.
        credential = credential_all
        opened = [int(f["open_ms"]) for f in dictation if "open_ms" in f][:len(SENTENCES)]
        return {"first_words_ms": first, "stop_to_final_ms": final, "speech_fetch_ms": speech,
                "credential_ms": credential, "open_ms": opened,
                "charged_seconds": charged, "checked": len(blobs)}
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)


def summary(values):
    if not values:
        return "none"
    return f"median {statistics.median(values):.0f} ms of {values}"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--shots", default=None, help="a directory for screenshots")
    parser.add_argument("--routes", default="direct,relayed,refused-socket,refused-start,refused-start-slow", help="which routes to run, in order")
    args = parser.parse_args()
    base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    shots = Path(args.shots) if args.shots else None
    replay.SHOTS = shots
    if os.environ.get("JEVONS_KEYCHAIN_TESTS") != "1":
        raise SystemExit("reaches the login keychain and can raise an unlock dialog: set JEVONS_KEYCHAIN_TESTS=1 to run it")
    keys = {}
    for service, account in KEYCHAIN:
        got = subprocess.run(["security", "find-generic-password", "-s", service, "-a", account, "-w"],
                             capture_output=True, text=True)
        assert got.returncode == 0, f"no {account} key in the keychain"
        keys[account] = got.stdout.strip()
    base.adb("install", "-r", args.apk, timeout=180)
    results = {}
    try:
        for route in args.routes.split(","):
            results[route] = run_route(args, route, keys, shots)
    except AssertionError:
        replay.shot(shots, "failure")
        # The voice lines logged, with anything key-like blanked, to see what happened.
        for line in logcat().decode("utf-8", "replace").splitlines():
            if "voice" in line.lower() and "snx_" not in line and not any(k and k in line for k in keys.values()):
                print("logcat:", line[-300:])
        raise
    for route, r in results.items():
        print(f"{route}: first words {summary(r['first_words_ms'])}; final after stop {summary(r['stop_to_final_ms'])}; "
              f"spoken reply fetched {summary(r['speech_fetch_ms'])}; {r['checked']} files and logs searched, no key found")
        if r["credential_ms"]:
            print(f"{route}: credential {summary(r['credential_ms'])}; socket open {summary(r['open_ms'])} (both from the tap)")
        if r["charged_seconds"] is not None:
            n = len(SENTENCES) + (1 if route == "direct" else 0)
            print(f"{route}: {r['charged_seconds']:.0f} s charged for {n} dictations, every hold settled")
    print("Voice direct journey passed")
    print(json.dumps(results))


if __name__ == "__main__":
    main()
