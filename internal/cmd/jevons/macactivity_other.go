// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package main

import (
	"errors"

	"github.com/marcelocantos/jevons/internal/service"
)

// Only the Mac is somewhere the owner sits at: elsewhere nothing is known.
func probeMacActivity(bool) (service.MacActivity, error) {
	return service.MacActivity{}, errors.ErrUnsupported
}
