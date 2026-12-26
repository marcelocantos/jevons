// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

const (
	sampleSource = "sample"
	// samplePause is between a dismissal and what answers it, long enough to
	// see the card gone first.
	samplePause = 3 * time.Second
	sampleFor   = 10 * time.Minute
)

// noticeSample shows the owner, on their pads, what Dismiss does to each kind
// of notice (docs/design/notices.md, "Events and states"). It raises one of
// each and waits for them to be dismissed. The state then gets worse and
// shows again. The event is raised again and stays gone. The cards go when
// both have been seen, or after sampleFor.
func noticeSample(root string, out io.Writer, notify func(string, service.NoticeChange) error,
	ask func(string, service.WhyCommand) (service.WhyReport, error), sleep func(time.Duration), now func() time.Time) (err error) {
	run := strconv.FormatInt(now().UnixMilli(), 10) // this run's event is a new one
	state := func(level, body string) service.NoticeChange {
		return service.NoticeChange{Op: "raise", Source: sampleSource, Key: "state", Severity: "info", Kind: "state", Revision: level,
			Title: "Sample: a disk is " + level + " full", Body: "This is not a real disk. " + body}
	}
	event := service.NoticeChange{Op: "raise", Source: sampleSource, Key: "event", Severity: "info", Kind: "event", Revision: run,
		Title: "Sample: a backup finished", Body: "This is not a real backup. Dismiss this card. It is then raised again, and stays gone."}
	half := state("50%", "Dismiss this card. The disk then fills to 80%, and the card comes back.")
	more := state("80%", "The card came back because the level changed. Dismiss it: the same level is raised again, and it stays gone.")
	raise := func(n service.NoticeChange) error {
		if err := notify(root, n); err != nil {
			return fmt.Errorf("raising %q: %w", n.Title, err)
		}
		return nil
	}
	dismissed := func(n service.NoticeChange) (bool, error) {
		r, err := ask(root, service.WhyCommand{Topic: "notice:" + sampleSource + "/" + n.Key})
		return r.Dismissed, err
	}
	defer func() {
		for _, key := range []string{"state", "event"} {
			if e := notify(root, service.NoticeChange{Op: "clear", Source: sampleSource, Key: key}); err == nil {
				err = e
			}
		}
	}()
	// A state left by a run that was stopped would not start again at 50%.
	if err := notify(root, service.NoticeChange{Op: "clear", Source: sampleSource, Key: "state"}); err != nil {
		return err
	}
	for _, n := range []service.NoticeChange{half, event} {
		if err := raise(n); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "Two sample cards are on your pads. Dismiss each one.")
	// Each step waits for one card's dismissal, answers it, and says what
	// must be so afterwards.
	type step struct {
		waits, then service.NoticeChange
		stays       bool // then is the same occurrence, so the card stays gone
		said        string
	}
	steps := map[string][]step{
		"state": {{half, more, false, "The state changed to 80%: its card is back."}, {more, more, true, "80% was raised again: its card stayed gone."}},
		"event": {{event, event, true, "The event was raised again: its card stayed gone."}},
	}
	for end := now().Add(sampleFor); len(steps) > 0; sleep(time.Second) {
		if now().After(end) {
			return fmt.Errorf("stopped waiting after %s; the sample cards are cleared", sampleFor)
		}
		for _, key := range []string{"state", "event"} {
			if len(steps[key]) == 0 {
				continue
			}
			s := steps[key][0]
			gone, err := dismissed(s.waits)
			if err != nil {
				return err
			}
			if !gone {
				continue
			}
			sleep(samplePause)
			if err := raise(s.then); err != nil {
				return err
			}
			if gone, err = dismissed(s.then); err != nil {
				return err
			}
			if gone != s.stays {
				return fmt.Errorf("the %s card is wrong after %q was raised: dismissed is %v", key, s.then.Title, gone)
			}
			fmt.Fprintln(out, s.said)
			if steps[key] = steps[key][1:]; len(steps[key]) == 0 {
				delete(steps, key)
			}
		}
	}
	fmt.Fprintln(out, "Done.")
	return nil
}
