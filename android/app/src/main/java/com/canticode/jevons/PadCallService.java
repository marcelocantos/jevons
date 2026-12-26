// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.Activity;
import android.app.ActivityOptions;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Person;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.media.AudioAttributes;
import android.media.Ringtone;
import android.media.RingtoneManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.OutcomeReceiver;
import android.provider.Settings;
import android.telecom.CallEndpoint;
import android.telecom.CallEndpointException;
import android.telecom.Connection;
import android.telecom.ConnectionRequest;
import android.telecom.ConnectionService;
import android.telecom.DisconnectCause;
import android.telecom.PhoneAccount;
import android.telecom.PhoneAccountHandle;
import android.telecom.TelecomManager;
import java.util.List;
import java.util.Map;

/** Self-managed local call audio and notifications. The pad bundle owns call facts. */
public final class PadCallService extends ConnectionService {
  private static final String RING_CHANNEL = "jevons-calls";
  private static final String QUIET_CHANNEL = "jevons-call-status";
  private static final int NOTICE = 704;
  private static final long MAX_RING_MS = 30_000;
  private static final long MAX_CALL_MS = 30 * 60_000;
  private static final Handler MAIN = new Handler(Looper.getMainLooper());
  private static final AudioAttributes RINGER = new AudioAttributes.Builder()
      .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE).build();
  private static final Uri DEFAULT_TONE = Settings.System.DEFAULT_RINGTONE_URI;
  private static Ring current;
  private static String lastId = "", lastState = "";
  private static volatile boolean incomingRefused;
  private static final String ACCOUNT_HELP =
      "Android could not confirm the Jevons phone account. Restart Jevons and try the test call again.";

  private static PhoneAccountHandle account(Context app) {
    return new PhoneAccountHandle(new ComponentName(app, PadCallService.class), "jevons");
  }

  private static void register(TelecomManager telecom, PhoneAccountHandle handle) {
    telecom.registerPhoneAccount(PhoneAccount.builder(handle, "Jevons")
        .setCapabilities(PhoneAccount.CAPABILITY_SELF_MANAGED).addSupportedUriScheme("jevons").build());
  }

  private static String accountStatus(Context app) {
    Ring call = current;
    if (call != null && call.shown) return "ready";
    TelecomManager telecom = app.getSystemService(TelecomManager.class);
    if (telecom == null) return "unverified";
    PhoneAccountHandle handle = account(app);
    try {
      // Android can omit accounts from the list of enabled accounts. Ask
      // whether this exact handle can take a call before consulting that list.
      if (telecom.isIncomingCallPermitted(handle)) return incomingRefused ? "refused" : "ready";
      if (telecom.getOwnSelfManagedPhoneAccounts().contains(handle)) return "busy";
    } catch (RuntimeException error) {
      HostLog.w("PadCall", "Could not verify the phone account: " + error.getClass().getSimpleName());
    }
    return incomingRefused ? "refused" : "unverified";
  }

  private static NotificationManager channels(Context app) {
    NotificationManager notes = app.getSystemService(NotificationManager.class);
    NotificationChannel ringing = new NotificationChannel(RING_CHANNEL, "Jevons calls",
        NotificationManager.IMPORTANCE_HIGH);
    ringing.setDescription("Incoming software calls from Jevons");
    ringing.setSound(DEFAULT_TONE, RINGER);
    ringing.enableVibration(true);
    notes.createNotificationChannel(ringing);
    notes.createNotificationChannel(new NotificationChannel(QUIET_CHANNEL, "Jevons call status",
        NotificationManager.IMPORTANCE_DEFAULT));
    return notes;
  }

  /**
   * A process that has just started holds no call, so an ongoing call card still up is one a
   * dead process left, with a Hang up that reaches nothing. The missed-call notice is not ongoing.
   */
  static void clearStale(Context app) {
    try {
      NotificationManager notes = app.getSystemService(NotificationManager.class);
      for (var note : notes.getActiveNotifications()) {
        if (note.getId() == NOTICE && note.getNotification().getChannelId().startsWith("jevons-call")
            && (note.getNotification().flags & Notification.FLAG_ONGOING_EVENT) != 0)
          notes.cancel(note.getTag(), NOTICE);
      }
    } catch (RuntimeException error) {
      HostLog.w("PadCall", "Could not clear an old call card: " + error.getClass().getSimpleName());
    }
  }

  static boolean onCall() {
    Ring call = current;
    return call != null && call.answered;
  }

  static Map<String, Object> current(Context app) {
    Ring call = current;
    return call != null && call.answered
        ? map("answered", true, "id", call.id, "reason", call.reason, "answered_at", call.answeredAt,
            "locked", app.getSystemService(android.app.KeyguardManager.class).isKeyguardLocked())
        : map("answered", false);
  }

  static void showAnswered(Activity from, String id) {
    Ring call = current;
    if (call != null && call.answered && call.id.equals(id))
      from.startActivity(activity(from, MainActivity.class, id, "answered"));
  }

  static Map<String, Object> status(Context app, String id) {
    NotificationManager notes = channels(app);
    NotificationChannel channel = notes.getNotificationChannel(RING_CHANNEL);
    Ring call = current;
    String state = call != null && call.id.equals(id) ? (call.answered ? "answered" : "ringing")
        : lastId.equals(id) ? lastState : "";
    return map("state", state, "busy", call != null,
        "answered", call != null && call.answered, "id", call == null ? "" : call.id,
        "account", accountStatus(app),
        "fullscreen", Build.VERSION.SDK_INT < 34 || notes.canUseFullScreenIntent(),
        "notifications", notes.areNotificationsEnabled(),
        "channel", channel.getImportance() >= NotificationManager.IMPORTANCE_HIGH,
        "status_channel", notes.getNotificationChannel(QUIET_CHANNEL).getImportance() != NotificationManager.IMPORTANCE_NONE,
        "dnd", channel.canBypassDnd(),
        "quiet", notes.getCurrentInterruptionFilter() > NotificationManager.INTERRUPTION_FILTER_ALL,
        "endpoints", Build.VERSION.SDK_INT < 34 || call == null || !call.answered ? List.of() : call.endpoints.stream()
            .map(ep -> map("id", ep.getIdentifier().toString(), "name", ep.getEndpointName().toString(),
                "selected", ep.equals(call.endpoint))).toList());
  }

  static void settings(PadSession pad, String setting, String tone, PadSession.Answer answer) {
    channels(pad.context);
    Intent intent;
    switch (setting) {
      case "fullscreen" -> intent = new Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT,
          Uri.fromParts("package", pad.context.getPackageName(), null));
      case "channel", "dnd", "missed" -> intent = new Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
          .putExtra(Settings.EXTRA_APP_PACKAGE, pad.context.getPackageName())
          .putExtra(Settings.EXTRA_CHANNEL_ID, "missed".equals(setting) ? QUIET_CHANNEL : RING_CHANNEL);
      case "notifications" -> intent = new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
          .putExtra(Settings.EXTRA_APP_PACKAGE, pad.context.getPackageName());
      case "account" -> {
        Context app = pad.context;
        try {
          register(app.getSystemService(TelecomManager.class), account(app));
          incomingRefused = false;
        } catch (RuntimeException error) {
          HostLog.w("PadCall", "Could not register the phone account: " + error.getClass().getSimpleName());
        }
        String state = accountStatus(app);
        if ("ready".equals(state)) {
          answer.send(map("ok", true));
          return;
        }
        if ("busy".equals(state)) {
          answer.send(map("error", "Android is temporarily blocking incoming calls. Try the test call again when your other calls have ended."));
          return;
        }
        intent = new Intent(TelecomManager.ACTION_CHANGE_PHONE_ACCOUNTS);
        if (intent.resolveActivity(app.getPackageManager()) == null) {
          answer.send(map("error", ACCOUNT_HELP));
          return;
        }
      }
      case "tone" -> intent = new Intent(RingtoneManager.ACTION_RINGTONE_PICKER)
          .putExtra(RingtoneManager.EXTRA_RINGTONE_TYPE, RingtoneManager.TYPE_RINGTONE)
          .putExtra(RingtoneManager.EXTRA_RINGTONE_SHOW_DEFAULT, true)
          .putExtra(RingtoneManager.EXTRA_RINGTONE_SHOW_SILENT, true)
          .putExtra(RingtoneManager.EXTRA_RINGTONE_DEFAULT_URI, DEFAULT_TONE)
          .putExtra(RingtoneManager.EXTRA_RINGTONE_EXISTING_URI, tone.isEmpty() ? DEFAULT_TONE : Uri.parse(tone));
      default -> { answer.send(map("error", "Unknown call setting")); return; }
    }
    String error = pad.requests.start(intent, (code, data) -> {
      if ("account".equals(setting) && !"ready".equals(accountStatus(pad.context))) {
        answer.send(map("error", ACCOUNT_HELP));
      } else if (!"tone".equals(setting)) {
        answer.send(map("ok", true));
      } else if (code != Activity.RESULT_OK || data == null) {
        answer.send(map("cancelled", true));
      } else {
        Uri uri = data.getParcelableExtra(RingtoneManager.EXTRA_RINGTONE_PICKED_URI, Uri.class);
        // Never pass an arbitrary file or network URL to the ringer.
        answer.send(map("tone", uri != null && "content".equals(uri.getScheme()) && !DEFAULT_TONE.equals(uri)
            ? uri.toString() : ""));
      }
    });
    if (error != null) answer.send(map("error", "account".equals(setting) ? ACCOUNT_HELP : error));
  }

  static void ring(Context app, Map<String, Object> spec) {
    String id = s(spec, "id");
    if (id.isEmpty() || (current != null && current.id.equals(id)) || lastId.equals(id)) return;
    if (current != null) {
      event(app, id, "missed", "Another Jevons call is active");
      return;
    }
    Ring call = new Ring(app, spec);
    if (call.until <= System.currentTimeMillis()) {
      missed(app, id, call.reason);
      event(app, id, "missed", "");
      return;
    }
    current = call;
    // Install the bound even if Telecom never invokes a callback.
    MAIN.postDelayed(call.timeout, Math.min(MAX_RING_MS, call.until - System.currentTimeMillis()));
    try {
      TelecomManager telecom = app.getSystemService(TelecomManager.class);
      PhoneAccountHandle handle = account(app);
      register(telecom, handle);
      Bundle extras = new Bundle();
      extras.putString("id", call.id);
      telecom.addNewIncomingCall(handle, extras);
    } catch (RuntimeException e) {
      incomingRefused = true;
      HostLog.w("PadCall", "Telecom did not accept an incoming call: " + e.getClass().getSimpleName());
      call.finish("missed", DisconnectCause.ERROR);
    }
  }

  @Override public Connection onCreateIncomingConnection(PhoneAccountHandle handle, ConnectionRequest request) {
    Ring c = current;
    if (c == null || !account(this).equals(handle) || !c.id.equals(request.getExtras().getString("id")))
      return Connection.createFailedConnection(new DisconnectCause(DisconnectCause.ERROR));
    incomingRefused = false;
    c.setConnectionProperties(Connection.PROPERTY_SELF_MANAGED);
    c.setConnectionCapabilities(Connection.CAPABILITY_MUTE);
    c.setAudioModeIsVoip(true);
    c.setAddress(Uri.fromParts("jevons", "caller", null), TelecomManager.PRESENTATION_ALLOWED);
    c.setCallerDisplayName("Jevons", TelecomManager.PRESENTATION_ALLOWED);
    c.setRinging();
    return c;
  }

  @Override public void onCreateIncomingConnectionFailed(PhoneAccountHandle handle, ConnectionRequest request) {
    Ring c = current;
    if (c != null && account(this).equals(handle) && c.id.equals(request.getExtras().getString("id"))) {
      incomingRefused = true;
      c.finish("missed", DisconnectCause.BUSY);
    }
  }

  static void act(String id, String action) {
    Ring c = current;
    if (c == null || !c.id.equals(id)) return;
    switch (action) {
      case "answer" -> c.answer(false);
      case "decline" -> { if (!c.answered) c.finish("declined", DisconnectCause.REJECTED); }
      case "end" -> c.finish(c.answered ? "ended" : "declined", DisconnectCause.LOCAL);
      default -> { }
    }
  }

  static void route(String id, String endpoint) {
    Ring call = current;
    if (Build.VERSION.SDK_INT < 34 || call == null || !call.answered || !call.id.equals(id)) return;
    for (CallEndpoint available : call.endpoints) {
      if (!available.getIdentifier().toString().equals(endpoint)) continue;
      call.requestCallEndpointChange(available, call.app.getMainExecutor(), new OutcomeReceiver<Void, CallEndpointException>() {
        @Override public void onResult(Void ignored) { }
        @Override public void onError(CallEndpointException error) {
          event(call.app, call.id, "answered", "Could not change the call’s audio route.");
        }
      });
      return;
    }
  }

  static String reason(String id) {
    Ring c = current;
    return c != null && !c.answered && c.id.equals(id) ? c.reason : null;
  }

  private static Intent activity(Context app, Class<?> type, String id, String action) {
    Uri link = type == MainActivity.class && "answered".equals(action)
        ? Uri.parse("jevons://call/current") : Uri.fromParts("jevons-call", id, action);
    return new Intent(app, type).setData(link).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
  }

  private static PendingIntent button(Context app, String id, String action) {
    ActivityOptions options = ActivityOptions.makeBasic();
    if (Build.VERSION.SDK_INT >= 35) {
      options.setPendingIntentCreatorBackgroundActivityStartMode(
          ActivityOptions.MODE_BACKGROUND_ACTIVITY_START_ALLOWED);
    }
    return PendingIntent.getActivity(app, 0, activity(app, PadCallActivity.class, id, action),
        PendingIntent.FLAG_IMMUTABLE, options.toBundle());
  }

  static boolean missed(Context app, String id, String reason) {
    try {
      NotificationManager notes = channels(app);
      if (!notes.areNotificationsEnabled() ||
          notes.getNotificationChannel(QUIET_CHANNEL).getImportance() == NotificationManager.IMPORTANCE_NONE) {
        return false;
      }
      for (var note : notes.getActiveNotifications()) {
        if (note.getId() == NOTICE && id.equals(note.getTag()) && QUIET_CHANNEL.equals(note.getNotification().getChannelId())
            && !note.isOngoing()) return true;
      }
      notes.notify(id, NOTICE, new Notification.Builder(app, QUIET_CHANNEL)
        .setSmallIcon(android.R.drawable.sym_call_missed)
        .setContentTitle("Missed Jevons call").setContentText(reason).setAutoCancel(true)
        .setOnlyAlertOnce(true)
        .setContentIntent(PendingIntent.getActivity(app, 0, activity(app, MainActivity.class, id, "missed"),
            PendingIntent.FLAG_IMMUTABLE)).build());
      return true;
    } catch (RuntimeException error) {
      HostLog.w("PadCall", "Could not show the missed call: " + error.getClass().getSimpleName());
      return false;
    }
  }

  private static void event(Context app, String id, String state, String error) {
    lastId = id;
    lastState = state;
    PadSession pad = ((JevonsApp) app.getApplicationContext()).current();
    if (pad != null) pad.emit("on_call", map("id", id, "state", state, "error", error));
  }

  private static final class Ring extends Connection {
    final Context app;
    final String id, reason, tone;
    final boolean restore;
    final long until;
    boolean answered, shown;
    long answeredAt;
    final Runnable timeout = () -> finish("missed", DisconnectCause.MISSED);
    final Runnable sessionLimit = () -> finish("ended", DisconnectCause.LOCAL);
    Ringtone ringer;
    List<CallEndpoint> endpoints = List.of();
    CallEndpoint endpoint;

    Ring(Context app, Map<String, Object> spec) {
      this.app = app;
      id = s(spec, "id");
      reason = s(spec, "reason");
      tone = s(spec, "tone");
      restore = Boolean.TRUE.equals(spec.get("restore"));
      until = spec.get("until") instanceof Number n ? n.longValue() : 0;
    }

    @Override public void onAvailableCallEndpointsChanged(List<CallEndpoint> available) {
      MAIN.post(() -> {
        endpoints = List.copyOf(available);
        changedRoute();
      });
    }

    @Override public void onCallEndpointChanged(CallEndpoint next) {
      MAIN.post(() -> {
        endpoint = next;
        changedRoute();
      });
    }

    private void changedRoute() {
      if (current != this || !answered) return;
      PadSession pad = ((JevonsApp) app.getApplicationContext()).current();
      if (pad != null) pad.emit("on_call", map("id", id, "state", "route"));
    }

    @Override public void onShowIncomingCallUi() { MAIN.post(this::show); }
    @Override public void onAnswer() { MAIN.post(() -> answer(true)); }
    @Override public void onAnswer(int videoState) { onAnswer(); }
    @Override public void onReject() { MAIN.post(() -> act(id, "decline")); }
    @Override public void onReject(int reason) { onReject(); }
    @Override public void onDisconnect() { MAIN.post(() -> act(id, "end")); }
    @Override public void onAbort() { onDisconnect(); }

    @Override public void onSilence() {
      MAIN.post(() -> {
        if (current != this || answered) return;
        if (ringer != null) { ringer.stop(); ringer = null; }
        post(true, false);
      });
    }

    void show() {
      if (current != this || answered || shown) return;
      shown = true;
      NotificationManager notes = channels(app);
      NotificationChannel channel = notes.getNotificationChannel(RING_CHANNEL);
      // A picked URI is played by the call. Android owns the channel's
      // default sound and any OS override when there is no picked URI.
      Uri picked = tone.isEmpty() ? null : Uri.parse(tone);
      boolean override = channel.getSound() != null && picked != null && "content".equals(picked.getScheme());
      if (override && channel.getImportance() >= NotificationManager.IMPORTANCE_HIGH &&
          (notes.getCurrentInterruptionFilter() == NotificationManager.INTERRUPTION_FILTER_ALL ||
              channel.canBypassDnd()) && notes.areNotificationsEnabled()) {
        try {
          ringer = RingtoneManager.getRingtone(app, picked);
          if (ringer != null) {
            ringer.setAudioAttributes(RINGER);
            ringer.setLooping(true);
            ringer.play();
          }
        } catch (RuntimeException ignored) {
          stopRing();
        }
      }
      post(override && ringer != null, true);
    }

    void post(boolean silent, boolean fullScreen) {
      NotificationManager notes = channels(app);
      Person caller = new Person.Builder().setName("Jevons").setImportant(true).build();
      PendingIntent screen = button(app, id, "screen");
      Notification.Builder banner = new Notification.Builder(app, RING_CHANNEL)
          .setSmallIcon(android.R.drawable.sym_call_incoming)
          .setCategory(Notification.CATEGORY_CALL).setContentText(reason)
          .setVisibility(Notification.VISIBILITY_PRIVATE)
          .setOngoing(true).setContentIntent(screen)
          .setOnlyAlertOnce(restore || silent)
          .setTimeoutAfter(Math.max(1, until - System.currentTimeMillis()))
          .setStyle(Notification.CallStyle.forIncomingCall(caller, button(app, id, "decline"),
              button(app, id, "answer")));
      if (silent) banner.setGroup(id).setGroupAlertBehavior(Notification.GROUP_ALERT_SUMMARY);
      if (fullScreen) banner.setFullScreenIntent(screen, true);
      Notification note = banner.build();
      if (!silent) note.flags |= Notification.FLAG_INSISTENT;
      try {
        notes.notify(id, NOTICE, note);
      } catch (RuntimeException error) {
        finish("missed", DisconnectCause.ERROR);
      }
    }

    void answer(boolean launchFromTelecom) {
      if (current != this || answered || System.currentTimeMillis() >= until) return;
      answeredAt = System.currentTimeMillis();
      answered = true;
      MAIN.removeCallbacks(timeout);
      MAIN.postDelayed(sessionLimit, MAX_CALL_MS);
      stopRing();
      setActive(); // Telecom now owns the call mode and audio endpoint.
      ConversationService.enteredTelecomCall();
      Intent main = activity(app, MainActivity.class, id, "answered");
      event(app, id, "answered", "");
      try {
        NotificationManager notes = channels(app);
        PendingIntent open = PendingIntent.getActivity(app, 0, main, PendingIntent.FLAG_IMMUTABLE);
        PendingIntent hangUp = button(app, id, "end");
        Person caller = new Person.Builder().setName("Jevons").setImportant(true).build();
        Notification.Builder card = new Notification.Builder(app, QUIET_CHANNEL)
            .setSmallIcon(android.R.drawable.sym_call_outgoing)
            .setCategory(Notification.CATEGORY_CALL).setOngoing(true).setOnlyAlertOnce(true)
            .setGroup(id).setGroupAlertBehavior(Notification.GROUP_ALERT_SUMMARY)
            .setContentTitle("Jevons call").setContentText(reason).setUsesChronometer(true)
            .setVisibility(Notification.VISIBILITY_PRIVATE).setContentIntent(open);
        try {
          // CallStyle requires a foreground service or a full-screen intent.
          // Keep this card silent; opening it takes the owner to the same call.
          notes.notify(id, NOTICE, card.setFullScreenIntent(open, false)
              .setStyle(Notification.CallStyle.forOngoingCall(caller, hangUp)).build());
        } catch (RuntimeException refused) {
          HostLog.w("PadCall", "Android refused the ongoing CallStyle: " + refused.getClass().getSimpleName());
          notes.notify(id, NOTICE, card.setFullScreenIntent(null, false).setStyle(null)
              .addAction(new Notification.Action.Builder(null, "Hang up", hangUp).build()).build());
        }
      } catch (RuntimeException error) {
        HostLog.w("PadCall", "Could not show the ongoing call card: " + error.getClass().getSimpleName());
      }
      if (!launchFromTelecom) return; // The window handling the tap opens the answered call itself.
      try {
        app.startActivity(main);
      } catch (RuntimeException e) {
        // The ongoing call card opens the app if launching from Telecom was refused.
        HostLog.w("PadCall", "Open the ongoing call to talk to Jevons");
      }
    }

    void stopRing() {
      channels(app).cancel(id, NOTICE);
      if (ringer != null) {
        ringer.stop();
        ringer = null;
      }
    }

    void finish(String state, int cause) {
      if (current != this) return;
      current = null;
      MAIN.removeCallbacks(timeout);
      MAIN.removeCallbacks(sessionLimit);
      stopRing();
      setDisconnected(new DisconnectCause(cause));
      destroy();
      if ("missed".equals(state)) missed(app, id, reason);
      event(app, id, state, "");
    }
  }
}
