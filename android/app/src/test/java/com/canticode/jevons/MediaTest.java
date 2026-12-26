// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.util.*;
import org.junit.Test;

public final class MediaTest {
  @Test
  public void fittedBoundsTheLongEdge() {
    assertArrayEquals(new int[] {2048, 1536}, Media.fitted(4032, 3024, 2048));
    assertArrayEquals(new int[] {1536, 2048}, Media.fitted(3024, 4032, 2048));
    assertArrayEquals(new int[] {100, 1}, Media.fitted(10000, 10, 100));
  }
  @Test
  public void fittedLeavesSmallImagesAndZeroAlone() {
    assertArrayEquals(new int[] {640, 480}, Media.fitted(640, 480, 2048));
    assertArrayEquals(new int[] {4032, 3024}, Media.fitted(4032, 3024, 0));
    assertArrayEquals(new int[] {4032, 3024}, Media.fitted(4032, 3024, -1));
  }
  @Test
  public void anAreaKeepsALongScreenshotsWidth() {
    // Under both limits: as asked.
    assertEquals(16384, Media.longest(1080, 9000, 16384, 12_600_000), 0);
    assertEquals(0, Media.longest(1080, 2400, 0, 12_600_000), 0);
    double edge = Media.longest(8000, 6000, 16384, 12_000_000);
    assertArrayEquals(new int[] {4000, 3000}, Media.fitted(8000, 6000, edge));
    assertEquals(2048, Media.longest(8000, 6000, 2048, 12_000_000), 0);
  }
  @Test
  public void sampleSizeKeepsAtLeastTheWantedPixels() {
    assertEquals(1, Media.sampleSize(4032, 0));
    assertEquals(1, Media.sampleSize(4032, 3000));
    assertEquals(1, Media.sampleSize(4032, 2017));
    assertEquals(2, Media.sampleSize(4032, 2016));
    assertEquals(4, Media.sampleSize(4032, 1000));
    for (int wanted : new int[] {1, 7, 96, 512, 2048})
      assertTrue(4032 / Media.sampleSize(4032, wanted) >= wanted);
  }
  @Test
  public void noPictureIsDecodedPastTheBudget() throws Exception {
    for (int[] claim : new int[][] {{8000, 8000}, {8000, 6000}, {7999, 7999}, {4001, 4001},
             {40000, 100}, {100, 40000}, {16000, 16000}, {4032, 3024}, {1, 1}})
      for (double wanted : new double[] {0, 512, 4096, 16384}) {
        Media.Decode d = Media.decode(claim[0], claim[1], wanted);
        long decoded = (long) (claim[0] / d.sample()) * (claim[1] / d.sample());
        assertTrue(Arrays.toString(claim), decoded <= Media.MAX_DECODED_PIXELS);
        assertTrue(Arrays.toString(claim),
            (long) d.width() * d.height() <= Media.MAX_DECODED_PIXELS * 101 / 100);
        // Never scaled up from what was decoded.
        assertTrue(Math.max(claim[0], claim[1]) / d.sample() >= Math.max(d.width(), d.height()));
      }
    // A camera's picture is decoded as it was asked for.
    assertEquals(new Media.Decode(1, 4032, 3024), Media.decode(4032, 3024, 0));
    assertThrows(Media.TooLarge.class, () -> Media.decode(30000, 30000, 0));
  }
  @Test
  public void mimeTypesAreCleanedAndCollapsed() {
    assertArrayEquals(new String[] {"image/*", "application/pdf"},
        Media.mimeTypes(List.of(" Image/* ", "application/pdf", "image/*")));
    assertArrayEquals(new String[] {"*/*"}, Media.mimeTypes(List.of("image/png", "*/*")));
    assertArrayEquals(new String[] {"*/*"}, Media.mimeTypes(List.of()));
    assertArrayEquals(new String[] {"*/*"}, Media.mimeTypes(List.of("png", "*/png", "")));
    assertArrayEquals(new String[] {"text/plain"}, Media.mimeTypes(List.of("text/plain", 3)));
  }
  @Test
  public void commonTypeCoversEveryType() {
    assertEquals("image/png", Media.commonType(new String[] {"image/png"}));
    assertEquals("image/png", Media.commonType(new String[] {"image/png", "image/png"}));
    assertEquals("image/*", Media.commonType(new String[] {"image/png", "image/jpeg"}));
    assertEquals("*/*", Media.commonType(new String[] {"image/png", "application/pdf"}));
    assertEquals("*/*", Media.commonType(new String[] {}));
  }
  @Test
  public void filenamesStaySingleSegments() {
    assertEquals("photo.jpg", Media.filename(null, "photo", Media.JPEG));
    assertEquals("jevons.bin", Media.filename("", "jevons", "application/x-unknown"));
    assertEquals("_.._secret_passwd", Media.filename("../../secret/passwd", "f", Media.TEXT));
    assertFalse(Media.filename("a/b\\c:d", "f", Media.TEXT).matches(".*[/\\\\:].*"));
    String longName = "x".repeat(300) + ".png";
    String clipped = Media.filename(longName, "f", Media.PNG);
    assertEquals(Media.MAX_FILENAME, clipped.length());
    assertTrue(clipped.endsWith(".png"));
  }
  @Test
  public void renamedFollowsTheEncodedType() {
    assertEquals("IMG_1.jpg", Media.renamed("IMG_1.HEIC", Media.JPEG));
    assertEquals("pasted.png", Media.renamed("pasted.png", Media.PNG));
    assertEquals("image.jpg", Media.renamed("", Media.JPEG));
    assertEquals("m4a", Media.extension(Media.AUDIO_MP4));
  }
  @Test
  public void mediaHasTheDocumentedShape() throws IOException {
    Map<String, Object> m = Media.media(new byte[] {1, 2, 3}, Media.PNG, "a.png", 3, 1, null);
    assertEquals("AQID", m.get("data"));
    assertEquals(Media.PNG, m.get("mime"));
    assertEquals("a.png", m.get("filename"));
    assertEquals(3, m.get("width"));
    assertEquals(1, m.get("height"));
    assertFalse(m.containsKey("duration"));
    Map<String, Object> audio =
        Media.media(new byte[] {1}, Media.AUDIO_MP4, null, null, null, 2.5);
    assertEquals(Set.of("data", "mime", "duration"), audio.keySet());
    assertArrayEquals(new byte[] {1, 2, 3}, Media.bytes(m));
  }
  @Test
  public void oversizedFilesAreRefused() throws IOException {
    byte[] limit = new byte[(int) Media.MAX_BYTES];
    assertEquals(limit.length,
        Media.read(new ByteArrayInputStream(limit)).length);
    assertThrows(Media.TooLarge.class,
        () -> Media.read(new ByteArrayInputStream(new byte[(int) Media.MAX_BYTES + 1])));
    assertThrows(Media.TooLarge.class,
        () -> Media.media(new byte[(int) Media.MAX_BYTES + 1], Media.PNG, null, null, null, null));
    String huge = "A".repeat((int) (Media.MAX_BYTES / 3 * 4 + 16));
    assertThrows(Media.TooLarge.class, () -> Media.bytes(Map.of("data", huge)));
  }
  @Test
  public void malformedDataIsAnErrorNotACrash() {
    assertThrows(IOException.class, () -> Media.bytes(Map.of()));
    IOException e = assertThrows(IOException.class, () -> Media.bytes(Map.of("data", "Q")));
    assertFalse(e instanceof Media.TooLarge);
  }
  /**
   * What a text field that takes images does with content handed to it (a paste, the
   * keyboard's suggestion, a drop): images are taken, and everything else is left to the field,
   * so that plain and rich text are still pasted as text (🎯T153, 🎯T164).
   */
  @Test
  public void onlyImagesAreTakenFromContentHandedToATextField() {
    // Plain text, and rich text (HTML with its plain form): no URI, nothing taken.
    assertArrayEquals(new boolean[] {false}, Media.imageItems(Arrays.asList((String) null), false));
    assertArrayEquals(
        new boolean[] {false, false}, Media.imageItems(Arrays.asList(null, null), false));
    // An image, whatever the case of its type.
    assertArrayEquals(new boolean[] {true}, Media.imageItems(List.of("image/png"), true));
    assertArrayEquals(new boolean[] {true}, Media.imageItems(List.of("IMAGE/JPEG"), false));
    // Words and a picture copied together: the picture is taken and the words are pasted.
    assertArrayEquals(
        new boolean[] {false, true}, Media.imageItems(Arrays.asList(null, "image/webp"), true));
    // A file that is not an image is the field's, as it always was.
    assertArrayEquals(new boolean[] {false}, Media.imageItems(List.of("application/pdf"), false));
    assertArrayEquals(new boolean[] {false}, Media.imageItems(List.of("text/plain"), false));
    // A URI of unknown type is an image only when the content says it holds images.
    assertArrayEquals(new boolean[] {true}, Media.imageItems(List.of(""), true));
    assertArrayEquals(new boolean[] {false}, Media.imageItems(List.of(""), false));
  }

  /** Content put in a field goes back with the tag the field had when it arrived. */
  @Test
  public void contentCarriesTheTagTheFieldHadWhenItArrived() {
    Map<String, Object> read = new HashMap<>();
    read.put("images", List.of("one"));
    Map<String, Object> told = Media.tagged(read, "thread-a");
    assertEquals("thread-a", told.get("tag"));
    assertEquals(List.of("one"), told.get("images"));
    assertFalse("what was read is not changed under whoever holds it", read.containsKey("tag"));
    // A refusal says where it belonged too; a field with no tag reports none.
    assertEquals("thread-a", Media.tagged(Map.of("error", "too_large"), "thread-a").get("tag"));
    assertFalse(Media.tagged(read, null).containsKey("tag"));
  }

  @Test
  public void receivedImagesReportsEveryOmissionEvenWhenSomeSucceed() {
    Map<String, Object> partial = MediaRequests.receivedImages(3, List.of("one"), new IllegalArgumentException("unreadable"));
    assertEquals(List.of("one"), partial.get("images"));
    assertEquals(2, partial.get("omitted"));
    assertEquals("unreadable", partial.get("failure"));
    assertEquals(2, MediaRequests.receivedImages(2, List.of(), new IllegalArgumentException("unreadable")).get("omitted"));
  }
}
