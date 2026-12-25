#!/usr/bin/python3
# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The one definition of a Jevons build number: the number of commits HEAD can reach.

Android's versionCode, Apple's CFBundleVersion and the installer all take it from here.

A device refuses a build older than the one it has, so the number must rise whenever jevons/live
moves forward. Counting every ancestor does: a descendant reaches everything its ancestor reaches
and at least itself. The first-parent count it replaces did not: live fast-forwarded to a branch
that had merged live into itself takes that branch's first-parent chain, which may be shorter.

    build_number.py [--apple] [CHECKOUT]

It runs under Apple's and Gradle's /usr/bin/python3, so it needs only the standard library.
"""

import argparse
from pathlib import Path
import subprocess

# The Apple encoding below holds four digits of ten thousands; Android allows up to 2100000000.
LIMIT = 99_990_000


def build_number(root):
    def git(*args):
        return subprocess.check_output(["git", "-C", str(root), *args], text=True).strip()

    if git("rev-parse", "--is-shallow-repository") != "false":
        raise SystemExit("A full Git checkout is required to derive the Jevons build number")
    count = int(git("rev-list", "--count", "HEAD"))
    if not 1 <= count < LIMIT:
        raise SystemExit(f"Commit count is out of range for a Jevons build number: {count}")
    return count


def apple_version(count):
    """CFBundleVersion: the count as ordered components of at most 4, 2 and 2 digits."""
    return f"{1 + count // 10000}.{count // 100 % 100}.{count % 100}"


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--apple", action="store_true", help="print it as a CFBundleVersion")
    parser.add_argument("root", nargs="?", type=Path, default=Path(__file__).resolve().parents[1])
    args = parser.parse_args()
    count = build_number(args.root)
    print(apple_version(count) if args.apple else count)


if __name__ == "__main__":
    main()
