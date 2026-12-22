# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Check the checkout and the contents of signed Jevons builds."""

import os
from pathlib import Path
import plistlib
import re
import subprocess
import sys
from urllib.parse import urlsplit
import zipfile


ROOT = Path(__file__).resolve().parents[1]
APP_ID = "com.canticode.jevons"
ORIGIN = os.environ.get("JEVONS_ORIGIN", "")
DENIED = [x.lower() for x in os.environ.get("JEVONS_EXCLUDE", "").split(",") if x]
NEEDLES = [x.encode(codec) for x in DENIED for codec in ("ascii", "utf-16le", "utf-16be")]


def require(ok, description):
    if not ok:
        raise SystemExit(description)


def check_origin():
    parsed = urlsplit(ORIGIN)
    require(re.fullmatch(r"https://[A-Za-z0-9][A-Za-z0-9.-]*(:[1-9][0-9]{0,4})?", ORIGIN)
            and parsed.hostname and (parsed.port or 443) <= 65535,
            "Set JEVONS_ORIGIN to the HTTPS origin of your Jevons service")


def scan(name, data):
    lower = data.lower()
    for word in DENIED:
        require(word not in name.lower(), "Unexpected name in " + name)
    for needle in NEEDLES:
        require(needle not in lower, "Unexpected content in " + name)


def source():
    names = subprocess.check_output(["git", "ls-files", "-z"], cwd=ROOT).split(b"\0")
    for name in filter(None, names):
        path = ROOT / os.fsdecode(name)
        if path.is_dir():
            pin = subprocess.check_output(["git", "rev-parse", "HEAD:" + os.fsdecode(name)], cwd=ROOT)
            actual = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=path)
            require(pin == actual, "Initialize pinned libraries with make deps")
            require(not subprocess.check_output(["git", "status", "--porcelain"], cwd=path),
                    "Modified dependency " + str(path))
            for lib in path.rglob("*"):
                if lib.is_file() and ".git" not in lib.parts:
                    scan(str(lib.relative_to(ROOT)), lib.read_bytes())
        else:
            scan(os.fsdecode(name), path.read_bytes())
    print("Checked product sources and pinned build inputs")


def packages():
    check_origin()
    rev = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT).decode().strip()
    require(not subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT),
            "Package checks require an unmodified tree")
    scan("daemon", (ROOT / "bin/jevons").read_bytes())
    lab_origin = "http://127.0.0.1:17777"
    for variant, suffix, url, other in [("build", "", ORIGIN, lab_origin), ("build-lab", ".lab", lab_origin, ORIGIN)]:
        apk = ROOT / "android/app" / variant / "outputs/apk/debug/app-debug.apk"
        subprocess.run(["apksigner", "verify", str(apk)], check=True)
        meta = subprocess.check_output(["aapt", "dump", "badging", str(apk)]).decode()
        require("package: name='" + APP_ID + suffix + "'" in meta, "Wrong Android package")
        require("launchable-activity: name='" + APP_ID + ".MainActivity'" in meta, "Wrong launcher")
        with zipfile.ZipFile(apk) as package:
            dex = []
            for member in package.infolist():
                require(not member.filename.lower().endswith(".plist"), "Unexpected Apple resource in APK")
                data = package.read(member)
                scan(member.filename, data)
                if member.filename.endswith(".dex"):
                    dex.append(data)
            classes = b"".join(dex)
            require(url.encode() in classes and rev[:9].encode() in classes, "Wrong Android revision or origin")
            require(other.encode() not in classes, "Android variant contamination")
        print("Verified", apk.relative_to(ROOT), rev[:9])
    for build, platform in [("mac", "maccatalyst"), ("device", "iphoneos"), ("simulator", "iphonesimulator")]:
        app = ROOT / "build/apple" / build / "Build/Products" / ("Debug-" + platform) / "Jevons.app"
        if build != "simulator":
            subprocess.run(["codesign", "--verify", "--strict", "--deep", str(app)], check=True)
        info = plistlib.loads(((app / "Contents" if build == "mac" else app) / "Info.plist").read_bytes())
        require(info["CFBundleIdentifier"] == APP_ID and info["JevonsAppCommit"] == rev
                and info["JevonsOrigin"] == ORIGIN and "audio" not in info.get("UIBackgroundModes", []),
                "Wrong Apple identity, revision, origin or background audio mode")
        for path in app.rglob("*"):
            if path.is_file():
                require(path.name != "MacInput.dylib", "Unexpected input driver")
                scan(str(path.relative_to(app)), path.read_bytes())
        print("Verified", platform, rev[:9])


# Two kinds of state (docs/sqlpipe-model.md, "Two kinds of state"): shared
# state lives on sqlpipe, local state in memory only. Nothing else is kept
# on a device, credentials apart. Each use of device storage below is
# counted per file and held to the committed baseline in both directions:
# a new use fails, and a removed one must be taken out of the baseline in
# the same change, so the count only moves by a deliberate commit.
STORAGE_BASELINE = ROOT / "scripts" / "storage-baseline.json"
STORAGE_PATTERNS = {
    ".luau": re.compile(r"host\.(?:set_pref|pref|set_journal|journal|files)\s*[(,]"),
    ".java": re.compile(r"getSharedPreferences\(|\.edit\(\)\.put|new FileOutputStream\(|Files\.write\(|Files\.move\("),
    ".swift": re.compile(r"UserDefaults|\.write\(to:|FileManager\.default\.(?:createFile|moveItem|copyItem)\("),
}
STORAGE_ROOTS = ["internal/padmod/bundle", "android/app/src/main/java", "ios/Jevons"]


def storage_uses():
    found = {}
    for top in STORAGE_ROOTS:
        for path in sorted((ROOT / top).rglob("*")):
            pattern = STORAGE_PATTERNS.get(path.suffix)
            if pattern is None or not path.is_file():
                continue
            n = len(pattern.findall(path.read_text(encoding="utf-8", errors="replace")))
            if n:
                found[str(path.relative_to(ROOT))] = n
    return found


def storage():
    import json
    # A reaction is a fact about a message, shared by the owner's devices
    # (docs/sqlpipe-model.md). Counting uses and raising the baseline once
    # let a preference stand in for that fact. This file may not use device
    # storage at all, and rewriting the baseline does not allow it.
    react = ROOT / "internal/padmod/bundle/reactions.luau"
    n = len(STORAGE_PATTERNS[".luau"].findall(react.read_text(encoding="utf-8")))
    require(n == 0, "reactions.luau stores a fact outside sqlpipe (%d uses); a reaction is a row, and rewriting the baseline does not allow it" % n)
    found = storage_uses()
    if len(sys.argv) > 2 and sys.argv[2] == "--write":
        STORAGE_BASELINE.write_text(json.dumps(found, indent=1, sort_keys=True) + "\n")
        print("Wrote", STORAGE_BASELINE.relative_to(ROOT))
        return
    baseline = json.loads(STORAGE_BASELINE.read_text())
    changed = sorted(f"{name}: {baseline.get(name, 0)} -> {found.get(name, 0)}"
                     for name in set(baseline) | set(found) if baseline.get(name, 0) != found.get(name, 0))
    require(not changed, "Device storage outside sqlpipe changed (docs/sqlpipe-model.md, \"Two kinds of state\"):\n  "
            + "\n  ".join(changed) + "\nShared state goes on sqlpipe, local state in memory. When a use is removed, "
            "or one is genuinely a credential, run scripts/check.py storage --write and say why in the commit.")
    print("Device storage: held at", sum(found.values()), "uses in", len(found), "files")


# Dictation audio lives in memory only, and is dropped once its words land
# (the owner, 2026-12-15): it is never written to a file, a cache, a temp
# file or a preference, on either host or in the bundle. The files that
# capture, carry or play the owner's voice may not touch device storage at
# all; the bundle may not store anything that names audio, a clip or the
# words heard (only removing an old preference, with nil, is allowed); and
# no host may name the clip store earlier builds kept, outside SavedClips,
# which deletes it.
VOICE_PATH = [
    "android/app/src/main/java/com/canticode/jevons/" + name for name in (
        "HostedSpeech.java", "DirectRecognition.java", "DirectVoice.java", "VoicePipes.java",
        "VoiceLink.java", "ConversationService.java", "AudioHost.java", "GuardedRecognition.java", "AudioSession.java", "Speaker.java")
] + ["ios/Jevons/Device/" + name for name in ("HostedRecognition.swift", "DirectVoice.swift")]
VOICE_WRITES = {
    ".java": re.compile(r"FileOutputStream|RandomAccessFile|Files\.(?:write|newOutputStream|move|copy)\(|openFileOutput|"
                        r"createTempFile|setOutputFile|SharedPreferences"),
    ".swift": re.compile(r"\.write\(to:|FileHandle\(forWriting|createFile|AVAudioFile\(forWriting|AVAudioRecorder\(|"
                         r"temporaryDirectory|cachesDirectory|documentDirectory|applicationSupportDirectory|UserDefaults"),
}
BUNDLE_STORED = re.compile(r"host\.(?:set_pref|set_journal|files)\s*\(")
VOICE_WORDS = re.compile(r"clip|audio|doubt|heard|pcm|wav", re.I)
CLIP_STORE = re.compile(r"voice-clips|VoiceClips")


def voice_audio():
    faults = []
    for rel in VOICE_PATH:
        path = ROOT / rel
        text = path.read_text(encoding="utf-8")
        for m in VOICE_WRITES[path.suffix].finditer(text):
            n = text.count("\n", 0, m.start()) + 1
            faults.append(f"{rel}:{n}: the voice path touches device storage ({m.group(0)})")
    for path in sorted(BUNDLE.glob("*.luau")):
        text = path.read_text(encoding="utf-8")
        for m in BUNDLE_STORED.finditer(text):
            args = call_arguments(text, m.end())
            if VOICE_WORDS.search(args) and not args.rstrip().rstrip(")").rstrip().endswith("nil"):
                n = text.count("\n", 0, m.start()) + 1
                faults.append(f"{path.name}:{n}: stores something of the owner's voice ({args.strip()[:60]})")
    for top in STORAGE_ROOTS[1:]:
        for path in sorted((ROOT / top).rglob("*")):
            if path.suffix in (".java", ".swift") and path.is_file() and path.stem != "SavedClips":
                if CLIP_STORE.search(path.read_text(encoding="utf-8", errors="replace")):
                    faults.append(f"{path.relative_to(ROOT)}: names the old clip store; only SavedClips may, to delete it")
    require(not faults, "Voice audio on device storage (the owner, 2026-12-15: memory only, dropped once its words land):\n  "
            + "\n  ".join(faults))
    print("Voice audio: the voice path writes no storage;", len(VOICE_PATH), "files checked")


# The bundle's clocks (internal/padmod/bundle/clock.luau): the host's
# monotonic clock counts from each device's boot, so a stamp from it means
# nothing on another device or after a reboot. It went into shared stamps
# twice on 2026-12-14. Only clock.luau reads a clock; and no write to
# sqlpipe or to storage takes clock.uptime among its arguments.
BUNDLE = ROOT / "internal" / "padmod" / "bundle"
CLOCK_READ = re.compile(r"host\.now\b|os\.time\b|os\.clock\b")
STORED_CALL = re.compile(r"(?:facts\.exec|host\.device_exec|host\.set_pref|host\.set_journal)\s*\(")


def call_arguments(text, start):
    """The text of a call's arguments, from just after its opening parenthesis."""
    depth, i = 1, start
    while i < len(text) and depth:
        depth += {"(": 1, ")": -1}.get(text[i], 0)
        i += 1
    return text[start:i]


def clocks():
    faults = []
    for path in sorted(BUNDLE.glob("*.luau")):
        text = path.read_text(encoding="utf-8")
        name = path.name
        if name != "clock.luau":
            for n, line in enumerate(text.splitlines(), 1):
                code = line.split("--", 1)[0]
                if CLOCK_READ.search(code):
                    faults.append(f"{name}:{n}: reads a clock directly; use clock.uptime() for durations here, clock.wall() or clock.wall_ms() for anything stored or shared")
        for m in STORED_CALL.finditer(text):
            if "uptime" in call_arguments(text, m.end()):
                n = text.count("\n", 0, m.start()) + 1
                faults.append(f"{name}:{n}: writes the boot clock (clock.uptime) to sqlpipe or storage; use clock.wall_ms()")
    require(not faults, "Clock faults:\n  " + "\n  ".join(faults))
    print("Clocks: read only in clock.luau; no boot-clock stamp written")


# Every native log line reaches the owner's Mac (HostLog ships it). A direct
# android.util.Log, System.out/err or printStackTrace writes only to logcat on
# the device, where nobody reads it. HostLog is the one file that may call Log.
ANDROID_SOURCES = ROOT / "android" / "app" / "src" / "main"
DIRECT_LOG = re.compile(
    r"\bimport\s+android\.util\.Log\b|\bandroid\.util\.Log\.|(?<![\w.])Log\.(?:v|d|i|w|e|wtf|println)\s*\("
    r"|\bSystem\.(?:out|err)\b|\.printStackTrace\s*\(|\bjava\.util\.logging\b")
LOGGER = "HostLog.java"


def direct_logs(files):
    """(path, line number) of each direct log call in the given (path, text) pairs."""
    faults = []
    for path, text in files:
        if Path(path).name == LOGGER:
            continue
        for n, line in enumerate(text.splitlines(), 1):
            code = line.split("//", 1)[0]
            if DIRECT_LOG.search(code):
                faults.append(f"{path}:{n}")
    return faults


IOS_SOURCES = ROOT / "ios" / "Jevons"
SWIFT_LOGGER = "HostLog.swift"
# Each way an iOS line can bypass HostLog, qualified by its module or not (Swift.print,
# Foundation.NSLog, os.Logger): NSLog, os_log, a Logger of its own, print, the C stdio writers
# and writing to stderr or stdout directly. Group "call" names what was found.
SWIFT_MODULES = r"(?:(?:Swift|Foundation|os|OSLog|Darwin|Glibc)\.)?"
SWIFT_DIRECT_LOG = re.compile(
    r"(?<![\w.])" + SWIFT_MODULES + r"(?P<call>NSLogv?|os_log|print|debugPrint|dump|Logger|puts|putchar)\s*\("
    r"|(?<![\w.])" + SWIFT_MODULES + r"(?P<cio>fputs|fprintf|fwrite|vfprintf)\s*\((?=[^)]*\b(?:stderr|stdout)\b)"
    r"|(?P<handle>FileHandle\.standard(?:Error|Output))")
# A direct line that is not a log line (a test scene answering its runner) names the one call it
# makes and says why: // host-log(print): the test scene answers its runner on stdout
SWIFT_EXEMPTION = re.compile(r"//\s*host-log\((?P<call>[\w.]+)\):\s*\S")
SWIFT_STRING = re.compile(r'"(?:[^"\\]|\\.)*"')


def swift_direct_logs(files):
    """(path, line number) of each line with a direct log call the line does not exempt by name."""
    faults = []
    for path, text in files:
        if Path(path).name == SWIFT_LOGGER:
            continue
        for n, line in enumerate(text.splitlines(), 1):
            code = SWIFT_STRING.sub('""', line).split("//", 1)[0]
            calls = [m.group("call") or m.group("cio") or m.group("handle") for m in SWIFT_DIRECT_LOG.finditer(code)]
            exempt = SWIFT_EXEMPTION.search(line)
            if exempt and exempt.group("call") in calls:
                calls.remove(exempt.group("call"))  # one call, the one named; any other still counts
            if calls:
                faults.append(f"{path}:{n}")
    return faults


def logs():
    sources = sorted(ANDROID_SOURCES.rglob("*.java")) + sorted(ANDROID_SOURCES.rglob("*.kt"))
    faults = direct_logs((str(p.relative_to(ROOT)), p.read_text(encoding="utf-8")) for p in sources)
    require(not faults, "Direct log calls; use HostLog so the line reaches the Mac:\n  " + "\n  ".join(faults))
    print("Logs: every Android log line goes through HostLog;", len(sources), "files checked")
    swift = sorted(IOS_SOURCES.rglob("*.swift"))
    faults = swift_direct_logs((str(p.relative_to(ROOT)), p.read_text(encoding="utf-8")) for p in swift)
    require(not faults, "Direct iOS log calls; use HostLog so the line reaches the Mac:\n  " + "\n  ".join(faults))
    print("Logs: every iOS log line goes through HostLog;", len(swift), "files checked")


if __name__ == "__main__":
    {"origin": check_origin, "source": source, "packages": packages, "storage": storage, "clocks": clocks, "voice-audio": voice_audio, "logs": logs}[sys.argv[1]]()
