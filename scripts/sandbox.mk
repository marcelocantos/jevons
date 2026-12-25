# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

# $(SANDBOX) goes before every command in a recipe that runs a test: it can then write only its own
# temporary folder, this checkout and the build caches (scripts/sandbox.py). Inside the gate, whose
# steps are in the sandbox already, it runs the command as it is. gate_test.py fails a recipe that
# runs a test without it. Included by the three Makefiles.
SANDBOX := uv run --no-project python -B $(abspath $(dir $(lastword $(MAKEFILE_LIST)))/sandbox.py) \
	--root $(abspath $(dir $(lastword $(MAKEFILE_LIST)))/..) --
