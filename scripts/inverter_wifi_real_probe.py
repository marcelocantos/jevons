# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Ask a real inverter's Wi-Fi module who it is and how it is set, changing nothing.

A GoodWe module keeps its own "Solar-WiFi…" network up beside whatever it is set to join, so a
lab device in range can join it, send the search words and a handful of questions in command
mode, and leave. The questions are the host's own lab-build list (LocalWifi.LAB_QUESTIONS): the
script names them, it does not write them, so it cannot send a setting or ask the passphrase
question, AT+WSKEY, whose answer would be the old network's passphrase. This is how the protocol
is checked against the hardware, through the same host calls as the setup (LocalWifi.java: the
system's own sheet to join, a socket bound to that network).

Runs a lab build against the lab backend on a lab device held with spyder; never an owner's
device, and never the emulator, which has no Wi-Fi in range of anything.

    spyder reserve ASUS --as inverter-wifi --ttl 1800 --note "inverter module read-only check"
    make build && make -C android lab LAB_ORIGIN=http://127.0.0.1:17483
    uv run --no-project python -B scripts/inverter_wifi_real_probe.py --device ASUS \
        --as inverter-wifi --port 17483 --ssid Solar-WiFi218W0071
"""

import argparse
import importlib.util
import json
import re
import shutil
import subprocess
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

APK = ROOT / "android/app/build-lab/outputs/apk/debug/app-debug.apk"
QUESTIONS = ["version", "ssid", "link", "quality", "address", "scan"]

# Appended to jevons.luau: the app as it is, and one read-only conversation with the module.
PROBE_LUAU = """
do
	local MARK, SSID = "%(mark)s", "%(ssid)s"
	local QUESTIONS = %(questions)s
	local init = app.init
	local function say(kind, data) host.log(MARK, kind, data) end
	function app.init(env)
		init(env)
		host.after(5, function()
			say("start", { can = env.capabilities.local_wifi == true })
			host.wifi_join({ ssid = SSID, passphrase = "12345678", timeout = 90 }, function(res)
				say("join", res)
				if not res.joined then return end
				local targets = { res.gateway, "10.10.100.253", "10.10.100.254" }
				local function finish()
					host.wifi_module({ to = targets[1], ask = "quit" }, function()
						host.wifi_leave()
						say("done", {})
					end)
				end
				local function ask(to, i)
					if i > #QUESTIONS then
						targets[1] = to
						finish()
						return
					end
					local asked = { to = to, ask = "question", about = QUESTIONS[i], timeout = if QUESTIONS[i] == "scan" then 12 else 4 }
					host.wifi_module(asked, function(r)
						say("answer", { q = QUESTIONS[i], reply = r.text, error = r.error })
						ask(to, i + 1)
					end)
				end
				local function search(i)
					if i > #targets then
						say("silent", {})
						host.wifi_leave()
						say("done", {})
						return
					end
					if targets[i] == "" then return search(i + 1) end
					host.wifi_module({ to = targets[i], ask = "search", timeout = 3 }, function(r)
						say("search", { to = targets[i], found = r.found, refused = r.refused, error = r.error })
						if r.found then
							host.wifi_module({ to = targets[i], ask = "open" }, function()
								ask(targets[i], 1)
							end)
						else
							search(i + 1)
						end
					end)
				end
				search(1)
			end)
		end)
	end
end
"""


def probe_bundle(mark, ssid):
    modules = {p.stem: p.read_text() for p in (ROOT / "internal/padmod/bundle").glob("*.luau")}
    source = modules["jevons"]
    at = source.rindex("return app")
    probe = PROBE_LUAU % {"mark": mark, "ssid": ssid,
                          "questions": "{ " + ", ".join(json.dumps(q) for q in QUESTIONS) + " }"}
    modules["jevons"] = source[:at] + probe + "\n" + source[at:]
    return modules


def lines(mark):
    found = []
    pattern = re.compile(re.escape(mark) + r" (\w+) (\{.*\}|\[\])\s*$")
    for line in base.adb("logcat", "-d", "-s", "Jevons:I", check=False, timeout=120).splitlines():
        m = pattern.search(line)
        if m:
            try:
                found.append((m.group(1), json.loads(m.group(2)) or {}))
            except json.JSONDecodeError:
                found.append((m.group(1), {"unreadable": m.group(2)[:200]}))
    return found


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--device", required=True, help="a lab device's spyder alias")
    parser.add_argument("--as", dest="owner", required=True, help="the name the device is reserved under")
    parser.add_argument("--port", type=int, required=True, help="the port the lab APK was built to reach")
    parser.add_argument("--ssid", required=True, help="the module's own network, e.g. Solar-WiFi218W0071")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    if not args.ssid.startswith("Solar-WiFi"):
        raise SystemExit("This only ever joins an inverter module's own network")
    held = json.loads(subprocess.check_output(["spyder", "reservations", "--json"], text=True) or "[]")
    if not any(r.get("device") == args.device and r.get("owner") == args.owner for r in held):
        raise SystemExit(f"{args.device} is not reserved as {args.owner}: reserve it with spyder first")
    resolved = json.loads(subprocess.check_output(["spyder", "resolve", args.device], text=True))
    serial = resolved.get("serial") or resolved.get("android_serial") or resolved.get("uuid")
    if not serial:
        raise SystemExit(f"spyder gave no serial for {args.device}: {resolved}")
    base.adb_serial = serial
    sending.base.adb_serial = serial
    mark = f"invprobe{int(time.time())}"
    scratch = Path(tempfile.mkdtemp(prefix="jevons-inverter-probe-"))
    subprocess.run(["spyder", "install", args.device, str(APK), "--as", args.owner], check=True, timeout=300)
    lab = None
    try:
        lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
        base.pair(args.port, host_port, code)
        bundle = scratch / "bundle.json"
        bundle.write_text(json.dumps(probe_bundle(mark, args.ssid)))
        bundle.chmod(0o600)
        lab.stdin.write(f"publish-file {bundle}\n")
        lab.stdin.flush()
        deadline = time.monotonic() + 240
        tapped, shown = 0.0, 0
        while time.monotonic() < deadline:
            heard = lines(mark)
            for kind, data in heard[shown:]:
                print(f"  {kind}: {json.dumps(data)[:1500]}", flush=True)
            shown = len(heard)
            if any(kind == "done" for kind, _ in heard) or any(kind == "join" and not d.get("joined") for kind, d in heard):
                break
            if any(kind == "start" for kind, _ in heard) and not any(kind == "join" for kind, _ in heard) \
                    and time.monotonic() - tapped > 4:
                # The system's own sheet: the network by name, then its Connect button if it has one.
                found = base.nodes()
                # An element with no children is false, so the fallback is by None, not by truth.
                target = base.with_text(found, "Connect")
                if target is None:
                    target = sending.find_text(found, args.ssid)
                if target is not None:
                    sending.tap(target)
                    tapped = time.monotonic()
            time.sleep(1)
        heard = lines(mark)
        if not any(kind == "done" for kind, _ in heard):
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            raise SystemExit("the conversation with the module did not finish")
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        shutil.rmtree(scratch, ignore_errors=True)


if __name__ == "__main__":
    main()
