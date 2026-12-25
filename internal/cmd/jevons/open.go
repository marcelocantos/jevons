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

// openPoll is how often a waiting open asks how its request stands.
const openPoll = time.Second

const openUsage = `usage: jevons open URL [--device ID|NAME] [--no-wait] [--json]
       jevons open status REQUEST_ID [--json]

Opens a web page on a pad the owner is carrying: the pad they used most
recently, or the one named by --device. Only https addresses open, and
never put a user name, a password or a token in one. The pad opens the page
in its default browser while Jevons is in front, and puts a line in the
conversation ("Opened <host>") so the owner can see what happened. A
request not taken in two minutes lapses; nothing replays it later.

The request is a row both sides can read, not a message: with --no-wait the
command prints the request id and returns, and "open status" asks how it
stands. By default it waits and exits 0 only when the pad opened the page;
3 when the pad refused (the reason is printed), 4 when no pad took it in
time, 1 for anything else.

JEVONS_HOME chooses which service answers; the installed one's is
~/.local/share/jevons-standalone.`

// openCommand is `jevons open`. ask is service.ControlOpen, or a test's.
func openCommand(root string, args []string, out io.Writer, ask func(string, service.OpenCommand) (service.OpenStatus, error), sleep func(time.Duration)) error {
	usage := errors.New(openUsage)
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	device := fs.String("device", "", "pairing id, name or node of the pad to open on")
	noWait := fs.Bool("no-wait", false, "print the request id and return without waiting for the pad")
	asJSON := fs.Bool("json", false, "print the request as JSON")
	// The address and a request id come first or last, flags either side.
	var positional []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return usage
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(positional) == 0 {
		return usage
	}
	// say tells how a request stands. A refusal or a lapse is the command's
	// failure: its line goes to standard error with the exit status, and
	// standard output holds only the JSON, if asked for.
	say := func(r service.OpenStatus) error {
		if *asJSON {
			if err := json.NewEncoder(out).Encode(r); err != nil {
				return err
			}
		}
		switch r.State {
		case "refused":
			return exitError{code: exitRefused, msg: openLine(r)}
		case "lapsed":
			return exitError{code: exitLapsed, msg: openLine(r)}
		}
		if *asJSON {
			return nil
		}
		_, err := fmt.Fprintln(out, openLine(r))
		return err
	}
	if positional[0] == "status" {
		if len(positional) != 2 || *device != "" || *noWait {
			return usage
		}
		r, err := ask(root, service.OpenCommand{Op: "status", ID: positional[1]})
		if err != nil {
			return err
		}
		return say(r)
	}
	if len(positional) != 1 {
		return usage
	}
	r, err := ask(root, service.OpenCommand{Op: "open", URL: positional[0], Device: *device})
	if err != nil {
		return err
	}
	if *noWait {
		return say(r)
	}
	for !r.Done() {
		sleep(openPoll)
		if r, err = ask(root, service.OpenCommand{Op: "status", ID: r.ID}); err != nil {
			return err
		}
	}
	return say(r)
}

// openLine is what a request says, for a person or an agent to read.
func openLine(r service.OpenStatus) string {
	on := r.Name
	if on == "" {
		on = "the pad"
	}
	switch r.State {
	case "opened":
		return fmt.Sprintf("Opened %s on %s. (request %s)", r.Host, on, r.ID)
	case "refused":
		return fmt.Sprintf("%s refused to open %s: %s (request %s)", on, r.Host, r.Reason, r.ID)
	case "lapsed":
		return fmt.Sprintf("Not opened: %s (request %s for %s)", r.Reason, r.ID, r.Host)
	default:
		return fmt.Sprintf("Asked %s to open %s; waiting. (request %s)", on, r.Host, r.ID)
	}
}
