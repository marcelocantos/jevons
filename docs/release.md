# Releasing Jevons

<!-- SPDX-License-Identifier: Apache-2.0 -->

From v0.20.0 a release of Jevons is the standalone service, developed on the
maintainer's `jevons/live` branch. `master` carries it as import commits: each
one replaces the tree with a `jevons/live` head, cleaned of the maintainer's
private details, on top of the previous `master`. The old daemon's history
(v0.19.0 and earlier) stays as `master`'s history before the first import.
`jevons/live`'s own history is not published.

The release targets live in `release.mk`, not the Makefile, because
`jevons/live` edits its Makefile often and a release block there conflicts with
those edits.

## Steps

1. **Import the current `jevons/live` head** onto a branch from `master`: the
   tree of that head, the cleaning step, and this file, `release.mk`, the
   `tapper` files and the packaging scripts carried over from `master`. Then
   run the fast checks:

   ```sh
   make -f release.mk release-check
   ```

   They run the packaged commands' tests, the formula lint and, with
   `JEVONS_EXCLUDE` set, the confidential-name scan.

2. **Run the full gate** once, on the commit to be released, through cv:

   ```sh
   cv -d -wait -label 'jevons release gate' -- make -f release.mk release-gate
   ```

   It runs `jevons/live`'s `make gate` on the clean commit and, only when it
   passes, writes `.git/gate-attestation` with profile `jevons-standalone-v1`
   for the pre-push hook.

3. **Release with `/release`.** It finds `scripts/release-package.sh` and builds
   `dist/jevons-<version>-darwin-arm64.tar.gz` (the binary and
   `THIRD_PARTY_NOTICES`, generated from the binary's own build information);
   `tapper.yaml` publishes the formula with its brew service and caveats.

## What the formula does

- Installs `jevons` and `THIRD_PARTY_NOTICES`; Apple silicon macOS only.
- `brew services start jevons` runs `jevons serve --addr 127.0.0.1:13741` with
  Homebrew's standard PATH, as an Interactive process, logging to
  `$(brew --prefix)/var/log/jevons.log`.
- With `JEVONS_HOME` unset, Jevons uses `~/Library/Application Support/Jevons`
  (made 0700). Until `jevons connect` has written `jevons.json`, `serve` logs
  what to do and exits 0, and launchd leaves it stopped (it restarts the
  service only after a failure).
- The test is `jevons version`, which prints the version and commit.
