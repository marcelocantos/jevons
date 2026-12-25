// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A file made for a device after its revoke is never deleted again, so a route
// that reaches a conversation by a device id (from the configuration, a list
// read earlier, the registry) judges the device first (pairedChatPath).

// The location routes name the Fold by the configured id, with or without a
// session. Revoked, it gets no conversation file from them.
func TestLocationMasterMakesNoConversationForARevokedDevice(t *testing.T) {
	s, root := locationServer(t)
	if err := Revoke(root, "fold"); err != nil {
		t.Fatal(err)
	}
	err := s.locationMaster(func(*session) error {
		t.Error("the callback ran for a revoked device")
		return nil
	})
	if !errors.Is(err, errRevoked) {
		t.Errorf("err = %v, want errRevoked", err)
	}
	if exists(chatDatabasePath(root, "fold")) {
		t.Error("a revoked device's conversation was made by the location route")
	}
	// A device that was never paired is no different.
	s.config.LocationDevice = "nobody"
	if err := s.locationMaster(func(*session) error { return nil }); !errors.Is(err, errRevoked) {
		t.Errorf("err = %v, want errRevoked", err)
	}
	if exists(chatDatabasePath(root, "nobody")) {
		t.Error("an unpaired id's conversation was made by the location route")
	}
}

// The wake check reads the master of a device with no session, only if it is
// there. A revoke between its look at the file and its open deletes the file;
// the open must not leave a new one.
func TestReadDeviceChatLeavesNoFileWhenARevokeLandsBeforeTheOpen(t *testing.T) {
	s := recognitionServer(t)
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	dev, _, err := s.registry.redeem(code, "Lab")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.openPairedChatMaster(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	chat.close()
	if !exists(s.chatMasterPath(dev.ID)) {
		t.Fatal("no master to read")
	}
	wakeOpenHook = func() {
		if err := Revoke(s.registry.Root, dev.ID); err != nil {
			t.Error(err)
		}
	}
	defer func() { wakeOpenHook = nil }()
	read := false
	if s.readDeviceChat(dev, func(linkDB, *session) error { read = true; return nil }) {
		t.Error("a revoked device's master was read")
	}
	if read {
		t.Error("the read ran")
	}
	if exists(s.chatMasterPath(dev.ID)) {
		t.Error("the open made a revoked device's conversation again")
	}
}

// And with the file gone and the device revoked before the check at all.
func TestReadDeviceChatMakesNoFileForAnUnpairedDevice(t *testing.T) {
	s := recognitionServer(t)
	dev := Device{ID: "ghost", Chat: true}
	if s.readDeviceChat(dev, func(linkDB, *session) error { return nil }) {
		t.Error("an unpaired device's master was read")
	}
	if exists(s.chatMasterPath(dev.ID)) {
		t.Error("a file was made for an unpaired device")
	}
}

// Each way into a conversation file by device id, and only these, may name it:
// the registry's own path and removal, and the server's helpers. A new route
// gets a file for an unpaired or tombstoned id unless it uses them.
func TestAConversationFileIsNamedOnlyByTheHelpersThatJudgeTheDevice(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// registry.go: the path and the removal. server.go: the helpers and
	// newSession, which sessionFor has judged.
	allowed := map[string]bool{"registry.go": true, "server.go": true}
	naming := regexp.MustCompile(`\b(chatMasterPath|chatDatabasePath|openChatMaster)\(`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || allowed[f] {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := naming.FindString(string(src)); m != "" {
			t.Errorf("%s uses %s: use pairedChatPath or openPairedChatMaster, which refuse an unpaired or revoked device", f, m)
		}
	}
}
