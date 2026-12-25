// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/marcelocantos/jevons/internal/review"
)

const reviewUsage = `usage:
  jevons review start APP [--fresh]   open a run of APP's review checklist and conduct it
  jevons review conduct APP           carry on conducting APP's open run
  jevons review status APP            where the open run stands
  jevons review close APP             close the open run
  jevons review check APP             read the checklist as a run would, add missing step ids, count the steps per device

A development build of the game (a ge with review mode) shows a pill while a
run is open; tapping it starts the spoken walk-through. The place is held
here, so the command must stay running while the checklist is walked. It
talks only to spyder on this Mac, with spyder's own local credential.

options:
  --home DIR         the conductor's facts and review.json (default: jevons-review in the user's config directory)
  --config FILE      the configuration (default: review.json in --home)
  --checklist FILE   the checklist, in place of the configured one
  --device NAME=SPYDER   a device, as the checklist names it and as spyder does; repeatable; changes where a configured device is found, or adds one
  --spyder ORIGIN    spyder's origin (default the standard daemon)
`

// defaultReviewDevices are the owner's review devices, in the order of the
// passes (~/.claude/mobile-development.md, "Owner hand-testing").
var defaultReviewDevices = []review.Device{
	{Name: "fold", Spyder: "Fold", Tailnet: "pixel-fold", Label: "Fold", Say: "the Fold"},
	{Name: "pippa", Spyder: "Pippa", Tailnet: "ipad-air", Label: "Pippa", Say: "Pippa"},
	{Name: "iphone", Spyder: "Quillfern Test iPhone", Label: "iPhone", Say: "an iPhone"},
}

// defaultReviewChecklists are the games whose checklists are known without a
// configuration file.
var defaultReviewChecklists = map[string]string{
	"com.squz.gamea": "~/work/github.com/squz/gamea2/docs/review-checklist.md",
}

type deviceFlags []string

func (d *deviceFlags) String() string     { return strings.Join(*d, ",") }
func (d *deviceFlags) Set(v string) error { *d = append(*d, v); return nil }

// reviewCommand is `jevons review`: the conductor of review mode, run beside
// the service the way the commentary lab is (internal/review).
func reviewCommand(args []string) error {
	if len(args) < 2 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		return errors.New(reviewUsage)
	}
	verb, app := args[0], args[1]
	fs := flag.NewFlagSet("review "+verb, flag.ContinueOnError)
	home := fs.String("home", "", "the conductor's directory")
	configPath := fs.String("config", "", "the configuration file")
	checklist := fs.String("checklist", "", "the checklist file")
	spyder := fs.String("spyder", "", "spyder's origin")
	fresh := fs.Bool("fresh", false, "clear every box before the run")
	var devices deviceFlags
	fs.Var(&devices, "device", "NAME=SPYDER, repeatable")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(reviewUsage)
	}
	if *home == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		*home = filepath.Join(dir, "jevons-review")
	}
	if err := os.MkdirAll(*home, 0o700); err != nil {
		return err
	}
	cfg, err := reviewConfig(*home, *configPath, app, *checklist, devices)
	if err != nil {
		return err
	}
	if verb == "check" {
		// No run and no facts: read the checklist as a run would, add the
		// ids it lacks, and say what each device would be asked.
		report, err := review.Check(cfg, app)
		if err != nil {
			return err
		}
		fmt.Print(report)
		return nil
	}
	store, err := review.OpenStore(filepath.Join(*home, "review.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	logger := log.New(os.Stderr, "", log.LstdFlags)

	switch verb {
	case "start", "conduct":
		var c *review.Conductor
		if verb == "start" {
			var added int
			c, added, err = review.Start(store, cfg, review.StartOptions{App: app, Fresh: *fresh}, time.Now, logger.Printf)
			if err != nil {
				return err
			}
			run := c.Run()
			logger.Printf("review: run %d of %s opened on %s", run.ID, app, run.Checklist)
			if added > 0 {
				logger.Printf("review: %d steps had no id; ids were added to the checklist", added)
			}
		} else if c, err = review.Resume(store, cfg, app, time.Now, logger.Printf); err != nil {
			// Resume takes the run's lock before it writes anything.
			return err
		}
		defer c.Release() // a no-op once Conduct has run
		link, err := review.NewSpyderLink(*spyder)
		if err != nil {
			return err
		}
		fmt.Fprint(os.Stderr, c.Status())
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := c.Conduct(ctx, link); err != nil {
			return err
		}
		logger.Printf("review: stopped; the run stays open. Carry on with `jevons review conduct %s`", app)
		fmt.Fprint(os.Stderr, c.Status())
		return nil
	case "status":
		// Status changes nothing: it must work while another process conducts.
		link, err := review.NewSpyderLink(*spyder)
		if err != nil {
			return err
		}
		c, err := review.Inspect(store, cfg, app, time.Now, logger.Printf)
		if err != nil {
			return err
		}
		fmt.Print(c.Status())
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		fmt.Print(c.Reach(ctx, link))
		return nil
	case "close":
		run, err := store.OpenRun(app)
		if err != nil {
			return err
		}
		if run == nil {
			return fmt.Errorf("review: %s has no open run", app)
		}
		if err := store.CloseRun(run.ID, time.Now()); err != nil {
			return err
		}
		fmt.Printf("run %d of %s closed\n", run.ID, app)
		return nil
	}
	return errors.New(reviewUsage)
}

// reviewConfig is the configuration file with the command's own choices
// over it. The file is the "review" object of the design, alone or under
// that key.
func reviewConfig(home, path, app, checklist string, devices []string) (review.Config, error) {
	var cfg review.Config
	explicit := path != ""
	if path == "" {
		path = filepath.Join(home, "review.json")
	}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		var wrapped struct {
			Review *review.Config `json:"review"`
		}
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
		if wrapped.Review != nil {
			cfg = *wrapped.Review
		} else if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
	case explicit || !errors.Is(err, os.ErrNotExist):
		return cfg, err
	}
	if len(cfg.Devices) == 0 {
		cfg.Devices = append([]review.Device(nil), defaultReviewDevices...)
	}
	for _, d := range devices {
		name, spyder, ok := strings.Cut(d, "=")
		if !ok || name == "" || spyder == "" {
			return cfg, fmt.Errorf("--device %q: want NAME=SPYDER", d)
		}
		name = strings.ToLower(name)
		found := false
		for i := range cfg.Devices {
			if cfg.Devices[i].Name == name {
				cfg.Devices[i].Spyder, found = spyder, true
			}
		}
		if !found {
			cfg.Devices = append(cfg.Devices, review.Device{Name: name, Spyder: spyder})
		}
	}
	if cfg.Checklists == nil {
		cfg.Checklists = map[string]string{}
	}
	for a, p := range defaultReviewChecklists {
		if cfg.Checklists[a] == "" {
			cfg.Checklists[a] = p
		}
	}
	if checklist != "" {
		abs, err := filepath.Abs(checklist)
		if err != nil {
			return cfg, err
		}
		cfg.Checklists = map[string]string{app: abs}
	}
	for a, p := range cfg.Checklists {
		if strings.HasPrefix(p, "~/") {
			if h, err := os.UserHomeDir(); err == nil {
				cfg.Checklists[a] = filepath.Join(h, p[2:])
			}
		}
	}
	return cfg, nil
}
