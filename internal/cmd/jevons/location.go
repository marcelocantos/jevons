// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
	"github.com/marcelocantos/jevons/internal/service"
)

// selectCreateKey binds a create key to the origin it was issued for.
// A key on standard input is an explicit override, including for the
// production origin. The login keychain is read only for that origin.
// A lab or loopback origin with nothing piped is refused, and the
// keychain function is not called.
func selectCreateKey(origin string, piped bool, pipedKey string, production func() (string, error)) (string, error) {
	if piped && pipedKey != "" {
		return pipedKey, nil
	}
	if origin == liveloc.ProductionOrigin {
		return production()
	}
	return "", errors.New("a lab or loopback relay needs its create key on standard input")
}

func createKey(origin string) (string, error) {
	piped := false
	pipedKey := ""
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		piped = true
		key, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
		pipedKey = strings.TrimSpace(key)
		if pipedKey == "" && readErr != nil {
			return "", fmt.Errorf("the relay's create key on standard input: %v", readErr)
		}
	}
	return selectCreateKey(origin, piped, pipedKey, liveloc.CreateKey)
}

// location replay stands in for the phone in a lab: it starts a live
// location share on a relay and publishes a recorded track through it,
// sealed as the phone seals it (docs/design/live-location.md). It never
// reads a real position. The relay's create key comes from the login
// keychain (service jevons-live-location-create-key), or from standard
// input when a lab pipes one, and is never printed. The link is printed
// once the share is up, and the share is taken off the relay when the
// command ends, however it ends.
func location(args []string) error {
	usage := errors.New("usage: jevons location share --for 30m --to self | status | stop | replay --relay ORIGIN --track FILE [--for 10m] [--speed 1] [--loop]")
	if len(args) > 0 && (args[0] == "share" || args[0] == "status" || args[0] == "stop") {
		cmd := service.LocationCommand{Op: args[0]}
		fs := flag.NewFlagSet("location "+cmd.Op, flag.ContinueOnError)
		if cmd.Op == "share" {
			fs.DurationVar(&cmd.Duration, "for", 0, "duration of the share")
			fs.StringVar(&cmd.To, "to", "", "self (Signal Note to Self); a share with your wife starts only at your phone")
		}
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return usage
		}
		result, err := service.ControlLocation(os.Getenv("JEVONS_HOME"), cmd)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	if len(args) == 0 || args[0] != "replay" {
		return usage
	}
	fs := flag.NewFlagSet("location replay", flag.ContinueOnError)
	origin := fs.String("relay", "", "the relay's origin, such as http://127.0.0.1:8787")
	file := fs.String("track", "", "a recorded track: a JSON array of {lat, lon, acc, after}")
	length := fs.Duration("for", 10*time.Minute, "how long the share lasts")
	speed := fs.Float64("speed", 1, "play the track this many times faster")
	loop := fs.Bool("loop", false, "play the track again from the start until the share ends")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *origin == "" || *file == "" || *speed <= 0 || *length <= 0 {
		return usage
	}
	track, err := liveloc.LoadTrack(*file)
	if err != nil {
		return err
	}
	key, err := createKey(*origin)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	err = liveloc.Replay(ctx, liveloc.Relay{Origin: *origin}, key, track, *length, *speed, *loop, func(link string) {
		fmt.Println(link)
	})
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
