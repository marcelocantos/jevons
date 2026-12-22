// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;
import static org.mockito.Mockito.*;

import android.content.Context;
import android.location.Location;
import android.location.LocationListener;
import android.location.LocationManager;
import android.location.LocationRequest;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.Executor;
import org.junit.Test;
import org.mockito.ArgumentCaptor;

/** The faster consumer controls the one listener. Neither stop can cancel the other. */
public class FixSamplerTest {
  @Test
  public void independentConsumers() {
    Context context = mock(Context.class);
    LocationManager lm = mock(LocationManager.class);
    when(context.getSystemService(LocationManager.class)).thenReturn(lm);
    when(lm.hasProvider(LocationManager.FUSED_PROVIDER)).thenReturn(true);
    when(lm.isProviderEnabled(LocationManager.FUSED_PROVIDER)).thenReturn(true);
    List<Long> intervals = new ArrayList<>();
    try (var ignored = mockConstruction(
             LocationRequest.Builder.class, withSettings().defaultAnswer(RETURNS_SELF), (builder, call) -> {
               intervals.add((Long) call.arguments().get(0));
               when(builder.build()).thenReturn(mock(LocationRequest.class));
             })) {
      FixSampler s = new FixSampler(context);
      LocationListener share = mock(LocationListener.class), observe = mock(LocationListener.class);
      assertTrue(s.share(30, share));
      ArgumentCaptor<LocationListener> callback = ArgumentCaptor.forClass(LocationListener.class);
      verify(lm).requestLocationUpdates(
          anyString(), any(LocationRequest.class), nullable(Executor.class), callback.capture());
      Location fix = mock(Location.class);
      callback.getValue().onLocationChanged(fix);
      verifyNoInteractions(observe);
      assertTrue(s.burst(10, observe));
      callback.getValue().onLocationChanged(fix);
      assertTrue(s.burst(0, null));
      callback.getValue().onLocationChanged(fix);
      verify(share, times(3)).onLocationChanged(fix);
      verify(observe).onLocationChanged(fix);
      assertTrue(s.share(5, share));
      assertTrue(s.burst(10, observe));
      assertTrue(s.share(0, null));
      callback.getValue().onLocationChanged(fix);
      verifyNoMoreInteractions(share);
      verify(observe, times(2)).onLocationChanged(fix);
      assertTrue(s.burst(0, null));
      LocationListener watch = mock(LocationListener.class);
      assertTrue(s.watch(60, watch));
      assertTrue(s.burst(10, observe));
      callback.getValue().onLocationChanged(fix);
      assertTrue(s.burst(0, null));
      assertTrue(s.watch(20, watch));
      callback.getValue().onLocationChanged(fix);
      assertTrue(s.watch(0, null));
      callback.getValue().onLocationChanged(fix);
      verify(watch, times(2)).onLocationChanged(fix);
      verify(observe, times(3)).onLocationChanged(fix);
      assertEquals(List.of(30000L, 10000L, 30000L, 5000L, 10000L, 60000L, 10000L, 60000L, 20000L), intervals);
      verify(lm, times(intervals.size())).removeUpdates(callback.getValue());
    }
  }
}
