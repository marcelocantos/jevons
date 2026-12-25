// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothHeadset;
import android.bluetooth.BluetoothManager;
import android.bluetooth.BluetoothProfile;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.media.AudioDeviceInfo;
import android.os.Handler;
import android.os.SystemClock;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayDeque;
import java.util.List;
import java.util.Locale;

/**
 * The car's microphone opened in Bluetooth voice-recognition mode (HFP AT+BVRA,
 * {@link BluetoothHeadset#startVoiceRecognition}) instead of as a call. A communication device set
 * to a Bluetooth headset makes Android open a "virtual voice call", which a car shows as a call
 * from the owner's own number with a timer; voice recognition opens the same two-way audio with no
 * call. ConversationService asks for it only when the module's notice says so (car_mic =
 * "voice_recognition") and the route it chose is a Bluetooth headset.
 *
 * <p>Whatever happens, the owner is not left without hands-free: when the car refuses, or no
 * audio link opens within {@link #OPEN_MS}, or the car keeps closing it, this says so with a reason
 * and the caller routes as a call instead (a call fallback), for the rest of the session. Every
 * outcome is reported once to the module, which logs it.
 *
 * <p>All access is on the main thread, including the platform callbacks.
 */
final class CarMic {
  /** How long the car has to open the audio link once asked. */
  static final long OPEN_MS = 4_000;
  /** How long after the link opens the system has to route communication audio to it. */
  static final long SETTLE_MS = 600;
  /** The car may close an idle link: it is reopened, but not more than this often. */
  static final int MAX_REOPENS = 3;
  static final long REOPEN_WINDOW_MS = 120_000;
  /**
   * Lab builds only: a file that stands a car in for any route. Its word forces an outcome
   * ("refuse"; "silent": no link opens); any other word asks the real Bluetooth stack.
   */
  static final String LAB_FILE = "lab-car-mic";

  static final String VOICE_RECOGNITION = "voice_recognition", CALL = "call";

  /** What the module is told: the route the car's mic took and why. */
  interface Report {
    void report(String route, String reason, String how, int reopens);
  }

  /** What the caller does with the route it chose. */
  enum Use {
    /** The mic is open (or opening) in voice-recognition mode: set no communication device. */
    VOICE_RECOGNITION,
    /** Route as a call, as before this existed. */
    CALL,
  }

  private enum State { IDLE, OPENING, OPEN, FALLBACK }

  private final Context context;
  private final Handler main;
  private final Runnable reroute;
  private final Report report;
  private final ArrayDeque<Long> closes = new ArrayDeque<>();
  private BluetoothHeadset headset;
  private boolean proxyAsked, closed;
  private State state = State.IDLE;
  /** The route's address (AudioDeviceInfo#getAddress) this state is for. */
  private String address = "";
  private BluetoothDevice device;
  private String lab = "";
  private int reopens;
  private final Runnable timeout = this::timedOut;
  private final Runnable settled = this::settled;

  private final BroadcastReceiver audioState = new BroadcastReceiver() {
    @Override public void onReceive(Context c, Intent intent) {
      BluetoothDevice d = intent.getParcelableExtra(BluetoothDevice.EXTRA_DEVICE, BluetoothDevice.class);
      int s = intent.getIntExtra(BluetoothProfile.EXTRA_STATE, -1);
      if (d == null || device == null || !d.getAddress().equals(device.getAddress())) return;
      if (s == BluetoothHeadset.STATE_AUDIO_CONNECTED) opened();
      else if (s == BluetoothHeadset.STATE_AUDIO_DISCONNECTED) dropped();
    }
  };

  private final BluetoothProfile.ServiceListener proxy = new BluetoothProfile.ServiceListener() {
    @Override public void onServiceConnected(int profile, BluetoothProfile p) {
      if (closed) {
        adapter().closeProfileProxy(BluetoothProfile.HEADSET, p);
        return;
      }
      headset = (BluetoothHeadset) p;
      // Asked for while the proxy was on its way: ask the car now.
      if (state == State.OPENING && device == null && !forced() && !ask()) reroute.run();
    }
    @Override public void onServiceDisconnected(int profile) {
      headset = null;
    }
  };

  /** reroute: the caller's routeAudio, run when something changed that it should look at again. */
  CarMic(Context context, Handler main, Runnable reroute, Report report) {
    this.context = context;
    this.main = main;
    this.reroute = reroute;
    this.report = report;
    context.registerReceiver(audioState, new IntentFilter(BluetoothHeadset.ACTION_AUDIO_STATE_CHANGED),
        null, main, Context.RECEIVER_NOT_EXPORTED);
    if (BuildConfig.LAB) {
      try {
        File f = new File(context.getFilesDir(), LAB_FILE);
        if (f.isFile()) lab = new String(Files.readAllBytes(f.toPath()), StandardCharsets.UTF_8).trim();
      } catch (java.io.IOException | RuntimeException unread) {
        lab = "";
      }
    }
  }

  private boolean forced() {
    return "refuse".equals(lab) || "silent".equals(lab);
  }

  /** Whether a lab file stands in for a car on any route (lab builds only). */
  boolean labForced() {
    return !lab.isEmpty();
  }

  /**
   * The route the caller chose is the car's (a Bluetooth headset, or any route under a lab file)
   * and the module wants voice recognition: what to do with it.
   */
  Use want(AudioDeviceInfo route) {
    if (closed) return Use.CALL;
    String at = route.getAddress() == null ? "" : route.getAddress();
    if (!at.equals(address)) {
      // Another car or headset: it gets its own chance.
      stop();
      state = State.IDLE;
      address = at;
      reopens = 0;
      closes.clear();
    }
    switch (state) {
      case FALLBACK: return Use.CALL;
      case OPENING: case OPEN: return Use.VOICE_RECOGNITION;
      default: break;
    }
    return open() ? Use.VOICE_RECOGNITION : Use.CALL;
  }

  /** Asks the car to open its mic; false (with the fallback reported) when it cannot be asked. */
  private boolean open() {
    state = State.OPENING;
    asked = "";
    main.removeCallbacks(timeout);
    main.postDelayed(timeout, OPEN_MS);
    if ("refuse".equals(lab)) return fallback("the lab refused voice recognition");
    if ("silent".equals(lab)) return true;
    BluetoothAdapter adapter = adapter();
    if (adapter == null || !adapter.isEnabled()) return fallback("Bluetooth is off");
    if (headset == null) {
      if (!proxyAsked) {
        proxyAsked = true;
        if (!adapter.getProfileProxy(context, proxy, BluetoothProfile.HEADSET))
          return fallback("no Bluetooth headset service");
      }
      // The proxy's arrival asks the car; the timeout covers it never arriving.
      device = null;
      return true;
    }
    return ask();
  }

  /** With the proxy at hand, asks the car to open its mic; false with the fallback reported. */
  private boolean ask() {
    try {
      device = match(headset.getConnectedDevices(), address);
      if (device == null) return fallback("no hands-free connection matches the route");
      if (!headset.startVoiceRecognition(device)) {
        asked = "BluetoothHeadset.startVoiceRecognition answered false (it gives no code); " + standing();
        return fallback("the phone refused voice recognition");
      }
      if (headset.isAudioConnected(device)) opened();
      return true;
    } catch (SecurityException denied) {
      asked = "BluetoothHeadset: " + denied;
      return fallback("no Nearby devices permission");
    } catch (RuntimeException failed) {
      asked = "BluetoothHeadset: " + failed;
      return fallback("voice recognition failed: " + failed.getClass().getSimpleName());
    }
  }

  /** What was asked of the platform when it last refused, and what it said, for whoever asks why; or "". */
  String asked = "";

  /** How the phone has this car's hands-free connection now, in words. Android's false says no more. */
  private String standing() {
    try {
      return "the car " + (headset.isVoiceRecognitionSupported(device) ? "supports" : "does not support")
          + " voice recognition by its own word (isVoiceRecognitionSupported), hands-free connection state "
          + headset.getConnectionState(device) + ", its audio link " + (headset.isAudioConnected(device) ? "already open" : "shut");
    } catch (RuntimeException unknown) {
      return "its hands-free standing could not be read: " + unknown.getClass().getSimpleName();
    }
  }

  /** The connected headset whose address is the route's, or the only one when the route has none. */
  static BluetoothDevice match(List<BluetoothDevice> connected, String address) {
    for (BluetoothDevice d : connected)
      if (d.getAddress().equalsIgnoreCase(address)) return d;
    return address.isEmpty() && connected.size() == 1 ? connected.get(0) : null;
  }

  private void opened() {
    if (state != State.OPENING) return;
    main.removeCallbacks(timeout);
    state = State.OPEN;
    // The system routes communication audio to a link it did not open itself; the caller checks.
    main.removeCallbacks(settled);
    main.postDelayed(settled, SETTLE_MS);
  }

  private void settled() {
    if (state != State.OPEN) return;
    report.report(VOICE_RECOGNITION, reopens == 0 ? "opened" : "reopened", routed.ensure(), reopens);
  }

  /**
   * Set by the caller: sends communication audio to the car if the system has not, and says how
   * ("system", "set", or "unrouted" when it could not).
   */
  interface Routed {
    String ensure();
  }

  Routed routed = () -> "system";

  private void timedOut() {
    if (state != State.OPENING) return;
    if (headset != null && device != null && headset.isAudioConnected(device)) {
      opened();
      return;
    }
    if (headset == null && !"silent".equals(lab))
      fallback("no Bluetooth headset service within " + OPEN_MS / 1000 + " s");
    else
      fallback("the car opened no audio within " + OPEN_MS / 1000 + " s");
    reroute.run();
  }

  private void dropped() {
    if (state == State.OPENING) {
      // Some stacks drop and retry while setting up: the timeout decides.
      return;
    }
    if (state != State.OPEN) return;
    long now = SystemClock.elapsedRealtime();
    closes.addLast(now);
    while (!closes.isEmpty() && now - closes.peekFirst() > REOPEN_WINDOW_MS) closes.removeFirst();
    if (closes.size() > MAX_REOPENS) {
      fallback(String.format(Locale.ROOT, "the car closed the audio %d times in %d s", closes.size(),
          REOPEN_WINDOW_MS / 1000));
      reroute.run();
      return;
    }
    // An idle link the car closed: open it again.
    reopens++;
    state = State.IDLE;
    reroute.run();
  }

  private boolean fallback(String reason) {
    main.removeCallbacks(timeout);
    main.removeCallbacks(settled);
    stop();
    state = State.FALLBACK;
    // Told after the caller has routed the call, never from inside its routing.
    int n = reopens;
    main.post(() -> {
      if (!closed) report.report(CALL, reason, "", n);
    });
    return false;
  }

  /** Something else holds the audio (a call): nothing the car does now counts; reopen after. */
  void interrupted() {
    if (state == State.FALLBACK) return;
    main.removeCallbacks(timeout);
    main.removeCallbacks(settled);
    stop();
    state = State.IDLE;
  }

  /** The route left the car (another route won, or the car went): voice recognition ends. */
  void leave() {
    if (state == State.FALLBACK) return;
    main.removeCallbacks(timeout);
    main.removeCallbacks(settled);
    stop();
    state = State.IDLE;
    address = "";
  }

  /** Whether the car's voice-recognition audio link is open. */
  boolean isOpen() {
    return state == State.OPEN;
  }

  /** Whether the mic is open or opening in voice-recognition mode. */
  boolean active() {
    return state == State.OPENING || state == State.OPEN;
  }

  private void stop() {
    BluetoothDevice d = device;
    device = null;
    if (d == null || headset == null) return;
    try {
      headset.stopVoiceRecognition(d);
    } catch (RuntimeException ignored) {
      // Already gone with the connection, or the permission was taken away.
    }
  }

  void close() {
    if (closed) return;
    main.removeCallbacks(timeout);
    main.removeCallbacks(settled);
    stop();
    closed = true;
    try {
      context.unregisterReceiver(audioState);
    } catch (IllegalArgumentException notRegistered) {
      // Never registered.
    }
    if (headset != null) {
      BluetoothAdapter adapter = adapter();
      if (adapter != null) adapter.closeProfileProxy(BluetoothProfile.HEADSET, headset);
      headset = null;
    }
  }

  private BluetoothAdapter adapter() {
    BluetoothManager m = context.getSystemService(BluetoothManager.class);
    return m == null ? null : m.getAdapter();
  }
}
