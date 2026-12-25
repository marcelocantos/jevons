# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Install a Jevons build on one pad and start the app again.

With --publish, atomically publish the clean Android APK from jevons/live.
Spyder's standing order installs it and a guarded pending action can open
it at unlock. Spyder reports the pending action to the calling T3 worker.

Withdraw the named current revision from both channels with --withdraw REV.
Already installed copies and installs already in progress cannot be recalled.

With --publish and an .app, stage the clean iOS build from jevons/live as
~/.jevons/builds/ios/Jevons.app, where Spyder's standing order for the iPad
installs it at the next unlock. The staged bundle is checked first: live
revision, build number, bundle id, signing team and a non-empty MapsKey.

A manual deploy takes the same checks: the build must be the clean jevons/live
head, so a stale build that happens to start on some pad is refused, and the
report names the pad, revision and process. Spyder records the install and
verifies that the app starts. Identify the pad by its hardware ID.

    uv run --no-project scripts/install_pad.py --hardware-id <serial> jevons-<sha>.apk
    uv run --no-project scripts/install_pad.py --hardware-id <udid> Jevons-<sha>.app
    uv run --no-project scripts/install_pad.py --publish --hardware-id <udid> Jevons-<sha>.app
"""

import argparse
import ctypes
import fcntl
import hashlib
import json
import os
import plistlib
import re
import shutil
import tempfile
import time
import subprocess
import sys
import zipfile

from build_number import apple_version, build_number
from install_service import InstallRefused, live_checkout, wait_for_dictation
from datetime import datetime
from pathlib import Path

# URLs a build embeds that are not the service it talks to. The live location
# family host is in the Android binary (LiveLocation.FAMILY_ORIGIN); it is
# where sealed positions go, not the Jevons service the pad syncs with.
# Play services embeds plus.google.com in the same binary. The Firebase messaging client (closed-app wake,
# docs/design/wake.md) embeds firebase.google.com and issuetracker.google.com in its error messages.
VENDOR_HOSTS = ("schemas.android.com", "googleapis.com", "plus.google.com", "jetbrains.com", "example.com", "w3.org",
                "share-relay.open-share-host.workers.dev", "firebase.google.com", "issuetracker.google.com")
ORIGIN_IN_BYTES = re.compile(
    rb"https://[A-Za-z0-9][A-Za-z0-9.-]*(?::[1-9][0-9]{0,4})?|http://127\.0\.0\.1:[1-9][0-9]{0,4}")
PLIST = Path.home() / "Library/LaunchAgents/com.canticode.jevons-standalone.plist"


def say(what: str) -> None:
    print(f"{datetime.now():%H:%M:%S} {what}", flush=True)


def _host_of(url: str) -> str:
    return url.split("/", 3)[2].split(":", 1)[0]


def origins_in(data: bytes) -> list[str]:
    """Service origins baked into a binary, ignoring vendor URLs."""
    found = []
    for raw in ORIGIN_IN_BYTES.findall(data):
        url = raw.decode()
        host = _host_of(url)
        if any(host == vendor or host.endswith("." + vendor) for vendor in VENDOR_HOSTS):
            continue
        if url not in found:
            found.append(url)
    return found


def baked_origin(path: Path) -> str:
    """The origin an installed build will use, read from the artifact."""
    if path.suffix == ".apk":
        with zipfile.ZipFile(path) as package:
            data = b"".join(package.read(name) for name in package.namelist() if name.endswith(".dex"))
        found = origins_in(data)
    elif path.suffix == ".app":
        plist = path / "Info.plist"
        if not plist.is_file():
            raise SystemExit(f"{path} has no Info.plist")
        info = plistlib.loads(plist.read_bytes())
        origin = info.get("JevonsOrigin")
        if not isinstance(origin, str) or not origin.startswith("https://") or "$(" in origin:
            raise SystemExit(f"{path.name} has no baked JevonsOrigin")
        found = [origin]
        # The notification extension sends the pad's token to its own baked origin: it must be
        # the app's, or the token would go somewhere else.
        for appex in sorted((path / "PlugIns").glob("*.appex")):
            other = plistlib.loads((appex / "Info.plist").read_bytes()).get("JevonsOrigin")
            if other != origin:
                raise SystemExit(f"{path.name}'s {appex.name} bakes {other!r}, not the app's {origin}")
    else:
        raise SystemExit(f"{path} is not an .apk file or an .app bundle")
    if len(found) != 1:
        raise SystemExit(f"{path.name} bakes {found or 'no origin'}, want exactly one")
    return found[0]


def live_origin() -> str:
    """The address the running service is published on, not a build setting."""
    status = json.loads(subprocess.check_output(["tailscale", "status", "--json"], text=True))
    dns = str(status.get("Self", {}).get("DNSName", "")).rstrip(".")
    if "." not in dns:
        raise SystemExit("the live service has no tailnet name")
    port = 13741
    if PLIST.is_file():
        args = plistlib.loads(PLIST.read_bytes()).get("ProgramArguments") or []
        if "--addr" in args:
            port = int(str(args[args.index("--addr") + 1]).rsplit(":", 1)[1])
    return f"https://{dns}:{port}"


def require_live_origin(path: Path, live: str | None = None) -> str:
    """Refuse an owner's install unless the artifact itself names the live service."""
    expected = live or live_origin()
    origin = baked_origin(path)
    if origin != expected:
        raise SystemExit(f"refusing to install {path.name}: baked origin {origin} is not the live service {expected}")
    return origin


ANDROID_APP = "com.canticode.jevons"


def order_status(hardware_id, directory):
    orders = json.loads(subprocess.check_output(["spyder", "order", "list"], text=True))
    for order in orders:
        if (order["bundle_id"] != ANDROID_APP or
                order["source"].get("glob") != str(directory / "jevons-debug-*.apk")):
            continue
        for device in order["devices"]:
            if device["id"] == hardware_id and device["platform"] == "android":
                return order.get("status", {}).get(device["alias"], {})
    raise SystemExit("no Android Jevons standing order for this device and directory")


def resume_after_install(hardware_id, build, status):
    # A standing order installs behind the lock screen. Its launch can be
    # withheld. Only queue a launch for a confirmed replacement, never an
    # install, and leave Spyder's personal-device foreground guard in place.
    if status.get("build") != str(build) or status.get("state") not in ("installed", "up to date"):
        return False
    if status["state"] == "up to date" and status.get("detail") not in (
            "the install record names this build", "the installed APK matches this build by SHA-256"):
        return False
    pending = json.loads(subprocess.check_output(["spyder", "pending", "list"], text=True))
    if not any(action["device_id"] == hardware_id and action["state"] in ("waiting", "running")
               and action.get("when") == "usable" and action.get("params", {}).get("launch") == ANDROID_APP
               for action in pending or []):
        subprocess.run(["spyder", "pending", "add", hardware_id, "--when", "usable",
                        "--launch", ANDROID_APP, "--check", "is_running",
                        "--note", "Resume Jevons after " + build.name], check=True)
    return True


def apk_version(build, package):
    sdk = Path(os.environ.get("ANDROID_HOME", Path.home() / "Library/Android/sdk"))
    aapt = sdk / "build-tools/36.0.0/aapt2"
    badging = subprocess.check_output([aapt, "dump", "badging", build], text=True)
    match = re.search(r"^package: name='([^']+)' versionCode='([0-9]+)'", badging, re.M)
    if not match or match[1] != package:
        raise SystemExit(f"expected an APK for {package}")
    return int(match[2])


def publish_files(directory, build, rev, version):
    """One complete file, then an atomic selector for the service."""
    if not re.fullmatch("[0-9a-f]{9,40}", rev) or version < 1:
        raise SystemExit("invalid APK revision or version")
    target = directory / f"jevons-debug-{rev}.apk"
    selector = directory / "current.json"
    previous = json.loads(selector.read_text()) if selector.exists() else {}
    if version < previous.get("version", 0):
        raise SystemExit("refusing to publish an older Android build")
    with tempfile.NamedTemporaryFile(dir=directory, delete=False) as staged:
        try:
            with build.open("rb") as source:
                shutil.copyfileobj(source, staged)
            staged.close()
            path = Path(staged.name)
            with path.open("rb") as data:
                digest = hashlib.file_digest(data, "sha256").hexdigest()
            if version == previous.get("version") and previous.get("rev") != rev:
                raise SystemExit("two revisions have the same Android version")
            if target.is_file() and previous.get("rev") == rev:
                # Rebuilding an unchanged tree can produce different ZIP timestamps.
                # Keep the published bytes and the original publication time.
                with target.open("rb") as data:
                    if hashlib.file_digest(data, "sha256").hexdigest() == previous.get("sha256"):
                        return target
            path.replace(target)
        finally:
            Path(staged.name).unlink(missing_ok=True)
    with tempfile.NamedTemporaryFile(mode="w", dir=directory, delete=False) as manifest:
        try:
            json.dump(dict(rev=rev, version=version, size=target.stat().st_size,
                           sha256=digest, published=time.time_ns() // 1_000_000), manifest)
            manifest.close()
            Path(manifest.name).replace(selector)
        finally:
            Path(manifest.name).unlink(missing_ok=True)
    return target


PREDECESSORS = 3


def prune(directory, current):
    older = sorted((p for p in directory.glob("jevons-debug-*.apk")
                    if p != current and re.fullmatch(r"jevons-debug-[0-9a-f]{9,40}\.apk", p.name)
                    and not p.is_symlink() and p.is_file()),
                   key=lambda p: p.stat().st_mtime_ns, reverse=True)
    stale = older[PREDECESSORS:]
    if not stale:
        return
    # Include an open file so a failed scan cannot look like an empty result.
    with current.open("rb"):
        scan = subprocess.run(["lsof", "-nP", "-Fi", current, *stale],
                              capture_output=True, text=True)
    opened = set(scan.stdout.splitlines())
    # lsof exits 1 when any named file is unused.
    if scan.returncode not in (0, 1) or scan.stderr or f"i{current.stat().st_ino}" not in opened:
        say(f"cannot verify open files in {directory}, keeping all builds: {scan.stderr.strip()}")
        return
    removed = freed = 0
    for path in stale:
        info = path.stat()
        if f"i{info.st_ino}" in opened:
            say(f"keeping open build {path} ({info.st_size} bytes)")
            continue
        path.unlink()
        removed += info.st_size
        if info.st_nlink == 1:
            freed += info.st_size
    say(f"{directory}: removed {removed} bytes ({freed} bytes on last links)")


def withdraw(service, spyder, rev):
    """Remove the order's link first so retry is safe if the selector removal fails."""
    with (service / ".publish.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        _withdraw(service, spyder, rev)


def _withdraw(service, spyder, rev):
    selector = service / "current.json"
    if not re.fullmatch("[0-9a-f]{9,40}", rev) or json.loads(selector.read_text())["rev"] != rev:
        raise SystemExit("expected the currently published revision")
    target = spyder / f"jevons-debug-{rev}.apk"
    target.unlink(missing_ok=True)
    selector.unlink()
    say(f"withdrew {rev} from Spyder and the service")


def service_directory():
    home = plistlib.loads(PLIST.read_bytes()).get("EnvironmentVariables", {}).get("JEVONS_HOME")
    if not home or not Path(home).is_absolute():
        raise SystemExit("the standalone LaunchAgent has no absolute JEVONS_HOME")
    return Path(home) / "builds/android"


def publish_both(service, spyder, build, rev, version):
    """The service and the standing order have different roots on this Mac."""
    service.mkdir(mode=0o700, parents=True, exist_ok=True)
    spyder.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (service / ".publish.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        return _publish_locked(service, spyder, build, rev, version)


def _publish_locked(service, spyder, build, rev, version):
    source = publish_files(service, build, rev, version)
    target = spyder / source.name
    if not target.exists() or not target.samefile(source):
        with tempfile.TemporaryDirectory(dir=spyder) as staging:
            link = Path(staging) / "build"
            link.hardlink_to(source)
            link.replace(target)
    prune(service, source)
    if service != spyder:
        prune(spyder, target)
    return target


IOS_STAGE = Path.home() / ".jevons/builds/ios"
IOS_STAGED = IOS_STAGE / "Jevons.app"


def live_head(expected=None):
    """The full revision and build number of a clean checkout of jevons/live's head.

    With `expected`, a commit someone decided to install: refused when it is not that one.
    """
    root = Path(__file__).resolve().parents[1]
    try:
        head = live_checkout(root)
    except InstallRefused as refused:
        raise SystemExit(f"install only from a clean jevons/live checkout: {refused}") from None
    if expected and head != expected:
        raise SystemExit(f"this checkout is at {head[:9]}, not {expected[:9]}, the commit to install")
    return head, build_number(root)


def require_live_build(build, head=None):
    """Refuse any artifact that is not the clean jevons/live head, built for the pad.

    Returns the revision and version it proved. A build that starts on a pad is
    not evidence that it is the new one: the iPad's map once went out as the
    previous bundle because only the origin was checked.
    """
    head, count = head or live_head()
    rev = head[:9]
    if build.suffix == ".apk":
        with zipfile.ZipFile(build) as package:
            if not any((rev + "\0").encode() in package.read(name)
                       for name in package.namelist() if name.endswith(".dex")):
                raise SystemExit(f"APK does not contain clean revision {rev}")
        version = apk_version(build, ANDROID_APP)
        if version != count:
            raise SystemExit("APK version does not match the live checkout")
        return rev, str(version)
    info = plistlib.loads((build / "Info.plist").read_bytes())
    if info.get("CFBundleIdentifier") != ANDROID_APP:
        raise SystemExit(f"{build.name} is {info.get('CFBundleIdentifier')}, not {ANDROID_APP}")
    if info.get("JevonsAppCommit") != head:
        raise SystemExit(f"{build.name} was built from {str(info.get('JevonsAppCommit'))[:9]}, "
                         f"not the live head {rev}")
    version = apple_version(count)
    if info.get("CFBundleVersion") != version:
        raise SystemExit(f"{build.name} is version {info.get('CFBundleVersion')}, "
                         f"the live head is {version}")
    key = build / "MapsKey"
    # Only its size is reported, never the value.
    if not key.is_file() or not key.read_bytes().strip():
        raise SystemExit(f"{build.name} has no MapsKey resource, so its map would stay unavailable")
    return rev, version


def team_of(app):
    """The signing team a bundle carries, from its own signature."""
    out = subprocess.run(["codesign", "-dv", str(app)], capture_output=True, text=True)
    found = re.search(r"^TeamIdentifier=(\S+)", out.stderr + out.stdout, re.M)
    if out.returncode or not found or found[1] == "not":
        raise SystemExit(f"{app.name} has no signing team: {out.stderr.strip()}")
    return found[1]


def swap_directories(staged, target):
    """Make `target` the staged bundle in one step, leaving the old one at `staged`."""
    libc = ctypes.CDLL(None, use_errno=True)
    RENAME_SWAP = 2
    if libc.renamex_np(os.fsencode(staged), os.fsencode(target), RENAME_SWAP) != 0:
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err), str(target))


def ios_order_status(hardware_id, target):
    orders = json.loads(subprocess.check_output(["spyder", "order", "list"], text=True))
    for order in orders:
        if order["bundle_id"] != ANDROID_APP or order["source"].get("glob") != str(target):
            continue
        for device in order["devices"]:
            if device["id"] == hardware_id and device["platform"] == "ios":
                return order.get("status", {}).get(device["alias"], {})
    raise SystemExit("no iOS Jevons standing order for this device and bundle")


def prune_apps(directory, current):
    older = sorted((p for p in directory.glob("Jevons-*.app")
                    if p != current and re.fullmatch(r"Jevons-[0-9a-f]{9,40}\.app", p.name)
                    and p.is_dir() and not p.is_symlink()),
                   key=lambda p: p.stat().st_mtime_ns, reverse=True)
    for path in older[PREDECESSORS:]:
        shutil.rmtree(path)
        say(f"removed old build {path.name}")


def publish_ios(hardware_id, build, head=None, stage=None):
    """Stage one clean live .app where the pad's standing order installs it."""
    stage = stage or IOS_STAGE
    target = stage / "Jevons.app"
    rev, version = require_live_build(build, head)
    say(f"baked origin {require_live_origin(build)}")
    before = ios_order_status(hardware_id, target)
    stage.mkdir(mode=0o700, parents=True, exist_ok=True)
    kept = stage / f"Jevons-{rev}.app"
    with tempfile.TemporaryDirectory(dir=stage, prefix=".stage-") as scratch:
        copy = Path(scratch) / "Jevons.app"
        subprocess.run(["ditto", str(build), str(copy)], check=True)
        # What is staged must itself be the proven build, not the one that was meant.
        require_live_build(copy, head)
        subprocess.run(["codesign", "--verify", "--deep", "--strict", str(copy)], check=True)
        team = team_of(copy)
        shutil.rmtree(kept, ignore_errors=True)
        subprocess.run(["ditto", str(copy), str(kept)], check=True)
        wait_for_dictation()
        if target.exists():
            swap_directories(copy, target)
        else:
            copy.rename(target)
    prune_apps(stage, kept)
    rev, version = require_live_build(target, head)
    say(f"staged {target}: revision {rev}, version {version}, {ANDROID_APP}, team {team}, MapsKey present")
    after = ios_order_status(hardware_id, target)
    say(f"Spyder's order for {hardware_id} names {after.get('build')} and reports "
        f"{after.get('state')}: {after.get('detail')}. It installs at the next unlock "
        f"(last install {before.get('installed_at')}).")


def publish_android(hardware_id, build):
    """Publish one clean live APK. Both the service and the standing order install it."""
    say(f"baked origin {require_live_origin(build)}")
    head = live_head()
    rev, version = require_live_build(build, head)
    directory = Path.home() / ".jevons/builds/android"
    version = int(version)
    wait_for_dictation()
    target = publish_both(service_directory(), directory, build, rev, version)
    say(f"published {target} for paired devices")
    previous = order_status(hardware_id, directory)
    if resume_after_install(hardware_id, target, previous):
        say(f"Spyder already holds {target.name}")
        return
    # Spyder checks every 30 seconds. Allow two checks and an install.
    deadline = time.monotonic() + 90
    while time.monotonic() < deadline:
        status = order_status(hardware_id, directory)
        if resume_after_install(hardware_id, target, status):
            say("Spyder installed " + target.name)
            return
        if status.get("build") == str(target) and status.get("state") == "failed":
            break
        time.sleep(2)
    detail = (f"Published {target.name}. Spyder reports {status.get('state')}: "
              f"{status.get('detail')}. No unlock launch queued.")
    if status.get("build") == str(target) and status.get("state") == "failed":
        raise SystemExit(detail)
    say(detail)


def deploy(hardware_id: str, build: Path) -> None:
    say(f"baked origin {require_live_origin(build)}")
    rev, version = require_live_build(build)
    wait_for_dictation()
    result = subprocess.run([
        "spyder", "deploy_app", "--device", hardware_id, "--path", str(build.resolve()),
    ], stdout=subprocess.PIPE, text=True)
    if result.returncode:
        raise SystemExit(result.returncode)
    try:
        report = json.loads(result.stdout)
        pid = report["pid"]
    except (ValueError, KeyError, TypeError):
        raise SystemExit(f"Spyder reported success but no running process: {result.stdout.strip()[:200]}")
    say(f"installed revision {rev}, version {version} on {hardware_id}; "
        f"{report.get('bundle_id')} running as pid {pid}"
        + ("; replaced an earlier build" if report.get("replaced") else ""))


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--withdraw", metavar="REV", help="withdraw the current APK from both channels")
    mode.add_argument("--publish", action="store_true",
                        help="publish a live APK or .app through the pad's standing order")
    parser.add_argument("--hardware-id",
                        help="Android ro.serialno or iOS UDID of the pad")
    parser.add_argument("build", nargs="?", type=Path, help="a .apk (Android) or .app (iOS)")
    args = parser.parse_args()

    if args.withdraw is not None:
        if args.build or args.hardware_id:
            parser.error("--withdraw takes only a revision")
        withdraw(service_directory(), Path.home() / ".jevons/builds/android", args.withdraw)
        return
    if not args.hardware_id or not args.build:
        parser.error("provide --hardware-id and a build")

    if not ((args.build.suffix == ".apk" and args.build.is_file())
            or (args.build.suffix == ".app" and args.build.is_dir())):
        sys.exit(f"{args.build} is not an .apk file or an .app bundle")
    if args.publish:
        if args.build.suffix == ".apk":
            publish_android(args.hardware_id, args.build)
        else:
            publish_ios(args.hardware_id, args.build)
    else:
        deploy(args.hardware_id, args.build)


if __name__ == "__main__":
    main()
