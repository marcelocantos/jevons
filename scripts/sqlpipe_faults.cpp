// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// sqlpipe calls that fail when a test asks, for the hosts' tests (scripts/sqlpipe_host.mk). The rest
// is sqlpipe itself: its C API is built with these three functions renamed, and these stand in.
#include <cstdlib>
#include <cstring>
#include <set>

#include "sqlpipe_capi.h"

extern "C" {
sqlpipe_error real_sqlpipe_replica_reset(sqlpipe_replica*);
sqlpipe_error real_sqlpipe_master_flush(sqlpipe_master*, sqlpipe_buf*);
void real_sqlpipe_free_error(sqlpipe_error);

// How many of the next calls fail, and how many of the errors given out were not freed.
int sqlpipe_faults_resets = 0, sqlpipe_faults_flushes = 0, sqlpipe_faults_unfreed = 0;

// The errors these stand-ins gave out. Only those are counted: freeing a real sqlpipe error (a
// declaration sqlpipe cannot open, PadSchema.h) is no sign that an injected one was freed.
static std::set<const char*>& given() {
  static std::set<const char*> out;
  return out;
}

static sqlpipe_error fault(const char* what) {
  sqlpipe_error err{};
  err.code = 1;
  err.msg = strdup(what);
  given().insert(err.msg);
  sqlpipe_faults_unfreed++;
  return err;
}

// A reset that fails changes nothing: the replica stays live if it was.
sqlpipe_error sqlpipe_replica_reset(sqlpipe_replica* r) {
  if (sqlpipe_faults_resets == 0) return real_sqlpipe_replica_reset(r);
  sqlpipe_faults_resets--;
  return fault("injected reset failure");
}

// The worst a failed flush can do: the changes are taken, and nobody has them.
sqlpipe_error sqlpipe_master_flush(sqlpipe_master* m, sqlpipe_buf* out) {
  sqlpipe_error err = real_sqlpipe_master_flush(m, out);
  if (sqlpipe_faults_flushes == 0 || err.code != 0) return err;
  sqlpipe_faults_flushes--;
  sqlpipe_free_buf(*out);
  *out = {};
  return fault("injected flush failure");
}

void sqlpipe_free_error(sqlpipe_error err) {
  if (err.msg && given().erase(err.msg)) sqlpipe_faults_unfreed--;
  real_sqlpipe_free_error(err);
}
}
