// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.assertTrue;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Stream;
import org.junit.Test;

/**
 * The class of fault where a host feature checks a permission the build never declares, or
 * declares one that nothing ever asks for (live location: the owner saw no prompt and Settings
 * had nothing to allow). Three rules, read from the sources, no device needed:
 *
 * <ol>
 *   <li>Every permission the code names is declared in the manifest.
 *   <li>Every foreground-service type the code starts has its FOREGROUND_SERVICE_* permission and
 *       a service entry with that type.
 *   <li>Every runtime permission the manifest declares is asked for somewhere: by Java through
 *       the request path, or by the Luau bundle through system.permission(name, true).
 * </ol>
 *
 * A permission that is declared and deliberately never asked for needs a line in {@link
 * #NEVER_ASKED} saying who grants it and how.
 */
public class PermissionDeclarationsTest {
  private static final Path MAIN = Paths.get("src/main");
  private static final Path BUNDLE = Paths.get("../../internal/padmod/bundle");
  private static final String PREFIX = "android.permission.";

  /** Runtime ("dangerous") permissions Android prompts for. */
  private static final Set<String> RUNTIME = Set.of(
      "ACCESS_FINE_LOCATION", "ACCESS_COARSE_LOCATION", "ACCESS_BACKGROUND_LOCATION",
      "RECORD_AUDIO", "CAMERA", "READ_CONTACTS", "POST_NOTIFICATIONS", "READ_MEDIA_IMAGES",
      "READ_MEDIA_VISUAL_USER_SELECTED", "BLUETOOTH_CONNECT");

  /** Declared runtime permissions nothing asks for, and why that is acceptable. */
  static final java.util.Map<String, String> NEVER_ASKED = java.util.Map.of(
      "READ_CONTACTS",
      "host.contacts_match uses it only when the owner already allowed contacts in Settings; "
          + "a refusal degrades to asking who the person is",
      "BLUETOOTH_CONNECT",
      "read-only host.facts(\"bluetooth\"); the owner allows it in Settings");

  private static String read(Path p) throws IOException {
    return new String(Files.readAllBytes(p), java.nio.charset.StandardCharsets.UTF_8);
  }

  private static List<Path> files(Path root, String suffix) throws IOException {
    try (Stream<Path> all = Files.walk(root)) {
      List<Path> out = new ArrayList<>();
      all.filter(p -> p.toString().endsWith(suffix)).forEach(out::add);
      return out;
    }
  }

  static Set<String> declared(String manifest) {
    Set<String> out = new TreeSet<>();
    Matcher m = Pattern.compile("<uses-permission\\s+android:name=\"android\\.permission\\.([A-Z_]+)\"")
        .matcher(manifest);
    while (m.find())
      out.add(m.group(1));
    return out;
  }

  /** Permissions the Java names: Manifest.permission.X, or the "android.permission.X" string. */
  static Set<String> named(String java) {
    Set<String> out = new TreeSet<>();
    Matcher m = Pattern.compile("(?:Manifest\\.permission\\.|\"android\\.permission\\.)([A-Z_]+)").matcher(java);
    while (m.find())
      out.add(m.group(1));
    return out;
  }

  /**
   * Permissions a file asks for: a file that calls the request path asks for every permission
   * it names (the call usually takes a variable built just above it).
   */
  static Set<String> requestedByJava(List<String> files) {
    Set<String> out = new TreeSet<>();
    for (String java : files)
      if (Pattern.compile("(?:\\.permissions\\(|requestPermissions\\()").matcher(java).find())
        out.addAll(named(java));
    return out;
  }

  /** Fine location is always requested together with coarse (HostSurface.requestSet). */
  static Set<String> requestedByLuau(String system, String luau) {
    Set<String> out = new TreeSet<>();
    Matcher table = Pattern.compile("(\\w+)\\s*=\\s*\\{\\s*android\\s*=\\s*\"android\\.permission\\.([A-Z_]+)\"")
        .matcher(system);
    while (table.find()) {
      String portable = table.group(1);
      if (Pattern.compile("system\\.permission\\(\"" + portable + "\",\\s*true").matcher(luau).find())
        out.add(table.group(2));
    }
    return out;
  }

  static List<String> problems(String manifest, List<String> javaFiles, String system, String luau) {
    String java = String.join("\n", javaFiles);
    List<String> out = new ArrayList<>();
    Set<String> declared = declared(manifest);
    for (String name : named(java))
      if (!declared.contains(name))
        out.add("the code names " + PREFIX + name + " but AndroidManifest.xml does not declare it");
    // Manifest values are camelCase flags, combined with a pipe.
    Set<String> services = new TreeSet<>();
    Matcher flags = Pattern.compile("<service\\s[^>]*?android:foregroundServiceType=\"([^\"]+)\"").matcher(manifest);
    while (flags.find())
      services.addAll(List.of(flags.group(1).split("\\|")));
    for (String type : new String[] {"LOCATION", "MICROPHONE", "CAMERA", "CONNECTED_DEVICE", "DATA_SYNC", "MEDIA_PLAYBACK"}) {
      String flag = switch (type) {
        case "MEDIA_PLAYBACK" -> "mediaPlayback";
        case "CONNECTED_DEVICE" -> "connectedDevice";
        case "DATA_SYNC" -> "dataSync";
        default -> type.toLowerCase(Locale.ROOT);
      };
      if (!java.contains("FOREGROUND_SERVICE_TYPE_" + type))
        continue;
      if (!declared.contains("FOREGROUND_SERVICE_" + type))
        out.add("a service starts as foreground type " + type + " but FOREGROUND_SERVICE_" + type + " is not declared");
      if (!services.contains(flag))
        out.add("a service starts as foreground type " + type + " but no <service> declares " + flag);
    }
    Set<String> asked = new TreeSet<>(requestedByJava(javaFiles));
    asked.addAll(requestedByLuau(system, luau));
    if (asked.contains("ACCESS_FINE_LOCATION"))
      asked.add("ACCESS_COARSE_LOCATION");
    for (String name : declared) {
      if (RUNTIME.contains(name) && !asked.contains(name) && !NEVER_ASKED.containsKey(name))
        out.add(PREFIX + name + " is declared but nothing ever asks the owner for it "
            + "(add a request, or a reason in NEVER_ASKED)");
    }
    return out;
  }

  @Test
  public void everyPermissionTheCodeNamesIsDeclaredAndAskedFor() throws IOException {
    String manifest = read(MAIN.resolve("AndroidManifest.xml"));
    List<String> problems = problems(manifest, java(), read(BUNDLE.resolve("system.luau")), luau());
    assertTrue(String.join("\n", problems), problems.isEmpty());
  }

  // The check must catch the faults it exists for. Each case removes one thing from a real
  // source and the rule has to fail.

  private static String manifest() throws IOException {
    return read(MAIN.resolve("AndroidManifest.xml"));
  }

  private static List<String> java() throws IOException {
    List<String> out = new ArrayList<>();
    for (Path p : files(MAIN.resolve("java"), ".java"))
      out.add(read(p));
    return out;
  }

  private static String luau() throws IOException {
    StringBuilder out = new StringBuilder();
    for (Path p : files(BUNDLE, ".luau"))
      out.append(read(p)).append('\n');
    return out.toString();
  }

  @Test
  public void aMissingDeclarationFails() throws IOException {
    for (String drop : new String[] {"ACCESS_FINE_LOCATION", "ACCESS_BACKGROUND_LOCATION", "FOREGROUND_SERVICE_LOCATION"}) {
      String broken = manifest().replace("<uses-permission android:name=\"android.permission." + drop + "\" />", "");
      assertTrue("dropping " + drop, !broken.equals(manifest()));
      assertTrue("dropping " + drop + " must fail",
          !problems(broken, java(), read(BUNDLE.resolve("system.luau")), luau()).isEmpty());
    }
  }

  @Test
  public void aDeclarationNothingAsksForFails() throws IOException {
    // Fine location also passes through HostSurface's generic request path, so the fault that
    // matters is the second step, which only the Luau flow asks for.
    String noLuauAsk = luau().replace("system.permission(\"location_always\", true", "system.permission(\"location_always\", false");
    List<String> problems = problems(manifest(), java(), read(BUNDLE.resolve("system.luau")), noLuauAsk);
    assertTrue(problems.toString(), problems.stream().anyMatch(p -> p.contains("ACCESS_BACKGROUND_LOCATION")));
  }

  @Test
  public void bothTypesOfAConversationAreRequired() {
    String manifest = "<uses-permission android:name=\"android.permission.FOREGROUND_SERVICE_MEDIA_PLAYBACK\" />"
        + "<uses-permission android:name=\"android.permission.FOREGROUND_SERVICE_MICROPHONE\" />"
        + "<service android:foregroundServiceType=\"microphone|mediaPlayback\" />";
    List<String> code = List.of("FOREGROUND_SERVICE_TYPE_MICROPHONE | FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK");
    assertTrue(problems(manifest, code, "", "").isEmpty());
    for (String left : List.of("microphone", "mediaPlayback", "media_playback", "mediaPlaybackExtra")) {
      String broken = manifest.replace("microphone|mediaPlayback", left);
      assertTrue(left, !problems(broken, code, "", "").isEmpty());
    }
  }

  @Test
  public void aMissingForegroundServiceTypeFails() throws IOException {
    String broken = manifest().replace("android:foregroundServiceType=\"location\"", "");
    assertTrue(!problems(broken, java(), read(BUNDLE.resolve("system.luau")), luau()).isEmpty());
  }
}
