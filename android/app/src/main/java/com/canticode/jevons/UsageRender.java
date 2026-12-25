// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.PendingIntent;
import android.content.Context;
import android.content.res.Resources;
import android.graphics.Color;
import android.graphics.Paint;
import android.text.StaticLayout;
import android.text.TextPaint;
import android.util.TypedValue;
import android.view.View;
import android.widget.RemoteViews;

/** One upright company column per provider, bottom-filled window bars, bottom letters. */
final class UsageRender {
  private UsageRender() {}

  /** Half of usage_chevron's 6dp height: the bottom margin that centres its tip on a height. */
  private static final float CHEVRON_HALF_HEIGHT_DP = 3f;
  /** usage_bar's slot: 5dp gutter + 12dp track + 5dp chevron rail. A family caption spans this many times. */
  private static final int BAR_SLOT_DP = 22;
  /** usage_column's group_row: 7dp bracket plus the 12sp family name. */
  private static final int GROUP_ROW_DP = 24;
  /** 97dp of chrome: padding, title, gap, the 24dp mark box, name, letter, stale line. */
  private static final int CHROME_DP = 97;

  /** Company key from the meter, which serves the vendor whose mark is drawn. */
  private static int markResource(String mark) {
    return switch (mark) {
      case "anthropic" -> R.drawable.company_anthropic;
      case "openai" -> R.drawable.company_openai;
      case "cursor" -> R.drawable.company_cursor;
      case "xai" -> R.drawable.company_xai;
      case "antigravity" -> R.drawable.company_antigravity;
      default -> 0;
    };
  }

  static RemoteViews render(Context context, UsageView.WidgetView view, int heightDp, PendingIntent tap) {
    String packageName = context.getPackageName();
    RemoteViews root = new RemoteViews(packageName, R.layout.usage_widget);
    root.setOnClickPendingIntent(R.id.usage_root, tap);
    root.setTextViewText(R.id.usage_state, view.header());
    root.removeAllViews(R.id.provider_columns);
    // A compact outer screen uses a shorter ruler; a taller inner widget has breathing room.
    Resources res = context.getResources();
    float density = res.getDisplayMetrics().density;
    int titleGapDp = (int) (res.getDimension(R.dimen.usage_title_gap) / density);
    TextPaint failurePaint = new TextPaint(Paint.ANTI_ALIAS_FLAG);
    failurePaint.setTextSize(res.getDimension(R.dimen.usage_failure_text_size));
    int failureHeight = 0;
    for (UsageRows.Row row : view.rows()) {
      if (row.failure() == null) continue;
      String message = failureLine(row);
      failureHeight = Math.max(failureHeight, StaticLayout.Builder
          .obtain(message, 0, message.length(), failurePaint, res.getDimensionPixelSize(R.dimen.usage_failure_max_width))
          .setMaxLines(2).setIncludePad(true).build().getHeight());
    }
    int failureHeightDp = (int) Math.ceil(failureHeight / density);
    // A family caption (Gem, 3P) adds the group row on every column so the bars stay level.
    boolean grouped = view.rows().stream().anyMatch(r -> !UsageRows.barGroups(r.bars()).isEmpty());
    int trackDp = Math.max(18, Math.min(92,
        heightDp - CHROME_DP - (grouped ? GROUP_ROW_DP : 0) - titleGapDp - failureHeightDp));
    for (UsageRows.Row row : view.rows()) {
      root.addView(R.id.provider_columns, new RemoteViews(packageName, R.layout.usage_spacer));
      RemoteViews column = new RemoteViews(packageName, R.layout.usage_column);
      int mark = markResource(row.mark());
      if (mark == 0) {
        column.setViewVisibility(R.id.company_mark, View.GONE);
      } else {
        column.setImageViewResource(R.id.company_mark, mark);
        column.setContentDescription(R.id.company_mark, row.label());
      }
      column.setTextViewText(R.id.provider_name, row.label());
      column.setContentDescription(R.id.provider_name, row.label());
      column.setTextViewText(R.id.stale_age, row.stale() == null ? "" : row.stale());
      column.setTextViewText(R.id.usage_failure, row.failure() == null ? "" : failureLine(row));
      column.setViewVisibility(R.id.usage_failure, row.failure() == null ? View.GONE : View.VISIBLE);
      column.setContentDescription(R.id.usage_failure, row.failure() == null ? "" : row.failure());
      column.removeAllViews(R.id.window_bars);
      for (UsageRows.Bar bar : row.bars()) {
        RemoteViews barView = new RemoteViews(packageName, R.layout.usage_bar);
        barView.setTextViewText(R.id.window_letter, bar.label());
        String family = bar.group() == null ? "" : bar.group() + " ";
        barView.setContentDescription(R.id.bar_track, row.label() + " " + family + bar.label() + ": "
            + (bar.fillPercent() == null ? "unknown" : bar.fillPercent() + "% used") + "; " + bar.reset());
        barView.setViewLayoutHeight(R.id.bar_track, trackDp, TypedValue.COMPLEX_UNIT_DIP);
        barView.setViewLayoutHeight(R.id.chevron_rail, trackDp, TypedValue.COMPLEX_UNIT_DIP);
        // The chevron's tip sits at the pace line's value now, on a stale bar too: pace follows the
        // clock, not the reading. No pace line or no reading: no chevron, the rail keeps its width.
        Integer pace = bar.pacePercent();
        if (pace == null) {
          barView.setViewVisibility(R.id.chevron, View.INVISIBLE);
        } else {
          barView.setViewLayoutMargin(R.id.chevron, RemoteViews.MARGIN_BOTTOM,
              Math.max(0f, Math.min(trackDp - 2 * CHEVRON_HALF_HEIGHT_DP, trackDp * pace / 100f - CHEVRON_HALF_HEIGHT_DP)),
              TypedValue.COMPLEX_UNIT_DIP);
        }
        // The cockpit's spent window: a red inset border on an empty track.
        barView.setInt(R.id.bar_track, "setBackgroundResource",
            bar.exhausted() ? R.drawable.usage_track_exhausted : R.drawable.usage_track);
        // An unknown value has NO fill, not a fabricated 0%.
        barView.setViewLayoutHeight(R.id.bar_fill, UsageRows.fillDp(bar, trackDp), TypedValue.COMPLEX_UNIT_DIP);
        barView.setInt(R.id.bar_fill, "setBackgroundColor",
            bar.fillPercent() == null ? Color.TRANSPARENT : UsageRows.fillColour(bar));
        column.addView(R.id.window_bars, barView);
      }
      if (grouped) {
        column.setViewVisibility(R.id.group_row, View.VISIBLE);
        column.removeAllViews(R.id.group_row);
        for (UsageRows.BarGroup span : UsageRows.barGroups(row.bars())) {
          RemoteViews cell = new RemoteViews(packageName, R.layout.usage_group_label);
          cell.setTextViewText(R.id.group_label, span.label());
          if (span.label().isEmpty()) cell.setViewVisibility(R.id.group_bracket, View.INVISIBLE);
          cell.setViewLayoutWidth(R.id.group_cell, BAR_SLOT_DP * span.slots(), TypedValue.COMPLEX_UNIT_DIP);
          column.addView(R.id.group_row, cell);
        }
      }
      root.addView(R.id.provider_columns, column);
    }
    if (!view.rows().isEmpty()) root.addView(R.id.provider_columns, new RemoteViews(packageName, R.layout.usage_spacer));
    return root;
  }

  /** The meter's reason without its parenthesised detail, which does not fit a column. */
  static String failureLine(UsageRows.Row row) {
    int paren = row.failure().indexOf(" (");
    return paren < 0 ? row.failure() : row.failure().substring(0, paren);
  }
}
