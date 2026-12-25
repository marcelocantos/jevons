// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/marcelocantos/jevons/internal/service"
)

// why prints why a card is asleep, or is not, as the running service has
// it: what the card asked to wait for, what holds it now, why it came back,
// and for each kind of condition its standing question and the facts that
// answer it. It is the answer to "why did this card not wake" (and "why did
// it"). The topic is the card's id, or its badge or title; --json prints
// the rows themselves.
func why(root string, args []string, out io.Writer, ask func(string, service.WhyCommand) (service.WhyReport, error)) error {
	fs := flag.NewFlagSet("why", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the rows as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	topic := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if topic == "" {
		return errors.New("usage: jevons why [--json] TOPIC (a card's id, badge or title)")
	}
	r, err := ask(root, service.WhyCommand{Topic: topic})
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	_, err = fmt.Fprint(out, r.Text)
	return err
}
