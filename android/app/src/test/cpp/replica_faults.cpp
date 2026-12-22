// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// ReplicaResetTest's hold on scripts/sqlpipe_faults.cpp.
#include <jni.h>

extern "C" {
extern int sqlpipe_faults_resets, sqlpipe_faults_unfreed;

JNIEXPORT void JNICALL Java_com_canticode_jevons_ReplicaResetTest_failResets(JNIEnv*, jclass, jint n) {
  sqlpipe_faults_resets = n;
}
JNIEXPORT jint JNICALL Java_com_canticode_jevons_ReplicaResetTest_unfreed(JNIEnv*, jclass) {
  return sqlpipe_faults_unfreed;
}
}
