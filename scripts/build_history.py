# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Freeze ancestry for trial topics in the service, including both sides of merges."""

import subprocess

# Keep the linker argument bounded. At the boundary we know nothing about
# older parents, so crossing it can never make a trial visible.
history = subprocess.check_output([
    "git", "log", "--topo-order", "-1024", "--format=%x00%H %P", "--root",
    "-m", "--name-only", "--no-renames", "--no-show-signature", "HEAD",
])
commits = {}
for entry in history.split(b"\0")[1:]:
    header, *paths = entry.splitlines()
    rev, *parents = header.decode("ascii").split()
    # A merge can have one entry per parent. Native changes take precedence.
    kinds = [commits.get(rev, ("service",))[0]]
    for path in paths:
        if path.startswith((b"android/", b"ios/")):
            kinds.append("app")
        elif path.startswith((b"internal/padmod/", b"applets/")):
            kinds.append("bundle")
    commits[rev] = (min(kinds), *parents)

print(";".join(",".join((rev, *info)) for rev, info in commits.items()))
