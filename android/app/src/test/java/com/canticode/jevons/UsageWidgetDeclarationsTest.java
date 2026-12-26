// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.File;
import java.nio.file.Files;
import java.util.List;
import java.util.Set;
import javax.xml.parsers.DocumentBuilderFactory;
import org.junit.Test;
import org.w3c.dom.Element;

/** Static guards for the widget's declarations. JVM tests cannot run RemoteViews.apply: the emulator is the oracle. */
public final class UsageWidgetDeclarationsTest {
  private static final List<String> LAYOUTS = List.of("usage_widget", "usage_column", "usage_bar",
      "usage_group_label", "usage_spacer", "usage_widget_preview");

  private static String read(String path) throws Exception {
    return new String(Files.readAllBytes(new File(path).toPath()), java.nio.charset.StandardCharsets.UTF_8);
  }

  @Test
  public void widgetIsOfferedOnTheLockScreenAndPickerPreviewIsMarked() throws Exception {
    String info = read("src/main/res/xml/usage_widget.xml");
    assertTrue(info.contains("android:widgetCategory=\"keyguard|home_screen\""));
    assertTrue("no host-driven polling", info.contains("android:updatePeriodMillis=\"0\""));
    assertTrue(read("src/main/res/layout/usage_widget_preview.xml").contains("PREVIEW ONLY · NOT LIVE USAGE"));
  }

  @Test
  public void manifestRegistersTheWidgetAndItsJobWithNothingToPairWith() throws Exception {
    String manifest = read("src/main/AndroidManifest.xml");
    assertTrue(manifest.contains("android:name=\".UsageWidget\""));
    assertTrue("upgrade receiver missing", manifest.contains("android.intent.action.MY_PACKAGE_REPLACED"));
    assertTrue(manifest.contains("android:resource=\"@xml/usage_widget\""));
    int job = manifest.indexOf("android:name=\".UsageWidgetJob\"");
    assertTrue(job > 0);
    assertTrue("only the system may bind the job",
        manifest.substring(job, manifest.indexOf("/>", job)).contains("android.permission.BIND_JOB_SERVICE"));
  }

  @Test
  public void theWidgetHasNoCredentialNetworkPathOrStoreOfItsOwn() throws Exception {
    for (String file : List.of("UsageWidget", "UsageWidgetJob", "UsageRows", "UsageView", "UsageRender", "UsageReplica")) {
      String source = read("src/main/java/com/canticode/jevons/" + file + ".java");
      for (String forbidden : List.of("HttpURLConnection", "okhttp", "CookieManager", "SharedPreferences",
          "openFileOutput", "FileOutputStream", "setRequiredNetworkType", "getSharedPreferences")) {
        assertFalse(file + " must not use " + forbidden, source.contains(forbidden));
      }
    }
    String source = read("src/main/java/com/canticode/jevons/UsageReplica.java");
    assertTrue("it reads the pad's database read-only", source.contains("DeviceSync.openReader("));
    String bridge = read("src/main/cpp/replica.cpp");
    int reader = bridge.indexOf("DeviceSync_openReader(");
    assertTrue(bridge.substring(reader, bridge.indexOf("\n}\n", reader)).contains("SQLITE_OPEN_READONLY"));
    // Closing a file in one SQLite library drops the locks another in the process holds on it.
    assertFalse("only the app's own SQLite opens it", source.contains("android.database"));
  }

  @Test
  public void everyWidgetLayoutContainsOnlyRemoteViewsInflatableClasses() throws Exception {
    Set<String> allowed = Set.of("FrameLayout", "LinearLayout", "RelativeLayout", "GridLayout", "TextView", "ImageView",
        "ProgressBar", "Button", "ImageButton", "Chronometer", "AnalogClock", "ViewFlipper", "StackView",
        "AdapterViewFlipper", "ListView", "GridView");
    for (String name : LAYOUTS) {
      File file = new File("src/main/res/layout/" + name + ".xml");
      check(DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(file).getDocumentElement(), allowed, name);
    }
  }

  private static void check(Element element, Set<String> allowed, String name) {
    assertTrue(name + ": <" + element.getTagName() + "> cannot inflate via RemoteViews", allowed.contains(element.getTagName()));
    var children = element.getChildNodes();
    for (int i = 0; i < children.getLength(); i++)
      if (children.item(i) instanceof Element child) check(child, allowed, name);
  }
}
