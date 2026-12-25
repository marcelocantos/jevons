// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// How often the conductor looks: at each attached app for taps, and at
// spyder for apps that came or went.
const (
	pollEvery     = 200 * time.Millisecond
	sessionsEvery = time.Second
	// An app that answers nothing for this long is away (in the background,
	// or behind system Settings); when it answers again the step is said
	// once more, in short form.
	awayAfter = 3 * time.Second
	// How often spyder's mute is lifted again on an app that dialled in, and
	// how long one try may take: an app in the background answers nothing.
	liftEvery = 2 * time.Second
	liftWait  = 2 * time.Second
)

// Conduct attends every device of the run until ctx ends: it shows each app
// its pill, acts on the pill's buttons, and keeps the checklist's ticks in
// step with the facts. A run has one conductor at a time: a second Conduct of
// the same open run, in this process or another, is refused.
func (c *Conductor) Conduct(ctx context.Context, link Link) error {
	// Resume has taken the lock already; a conductor that Start made takes
	// it here. Either way it is let go when Conduct returns.
	release := c.release
	c.release = nil
	if release == nil {
		var err error
		if release, err = c.store.lockRun(c.run.ID, c.run.App); err != nil {
			return err
		}
	}
	defer release()
	type attended struct {
		cancel context.CancelFunc
		done   chan struct{}
	}
	live := map[string]attended{}
	// Sessions that are not the review's to touch.
	left := map[string]bool{}
	var wg sync.WaitGroup
	defer func() {
		for _, a := range live {
			a.cancel()
		}
		wg.Wait()
	}()
	sessions := time.NewTicker(sessionsEvery)
	defer sessions.Stop()
	files := time.NewTicker(pollEvery)
	defer files.Stop()
	// Say at once whether a pill could be shown. Listing the apps proves
	// nothing: spyder lets anyone do that.
	if err := link.Ready(ctx); err != nil {
		c.logf("review: NO PILL CAN BE SHOWN: %v", err)
	} else {
		c.logf("review: spyder lets this conductor call apps; waiting for %s to connect (the pill is up when this log says so)", c.run.App)
	}
	lastErr := ""
	look := func() {
		found, err := link.Sessions(ctx, c.run.App)
		if err != nil {
			if err.Error() != lastErr && ctx.Err() == nil {
				lastErr = err.Error()
				c.logf("review: %v", err)
			}
			return
		}
		if lastErr != "" {
			lastErr = ""
			c.logf("review: spyder answers again")
		}
		seen := map[string]bool{}
		for _, s := range found {
			seen[s.ID] = true
			if left[s.ID] {
				continue
			}
			if a, ok := live[s.ID]; ok {
				select {
				case <-a.done:
					delete(live, s.ID) // it gave up; attend it afresh
				default:
					continue
				}
			}
			device := c.deviceFor(ctx, link, s)
			// Any call to an app that dialled in mutes it, so one from a
			// device that is not under review gets none at all.
			if s.DialIn && device == "" {
				left[s.ID] = true
				c.logf("review: app connected from %s, which is not one of the review's devices: left alone, no pill. Name it with \"tailnet\" or \"spyder\" in review.json and restart", s.Device)
				continue
			}
			actx, cancel := context.WithCancel(ctx)
			a := attended{cancel: cancel, done: make(chan struct{})}
			live[s.ID] = a
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer close(a.done)
				c.attend(actx, link, s, device)
			}()
		}
		for id, a := range live {
			if !seen[id] {
				a.cancel()
				delete(live, id)
			}
		}
		for id := range left {
			if !seen[id] {
				delete(left, id)
			}
		}
	}
	look()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sessions.C:
			look()
		case <-files.C:
			c.Sync()
		}
	}
}

// Reach says, for `jevons review status`, what stands between the run and a
// pill right now: whether spyder lets apps be called, and which of the
// review's devices has the app connected.
func (c *Conductor) Reach(ctx context.Context, link Link) string {
	var b strings.Builder
	if err := link.Ready(ctx); err != nil {
		fmt.Fprintf(&b, "NO PILL CAN BE SHOWN: %v\n", err)
	}
	found, err := link.Sessions(ctx, c.run.App)
	if err != nil {
		fmt.Fprintf(&b, "NO PILL CAN BE SHOWN: %v\n", err)
		return b.String()
	}
	if len(found) == 0 {
		b.WriteString("no app connected: open the development build on the device\n")
	}
	for _, s := range found {
		device := c.deviceFor(ctx, link, s)
		if device == "" {
			fmt.Fprintf(&b, "app connected from %s, which is not one of the review's devices: it gets no pill\n", s.Device)
			continue
		}
		st, err := link.State(ctx, s.ID)
		if s.DialIn {
			// Asking must not leave the game silent, answered or not.
			if merr := unmute(ctx, link, s); merr != nil && !noMuteControl(merr) {
				fmt.Fprintf(&b, "the game on %s may be silent: %v\n", device, merr)
			}
		}
		switch {
		case err != nil:
			fmt.Fprintf(&b, "app connected on %s, but it does not answer: %v\n", device, err)
		case st.Run != c.run.ID:
			fmt.Fprintf(&b, "app connected on %s, but it shows no pill for this run: is the conductor running?\n", device)
		default:
			fmt.Fprintf(&b, "app connected on %s, showing: %s\n", device, quoted(st.Pill))
		}
	}
	return b.String()
}

// unmute lifts the mute spyder puts on an app that dialled in when the
// first call reaches it.
func unmute(ctx context.Context, link Link, s AppSession) error {
	ctx, cancel := context.WithTimeout(ctx, liftWait)
	defer cancel()
	_, err := link.Call(ctx, s.ID, "audio_set_muted", map[string]any{"muted": false})
	return err
}

// noMuteControl says the app does not offer audio_set_muted. Spyder does not
// mute such an app, so there is nothing to lift.
func noMuteControl(err error) bool {
	return strings.Contains(err.Error(), "does not support")
}

// deviceFor is the configured device a session's app is on, or "". For an
// app that dialled in the answer rests on the configuration alone, so it
// does not change while the session lasts.
func (c *Conductor) deviceFor(ctx context.Context, link Link, s AppSession) string {
	id := s.Device
	// An app that connected by itself is on "tailnet:<node>.<tailnet>.ts.net".
	if node, ok := strings.CutPrefix(strings.ToLower(id), "tailnet:"); ok {
		node, _, _ = strings.Cut(node, ".")
		for _, d := range c.cfg.Devices {
			if d.Tailnet != "" && strings.ToLower(d.Tailnet) == node {
				return d.Name
			}
		}
	}
	// Spyder's device list holds no dial-in id ("tailnet:", "lan:",
	// "loopback"): only a configuration that names the id itself matches.
	names := []string{strings.ToLower(id)}
	if !s.DialIn {
		names = link.DeviceNames(ctx, id)
	}
	for _, d := range c.cfg.Devices {
		want := strings.ToLower(d.Spyder)
		if want == "" {
			continue
		}
		for _, n := range names {
			if n == want {
				return d.Name
			}
		}
	}
	return ""
}

// attend is one app's side of the run, until its session ends.
func (c *Conductor) attend(ctx context.Context, link Link, s AppSession, device string) {
	label := ""
	named := func() {
		label = device
		if label == "" {
			label = "an unlisted device (" + s.Device + ")"
		}
	}
	named()
	c.logf("review: %s attached (session %s)", label, s.ID)
	defer func() { c.logf("review: %s detached (session %s)", label, s.ID) }()
	// A device that is not a configured one may only be one spyder has not
	// finished listing (its devices not loaded when the app was first seen):
	// ask again, and attend it as the device it turns out to be.
	var lookedAt time.Time

	var (
		boot      string
		lastTap   uint64
		seq       uint64
		pending   *Show // what the app must be shown; nil once it has it
		speech    string
		quietFrom time.Time
		failing   string

		liftAt   time.Time // the last try at lifting spyder's mute
		noMute   bool      // the app has no mute to lift
		liftSaid bool      // that it cannot be lifted has been said
	)
	// Spyder mutes an app that dialled in when a call first reaches it, a
	// state read included, and the reviewer at the app must hear it. The mute
	// is lifted again and again, not once: one that spyder could not set at
	// the first call it sets at a later one.
	lift := func() {
		if !s.DialIn || noMute || time.Since(liftAt) < liftEvery {
			return
		}
		err := unmute(ctx, link, s)
		liftAt = time.Now()
		switch {
		case err == nil:
			liftSaid = false
		case ctx.Err() != nil:
		case noMuteControl(err):
			noMute = true
			c.logf("review: %s offers no audio_set_muted: its sound is left as it is", label)
		case !liftSaid:
			liftSaid = true
			c.logf("review: %s: the game may be silent: %v", label, err)
		}
	}
	// send shows the app one thing. A failure leaves it pending, so the
	// next pass tries again: the app is told by state, not by a message
	// that can be lost.
	send := func(show Show) {
		pending = &show
		var err error
		switch {
		case show.None:
			_, err = link.Call(ctx, s.ID, "review_state", map[string]any{"run": 0})
		case !show.Active:
			_, err = link.Call(ctx, s.ID, "review_state", map[string]any{"run": c.run.ID, "pill": show.Pill, "active": false})
		default:
			seq++
			_, err = link.Call(ctx, s.ID, "review_step", map[string]any{
				"run": c.run.ID, "seq": seq, "pill": show.Pill, "say": show.Say, "caption": show.Caption})
		}
		if err != nil {
			if ctx.Err() == nil && err.Error() != failing {
				failing = err.Error()
				c.logf("review: %s: %v", label, err)
			}
			return
		}
		failing = ""
		pending = nil
		switch {
		case show.None && device == "":
			c.logf("review: %s shows no pill: it is not one of the review's devices. Name it with \"tailnet\" or \"spyder\" in review.json", label)
		case show.None:
			c.logf("review: %s shows no pill: no step names it", label)
		case !show.Active:
			c.logf("review: %s pill: %s", label, show.Pill)
		default:
			step := ""
			if show.Step != "" {
				step = " r:" + show.Step
			}
			c.logf("review: %s says [%s%s]: %s", label, show.Pill, step, show.Say)
		}
	}

	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if device == "" && time.Since(lookedAt) >= sessionsEvery {
			lookedAt = time.Now()
			if d := c.deviceFor(ctx, link, s); d != "" {
				device = d
				named()
				c.logf("review: %s is %s", s.Device, label)
				boot = "" // met again, as the device it is
			}
		}
		st, err := link.State(ctx, s.ID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if quietFrom.IsZero() {
				quietFrom = time.Now()
			}
			if time.Since(quietFrom) >= awayAfter && failing == "" {
				failing = err.Error()
				c.logf("review: %s does not answer (in the background?): %v", label, err)
			}
			if strings.Contains(err.Error(), "no review slice") || strings.Contains(err.Error(), "no such session") ||
				strings.Contains(err.Error(), "stale session") {
				if err.Error() != failing {
					failing = err.Error()
					c.logf("review: %s: %v", label, err)
				}
				if !strings.Contains(err.Error(), "no review slice") {
					return // the session is gone; Conduct attends its successor
				}
			}
			// The read was a call whether or not it was answered. An app
			// that did not answer at all is tried once, and then when it does.
			if liftAt.IsZero() || !errors.Is(err, context.DeadlineExceeded) {
				lift()
			}
			continue
		}
		away := !quietFrom.IsZero() && time.Since(quietFrom) >= awayAfter
		quietFrom = time.Time{}
		if away {
			failing = ""
		}

		lift()

		if st.Boot != boot {
			// A process this conductor has not met. Taps from before are
			// not acted on: nobody was there to hear them.
			restarted := st.Run != c.run.ID
			boot, lastTap, speech = st.Boot, st.TapCount, ""
			send(c.Attach(device, restarted))
			continue
		}
		if pending != nil {
			send(*pending)
			continue
		}
		for _, t := range st.Taps {
			if t.N <= lastTap {
				continue
			}
			lastTap = t.N
			c.logf("review: %s tapped %s", label, quoted(t.Button))
			send(c.Tap(device, t.Button))
		}
		if st.TapCount > lastTap {
			lastTap = st.TapCount // older than the app keeps: gone
		}
		if away && pending == nil {
			if show, ok := c.Return(device); ok {
				c.logf("review: %s is back", label)
				send(show)
			}
		}
		if st.Speech != speech {
			speech = st.Speech
			switch st.Speech {
			case "finished":
				c.logf("review: %s spoke it to the end", label)
			case "failed":
				c.logf("review: %s cannot speak: %s (the caption stays up)", label, quoted(st.SpeechError))
			}
			if st.VolumeZero && (st.Speech == "speaking" || st.Speech == "finished") {
				c.logf("review: %s has its volume at zero (the caption stays up, the pill says so)", label)
			}
		}
	}
}
