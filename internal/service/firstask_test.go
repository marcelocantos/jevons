package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// TestAPadsFirstAskMakesTheCapabilitiesWithoutDeadlock: a pad's first request
// can be the first to need the voice capabilities (the budget projection has
// not made them yet). Making them reads the month's usage from owner.db under
// the words lock; the session's remembered facts are written holding that
// same lock. Taking it twice hung the service (and every other session, by
// the server lock) until it was restarted.
func TestAPadsFirstAskMakesTheCapabilitiesWithoutDeadlock(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Soniox: "synthetic", Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	dev, _, err := s.registry.redeem(code, "Lab")
	if err != nil {
		t.Fatal(err)
	}
	// As if no one had made them yet (the projection may have, by now).
	s.voice.mu.Lock()
	s.voice.capsVersion, s.voice.capsShown = 0, ""
	s.voice.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := s.sessionFor(dev, false); err != nil {
			t.Error(err)
		}
	}()
	giveUp := time.NewTimer(patience)
	defer giveUp.Stop()
	select {
	case <-done:
	case <-giveUp.C:
		t.Fatal("a pad's first request never returned: the capabilities and the remembered facts took the same lock")
	}
}
