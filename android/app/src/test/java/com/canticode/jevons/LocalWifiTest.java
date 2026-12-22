// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import org.junit.Test;

/** The host, not the bundle, says what the passphrase goes into, where to, and what comes back. */
public class LocalWifiTest {
  private static final String KEY = "correct horse, battery";
  private static final HomeKey.Held HELD = new HomeKey.Held("Home", KEY, 1, 1);
  private static final LocalWifi.Ask[] ASKS = LocalWifi.Ask.values();

  private static Inet4Address v4(String text) throws UnknownHostException {
    return (Inet4Address) InetAddress.getByName(text);
  }

  @Test
  public void thePassphraseIsInOneDatagramAndNoOther() {
    assertEquals("AT+WSKEY=WPA2PSK,AES," + KEY + "\r", LocalWifi.words(LocalWifi.Ask.SET_KEY, HELD));
    for (LocalWifi.Ask ask : ASKS)
      if (ask != LocalWifi.Ask.SET_KEY)
        assertFalse(ask.name(), String.valueOf(LocalWifi.words(ask, HELD)).contains(KEY));
    assertEquals("AT+WSSSID=Home\r", LocalWifi.words(LocalWifi.Ask.SET_SSID, HELD));
    assertNull(LocalWifi.words(LocalWifi.Ask.SET_KEY, null));
    assertNull(LocalWifi.words(LocalWifi.Ask.CHECK_KEY, null));
    assertNull(LocalWifi.words(LocalWifi.Ask.SET_SSID, null));
  }

  @Test
  public void luauNamesAPurposeAndNothingElse() {
    assertEquals(LocalWifi.Ask.SET_KEY, LocalWifi.Ask.of("set_key"));
    for (String text : new String[] {"", "SET_KEY", "AT+WSKEY\r", "AT+WSSSID={{home_key}}\r",
             "{{home_key}}", "question"})
      assertNull(text, LocalWifi.Ask.of(text));
  }

  @Test
  public void aModulesAnswerNeverReachesLuauAsItsOwnText() {
    // Read back whole, cut short, quoted back in an error, or put where a setting belongs.
    String[] answers = {"+ok=WPA2PSK,AES," + KEY + "\r\n\r\n",
        "+ok=WPA2PSK,AES," + KEY.substring(0, 13) + "\r\n\r\n",
        "+ERR=" + KEY + "\r\n\r\n", "+ok=" + KEY + "\r\n\r\n", KEY,
        "192.168.1.7,AABBCCDDEEFF," + KEY, "192.168.1.7,AABBCCDDEEFF,correcthorse"};
    for (LocalWifi.Ask ask : ASKS)
      for (String answer : answers) {
        String told = json(LocalWifi.answered(ask, answer, HELD));
        assertFalse(ask + " " + told, told.contains("correct"));
      }
  }

  @Test
  public void aReadbackIsComparedInTheHost() {
    assertEquals(map("ok", true, "matches", true), LocalWifi.answered(
        LocalWifi.Ask.CHECK_KEY, "+ok=WPA2PSK,AES," + KEY + "\r\n\r\n", HELD));
    assertEquals(map("ok", true, "matches", false), LocalWifi.answered(
        LocalWifi.Ask.CHECK_KEY, "+ok=WPA2PSK,AES,correct\r\n\r\n", HELD));
    assertEquals(map("ok", true, "matches", true),
        LocalWifi.answered(LocalWifi.Ask.SSID, "+ok=Home\r\n\r\n", HELD));
    assertEquals(map("ok", true, "matches", false),
        LocalWifi.answered(LocalWifi.Ask.SSID, "+ok=OldNet\r\n\r\n", HELD));
    assertEquals(map("ok", true, "mode", "AP"),
        LocalWifi.answered(LocalWifi.Ask.MODE, "+ok=AP\r\n\r\n", HELD));
    assertEquals(map("ok", true, "mode", "other"),
        LocalWifi.answered(LocalWifi.Ask.MODE, "+ok=MESH\r\n\r\n", HELD));
    assertEquals(map("refused", "invalid parameter"),
        LocalWifi.answered(LocalWifi.Ask.SET_KEY, "+ERR=-4\r\n\r\n", HELD));
    assertEquals(map("refused", "unrecognised answer"),
        LocalWifi.answered(LocalWifi.Ask.SET_KEY, "no", HELD));
    assertEquals(map("ok", true), LocalWifi.answered(LocalWifi.Ask.SET_KEY, "+ok\r\n\r\n", HELD));
  }

  @Test
  public void aSearchAnswerIsAddressMacAndAModulesName() {
    assertEquals(map("found",
                     map("address", "10.10.100.253", "mac", "AABBCCDDEEFF", "name", "Solar-WiFi9KEH1234")),
        LocalWifi.answered(LocalWifi.Ask.SEARCH,
            "10.10.100.253,aa:bb:cc:dd:ee:ff,Solar-WiFi9KEH1234 \r\n", HELD));
    assertEquals("", obj(LocalWifi.found("192.168.1.7,AABBCCDDEEFF,HF thing")).get("name"));
    assertNull(LocalWifi.found("WIFIKIT-214028-READ"));
    assertNull(LocalWifi.found("10.10.100.253,AABB,short"));
    assertNull(LocalWifi.found("8.8.8.8,AABBCCDDEEFF,Solar-WiFi"));
  }

  @Test
  public void aDatagramGoesOnlyToAnotherHostOnTheJoinedSubnet() throws Exception {
    List<LocalWifi.Subnet> joined = List.of(new LocalWifi.Subnet(v4("10.10.100.100"), 24));
    assertEquals("10.10.100.253", LocalWifi.onLink("10.10.100.253", joined).getHostAddress());
    for (String to : new String[] {"", "localhost", "inverter.example.com", "10.10.100",
             "10.10.101.253", "192.168.1.1", "8.8.8.8", "255.255.255.255", "224.0.0.1",
             "10.10.100.255", "10.10.100.0", "10.10.100.100", "010.10.100.253", "10.10.100.253 ",
             "10.10.100.999", "::1"})
      assertNull(to, LocalWifi.onLink(to, joined));
    assertNull(LocalWifi.onLink("10.10.100.253", List.of()));
    // A network that calls everything its own subnet gets nothing.
    assertNull(LocalWifi.onLink("10.200.0.1", List.of(new LocalWifi.Subnet(v4("10.0.0.2"), 0))));
    // A public address is refused even when the network claims to be there.
    assertNull(LocalWifi.onLink("8.8.8.8", List.of(new LocalWifi.Subnet(v4("8.8.8.2"), 24))));
    assertNull(LocalWifi.onLink("127.0.0.1", List.of(new LocalWifi.Subnet(v4("127.0.0.2"), 24))));
  }

  @Test
  public void theDestinationIsTheModulesPortOnTheJoinedSubnetOrNowhere() throws Exception {
    List<LocalWifi.Subnet> joined = List.of(new LocalWifi.Subnet(v4("10.10.100.100"), 24));
    assertEquals(new InetSocketAddress(v4("10.10.100.253"), 48899),
        LocalWifi.destination("10.10.100.253", null, joined));
    assertNull(LocalWifi.destination("192.168.1.9", null, joined));
    assertNull(LocalWifi.destination("10.10.100.255", null, joined));
    // The lab's stand-in takes what a private address would have, and nothing else.
    InetSocketAddress stand = new InetSocketAddress(v4("10.0.2.2"), 40000);
    assertEquals(stand, LocalWifi.destination("10.10.100.253", stand, List.of()));
    assertNull(LocalWifi.destination("8.8.8.8", stand, List.of()));
  }

  @Test
  public void onlyAnInverterModulesNetworkIsJoined() {
    assertTrue(LocalWifi.moduleNetwork("", "Solar-WiFi"));
    assertTrue(LocalWifi.moduleNetwork("Solar-WiFi218W0071", ""));
    assertFalse(LocalWifi.moduleNetwork("", "Solar"));
    assertFalse(LocalWifi.moduleNetwork("", ""));
    assertFalse(LocalWifi.moduleNetwork("Cafe", "Solar-WiFi"));
  }

  @Test
  public void onlyTheAddressAndPortAskedAreHeard() throws Exception {
    InetAddress here = InetAddress.getByName("127.0.0.1");
    try (DatagramSocket mine = new DatagramSocket(0, here);
        DatagramSocket module = new DatagramSocket(0, here);
        DatagramSocket other = new DatagramSocket(0, here)) {
      for (DatagramSocket from : new DatagramSocket[] {other, module}) {
        byte[] out = (from == module ? "+ok" : "+ok=spoofed").getBytes(StandardCharsets.UTF_8);
        from.send(new DatagramPacket(out, out.length, mine.getLocalSocketAddress()));
      }
      InetSocketAddress asked = (InetSocketAddress) module.getLocalSocketAddress();
      List<LocalWifi.Heard> heard = LocalWifi.listen(mine, "AT+Z\r", 2000, 1, asked::equals);
      assertEquals(1, heard.size());
      assertEquals("+ok", heard.get(0).text());
    }
  }

  @Test
  public void everyoneOnANetworkIsItsLastAddress() throws Exception {
    assertEquals("192.168.1.255", LocalWifi.broadcast(v4("192.168.1.23"), 24).getHostAddress());
    assertEquals("10.10.103.255", LocalWifi.broadcast(v4("10.10.100.7"), 22).getHostAddress());
    assertEquals("10.0.0.5", LocalWifi.broadcast(v4("10.0.0.5"), 32).getHostAddress());
  }
}
