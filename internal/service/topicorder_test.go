// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strings"
	"testing"
)

const topicSelectionDDL = `CREATE TABLE topic_selection (pk INTEGER PRIMARY KEY, topic_id TEXT NOT NULL UNIQUE, selected_at INTEGER NOT NULL);`

// The owner's two devices are two views of one conversation: a topic chosen
// on either moves to the front on both, and the order outlives a restart of
// the service while a device is away.
func TestTopicOrderIsSharedByTheOwnersDevices(t *testing.T) {
	file := filepath.Join(t.TempDir(), "topic-order.json")
	order, err := openTopicOrder(file)
	if err != nil {
		t.Fatal(err)
	}
	type pad struct {
		l    *session
		chat *link // the pad's replica of its chat database
	}
	open := func(name string, order *topicOrder) pad {
		chat := clientLink(t, chatDDL, true)
		device := clientLink(t, deviceDDL+"\n"+topicSelectionDDL, false)
		return pad{l: &session{chat: chat, device: device, order: order, user: &personal{dev: Device{ID: name}}}, chat: clientLink(t, chatDDL, false)}
	}
	held := func(p pad) string {
		directSync(t, p.l.chat, p.chat)
		return strings.Join(p.chat.column(t, "SELECT topic_id || ':' || device_id FROM topic_choice ORDER BY selected_at DESC"), ",")
	}
	share := func(p pad) {
		t.Helper()
		if _, err := p.l.takeTopicChoices(); err != nil {
			t.Fatal(err)
		}
	}
	fold, pippa := open("fold", order), open("pippa", order)
	fold.l.device.write(t, "INSERT INTO topic_selection (topic_id, selected_at) VALUES ('walk', 100), ('lunch', 200)")
	share(fold)
	share(pippa)
	if got := held(pippa); got != "lunch:fold,walk:fold" {
		t.Fatalf("pippa holds %s", got)
	}
	// Pippa chooses walk later: both put it first.
	pippa.l.device.write(t, "INSERT INTO topic_selection (topic_id, selected_at) VALUES ('walk', 300)")
	share(pippa)
	share(fold)
	if got := held(fold); got != "walk:pippa,lunch:fold" {
		t.Fatalf("the fold holds %s", got)
	}
	// A choice is placed by when it was made: lunch chosen again on the fold,
	// but before Pippa chose walk, stays behind walk.
	fold.l.device.write(t, "UPDATE topic_selection SET selected_at = 250 WHERE topic_id = 'lunch'")
	share(fold)
	if got := held(fold); got != "walk:pippa,lunch:fold" {
		t.Fatalf("the fold holds %s", got)
	}
	// The service restarts; Pippa is away. The fold's new session still
	// gets Pippa's choice.
	again, err := openTopicOrder(file)
	if err != nil {
		t.Fatal(err)
	}
	fresh := open("fold", again)
	share(fresh)
	if got := held(fresh); got != "walk:pippa,lunch:fold" {
		t.Fatalf("after a restart the fold holds %s", got)
	}
}
