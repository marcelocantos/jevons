# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

# Release targets, kept out of the Makefile so that importing a later
# jevons/live head (which edits the Makefile often) does not conflict with them. Run them
# as `make -f release.mk TARGET`; scripts/release-package.sh is what /release
# calls.

# A release is cut from master, which carries each jevons/live head as one
# import commit (see docs/release.md). The
# package is the jevons binary for Apple silicon and its licence notices;
# tapper.yaml turns it into the formula and its brew service.

# VERSION is the release without a leading v, as the /release skill passes it.
# The tree must be clean: the binary records its commit and reports it.
.PHONY: release-dist
release-dist:
	@test -n "$(VERSION)" || { echo "set VERSION, e.g. VERSION=0.20.0" >&2; exit 2; }
	@test -z "$$(git status --porcelain)" || { echo "release-dist needs a clean tree" >&2; exit 2; }
	@test "$$(go env GOOS)/$$(go env GOARCH)" = darwin/arm64 || { echo "release-dist builds on an Apple silicon Mac" >&2; exit 2; }
	@history=$$(uv run --no-project scripts/build_history.py) && \
	cd internal && GOWORK=off CGO_ENABLED=1 go build -trimpath \
		-ldflags "-X main.version=$(VERSION) -X github.com/marcelocantos/jevons/internal/service.buildHistory=$$history" \
		-o ../build/release/jevons ./cmd/jevons
	@test "$$(build/release/jevons version | cut -d' ' -f2)" = "$(VERSION)"
	GOWORK=off python3 -B scripts/third_party_notices.py build/release/jevons > build/release/THIRD_PARTY_NOTICES
	@mkdir -p dist
	tar --uid 0 --gid 0 --uname root --gname wheel --no-xattrs --no-mac-metadata -C build/release -czf dist/jevons-$(VERSION)-darwin-arm64.tar.gz jevons THIRD_PARTY_NOTICES
	@shasum -a 256 dist/jevons-$(VERSION)-darwin-arm64.tar.gz

# The checks that must hold before a release, in seconds rather than the gate's
# minutes: the packaged commands, the formula lint, and the confidential-name scan
# when JEVONS_EXCLUDE is set.
.PHONY: release-check
release-check:
	cd internal && GOWORK=off go vet ./cmd/jevons && GOWORK=off go test -count=1 ./cmd/jevons
	python3 ~/.claude/skills/release/check-formula.py .
	@if [ -n "$$JEVONS_EXCLUDE" ]; then python3 -B scripts/check.py source; else echo "JEVONS_EXCLUDE unset: confidential-name scan skipped"; fi

# The release's full gate: jevons/live's own `make gate` (every step runs; see
# scripts/gate.py) on a clean commit. Only when it passes, and the commit is
# still HEAD, is the attestation the pre-push hook reads written for that tree.
# The profile names this gate; the old daemon's hook knows only its own two
# profiles (jevons-fast-v1, jevons-full-v1) until it is taught this one.
.PHONY: release-gate
release-gate:
	@test -z "$$(git status --porcelain)" || { echo "release-gate needs a clean tree" >&2; exit 2; }
	@commit=$$(git rev-parse HEAD) && tree=$$(git rev-parse 'HEAD^{tree}') && \
	echo "release-gate: commit $$commit tree $$tree" && \
	$(MAKE) gate && \
	test "$$(git rev-parse HEAD)" = "$$commit" && test -z "$$(git status --porcelain)" && \
	att="$$(git rev-parse --git-dir)/gate-attestation" && \
	printf 'tree=%s\ncommit=%s\ndirty=0\nat=%s\nprofile=jevons-standalone-v1\ngate=make-gate\n' \
		"$$tree" "$$commit" "$$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$$att.tmp" && mv "$$att.tmp" "$$att" && \
	echo "release-gate: GREEN, attested tree $$tree in $$att"
