// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A card that waits for the owner alerts. An approval raised on 2026-12-25
// reached the Fold's replica and lit nothing: no notification and no wake,
// because only asks and notices were counted.
func TestWaitingCardsAreAlertFacts(t *testing.T) {
	var table struct {
		Cards []struct {
			Name, ID, Purpose, Severity string
			Alerts                      bool
		}
	}
	raw, err := os.ReadFile("testdata/card-alerts.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cards) == 0 {
		t.Fatalf("card table: %v", err)
	}
	// What the service's own producers raise, as they raise it.
	items := stepUpTopics(
		[]stepUpRecord{{ID: "REAL", Status: "pending", At: 5}},
		[]stepUpWarning{{ID: "REALW", Name: "Fold", Key: "0123456789abcdef", At: 6}})
	maps.Copy(items, outboundTopics(outboundView{can: true,
		drafts:   []outboundDraft{{ID: "mreal", Status: "draft", At: 7}},
		contacts: []outboundContact{{ID: "creal", Status: "unverified", At: 8}},
	}))
	want := []string{"context:outbound/contact-creal", "context:outbound/mreal", "context:stepup/REAL", "context:stepup/key-REALW"}
	for _, c := range table.Cards {
		items[c.ID] = contextTopic{Title: c.Name, Purpose: c.Purpose, Severity: c.Severity, Raised: 9}
		if c.Alerts {
			want = append(want, c.ID)
		}
	}
	slices.Sort(want)

	l, err := NewLab("ABCDEFGH", true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.chat.db.Exec("DELETE FROM topic"); err != nil {
		t.Fatal(err)
	}
	for id, c := range items {
		if err := l.feed.replaceContext(id, false, map[string]contextTopic{id: c}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.projectTopics(); err != nil {
		t.Fatal(err)
	}
	got, err := alertFacts(l.chat.db, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	// The lab's own asks are not cards.
	ids := slices.DeleteFunc(slices.Sorted(maps.Keys(got)), func(id string) bool { return !strings.HasPrefix(id, "context:") })
	if !slices.Equal(ids, want) {
		t.Fatalf("cards that alert:\n got %q\nwant %q", ids, want)
	}
	// A card put away is not said again until it is back.
	if err := l.chat.db.Exec("UPDATE topic SET snoozed_until = ? WHERE id = 'context:stepup/REAL'", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if got, err = alertFacts(l.chat.db, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["context:stepup/REAL"]; ok {
		t.Fatal("a snoozed card still alerts")
	}
}
