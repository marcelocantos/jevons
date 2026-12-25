// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/marcelocantos/jevons/internal/service"
)

// `jevons why` asks the service about one card, named by its id or by its
// words, and prints the answer as the service wrote it.
func TestWhyPrintsTheServicesAnswer(t *testing.T) {
	var asked []string
	ask := func(_ string, c service.WhyCommand) (service.WhyReport, error) {
		asked = append(asked, c.Topic)
		if c.Topic == "gone" {
			return service.WhyReport{}, errors.New("no card has that id, badge or title: gone")
		}
		return service.WhyReport{Topic: "try-dictate", Asleep: true, Text: "try-dictate: asleep\n  held until you're at the Mac\n"}, nil
	}
	var out strings.Builder
	if err := why("", []string{"Try", "dictation"}, &out, ask); err != nil || out.String() != "try-dictate: asleep\n  held until you're at the Mac\n" {
		t.Fatalf("why printed %q (%v)", out.String(), err)
	}
	if len(asked) != 1 || asked[0] != "Try dictation" {
		t.Fatalf("a title of two words was asked as %q", asked)
	}
	out.Reset()
	if err := why("", []string{"--json", "try-dictate"}, &out, ask); err != nil || !strings.Contains(out.String(), `"asleep": true`) {
		t.Fatalf("why --json printed %q (%v)", out.String(), err)
	}
	if err := why("", []string{"gone"}, &out, ask); err == nil || !strings.Contains(err.Error(), "no card") {
		t.Fatalf("a card that is not there: %v", err)
	}
	if err := why("", nil, &out, ask); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("no topic: %v", err)
	}
}
