# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the owner taps a game in Play and the spyder player opens on that device with that game.

On a lab device held with spyder (never an owner's device), with a lab build, the lab backend
standing for that device (JEVONS_LAB_PLAY_DEVICE) and a stand-in game server registered with the
Mac's own spyder:
- the Play button beside Settings opens the games spyder streams now, the stand-in among them;
- one tap has spyder start its player on this device, and the sheet says it is playing;
- the player runs on the device, connected for that game (its log names it);
- when the game stops on the Mac it leaves the list, and the sheet says how to get one;
- a launch spyder refuses (a device it doesn't know) is said in red with what to do.

The stand-in only registers (its sideband hello, orientation landscape); it streams nothing, so the
player shows its waiting screen. The device is muted first; nothing here plays sound. Run:
    spyder reserve Pixel --as jevons-play --ttl 3600 --note "Play journey"
    uv run --no-project python -B scripts/android_play_journey.py --device Pixel --as jevons-play \
        --apk <lab apk> --port <its port>
"""

import argparse
import base64
import importlib.util
import json
import os
import socket
import subprocess
import tempfile
import threading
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

GAME = "jevons-play-lab"
PLAYER = "com.spyder.player"
LAUNCH_WAIT = 240.0
# Owner devices this journey refuses outright, whatever is reserved.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)


class StandIn:
    """A stream server as spyder's relay sees one: a sideband WebSocket and its hello, nothing more."""

    def __init__(self, name, orientation, addr="127.0.0.1:3030"):
        host, port = addr.rsplit(":", 1)
        self.sock = socket.create_connection((host, int(port)), timeout=10)
        key = base64.b64encode(os.urandom(16)).decode()
        self.sock.sendall((f"GET /ws/server?name={name} HTTP/1.1\r\nHost: {addr}\r\nUpgrade: websocket\r\n"
                           f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n").encode())
        head = b""
        while b"\r\n\r\n" not in head:
            chunk = self.sock.recv(1024)
            if not chunk:
                raise SystemExit("spyder closed the stand-in's sideband")
            head += chunk
        if b" 101 " not in head.split(b"\r\n", 1)[0]:
            raise SystemExit("spyder refused the stand-in: " + head.split(b"\r\n", 1)[0].decode())
        self.lock = threading.Lock()
        self.send(0x1, json.dumps({"type": "hello", "name": name, "orientation": orientation}).encode())
        self.sock.settimeout(None)
        threading.Thread(target=self.drain, daemon=True).start()

    def send(self, opcode, payload):
        mask = os.urandom(4)
        n = len(payload)
        head = bytes([0x80 | opcode]) + (bytes([0x80 | n]) if n < 126 else bytes([0x80 | 126]) + n.to_bytes(2, "big"))
        with self.lock:
            self.sock.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(payload)))

    def drain(self):
        """Reads what the relay sends (player_attached and the like), answering pings."""
        try:
            while True:
                h = self.sock.recv(2)
                if len(h) < 2:
                    return
                n = h[1] & 0x7F
                if n == 126:
                    n = int.from_bytes(self.sock.recv(2), "big")
                elif n == 127:
                    n = int.from_bytes(self.sock.recv(8), "big")
                payload = b""
                while len(payload) < n:
                    chunk = self.sock.recv(n - len(payload))
                    if not chunk:
                        return
                    payload += chunk
                if h[0] & 0x0F == 0x9:
                    self.send(0xA, payload)
        except OSError:
            return

    def close(self):
        try:
            self.send(0x8, b"\x03\xe8")
        except OSError:
            pass
        self.sock.close()


def any_of(*found):
    """The first node found (an ElementTree node with no children is false, so not `or`)."""
    return next((n for n in found if n is not None), None)


def catalogue():
    with __import__("urllib.request").request.urlopen("http://127.0.0.1:3030/stream/servers", timeout=5) as r:
        return [s["name"] for s in json.load(r)["servers"]]


def player_running():
    return base.shell("pidof", PLAYER, check=False).strip() != ""


def open_play():
    card = base.with_description(base.nodes(), "Dismiss topic")
    if card is not None:
        sending.tap(card)
        time.sleep(1)
    sending.tap(base.wait_for("the Play button beside Settings", lambda f: base.with_description(f, "Play a game")))
    # (Android draws a section's header in capitals.)
    base.wait_for("the Play sheet", lambda f: any_of(sending.find_text(f, "GAMES ON THE MAC"), sending.find_text(f, "Games on the Mac"),
                                                            sending.find_text(f, "No games are running")))


def pair(args, scratch, device):
    for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
        lab, host_port, code = base.start_lab(args.lab, str(scratch / f"lab-{device}"), env={"JEVONS_LAB_PLAY_DEVICE": device})
        try:
            base.pair(args.port, host_port, code)
            return lab
        except AssertionError as failed:
            print(f"pairing attempt {attempt} failed: {failed}", flush=True)
            lab.terminate()
            lab.wait()
    raise SystemExit("Could not pair the lab build; the journey did not run")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--device", required=True, help="a lab device's spyder alias, reserved with --as")
    parser.add_argument("--as", dest="owner", required=True, help="the name the lab device is reserved under")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    held = json.loads(subprocess.check_output(["spyder", "reservations", "--json"], text=True) or "[]")
    if not any(r.get("device") == args.device and r.get("owner") == args.owner for r in held):
        raise SystemExit(f"{args.device} is not reserved as {args.owner}: reserve it with spyder first")
    serial = json.loads(subprocess.check_output(["spyder", "resolve", args.device], text=True)).get("android_serial", "")
    if not serial or serial in OWNERS:
        raise SystemExit(f"Refusing {args.device}: not an Android lab device")
    base.adb_serial = serial
    sending.base.adb_serial = serial
    # Muted before anything starts: a game's audio must not be heard.
    for stream in (1, 2, 3, 4, 5, 10):
        base.shell("cmd", "audio", "adj-mute", str(stream), check=False)
    assert base.shell("cmd", "audio", "is-stream-mute", "3", check=False).strip().endswith("true"), "the device is not muted"
    if GAME in catalogue():
        raise SystemExit(f"a server called {GAME} is already registered with spyder")
    scratch = Path(tempfile.mkdtemp(prefix="jevons-play-"))
    base.adb("install", "-r", args.apk, timeout=180)
    base.shell("am", "force-stop", PLAYER, check=False)
    lab = standin = None
    try:
        standin = StandIn(GAME, "landscape")
        for _ in range(10):
            if GAME in catalogue():
                break
            time.sleep(0.5)
        assert GAME in catalogue(), "the stand-in did not register: " + ", ".join(catalogue())
        lab = pair(args, scratch, args.device)

        # 1. The game is listed, and one tap starts the player with it on this device.
        open_play()
        game = base.wait_for("the stand-in game in the list", lambda f: any_of(base.with_text(f, GAME), sending.find_text(f, "Play " + GAME)))
        print("PASS the Play sheet lists the games spyder streams", flush=True)
        base.adb("logcat", "-c", check=False)
        started = time.monotonic()
        sending.tap(game)
        deadline = time.monotonic() + LAUNCH_WAIT
        while time.monotonic() < deadline and not player_running():
            time.sleep(1)
        assert player_running(), "the player did not start"
        took = time.monotonic() - started
        log = ""
        for _ in range(20):
            log = base.adb("logcat", "-d", "-s", "SpyderPlayer:V", check=False)
            if f"server name: {GAME}" in log:
                break
            time.sleep(1)
        assert f"server name: {GAME}" in log, "the player did not start for the game: " + log[-600:]
        print(f"PASS one tap started the player for {GAME} in {took:.1f}s", flush=True)

        # Back in Jevons, the sheet says it is playing.
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.wait_for("the answer under the game", lambda f: sending.find_text(f, f"Playing {GAME} on this device."))
        print("PASS the sheet says it is playing", flush=True)

        # 2. The game stops on the Mac: it leaves the list, and the sheet says how to get one.
        base.shell("am", "force-stop", PLAYER, check=False)
        standin.close()
        standin = None
        base.wait_for("the list without the game", lambda f: sending.find_text(f, "No games are running on the Mac"))
        print("PASS a game that stopped leaves the list, which says how to get one", flush=True)

        # 3. A launch spyder refuses is said in red with what to do: here a device it doesn't know.
        lab.terminate()
        lab.wait()
        standin = StandIn(GAME, "landscape")
        lab = pair(args, scratch, "NoSuchLabDevice")
        open_play()
        sending.tap(base.wait_for("the stand-in game again", lambda f: any_of(base.with_text(f, GAME), sending.find_text(f, "Play " + GAME))))
        said = base.wait_for("the refusal", lambda f: sending.find_text(f, "Didn't start " + GAME), timeout=60)
        words = said.get("text") or said.get("content-desc")
        assert "doesn't know a device called NoSuchLabDevice" in words, words
        assert not player_running(), "a refused launch started the player"
        print(f"PASS a refused launch says why and what to do: {words}", flush=True)
        print("PASS android play journey", flush=True)
    finally:
        if standin is not None:
            standin.close()
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        base.shell("am", "force-stop", PLAYER, check=False)


if __name__ == "__main__":
    main()
