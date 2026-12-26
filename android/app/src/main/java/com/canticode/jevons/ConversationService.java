// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.app.*;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.media.*;
import android.os.IBinder;
import android.os.PowerManager;
import java.util.List;
import java.util.Map;

/**
 * One process-local grant to keep the current pad's audio running without a window.
 * Only a visible activity may ask for it. Never restore it from a start intent.
 * The module supplies public strings only. No topic, transcript or device identity.
 */
public final class ConversationService extends Service {
  private static final int NOTICE = 7404;
  private static final String CHANNEL = "jevons-conversation";
  private static final String END = "end";
  /** The notice's key for how the car's mic is opened: CarMic.VOICE_RECOGNITION, or as a call. */
  static final String CAR_MIC = "car_mic";
  private static int serial;
  // All access is on the main thread, including the platform callbacks.
  private static ConversationService running;
  private static PadSession owner;
  private static Map<String, Object> notice;
  private final Map<Integer, String> names = AudioSession.names(AudioDeviceInfo.class, "TYPE_");
  private AudioManager audio;
  private AudioFocusRequest focus;
  private PowerManager.WakeLock cpu;
  private boolean focusLost, interrupted, watchingModes;
  private int route;
  private CarMic carMic;

  static boolean holds(PadSession pad) {
    return pad == owner;
  }

  static boolean interrupted(PadSession pad) {
    return holds(pad) && running != null && running.interrupted;
  }

  static boolean begin(PadSession pad, Map<String, Object> spec) {
    if (holds(pad)) {
      // The module says again what the notification shows (live or paused), and how the car's
      // mic is to be opened, which can change while the session holds.
      boolean rerouted = notice != null && !java.util.Objects.equals(notice.get(CAR_MIC), spec.get(CAR_MIC));
      notice = spec;
      if (running != null) {
        running.getSystemService(NotificationManager.class).notify(NOTICE, running.notification());
        if (rerouted) running.routeAudio();
      }
      return true;
    }
    if (owner != null || !PadSession.ACTIVE.equals(pad.lifecycle)
        || !pad.audioAllowed() || !pad.requests.granted(Manifest.permission.RECORD_AUDIO))
      return false;
    NotificationManager manager = pad.context.getSystemService(NotificationManager.class);
    if (!manager.areNotificationsEnabled()) return false;
    try {
      NotificationChannel channel = new NotificationChannel(CHANNEL, s(spec, "channel"),
          NotificationManager.IMPORTANCE_DEFAULT);
      // LOW is hidden with silent notifications on the keyguard. Keep End
      // visible alongside ordinary notifications, without ringing on start.
      channel.setSound(null, null);
      channel.setShowBadge(false);
      manager.createNotificationChannel(channel);
      if (manager.getNotificationChannel(CHANNEL).getImportance() == NotificationManager.IMPORTANCE_NONE)
        return false;
      pad.context.startForegroundService(new Intent(pad.context, ConversationService.class)
          .putExtra("serial", ++serial));
      notice = spec;
      owner = pad;
      return true;
    } catch (RuntimeException refused) {
      HostLog.w("Conversation", "start refused: " + refused);
      return false;
    }
  }

  static void end(PadSession pad) {
    if (!holds(pad)) return;
    owner = null;
    notice = null;
    if (running != null) {
      ConversationService service = running;
      running = null;
      try {
        service.release();
      } catch (RuntimeException problem) {
        HostLog.w("Conversation", "audio cleanup failed: " + problem);
      }
      service.stopForeground(STOP_FOREGROUND_REMOVE);
      service.stopSelf();
    }
    pad.backgroundAudioEnded();
  }

  @Override public IBinder onBind(Intent intent) { return null; }

  private Notification notification() {
    Notification.Builder b = new Notification.Builder(this, CHANNEL)
        .setSmallIcon(android.R.drawable.ic_btn_speak_now)
        .setCategory(Notification.CATEGORY_SERVICE)
        .setVisibility(Notification.VISIBILITY_PUBLIC)
        .setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        .setOnlyAlertOnce(true).setOngoing(true).setContentTitle(BuildConfig.APP_NAME);
    if (notice != null) {
      PendingIntent stop = PendingIntent.getService(this, serial,
          new Intent(this, ConversationService.class).setAction(END).putExtra("serial", serial),
          PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_ONE_SHOT);
      b.setContentTitle(s(notice, paused(interrupted, notice) ? "paused" : "title"))
          .setContentIntent(PendingIntent.getActivity(this, NOTICE, new Intent(this, MainActivity.class)
              .addFlags(Intent.FLAG_ACTIVITY_REORDER_TO_FRONT), PendingIntent.FLAG_IMMUTABLE))
          .addAction(new Notification.Action.Builder(null, s(notice, END), stop).build());
    }
    return b.build();
  }

  // Live only while the audio is ours and the module says something listens or will.
  static boolean paused(boolean interrupted, Map<String, Object> notice) {
    return interrupted || Boolean.FALSE.equals(notice.get("live"));
  }

  @Override public int onStartCommand(Intent intent, int flags, int startId) {
    if (intent != null && END.equals(intent.getAction())) {
      if (owner != null && intent.getIntExtra("serial", -1) == serial) finish(END);
      else if (owner == null) stopSelf(startId);
      return START_NOT_STICKY;
    }
    try {
      // A quick off can overtake promotion. Android still requires startForeground.
      startForeground(NOTICE, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
          | ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK);
      if (owner == null) {
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf(startId);
      } else if (running == null) {
        running = this;
        acquire();
      }
    } catch (RuntimeException denied) {
      HostLog.w("Conversation", "audio unavailable: " + denied);
      finish("failed");
      stopSelf(startId);
    }
    return START_NOT_STICKY;
  }

  private void finish(String event) {
    PadSession pad = owner;
    if (pad == null) return;
    try {
      pad.emit("on_audio_session", event);
    } finally {
      // A failing or replaced module cannot strand a microphone service.
      end(pad);
    }
  }

  private final AudioManager.AudioRecordingCallback recorders = new AudioManager.AudioRecordingCallback() {
    @Override public void onRecordingConfigChanged(List<AudioRecordingConfiguration> configs) {
      checkAudio();
    }
  };
  private final AudioManager.OnModeChangedListener modes = mode -> checkAudio();
  private final AudioDeviceCallback devices = new AudioDeviceCallback() {
    @Override public void onAudioDevicesAdded(AudioDeviceInfo[] added) { routeAudio(); }
    @Override public void onAudioDevicesRemoved(AudioDeviceInfo[] removed) { routeAudio(); }
  };

  private void acquire() {
    cpu = getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK,
        "jevons:conversation");
    cpu.acquire();
    audio = getSystemService(AudioManager.class);
    carMic = new CarMic(this, owner.main, this::routeAudio, this::carMicReport);
    carMic.routed = this::routeToCar;
    audio.registerAudioRecordingCallback(recorders, owner.main);
    audio.registerAudioDeviceCallback(devices, owner.main);
    audio.addOnModeChangedListener(getMainExecutor(), modes);
    watchingModes = true;
    if (!PadCallService.onCall()) requestFocus();
    checkAudio();
    routeAudio();
  }

  private void requestFocus() {
    focus = new AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT)
        .setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
            .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build())
        .setAcceptsDelayedFocusGain(true).setWillPauseWhenDucked(true)
        .setOnAudioFocusChangeListener(change -> {
          if (running != this || focus == null || PadCallService.onCall()) return;
          if (change == AudioManager.AUDIOFOCUS_LOSS) {
            finish("failed"); // A permanent loss has no matching gain.
            return;
          }
          focusLost = change < 0;
          checkAudio();
        }, owner.main).build();
    int result = audio.requestAudioFocus(focus);
    if (result == AudioManager.AUDIOFOCUS_REQUEST_FAILED)
      throw new IllegalStateException("audio focus denied");
    focusLost = result == AudioManager.AUDIOFOCUS_REQUEST_DELAYED;
  }

  static void enteredTelecomCall() {
    ConversationService service = running;
    if (service == null || service.audio == null) return;
    AudioFocusRequest previous = service.focus;
    service.focus = null;
    service.focusLost = false;
    if (previous != null) service.audio.abandonAudioFocusRequest(previous);
    service.routeAudio();
    service.checkAudio();
  }

  private void checkAudio() {
    if (running != this || owner == null) return;
    boolean held = unavailable(focusLost, PadCallService.onCall(), audio.getMode(), audio.getActiveRecordingConfigurations(),
        owner.speech.recognizer != null, owner.hosted.recordingSession(), WakeService.recordingSession());
    if (held == interrupted) return;
    if (BuildConfig.LAB) HostLog.i("Conversation", "lab interrupted=" + held + " mode=" + audio.getMode());
    interrupted = held;
    if (held) {
      // A call takes the car's audio: voice recognition opens again after it.
      carMic.interrupted();
      // Do not flush a tail containing the start of someone else's call.
      owner.hosted.close();
      owner.speech.close();
      owner.audio.stop();
      owner.speaker.stop();
    } else {
      routeAudio();
    }
    getSystemService(NotificationManager.class).notify(NOTICE, notification());
    owner.emit("on_audio_session", held ? "interrupted" : "resumed");
  }

  static boolean unavailable(boolean focusLost, boolean ownCall, int mode,
      List<AudioRecordingConfiguration> recordings, boolean system, int own, int wake) {
    if (focusLost || mode == AudioManager.MODE_IN_CALL || (!ownCall && mode == AudioManager.MODE_IN_COMMUNICATION))
      return true;
    // The system speech recogniser can itself own one recorder in another process.
    for (AudioRecordingConfiguration c : recordings) {
      int id = c.getClientAudioSessionId();
      if (id == own) {
        if (c.isClientSilenced()) return true;
      } else if (WakeEars.otherRecorder(id, c.getClientAudioSource(), wake)) {
        if (system && c.getClientAudioSource() == MediaRecorder.AudioSource.VOICE_RECOGNITION)
          system = false;
        else
          return true;
      }
    }
    return false;
  }

  private void routeAudio() {
    if (running != this || interrupted || owner == null || notice == null) return;
    if (PadCallService.onCall()) {
      carMic.leave();
      if (route != 0) audio.clearCommunicationDevice();
      route = 0;
      return; // Telecom owns the endpoint while a Jevons call is active.
    }
    List<AudioDeviceInfo> available = audio.getAvailableCommunicationDevices();
    boolean recognition = CarMic.VOICE_RECOGNITION.equals(notice.get(CAR_MIC));
    for (Object name : list(notice.get("routes"))) {
      for (AudioDeviceInfo device : available) {
        if (!name.equals(names.get(device.getType()))) continue;
        // The module asked for the car's mic in voice-recognition mode, and this is a car or
        // headset (or the lab stands one in): no communication device, which would make it a call.
        boolean car = recognition
            && (device.getType() == AudioDeviceInfo.TYPE_BLUETOOTH_SCO || carMic.labForced());
        if (car && carMic.want(device) == CarMic.Use.VOICE_RECOGNITION) {
          // A communication device left from before (another route, or the car's own once its
          // link closed) would make Android open the link as a call; routeToCar's stays.
          if (route != 0 && !(carMic.isOpen() && route == device.getId())) {
            audio.clearCommunicationDevice();
            route = 0;
          }
          return;
        }
        if (!car) carMic.leave();
        AudioDeviceInfo current = audio.getCommunicationDevice();
        if (BuildConfig.LAB) HostLog.i("Conversation", "lab route wanted=" + name + " current="
            + (current == null ? "none" : names.get(current.getType())));
        if (current != null && current.getId() == device.getId()) return;
        if (audio.setCommunicationDevice(device)) {
          route = device.getId();
          return;
        }
      }
    }
    carMic.leave();
  }

  /**
   * Once the car's voice-recognition audio is open: communication audio goes to it ("system" when
   * Android routed it there itself, "set" when it had to be asked, "unrouted" when it could not).
   */
  private String routeToCar() {
    AudioDeviceInfo current = audio.getCommunicationDevice();
    if (current != null && current.getType() == AudioDeviceInfo.TYPE_BLUETOOTH_SCO) return "system";
    for (AudioDeviceInfo d : audio.getAvailableCommunicationDevices())
      if (d.getType() == AudioDeviceInfo.TYPE_BLUETOOTH_SCO && audio.setCommunicationDevice(d)) {
        route = d.getId();
        return "set";
      }
    return "unrouted";
  }

  /** How the car's mic was opened, for the module to log (app.on_car_mic). */
  private void carMicReport(String used, String reason, String how, int reopens) {
    HostLog.i("Conversation", "car mic: " + used + " (" + reason + (how.isEmpty() ? "" : ", " + how) + ")");
    if (running != this || owner == null || owner.vm == null || !owner.vm.defines("on_car_mic")) return;
    owner.emit("on_car_mic", map("route", used, "reason", reason, "how", how, "reopens", reopens,
        "mode", audio.getMode(), "asked", carMic == null ? "" : carMic.asked));
  }

  private void release() {
    if (carMic != null) carMic.close();
    carMic = null;
    if (cpu != null && cpu.isHeld()) cpu.release();
    if (audio != null) {
      audio.unregisterAudioRecordingCallback(recorders);
      audio.unregisterAudioDeviceCallback(devices);
      if (watchingModes) audio.removeOnModeChangedListener(modes);
      if (focus != null) audio.abandonAudioFocusRequest(focus);
      if (route != 0) audio.clearCommunicationDevice();
    }
    interrupted = focusLost = watchingModes = false;
    route = 0;
  }

  @Override public void onDestroy() {
    if (running == this) finish("failed");
    super.onDestroy();
  }
}
