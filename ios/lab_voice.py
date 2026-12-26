# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""Journey: the iOS host's direct voice link, in the signed Catalyst lab, with the real providers.

The lab backend uses the real Soniox and Google keys from this Mac's login keychain
(`jevons lab --live-voice`). The lab app (MacLab.swift, LAB_VOICE=direct) pairs, asks the Mac for a
voice sample, dictates once and stops, then dictates again and leaves the foreground
mid-dictation. The lab build never opens the Mac's microphone (one silent frame stands in) and
never plays a clip (it is decoded only); this script checks the system log says the same.

Afterwards:
- the host's own timing lines show the dictations went direct, each on
  the key the service kept warm on the Mac before the tap (no key came to the device ahead);
- the service charged what the host reported: no grant's hold is still standing, and the seconds
  charged are the audio sent, not the 300 s each grant could have run;
- no provider key (the primary keys or any temporary "snx_temp" key) is in the lab's home or
  output, the app's container, its output and log lines, or the system log searched.

Then two legs with the lab's own provider refusing the dictation (`--refuse-voice socket`, which
refuses the socket, and `start`, which refuses the stream's start once read; LAB_VOICE=refused).
The lab keeps no key warm, so the tap's grant holds its 300 s at once. Each leg checks
that the host said why and returned the hold. A rejected start may relay,
while an authorization refusal stops with its reason visible on the pad.

Costs a fraction of a cent of provider use. Run: `make -C ios voice-lab`.
"""

import datetime
import json
import os
import re
import secrets
import selectors
import string
import subprocess
import sys
import tempfile
from pathlib import Path

import lab

KEYCHAIN = [("com.canticode.jevons.soniox", "soniox"), ("com.canticode.jevons.speech", "google")]
TEMPORARY_KEY = b"snx_temp"
CONTAINER = Path.home() / "Library" / "Containers" / "com.canticode.jevons.maclab"
SAMPLE_RATE = 16000
# Two dictations of one silent frame each: a second each at most once rounded up.
MOST_CHARGED = 10
TIMING = re.compile(r"voice:? timing: (dictation|speech) direct (.*)")


def keys():
    if os.environ.get("JEVONS_KEYCHAIN_TESTS") != "1":
        raise SystemExit("reaches the login keychain and can raise an unlock dialog: set JEVONS_KEYCHAIN_TESTS=1 to run it")
    found = {}
    for service, account in KEYCHAIN:
        got = subprocess.run(["security", "find-generic-password", "-s", service, "-a", account, "-w"],
                             capture_output=True, text=True)
        assert got.returncode == 0, f"no {account} key in the keychain"
        found[account] = got.stdout.strip().encode()
    return found


def system_log(start, predicate):
    return subprocess.run(["/usr/bin/log", "show", "--style", "compact", "--start", start, "--predicate", predicate],
                          capture_output=True, check=True).stdout


def leaks(blobs, found):
    out = []
    for where, data in blobs.items():
        if TEMPORARY_KEY in data:
            out.append(f"{where}: a temporary Soniox key")
        for name, key in found.items():
            if key and key in data:
                out.append(f"{where}: the {name} key")
    return out


# Why the host's log says the relay stood in when the lab's provider refuses the stream's start.
START_REFUSED = "Soniox did not finish the dictation"


def leg(app, shots, found, mode):
    """One run of the lab app against a fresh lab: mode is direct, or a way the lab's provider refuses."""
    root = subprocess.check_output(["scratch-root"], text=True).strip()
    with tempfile.TemporaryDirectory(prefix="jevons-voice-lab.", dir=root) as work:
        folder = Path(work)
        home = folder / "home"
        home.mkdir(mode=0o700)
        code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(8))
        start = datetime.datetime.now().strftime("%Y-%m-%d %H:%M:%S")
        flags = [] if mode == "direct" else ["--refuse-voice", mode]
        with open(folder / "lab.err", "w") as err, subprocess.Popen(
            ["../bin/jevons", "lab", "--home", home, "--addr", "127.0.0.1:0", "--offline-first", "--live-voice", *flags],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=err, text=True,
        ) as daemon:
            try:
                daemon.stdin.write(code + "\n")
                daemon.stdin.close()
                with selectors.DefaultSelector() as selector:
                    selector.register(daemon.stdout, selectors.EVENT_READ)
                    if not selector.select(15):
                        raise TimeoutError("Lab did not start")
                ready = re.fullmatch(r"READY 127\.0\.0\.1:(\d+)", daemon.stdout.readline().strip())
                if not ready:
                    raise RuntimeError("Missing loopback lab address")
                voice = {"direct": "direct", "socket": "access_refused", "start": "refused"}[mode]
                lines, app_log = lab.launch(app, ready[1], code, shots, env=(f"LAB_VOICE={voice}",))
            finally:
                daemon.terminate()
                daemon.wait()

        # The Mac's microphone and speakers: no microphone permission asked for or used by the
        # lab app, and no audio device started for it.
        mic = system_log(start, 'subsystem == "com.apple.TCC" AND eventMessage CONTAINS "kTCCServiceMicrophone"'
                                ' AND eventMessage CONTAINS "com.canticode.jevons.maclab"')
        audio = system_log(start, 'process == "coreaudiod" AND (eventMessage CONTAINS "com.canticode.jevons.maclab"'
                                  ' OR eventMessage CONTAINS "Jevons")')
        mic_lines = [l for l in mic.decode("utf-8", "replace").splitlines() if "maclab" in l]
        audio_lines = [l for l in audio.decode("utf-8", "replace").splitlines() if "maclab" in l or "Jevons" in l]
        print(f"{mode}: microphone: {len(mic_lines)} permission events for the lab app; "
              f"audio devices: {len(audio_lines)} coreaudiod events for the lab app")
        assert not mic_lines, "the lab app asked for the Mac's microphone"
        assert not audio_lines, "coreaudiod served the lab app: " + audio_lines[0][:200]

        text = app_log.decode("utf-8", "replace")
        timing = [(m[1], dict(kv.split("=", 1) for kv in m[2].split() if "=" in kv)) for m in TIMING.finditer(text)]
        dictation = [f for kind, f in timing if kind == "dictation" and "credential_ms" in f]
        assert "report not delivered" not in text and "report refused" not in text, "a dictation report did not land"
        if mode == "direct":
            assert len(dictation) == 2, f"expected two direct dictations, saw {len(dictation)}"
            # No key came to the device before a tap: the service handed over exactly one key per tap
            # (its own log of every key it hands over), the one it kept warm on the Mac when one was
            # fresh enough, and the host saw the same. The first tap follows the note at once, so its
            # key is warm.
            handed = re.findall(r"voice: key \w+ handed to device \w+ \((warm|fresh), ", (folder / "lab.err").read_text())
            ahead = [f.get("ahead") for f in dictation]
            assert ["1" if h == "warm" else "0" for h in handed] == ahead, \
                f"the keys handed over do not match the taps: service {handed}, host ahead={ahead}"
            assert ahead[0] == "1", f"the first tap did not get the warm key: {dictation}"
            # The settings sample is made and kept by the Mac (/v1/speech/sample), not fetched
            # by the pad with a grant of its own.
            assert "LAB voice sample fetched and decoded, not played" in lines, "the voice sample did not arrive"
            assert "relayed through the Mac" not in text, "the relay stood in"
        else:
            # A grant made for the dictation, refused by the provider, and the relay standing in.
            assert [f.get("ahead") for f in dictation] == ["0"], f"expected one grant made at the tap: {dictation}"
            if mode == "socket":
                # MacLab.swift reports this only once the pad's status shows the refusal's words; the
                # host writes no log line of its own for it.
                assert "LAB credential refusal visible" in lines, "the pad did not show the refusal"
                assert "relayed through the Mac" not in text, "a refused credential reached the relay"
            else:
                assert f"direct dictation link not made ({START_REFUSED}); relayed through the Mac" in text, \
                    "the relay did not stand in after a rejected start"
                # The start the host sent the lab's provider was the service's brief, as made.
                sent = json.loads((home / "lab-provider.json").read_text())
                assert sent["Starts"] == 1 and sent["Brief"] == 1, f"the host's start was not the service's brief: {sent}"

        usage = json.loads((home / "voice-usage.json").read_text())
        standing = [g.get("Session", "") for g in (usage.get("Grants") or {}).values() if g.get("Held")]
        assert not standing, f"dictations whose end was never reported: {standing}"
        charged = usage.get("Samples", 0) / SAMPLE_RATE
        if mode == "socket":
            assert charged == 0, f"charged {charged:.0f} s for a refused credential"
        else:
            assert 0 < charged <= MOST_CHARGED, f"charged {charged:.0f} s for dictations of a silent frame"

        blobs = {"app output": "\n".join(lines).encode(), "app log": app_log, "system log": mic + audio}
        for path in folder.rglob("*"):
            if path.is_file():
                blobs["lab:" + str(path.relative_to(folder))] = path.read_bytes()
        for path in CONTAINER.rglob("*"):
            if path.is_file() and not path.is_symlink():
                try:
                    blobs["app:" + str(path.relative_to(CONTAINER))] = path.read_bytes()
                except OSError:
                    pass
        found_leaks = leaks(blobs, found)
        assert not found_leaks, "a provider key was found: " + "; ".join(found_leaks)
        if mode == "direct":
            print(f"direct: 2 dictations on keys kept warm on the Mac, sample from the Mac; {charged:.0f} s charged, "
                  f"every hold settled; {len(blobs)} files and logs searched, no key found")
        else:
            route = "refusal visible on the pad" if mode == "socket" else "the relay stood in"
            print(f"refused {mode}: the grant's hold given back, {route}; {charged:.0f} s charged, "
                  f"every hold settled; {len(blobs)} files and logs searched, no key found")


def run(app, shots):
    found = keys()
    for mode in ("direct", "socket", "start"):
        leg(app, shots, found, mode)
    print("iOS voice direct journey passed")


if __name__ == "__main__":
    run(*sys.argv[1:])
