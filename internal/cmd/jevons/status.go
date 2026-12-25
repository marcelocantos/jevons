// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/marcelocantos/jevons/internal/service"
)

// status says whether the service can read its device registry, and if not,
// why: the reason every pad is refused until it is fixed. It reads the same
// files the service does, so it is true now, not as of the last log line. An
// unreadable registry is also a failed command, for scripts.
func status(root string, args []string, out io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: jevons status")
	}
	paired, err := service.RegistryStatus(root)
	if err != nil {
		fmt.Fprintf(out, "device registry: UNREADABLE: %v\n", err)
		fmt.Fprintln(out, "Pads cannot connect, and no device is judged revoked, until it can be read.")
		return errors.New("the device registry cannot be read")
	}
	fmt.Fprintf(out, "device registry: ok, %d paired\n", paired)
	return nil
}
