// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/marcelocantos/jevons/internal/service"
)

func notify(root string, args []string) error {
	const usage = "usage: jevons notify raise --source SOURCE --key KEY --title TITLE [--body BODY] [--action HTTPS_URL] [--severity info|warning|critical] [--run COMMAND]... [--type-only]\n       jevons notify clear --source SOURCE --key KEY"
	if len(args) == 0 || (args[0] != "raise" && args[0] != "clear") {
		return errors.New(usage)
	}
	n := service.NoticeChange{Op: args[0]}
	fs := flag.NewFlagSet("notify "+n.Op, flag.ContinueOnError)
	fs.StringVar(&n.Source, "source", "", "producer slug")
	fs.StringVar(&n.Key, "key", "", "stable key within this source")
	if n.Op == "raise" {
		fs.StringVar(&n.Title, "title", "", "short title")
		fs.StringVar(&n.Body, "body", "", "what needs attention")
		fs.StringVar(&n.Action, "action", "", "HTTPS context link")
		fs.StringVar(&n.Severity, "severity", "warning", "info, warning or critical")
		fs.Func("run", "a command the owner is asked to run, shown with a Run on Mac button (repeatable)", func(c string) error {
			n.Run = append(n.Run, c)
			return nil
		})
		fs.BoolVar(&n.TypeOnly, "type-only", false, "a tap only types the --run commands on the Mac; the owner presses Return")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	if n.AsksForCommand() {
		fmt.Fprintf(os.Stderr, "jevons notify: WARNING: %s/%s tells the owner to run a command but has no button. Pass it with --run.\n", n.Source, n.Key)
	}
	warning, err := service.NotifyWarned(root, n)
	if warning != "" {
		fmt.Fprintf(os.Stderr, "jevons notify: WARNING: %s/%s was raised, but: %s\n", n.Source, n.Key, warning)
	}
	return err
}
