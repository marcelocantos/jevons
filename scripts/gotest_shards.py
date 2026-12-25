# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run one Go package's tests in several processes at once, and prove every test ran.

The service package is 380 tests and 20 of them say t.Parallel: `go test` runs the rest one at a
time in one process, so on a machine with sixteen cores it uses about one (the gate's step times
were 55 s plain and 87 s under the race detector for that reason, and several times that when the
machine was busy). This builds the package's test binary once, with or without -race, splits its
top-level tests into small chunks (a dozen tests each) and runs the chunks, N at a time, each as
its own process: whichever worker is free takes the next chunk, so one slow chunk does not hold the
others back (four fixed shards were 66 s to 119 s apart on the same machine). A process starts in
0.05 s, so the number of chunks costs nothing. Each test still runs exactly once, in its own process
as before, so the tests that already coexist with other gates on this machine (no fixed ports,
temporary directories only) coexist with each other.

    gotest_shards.py [--race] [--shards N] [--chunk N] [--timeout 15m] [--others] ./service

`--others` also runs `go test` on every other package under internal/, as one more process
beside the shards, so `make test-service` still means all of internal/.

Nothing is left to trust: every shard runs with -test.v, and the top-level tests it started are
compared with the ones it was given. A test that was listed and did not run, one that ran and was
not listed, or a shard that matched nothing is a failure, never a pass. The exit status is
non-zero if any shard failed; each failing shard's whole output is printed, then a closing
`FAILED (n): ...` line like scripts/gate.py's.
"""

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import zlib
from concurrent.futures import ThreadPoolExecutor

INTERNAL = Path(__file__).resolve().parents[1] / "internal"
# Eight at a time: each is about one core, the gate's other steps need about as many again, and the
# machine has sixteen (more only queue behind each other when it is busy).
DEFAULT_SHARDS = 8
DEFAULT_CHUNK = 12
# Hashing the names spreads the heavy tests (a few seconds each) across the chunks.
TEST_NAME = re.compile(r"^(Test|Example)\w*$")
RUN_LINE = re.compile(r"^=== (?:RUN|CONT|PAUSE|NAME)\s+(\S+)$", re.M)


def sh(argv, cwd, env):
    return subprocess.run(argv, cwd=cwd, env=env, capture_output=True, text=True)


def sh_cpu(argv, cwd, env):
    """Like sh, and the user and system seconds of the process and what it waited for."""
    proc = subprocess.Popen(argv, cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    output = proc.stdout.read()
    _, status, usage = os.wait4(proc.pid, 0)
    proc.returncode = os.waitstatus_to_exitcode(status)
    proc.stdout.close()
    return proc.returncode, output, usage.ru_utime + usage.ru_stime


def shard_of(name, shards):
    return zlib.crc32(name.encode()) % shards


def run_shard(binary, cwd, env, index, names, timeout):
    pattern = "^(" + "|".join(re.escape(n) for n in names) + ")$"
    began = time.monotonic()
    code, output, cpu = sh_cpu([binary, "-test.run", pattern, "-test.count=1", "-test.v", f"-test.timeout={timeout}",
                                "-test.paniconexit0"], cwd, env)
    started = {n for n in RUN_LINE.findall(output) if "/" not in n}
    problems = []
    if code != 0:
        problems.append(f"exit {code}")
    if started != set(names):
        missing, extra = sorted(set(names) - started), sorted(started - set(names))
        problems.append(f"ran {len(started)} of its {len(names)} tests (never ran: {missing[:5]}; not given: {extra[:5]})")
    return index, names, problems, output, time.monotonic() - began, cpu


def run_others(env, root, package, timeout):
    began = time.monotonic()
    listed = sh(["go", "list", "./..."], root, env)
    prefix = sh(["go", "list", "-f", "{{.ImportPath}}", package], root, env).stdout.strip()
    others = [p for p in listed.stdout.split() if p != prefix]
    if listed.returncode != 0 or not others:
        return ["cannot list the other packages"], listed.stdout + listed.stderr, time.monotonic() - began
    done = sh(["go", "test", "-count=1", f"-timeout={timeout}", *others], root, env)
    problems = [] if done.returncode == 0 else [f"exit {done.returncode}"]
    return problems, done.stdout + done.stderr, time.monotonic() - began


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("package", help="the package, as go test names it from internal/ (./service)")
    parser.add_argument("--race", action="store_true", help="build and run with the race detector")
    parser.add_argument("--shards", type=int, default=int(os.environ.get("GATE_GO_SHARDS", DEFAULT_SHARDS)))
    parser.add_argument("--chunk", type=int, default=int(os.environ.get("GATE_GO_CHUNK", DEFAULT_CHUNK)), help="tests per process")
    parser.add_argument("--timeout", default="15m", help="each process's go test timeout")
    parser.add_argument("--others", action="store_true", help="also go test every other package under internal/")
    parser.add_argument("--root", default=str(INTERNAL), help="the Go module the package is in (for the runner's own tests)")
    parser.add_argument("--only", help="a regexp: only the tests whose names match (for trying a fault)")
    args = parser.parse_args()
    env = dict(os.environ, GOWORK="off")
    root = Path(args.root)
    cwd = root / args.package
    began = time.monotonic()

    with tempfile.TemporaryDirectory(prefix="gotest-shards-") as tmp:
        binary = str(Path(tmp) / "package.test")
        build = sh(["go", "test", "-c", *(["-race"] if args.race else []), "-o", binary, args.package], root, env)
        if build.returncode != 0:
            print(build.stdout + build.stderr, end="")
            print(f"FAILED (1): {args.package} does not build")
            return 1
        listing = sh([binary, "-test.list", "."], cwd, env)
        names = sorted(n for n in listing.stdout.split() if TEST_NAME.match(n))
        if args.only:
            names = [n for n in names if re.search(args.only, n)]
        if listing.returncode != 0 or not names:
            print(listing.stdout + listing.stderr, end="")
            print(f"FAILED (1): no tests listed for {args.package}")
            return 1
        # --shards 1 is one process for all of them, as `go test` runs them.
        chunk = len(names) if args.shards <= 1 else max(1, args.chunk)
        chunks = -(-len(names) // chunk)
        groups = [[n for n in names if shard_of(n, chunks) == i] for i in range(chunks)]
        groups = [g for g in groups if g]
        with ThreadPoolExecutor(max_workers=max(1, args.shards) + (1 if args.others else 0)) as pool:
            beside = pool.submit(run_others, env, root, args.package, args.timeout) if args.others else None
            results = list(pool.map(lambda p: run_shard(binary, str(cwd), env, p[0], p[1], args.timeout), enumerate(groups)))
            other_result = beside.result() if beside else None

    bad = []
    if other_result:
        problems, output, seconds = other_result
        print(f"== the other packages under internal/, {seconds:.1f}s: {'ok' if not problems else 'FAILED: ' + '; '.join(problems)}")
        if problems:
            print(output, end="" if output.endswith("\n") else "\n")
            bad.append("the other packages")
    for index, group, problems, output, seconds, cpu in results:
        if problems:
            print(f"== {args.package} chunk {index + 1}/{len(groups)}: {len(group)} tests, {seconds:.1f}s ({cpu:.1f}s cpu): FAILED: " + "; ".join(problems))
            print(output, end="" if output.endswith("\n") else "\n")
            bad.append(f"chunk {index + 1}")
    ran = sum(len(g) for g in groups)
    bad = [b if b == "the other packages" else f"{args.package} {b}" for b in bad]
    slowest = max(results, key=lambda r: r[5])
    print(f"== {args.package}: {ran} of {len(names)} tests in {len(groups)} processes, {args.shards} at a time; "
          f"cpu {sum(r[5] for r in results):.1f}s, the biggest process {slowest[5]:.1f}s ({len(slowest[1])} tests)")
    print(f"== {args.package}{' (race)' if args.race else ''}: {time.monotonic() - began:.1f}s, {'FAILED' if bad else 'ok'}")
    if ran != len(names):
        bad.append(f"{args.package} ran {ran} of {len(names)} tests")
    if bad:
        print(f"FAILED ({len(bad)}): " + "; ".join(bad))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
