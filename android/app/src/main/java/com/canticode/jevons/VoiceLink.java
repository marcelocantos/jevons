// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.Map;

/**
 * Where a hosted listen's audio goes and its words come from: the relay through the Mac
 * ({@link VoicePipes}) or the direct link to the provider ({@link DirectRecognition}).
 */
interface VoiceLink extends AutoCloseable {
  /** Begins the session with its start fields (topic, thread). */
  void start(Map<String, Object> start);
  /** One frame of 16 kHz mono PCM. Never blocks on the network. */
  void audio(byte[] frame);
  /** No more audio: the provider finishes what it heard. */
  void stop();
  /** The listen has its end: what follows is not a failure. */
  void ended();
  /** Whether the link went and is being made again (MendedLink): an end is still on its way. */
  default boolean mending() {
    return false;
  }
  @Override void close();
}
