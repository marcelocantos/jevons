// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.*;
import java.util.*;
import java.util.regex.Pattern;

/**
 * The media shape every device capability returns:
 * {data (base64), mime, filename?, width?, height?, duration?}. Plain Java, so the limits and
 * the scaling maths are unit-tested off the device.
 */
final class Media {
  /** The daemon's jevons_push_image limit; larger files answer {error = "too_large"}. */
  static final long MAX_BYTES = 32L * 1024 * 1024;
  /** T3 accepts an image up to this. A larger photo is scaled down, or refused. */
  static final int SEND_IMAGE_BYTES = 10 * 1024 * 1024;
  /** Visually lossless at a fraction of PNG's size; the iPad uses the same quality. */
  static final int JPEG_QUALITY = 85;
  static final String JPEG = "image/jpeg", PNG = "image/png", AUDIO_MP4 = "audio/mp4",
                      TEXT = "text/plain", URI_LIST = "text/uri-list", ANY = "*/*";
  /** Longest filename handed to another app or the system picker. */
  static final int MAX_FILENAME = 120;

  /** A file over MAX_BYTES. */
  static final class TooLarge extends IOException {
    TooLarge() {
      super("too_large");
    }
  }

  private Media() {}

  /**
   * The most pixels of one picture ever decoded here (64 MB as ARGB, and a turn or a scale
   * holds one more copy beside it). A file's size says nothing about this: 100 KB of PNG can
   * claim 64 million pixels.
   */
  static final long MAX_DECODED_PIXELS = 16_000_000L;
  /** A picture whose header claims more than this is not decoded at all. */
  static final long MAX_SOURCE_PIXELS = 268_000_000L;

  /** How a width x height picture is decoded: every sample-th pixel, then width x height. */
  record Decode(int sample, int width, int height) {}

  /**
   * The decode for a picture wanted at most maxPixels on its long edge (0: as it is): the
   * result and what is decoded on the way to it both stay within MAX_DECODED_PIXELS, so a
   * larger picture comes out smaller than asked.
   */
  static Decode decode(int width, int height, double maxPixels) throws TooLarge {
    if ((long) width * height > MAX_SOURCE_PIXELS)
      throw new TooLarge();
    int[] size = fitted(width, height, longest(width, height, maxPixels, MAX_DECODED_PIXELS));
    int longest = Math.max(width, height);
    int sample = sampleSize(longest, Math.max(size[0], size[1]));
    while ((long) (width / sample) * (height / sample) > MAX_DECODED_PIXELS) sample *= 2;
    if (longest / sample < Math.max(size[0], size[1]))
      size = fitted(width, height, longest / sample);
    return new Decode(sample, size[0], size[1]);
  }

  static Map<String, Object> media(
      byte[] data, String mime, String filename, Integer width, Integer height, Double duration)
      throws TooLarge {
    if (data.length > MAX_BYTES)
      throw new TooLarge();
    Map<String, Object> m = map("data", Base64.getEncoder().encodeToString(data), "mime", mime);
    if (filename != null && !filename.isEmpty())
      m.put("filename", filename);
    if (width != null && height != null) {
      m.put("width", width);
      m.put("height", height);
    }
    if (duration != null)
      m.put("duration", duration);
    return m;
  }

  /** The bytes of a media table from a module. Throws when data is missing or not base64. */
  static byte[] bytes(Map<String, Object> media) throws IOException {
    String data = s(media, "data");
    if (data.isEmpty())
      throw new IOException("no data");
    // Base64 is 4 characters per 3 bytes; refuse before decoding something too large.
    if ((long) data.length() / 4 * 3 > MAX_BYTES + 3)
      throw new TooLarge();
    try {
      byte[] out = Base64.getMimeDecoder().decode(data);
      if (out.length > MAX_BYTES)
        throw new TooLarge();
      return out;
    } catch (IllegalArgumentException malformed) {
      throw new IOException("data is not base64");
    }
  }

  /** Reads a whole stream, refusing it once it passes MAX_BYTES. */
  static byte[] read(InputStream in) throws IOException {
    return read(in, MAX_BYTES);
  }
  static byte[] read(InputStream in, long limit) throws IOException {
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    byte[] buffer = new byte[64 * 1024];
    long total = 0;
    for (int n; (n = in.read(buffer)) > 0;) {
      total += n;
      if (total > limit)
        throw new TooLarge();
      out.write(buffer, 0, n);
    }
    return out.toByteArray();
  }

  /** width x height with the long edge at most maxPixels (0 or less: unchanged), at least 1. */
  static int[] fitted(int width, int height, double maxPixels) {
    int longest = Math.max(width, height);
    if (maxPixels <= 0 || longest <= maxPixels)
      return new int[] {width, height};
    double k = maxPixels / longest;
    return new int[] {
        Math.max(1, (int) Math.round(width * k)), Math.max(1, (int) Math.round(height * k))};
  }

  /**
   * The long edge a width x height picture may have under both limits: maxPixels along it and
   * maxArea in all (either 0 or less: no limit). A long screenshot keeps its width this way,
   * where an edge alone would make it unreadable. 0: as it is.
   */
  static double longest(int width, int height, double maxPixels, double maxArea) {
    double area = (double) width * height;
    if (maxArea <= 0 || area <= maxArea)
      return maxPixels;
    double byArea = Math.max(1, Math.floor(Math.max(width, height) * Math.sqrt(maxArea / area)));
    return maxPixels > 0 ? Math.min(maxPixels, byArea) : byArea;
  }

  /** The largest power-of-two decode subsampling that still leaves at least `wanted` pixels. */
  static int sampleSize(int longest, int wanted) {
    int sample = 1;
    while (wanted > 0 && longest / (sample * 2) >= wanted) sample *= 2;
    return sample;
  }

  private static final Pattern MIME_PATTERN =
      Pattern.compile("([a-z0-9][a-z0-9!#$&^_.+-]*|\\*)/([a-z0-9][a-z0-9!#$&^_.+-]*|\\*)");

  /** The MIME patterns a module asked for (e.g. "image/*"), cleaned; nothing valid: any file. */
  static String[] mimeTypes(List<Object> types) {
    Set<String> out = new LinkedHashSet<>();
    for (Object t : types) {
      String mime = str(t).trim().toLowerCase(Locale.ROOT);
      if (!MIME_PATTERN.matcher(mime).matches() || (mime.startsWith("*/") && !mime.equals(ANY)))
        continue;
      if (mime.equals(ANY))
        return new String[] {ANY};
      out.add(mime);
    }
    return out.isEmpty() ? new String[] {ANY} : out.toArray(new String[0]);
  }

  /**
   * What a text field's content is reported as: the images that were read (or why none was), with
   * the field's content_tag as it stood when the content arrived. The module put that tag there to
   * say what the field was for (a conversation); reading the images takes time, and it is the tag
   * from before the reading that says where they belong. A field with no tag reports none.
   */
  static Map<String, Object> tagged(Map<String, Object> result, String tag) {
    if (tag == null)
      return result;
    Map<String, Object> out = new java.util.LinkedHashMap<>(result);
    out.put("tag", tag);
    return out;
  }

  /**
   * Which items of content handed to a text field are images to take, the rest being the
   * field's own to handle. kinds holds, per item, the MIME type of its URI, "" for a URI whose
   * type is unknown, and null for an item with no URI (text). An item is an image when its
   * type says so, or when its type is unknown and the content as a whole is declared to hold
   * images (a keyboard's image, whose provider names no type).
   */
  static boolean[] imageItems(List<String> kinds, boolean declaredImage) {
    boolean[] image = new boolean[kinds.size()];
    for (int i = 0; i < image.length; i++) {
      String kind = kinds.get(i);
      image[i] = kind != null
          && (kind.toLowerCase(Locale.ROOT).startsWith("image/") || (kind.isEmpty() && declaredImage));
    }
    return image;
  }

  /** One MIME type covering all of these: itself, "type/*" when they share a type, else any. */
  static String commonType(String[] types) {
    if (types.length == 0)
      return ANY;
    String first = types[0], top = first.substring(0, Math.max(0, first.indexOf('/')));
    boolean same = true, sameTop = true;
    for (String t : types) {
      same &= t.equals(first);
      sameTop &= t.startsWith(top + "/");
    }
    return same ? first : sameTop && !top.isEmpty() && !top.equals("*") ? top + "/*" : ANY;
  }

  private static final Map<String, String> EXTENSIONS = Map.ofEntries(Map.entry(JPEG, "jpg"),
      Map.entry(PNG, "png"), Map.entry("image/gif", "gif"), Map.entry("image/webp", "webp"),
      Map.entry("image/heic", "heic"), Map.entry("image/heif", "heif"),
      Map.entry("image/svg+xml", "svg"), Map.entry(AUDIO_MP4, "m4a"),
      Map.entry("audio/mpeg", "mp3"), Map.entry("audio/wav", "wav"),
      Map.entry("application/pdf", "pdf"), Map.entry("application/json", "json"),
      Map.entry(TEXT, "txt"), Map.entry("text/csv", "csv"), Map.entry("video/mp4", "mp4"));

  static String extension(String mime) {
    return EXTENSIONS.getOrDefault(str(mime).toLowerCase(Locale.ROOT), "bin");
  }

  /**
   * A safe single-segment filename: the given name without any path, else stem.ext. The
   * extension follows the MIME type when the name is generated.
   */
  static String filename(String given, String stem, String mime) {
    String name = str(given).replaceAll("[\\x00-\\x1f/\\\\:]", "_").replaceAll("^[.\\s]+", "");
    if (name.isBlank())
      name = stem + "." + extension(mime);
    if (name.length() > MAX_FILENAME) {
      int dot = name.lastIndexOf('.');
      String ext = dot > 0 && name.length() - dot <= 10 ? name.substring(dot) : "";
      name = name.substring(0, MAX_FILENAME - ext.length()) + ext;
    }
    return name;
  }

  /** stem.ext with the extension replaced to match a re-encoded MIME type. */
  static String renamed(String filename, String mime) {
    String name = str(filename);
    int dot = name.lastIndexOf('.');
    String stem = dot > 0 ? name.substring(0, dot) : name;
    return (stem.isEmpty() ? "image" : stem) + "." + extension(mime);
  }
}
