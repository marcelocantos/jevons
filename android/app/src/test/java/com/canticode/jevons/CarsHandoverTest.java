// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

import android.content.Context;
import android.content.SharedPreferences;
import android.net.Uri;
import java.io.File;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.*;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;
import org.mockito.MockedConstruction;

/**
 * The car list an earlier version kept in the keystore is its only copy until a module has it in
 * the device's table, which may be long after it was told, or never in this process: the facts
 * open later, a write can be refused, a bundle can be swapped and the process can end.
 */
public final class CarsHandoverTest {
  private static final String CARS = "00:00:5E:00:53:01";
  private final Map<String, Object> disk = new TreeMap<>(Map.of("pad-token", "sealed", "module.cars", "sealed"));
  private MockedConstruction<Uri.Builder> uris;

  @Before public void uris() {
    uris = mockConstruction(Uri.Builder.class, withSettings().defaultAnswer(RETURNS_SELF),
        (builder, context) -> when(builder.build()).thenReturn(mock(Uri.class)));
  }

  @After public void restore() {
    uris.close();
  }

  private SecureStore store() {
    SharedPreferences preferences = mock(SharedPreferences.class);
    when(preferences.getAll()).thenAnswer(call -> new TreeMap<>(disk));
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

  private static void set(PadSession session, String name, Object value) throws Exception {
    Field field = PadSession.class.getDeclaredField(name);
    field.setAccessible(true);
    field.set(session, value);
  }

  private static void run(PadSession session, String method, String... argument) throws Exception {
    Method found = PadSession.class.getDeclaredMethod(method, argument.length == 0 ? new Class<?>[0] : new Class<?>[] {String.class});
    found.setAccessible(true);
    found.invoke(session, (Object[]) argument);
  }

  /** A process: a session with a bundle running (a module that has yet to write what it is told). */
  private PadSession process(SecureStore secrets, Luau vm) throws Exception {
    PadSession session = mock(PadSession.class, CALLS_REAL_METHODS);
    doNothing().when(session).update();
    set(session, "secrets", secrets);
    set(session, "typed", mock(TypedText.class));
    session.vm = vm;
    return session;
  }

  /** What the constructor does with what retireModules reads. */
  private PadSession startWithKept() throws Exception {
    SecureStore secrets = store();
    // This JVM has no keystore to open the entry with: the value is as if already read.
    secrets.setLater("module.cars", CARS, null);
    Luau vm = mock(Luau.class);
    PadSession session = process(secrets, vm);
    List<String> kept = new ArrayList<>();
    secrets.retireModules(kept::add);
    secrets.flush(5000);
    assertEquals("the list is read", List.of(CARS), kept);
    set(session, "keptCars", kept.get(0));
    run(session, "tellCars");
    secrets.flush(5000);
    verify(vm).call(eq("on_open_url"), any());
    return session;
  }

  @Test public void aHandOverCutShortLosesNothingAndTheCopyGoesOnceTheListIsWritten() throws Exception {
    startWithKept();
    assertTrue("told is not written: the only copy stays", disk.containsKey("module.cars"));
    // The process ends here. The next one reads it again.
    PadSession next = startWithKept();
    assertTrue(disk.containsKey("module.cars"));
    // The bundle is swapped before the write: the new one is told too.
    Luau swapped = mock(Luau.class);
    next.vm = swapped;
    run(next, "tellCars");
    verify(swapped).call(eq("on_open_url"), any());
    next.host("cars_kept", new Object[0]);
    next.secrets.flush(5000);
    assertEquals("written: the keystore copy is gone", Set.of("pad-token"), disk.keySet());
    Luau later = mock(Luau.class);
    next.vm = later;
    run(next, "tellCars");
    verifyNoInteractions(later);
  }

  @Test public void aListTheMacNamesStandsOverTheKeystoresAndWaitsForABundle() throws Exception {
    SecureStore secrets = store();
    PadSession session = process(secrets, null);
    run(session, "namedCars", "00:00:5E:00:53:02");
    run(session, "earlierCars", CARS);
    Field kept = PadSession.class.getDeclaredField("keptCars");
    kept.setAccessible(true);
    assertEquals("00:00:5E:00:53:02", kept.get(session));
    Luau started = mock(Luau.class);
    session.vm = started;
    run(session, "tellCars");
    verify(started).call(eq("on_open_url"), any());
  }

  @Test public void aBundleThatNeverSaysItKeptTheMacsListDoesNotBringTheOldOneBack() throws Exception {
    // The process where the Mac names a list, under a bundle from before cars_kept.
    PadSession session = startWithKept();
    run(session, "namedCars", "00:00:5E:00:53:02");
    session.secrets.flush(5000);
    assertEquals("the Mac's list supersedes the keystore's", Set.of("pad-token"), disk.keySet());
    // The next start has no old list to tell.
    SecureStore next = store();
    next.retireModules(cars -> fail("the superseded list came back"));
    next.flush(5000);
  }
}
