// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.util.Arrays;
import java.util.Base64;
import javax.crypto.Cipher;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * The owner's side of a live location share, matching internal/liveloc/seal.go
 * and relay/vectors.json: the link's secret, the public id, the write token,
 * and the sealed blob the public host stores without being able to read.
 *
 * <p>Luau never sees a secret, a write token or a link. The host holds those.
 */
final class LiveLocSeal {
  static final String INFO = "jevons-live-location/v1/";
  static final int VERSION = 1;
  static final long MAX_SEQUENCE = (1L << 53) - 1;
  static final int PLAIN_SIZE = 160;
  static final int BLOB_SIZE = 1 + 12 + PLAIN_SIZE + 16;
  static final Base64.Encoder B64 = Base64.getUrlEncoder().withoutPadding();
  static final Base64.Decoder B64D = Base64.getUrlDecoder();

  private LiveLocSeal() {}

  static final class Share {
    final byte[] secret;
    final String id;
    final String write;
    final byte[] key;

    Share(byte[] secret, String id, String write, byte[] key) {
      this.secret = secret;
      this.id = id;
      this.write = write;
      this.key = key;
    }

    String link(String origin) {
      String trimmed = origin.endsWith("/") ? origin.substring(0, origin.length() - 1) : origin;
      return trimmed + "/s#" + B64.encodeToString(secret);
    }

    Share withWrite(String write) {
      return new Share(secret, id, write, key);
    }

    String writeHash() {
      try {
        java.security.MessageDigest sha = java.security.MessageDigest.getInstance("SHA-256");
        return hex(sha.digest(write.getBytes(StandardCharsets.UTF_8)));
      } catch (GeneralSecurityException impossible) {
        throw new IllegalStateException(impossible);
      }
    }
  }

  static final class Message {
    long seq;
    String state;
    double lat, lon, accuracy;
    long at, until;
    int every;

    static Message waiting(long until) {
      Message m = new Message();
      m.state = "wait";
      m.until = until;
      return m;
    }

    static Message fix(long seq, double lat, double lon, double accuracy, long at, long until, int every) {
      Message m = new Message();
      m.seq = seq;
      m.state = "live";
      m.lat = round(lat, 6);
      m.lon = round(lon, 6);
      m.accuracy = Math.max(1, round(accuracy, 0));
      m.at = at;
      m.until = until;
      m.every = every;
      return m;
    }
  }

  static byte[] randomSecret() {
    byte[] secret = new byte[32];
    new SecureRandom().nextBytes(secret);
    return secret;
  }

  static byte[] randomBytes(int n) {
    if (n < 1 || n > 1024)
      throw new IllegalArgumentException("random bytes: 1 to 1024");
    byte[] out = new byte[n];
    new SecureRandom().nextBytes(out);
    return out;
  }

  static Share fromSecret(byte[] secret) {
    if (secret == null || secret.length != 32)
      throw new IllegalArgumentException("a share secret is 32 bytes");
    byte[] id = hkdf(secret, INFO + "id", 16);
    byte[] key = hkdf(secret, INFO + "key", 32);
    return new Share(secret, B64.encodeToString(id), "", key);
  }

  static Share create() {
    return fromSecret(randomSecret()).withWrite(B64.encodeToString(randomBytes(32)));
  }

  // Only a Signal share carries this opaque value in sqlpipe. The Mac
  // already has the token from the mint. Bind the deadline, the public id
  // and who it is for: self or wife, and nothing else.
  static String signalSecret(Share share, String role, long until, byte[] nonce) throws GeneralSecurityException {
    if (!"self".equals(role) && !"wife".equals(role))
      throw new IllegalArgumentException("not a Signal role");
    byte[] key = hkdf(B64D.decode(share.write), INFO + "signal-" + role, 32);
    Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
    cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, nonce));
    cipher.updateAAD((share.id + ":" + until).getBytes(StandardCharsets.UTF_8));
    byte[] encrypted = cipher.doFinal(share.secret);
    byte[] result = Arrays.copyOf(nonce, nonce.length + encrypted.length);
    System.arraycopy(encrypted, 0, result, nonce.length, encrypted.length);
    return B64.encodeToString(result);
  }

  // One reader process, one ephemeral P-256 key. Bind the envelope to
  // this share and deadline. Never wrap the link secret or write token.
  static String wrapReader(Share share, long end, String reader) throws GeneralSecurityException {
    var generator = java.security.KeyPairGenerator.getInstance("EC");
    generator.initialize(new java.security.spec.ECGenParameterSpec("secp256r1"));
    var local = generator.generateKeyPair();
    var peer = java.security.KeyFactory.getInstance("EC").generatePublic(
        new java.security.spec.X509EncodedKeySpec(Base64.getDecoder().decode(reader)));
    var agreement = javax.crypto.KeyAgreement.getInstance("ECDH");
    agreement.init(local.getPrivate());
    agreement.doPhase(peer, true);
    byte[] key = hkdf(agreement.generateSecret(), INFO + "pad-reader", 32);
    Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
    cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"));
    cipher.updateAAD((share.id + ":" + end).getBytes(StandardCharsets.UTF_8));
    byte[] pub = local.getPublic().getEncoded(), nonce = cipher.getIV(), body = cipher.doFinal(share.key);
    return Base64.getEncoder().encodeToString(java.nio.ByteBuffer.allocate(pub.length + nonce.length + body.length)
        .put(pub).put(nonce).put(body).array());
  }

  static byte[] seal(Share share, Message message) {
    return seal(share, message, null);
  }

  /** nonce is 12 bytes when the vectors fix it; otherwise a fresh nonce. */
  static byte[] seal(Share share, Message message, byte[] nonce) {
    if (("wait".equals(message.state)) != (message.seq == 0) || message.seq < 0 || message.seq > MAX_SEQUENCE)
      throw new IllegalArgumentException("invalid position sequence");
    byte[] plain = json(message).getBytes(StandardCharsets.UTF_8);
    if (plain.length > PLAIN_SIZE)
      throw new IllegalArgumentException("message too long to seal");
    byte[] padded = Arrays.copyOf(plain, PLAIN_SIZE);
    Arrays.fill(padded, plain.length, PLAIN_SIZE, (byte) ' ');
    byte[] iv = nonce;
    if (iv == null) {
      iv = new byte[12];
      new SecureRandom().nextBytes(iv);
    } else if (iv.length != 12) {
      throw new IllegalArgumentException("a nonce is 12 bytes");
    }
    try {
      Cipher aead = Cipher.getInstance("AES/GCM/NoPadding");
      aead.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(share.key, "AES"), new GCMParameterSpec(128, iv));
      aead.updateAAD(share.id.getBytes(StandardCharsets.UTF_8));
      byte[] sealed = aead.doFinal(padded);
      byte[] blob = new byte[BLOB_SIZE];
      blob[0] = VERSION;
      System.arraycopy(iv, 0, blob, 1, 12);
      System.arraycopy(sealed, 0, blob, 13, sealed.length);
      return blob;
    } catch (GeneralSecurityException failed) {
      throw new IllegalStateException(failed);
    }
  }

  static Message open(Share share, byte[] blob) {
    if (blob == null || blob.length < 13 + 16 || blob[0] != VERSION)
      throw new IllegalArgumentException("not a sealed position");
    try {
      Cipher aead = Cipher.getInstance("AES/GCM/NoPadding");
      aead.init(Cipher.DECRYPT_MODE, new SecretKeySpec(share.key, "AES"),
          new GCMParameterSpec(128, Arrays.copyOfRange(blob, 1, 13)));
      aead.updateAAD(share.id.getBytes(StandardCharsets.UTF_8));
      byte[] plain = aead.doFinal(Arrays.copyOfRange(blob, 13, blob.length));
      return parse(new String(plain, StandardCharsets.UTF_8).trim());
    } catch (GeneralSecurityException failed) {
      throw new IllegalArgumentException("not sealed for this share");
    }
  }

  /** Compact JSON in the same field order as Go's encoding/json of liveloc.Message. */
  static String json(Message m) {
    StringBuilder b = new StringBuilder(PLAIN_SIZE);
    b.append("{\"seq\":").append(m.seq);
    b.append(",\"s\":\"").append(m.state).append('"');
    // A live fix at 0,0 is still a position. A wait message has none.
    if ("live".equals(m.state)) {
      b.append(",\"lat\":").append(jsonNumber(m.lat));
      b.append(",\"lon\":").append(jsonNumber(m.lon));
    }
    if (m.accuracy != 0)
      b.append(",\"acc\":").append(jsonNumber(m.accuracy));
    if (m.at != 0)
      b.append(",\"at\":").append(m.at);
    b.append(",\"until\":").append(m.until);
    if (m.every != 0)
      b.append(",\"every\":").append(m.every);
    b.append('}');
    return b.toString();
  }

  static byte[] hkdf(byte[] secret, String info, int n) {
    try {
      Mac mac = Mac.getInstance("HmacSHA256");
      mac.init(new SecretKeySpec(new byte[32], "HmacSHA256"));
      byte[] prk = mac.doFinal(secret);
      byte[] out = new byte[n];
      byte[] t = new byte[0];
      int copied = 0;
      for (int counter = 1; copied < n; counter++) {
        mac.init(new SecretKeySpec(prk, "HmacSHA256"));
        mac.update(t);
        mac.update(info.getBytes(StandardCharsets.UTF_8));
        mac.update((byte) counter);
        t = mac.doFinal();
        int take = Math.min(t.length, n - copied);
        System.arraycopy(t, 0, out, copied, take);
        copied += take;
      }
      return out;
    } catch (GeneralSecurityException impossible) {
      throw new IllegalStateException(impossible);
    }
  }

  static String hex(byte[] bytes) {
    StringBuilder b = new StringBuilder(bytes.length * 2);
    for (byte v : bytes)
      b.append(String.format("%02x", v));
    return b.toString();
  }

  static double round(double v, int places) {
    double scale = Math.pow(10, places);
    return Math.round(v * scale) / scale;
  }

  /** encoding/json uses ES6 number-to-string: integers without a decimal, else the shortest form. */
  static String jsonNumber(double v) {
    if (v == Math.rint(v) && Math.abs(v) < 1e15)
      return Long.toString((long) v);
    String s = Double.toString(v);
    if (s.endsWith(".0"))
      return s.substring(0, s.length() - 2);
    return s;
  }

  static Message parse(String json) {
    Message m = new Message();
    m.seq = (long) num(json, "seq");
    m.state = str(json, "s");
    m.lat = num(json, "lat");
    m.lon = num(json, "lon");
    m.accuracy = num(json, "acc");
    m.at = (long) num(json, "at");
    m.until = (long) num(json, "until");
    m.every = (int) num(json, "every");
    return m;
  }

  static double num(String json, String key) {
    String needle = "\"" + key + "\":";
    int at = json.indexOf(needle);
    if (at < 0)
      return 0;
    int start = at + needle.length();
    int end = start;
    while (end < json.length() && "0123456789+-.".indexOf(json.charAt(end)) >= 0)
      end++;
    if (end == start)
      return 0;
    return Double.parseDouble(json.substring(start, end));
  }

  static String str(String json, String key) {
    String needle = "\"" + key + "\":\"";
    int at = json.indexOf(needle);
    if (at < 0)
      return "";
    int start = at + needle.length();
    int end = json.indexOf('"', start);
    return end < 0 ? "" : json.substring(start, end);
  }
}
