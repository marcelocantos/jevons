# Jevons: guide for agents

For an agent installing or operating Jevons on someone's Mac. The README has the
full detail; this is the order of operations and what to check.

## Install

1. Confirm the Mac has Apple silicon (`uname -m` prints `arm64`). Jevons is not
   published for Intel Macs or Linux.
2. `brew install marcelocantos/tap/jevons`, then `jevons version`. It prints
   `jevons <version> (<commit>)`.
3. The service needs a T3 Code conversation to serve. Ask the person for the T3
   Code address, the conversation (thread) ID and the access level, then run
   `jevons connect --browser --url … --access … --thread …`. The browser sign-in
   is theirs to approve; never ask for or handle the pairing code yourself.
4. `brew services start jevons`. Check `curl -fsS
   http://127.0.0.1:13741/v1/pad/bundle` answers, and read
   `$(brew --prefix)/var/log/jevons.log` if it does not. A log that says
   "Jevons is not set up yet" means step 3 has not run.

## Upgrading from 0.19

Version 0.19 and earlier installed a different program, `jevonsd`. The upgrade
removes it and leaves its data alone. Stop its service before upgrading
(`brew services stop jevons`), then follow step 3 above for the new service.

## Rules

- The service listens on loopback only. Do not change `--addr` to a
  non-loopback address; `jevons serve` refuses one.
- Keep the data directory private (mode 0700) and out of synced folders
  (iCloud Drive, Desktop, Documents, external volumes); the service refuses
  those.
- Secrets live in the login keychain, never in files or command arguments.
  Pairing codes and passphrases are read from standard input or a browser.
- Uninstall: `brew services stop jevons && brew uninstall jevons`. Data and
  keychain items stay until the person removes them.
