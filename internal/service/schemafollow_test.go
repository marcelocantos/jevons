// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"log"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceSchemaObservationFollowsAnUpgradeWithoutReadingDrafts(t *testing.T) {
	l := openServer(t).openFor(t, "scratch")
	l.mu.Lock()
	defer l.mu.Unlock()
	var out bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&out)

	path := filepath.Join(t.TempDir(), "device.db")
	pad, err := openLink(path, deviceDDL+"\nCREATE TABLE owner_message (pk INTEGER PRIMARY KEY, text TEXT);", true)
	if err != nil {
		t.Fatal(err)
	}
	directSync(t, pad, l.device)
	l.observeDeviceSchema()
	pad.close()

	pad, err = openLink(path, deviceDDL+`
		CREATE TABLE owner_message (pk INTEGER PRIMARY KEY, text TEXT, draft_no INTEGER);
		CREATE TABLE draft (pk INTEGER PRIMARY KEY, text TEXT);`, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pad.close()
	if err := pad.db.Exec("INSERT INTO draft VALUES(1,'private words')"); err != nil {
		t.Fatal(err)
	}
	directSync(t, pad, l.device)
	l.observeDeviceSchema()
	l.observeDeviceSchema()
	got := out.String()
	if strings.Count(got, "device scratch schema ") != 2 ||
		!strings.Contains(got, "draft=false owner_message.draft_no=false") ||
		!strings.Contains(got, "draft=true owner_message.draft_no=true") ||
		strings.Contains(got, "private words") {
		t.Fatalf("unexpected schema observations: %q", got)
	}
}

// A pad whose bundle declares a table of its own (host.device_schema) keeps
// syncing to the service, and the service sees the new table's rows as well
// as the ones it already read. A replica that refused a schema it was not
// built with, or tracked a fixed list of tables, stopped syncing when a
// table was added (2026-12-14).
func TestServiceFollowsAPadThatAddsATable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.db")
	pad, err := openLink(path, deviceDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	service, err := openLink(":memory:", deviceDDL, false)
	if err != nil {
		t.Fatal(err)
	}
	defer service.close()
	if err := pad.db.Exec("INSERT INTO pad_state(pad_id,key,value,at) VALUES('p','a','1',1)"); err != nil {
		t.Fatal(err)
	}
	directSync(t, pad, service)

	// The new bundle adds a table; the pad's master opens again over it.
	pad.close()
	pad, err = openLink(path, deviceDDL+"\nCREATE TABLE owner_message (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, text TEXT NOT NULL);", true)
	if err != nil {
		t.Fatal(err)
	}
	defer pad.close()
	if err := pad.db.Exec("INSERT INTO owner_message(id,text) VALUES('d-g-1','hello')"); err != nil {
		t.Fatal(err)
	}
	if err := pad.db.Exec("INSERT INTO pad_state(pad_id,key,value,at) VALUES('p','b','2',2)"); err != nil {
		t.Fatal(err)
	}
	directSync(t, pad, service)

	count := func(sql string) int {
		for r := range service.db.Rows(sql) {
			return int(r.Int64(0))
		}
		return -1
	}
	if got := count("SELECT count(*) FROM pad_state"); got != 2 {
		t.Fatalf("pad_state rows on the service = %d, want 2", got)
	}
	if got := count("SELECT count(*) FROM owner_message WHERE id='d-g-1'"); got != 1 {
		t.Fatalf("owner_message rows on the service = %d, want 1", got)
	}
}
