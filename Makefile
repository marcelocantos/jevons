# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

.PHONY: test-ui
LUAU := vendor/github.com/luau-lang/luau
PARTS := Common Ast Bytecode Compiler VM
UI := internal/webpad
SOURCES := $(UI)/luau/bridge.cpp $(foreach p,$(PARTS),$(wildcard $(LUAU)/$(p)/src/*.cpp))
CXXFLAGS := -std=c++17 -O2 -DNDEBUG -w -fwasm-exceptions $(foreach p,$(PARTS),-I$(LUAU)/$(p)/include -I$(LUAU)/$(p)/src)
OBJECTS := $(addprefix build/vm/,$(addsuffix .o,$(SOURCES)))

build/vm/%.cpp.o: %.cpp
	@mkdir -p "$(@D)"
	@em++ $(CXXFLAGS) -MMD -MP -c "$<" -o "$@"

-include $(OBJECTS:.o=.d)

$(UI)/app/luau.js: $(OBJECTS)
	em++ -O2 -fwasm-exceptions -sMODULARIZE=1 -sEXPORT_ES6=1 -sEXPORT_NAME=createLuau \
		-sENVIRONMENT=node -sALLOW_MEMORY_GROWTH=1 -sFILESYSTEM=0 -sDYNAMIC_EXECUTION=0 \
		-sSTACK_SIZE=1048576 -sEXPORTED_FUNCTIONS=_malloc,_free \
		-sEXPORTED_RUNTIME_METHODS=UTF8ToString,stringToNewUTF8 -o $@ $(OBJECTS)

# Every file runs, whatever fails (scripts/gate.py); the run names each one that failed.
test-ui: $(UI)/app/luau.js
	@uv run --no-project python -B scripts/gate.py ui

.DEFAULT_GOAL := build
.PHONY: build test-service test-race gate
build:
	@history=$$(uv run --no-project scripts/build_history.py) && \
	cd internal && GOWORK=off go build -trimpath -ldflags "-X github.com/marcelocantos/jevons/internal/service.buildHistory=$$history" -o ../bin/jevons ./cmd/jevons

.PHONY: install-service
install-service: build
	uv run --no-project scripts/install_service.py

test-service:
	cd internal && GOWORK=off go test ./...

# The service answers devices from many goroutines at once (credentials,
# warm keys, the voice book), so its tests also run under the race
# detector. Keychain tests skip themselves unless JEVONS_KEYCHAIN_TESTS=1,
# which this target does not set.
test-race:
	cd internal && GOWORK=off go test -race -count=1 ./service

# The public host of a live location share and its page (relay/,
# docs/design/live-location.md). It needs only Node.
.PHONY: test-relay
test-relay:
	node --test relay/

# Live providers and a loopback-only Worker. This intentionally consumes tile quota.
.PHONY: test-relay-maps
test-relay-maps: build
	uv run --no-project --with playwright==1.64.1 python relay/maps_journey.py

SQLPIPE := vendor/github.com/marcelocantos/sqlpipe
.PHONY: deps check-source gate-hosts
deps:
	git submodule update --init -- $(LUAU) $(SQLPIPE)
	git -C $(SQLPIPE) sparse-checkout set --no-cone /go/sqlpipe/ /swift/ /Package.swift /LICENSE /NOTICE

# One failing check never hides the others. A make chain stops at its first
# failing step, so a red gate on one UI test left the rest of the gate unrun and
# its record useless as evidence of anything else. The chains below run every
# step, print each failure where it happened and close with `FAILED (n): a; b`
# (scripts/gate.py; scripts/gate_test.py holds that to account). Chains that
# are not run through here (a make recipe of several check lines, a make
# invocation of several check targets) say `-k` or loop for the same reason.
check-source:
	@uv run --no-project python -B scripts/gate.py check-source

# build, test-service, test-race, test-ui, test-relay, check-source, vet, the Python
# tests, Android and iOS.
gate:
	@uv run --no-project python -B scripts/gate.py gate

# Signed artifacts here are for inspection. Only the lab products may run.
gate-hosts:
	@uv run --no-project python -B scripts/gate.py gate-hosts

.PHONY: verify-clean
verify-clean:
	$(MAKE) deps
	$(MAKE) -j8 internal/webpad/app/luau.js
	$(MAKE) gate-hosts

# The app comes back to a working screen after Back, Home, process death and recreation (🎯T1457).
# Needs an emulator (never the owner's device) in ANDROID_SERIAL. RESUME_PORT is the port inside the
# emulator; the backend takes a free host port. `make android-resume-lab` runs it on a private
# emulator from scripts/lab_emulator.py.
RESUME_PORT ?= 17467
.PHONY: android-resume-journey
android-resume-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_resume_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT)

.PHONY: android-resume-lab
android-resume-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-resume-journey

# A topic alert is posted from the replica and taken down while the app is backgrounded,
# by an answer and by a snooze written from outside the app. Private emulator only.
TOPIC_ALERT_PORT ?= 17471
.PHONY: android-topic-alert-journey android-topic-alert-lab
android-topic-alert-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(TOPIC_ALERT_PORT)
	uv run --no-project scripts/android_topic_alert_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(TOPIC_ALERT_PORT)

android-topic-alert-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-topic-alert-journey

# A wiped device pairs when its Keystore is cold (🎯T1461): three first-time pairings, each with a
# Keystore made 600 ms slow, then a relaunch that must still be paired. Needs an emulator in
# ANDROID_SERIAL; `make android-cold-pairing-lab` runs it on a private one.
.PHONY: android-cold-pairing-journey android-cold-pairing-lab
android-cold-pairing-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_cold_pairing_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT)

android-cold-pairing-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-cold-pairing-journey

# Nothing of what the owner dictated is kept on the device, clips earlier builds saved go, and the
# words the recogniser doubted are still named. Needs an emulator (never the owner's device) in ANDROID_SERIAL;
# `make android-voice-memory-lab` runs it on a private one.
.PHONY: android-voice-memory-journey android-voice-memory-lab
android-voice-memory-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_voice_memory_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT) $(JOURNEY_FLAGS)

android-voice-memory-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-voice-memory-journey

# The owner's message is a row of the device's own database and lands once: turned away by T3 once,
# and killed the moment it is sent (docs/sqlpipe-model.md). Needs an emulator (never the owner's
# device) in ANDROID_SERIAL; `make android-send-lab` runs it on a private one.
.PHONY: android-send-journey android-send-lab
android-send-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_send_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT)

android-send-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-send-journey

# Pick a topic, restart the app and answer a question on a private emulator.
.PHONY: android-topics-journey android-topics-lab
android-topics-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project python -B scripts/android_topics_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT)

android-topics-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-topics-journey

# A tap while the composer cannot take input is typed into that same field once it can,
# and nothing is sent (🎯T1477). Private emulator only. EARLY_TAP_PORT is the port inside
# the emulator; the lab backend takes a free host port.
EARLY_TAP_PORT ?= 17473
.PHONY: android-early-tap-journey android-early-tap-lab
android-early-tap-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	evidence="$${EARLY_TAP_EVIDENCE:-$$(scratch-root)/jevons-early-tap-$$(date +%Y%m%d%H%M%S)}"; \
	mkdir -p "$$evidence" && \
	uv run --no-project python -B scripts/android_early_tap.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(EARLY_TAP_PORT) \
		--evidence "$$evidence" && \
	echo "early-tap evidence $$evidence"

android-early-tap-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-early-tap-journey

# The owner's words through every interruption: Send cut off by the app's own time limit, a new bundle,
# a kill with another conversation found, the app put away while it looks, and pairing again (🎯T1477).
# Same isolated origin, two version codes, one adb bootstrap.
.PHONY: android-update-build
android-update-build:
	cd internal && GOMAXPROCS=3 GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17523 ORG_GRADLE_PROJECT_labPredecessor=true
	cp android/app/build-lab/outputs/apk/debug/app-debug.apk bin/previous-lab.apk
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17523

# Private emulator only. android-composer-lab runs the early tap and the send journey on it too.
.PHONY: android-composer-journey android-composer-lab
android-composer-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	uv run --no-project python -B scripts/android_composer_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(EARLY_TAP_PORT) $(JOURNEY_FLAGS)

android-composer-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) -k RESUME_PORT=$(EARLY_TAP_PORT) \
		android-early-tap-journey android-composer-journey android-send-journey

# Three replies that land together are each said aloud, oldest first, with a topic card up, and each
# reply's row in reply_voice says so. Private emulator only (no audio leaves it).
.PHONY: android-reply-queue-journey android-reply-queue-lab
android-reply-queue-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	uv run --no-project scripts/android_reply_queue_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(EARLY_TAP_PORT) $(JOURNEY_FLAGS)

android-reply-queue-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-reply-queue-journey

# Platform facts and events reach Luau under the platform's own names (🎯T1483): charging by plug
# type, the screen, the fold, Bluetooth facts, and the wake lock let go on reload. Private emulator
# only; the lab backend takes a free host port.
HOST_EVENTS_PORT ?= 17475
.PHONY: android-host-events-journey android-host-events-lab
android-host-events-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(HOST_EVENTS_PORT)
	uv run --no-project python -B scripts/android_host_events_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(HOST_EVENTS_PORT)

android-host-events-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-host-events-journey

# A long press on a reply and a tap on 👍 puts 👍 on it, the device holds the row, and the pad's
# log says what the tap did (🎯T1458). Private emulator only.
REACTIONS_PORT ?= 17477
.PHONY: android-reactions-journey android-reactions-lab
android-reactions-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(REACTIONS_PORT)
	uv run --no-project python -B scripts/android_reactions_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(REACTIONS_PORT) \
		--out "$${REACTIONS_EVIDENCE:-$$(scratch-root)/jevons-reactions-$$(date +%Y%m%d%H%M%S)}"

android-reactions-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-reactions-journey

# An idle pad does nothing: a minute in front and a minute behind cost the host a handful of
# updates, not two a second (scripts/android_idle_journey.py). IDLE_COMPARE names an older lab
# backend binary to measure first, for a before and after. Private emulator only.
IDLE_PORT ?= 17479
.PHONY: android-idle-journey android-idle-lab
android-idle-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(IDLE_PORT)
	uv run --no-project python -B scripts/android_idle_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(IDLE_PORT) \
		$(if $(IDLE_COMPARE),--compare "$(IDLE_COMPARE)")

android-idle-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-idle-journey

# Run in cv's lab pool. The S24 is reserved by the journey. The local
# sender acknowledges only a synthetic fix read back from the lab relay.
.PHONY: android-hub-journey
android-hub-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17480
	uv run --no-project python -B scripts/android_hub_journey.py

# An agent's live-location request asks the owner for location access, on a private emulator with no
# permission granted from outside (docs/design/live-location.md).
.PHONY: android-location-permission-journey android-location-permission-lab
android-location-permission-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17481
	uv run --no-project python -B scripts/android_location_permission_journey.py

android-location-permission-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-location-permission-journey

# A live share with the screen locked keeps to its send rule through a real five-minute rest, on a
# private emulator (docs/design/live-location.md, "Rate and battery").
.PHONY: android-location-rate-journey android-location-rate-lab
android-location-rate-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17484
	uv run --no-project python -B scripts/android_location_rate_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17484 --pin

android-location-rate-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-location-rate-journey

# The one icon beside the heading for whatever is active (a location share, an applet), folded and
# open, light and dark, with a stand-in for Signal, on a private silent emulator.
.PHONY: android-active-journey android-active-lab
android-active-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17483
	uv run --no-project python -B scripts/android_active_journey.py

android-active-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-active-journey

# "Share my live location with my wife", typed on the phone: it starts with nothing to tap, the
# stand-in for Signal is asked for her and no one else, Stop and a refusal end the link, a Mac
# request for her starts nothing, on a
# private silent emulator.
.PHONY: android-wife-location-journey android-wife-location-lab
android-wife-location-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17485
	uv run --no-project python -B scripts/android_wife_location_journey.py

android-wife-location-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-wife-location-journey

# "Tell my wife when I'm 5 minutes from home", typed on the phone, then an invented drive on the
# emulator's GPS: the stand-in for Signal is told to send once, at about five minutes, on a
# private silent emulator.
.PHONY: android-near-home-journey android-near-home-lab
android-near-home-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17496
	uv run --no-project python -B scripts/android_near_home_journey.py

android-near-home-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-near-home-journey

# The app's data is wiped while T3 is away and the service restarts: the owner's words and settings
# come back when it pairs again (docs/sqlpipe-model.md, "What a device says is ephemeral").
# Private emulator only.
WIPED_SHOTS ?=
.PHONY: android-wiped-journey android-wiped-lab
android-wiped-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17513
	uv run --no-project python -B scripts/android_wiped_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17513 $(if $(WIPED_SHOTS),--shots "$(WIPED_SHOTS)")

android-wiped-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-wiped-journey

# While a live share runs, uploads that fail raise the icon's warning with the reason (offline, or the
# server not answering) after a minute, and not for a short break; it clears when uploads resume.
# Private emulator only.
.PHONY: android-upload-journey android-upload-lab
android-upload-journey:
	cd internal && GOWORK=off go test -c -o ../bin/hub-lab ./service
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17511
	uv run --no-project python -B scripts/android_upload_journey.py

android-upload-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-upload-journey

# The chat follows the window's insets: light/dark, font and display size, rotation, fold and a
# different window size leave the message box on screen with its draft, focus and keyboard.
# Private emulator only.
LAYOUT_PORT ?= 17509
.PHONY: android-layout-journey android-layout-lab
android-layout-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(LAYOUT_PORT)
	@status=0; for run in "--start open" "--start folded" "--only scroll"; do \
		uv run --no-project python -B scripts/android_layout_journey.py $$run \
			--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(LAYOUT_PORT) $(JOURNEY_FLAGS) || status=1; \
	done; exit $$status

android-layout-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-layout-journey

# "Hey Jevons" starts a turn with the app in front, behind and the screen off
# (scripts/android_wake_journey.py). It needs the device's own recogniser, so ANDROID_SERIAL is a
# lab device reserved with spyder, never the owner's. No sound is made: the lab build's
# microphone is a file.
WAKE_PORT ?= 17489
.PHONY: android-wake-journey
android-wake-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(WAKE_PORT)
	uv run --no-project python -B scripts/android_wake_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(WAKE_PORT) \
		$(if $(WAKE_ONLY),--only "$(WAKE_ONLY)")

# "Hey Jevons" in your voice, from the first take to the counts, and the check in use
# (scripts/android_teach_journey.py). A private emulator or a lab device reserved with spyder,
# never the owner's, and no sound is made. About ten minutes at the speed of speech;
# TEACH_TAKES=4 records eight per positive line and four per near-miss for a quick pass.
TEACH_PORT ?= 17494
.PHONY: android-teach-journey
android-teach-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(TEACH_PORT)
	uv run --no-project --with uiautomator2==3.14.1 python -B scripts/android_teach_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(TEACH_PORT) \
		$(if $(TEACH_TAKES),--takes "$(TEACH_TAKES)")

# A reaction never moves the conversation: at the end it stays at the end, scrolled up the
# answer being read keeps its place (scripts/android_reaction_scroll_journey.py). Private
# emulator only.
REACTION_SCROLL_PORT ?= 17481
.PHONY: android-reaction-scroll-journey android-reaction-scroll-lab
android-reaction-scroll-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(REACTION_SCROLL_PORT)
	uv run --no-project python -B scripts/android_reaction_scroll_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(REACTION_SCROLL_PORT) \
		$(if $(REACTION_SCROLL_COMPARE),--compare "$(REACTION_SCROLL_COMPARE)")

android-reaction-scroll-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-reaction-scroll-journey

# One tap puts an inverter's Wi-Fi module on the home network and the screen says so, against a
# stand-in module on the Mac (scripts/android_inverter_wifi_journey.py). Private emulator only.
INVERTER_WIFI_PORT ?= 17483
.PHONY: android-inverter-wifi-journey android-inverter-wifi-lab
android-inverter-wifi-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(INVERTER_WIFI_PORT)
	uv run --no-project python -B scripts/android_inverter_wifi_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(INVERTER_WIFI_PORT)

android-inverter-wifi-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-inverter-wifi-journey

# Replace the one-draft Android APK with this one, keeping its data and pairing.
.PHONY: android-composer-upgrade-lab
android-composer-upgrade-lab: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:17469
	uv run --no-project scripts/lab_emulator.py -- uv run --no-project python -B scripts/android_composer_upgrade.py $(JOURNEY_FLAGS)

# The app and the service upgraded in either order and rolled back, in place, against an older
# checkout (OLD), for a change to what the two say to each other (scripts/upgrade_journey.py).
# A private emulator, and a simulator made for the run.
.PHONY: android-upgrade-lab ios-upgrade-lab
android-upgrade-lab: build
	$(MAKE) -C $(OLD) build
	$(MAKE) -C $(OLD)/android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	uv run --no-project scripts/lab_emulator.py -- uv run --no-project python -B scripts/upgrade_journey.py android \
		--old $(OLD) --port $(EARLY_TAP_PORT) $(JOURNEY_FLAGS)

ios-upgrade-lab: build
	$(MAKE) -C $(OLD) build
	$(MAKE) -C $(OLD)/ios sim-lab
	$(MAKE) -C ios sim-lab
	uv run --no-project python -B scripts/upgrade_journey.py ios --old $(OLD) $(JOURNEY_FLAGS)

# The service's own databases, kept: an older build, this one and the older one again open the same
# files, each killed with an exchange cut off (historylab_test.go). upgrade_journey.py starts each
# version on an empty lab home, so it says nothing of the history. No device; about a minute, most of
# it the two builds. The older checkout is only read: the small service is laid over it.
HISTORY := $(CURDIR)/build/history
.PHONY: service-history-lab
service-history-lab:
	@test -d "$(OLD)/internal/service" || { echo "OLD names an older checkout, with its submodules" >&2; exit 1; }
	@mkdir -p '$(HISTORY)'
	@printf '{"Replace":{"%s":"%s"}}' "$(abspath $(OLD))/internal/cmd/historylab/main.go" \
		"$(CURDIR)/internal/cmd/historylab/main.go" > '$(HISTORY)/overlay.json'
	cd "$(OLD)/internal" && GOWORK=off go build -trimpath -overlay '$(HISTORY)/overlay.json' -o '$(HISTORY)/old' ./cmd/historylab
	cd internal && GOWORK=off go build -trimpath -o '$(HISTORY)/new' ./cmd/historylab
	cd internal && GOWORK=off JEVONS_HISTORY_LAB='$(HISTORY)' JEVONS_HISTORY_OLD="$(abspath $(OLD))" \
		go test ./service -count=1 -run '^TestServiceHistorySurvivesAnUpgradeAndADowngrade$$' -v

# The same words on iOS, with the focus the host gives, on a simulator made for the run.
.PHONY: ios-composer-lab
ios-composer-lab: build
	$(MAKE) -C ios sim-lab
	uv run --no-project python -B scripts/ios_composer_journey.py \
		--app build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app $(JOURNEY_FLAGS)

# An attached picture is cropped on an iPad simulator this run makes, and the agent is sent that part alone.
.PHONY: ios-crop-lab
ios-crop-lab: build
	$(MAKE) -C ios sim-lab
	uv run --no-project --with pillow python -B scripts/ios_crop_journey.py \
		--app build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app --shots "$(CROP_SHOTS)"

# Dictation and spoken replies go straight to Soniox and Google from the device, fall back to the
# relay visibly, and leave no provider key in logcat, the app's files or the lab (owner,
# 2026-12-14). Uses the real keys from the login keychain: a few cents of provider use a run, so it
# is not part of the gate. Needs an emulator in ANDROID_SERIAL; `make android-voice-direct-lab` runs
# it on a private one.
.PHONY: android-voice-direct-journey android-voice-direct-lab
android-voice-direct-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_voice_direct_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT) $(JOURNEY_FLAGS)

# What the recogniser's context is worth, against Soniox itself: hard names rendered by `say -o`
# (never played), word error and names heard right under three briefs (recognition_live_test.go).
# Costs about three minutes of real-time recognition. REPORT names a file for the table.
REPORT ?=
.PHONY: recognition-measure
recognition-measure:
	cd internal && GOWORK=off JEVONS_LIVE_RECOGNITION=1 JEVONS_LIVE_RECOGNITION_REPORT='$(REPORT)' \
		go test ./service -count=1 -run '^TestLiveRecognitionContext$$' -v -timeout 15m

# Whether the hosted recogniser writes down the ticks that count a hands-free pause (voice.luau,
# COUNT_HZ): speech rendered by `say -o` with the ticks mixed in, against Soniox itself
# (countdown_live_test.go). Run it after changing the tick, with JEVONS_KEYCHAIN_TESTS=1 set by
# whoever runs it: it reads the Soniox key. About a minute of recognition.
.PHONY: countdown-measure
countdown-measure:
	cd internal && GOWORK=off JEVONS_LIVE_COUNTDOWN=1 \
		go test ./service -count=1 -run '^TestLiveCountdownTicksAreNotWords$$' -v -timeout 10m

# At an iPad's width on a conversation longer than the pad shows: a reaction sits on its reply and
# moves nothing, and a reader who has scrolled up keeps their message in place as replies arrive.
.PHONY: ios-reader-lab
ios-reader-lab:
	$(MAKE) -C ios reader-lab

# The iOS host's direct voice link in the signed Catalyst lab, with the real providers: reports
# arrive, holds settle, no key left behind. Never the Mac's microphone or speakers (ios/lab_voice.py).
.PHONY: ios-voice-direct-lab
ios-voice-direct-lab:
	$(MAKE) -C ios voice-lab

android-voice-direct-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-voice-direct-journey

# Hands-free sends nothing until someone speaks, then all of it (🎯T1519): injected sound, and a
# recogniser of the lab's own that keeps what it is sent. No key, no microphone, no sound.
HANDSFREE_PORT ?= 17481
.PHONY: android-handsfree-quiet-journey android-handsfree-quiet-lab ios-handsfree-quiet-lab
android-handsfree-quiet-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(HANDSFREE_PORT)
	uv run --no-project python -B scripts/handsfree_quiet_journey.py --platform android --serial "$(ANDROID_SERIAL)" \
		--app android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(HANDSFREE_PORT) $(JOURNEY_FLAGS)
android-handsfree-quiet-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-handsfree-quiet-journey
ios-handsfree-quiet-lab: build
	$(MAKE) -C ios sim-lab
	uv run --no-project python -B scripts/handsfree_quiet_journey.py --platform ios \
		--app build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app $(JOURNEY_FLAGS)

# Render the live plan limits, a changed reading and an outage on a
# private emulator. Pass --out in JOURNEY_FLAGS for the screenshots.
.PHONY: android-usage-limits-journey android-usage-limits-lab
android-usage-limits-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/usage_limits_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT) $(JOURNEY_FLAGS)

android-usage-limits-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-usage-limits-journey

# The Mac's status widget (loadmon 🎯T99) over this Mac's Loadmon, read only.
MACHINE_PORT ?= 17474
.PHONY: android-machine-journey android-machine-lab
android-machine-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(MACHINE_PORT)
	uv run --no-project scripts/machine_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(MACHINE_PORT) $(JOURNEY_FLAGS)

android-machine-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-machine-journey

# The keyboard stays up on the message box while the bar's widgets take new readings
# (2026-12-19), over this Mac's Loadmon, read only. Private emulator only.
KEYBOARD_PORT ?= 17476
.PHONY: android-keyboard-journey android-keyboard-lab
android-keyboard-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(KEYBOARD_PORT)
	uv run --no-project scripts/android_keyboard_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(KEYBOARD_PORT) $(JOURNEY_FLAGS)

android-keyboard-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-keyboard-journey

# An image from the attach row stays on the message. Private emulator only.
ATTACH_PORT ?= 17473
.PHONY: android-attach-journey android-attach-lab
android-attach-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(ATTACH_PORT)
	uv run --no-project scripts/android_attach_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(ATTACH_PORT)

android-attach-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-attach-journey

# An attached picture is cropped, and the agent is sent that part alone. Private emulator only.
CROP_PORT ?= 17871
CROP_SHOTS ?=
.PHONY: android-crop-journey android-crop-lab
android-crop-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(CROP_PORT)
	uv run --no-project --with pillow scripts/android_crop_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(CROP_PORT) --shots "$(CROP_SHOTS)"

android-crop-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-crop-journey

# A background pad takes a bundle published while it is away (🎯T1478).
# Android: private emulator, no audio. iOS: a simulator this run creates and deletes.
BUNDLE_PORT ?= 17469
.PHONY: android-bundle-state-journey android-bundle-state-lab ios-bundle-state-lab
android-bundle-state-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(BUNDLE_PORT)
	uv run --no-project scripts/bundle_state_journey.py android --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(BUNDLE_PORT)

android-bundle-state-lab: build
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) -o build android-bundle-state-journey

ios-bundle-state-lab: build
	uv run --no-project scripts/bundle_state_journey.py ios

# Run once in cv's lab pool. The ordinary gate can run in parallel. The two
# fresh OS boots compete for the host CPU: running both labs together twice
# missed Android's deadline (cv 4616 and 4625, restore exceeded 250 ms).
# Android alone took 55 s (4622). Keep both time limits and the same journeys.
.PHONY: bundle-state-gate
.PHONY: bundle-device-android bundle-device-ios
bundle-device-android:
	JEVONS_ORIGIN=https://verify.jevons.invalid $(MAKE) -C android build
bundle-device-ios:
	JEVONS_ORIGIN=https://verify.jevons.invalid $(MAKE) -C ios bundle-device
bundle-state-gate:
	@uv run --no-project python -B scripts/gate.py bundle-state-gate

.PHONY: android-notices-journey android-notices-lab
android-notices-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(TOPIC_ALERT_PORT)
	uv run --no-project scripts/android_notices_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(TOPIC_ALERT_PORT)

android-notices-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-notices-journey

# An agent's secret prompt answered from the pad, on a private emulator (docs/design/secret-cards.md).
SECRET_CARD_PORT ?= 17497
.PHONY: android-secret-card-journey android-secret-card-lab
android-secret-card-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(SECRET_CARD_PORT)
	uv run --no-project scripts/android_secret_card_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(SECRET_CARD_PORT)

android-secret-card-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-secret-card-journey

# An agent's applet on the pad: the beeper headless and with its sheet, and the sandbox on the
# Android VM, on a private silent emulator (docs/design/applets.md).
APPLET_PORT ?= 17499
.PHONY: android-applet-journey android-applet-lab
android-applet-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(APPLET_PORT)
	uv run --no-project scripts/android_applet_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(APPLET_PORT)

android-applet-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-applet-journey
