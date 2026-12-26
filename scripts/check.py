# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Check the checkout and the contents of signed Jevons builds."""

import json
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
STORAGE_ROOTS = ["internal/padmod/bundle", "android/app/src/main/java", "ios/Jevons", "ios/JevonsNotify"]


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


# Nothing writes a preference. A module's host.set_pref may only delete (an
# earlier bundle's value, taken up into a row first), and the hosts write no
# preference of their own outside the stores below, each approved for the
# reason given. A fact of the owner's is a row on sqlpipe; what only this run
# needs is in memory (docs/sqlpipe-model.md, "Two kinds of state"). The
# counts above can be rewritten; this list can only be changed by editing it
# here, with the reason beside it.
PREF_WRITE_ALLOWED = {
    "android/app/src/main/java/com/canticode/jevons/SecureStore.java": "credentials: the keystore-wrapped tokens (jevons_secure)",
    "android/app/src/main/java/com/canticode/jevons/DeviceSync.java": "device_install: the install's own identity, which keys its device rows",
    "android/app/src/main/java/com/canticode/jevons/Speech.java": "jevons.speech muted_streams: a named exception while the speech path is reworked",
}
PREF_WRITE = {
    ".java": re.compile(r"\.edit\(\)\s*\.put\w+\("),
    ".swift": re.compile(r"\.(?:set|setValue|register|setPersistentDomain)\([^\n]*(?:forKey:|forName:|defaults:|\[)"),
}


def split_arguments(text):
    """A call's arguments, split at the commas outside any brackets or quotes."""
    parts, depth, quote, start = [], 0, "", 0
    for i, c in enumerate(text):
        if quote:
            quote = "" if c == quote else quote
        elif c in "\"'":
            quote = c
        elif c in "({[":
            depth += 1
        elif c in ")}]":
            depth -= 1
        elif c == "," and depth == 0:
            parts.append(text[start:i])
            start = i + 1
    parts.append(text[start:])
    return [p.strip() for p in parts if p.strip()]


def pref_write_faults(files):
    """files: (path, text) pairs. The places that write a preference without being approved to."""
    faults = []
    for rel, text in files:
        suffix = Path(rel).suffix
        if suffix == ".luau":
            for m in re.finditer(r"host\.set_pref\s*\(", text):
                args = split_arguments(call_arguments(text, m.end())[:-1])
                if len(args) != 2 or args[1] != "nil":
                    faults.append("%s:%d: host.set_pref writes (only host.set_pref(key, nil) is allowed)" % (rel, text.count("\n", 0, m.start()) + 1))
        elif suffix in PREF_WRITE and rel not in PREF_WRITE_ALLOWED and (suffix != ".swift" or "UserDefaults" in text):
            for m in PREF_WRITE[suffix].finditer(text):
                faults.append("%s:%d: writes a preference (%s)" % (rel, text.count("\n", 0, m.start()) + 1, m.group(0).strip()))
    return faults


def preference_writes():
    files = []
    for top in STORAGE_ROOTS:
        for path in sorted((ROOT / top).rglob("*")):
            if path.suffix in (".luau", ".java", ".swift") and path.is_file():
                files.append((str(path.relative_to(ROOT)), path.read_text(encoding="utf-8", errors="replace")))
    faults = pref_write_faults(files)
    require(not faults, "Device preferences are written outside the approved stores (docs/sqlpipe-model.md, \"Two kinds of state\"):\n  "
            + "\n  ".join(faults) + "\nShared state goes on sqlpipe, local state in memory; rewriting the storage baseline does not allow a write. "
            "A credential store is added to PREF_WRITE_ALLOWED in scripts/check.py with its reason.")


def storage():
    import json
    # A reaction is a fact about a message, shared by the owner's devices
    # (docs/sqlpipe-model.md). Counting uses and raising the baseline once
    # let a preference stand in for that fact. This file may not use device
    # storage at all, and rewriting the baseline does not allow it.
    react = ROOT / "internal/padmod/bundle/reactions.luau"
    n = len(STORAGE_PATTERNS[".luau"].findall(react.read_text(encoding="utf-8")))
    require(n == 0, "reactions.luau stores a fact outside sqlpipe (%d uses); a reaction is a row, and rewriting the baseline does not allow it" % n)
    preference_writes()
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


# No credential in the pad's Luau, on a sqlpipe row or in a log line (the owner, 2026-12-25): a
# credential is a native host's, over HTTPS, and Luau hears only what came of using it
# (docs/design/secret-cards.md, "Pairing"). What is looked for is a credential's NAME, in each place
# one would cross: a table's column, a key of a device row, a key of an answer to Luau, a field Luau
# reads or fills, a host function, a logged variable. A name that is no credential is listed below,
# by the place it is in, with why; an entry nothing matches any more is a fault too, so the list says
# only what is there. It reads names, not values, so it does not see: a credential under an innocent
# name (logging a request's body, a map or an object that holds one), a name put together at run
# time, a table or a field filled in one key at a time, or what a command prints to its terminal
# (fmt.Print). The tests with synthetic secrets are for those (PairingTest, ios/tests/Pairing,
# voicegrant_test.go), and a voice grant prints as its id alone (voice.Grant.String).
CREDENTIAL = (r"(?:\w*_)?(?:tokens?|secrets?|password|passwd|passphrase|credentials?|api_?key|private_key|provider_key|"
              r"service_key|pairing_code|authorization|bearer|cookie)|psk")
CREDENTIAL_NAMES = {
    # (A request's own header is where a credential goes.)
    ".java": re.compile(r'(?<!header\()"(' + CREDENTIAL + r')"\s*,', re.I),
    ".swift": re.compile(r'"(' + CREDENTIAL + r')"\]?\s*[:=](?!=)', re.I),
    ".luau": re.compile(r'(?:\.|\[")(' + CREDENTIAL + r')\b(?!\s*\()|(?<![\w."])(' + CREDENTIAL + r')\s*=(?!=)', re.I),
}
# Names that are never a credential, wherever they are.
NOT_CREDENTIALS = {
    "reveal_token": "a count: which request to scroll a row into view this is",
    "to_end_token": "a count: which request to scroll to the end this is",
    "on_end_token": "a count: which arrival at the end this is",
    "toast_token": "a count: which toast a timer hides",
    "has_pad_token": "a boolean: whether this device is paired",
    "tokens": "how many tokens were used, or a recogniser's pieces of words",
}
SCROLL = "a count or a table that names one run, timer or scroll, made in the bundle"
CARD = "the card of an agent's secret prompt: which thread and item, never a value"
SEALED = "sealed under the share's own write token, which stays native; the service opens it"
CREDENTIALS_ALLOWED = {
    # Rows: the column, as table.column.
    ("internal/service/chat.sql", "topic.secret"): CARD,
    ("internal/padmod/bundle/facts.luau", "location_signal.sealed_secret"): SEALED,
    # Hosts.
    ("android/app/src/main/java/com/canticode/jevons/HostLog.java", "*"): "the names whose values are blanked from every log line",
    ("android/app/src/main/java/com/canticode/jevons/PadViews.java", "token"): "a count: which scroll request was answered",
    ("android/app/src/main/java/com/canticode/jevons/PadSession.java", "wifi_credential"): "a host function that answers the network's name alone; the passphrase stays in LocalWifi",
    ("android/app/src/main/java/com/canticode/jevons/LiveLocation.java", "sealed_secret"): SEALED,
    ("android/app/src/main/java/com/canticode/jevons/SyncWake.java", "token"): "the push address this device is woken at, which wakes nothing without the service's own provider key",
    ("android/app/src/main/java/com/canticode/jevons/SonioxStream.java", "reconnect_token"): "Soniox's own word for resuming a stream, given back on a socket to the same origin and path, and dropped with it",
    ("ios/Jevons/SceneModel.swift", "token"): "the push address this device is woken at, which wakes nothing without the service's own provider key",
    ("ios/Jevons/MacLab.swift", "secret"): "a lab view's secret_field: whether it is masked",
    # The bundle.
    ("internal/padmod/bundle/pairing.luau", "secret"): "the pairing code's secret_field: whether it is masked",
    ("internal/padmod/bundle/secrets.luau", "secret"): "a secret_field: whether it is masked",
    ("internal/padmod/bundle/topics.luau", "secret"): CARD,
    ("internal/padmod/bundle/jevons.luau", "secret"): CARD,
    ("internal/padmod/bundle/jevons.luau", "secrets"): "the module that draws secret cards",
    ("internal/padmod/bundle/liveloc.luau", "sealed_secret"): SEALED,
    ("internal/padmod/bundle/inverterwifi.luau", "credential"): "a step of the run, by name",
} | {("internal/padmod/bundle/" + name + ".luau", "token"): SCROLL
     for name in ("applets", "chat", "intoview", "inverterwifi", "machine", "reactions", "teach", "usage", "voice")}
# What a module may never be given: a credential to keep, or a request of its own making.
HOST_FUNCTION = re.compile(r'"(request|keychain_\w+|set_\w*token|get_\w*token|pad_token|daemon_token)"')
# Read off anything, whatever the host was renamed to, passed as or cast to, by a dot or an index:
# all but a module of the bundle's own, which may have a request function (exchange.luau).
HOST_USE = re.compile(r"""(?:\bhost\.\w*token|(?P<on>\w+|\))\s*(?:[.:]\s*(?:request|keychain_\w+|(?:set|get)_\w*token)|\[\s*["'](?:request|keychain_\w+|(?:set|get)_\w*token)["']\s*\]))(?!\w)""")
OWN_MODULE = re.compile(r"""\blocal\s+(\w+)\s*(?::[^=\n]+)?=\s*require\s*\(""")
REQUIRED = re.compile(r"""\brequire\s*\(\s*["'][\w./]+["']\s*\)$""")
# The names a module gives the host: `local h: any = host`.
HOST_ALIAS = re.compile(r"\b(\w+)\s*(?::[^=\n]+)?=\s*\(?\s*host\b(?!\s*(?:[.\[(]|:(?!:)))")
# The host is only ever called (`host.x`, `h.x`) or renamed (`local h: any = host`). Handed whole
# to anything else, what it is asked for there is under a name this check does not know.
ALIAS_DECLARED = re.compile(r"\blocal[ \t]+(\w+)[ \t]*(?::[^=\n]+)?=[ \t]*\(?[ \t]*host\b(?![ \t]*(?:[.\[(]|:(?!:)))")
LUAU_LITERAL = re.compile(r"""\[\[.*?\]\]|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'""", re.S)


def whole_host(text):
    """Where the host, or a name given to it, is used as a value. A name stands for the host from its
    declaration to the end of the block it is declared in, which the indentation shows."""
    code = LUAU_LITERAL.sub(lambda m: '""' + "\n" * m.group(0).count("\n"), text)
    spans = [("host", 0, len(code))]
    for m in ALIAS_DECLARED.finditer(code):
        line = code.rfind("\n", 0, m.start()) + 1
        indent = re.match(r"\t*", code[line:]).group(0)
        out = re.compile(r"^(?!%s)[\t ]*\S" % indent, re.M).search(code, m.end()) if indent else None
        spans.append((m.group(1), m.end(), out.start() if out else len(code)))
    found = set()
    for name, start, end in spans:
        for m in re.finditer(r"(?<![\w.:])%s\b" % name, code[:end]):
            if m.start() < start:
                continue
            after = code[m.end():]
            # Called or indexed, cast and then either, or the name being given to something.
            if re.match(r"\s*(?:\.(?!\.)|\[|:(?!:)|::\s*any\s*\)\s*[.\[]|=(?!=))", after):
                continue
            before = code[code.rfind("\n", 0, m.start()) + 1:m.start()]
            # Only asked whether it is there (`if h and h.x`, `not host`): nothing is handed on.
            if re.search(r"\bnot[ \t]+$", before) or re.search(r"\b(?:if|elseif)[ \t]+$", before) and re.match(r"[ \t]*(?:(?:and|or|then)\b|[~=]=)", after):
                continue
            if name == "host" and re.search(r"\blocal[ \t]+\w+[ \t]*(?::[^=]+)?=[ \t]*\(?[ \t]*$", before) and re.match(r"(?:[ \t]*::[ \t]*any[ \t]*\)?)?[ \t]*(?:$|;|\n|local\b)", after):
                continue
            found.add(m.start())
    return [(code.count("\n", 0, at) + 1) for at in sorted(found)]


HOST_LISTS = {".java": re.compile(r"\b(?:HOSTS|NAMES)\s*=\s*\{(.*?)\};", re.S), ".swift": re.compile(r"\b(?:hostFunctions|static let names)\s*=\s*\[(.*?)\n    \]", re.S)}
# A field whose text reaches Luau is no place to type a credential: that is a secret_field.
SECURE_TEXT = re.compile(r"\bsecure\s*=\s*true")
TEXT_FIELD = re.compile(r"""\btype\s*=\s*["']text_field["']""")
FIELD_ID = re.compile(r"\bid\s*=\s*([^,;\n}]+)")
FIELD_NAMES = re.compile(r"pairing|passw|passphrase|secret|token|credential|api_?key", re.I)
LUAU_STRING = re.compile(r"""\blocal\s+(\w+)\s*(?::[^=\n]+)?=\s*["']([^"'\n]*)["']""")
# A pairing link's code is taken off it by the host.
PAIRING_LINK = re.compile(r'"jevons[\w%-]*://pair\?|[?&]code=')
TABLE = re.compile(r"CREATE\s+(?:TEMP\w*\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?[\\\"`\[]*(\w+)[\\\"`\]]*\s*\(", re.I)
# A column added to a table, or given a new name.
COLUMN = re.compile(r"ALTER\s+TABLE\s+[\\\"`\[]*([\w%]+)[\\\"`\]]*\s+(?:ADD\s+(?:COLUMN\s+)?|RENAME\s+(?:COLUMN\s+)?[\\\"`\[]*\w+[\\\"`\]]*\s+TO\s+)[\\\"`\[]*(\w+)", re.I)
LOG_CALL = {
    ".java": re.compile(r"\bHostLog\.(?:[iwed]|log|module)\s*\("), ".swift": re.compile(r"\bHostLog\.(?:[iwed]|line|module)\s*\("),
    # (In Luau, by any name the module gives the host.)
    ".luau": re.compile(r"\b(\w+)(?:\s*::\s*any\s*\))?\.(?:log|event)\s*\("),
    ".go": re.compile(r"\b(?:log|logger|slog)\.(?:Print|Fatal|Panic|Output|Debug|Info|Warn|Error)\w*\s*\(|\b[lL]ogf\s*\("),
}
# A variable by a credential's name, or by one this service and its hosts give one: a code, a key,
# a grant, a link that carries a code, the configured keys. A part of one (grant.warm) is not it,
# and nor is what a function makes of one, those that hand one over apart.
LOGGED = re.compile(r"\b(?:\w*(?:[tT]oken|[sS]ecret|[pP]assword|[pP]assphrase|[cC]redential|[aA]pi_?[kK]ey|(?:[pP]airing|[lL]ink|[hH]eld|[tT]yped)_?[cC]ode)"
                    r"|\w*Grant|code|key|grant|link|linked|delivered|typed|psk|Soniox|Speech)\b(?!\s*\(|\??\.\w)"
                    r"|\b(?:speechKey|linkCode|secretText|pairingCode|loadSecret|(?:pairing|p)\.code|secrets\.get)\b")
# What is logged by one of those names and is none, by file and name, with why.
LOGGED_ALLOWED = {
    ("internal/padmod/bundle/ears.luau", "key"): "the state of listening, as one word to compare",
    ("internal/service/server.go", "key"): "the bundle a device runs and its state",
    ("internal/service/stepup.go", "key"): "the name of a device's public key",
    ("android/app/src/main/java/com/canticode/jevons/DirectVoice.java", "code"): "an HTTP status",
    ("ios/Jevons/Pad/PadRuntime.swift", "key"): "the name of a preference",
}
# Google's key has no short-lived form: it is used on the Mac, in the one file that speaks, and
# that file makes no grant for a device.
GOOGLE = "internal/voice/google.go"
# Everything that runs with one: all the Go (the service, its commands, the T3 sign-in, Spyder's
# token, live location) and the bundle, and both hosts.
CREDENTIAL_ROOTS = ["internal", "android/app/src/main/java", "ios/Jevons", "ios/JevonsNotify"]
# How each language quotes. (A Swift string is closed by its quotes and may hold code; a Luau
# backtick string is left as code, for what it interpolates.)
QUOTES = {".java": "\"'", ".go": "\"'`", ".luau": "\"'", ".swift": '"'}


def without_comments(path, text):
    """text with each comment blanked, its lines kept."""
    mark = {".luau": "--", ".sql": "--"}.get(Path(path).suffix, "//")
    lines = []
    for line in text.splitlines():
        at = line.find(mark)
        while at > 0 and mark == "//" and line[at - 1] == ":":  # a URL
            at = line.find(mark, at + 2)
        lines.append(line if at < 0 else line[:at])
    return "\n".join(lines)


def logged_arguments(text, start, suffix):
    """A call's arguments from just after its opening parenthesis: one inside quotes closes nothing."""
    if suffix == ".swift":
        return call_arguments(text, start)
    depth, i, quote = 1, start, ""
    while i < len(text) and depth:
        c = text[i]
        if quote:
            if c == "\\" and quote != "`":
                i += 1
            elif c == quote:
                quote = ""
        elif c in QUOTES[suffix]:
            quote = c
        else:
            depth += {"(": 1, ")": -1}.get(c, 0)
        i += 1
    return text[start:i]


def table_round(text, at):
    """The text of the innermost Luau table that position at is in, its inner tables blanked."""
    opened, quote, found = [], "", None
    for i, c in enumerate(text):
        if quote:
            quote = "" if c in (quote, "\n") else quote
        elif c in "\"'":
            quote = c
        elif c == "{":
            opened.append(i)
        elif c == "}" and opened:
            start = opened.pop()
            if start < at < i:
                found = (start, i)
                break
    if not found:
        return ""
    out, depth = [], 0
    for c in text[found[0] + 1:found[1]]:
        depth -= c == "}"
        out.append(c if depth == 0 else " ")
        depth += c == "{"
    return "".join(out)


def code_only(text, interpolates, quotes='"'):
    """text without its string literals' words; what a Swift string interpolates is code, and stays."""
    out, i, quoted = [], 0, ""
    while i < len(text):
        if quoted and interpolates and text.startswith("\\(", i):
            inner = call_arguments(text, i + 2)
            out.append(" " + code_only(inner[:-1], True) + " ")
            i += 2 + len(inner)
            continue
        if quoted and quoted != "`" and text[i] == "\\":
            i += 2
            continue
        if text[i] == quoted:
            quoted = ""
        elif not quoted and text[i] in quotes:
            quoted = text[i]
            out.append(" ")
        elif not quoted:
            out.append(text[i])
        i += 1
    return "".join(out)


def credential_faults(files):
    """files: (path, text) pairs. The places a credential's name crosses where none may, and the entries nothing matches."""
    faults, used = [], set()

    def found(rel, text, at, name, what):
        if name.lower() in NOT_CREDENTIALS and "." not in name:
            return
        for entry in ((rel, name), (rel, "*")):
            if entry in CREDENTIALS_ALLOWED:
                used.add(entry)
                return
        faults.append("%s:%d: %s (%s)" % (rel, text.count("\n", 0, at) + 1, what, name))

    for rel, raw in files:
        suffix, text = Path(rel).suffix, without_comments(rel, raw)
        for m in TABLE.finditer(text):
            for column in split_arguments(call_arguments(text, m.end())[:-1]):
                name = re.match(r'["`]?(\w+)', column)
                if name and re.fullmatch(CREDENTIAL, name.group(1), re.I) and name.group(1).lower() not in NOT_CREDENTIALS:
                    found(rel, text, m.start(), m.group(1) + "." + name.group(1), "a row holds a credential")
        for m in COLUMN.finditer(text):
            if re.fullmatch(CREDENTIAL, m.group(2), re.I) and m.group(2).lower() not in NOT_CREDENTIALS:
                found(rel, text, m.start(), m.group(1) + "." + m.group(2), "a row is given a credential")
        if suffix in CREDENTIAL_NAMES:
            for m in CREDENTIAL_NAMES[suffix].finditer(text):
                name = next(g for g in m.groups() if g)
                # (A column's own line is the table's, above.)
                found(rel, text, m.start(), name, "a credential in a table Luau or a row could be given" if suffix != ".luau" else "Luau names a credential")
        if suffix in HOST_LISTS:
            for names in HOST_LISTS[suffix].finditer(text):
                for m in HOST_FUNCTION.finditer(names.group(1)):
                    faults.append("%s:%d: a host function hands Luau a credential or a request (%s)" % (rel, text.count("\n", 0, names.start(1) + m.start()) + 1, m.group(1)))
        if suffix == ".luau":
            hosts = {"host"} | {m.group(1) for m in HOST_ALIAS.finditer(text)}
            own = {"M"} | {m.group(1) for m in OWN_MODULE.finditer(text)}
            for m in HOST_USE.finditer(text):
                if m.group("on") in own or m.group("on") == ")" and REQUIRED.search(text[:m.start() + 1]):
                    continue
                # (A row may have a field called request: that is not one unless it is called.)
                if m.group("on") not in hosts | {None, ")"} and m.group(0).endswith("request") and not re.match(r"\s*\(", text[m.end():]):
                    continue
                faults.append("%s:%d: Luau asks the host for a credential or a request (%s)" % (rel, text.count("\n", 0, m.start()) + 1, m.group(0)))
            for m in re.finditer(r"""\b(\w+)\s*(?:::\s*any\s*\)\s*)?\[(?!\s*["']\w+["']\s*\])""", text):
                if m.group(1) in hosts:
                    faults.append("%s:%d: a host function by a name made at run time, which this check cannot read" % (rel, text.count("\n", 0, m.start()) + 1))
            faults += ["%s:%d: the host handed whole, where this check cannot read what is asked of it (call host.name)" % (rel, n) for n in whole_host(text)]
            typed = [m for m in TEXT_FIELD.finditer(text)]
            strings = dict(LUAU_STRING.findall(text)) if typed else {}
            for m in typed:
                for given in FIELD_ID.findall(table_round(text, m.start())):
                    if FIELD_NAMES.search(re.sub(r"\b\w+\b", lambda w: w.group(0) + " " + strings.get(w.group(0), ""), given)):
                        faults.append("%s:%d: a credential typed where Luau reads it (use a secret_field)" % (rel, text.count("\n", 0, m.start()) + 1))
            for m in SECURE_TEXT.finditer(text):
                faults.append("%s:%d: a credential typed where Luau reads it (use a secret_field)" % (rel, text.count("\n", 0, m.start()) + 1))
            for m in PAIRING_LINK.finditer(text):
                faults.append("%s:%d: Luau reads a pairing link's code (%s)" % (rel, text.count("\n", 0, m.start()) + 1, m.group(0)))
        if suffix in LOG_CALL:
            for m in LOG_CALL[suffix].finditer(text):
                if suffix == ".luau" and m.group(1) not in hosts and m.group(1) != "any":
                    continue
                args = code_only(logged_arguments(text, m.end(), suffix), suffix == ".swift", QUOTES[suffix])
                if suffix == ".luau":
                    args = re.sub(r"\b\w+\s*=(?!=)", "", args)  # a table's key is a word, not a value
                for v in LOGGED.finditer(args):
                    if (rel, v.group(0)) in LOGGED_ALLOWED:
                        used.add((rel, v.group(0)))
                        continue
                    faults.append("%s:%d: a credential in a log line (%s)" % (rel, text.count("\n", 0, m.start()) + 1, v.group(0)))
        if suffix == ".go":
            for m in re.finditer(r"X-Goog-Api-Key", text):
                if rel != GOOGLE:
                    faults.append("%s:%d: Google's key used outside %s" % (rel, text.count("\n", 0, m.start()) + 1, GOOGLE))
            if rel == GOOGLE:
                for m in re.finditer(r"\bGrant\b", text):
                    faults.append("%s:%d: Google's key has no short-lived form, so none is granted to a device" % (rel, text.count("\n", 0, m.start()) + 1))
    return faults, used


def credential_files():
    for top in CREDENTIAL_ROOTS:
        for path in sorted((ROOT / top).rglob("*")):
            if path.suffix in (".luau", ".sql", ".java", ".swift", ".go") and path.is_file() and not path.name.endswith("_test.go") and "testdata" not in path.parts:
                yield str(path.relative_to(ROOT)), path.read_text(encoding="utf-8", errors="replace")


def credentials():
    files = list(credential_files())
    faults, used = credential_faults(files)
    faults += ["%s: %s is allowed and is no longer there; take it off CREDENTIALS_ALLOWED" % entry for entry in sorted((set(CREDENTIALS_ALLOWED) | set(LOGGED_ALLOWED)) - used)]
    require(not faults, "Credentials stay native: never in Luau, on a sqlpipe row or in a log (docs/design/secret-cards.md, \"Pairing\"):\n  "
            + "\n  ".join(faults) + "\nA name that is no credential is added to CREDENTIALS_ALLOWED (LOGGED_ALLOWED for a log line) in scripts/check.py with why.")
    print("Credentials, by name: none in the pad's Luau, a table's columns or a log call's arguments;", len(files), "files read,", len(used),
          "names allowed. Not seen: one under another name, or inside something logged whole")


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
        "VoiceLink.java", "SonioxStream.java", "MendedLink.java", "ConversationService.java", "AudioHost.java", "GuardedRecognition.java", "AudioSession.java", "Speaker.java")
] + ["ios/Jevons/Device/" + name for name in ("HostedRecognition.swift", "DirectVoice.swift", "WaitingStream.swift")]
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


# A Go test that waits by the clock (time.Sleep, time.After, time.Tick) passes or fails by how busy
# the machine is: the gate's own machine runs at load 100 to 300, where a stall of seconds is normal
# (patience_test.go; 🎯T1486; cv 8303, 8351, 8388). The way to wait is for the event, with patience as
# the bound. The waits that remain are counted per file in test_clocks.json, and the count moves only
# by a deliberate commit, either way: a new wait is a fault until it is argued, and a removed one is
# banked so that it cannot come back unseen. `check.py test-clocks --update` rewrites the file.
TEST_CLOCKS = ROOT / "scripts" / "test_clocks.json"
WAIT_BY_CLOCK = re.compile(r"\btime\.(?:Sleep|After|Tick)\(")


def clock_waits(files):
    """{path: waits by the clock} for the given (path, text) pairs, comments left out, files with none left out."""
    counts = {}
    for path, text in files:
        n = sum(len(WAIT_BY_CLOCK.findall(line.split("//", 1)[0])) for line in text.splitlines())
        if n:
            counts[path] = n
    return dict(sorted(counts.items()))


def test_clock_faults(now, banked):
    faults = []
    for path in sorted(set(now) | set(banked)):
        have, was = now.get(path, 0), banked.get(path, 0)
        if have > was:
            faults.append(f"{path}: {have} waits by the clock, {was} banked: wait for the event instead (patience_test.go), or argue for it and update the baseline")
        elif have < was:
            faults.append(f"{path}: {have} waits by the clock, {was} banked: bank the gain with --update")
    return faults


def test_clocks():
    now = clock_waits((str(p.relative_to(ROOT)), p.read_text(encoding="utf-8")) for p in sorted((ROOT / "internal").rglob("*_test.go")))
    if "--update" in sys.argv:
        TEST_CLOCKS.write_text(json.dumps(now, indent=2) + "\n", encoding="utf-8")
        print("Test clocks: baseline written,", sum(now.values()), "waits in", len(now), "files")
        return
    banked = json.loads(TEST_CLOCKS.read_text(encoding="utf-8"))
    faults = test_clock_faults(now, banked)
    require(not faults, "Go tests that wait by the clock:\n  " + "\n  ".join(faults) + "\n(scripts/check.py test-clocks --update banks a change)")
    print("Test clocks:", sum(now.values()), "waits by the clock in", len(now), "files, as banked")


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
    {"origin": check_origin, "source": source, "packages": packages, "storage": storage, "clocks": clocks, "test-clocks": test_clocks, "voice-audio": voice_audio, "credentials": credentials, "logs": logs}[sys.argv[1]]()
