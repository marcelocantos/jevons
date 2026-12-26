// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.graphics.Bitmap;
import android.graphics.Rect;
import com.google.mlkit.vision.common.InputImage;
import com.google.mlkit.vision.text.Text;
import com.google.mlkit.vision.text.TextRecognition;
import com.google.mlkit.vision.text.TextRecognizer;
import com.google.mlkit.vision.text.latin.TextRecognizerOptions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * The words in a picture, read on the device (ML Kit's Latin recogniser, whose model ships in the
 * app: nothing leaves the phone and nothing is downloaded). Each line comes with where it is, in
 * the picture's pixels, and the module lays them out: a screen's label and its value are two lines
 * side by side.
 */
final class TextReader {
  interface Lines {
    /** The lines, or null when the picture could not be read. */
    void read(List<Object> lines);
  }

  private static TextRecognizer recognizer;

  private TextReader() {}

  static void read(Bitmap picture, Lines then) {
    try {
      synchronized (TextReader.class) {
        if (recognizer == null) recognizer = TextRecognition.getClient(TextRecognizerOptions.DEFAULT_OPTIONS);
      }
      recognizer.process(InputImage.fromBitmap(picture, 0))
          .addOnSuccessListener(text -> then.read(lines(text)))
          .addOnFailureListener(problem -> {
            HostLog.e("TextReader", "text recognition failed: " + problem.getClass().getSimpleName());
            then.read(null);
          });
    } catch (RuntimeException problem) {
      HostLog.e("TextReader", "text recognition unavailable: " + problem.getClass().getSimpleName());
      then.read(null);
    }
  }

  private static List<Object> lines(Text text) {
    List<Object> out = new ArrayList<>();
    for (Text.TextBlock block : text.getTextBlocks())
      for (Text.Line line : block.getLines()) {
        Rect box = line.getBoundingBox();
        if (box == null || line.getText().isEmpty()) continue;
        Map<String, Object> m = map("text", line.getText(), "x", box.left, "y", box.top,
            "width", box.width(), "height", box.height());
        out.add(m);
      }
    return out;
  }
}
