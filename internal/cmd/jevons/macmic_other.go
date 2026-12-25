// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin || !cgo

package main

import "github.com/marcelocantos/jevons/internal/service"

// Only the Mac has a microphone another app can hold against the service's
// pads: elsewhere nothing is ever dictating.
func probeMacMic() (service.MacMicReading, error) { return service.MacMicReading{}, nil }
