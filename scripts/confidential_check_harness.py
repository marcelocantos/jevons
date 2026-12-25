# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Runs scripts/confidential-check as an account whose home is a scratch directory. Tests only.

    python3 -I confidential_check_harness.py HOME CHECK [the check's own arguments]

The check takes the account's home from the password database, never from HOME, and finds the term
list, the Jevons service's binary and its LaunchAgent (and so which service is asked) from that. It
has no flag, variable or file that points it anywhere else, so a test cannot give it a home of its
own from outside. This gives it one from inside: it replaces the password database's answer in this
process and then runs the check's file unchanged. Nothing that guards a push runs the check this
way; whoever can run this can as well not run the check.
"""

import pwd
import runpy
import sys
import types


def main():
    if len(sys.argv) < 3:
        sys.exit(__doc__)
    home, check = sys.argv[1:3]
    pwd.getpwuid = lambda uid: types.SimpleNamespace(pw_dir=home)
    sys.argv = [check, *sys.argv[3:]]
    runpy.run_path(check, run_name="__main__")


if __name__ == "__main__":
    main()
