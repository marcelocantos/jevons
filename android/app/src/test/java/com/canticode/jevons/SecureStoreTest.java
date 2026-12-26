// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

import android.content.Context;
import android.content.SharedPreferences;
import java.io.File;
import java.util.*;
import org.junit.Test;

/** What modules kept in the keystore goes, and the pad's own credentials stay. */
public class SecureStoreTest {
  private static final String CARS = "00:00:5E:00:53:01\n00:00:5E:00:53:02";
  private final Map<String, Object> disk = new TreeMap<>(Map.of("pad-token", "sealed", "hash-key", "sealed", "modules", "sealed"));

  private SecureStore store() {
    SharedPreferences preferences = mock(SharedPreferences.class);
    when(preferences.getAll()).thenAnswer(call -> new TreeMap<>(disk));
    when(preferences.contains(anyString())).thenAnswer(call -> disk.containsKey(call.<String>getArgument(0)));
    when(preferences.getString(anyString(), any())).thenAnswer(call -> disk.getOrDefault(call.<String>getArgument(0), call.getArgument(1)));
    when(preferences.edit()).thenAnswer(call -> {
      SharedPreferences.Editor edit = mock(SharedPreferences.Editor.class);
      Set<String> going = new HashSet<>();
      when(edit.remove(anyString())).thenAnswer(remove -> {
        going.add(remove.getArgument(0));
        return edit;
      });
      when(edit.commit()).thenAnswer(commit -> disk.keySet().removeAll(going) || true);
      return edit;
    });
    Context context = mock(Context.class);
    when(context.getSharedPreferences(anyString(), anyInt())).thenReturn(preferences);
    when(context.getFilesDir()).thenReturn(new File("no-such-folder"));
    return new SecureStore(context);
  }

  @Test public void theModulesEntriesGoOnceTheCarsAreTaken() {
    disk.putAll(Map.of("module.cars", "sealed", "module.car.override", "sealed"));
    SecureStore store = store();
    // This JVM has no keystore to open the entry with: the value is as if already read.
    store.setLater("module.cars", CARS, null);
    List<String> taken = new ArrayList<>();
    store.retireModules(taken::add);
    store.flush(5000);
    assertEquals(List.of(CARS), taken);
    assertEquals("kept until they are taken", Set.of("pad-token", "hash-key", "modules", "module.cars"), disk.keySet());
    store.forgetModules();
    store.flush(5000);
    assertEquals(Set.of("pad-token", "hash-key", "modules"), disk.keySet());
    store.retireModules(taken::add);
    store.flush(5000);
    assertEquals("nothing at the next start", 1, taken.size());
  }

  @Test public void aCarListThatCannotBeReadStaysUntilAListIsWritten() {
    disk.putAll(Map.of("module.cars", "sealed", "module.x", "sealed"));
    SecureStore store = store();
    store.retireModules(cars -> fail("no cars were read"));
    store.flush(5000);
    assertEquals(Set.of("pad-token", "hash-key", "modules", "module.cars"), disk.keySet());
    // The Mac named the cars and a module has them.
    store.forgetModules();
    store.flush(5000);
    assertEquals(Set.of("pad-token", "hash-key", "modules"), disk.keySet());
  }
}
