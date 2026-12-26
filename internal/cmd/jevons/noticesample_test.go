// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// The sample raises the state again at 80% only once its card was dismissed,
// raises the event again under the same revision, and clears both at the end.
func TestNoticeSample(t *testing.T) {
	now := time.Unix(1000, 0)
	up := map[string]string{} // key to the revision on the pad
	put := map[string]string{}
	var raised []string
	notify := func(_ string, n service.NoticeChange) error {
		if n.Op == "clear" {
			delete(up, n.Key)
			return nil
		}
		up[n.Key] = n.Revision
		raised = append(raised, n.Key+" "+n.Revision)
		return nil
	}
	ask := func(_ string, c service.WhyCommand) (service.WhyReport, error) {
		key := strings.TrimPrefix(c.Topic, "notice:sample/")
		return service.WhyReport{Dismissed: put[key] == up[key]}, nil
	}
	looks := 0
	sleep := func(d time.Duration) {
		now = now.Add(d)
		// The owner dismisses whatever is there every few looks.
		if looks++; looks%4 == 0 {
			for key, revision := range up {
				put[key] = revision
			}
		}
	}
	var out strings.Builder
	if err := noticeSample("", &out, notify, ask, sleep, func() time.Time { return now }); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	count := map[string]int{}
	for _, r := range raised {
		count[r]++
	}
	if count["state 50%"] != 1 || count["state 80%"] != 2 || count["event 1000000"] != 2 || len(up) != 0 {
		t.Fatalf("raised %v, still up %v", raised, up)
	}
	// Nobody dismisses anything: it ends and says so, and leaves no card.
	put, looks = map[string]string{}, -1<<30
	if err := noticeSample("", &out, notify, ask, func(d time.Duration) { now = now.Add(d) }, func() time.Time { return now }); err == nil || len(up) != 0 {
		t.Fatalf("%v, still up %v", err, up)
	}
}
