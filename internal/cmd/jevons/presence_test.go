// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

func TestPresenceCommandWaitsForTheOwner(t *testing.T) {
	// The service's answers, one a call; the last one stands.
	answers := func(states ...service.PresenceReading) (func(string, service.PresenceCommand) (service.PresenceReading, error), *int) {
		calls := 0
		return func(string, service.PresenceCommand) (service.PresenceReading, error) {
			r := states[min(calls, len(states)-1)]
			calls++
			return r, nil
		}, &calls
	}
	away := service.PresenceReading{Context: "mac", State: "away", Signal: "locked"}
	here := service.PresenceReading{Context: "mac", State: "present", Signal: "input", Since: time.Now().UnixMilli()}
	long := service.PresenceReading{Context: "mac", State: "present", Signal: "input", Since: time.Now().Add(-time.Hour).UnixMilli()}
	slept := 0
	sleep := func(time.Duration) { slept++ }

	// Asked plainly, it says how things stand, and away is no failure.
	var out bytes.Buffer
	ask, calls := answers(away)
	if err := presence("", nil, &out, ask, sleep); err != nil || *calls != 1 || !strings.Contains(out.String(), `"state": "away"`) {
		t.Fatalf("asked plainly: %v after %d calls, saying %s", err, *calls, out.String())
	}
	// Waiting ends the moment they are there.
	out.Reset()
	ask, calls = answers(away, away, here)
	if err := presence("", []string{"--wait", "1h"}, &out, ask, sleep); err != nil || *calls != 3 || slept != 2 || !strings.Contains(out.String(), `"state": "present"`) {
		t.Fatalf("waiting: %v after %d calls and %d sleeps, saying %s", err, *calls, slept, out.String())
	}
	// An owner who never comes fails the command, so `&& step` does not run.
	out.Reset()
	ask, _ = answers(away)
	if err := presence("", []string{"--wait", "1ns"}, &out, ask, sleep); !errors.Is(err, errNotPresent) {
		t.Fatalf("an owner who did not come: %v", err)
	}
	// --fresh wants an arrival, not an owner an hour into a sitting.
	ask, _ = answers(long)
	if err := presence("", []string{"--wait", "1ns", "--fresh", "2m"}, &out, ask, sleep); !errors.Is(err, errNotPresent) {
		t.Fatalf("an hour into a sitting, asked for a fresh arrival: %v", err)
	}
	ask, _ = answers(long, here)
	if err := presence("", []string{"--wait", "1h", "--fresh", "2m"}, &out, ask, sleep); err != nil {
		t.Fatalf("a fresh arrival: %v", err)
	}
	for _, bad := range [][]string{{"mac"}, {"--fresh", "2m"}, {"--wait", "-1s"}} {
		if err := presence("", bad, &out, ask, sleep); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Fatalf("%v was taken: %v", bad, err)
		}
	}
}
