# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

.PHONY: test-ui
include scripts/sandbox.mk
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
# The Luau VM is 61 C++ files, built here side by side: one after another a clean checkout waited 25 s for it.
test-ui:
	@$(MAKE) -j8 $(UI)/app/luau.js
	@uv run --no-project python -B scripts/gate.py ui

.DEFAULT_GOAL := build
.PHONY: build test-service test-race test-go gate
build:
	@history=$$(uv run --no-project scripts/build_history.py) && \
	cd internal && GOWORK=off go build -trimpath -ldflags "-X github.com/marcelocantos/jevons/internal/service.buildHistory=$$history" -o ../bin/jevons ./cmd/jevons

.PHONY: install-service
install-service: build
	uv run --no-project scripts/install_service.py

# Reinstalls the Fold's own installed APK with Jevons in front, after a countdown, so the owner
# can watch an app update (no freeze, the chat keeps its place). Nothing is built.
# WHEN_PRESENT=8h: it starts by itself once the owner is at the Mac and the Fold has Jevons in
# front with the chat scrolled up, waiting up to that long (docs/design/presence.md).
.PHONY: fold-update-test
DELAY ?= 20
fold-update-test:
	@uv run --no-project python -B scripts/fold_update_drill.py --delay $(DELAY) $(if $(WHEN_PRESENT),--when-present $(WHEN_PRESENT))

# The service package in chunks of a dozen tests, eight processes at a time, beside one for every other
# package under internal/ (scripts/gotest_shards.py; GATE_GO_SHARDS=1 for one process).
# `cd internal && go test ./...` is the same tests in one process, unconfined: there the tests of a
# guard or a cleanup fail and say to run them in the sandbox (internal/testsandbox).
test-service:
	@$(SANDBOX) uv run --no-project python -B scripts/gotest_shards.py --others ./service

# The service answers devices from many goroutines at once (credentials,
# warm keys, the voice book), so its tests also run under the race
# detector. Keychain tests skip themselves unless JEVONS_KEYCHAIN_TESTS=1,
# which this target does not set.
test-race:
	@$(SANDBOX) uv run --no-project python -B scripts/gotest_shards.py --race ./service

# The gate's Go step: the service package once, under the race detector, and every other package
# under internal/ plain. The race build runs every test the plain one does, with the same assertions:
# on a clean tree both gave the same 641 test and subtest results, 10 skips for the same reasons, and
# on six seeded faults from scripts/context_mutations.py (in six service files) every test the plain
# single-process run failed also failed under race, plain sharded and race sharded. So a second,
# plain run of the service package caught nothing the race run did not. It cost a second test binary
# (45 s of cpu to build) and 70 s of cpu to run, a fifth of the gate's cpu. `make test-service` is
# the plain run for anyone who wants it.
test-go:
	@$(SANDBOX) uv run --no-project python -B scripts/gotest_shards.py --race --others ./service

# The public host of a live location share and its page (relay/,
# docs/design/live-location.md). It needs only Node.
.PHONY: test-relay
test-relay:
	$(SANDBOX) node --test relay/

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

# build, test-go (the service package under the race detector, the other packages plain),
# test-ui, test-relay, check-source, vet, the Python tests, Android and iOS.
gate:
	@uv run --no-project python -B scripts/gate.py gate

# The tests that have failed only on a busy machine, on one made busy (scripts/synthetic_load.py).
# Not part of the gate; `cv -d load-gate` runs it.
.PHONY: load-gate
load-gate:
	@uv run --no-project python -B scripts/gate.py load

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

# A phone-size screen stays portrait and a large one follows the device, on a private folding
# emulator. ORIENTATION_SHOTS keeps the screenshots.
ORIENTATION_PORT ?= 17473
ORIENTATION_SHOTS ?= build/orientation-shots
.PHONY: android-orientation-journey android-orientation-lab
android-orientation-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(ORIENTATION_PORT)
	uv run --no-project scripts/android_orientation_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(ORIENTATION_PORT) --shots $(ORIENTATION_SHOTS)

android-orientation-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-orientation-journey

# A wiped device pairs when its Keystore is cold (🎯T1461): three first-time pairings, by a delivered
# code, a link and a typed code, none of which is kept or logged; each with a Keystore made 600 ms slow, then a relaunch that must still be paired. Needs an emulator in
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

# The screen stays on while the owner speaks, as it does while they type, and only then: not for an
# open microphone, not behind the lock (🎯 owner request 2026-12-22). Needs an emulator (never the
# owner's device) in ANDROID_SERIAL; `make android-voice-awake-lab` runs it on a private one.
.PHONY: android-voice-awake-journey android-voice-awake-lab
android-voice-awake-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_voice_awake_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT)

android-voice-awake-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-voice-awake-journey

# The owner's message is a row of the device's own database and lands once: turned away by T3 once,
# and killed the moment it is sent (docs/sqlpipe-model.md). Needs an emulator (never the owner's
# device) in ANDROID_SERIAL; `make android-send-lab` runs it on a private one.
.PHONY: android-send-journey android-send-lab
android-send-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project scripts/android_send_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT) $(if $(SEND_SHOTS),--shots "$(SEND_SHOTS)")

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

# A card's link starts an installed app, and says so of one that is not there
# (docs/design/app-links.md). On a private emulator the app is Android's Settings; a lab
# phone held in spyder takes JOURNEY_FLAGS="--spyder-owner NAME --app 'Name=package'".
.PHONY: android-launch-journey android-launch-lab
android-launch-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(RESUME_PORT)
	uv run --no-project python -B scripts/android_launch_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(RESUME_PORT) $(JOURNEY_FLAGS)

android-launch-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-launch-journey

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

# A reply that arrives while the owner dictates waits, and stopping a listen is not an edit
# (2026-12-24). Private emulator only; nothing plays through the Mac.
.PHONY: android-hold-replies-journey android-hold-replies-lab
android-hold-replies-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	uv run --no-project python -B scripts/android_hold_replies_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(EARLY_TAP_PORT)

android-hold-replies-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-hold-replies-journey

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

# A long press on a reply keeps its selection through the emoji rail, and the quote button under
# the emoji quotes that selection into the draft (scripts/android_selection_journey.py). Private
# emulator only.
SELECTION_PORT ?= 17531
.PHONY: android-selection-journey android-selection-lab
android-selection-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(SELECTION_PORT)
	uv run --no-project python -B scripts/android_selection_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(SELECTION_PORT) \
		--out "$${SELECTION_EVIDENCE:-$$(scratch-root)/jevons-selection-$$(date +%Y%m%d%H%M%S)}"

android-selection-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-selection-journey

# A fast swipe across the message box parks the draft, and a fast swipe left clears it, after
# a question (scripts/android_park_journey.py). Private emulator only.
PARK_PORT ?= 17493
.PHONY: android-park-journey android-park-lab
android-park-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(PARK_PORT)
	uv run --no-project python -B scripts/android_park_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(PARK_PORT) \
		--out "$${PARK_EVIDENCE:-$$(scratch-root)/jevons-park-$$(date +%Y%m%d%H%M%S)}"

android-park-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-park-journey

# An agent's request opens a web page on the pad, once, and the conversation says so
# (scripts/android_open_journey.py, docs/design/open-links.md). Private emulator only.
OPEN_PORT ?= 17503
.PHONY: android-open-journey android-open-lab
android-open-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(OPEN_PORT)
	uv run --no-project python -B scripts/android_open_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(OPEN_PORT) \
		--out "$${OPEN_EVIDENCE:-$$(scratch-root)/jevons-open-$$(date +%Y%m%d%H%M%S)}"

android-open-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-open-journey

# A reply's links to places in the app, and an agent's request to show one, on a Fold open and
# folded (scripts/android_deeplink_journey.py, docs/design/deep-links.md). Private emulator only.
# The lab reads this Mac's Loadmon and usage plugin, read only.
# DEEPLINK_ONLY=03,05a runs only the steps whose names start so.
DEEPLINK_PORT ?= 17513
.PHONY: android-deeplink-journey android-deeplink-lab
android-deeplink-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(DEEPLINK_PORT)
	uv run --no-project python -B scripts/android_deeplink_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(DEEPLINK_PORT) \
		$(if $(DEEPLINK_ONLY),--only "$(DEEPLINK_ONLY)") \
		--out "$${DEEPLINK_EVIDENCE:-$$(scratch-root)/jevons-deeplink-$$(date +%Y%m%d%H%M%S)}"

android-deeplink-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-deeplink-journey

# The camera left watching a screen, and an agent looking at what it sees through the camera_look
# tool (scripts/android_watch_journey.py, docs/design/camera-watch.md). Private emulator only: its
# back camera is the emulator's virtual room, with a picture of a setup screen on the wall.
WATCH_PORT ?= 17547
.PHONY: android-watch-journey android-watch-lab
android-watch-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(WATCH_PORT)
	uv run --no-project python -B scripts/android_watch_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(WATCH_PORT) $(WATCH_JOURNEY_FLAGS) \
		--out "$${WATCH_EVIDENCE:-$$(scratch-root)/jevons-watch-$$(date +%Y%m%d%H%M%S)}"

# The emulator's back camera plays a film of two made-up PC screens, a minute each in turn, so a
# reading has words to find and a waiting look has a change to see. The film is made here from the
# two pictures, in a directory of its own.
android-watch-lab:
	films="$$(mktemp -d)" && \
	ffmpeg -v error -y -loop 1 -t 60 -i scripts/fixtures/camera_watch_scene_1.png \
		-loop 1 -t 60 -i scripts/fixtures/camera_watch_scene_2.png \
		-filter_complex "[0:v]scale=1440:1080,fps=5[a];[1:v]scale=1440:1080,fps=5[b];[a][b]concat=n=2:v=1[v]" \
		-map "[v]" -c:v libx264 -pix_fmt yuv420p -g 300 -crf 24 "$$films/pair.mp4" && \
	ffmpeg -v error -y -stream_loop 14 -i "$$films/pair.mp4" -c copy "$$films/scenes.mp4" && \
	uv run --no-project scripts/lab_emulator.py --no-sweep --emulator-arg=-camera-back --emulator-arg="videofile:$$films/scenes.mp4" \
		-- $(MAKE) android-watch-journey

# A held link, topic chip or card heading puts the place's link in the message box, and the sent
# link opens it (scripts/android_insert_link_journey.py, docs/design/deep-links.md, "A link
# held"). Private emulator only.
INSERT_LINK_PORT ?= 17541
.PHONY: android-insert-link-journey android-insert-link-lab
android-insert-link-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(INSERT_LINK_PORT)
	uv run --no-project python -B scripts/android_insert_link_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(INSERT_LINK_PORT) \
		--out "$${INSERT_LINK_EVIDENCE:-$$(scratch-root)/jevons-insert-link-$$(date +%Y%m%d%H%M%S)}"

android-insert-link-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-insert-link-journey

# The car mode screen: each state as one large word, what just happened as an aside that fades;
# "things to check here" with the cards that are for the car; and what the pad says of the owner
# being in a car as one connects and goes (scripts/android_car_screen_journey.py, car.luau).
# Private emulator only.
CAR_SCREEN_PORT ?= 17537
.PHONY: android-car-screen-journey android-car-screen-lab
android-car-screen-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(CAR_SCREEN_PORT)
	uv run --no-project python -B scripts/android_car_screen_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(CAR_SCREEN_PORT) \
		--out "$${CAR_SCREEN_EVIDENCE:-$$(scratch-root)/jevons-car-screen-$$(date +%Y%m%d%H%M%S)}"

android-car-screen-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-car-screen-journey

# A held address offers Open on Mac: a link in a reply and the owner's own message, the menu, and
# the lab's opener (which opens nothing) being asked for that address
# (scripts/android_browse_journey.py, docs/design/open-on-mac.md). Private emulator only.
BROWSE_PORT ?= 17504
.PHONY: android-browse-journey android-browse-lab
android-browse-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(BROWSE_PORT)
	uv run --no-project python -B scripts/android_browse_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(BROWSE_PORT) \
		--out "$${BROWSE_EVIDENCE:-$$(scratch-root)/jevons-browse-$$(date +%Y%m%d%H%M%S)}"

android-browse-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-browse-journey

# The transcript's end: a reply taller than the view stops with its top in view and the next message
# scrolls on; the scroll-to-bottom button shows while the bottom is out of view, and a tap goes
# there (scripts/android_scroll_end_journey.py). Private emulator only.
SCROLL_END_PORT ?= 17495
.PHONY: android-scroll-end-journey android-scroll-end-lab
android-scroll-end-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(SCROLL_END_PORT)
	uv run --no-project python -B scripts/android_scroll_end_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(SCROLL_END_PORT) \
		--out "$${SCROLL_END_EVIDENCE:-$$(scratch-root)/jevons-scroll-end-$$(date +%Y%m%d%H%M%S)}"

android-scroll-end-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-scroll-end-journey

# Opening and closing a topic's card leaves every message where it was on the screen
# (scripts/android_card_scroll_journey.py). A lab phone held in spyder takes
# JOURNEY_FLAGS="--spyder-owner NAME".
CARD_SCROLL_PORT ?= 17523
.PHONY: android-card-scroll-journey android-card-scroll-lab
android-card-scroll-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(CARD_SCROLL_PORT)
	uv run --no-project python -B scripts/android_card_scroll_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(CARD_SCROLL_PORT) \
		--shots "$${CARD_SCROLL_EVIDENCE:-$$(scratch-root)/jevons-card-scroll-$$(date +%Y%m%d%H%M%S)}" $(JOURNEY_FLAGS)

android-card-scroll-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-card-scroll-journey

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
		$(if $(WAKE_ONLY),--only "$(WAKE_ONLY)") $(if $(WAKE_LIVE_VOICE),--live-voice)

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

# The app and the service upgraded in either order and rolled back, in place, against an older
# checkout (OLD), for a change to what the two say to each other (scripts/upgrade_journey.py). Across a
# change that ends what the older one speaks, both go together: JOURNEY_FLAGS='--order together'.
# A private emulator, and a simulator made for the run.
.PHONY: android-upgrade-lab ios-upgrade-lab
android-upgrade-lab: build
	$(MAKE) -C $(OLD) build
	$(MAKE) -C $(OLD)/android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(EARLY_TAP_PORT)
	uv run --no-project scripts/lab_emulator.py -- uv run --no-project python -B scripts/upgrade_journey.py android \
		--old $(OLD) --port $(EARLY_TAP_PORT) $(JOURNEY_FLAGS)

# An owner's settings through the upgrade to watched rows (docs/design/local-config.md), against an
# older checkout (OLD): the service first, then the app, in place (scripts/android_settings_upgrade.py).
SETTINGS_UPGRADE_PORT := 17497
.PHONY: android-settings-upgrade-lab
android-settings-upgrade-lab: build
	$(MAKE) -C $(OLD) build
	$(MAKE) -C $(OLD)/android lab LAB_ORIGIN=http://127.0.0.1:$(SETTINGS_UPGRADE_PORT)
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(SETTINGS_UPGRADE_PORT)
	uv run --no-project scripts/lab_emulator.py -- uv run --no-project python -B scripts/android_settings_upgrade.py \
		--old $(OLD) --port $(SETTINGS_UPGRADE_PORT) $(JOURNEY_FLAGS)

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
		$(SANDBOX) go test ./service -count=1 -run '^TestServiceHistorySurvivesAnUpgradeAndADowngrade$$' -v

# The same words on iOS, with the focus the host gives, on a simulator made for the run.
.PHONY: ios-composer-lab
ios-composer-lab: build
	$(MAKE) -C ios sim-lab
	uv run --no-project python -B scripts/ios_composer_journey.py \
		--app build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app $(JOURNEY_FLAGS)

# A plain send, its reply, and appearing and disappearing cards on a private iPad simulator.
.PHONY: ios-transcript-lab
ios-transcript-lab: build
	$(MAKE) -C ios sim-lab
	$(SANDBOX) uv run --no-project python -B scripts/ios_transcript_journey.py \
		--app build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app $(JOURNEY_FLAGS)

# An alert wake on an iPad simulator this run makes: the app is killed, the push Apple would carry is
# handed to the simulator, and the notification extension shows the alert's own words from the lab
# (scripts/ios_alert_wake_journey.py, docs/design/wake.md). The extension's address is baked, so the
# build and the lab share one loopback port. No sound.
ALERT_WAKE_PORT := 58731
.PHONY: ios-alert-wake-lab
ios-alert-wake-lab: build
	JEVONS_ORIGIN=http://127.0.0.1:$(ALERT_WAKE_PORT) $(MAKE) -C ios sim-lab
	uv run --no-project python -B scripts/ios_alert_wake_journey.py --port $(ALERT_WAKE_PORT) \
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
# Costs about three minutes of real-time recognition. REPORT names a file for the table. Not in the
# test sandbox: REPORT may be anywhere, and it runs one test, which removes nothing.
REPORT ?=
.PHONY: recognition-measure
recognition-measure:
	cd internal && GOWORK=off JEVONS_LIVE_RECOGNITION=1 JEVONS_LIVE_RECOGNITION_REPORT='$(REPORT)' \
		go test ./service -count=1 -run '^TestLiveRecognitionContext$$' -v -timeout 15m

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
# The owner speaks over a reply in hands-free: the recogniser gets their words from the first
# syllable, direct and relayed. Injected sound into the lab's own recogniser; no microphone, no sound.
BARGE_PORT ?= 17487
.PHONY: android-barge-journey android-barge-lab
android-barge-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(BARGE_PORT)
	uv run --no-project python -B scripts/android_barge_journey.py --serial "$(ANDROID_SERIAL)" \
		--app android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(BARGE_PORT) $(JOURNEY_FLAGS)
android-barge-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-barge-journey
# What the pad shows of its microphone (a quiet room, a cough, words) and of its voice (on its
# way, heard, stopped before it sounds). A microphone read from a file; no sound.
MIC_SPEAKER_PORT ?= 17491
.PHONY: android-mic-speaker-journey android-mic-speaker-lab
android-mic-speaker-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(MIC_SPEAKER_PORT)
	uv run --no-project --with pillow python -B scripts/android_mic_speaker_journey.py --serial "$(ANDROID_SERIAL)" \
		--app android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(MIC_SPEAKER_PORT) $(JOURNEY_FLAGS)
android-mic-speaker-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-mic-speaker-journey
# The one microphone on a lab device held with spyder (never the owner's): the device's own
# recorder and echo canceller, open through a question and a whole reply, every stream muted.
#   spyder reserve S21 --as jevons-voice --ttl 3600 --note "One microphone journey: muted"
#   cv -d -pool lab -- make android-mic-real-journey MIC_DEVICE=S21 MIC_AS=jevons-voice
.PHONY: android-mic-real-journey
android-mic-real-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(BARGE_PORT)
	uv run --no-project python -B scripts/android_barge_journey.py --device "$(MIC_DEVICE)" --as "$(MIC_AS)" \
		--app android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(BARGE_PORT) $(JOURNEY_FLAGS)
# A restart of the service mid-dictation in hands-free: not seen, nothing lost.
.PHONY: android-handsfree-restart-journey android-handsfree-restart-lab
android-handsfree-restart-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(HANDSFREE_PORT)
	uv run --no-project python -B scripts/handsfree_restart_journey.py --serial "$(ANDROID_SERIAL)" \
		--app android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(HANDSFREE_PORT) $(JOURNEY_FLAGS)
android-handsfree-restart-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-handsfree-restart-journey
# Turning or folding the phone with the microphone open: the dictation does not see it.
.PHONY: android-handsfree-rotate-journey android-handsfree-rotate-lab
android-handsfree-rotate-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(HANDSFREE_PORT)
	uv run --no-project python -B scripts/handsfree_rotate_journey.py --serial "$(ANDROID_SERIAL)" \
		--app android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(HANDSFREE_PORT) $(JOURNEY_FLAGS)
android-handsfree-rotate-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-handsfree-rotate-journey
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

# The home-screen usage widget (android UsageWidget) draws the pad's usage replica, keeps a stored
# reading through a starting or failed meter, and says why. Private emulator only; --out takes the
# screenshots and the launcher's hierarchy.
USAGE_WIDGET_PORT ?= 17511
USAGE_WIDGET_OUT ?= build/usage-widget-journey
.PHONY: android-usage-widget-journey android-usage-widget-lab
android-usage-widget-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(USAGE_WIDGET_PORT)
	uv run --no-project scripts/android_usage_widget_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(USAGE_WIDGET_PORT) \
		--out $(USAGE_WIDGET_OUT) $(JOURNEY_FLAGS)

android-usage-widget-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-usage-widget-journey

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

# A picture held on the pad offers save, copy and attach; small stuff does not
# (docs/design/image-menu.md). Private emulator only; reads this Mac's Loadmon and usage.
IMAGE_MENU_PORT ?= 17893
IMAGE_MENU_OUT ?= build/image-menu-journey
.PHONY: android-image-menu-journey android-image-menu-lab
android-image-menu-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(IMAGE_MENU_PORT)
	uv run --no-project --with pillow python -B scripts/android_image_menu_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(IMAGE_MENU_PORT) --out "$(IMAGE_MENU_OUT)" $(JOURNEY_FLAGS)

android-image-menu-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-image-menu-journey

# The same on an iPad simulator of its own, made and deleted by the run.
.PHONY: ios-image-menu-lab
ios-image-menu-lab: build
	$(MAKE) -C ios sim-lab
	uv run --no-project --with pillow python -B scripts/ios_image_menu_journey.py \
		--app build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app --shots "$(IMAGE_MENU_OUT)"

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

# An especially unsafe action waits for a fingerprint, on a private emulator with one enrolled
# (docs/design/step-up.md).
STEP_UP_PORT ?= 17501
.PHONY: android-step-up-journey android-step-up-lab
android-step-up-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(STEP_UP_PORT)
	uv run --no-project scripts/android_step_up_journey.py \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(STEP_UP_PORT)

android-step-up-lab:
	uv run --no-project scripts/lab_emulator.py -- $(MAKE) android-step-up-journey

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

OWNER_CALL_PORT ?= 17565
.PHONY: android-owner-call-journey android-owner-call-lab
android-owner-call-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(OWNER_CALL_PORT)
	uv run --no-project python -B scripts/android_owner_call_journey.py --serial "$(ANDROID_SERIAL)" 		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(OWNER_CALL_PORT)

# One disposable muted Fold, including the 30-second timeout that produces the missed call.
android-owner-call-lab:
	uv run --no-project scripts/lab_emulator.py --no-sweep -- $(MAKE) android-owner-call-journey

# The alert, question and talk calls, and Do Not Disturb, on a muted Fold.
.PHONY: android-call-modes-journey android-call-modes-lab
android-call-modes-journey: build
	$(MAKE) -C android lab LAB_ORIGIN=http://127.0.0.1:$(OWNER_CALL_PORT)
	uv run --no-project python -B scripts/android_call_modes_journey.py --serial "$(ANDROID_SERIAL)" \
		--apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port $(OWNER_CALL_PORT) --shots "$(SHOTS)"

android-call-modes-lab:
	uv run --no-project scripts/lab_emulator.py --no-sweep -- $(MAKE) android-call-modes-journey
