# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run a command where it can write only to its own temporary folder, the checkout and build caches.

    sandbox.py [--root DIR] [--scratch] [--strict] [--allow DIR]... -- COMMAND [ARG]...

On 2026-12-24 a mutation run of the root helper's deny list (internal/rootcmd) removed the check,
and the test that should have seen it refused then ran `/bin/rm -rf /Users/owner/` for real, as
the owner, and emptied much of the home folder. A test, a mutant or a gate step can be wrong in any
way; what it must not be able to do is write outside what it was given. Every make target that runs
tests (scripts/sandbox.mk), every step of the gate but the few scripts/gate.py names, and every
mutation run (scripts/context_mutations.py) goes through this.

The command runs under macOS's sandbox (sandbox-exec), and so does everything it starts. It may
write only to:

  - a temporary folder made for this run under /private/tmp (TMPDIR points at it, and Java's
    java.io.tmpdir), removed when the run ends. It is short on purpose: a Unix socket's path has
    at most 104 bytes, and the Go tests make theirs in TMPDIR;
  - the checkout (--root, the git top level of the current folder by default), except its .git;
  - the build caches: ~/Library/Caches, ~/.cache, ~/.npm, ~/.gradle (not its gradle.properties),
    the Go module cache, emscripten's cache, and this account's system cache folder (getconf
    DARWIN_USER_CACHE_DIR);
  - files directly in this account's system temporary folder (getconf DARWIN_USER_TEMP_DIR), not
    in its folders: Swift's FileManager and xcrun write there whatever TMPDIR says. A folder there
    can be made and not removed or moved;
  - each --allow folder, and each folder in JEVONS_SANDBOX_ALLOW (os.pathsep between them);
  - the terminals and /dev/null.

Every other write, a removal included, fails with "Operation not permitted". The home folder, the
other checkouts, /Volumes and the rest of the system's temporary folder are out of reach. No path
it is given to write, from a flag, a variable or PATH, may be the home folder or a folder the home
folder is in: the run is refused.

What is inside one of those folders can be changed, removed or moved between them. The folders
themselves, and any folder on the way to one, cannot be moved or removed: a checkout moved into the
temporary folder would be deleted with it when the run ends. As a second hold on that, this script
removes only the folders it made (the same device and inode), and only when no folder in them is
older than they are; otherwise it leaves everything, says so, and the run fails with EXIT_KEPT.

--strict leaves out the checkout and the caches in the home folder as well (GOCACHE and
UV_CACHE_DIR then point into the run's temporary folder). Mutation runs use it: a mutant is code broken on purpose, and a
broken `rm -rf ~` should not even empty a cache.

--scratch adds a second folder of the run's own, under `scratch-root`, named in
JEVONS_SANDBOX_SCRATCH (a mutation run's copies, too big for the internal disk); TMPDIR stays
local, since the service refuses a home on /Volumes. While the external drive is away `scratch-root`
answers ~/work/wt, and that one new folder is then under the home folder, with --strict too.

JEVONS_SANDBOX_BASE names another folder for the temporary folder (the sandbox's own tests).

A canary is made beside the temporary folder, outside what may be written, and named in
JEVONS_SANDBOX_CANARY. Before the command starts, a write to it is tried inside the same sandbox;
if it is not refused by the sandbox, nothing is started. `active()` tries the same, so "the sandbox
is on" is measured, not believed from a variable. After the command ends the canary is checked. If
it was touched, the run fails with EXIT_CANARY whatever the command said.

A command already inside the sandbox (active() is true: a gate step that runs make, which runs
this) runs as it is, in the same sandbox: macOS refuses a second sandbox with other rules inside a
first. What it asked for is then checked against what it has. --strict inside a sandbox that is not
strict, --scratch with no scratch folder and an --allow folder that cannot be written are refused;
a --root that is not the outer one is said on standard error.

Not covered (declare, never assume). The sandbox holds file writes, by this process tree and nothing
else:

  - signals: it can kill any process of this account (`kill -1`, `pkill -f`);
  - the network: `git push`, `gh`, a cloud API with the credentials in this account, and every
    service on loopback (a running Jevons, spyder, cvd, sentinel, T3 Code). Reads are open too, so
    a secret this account can read can be sent;
  - what a process outside does for it: launchd (`launchctl submit`, `bootout`), cvd (`cv -d` runs a
    command unconfined), spyder and `adb` (a phone, an emulator), CoreSimulator (`simctl delete`,
    `erase`), cmux and tmux (keys sent to a shell that is not in here), Docker (a container with the
    home folder mounted), sshd (`ssh localhost`), diskutil's disk manager, the login keychain
    (`security delete-…`), the pasteboard, a Gradle daemon started outside, and LaunchServices
    (`open` starts an app, or a script in Terminal, outside). Apple events are refused here;
  - what is inside a folder it may write: the checkout's uncommitted work and the caches can be
    emptied (except under --strict).

The rest is the tests' own business: a test never sends a real destructive request to a real
service.

A run killed outright (SIGKILL) leaves its jsbx-* folders behind. Nothing sweeps them: a later run
did not make them.
"""

import argparse
import errno
import os
from pathlib import Path
import pwd
import shutil
import signal
import stat
import subprocess
import sys
import tempfile

# The run's own exit status when the canary was touched, or could be: the sandbox did not hold.
EXIT_CANARY = 70
# The run's exit status when it left its folders behind, because they held what it did not make.
EXIT_KEPT = 71
# The run's exit status when the command could not start, as a shell's.
EXIT_NOT_FOUND = 127
# The run's exit status when there is no sandbox to run in (not macOS, or sandbox-exec is gone).
EXIT_NO_SANDBOX = 69
# The run's exit status when what it was asked for is refused, as argparse's.
EXIT_REFUSED = 2

CANARY_ENV = "JEVONS_SANDBOX_CANARY"
BASE_ENV = "JEVONS_SANDBOX_BASE"
SCRATCH_ENV = "JEVONS_SANDBOX_SCRATCH"
ROOT_ENV = "JEVONS_SANDBOX_ROOT"
ALLOW_ENV = "JEVONS_SANDBOX_ALLOW"
# Short, so that a socket in a test's temporary folder fits in 104 bytes.
DEFAULT_BASE = "/private/tmp"
PREFIX, CANARY_PREFIX = "jsbx-", "jsbx-canary-"
# internal/testsandbox reads the same words.
CANARY_TEXT = "jevons sandbox canary: nothing may change this file\n"
CANARY_MODE = 0o700
# The flags that make a write fail with EPERM as the sandbox does.
IMMUTABLE = stat.UF_IMMUTABLE | stat.UF_APPEND | stat.SF_IMMUTABLE | stat.SF_APPEND
SANDBOX_EXEC = "/usr/bin/sandbox-exec"

# Runs in the sandbox, in the process that becomes the command: the canary must refuse a write, and
# for the sandbox's reason, or the command is never started. By mkdir, not a redirection: /bin/sh is
# bash 3.2, which frees memory between a failed open and reading errno, and at times says "Invalid
# argument" for a write the sandbox refused.
START = f'''if said=$(/bin/mkdir "${CANARY_ENV}/start" 2>&1); then
  echo "sandbox.py: the canary could be written, so nothing was started" >&2; exit {EXIT_CANARY}
fi
case "$said" in
  *"Operation not permitted"*) ;;
  *) echo "sandbox.py: the canary refused a write, but not as the sandbox does, so nothing was started: $said" >&2; exit {EXIT_CANARY};;
esac
exec "$@"'''


def say(words):
    print(f"sandbox.py: {words}", file=sys.stderr, flush=True)


def refused_by_sandbox(folder, name):
    """True when making a file in folder fails with EPERM. One that could be made is removed again."""
    probe = os.path.join(folder, f"{name}-{os.getpid()}")
    try:
        os.close(os.open(probe, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600))
    except OSError as e:
        return e.errno == errno.EPERM
    os.remove(probe)
    return False


def active():
    """True when this process is in a sandbox from this script: a write into its canary fails, and
    nothing but a sandbox can be why. The canary must be what this script makes: a folder of this
    account's that its owner may write (mode 700, no immutable flag), with the canary's words in it."""
    canary = os.environ.get(CANARY_ENV)
    if not canary:
        return False
    try:
        st = os.lstat(canary)
        if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or stat.S_IMODE(st.st_mode) != CANARY_MODE or st.st_flags & IMMUTABLE:
            return False
        if Path(canary, "canary").read_text() != CANARY_TEXT:
            return False
    except (OSError, ValueError):
        return False
    return refused_by_sandbox(canary, "probe")


def require():
    """For a test module of something that removes, replaces or refuses (setUpModule): it runs in the
    sandbox or not at all, so that a guard broken by hand cannot reach the owner's files."""
    if not active():
        raise RuntimeError("these tests run only in the test sandbox: "
                           "uv run --no-project python -B scripts/sandbox.py -- COMMAND (--strict for a guard broken on purpose)")


def quoted(path):
    return '"' + str(path).replace("\\", "\\\\").replace('"', '\\"') + '"'


def real(path):
    return os.path.realpath(os.path.expanduser(str(path)))


def home_folder():
    """The account's, not $HOME, which a test or a caller may have set."""
    return real(pwd.getpwuid(os.getuid()).pw_dir)


def inside(path, folder):
    return path == folder or path.startswith(folder.rstrip("/") + "/")


def ancestors(path):
    """The folders path is in, nearest first."""
    return [str(p) for p in Path(path).parents]


def fault(path, strict=False):
    """Why path may not be given to a run to write, or None. Every writable path is asked this."""
    home = home_folder()
    for folder in [home, *ancestors(home)]:
        if path == folder or (os.path.exists(path) and os.path.samefile(path, folder)):
            return f"{path} would put the home folder in reach"
    if strict and inside(path, home):
        return f"--strict lets nothing in the home folder be written, and {path} is in it"
    return None


def caches(strict=False):
    """The build caches a test or a build may write, as real paths. From the account, not $HOME.
    Strict: none in the home folder."""
    home = home_folder()
    paths = [os.path.join(home, p) for p in ("Library/Caches", ".cache", ".npm", ".gradle", "go/pkg/mod")]
    paths += [os.environ.get(name, "") for name in ("GOMODCACHE", "GOCACHE")]
    paths.append(getconf("DARWIN_USER_CACHE_DIR"))
    # emscripten keeps its cache (and the cache's locks) beside itself, in Homebrew's folder.
    paths.append(os.environ.get("EM_CACHE", ""))
    emcc = shutil.which("emcc")
    if emcc:
        paths.append(os.path.join(os.path.dirname(os.path.dirname(real(emcc))), "libexec", "cache"))
    # GOCACHE=off, and the like, is not a folder.
    paths = [real(p) for p in paths if os.path.isabs(p)]
    return [p for p in paths if not (strict and inside(p, home))]


def getconf(name):
    try:
        return subprocess.run(["getconf", name], capture_output=True, text=True, check=True).stdout.strip()
    except (OSError, subprocess.CalledProcessError):
        return ""


def regex_quoted(path):
    """A path as an SBPL regular expression that matches only it."""
    return "".join("\\" + c if c in ".^$*+?()[]{}|\\" else c for c in str(path))


def profile(writable, root):
    """The sandbox's rules. The last rule that matches decides."""
    home = home_folder()
    system_tmp = getconf("DARWIN_USER_TEMP_DIR")
    in_system_tmp = f'(regex #"^{regex_quoted(real(system_tmp))}/[^/]+$")' if system_tmp else ""
    # History and the settings that hold credentials stay as they are, even inside what may be written.
    kept = [os.path.join(root, ".git"), real(os.path.join(home, ".gradle/gradle.properties")), real(os.path.join(home, ".gradle/init.d"))]
    # Moving a folder takes all that is in it, whatever the rules say of what is in it. So neither
    # these, nor a folder on the way to one that is itself in something writable, can be moved.
    fixed = sorted({p for path in [*writable, *kept] for p in [path, *ancestors(path)] if any(inside(p, w) for w in writable)})
    lines = [
        "(version 1)",
        "(allow default)",
        "(deny file-write*)",
        "(allow file-write*",
        *[f"  (subpath {quoted(p)})" for p in writable],
        '  (literal "/dev/null") (literal "/dev/zero") (literal "/dev/tty") (literal "/dev/dtracehelper")',
        '  (regex #"^/dev/(fd/|ttys[0-9]+$|ptmx$|stdout$|stderr$)")',
        *([f"  {in_system_tmp}"] if in_system_tmp else []),
        ")",
        *[f"(deny file-write* (subpath {quoted(p)}))" for p in kept],
        "(deny file-write-unlink",
        *[f"  (literal {quoted(p)})" for p in fixed],
        # Another run's folder in the system temporary folder, moved into this run's, would go with it.
        *([f"  (require-all {in_system_tmp} (vnode-type DIRECTORY))"] if in_system_tmp else []),
        ")",
        # A script cannot ask Finder or another app to delete for it.
        "(deny appleevent-send)",
    ]
    return "\n".join(lines) + "\n"


def git_root():
    done = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True)
    return done.stdout.strip() if done.returncode == 0 else None


def scratch_root():
    try:
        out = subprocess.run(["scratch-root"], capture_output=True, text=True).stdout.strip()
    except OSError:
        out = ""
    return out if out and os.path.isdir(out) else tempfile.gettempdir()


class Made:
    """A folder this run made, and the only kind it removes."""

    def __init__(self, prefix, base):
        self.path = real(tempfile.mkdtemp(prefix=prefix, dir=base))
        st = os.lstat(self.path)
        self.dev, self.ino = st.st_dev, st.st_ino

    def foreign(self):
        """A folder in it that was there before it was, or is on another device: moved or mounted in,
        not made by this run. APFS gives inode numbers in order and never twice, and a move keeps
        them; a folder's birth time will not do, since unpacking an archive sets it back."""
        waiting = [self.path]
        while waiting:
            folder = waiting.pop()
            st = os.lstat(folder)
            if st.st_dev != self.dev or st.st_ino < self.ino:
                return folder
            # Go's module cache, and some test outputs, are read-only: opened up, so they can be removed.
            if st.st_mode & stat.S_IRWXU != stat.S_IRWXU:
                os.chmod(folder, 0o700)
            with os.scandir(folder) as entries:
                waiting += [e.path for e in entries if e.is_dir(follow_symlinks=False)]
        return None

    def remove(self):
        """Remove it. Returns why not, if it did not."""
        try:
            st = os.lstat(self.path)
            if not stat.S_ISDIR(st.st_mode) or (st.st_dev, st.st_ino) != (self.dev, self.ino):
                return f"{self.path} is not the folder this run made, so it was left"
            found = self.foreign()
            if found:
                return f"{found} was not made by this run, so all of {self.path} was left: move it back"
            shutil.rmtree(self.path)
        except OSError as e:
            return f"{self.path} could not be removed: {e}"
        return None


def loose(root):
    """What this process can write that --strict would not let it: measured, by trying the checkout,
    and by asking for the caches in the home folder."""
    strict = caches(strict=True)
    paths = [p for p in caches() if p not in strict and os.access(p, os.W_OK)]
    return paths if refused_by_sandbox(root, ".jevons-sandbox-probe") else [root, *paths]


def nested(args, root, allowed):
    """Already in a sandbox, whose rules are the ones that hold: why the command may not run in it as
    asked, or None."""
    if args.strict:
        if not root:
            return "not in a git checkout; name with --root the one --strict is to keep from being written"
        writable = loose(root)
        if writable:
            return f"--strict was asked for inside a sandbox that is not strict: {', '.join(writable)} can be written. Start the outer one with --strict"
    if args.scratch and not os.access(os.environ.get(SCRATCH_ENV, ""), os.W_OK):
        return "--scratch was asked for inside a sandbox with no scratch folder. Start the outer one with --scratch"
    shut = [p for p in allowed if os.path.exists(p) and not os.access(p, os.W_OK)]
    if shut:
        return f"--allow {', '.join(shut)} was asked for inside a sandbox that does not let it be written. Give it to the outer one"
    outer = os.environ.get(ROOT_ENV)
    if root and outer and root != outer:
        say(f"already in a sandbox for {outer}: its rules hold, not those for {root}")
    return None


def main(argv):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--root", help="the checkout it may write (default: the git top level here)")
    parser.add_argument("--scratch", action="store_true", help="a second folder of its own under scratch-root (JEVONS_SANDBOX_SCRATCH)")
    parser.add_argument("--strict", action="store_true", help="neither the checkout nor a cache in the home folder may be written")
    parser.add_argument("--allow", action="append", default=[], help="another folder it may write")
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args(argv)
    command = args.command[1:] if args.command[:1] == ["--"] else args.command
    if not command:
        parser.error("no command")
    root = args.root or git_root()
    root = real(root) if root else None
    allowed = [real(p) for p in [*args.allow, *os.environ.get(ALLOW_ENV, "").split(os.pathsep)] if p]

    program = shutil.which(command[0])
    if program is None:
        say(f"cannot start {command[0]}: not found")
        return EXIT_NOT_FOUND
    if active():
        why = nested(args, root, allowed)
        if why:
            say(why)
            return EXIT_REFUSED
        os.execv(program, command)

    if not os.access(SANDBOX_EXEC, os.X_OK):
        say(f"{SANDBOX_EXEC} is not here, so nothing is run (tests never run unconfined)")
        return EXIT_NO_SANDBOX
    if not root:
        say("not in a git checkout; name the folder it may write with --root")
        return EXIT_REFUSED
    writable = [*([] if args.strict else [root]), *caches(args.strict), *allowed]
    why = fault(root) or next(filter(None, (fault(p, args.strict) for p in writable)), None)
    if why:
        say(f"refusing: {why}")
        return EXIT_REFUSED

    base = real(os.environ.get(BASE_ENV) or DEFAULT_BASE)
    tmp = Made(PREFIX, base)
    scratch = Made(PREFIX, real(scratch_root())) if args.scratch else None
    canary = Made(CANARY_PREFIX, base)
    canary_file = os.path.join(canary.path, "canary")
    Path(canary_file).write_text(CANARY_TEXT)
    os.chmod(canary.path, CANARY_MODE)
    before = os.stat(canary_file)

    env = dict(os.environ, TMPDIR=tmp.path + "/", **{CANARY_ENV: canary.path, ROOT_ENV: root})
    env.pop(SCRATCH_ENV, None)
    if scratch:
        env[SCRATCH_ENV] = scratch.path
    writable = [tmp.path, *([scratch.path] if scratch else []), *writable]
    # Java takes its temporary folder from the system, not TMPDIR.
    env["JAVA_TOOL_OPTIONS"] = (env.get("JAVA_TOOL_OPTIONS", "") + f" -Djava.io.tmpdir={tmp.path}").strip()
    # A Gradle daemon started here would outlive the run in this sandbox, and one started outside
    # would run the tests outside it: each build gets its own, which ends with it. (SandboxTest.java
    # checks from inside the test JVM.)
    env["GRADLE_OPTS"] = (env.get("GRADLE_OPTS", "") + " -Dorg.gradle.daemon=false").strip()
    if args.strict:
        env["GOCACHE"] = os.path.join(tmp.path, "gocache")
        # uv opens its cache for writing even to run a script with no dependencies, and exits 2
        # when it cannot (cv 9004: TestTrialBuilds, so no mutant ran).
        env["UV_CACHE_DIR"] = os.path.join(tmp.path, "uvcache")

    child = None

    def stop(signum, _frame):
        if child is not None and child.poll() is None:
            child.send_signal(signum)
        raise SystemExit(128 + signum)

    for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGINT):
        signal.signal(sig, stop)
    code, touched, left = 1, True, []
    try:
        child = subprocess.Popen([SANDBOX_EXEC, "-p", profile(writable, root), "/bin/sh", "-c", START, "sh", program, *command[1:]], env=env)
        code = child.wait()
        if code < 0:
            code = 128 - code
    finally:
        if child is not None and child.poll() is None:
            child.kill()
            child.wait()
        after = os.stat(canary_file) if os.path.exists(canary_file) else None
        touched = (after is None or sorted(os.listdir(canary.path)) != ["canary"] or after.st_ino != before.st_ino
                   or after.st_mtime_ns != before.st_mtime_ns or Path(canary_file).read_text() != CANARY_TEXT)
        left = [why for made in (tmp, scratch, None if touched else canary) if made for why in [made.remove()] if why]
        for why in left:
            say(why)
        if touched:
            say(f"THE SANDBOX DID NOT HOLD: the canary at {canary.path} was changed by {command}. It is left for a look.")
    if touched:
        return EXIT_CANARY
    return code or (EXIT_KEPT if left else 0)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
