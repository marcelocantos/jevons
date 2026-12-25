// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
#include <jni.h>
#ifdef __ANDROID__
#include <android/log.h>
#endif

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <string>
#include <unordered_map>

#include "lua.h"
#include "luacode.h"
#include "lualib.h"

namespace {
// Tables nested deeper than this cross as nothing: a cycle or a mistake. A
// view's tree costs two or three tables a level before its drawings' own, so
// it must be far past what a real view reaches: at 32 the fingerprint mark
// under a code block lost its paths and was drawn as a blank disc.
constexpr int MaxDepth = 128;
// Never silent: what is missing on screen has to say why. (The JVM tests
// build this file for the Mac, which has no Android log.)
void dropped() {
#ifdef __ANDROID__
  __android_log_print(ANDROID_LOG_ERROR, "jevons_pad", "a value nested past %d tables was dropped", MaxDepth);
#else
  std::fprintf(stderr, "jevons_pad: a value nested past %d tables was dropped\n", MaxDepth);
#endif
}
constexpr double CallSeconds = 0.25;
constexpr size_t MaxHeap = 128 * 1024 * 1024;
// An applet's call (appletcall) has a shorter limit of its own inside the
// caller's, and ends at least AppletReserve before the caller's, so the host
// always has time to clean up after an applet that ran away. Its heap may
// grow by at most AppletHeap in one call, and never past AppletCeiling, so
// whatever applets keep between calls, the host keeps AppletHostReserve of
// the VM's heap for itself.
constexpr double AppletSeconds = 0.1;
constexpr double AppletReserve = 0.06;
// An applet is not started with less than this left on both its clocks: a
// window of microseconds ends inside the call's own start-up (the checks, the
// first interrupt), so a quick applet would be stopped for the time its
// launch took. Not a limit on what an applet may do: it is the least that
// counts as having time left.
constexpr double AppletMinWindow = 0.001;
// The outer limit, by the clock alone, on one call into the VM and on one
// applet call (appletcall). CallSeconds and AppletSeconds also need the CPU
// to have been spent, so a call that mostly waits (a host function that
// contends for a lock, an IPC to the system that answers late) spends little
// CPU and could hold the main thread for as long as it kept calling out: past
// Android's 5 s input limit, which closes the app. This ends such a call
// whatever the CPU says.
//
// Chosen from measured stalls (2026-12-21, one thread doing a fixed amount of
// CPU work beside other jobs on this Mac's 16 cores) and low enough that the
// stop is on the screen before the system's limit. At a load of 50 to 100, 20
// ms of CPU took at most 0.27 s by the clock, a call that used its whole
// 100 ms applet limit at most 0.76 s, and one that used its whole 250 ms
// limit at most 1.17 s; at 200 to 500 the 250 ms call took up to 4.7 s, a
// ratio of 19. The most CPU a healthy call uses is far less than its limit
// (the heaviest in the pad's tests is the 120 ms that loading the bundle
// takes, 2.3 s at that worst ratio). 2.5 s is above all of that, and 2.5 s
// below the 5 s input limit.
constexpr double ClockCeiling = 2.5;
constexpr size_t AppletHeap = 32 * 1024 * 1024;
constexpr size_t AppletHostReserve = 32 * 1024 * 1024;
constexpr size_t AppletCeiling = MaxHeap - AppletHostReserve;
// An applet call with less room than this left under AppletCeiling, after a
// full collection, is not run.
constexpr size_t AppletMinRoom = 1024 * 1024;
// The most values an applet's function may answer. Room for them and the
// flag before them is made before the function runs, so the answer can
// always be pushed.
constexpr int AppletResults = 8;
struct VM {
  lua_State* root = nullptr;
  lua_State* thread = nullptr;
  JNIEnv* env = nullptr;
  jobject owner = nullptr;
  jmethodID host = nullptr;
  int app = LUA_NOREF;
  int depth = 0;
  size_t heap = 0;
  double deadline = 0;
  /** The thread's CPU time when deadline was set, and the clock ceiling (ClockCeiling) of the same call. */
  double cpuStart = 0;
  double ceiling = 0;
  /** How long a call may run by the clock alone (ClockCeiling, unless a test set another: Luau.setClockCeiling). */
  double clockCeiling = ClockCeiling;
  /** Calls are limited by clockCeiling alone, not also by CallSeconds of CPU (Luau.setUnhurried): see run. */
  bool unhurried = false;
  /** While an applet's function runs: its own deadline, the thread CPU time at which its limit also ends, its clock ceiling, and its heap ceiling (0: none). */
  double appletDeadline = 0;
  double appletCpuUntil = 0;
  double appletCeiling = 0;
  size_t heapCeiling = 0;
  /** Each module's bytecode, by name. */
  std::unordered_map<std::string, std::string> sources;
};
constexpr const char* VMKey = "jevons.vm";
constexpr const char* CacheKey = "jevons.modules";
constexpr const char* Loading = "jevons.loading";
double now() {
  return std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count();
}
// CPU seconds spent by the calling thread, which is the thread that runs the
// VM. A call's limit counts this as well as the clock: see interrupt. When the
// CPU clock cannot be read the answer is the clock's own time, so a limit is
// then spent by the clock alone, as it was before the CPU counted, rather
// than never (an unread clock that answered zero would stop nothing).
double cpuNow() {
  timespec ts;
  if (clock_gettime(CLOCK_THREAD_CPUTIME_ID, &ts) != 0) return now();
  return double(ts.tv_sec) + double(ts.tv_nsec) / 1e9;
}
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
// The classes and methods values cross by, looked up once (🎯T1460). A tree crossed from Luau
// at every view looked each up again for every value in it, and named its charset for every
// string: on a phone that was most of what a view cost.
struct Java {
  jclass string, boolean, number, fn, map, list, set, iterator, doubleClass, arrayList, linkedHashMap;
  jobject utf8, yes, no;
  jmethodID getBytes, fromBytes, booleanValue, doubleValue, doubleInit, fnInit, keySet, setIterator,
      hasNext, next, mapGet, listSize, listGet, listInit, listAdd, mapInit, mapPut;
  jfieldID fnRef;
};
jclass global(JNIEnv* e, const char* name) {
  jclass local = e->FindClass(name);
  auto out = static_cast<jclass>(e->NewGlobalRef(local));
  e->DeleteLocalRef(local);
  return out;
}
jobject staticObject(JNIEnv* e, jclass c, const char* name, const char* sig) {
  jobject local = e->GetStaticObjectField(c, e->GetStaticFieldID(c, name, sig));
  jobject out = e->NewGlobalRef(local);
  e->DeleteLocalRef(local);
  return out;
}
const Java& java(JNIEnv* e) {
  // (Made on the first call, from a thread of the app's: Luau$Fn is found by its loader.)
  static const Java j = [e] {
    Java j{};
    j.string = global(e, "java/lang/String");
    j.boolean = global(e, "java/lang/Boolean");
    j.number = global(e, "java/lang/Number");
    j.fn = global(e, "com/canticode/jevons/Luau$Fn");
    j.map = global(e, "java/util/Map");
    j.list = global(e, "java/util/List");
    j.set = global(e, "java/util/Set");
    j.iterator = global(e, "java/util/Iterator");
    j.doubleClass = global(e, "java/lang/Double");
    j.arrayList = global(e, "java/util/ArrayList");
    j.linkedHashMap = global(e, "java/util/LinkedHashMap");
    jclass charsets = e->FindClass("java/nio/charset/StandardCharsets");
    j.utf8 = staticObject(e, charsets, "UTF_8", "Ljava/nio/charset/Charset;");
    e->DeleteLocalRef(charsets);
    j.yes = staticObject(e, j.boolean, "TRUE", "Ljava/lang/Boolean;");
    j.no = staticObject(e, j.boolean, "FALSE", "Ljava/lang/Boolean;");
    j.getBytes = e->GetMethodID(j.string, "getBytes", "(Ljava/nio/charset/Charset;)[B");
    j.fromBytes = e->GetMethodID(j.string, "<init>", "([BLjava/nio/charset/Charset;)V");
    j.booleanValue = e->GetMethodID(j.boolean, "booleanValue", "()Z");
    j.doubleValue = e->GetMethodID(j.number, "doubleValue", "()D");
    j.doubleInit = e->GetMethodID(j.doubleClass, "<init>", "(D)V");
    j.fnInit = e->GetMethodID(j.fn, "<init>", "(I)V");
    j.fnRef = e->GetFieldID(j.fn, "ref", "I");
    j.keySet = e->GetMethodID(j.map, "keySet", "()Ljava/util/Set;");
    j.setIterator = e->GetMethodID(j.set, "iterator", "()Ljava/util/Iterator;");
    j.hasNext = e->GetMethodID(j.iterator, "hasNext", "()Z");
    j.next = e->GetMethodID(j.iterator, "next", "()Ljava/lang/Object;");
    j.mapGet = e->GetMethodID(j.map, "get", "(Ljava/lang/Object;)Ljava/lang/Object;");
    j.listSize = e->GetMethodID(j.list, "size", "()I");
    j.listGet = e->GetMethodID(j.list, "get", "(I)Ljava/lang/Object;");
    j.listInit = e->GetMethodID(j.arrayList, "<init>", "()V");
    j.listAdd = e->GetMethodID(j.arrayList, "add", "(Ljava/lang/Object;)Z");
    j.mapInit = e->GetMethodID(j.linkedHashMap, "<init>", "()V");
    j.mapPut = e->GetMethodID(j.linkedHashMap, "put",
                              "(Ljava/lang/Object;Ljava/lang/Object;)Ljava/lang/Object;");
    return j;
  }();
  return j;
}
std::string utf8(JNIEnv* e, jstring s) {
  if (!s) return {};
  const Java& j = java(e);
  auto bytes = static_cast<jbyteArray>(e->CallObjectMethod(s, j.getBytes, j.utf8));
  jsize n = e->GetArrayLength(bytes);
  std::string out(n, '\0');
  e->GetByteArrayRegion(bytes, 0, n, reinterpret_cast<jbyte*>(out.data()));
  e->DeleteLocalRef(bytes);
  return out;
}
// Whether n bytes of UTF-8 read the same as JNI's modified UTF-8, so NewStringUTF takes them
// as they are: well formed, with no NUL and no character outside the Basic Multilingual Plane
// (the two that modified UTF-8 writes differently). Anything else crosses as bytes.
bool sameInModifiedUTF8(const char* s, size_t n) {
  auto u = reinterpret_cast<const unsigned char*>(s);
  for (size_t i = 0; i < n;) {
    unsigned char c = u[i];
    if (c >= 0x01 && c < 0x80) {
      i++;
    } else if (c >= 0xC2 && c <= 0xDF) {
      if (i + 1 >= n || (u[i + 1] & 0xC0) != 0x80) return false;
      i += 2;
    } else if (c >= 0xE0 && c <= 0xEF) {
      if (i + 2 >= n || (u[i + 1] & 0xC0) != 0x80 || (u[i + 2] & 0xC0) != 0x80) return false;
      if (c == 0xE0 && u[i + 1] < 0xA0) return false;   // overlong
      if (c == 0xED && u[i + 1] >= 0xA0) return false;  // a surrogate
      i += 3;
    } else {
      return false;
    }
  }
  return true;
}
// s must have a NUL after its n bytes, as a Luau string and a std::string do.
jstring text(JNIEnv* e, const char* s, size_t n) {
  if (sameInModifiedUTF8(s, n)) return e->NewStringUTF(s);
  const Java& j = java(e);
  auto bytes = e->NewByteArray(static_cast<jsize>(n));
  e->SetByteArrayRegion(bytes, 0, static_cast<jsize>(n), reinterpret_cast<const jbyte*>(s));
  auto out = static_cast<jstring>(e->NewObject(j.string, j.fromBytes, bytes, j.utf8));
  e->DeleteLocalRef(bytes);
  return out;
}
void push(JNIEnv*, lua_State*, jobject, int);
jobject value(JNIEnv*, lua_State*, int, int);
void push(JNIEnv* e, lua_State* L, jobject o, int depth) {
  if (o && depth > MaxDepth)
    dropped();
  if (!o || depth > MaxDepth || !lua_checkstack(L, 4)) {
    lua_pushnil(L);
    return;
  }
  const Java& j = java(e);
  e->PushLocalFrame(16);
  if (e->IsInstanceOf(o, j.string)) {
    std::string s = utf8(e, static_cast<jstring>(o));
    lua_pushlstring(L, s.data(), s.size());
  } else if (e->IsInstanceOf(o, j.boolean)) {
    lua_pushboolean(L, e->CallBooleanMethod(o, j.booleanValue));
  } else if (e->IsInstanceOf(o, j.number)) {
    lua_pushnumber(L, e->CallDoubleMethod(o, j.doubleValue));
  } else if (e->IsInstanceOf(o, j.fn)) {
    lua_getref(L, e->GetIntField(o, j.fnRef));
  } else if (e->IsInstanceOf(o, j.map)) {
    jobject keys = e->CallObjectMethod(o, j.keySet);
    jobject it = e->CallObjectMethod(keys, j.setIterator);
    lua_newtable(L);
    while (e->CallBooleanMethod(it, j.hasNext)) {
      jobject key = e->CallObjectMethod(it, j.next), v = e->CallObjectMethod(o, j.mapGet, key);
      push(e, L, key, depth + 1);
      push(e, L, v, depth + 1);
      lua_rawset(L, -3);
      e->DeleteLocalRef(key);
      e->DeleteLocalRef(v);
    }
  } else if (e->IsInstanceOf(o, j.list)) {
    int n = e->CallIntMethod(o, j.listSize);
    lua_createtable(L, n, 0);
    for (int i = 0; i < n; i++) {
      jobject v = e->CallObjectMethod(o, j.listGet, i);
      push(e, L, v, depth + 1);
      lua_rawseti(L, -2, i + 1);
      e->DeleteLocalRef(v);
    }
  } else
    lua_pushnil(L);
  e->PopLocalFrame(nullptr);
}
jobject value(JNIEnv* e, lua_State* L, int index, int depth) {
  if (depth > MaxDepth || !lua_checkstack(L, 4)) {
    // Never silent: what is missing on screen has to say why.
    dropped();
    return nullptr;
  }
  index = lua_absindex(L, index);
  const Java& j = java(e);
  e->PushLocalFrame(16);
  jobject out = nullptr;
  switch (lua_type(L, index)) {
    case LUA_TBOOLEAN:
      out = e->NewLocalRef(lua_toboolean(L, index) ? j.yes : j.no);
      break;
    case LUA_TNUMBER:
      out = e->NewObject(j.doubleClass, j.doubleInit, lua_tonumber(L, index));
      break;
    case LUA_TSTRING: {
      size_t n;
      const char* s = lua_tolstring(L, index, &n);
      out = text(e, s, n);
      break;
    }
    case LUA_TFUNCTION: {
      lua_pushvalue(L, index);
      int ref = lua_ref(L, -1);
      lua_pop(L, 1);
      out = e->NewObject(j.fn, j.fnInit, ref);
      break;
    }
    case LUA_TTABLE: {
      int n = lua_objlen(L, index), count = 0;
      lua_pushnil(L);
      while (lua_next(L, index)) {
        count++;
        lua_pop(L, 1);
      }
      bool array = n > 0 && n == count;
      out = array ? e->NewObject(j.arrayList, j.listInit) : e->NewObject(j.linkedHashMap, j.mapInit);
      if (array) {
        auto add = j.listAdd;
        for (int i = 1; i <= n; i++) {
          lua_rawgeti(L, index, i);
          jobject v = value(e, L, -1, depth + 1);
          e->CallBooleanMethod(out, add, v);
          e->DeleteLocalRef(v);
          lua_pop(L, 1);
        }
      } else {
        auto put = j.mapPut;
        lua_pushnil(L);
        while (lua_next(L, index)) {
          std::string k;
          if (lua_type(L, -2) == LUA_TSTRING)
            k = lua_tostring(L, -2);
          else if (lua_type(L, -2) == LUA_TNUMBER) {
            char b[64];
            snprintf(b, sizeof b, "%g", lua_tonumber(L, -2));
            k = b;
          }
          if (!k.empty()) {
            jobject key = text(e, k.data(), k.size()), v = value(e, L, -1, depth + 1);
            jobject old = e->CallObjectMethod(out, put, key, v);
            e->DeleteLocalRef(old);
            e->DeleteLocalRef(key);
            e->DeleteLocalRef(v);
          }
          lua_pop(L, 1);
        }
      }
      break;
    }
    default:
      break;
  }
  return e->PopLocalFrame(out);
}
std::string compile(const std::string& source) {
  lua_CompileOptions options{};
  options.optimizationLevel = 2;
  options.debugLevel = 1;
  size_t n = 0;
  char* bytes = luau_compile(source.data(), source.size(), &options, &n);
  if (!bytes) return std::string(1, '\0') + "compiler returned nothing";
  std::string result(bytes, n);
  free(bytes);
  return result;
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
  auto it = vm->sources.find(name);
  if (it == vm->sources.end()) luaL_error(L, "missing module %s", name);
  // Compiled when the bundle was loaded, outside the time limit, which bounds the module's
  // code and not the compiler (a phone compiles the bundle in longer than the limit).
  const std::string& bc = it->second;
  lua_pushstring(L, Loading);
  lua_setfield(L, cache, name);
  std::string chunk = "=" + std::string(name);
  if (luau_load(L, chunk.c_str(), bc.data(), bc.size(), 0)) lua_error(L);
  lua_call(L, 0, 1);
  if (lua_isnil(L, -1)) {
    lua_pop(L, 1);
    lua_pushboolean(L, 1);
  }
  lua_pushvalue(L, -1);
  lua_setfield(L, cache, name);
  return 1;
}
// loadapplet(source, name, env): an agent's applet (docs/design/applets.md),
// compiled and loaded with env as its only globals, so it never sees `host`,
// `require` or this function. It is loaded on a thread of its own whose
// globals are env, so the loader resolves its imports against env and never
// against the real globals (lvmload.cpp resolves them from the loading
// thread's globals, not from the env it is given). env is never a safe
// environment either. Answers the chunk, or nil and why. Compiled inside the
// caller's time limit, so the source is bounded.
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
  std::string bc = compile(std::string(source, n));
  if (bc.empty() || bc[0] == 0) {
    lua_pushnil(L);
    if (bc.size() > 1) lua_pushlstring(L, bc.data() + 1, bc.size() - 1);
    else lua_pushstring(L, "did not compile");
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
// appletcall(fn, ...): pcall for an applet's function, under the applet's
// own limit (AppletSeconds, ending AppletReserve before the caller's) and
// heap ceiling. Answers true and fn's results (at most AppletResults), or
// false and what it threw, which may be any value: the caller must not run
// it (tostring and the like call the applet's metamethods outside this
// limit). When the caller has no time left to give, fn does not run and the
// answer is nil and why: the work can be done later, and the applet is not
// at fault.
int appletDidNotRun(lua_State* L, bool fault, const char* why) {
  lua_settop(L, 0);
  if (fault) lua_pushboolean(L, 0);
  else lua_pushnil(L);
  lua_pushstring(L, why);
  return 2;
}
// An applet's limit, as it would be set now: it ends by the clock and by
// the CPU, each at most AppletReserve before the caller's, so whichever
// crosses last, the caller's own limit has not; and its clock ceiling ends
// before the caller's too. False when any of them leaves less than
// AppletMinWindow: the applet is not started.
struct AppletWindow {
  double until, cpuUntil, ceiling;
};
bool appletWindow(const VM* v, AppletWindow& w) {
  double start = now(), cpu = cpuNow();
  w.until = start + AppletSeconds;
  w.cpuUntil = cpu + AppletSeconds;
  w.ceiling = start + v->clockCeiling;
  if (v->deadline > 0) {
    w.until = std::min(w.until, v->deadline - AppletReserve);
    w.cpuUntil = std::min(w.cpuUntil, v->cpuStart + CallSeconds - AppletReserve);
    w.ceiling = std::min(w.ceiling, v->ceiling - AppletReserve);
  }
  if (v->appletDeadline > 0) {
    w.until = std::min(w.until, v->appletDeadline);
    w.cpuUntil = std::min(w.cpuUntil, v->appletCpuUntil);
    w.ceiling = std::min(w.ceiling, v->appletCeiling);
  }
  return (w.until - start >= AppletMinWindow || w.cpuUntil - cpu >= AppletMinWindow) &&
         w.ceiling - start >= AppletMinWindow;
}
int appletCall(lua_State* L) {
  luaL_checktype(L, 1, LUA_TFUNCTION);
  auto* v = static_cast<VM*>(lua_callbacks(L)->userdata);
  AppletWindow w;
  if (!appletWindow(v, w)) return appletDidNotRun(L, false, "applet had no time left to run");
  if (!lua_checkstack(L, AppletResults + 2)) return appletDidNotRun(L, true, "applet was given too many arguments");
  // The heap applets may fill: what they keep between calls counts against
  // it, and garbage is collected before an applet is refused for it.
  size_t limit = AppletCeiling;
  if (v->heapCeiling && v->heapCeiling < limit) limit = v->heapCeiling;
  if (v->heap + AppletHeap > limit) {
    lua_gc(L, LUA_GCCOLLECT, 0);
    // The collection is the host's work, not the applet's, and can take a
    // good part of the window it was given: the window is made again, so
    // the applet starts with what is left, or not at all.
    if (!appletWindow(v, w)) return appletDidNotRun(L, false, "applet had no time left to run");
  }
  if (v->heap + AppletMinRoom > limit) return appletDidNotRun(L, true, "not enough memory left for applets");
  double savedDeadline = v->appletDeadline, savedCpu = v->appletCpuUntil, savedClock = v->appletCeiling;
  size_t savedCeiling = v->heapCeiling;
  v->appletDeadline = w.until;
  v->appletCpuUntil = w.cpuUntil;
  v->appletCeiling = w.ceiling;
  v->heapCeiling = v->heap + AppletHeap < limit ? v->heap + AppletHeap : limit;
  int status = lua_pcall(L, lua_gettop(L) - 1, LUA_MULTRET, 0);
  v->appletDeadline = savedDeadline;
  v->appletCpuUntil = savedCpu;
  v->appletCeiling = savedClock;
  v->heapCeiling = savedCeiling;
  int n = lua_gettop(L);
  if (status == 0 && n > AppletResults) return appletDidNotRun(L, true, "applet returned too many values");
  lua_pushboolean(L, status == 0);
  lua_insert(L, 1);
  return n + 1;
}
// The VM pointer lives on the callback, set when the state is made. An
// interrupt runs where values may sit above top, and where top is already
// the frame end. Pushing here overwrites those values, and a push on every
// loop back edge grows the frame until a loop of table.unpack overflows.
// The deadline error is the one push, and it aborts the call. The allocator
// does not touch the Lua stack.
//
// A limit is spent when the clock has passed it and the thread has also used
// that much CPU. The clock alone stopped healthy work for the time the app
// was not scheduled (a busy or throttled device, a collector pause), which no
// applet can help. A runaway loop spends the CPU as fast as it spends the
// clock, so it is stopped at the same moment as before; a call that only
// waited is not. Both must be past, so a call is never stopped sooner than by
// the clock alone. The thread's CPU time is read only once the clock has run
// out, and once.
//
// A call that mostly waits spends little CPU and would never be stopped by
// that, so each limit also has a ceiling by the clock alone (ClockCeiling),
// long enough that no stall of a healthy call reaches it and short enough
// that the app is stopped before the system gives up on it.
void interrupt(lua_State* L, int gc) {
  if (gc >= 0) return;
  auto* v = static_cast<VM*>(lua_callbacks(L)->userdata);
  if (v->deadline <= 0 && v->appletDeadline <= 0) return;
  double t = now(), cpu = -1;
  auto spent = [&] {
    if (cpu < 0) cpu = cpuNow();
    return cpu;
  };
  // Both stay armed until their calls return, so a pcall in a loop cannot
  // catch its way past either.
  if (v->appletDeadline > 0 && (t > v->appletCeiling || (t > v->appletDeadline && spent() > v->appletCpuUntil)))
    luaL_error(L, "applet exceeded its time limit");
  if (v->deadline > 0 && (t > v->ceiling || (t > v->deadline && spent() - v->cpuStart > CallSeconds)))
    luaL_error(L, "module exceeded its execution time limit");
}
int host(lua_State* L) {
  VM* v = vmFor(L);
  JNIEnv* e = v->env;
  e->PushLocalFrame(16);
  jclass cls = e->FindClass("java/lang/Object");
  int n = lua_gettop(L);
  jobjectArray args = e->NewObjectArray(n, cls, nullptr);
  for (int i = 0; i < n; i++) {
    jobject a = value(e, L, i + 1, 0);
    e->SetObjectArrayElement(args, i, a);
    e->DeleteLocalRef(a);
  }
  const char* name = lua_tostring(L, lua_upvalueindex(1));
  jstring key = e->NewStringUTF(name);
  jobject result = e->CallObjectMethod(v->owner, v->host, key, args);
  if (e->ExceptionCheck()) {
    // The exception's message goes to the module (a replica write's SQL error, say).
    jthrowable thrown = e->ExceptionOccurred();
    e->ExceptionClear();
    std::string why;
    if (thrown) {
      jclass tc = e->FindClass("java/lang/Throwable");
      auto message = static_cast<jstring>(
          e->CallObjectMethod(thrown, e->GetMethodID(tc, "getMessage", "()Ljava/lang/String;")));
      if (e->ExceptionCheck()) e->ExceptionClear();
      else if (message) why = utf8(e, message);
    }
    e->PopLocalFrame(nullptr);
    if (why.empty()) luaL_error(L, "Android host.%s failed", name);
    luaL_error(L, "Android host.%s failed: %s", name, why.c_str());
  }
  push(e, L, result, 0);
  e->PopLocalFrame(nullptr);
  return 1;
}
void failure(JNIEnv* e, lua_State* L) {
  size_t n = 0;
  const char* s = lua_tolstring(L, -1, &n);
  if (!s) {
    s = "Luau call failed";
    n = strlen(s);
  }
  // A module's error text can hold what ThrowNew's modified UTF-8 cannot (see text()).
  jclass cls = e->FindClass("java/lang/IllegalStateException");
  jmethodID ctor = e->GetMethodID(cls, "<init>", "(Ljava/lang/String;)V");
  jstring message = text(e, s, n);
  if (message) {
    auto error = static_cast<jthrowable>(e->NewObject(cls, ctor, message));
    if (error) e->Throw(error);
    e->DeleteLocalRef(error);
    e->DeleteLocalRef(message);
  }
  e->DeleteLocalRef(cls);
  lua_pop(L, 1);
}
// A call into the bundle from the host. One made while an applet's function
// runs (a host function it called that calls back) is the host's own work:
// the applet's limits are set aside for it and put back after.
bool run(VM* v, int nargs) {
  double appletDeadline = v->appletDeadline, appletCpuUntil = v->appletCpuUntil, appletCeiling = v->appletCeiling;
  size_t heapCeiling = v->heapCeiling;
  v->appletDeadline = 0;
  v->appletCpuUntil = 0;
  v->appletCeiling = 0;
  v->heapCeiling = 0;
  if (v->depth++ == 0) {
    double t = now();
    // CallSeconds is what one frame may cost while someone is looking at the
    // pad. A new bundle's start-up calls and a pad that is not on screen are
    // not frames: the first view of a fresh VM reads the whole replica (six
    // times a warm one's work on the owner's data), and Android runs a
    // process in the background on its slow cores, where the same work costs
    // several times the CPU. Held to a frame's limit there, the Fold declined
    // every bundle published for an hour (2026-12-25, 🎯T1550). Those calls
    // end at the clock ceiling alone, which still stops one that ran away.
    v->deadline = t + (v->unhurried ? v->clockCeiling : CallSeconds);
    v->ceiling = t + v->clockCeiling;
    v->cpuStart = cpuNow();
  }
  int code = lua_pcall(v->thread, nargs, 1, 0);
  if (--v->depth == 0) v->deadline = 0;
  v->appletDeadline = appletDeadline;
  v->appletCpuUntil = appletCpuUntil;
  v->appletCeiling = appletCeiling;
  v->heapCeiling = heapCeiling;
  if (code) {
    failure(v->env, v->thread);
    return false;
  }
  return true;
}
jobject invoke(VM* v, jobjectArray args) {
  int n = v->env->GetArrayLength(args);
  for (int i = 0; i < n; i++) {
    jobject a = v->env->GetObjectArrayElement(args, i);
    push(v->env, v->thread, a, 0);
    v->env->DeleteLocalRef(a);
  }
  if (!run(v, n)) return nullptr;
  jobject result = value(v->env, v->thread, -1, 0);
  lua_pop(v->thread, 1);
  return result;
}
}  // namespace
extern "C" JNIEXPORT jlong JNICALL Java_com_canticode_jevons_Luau_create(JNIEnv* e,
                                                                             jobject owner,
                                                                             jobjectArray names) {
  auto* v = new VM;
  v->env = e;
  v->owner = e->NewGlobalRef(owner);
  jclass cls = e->GetObjectClass(owner);
  v->host =
      e->GetMethodID(cls, "hostCall", "(Ljava/lang/String;[Ljava/lang/Object;)Ljava/lang/Object;");
  e->DeleteLocalRef(cls);
  v->root = lua_newstate(allocate, v);
  if (!v->root) {
    e->DeleteGlobalRef(v->owner);
    delete v;
    return 0;
  }
  auto* L = v->root;
  luaL_openlibs(L);
  lua_pushlightuserdata(L, v);
  lua_setfield(L, LUA_REGISTRYINDEX, VMKey);
  lua_newtable(L);
  lua_setfield(L, LUA_REGISTRYINDEX, CacheKey);
  lua_newtable(L);
  for (int i = 0; i < e->GetArrayLength(names); i++) {
    auto name = static_cast<jstring>(e->GetObjectArrayElement(names, i));
    std::string s = utf8(e, name);
    lua_pushlstring(L, s.data(), s.size());
    lua_pushcclosure(L, host, s.c_str(), 1);
    lua_setfield(L, -2, s.c_str());
    e->DeleteLocalRef(name);
  }
  lua_setglobal(L, "host");
  lua_pushcfunction(L, require, "require");
  lua_setglobal(L, "require");
  lua_pushcfunction(L, loadApplet, "loadapplet");
  lua_setglobal(L, "loadapplet");
  lua_pushcfunction(L, appletCall, "appletcall");
  lua_setglobal(L, "appletcall");
  lua_callbacks(L)->userdata = v;
  lua_callbacks(L)->interrupt = interrupt;
  luaL_sandbox(L);
  v->thread = lua_newthread(L);
  lua_ref(L, -1);
  lua_pop(L, 1);
  luaL_sandboxthread(v->thread);
  return reinterpret_cast<jlong>(v);
}
extern "C" JNIEXPORT void JNICALL Java_com_canticode_jevons_Luau_load(JNIEnv* e, jobject,
                                                                          jlong handle,
                                                                          jobject sources,
                                                                          jstring entry) {
  auto* v = reinterpret_cast<VM*>(handle);
  v->env = e;
  push(e, v->thread, sources, 0);
  lua_pushnil(v->thread);
  while (lua_next(v->thread, -2)) {
    size_t length = 0;
    const char* source = lua_tolstring(v->thread, -1, &length);
    std::string name = lua_tostring(v->thread, -2);
    std::string bc = compile(std::string(source, length));
    if (bc.empty() || bc[0] == 0) {
      lua_pop(v->thread, 3);
      jclass c = e->FindClass("java/lang/IllegalStateException");
      // Luau's compiler returns a zero version byte followed by its diagnostic.
      std::string message = name + (bc.empty() ? ": compiler returned nothing" : bc.substr(1));
      jmethodID ctor = e->GetMethodID(c, "<init>", "(Ljava/lang/String;)V");
      e->Throw(static_cast<jthrowable>(e->NewObject(c, ctor, text(e, message.c_str(), message.size()))));
      return;
    }
    v->sources.emplace(name, std::move(bc));
    lua_pop(v->thread, 1);
  }
  lua_pop(v->thread, 1);
  lua_pushcfunction(v->thread, require, "require");
  std::string name = utf8(e, entry);
  lua_pushlstring(v->thread, name.data(), name.size());
  if (run(v, 1)) {
    if (!lua_istable(v->thread, -1)) {
      lua_pop(v->thread, 1);
      e->ThrowNew(e->FindClass("java/lang/IllegalStateException"),
                  "entry must return an app table");
      return;
    }
    v->app = lua_ref(v->thread, -1);
    lua_pop(v->thread, 1);
  }
}
extern "C" JNIEXPORT jobject JNICALL Java_com_canticode_jevons_Luau_call(JNIEnv* e, jobject,
                                                                             jlong handle,
                                                                             jstring name,
                                                                             jobjectArray args) {
  auto* v = reinterpret_cast<VM*>(handle);
  v->env = e;
  auto* L = v->thread;
  if (v->app == LUA_NOREF) return nullptr;
  lua_getref(L, v->app);
  std::string key = utf8(e, name);
  lua_getfield(L, -1, key.c_str());
  lua_remove(L, -2);
  if (!lua_isfunction(L, -1)) {
    lua_pop(L, 1);
    return nullptr;
  }
  return invoke(v, args);
}
extern "C" JNIEXPORT jboolean JNICALL Java_com_canticode_jevons_Luau_defines(JNIEnv* e, jobject,
                                                                                jlong handle,
                                                                                jstring name) {
  auto* v = reinterpret_cast<VM*>(handle);
  if (v->app == LUA_NOREF) return JNI_FALSE;
  auto* L = v->thread;
  std::string key = utf8(e, name);
  lua_getref(L, v->app);
  lua_rawgetfield(L, -1, key.c_str());
  bool function = lua_isfunction(L, -1);
  lua_pop(L, 2);
  return function ? JNI_TRUE : JNI_FALSE;
}
extern "C" JNIEXPORT jobject JNICALL Java_com_canticode_jevons_Luau_invoke(JNIEnv* e, jobject,
                                                                               jlong handle,
                                                                               jint ref,
                                                                               jobjectArray args) {
  auto* v = reinterpret_cast<VM*>(handle);
  v->env = e;
  lua_getref(v->thread, ref);
  return invoke(v, args);
}
extern "C" JNIEXPORT void JNICALL Java_com_canticode_jevons_Luau_release(JNIEnv*, jobject,
                                                                             jlong handle,
                                                                             jint ref) {
  auto* v = reinterpret_cast<VM*>(handle);
  lua_unref(v->thread, ref);
}
extern "C" JNIEXPORT void JNICALL Java_com_canticode_jevons_Luau_setClockCeiling(JNIEnv*, jobject,
                                                                                   jlong handle,
                                                                                   jdouble seconds) {
  reinterpret_cast<VM*>(handle)->clockCeiling = seconds;
}
extern "C" JNIEXPORT void JNICALL Java_com_canticode_jevons_Luau_setUnhurried(JNIEnv*, jobject,
                                                                                jlong handle,
                                                                                jboolean on) {
  reinterpret_cast<VM*>(handle)->unhurried = on == JNI_TRUE;
}
extern "C" JNIEXPORT void JNICALL Java_com_canticode_jevons_Luau_destroy(JNIEnv* e, jobject,
                                                                             jlong handle) {
  auto* v = reinterpret_cast<VM*>(handle);
  lua_close(v->root);
  e->DeleteGlobalRef(v->owner);
  delete v;
}
