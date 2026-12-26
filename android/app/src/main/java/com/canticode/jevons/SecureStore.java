// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.Optional;
import java.util.concurrent.*;
import javax.crypto.*;
import javax.crypto.spec.GCMParameterSpec;

final class SecureStore {
  private static final String ALIAS = "jevons.credentials";
  /**
   * Lab aid, lab builds only (🎯T1461): when this file holds a number, every Keystore call takes
   * that many milliseconds longer, as the first calls on a wiped device do (486 ms measured). A
   * journey writes it with run-as to reproduce a cold Keystore on an emulator that has none.
   */
  static final String LAB_DELAY_FILE = "lab-keystore-delay-ms";
  private final java.io.File labDelay;
  private static final long FLUSH_MILLIS = 3000;
  private final SharedPreferences preferences;
  /** What each name holds now, ahead of the Keystore: empty means removed. */
  private final ConcurrentHashMap<String, Optional<String>> memory = new ConcurrentHashMap<>();
  /** Keystore work, one write at a time and in the order asked. */
  private final ExecutorService writer = Executors.newSingleThreadExecutor(task -> {
    Thread thread = new Thread(task, "secure-store");
    thread.setDaemon(true);
    return thread;
  });
  SecureStore(Context context) {
    labDelay = new java.io.File(context.getFilesDir(), LAB_DELAY_FILE);
    preferences = context.getSharedPreferences("jevons_secure", Context.MODE_PRIVATE);
    // Every stored credential is a secret to the logger from the start, not only once
    // something reads or writes it: a line may quote one before then.
    for (String name : preferences.getAll().keySet())
      if (credential(name))
        try {
          get(name);
        } catch (RuntimeException undecryptable) {
          // Reported where it is used; nothing to blank.
        }
  }
  private void coldKeystore() {
    if (!BuildConfig.LAB || !labDelay.isFile())
      return;
    try {
      long ms = Long.parseLong(new String(java.nio.file.Files.readAllBytes(labDelay.toPath()),
          StandardCharsets.UTF_8).trim());
      Thread.sleep(ms);
    } catch (java.io.IOException | RuntimeException | InterruptedException unreadable) {
      // A lab aid: no delay when it is not readable.
    }
  }
  private SecretKey key() throws Exception {
    coldKeystore();
    KeyStore store = KeyStore.getInstance("AndroidKeyStore");
    store.load(null);
    if (store.containsAlias(ALIAS))
      return (SecretKey) store.getKey(ALIAS, null);
    KeyGenerator generator =
        KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
    generator.init(new KeyGenParameterSpec
            .Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .build());
    return generator.generateKey();
  }
  /** The names whose values the logger blanks wherever they appear (HostLog.secret). */
  static boolean credential(String name) {
    return name.equals("location-update") || name.equals("pad-token") || name.equals(KeyedHash.KEY);
  }
  /**
   * Whether a value is kept under name, without decrypting it: asked at every view
   * (host.connection), where a Keystore decryption cost tens of milliseconds a time.
   */
  boolean has(String name) {
    Optional<String> held = memory.get(name);
    return held != null ? held.isPresent() : preferences.contains(name);
  }
  /**
   * The value under name. What was set or read before comes from memory; a first read decrypts it,
   * which a cold Keystore makes slow, so nothing a Luau handler waits for reads one first here.
   */
  String get(String name) {
    Optional<String> held = memory.get(name);
    if (held != null)
      return held.orElse(null);
    String encoded = preferences.getString(name, null);
    if (encoded == null)
      return null;
    try {
      String[] parts = encoded.split(":", 2);
      Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
      cipher.init(Cipher.DECRYPT_MODE, key(),
          new GCMParameterSpec(128, Base64.decode(parts[0], Base64.NO_WRAP)));
      String value = new String(
          cipher.doFinal(Base64.decode(parts[1], Base64.NO_WRAP)), StandardCharsets.UTF_8);
      if (credential(name))
        HostLog.secret(value);
      // A value set while this decrypted is newer and stays.
      Optional<String> raced = memory.putIfAbsent(name, Optional.of(value));
      return raced != null ? raced.orElse(null) : value;
    } catch (Exception error) {
      throw new IllegalStateException(
          "Stored credentials cannot be decrypted; pair this device again", error);
    }
  }
  /** Sets name and writes it to the Keystore before returning: for work outside a Luau handler. */
  void set(String name, String value) {
    remember(name, value);
    write(name);
  }
  /**
   * Sets name now, in memory, where every reader sees it, and writes it to the Keystore on the
   * writer thread. A handler never waits for the Keystore, which takes about half a second on a
   * wiped device while a handler has 250 ms (🎯T1461). done gets whether the write was kept; when it
   * was not, the value lasts until the process ends.
   */
  void setLater(String name, String value, java.util.function.Consumer<Boolean> done) {
    remember(name, value);
    writer.execute(() -> {
      boolean kept = true;
      try {
        write(name);
      } catch (RuntimeException refused) {
        HostLog.e("SecureStore", "not kept: " + name + ": " + refused.getMessage());
        kept = false;
      }
      if (done != null)
        done.accept(kept);
    });
  }
  /** What modules kept here until 2026-12-25 (host.keychain_set), and the one entry of it with a reader yet. */
  static final String MODULE = "module.", MODULE_CARS = MODULE + "cars";
  /**
   * Deletes what modules kept here: nothing can read it any more. The addresses of the owner's
   * cars, which a bundle from before 2026-12-23 kept only here and no tool delivers again, go to
   * cars first (on the writer thread), and stay until forgetModules says a module has them in its table.
   */
  void retireModules(java.util.function.Consumer<String> cars) {
    writer.execute(() -> {
      String held = null;
      boolean unread = false;
      try {
        held = get(MODULE_CARS);
      } catch (RuntimeException unreadable) {
        // A Keystore that fails once may open it at the next start.
        unread = true;
        HostLog.w("SecureStore", "the car list an earlier version kept cannot be read; kept, and tried again at the next start");
      }
      forget(held != null || unread);
      if (held != null)
        cars.accept(held);
    });
  }
  /** The cars are in a module's table: the last of the modules' entries goes. */
  void forgetModules() {
    writer.execute(() -> forget(false));
  }
  private void forget(boolean keepCars) {
    SharedPreferences.Editor edit = preferences.edit();
    int gone = 0;
    for (String name : preferences.getAll().keySet())
      if (name.startsWith(MODULE) && !(keepCars && name.equals(MODULE_CARS))) {
        edit.remove(name);
        memory.remove(name);
        gone++;
      }
    if (gone > 0 && !edit.commit())
      HostLog.w("SecureStore", gone + " entries an earlier version kept are not deleted yet; tried again at the next start");
  }
  /** Waits for the writes asked so far: before the process may be taken away. */
  void flush(long timeoutMillis) {
    try {
      writer.submit(() -> {}).get(timeoutMillis, TimeUnit.MILLISECONDS);
    } catch (Exception late) {
      HostLog.w("SecureStore", "writes still pending after " + timeoutMillis + " ms");
    }
  }
  void close() {
    flush(FLUSH_MILLIS);
    writer.shutdown();
  }
  private void remember(String name, String value) {
    if (value == null || value.isEmpty()) {
      memory.put(name, Optional.empty());
      return;
    }
    if (credential(name))
      HostLog.secret(value);
    memory.put(name, Optional.of(value));
  }
  /** Writes what memory now holds under name. */
  private void write(String name) {
    Optional<String> value = memory.getOrDefault(name, Optional.empty());
    if (value.isEmpty()) {
      preferences.edit().remove(name).apply();
      return;
    }
    try {
      Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
      cipher.init(Cipher.ENCRYPT_MODE, key());
      String encoded = Base64.encodeToString(cipher.getIV(), Base64.NO_WRAP) + ":"
          + Base64.encodeToString(
              cipher.doFinal(value.get().getBytes(StandardCharsets.UTF_8)), Base64.NO_WRAP);
      if (!preferences.edit().putString(name, encoded).commit())
        throw new IllegalStateException("Credential storage failed");
    } catch (Exception error) {
      throw new IllegalStateException("Credential storage failed", error);
    }
  }
}
