// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// bundleDeclineGrace is how long a pad may go on declining the interface
// being served before the owner is told. A start that runs out of time is
// tried again after a second, then two, then four (Android
// BundleFollow.retryDelay), so three minutes is eight tries: past any one
// slow moment, and well inside the time a new feature is expected on a pad.
const bundleDeclineGrace = 3 * time.Minute

// bundleWatch tells the owner about a pad that keeps declining the pad
// interface (the Luau bundle) being served.
//
// A pad that cannot start a published bundle stays on the one it has. That
// is right for one bad publish and wrong when nobody learns of it: on
// 2026-12-25 the Fold declined every bundle for an hour, each feature
// published that night missed the owner's main device, and the only record
// was a line in the service log (🎯T1550).
//
// The notice is a keyed fact, one for each device, raised and cleared here
// from what the device itself reports (bundleAccount). A pad that is only
// behind is not declining: it may be asleep, and takes the bundle when it
// wakes. Declining is a start that timed out or was refused, reported by the
// pad for the publish being served. The clock runs from the first such
// report until the pad is current, across later publishes it also declines.
type bundleWatch struct {
	mu     sync.Mutex
	pads   map[string]*bundleDecline
	now    func() time.Time
	after  func(time.Duration, func()) (stop func() bool)
	change func(NoticeChange) error
	// run starts a reconcile. The notice is written off the device's
	// exchange, which holds that session's locks, and the topics it changes
	// are then shared with every session.
	run func(func())
	// writing serialises the writes, so a raise and the clear after it land in order.
	writing sync.Mutex
}

type bundleDecline struct {
	since time.Time // zero: not declining
	last  bundleAccount
	name  string
	stop  func() bool
	// want is whether the notice should stand, raised whether it does as far
	// as this process knows, and settled whether that is known at all: after
	// a start a notice raised by the last process may still stand.
	want, raised, settled bool
}

func (s *Server) bundleWatch() *bundleWatch {
	s.bundlesOnce.Do(func() {
		s.bundles = &bundleWatch{
			pads: map[string]*bundleDecline{},
			now:  time.Now,
			after: func(d time.Duration, f func()) func() bool {
				return time.AfterFunc(d, f).Stop
			},
			change: s.changeNotice,
			run:    func(f func()) { go f() },
		}
	})
	return s.bundles
}

func bundleNoticeKey(device string) string { return "pad-interface-" + device }

// observe takes what a device's own rows say now. It is called at each of
// the device's exchanges, and the timer covers a pad that declined and then
// went quiet.
func (w *bundleWatch) observe(device, name string, a bundleAccount) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.pads[device]
	if d == nil {
		d = &bundleDecline{}
		w.pads[device] = d
	}
	d.name = name
	switch a.status() {
	case "current":
		d.since, d.want = time.Time{}, false
		if d.stop != nil {
			d.stop()
			d.stop = nil
		}
	case "timeout", "refused":
		d.last = a
		if d.since.IsZero() {
			d.since = w.now()
			d.stop = w.after(bundleDeclineGrace, func() { w.due(device) })
		}
		d.want = d.want || w.now().Sub(d.since) >= bundleDeclineGrace
	default:
		// Behind, held or unknown says nothing either way: a new publish is
		// behind for the moment before the pad tries it.
		return
	}
	w.settle(device, d)
}

// due is the timer's: the pad declined and has said nothing since.
func (w *bundleWatch) due(device string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if d := w.pads[device]; d != nil && !d.since.IsZero() && w.now().Sub(d.since) >= bundleDeclineGrace {
		d.want = true
		w.settle(device, d)
	}
}

// settle has the notice written when it does not match want. w.mu is held.
func (w *bundleWatch) settle(device string, d *bundleDecline) {
	if d.settled && d.raised == d.want {
		return
	}
	w.run(func() { w.write(device) })
}

func (w *bundleWatch) write(device string) {
	w.writing.Lock()
	defer w.writing.Unlock()
	w.mu.Lock()
	d := w.pads[device]
	if d == nil || (d.settled && d.raised == d.want) {
		w.mu.Unlock()
		return
	}
	want, standing := d.want, w.now().Sub(d.since).Round(time.Second)
	n := NoticeChange{Op: "clear", Source: "jevons", Key: bundleNoticeKey(device)}
	if want {
		// One state however many publishes it declines: it ends when the pad
		// takes one.
		n.Op, n.Severity, n.Kind, n.Revision = "raise", "warning", noticeState, "declined"
		n.Title, n.Body = bundleDeclineWords(d.name, d.last, standing)
	}
	known := d.settled
	w.mu.Unlock()
	if err := w.change(n); err != nil {
		log.Printf("device %s: the old-interface notice could not be changed (%s): %v", device, n.Op, err)
		return
	}
	switch {
	case want:
		log.Printf("device %s has declined the interface being served for %s: notice raised", device, standing)
	case known:
		log.Printf("device %s took the interface being served: notice cleared", device)
	}
	w.mu.Lock()
	d.raised, d.settled = want, true
	w.mu.Unlock()
}

func bundleDeclineWords(name string, a bundleAccount, standing time.Duration) (title, body string) {
	if name == "" {
		name = "A pad"
	}
	short := func(h string) string {
		if len(h) > 8 {
			return h[:8]
		}
		return h
	}
	why := "the new one was refused"
	switch {
	case a.Kind == "timeout" && a.Count > 1:
		why = fmt.Sprintf("the new one ran out of time while starting (%d tries)", a.Count)
	case a.Kind == "timeout":
		why = "the new one ran out of time while starting"
	case a.Module != "":
		line, _, _ := strings.Cut(a.Error, "\n")
		if len(line) > 200 {
			line = line[:200] + "…"
		}
		why = fmt.Sprintf("the new one failed in %s: %s", a.Module, line)
	}
	title = name + " is on an old pad interface"
	body = fmt.Sprintf("%s has not taken the pad interface being served for %d minutes: %s. It is running %s and the service has %s. "+
		"What was published since does not reach it. It tries again by itself, and at once when Jevons is opened on it.",
		name, int(standing.Minutes()), why, short(a.Running), short(a.Served))
	return title, body
}
