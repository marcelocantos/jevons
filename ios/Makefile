# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

BUILD := $(abspath ../build/apple)
XCODE := xcodebuild -quiet -project Jevons.xcodeproj -scheme Jevons -configuration Debug JEVONS_APP_COMMIT=$(shell git rev-parse HEAD) JEVONS_ORIGIN="$${JEVONS_ORIGIN}" JEVONS_TEAM_ID="$${JEVONS_TEAM_ID}"
MAC := $(XCODE) -destination 'platform=macOS,variant=Mac Catalyst'
PRODUCT := Build/Products/Debug-maccatalyst/Jevons.app
LAB := $(BUILD)/lab
LAB_APP := $(LAB)/$(PRODUCT)
LAB_ID := com.canticode.jevons.maclab
SHOTS ?=
LAB_FLAGS ?=

.DEFAULT_GOAL := build
include ../scripts/sandbox.mk
include ../scripts/sqlpipe_host.mk
.PHONY: build lab lab-app voice-lab reader-lab secret-keys-lab device simulator sim-lab project origin team test
# A signed build needs your Apple team id in JEVONS_TEAM_ID; it is not kept in the repository.
team:
	@test -n "$${JEVONS_TEAM_ID}" || { echo "set JEVONS_TEAM_ID to your Apple Developer team id to sign" >&2; exit 1; }
origin:
	@uv run --no-project ../scripts/check.py origin

build: origin team
	$(MAC) -derivedDataPath '$(BUILD)/mac' build
	codesign --verify --strict --deep '$(BUILD)/mac/$(PRODUCT)'
	test ! -e '$(BUILD)/mac/$(PRODUCT)/Contents/Frameworks/MacInput.dylib'
	test -f '$(BUILD)/mac/$(PRODUCT)/Contents/Resources/AppIcon.icns'
	test "$$(plutil -extract CFBundleIdentifier raw '$(BUILD)/mac/$(PRODUCT)/Contents/Info.plist')" = com.canticode.jevons

device: origin team
	$(XCODE) -destination 'generic/platform=iOS' -derivedDataPath '$(BUILD)/device' build

simulator: origin
	$(XCODE) -destination 'generic/platform=iOS Simulator' -derivedDataPath '$(BUILD)/simulator' build

# The app for a simulator lab: it reaches only a loopback service, on the port LAB_PORT names. Signed
# with no identity, which the simulator's keychain asks for before it keeps the app's token.
sim-lab:
	$(XCODE) -destination 'generic/platform=iOS Simulator' -derivedDataPath '$(BUILD)/simlab' \
		'SWIFT_ACTIVE_COMPILATION_CONDITIONS=$$(inherited) JEVONS_SIM_LAB' \
		JEVONS_BUNDLE_ID=com.canticode.jevons.simlab CODE_SIGN_IDENTITY=- CODE_SIGN_STYLE=Manual DEVELOPMENT_TEAM= PROVISIONING_PROFILE_SPECIFIER= build

project:
	xcodegen generate

# The provider allow-list against hostile addresses; it is Foundation alone, so no app is needed.
# Every unit runs, whatever fails (one failing check never hides the others), then the target
# fails naming each one. A unit is name:source:tests-folder, with a trailing :q to drop its stderr.
UNITS := provider-address:Device/ProviderAddress.swift:ProviderAddress \
	bundle-follow:Pad/BundleFollow.swift:BundleFollow \
	follow-bottom:Pad/FollowBottom.swift:FollowBottom \
	pan-tracker:Pad/PanTracker.swift:PanTracker \
	link-hit:Pad/LinkHit.swift:LinkHit \
	first-speech:Device/FirstSpeech.swift:FirstSpeech \
	host-log:Device/HostLog.swift:HostLog:q \
	state-holds:Pad/StateHolds.swift:StateHolds \
	secret-answer:Pad/SecretAnswer.swift:SecretAnswer \
	pairing:Pad/Pairing.swift:Pairing \
	module-leftovers:Device/ModuleLeftovers.swift:ModuleLeftovers \
	step-up:Pad/StepUpChallenge.swift:StepUp \
	field-commands:Pad/FieldCommands.swift:FieldCommands \
	secret-shots:Pad/SecretShots.swift:SecretShots \
	wake-hint:Device/WakeHint.swift:WakeHint \
	loudness:Device/Loudness.swift:Loudness \
	aps-environment:Device/ApsEnvironment.swift:ApsEnvironment

test:
	@mkdir -p '$(BUILD)'; failed=; \
	$(MAKE) voice-recovery-test || failed="$$failed voice-recovery-test"; \
	$(MAKE) simlab-symbols || failed="$$failed simlab-symbols"; \
	$(MAKE) vm-test || failed="$$failed vm-test"; \
	$(MAKE) location-reader-test || failed="$$failed location-reader-test"; \
	$(MAKE) replica-test || failed="$$failed replica-test"; \
	for unit in $(UNITS); do \
		name=$${unit%%:*}; rest=$${unit#*:}; source=$${rest%%:*}; rest=$${rest#*:}; dir=$${rest%%:*}; quiet=; \
		case "$$rest" in *:q) quiet=1;; esac; \
		echo "== ios $$name"; \
		xcrun swiftc -o "$(BUILD)/$$name-test" "Jevons/$$source" "tests/$$dir/main.swift" || { failed="$$failed $$name"; continue; }; \
		if [ -n "$$quiet" ]; then $(SANDBOX) "$(BUILD)/$$name-test" 2>/dev/null; else $(SANDBOX) "$(BUILD)/$$name-test"; fi || failed="$$failed $$name"; \
	done; \
	if [ -n "$$failed" ]; then echo "ios test FAILED:$$failed" >&2; exit 1; fi

.PHONY: voice-recovery-test
voice-recovery-test:
	mkdir -p '$(BUILD)'
	xcrun swiftc -parse-as-library Jevons/Device/FirstSpeech.swift Jevons/Device/WaitingStream.swift tests/RecoveringStream.swift -o '$(BUILD)/voice-recovery-test'
	$(SANDBOX) '$(BUILD)/voice-recovery-test'

.PHONY: location-reader-test
location-reader-test:
	mkdir -p '$(BUILD)/location-reader'
	javac -d '$(BUILD)/location-reader' ../android/app/src/main/java/com/canticode/jevons/LiveLocSeal.java tests/LocationReader/ReaderFixture.java
	xcrun swiftc Jevons/Pad/LocationReader.swift tests/LocationReader/main.swift -o '$(BUILD)/location-reader-test'
	$(SANDBOX) '$(BUILD)/location-reader-test' '$(BUILD)/location-reader'

# The pad's sync code over the sqlpipe the app carries, whose calls fail on demand (scripts/sqlpipe_host.mk).
.PHONY: replica-test
replica-test: $(SQLPIPE_LIB)
	xcrun swiftc -swift-version 5 -I $(CSQLPIPE)/include -import-objc-header tests/Replica/bridge.h \
		Jevons/Pad/PadReplica.swift Jevons/Pad/DeviceSync.swift Jevons/Pad/BundleFollow.swift Jevons/Device/HostLog.swift \
		tests/Replica/main.swift $(SQLPIPE_LIB) -lc++ -o '$(BUILD)/replica-test'
	$(SANDBOX) '$(BUILD)/replica-test' 2>/dev/null

# Compile both targets with the flag deliberately set. The positive control
# keeps a tool failure or an empty symbol search from proving exclusion.
.PHONY: simlab-symbols
simlab-symbols:
	mkdir -p '$(BUILD)'
	xcrun --sdk iphoneos swiftc -sdk "$$(xcrun --sdk iphoneos --show-sdk-path)" -target arm64-apple-ios17.0 -D JEVONS_SIM_LAB -c Jevons/SimLab.swift -o '$(BUILD)/device-lab.o'
	xcrun --sdk iphonesimulator swiftc -sdk "$$(xcrun --sdk iphonesimulator --show-sdk-path)" -target arm64-apple-ios17.0-simulator -D JEVONS_SIM_LAB -c Jevons/SimLab.swift -o '$(BUILD)/simulator-lab.o'
	xcrun nm '$(BUILD)/device-lab.o' > '$(BUILD)/device-lab.symbols'
	xcrun nm '$(BUILD)/simulator-lab.o' > '$(BUILD)/simulator-lab.symbols'
	grep -q SimLab '$(BUILD)/simulator-lab.symbols'
	! grep -q SimLab '$(BUILD)/device-lab.symbols'

lab: lab-app
	uv run --no-project lab.py '$(LAB_APP)' '$(SHOTS)' $(LAB_FLAGS)

# The iOS host's direct voice link against the real providers (lab_voice.py). Never the Mac's
# microphone or speakers: the lab build stands in for both, and the journey checks the log.
voice-lab: lab-app
	uv run --no-project lab_voice.py '$(LAB_APP)' '$(SHOTS)'

# A reaction's place and a scrolled-up reader's, at an iPad's width (lab_reader.py). No sound.
reader-lab: lab-app
	uv run --no-project lab_reader.py '$(LAB_APP)' '$(SHOTS)'

# Real keys at a secret card: the keyboard stays in the card (secret_keys_lab.py). No window in front, no sound.
secret-keys-lab: lab-app
	uv run --no-project secret_keys_lab.py '$(LAB_APP)'

lab-app: team
	$(MAKE) -C .. build
	mkdir -p '$(LAB_APP)/Contents/Frameworks'
	xcrun swiftc -emit-library MacInput.swift -o '$(LAB_APP)/Contents/Frameworks/MacInput.dylib'
	codesign --force --sign 'Developer ID Application' --timestamp=none '$(LAB_APP)/Contents/Frameworks/MacInput.dylib'
	plutil -remove CFBundleURLTypes -o '$(LAB)/JevonsLab.plist' Jevons/Info.plist
	plutil -replace CFBundleDisplayName -string 'Jevons Lab' '$(LAB)/JevonsLab.plist'
	plutil -replace CFBundleName -string JevonsLab '$(LAB)/JevonsLab.plist'
	$(MAC) -derivedDataPath '$(LAB)' INFOPLIST_FILE='$(LAB)/JevonsLab.plist' \
		PRODUCT_BUNDLE_IDENTIFIER=$(LAB_ID) 'SWIFT_ACTIVE_COMPILATION_CONDITIONS=$$(inherited) JEVONS_MAC_LAB' build
	test "$$(plutil -extract CFBundleIdentifier raw '$(LAB_APP)/Contents/Info.plist')" = $(LAB_ID)
	codesign --verify --strict --deep '$(LAB_APP)'

# Native test only. No application, device, signing or system services.
LUAU := ../vendor/github.com/luau-lang/luau
VM_BUILD := $(BUILD)/luau
.PHONY: vm-test
vm-test:
	cmake -S $(LUAU) -B $(VM_BUILD) -DLUAU_BUILD_CLI=OFF -DLUAU_BUILD_TESTS=OFF
	cmake --build $(VM_BUILD) -j4 --target Luau.Compiler Luau.VM
	xcrun clang++ -std=c++17 -fobjc-arc -Wno-nullability-completeness -framework Foundation $(foreach p,Common Compiler VM Ast Bytecode,-I$(LUAU)/$(p)/include) \
		-DAPPLET_CASES='"$(abspath ../internal/webpad/luau/applet_vm_cases.luau)"' tests/VM.mm $(VM_BUILD)/libLuau.*.a -o $(BUILD)/vm-test
	$(SANDBOX) $(BUILD)/vm-test

.PHONY: bundle-device
bundle-device:
	$(XCODE) -destination 'generic/platform=iOS' -derivedDataPath '$(BUILD)/bundle-device' CODE_SIGNING_ALLOWED=NO CODE_SIGN_IDENTITY= build
