// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#import <Foundation/Foundation.h>

NS_ASSUME_NONNULL_BEGIN

/// A Luau function handed to the host (a callback passed to `host.after`,
/// `host.request`, …). Call it with -[LuauVM callFunction:args:error:].
/// The VM reference is released when this object goes away.
@interface LuauFunction : NSObject
@end

/// Implements one `host.<name>(...)` call. Arguments arrive converted to
/// Foundation values (NSNumber, NSString, NSArray, NSDictionary, NSNull,
/// LuauFunction). Return the value to hand back (nil for none), or set
/// *error to raise a Luau error at the call site.
typedef id _Nullable (^LuauHostHandler)(NSString *name, NSArray *args, NSString *_Nullable *_Nonnull error);

/// One sandboxed Luau VM running a pad module bundle.
///
/// Main thread only. Every call into Luau runs under `timeLimit`: a
/// module that loops forever raises an error instead of freezing the pad.
@interface LuauVM : NSObject

/// Seconds a single call into Luau may run. Default 0.25. A call is stopped
/// once the clock and the thread's own CPU time have both passed it: time
/// the app spent not scheduled is not the call's, and a runaway loop spends
/// both. A call is also stopped at 2.5 s by the clock alone (or `timeLimit`,
/// if longer): one that mostly waits spends little CPU, and would hold the
/// main thread past the system's watchdog.
@property(nonatomic) double timeLimit;

/// Seconds a call may run by the clock alone, whatever its CPU: 2.5 by
/// default, the pad's. Only a test sets another, on a machine so busy that a
/// healthy call is stretched past it; the pad never does.
@property(nonatomic) double clockCeilingSeconds;

/// Builds a VM whose global `host` table has one function per name, each
/// dispatched to handler.
- (instancetype)initWithHostFunctions:(NSArray<NSString *> *)names handler:(LuauHostHandler)handler;

/// Compiles and runs `entry` from sources (name → Luau source), keeping
/// its return value as the app table. Other modules load on `require`.
/// On failure returns NO and sets *error (message with traceback) and
/// *module (the module the error is in, when known).
- (BOOL)loadSources:(NSDictionary<NSString *, NSString *> *)sources
              entry:(NSString *)entry
              error:(NSString *_Nullable *_Nullable)error
             module:(NSString *_Nullable *_Nullable)module;

/// True when the app table has a function named `name`.
- (BOOL)hasAppFunction:(NSString *)name;

/// Calls app.<name>(args...) and returns its first result converted to
/// Foundation (NSNull for nil). Returns nil with *error set on failure,
/// and NSNull without calling anything when the app has no such function.
- (nullable id)callApp:(NSString *)name
                   args:(NSArray *)args
                  error:(NSString *_Nullable *_Nullable)error NS_SWIFT_NAME(callApp(_:args:error:));

/// Calls a function previously handed to the host.
- (nullable id)callFunction:(LuauFunction *)fn
                        args:(NSArray *)args
                       error:(NSString *_Nullable *_Nullable)error NS_SWIFT_NAME(callFunction(_:args:error:));

/// Compiles source without running it. Returns the compile error, or nil.
+ (nullable NSString *)compileError:(NSString *)source chunk:(NSString *)name;

@end

NS_ASSUME_NONNULL_END
