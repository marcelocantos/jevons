// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A session that was closed (its device revoked) may still be held by a
// request, a timer or a sharer that found it before the close. Close frees the
// sqlpipe handles; a call on one is a crash of the whole service. Every use of
// a session from outside it takes its lock and checks closed first.

// heldSession is a paired device's session the way a request in flight holds
// it: taken, and then its device revoked and its session dropped.
func heldSession(t *testing.T) (*Server, *session, Device) {
	t.Helper()
	root := revokeRoot(t)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	dev, token := pairForRevoke(t, s.registry, "Lost")
	r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	r.Header.Set(tokenHeader, token)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	l, err := s.sessionFor(dev, false)
	if err != nil {
		t.Fatal(err)
	}
	return s, l, dev
}

func pipeRequest(kind string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/pipe/"+kind, nil)
	r.SetPathValue("kind", kind)
	r.Header.Set(replicaHeader, "a-replica")
	r.Header.Set(tablesHeader, "pad_log,pad_state")
	return r
}

// The crash itself: authorized took the session, the revoke closed it, and the
// device exchange then reset a replica whose handle was freed.
func TestAHeldSessionOfARevokedDeviceAnswersGoneOnTheDevicePipe(t *testing.T) {
	s, l, dev := heldSession(t)
	if err := Revoke(s.registry.Root, dev.ID); err != nil {
		t.Fatal(err)
	}
	s.dropRevoked()
	w := httptest.NewRecorder()
	l.pipe(w, pipeRequest("sync"))
	if w.Code != http.StatusGone {
		t.Errorf("status %d, want 410", w.Code)
	}
}

// One test for each kind of pipe a session answers.
func TestAHeldSessionOfARevokedDeviceAnswersGoneOnEveryPipeKind(t *testing.T) {
	for _, kind := range []string{"sync", "chat", "device", "mic", "words", "nonsense"} {
		t.Run(kind, func(t *testing.T) {
			s, l, dev := heldSession(t)
			if err := Revoke(s.registry.Root, dev.ID); err != nil {
				t.Fatal(err)
			}
			s.dropRevoked()
			w := httptest.NewRecorder()
			l.pipe(w, pipeRequest(kind))
			if w.Code != http.StatusGone {
				t.Errorf("status %d, want 410", w.Code)
			}
			// The words pipe made a listen for a replica it had not heard of;
			// a closed session opens none (its Close had left none).
			l.audio.Lock()
			defer l.audio.Unlock()
			if l.listen != nil {
				t.Error("a closed session opened a listen")
			}
		})
	}
}

// A closed session still in the map (the window between a close and its
// removal) answers every kind the same.
func TestAClosedSessionStillInTheMapAnswersGone(t *testing.T) {
	_, l, _ := heldSession(t)
	l.Close()
	for _, kind := range []string{"sync", "mic", "words"} {
		w := httptest.NewRecorder()
		l.pipe(w, pipeRequest(kind))
		if w.Code != http.StatusGone {
			t.Errorf("%s: status %d, want 410", kind, w.Code)
		}
	}
}

// Close is safe to repeat, as Server.Close after dropRevoked would do were the
// session still in the map.
func TestCloseTwiceIsSafe(t *testing.T) {
	_, l, _ := heldSession(t)
	l.Close()
	l.Close()
}

// A sharer takes a snapshot of the sessions and then each one's lock: the
// session may be closed between. Every one of them is left alone.
func TestSharersSkipASessionClosedAfterTheirSnapshot(t *testing.T) {
	s, l, _ := heldSession(t)
	l.Close() // still in s.sessions, as in the window before dropRevoked removes it
	s.shareCars()
	s.shareCommandNotes()
	s.shareLocation()
	s.shareMachine(machineFacts{Machine: "m", Revision: 1})
	s.shareMacMic()
	s.shareOwnerWords()
	s.shareParkedDrafts()
	s.sharePictures()
	s.sharePlanUsage(planUsage{})
	s.sharePlay()
	s.wakePlay(l.deviceID())
	if err := s.sharePractice(); err != nil {
		t.Error(err)
	}
	s.shareReactions()
	s.shareLearnedTerms()
	s.shareRemembered()
	s.shareReplyImages()
	s.sharePairedDevices()
	s.shareSecretCards()
	s.wakeTerminal(l.deviceID())
	s.shareCar(carFacts{})
	s.shareTopicArt()
	s.shareTopicOrder()
	s.shareTopics()
	s.shareUsageTrend()
	s.projectVoiceBudget()
	if err := s.projectOfflineTopics(); err != nil {
		t.Error(err)
	}
}

// Each method a session answers from outside its own lock, on a closed one.
func TestTheOtherEntryPointsRefuseAClosedSession(t *testing.T) {
	_, l, _ := heldSession(t)
	l.Close()
	if busy, err := l.dictating(); busy || err != nil {
		t.Errorf("dictating: %v %v", busy, err)
	}
	w := httptest.NewRecorder()
	l.serveAttachment(w, httptest.NewRequest(http.MethodGet, "/v1/attachment?handle="+strings.Repeat("a", 64), nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("attachment: status %d", w.Code)
	}
	if !l.lockOpen(&l.mu) {
		// refused, and not left locked
		l.mu.Lock()
		l.mu.Unlock()
	} else {
		t.Error("lockOpen took a closed session's lock")
	}
	l.audio.Lock()
	l.audio.Unlock()
	// The writers a sharer calls hold the session lock and must not reach a
	// closed link either: its database answers an error, never a crash.
	l.mu.Lock()
	if err := l.writeReplyImages(); err != nil {
		t.Logf("writeReplyImages: %v", err)
	}
	if err := l.writePairedDevices(); err != nil {
		t.Logf("writePairedDevices: %v", err)
	}
	if err := l.takeRevokeRequests(time.Now()); err != nil {
		t.Logf("takeRevokeRequests: %v", err)
	}
	l.mu.Unlock()
	if _, err := l.chat.exchange(nil); err == nil {
		t.Error("a closed chat link took an exchange")
	}
	if _, err := l.device.exchange(nil); err == nil {
		t.Error("a closed device link took an exchange")
	}
	if err := l.chat.db.Exec("SELECT 1"); err == nil {
		t.Error("a closed chat database ran a statement")
	}
	if err := l.chat.dashboard(nil); err == nil {
		t.Error("a closed chat link ran a dashboard write")
	}
}

// The words pipe is on a lock of its own (audio): Close took it too, so a
// words request cannot make a listen after it.
func TestAWordsRequestAfterCloseMakesNoListen(t *testing.T) {
	_, l, _ := heldSession(t)
	l.Close()
	w := httptest.NewRecorder()
	l.pipe(w, pipeRequest("words"))
	if w.Code != http.StatusGone {
		t.Errorf("status %d", w.Code)
	}
	l.audio.Lock()
	defer l.audio.Unlock()
	if l.listen != nil {
		t.Error("a listen was opened on a closed session")
	}
}

// Nothing reaches every session, or one by device, except through the helpers
// that take the lock and check closed: this holds the next sharer to that.
func TestSessionsAreOnlyReachedThroughTheLockingHelpers(t *testing.T) {
	allowed := map[string][]string{
		// The snapshot itself, and the helpers built on it.
		"usagetrend.go": {"openSessions"},
		// Looked up under s.mu, then locked and checked by the caller.
		"applets.go": {"openSessions"},
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// Files that range over the map: the snapshot, the revoke and shutdown
	// that close sessions under s.mu, the pad-name lookup (reads l.user, which
	// never changes), and the deployment check whose dictating() checks closed.
	rangeAllowed := map[string]bool{"usagetrend.go": true, "revoke.go": true, "server.go": true, "appletruns.go": true, "dictationtime.go": true}
	// A lookup by device id is a bare pointer to a session that may have been
	// closed: only the helpers (usagetrend.go: sessionOf, hasSession), the
	// session maker (server.go: sessionFor reads and stores) and the revoke
	// sweep (revoke.go, under s.mu, which closes what it takes) do it.
	lookupAllowed := map[string]int{"usagetrend.go": 2, "server.go": 2, "revoke.go": 1}
	byID := regexp.MustCompile(`\.sessions\[`)
	snapshot := regexp.MustCompile(`openSessions\(\)`)
	rangeAll := regexp.MustCompile(`range s\.sessions\b`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := string(src)
		if n := len(snapshot.FindAllString(text, -1)); n > 0 && allowed[f] == nil {
			t.Errorf("%s uses openSessions() (%d times): use eachOpenSession, which takes the lock and skips a closed session", f, n)
		}
		if rangeAll.MatchString(text) && !rangeAllowed[f] {
			t.Errorf("%s ranges over s.sessions: use eachOpenSession", f)
		}
		if n := len(byID.FindAllString(text, -1)); n != lookupAllowed[f] {
			t.Errorf("%s looks up s.sessions[id] %d times, only %d allowed: use sessionOf (open or nil) or hasSession (under s.mu)", f, n, lookupAllowed[f])
		}
	}
}

// closed is written with all three locks held, so a reader of any one of them
// sees it without a race: the mic and words pipes hold only audio. Run with
// -race: Close writing closed before it took audio raced these readers.
func TestCloseDoesNotRaceTheAudioPipes(t *testing.T) {
	for _, kind := range []string{"mic", "words"} {
		t.Run(kind, func(t *testing.T) {
			_, l, _ := heldSession(t)
			started := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				close(started)
				for range 500 {
					l.pipe(httptest.NewRecorder(), pipeRequest(kind))
				}
			}()
			<-started
			l.Close()
			<-done
		})
	}
}

// sessionOf gives the open session of a device, none for a closed one still in
// the map, and waits for no session lock (the voice paths use it).
func TestSessionOfGivesNoClosedSession(t *testing.T) {
	s, l, dev := heldSession(t)
	l.mu.Lock() // held: a lookup must not wait on it
	got := s.sessionOf(dev.ID)
	l.mu.Unlock()
	if got != l {
		t.Errorf("an open session was not found: %v", got)
	}
	l.Close() // still in s.sessions
	if s.sessionOf(dev.ID) != nil {
		t.Error("a closed session was given")
	}
	if s.sessionOf("nobody") != nil {
		t.Error("a session was given for a device with none")
	}
}
