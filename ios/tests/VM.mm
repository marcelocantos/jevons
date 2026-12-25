// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Run the actual Objective-C++ bridge against Luau without launching an app.
#include "luacode.h"
static int compilations = 0;
static char* counted(const char* source, size_t n, lua_CompileOptions* options, size_t* size) {
    ++compilations;
    return luau_compile(source, n, options, size);
}
#define luau_compile counted
#import "../Jevons/Luau/LuauVM.mm"

#include <atomic>
#include <csignal>
#include <thread>
#include <unistd.h>

// The three unpack shapes the pad hits, on the real interrupt. A push from
// that callback turns the first value into userdata and, in a long loop,
// grows the frame until Luau reports a stack overflow. The limit is wall
// time only here, so the loop is given a wide one: this is a value check,
// and a loaded machine must not fail it by waiting.
static bool unpackCases() {
    LuauVM *vm = [[LuauVM alloc] initWithHostFunctions:@[] handler:^id(NSString *, NSArray *, NSString **) { return nil; }];
    vm.timeLimit = 30;
    NSString *err = nil, *module = nil;
    NSString *source = [NSString stringWithUTF8String:R"lua(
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
)lua"];
    int before = compilations;
    if (![vm loadSources:@{@"app": source} entry:@"app" error:&err module:&module]) {
        fprintf(stderr, "unpack load: %s\n", err.UTF8String);
        return false;
    }
    if (compilations != before + 1) {
        fprintf(stderr, "unpack compiled %d times\n", compilations - before);
        return false;
    }
    struct Case { const char *name; NSArray *want; };
    Case cases[] = {
        {"fixed", @[@10, @20, @30]},
        {"big", @[@1, @2, @1000, @2000, @2000]},
        {"ctor", @[@10, @20, @1200]},
    };
    for (const Case &c : cases) {
        err = nil;
        id got = [vm callApp:[NSString stringWithUTF8String:c.name] args:@[] error:&err];
        if (err || ![got isEqual:c.want]) {
            fprintf(stderr, "unpack %s: %s got %s\n", c.name, err ? err.UTF8String : "value",
                    got ? [got description].UTF8String : "nil");
            return false;
        }
    }
    err = nil;
    id got = [vm callApp:@"loop" args:@[] error:&err];
    if (err || ![got isEqual:@30000]) {
        fprintf(stderr, "unpack loop: %s got %s\n", err ? err.UTF8String : "value",
                got ? [got description].UTF8String : "nil");
        return false;
    }
    return true;
}

// Hostile applets against loadapplet and appletcall: the cases the test VM
// and Android run too (internal/webpad/luau/applet_vm_cases.luau), at the
// pad's own 250 ms limit. Each answers "ok". A module's own pcall loop must
// fail with its limit: with the deadline cleared as it raised, it held the
// main thread for good, so an alarm fails the test instead of hanging it.
// These cases are about the CPU limits, not the 2.5 s ceiling by the clock: on a machine at load 170
// or more a healthy call, and each runaway in turn, is stretched past it (cv 8314, 8346). The one case
// of the ceiling (waitingCases, the naps) keeps the pad's own.
static const double kLoadedCeilingSeconds = 60;

static bool appletCases() {
    NSString *source = [NSString stringWithContentsOfFile:@APPLET_CASES encoding:NSUTF8StringEncoding error:nil];
    if (!source) {
        fprintf(stderr, "applet cases: cannot read %s\n", APPLET_CASES);
        return false;
    }
    LuauVM *vm = [[LuauVM alloc] initWithHostFunctions:@[] handler:^id(NSString *, NSArray *, NSString **) { return nil; }];
    vm.clockCeilingSeconds = kLoadedCeilingSeconds;
    NSString *err = nil, *module = nil;
    if (![vm loadSources:@{@"cases": source} entry:@"cases" error:&err module:&module]) {
        fprintf(stderr, "applet cases load: %s\n", err.UTF8String);
        return false;
    }
    // Only so that a limit that does not stop a call fails the test instead of
    // hanging it. Each of the cases runs a loop to its limit, 250 ms of its own
    // CPU (and a clock ceiling of 2.5 s), and a thread on a machine at load 100
    // to 250 gets a fiftieth of a core: ten seconds was the whole set's on a
    // busy machine (cv 7759), and no hang is shorter than five minutes.
    signal(SIGALRM, [](int) {
        const char m[] = "applet cases: a call held the thread past 5 minutes (the time limit did not stop it)\n";
        write(2, m, sizeof m - 1);
        _exit(3);
    });
    alarm(300);
    bool ok = true;
    NSArray *names = [vm callApp:@"list" args:@[] error:&err];
    if (![names isKindOfClass:[NSArray class]] || names.count < 9) {
        fprintf(stderr, "applet cases: no list (%s)\n", err ? err.UTF8String : "");
        ok = false;
    }
    for (NSString *name in names) {
        err = nil;
        id got = [vm callApp:name args:@[] error:&err];
        if (err || ![got isEqual:@"ok"]) {
            fprintf(stderr, "applet case %s: %s\n", name.UTF8String, err ? err.UTF8String : [[got description] UTF8String]);
            ok = false;
        }
    }
    err = nil;
    [vm callApp:@"host_loop" args:@[] error:&err];
    if (!err || [err rangeOfString:@"time limit"].location == NSNotFound) {
        fprintf(stderr, "applet host_loop: %s\n", err ? err.UTF8String : "came back");
        ok = false;
    }
    alarm(0);
    return ok;
}

// A call that waits is not a call that runs away. A host function that blocks
// for longer than both limits uses the clock and almost no CPU, as a thread
// does that the system has not scheduled: it must not cost the module or the
// applet its limit. The runaway cases above are the other half: the same
// limits stop a loop that spends the CPU.
static bool starvedCases() {
    LuauVM *vm = [[LuauVM alloc] initWithHostFunctions:@[@"stall"] handler:^id(NSString *name, NSArray *, NSString **) {
        usleep(600 * 1000);  // past the applet's 100 ms and the call's 250 ms
        return nil;
    }];
    vm.clockCeilingSeconds = kLoadedCeilingSeconds;
    NSString *err = nil, *module = nil;
    NSString *source = [NSString stringWithUTF8String:R"lua(
local function work() local n = 0 for i = 1, 1000 do n += i end return n end
local env = { stall = function() host.stall() end, work = work }
return {
  module_waits = function()
    host.stall()
    return work() == 500500 and "ok" or "wrong"
  end,
  applet_waits = function()
    local chunk = loadapplet("stall() local n = 0 for i = 1, 1000 do n += i end return n", "stalls", env)
    local ok, n = appletcall(chunk)
    if not ok then return "a waiting applet was stopped: " .. tostring(n) end
    return n == 500500 and "ok" or "wrong"
  end,
}
)lua"];
    if (![vm loadSources:@{@"cases": source} entry:@"cases" error:&err module:&module]) {
        fprintf(stderr, "starved cases load: %s\n", err.UTF8String);
        return false;
    }
    bool ok = true;
    for (NSString *name in @[@"module_waits", @"applet_waits"]) {
        err = nil;
        id got = [vm callApp:name args:@[] error:&err];
        if (err || ![got isEqual:@"ok"]) {
            fprintf(stderr, "starved case %s: %s\n", name.UTF8String, err ? err.UTF8String : [[got description] UTF8String]);
            ok = false;
        }
    }
    return ok;
}

// The CPU the calling thread has used, in milliseconds, read here and not
// through LuauVM's own clock: the thing under test must not be the one that
// says what it did.
static double threadCpuMs() {
    return (double)clock_gettime_nsec_np(CLOCK_THREAD_CPUTIME_ID) / 1e6;
}
static double wallMs() {
    return (double)clock_gettime_nsec_np(CLOCK_MONOTONIC_RAW) / 1e6;
}

// What a call that waits does to its limits (LuauVM.mm, interrupt):
//   - the thread's own CPU is what counts, so another thread burning CPU while
//     the call waits does not stop it;
//   - a wait does not excuse what comes after: a call that waited past its
//     clock limit and then spins is stopped by its CPU (250 ms of it, 100 for
//     an applet), and not left to run until the ceiling;
//   - a call that mostly waits spends no CPU for the limit to count, so the
//     clock ceiling (kClockCeiling, 2.5 s, before the system's watchdog) stops
//     it. Its host function naps 20 ms, 400 times (8 s). The floor of this
//     check is the ceiling: it waits 2.5 s twice by design.
static NSString *const kWaiters = @R"lua(
local function work() local n = 0 for i = 1, 1000 do n += i end return n end
local env = { stall = function() host.stall() end, nap = function() host.nap() end }
return {
  module_waits = function() host.stall() return work() == 500500 and "ok" or "wrong" end,
  applet_waits = function()
    local chunk = loadapplet("stall() local n = 0 for i = 1, 1000 do n += i end return n", "stalls", env)
    local ok, n = appletcall(chunk)
    if not ok then return "a waiting applet was stopped: " .. tostring(n) end
    return n == 500500 and "ok" or "wrong"
  end,
  module_waits_then_spins = function() host.stall() while true do end end,
  applet_waits_then_spins = function()
    local chunk = loadapplet("stall() while true do end", "spins", env)
    local ok, why = appletcall(chunk)
    return tostring(ok) .. ": " .. tostring(why)
  end,
  module_naps = function() for _ = 1, 400 do host.nap() end return "ran to its end" end,
  applet_naps = function()
    local chunk = loadapplet("for _ = 1, 400 do nap() end return 1", "naps", env)
    local ok, why = appletcall(chunk)
    return tostring(ok) .. ": " .. tostring(why)
  end,
}
)lua";
static const double kCeilingMs = 2500;  // kClockCeiling in LuauVM.mm
// A stop by CPU is 250 ms of it; one left to the ceiling spends most of 2 s more.
static const double kSpinStopMs = 1000;

// ceiling is the clock ceiling in seconds; 0 is the pad's own.
static LuauVM *waiters(LuauHostHandler handler, double ceiling = 0) {
    LuauVM *vm = [[LuauVM alloc] initWithHostFunctions:@[@"stall", @"nap"] handler:handler];
    if (ceiling > 0) vm.clockCeilingSeconds = ceiling;
    NSString *err = nil, *module = nil;
    if (![vm loadSources:@{@"cases": kWaiters} entry:@"cases" error:&err module:&module]) {
        fprintf(stderr, "waiting cases load: %s\n", err.UTF8String);
        return nil;
    }
    return vm;
}

static bool waitingCases() {
    signal(SIGALRM, [](int) {
        const char m[] = "waiting cases: a call held the thread past 5 minutes (the time limit and the ceiling did not stop it)\n";
        write(2, m, sizeof m - 1);
        _exit(3);
    });
    alarm(300);  // a hang detector, not a budget: see appletCases
    bool ok = true;
    auto fail = [&](const char *what, NSString *detail) {
        fprintf(stderr, "waiting case %s: %s\n", what, detail.UTF8String);
        ok = false;
    };

    // Another thread's CPU is not the call's.
    {
        std::atomic<bool> stop{false};
        std::atomic<double> burnerCpu{0};
        std::atomic<double> *burnerCpuRef = &burnerCpu;
        std::thread burner([&] {
            while (!stop) {
                for (volatile int i = 0; i < 100000; i++) {}
                burnerCpu = threadCpuMs();
            }
        });
        __block double burnt = 0;
        LuauVM *vm = waiters(^id(NSString *, NSArray *, NSString **) {
            double from = burnerCpuRef->load(), began = wallMs();
            // Until the burner has used 400 ms of its own CPU (more than either limit), however starved it is.
            while ((burnerCpuRef->load() - from < 400 || wallMs() - began < 400) && wallMs() - began < 30000) usleep(10 * 1000);
            burnt = burnerCpuRef->load() - from;
            return nil;
        }, kLoadedCeilingSeconds);
        if (vm) {
            for (NSString *name in @[@"module_waits", @"applet_waits"]) {
                burnt = 0;
                NSString *err = nil;
                id got = [vm callApp:name args:@[] error:&err];
                if (err || ![got isEqual:@"ok"]) fail(name.UTF8String, err ?: [got description]);
                else if (burnt < 400) fail(name.UTF8String, [NSString stringWithFormat:@"the other thread burnt %.0f ms of CPU during the wait (400 needed)", burnt]);
            }
        } else ok = false;
        stop = true;
        burner.join();
    }

    // A wait does not excuse a spin.
    if (LuauVM *vm = waiters(^id(NSString *, NSArray *, NSString **) { usleep(400 * 1000); return nil; }, kLoadedCeilingSeconds)) {
        NSString *err = nil;
        double from = threadCpuMs();
        [vm callApp:@"module_waits_then_spins" args:@[] error:&err];
        double spent = threadCpuMs() - from;
        if (!err || [err rangeOfString:@"time limit"].location == NSNotFound) fail("module_waits_then_spins", err ?: @"came back");
        else if (spent >= kSpinStopMs) fail("module_waits_then_spins", [NSString stringWithFormat:@"left to the ceiling: %.0f ms of CPU", spent]);
        err = nil;
        from = threadCpuMs();
        id got = [vm callApp:@"applet_waits_then_spins" args:@[] error:&err];
        spent = threadCpuMs() - from;
        NSString *text = [got isKindOfClass:[NSString class]] ? got : nil;
        if (err || ![text hasPrefix:@"false: "] || [text rangeOfString:@"time limit"].location == NSNotFound) fail("applet_waits_then_spins", err ?: [got description]);
        else if (spent >= kSpinStopMs) fail("applet_waits_then_spins", [NSString stringWithFormat:@"left to the ceiling: %.0f ms of CPU", spent]);
    } else ok = false;

    // A call that mostly waits is stopped by the ceiling.
    {
        __block int naps = 0;
        if (LuauVM *vm = waiters(^id(NSString *name, NSArray *, NSString **) {
                if ([name isEqualToString:@"nap"]) naps++;
                usleep([name isEqualToString:@"nap"] ? 20 * 1000 : 400 * 1000);
                return nil;
            })) {
            NSString *err = nil;
            double began = wallMs();
            [vm callApp:@"module_naps" args:@[] error:&err];
            double took = wallMs() - began;
            if (!err || [err rangeOfString:@"time limit"].location == NSNotFound) fail("module_naps", err ?: @"ran to its end");
            else if (naps >= 400) fail("module_naps", [NSString stringWithFormat:@"%d naps: ran to its end", naps]);
            else if (took < kCeilingMs - 100) fail("module_naps", [NSString stringWithFormat:@"stopped after %.0f ms, before the ceiling", took]);
            naps = 0;
            err = nil;
            id got = [vm callApp:@"applet_naps" args:@[] error:&err];
            NSString *text = [got isKindOfClass:[NSString class]] ? got : nil;
            // An error here is a stall past the applet's reserve before the ceiling stopped the applet: the module's went too.
            bool stopped = err ? [err rangeOfString:@"time limit"].location != NSNotFound
                               : [text hasPrefix:@"false: "] && [text rangeOfString:@"time limit"].location != NSNotFound;
            if (!stopped) fail("applet_naps", err ?: [got description]);
            else if (naps >= 400) fail("applet_naps", [NSString stringWithFormat:@"%d naps: ran to its end", naps]);
        } else ok = false;
    }
    alarm(0);
    return ok;
}

int main() {
    @autoreleasepool {
        LuauVM *vm = [[LuauVM alloc] initWithHostFunctions:@[] handler:^id(NSString *, NSArray *, NSString **) {return nil;}];
        NSString *err = nil, *module = nil;
        NSDictionary *sources = @{@"jevons":@"return require('part')", @"part":@"return {}"};
        if (![vm loadSources:sources entry:@"jevons" error:&err module:&module]) return 1;
        void *ctx = nullptr;
        auto allocate = lua_getallocf(vm->_L, &ctx);
        const size_t cap = 128 * 1024 * 1024;
        void *memory = allocate(ctx, nullptr, 0, cap);
        bool limited = !memory;
        if (memory) allocate(ctx, memory, cap, 0);
        fprintf(stderr, "Luau compiled %d times for %lu modules, heap bounded: %d\n", compilations, (unsigned long)sources.count, limited);
        bool heapOk = compilations == (int)sources.count && limited;
        bool unpackOk = unpackCases();
        fprintf(stderr, "unpack cases: %s\n", unpackOk ? "ok" : "FAILED");
        bool appletOk = appletCases();
        fprintf(stderr, "applet cases: %s\n", appletOk ? "ok" : "FAILED");
        bool starvedOk = starvedCases();
        fprintf(stderr, "starved cases: %s\n", starvedOk ? "ok" : "FAILED");
        bool waitingOk = waitingCases();
        fprintf(stderr, "waiting cases: %s\n", waitingOk ? "ok" : "FAILED");
        return heapOk && unpackOk && appletOk && starvedOk && waitingOk ? 0 : 1;
    }
}
