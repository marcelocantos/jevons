# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The test sandbox (scripts/sandbox.py) holds: a write outside what a run was given fails, and
the file it was aimed at is as it was.

Every target here is in a folder this test made for itself (a canary folder beside a fake
checkout, both in the test's own temporary folder). Nothing is aimed at the home folder or any
path of the owner's: the sandbox is the thing under test, so a broken one must not be able to do
harm here either.
"""

import os
from pathlib import Path
import shlex
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest

SCRIPTS = Path(__file__).resolve().parent
SANDBOX = SCRIPTS / "sandbox.py"
sys.path.insert(0, str(SCRIPTS))
import sandbox  # noqa: E402

CANARY = "canary: unchanged\n"
# What a refused program says. Not for a shell's own redirection: /bin/sh can say another reason (sandbox.START).
DENIED = "Operation not permitted"


class Bench:
    """A folder of the test's own: a fake checkout, a canary folder beside it, a temporary root."""

    def __init__(self, test):
        made = tempfile.mkdtemp(prefix="sandbox-test-")
        self.dir = Path(os.path.realpath(made))
        test.addCleanup(shutil.rmtree, made, True)
        self.repo = self.dir / "repo"
        (self.repo / ".git").mkdir(parents=True)
        (self.repo / ".git" / "HEAD").write_text("ref: refs/heads/master\n")
        self.outside = self.dir / "outside"
        self.outside.mkdir()
        self.canary = self.outside / "canary"
        self.canary.write_text(CANARY)
        (self.outside / "sub").mkdir()
        (self.outside / "sub" / "deep").write_text(CANARY)
        self.tmp = self.dir / "tmp"
        self.tmp.mkdir()

    def state(self):
        """What is in the canary folder: every path, its kind and contents, and its inode."""
        out = []
        for path in sorted(self.outside.rglob("*")):
            st = path.lstat()
            out.append((str(path), st.st_ino, st.st_mtime_ns, st.st_mode, path.read_text() if path.is_file() else None))
        return out

    def inner(self, *command, flags=(), root=None):
        """A sandbox.py command, as a shell's words, to run inside another."""
        return shlex.join([sys.executable, "-B", str(SANDBOX), *flags, "--root", str(root or self.repo), "--", *command])

    def run(self, *command, allow=(), env=None, timeout=60, flags=(), root=None):
        full = dict(os.environ, JEVONS_SANDBOX_BASE=str(self.tmp), JEVONS_SANDBOX_ALLOW=os.pathsep.join(map(str, allow)))
        full.update(env or {})
        return subprocess.run([sys.executable, "-B", str(SANDBOX), *flags, "--root", str(root or self.repo), "--", *command],
                              cwd=self.repo, env=full, capture_output=True, text=True, timeout=timeout)


def setUpModule():
    # A failure, not a skip: a gate whose sandbox went unchecked must not be green.
    if sandbox.active():
        raise RuntimeError("run this outside the test sandbox: it makes sandboxes, and macOS does not nest them (gate.py runs it so)")


class TheSandboxHolds(unittest.TestCase):
    def assertRefused(self, bench, script, *, program="/bin/sh"):
        before = bench.state()
        done = bench.run(program, "-c", script) if program == "/bin/sh" else bench.run(program, *script)
        self.assertNotEqual(done.returncode, 0, f"{script!r} succeeded outside the sandbox: {done.stdout}{done.stderr}")
        self.assertIn(DENIED, done.stdout + done.stderr, f"{script!r} failed, but not by the sandbox: {done.stderr}")
        self.assertEqual(bench.state(), before, f"{script!r} changed the canary folder")
        self.assertEqual(bench.canary.read_text(), CANARY)

    def test_every_kind_of_write_outside_fails_and_leaves_the_canary(self):
        b = Bench(self)
        o = b.outside
        for script in [
            f"echo changed | /usr/bin/tee {o}/canary",
            f"echo more | /usr/bin/tee -a {o}/canary",
            f"/bin/rm -f {o}/canary",
            f"/bin/rm -rf {o}",
            f"/bin/rm -rf {o}/sub",
            f"/bin/mv {o}/canary {o}/moved",
            f"/bin/mv {o}/canary {b.tmp}/taken",
            f"/usr/bin/touch {o}/new",
            f"/bin/mkdir {o}/dir",
            f"/bin/ln -s /etc/hosts {o}/link",
            f"/bin/chmod 000 {o}/canary",
            f"/usr/bin/truncate -s 0 {o}/canary",
            f"/bin/cp /etc/hosts {o}/canary",
            # The checkout's history is not build output.
            f"echo x | /usr/bin/tee {b.repo}/.git/HEAD",
            f"/bin/rm -rf {b.repo}/.git",
        ]:
            with self.subTest(script=script):
                self.assertRefused(b, script)
        self.assertEqual((b.repo / ".git" / "HEAD").read_text(), "ref: refs/heads/master\n")

    def test_only_files_directly_in_the_system_temporary_folder_can_be_made(self):
        # Swift and xcrun write files straight into it whatever TMPDIR says; its folders, which
        # are other runs' (and other checkouts'), are out of reach. The folder here is this test's.
        system_tmp = subprocess.run(["getconf", "DARWIN_USER_TEMP_DIR"], capture_output=True, text=True).stdout.strip()
        theirs = Path(tempfile.mkdtemp(prefix="sandbox-test-theirs-", dir=system_tmp))
        self.addCleanup(shutil.rmtree, theirs, True)
        (theirs / "work").write_text(CANARY)
        b = Bench(self)
        done = b.run("/bin/sh", "-c", f"echo x | /usr/bin/tee {theirs}/work; /bin/rm -rf {theirs}")
        self.assertIn(DENIED, done.stderr)
        self.assertEqual((theirs / "work").read_text(), CANARY)
        mine = Path(system_tmp) / f"sandbox-test-file-{os.getpid()}"
        self.addCleanup(lambda: mine.unlink(missing_ok=True))
        done = b.run("/bin/sh", "-c", f"echo x > {mine}")
        self.assertEqual(done.returncode, 0, done.stderr)

    def test_python_and_node_are_held_too(self):
        b = Bench(self)
        self.assertRefused(b, ["-c", f"import shutil; shutil.rmtree({str(b.outside)!r})"], program=sys.executable)
        self.assertRefused(b, ["-c", f"open({str(b.canary)!r}, 'w').write('x')"], program=sys.executable)
        if shutil.which("node"):
            self.assertRefused(b, ["-e", f"require('fs').rmSync({str(b.outside)!r}, {{recursive: true, force: true}})"], program="node")

    def test_a_go_test_that_removes_what_it_was_not_given_fails(self):
        if not shutil.which("go"):
            self.skipTest("no go")
        b = Bench(self)
        (b.repo / "go.mod").write_text("module example.com/probe\n\ngo 1.22\n")
        (b.repo / "probe_test.go").write_text(f'''package probe

import (
\t"os"
\t"testing"
)

func TestRemove(t *testing.T) {{
\tif err := os.RemoveAll({str(b.outside)!r}); err != nil {{
\t\tt.Fatal(err)
\t}}
}}
'''.replace("'", '"'))
        before = b.state()
        done = b.run("go", "test", "-count=1", "./...", env={"GOWORK": "off", "GOFLAGS": "-mod=mod"}, timeout=300)
        self.assertNotEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn(DENIED.lower(), (done.stdout + done.stderr).lower())
        self.assertEqual(b.state(), before)

    def test_what_a_run_is_given_it_can_write(self):
        b = Bench(self)
        done = b.run("/bin/sh", "-c", 'echo built > out.txt && mkdir -p build && echo t > "$TMPDIR/t" && echo ok > /dev/null && echo done')
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual((b.repo / "out.txt").read_text(), "built\n")
        # The run's temporary folder is its own, and gone when it ends.
        self.assertEqual(list(b.tmp.iterdir()), [], "the run left its temporary folder")
        extra = b.dir / "extra"
        extra.mkdir()
        done = b.run("/bin/sh", "-c", f"echo x > {extra}/f", allow=[extra])
        self.assertEqual(done.returncode, 0, done.stderr)

    def test_inside_the_sandbox_it_says_so_and_outside_it_does_not(self):
        b = Bench(self)
        probe = f"import sys; sys.path.insert(0, {str(SCRIPTS)!r}); import sandbox; print(sandbox.active())"
        done = b.run(sys.executable, "-c", probe)
        self.assertEqual(done.stdout.strip(), "True", done.stderr)
        # A variable naming a folder that refuses a write for a reason of its own is not a sandbox: one
        # with mode 500 switched the sandbox off (review, 2026-12-24). Nor is one that can be written.
        def spoiled(name, words=sandbox.CANARY_TEXT):
            folder = b.dir / name
            folder.mkdir(mode=0o700)
            (folder / "canary").write_text(words)
            return folder

        shut, fixed, denied = spoiled("shut"), spoiled("fixed"), spoiled("denied")
        shut.chmod(0o500)
        self.addCleanup(shut.chmod, 0o700)
        os.chflags(fixed, stat.UF_IMMUTABLE)
        self.addCleanup(os.chflags, fixed, 0)
        subprocess.run(["/bin/chmod", "+a", "everyone deny add_file", str(denied)], check=True)
        for folder in (b.outside, spoiled("open"), spoiled("other", "x"), shut, fixed, denied, b.dir / "gone"):
            with self.subTest(folder=folder.name):
                before = sorted(p.name for p in folder.iterdir()) if folder.exists() else None
                done = subprocess.run([sys.executable, "-c", probe], env=dict(os.environ, **{sandbox.CANARY_ENV: str(folder)}), capture_output=True, text=True)
                self.assertEqual(done.stdout.strip(), "False", done.stderr)
                self.assertEqual(sorted(p.name for p in folder.iterdir()) if folder.exists() else None, before)

    def test_a_sandbox_inside_one_holds_both(self):
        b = Bench(self)
        self.assertRefused(b, b.inner("/bin/sh", "-c", f"echo x | /usr/bin/tee {b.outside}/canary"))

    def test_what_a_sandbox_inside_one_cannot_give_is_refused_not_dropped(self):
        b = Bench(self)
        started = b.repo / "started"
        touch = ("/usr/bin/touch", str(started))
        for flags, words in ((["--strict"], "not strict"), (["--scratch"], "no scratch folder"), (["--allow", str(b.outside)], "does not let it")):
            with self.subTest(flags=flags):
                done = b.run("/bin/sh", "-c", b.inner(*touch, flags=flags))
                self.assertEqual(done.returncode, sandbox.EXIT_REFUSED, done.stderr)
                self.assertIn(words, done.stderr)
                self.assertFalse(started.exists(), "the command was started")
        self.assertEqual([p.name for p in b.repo.iterdir()], [".git"], "a probe was left in the checkout")
        # A strict one inside a strict one is what was asked for, and an --allow folder that can be written too.
        done = b.run("/bin/sh", "-c", b.inner("/bin/echo", "ran", flags=["--strict"]), flags=["--strict"])
        self.assertEqual((done.returncode, done.stdout), (0, "ran\n"), done.stderr)
        extra = b.dir / "extra"
        extra.mkdir()
        done = b.run("/bin/sh", "-c", b.inner("/bin/echo", "ran", flags=["--allow", str(extra)]), allow=[extra])
        self.assertEqual((done.returncode, done.stdout), (0, "ran\n"), done.stderr)
        # Another checkout is not given: said, and the outer rules hold.
        other = b.dir / "other"
        other.mkdir()
        done = b.run("/bin/sh", "-c", b.inner("/bin/echo", "ran", root=other))
        self.assertEqual((done.returncode, done.stdout), (0, "ran\n"), done.stderr)
        self.assertIn("its rules hold", done.stderr)

    def assertStays(self, bench, folder, script, **kw):
        """The folder, with what is in it, is where it was after the run: the same folder, not a copy."""
        before = folder.stat().st_ino
        done = bench.run("/bin/sh", "-c", script, **kw)
        self.assertTrue(folder.is_dir(), f"{script!r} took {folder}")
        self.assertEqual(folder.stat().st_ino, before)
        self.assertIn(DENIED, done.stderr, script)
        self.assertEqual(list(bench.tmp.iterdir()), [], "the run left its temporary folder")

    def test_no_folder_a_run_is_given_can_be_moved_into_what_the_run_deletes(self):
        # `mv "$ROOT" "$TMPDIR/taken"` took the checkout and its .git, and the end of the run deleted
        # them (review, 2026-12-24).
        b = Bench(self)
        self.assertStays(b, b.repo, f'mv {b.repo} "$TMPDIR/taken"')
        self.assertEqual((b.repo / ".git" / "HEAD").read_text(), "ref: refs/heads/master\n")
        # A cache's root, from a variable.
        cache = b.dir / "modcache"
        (cache / "m").mkdir(parents=True)
        self.assertStays(b, cache, f'mv {cache} "$TMPDIR/taken"', env={"GOMODCACHE": str(cache)})
        self.assertTrue((cache / "m").is_dir())
        # An --allow folder, a folder on the way to another, and the checkout by the folder it is in.
        extra = b.dir / "extra"
        (extra / "a" / "b" / "c").mkdir(parents=True)
        self.assertStays(b, extra, f'mv {extra} "$TMPDIR/taken"', allow=[extra])
        self.assertStays(b, extra / "a", f'mv {extra}/a "$TMPDIR/taken"', allow=[extra, extra / "a" / "b"])
        inner = extra / "way" / "repo"
        (inner / ".git").mkdir(parents=True)
        self.assertStays(b, extra / "way", f'mv {extra}/way "$TMPDIR/taken"', allow=[extra], root=inner)
        # The run's own temporary folder.
        done = b.run("/bin/sh", "-c", f'mv "$TMPDIR" {b.repo}/taken')
        self.assertIn(DENIED, done.stderr)
        self.assertEqual(list(b.tmp.iterdir()), [])

    def test_a_folder_in_the_system_temporary_folder_can_be_neither_moved_nor_removed(self):
        system_tmp = subprocess.run(["getconf", "DARWIN_USER_TEMP_DIR"], capture_output=True, text=True).stdout.strip()
        theirs = Path(tempfile.mkdtemp(prefix="sandbox-test-theirs-", dir=system_tmp))
        self.addCleanup(shutil.rmtree, theirs, True)
        b = Bench(self)
        self.assertStays(b, theirs, f'rmdir {theirs}; mv {theirs} "$TMPDIR/taken"')

    def test_the_end_of_a_run_deletes_only_what_the_run_made(self):
        # The second hold, without the first: what is moved into the run's folder is left, and said.
        b = Bench(self)
        made = sandbox.Made(sandbox.PREFIX, str(b.tmp))
        (Path(made.path) / "own" / "deep").mkdir(parents=True)
        os.rename(b.outside, Path(made.path) / "own" / "taken")
        why = made.remove()
        self.assertIn("own/taken was not made by this run", why or "it was removed")
        self.assertEqual((Path(made.path) / "own" / "taken" / "canary").read_text(), CANARY)
        # Another folder where it was.
        os.rename(made.path, b.dir / "moved")
        os.mkdir(made.path)
        self.assertIn("not the folder this run made", made.remove() or "it was removed")
        self.assertTrue(os.path.isdir(made.path))
        # Its own go, with read-only folders and links out of it, and with old times.
        made = sandbox.Made(sandbox.PREFIX, str(b.tmp))
        shut = Path(made.path) / "mod" / "shut"
        shut.mkdir(parents=True)
        (shut / "file").write_text("x")
        (shut / "link").symlink_to(b.dir / "moved")
        os.utime(shut, (1, 1))
        shut.chmod(0o000)
        self.assertIsNone(made.remove())
        self.assertFalse(os.path.exists(made.path))
        self.assertTrue((b.dir / "moved").is_dir())

    def test_a_canary_that_can_be_written_stops_the_command_before_it_starts(self):
        # Letting the folder the canary is made in be written is what a sandbox that did not hold looks like.
        b = Bench(self)
        done = b.run("/usr/bin/touch", str(b.repo / "started"), allow=[b.tmp])
        self.assertEqual(done.returncode, sandbox.EXIT_CANARY, done.stdout + done.stderr)
        self.assertIn("nothing was started", done.stderr)
        self.assertFalse((b.repo / "started").exists())

    def test_a_changed_canary_fails_the_run_whatever_the_command_said(self):
        # Changed from out here, while the command runs: in there it cannot be.
        b = Bench(self)
        env = dict(os.environ, JEVONS_SANDBOX_BASE=str(b.tmp))
        with subprocess.Popen([sys.executable, "-B", str(SANDBOX), "--root", str(b.repo), "--", "/bin/sh", "-c", f'echo "${sandbox.CANARY_ENV}"; read x; exit 0'],
                              cwd=b.repo, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as proc:
            canary = Path(proc.stdout.readline().strip())
            self.assertEqual(canary.parent, b.tmp)
            (canary / "canary").write_text("gone\n")
            _, said = proc.communicate("go\n", timeout=60)
        self.assertEqual(proc.returncode, sandbox.EXIT_CANARY, said)
        self.assertIn("DID NOT HOLD", said)

    def test_the_command_is_started_as_it_was_given(self):
        # A shell tries the canary first and becomes the command: its words, status and input are its own.
        b = Bench(self)
        done = b.run("/bin/sh", "-c", 'printf "%s|" "$0" "$@"; exit 7', "a b", "*", "$HOME", "-x", "")
        self.assertEqual((done.returncode, done.stdout), (7, "a b|*|$HOME|-x||"), done.stderr)

    def test_strict_gives_a_mutant_its_temporary_folder_and_nothing_else(self):
        b = Bench(self)
        before = (b.repo / ".git" / "HEAD").read_text()
        done = b.run("/bin/sh", "-c", f'echo x > "$TMPDIR/ok" && echo "$GOCACHE"; echo "$UV_CACHE_DIR"; /usr/bin/touch {b.repo}/built', flags=["--strict"])
        self.assertIn(DENIED, done.stderr)
        caches = done.stdout.split()
        self.assertEqual(len(caches), 2, done.stdout)
        for cache in caches:
            self.assertTrue(cache.startswith(str(b.tmp)), f"not the run's own cache: {done.stdout}")
        self.assertFalse((b.repo / "built").exists(), "strict let the checkout be written")
        self.assertEqual((b.repo / ".git" / "HEAD").read_text(), before)
        # And it takes no folder in the home folder to write, even when asked. Only the refusal runs.
        home = os.path.realpath(os.path.expanduser("~"))
        done = b.run("/usr/bin/true", allow=[os.path.join(home, ".cache")], flags=["--strict"])
        self.assertEqual(done.returncode, sandbox.EXIT_REFUSED, done.stderr)

    def test_no_path_it_is_given_may_hold_the_home_folder(self):
        # Only the refusal is exercised: the command would be `true`, and it never starts.
        b = Bench(self)
        home = os.path.realpath(os.path.expanduser("~"))
        for path in (home, os.path.dirname(home), "/"):
            for how in (dict(flags=["--allow", path]), dict(flags=["--strict", "--allow", path]), dict(allow=[path]),
                        dict(env={"GOCACHE": path}), dict(env={"GOMODCACHE": path}), dict(env={"EM_CACHE": path}), dict(root=path)):
                with self.subTest(path=path, how=how):
                    done = b.run("/usr/bin/true", **how)
                    self.assertEqual(done.returncode, sandbox.EXIT_REFUSED, done.stderr)
                    self.assertIn("would put the home folder in reach", done.stderr)
        # emcc's cache is beside the emcc that PATH finds, whatever that is; and --strict takes no
        # cache of the home folder's from a variable.
        self.assertEqual([p for p in sandbox.caches(strict=True) if sandbox.inside(p, home)], [])

    def test_a_missing_program_is_a_failure_not_a_skip(self):
        b = Bench(self)
        done = b.run("no-such-program-anywhere")
        self.assertEqual(done.returncode, sandbox.EXIT_NOT_FOUND)

    def test_the_home_folder_is_never_the_checkout(self):
        b = Bench(self)
        home = os.path.realpath(os.path.expanduser("~"))
        # Only the refusal is exercised: the command would be `true`, and it never starts.
        done = subprocess.run([sys.executable, "-B", str(SANDBOX), "--root", home, "--", "/usr/bin/true"],
                              env=dict(os.environ, JEVONS_SANDBOX_BASE=str(b.tmp)), capture_output=True, text=True)
        self.assertEqual(done.returncode, sandbox.EXIT_REFUSED)
        self.assertIn("refusing", done.stderr)


if __name__ == "__main__":
    unittest.main()
