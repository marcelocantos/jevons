// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/marcelocantos/jevons/internal/service"
)

// memory prints what the running service, and every program it started,
// holds; with --heap the service also writes a heap profile and says where.
func memory(root string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("memory", flag.ContinueOnError)
	heap := fs.Bool("heap", false, "write a heap profile for go tool pprof, and print its path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: jevons memory [--heap]")
	}
	r, err := service.Memory(root, service.MemoryCommand{Heap: *heap})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}
