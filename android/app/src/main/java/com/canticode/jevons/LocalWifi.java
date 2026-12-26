// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.net.RouteInfo;
import android.net.wifi.WifiNetworkSpecifier;
import android.os.PatternMatcher;
import android.os.SystemClock;
import java.io.IOException;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import okhttp3.*;

/**
 * An inverter's own Wi-Fi, joined for a while, and the questions and settings its Wi-Fi module
 * takes (host.wifi_join, host.wifi_module, host.wifi_leave), and the search for modules on the
 * Wi-Fi this device normally uses (host.wifi_find). Which module and in what order are the
 * bundle's; what goes on the wire, where it may go and what comes back are this class's.
 *
 * <p>Only the joined network's own socket is bound to it. The app's connection to the service
 * stays on the device's usual network, so what the bundle writes to sqlpipe keeps flowing.
 *
 * <p>The home network's passphrase is this class's alone, and so is where it may go. Luau never
 * writes a datagram: it names one of a fixed set of purposes ({@link Ask}) and this class composes
 * the words. The passphrase is in exactly one of them, AT+WSKEY, sent only on port 48899, only to
 * a private address on the subnet of a joined "Solar-WiFi" network. Luau is handed typed results,
 * never a module's own text: a readback is compared here and answered matched or not. Luau, a log
 * and sqlpipe have nothing they could hold.
 *
 * <p>The passphrase is fetched over the authenticated HTTPS channel, as a voice credential is
 * (DirectVoice), when a setup starts (host.wifi_credential), and dropped when the network is left,
 * when the pad's token changes or when the service's time for it runs out ({@link HomeKey}).
 */
final class LocalWifi {
  /** The service's endpoints for the home network (internal/service/wifi.go). */
  static final String CREDENTIAL_PATH = "/v1/wifi/credential", NETWORK_PATH = "/v1/wifi/network";
  /**
   * What this host says it is when it asks. The service gives the passphrase only to a host that
   * keeps the rules above: an older one sent it wherever Luau said.
   */
  static final int HOST_VERSION = 2;
  /** The module maker's port, and GoodWe's search words. */
  static final int MODULE_PORT = 48899;
  static final String SEARCH_WORDS = "WIFIKIT-214028-READ";
  /** The start of an inverter module's own network name. Nothing else is joined. */
  static final String MODULE_NETWORK = "Solar-WiFi";
  /**
   * Lab aid, lab builds only: when this file holds host:port, joining asks the system for
   * nothing and every datagram goes there instead, where a journey runs a stand-in module.
   * An emulator has no second Wi-Fi to join.
   */
  static final String LAB_MODULE_FILE = "lab-local-wifi";
  private static final long CREDENTIAL_CALL_MS = 10_000;
  private static final int MAX_CREDENTIAL_BYTES = 4096, MAX_DATAGRAM = 2048, MAX_REPLIES = 32;
  private static final int MAX_JOIN_SECONDS = 180, MAX_WAIT_SECONDS = 30;

  /** Everything Luau may ask a module. {@link #words} is the only place each becomes bytes. */
  enum Ask {
    SEARCH, OPEN, SSID, SET_SSID, SET_KEY, CHECK_KEY, MODE, SET_MODE, RESTART, QUIT;

    static Ask of(String name) {
      for (Ask ask : values())
        if (ask.name().toLowerCase(Locale.ROOT).equals(name))
          return ask;
      return null;
    }
    /** The module says nothing to these. */
    boolean unanswered() {
      return this == OPEN || this == QUIT;
    }
  }

  /**
   * Read-only questions for the real-hardware probe (scripts/inverter_wifi_real_probe.py), in lab
   * builds only and only while no passphrase is held: these answers are the module's own text.
   */
  private static final Map<String, String> LAB_QUESTIONS = Map.of("version", "AT+VER", "ssid",
      "AT+WSSSID", "link", "AT+WSLK", "quality", "AT+WSLQ", "address", "AT+WANN", "scan",
      "AT+WSCAN");

  private final PadSession session;
  private final ConnectivityManager connectivity;
  private final ExecutorService worker = Executors.newSingleThreadExecutor(task -> {
    Thread thread = new Thread(task, "local-wifi");
    thread.setDaemon(true);
    return thread;
  });
  /** The join in progress or held: its callback, network and socket. Main thread only. */
  private ConnectivityManager.NetworkCallback asked;
  private volatile Network joined;
  private volatile DatagramSocket socket;
  /** Where every datagram goes in a lab run, or null. */
  private volatile InetSocketAddress lab;
  private final HomeKey home = new HomeKey(SystemClock::elapsedRealtime, System::currentTimeMillis);
  private final Runnable expire;

  LocalWifi(PadSession session) {
    this.session = session;
    connectivity = session.context.getSystemService(ConnectivityManager.class);
    // Dropped on time even if nothing asks for it again.
    expire = home::get;
  }

  // MARK: The words on the wire

  /** The datagram for a purpose, or null when it needs what is not held. */
  static String words(Ask ask, HomeKey.Held held) {
    return switch (ask) {
      case SEARCH -> SEARCH_WORDS;
      case OPEN -> "+ok";
      case SSID -> "AT+WSSSID\r";
      case SET_SSID -> held == null ? null : "AT+WSSSID=" + held.ssid() + "\r";
      case SET_KEY -> held == null ? null : "AT+WSKEY=WPA2PSK,AES," + held.key() + "\r";
      case CHECK_KEY -> held == null ? null : "AT+WSKEY\r";
      case MODE -> "AT+WMODE\r";
      case SET_MODE -> "AT+WMODE=APSTA\r";
      case RESTART -> "AT+Z\r";
      case QUIT -> "AT+Q\r";
    };
  }

  /**
   * What Luau is told of a module's answer: {found}, {ok = true, matches?, mode?} or
   * {refused = fixed words}. Never the answer's own text: a module may read back, cut short or
   * misquote the passphrase it was sent.
   */
  static Map<String, Object> answered(Ask ask, String reply, HomeKey.Held held) {
    if (ask == Ask.SEARCH) {
      Map<String, Object> found = found(reply);
      return found == null ? map("refused", "unrecognised answer") : map("found", found);
    }
    String text = reply.replaceAll("[\r\n]+$", "");
    if (!text.equals("+ok") && !text.startsWith("+ok="))
      return map("refused", moduleError(text));
    String value = text.equals("+ok") ? "" : text.substring("+ok=".length());
    return switch (ask) {
      case SSID -> map("ok", true, "matches", held != null && value.equals(held.ssid()));
      case CHECK_KEY ->
        map("ok", true, "matches", held != null && value.equals("WPA2PSK,AES," + held.key()));
      case MODE ->
        map("ok", true, "mode", value.equals("AP") || value.equals("STA") || value.equals("APSTA")
            ? value
            : "other");
      default -> map("ok", true);
    };
  }

  private static String moduleError(String text) {
    return switch (text) {
      case "+ERR=-1" -> "invalid command format";
      case "+ERR=-2" -> "invalid command";
      case "+ERR=-3" -> "invalid operation symbol";
      case "+ERR=-4" -> "invalid parameter";
      case "+ERR=-5" -> "operation not permitted";
      default -> "unrecognised answer";
    };
  }

  private static final Pattern FOUND =
      Pattern.compile("^\\s*([0-9.]+),([0-9A-Fa-f:-]{12,17}),([^,\\p{Cntrl}]*)");
  /** A module names itself after its network; any other name is left out, not passed on. */
  private static final Pattern MODULE_NAME = Pattern.compile(MODULE_NETWORK + "[A-Za-z0-9]{0,8}");

  /** "address,MAC,name", as a module answers a search, or null. */
  static Map<String, Object> found(String reply) {
    Matcher m = FOUND.matcher(reply);
    if (!m.find() || privateAddress(m.group(1)) == null)
      return null;
    String mac = m.group(2).replaceAll("[:-]", "").toUpperCase(Locale.ROOT);
    if (mac.length() != 12)
      return null;
    String name = m.group(3).trim();
    return map("address", m.group(1), "mac", mac, "name",
        MODULE_NAME.matcher(name).matches() ? name : "");
  }

  // MARK: Where a datagram may go

  /** One of this device's addresses on a network, and the length of its prefix there. */
  record Subnet(Inet4Address own, int prefix) {}

  private static final Pattern DOTTED =
      Pattern.compile("(0|[1-9]\\d{0,2})\\.(0|[1-9]\\d{0,2})\\.(0|[1-9]\\d{0,2})\\.(0|[1-9]\\d{0,2})");

  /** A private IPv4 address written as numbers, or null. A name is never looked up. */
  static Inet4Address privateAddress(String text) {
    Matcher m = DOTTED.matcher(text == null ? "" : text);
    if (!m.matches())
      return null;
    byte[] b = new byte[4];
    for (int i = 0; i < 4; i++) {
      int part = Integer.parseInt(m.group(i + 1));
      if (part > 255)
        return null;
      b[i] = (byte) part;
    }
    try {
      Inet4Address address = (Inet4Address) InetAddress.getByAddress(b);
      return address.isSiteLocalAddress() ? address : null;
    } catch (UnknownHostException impossible) {
      return null;
    }
  }

  /**
   * text as another host on one of these subnets, or null: a private address inside the prefix,
   * neither this device's own nor the subnet's first or last (its broadcast).
   */
  static Inet4Address onLink(String text, List<Subnet> subnets) {
    Inet4Address address = privateAddress(text);
    if (address == null)
      return null;
    int to = bits(address);
    for (Subnet subnet : subnets) {
      if (subnet.prefix() < 8 || subnet.prefix() > 30)
        continue;
      int own = bits(subnet.own()), mask = -1 << (32 - subnet.prefix()), host = to & ~mask;
      if ((to & mask) == (own & mask) && to != own && host != 0 && host != ~mask)
        return address;
    }
    return null;
  }

  private static int bits(Inet4Address address) {
    return java.nio.ByteBuffer.wrap(address.getAddress()).getInt();
  }

  private static List<Subnet> subnets(LinkProperties link) {
    List<Subnet> found = new ArrayList<>();
    if (link != null)
      for (LinkAddress address : link.getLinkAddresses())
        if (address.getAddress() instanceof Inet4Address own)
          found.add(new Subnet(own, address.getPrefixLength()));
    return found;
  }

  /**
   * Where a datagram Luau addressed to `to` goes: that host on the module's port, if it is on the
   * joined subnet, and null if it may not go. A lab run's stand-in takes what a private address
   * would have.
   */
  static InetSocketAddress destination(String to, InetSocketAddress stand, List<Subnet> subnets) {
    if (stand != null)
      return privateAddress(to) == null ? null : stand;
    Inet4Address address = onLink(to, subnets);
    return address == null ? null : new InetSocketAddress(address, MODULE_PORT);
  }

  /** Whether a join names an inverter module's network and no other. */
  static boolean moduleNetwork(String ssid, String prefix) {
    return (ssid.isEmpty() ? prefix : ssid).startsWith(MODULE_NETWORK);
  }

  /** The address everything on a network hears, from one of its own and the prefix length. */
  static InetAddress broadcast(Inet4Address own, int prefix) throws UnknownHostException {
    byte[] b = own.getAddress();
    for (int bit = Math.max(0, Math.min(32, prefix)); bit < 32; bit++)
      b[bit / 8] |= (byte) (0x80 >> (bit % 8));
    return InetAddress.getByAddress(b);
  }

  // MARK: The home network's credential

  private Request ask(String path) {
    return session.requestBuilder(path)
        .post(RequestBody.create("{\"local_wifi\":" + HOST_VERSION + "}",
            MediaType.get("application/json")))
        .build();
  }

  private static String refusal(Map<String, Object> got, int code) {
    String why = s(got, "problem");
    return !why.isEmpty() ? why
        : code == 404 ? "The Mac has no home Wi-Fi details to give."
        : code == 403 ? "Chat is off for this device."
        : "The Mac refused the home Wi-Fi details (" + code + ").";
  }

  /** host.wifi_network(cb): the home network's name, without its passphrase, or {problem}. */
  void network(PadSession.Answer answer) {
    fetch(NETWORK_PATH, answer, (got, ssid) -> answer.send(map("ssid", ssid)));
  }

  /** host.wifi_credential(cb): cb({ssid}) once this host holds the passphrase, or {problem}. */
  void credential(PadSession.Answer answer) {
    // Read now: a leave that lands while the Mac is answering wins.
    long before = home.generation();
    fetch(CREDENTIAL_PATH, answer, (got, ssid) -> {
      String key = s(got, "key");
      long ttl = (long) (n(got, "ttl", 0) * 1000), until = (long) n(got, "until", 0);
      if (key.isEmpty() || !home.take(before, ssid, key, ttl, until)) {
        answer.send(map("problem", "The home Wi-Fi details were not kept. Try again."));
        return;
      }
      session.main.removeCallbacks(expire);
      session.main.postDelayed(expire, ttl + 1000);
      answer.send(map("ssid", ssid));
    });
  }

  private void fetch(String path, PadSession.Answer answer,
      java.util.function.BiConsumer<Map<String, Object>, String> then) {
    worker.execute(() -> {
      Request request;
      try {
        request = ask(path);
      } catch (RuntimeException problem) {
        answer.send(map("problem", "This device is not paired."));
        return;
      }
      try (Response response = DirectVoice.call(session, request, CREDENTIAL_CALL_MS)) {
        byte[] raw = PadSession.readCapped(response.body(), MAX_CREDENTIAL_BYTES);
        Map<String, Object> got;
        try {
          got = obj(decode(new String(raw, StandardCharsets.UTF_8)));
        } catch (Exception unreadable) {
          got = map();
        }
        String ssid = s(got, "ssid");
        if (!response.isSuccessful() || ssid.isEmpty())
          answer.send(map("problem", refusal(got, response.code())));
        else
          then.accept(got, ssid);
      } catch (IOException problem) {
        answer.send(map("problem", "The Mac could not be reached for the home Wi-Fi details."));
      }
    });
  }

  /** Drops the passphrase now, from whatever thread. */
  void forget() {
    home.forget();
  }

  // MARK: Joining

  private InetSocketAddress labModule() {
    if (!BuildConfig.LAB)
      return null;
    java.io.File file = new java.io.File(session.context.getFilesDir(), LAB_MODULE_FILE);
    if (!file.isFile())
      return null;
    try {
      String[] at = new String(java.nio.file.Files.readAllBytes(file.toPath()), StandardCharsets.UTF_8)
                        .trim().split(":");
      return new InetSocketAddress(InetAddress.getByName(at[0]), Integer.parseInt(at[1]));
    } catch (IOException | RuntimeException unreadable) {
      return null;
    }
  }

  /** The passphrase every "Solar-WiFi" module's own network has until it is changed (GoodWe's manual). */
  private static final String MODULE_KEY = "12345678";

  /**
   * host.wifi_join({ssid | prefix, timeout?}, cb): asks the system for an
   * inverter's Wi-Fi network by name or by the start of its name, which must be "Solar-WiFi".
   * The system shows its own sheet to choose and approve it. cb({joined = true, gateway}) with
   * datagrams ready, or {error}. gateway is "" unless it is another host on that subnet. The
   * network's passphrase is this host's ({@link #MODULE_KEY}): one a module names is ignored.
   */
  void join(Map<String, Object> options, PadSession.Answer answer) {
    // The system's sheet for the network would come over an approval's screen: not while one is up.
    if (StepUp.showing()) {
      answer.error(StepUp.APPROVING);
      return;
    }
    leave(false);
    String ssid = s(options, "ssid"), prefix = s(options, "prefix");
    if (!moduleNetwork(ssid, prefix)) {
      answer.error("not allowed");
      return;
    }
    InetSocketAddress stand = labModule();
    if (stand != null) {
      lab = stand;
      worker.execute(() -> {
        try {
          socket = open(0, null);
          answer.send(map("joined", true, "gateway", stand.getAddress().getHostAddress()));
        } catch (IOException problem) {
          answer.error(str(problem.getMessage()));
        }
      });
      return;
    }
    WifiNetworkSpecifier.Builder wanted = new WifiNetworkSpecifier.Builder();
    if (!ssid.isEmpty())
      wanted.setSsid(ssid);
    else
      wanted.setSsidPattern(new PatternMatcher(prefix, PatternMatcher.PATTERN_PREFIX));
    wanted.setWpa2Passphrase(MODULE_KEY);
    NetworkRequest request = new NetworkRequest.Builder()
                                 .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                                 .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                                 .setNetworkSpecifier(wanted.build())
                                 .build();
    int seconds = (int) Math.max(5, Math.min(MAX_JOIN_SECONDS, n(options, "timeout", 60)));
    ConnectivityManager.NetworkCallback callback = new ConnectivityManager.NetworkCallback() {
      @Override
      public void onAvailable(Network network) {
        if (asked != this)
          return;
        LinkProperties link = connectivity.getLinkProperties(network);
        String claimed = gateway(link);
        String gateway = onLink(claimed, subnets(link)) != null ? claimed : "";
        worker.execute(() -> {
          try {
            DatagramSocket fresh = open(MODULE_PORT, network);
            joined = network;
            socket = fresh;
            answer.send(map("joined", true, "gateway", gateway));
          } catch (IOException problem) {
            answer.error("could not open a socket on that network: " + problem.getMessage());
          }
        });
      }
      @Override
      public void onUnavailable() {
        // Not chosen, not approved, wrong passphrase or out of range: the system says no more.
        if (asked == this)
          asked = null;
        answer.error("unavailable");
      }
      @Override
      public void onLost(Network network) {
        if (asked == this)
          leave(false);
      }
    };
    asked = callback;
    try {
      connectivity.requestNetwork(request, callback, session.main, seconds * 1000);
    } catch (RuntimeException refused) {
      asked = null;
      answer.error(str(refused.getMessage()));
    }
  }

  /** The address that hands out addresses on a network: the device whose network it is. */
  private static String gateway(LinkProperties link) {
    if (link == null)
      return "";
    Inet4Address server = link.getDhcpServerAddress();
    if (server != null)
      return server.getHostAddress();
    for (RouteInfo route : link.getRoutes())
      if (route.isDefaultRoute() && route.getGateway() instanceof Inet4Address)
        return route.getGateway().getHostAddress();
    return "";
  }

  private static DatagramSocket open(int port, Network network) throws IOException {
    DatagramSocket fresh = new DatagramSocket(null);
    try {
      fresh.setReuseAddress(true);
      fresh.setBroadcast(true);
      try {
        fresh.bind(new InetSocketAddress(port));
      } catch (IOException taken) {
        // Another app holds the port. A device that answers the sender still reaches this one.
        fresh.bind(new InetSocketAddress(0));
      }
      if (network != null)
        network.bindSocket(fresh);
      return fresh;
    } catch (IOException | RuntimeException problem) {
      fresh.close();
      throw problem instanceof IOException io ? io : new IOException(problem);
    }
  }

  /**
   * host.wifi_leave(): the joined network is given back and the passphrase forgotten. The host
   * also calls {@link #forget} at once on the caller's thread.
   */
  void leave() {
    leave(true);
  }
  private void leave(boolean forget) {
    ConnectivityManager.NetworkCallback callback = asked;
    asked = null;
    if (callback != null)
      try {
        connectivity.unregisterNetworkCallback(callback);
      } catch (RuntimeException alreadyGone) {
        // Released by the system first.
      }
    DatagramSocket open = socket;
    socket = null;
    joined = null;
    lab = null;
    if (open != null)
      open.close();
    if (forget)
      home.forget();
  }

  // MARK: Datagrams

  /**
   * host.wifi_module({to, ask, timeout?, about?}, cb) on the joined network: ask is one of
   * {@link Ask}, in lower case. cb gets what {@link #answered} says of the first datagram that
   * comes back from where it went, {sent = true} when the module does not answer that one, or
   * {error} with fixed words.
   */
  void module(Map<String, Object> options, PadSession.Answer answer) {
    worker.execute(() -> {
      DatagramSocket open = socket;
      if (open == null || open.isClosed()) {
        answer.error("not joined");
        return;
      }
      HomeKey.Held held = home.get();
      Ask ask = Ask.of(s(options, "ask"));
      String question = BuildConfig.LAB && held == null && s(options, "ask").equals("question")
          ? LAB_QUESTIONS.get(s(options, "about"))
          : null;
      if (ask == null && question == null) {
        answer.error("not allowed");
        return;
      }
      String text = question != null ? question + "\r" : words(ask, held);
      if (text == null) {
        answer.error("no credential");
        return;
      }
      // A leave on main can clear it between the two.
      Network network = joined;
      InetSocketAddress to = destination(s(options, "to"), lab,
          subnets(network == null ? null : connectivity.getLinkProperties(network)));
      if (to == null) {
        answer.error("not allowed");
        return;
      }
      try {
        byte[] out = text.getBytes(StandardCharsets.UTF_8);
        open.send(new DatagramPacket(out, out.length, to));
        if (ask != null && ask.unanswered()) {
          answer.send(map("sent", true));
          return;
        }
        List<Heard> heard = listen(open, text, waitMs(options), 1, to::equals);
        if (heard.isEmpty())
          answer.error("timeout");
        else
          answer.send(question != null ? map("ok", true, "text", heard.get(0).text())
                                       : answered(ask, heard.get(0).text(), held));
      } catch (IOException | RuntimeException problem) {
        answer.error(socket == null ? "not joined" : "could not send");
      }
    });
  }

  private static long waitMs(Map<String, Object> options) {
    return (long) (Math.max(0.1, Math.min(MAX_WAIT_SECONDS, n(options, "timeout", 3))) * 1000);
  }

  record Heard(String text, InetSocketAddress from) {}

  /**
   * What arrives within ms from a sender that counts, up to most datagrams, leaving out an echo
   * of what was sent.
   */
  static List<Heard> listen(DatagramSocket open, String sent, long ms, int most,
      java.util.function.Predicate<InetSocketAddress> counts) throws IOException {
    List<Heard> heard = new ArrayList<>();
    long until = System.nanoTime() + ms * 1_000_000;
    byte[] buffer = new byte[MAX_DATAGRAM];
    while (heard.size() < most) {
      long left = (until - System.nanoTime()) / 1_000_000;
      if (left <= 0)
        break;
      open.setSoTimeout((int) Math.max(1, left));
      DatagramPacket in = new DatagramPacket(buffer, buffer.length);
      try {
        open.receive(in);
      } catch (SocketTimeoutException quiet) {
        break;
      }
      String text = new String(in.getData(), in.getOffset(), in.getLength(), StandardCharsets.UTF_8);
      InetSocketAddress from = (InetSocketAddress) in.getSocketAddress();
      if (!text.equals(sent) && counts.test(from))
        heard.add(new Heard(text, from));
    }
    return heard;
  }

  /**
   * host.wifi_find({timeout?}, cb) on the Wi-Fi this device normally uses, not the joined one:
   * the search words go to everything on it, and cb({found = {{address, mac, name}, ...}}) has
   * the modules that answered in time. {error} when this device is on no such Wi-Fi.
   */
  void find(Map<String, Object> options, PadSession.Answer answer) {
    worker.execute(() -> {
      InetSocketAddress stand = labModule();
      try (DatagramSocket open = stand != null ? open(0, null) : usual(MODULE_PORT)) {
        if (open == null) {
          answer.error("no wifi");
          return;
        }
        byte[] out = SEARCH_WORDS.getBytes(StandardCharsets.UTF_8);
        List<SocketAddress> targets = new ArrayList<>();
        if (stand != null)
          targets.add(stand);
        else
          for (InetAddress all : everyone)
            targets.add(new InetSocketAddress(all, MODULE_PORT));
        int went = 0;
        for (SocketAddress to : targets)
          try {
            open.send(new DatagramPacket(out, out.length, to));
            went++;
          } catch (IOException oneOfSeveral) {
            // Another target may still take it; none at all is reported below.
          }
        if (went == 0)
          throw new IOException("nowhere to send");
        List<Object> found = new ArrayList<>();
        for (Heard one : listen(open, SEARCH_WORDS, waitMs(options), MAX_REPLIES,
                 from -> stand != null ? from.equals(stand) : from.getPort() == MODULE_PORT)) {
          Map<String, Object> module = found(one.text());
          if (module != null)
            found.add(module);
        }
        answer.send(map("found", found));
      } catch (IOException | RuntimeException problem) {
        answer.error("could not search");
      }
    });
  }

  /** Whom the last usual() can reach all at once. Worker thread only. */
  private final List<InetAddress> everyone = new ArrayList<>();

  /** A socket on the Wi-Fi this device normally uses, or null when it is on none. */
  private DatagramSocket usual(int port) throws IOException {
    everyone.clear();
    for (Network network : connectivity.getAllNetworks()) {
      NetworkCapabilities caps = connectivity.getNetworkCapabilities(network);
      if (caps == null || !caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
          || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)
          || !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
          || network.equals(joined))
        continue;
      LinkProperties link = connectivity.getLinkProperties(network);
      if (link == null)
        continue;
      for (LinkAddress address : link.getLinkAddresses())
        if (address.getAddress() instanceof Inet4Address own)
          everyone.add(broadcast(own, address.getPrefixLength()));
      if (everyone.isEmpty())
        continue;
      everyone.add(InetAddress.getByName("255.255.255.255"));
      return open(port, network);
    }
    return null;
  }

  void close() {
    leave();
    worker.shutdown();
  }
}
