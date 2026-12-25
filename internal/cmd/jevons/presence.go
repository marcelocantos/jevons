// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// errNotPresent is a wait that ended with the owner still away.
var errNotPresent = errors.New("the owner did not come to the Mac in that time")

// presence prints whether the owner is at the Mac, as the running service
// has it. With --wait it waits for them, up to that long, and fails if they
// did not come: `jevons presence --wait 4h && some-step` starts a step
// that needs the owner watching when they sit down, and not before.
// --fresh asks for the state to have begun at most that long ago, so that a
// step starts as they arrive and not hours into a sitting.
func presence(root string, args []string, out io.Writer, ask func(string, service.PresenceCommand) (service.PresenceReading, error), sleep func(time.Duration)) error {
	fs := flag.NewFlagSet("presence", flag.ContinueOnError)
	wait := fs.Duration("wait", 0, "wait up to this long for the owner to be at the Mac; fail if they are not")
	fresh := fs.Duration("fresh", 0, "with --wait: count only an arrival at most this long ago")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *wait < 0 || *fresh < 0 || *fresh > 0 && *wait == 0 {
		return errors.New("usage: jevons presence [--wait DURATION [--fresh DURATION]]")
	}
	deadline := time.Now().Add(*wait)
	for {
		r, err := ask(root, service.PresenceCommand{})
		if err != nil {
			return err
		}
		arrived := r.State == "present" && (*fresh == 0 || time.Since(time.UnixMilli(r.Since)) <= *fresh)
		if *wait == 0 || arrived || !time.Now().Before(deadline) {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(r); err != nil {
				return err
			}
			if *wait > 0 && !arrived {
				return fmt.Errorf("%w (%s)", errNotPresent, *wait)
			}
			return nil
		}
		sleep(time.Second)
	}
}
