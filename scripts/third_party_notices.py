# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Write the licence notices for everything linked into a built jevons binary.

The list of parts comes from the binary itself (`go version -m`), so a new
dependency cannot ship without its notice: a part whose licence file is not
found fails the run instead of being left out.

    python3 scripts/third_party_notices.py bin/jevons > THIRD_PARTY_NOTICES
"""

import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
LICENCE_NAMES = ("LICENSE", "LICENSE.txt", "LICENSE.md", "COPYING")
RULE = "-" * 80


def go(*args):
    return subprocess.check_output(["go", *args], text=True, cwd=ROOT / "internal").strip()


def licence(directory):
    for name in LICENCE_NAMES:
        path = directory / name
        if path.is_file():
            return path.read_text()
    raise SystemExit(f"no licence file in {directory}")


def parts(binary):
    """(module path, version, source directory) for each part linked into binary."""
    cache = Path(go("env", "GOMODCACHE"))
    found = []
    lines = go("version", "-m", str(binary)).splitlines()
    for i, line in enumerate(lines):
        fields = line.split()
        if fields[:1] != ["dep"]:
            continue
        module, version = fields[1], fields[2]
        replaced = lines[i + 1].split() if i + 1 < len(lines) else []
        if replaced[:1] == ["=>"]:
            directory = (ROOT / "internal" / replaced[1]).resolve()
        else:
            escaped = "".join("!" + c.lower() if c.isupper() else c for c in module)
            directory = cache / f"{escaped}@{version}"
        found.append((module, version, directory))
    return found


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: third_party_notices.py BINARY")
    binary = Path(sys.argv[1]).resolve()
    out = ["Third-party notices for jevons",
           "==============================",
           "",
           "The jevons binary includes the following parts. Their licence texts follow.",
           ""]
    goroot = Path(go("env", "GOROOT"))
    # Homebrew's Go keeps the licence beside libexec rather than in GOROOT.
    gotext = next((licence(d) for d in (goroot, goroot.parent) if any((d / n).is_file() for n in LICENCE_NAMES)), None)
    if gotext is None:
        raise SystemExit(f"no licence file for Go in {goroot} or its parent")
    sections = [("The Go standard library and runtime", go("env", "GOVERSION"), gotext)]
    notice = None
    for module, version, directory in parts(binary):
        if module == "github.com/marcelocantos/sqlpipe/go/sqlpipe":
            # The Go package lives in the sqlpipe repository; its licence and its
            # own notices for the C and C++ parts it compiles in sit at the top.
            top = directory.parents[1]
            sections.append(("github.com/marcelocantos/sqlpipe", "pinned submodule", licence(top)))
            notice = (top / "NOTICE").read_text()
        else:
            sections.append((module, version, licence(directory)))
    for name, version, text in sections:
        out += [RULE, "", f"{name} ({version})", "", text.rstrip(), ""]
    if notice is None:
        raise SystemExit("sqlpipe is not in the binary's build information")
    out += [RULE, "", "Parts included by sqlpipe", "", notice.rstrip(), ""]
    sys.stdout.write("\n".join(out))


if __name__ == "__main__":
    main()
