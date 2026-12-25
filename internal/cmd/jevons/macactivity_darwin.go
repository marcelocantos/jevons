// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>

// Seconds since the last input from hardware. The HID system's own state
// counts keys, the trackpad and a mouse, and not the events a program posts
// (kCGEventSourceStateCombinedSessionState, and IOKit's HIDIdleTime, count
// those too: on 2026-12-25, with the screen locked, they said 24 minutes and
// this said 39). It reads a counter and asks for no permission.
static double jevonsHardwareIdle(void) {
	return CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateHIDSystemState, kCGAnyInputEventType);
}

// Whether the screen is locked (1), not (0), or the login session cannot be
// read (-1): a process outside the owner's graphical session has none.
static int jevonsScreenLocked(void) {
	CFDictionaryRef d = CGSessionCopyCurrentDictionary();
	if (d == NULL) {
		return -1;
	}
	CFTypeRef locked = CFDictionaryGetValue(d, CFSTR("CGSSessionScreenIsLocked"));
	int out = locked != NULL && CFGetTypeID(locked) == CFBooleanGetTypeID() && CFBooleanGetValue(locked);
	CFRelease(d);
	return out;
}

static int jevonsDisplayAsleep(void) {
	return CGDisplayIsAsleep(CGMainDisplayID());
}
*/
import "C"

import (
	"errors"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// probeMacActivity is what this Mac says of hands on it: the time since the
// last hardware input and, when deep, whether the screen is locked or the
// display off. None of it needs a permission (no Accessibility, no Input
// Monitoring): it reads times and states, never the input itself.
func probeMacActivity(deep bool) (service.MacActivity, error) {
	idle := float64(C.jevonsHardwareIdle())
	if idle < 0 {
		return service.MacActivity{}, errors.New("the Mac gave no time for its last input")
	}
	a := service.MacActivity{Idle: time.Duration(idle * float64(time.Second))}
	if !deep {
		return a, nil
	}
	switch C.jevonsScreenLocked() {
	case -1:
		return service.MacActivity{}, errors.New("no login session to read: the service is not running in the owner's graphical session")
	case 1:
		a.Locked = true
	}
	a.DisplayOff = C.jevonsDisplayAsleep() != 0
	return a, nil
}
