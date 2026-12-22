// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Native stand-in for the Android interrupt. vm.cpp cannot be linked into a
// host binary: it is JNI, and the Gradle unit tests do not compile it. This
// file builds the same callback against Luau (userdata, no stack traffic on
// the path that runs for every safepoint, the deadline error only when the
// call is aborted) and runs the unpack cases the pad actually hits.
// The body of interrupt matches android/app/src/main/cpp/vm.cpp. hits is the
// one addition, so a callback that never runs cannot pass.

#include <chrono>
#include <cstdio>
#include <cstring>
#include <string>

#include "lua.h"
#include "luacode.h"
#include "lualib.h"

struct Clock {
  double deadline = 0;
  int hits = 0;
};

double now() {
  return std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count();
}

void interrupt(lua_State* L, int gc) {
  if (gc >= 0) return;
  auto* v = static_cast<Clock*>(lua_callbacks(L)->userdata);
  v->hits++;
  if (v->deadline > 0 && now() > v->deadline)
    luaL_error(L, "module exceeded its execution time limit");
}

const char* source = R"lua(
return {
fixed = function()
  local a, b, c = table.unpack({10, 20, 30})
  if a ~= 10 or b ~= 20 or c ~= 30 then
    error("fixed " .. tostring(a) .. "," .. tostring(b) .. "," .. tostring(c))
  end
  return {a, b, c}
end,
big = function()
  local t = {}
  for i = 1, 2000 do t[i] = i end
  local u = {table.unpack(t)}
  if u[1] ~= 1 or u[2] ~= 2 or u[1000] ~= 1000 or u[2000] ~= 2000 or #u ~= 2000 then
    error("big " .. tostring(u[1]) .. " n=" .. tostring(#u))
  end
  return {u[1], u[2], u[1000], u[2000], #u}
end,
ctor = function()
  local children = {}
  for i = 1, 120 do children[i] = i * 10 end
  local row = {{type = "text"}, table.unpack(children)}
  if type(row[1]) ~= "table" or row[1].type ~= "text" or row[2] ~= 10 or row[3] ~= 20 or row[121] ~= 1200 then
    error("ctor " .. tostring(row[2]) .. "," .. tostring(row[3]) .. "," .. tostring(row[121]))
  end
  return {row[2], row[3], row[121]}
end,
loop = function()
  local p = {1, 2, 3, 4, 5, 6, 7, 8}
  for _ = 1, 30000 do
    local a, b, c, d, e, f, g, h = table.unpack(p)
    if a ~= 1 or b ~= 2 or h ~= 8 then error("loop " .. tostring(a) .. "," .. tostring(h)) end
  end
  return 30000
end,
}
)lua";

bool fail(const char* what) {
  std::fprintf(stderr, "unpack callback: %s\n", what);
  return false;
}

bool expect(lua_State* T, const char* name, const double* want, int n) {
  lua_getfield(T, -1, name);
  if (lua_pcall(T, 0, 1, 0) != 0) {
    const char* msg = lua_tostring(T, -1);
    std::fprintf(stderr, "unpack callback: %s: %s\n", name, msg ? msg : "error");
    lua_pop(T, 1);
    return false;
  }
  if (!lua_istable(T, -1) || lua_objlen(T, -1) != n) {
    std::fprintf(stderr, "unpack callback: %s returned %s length %d\n", name, luaL_typename(T, -1),
                 lua_istable(T, -1) ? int(lua_objlen(T, -1)) : -1);
    lua_pop(T, 1);
    return false;
  }
  for (int i = 1; i <= n; i++) {
    lua_rawgeti(T, -1, i);
    bool ok = lua_type(T, -1) == LUA_TNUMBER && lua_tonumber(T, -1) == want[i - 1];
    if (!ok) {
      std::fprintf(stderr, "unpack callback: %s[%d] type %s value %.17g\n", name, i, luaL_typename(T, -1),
                   lua_isnumber(T, -1) ? lua_tonumber(T, -1) : 0);
    }
    lua_pop(T, 1);
    if (!ok) {
      lua_pop(T, 1);
      return false;
    }
  }
  lua_pop(T, 1);
  return true;
}

int main() {
  Clock clock;
  lua_State* L = luaL_newstate();
  if (!L) return fail("luaL_newstate");
  luaL_openlibs(L);
  lua_callbacks(L)->userdata = &clock;
  lua_callbacks(L)->interrupt = interrupt;
  luaL_sandbox(L);
  lua_State* T = lua_newthread(L);
  lua_ref(L, -1);
  lua_pop(L, 1);
  luaL_sandboxthread(T);

  lua_CompileOptions options{};
  options.optimizationLevel = 2;
  options.debugLevel = 1;
  size_t n = 0;
  char* bytes = luau_compile(source, std::strlen(source), &options, &n);
  if (!bytes || n == 0 || bytes[0] == 0) {
    std::fprintf(stderr, "unpack callback: compile: %s\n", bytes && n ? bytes + 1 : "nothing");
    free(bytes);
    lua_close(L);
    return 1;
  }
  int load = luau_load(T, "=app", bytes, n, 0);
  free(bytes);
  if (load != 0) {
    std::fprintf(stderr, "unpack callback: load: %s\n", lua_tostring(T, -1));
    lua_close(L);
    return 1;
  }
  if (lua_pcall(T, 0, 1, 0) != 0) {
    std::fprintf(stderr, "unpack callback: run: %s\n", lua_tostring(T, -1));
    lua_close(L);
    return 1;
  }

  const double fixed[] = {10, 20, 30};
  const double big[] = {1, 2, 1000, 2000, 2000};
  const double ctor[] = {10, 20, 1200};
  bool ok = expect(T, "fixed", fixed, 3) && expect(T, "big", big, 5) && expect(T, "ctor", ctor, 3);
  lua_getfield(T, -1, "loop");
  if (lua_pcall(T, 0, 1, 0) != 0) {
    std::fprintf(stderr, "unpack callback: loop: %s\n", lua_tostring(T, -1));
    ok = false;
  } else if (lua_type(T, -1) != LUA_TNUMBER || lua_tonumber(T, -1) != 30000) {
    std::fprintf(stderr, "unpack callback: loop returned %.17g\n", lua_tonumber(T, -1));
    ok = false;
  }
  lua_pop(T, 1);
  if (clock.hits < 30000) {
    std::fprintf(stderr, "unpack callback: interrupt ran %d times\n", clock.hits);
    ok = false;
  }
  std::printf("unpack callback: %s, hits %d\n", ok ? "ok" : "FAILED", clock.hits);
  lua_close(L);
  return ok ? 0 : 1;
}
