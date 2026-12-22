#!/bin/bash
# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
#
# Build the release tarball for /release: scripts/release-package.sh 0.20.0
# The work is in release.mk, kept out of the Makefile (see its header).
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $# -eq 1 ]] || { echo "usage: $0 VERSION (without a leading v)" >&2; exit 2; }
exec make -f release.mk release-dist VERSION="$1"
