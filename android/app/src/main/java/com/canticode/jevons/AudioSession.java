// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.Context;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.media.*;
import android.media.session.MediaSession;
import android.media.session.PlaybackState;
import android.os.Handler;
import android.os.SystemClock;
import java.lang.reflect.Field;
import java.lang.reflect.Modifier;
import java.util.*;

/**
 * The audio session as the platform has it: where sound goes, what else is playing, who
 * holds the focus, how loud each stream is. Facts are read with host.facts("audio"), changes
 * arrive on host.watch("audio"), and host.audio_session, host.set_volume, host.tone and
 * host.media_session ask the platform for what a module wants. Every name is the platform's own,
 * lower-cased: a device type is AudioDeviceInfo.TYPE_BLUETOOTH_A2DP as "bluetooth_a2dp", a stream
 * AudioManager.STREAM_MUSIC as "music". What any of it means for a voice conversation is Luau's.
 *
 * <p>Bluetooth device names are left out: reading them needs a permission the owner is prompted
 * for.
 */
final class AudioSession {
  /** A generated tone's sample rate and loudest sample. */
  static final int TONE_RATE = 44_100, TONE_PEAK = Short.MAX_VALUE;
  static final int MAX_TONE_MS = 5_000;
  private final PadSession session;
  private final AudioManager audio;
  private final Map<Integer, String> deviceTypes = names(AudioDeviceInfo.class, "TYPE_");
  private final Map<Integer, String> streams = names(AudioManager.class, "STREAM_");
  private final Map<Integer, String> modes = names(AudioManager.class, "MODE_");
  private final Map<Integer, String> focusChanges = names(AudioManager.class, "AUDIOFOCUS_");
  private AudioFocusRequest focus;
  private boolean watching;
  private MediaSession media;
  private final AudioDeviceCallback devices = new AudioDeviceCallback() {
    @Override
    public void onAudioDevicesAdded(AudioDeviceInfo[] added) {
      session.surface.system("audio", "devices_added", map("devices", describe(added)));
    }
    @Override
    public void onAudioDevicesRemoved(AudioDeviceInfo[] removed) {
      session.surface.system("audio", "devices_removed", map("devices", describe(removed)));
    }
  };

  AudioSession(PadSession session) {
    this.session = session;
    audio = session.context.getSystemService(AudioManager.class);
  }

  /**
   * The public int constants of a class whose names begin with prefix, by value, lower-cased:
   * one name per value to describe it. Constants that share a value (AUDIOFOCUS_GAIN and
   * AUDIOFOCUS_REQUEST_GRANTED are both 1) are each still found by their own name (value).
   */
  static Map<Integer, String> names(Class<?> owner, String prefix) {
    Names out = new Names();
    for (Field f : owner.getFields()) {
      if (!Modifier.isStatic(f.getModifiers()) || f.getType() != int.class
          || !f.getName().startsWith(prefix))
        continue;
      try {
        String name = f.getName().substring(prefix.length()).toLowerCase(Locale.ROOT);
        int v = f.getInt(null);
        out.putIfAbsent(v, name);
        out.byName.put(name, v);
      } catch (IllegalAccessException | RuntimeException hidden) {
        // Not a constant a module can name.
      }
    }
    return out;
  }
  /** names(): every constant's name kept, for value(), beside the one name per value. */
  private static final class Names extends HashMap<Integer, String> {
    final Map<String, Integer> byName = new HashMap<>();
  }
  /** The value of the constant a module named (case and prefix aside), or null. */
  static Integer value(Map<Integer, String> names, Object wanted) {
    if (wanted instanceof Number)
      return ((Number) wanted).intValue();
    String name = str(wanted).toLowerCase(Locale.ROOT);
    if (names instanceof Names)
      return ((Names) names).byName.get(name);
    for (Map.Entry<Integer, String> e : names.entrySet())
      if (e.getValue().equals(name))
        return e.getKey();
    return null;
  }

  private List<Object> describe(AudioDeviceInfo[] list) {
    List<Object> out = new ArrayList<>();
    for (AudioDeviceInfo d : list)
      out.add(map("type", deviceTypes.getOrDefault(d.getType(), String.valueOf(d.getType())), "id",
          (double) d.getId(), "sink", d.isSink(), "source", d.isSource()));
    return out;
  }

  /** host.facts("audio"). */
  Map<String, Object> facts() {
    if (audio == null)
      return map();
    Map<String, Object> volume = new LinkedHashMap<>();
    for (Map.Entry<Integer, String> e : streams.entrySet()) {
      try {
        int max = audio.getStreamMaxVolume(e.getKey());
        if (max > 0)
          volume.put(e.getValue(), map("level", audio.getStreamVolume(e.getKey()) / (double) max,
              "steps", (double) max, "muted", audio.isStreamMute(e.getKey())));
      } catch (RuntimeException notAStream) {
        // A constant that is not a stream this device has.
      }
    }
    Map<String, Object> f = map("outputs", describe(audio.getDevices(AudioManager.GET_DEVICES_OUTPUTS)),
        "inputs", describe(audio.getDevices(AudioManager.GET_DEVICES_INPUTS)), "volume", volume,
        "ringer", ringer(audio.getRingerMode()), "other_playing", audio.isMusicActive(), "mode",
        modes.getOrDefault(audio.getMode(), String.valueOf(audio.getMode())), "mic_muted",
        audio.isMicrophoneMute());
    // What is sounding now, any app's, by usage: "assistance_navigation_guidance".
    Map<Integer, String> usages = names(AudioAttributes.class, "USAGE_");
    List<Object> playing = new ArrayList<>();
    for (AudioPlaybackConfiguration p : audio.getActivePlaybackConfigurations()) {
      int usage = p.getAudioAttributes().getUsage();
      playing.add(usages.getOrDefault(usage, String.valueOf(usage)));
    }
    f.put("playing", playing);
    AudioDeviceInfo route = audio.getCommunicationDevice();
    if (route != null)
      f.put("route", describe(new AudioDeviceInfo[] {route}).get(0));
    // Where the system would send what Jevons says now (Speaker, AudioHost: the same usage).
    int usage = (session.backgroundAudio() || PadCallService.onCall()) ? AudioAttributes.USAGE_VOICE_COMMUNICATION : AudioAttributes.USAGE_MEDIA;
    List<Object> speech = new ArrayList<>();
    for (AudioDeviceInfo d : audio.getAudioDevicesForAttributes(new AudioAttributes.Builder()
             .setUsage(usage).setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build()))
      speech.add(deviceTypes.getOrDefault(d.getType(), String.valueOf(d.getType())));
    f.put("speech", map("usage", usages.getOrDefault(usage, String.valueOf(usage)), "outputs", speech));
    return f;
  }
  private static String ringer(int mode) {
    return mode == AudioManager.RINGER_MODE_SILENT    ? "silent"
        : mode == AudioManager.RINGER_MODE_VIBRATE ? "vibrate"
                                                   : "normal";
  }

  private final AudioManager.OnCommunicationDeviceChangedListener routes = this::routed;
  private final AudioManager.OnModeChangedListener modeChanges = this::modeChanged;

  private void routed(AudioDeviceInfo device) {
    session.surface.system("audio", "route",
        device == null ? map() : map("route", describe(new AudioDeviceInfo[] {device}).get(0)));
  }

  private void modeChanged(int mode) {
    session.surface.system("audio", "mode", map("mode", modes.getOrDefault(mode, String.valueOf(mode))));
  }

  /**
   * host.watch("audio", on): device changes, the communication route (as facts has it; none: {})
   * and the audio mode; the rest of audio arrives as broadcasts.
   */
  void watch(boolean on) {
    if (audio == null || on == watching)
      return;
    watching = on;
    if (on) {
      audio.registerAudioDeviceCallback(devices, new Handler(session.main.getLooper()));
      audio.addOnCommunicationDeviceChangedListener(session.context.getMainExecutor(), routes);
      audio.addOnModeChangedListener(session.context.getMainExecutor(), modeChanges);
    } else {
      audio.unregisterAudioDeviceCallback(devices);
      audio.removeOnCommunicationDeviceChangedListener(routes);
      audio.removeOnModeChangedListener(modeChanges);
    }
  }

  /**
   * host.audio_session({mode?, route?, focus?, usage?, content_type?, mic_muted?}): mode is an
   * AudioManager.MODE_* name; route an AudioDeviceInfo.TYPE_* name to send communication audio
   * to (or false to clear it); focus "gain", "gain_transient", "gain_transient_may_duck",
   * "gain_transient_exclusive" or "none". Answers {ok} with what could not be done under `failed`.
   */
  Map<String, Object> configure(Map<String, Object> wanted) {
    if (audio == null)
      return map("error", PadSession.UNAVAILABLE);
    List<Object> failed = new ArrayList<>();
    if (wanted.containsKey("mode")) {
      Integer mode = value(modes, wanted.get("mode"));
      if (mode == null)
        failed.add("mode");
      else
        audio.setMode(mode);
    }
    if (wanted.containsKey("route")) {
      Object route = wanted.get("route");
      if (!(route instanceof String) && !(route instanceof Number))
        audio.clearCommunicationDevice();
      else {
        Integer type = value(deviceTypes, route);
        boolean set = false;
        for (AudioDeviceInfo d : audio.getAvailableCommunicationDevices())
          if (type != null && d.getType() == type && !set)
            set = audio.setCommunicationDevice(d);
        if (!set)
          failed.add("route");
      }
    }
    if (wanted.containsKey("mic_muted"))
      audio.setMicrophoneMute(yes(wanted.get("mic_muted")));
    if (wanted.containsKey("focus")) {
      String kind = s(wanted, "focus");
      if (focus != null) {
        audio.abandonAudioFocusRequest(focus);
        focus = null;
      }
      if (!kind.isEmpty() && !kind.equals("none")) {
        Integer gain = value(focusChanges, kind);
        Integer usage = value(names(AudioAttributes.class, "USAGE_"), wanted.getOrDefault("usage", "assistant"));
        Integer content = value(names(AudioAttributes.class, "CONTENT_TYPE_"),
            wanted.getOrDefault("content_type", "speech"));
        if (gain == null || usage == null || content == null)
          failed.add("focus");
        else {
          focus = new AudioFocusRequest.Builder(gain)
                      .setAudioAttributes(new AudioAttributes.Builder()
                                              .setUsage(usage)
                                              .setContentType(content)
                                              .build())
                      .setOnAudioFocusChangeListener(
                          change
                              -> session.surface.system("audio", "focus",
                                  map("change", focusChanges.getOrDefault(change, String.valueOf(change)))),
                          new Handler(session.main.getLooper()))
                      .build();
          if (audio.requestAudioFocus(focus) != AudioManager.AUDIOFOCUS_REQUEST_GRANTED) {
            failed.add("focus");
            focus = null;
          }
        }
      }
    }
    Map<String, Object> answer = map("ok", failed.isEmpty());
    if (!failed.isEmpty())
      answer.put("failed", failed);
    return answer;
  }

  /** host.set_volume({stream?, level, show_ui?}): level 0..1 of the stream's range. */
  Map<String, Object> setVolume(Map<String, Object> wanted) {
    Integer stream = value(streams, wanted.getOrDefault("stream", "music"));
    if (audio == null || stream == null)
      return map("error", PadSession.UNAVAILABLE);
    try {
      int max = audio.getStreamMaxVolume(stream);
      int level = (int) Math.round(Math.max(0, Math.min(1, n(wanted, "level", 0))) * max);
      audio.setStreamVolume(stream, level, yes(wanted.get("show_ui")) ? AudioManager.FLAG_SHOW_UI : 0);
      return map("ok", true, "level", audio.getStreamVolume(stream) / (double) Math.max(1, max));
    } catch (RuntimeException refused) {
      // Do Not Disturb refuses changes to some streams.
      return map("error", PadSession.DENIED);
    }
  }

  /**
   * host.tone(name | {hz, ms, volume?}): a ToneGenerator.TONE_* tone by name ("prop_beep"), or
   * a sine wave made here. Fire and forget.
   */
  void tone(Object wanted) {
    int epoch = toneEpoch;
    // The tone is the asking state's: it ends with it (releaseOwnedBy), and one still being made
    // when its state is no longer current is not played.
    Luau owner = session.vm;
    if (wanted instanceof String) {
      Integer tone = value(names(ToneGenerator.class, "TONE_"), wanted);
      if (tone == null)
        return;
      try {
        ToneGenerator generator = new ToneGenerator(AudioManager.STREAM_MUSIC, ToneGenerator.MAX_VOLUME);
        generator.startTone(tone);
        tones.put(generator, owner);
        session.main.postDelayed(() -> {
          if (tones.remove(generator) != null)
            generator.release();
        }, MAX_TONE_MS);
      } catch (RuntimeException noTrack) {
        HostLog.w("AudioSession", "tone", noTrack);
      }
      return;
    }
    Map<String, Object> spec = obj(wanted);
    double hz = n(spec, "hz", 880), volume = Math.max(0, Math.min(1, n(spec, "volume", 0.5)));
    int ms = (int) Math.max(1, Math.min(MAX_TONE_MS, n(spec, "ms", 120)));
    int usage = (session.backgroundAudio() || PadCallService.onCall()) ? AudioAttributes.USAGE_VOICE_COMMUNICATION
                                          : AudioAttributes.USAGE_ASSISTANCE_SONIFICATION;
    // {lead = seconds}: an inaudible lead-in (LeadIn's dither) in the same track before the tone,
    // for an output that wakes slowly.
    int lead = (int) (TONE_RATE * LeadIn.millis(n(spec, "lead", 0)) / 1000);
    session.media.execute(() -> {
      int tone = TONE_RATE * ms / 1000;
      int count = lead + tone;
      short[] samples = new short[count];
      java.util.Random dither = new java.util.Random();
      for (int i = 0; i < lead; i++)
        samples[i] = (short) (dither.nextInt(2 * LeadIn.DITHER + 1) - LeadIn.DITHER);
      // A short fade at each end, so the tone does not click.
      int ramp = Math.min(tone / 2, TONE_RATE / 200);
      for (int i = 0; i < tone; i++) {
        double envelope = Math.min(1, Math.min(i, tone - 1 - i) / (double) Math.max(1, ramp));
        samples[lead + i] = (short) (Math.sin(2 * Math.PI * hz * i / TONE_RATE) * TONE_PEAK * volume * envelope);
      }
      try {
        AudioTrack track = new AudioTrack.Builder()
                               .setAudioAttributes(new AudioAttributes.Builder()
                                                       .setUsage(usage)
                                                       .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                                                       .build())
                               .setAudioFormat(new AudioFormat.Builder()
                                                   .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                                                   .setSampleRate(TONE_RATE)
                                                   .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                                                   .build())
                               .setTransferMode(AudioTrack.MODE_STATIC)
                               .setBufferSizeInBytes(count * 2)
                               .build();
        track.write(samples, 0, count);
        session.main.post(() -> {
          if (epoch != toneEpoch || owner != session.vm || !session.audioAllowed()) {
            track.release();
            return;
          }
          try {
            track.play();
          } catch (RuntimeException problem) {
            track.release();
            HostLog.w("AudioSession", "play tone", problem);
            return;
          }
          tracks.put(track, owner);
          session.main.postDelayed(() -> {
            if (tracks.remove(track) != null)
              track.release();
          }, ms + lead * 1000L / TONE_RATE + 500L);
        });
      } catch (RuntimeException noTrack) {
        HostLog.w("AudioSession", "tone", noTrack);
      }
    });
  }

  // A built-in, bounded signal can outlast teardown. No clip, text or
  // open-ended playback can follow the conversation into the background.
  static void finalTone(String name) {
    Integer tone = value(names(ToneGenerator.class, "TONE_"), name);
    if (tone == null) return;
    try {
      ToneGenerator generator = new ToneGenerator(AudioManager.STREAM_VOICE_CALL, ToneGenerator.MAX_VOLUME);
      new Handler(android.os.Looper.getMainLooper()).postDelayed(generator::release, MAX_TONE_MS);
      generator.startTone(tone, MAX_TONE_MS);
    } catch (RuntimeException problem) {
      HostLog.w("AudioSession", "final tone", problem);
    }
  }

  /** The last art drawn for the media session, by the key the module gave it. */
  private String artKey;
  private Bitmap art;
  private Map<String, Object> mediaSpec;
  private DisplayList painter;
  /** The largest art drawn, in pixels a side: the car is sent it over Bluetooth. */
  static final int MAX_ART = 512;

  /**
   * host.media_session({title?, artist?, album?, art?, state?, actions?} | nil): a media
   * session, so headset, watch and car buttons reach the module as on_system {source = "media",
   * name = "play" | "pause" | "stop" | "next" | "previous" | "media_button"}, and what it says
   * shows where the platform shows what is playing (a car's screen, over Bluetooth). state is a
   * PlaybackState.STATE_* name; actions are PlaybackState.ACTION_* names. art is {key, size,
   * ops}: a display list (as a drawing's) drawn on a size-pixel square, kept by key, so a later
   * spec with the same key and no ops reuses it. nil ends it.
   */
  void mediaSession(Object wanted) {
    if (!(wanted instanceof Map)) {
      if (media != null)
        media.release();
      media = null;
      mediaSpec = null;
      return;
    }
    Map<String, Object> spec = obj(wanted);
    if (media != null && spec.equals(mediaSpec))
      return;
    mediaSpec = new LinkedHashMap<>(spec);
    if (media == null) {
      media = new MediaSession(session.context, "jevons");
      media.setCallback(new MediaSession.Callback() {
        private void tell(String name) {
          session.surface.system("media", name, map());
        }
        @Override
        public void onPlay() {
          tell("play");
        }
        @Override
        public void onPause() {
          tell("pause");
        }
        @Override
        public void onStop() {
          tell("stop");
        }
        @Override
        public void onSkipToNext() {
          tell("next");
        }
        @Override
        public void onSkipToPrevious() {
          tell("previous");
        }
      }, new Handler(session.main.getLooper()));
    }
    long actions = 0;
    Map<Long, String> known = new HashMap<>();
    for (Field f : PlaybackState.class.getFields())
      if (f.getName().startsWith("ACTION_") && f.getType() == long.class)
        try {
          known.put(f.getLong(null), f.getName().substring("ACTION_".length()).toLowerCase(Locale.ROOT));
        } catch (IllegalAccessException hidden) {
          // Not a constant a module can name.
        }
    List<Object> asked = list(spec.get("actions"));
    for (Map.Entry<Long, String> e : known.entrySet())
      if (asked.contains(e.getValue()))
        actions |= e.getKey();
    Integer state = value(names(PlaybackState.class, "STATE_"), spec.getOrDefault("state", "paused"));
    media.setPlaybackState(new PlaybackState.Builder()
                               .setActions(actions)
                               .setState(state == null ? PlaybackState.STATE_PAUSED : state,
                                   PlaybackState.PLAYBACK_POSITION_UNKNOWN, 1f, SystemClock.elapsedRealtime())
                               .build());
    MediaMetadata.Builder metadata = new MediaMetadata.Builder()
                                         .putString(MediaMetadata.METADATA_KEY_TITLE, s(spec, "title"))
                                         .putString(MediaMetadata.METADATA_KEY_ARTIST, s(spec, "artist"));
    if (!s(spec, "album").isEmpty())
      metadata.putString(MediaMetadata.METADATA_KEY_ALBUM, s(spec, "album"));
    Bitmap picture = art(obj(spec.get("art")));
    if (picture != null)
      metadata.putBitmap(MediaMetadata.METADATA_KEY_ALBUM_ART, picture);
    media.setMetadata(metadata.build());
    media.setActive(true);
  }

  /** The art a spec asks for: drawn when its key is new and it brings ops, else the last kept. */
  private Bitmap art(Map<String, Object> wanted) {
    String key = s(wanted, "key");
    if (key.isEmpty())
      return null;
    if (key.equals(artKey))
      return art;
    List<Object> ops = list(wanted.get("ops"));
    if (ops.isEmpty())
      return null;
    int size = (int) Math.max(16, Math.min(MAX_ART, n(wanted, "size", 256)));
    try {
      Bitmap drawn = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888);
      if (painter == null)
        painter = new DisplayList(session);
      painter.draw(new Canvas(drawn), ops, 0);
      artKey = key;
      art = drawn;
      return drawn;
    } catch (RuntimeException problem) {
      HostLog.w("AudioSession", "media art", problem);
      return null;
    }
  }

  /** Tones playing now, each with the Luau state that asked for it. */
  private int toneEpoch;
  private final Map<ToneGenerator, Luau> tones = new HashMap<>();
  private final Map<AudioTrack, Luau> tracks = new HashMap<>();

  /** A state is gone: the tones it asked for stop; another state's play on. */
  void releaseOwnedBy(Luau gone) {
    for (Iterator<Map.Entry<ToneGenerator, Luau>> it = tones.entrySet().iterator(); it.hasNext();) {
      Map.Entry<ToneGenerator, Luau> e = it.next();
      if (e.getValue() == gone) {
        e.getKey().release();
        it.remove();
      }
    }
    for (Iterator<Map.Entry<AudioTrack, Luau>> it = tracks.entrySet().iterator(); it.hasNext();) {
      Map.Entry<AudioTrack, Luau> e = it.next();
      if (e.getValue() == gone) {
        e.getKey().release();
        it.remove();
      }
    }
  }

  /**
   * The audio settings the current state asks for, after `from`'s (HostSurface.reconcile): what
   * `to` asks is applied, and what only `from` asked goes back to the system's own (no focus,
   * mode normal, no route, the microphone on).
   */
  void hold(Map<String, Object> from, Map<String, Object> to) {
    if (audio == null)
      return;
    Map<String, Object> apply = new LinkedHashMap<>(to);
    if (from.containsKey("focus") && !to.containsKey("focus"))
      apply.put("focus", "none");
    if (from.containsKey("mode") && !to.containsKey("mode"))
      apply.put("mode", "normal");
    if (from.containsKey("route") && !to.containsKey("route"))
      apply.put("route", false);
    if (from.containsKey("mic_muted") && !to.containsKey("mic_muted"))
      apply.put("mic_muted", false);
    if (!apply.isEmpty())
      configure(apply);
  }

  void reset() {
    watch(false);
    releaseOutput();
  }

  void releaseOutput() {
    toneEpoch++;
    for (ToneGenerator tone : tones.keySet())
      tone.release();
    tones.clear();
    for (AudioTrack track : tracks.keySet())
      track.release();
    tracks.clear();
    mediaSession(null);
    if (focus != null && audio != null)
      audio.abandonAudioFocusRequest(focus);
    focus = null;
  }
}
