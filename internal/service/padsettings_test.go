// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// What a device's Settings holds is read from the service's own files: the
// device need not be there, nor its screen open. A setting with no row is
// shown at its default, with whose it is; the service says in the device's
// chat database that it has them; and what every device shares is kept too.
// A key the device enrolled is told as enrolled and never copied.
func TestAPadsSettingsAreReadWhileItIsAway(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	pad := pairPad(t, &f, "Fold")
	root := f.server.registry.Root
	now := time.Now().UnixMilli()
	pad.dev.write(t, `INSERT INTO setting_known(name,scope,section,title,fallback,at) VALUES
		('left_handed','device','Layout','Left-handed','false',?1),
		('jevonsVoicePause','global','Voice','Pause that sends','3',?1)`, now)
	pad.dev.write(t, "INSERT INTO setting(name,value,at) VALUES('left_handed','true',?)", now)
	pad.dev.write(t, "INSERT INTO setting(name,value,at) VALUES('older_bundles_own','\"x\"',?)", now-5)
	pad.dev.write(t, "INSERT INTO ears(pk,listening,at) VALUES(1,0,?)", now)
	pad.dev.write(t, `INSERT INTO pad_state(pad_id,key,value,at) VALUES('p','step_up_key','{"public":"NOT-TO-BE-COPIED"}',?)`, now)
	pad.both()

	got, err := PadSettingsOf(root, "fold")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]PadSetting{}
	for _, s := range got.Settings {
		by[s.Name] = s
	}
	if s := by["left_handed"]; !s.Set || string(s.Value) != "true" || s.Scope != "device" || s.At != now || string(s.Default) != "false" {
		t.Errorf("left_handed is read as %+v", s)
	}
	if s := by["jevonsVoicePause"]; s.Set || string(s.Value) != "3" || s.Scope != "global" {
		t.Errorf("a setting with no row is read as %+v, want its default", s)
	}
	if s := by["older_bundles_own"]; !s.Set || s.Scope != "" {
		t.Errorf("a row the bundle does not list is read as %+v", s)
	}
	if !got.Listed || got.Latest != now || got.Device != pad.id {
		t.Errorf("read as listed=%v latest=%d device=%s", got.Listed, got.Latest, got.Device)
	}
	if string(got.Facts["fingerprint_key_enrolled"]) != "true" {
		t.Errorf("the enrolled key is told as %s", got.Facts["fingerprint_key_enrolled"])
	}
	raw, err := os.ReadFile(padSettingsPath(root, pad.id))
	if err != nil || bytes.Contains(raw, []byte("NOT-TO-BE-COPIED")) {
		t.Fatalf("the settings file holds the device's key, or cannot be read: %v", err)
	}
	var said bytes.Buffer
	got.Print(&said)
	for _, want := range []string{"Left-handed", "true", "Pause that sends", "default", "ears", `"listening":0`} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("the printed settings lack %q:\n%s", want, said.String())
		}
	}
	// The service says it has them, in the device's own chat database.
	pad.check("SELECT latest_at || ':' || settings FROM setting_received", fmt.Sprintf("%d:2", now))
	if _, err := PadSettingsOf(root, "nobody"); err == nil || !strings.Contains(err.Error(), `"Fold"`) {
		t.Errorf("an unknown device is answered with %v, want the paired names", err)
	}

	// A change on the device is the next reading, with no screen involved,
	// and a global one is the service's for every device.
	pad.dev.write(t, "UPDATE setting SET value='false', at=? WHERE name='left_handed'", now+5)
	pad.dev.write(t, "INSERT INTO setting(name,value,at) VALUES('jevonsVoicePause','6',?)", now+6)
	pad.both()
	got, err = PadSettingsOf(root, pad.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range got.Settings {
		if s.Name == "left_handed" && string(s.Value) != "false" {
			t.Errorf("the change is read as %s", s.Value)
		}
	}
	pad.check("SELECT latest_at || ':' || settings FROM setting_received", fmt.Sprintf("%d:3", now+6))
	global, err := GlobalSettingsOf(root)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range global.Settings {
		found = found || (s.Name == "jevonsVoicePause" && string(s.Value) == "6" && s.Key == "pause")
	}
	if !found {
		t.Errorf("the shared settings are %+v, want the pause of 6", global.Settings)
	}

	// A pad whose bundle does not list its settings is read for what it wrote.
	old := pairPad(t, &f, "Old")
	old.dev.write(t, "DROP TABLE setting_known")
	old.dev.write(t, "INSERT INTO setting(name,value,at) VALUES('left_handed','true',?)", now)
	old.both()
	was, err := PadSettingsOf(root, "Old")
	if err != nil || was.Listed || len(was.Settings) != 1 {
		t.Errorf("an older pad is read as %+v (%v)", was, err)
	}
	// A revoked device's settings go with its other files.
	removeDeviceFiles(root, pad.id)
	if _, err := os.Stat(padSettingsPath(root, pad.id)); !os.IsNotExist(err) {
		t.Errorf("a revoked device's settings file is still there: %v", err)
	}
}
