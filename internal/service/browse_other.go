// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package service

import (
	"context"
	"errors"
)

func browseOnMac(context.Context, string) error {
	return errors.New("opening pages needs a Mac")
}
