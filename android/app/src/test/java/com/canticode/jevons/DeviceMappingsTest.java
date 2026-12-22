// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import android.os.BatteryManager;
import android.os.Build;
import android.os.PowerManager;
import android.speech.SpeechRecognizer;
import android.view.HapticFeedbackConstants;
import java.util.*;
import org.junit.Test;

/** The pure translations from Android facts to the contract's words and units. */
public final class DeviceMappingsTest {
  @Test
  public void thermalStatusUsesTheFourDocumentedStates() {
    assertEquals("nominal", Power.thermal(PowerManager.THERMAL_STATUS_NONE));
    assertEquals("fair", Power.thermal(PowerManager.THERMAL_STATUS_LIGHT));
    assertEquals("fair", Power.thermal(PowerManager.THERMAL_STATUS_MODERATE));
    assertEquals("serious", Power.thermal(PowerManager.THERMAL_STATUS_SEVERE));
    assertEquals("critical", Power.thermal(PowerManager.THERMAL_STATUS_CRITICAL));
    assertEquals("critical", Power.thermal(PowerManager.THERMAL_STATUS_EMERGENCY));
    assertEquals("critical", Power.thermal(PowerManager.THERMAL_STATUS_SHUTDOWN));
  }
  @Test
  public void powerStateHasTheDocumentedShape() {
    Map<String, Object> charging = Power.state(true, PowerManager.THERMAL_STATUS_NONE, 50, 100,
        BatteryManager.BATTERY_STATUS_CHARGING, BatteryManager.BATTERY_PLUGGED_WIRELESS);
    assertEquals(Map.of("low_power", true, "thermal", "nominal", "battery", 0.5, "charging", true,
                     "plugged", "wireless"),
        charging);
    assertEquals(true, Power.state(false, 0, 100, 100, BatteryManager.BATTERY_STATUS_FULL, 1)
                           .get("charging"));
    assertEquals(false,
        Power.state(false, 0, 20, 100, BatteryManager.BATTERY_STATUS_DISCHARGING, 0).get("charging"));
    // No battery reading at all: battery, charging and plugged are absent, never zero.
    assertEquals(Set.of("low_power", "thermal"),
        Power.state(false, 0, -1, -1, BatteryManager.BATTERY_STATUS_UNKNOWN, -1).keySet());
  }
  @Test
  public void whatTheBatteryIsPluggedIntoKeepsBatteryManagersNames() {
    assertEquals("none", Power.plugged(0));
    assertEquals("ac", Power.plugged(BatteryManager.BATTERY_PLUGGED_AC));
    assertEquals("usb", Power.plugged(BatteryManager.BATTERY_PLUGGED_USB));
    assertEquals("wireless", Power.plugged(BatteryManager.BATTERY_PLUGGED_WIRELESS));
    assertEquals("dock", Power.plugged(BatteryManager.BATTERY_PLUGGED_DOCK));
    // A kind this build does not know arrives by its number, never as "none".
    assertEquals("64", Power.plugged(64));
  }
  @Test
  public void aBluetoothClassKeepsThePlatformsNames() {
    Map<String, Object> car = Bluetooth.classTable(android.bluetooth.BluetoothClass.Device.Major.AUDIO_VIDEO,
        android.bluetooth.BluetoothClass.Device.AUDIO_VIDEO_CAR_AUDIO);
    assertEquals("audio_video", car.get("major"));
    assertEquals("audio_video_car_audio", car.get("device"));
    assertEquals((double) 0x0420, car.get("device_value"));
    assertEquals("an unknown class arrives by its number", "12345",
        Bluetooth.classTable(0x1f00, 12345).get("device"));
    assertEquals("bonded", Bluetooth.name(Bluetooth.BOND_STATES, android.bluetooth.BluetoothDevice.BOND_BONDED));
    assertEquals("dual", Bluetooth.name(Bluetooth.DEVICE_TYPES, android.bluetooth.BluetoothDevice.DEVICE_TYPE_DUAL));
    assertEquals("on", Bluetooth.name(Bluetooth.ADAPTER_STATES, android.bluetooth.BluetoothAdapter.STATE_ON));
    assertEquals(List.of("headset", "a2dp", "hearing_aid", "le_audio"),
        new ArrayList<>(Bluetooth.PROFILES.values()));
  }
  @Test
  public void theNewVerbsAreDeclaredToBundles() {
    assertTrue(Arrays.asList(HostSurface.NAMES).contains("wake_lock"));
    assertTrue(Arrays.asList(HostSurface.NAMES).contains("rehear"));
    assertTrue(Arrays.asList(HostSurface.NAMES).contains("confirm_phrase"));
    for (String capability : List.of("bluetooth", "facts_callback", "wake_lock", "rehear"))
      assertTrue(capability, Arrays.asList(HostSurface.CAPABILITIES).contains(capability));
    assertTrue(Arrays.asList(HostSurface.SECTIONS).containsAll(List.of("bluetooth", "keyguard", "power")));
  }
  @Test
  public void everyDocumentedHapticKindHasFeedback() {
    for (String kind : List.of("selection", "light", "medium", "heavy", "success", "warning",
             "error", "alignment", "path_complete")) {
      assertNotEquals(kind, Haptics.NONE, Haptics.constant(kind, Build.VERSION_CODES.TIRAMISU));
      assertNotEquals(
          kind, Haptics.NONE, Haptics.constant(kind, Build.VERSION_CODES.UPSIDE_DOWN_CAKE));
    }
    assertEquals(Haptics.NONE, Haptics.constant("thunder", Build.VERSION_CODES.BAKLAVA));
    assertEquals(Haptics.NONE, Haptics.constant(null, Build.VERSION_CODES.BAKLAVA));
    assertEquals(HapticFeedbackConstants.REJECT,
        Haptics.constant("error", Build.VERSION_CODES.TIRAMISU));
    // Android 13 has no segment ticks; selection falls back to the clock tick.
    assertEquals(HapticFeedbackConstants.CLOCK_TICK,
        Haptics.constant("selection", Build.VERSION_CODES.TIRAMISU));
    assertEquals(HapticFeedbackConstants.SEGMENT_TICK,
        Haptics.constant("selection", Build.VERSION_CODES.UPSIDE_DOWN_CAKE));
  }
  @Test
  public void speechErrorsUseTheContractsWords() {
    assertEquals("denied", Speech.error(SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS));
    assertEquals("unavailable", Speech.error(SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE));
    assertEquals("unavailable", Speech.error(SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED));
    assertEquals("no speech was recognised", Speech.error(SpeechRecognizer.ERROR_NO_MATCH));
    assertFalse(Speech.error(Integer.MAX_VALUE).isEmpty());
    assertEquals("en-AU", Speech.languageTag(" en_AU "));
    assertEquals("", Speech.languageTag(null));
  }
  @Test
  public void aListenThatRequiresTheDevicesRecogniserNeverGetsAnother() {
    assertEquals(Speech.Recogniser.ON_DEVICE, Speech.recogniser(true, true, true));
    assertEquals(Speech.Recogniser.NONE, Speech.recogniser(true, true, false));
    assertEquals(Speech.Recogniser.NONE, Speech.recogniser(true, false, false));
    assertEquals(Speech.Recogniser.ON_DEVICE, Speech.recogniser(false, true, true));
    assertEquals(Speech.Recogniser.DEFAULT, Speech.recogniser(false, true, false));
    assertEquals(Speech.Recogniser.DEFAULT, Speech.recogniser(false, false, true));
  }
  @Test
  public void onlyTheOwnersChoiceReachesTheNetworkRecogniser() {
    assertEquals(Speech.Recogniser.ON_DEVICE, Speech.recogniserFor(false, true));
    assertEquals("no fallback to the network", Speech.Recogniser.NONE, Speech.recogniserFor(false, false));
    assertEquals(Speech.Recogniser.DEFAULT, Speech.recogniserFor(true, true));
    assertEquals(Speech.Recogniser.DEFAULT, Speech.recogniserFor(true, false));
  }
  @Test
  public void theOwnersMediaIsMutedOnlyWhenTheyChoseIt() {
    for (int stream : Speech.streams(false))
      assertNotEquals("media is not muted unasked", Speech.MEDIA_STREAM, stream);
    assertEquals(Speech.TONE_STREAMS.length + 1, Speech.streams(true).length);
    assertEquals(Speech.MEDIA_STREAM, Speech.streams(true)[Speech.TONE_STREAMS.length]);
  }
  @Test
  public void aVoiceThatNeedsTheNetworkOrIsUnknownSaysNothing() {
    assertTrue(Speaker.local(true, false));
    assertFalse(Speaker.local(true, true));
    assertFalse(Speaker.local(false, false));
  }
  @Test
  public void hintsAreCleanedAndBounded() {
    assertEquals(List.of("Jevons", "Spyder"), Speech.hints(List.of(" Jevons ", "", "Spyder", "Jevons")));
    assertTrue(Speech.hints(null).isEmpty());
    List<Object> many = new ArrayList<>();
    for (int i = 0; i < 300; i++) many.add("word" + i);
    assertEquals(Speech.MAX_HINTS, Speech.hints(many).size());
  }
  @Test
  public void aRefilledListStaysWhereItWasScrolled() {
    assertEquals(400, PadViews.restoredOffset(400, 2000, 600));
    assertEquals(1400, PadViews.restoredOffset(1800, 2000, 600));
    assertEquals(0, PadViews.restoredOffset(400, 500, 600));
  }
  @Test
  public void theChildThatTravelledIsTheOneWhoseRemovalLeavesTheOrdersEqual() {
    assertEquals("c", PadViews.traveller(List.of("a", "b", "c"), List.of("c", "a", "b")));
    assertEquals("a", PadViews.traveller(List.of("a", "b", "c"), List.of("b", "c", "a")));
    assertNull(PadViews.traveller(List.of("a", "b", "c"), List.of("a", "b", "c")));
    assertNull("an arrival moves nobody", PadViews.traveller(List.of("a", "b"), List.of("a", "x", "b")));
    assertNull("a departure moves nobody", PadViews.traveller(List.of("a", "b", "c"), List.of("a", "c")));
    assertNull("several moved", PadViews.traveller(List.of("a", "b", "c", "d"), List.of("d", "c", "b", "a")));
    assertEquals("d", PadViews.traveller(List.of("a", "b", "d"), List.of("d", "x", "a", "b")));
  }
  @Test
  public void aContinuousListenJoinsItsSessionsAndPassesOverSilence() {
    assertEquals("one two", Speech.joined("one", "two"));
    assertEquals("two", Speech.joined("", "two"));
    assertEquals("one", Speech.joined("one", ""));
    assertTrue(Speech.passing(SpeechRecognizer.ERROR_NO_MATCH));
    assertTrue(Speech.passing(SpeechRecognizer.ERROR_SPEECH_TIMEOUT));
    assertTrue(Speech.passing(SpeechRecognizer.ERROR_RECOGNIZER_BUSY));
    assertFalse(Speech.passing(SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS));
    assertFalse(Speech.passing(SpeechRecognizer.ERROR_AUDIO));
  }
  @Test
  public void spokenRateAndLengthStayWithinTheEngines() {
    assertEquals(Speaker.NORMAL_RATE, Speaker.rate(0), 0);
    assertEquals(Speaker.NORMAL_RATE, Speaker.rate(Double.NaN), 0);
    assertEquals(1.25f, Speaker.rate(1.25), 0);
    assertEquals(Speaker.MAX_RATE, Speaker.rate(9), 0);
    assertEquals(Speaker.MIN_RATE, Speaker.rate(0.1), 0);
    assertEquals("abc", Speaker.bounded("abcdef", 3));
    assertEquals("abc", Speaker.bounded("abc", 3));
  }
  /** Constants that share a value, as AUDIOFOCUS_GAIN and AUDIOFOCUS_REQUEST_GRANTED do. */
  public static final class Aliased {
    public static final int FOCUS_GAIN = 1, FOCUS_REQUEST_GRANTED = 1, FOCUS_NONE = 0,
                            FOCUS_REQUEST_FAILED = 0;
  }
  @Test
  public void everyConstantIsFoundByItsOwnNameWhenAnotherSharesItsValue() {
    Map<Integer, String> names = AudioSession.names(Aliased.class, "FOCUS_");
    assertEquals(Integer.valueOf(1), AudioSession.value(names, "gain"));
    assertEquals(Integer.valueOf(1), AudioSession.value(names, "request_granted"));
    assertEquals(Integer.valueOf(0), AudioSession.value(names, "none"));
    assertEquals(Integer.valueOf(0), AudioSession.value(names, "REQUEST_FAILED"));
    assertNull(AudioSession.value(names, "loss"));
    // Described by one name each, as before.
    assertEquals(2, names.size());
  }
}
