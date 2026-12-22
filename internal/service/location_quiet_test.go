// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

// A topic is for what needs the owner's attention. A share that ends
// without trouble leaves no topic behind; each problem still does.
func TestLocationEndedTopicsOnlyForTrouble(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Minute).UnixMilli(), now.Add(time.Hour).UnixMilli()
	started := now.Add(-time.Hour).UnixMilli()
	stopped := now.Add(-30 * time.Minute).UnixMilli()
	base := locationFact{Device: "phone", Recipient: "Sam", StartedAt: started, Until: past, Minted: true}
	with := func(edit func(*locationFact)) locationFact {
		f := base
		edit(&f)
		return f
	}
	for _, tc := range []struct {
		name  string
		fact  locationFact
		badge string // "" means no topic at all
		text  string
	}{
		{"ran to its end", base, "", ""},
		{"owner stop confirmed", with(func(f *locationFact) { f.StoppedAt, f.StoppedBy, f.OffHost = stopped, "phone", true }), "", ""},
		{"stopped at its end", with(func(f *locationFact) { f.StoppedAt, f.OffHost = past, true }), "", ""},
		{"owner stop before it reached the host", with(func(f *locationFact) { f.StoppedAt, f.Minted = stopped, false }), "", ""},
		{"stop confirmed after the link was delivered", with(func(f *locationFact) {
			f.StoppedAt, f.OffHost, f.Signal = stopped, true, &signalDelivery{AttemptedAt: started, FinishedAt: started}
		}), "", ""},
		{"stop waiting for the server", with(func(f *locationFact) { f.StoppedAt, f.StoppedBy, f.Until = stopped, "phone", future }), "Stopping", "Waiting for the location server"},
		{"link could not be sent", with(func(f *locationFact) {
			f.StoppedAt, f.StoppedBy, f.Signal = stopped, stoppedUnsent, &signalDelivery{AttemptedAt: started, FinishedAt: started, Problem: "Signal is offline."}
		}), "Not shared", "Signal is offline."},
		{"signal problem on an early stop", with(func(f *locationFact) {
			f.StoppedAt, f.OffHost, f.Signal = stopped, true, &signalDelivery{AttemptedAt: started, Problem: "No route."}
		}), "Share ended", "Signal could not deliver the link. No route."},
		{"server ended it", with(func(f *locationFact) { f.StoppedAt, f.OffHost, f.StoppedBy, f.Cause = stopped, true, "phone", "gone" }), "Share ended", "server ended"},
		{"phone stopped publishing", with(func(f *locationFact) {
			f.StoppedAt, f.OffHost, f.StoppedBy, f.Cause = stopped, true, "phone", "interrupted"
		}), "Share ended", "interruption"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := openLocation("", "")
			if err != nil {
				t.Fatal(err)
			}
			defer store.close()
			store.mu.Lock()
			store.shares["share"] = tc.fact
			store.mu.Unlock()
			feed := &topicFeed{}
			if err := store.projectShares(feed); err != nil {
				t.Fatal(err)
			}
			if tc.badge == "" {
				if len(feed.state.Context) != 0 {
					t.Fatalf("an uneventful end left a topic: %+v", feed.state.Context)
				}
				return
			}
			c, ok := feed.state.Context["context:location/share/ended"]
			if len(feed.state.Context) != 1 || !ok || c.Badge != tc.badge || !strings.Contains(c.Summary, tc.text) || c.Action != "location:share" {
				t.Fatalf("want %q containing %q, got %+v", tc.badge, tc.text, feed.state.Context)
			}
		})
	}
}

// Topics already raised for a share that has since ended quietly go away:
// the Stopping topic clears on confirmation, and a stale "Share ended"
// topic left by an older build is removed by the next projection.
func TestLocationQuietEndClearsEarlierTopics(t *testing.T) {
	store, err := openLocation("", "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	now := time.Now()
	stopped := now.Add(-time.Minute).UnixMilli()
	f := locationFact{Device: "phone", Recipient: "Sam", StartedAt: now.Add(-time.Hour).UnixMilli(), Until: now.Add(time.Hour).UnixMilli(), Minted: true, StoppedAt: stopped, StoppedBy: "phone"}
	set := func(f locationFact) {
		store.mu.Lock()
		store.shares["share"] = f
		store.mu.Unlock()
	}
	feed := &topicFeed{}
	feed.state.Context = map[string]contextTopic{"context:location/old/ended": {Title: "Location sharing ended", Badge: "Share ended", Purpose: "result"}}
	set(f)
	if err := store.projectShares(feed); err != nil {
		t.Fatal(err)
	}
	if c := feed.state.Context["context:location/share/ended"]; c.Badge != "Stopping" || len(feed.state.Context) != 1 {
		t.Fatalf("want the stale topic gone and Stopping raised, got %+v", feed.state.Context)
	}
	f.OffHost = true
	set(f)
	if err := store.projectShares(feed); err != nil {
		t.Fatal(err)
	}
	if len(feed.state.Context) != 0 {
		t.Fatalf("confirmation did not clear the topic: %+v", feed.state.Context)
	}
}
