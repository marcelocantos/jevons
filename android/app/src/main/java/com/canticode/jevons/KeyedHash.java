// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.util.Base64;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

/**
 * host.keyed_hash(text): HMAC-SHA256 of the text under a random key made on this device and kept
 * with its credentials (SecureStore; backed up nowhere, res/xml/extraction.xml), as 64 hex
 * digits. A module gets a stable name for something it must not send off the device, such as a paired device's
 * address: without the key the name cannot be traced back by trying every value.
 */
final class KeyedHash {
  /** The key's name among the credentials; no module can read it (theirs all begin "module."). */
  static final String KEY = "hash-key";

  private KeyedHash() {}

  /** The hash of the text under the given key. */
  static String of(byte[] key, String text) {
    try {
      Mac mac = Mac.getInstance("HmacSHA256");
      mac.init(new SecretKeySpec(key, "HmacSHA256"));
      StringBuilder hex = new StringBuilder(64);
      for (byte b : mac.doFinal(text.getBytes(StandardCharsets.UTF_8)))
        hex.append(Character.forDigit((b >> 4) & 0xf, 16)).append(Character.forDigit(b & 0xf, 16));
      return hex.toString();
    } catch (GeneralSecurityException unavailable) {
      throw new IllegalStateException("keyed_hash: " + unavailable.getMessage());
    }
  }

  /** The hash of the text under this device's key, made and kept at the first asking. */
  static String of(SecureStore kept, String text) {
    String stored = kept.get(KEY);
    if (stored == null) {
      byte[] made = new byte[32];
      new SecureRandom().nextBytes(made);
      stored = Base64.getEncoder().encodeToString(made);
      kept.setLater(KEY, stored, null);
    }
    return of(Base64.getDecoder().decode(stored), text);
  }
}
