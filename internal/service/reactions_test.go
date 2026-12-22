// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strings"
	"testing"
)

const reactionDDL = `CREATE TABLE reaction (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  emoji TEXT NOT NULL,
  at INTEGER NOT NULL
);`
const emojiUseDDL = `CREATE TABLE emoji_use (
  pk INTEGER PRIMARY KEY,
  emoji TEXT NOT NULL UNIQUE,
  used_at INTEGER NOT NULL
);`

// The owner's two devices are two views of one conversation: an emoji put
// on a message on either shows on both, a later empty emoji takes it off,
// and the recent emoji follow the same rule. The facts outlive a restart
// of the service while a device is away. Nothing is sent to T3.
func TestReactionsAreSharedByTheOwnersDevices(t *testing.T) {
	file := filepath.Join(t.TempDir(), "reactions.json")
	shared, err := openReactions(file)
	if err != nil {
		t.Fatal(err)
	}
	type pad struct {
		l    *session
		chat *link
	}
	open := func(name string, shared *sharedReactions) pad {
		chat := clientLink(t, chatDDL, true)
		device := clientLink(t, deviceDDL+"\n"+reactionDDL+"\n"+emojiUseDDL, false)
		return pad{
			l:    &session{chat: chat, device: device, reactions: shared, user: &personal{dev: Device{ID: name}}},
			chat: clientLink(t, chatDDL, false),
		}
	}
	held := func(p pad) (string, string) {
		directSync(t, p.l.chat, p.chat)
		marks := strings.Join(p.chat.column(t, "SELECT message_id || ':' || emoji || ':' || device_id FROM message_reaction ORDER BY message_id"), ",")
		recent := strings.Join(p.chat.column(t, "SELECT emoji || ':' || device_id FROM emoji_choice ORDER BY used_at DESC"), ",")
		return marks, recent
	}
	share := func(p pad) {
		t.Helper()
		if _, err := p.l.takeReactions(); err != nil {
			t.Fatal(err)
		}
	}
	fold, pippa := open("fold", shared), open("pippa", shared)
	fold.l.device.write(t, "INSERT INTO reaction (message_id, emoji, at) VALUES ('i1', '👍', 100)")
	fold.l.device.write(t, "INSERT INTO emoji_use (emoji, used_at) VALUES ('👍', 100), ('😂', 80)")
	share(fold)
	share(pippa)
	if marks, recent := held(pippa); marks != "i1:👍:fold" || recent != "👍:fold,😂:fold" {
		t.Fatalf("pippa holds %s recent %s", marks, recent)
	}
	// An older stamp from Pippa does not replace the Fold's emoji.
	pippa.l.device.write(t, "INSERT INTO reaction (message_id, emoji, at) VALUES ('i1', '😂', 50)")
	share(pippa)
	if marks, _ := held(fold); marks != "i1:👍:fold" {
		t.Fatalf("an older emoji replaced the fold's: %s", marks)
	}
	// The same emoji later, empty, is the owner taking it off. It wins.
	fold.l.device.write(t, "UPDATE reaction SET emoji = '', at = 300 WHERE message_id = 'i1'")
	share(fold)
	share(pippa)
	if marks, _ := held(pippa); marks != "i1::fold" {
		t.Fatalf("pippa holds %s, want the reaction taken off", marks)
	}
	// Pippa puts a different emoji on, later. Both show it, and it leads.
	pippa.l.device.write(t, "UPDATE reaction SET emoji = '😂', at = 400 WHERE message_id = 'i1'")
	pippa.l.device.write(t, "INSERT INTO emoji_use (emoji, used_at) VALUES ('😂', 400) ON CONFLICT(emoji) DO UPDATE SET used_at = excluded.used_at")
	share(pippa)
	share(fold)
	if marks, recent := held(fold); marks != "i1:😂:pippa" || recent != "😂:pippa,👍:fold" {
		t.Fatalf("the fold holds %s recent %s", marks, recent)
	}
	again, err := openReactions(file)
	if err != nil {
		t.Fatal(err)
	}
	fresh := open("fold", again)
	share(fresh)
	if marks, recent := held(fresh); marks != "i1:😂:pippa" || recent != "😂:pippa,👍:fold" {
		t.Fatalf("after a restart the fold holds %s recent %s", marks, recent)
	}
}
