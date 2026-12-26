// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A registry that cannot be read says nothing about a device. Registry.has
// used to answer false for it, and the callers that delete a conversation or
// tombstone a device on "not paired" acted on that. These tests make the
// registry unreadable (devices.json is not JSON) at the moment each caller
// judges, and require that nothing is deleted or tombstoned, then that the
// same caller acts once the registry reads again.

// quietServer is a server with no background watchers, so a test's sweep and
// its corrupted registry are the only things that run.
func quietServer(t *testing.T, root string) *Server {
	t.Helper()
	return &Server{registry: Registry{Root: root}, config: Config{Thread: "scratch"},
		sessions: map[string]*session{}, revokeNudge: make(chan struct{}, 1)}
}

// breakRegistry makes devices.json unreadable and returns what restores it.
func breakRegistry(t *testing.T, root string) (restore func()) {
	t.Helper()
	path := filepath.Join(root, "devices.json")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(path, good, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHasSaysAnUnreadableRegistryIsAnErrorNotNotPaired(t *testing.T) {
	root := revokeRoot(t)
	r := Registry{Root: root}
	dev, _ := pairForRevoke(t, r, "Mine")
	if paired, err := r.has(dev.ID); err != nil || !paired {
		t.Fatalf("a paired device: %v, %v", paired, err)
	}
	if paired, err := r.has("nobody"); err != nil || paired {
		t.Fatalf("an unpaired id: %v, %v", paired, err)
	}
	restore := breakRegistry(t, root)
	defer restore()
	paired, err := r.has(dev.ID)
	if !errors.Is(err, errRegistryUnread) || paired {
		t.Errorf("an unreadable registry: paired=%v err=%v, want errRegistryUnread", paired, err)
	}
}

// The sweep reads the paired list, finds a vouched device missing from it, and
// asks again under the lock. If that second read fails the device stays: no
// tombstone, no session closed, no file deleted. The next pass, with the
// registry readable, does all three.
func TestASweepThatCannotReadTheRegistryTombstonesAndDeletesNothing(t *testing.T) {
	root := revokeRoot(t)
	s := quietServer(t, root)
	gone, _ := pairForRevoke(t, s.registry, "Lost")
	pairForRevoke(t, s.registry, "Mine")
	s.vouched.Store(gone.ID, true)
	if err := Revoke(root, gone.ID); err != nil {
		t.Fatal(err)
	}
	// What a session of the device had written before the sweep.
	chatFiles := keepChat(t, root, gone.ID)
	settingsFile := deviceSettingsPath(root, gone.ID)
	if err := save(settingsFile, settings{}); err != nil {
		t.Fatal(err)
	}

	var restore func()
	s.sweepRevoked(func() { restore = breakRegistry(t, root) })
	if restore == nil {
		t.Fatal("the gap did not run")
	}
	if _, tomb := s.revoked.Load(gone.ID); tomb {
		t.Error("a device was tombstoned on a registry that could not be read")
	}
	if _, ok := s.vouched.Load(gone.ID); !ok {
		t.Error("a device lost its vouching on a registry that could not be read")
	}
	for _, f := range append(chatFiles, settingsFile) {
		if !exists(f) {
			t.Errorf("%s was deleted on a registry that could not be read", filepath.Base(f))
		}
	}
	if !s.sweepFailed.Load() {
		t.Error("the skipped pass was not recorded")
	}

	restore()
	s.dropRevoked()
	if _, tomb := s.revoked.Load(gone.ID); !tomb {
		t.Error("the next pass, with the registry readable, did not tombstone the revoked device")
	}
	for _, f := range append(chatFiles, settingsFile) {
		if exists(f) {
			t.Errorf("%s was left after a clean sweep", filepath.Base(f))
		}
	}
	if s.sweepFailed.Load() {
		t.Error("the recovery was not recorded")
	}
}

// A request in flight whose device authenticated: with the registry unreadable
// it is given neither a session nor a tombstone, and is told neither "gone"
// nor a session's answer: the caller gets the registry error (503).
func TestASessionIsNotJudgedRevokedOnAnUnreadableRegistry(t *testing.T) {
	root := revokeRoot(t)
	s := quietServer(t, root)
	dev, _ := pairForRevoke(t, s.registry, "Mine")
	s.vouched.Store(dev.ID, true)
	restore := breakRegistry(t, root)
	defer restore()

	if _, err := s.sessionFor(dev, false); !errors.Is(err, errRegistryUnread) || errors.Is(err, errRevoked) {
		t.Errorf("sessionFor = %v, want errRegistryUnread and not errRevoked", err)
	}
	if _, tomb := s.revoked.Load(dev.ID); tomb {
		t.Error("a device was tombstoned on a registry that could not be read")
	}
	if _, ok := s.vouched.Load(dev.ID); !ok {
		t.Error("a device lost its vouching on a registry that could not be read")
	}
	if revoked, err := s.deviceRevoked(dev.ID); revoked || !errors.Is(err, errRegistryUnread) {
		t.Errorf("deviceRevoked = %v, %v, want an error and not revoked", revoked, err)
	}
	if _, err := s.pairedChatPath(dev.ID); !errors.Is(err, errRegistryUnread) || errors.Is(err, errRevoked) {
		t.Errorf("pairedChatPath = %v, want errRegistryUnread and not errRevoked", err)
	}
	if exists(chatDatabasePath(root, dev.ID)) {
		t.Error("a conversation file was made")
	}
}

// The wake check's second look, after the open: with the device revoked and the
// file made again by the open the file is deleted, but not when the registry
// cannot be read at that look.
func TestReadDeviceChatDeletesNothingWhenTheRegistryCannotBeReadAfterTheOpen(t *testing.T) {
	root := revokeRoot(t)
	s := quietServer(t, root)
	dev, _ := pairForRevoke(t, s.registry, "Mine")
	chat, err := s.openPairedChatMaster(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	chat.close()
	master := s.chatMasterPath(dev.ID)
	if !exists(master) {
		t.Fatal("no master to read")
	}
	var restore func()
	wakeOpenHook = func() { restore = breakRegistry(t, root) }
	defer func() { wakeOpenHook = nil }()
	read := false
	if s.readDeviceChat(dev, func(linkDB, *session) error { read = true; return nil }) || read {
		t.Error("the master was read on a registry that could not be read")
	}
	if restore == nil {
		t.Fatal("the hook did not run")
	}
	restore()
	if !exists(master) {
		t.Error("the conversation was deleted on a registry that could not be read")
	}
}

// A revoke deletes the device's settings file as well as its conversation: it
// holds the device's push address.
func TestARevokeDeletesTheDevicesSettingsFile(t *testing.T) {
	for _, how := range []string{"Revoke", "Set"} {
		t.Run(how, func(t *testing.T) {
			root := revokeRoot(t)
			r := Registry{Root: root}
			gone, _ := pairForRevoke(t, r, "Lost")
			kept, _ := pairForRevoke(t, r, "Mine")
			for _, d := range []Device{gone, kept} {
				if err := save(deviceSettingsPath(root, d.ID), settings{}); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if how == "Revoke" {
				err = Revoke(root, gone.ID)
			} else {
				err = r.Set(gone.ID, "revoke")
			}
			if err != nil {
				t.Fatal(err)
			}
			if exists(deviceSettingsPath(root, gone.ID)) {
				t.Error("the revoked device's settings file (its push address) was kept")
			}
			if !exists(deviceSettingsPath(root, kept.ID)) {
				t.Error("another device's settings file was deleted")
			}
		})
	}
}

// retireWake rewrites a device's settings file. It never does for a device
// that is revoked, whether or not the service has tombstoned it yet, or whose
// pairing cannot be read.
func TestRetireWakeWritesNoFileForARevokedOrUnjudgedDevice(t *testing.T) {
	address := wakeAddress{Platform: "android", Token: "0123456789abcdef0123456789abcdef"}
	const at = 42
	setup := func(t *testing.T) (*Server, string, Device) {
		root := revokeRoot(t)
		s := quietServer(t, root)
		dev, _ := pairForRevoke(t, s.registry, "Mine")
		st := settings{}
		st.Push, st.PushAt = address, at
		if err := save(deviceSettingsPath(root, dev.ID), st); err != nil {
			t.Fatal(err)
		}
		return s, root, dev
	}
	pushOf := func(t *testing.T, root string, dev Device) (wakeAddress, bool) {
		var st settings
		if err := readPrivate(deviceSettingsPath(root, dev.ID), &st); err != nil {
			return wakeAddress{}, false
		}
		return st.Push, true
	}

	t.Run("a paired device is retired (the control)", func(t *testing.T) {
		s, root, dev := setup(t)
		s.retireWake(dev, address, at)
		if got, ok := pushOf(t, root, dev); !ok || got != (wakeAddress{}) {
			t.Errorf("the dead address was not retired: %v %v", got, ok)
		}
	})
	t.Run("a tombstoned device", func(t *testing.T) {
		s, root, dev := setup(t)
		s.revoked.Store(dev.ID, true)
		os.Remove(deviceSettingsPath(root, dev.ID))
		s.retireWake(dev, address, at)
		if _, ok := pushOf(t, root, dev); ok {
			t.Error("a tombstoned device's settings file was made again")
		}
	})
	t.Run("a device revoked from the command line and not yet swept", func(t *testing.T) {
		s, root, dev := setup(t)
		if err := Revoke(root, dev.ID); err != nil {
			t.Fatal(err)
		}
		if _, ok := pushOf(t, root, dev); ok {
			t.Fatal("the revoke left the settings file")
		}
		s.retireWake(dev, address, at)
		if _, ok := pushOf(t, root, dev); ok {
			t.Error("a revoked device's settings file was made again")
		}
	})
	t.Run("a registry that cannot be read", func(t *testing.T) {
		s, root, dev := setup(t)
		defer breakRegistry(t, root)()
		s.retireWake(dev, address, at)
		if got, ok := pushOf(t, root, dev); !ok || got != address {
			t.Errorf("the file was rewritten on a registry that could not be read: %v %v", got, ok)
		}
	})
}

// A devices.json that is not there while device files are is a registry that
// was lost, not a fresh install. It used to read as an empty registry, so the
// next sweep tombstoned every vouched device and deleted its conversation and
// settings. It is unread now: nothing is judged, tombstoned or deleted, and a
// request is answered 503.
func TestAMissingRegistryBesideDeviceFilesIsUnreadNotEmpty(t *testing.T) {
	for _, kind := range []string{"conversation", "settings"} {
		t.Run(kind, func(t *testing.T) {
			root := revokeRoot(t)
			s := quietServer(t, root)
			dev, _ := pairForRevoke(t, s.registry, "Mine")
			s.vouched.Store(dev.ID, true)
			files := keepChat(t, root, dev.ID)
			if err := save(deviceSettingsPath(root, dev.ID), settings{}); err != nil {
				t.Fatal(err)
			}
			files = append(files, deviceSettingsPath(root, dev.ID))
			if kind == "settings" {
				// Only the settings file remains beside the lost registry.
				for _, f := range files[:3] {
					os.Remove(f)
				}
				files = files[3:]
			}
			if err := os.Remove(filepath.Join(root, "devices.json")); err != nil {
				t.Fatal(err)
			}

			if _, err := s.registry.Devices(); !errors.Is(err, errRegistryUnread) {
				t.Errorf("Devices = %v, want errRegistryUnread", err)
			}
			if paired, err := s.registry.has(dev.ID); paired || !errors.Is(err, errRegistryUnread) {
				t.Errorf("has = %v, %v, want an error", paired, err)
			}
			if _, err := s.registry.Issue(); !errors.Is(err, errRegistryUnread) {
				t.Errorf("Issue = %v, want errRegistryUnread, not a registry made new beside the files", err)
			}
			s.dropRevoked()
			if _, tomb := s.revoked.Load(dev.ID); tomb {
				t.Error("a device was tombstoned because its registry was missing")
			}
			if _, ok := s.vouched.Load(dev.ID); !ok {
				t.Error("a device lost its vouching because its registry was missing")
			}
			for _, f := range files {
				if !exists(f) {
					t.Errorf("%s was deleted because the registry was missing", filepath.Base(f))
				}
			}
			if exists(filepath.Join(root, "devices.json")) {
				t.Error("a registry was written over the lost one")
			}
			if !s.sweepFailed.Load() {
				t.Error("the skipped pass was not recorded")
			}
		})
	}
}

// A fresh install has no registry and no device files: the registry is empty,
// and the first pairing makes it.
func TestAMissingRegistryWithNoDeviceFilesIsEmpty(t *testing.T) {
	root := revokeRoot(t)
	// Other files in the folder are not a device's.
	if err := os.WriteFile(filepath.Join(root, "topics.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Registry{Root: root}
	list, err := r.Devices()
	if err != nil || len(list) != 0 {
		t.Fatalf("Devices = %v, %v, want an empty list", list, err)
	}
	if paired, err := r.has("nobody"); paired || err != nil {
		t.Fatalf("has = %v, %v", paired, err)
	}
	dev, _ := pairForRevoke(t, r, "First")
	if paired, err := r.has(dev.ID); !paired || err != nil {
		t.Fatalf("after the first pairing: %v, %v", paired, err)
	}
}

// retireWake judges the device and writes its settings in one hold of the
// registry lock. A revoke that lands between the two (another process) used to
// have its deletion undone: the write made device-<digest>.json again.
func TestRetireWakeCannotRecreateTheFileOfADeviceRevokedBetweenJudgingAndWriting(t *testing.T) {
	address := wakeAddress{Platform: "android", Token: "0123456789abcdef0123456789abcdef"}
	const at = 42
	root := revokeRoot(t)
	s := quietServer(t, root)
	dev, _ := pairForRevoke(t, s.registry, "Mine")
	st := settings{}
	st.Push, st.PushAt = address, at
	path := deviceSettingsPath(root, dev.ID)
	if err := save(path, st); err != nil {
		t.Fatal(err)
	}
	revoked := make(chan error, 1)
	retireGap = func() {
		go func() { revoked <- Revoke(root, dev.ID) }()
		// Before the lock covered the write the revoke is done well inside
		// this; with it, the revoke waits for the write.
		select {
		case <-time.After(300 * time.Millisecond):
		case err := <-revoked:
			revoked <- err
		}
	}
	defer func() { retireGap = nil }()
	s.retireWake(dev, address, at)
	retireGap = nil
	select {
	case err := <-revoked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(patience):
		t.Fatal("the revoke never finished")
	}
	if exists(path) {
		t.Error("a revoke's deletion of the settings file was undone by a retire that judged the device before it")
	}
}

// The HTTP routes that judge a device. A registry that cannot be read is
// answered 503, wherever in a request it is found: the device is not told it is
// revoked, is not tombstoned, and may retry. A device whose pairing ended
// while its request was in flight is told 410, and must not.
func TestTheRoutesAnswer503ForAnUnreadableRegistryAnd410ForARevokedDevice(t *testing.T) {
	routes := []struct {
		name string
		do   func(s *Server, token string) int
	}{
		{"status", func(s *Server, token string) int {
			r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
			r.Header.Set(tokenHeader, token)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			return w.Code
		}},
		{"pipe", func(s *Server, token string) int {
			r := httptest.NewRequest(http.MethodPost, "/v1/pipe/sync", strings.NewReader(""))
			r.SetPathValue("kind", "sync")
			r.Header.Set(tokenHeader, token)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			return w.Code
		}},
		{"voice credential", func(s *Server, token string) int {
			r := httptest.NewRequest(http.MethodPost, "/v1/voice/credential", strings.NewReader(`{"kind":"recognition","session":"d1"}`))
			r.Header.Set(tokenHeader, token)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			return w.Code
		}},
	}
	open := func(t *testing.T) (*Server, string, Device, string) {
		root := revokeRoot(t)
		s, err := Open(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		dev, token := pairForRevoke(t, s.registry, "Mine")
		return s, root, dev, token
	}
	for _, route := range routes {
		t.Run(route.name+" with the registry unreadable before it is let in", func(t *testing.T) {
			s, root, dev, token := open(t)
			defer breakRegistry(t, root)()
			if got := route.do(s, token); got != http.StatusServiceUnavailable {
				t.Errorf("status %d, want 503", got)
			}
			if _, tomb := s.revoked.Load(dev.ID); tomb {
				t.Error("the device was tombstoned")
			}
		})
		if route.name == "status" {
			continue // it asks the registry once, to let the request in
		}
		t.Run(route.name+" with the registry unreadable after it is let in", func(t *testing.T) {
			s, root, dev, token := open(t)
			var restore func()
			pairedGap = func() { restore = breakRegistry(t, root) }
			defer func() { pairedGap = nil }()
			if got := route.do(s, token); got != http.StatusServiceUnavailable {
				t.Errorf("status %d, want 503", got)
			}
			pairedGap = nil
			if restore == nil {
				t.Fatal("the gap did not run")
			}
			restore()
			if _, tomb := s.revoked.Load(dev.ID); tomb {
				t.Error("the device was tombstoned on a registry that could not be read")
			}
			if _, ok := s.vouched.Load(dev.ID); !ok {
				t.Error("the device lost its vouching")
			}
		})
		t.Run(route.name+" for a device revoked after it is let in", func(t *testing.T) {
			s, root, dev, token := open(t)
			pairedGap = func() {
				if err := Revoke(root, dev.ID); err != nil {
					t.Error(err)
				}
			}
			defer func() { pairedGap = nil }()
			if got := route.do(s, token); got != http.StatusGone {
				t.Errorf("status %d, want 410", got)
			}
		})
		t.Run(route.name+" for a device tombstoned after it is let in", func(t *testing.T) {
			s, _, dev, token := open(t)
			pairedGap = func() { s.revoked.Store(dev.ID, true) }
			defer func() { pairedGap = nil }()
			if got := route.do(s, token); got != http.StatusGone {
				t.Errorf("status %d, want 410", got)
			}
		})
	}
}

// loggedCount counts the lines a test's captured log holds with a phrase in them.
type loggedCount struct{ *syncBuffer }

func (l loggedCount) count(substr string) int { return strings.Count(l.String(), substr) }

// An unreadable registry is met on every pass of the wake check, the topics'
// projection and the revoke sweep. Each says so once, and says when it reads
// again; a fault that lasts a day is not forty thousand lines.
func TestAPersistentRegistryFaultIsLoggedOnceAndOnRecovery(t *testing.T) {
	t.Run("the wake check", func(t *testing.T) {
		root := revokeRoot(t)
		s := quietServer(t, root)
		if _, err := s.registry.Issue(); err != nil { // a registry with no devices in it
			t.Fatal(err)
		}
		logged := captureLog(t)
		out := loggedCount{logged}
		restore := breakRegistry(t, root)
		for range 5 {
			s.checkWakes(t.Context(), time.Now())
		}
		if n := out.count("closed-app wake: devices unreadable"); n != 1 {
			t.Errorf("the fault was logged %d times over 5 passes, want once", n)
		}
		restore()
		for range 3 {
			s.checkWakes(t.Context(), time.Now())
		}
		if n := out.count("closed-app wake: devices read again"); n != 1 {
			t.Errorf("the recovery was logged %d times, want once", n)
		}
		restore = breakRegistry(t, root)
		defer restore()
		s.checkWakes(t.Context(), time.Now())
		if n := out.count("closed-app wake: devices unreadable"); n != 2 {
			t.Errorf("a new fault after the recovery was logged %d times in all, want 2", n)
		}
	})
	t.Run("the topics' projection", func(t *testing.T) {
		root := revokeRoot(t)
		logged := captureLog(t)
		out := loggedCount{logged}
		s, err := Open(root)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		// Join the startup watchers before the test drives the topic passes.
		s.stopTopics()
		s.watchers.Wait()
		pairForRevoke(t, s.registry, "Mine")
		restore := breakRegistry(t, root)
		// The projection's own passes, not the background cadence: each one
		// meets the fault, and only the first may say so.
		var pass topicPass
		for range 5 {
			s.maintainTopics(t.Context(), &pass)
		}
		if n := out.count("topics for absent pads:"); n != 1 {
			t.Errorf("the fault was logged %d times over many passes, want once:\n%s", n, logged.String())
		}
		restore()
		s.maintainTopics(t.Context(), &pass)
		if n := out.count("topics for absent pads: projected again"); n != 1 {
			t.Errorf("the recovery was logged %d times, want once", n)
		}
	})
	t.Run("the revoke sweep", func(t *testing.T) {
		root := revokeRoot(t)
		s := quietServer(t, root)
		pairForRevoke(t, s.registry, "Mine")
		logged := captureLog(t)
		out := loggedCount{logged}
		restore := breakRegistry(t, root)
		for range 5 {
			s.dropRevoked()
		}
		if n := out.count("revoke sweep skipped"); n != 1 {
			t.Errorf("the fault was logged %d times over 5 passes, want once", n)
		}
		restore()
		for range 3 {
			s.dropRevoked()
		}
		if n := out.count("revoke sweep: the device registry reads again"); n != 1 {
			t.Errorf("the recovery was logged %d times, want once", n)
		}
	})
}
