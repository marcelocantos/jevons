# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A locked lab phone starts an agent share and recovers from an APK replacement.

Run in cv's lab pool under a Spyder reservation. The microphone and position come from
files. Only the loopback relay and the Go test binary see the synthetic share.
"""
import json
import os
import re
import secrets
import string
import subprocess
import time
from urllib.request import urlopen

import android_live_location_journey as loc
import android_wake_journey as wake

base = loc.base
wake.base = base
pkg = base.PACKAGE
port = 17480
device = "S24"
apk = "android/app/build-lab/outputs/apk/debug/app-debug.apk"


def install():
    # The Spyder daemon cannot read the external build volume. As in
    # the other reserved lab journeys, stream the lab APK from here.
    result = base.adb("install", "-r", "-t", apk)
    assert "Success" in result, result


def main():
    serial = json.loads(subprocess.check_output(["spyder", "resolve", device]))["android_serial"]
    if not serial or serial != os.environ.get("JEVONS_HUB_SERIAL"):
        raise SystemExit("requires the reserved hub phone named by JEVONS_HUB_SERIAL")
    leases = json.loads(subprocess.check_output(["spyder", "reservations"]))
    if not any(l["owner"] == "jevons-hub" and l["device"] == device for l in leases):
        raise SystemExit("S24 reservation required")
    base.adb_serial = serial
    badging = subprocess.check_output(["aapt", "dump", "badging", apk], text=True)
    if "package: name='" + pkg + "'" not in badging:
        raise SystemExit("requires a lab APK")
    install()
    code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    relay = subprocess.Popen(["node", "relay/serve.mjs", "--port", "0"],
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    lab = None
    forwarded = []
    try:
        relay.stdin.write(key + "\n")
        relay.stdin.close()
        origin = relay.stdout.readline().split()[1]
        assert origin.startswith("http://127.0.0.1:")
        relay_port = origin.rsplit(":", 1)[1]
        lab = subprocess.Popen(["bin/hub-lab", "-test.run=^TestHubLab$"],
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                               env=dict(os.environ, JEVONS_HUB_LAB_CODE=code,
                                        JEVONS_LAB_LOCATION_KEY=key, JEVONS_LAB_LOCATION_RELAY=origin))
        ready = lab.stdout.readline()
        assert ready.startswith("READY http://127.0.0.1:"), ready
        host_port = int(ready.rsplit(":", 1)[1])

        def control(op):
            lab.stdin.write(op + "\n")
            lab.stdin.flush()
            return json.loads(lab.stdout.readline())

        base.adb("reverse", "tcp:" + relay_port, "tcp:" + relay_port)
        forwarded.extend([relay_port, str(port)])
        # A PIN-protected lab phone can start the lab app behind keyguard.
        # The real readiness signals are its microphone service and chat pull.
        base.clear_for_pairing()
        base.shell("run-as", pkg, "sh", "-c", "'mkdir -p files && touch files/lab-wake'")
        base.adb("reverse", f"tcp:{port}", f"tcp:{host_port}")
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
        for perm in ("ACCESS_COARSE_LOCATION", "ACCESS_FINE_LOCATION"):
            base.shell("pm", "grant", pkg, "android.permission." + perm)
        loc.write_lab_fix(-33.8568, 151.2153)
        wake.wait_until("microphone service", wake.listening, 12)
        pid = base.shell("pidof", pkg).strip()
        base.shell("input", "keyevent", "KEYCODE_HOME")
        base.shell("input", "keyevent", "KEYCODE_SLEEP")
        wake.wait_until("screen off", lambda: not wake.awake())

        def locked():
            return "isKeyguardShowing=true" in base.shell("dumpsys", "window") and not wake.awake()

        wake.wait_until("keyguard with screen off", locked, 10)
        # Phone in pocket, not a request racing the Home button. Wait out
        # Android's temporary TOP grace (read the phone's own time limit).
        activity = base.shell("dumpsys", "activity", "settings")
        grace = re.search(r"fg_to_bg_fgs_grace_duration=(\d+)", activity)
        if grace:
            time.sleep(int(grace.group(1)) / 1000)
        assert locked() and wake.listening()
        print("Keyguard on, screen off, wake service running. Grace:", grace and grace.group(1), flush=True)

        def share():
            start = time.monotonic()
            request = control("share")
            print("Requested", request["state"], request.get("advice", ""), flush=True)
            while time.monotonic() - start < 20:
                result = control("status")
                if result["state"] not in ("requested", "sharing") or base.shell("pidof", pkg, check=False).strip() != pid:
                    break
                time.sleep(0.25)
            print("after %.2fs" % (time.monotonic() - start), result["state"], result.get("problem", ""), flush=True)
            logs = base.adb("logcat", "-d", "-t", "2000", "--pid=" + pid, "-s", "AndroidRuntime", "Jevons")
            print("\n".join(line for line in logs.splitlines() if "Foreground" in line or "LocationService" in line))
            assert base.shell("pidof", pkg, check=False).strip() == pid, "pad process died"
            return result

        def notices(number):
            return base.shell("cmd", "notification", "list").count(f"|{pkg}|{number}|")

        result = share()
        assert result["state"] == "failed" and "Allow all the time" in result["problem"], result
        wake.wait_until("Settings guidance", lambda: notices(7405) == 1, 5)
        assert wake.listening() and locked()
        base.shell("pm", "grant", pkg, "android.permission.ACCESS_BACKGROUND_LOCATION")
        result = share()
        assert result["state"] == "sent" and not notices(7405), result
        assert locked() and "LocationService" in base.shell("dumpsys", "activity", "services", pkg)
        assert control("stop")["state"] == "ended"
        wake.wait_until("location stopped", lambda: "LocationService" not in base.shell("dumpsys", "activity", "services", pkg))

        # Exercise the second refusal point after the system accepted
        # startForegroundService. No Signal submission may be acknowledged.
        flag = "files/lab-refuse-location"
        base.shell("run-as", pkg, "touch", flag)
        try:
            result = share()
            assert result["state"] == "failed" and "Open Jevons on the Fold" in result["problem"], result
            assert wake.listening()
        finally:
            base.shell("run-as", pkg, "rm", "-f", flag)

        def chat():
            with urlopen(f"http://127.0.0.1:{host_port}/lab/bundle-state", timeout=3) as reply:
                return json.load(reply)

        previous = chat()["last_pull"]
        install()
        try:
            wake.wait_until("one resume notice after replacement", lambda: notices(7403) == 1, 12)
        except AssertionError:
            for line in base.shell("dumpsys", "activity", "broadcasts", pkg).splitlines():
                if "HubRecovery" in line or (pkg in line and "MY_PACKAGE_REPLACED" in line):
                    print(line[:350])
            raise
        finally:
            lines = base.adb("logcat", "-d", "-t", "5000", "-s", "ActivityManager", "Jevons").splitlines()
            for line in lines:
                if "HubRecovery" in line or "WakeService:" in line or (pkg in line and "Killing" in line):
                    print(line[:250])

        def waiting():
            s = chat()
            return s["last_pull"] > previous and s["waiting"] and s["background"]

        wake.wait_until("background sync after replacement", waiting, 12)
        assert locked() and not wake.listening() and notices(7403) == 1
        base.shell("input", "keyevent", "KEYCODE_WAKEUP")
        base.launch_from_launcher()
        wake.wait_until("listening resumed, notice cleared", lambda: wake.listening() and not notices(7403), 12)
        # Android 15+ also delivers BOOT_COMPLETED when an app is
        # first launched out of the stopped state. Check that broadcast
        # on the already paired app, without rebooting the shared phone.
        base.shell("am", "force-stop", pkg)
        base.launch_from_launcher()
        wake.wait_until("listening after a cold launch", wake.listening, 12)
        cold = base.shell("pidof", pkg).strip()
        logs = base.adb("logcat", "-d", "--pid=" + cold, "-s", "Jevons")
        assert "HubRecovery: restoring after android.intent.action.BOOT_COMPLETED" in logs
        assert not notices(7403)
        print("PASS locked share, refusal, replacement, background sync, resume and boot broadcast", flush=True)
    finally:
        base.shell("am", "force-stop", pkg, check=False)
        base.shell("input", "keyevent", "KEYCODE_WAKEUP", check=False)
        for p in forwarded:
            base.adb("reverse", "--remove", "tcp:" + p, check=False)
        if lab:
            lab.stdin.close()
            lab.wait(timeout=10)
        relay.terminate()
        relay.wait(timeout=10)


if __name__ == "__main__":
    subprocess.run(["spyder", "reserve", device, "--force", "--as", "jevons-hub", "--ttl", "300",
                    "--note", "Silent Android hub journey"], check=True)
    try:
        main()
    finally:
        subprocess.run(["spyder", "release", device, "--as", "jevons-hub"], check=True)
