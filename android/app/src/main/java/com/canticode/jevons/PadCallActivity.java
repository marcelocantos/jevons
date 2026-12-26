// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Activity;
import android.net.Uri;
import android.os.Bundle;
import android.view.Gravity;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/** The full-screen Android call primitive, available before the device unlocks. */
public final class PadCallActivity extends Activity {
  private final android.os.Handler main = new android.os.Handler(android.os.Looper.getMainLooper());

  @Override public void onCreate(Bundle state) {
    super.onCreate(state);
    Uri link = getIntent().getData();
    if (link == null || !"jevons-call".equals(link.getScheme())) { finish(); return; }
    String id = link.getSchemeSpecificPart();
    if (!"screen".equals(link.getFragment())) {
      PadCallService.act(id, link.getFragment() == null ? "" : link.getFragment());
      if ("answer".equals(link.getFragment())) PadCallService.showAnswered(this, id);
      finish();
      return;
    }
    String reason = PadCallService.reason(id);
    if (reason == null) { finish(); return; }
    setShowWhenLocked(true);
    setTurnScreenOn(true);
    LinearLayout view = new LinearLayout(this);
    view.setOrientation(LinearLayout.VERTICAL);
    view.setGravity(Gravity.CENTER);
    int padding = Math.round(32 * getResources().getDisplayMetrics().density);
    view.setPadding(padding, padding, padding, padding);
    TextView caller = new TextView(this);
    caller.setText("Jevons");
    caller.setTextSize(36);
    caller.setGravity(Gravity.CENTER);
    view.addView(caller);
    TextView detail = new TextView(this);
    detail.setText(reason);
    detail.setTextSize(20);
    detail.setGravity(Gravity.CENTER);
    detail.setPadding(0, padding, 0, padding);
    view.addView(detail);
    LinearLayout buttons = new LinearLayout(this);
    buttons.setGravity(Gravity.CENTER);
    view.addView(buttons);
    for (String action : new String[]{"answer", "decline"}) {
      Button button = new Button(this);
      button.setText("answer".equals(action) ? "Answer" : "Decline");
      button.setOnClickListener(v -> {
        PadCallService.act(id, action);
        if ("answer".equals(action)) PadCallService.showAnswered(this, id);
        finish();
      });
      LinearLayout.LayoutParams size = new LinearLayout.LayoutParams(
          LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
      if ("decline".equals(action)) size.setMarginStart(padding / 2);
      buttons.addView(button, size);
    }
    setContentView(view);
    main.post(new Runnable() {
      @Override public void run() {
        if (PadCallService.reason(id) == null) finish();
        else main.postDelayed(this, 500);
      }
    });
  }

  @Override protected void onDestroy() {
    main.removeCallbacksAndMessages(null);
    super.onDestroy();
  }
}
