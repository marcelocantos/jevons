// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#import "LuauVM.h"

#include <mach/mach_time.h>
#include <time.h>

#include <algorithm>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <string>

#include "lua.h"
#include "luacode.h"
#include "lualib.h"

namespace {

// Registry keys.
const char *kVMKey = "jevons.vm";
const char *kModulesKey = "jevons.modules";
// Placed in the module cache while a module loads, to catch cycles.
const char *kLoadingSentinel = "jevons.loading";

// Nesting deeper than this while converting is a cycle or a mistake.
// Every nested level also costs Luau stack, which is not unbounded.
// Far past what a real view reaches: at 32 a drawing under a code block in a
// topic's card lost its paths (the Android host's vm.cpp says the same).
const int kMaxConvertDepth = 128;

constexpr size_t kMaxHeap = 128 * 1024 * 1024;
// An applet's call (appletcall) has a shorter limit of its own inside the
// caller's, and ends at least kAppletReserve before the caller's, so the host
// always has time to clean up after an applet that ran away. Its heap may
// grow by at most kAppletHeap in one call, and never past kAppletCeiling, so
// whatever applets keep between calls, the host keeps kAppletHostReserve of
// the VM's heap for itself.
constexpr double kAppletSeconds = 0.1;
constexpr double kAppletReserve = 0.06;
// An applet is not started with less than this left on both its clocks: a
// window of microseconds ends inside the call's own start-up (the checks, the
// first interrupt), so a quick applet would be stopped for the time its
// launch took. Not a limit on what an applet may do: it is the least that
// counts as having time left.
constexpr double kAppletMinWindow = 0.001;
// The outer limit, by the clock alone, on one call into Luau and on one
// applet call (appletcall); a timeLimit longer than this is its own ceiling.
// timeLimit and kAppletSeconds also need the CPU spent, so a call that mostly
// waits (a host function that blocks on a lock or on the system) spends
// little CPU and could hold the main thread for as long as it kept calling
// out, until the watchdog takes the app. This ends such a call whatever the
// CPU says. The value is the same on every VM and chosen from measured
// stalls (android vm.cpp, ClockCeiling), and low enough that the stop is on
// the screen before the system's limit.
constexpr double kClockCeiling = 2.5;
constexpr size_t kAppletHeap = 32 * 1024 * 1024;
constexpr size_t kAppletHostReserve = 32 * 1024 * 1024;
constexpr size_t kAppletCeiling = kMaxHeap - kAppletHostReserve;
// An applet call with less room than this left under kAppletCeiling, after
// a full collection, is not run.
constexpr size_t kAppletMinRoom = 1024 * 1024;
// The most values an applet's function may answer. Room for them and the
// flag before them is made before the function runs, so the answer can
// always be pushed.
constexpr int kAppletResults = 8;
// What the VM's heap holds, and while an applet's function runs, the most
// it may hold (0: no ceiling beyond kMaxHeap).
struct Heap {
    size_t used = 0;
    size_t ceiling = 0;
};
void *boundedHeap(void *opaque, void *ptr, size_t oldSize, size_t size) {
    auto &heap = *static_cast<Heap *>(opaque);
    size_t &used = heap.used;
    if (!ptr) oldSize = 0;
    if (!size) {
        used -= oldSize;
        free(ptr);
        return nullptr;
    }
    if (size > kMaxHeap || used - oldSize > kMaxHeap - size) return nullptr;
    if (heap.ceiling && size > oldSize && used - oldSize + size > heap.ceiling) return nullptr;
    void *next = realloc(ptr, size);
    if (next) used = used - oldSize + size;
    return next;
}

double nowSeconds() {
    static mach_timebase_info_data_t tb;
    if (tb.denom == 0) mach_timebase_info(&tb);
    return (double)mach_absolute_time() * tb.numer / tb.denom / 1e9;
}

// CPU seconds spent by the calling thread, which is the thread that runs the
// VM. A call's limit counts this as well as the clock: see interrupt. When
// the CPU clock cannot be read (clock_gettime_nsec_np answers 0) the answer
// is the clock's own time, so a limit is then spent by the clock alone, as
// before the CPU counted, rather than never.
double cpuSeconds() {
    uint64_t ns = clock_gettime_nsec_np(CLOCK_THREAD_CPUTIME_ID);
    return ns ? (double)ns / 1e9 : nowSeconds();
}

}  // namespace

@interface LuauVM () {
@public
    lua_State *_L;  // main state; owns the registry
    lua_State *_T;  // sandboxed thread every module runs on
    int _appRef;
    int _depth;
    double _deadline;
    double _cpuStart;  // the thread's CPU time when _deadline was set
    double _clockCeiling;  // the clock time at which that call ends whatever its CPU
    // While an applet's function runs (appletcall), its own deadline (0: none),
    // the thread CPU time at which its limit also ends, and its clock ceiling.
    double _appletDeadline;
    double _appletCpuUntil;
    double _appletClockCeiling;
    Heap _heap;
}
@property(nonatomic, copy) LuauHostHandler handler;
@property(nonatomic, copy) NSDictionary<NSString *, NSData *> *bytecode;
- (void)releaseRef:(int)ref;
@end

@interface LuauFunction ()
@property(nonatomic, weak) LuauVM *vm;
@property(nonatomic) int ref;
@end

@implementation LuauFunction
- (void)dealloc {
    [_vm releaseRef:_ref];
}
@end

namespace {

LuauVM *vmFor(lua_State *L) {
    lua_getfield(L, LUA_REGISTRYINDEX, kVMKey);
    LuauVM *vm = (__bridge LuauVM *)lua_tolightuserdata(L, -1);
    lua_pop(L, 1);
    return vm;
}

id toObjC(lua_State *L, int idx, LuauVM *vm, int depth);

id tableToObjC(lua_State *L, int idx, LuauVM *vm, int depth) {
    idx = lua_absindex(L, idx);
    // Each nesting level holds a key and a value on the stack.
    if (!lua_checkstack(L, 4)) return [NSNull null];
    int n = lua_objlen(L, idx);
    int count = 0;
    lua_pushnil(L);
    while (lua_next(L, idx) != 0) {
        count++;
        lua_pop(L, 1);
    }
    if (n > 0 && count == n) {
        NSMutableArray *arr = [NSMutableArray arrayWithCapacity:n];
        for (int i = 1; i <= n; i++) {
            lua_rawgeti(L, idx, i);
            [arr addObject:toObjC(L, -1, vm, depth + 1)];
            lua_pop(L, 1);
        }
        return arr;
    }
    NSMutableDictionary *dict = [NSMutableDictionary dictionaryWithCapacity:count];
    lua_pushnil(L);
    while (lua_next(L, idx) != 0) {
        NSString *key = nil;
        if (lua_type(L, -2) == LUA_TSTRING) {
            key = [NSString stringWithUTF8String:lua_tostring(L, -2)];
        } else if (lua_type(L, -2) == LUA_TNUMBER) {
            key = [NSString stringWithFormat:@"%g", lua_tonumber(L, -2)];
        }
        if (key) dict[key] = toObjC(L, -1, vm, depth + 1);
        lua_pop(L, 1);
    }
    return dict;
}

// Conversions run outside protected calls (results are converted after
// lua_pcall returns), so they must never raise: a value nested too deep —
// almost certainly a cycle — becomes nil instead.
id toObjC(lua_State *L, int idx, LuauVM *vm, int depth) {
    if (depth > kMaxConvertDepth) {
        // Never silent: what is missing on screen has to say why.
        NSLog(@"jevons: a value nested past %d tables was dropped", kMaxConvertDepth);
        return [NSNull null];
    }
    switch (lua_type(L, idx)) {
        case LUA_TNIL:
            return [NSNull null];
        case LUA_TBOOLEAN:
            return @((BOOL)lua_toboolean(L, idx));
        case LUA_TNUMBER:
            return @(lua_tonumber(L, idx));
        case LUA_TSTRING: {
            size_t len = 0;
            const char *s = lua_tolstring(L, idx, &len);
            NSString *str = [[NSString alloc] initWithBytes:s length:len encoding:NSUTF8StringEncoding];
            return str ?: @"";
        }
        case LUA_TTABLE:
            return tableToObjC(L, idx, vm, depth);
        case LUA_TFUNCTION: {
            lua_pushvalue(L, idx);
            LuauFunction *fn = [LuauFunction new];
            fn.vm = vm;
            fn.ref = lua_ref(L, -1);
            lua_pop(L, 1);
            return fn;
        }
        default:
            return [NSNull null];
    }
}

void pushObjC(lua_State *L, id value, int depth) {
    if (depth > kMaxConvertDepth && value != nil && value != [NSNull null])
        NSLog(@"jevons: a value nested past %d tables was dropped", kMaxConvertDepth);
    if (depth > kMaxConvertDepth || value == nil || value == [NSNull null]) {
        lua_pushnil(L);
    } else if ([value isKindOfClass:[NSNumber class]]) {
        NSNumber *num = value;
        if (CFGetTypeID((__bridge CFTypeRef)num) == CFBooleanGetTypeID()) {
            lua_pushboolean(L, num.boolValue);
        } else {
            lua_pushnumber(L, num.doubleValue);
        }
    } else if ([value isKindOfClass:[NSString class]]) {
        NSData *d = [(NSString *)value dataUsingEncoding:NSUTF8StringEncoding];
        lua_pushlstring(L, (const char *)d.bytes, d.length);
    } else if (!lua_checkstack(L, 4)) {
        lua_pushnil(L);
    } else if ([value isKindOfClass:[NSArray class]]) {
        NSArray *arr = value;
        lua_createtable(L, (int)arr.count, 0);
        int i = 1;
        for (id item in arr) {
            pushObjC(L, item, depth + 1);
            lua_rawseti(L, -2, i++);
        }
    } else if ([value isKindOfClass:[NSDictionary class]]) {
        NSDictionary *dict = value;
        lua_createtable(L, 0, (int)dict.count);
        for (id key in dict) {
            NSString *k = [key description];
            lua_pushstring(L, k.UTF8String);
            pushObjC(L, dict[key], depth + 1);
            lua_rawset(L, -3);
        }
    } else if ([value isKindOfClass:[LuauFunction class]]) {
        lua_getref(L, ((LuauFunction *)value).ref);
    } else {
        lua_pushnil(L);
    }
}

// Error handler for lua_pcall: message plus the Luau stack.
int traceback(lua_State *L) {
    const char *msg = lua_tostring(L, 1);
    std::string out = msg ? msg : "(non-string error)";
    const char *trace = lua_debugtrace(L);
    if (trace && *trace) {
        out += "\n";
        out += trace;
    }
    lua_pushlstring(L, out.data(), out.size());
    return 1;
}

// The VM is callback userdata, set when the state is made. An interrupt
// runs where values may sit above top, and where top is already the frame
// end. Pushing here overwrites those values, and a push on every loop back
// edge grows the frame until a loop of table.unpack overflows. The deadline
// error is the one push, and it aborts the call. The allocator does not
// touch the Lua stack. A GC step is not a place to raise. Both deadlines stay
// armed until their calls return (pcallArgs, appletCall), as on Android: a
// pcall in a loop catches the error and runs on, and the next interrupt must
// raise again, or the loop holds the main thread for good.
//
// A limit is spent when the clock has passed it and the thread has also used
// that much CPU. The clock alone stopped healthy work for the time the app
// was not scheduled (a busy or throttled device, a pause), which no applet
// can help. A runaway loop spends the CPU as fast as it spends the clock, so
// it is stopped at the same moment as before; a call that only waited is not.
// Both must be past, so a call is never stopped sooner than by the clock
// alone. The thread's CPU time is read only once the clock has run out, and
// once.
//
// A call that mostly waits spends little CPU and would never be stopped by
// that, so each limit also has a ceiling by the clock alone (kClockCeiling),
// long enough that no stall of a healthy call reaches it and short enough
// that the app is stopped before the system gives up on it.
void interrupt(lua_State *L, int gc) {
    if (gc >= 0) return;
    LuauVM *vm = (__bridge LuauVM *)lua_callbacks(L)->userdata;
    if (!vm || (vm->_deadline <= 0 && vm->_appletDeadline <= 0)) return;
    double t = nowSeconds(), cpu = -1;
    auto spent = [&] {
        if (cpu < 0) cpu = cpuSeconds();
        return cpu;
    };
    if (vm->_appletDeadline > 0 && (t > vm->_appletClockCeiling || (t > vm->_appletDeadline && spent() > vm->_appletCpuUntil))) {
        luaL_error(L, "applet exceeded its time limit");
    }
    if (vm->_deadline > 0 && (t > vm->_clockCeiling || (t > vm->_deadline && spent() - vm->_cpuStart > vm.timeLimit))) {
        luaL_error(L, "time limit exceeded (%.0f ms)", vm.timeLimit * 1000);
    }
}

int hostCall(lua_State *L) {
    const char *name = lua_tostring(L, lua_upvalueindex(1));
    LuauVM *vm = vmFor(L);
    int n = lua_gettop(L);
    NSMutableArray *args = [NSMutableArray arrayWithCapacity:n];
    for (int i = 1; i <= n; i++) [args addObject:toObjC(L, i, vm, 0)];
    NSString *err = nil;
    id result = vm.handler([NSString stringWithUTF8String:name], args, &err);
    if (err) {
        std::string msg = std::string("host.") + name + ": " + err.UTF8String;
        luaL_error(L, "%s", msg.c_str());
    }
    pushObjC(L, result, 0);
    return 1;
}

// Compile a module; on failure leave the message in *error.
bool compileModule(const char *src, size_t len, std::string &bytecode, std::string &error) {
    lua_CompileOptions opts;
    memset(&opts, 0, sizeof opts);
    opts.optimizationLevel = 2;
    opts.debugLevel = 1;
    size_t outsize = 0;
    char *bc = luau_compile(src, len, &opts, &outsize);
    if (!bc) {
        error = "compiler returned nothing";
        return false;
    }
    std::string out(bc, outsize);
    free(bc);
    // A failed compile yields a 0 version byte followed by the message.
    if (out.empty() || out[0] == 0) {
        error = out.size() > 1 ? out.substr(1) : "did not compile";
        return false;
    }
    bytecode = std::move(out);
    return true;
}

// require(name): load another module of the same bundle, once per VM.
int requireModule(lua_State *L) {
    const char *name = luaL_checkstring(L, 1);
    lua_getfield(L, LUA_REGISTRYINDEX, kModulesKey);
    int cache = lua_gettop(L);
    lua_getfield(L, cache, name);
    if (lua_type(L, -1) == LUA_TSTRING && strcmp(lua_tostring(L, -1), kLoadingSentinel) == 0) {
        luaL_error(L, "require cycle through module '%s'", name);
    }
    if (!lua_isnil(L, -1)) return 1;
    lua_pop(L, 1);

    LuauVM *vm = vmFor(L);
    NSData *bytecode = vm.bytecode[[NSString stringWithUTF8String:name]];
    if (!bytecode) luaL_error(L, "no module named '%s' in the bundle", name);
    lua_pushstring(L, kLoadingSentinel);
    lua_setfield(L, cache, name);

    std::string chunk = std::string("=") + name;
    if (luau_load(L, chunk.c_str(), (const char *)bytecode.bytes, bytecode.length, 0) != 0) {
        lua_error(L);
    }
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
constexpr size_t kMaxAppletBytes = 64 << 10;
int loadApplet(lua_State *L) {
    size_t n = 0;
    const char *source = luaL_checklstring(L, 1, &n);
    const char *name = luaL_checkstring(L, 2);
    luaL_checktype(L, 3, LUA_TTABLE);
    lua_settop(L, 3);
    if (n > kMaxAppletBytes) {
        lua_pushnil(L);
        lua_pushstring(L, "applet source is too long");
        return 2;
    }
    std::string bytecode, why;
    if (!compileModule(source, n, bytecode, why)) {
        lua_pushnil(L);
        lua_pushstring(L, why.c_str());
        return 2;
    }
    lua_setsafeenv(L, 3, false);
    std::string chunk = std::string("=applet/") + name;
    lua_State *T = lua_newthread(L);
    lua_pushvalue(L, 3);
    lua_xmove(L, T, 1);
    lua_replace(T, LUA_GLOBALSINDEX);
    int status = luau_load(T, chunk.c_str(), bytecode.data(), bytecode.size(), 0);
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
// own limit (kAppletSeconds, ending kAppletReserve before the caller's) and
// heap ceiling. Answers true and fn's results (at most kAppletResults), or
// false and what it threw, which may be any value: the caller must not run
// it (tostring and the like call the applet's metamethods outside this
// limit). When the caller has no time left to give, fn does not run and the
// answer is nil and why: the work can be done later, and the applet is not
// at fault.
int appletDidNotRun(lua_State *L, bool fault, const char *why) {
    lua_settop(L, 0);
    if (fault) lua_pushboolean(L, 0);
    else lua_pushnil(L);
    lua_pushstring(L, why);
    return 2;
}
// An applet's limit as it would be set now: it ends by the clock and by the
// CPU, each at most kAppletReserve before the caller's, so whichever crosses
// last, the caller's own limit has not; and its clock ceiling ends before the
// caller's too. False when any leaves less than kAppletMinWindow: the applet
// is not started.
struct AppletWindow {
    double until, cpuUntil, clockCeiling;
};
bool appletWindow(LuauVM *vm, AppletWindow &w) {
    double start = nowSeconds(), cpu = cpuSeconds();
    w.until = start + kAppletSeconds;
    w.cpuUntil = cpu + kAppletSeconds;
    w.clockCeiling = start + vm.clockCeilingSeconds;
    if (vm->_deadline > 0) {
        w.until = std::min(w.until, vm->_deadline - kAppletReserve);
        w.cpuUntil = std::min(w.cpuUntil, vm->_cpuStart + vm.timeLimit - kAppletReserve);
        w.clockCeiling = std::min(w.clockCeiling, vm->_clockCeiling - kAppletReserve);
    }
    if (vm->_appletDeadline > 0) {
        w.until = std::min(w.until, vm->_appletDeadline);
        w.cpuUntil = std::min(w.cpuUntil, vm->_appletCpuUntil);
        w.clockCeiling = std::min(w.clockCeiling, vm->_appletClockCeiling);
    }
    return (w.until - start >= kAppletMinWindow || w.cpuUntil - cpu >= kAppletMinWindow) &&
           w.clockCeiling - start >= kAppletMinWindow;
}
int appletCall(lua_State *L) {
    luaL_checktype(L, 1, LUA_TFUNCTION);
    LuauVM *vm = (__bridge LuauVM *)lua_callbacks(L)->userdata;
    AppletWindow w;
    if (!appletWindow(vm, w)) return appletDidNotRun(L, false, "applet had no time left to run");
    if (!lua_checkstack(L, kAppletResults + 2)) return appletDidNotRun(L, true, "applet was given too many arguments");
    // The heap applets may fill: what they keep between calls counts against
    // it, and garbage is collected before an applet is refused for it.
    Heap &heap = vm->_heap;
    size_t limit = kAppletCeiling;
    if (heap.ceiling && heap.ceiling < limit) limit = heap.ceiling;
    if (heap.used + kAppletHeap > limit) {
        lua_gc(L, LUA_GCCOLLECT, 0);
        // The collection is the host's work, not the applet's, and can take a
        // good part of the window it was given: the window is made again, so
        // the applet starts with what is left, or not at all.
        if (!appletWindow(vm, w)) return appletDidNotRun(L, false, "applet had no time left to run");
    }
    if (heap.used + kAppletMinRoom > limit) return appletDidNotRun(L, true, "not enough memory left for applets");
    double savedDeadline = vm->_appletDeadline, savedCpu = vm->_appletCpuUntil, savedClock = vm->_appletClockCeiling;
    size_t savedCeiling = heap.ceiling;
    vm->_appletDeadline = w.until;
    vm->_appletCpuUntil = w.cpuUntil;
    vm->_appletClockCeiling = w.clockCeiling;
    heap.ceiling = heap.used + kAppletHeap < limit ? heap.used + kAppletHeap : limit;
    int status = lua_pcall(L, lua_gettop(L) - 1, LUA_MULTRET, 0);
    vm->_appletDeadline = savedDeadline;
    vm->_appletCpuUntil = savedCpu;
    vm->_appletClockCeiling = savedClock;
    heap.ceiling = savedCeiling;
    int n = lua_gettop(L);
    if (status == 0 && n > kAppletResults) return appletDidNotRun(L, true, "applet returned too many values");
    lua_pushboolean(L, status == 0);
    lua_insert(L, 1);
    return n + 1;
}

}  // namespace

@implementation LuauVM

- (instancetype)initWithHostFunctions:(NSArray<NSString *> *)names handler:(LuauHostHandler)handler {
    if ((self = [super init])) {
        _handler = [handler copy];
        _timeLimit = 0.25;
        _clockCeilingSeconds = kClockCeiling;
        _appRef = LUA_NOREF;
        _L = lua_newstate(boundedHeap, &_heap);
        if (!_L) return nil;
        lua_State *L = _L;
        luaL_openlibs(L);

        lua_pushlightuserdata(L, (__bridge void *)self);
        lua_setfield(L, LUA_REGISTRYINDEX, kVMKey);
        lua_newtable(L);
        lua_setfield(L, LUA_REGISTRYINDEX, kModulesKey);

        lua_createtable(L, 0, (int)names.count);
        for (NSString *n in names) {
            lua_pushstring(L, n.UTF8String);
            lua_pushcclosure(L, hostCall, n.UTF8String, 1);
            lua_setfield(L, -2, n.UTF8String);
        }
        lua_setglobal(L, "host");
        lua_pushcfunction(L, requireModule, "require");
        lua_setglobal(L, "require");
        lua_pushcfunction(L, loadApplet, "loadapplet");
        lua_setglobal(L, "loadapplet");
        lua_pushcfunction(L, appletCall, "appletcall");
        lua_setglobal(L, "appletcall");

        lua_callbacks(L)->userdata = (__bridge void *)self;
        lua_callbacks(L)->interrupt = interrupt;
        // Read-only globals and builtin fast paths; modules get their own
        // global proxy on the thread.
        luaL_sandbox(L);
        _T = lua_newthread(L);
        lua_ref(L, -1);  // keep the thread alive for the VM's life
        lua_pop(L, 1);
        luaL_sandboxthread(_T);
    }
    return self;
}

- (void)dealloc {
    if (_L) lua_close(_L);
}

- (void)releaseRef:(int)ref {
    if (_L && ref != LUA_NOREF && ref != LUA_REFNIL) lua_unref(_L, ref);
}

// Runs fn (already on the stack below nargs arguments) under the time
// limit with a traceback. Leaves one result on success. A call made while
// an applet's function runs (a host function it called that calls back) is
// the host's own work: the applet's limits are set aside for it and put
// back after.
- (BOOL)pcallArgs:(int)nargs error:(NSString **)error {
    lua_State *T = _T;
    int fnIndex = lua_gettop(T) - nargs;
    lua_pushcfunction(T, traceback, "traceback");
    lua_insert(T, fnIndex);
    double appletDeadline = _appletDeadline, appletCpuUntil = _appletCpuUntil, appletClockCeiling = _appletClockCeiling;
    size_t heapCeiling = _heap.ceiling;
    _appletDeadline = 0;
    _appletCpuUntil = 0;
    _appletClockCeiling = 0;
    _heap.ceiling = 0;
    if (_depth == 0) {
        double t = nowSeconds();
        _deadline = t + _timeLimit;
        _clockCeiling = t + std::max(_clockCeilingSeconds, _timeLimit);
        _cpuStart = cpuSeconds();
    }
    _depth++;
    int status = lua_pcall(T, nargs, 1, fnIndex);
    _depth--;
    if (_depth == 0) _deadline = 0;
    _appletDeadline = appletDeadline;
    _appletCpuUntil = appletCpuUntil;
    _appletClockCeiling = appletClockCeiling;
    _heap.ceiling = heapCeiling;
    lua_remove(T, fnIndex);
    if (status != LUA_OK) {
        const char *msg = lua_tostring(T, -1);
        if (error) *error = [NSString stringWithUTF8String:msg ? msg : "unknown error"];
        lua_pop(T, 1);
        return NO;
    }
    return YES;
}

- (BOOL)loadSources:(NSDictionary<NSString *, NSString *> *)sources
              entry:(NSString *)entry
              error:(NSString **)error
             module:(NSString **)module {
    NSMutableDictionary<NSString *, NSData *> *compiled = [NSMutableDictionary dictionary];
    lua_State *T = _T;
    // Compile every module first: a syntax error anywhere rejects the
    // bundle before any of it runs.
    for (NSString *name in sources) {
        NSData *data = [sources[name] dataUsingEncoding:NSUTF8StringEncoding];
        std::string bytes, why;
        if (!compileModule((const char *)data.bytes, data.length, bytes, why)) {
            if (error) *error = [name stringByAppendingString:[NSString stringWithUTF8String:why.c_str()]];
            if (module) *module = name;
            return NO;
        }
        compiled[name] = [NSData dataWithBytes:bytes.data() length:bytes.size()];
    }
    self.bytecode = compiled;
    lua_pushcfunction(T, requireModule, "require");
    lua_pushstring(T, entry.UTF8String);
    NSString *err = nil;
    if (![self pcallArgs:1 error:&err]) {
        if (error) *error = err;
        if (module) *module = [LuauVM moduleInMessage:err] ?: entry;
        return NO;
    }
    if (!lua_istable(T, -1)) {
        lua_pop(T, 1);
        if (error) *error = [NSString stringWithFormat:@"module '%@' must return the app table", entry];
        if (module) *module = entry;
        return NO;
    }
    _appRef = lua_ref(T, -1);
    lua_pop(T, 1);
    return YES;
}

+ (nullable NSString *)moduleInMessage:(NSString *)message {
    NSRange colon = [message rangeOfString:@":"];
    if (colon.location == NSNotFound || colon.location == 0) return nil;
    NSString *name = [message substringToIndex:colon.location];
    NSCharacterSet *bad = [[NSCharacterSet characterSetWithCharactersInString:@"abcdefghijklmnopqrstuvwxyz0123456789_"] invertedSet];
    return [name rangeOfCharacterFromSet:bad].location == NSNotFound ? name : nil;
}

- (BOOL)hasAppFunction:(NSString *)name {
    if (_appRef == LUA_NOREF) return NO;
    lua_getref(_T, _appRef);
    lua_getfield(_T, -1, name.UTF8String);
    BOOL ok = lua_isfunction(_T, -1);
    lua_pop(_T, 2);
    return ok;
}

- (nullable id)callApp:(NSString *)name args:(NSArray *)args error:(NSString **)error {
    if (_appRef == LUA_NOREF) return [NSNull null];
    lua_State *T = _T;
    lua_getref(T, _appRef);
    lua_getfield(T, -1, name.UTF8String);
    lua_remove(T, -2);
    if (!lua_isfunction(T, -1)) {
        lua_pop(T, 1);
        return [NSNull null];
    }
    return [self invokeWithArgs:args error:error];
}

- (nullable id)callFunction:(LuauFunction *)fn args:(NSArray *)args error:(NSString **)error {
    lua_getref(_T, fn.ref);
    return [self invokeWithArgs:args error:error];
}

- (nullable id)invokeWithArgs:(NSArray *)args error:(NSString **)error {
    lua_State *T = _T;
    for (id a in args) pushObjC(T, a, 0);
    if (![self pcallArgs:(int)args.count error:error]) return nil;
    id result = toObjC(T, -1, self, 0);
    lua_pop(T, 1);
    return result;
}

+ (nullable NSString *)compileError:(NSString *)source chunk:(NSString *)name {
    NSData *data = [source dataUsingEncoding:NSUTF8StringEncoding];
    std::string bytecode, error;
    if (compileModule((const char *)data.bytes, data.length, bytecode, error)) return nil;
    return [name stringByAppendingString:[NSString stringWithUTF8String:error.c_str()]];
}

@end
