// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <IOKit/pwr_mgt/IOPMLib.h>

static IOReturn keepServing(IOPMAssertionID *id) {
	return IOPMAssertionCreateWithName(kIOPMAssertPreventUserIdleSystemSleep,
		kIOPMAssertionLevelOn, CFSTR("Jevons is serving paired devices"), id);
}
*/
import "C"

import (
	"fmt"
	"os"
)

// The process owns the assertion. macOS also drops it on an abrupt exit.
// Display sleep and explicit system sleep (including lid close) still work.
func preventIdleSleep() (func(), error) {
	var id C.IOPMAssertionID
	if rc := C.keepServing(&id); rc != 0 {
		return nil, fmt.Errorf("prevent idle system sleep: IOKit %#x", uint32(rc))
	}
	return func() {
		if rc := C.IOPMAssertionRelease(id); rc != 0 {
			fmt.Fprintf(os.Stderr, "release idle sleep assertion: IOKit %#x\n", uint32(rc))
		}
	}, nil
}
