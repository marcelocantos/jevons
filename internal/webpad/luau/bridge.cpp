// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The browser host's Luau VM: the Android bridge
// (android/app/src/main/cpp/vm.cpp) ported to emscripten. The sandbox,
// the `host` table, `require`, the compile options, the 250 ms limit and
// the 128 MiB heap cap are the same; values cross as JSON strings instead
// of JNI objects.
//
// Every export that runs Luau returns a NUL-terminated string owned by the
// VM and valid until the VM's next call. Its first byte says what it is:
//   'v' + JSON  a value
//   'a'         absent: the app table has no such handler
//   'e' + text  an error (compile failure, runtime error, time limit)
// JSON is encoded with every control character escaped, so the string
// never contains a NUL of its own.
//
// Luau functions cross as {"__luau_fn": ref}. The ref is a lua_ref; the
// host gives it back with release.

#include <emscripten.h>

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <climits>
#include <string>
#include <unordered_map>

#include "lua.h"
#include "luacode.h"
#include "lualib.h"
#include "lapi.h"
#include "lstate.h"
#include "ltable.h"

// The CPU time of the thread running the VM, in milliseconds (Node, the
// only environment this build targets): what the time limit counts besides
// the clock (timeLimit). process.threadCpuUsage (Node 23.9 and later) counts
// this thread alone. An older Node has only the whole process's, which also
// counts the collector's and other threads beside the call. If neither can be
// read the answer is the clock's own time, so the limit is then spent by the
// clock alone rather than never.
EM_JS(double, jv_cpu_ms, (), {
  try {
    var u = process.threadCpuUsage ? process.threadCpuUsage() : process.cpuUsage();
    return (u.user + u.system) / 1000;
  } catch (e) {
    return performance.now();
  }
});

namespace {
// The pads' limit (android vm.cpp, LuauVM.mm): far past what a view reaches.
constexpr int MaxDepth = 128;
// JSON nested deeper than this is refused rather than parsed, so a hostile
// argument cannot exhaust the C stack. Levels past MaxDepth become nil.
constexpr int MaxParseDepth = 512;
constexpr double CallMilliseconds = 250;
// The outer limit, by the clock alone, on a call into the VM and on an
// applet call, as on the pads (android vm.cpp, LuauVM.mm). CallMilliseconds
// and AppletMilliseconds also need the CPU spent, so a call that mostly
// waits (a host function that blocks) would never be stopped by them. The
// same value as on the pads, chosen from the stalls measured on this machine
// under load (android vm.cpp, ClockCeiling).
constexpr double ClockCeilingMilliseconds = 2500;
constexpr size_t MaxHeap = 128 * 1024 * 1024;
// An applet's call (appletcall) has a shorter limit of its own inside the
// caller's, as on the pads (android vm.cpp, LuauVM.mm), and its heap may grow
// by at most AppletHeap in one call and never past AppletCeiling.
constexpr double AppletMilliseconds = 100;
constexpr double AppletReserveMilliseconds = 60;
// An applet is not started with less than this left on its clocks (the pads'
// AppletMinWindow): a window of microseconds ends inside the call's own
// start-up.
constexpr double AppletMinWindowMilliseconds = 1;
constexpr size_t AppletHeap = 32 * 1024 * 1024;
constexpr size_t AppletHostReserve = 32 * 1024 * 1024;
constexpr size_t AppletCeiling = MaxHeap - AppletHostReserve;
constexpr size_t AppletMinRoom = 1024 * 1024;
constexpr int AppletResults = 8;
// The interrupt fires on every call and loop back edge. Reading the clock
// is a call out to JavaScript, so it is read once per this many.
constexpr unsigned ClockStride = 256;
constexpr const char* FnKey = "__luau_fn";
constexpr const char* VMKey = "jevons.vm";
constexpr const char* CacheKey = "jevons.modules";
constexpr const char* Loading = "jevons.loading";

struct VM {
  lua_State* root = nullptr;
  lua_State* thread = nullptr;
  int app = LUA_NOREF;
  int depth = 0;
  unsigned ticks = 0;
  size_t heap = 0;
  double deadline = 0;
  double cpuStart = 0;
  double ceiling = 0;
  // How long a call may run by the clock alone (ClockCeilingMilliseconds, unless
  // the host set another: jv_set_clock_ceiling).
  double clockCeiling = ClockCeilingMilliseconds;
  // While an applet's function runs (appletcall): when its limit ends by the
  // clock and by the CPU, its clock ceiling, and its heap ceiling (0: none).
  double appletDeadline = 0;
  double appletCpuUntil = 0;
  double appletCeiling = 0;
  size_t heapCeiling = 0;
  // A limit that has expired: every interrupt raises again until its call
  // returns. The clock is read only every ClockStride ticks, and a pcall in
  // a loop could otherwise catch the error at the same phase forever.
  bool appletExpired = false;
  bool callExpired = false;
  // Work done since the state was made, counted rather than timed: calls
  // and loop back edges, and bytes requested. While measuring, the table
  // builtin wrappers also add their element count. Counting is off until
  // jv_measure. While it is on, the collector does not run by the clock
  // (a full collection, outside the count, happens before each top-level
  // call), so load cannot move work between calls.
  double steps = 0;
  double allocated = 0;
  bool measuring = false;
  bool countAlloc = false;
  bool builtinsWrapped = false;
  // Module name to bytecode, compiled once by load.
  std::unordered_map<std::string, std::string> modules;
  std::string out;
};

VM* vmFor(lua_State* L) {
  lua_getfield(L, LUA_REGISTRYINDEX, VMKey);
  auto* v = static_cast<VM*>(lua_touserdata(L, -1));
  lua_pop(L, 1);
  return v;
}

void* allocate(void* opaque, void* ptr, size_t oldSize, size_t size) {
  auto* vm = static_cast<VM*>(opaque);
  if (!ptr) oldSize = 0;
  if (size == 0) {
    vm->heap -= oldSize;
    free(ptr);
    return nullptr;
  }
  if (size > MaxHeap || vm->heap - oldSize > MaxHeap - size) return nullptr;
  if (vm->heapCeiling && size > oldSize && vm->heap - oldSize + size > vm->heapCeiling) return nullptr;
  void* out = realloc(ptr, size);
  if (out) vm->heap = vm->heap - oldSize + size;
  return out;
}

// ---- JSON out ----

void appendCodepoint(std::string& out, uint32_t c) {
  if (c < 0x80) {
    out += char(c);
  } else if (c < 0x800) {
    out += char(0xC0 | (c >> 6));
    out += char(0x80 | (c & 0x3F));
  } else if (c < 0x10000) {
    out += char(0xE0 | (c >> 12));
    out += char(0x80 | ((c >> 6) & 0x3F));
    out += char(0x80 | (c & 0x3F));
  } else {
    out += char(0xF0 | (c >> 18));
    out += char(0x80 | ((c >> 12) & 0x3F));
    out += char(0x80 | ((c >> 6) & 0x3F));
    out += char(0x80 | (c & 0x3F));
  }
}

// Length of the well-formed UTF-8 sequence at s (at most n bytes), or 0.
size_t utf8Sequence(const unsigned char* s, size_t n) {
  unsigned char c = s[0];
  size_t len;
  uint32_t cp, min;
  if (c < 0x80) return 1;
  if (c >= 0xC2 && c <= 0xDF) {
    len = 2, cp = c & 0x1F, min = 0x80;
  } else if (c >= 0xE0 && c <= 0xEF) {
    len = 3, cp = c & 0x0F, min = 0x800;
  } else if (c >= 0xF0 && c <= 0xF4) {
    len = 4, cp = c & 0x07, min = 0x10000;
  } else {
    return 0;
  }
  if (n < len) return 0;
  for (size_t i = 1; i < len; i++) {
    if ((s[i] & 0xC0) != 0x80) return 0;
    cp = (cp << 6) | (s[i] & 0x3F);
  }
  if (cp < min || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF)) return 0;
  return len;
}

// A Luau string is bytes; JSON text is UTF-8. A byte that does not start
// a well-formed sequence becomes U+FFFD.
void quote(std::string& out, const char* s, size_t n) {
  static const char* hex = "0123456789abcdef";
  out += '"';
  auto* u = reinterpret_cast<const unsigned char*>(s);
  for (size_t i = 0; i < n;) {
    unsigned char c = u[i];
    if (c >= 0x80) {
      size_t len = utf8Sequence(u + i, n - i);
      if (len == 0) {
        out += "\\ufffd";
        i++;
      } else {
        out.append(s + i, len);
        i += len;
      }
      continue;
    }
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\b': out += "\\b"; break;
      case '\f': out += "\\f"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (c < 0x20) {
          out += "\\u00";
          out += hex[c >> 4];
          out += hex[c & 0xF];
        } else {
          out += char(c);
        }
    }
    i++;
  }
  out += '"';
}

void number(std::string& out, double d) {
  if (std::isnan(d) || std::isinf(d)) {
    out += "null";
    return;
  }
  char b[32];
  // Shortest of 15 or 17 significant digits that reads back exactly.
  snprintf(b, sizeof b, "%.15g", d);
  if (strtod(b, nullptr) != d) snprintf(b, sizeof b, "%.17g", d);
  out += b;
}

void encode(lua_State* L, int index, int depth, std::string& out) {
  if (depth > MaxDepth || !lua_checkstack(L, 4)) {
    fprintf(stderr, "jevons: a value nested past %d tables was dropped\n", MaxDepth);
    out += "null";
    return;
  }
  index = lua_absindex(L, index);
  switch (lua_type(L, index)) {
    case LUA_TBOOLEAN:
      out += lua_toboolean(L, index) ? "true" : "false";
      return;
    case LUA_TNUMBER:
      number(out, lua_tonumber(L, index));
      return;
    case LUA_TSTRING: {
      size_t n;
      const char* s = lua_tolstring(L, index, &n);
      quote(out, s, n);
      return;
    }
    case LUA_TFUNCTION: {
      lua_pushvalue(L, index);
      int ref = lua_ref(L, -1);
      lua_pop(L, 1);
      out += "{\"";
      out += FnKey;
      out += "\":";
      out += std::to_string(ref);
      out += '}';
      return;
    }
    case LUA_TTABLE:
      break;
    default:
      out += "null";
      return;
  }
  int n = lua_objlen(L, index), count = 0;
  lua_pushnil(L);
  while (lua_next(L, index)) {
    count++;
    lua_pop(L, 1);
  }
  if (n > 0 && n == count) {
    out += '[';
    for (int i = 1; i <= n; i++) {
      if (i > 1) out += ',';
      lua_rawgeti(L, index, i);
      encode(L, -1, depth + 1, out);
      lua_pop(L, 1);
    }
    out += ']';
    return;
  }
  out += '{';
  bool first = true;
  lua_pushnil(L);
  while (lua_next(L, index)) {
    int kt = lua_type(L, -2);
    if (kt == LUA_TSTRING || kt == LUA_TNUMBER) {
      if (!first) out += ',';
      first = false;
      if (kt == LUA_TSTRING) {
        size_t kn;
        const char* k = lua_tolstring(L, -2, &kn);
        quote(out, k, kn);
      } else {
        char b[64];
        snprintf(b, sizeof b, "%g", lua_tonumber(L, -2));
        quote(out, b, strlen(b));
      }
      out += ':';
      encode(L, -1, depth + 1, out);
    }
    lua_pop(L, 1);
  }
  out += '}';
}

// ---- JSON in ----
//
// Parses straight onto the Lua stack. It runs only in protected mode, so a
// syntax error is a Luau error.

struct Parser {
  lua_State* L;
  const char* start;
  const char* p;
  const char* end;
};

void fail(Parser& r, const char* what) {
  luaL_error(r.L, "invalid JSON at byte %d: %s", int(r.p - r.start), what);
}

void space(Parser& r) {
  while (r.p < r.end && (*r.p == ' ' || *r.p == '\t' || *r.p == '\n' || *r.p == '\r')) r.p++;
}

bool take(Parser& r, char c) {
  space(r);
  if (r.p < r.end && *r.p == c) {
    r.p++;
    return true;
  }
  return false;
}

unsigned hex4(Parser& r) {
  if (r.end - r.p < 4) fail(r, "short \\u escape");
  unsigned v = 0;
  for (int i = 0; i < 4; i++) {
    char c = *r.p++;
    v <<= 4;
    if (c >= '0' && c <= '9')
      v |= c - '0';
    else if (c >= 'a' && c <= 'f')
      v |= c - 'a' + 10;
    else if (c >= 'A' && c <= 'F')
      v |= c - 'A' + 10;
    else
      fail(r, "bad \\u escape");
  }
  return v;
}

// After the opening quote. A lone surrogate becomes U+FFFD.
void string(Parser& r, std::string& s) {
  for (;;) {
    if (r.p >= r.end) fail(r, "unterminated string");
    unsigned char c = *r.p++;
    if (c == '"') return;
    if (c < 0x20) fail(r, "control character in string");
    if (c != '\\') {
      s += char(c);
      continue;
    }
    if (r.p >= r.end) fail(r, "unterminated escape");
    switch (*r.p++) {
      case '"': s += '"'; break;
      case '\\': s += '\\'; break;
      case '/': s += '/'; break;
      case 'b': s += '\b'; break;
      case 'f': s += '\f'; break;
      case 'n': s += '\n'; break;
      case 'r': s += '\r'; break;
      case 't': s += '\t'; break;
      case 'u': {
        uint32_t cp = hex4(r);
        if (cp >= 0xD800 && cp <= 0xDBFF) {
          if (r.end - r.p >= 6 && r.p[0] == '\\' && r.p[1] == 'u') {
            const char* save = r.p;
            r.p += 2;
            uint32_t lo = hex4(r);
            if (lo >= 0xDC00 && lo <= 0xDFFF) {
              cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
            } else {
              cp = 0xFFFD;
              r.p = save;
            }
          } else {
            cp = 0xFFFD;
          }
        } else if (cp >= 0xDC00 && cp <= 0xDFFF) {
          cp = 0xFFFD;
        }
        appendCodepoint(s, cp);
        break;
      }
      default:
        fail(r, "bad escape");
    }
  }
}

double numeral(Parser& r) {
  const char* start = r.p;
  auto digits = [&] {
    const char* d = r.p;
    while (r.p < r.end && *r.p >= '0' && *r.p <= '9') r.p++;
    return r.p > d;
  };
  if (r.p < r.end && *r.p == '-') r.p++;
  if (r.p < r.end && *r.p == '0')
    r.p++;
  else if (!digits())
    fail(r, "bad number");
  if (r.p < r.end && *r.p == '.') {
    r.p++;
    if (!digits()) fail(r, "bad fraction");
  }
  if (r.p < r.end && (*r.p == 'e' || *r.p == 'E')) {
    r.p++;
    if (r.p < r.end && (*r.p == '+' || *r.p == '-')) r.p++;
    if (!digits()) fail(r, "bad exponent");
  }
  return strtod(std::string(start, r.p).c_str(), nullptr);
}

void literal(Parser& r, const char* word) {
  size_t n = strlen(word);
  if (size_t(r.end - r.p) < n || memcmp(r.p, word, n) != 0) fail(r, "unexpected token");
  r.p += n;
}

// Parses one value and, when emit is set, pushes it. Past MaxDepth a value
// is parsed but pushed as nil, as vm.cpp does.
void parse(Parser& r, bool emit, int depth) {
  if (depth > MaxParseDepth) fail(r, "nested too deeply");
  bool keep = emit && depth <= MaxDepth;
  if (keep && !lua_checkstack(r.L, 4)) luaL_error(r.L, "Luau stack overflow");
  space(r);
  if (r.p >= r.end) fail(r, "unexpected end");
  switch (*r.p) {
    case '{': {
      r.p++;
      if (keep) lua_newtable(r.L);
      int members = 0;
      bool fnKey = false;
      if (!take(r, '}')) {
        for (;;) {
          if (!take(r, '"')) fail(r, "expected a key");
          std::string key;
          string(r, key);
          if (!take(r, ':')) fail(r, "expected ':'");
          if (keep) lua_pushlstring(r.L, key.data(), key.size());
          parse(r, keep, depth + 1);
          if (keep) lua_rawset(r.L, -3);
          members++;
          fnKey = key == FnKey;
          if (take(r, '}')) break;
          if (!take(r, ',')) fail(r, "expected ',' or '}'");
        }
      }
      // {"__luau_fn": ref} alone is a Luau function the host holds.
      if (keep && members == 1 && fnKey) {
        lua_getfield(r.L, -1, FnKey);
        if (lua_isnumber(r.L, -1)) {
          int ref = lua_tointeger(r.L, -1);
          lua_pop(r.L, 2);
          lua_getref(r.L, ref);
        } else {
          lua_pop(r.L, 1);
        }
      }
      break;
    }
    case '[': {
      r.p++;
      if (keep) lua_newtable(r.L);
      if (!take(r, ']')) {
        for (int i = 1;; i++) {
          parse(r, keep, depth + 1);
          if (keep) lua_rawseti(r.L, -2, i);
          if (take(r, ']')) break;
          if (!take(r, ',')) fail(r, "expected ',' or ']'");
        }
      }
      break;
    }
    case '"': {
      r.p++;
      std::string s;
      string(r, s);
      if (keep) lua_pushlstring(r.L, s.data(), s.size());
      break;
    }
    case 't':
      literal(r, "true");
      if (keep) lua_pushboolean(r.L, 1);
      break;
    case 'f':
      literal(r, "false");
      if (keep) lua_pushboolean(r.L, 0);
      break;
    case 'n':
      literal(r, "null");
      if (keep) lua_pushnil(r.L);
      break;
    default: {
      double d = numeral(r);
      if (keep) lua_pushnumber(r.L, d);
    }
  }
  if (emit && !keep) lua_pushnil(r.L);
}

// Pushes each element of a JSON array as its own stack slot.
int parseArgs(lua_State* L, const char* json) {
  Parser r{L, json, json, json + strlen(json)};
  int n = 0;
  if (!take(r, '[')) fail(r, "arguments must be an array");
  if (!take(r, ']')) {
    for (;;) {
      if (!lua_checkstack(L, 8)) luaL_error(L, "too many arguments");
      parse(r, true, 1);
      n++;
      if (take(r, ']')) break;
      if (!take(r, ',')) fail(r, "expected ',' or ']'");
    }
  }
  space(r);
  if (r.p != r.end) fail(r, "trailing characters");
  return n;
}

void parseValue(lua_State* L, const char* json, size_t n) {
  Parser r{L, json, json, json + n};
  parse(r, true, 0);
  space(r);
  if (r.p != r.end) fail(r, "trailing characters");
}

// ---- Luau ----

double now() { return emscripten_get_now(); }

// Bytecode, or an empty string and the compiler's message in error.
std::string compile(const std::string& source, std::string& error) {
  lua_CompileOptions options{};
  options.optimizationLevel = 2;
  options.debugLevel = 1;
  size_t n = 0;
  char* bytes = luau_compile(source.data(), source.size(), &options, &n);
  if (!bytes) {
    error = "compiler returned nothing";
    return {};
  }
  std::string result(bytes, n);
  free(bytes);
  if (result.empty() || result[0] == 0) {
    error = result.size() > 1 ? result.substr(1) : "did not compile";
    return {};
  }
  return result;
}

// loadapplet(source, name, env): as on the pads (android vm.cpp, LuauVM.mm),
// on a thread of its own whose globals are env, so its imports resolve
// against env and never against the real globals.
constexpr size_t MaxAppletBytes = 64 << 10;
int loadApplet(lua_State* L) {
  size_t n = 0;
  const char* source = luaL_checklstring(L, 1, &n);
  const char* name = luaL_checkstring(L, 2);
  luaL_checktype(L, 3, LUA_TTABLE);
  lua_settop(L, 3);
  if (n > MaxAppletBytes) {
    lua_pushnil(L);
    lua_pushstring(L, "applet source is too long");
    return 2;
  }
  std::string error;
  std::string bc = compile(std::string(source, n), error);
  if (bc.empty()) {
    lua_pushnil(L);
    lua_pushstring(L, error.c_str());
    return 2;
  }
  lua_setsafeenv(L, 3, false);
  std::string chunk = "=applet/" + std::string(name);
  lua_State* T = lua_newthread(L);
  lua_pushvalue(L, 3);
  lua_xmove(L, T, 1);
  lua_replace(T, LUA_GLOBALSINDEX);
  int status = luau_load(T, chunk.c_str(), bc.data(), bc.size(), 0);
  lua_xmove(T, L, 1);
  lua_remove(L, 4);
  if (status != 0) {
    lua_pushnil(L);
    lua_insert(L, -2);
    return 2;
  }
  return 1;
}

int require(lua_State* L) {
  const char* name = luaL_checkstring(L, 1);
  VM* vm = vmFor(L);
  lua_getfield(L, LUA_REGISTRYINDEX, CacheKey);
  int cache = lua_gettop(L);
  lua_getfield(L, cache, name);
  if (lua_type(L, -1) == LUA_TSTRING && strcmp(lua_tostring(L, -1), Loading) == 0)
    luaL_error(L, "require cycle through %s", name);
  if (!lua_isnil(L, -1)) return 1;
  lua_pop(L, 1);
  auto it = vm->modules.find(name);
  if (it == vm->modules.end()) luaL_error(L, "missing module %s", name);
  lua_pushstring(L, Loading);
  lua_setfield(L, cache, name);
  std::string chunk = "=" + std::string(name);
  int status = luau_load(L, chunk.c_str(), it->second.data(), it->second.size(), 0);
  if (status == 0) status = lua_pcall(L, 0, 1, 0);
  if (status != 0) {
    // A module that failed may be required again; it is not a cycle.
    lua_pushnil(L);
    lua_setfield(L, cache, name);
    lua_error(L);
  }
  if (lua_isnil(L, -1)) {
    lua_pop(L, 1);
    lua_pushboolean(L, 1);
  }
  lua_pushvalue(L, -1);
  lua_setfield(L, cache, name);
  return 1;
}

// A call is stopped once it has run past the limit by the clock and has
// also spent that long on the CPU: the same rule as on the pads (android
// vm.cpp, LuauVM.mm), where it keeps a busy device from stopping healthy
// work. On a test machine at load 60 to 240 a call that does a few
// milliseconds of work waits for a core for hundreds, and a limit by the
// clock alone stopped it for the waiting (budget, composer and voice tests,
// 2026-12-17 and 18). A loop that runs away still spends the CPU and is
// still stopped. Both must be past the limit, so a call is stopped no
// sooner than by the clock alone; where only the whole process's CPU time
// can be read (jv_cpu_ms), other threads' work can make the CPU side reach
// the limit sooner, never the clock side.
//
// A call that mostly waits spends little CPU, so each limit also has a
// ceiling by the clock alone (ClockCeilingMilliseconds), which it is stopped
// at whatever the CPU says. The CPU is read once, and only when the clock
// is past a limit.
void timeLimit(lua_State* L, VM* v) {
  if (v->deadline <= 0 && v->appletDeadline <= 0) return;
  double t = now(), cpu = -1;
  auto spent = [&] {
    if (cpu < 0) cpu = jv_cpu_ms();
    return cpu;
  };
  // Both stay armed until their calls return, so a pcall in a loop cannot
  // catch its way past either.
  if (v->appletExpired || (v->appletDeadline > 0 && (t > v->appletCeiling || (t > v->appletDeadline && spent() > v->appletCpuUntil)))) {
    v->appletExpired = true;
    luaL_error(L, "applet exceeded its time limit");
  }
  if (v->callExpired || (v->deadline > 0 && (t > v->ceiling || (t > v->deadline && spent() - v->cpuStart > CallMilliseconds)))) {
    v->callExpired = true;
    luaL_error(L, "module exceeded its execution time limit");
  }
}

// appletcall(fn, ...): as on the pads (nil and why when fn did not run for
// want of time, false and why when it failed, else true and at most
// AppletResults values). The applet's limit ends, by the clock and by the
// CPU, AppletReserveMilliseconds before the caller's would, so whichever of
// the two crosses last, the caller's own limit has not.
int appletDidNotRun(lua_State* L, bool fault, const char* why) {
  lua_settop(L, 0);
  if (fault) lua_pushboolean(L, 0);
  else lua_pushnil(L);
  lua_pushstring(L, why);
  return 2;
}
// An applet's limit as it would be set now: by the clock, by the CPU, and its
// clock ceiling, each ending before the caller's. False when any leaves less
// than AppletMinWindowMilliseconds: the applet is not started.
struct AppletWindow {
  double until, cpuUntil, ceiling;
};
bool appletWindow(const VM* v, AppletWindow& w) {
  double start = now(), cpu = jv_cpu_ms();
  w.until = start + AppletMilliseconds;
  w.cpuUntil = cpu + AppletMilliseconds;
  w.ceiling = start + v->clockCeiling;
  if (v->deadline > 0) {
    w.until = std::min(w.until, v->deadline - AppletReserveMilliseconds);
    w.cpuUntil = std::min(w.cpuUntil, v->cpuStart + CallMilliseconds - AppletReserveMilliseconds);
    w.ceiling = std::min(w.ceiling, v->ceiling - AppletReserveMilliseconds);
  }
  if (v->appletDeadline > 0) {
    w.until = std::min(w.until, v->appletDeadline);
    w.cpuUntil = std::min(w.cpuUntil, v->appletCpuUntil);
    w.ceiling = std::min(w.ceiling, v->appletCeiling);
  }
  return (w.until - start >= AppletMinWindowMilliseconds || w.cpuUntil - cpu >= AppletMinWindowMilliseconds) &&
         w.ceiling - start >= AppletMinWindowMilliseconds;
}
int appletCall(lua_State* L) {
  luaL_checktype(L, 1, LUA_TFUNCTION);
  auto* v = static_cast<VM*>(lua_callbacks(L)->userdata);
  AppletWindow w;
  if (!appletWindow(v, w)) return appletDidNotRun(L, false, "applet had no time left to run");
  if (!lua_checkstack(L, AppletResults + 2)) return appletDidNotRun(L, true, "applet was given too many arguments");
  size_t limit = AppletCeiling;
  if (v->heapCeiling && v->heapCeiling < limit) limit = v->heapCeiling;
  if (v->heap + AppletHeap > limit) {
    bool counting = v->countAlloc;
    v->countAlloc = false;
    lua_gc(L, LUA_GCCOLLECT, 0);
    if (v->measuring) lua_gc(L, LUA_GCSTOP, 0);
    v->countAlloc = counting;
    // The collection is the host's work, not the applet's, and can take a
    // good part of the window it was given: the window is made again, so the
    // applet starts with what is left, or not at all.
    if (!appletWindow(v, w)) return appletDidNotRun(L, false, "applet had no time left to run");
  }
  if (v->heap + AppletMinRoom > limit) return appletDidNotRun(L, true, "not enough memory left for applets");
  double savedDeadline = v->appletDeadline, savedCpu = v->appletCpuUntil, savedClock = v->appletCeiling;
  bool savedExpired = v->appletExpired;
  size_t savedCeiling = v->heapCeiling;
  v->appletDeadline = w.until;
  v->appletCpuUntil = w.cpuUntil;
  v->appletCeiling = w.ceiling;
  v->appletExpired = false;
  v->heapCeiling = std::min(v->heap + AppletHeap, limit);
  int status = lua_pcall(L, lua_gettop(L) - 1, LUA_MULTRET, 0);
  v->appletDeadline = savedDeadline;
  v->appletCpuUntil = savedCpu;
  v->appletCeiling = savedClock;
  // A caller's limit that ran out while this call ran stays latched, as if
  // it had seen its own expiry.
  double after = now();
  v->appletExpired = savedExpired || (savedDeadline > 0 && (after > savedClock || (after > savedDeadline && jv_cpu_ms() > savedCpu)));
  v->heapCeiling = savedCeiling;
  int n = lua_gettop(L);
  if (status == 0 && n > AppletResults) return appletDidNotRun(L, true, "applet returned too many values");
  lua_pushboolean(L, status == 0);
  lua_insert(L, 1);
  return n + 1;
}

// Bytes requested. A realloc reports its old size and its new size; adding
// the new size would count the bytes it kept a second time. A shrink
// requests nothing. Frees are not requests, and are not subtracted: the
// sum is what the call asked for, not how much it kept.
void allocated(lua_State* L, void*, size_t osize, size_t nsize, uint8_t, int, int) {
  auto* v = static_cast<VM*>(lua_callbacks(L)->userdata);
  if (v->countAlloc && nsize > osize) v->allocated += double(nsize - osize);
}

// math.random is seeded from the time, the clock and the state pointer
// (lmathlib.cpp). A fixed seed makes a measuring VM's draws repeat.
void seedRandom(lua_State* L) {
  int top = lua_gettop(L);
  lua_getglobal(L, "math");
  if (lua_istable(L, -1)) {
    lua_getfield(L, -1, "randomseed");
    lua_pushinteger(L, 1);
    if (lua_pcall(L, 1, 0, 0) != 0) lua_pop(L, 1);
  }
  lua_settop(L, top);
}

// Drop garbage, then stop the collector. Its trigger estimates the
// allocation rate from lua_clock (lgc.cpp, getheaptrigger), which is
// emscripten_get_now here, so a loaded machine starts a cycle in a
// different call than an idle one. Stopped, it cannot. The full
// collection's own requests are not counted. luaC_fullgc arms the
// trigger again, so the stop comes after it.
void settleHeap(VM* v) {
  v->countAlloc = false;
  lua_gc(v->root, LUA_GCCOLLECT, 0);
  lua_gc(v->root, LUA_GCSTOP, 0);
  v->countAlloc = true;
}

// The VM is callback userdata, set in jv_create. An interrupt runs where
// values may sit above top, and where top is already the frame end. A push
// from here overwrites those values, and a push on every loop back edge
// grows the frame until a loop of table.unpack overflows it. The deadline
// error is the one push, and it aborts the call. onallocate only adds to a
// counter. Neither the interrupt nor the allocator touches the stack on the
// path that runs for every safepoint.
void interrupt(lua_State* L, int gc) {
  if (gc >= 0) return;
  auto* v = static_cast<VM*>(lua_callbacks(L)->userdata);
  v->steps++;
  if (v->appletExpired || v->callExpired || ++v->ticks % ClockStride == 0) timeLimit(L, v);
}

// Sequence length without a metamethod. A __len that errors or lies must
// not change what the builtin itself does; this number is only a count.
int sequenceLen(lua_State* L, int idx) {
  if (!lua_istable(L, idx)) return -1;
  const TValue* o = luaA_toobject(L, idx);
  if (!o) return -1;
  return luaH_getn(hvalue(o));
}

bool wholeNumber(lua_State* L, int idx, int& out) {
  if (!lua_isnumber(L, idx)) return false;
  double n = lua_tonumber(L, idx);
  if (!(n >= 0 && n <= double(INT_MAX))) return false;
  out = int(n);
  return double(out) == n;
}

void addElements(lua_State* L, double n) {
  if (n <= 0) return;
  auto* v = static_cast<VM*>(lua_callbacks(L)->userdata);
  if (v && v->measuring) v->steps += n;
}

int callOriginal(lua_State* L) {
  int n = lua_gettop(L);
  lua_pushvalue(L, lua_upvalueindex(1));
  lua_insert(L, 1);
  lua_call(L, n, LUA_MULTRET);
  return lua_gettop(L);
}

// Element counts for the table builtins, added only while measuring.
// Installed over the real functions before the bundle loads. A sandboxed
// fastcall never enters the function, so that call is not counted.
// Not counted, measured in unpack_test.mjs: a statement table.insert(t, v)
// and a local the compiler still knows is that builtin; global unpack,
// which is a separate closure; table.clear, which is not wrapped;
// table.create with no fill value. table.create and table.clear are
// fastcalls only when LuauCompileTableBuiltinsCreateClear is on, and this
// build leaves it off, so a create that fills is counted. table.unpack
// that keeps every result is a fastcall only while the sequence fits in
// the stack the call already has; a small constructor is not counted, and
// from 64 elements in a small function the fastcall declines and the range
// is counted. A fixed number of results always misses the fastcall and is
// counted. find on a hit counts through the index it returns, and on a
// miss counts the sequence, not the hole that ended the scan. move counts
// its range once.

int countedFind(lua_State* L) {
  int init = 1;
  int len = sequenceLen(L, 1);
  int given = 0;
  if (lua_gettop(L) >= 3 && !lua_isnil(L, 3) && wholeNumber(L, 3, given)) init = given;
  int n = callOriginal(L);
  if (len >= 0 && init >= 1) {
    int at = 0;
    if (n >= 1 && wholeNumber(L, 1, at) && at >= init)
      addElements(L, double(at) - double(init) + 1);
    else if (len >= init)
      addElements(L, double(len) - double(init) + 1);
  }
  return n;
}

int countedConcat(lua_State* L) {
  int len = sequenceLen(L, 1);
  if (len >= 0) {
    int i = 1, last = len, given = 0;
    if (lua_gettop(L) >= 3 && !lua_isnil(L, 3) && wholeNumber(L, 3, given)) i = given;
    if (lua_gettop(L) >= 4 && !lua_isnil(L, 4) && wholeNumber(L, 4, given)) last = given;
    if (last >= i) addElements(L, double(last) - double(i) + 1);
  }
  return callOriginal(L);
}

int countedMove(lua_State* L) {
  int f = 0, e = 0;
  if (wholeNumber(L, 2, f) && wholeNumber(L, 3, e) && e >= f)
    addElements(L, double(e) - double(f) + 1);
  return callOriginal(L);
}

int countedInsert(lua_State* L) {
  int len = sequenceLen(L, 1);
  int argc = lua_gettop(L);
  if (len >= 0 && argc == 2) {
    addElements(L, 1);
  } else if (len >= 0 && argc >= 3) {
    int pos = 0;
    if (wholeNumber(L, 2, pos) && pos >= 1 && pos <= len)
      addElements(L, double(len) - double(pos) + 1);
    else
      addElements(L, 1);
  }
  return callOriginal(L);
}

int countedRemove(lua_State* L) {
  int len = sequenceLen(L, 1);
  if (len >= 1) {
    int pos = len, given = 0;
    if (lua_gettop(L) >= 2 && !lua_isnil(L, 2) && wholeNumber(L, 2, given)) pos = given;
    if (pos >= 1 && pos <= len) addElements(L, double(len) - double(pos) + 1);
  }
  return callOriginal(L);
}

int countedUnpack(lua_State* L) {
  int len = sequenceLen(L, 1);
  if (len >= 0) {
    int i = 1, last = len, given = 0;
    if (lua_gettop(L) >= 2 && !lua_isnil(L, 2) && wholeNumber(L, 2, given)) i = given;
    if (lua_gettop(L) >= 3 && !lua_isnil(L, 3) && wholeNumber(L, 3, given)) last = given;
    if (last >= i) addElements(L, double(last) - double(i) + 1);
  }
  return callOriginal(L);
}

int countedCreate(lua_State* L) {
  int size = 0;
  if (wholeNumber(L, 1, size) && size > 0 && !lua_isnoneornil(L, 2)) addElements(L, size);
  return callOriginal(L);
}

void wrapTableBuiltins(VM* v) {
  if (v->builtinsWrapped) return;
  lua_State* L = v->root;
  int top = lua_gettop(L);
  lua_getglobal(L, "table");
  if (!lua_istable(L, -1)) {
    lua_settop(L, top);
    return;
  }
  int frozen = lua_getreadonly(L, -1);
  if (frozen) lua_setreadonly(L, -1, 0);
  struct Item {
    const char* name;
    lua_CFunction fn;
  };
  const Item items[] = {
      {"find", countedFind},   {"concat", countedConcat}, {"move", countedMove},
      {"insert", countedInsert}, {"remove", countedRemove}, {"unpack", countedUnpack},
      {"create", countedCreate},
  };
  for (const Item& item : items) {
    lua_getfield(L, -1, item.name);
    if (lua_isfunction(L, -1)) {
      lua_pushcclosure(L, item.fn, item.name, 1);
      lua_setfield(L, -2, item.name);
    } else {
      lua_pop(L, 1);
    }
  }
  if (frozen) lua_setreadonly(L, -1, 1);
  lua_settop(L, top);
  v->builtinsWrapped = true;
}
}  // namespace

// The page's host function: name and arguments as JSON, back 'v' + JSON or
// 'e' + message, in a string from malloc that the caller frees. A
// JavaScript exception never crosses into Luau's frames.
EM_JS(char*, jv_host_call, (int vm, const char* name, const char* args), {
  var out;
  try {
    out = 'v' + Module['hostCall'](vm, UTF8ToString(name), UTF8ToString(args));
  } catch (e) {
    out = 'e' + ((e && e.message) || String(e));
  }
  return stringToNewUTF8(out);
});

namespace {
int host(lua_State* L) {
  VM* v = vmFor(L);
  const char* name = lua_tostring(L, lua_upvalueindex(1));
  int n = lua_gettop(L);
  std::string args = "[";
  for (int i = 1; i <= n; i++) {
    if (i > 1) args += ',';
    encode(L, i, 0, args);
  }
  args += ']';
  char* raw = jv_host_call(int(reinterpret_cast<uintptr_t>(v)), name, args.c_str());
  std::string result(raw ? raw : "enothing came back");
  free(raw);
  if (result.empty() || result[0] != 'v') {
    lua_pushfstring(L, "host.%s failed: %s", name, result.empty() ? "" : result.c_str() + 1);
    std::string().swap(result);
    std::string().swap(args);
    lua_error(L);
  }
  lua_settop(L, 0);
  parseValue(L, result.data() + 1, result.size() - 1);
  // A slow host call counts against the limit the next interrupt would
  // otherwise check only every ClockStride ticks.
  timeLimit(L, v);
  return 1;
}

enum class Kind { Load, Call, Invoke };
struct Job {
  Kind kind;
  VM* v;
  const char* text;   // modules JSON (Load) or arguments JSON
  const char* name;   // entry (Load) or handler name (Call)
  int ref;            // Invoke
  bool absent = false;
};

// Runs in protected mode: parse, call, encode, so a Luau error raised
// anywhere along the way comes back as an error result.
int dispatch(lua_State* L) {
  auto* j = static_cast<Job*>(lua_touserdata(L, 1));
  lua_settop(L, 0);
  VM* v = j->v;
  if (j->kind == Kind::Load) {
    parseValue(L, j->text, strlen(j->text));
    if (!lua_istable(L, 1)) luaL_error(L, "modules must be an object of name to source");
    v->modules.clear();
    lua_newtable(L);
    lua_setfield(L, LUA_REGISTRYINDEX, CacheKey);
    if (v->app != LUA_NOREF) {
      lua_unref(L, v->app);
      v->app = LUA_NOREF;
    }
    lua_pushnil(L);
    while (lua_next(L, 1)) {
      if (lua_type(L, -2) != LUA_TSTRING || lua_type(L, -1) != LUA_TSTRING)
        luaL_error(L, "modules must map names to source text");
      size_t sn;
      const char* s = lua_tolstring(L, -1, &sn);
      std::string name = lua_tostring(L, -2), error;
      std::string bc = compile(std::string(s, sn), error);
      if (bc.empty()) {
        lua_pushfstring(L, "%s%s%s", name.c_str(), error[0] == ':' ? "" : ": ", error.c_str());
        std::string().swap(name);
        std::string().swap(error);
        lua_error(L);
      }
      v->modules[name] = std::move(bc);
      lua_pop(L, 1);
    }
    // The limit is on running the modules, not on compiling them: the asm.js
    // build compiles the whole bundle in about the limit itself, and a pad
    // module a few lines longer stopped loading there.
    double t = now();
    v->deadline = t + CallMilliseconds;
    v->ceiling = t + v->clockCeiling;
    v->callExpired = false;
    v->cpuStart = jv_cpu_ms();
    v->ticks = 0;
    lua_settop(L, 0);
    lua_pushcfunction(L, require, "require");
    lua_pushstring(L, j->name);
    lua_call(L, 1, 1);
    if (!lua_istable(L, -1)) luaL_error(L, "entry must return an app table");
    v->app = lua_ref(L, -1);
    v->out = "vnull";
    return 0;
  }
  if (j->kind == Kind::Call) {
    if (v->app == LUA_NOREF) {
      j->absent = true;
      return 0;
    }
    lua_getref(L, v->app);
    lua_getfield(L, -1, j->name);
    lua_remove(L, -2);
    if (!lua_isfunction(L, -1)) {
      j->absent = true;
      return 0;
    }
  } else {
    lua_getref(L, j->ref);
    if (!lua_isfunction(L, -1)) luaL_error(L, "function reference %d is not live", j->ref);
  }
  int n = parseArgs(L, j->text);
  lua_call(L, n, 1);
  std::string out = "v";
  encode(L, -1, 0, out);
  v->out.swap(out);
  return 0;
}

// A call into the bundle from the host. One made while an applet's function
// runs (a host function it called that calls back) is the host's own work:
// the applet's limits are set aside for it and put back after.
const char* run(Job& j) {
  VM* v = j.v;
  double appletDeadline = v->appletDeadline, appletCpuUntil = v->appletCpuUntil, appletCeiling = v->appletCeiling;
  bool appletExpired = v->appletExpired;
  size_t heapCeiling = v->heapCeiling;
  v->appletDeadline = 0;
  v->appletCpuUntil = 0;
  v->appletCeiling = 0;
  v->appletExpired = false;
  v->heapCeiling = 0;
  if (v->depth++ == 0) {
    // Before the limit's clock starts, and before this call is counted.
    if (v->measuring) settleHeap(v);
    double t = now();
    v->deadline = t + CallMilliseconds;
    v->ceiling = t + v->clockCeiling;
    v->callExpired = false;
    v->cpuStart = jv_cpu_ms();
    v->ticks = 0;
  }
  lua_State* L = v->thread;
  int top = lua_gettop(L);
  lua_pushcfunction(L, dispatch, "dispatch");
  lua_pushlightuserdata(L, &j);
  int code = lua_pcall(L, 1, 0, 0);
  if (--v->depth == 0) {
    v->deadline = 0;
    v->callExpired = false;
  }
  v->appletDeadline = appletDeadline;
  v->appletCpuUntil = appletCpuUntil;
  v->appletCeiling = appletCeiling;
  v->appletExpired = appletExpired;
  v->heapCeiling = heapCeiling;
  if (code != 0) {
    const char* s = lua_tostring(L, -1);
    if (s)
      v->out = std::string("e") + s;
    else
      v->out = std::string("eLuau error object is a ") + luaL_typename(L, -1) + " value";
  } else if (j.absent) {
    v->out = "a";
  }
  lua_settop(L, top);
  return v->out.c_str();
}

int setup(lua_State* L) {
  auto* names = static_cast<const char*>(lua_touserdata(L, 1));
  lua_settop(L, 0);
  parseValue(L, names, strlen(names));
  if (!lua_istable(L, 1)) luaL_error(L, "host names must be an array");
  lua_newtable(L);
  int n = lua_objlen(L, 1);
  for (int i = 1; i <= n; i++) {
    lua_rawgeti(L, 1, i);
    if (lua_type(L, -1) != LUA_TSTRING) luaL_error(L, "host names must be strings");
    const char* name = lua_tostring(L, -1);
    lua_pushcclosure(L, host, name, 1);
    lua_setfield(L, 2, name);
  }
  lua_setglobal(L, "host");
  return 0;
}
}  // namespace

extern "C" {

// hostNames: JSON array of strings. Returns 0 when the state cannot be made.
EMSCRIPTEN_KEEPALIVE int jv_create(const char* hostNames) {
  auto* v = new VM;
  v->root = lua_newstate(allocate, v);
  if (!v->root) {
    delete v;
    return 0;
  }
  lua_State* L = v->root;
  luaL_openlibs(L);
  lua_pushlightuserdata(L, v);
  lua_setfield(L, LUA_REGISTRYINDEX, VMKey);
  lua_newtable(L);
  lua_setfield(L, LUA_REGISTRYINDEX, CacheKey);
  lua_pushcfunction(L, setup, "setup");
  lua_pushlightuserdata(L, const_cast<char*>(hostNames));
  if (lua_pcall(L, 1, 0, 0) != 0) {
    lua_close(L);
    delete v;
    return 0;
  }
  lua_pushcfunction(L, require, "require");
  lua_setglobal(L, "require");
  lua_pushcfunction(L, loadApplet, "loadapplet");
  lua_setglobal(L, "loadapplet");
  lua_pushcfunction(L, appletCall, "appletcall");
  lua_setglobal(L, "appletcall");
  lua_callbacks(L)->userdata = v;
  lua_callbacks(L)->interrupt = interrupt;
  // onallocate is installed only while measuring (jv_measure). A callback
  // on every allocation is not part of the pad's running VM.
  luaL_sandbox(L);
  v->thread = lua_newthread(L);
  lua_ref(L, -1);
  lua_pop(L, 1);
  luaL_sandboxthread(v->thread);
  return int(reinterpret_cast<uintptr_t>(v));
}

// modules: JSON object of name to source. Compiles every module, then runs
// require(entry), which must return the app table. 'vnull' or 'e…'.
EMSCRIPTEN_KEEPALIVE const char* jv_load(int handle, const char* modules, const char* entry) {
  Job j{Kind::Load, reinterpret_cast<VM*>(uintptr_t(handle)), modules, entry, 0};
  return run(j);
}

// Calls app[name](args...). 'a' when the app has no such handler.
EMSCRIPTEN_KEEPALIVE const char* jv_call(int handle, const char* name, const char* args) {
  Job j{Kind::Call, reinterpret_cast<VM*>(uintptr_t(handle)), args, name, 0};
  return run(j);
}

// Calls a function the host holds by ref.
EMSCRIPTEN_KEEPALIVE const char* jv_invoke(int handle, int ref, const char* args) {
  Job j{Kind::Invoke, reinterpret_cast<VM*>(uintptr_t(handle)), args, nullptr, ref};
  return run(j);
}

// Work since jv_create (VM::steps, VM::allocated).
// The clock ceiling a call is stopped at whatever its CPU says, in milliseconds.
// Tests that run on a machine busy enough to stretch a healthy call past
// ClockCeilingMilliseconds set a longer one; the pad's VM never calls this.
EMSCRIPTEN_KEEPALIVE void jv_set_clock_ceiling(int handle, double milliseconds) {
  reinterpret_cast<VM*>(uintptr_t(handle))->clockCeiling = milliseconds;
}
EMSCRIPTEN_KEEPALIVE double jv_steps(int handle) { return reinterpret_cast<VM*>(uintptr_t(handle))->steps; }
EMSCRIPTEN_KEEPALIVE double jv_allocated(int handle) { return reinterpret_cast<VM*>(uintptr_t(handle))->allocated; }

// on != 0: count allocations and table-builtin elements, seed
// math.random, and keep the collector off the clock. The wrappers go in
// before the bundle loads. The pad's own VM never calls this.
EMSCRIPTEN_KEEPALIVE void jv_measure(int handle, int on) {
  auto* v = reinterpret_cast<VM*>(uintptr_t(handle));
  auto* cb = lua_callbacks(v->root);
  if (on) {
    v->measuring = true;
    wrapTableBuiltins(v);
    seedRandom(v->root);
    cb->onallocate = allocated;
    lua_gc(v->root, LUA_GCSTOP, 0);
    v->countAlloc = true;
  } else {
    v->measuring = false;
    v->countAlloc = false;
    cb->onallocate = nullptr;
    lua_gc(v->root, LUA_GCRESTART, 0);
  }
}

EMSCRIPTEN_KEEPALIVE void jv_release(int handle, int ref) {
  auto* v = reinterpret_cast<VM*>(uintptr_t(handle));
  if (ref > 0) lua_unref(v->thread, ref);
}

// 0 while a call is running (the VM cannot be freed under its own frames).
EMSCRIPTEN_KEEPALIVE int jv_destroy(int handle) {
  auto* v = reinterpret_cast<VM*>(uintptr_t(handle));
  if (v->depth > 0) return 0;
  lua_close(v->root);
  delete v;
  return 1;
}
}
