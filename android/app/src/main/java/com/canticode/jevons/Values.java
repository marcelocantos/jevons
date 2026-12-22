// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.*;
import org.json.*;

final class Values {
  static Map<String, Object> map(Object... pairs) {
    Map<String, Object> result = new LinkedHashMap<>();
    for (int i = 0; i < pairs.length; i += 2) result.put((String) pairs[i], pairs[i + 1]);
    return result;
  }
  @SuppressWarnings("unchecked")
  static Map<String, Object> obj(Object value) {
    return value instanceof Map ? (Map<String, Object>) value : Collections.emptyMap();
  }
  @SuppressWarnings("unchecked")
  static List<Object> list(Object value) {
    if (value instanceof List)
      return (List<Object>) value;
    Map<String, Object> m = obj(value);
    List<Object> result = new ArrayList<>();
    for (int i = 1; m.containsKey(Integer.toString(i)); i++) result.add(m.get(Integer.toString(i)));
    return result;
  }
  static double num(Object v, double fallback) {
    return v instanceof Number ? ((Number) v).doubleValue() : fallback;
  }
  /**
   * A timer's delay in milliseconds, held to [0, 7 days]. NaN would run at once, and the uptime
   * plus a huge delay wraps negative in Handler and runs at once too.
   */
  static long delayMillis(double seconds) {
    if (!(seconds >= 0)) return 0;
    return (long) (Math.min(seconds, 7 * 86400.0) * 1000);
  }
  static double n(Map<String, Object> m, String key, double fallback) {
    return num(m.get(key), fallback);
  }
  static String str(Object v) {
    return v == null ? "" : v.toString();
  }
  static String s(Map<String, Object> m, String key) {
    return str(m.get(key));
  }
  static boolean yes(Object v) {
    return Boolean.TRUE.equals(v);
  }
  static Object decode(String json) throws JSONException {
    return unpack(new JSONTokener(json).nextValue());
  }
  static Object unpack(Object v) throws JSONException {
    if (v == JSONObject.NULL)
      return null;
    if (v instanceof JSONObject) {
      JSONObject j = (JSONObject) v;
      Map<String, Object> m = new LinkedHashMap<>();
      for (Iterator<String> it = j.keys(); it.hasNext();) {
        String k = it.next();
        m.put(k, unpack(j.get(k)));
      }
      return m;
    }
    if (v instanceof JSONArray) {
      List<Object> a = new ArrayList<>();
      JSONArray j = (JSONArray) v;
      for (int i = 0; i < j.length(); i++) a.add(unpack(j.get(i)));
      return a;
    }
    return v;
  }
  static String json(Object v) {
    if (v == null)
      return "null";
    if (v instanceof Map)return new JSONObject((Map<?,?>)v).toString();
    if (v instanceof Collection)
      return new JSONArray((Collection<?>) v).toString();
    if (v instanceof String)
      return JSONObject.quote((String) v);
    return v.toString();
  }
}
