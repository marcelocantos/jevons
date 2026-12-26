# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

export ANDROID_HOME ?= $(HOME)/Library/Android/sdk
GRADLE := ./gradlew --no-watch-fs

JDK_HOME ?= $(shell /usr/libexec/java_home 2>/dev/null)
HOST_VM := $(abspath ../build/android-host)
.DEFAULT_GOAL := build
include ../scripts/sandbox.mk
include ../scripts/sqlpipe_host.mk

.PHONY: build lab test callback-test
build:
	$(GRADLE) :app:assembleDebug

lab: export LAB_ORIGIN := $(LAB_ORIGIN)
lab:
	$(GRADLE) --project-cache-dir .gradle-lab -PlabOrigin="$${LAB_ORIGIN}" :app:assembleDebug

test: host-vm host-replica
	$(SANDBOX) $(GRADLE) :app:testDebugUnitTest

# The pad's own VM (app/src/main/cpp/vm.cpp) built for this Mac, which the
# JVM tests load (AppletVmTest: hostile applets against loadapplet and
# appletcall). The same source as the device build, against the same Luau.
.PHONY: host-vm
host-vm:
	cmake -S $(LUAU) -B $(HOST_BUILD) -DLUAU_BUILD_CLI=OFF -DLUAU_BUILD_TESTS=OFF -DCMAKE_BUILD_TYPE=Release
	cmake --build $(HOST_BUILD) -j8 --target Luau.Compiler Luau.VM
	mkdir -p $(HOST_VM)
	xcrun clang++ -std=c++17 -O2 -shared -fPIC $(foreach p,Common Compiler VM Ast Bytecode,-I$(LUAU)/$(p)/include) \
		-I$(JDK_HOME)/include -I$(JDK_HOME)/include/darwin app/src/main/cpp/vm.cpp \
		$(HOST_BUILD)/libLuau.Compiler.a $(HOST_BUILD)/libLuau.Ast.a $(HOST_BUILD)/libLuau.Bytecode.a \
		$(HOST_BUILD)/libLuau.VM.a $(HOST_BUILD)/libLuau.Common.a \
		-o $(HOST_VM)/libjevons_pad.dylib

# The replicas' bridge (replica.cpp) built for this Mac over the sqlpipe the app carries, with resets
# that fail on demand, for ReplicaResetTest.
.PHONY: host-replica
host-replica: $(HOST_VM)/libjevons_sqlpipe.dylib
$(HOST_VM)/libjevons_sqlpipe.dylib: app/src/main/cpp/replica.cpp app/src/test/cpp/replica_faults.cpp ../ios/Jevons/Pad/PadSQL.h ../ios/Jevons/Pad/PadChannels.h ../ios/Jevons/Pad/PadSchema.h $(SQLPIPE_LIB)
	mkdir -p $(HOST_VM)
	xcrun clang++ -std=c++2b -O1 -shared -fPIC -w $(SQLPIPE_INCLUDES) -I$(JDK_HOME)/include -I$(JDK_HOME)/include/darwin \
		$(filter %.cpp,$^) $(SQLPIPE_LIB) -o $@

# Host stand-in for the interrupt in app/src/main/cpp/vm.cpp. Not part of
# test: Gradle's unit tests do not compile that file, and this binary is not
# a device build. The gate does not run it.
LUAU := ../vendor/github.com/luau-lang/luau
HOST_BUILD := $(abspath ../build/luau-host)
callback-test:
	cmake -S $(LUAU) -B $(HOST_BUILD) -DLUAU_BUILD_CLI=OFF -DLUAU_BUILD_TESTS=OFF
	cmake --build $(HOST_BUILD) -j4 --target Luau.Compiler Luau.VM
	xcrun clang++ -std=c++17 $(foreach p,Common Compiler VM Ast Bytecode,-I$(LUAU)/$(p)/include) \
		app/src/test/cpp/unpack_callback_test.cpp \
		$(HOST_BUILD)/libLuau.Compiler.a $(HOST_BUILD)/libLuau.Ast.a $(HOST_BUILD)/libLuau.Bytecode.a \
		$(HOST_BUILD)/libLuau.VM.a $(HOST_BUILD)/libLuau.Common.a \
		-o $(abspath ../build/unpack-callback-test)
	$(SANDBOX) $(abspath ../build/unpack-callback-test)

# Paid, explicit opt-in only. The private lab, its pairing and the silent clips live in the
# sandbox's temporary directory. No device or audio output. See docs/design/dictation-outages.md.
.PHONY: voice-outages
voice-outages: host-replica
	@test "$$JEVONS_KEYCHAIN_TESTS" = 1 || { echo "Live Soniox needs JEVONS_KEYCHAIN_TESTS=1"; exit 1; }
	JEVONS_ORIGIN=https://verify.jevons.invalid $(SANDBOX) $(GRADLE) -PvoiceOutages :app:testDebugUnitTest $(foreach c,$(if $(CASES),$(CASES),.*),--tests 'com.canticode.jevons.SonioxOutageTest$(c)')
