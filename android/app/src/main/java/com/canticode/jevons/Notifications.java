// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.app.*;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.os.Bundle;
import android.service.notification.StatusBarNotification;
import java.util.*;

/** Local notifications. Opening or replying delivers the action to Luau in the activity. */
final class Notifications {
  static final String CHANNEL = "jevons";
  static final String EXTRA_ID = "com.canticode.jevons.notification";
  static final String EXTRA_ACTION = "com.canticode.jevons.notification.action";
  static final String EXTRA_SPEC = "com.canticode.jevons.notification.spec";
  static final String EXTRA_INPUT = "text";
  static final String OPEN_ACTION = "com.canticode.jevons.OPEN_NOTIFICATION";
  static final String SHOW_ACTION = "com.canticode.jevons.NOTIFICATION_SHOW";
  /** Notifications are told apart by their tag (the module's id); this is the shared number. */
  static final int NOTIFICATION_NUMBER = 1;
  static final int MAX_IMAGE_PIXELS = 1024;

  final PadSession session;

  /**
   * How long a heads-up banner hangs over the top of the screen: SystemUI's own decay, five
   * seconds, before the owner's accessibility setting lengthens it (alerting), and a second more.
   */
  static final long BANNER_MS = 5000, BANNER_MARGIN_MS = 1000;

  /**
   * What is shown while an approval is up (docs/design/step-up.md): nothing alerts over the
   * host's screen. A notification posted then, by the module or a push, is held and posted when
   * the approval ends, the last of each id; one taken down meanwhile is not. And the last banner
   * that alerted is kept, so that a screen it came just before waits for it to go. Pure, so that
   * it can be tested whole; Notifications holds the one there is.
   */
  static final class Hold {
    private static final long NONE = Long.MIN_VALUE;
    private final Map<String, Map<String, Object>> held = new LinkedHashMap<>();
    private long alerted = NONE;

    /** Whether spec (by its id) is held rather than posted now: while an approval is up. */
    synchronized boolean hold(boolean approving, String id, Map<String, Object> spec) {
      if (!approving)
        return false;
      held.remove(id);
      held.put(id, spec);
      return true;
    }
    synchronized void cancel(String id) {
      held.remove(id);
    }
    /** What was held, to post now: nothing while an approval is still up. */
    synchronized List<Map<String, Object>> release(boolean approving) {
      if (approving || held.isEmpty())
        return Collections.emptyList();
      List<Map<String, Object>> out = new ArrayList<>(held.values());
      held.clear();
      return out;
    }
    /** A banner went up at `at` (elapsed realtime). */
    synchronized void alerted(long at) {
      alerted = at;
    }
    /** How much longer, at `now`, the last banner may hang there, for a banner that lasts `lasts`: 0 when gone. */
    synchronized long banner(long now, long lasts) {
      if (alerted == NONE || now < alerted)
        return 0;
      return Math.max(0, alerted + lasts - now);
    }
  }
  static final Hold hold = new Hold();
  /** The context the held notifications are posted with: the application's. */
  private static volatile Context heldIn;

  /**
   * How much longer, in milliseconds, a banner of this app's may hang over the screen: 0 when
   * none alerted lately. It lasts as long as SystemUI keeps one up, the owner's accessibility
   * timeout included.
   */
  static long alerting(Context context) {
    long lasts = BANNER_MS;
    android.view.accessibility.AccessibilityManager a11y = context.getSystemService(android.view.accessibility.AccessibilityManager.class);
    if (a11y != null)
      lasts = a11y.getRecommendedTimeoutMillis((int) BANNER_MS, android.view.accessibility.AccessibilityManager.FLAG_CONTENT_CONTROLS
          | android.view.accessibility.AccessibilityManager.FLAG_CONTENT_ICONS | android.view.accessibility.AccessibilityManager.FLAG_CONTENT_TEXT);
    return hold.banner(android.os.SystemClock.elapsedRealtime(), lasts + BANNER_MARGIN_MS);
  }

  /** The approval ended: what was held is posted (StepUp). On the main thread. */
  static void release() {
    Context context = heldIn;
    if (context == null)
      return;
    for (Map<String, Object> spec : hold.release(StepUp.showing())) {
      String problem = post(context, spec);
      if (problem != null)
        HostLog.w("Notifications", "a notification held over an approval was not shown: " + problem);
    }
  }

  Notifications(PadSession session) {
    this.session = session;
  }

  /**
   * host.allow_notifications(cb?): asks the owner to let agent pushes appear while the app is
   * closed. The bundle calls it on the first push, never at launch.
   */
  void allow(PadSession.Answer answer) {
    session.requests.permissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, granted -> {
      NotificationManager manager = session.context.getSystemService(NotificationManager.class);
      if (!granted.contains(Manifest.permission.POST_NOTIFICATIONS)
          || !manager.areNotificationsEnabled()) {
        answer.error(PadSession.DENIED);
        return;
      }
      answer.send(map("granted", true));
    });
  }

  void notify(Map<String, Object> spec, PadSession.Answer answer) {
    // An image may be a file handle: its bytes are read here, where the files are.
    Map<String, Object> full = obj(session.surface.files.inflate(spec));
    session.requests.permissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, granted -> {
      NotificationManager manager = session.context.getSystemService(NotificationManager.class);
      if (!granted.contains(Manifest.permission.POST_NOTIFICATIONS)
          || !manager.areNotificationsEnabled()) {
        answer.error(PadSession.DENIED);
        return;
      }
      if (full.get("at") instanceof Number) {
        schedule(session.context, full);
        answer.send(map("ok", true, "scheduled", true));
        return;
      }
      String problem = post(session.context, full);
      if (problem == null)
        answer.send(map("ok", true));
      else
        answer.error(problem);
    });
  }

  /** host.cancel_notification(id): takes it down, and forgets it if it was still to come. */
  void cancel(String id) {
    hold.cancel(id);
    Context context = session.context;
    context.getSystemService(NotificationManager.class).cancel(id, NOTIFICATION_NUMBER);
    PendingIntent scheduled = PendingIntent.getBroadcast(context, 0, showIntent(context, id),
        PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_NO_CREATE);
    if (scheduled != null)
      context.getSystemService(AlarmManager.class).cancel(scheduled);
  }

  /** host.notifications(): what is showing now, {{id, title, body, channel, ongoing, group?}}. */
  List<Object> showing() {
    List<Object> out = new ArrayList<>();
    for (StatusBarNotification n :
        session.context.getSystemService(NotificationManager.class).getActiveNotifications()) {
      Bundle extras = n.getNotification().extras;
      Map<String, Object> m = map("id", str(n.getTag()), "title",
          str(extras.getCharSequence(Notification.EXTRA_TITLE)), "body",
          str(extras.getCharSequence(Notification.EXTRA_TEXT)), "channel",
          str(n.getNotification().getChannelId()), "ongoing", n.isOngoing());
      if (n.getNotification().getGroup() != null)
        m.put("group", n.getNotification().getGroup());
      out.add(m);
    }
    return out;
  }

  private static Intent showIntent(Context context, String id) {
    return new Intent(context, Notifications.NotificationActions.class).setAction(SHOW_ACTION + "." + id);
  }
  /** `at` is Unix seconds. An inexact alarm: no permission, and close enough for a reminder. */
  static void schedule(Context context, Map<String, Object> spec) {
    Map<String, Object> later = new LinkedHashMap<>(spec);
    later.remove("at");
    PendingIntent show = PendingIntent.getBroadcast(context, 0,
        showIntent(context, s(spec, "id")).putExtra(EXTRA_SPEC, json(later)),
        PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    context.getSystemService(AlarmManager.class)
        .set(AlarmManager.RTC_WAKEUP, (long) (num(spec.get("at"), 0) * 1000), show);
  }

  private static int importance(Object name) {
    if (name instanceof Number)
      return ((Number) name).intValue();
    Integer named = AudioSession.value(
        AudioSession.names(NotificationManager.class, "IMPORTANCE_"), name);
    if (named != null)
      return named;
    // The portable levels (level = "passive" | "active" | "time_sensitive").
    switch (str(name)) {
      case "passive":
        return NotificationManager.IMPORTANCE_LOW;
      case "time_sensitive":
        return NotificationManager.IMPORTANCE_HIGH;
      default:
        return NotificationManager.IMPORTANCE_DEFAULT;
    }
  }

  /** The channel a spec names, made on first use. Its settings are then the owner's to change. */
  static String channel(NotificationManager manager, Map<String, Object> spec) {
    Object wanted = spec.get("channel");
    Map<String, Object> c = wanted instanceof Map ? obj(wanted) : map();
    String id = wanted instanceof String ? (String) wanted : s(c, "id");
    if (id.isEmpty())
      id = spec.containsKey("level") ? CHANNEL + "." + s(spec, "level") : CHANNEL;
    if (manager.getNotificationChannel(id) == null) {
      String name = s(c, "name");
      NotificationChannel made = new NotificationChannel(id, name.isEmpty() ? BuildConfig.APP_NAME : name,
          importance(c.containsKey("importance") ? c.get("importance") : spec.get("level")));
      if (c.containsKey("vibration"))
        made.enableVibration(yes(c.get("vibration")));
      if (Boolean.FALSE.equals(c.get("sound")))
        made.setSound(null, null);
      if (c.get("description") instanceof String)
        made.setDescription(s(c, "description"));
      manager.createNotificationChannel(made);
    }
    return id;
  }

  /** Shows a spec. Null when shown, else why not. Needs no session: a push uses it too. */
  static String post(Context context, Map<String, Object> spec) {
    String id = s(spec, "id");
    if (id.isEmpty())
      return "notify needs an id";
    NotificationManager manager = context.getSystemService(NotificationManager.class);
    if (manager == null || !manager.areNotificationsEnabled())
      return PadSession.DENIED;
    // Nothing alerts over an approval's screen: it is posted when the approval ends.
    heldIn = context.getApplicationContext();
    if (hold.hold(StepUp.showing(), id, spec))
      return null;
    // A distinct action per id keeps one pending intent per notification.
    Intent open = new Intent(context, MainActivity.class)
                      .setAction(OPEN_ACTION + "." + id)
                      .putExtra(EXTRA_ID, id)
                      .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP
                          | Intent.FLAG_ACTIVITY_SINGLE_TOP);
    PendingIntent tap = PendingIntent.getActivity(context, 0, open,
        PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    String body = s(spec, "body");
    String channel = channel(manager, spec);
    boolean quiet = yes(spec.get("silent")) || showingAlready(manager, id, s(spec, "title"), body);
    Notification.Builder builder = new Notification.Builder(context, channel)
                                       .setSmallIcon(android.R.drawable.ic_dialog_info)
                                       .setContentTitle(s(spec, "title"))
                                       .setContentText(body)
                                       .setStyle(new Notification.BigTextStyle().bigText(body))
                                       .setAutoCancel(!yes(spec.get("ongoing")))
                                       .setOngoing(yes(spec.get("ongoing")))
                                       .setOnlyAlertOnce(quiet)
                                       .setContentIntent(tap);
    if (spec.get("subtext") instanceof String)
      builder.setSubText(s(spec, "subtext"));
    if (spec.get("group") instanceof String)
      builder.setGroup(s(spec, "group"));
    if (spec.get("category") instanceof String)
      builder.setCategory(s(spec, "category"));
    if (spec.get("badge") instanceof Number)
      builder.setNumber((int) num(spec.get("badge"), 0));
    if (spec.get("timeout") instanceof Number)
      builder.setTimeoutAfter((long) (num(spec.get("timeout"), 0) * 1000));
    if (spec.get("when") instanceof Number)
      builder.setWhen((long) (num(spec.get("when"), 0) * 1000)).setShowWhen(true);
    Map<String, Object> progress = obj(spec.get("progress"));
    if (!progress.isEmpty())
      builder.setProgress((int) n(progress, "max", 100), (int) n(progress, "value", 0),
          yes(progress.get("indeterminate")));
    Bitmap picture = picture(obj(spec.get("image")));
    if (picture != null)
      builder.setLargeIcon(picture).setStyle(
          new Notification.BigPictureStyle().bigPicture(picture).setSummaryText(body));
    int index = 0;
    for (Object raw : list(spec.get("actions"))) {
      Map<String, Object> a = obj(raw);
      String action = s(a, "id");
      if (action.isEmpty())
        continue;
      Object input = a.get("input");
      boolean typed = input instanceof String || yes(input);
      // A reply fills the intent, so that one must be mutable; nothing else may change it.
      int flags = PendingIntent.FLAG_UPDATE_CURRENT
          | (typed ? PendingIntent.FLAG_MUTABLE : PendingIntent.FLAG_IMMUTABLE);
      PendingIntent press = PendingIntent.getActivity(context, ++index,
            new Intent(context, MainActivity.class)
                .setAction(OPEN_ACTION + "." + id + "." + action)
                .putExtra(EXTRA_ID, id)
                .putExtra(EXTRA_ACTION, action)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP
                    | Intent.FLAG_ACTIVITY_SINGLE_TOP),
            flags);
      Notification.Action.Builder button =
          new Notification.Action.Builder(null, s(a, "title"), press);
      if (typed)
        button.addRemoteInput(new RemoteInput.Builder(EXTRA_INPUT)
                                  .setLabel(input instanceof String ? (String) input : s(a, "title"))
                                  .build());
      builder.addAction(button.build());
    }
    // A channel that peeks puts a banner over the top of the screen: an approval's screen
    // that comes up while it is there waits for it to go. Noted before it is posted.
    NotificationChannel made = manager.getNotificationChannel(channel);
    noteBanner(hold, made == null ? NotificationManager.IMPORTANCE_NONE : made.getImportance(),
        android.os.SystemClock.elapsedRealtime());
    manager.notify(id, NOTIFICATION_NUMBER, builder.build());
    return null;
  }

  /**
   * A post on a channel of importance HIGH or above peeks, silent or not, so every one is noted:
   * the screen waits for its banner. Lower channels never peek.
   */
  static void noteBanner(Hold hold, int importance, long now) {
    if (importance >= NotificationManager.IMPORTANCE_HIGH)
      hold.alerted(now);
  }

  /**
   * Whether the shade already shows this id with these words. Posting it again updates it in
   * place without a second sound or buzz: an alert alerts once for what it says.
   */
  private static boolean showingAlready(NotificationManager manager, String id, String title,
      String body) {
    for (StatusBarNotification n : manager.getActiveNotifications()) {
      if (!id.equals(n.getTag()) || n.getId() != NOTIFICATION_NUMBER)
        continue;
      Bundle extras = n.getNotification().extras;
      return title.equals(str(extras.getCharSequence(Notification.EXTRA_TITLE)))
          && body.equals(str(extras.getCharSequence(Notification.EXTRA_TEXT)));
    }
    return false;
  }

  private static Bitmap picture(Map<String, Object> image) {
    if (image.isEmpty())
      return null;
    try {
      byte[] bytes = Media.bytes(image);
      BitmapFactory.Options bounds = new BitmapFactory.Options();
      bounds.inJustDecodeBounds = true;
      BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
      BitmapFactory.Options options = new BitmapFactory.Options();
      options.inSampleSize =
          Media.sampleSize(Math.max(bounds.outWidth, bounds.outHeight), MAX_IMAGE_PIXELS);
      return BitmapFactory.decodeByteArray(bytes, 0, bytes.length, options);
    } catch (Exception unreadable) {
      return null;
    }
  }

  /** Delivers a scheduled local notification. */
  public static final class NotificationActions extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
      String kind = str(intent.getAction());
      if (kind.startsWith(SHOW_ACTION)) {
        try {
          String problem = post(context, obj(decode(str(intent.getStringExtra(EXTRA_SPEC)))));
          if (problem != null)
            HostLog.w("Notifications", "scheduled notification not shown: " + problem);
        } catch (Exception malformed) {
          HostLog.w("Notifications", "scheduled notification unreadable", malformed);
        }
        return;
      }
    }
  }
}
