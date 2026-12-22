// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin || !cgo

package main

import (
	"errors"
	"runtime"
)

func preventIdleSleep() (func(), error) {
	if runtime.GOOS == "darwin" {
		return nil, errors.New("serving on macOS requires a cgo build for the IOKit power assertion")
	}
	return func() {}, nil
}
