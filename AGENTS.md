# Jevons

Agent instructions for this repository. The README covers building,
the labs and the private service.

## Labs

- **Launch the Mac lab app only through `make -C ios lab`, a
  `make ios-*-lab` target or `ios/lab.py`.** Never open the lab app by
  hand, from a hand-written script, or after re-signing or replacing its
  bundle, and never point it at the live service's port (13741). macOS
  kills a lab app started outside lab.py's signed build at spawn (Code
  Signature Invalid, "Launch Constraint Violation"), and the lab app
  refuses a live origin and exits with the reason. Both leave crash
  reports that look like product faults. Origin: 2026-12-14, ten Jevons
  crash reports, all from lab launches that bypassed lab.py.
- Lab runs that drive a device or play sound go in cv's `lab` pool
  (`cv -d -pool lab …`).

## Tests

- One failing check never hides the others. `make gate`, `check-source`,
  `test-ui`, `gate-hosts`, `bundle-state-gate` and the iOS unit tests run every
  step whatever fails, print each failure where it happened and close with
  `FAILED (n): a; b` and a non-zero exit (`scripts/gate.py`, held by
  `scripts/gate_test.py`). A new check chain goes through the runner, or says
  `-k` or loops with an accumulated status; never `set -e` or a bare list of
  recipe lines, which stop at the first failure and leave the gate's record
  useless as evidence of anything after it.
- A test or journey that reads or writes the login keychain, or runs
  `security`, skips unless `JEVONS_KEYCHAIN_TESTS=1`. `make gate`,
  `make test-service` and `go test ./...` do not set it and do not pass
  `-skip` to keep those tests off the keychain. `TestTrustedBinaryIsTheOnlyReader`
  is not in the tree: it always skipped, and the keychain package it
  lived in is gone.
