// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// The notice socket's exchanges are bounded at five seconds in production. A
// test process stalled on a busy machine (the gate's normal load is 80 to
// 250) overruns that, and its read times out: TestLocationCommand, cv 7778.
func TestMain(m *testing.M) {
	service.SetNoticeTimeout(2 * time.Minute)
	os.Exit(m.Run())
}
