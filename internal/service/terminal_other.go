// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package service

import (
	"context"
	"errors"
)

// Open on Mac needs cmux or Terminal: elsewhere it refuses.
func openOnMac(context.Context, string, terminalJob) (terminalOpened, error) {
	return terminalOpened{}, errors.New("This computer has no Terminal to open.")
}

// cmuxTabs: there is no cmux to ask here, so nothing is ever closed.
func cmuxTabs() *terminalTabs { return nil }
