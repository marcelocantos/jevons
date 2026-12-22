// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The service starts again: what became of each message is read from every
// pairing's chat master, and one it cannot read hides nothing else.
func TestLandingsAreReadWhenTheServiceStarts(t *testing.T) {
	root := t.TempDir()
	db, err := sqlpipe.OpenDatabase(filepath.Join(root, "chat-old.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(chatDDL); err != nil {
		t.Fatal(err)
	}
	for pk, row := range [][3]string{{"landed", "t3-1", ""}, {"refused", "", "archived"}, {"trying", "", ""}} {
		if err := db.Exec("INSERT INTO landing (pk, owner_message, t3_message_id, landed_at, refused) VALUES (?, ?, ?, 5, ?)", pk+1, row[0], row[1], row[2]); err != nil {
			t.Fatal(err)
		}
	}
	(&link{db: db}).close()
	if err := os.WriteFile(filepath.Join(root, "chat-broken.db"), []byte("this is not a database, whatever its name says"), 0o600); err != nil {
		t.Fatal(err)
	}

	all, err := openLandings(root)
	if err != nil {
		t.Fatal(err)
	}
	if all.known["landed"] != (landing{T3: "t3-1", At: 5}) || all.known["refused"].Refused != "archived" || len(all.known) != 2 {
		t.Fatal(all.known)
	}
}

func TestAMessageIsSentByOnePairingAtATime(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "Fold")
	release := parkedExchange(t, f, "park send", func() { a.say("same", "One.", "") })
	done := make(chan struct{})
	go func() { defer close(done); b.say("same", "One.", "") }()
	release()
	<-done
	if f.landed.Load() != 1 || f.attempts.Load() != 1 {
		t.Fatal("concurrent replay")
	}
	b.check("SELECT t3_message_id!='' FROM landing WHERE owner_message='same'", "1")
}
