// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What stands where devices.json should, beside a device's file, is judged
// unread (a registry that was lost or damaged), never empty: an empty one has
// the sweep tombstone every device and delete its files. The one shape that is
// empty is a valid registry with nobody paired: that is the registry saying so.
func TestRegistryShapesBesideDeviceFiles(t *testing.T) {
	shapes := []struct {
		name   string
		make   func(t *testing.T, path string)
		unread bool
	}{
		{"missing", func(t *testing.T, path string) {}, true},
		{"directory", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"dangling symlink", func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(filepath.Dir(path), "nowhere.json"), path); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"symlink to a valid registry", func(t *testing.T, path string) {
			target := filepath.Join(filepath.Dir(path), "elsewhere.json")
			if err := os.WriteFile(target, []byte(`{"Paired":{}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"zero bytes", func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"readable by others", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"Paired":{}}`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"valid and empty", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(`{"Paired":{}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
	}
	for _, kind := range []string{"conversation", "settings"} {
		for _, shape := range shapes {
			t.Run(kind+"/"+shape.name, func(t *testing.T) {
				root := revokeRoot(t)
				r := Registry{Root: root}
				if kind == "conversation" {
					keepChat(t, root, "some-device")
				} else if err := save(deviceSettingsPath(root, "some-device"), settings{}); err != nil {
					t.Fatal(err)
				}
				shape.make(t, filepath.Join(root, "devices.json"))

				list, err := r.Devices()
				paired, hasErr := r.has("some-device")
				if shape.unread {
					if err == nil {
						t.Errorf("Devices = %v, nil: want an error", list)
					}
					if !errors.Is(hasErr, errRegistryUnread) || paired {
						t.Errorf("has = %v, %v: want errRegistryUnread", paired, hasErr)
					}
					return
				}
				if err != nil || len(list) != 0 {
					t.Errorf("Devices = %v, %v: want an empty list", list, err)
				}
				if hasErr != nil || paired {
					t.Errorf("has = %v, %v: want not paired, no error", paired, hasErr)
				}
			})
		}
	}
}

// The refusal names the files to look for and says to stop the service before
// touching them.
func TestTheLostRegistryRefusalNamesTheFilesAndSaysToStopTheService(t *testing.T) {
	for _, plant := range []func(t *testing.T, root string){
		func(t *testing.T, root string) { keepChat(t, root, "some-device") },
		func(t *testing.T, root string) {
			if err := save(deviceSettingsPath(root, "some-device"), settings{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		root := revokeRoot(t)
		plant(t, root)
		_, err := Registry{Root: root}.Devices()
		if !errors.Is(err, errRegistryUnread) {
			t.Fatalf("Devices = %v, want errRegistryUnread", err)
		}
		for _, want := range []string{"chat-*.db", "-wal", "-shm", "device-*.json", "stop the Jevons service", "restore devices.json"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal %q does not say %q", err, want)
			}
		}
	}
}

// A fault that lasts is logged in full once, then again every faultRepeat
// saying it is still there, and its recovery once.
func TestAFaultThatLastsIsLoggedAgainEveryTenMinutes(t *testing.T) {
	buf := captureLog(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	faultClock = func() time.Time { return now }
	t.Cleanup(func() { faultClock = time.Now })

	var f fault
	for range 5 {
		faultOnce(&f, "revoke sweep skipped: %v", "it is broken")
		now = now.Add(2 * time.Second)
	}
	if got := strings.Count(buf.String(), "revoke sweep skipped"); got != 1 {
		t.Fatalf("a fault met every two seconds was logged %d times in ten seconds:\n%s", got, buf)
	}
	now = now.Add(faultRepeat - 10*time.Second)
	faultOnce(&f, "revoke sweep skipped: %v", "it is broken")
	faultOnce(&f, "revoke sweep skipped: %v", "it is broken")
	if got := strings.Count(buf.String(), "revoke sweep skipped"); got != 2 || !strings.Contains(buf.String(), "still failing, for 10m0s") {
		t.Fatalf("after ten minutes it should be logged once more, saying for how long:\n%s", buf)
	}
	now = now.Add(faultRepeat)
	faultOnce(&f, "revoke sweep skipped: %v", "it is broken")
	if got := strings.Count(buf.String(), "revoke sweep skipped"); got != 3 || !strings.Contains(buf.String(), "still failing, for 20m") {
		t.Fatalf("after twenty it should be logged again:\n%s", buf)
	}
	faultCleared(&f, "it reads again")
	faultCleared(&f, "it reads again")
	if strings.Count(buf.String(), "it reads again") != 1 || f.Load() {
		t.Errorf("recovery should be logged once:\n%s", buf)
	}
	faultOnce(&f, "revoke sweep skipped: %v", "again")
	if got := strings.Count(buf.String(), "revoke sweep skipped"); got != 4 {
		t.Errorf("a new fault after recovery should be logged at once:\n%s", buf)
	}
}

// whilePaired tells the work's own failure from an unreadable registry, and
// does not run the work for a device that is not paired.
func TestWhilePairedSeparatesTheWorksFailureFromAnUnreadableRegistry(t *testing.T) {
	root := revokeRoot(t)
	r := Registry{Root: root}
	dev, _ := pairForRevoke(t, r, "Mine")

	boom := errors.New("the work failed")
	paired, err := r.whilePaired(dev.ID, func() error { return boom })
	if !paired || !errors.Is(err, errPairedWork) || !errors.Is(err, boom) || errors.Is(err, errRegistryUnread) {
		t.Errorf("a failing fn: paired=%v err=%v, want errPairedWork wrapping it and not errRegistryUnread", paired, err)
	}

	ran := false
	paired, err = r.whilePaired("nobody", func() error { ran = true; return nil })
	if paired || err != nil || ran {
		t.Errorf("an unpaired device: paired=%v err=%v ran=%v", paired, err, ran)
	}

	restore := breakRegistry(t, root)
	defer restore()
	paired, err = r.whilePaired(dev.ID, func() error { ran = true; return nil })
	if paired || !errors.Is(err, errRegistryUnread) || errors.Is(err, errPairedWork) || ran {
		t.Errorf("an unreadable registry: paired=%v err=%v ran=%v", paired, err, ran)
	}
}

func TestRegistryStatus(t *testing.T) {
	root := revokeRoot(t)
	r := Registry{Root: root}
	pairForRevoke(t, r, "Mine")
	if n, err := RegistryStatus(root); err != nil || n != 1 {
		t.Errorf("RegistryStatus = %d, %v, want 1 paired", n, err)
	}
	restore := breakRegistry(t, root)
	defer restore()
	if _, err := RegistryStatus(root); err == nil {
		t.Error("RegistryStatus of an unreadable registry returned no error")
	}
}
