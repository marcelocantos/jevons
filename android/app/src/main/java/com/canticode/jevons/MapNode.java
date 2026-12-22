// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.Activity;
import android.view.Gravity;
import android.widget.FrameLayout;
import android.widget.TextView;
import com.google.android.gms.maps.CameraUpdateFactory;
import com.google.android.gms.maps.GoogleMap;
import com.google.android.gms.maps.GoogleMapOptions;
import com.google.android.gms.maps.MapView;
import com.google.android.gms.maps.model.LatLng;
import com.google.android.gms.maps.model.MapColorScheme;
import com.google.android.gms.maps.model.MarkerOptions;
import java.util.Map;

/** A camera and markers. No saved camera, location layer, gestures competing
 * with the containing scroll, map ID, toolbar or extra tile requests. */
final class MapNode extends FrameLayout {
  String identity;
  private MapView view;
  private GoogleMap map;
  private final TextView fallback;
  private Map<String, Object> spec;

  MapNode(Activity activity) {
    super(activity);
    setSaveFromParentEnabled(false);
    fallback = new TextView(activity);
    fallback.setGravity(Gravity.CENTER);
    addView(fallback);
    syncFallback();
  }

  /** The text is for a map that failed. Under a working map it is hidden, so
   * a screen reader never announces "Map unavailable" over a live map. */
  static boolean fallbackExposed(boolean mapViewPresent) {
    return !mapViewPresent;
  }

  private void syncFallback() {
    fallback.setVisibility(fallbackExposed(view != null) ? VISIBLE : GONE);
  }

  void update(Map<String, Object> node) {
    fallback.setText(s(node, "fallback"));
    if (node.equals(spec)) return;
    spec = node;
    if (map != null) drawMap();
  }

  private void drawMap() {
    try {
      map.setMapColorScheme("dark".equals(s(spec, "theme")) ? MapColorScheme.DARK : MapColorScheme.LIGHT);
      map.moveCamera(CameraUpdateFactory.newLatLngZoom(
          new LatLng(n(spec,"lat",0), n(spec,"lon",0)), (float) n(spec,"zoom",16)));
      map.clear();
      for (Object raw : list(spec.get("markers"))) {
        var m = obj(raw);
        map.addMarker(new MarkerOptions().position(new LatLng(n(m,"lat",0), n(m,"lon",0))));
      }
    } catch (RuntimeException unavailable) {
      destroy();
    }
  }

  @Override protected void onAttachedToWindow() {
    super.onAttachedToWindow();
    if (getWindowVisibility() == VISIBLE) start();
  }

  @Override protected void onWindowVisibilityChanged(int visibility) {
    super.onWindowVisibilityChanged(visibility);
    if (visibility != VISIBLE) destroy();
    else if (isAttachedToWindow()) start();
  }

  private void start() {
    if (view != null || spec == null || getContext().getString(R.string.native_map_key).isEmpty()) return;
    try {
      MapView created = new MapView(getContext(), new GoogleMapOptions()
          .mapToolbarEnabled(false).zoomControlsEnabled(false).compassEnabled(false));
      view = created;
      created.onCreate(null);
      addView(created);
      syncFallback();
      created.onStart();
      created.onResume();
      created.getMapAsync(ready -> {
        if (view != created) return;
        map = ready;
        ready.getUiSettings().setAllGesturesEnabled(false);
        ready.setOnMarkerClickListener(marker -> true);
        drawMap();
      });
    } catch (RuntimeException unavailable) {
      destroy();
    }
  }

  @Override protected void onDetachedFromWindow() {
    // A tree rebuild may reparent this node synchronously.
    new android.os.Handler(android.os.Looper.getMainLooper()).post(() -> {
      if (!isAttachedToWindow()) destroy();
    });
    super.onDetachedFromWindow();
  }

  void destroy() {
    MapView old = view;
    view = null;
    map = null;
    syncFallback();
    if (old == null) return;
    removeView(old);
    try {
      old.onPause();
      old.onStop();
      old.onDestroy();
    } catch (RuntimeException unavailable) {
      // A partially initialised SDK view is already detached.
    }
  }
}
