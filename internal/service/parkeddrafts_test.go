// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const parkedDraftDDL = `CREATE TABLE parked_draft (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  about TEXT NOT NULL DEFAULT '',
  about_name TEXT NOT NULL DEFAULT '',
  parked_at INTEGER NOT NULL,
  gone INTEGER NOT NULL DEFAULT 0,
  updated INTEGER NOT NULL
);`

// A draft parked on one of the owner's devices is there on the other, with
// the card it was about. Bringing it back on either is a later row of the
// same id, which both then see, so it cannot be brought back twice. The
// words and the card are the first row's, whatever a later row says. The
// facts outlive a restart of the service. Nothing is sent to T3.
func TestAParkedDraftIsTheSameOnBothDevices(t *testing.T) {
	file := filepath.Join(t.TempDir(), "parked-drafts.json")
	shared, err := openParkedDrafts(file)
	if err != nil {
		t.Fatal(err)
	}
	type pad struct {
		l    *session
		chat *link
	}
	open := func(name string, shared *sharedParkedDrafts) pad {
		chat := clientLink(t, chatDDL, true)
		device := clientLink(t, deviceDDL+"\n"+parkedDraftDDL, false)
		return pad{
			l:    &session{chat: chat, device: device, parked: shared, user: &personal{dev: Device{ID: name}}},
			chat: clientLink(t, chatDDL, false),
		}
	}
	held := func(p pad) string {
		directSync(t, p.l.chat, p.chat)
		return strings.Join(p.chat.column(t, "SELECT id || ':' || text || ':' || about || ':' || gone || ':' || device_id FROM parked_draft_shared ORDER BY id"), ",")
	}
	share := func(p pad) {
		t.Helper()
		if _, err := p.l.takeParkedDrafts(); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	fold, pippa := open("fold", shared), open("pippa", shared)
	fold.l.device.write(t, "INSERT INTO parked_draft (id, thread_id, text, about, about_name, parked_at, gone, updated) VALUES ('p1', 'scratch', 'Half a thought', 'lunch', 'Lunch', "+itoa(now)+", 0, "+itoa(now)+")")
	share(fold)
	share(pippa)
	if got := held(pippa); got != "p1:Half a thought:lunch:0:fold" {
		t.Fatalf("pippa holds %s", got)
	}
	// Pippa brings it back: a later row of the same id, which the fold sees.
	pippa.l.device.write(t, "INSERT INTO parked_draft (id, thread_id, text, about, about_name, parked_at, gone, updated) VALUES ('p1', 'scratch', 'Half a thought', 'lunch', 'Lunch', "+itoa(now)+", 1, "+itoa(now+500)+")")
	share(pippa)
	share(fold)
	if got := held(fold); got != "p1:Half a thought:lunch:1:pippa" {
		t.Fatalf("the fold holds %s, want it gone", got)
	}
	// The fold, which had not heard, says it parked it still: an older row never brings it back.
	fold.l.device.write(t, "UPDATE parked_draft SET gone = 0, updated = "+itoa(now+100)+" WHERE id = 'p1'")
	share(fold)
	if got := held(fold); got != "p1:Half a thought:lunch:1:pippa" {
		t.Fatalf("an older row brought it back: %s", got)
	}
	// A row that changes the words is not taken: only whether it is gone changes.
	pippa.l.device.write(t, "UPDATE parked_draft SET text = 'Other words', gone = 0, updated = "+itoa(now+900)+" WHERE id = 'p1'")
	share(pippa)
	if got := held(pippa); got != "p1:Half a thought:lunch:0:pippa" {
		t.Fatalf("pippa holds %s", got)
	}
	again, err := openParkedDrafts(file)
	if err != nil {
		t.Fatal(err)
	}
	fresh := open("fold", again)
	share(fresh)
	if got := held(fresh); got != "p1:Half a thought:lunch:0:pippa" {
		t.Fatalf("after a restart the fold holds %s", got)
	}
}

// A draft that was brought back is forgotten after a week; one that was not
// stays as long as it is the owner's to bring back.
func TestParkedDraftsGoWhenTheirTimeIsPast(t *testing.T) {
	shared, err := openParkedDrafts("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour).UnixMilli()
	if _, err := shared.note("fold", map[string]parkedDraft{
		"back": {Thread: "t", Text: "a", ParkedAt: old, Gone: true, Updated: old},
		"kept": {Thread: "t", Text: "b", ParkedAt: old, Updated: old},
	}, now); err != nil {
		t.Fatal(err)
	}
	got, _ := shared.snapshot()
	if _, ok := got["back"]; ok {
		t.Fatal("a draft brought back more than a week ago is still kept")
	}
	if _, ok := got["kept"]; !ok {
		t.Fatal("a draft still parked after a week was dropped")
	}
}
