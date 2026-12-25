# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run one unittest module's tests as several processes at once, and prove every test ran.

    unittest_shards.py MODULE [--alone TEST_NAME_PART]...    (from scripts/)

Each test whose name contains an --alone part runs in a process of its own; every other test runs
in one more. Each process is the module's own `python -m unittest`, so a test behaves as it does
alone; they run together. The tests that were listed are compared with the ones that ran: a test
that did not run, or a part that matched no test, is a failure, never a pass. The exit status is
non-zero if any process failed; each failing process's whole output is printed.

schema_rollback_test is 39 tests and three of them kill a restore at every step in turn, one process
and one database set after another: 90% of its time, and each is independent of the others.
"""

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import unittest
from concurrent.futures import ThreadPoolExecutor

SCRIPTS = Path(__file__).resolve().parent
RAN = re.compile(r"^Ran (\d+) tests? in ", re.M)


def test_ids(module):
    ids = []

    def walk(suite):
        for item in suite:
            if isinstance(item, unittest.TestSuite):
                walk(item)
            else:
                ids.append(item.id())

    walk(unittest.defaultTestLoader.loadTestsFromName(module))
    return ids


def run(module, ids):
    began = time.monotonic()
    done = subprocess.run([sys.executable, "-B", "-m", "unittest", *ids], cwd=SCRIPTS, capture_output=True, text=True)
    output = done.stdout + done.stderr
    found = RAN.search(output)
    problems = []
    if done.returncode != 0:
        problems.append(f"exit {done.returncode}")
    if not found or int(found.group(1)) != len(ids):
        problems.append(f"ran {found.group(1) if found else 'no'} of its {len(ids)} tests")
    return ids, problems, output, time.monotonic() - began


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("module")
    parser.add_argument("--alone", action="append", default=[], help="a part of a test's name: that test gets a process of its own")
    args = parser.parse_args()
    sys.path.insert(0, str(SCRIPTS))
    ids = test_ids(args.module)
    groups, rest = [], list(ids)
    for part in args.alone:
        hit = [i for i in rest if part in i]
        if not hit:
            print(f"FAILED (1): --alone {part!r} matches no test in {args.module}: renamed or removed?")
            return 1
        groups.append(hit)
        rest = [i for i in rest if i not in hit]
    if rest:
        groups.append(rest)
    began = time.monotonic()
    with ThreadPoolExecutor(max_workers=len(groups)) as pool:
        results = list(pool.map(lambda g: run(args.module, g), groups))
    bad = 0
    for group, problems, output, seconds in results:
        label = group[0].rsplit(".", 1)[1] if len(group) == 1 else f"the other {len(group)} tests"
        print(f"== {args.module}: {label}: {seconds:.1f}s: {'ok' if not problems else 'FAILED: ' + '; '.join(problems)}")
        if problems:
            bad += 1
            print(output, end="" if output.endswith("\n") else "\n")
    total = sum(len(g) for g, *_ in results)
    print(f"== {args.module}: {total} of {len(ids)} tests in {len(groups)} processes, {time.monotonic() - began:.1f}s, {'FAILED' if bad else 'ok'}")
    if total != len(ids):
        print(f"FAILED (1): {args.module} ran {total} of {len(ids)} tests")
        return 1
    if bad:
        print(f"FAILED ({bad}): " + "; ".join(f"{args.module} process" for _ in range(bad)))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
