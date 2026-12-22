# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A stand-in for a GoodWe inverter's Wi-Fi module, for tests.

It speaks what the module's maker documents (Hi-Flying HF-LPB100 User Manual, 4.2) with GoodWe's
search words: a datagram "WIFIKIT-214028-READ" on UDP 48899 is answered "address,MAC,name"; "+ok"
then opens command mode; each command is a line ending in a carriage return, answered
"+ok[=value]\\r\\n\\r\\n" or "+ERR=-n\\r\\n\\r\\n". AT+WSSSID, AT+WSKEY and AT+WMODE are kept and
take effect at AT+Z, the restart. Restarted with the network it was told to expect, it answers the
search from an address on that network, as a module that has joined its router does.

What it was sent is written to --state as JSON after every datagram, so a test can see it.
Nothing here is evidence of how a real module behaves: that is what the sources say, not this.

    python3 scripts/fake_wifi_module.py --port 48899 --expect-ssid "Lab Home" \\
        --expect-key lab-passphrase-0001 --state /tmp/module.json
"""

import argparse
import json
import socket

SEARCH = "WIFIKIT-214028-READ"
AUTH = {"OPEN", "SHARED", "WPAPSK", "WPA2PSK"}
ENCRY = {"NONE", "WEP", "TKIP", "AES"}


class Module:
    def __init__(self, args):
        self.args = args
        self.ssid, self.key, self.mode = "OldNet", "WPA2PSK,AES,oldoldold", args.mode
        self.armed, self.at, self.restarted, self.joined = set(), set(), False, False
        self.writes, self.heard = 0, []

    def state(self):
        return {"ssid": self.ssid, "key": self.key, "mode": self.mode, "restarted": self.restarted,
                "joined": self.joined, "writes": self.writes, "heard": self.heard}

    def datagram(self, text, peer):
        self.heard.append(text)
        if self.args.silent:
            return None
        if text.strip() == SEARCH:
            self.armed.add(peer)
            address = self.args.home_address if self.joined else "10.10.100.253"
            return f"{address},{self.args.mac},{self.args.name}"
        if text == "+ok":
            if peer in self.armed and not self.args.no_at:
                self.at.add(peer)
            return None
        if peer not in self.at or text[-1:] not in ("\r", "\n"):
            return None
        line = text.rstrip("\r\n")
        cmd, sep, value = line.partition("=")

        def ok(v=None):
            return ("+ok" if v is None else "+ok=" + v) + "\r\n\r\n"

        if cmd == "AT+WSSSID":
            if not sep:
                return ok(self.ssid)
            if not 1 <= len(value.encode()) <= 32:
                return "+ERR=-4\r\n\r\n"
            self.ssid, self.writes = value, self.writes + 1
            return ok()
        if cmd == "AT+WSKEY":
            if not sep:
                return ok(self.key)
            parts = value.split(",", 2)
            if len(parts) != 3 or parts[0] not in AUTH or parts[1] not in ENCRY or not 8 <= len(parts[2]) <= 63:
                return "+ERR=-4\r\n\r\n"
            if self.args.cuts_key_at:
                parts[2] = parts[2].split(self.args.cuts_key_at)[0]
            self.key, self.writes = ",".join(parts), self.writes + 1
            return ok()
        if cmd == "AT+WMODE":
            if not sep:
                return ok(self.mode)
            if value not in ("AP", "STA", "APSTA"):
                return "+ERR=-4\r\n\r\n"
            self.mode, self.writes = value, self.writes + 1
            return ok()
        if cmd == "AT+VER" and not sep:
            return ok("4.02.10.fake")
        if cmd == "AT+Z" and not sep:
            self.restarted = True
            self.at.clear()
            self.armed.clear()
            self.joined = (self.mode != "AP" and self.ssid == self.args.expect_ssid
                           and self.key == "WPA2PSK,AES," + self.args.expect_key)
            return ok()
        if cmd == "AT+Q" and not sep:
            self.at.discard(peer)
            return None
        return "+ERR=-2\r\n\r\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--bind", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=48899)
    parser.add_argument("--reply-port", type=int, default=0,
                        help="answer to this port at the sender's address, as some modules do; 0 answers the sender's own port")
    parser.add_argument("--mac", default="AABBCCDDEEFF")
    parser.add_argument("--name", default="Solar-WiFi9KEH1234")
    parser.add_argument("--mode", default="APSTA", choices=["AP", "STA", "APSTA"])
    parser.add_argument("--expect-ssid", default="")
    parser.add_argument("--expect-key", default="")
    parser.add_argument("--home-address", default="192.168.1.77")
    parser.add_argument("--no-at", action="store_true", help="answer the search but take no commands")
    parser.add_argument("--silent", action="store_true", help="answer nothing")
    parser.add_argument("--cuts-key-at", default="", help="store only the passphrase up to this character")
    parser.add_argument("--state", help="a file to write what was sent to, as JSON")
    args = parser.parse_args()
    module = Module(args)
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind((args.bind, args.port))
    print("READY", sock.getsockname()[1], flush=True)
    while True:
        data, peer = sock.recvfrom(2048)
        reply = module.datagram(data.decode("utf-8", "replace"), peer[0])
        if reply is not None:
            sock.sendto(reply.encode(), (peer[0], args.reply_port or peer[1]))
        if args.state:
            with open(args.state + ".tmp", "w") as out:
                json.dump(module.state(), out)
            import os
            os.replace(args.state + ".tmp", args.state)


if __name__ == "__main__":
    main()
