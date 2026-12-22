// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothClass;
import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothManager;
import android.bluetooth.BluetoothProfile;
import android.content.Context;
import android.content.pm.PackageManager;
import java.util.*;
import java.util.concurrent.*;

/**
 * host.facts("bluetooth"): the adapter, the bonded devices and who is connected on each audio
 * profile, under the platform's own names; and the table a BluetoothDevice or BluetoothClass in a
 * broadcast's extras becomes.
 *
 * <p>Reading the Bluetooth stack can wait: the adapter's calls block on the Bluetooth process for
 * up to its sync timeout, and a profile's service binds asynchronously. So no read ever runs on
 * the main thread inside a Luau handler (🎯T1461). A read runs on this class's own thread; the
 * module either gets the last snapshot at once, or passes a callback and hears a fresh one.
 *
 * <p>Nothing here decides what a device is. A car is a module's reading of an address, a class
 * and a profile; the host only reports them.
 */
final class Bluetooth {
  static final String PERMISSION = Manifest.permission.BLUETOOTH_CONNECT;
  /** Profiles whose connected devices a read lists, by BluetoothProfile's constant names. */
  static final Map<Integer, String> PROFILES = profiles();
  /** How long a read waits for a profile's service to bind before it reports it as pending. */
  static final long BIND_WAIT_MS = 2000;

  private final Context context;
  private final ExecutorService reader = Executors.newSingleThreadExecutor(r -> {
    Thread t = new Thread(r, "bluetooth");
    t.setDaemon(true);
    return t;
  });
  private final Map<Integer, BluetoothProfile> proxies = new ConcurrentHashMap<>();
  private final Map<Integer, CountDownLatch> binding = new ConcurrentHashMap<>();
  private volatile Map<String, Object> last;
  private volatile boolean closed;

  Bluetooth(Context context) {
    this.context = context;
  }

  private static Map<Integer, String> profiles() {
    Map<Integer, String> m = new LinkedHashMap<>();
    m.put(BluetoothProfile.HEADSET, "headset");
    m.put(BluetoothProfile.A2DP, "a2dp");
    m.put(BluetoothProfile.HEARING_AID, "hearing_aid");
    m.put(BluetoothProfile.LE_AUDIO, "le_audio");
    return Collections.unmodifiableMap(m);
  }

  /** The last snapshot, at once, without touching the stack; a fresh read starts behind it. */
  Map<String, Object> cached() {
    Map<String, Object> now = last;
    read(null);
    if (now != null)
      return now;
    return map("pending", true, "permission", permission());
  }

  /** A fresh snapshot on the Bluetooth thread; done hears it there. */
  void read(java.util.function.Consumer<Map<String, Object>> done) {
    if (closed)
      return;
    try {
      reader.execute(() -> {
        Map<String, Object> snapshot;
        try {
          snapshot = snapshot();
        } catch (RuntimeException unreadable) {
          snapshot = map("error", str(unreadable.getMessage()), "permission", permission());
        }
        last = snapshot;
        if (done != null)
          done.accept(snapshot);
      });
    } catch (RejectedExecutionException closing) {
      // Closed between the check and the call.
    }
  }

  /**
   * Work that may wait on another process, on this class's thread, in the order given. Dropped
   * once closed, as the module it was for is gone.
   */
  void later(Runnable work) {
    if (closed)
      return;
    try {
      reader.execute(work);
    } catch (RejectedExecutionException closing) {
      // Closed between the check and the call.
    }
  }

  String permission() {
    return context.checkSelfPermission(PERMISSION) == PackageManager.PERMISSION_GRANTED
        ? HostSurface.GRANTED
        : HostSurface.DENIED;
  }

  /** Runs on the Bluetooth thread only. */
  private Map<String, Object> snapshot() {
    BluetoothManager manager = context.getSystemService(BluetoothManager.class);
    BluetoothAdapter adapter = manager == null ? null : manager.getAdapter();
    String permission = permission();
    Map<String, Object> m = map("t", System.currentTimeMillis() / 1000.0, "permission", permission);
    if (adapter == null) {
      m.put("present", false);
      return m;
    }
    m.put("present", true);
    int state = adapter.getState();
    m.put("state", name(ADAPTER_STATES, state));
    m.put("enabled", state == BluetoothAdapter.STATE_ON);
    if (!permission.equals(HostSurface.GRANTED) || state != BluetoothAdapter.STATE_ON)
      return m;
    List<Object> bonded = new ArrayList<>();
    try {
      for (BluetoothDevice d : adapter.getBondedDevices())
        bonded.add(device(d));
    } catch (SecurityException refused) {
      m.put("bonded_error", str(refused.getMessage()));
    }
    m.put("bonded", bonded);
    Map<String, Object> connected = new LinkedHashMap<>();
    List<Object> pending = new ArrayList<>();
    for (Map.Entry<Integer, String> p : PROFILES.entrySet()) {
      BluetoothProfile proxy = proxy(adapter, p.getKey());
      if (proxy == null) {
        pending.add(p.getValue());
        continue;
      }
      List<Object> devices = new ArrayList<>();
      try {
        for (BluetoothDevice d : proxy.getConnectedDevices())
          devices.add(device(d));
      } catch (SecurityException | IllegalStateException unreadable) {
        pending.add(p.getValue());
        continue;
      }
      connected.put(p.getValue(), devices);
    }
    m.put("connected", connected);
    if (!pending.isEmpty())
      m.put("pending_profiles", pending);
    return m;
  }

  /** The profile's proxy, binding it once and waiting a bounded time for the first bind. */
  private BluetoothProfile proxy(BluetoothAdapter adapter, int profile) {
    BluetoothProfile ready = proxies.get(profile);
    if (ready != null)
      return ready;
    CountDownLatch bound = binding.computeIfAbsent(profile, key -> {
      CountDownLatch latch = new CountDownLatch(1);
      boolean asked = adapter.getProfileProxy(context, new BluetoothProfile.ServiceListener() {
        @Override
        public void onServiceConnected(int which, BluetoothProfile proxy) {
          if (closed) {
            adapter.closeProfileProxy(which, proxy);
            return;
          }
          proxies.put(which, proxy);
          latch.countDown();
        }
        @Override
        public void onServiceDisconnected(int which) {
          proxies.remove(which);
          binding.remove(which);
        }
      }, profile);
      if (!asked)
        latch.countDown();
      return latch;
    });
    try {
      bound.await(BIND_WAIT_MS, TimeUnit.MILLISECONDS);
    } catch (InterruptedException stopping) {
      Thread.currentThread().interrupt();
    }
    BluetoothProfile proxy = proxies.get(profile);
    if (proxy == null && bound.getCount() == 0)
      binding.remove(profile, bound); // Refused or gone: ask again next read.
    return proxy;
  }

  void close() {
    closed = true;
    reader.shutdownNow();
    BluetoothManager manager = context.getSystemService(BluetoothManager.class);
    BluetoothAdapter adapter = manager == null ? null : manager.getAdapter();
    for (Map.Entry<Integer, BluetoothProfile> p : proxies.entrySet())
      if (adapter != null)
        adapter.closeProfileProxy(p.getKey(), p.getValue());
    proxies.clear();
  }

  // MARK: Devices as tables

  static final Map<Integer, String> ADAPTER_STATES =
      AudioSession.names(BluetoothAdapter.class, "STATE_");
  static final Map<Integer, String> DEVICE_TYPES =
      AudioSession.names(BluetoothDevice.class, "DEVICE_TYPE_");
  static final Map<Integer, String> BOND_STATES = AudioSession.names(BluetoothDevice.class, "BOND_");
  static final Map<Integer, String> MAJOR_CLASSES =
      AudioSession.names(BluetoothClass.Device.Major.class, "");
  static final Map<Integer, String> DEVICE_CLASSES = AudioSession.names(BluetoothClass.Device.class, "");

  static String name(Map<Integer, String> names, int value) {
    String n = names.get(value);
    return n != null ? n : String.valueOf(value);
  }

  /**
   * {address, name?, alias?, type?, bond_state?, class?}. The address needs no permission; the
   * rest need BLUETOOTH_CONNECT and are left out without it. BluetoothDevice.toString() gives an
   * anonymised address on Android 13 and later, so a device is never left to the fallback.
   */
  static Map<String, Object> device(BluetoothDevice d) {
    Map<String, Object> m = map("address", d.getAddress());
    try {
      if (d.getName() != null)
        m.put("name", d.getName());
      if (d.getAlias() != null)
        m.put("alias", d.getAlias());
      m.put("type", name(DEVICE_TYPES, d.getType()));
      m.put("bond_state", name(BOND_STATES, d.getBondState()));
      BluetoothClass c = d.getBluetoothClass();
      if (c != null)
        m.put("class", bluetoothClass(c));
    } catch (SecurityException withoutConnect) {
      // Only the address without BLUETOOTH_CONNECT.
    }
    return m;
  }

  /** {major, device, major_value, device_value}: BluetoothClass.Device(.Major) names, lower case. */
  static Map<String, Object> bluetoothClass(BluetoothClass c) {
    return classTable(c.getMajorDeviceClass(), c.getDeviceClass());
  }
  static Map<String, Object> classTable(int major, int device) {
    return map("major", name(MAJOR_CLASSES, major), "device", name(DEVICE_CLASSES, device),
        "major_value", (double) major, "device_value", (double) device);
  }
}
