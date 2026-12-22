# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

# sqlpipe as the apps carry it, built for this Mac with calls that fail on demand (sqlpipe_faults.cpp),
# for the Android and iOS hosts' own replica code to be tested against. Included by both Makefiles.
# About 20 s the first time; kept in build/ until sqlpipe changes.
REPO := $(abspath $(dir $(lastword $(MAKEFILE_LIST)))/..)
CSQLPIPE := $(REPO)/vendor/github.com/marcelocantos/sqlpipe/swift/Sources/CSqlpipe
SQLPIPE_HOST := $(REPO)/build/sqlpipe-host
SQLPIPE_INCLUDES := -I$(CSQLPIPE) -I$(CSQLPIPE)/include -I$(CSQLPIPE)/deepparser
SQLPIPE_FLAGS := -O1 -w -fPIC $(SQLPIPE_INCLUDES) \
	-DSQLITE_ENABLE_SESSION -DSQLITE_ENABLE_PREUPDATE_HOOK -DSQLITE_ENABLE_DESERIALIZE -DSQLITE_THREADSAFE=1
SQLPIPE_FAULTS := $(foreach f,replica_reset master_flush free_error,-Dsqlpipe_$(f)=real_sqlpipe_$(f))
SQLPIPE_SOURCES := $(CSQLPIPE)/sqlite3.c $(CSQLPIPE)/lz4.c $(CSQLPIPE)/sqlpipe.cpp $(CSQLPIPE)/sqlpipe_capi.cpp \
	$(filter-out %/lp_lempar.c,$(wildcard $(CSQLPIPE)/deepparser/*.c)) $(REPO)/scripts/sqlpipe_faults.cpp
SQLPIPE_OBJECTS := $(patsubst %,$(SQLPIPE_HOST)/%.o,$(notdir $(SQLPIPE_SOURCES)))
SQLPIPE_LIB := $(SQLPIPE_HOST)/libsqlpipe_faults.a

vpath %.c $(CSQLPIPE) $(CSQLPIPE)/deepparser
vpath %.cpp $(CSQLPIPE) $(REPO)/scripts
$(SQLPIPE_HOST)/sqlpipe_capi.cpp.o: SQLPIPE_FLAGS += $(SQLPIPE_FAULTS)
$(SQLPIPE_HOST)/%.c.o: %.c $(CSQLPIPE)/include/sqlite3.h
	@mkdir -p $(@D)
	xcrun clang $(SQLPIPE_FLAGS) -c $< -o $@
$(SQLPIPE_HOST)/%.cpp.o: %.cpp $(CSQLPIPE)/include/sqlpipe.h $(CSQLPIPE)/include/sqlpipe_capi.h
	@mkdir -p $(@D)
	xcrun clang++ -std=c++2b $(SQLPIPE_FLAGS) -c $< -o $@
$(SQLPIPE_LIB): $(SQLPIPE_OBJECTS)
	rm -f $@
	xcrun ar -rcs $@ $^
