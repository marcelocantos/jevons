// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (p topicPad) say(id, text, replaces string) {
	p.dev.write(p.t, "INSERT INTO owner_message(id,thread_id,text,written_at,resends) VALUES(?,'scratch',?,?,NULLIF(?,''))", id, text, time.Now().UnixMilli(), replaces)
	p.both()
}

// given up is a message past the age it goes out by itself, as an exchange
// then leaves it: unconfirmed, with Send again its owner's choice.
func givenUp(t *testing.T, s *Server, id string) {
	t.Helper()
	if err := s.words.db.Exec("UPDATE owner_words SET accepted_at=accepted_at-?, refused=?, trying_since=0 WHERE id=?",
		(deliverWithin + time.Hour).Milliseconds(), unconfirmedMessage, id); err != nil {
		t.Fatal(err)
	}
	s.words.mu.Lock()
	s.words.version++
	s.words.mu.Unlock()
}

func TestLostSubmissionAcrossPairings(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a := pairPad(t, &f, "Fold")
	f.mode.Store("lost")
	a.say("one", "Once.", "")
	f.thread.pairAgain(124)
	f.mode.Store("up")
	b := pairPad(t, &f, "Fold")
	b.say("one", "Once.", "")
	if f.landed.Load() != 1 || f.attempts.Load() != 1 {
		t.Fatalf("landed %d, attempts %d", f.landed.Load(), f.attempts.Load())
	}
	b.check("SELECT t3_message_id!='' FROM landing WHERE owner_message='one'", "1")
	b.check("SELECT t3_message_id!='' FROM owner_words WHERE id='one'", "1")
}

func TestTwoReplacementsOneOriginal(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	f.mode.Store("refuse")
	a.say("original", "Once.", "")
	f.mode.Store("up")
	done := make(chan struct{})
	go func() { defer close(done); a.say("a", "Once.", "original") }()
	b.say("b", "Once.", "original")
	<-done
	if f.landed.Load() != 1 {
		t.Fatalf("%d copies reached T3", f.landed.Load())
	}
	a.both()
	a.check("SELECT count(*) FROM owner_words WHERE replaced=0 AND t3_message_id!=''", "1")
	b.both()
	a.check("SELECT t3_message_id!='' AND refused='' FROM landing WHERE owner_message='a'", "1")
	b.check("SELECT t3_message_id!='' AND refused='' FROM landing WHERE owner_message='b'", "1")
}

func TestWithdrawnEditRowAcrossRestart(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	p := pairPad(t, &f, "Fold")
	p.say("before", "By the river.", "")
	of := p.chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='before'")
	<-f.messages
	waitUntil(t, "visible original", func() bool {
		p.sync("chat", p.chat)
		return len(p.chat.column(t, "SELECT pk FROM message")) == 1
	})
	f.mode.Store("down")
	p.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,revises,was) VALUES('edit','scratch','By the bridge.',?,?,'By the river.')", time.Now().UnixMilli(), of)
	p.both()
	p.dev.write(t, "UPDATE owner_message SET withdrawn=1 WHERE id='edit'")
	p.both()
	serveAgain(t, &f, &p)
	f.mode.Store("up")
	p.both()
	m, err := f.server.words.read("edit")
	if err != nil || !m.withdrawn || m.revises != of || f.landed.Load() != 1 {
		t.Fatal("withdrawn edit was not preserved", err, f.landed.Load())
	}
}

func TestStaleSubmissionFromOfflinePad(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	p := pairPad(t, &f, "Fold")
	p.dev.write(t, writeWords, "stale", "Three days ago.", time.Now().Add(-72*time.Hour).UnixMilli())
	p.both()
	if f.attempts.Load() != 0 {
		t.Fatal("stale words sent")
	}
	p.check("SELECT refused!='' FROM owner_words WHERE id='stale'", "1")
}

func TestConversationHasOneOrder(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	// The Fold's first words have reached the service and no exchange of
	// its own has sent them yet. The iPad speaks: nothing waits for the
	// Fold, and the service sends what was written first, first.
	if err := f.server.words.keep(Device{ID: a.id, Name: "Fold"}, []ownerWord{{id: "one", thread: "scratch", text: "First.", writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	f.mode.Store("up")
	b.say("two", "Second.", "")
	if f.landed.Load() != 2 || !strings.Contains(<-f.messages, "First.") || !strings.Contains(<-f.messages, "Second.") {
		t.Fatal("second did not follow the first")
	}
	a.say("one", "First.", "")
	b.both()
	if n := f.landed.Load(); n != 2 {
		t.Fatalf("T3 has %d messages, want each once", n)
	}
}

func TestRecoveredLandingWinsOverPending(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	p := pairPad(t, &f, "Fold")
	p.say("known", "Already there.", "")
	if err := f.server.ownerDB.Exec("DELETE FROM owner_import"); err != nil {
		t.Fatal(err)
	}
	if err := f.server.ownerDB.Exec("UPDATE owner_words SET t3_message_id='',landed_at=0 WHERE id='known'"); err != nil {
		t.Fatal(err)
	}
	serveAgain(t, &f)
	b := pairPad(t, &f, "iPad")
	b.check("SELECT t3_message_id!='' AND refused='' FROM owner_words WHERE id='known'", "1")
}

func TestWaitingPictureSurvivesExpiryAndDiscard(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	p := pairPad(t, &f, "Fold")
	p.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/img',?,1)", `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"`+tinyPNG+`","thread":"scratch"}}`)
	p.both()
	hash := p.chat.scalar(t, "SELECT json_extract(result,'$.handle') FROM ack WHERE id='img'")
	f.mode.Store("cannot prepare image")
	p.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('photo','scratch','Photo.',?,?)", time.Now().UnixMilli(), hash)
	p.both()
	dir := f.server.pictureDir()
	f.server.pictures.expire(dir, time.Now().Add(25*time.Hour))
	if err := f.server.pictures.discard(dir, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, hash)); err != nil {
		t.Fatal(err)
	}
}

func TestFailedWithdrawalDoesNotForget(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	w := f.server.words
	if err := w.keep(Device{ID: "a"}, []ownerWord{{id: "edit", thread: "scratch", revises: "old"}}); err != nil {
		t.Fatal(err)
	}
	if err := w.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	w.withdraw("edit")
	if !w.has("edit") {
		t.Fatal("forgot a withdrawal which did not commit")
	}
}

func TestMissingOwnerStore(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	root := f.server.registry.Root
	f.server.Close()
	path := filepath.Join(root, "owner.db")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("silently created a replacement")
	}
	l, err := s.sessionFor(Device{ID: "a", Name: "Fold", Chat: true}, false)
	if err != nil {
		t.Fatal(err)
	}

	if l.chat.scalar(t, "SELECT count(*) FROM topic WHERE purpose='warning' AND title LIKE '%storage%'") == "0" {
		t.Fatal("no notice")
	}
}

func TestChangingCueLeavesPauseAlone(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	// A choice is the pad's setting row, named by its preference.
	change := func(p topicPad, name, value string) {
		p.dev.write(t, "INSERT INTO setting(name,value,at) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value, at=excluded.at", name, value, time.Now().UnixMilli())
		p.both()
		time.Sleep(2 * time.Millisecond)
	}
	change(a, "jevonsVoicePause", "6")
	change(b, "jevonsVoicePause", "4")
	change(a, "jevonsVoiceCue", "false")
	const query = "SELECT json_extract(value,'$.pause') FROM voice_settings"
	pairPad(t, &f, "Fold").check(query, "4")
	a.both()
	b.both()
	a.check(query, "4")
	b.check("SELECT json_extract(value,'$.cue') FROM voice_settings", "off")
}

func TestRefusalLogContainsNoRemoteText(t *testing.T) {
	f := newFakeT3(t)
	a := pairPad(t, &f, "Fold")
	f.mode.Store("refuse")
	a.say("safe-id", "Should not appear.", "")
	if strings.Contains(f.logged.String(), "above this caller") || strings.Contains(f.logged.String(), "Should not appear.") {
		t.Fatal("remote text entered service log")
	}
	a.check("SELECT refused FROM owner_words WHERE id='safe-id'", "Check access to this conversation in T3.")
}

// A live, readable iPad with no choices has no private rows. This is
// distinct from schema negotiation. Later changes on either pad still win.
func TestBlankIPadTakesLaterChoices(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	ipad, fold := pairPad(t, &f, "iPad"), pairPad(t, &f, "Fold")
	ipad.both()
	f.server.mu.Lock()
	l := f.server.sessions[ipad.id]
	f.server.mu.Unlock()
	l.mu.Lock()
	readable, rows := l.settingsTables, l.settingsRows
	l.mu.Unlock()
	if readable != len(rememberedTables) || rows != 0 {
		t.Fatalf("readable=%d rows=%d", readable, rows)
	}
	ipad.check("SELECT count(*) FROM remembered", "0")
	fold.dev.write(t, "INSERT INTO location_person(name,spoken,at) VALUES('Lee','lee',7)")
	fold.both()
	waitUntil(t, "person on iPad", func() bool {
		ipad.sync("chat", ipad.chat)
		return ipad.chat.scalar(t, "SELECT count(*) FROM remembered WHERE source='location_person'") == "1"
	})
	ipad.dev.write(t, "INSERT INTO setting_removal(source,key,at) VALUES('location_person','Lee',8)")
	ipad.dev.write(t, "INSERT INTO setting(name,value,at) VALUES('left_handed','true',9)")
	ipad.both()
	fold.both()
	fresh := pairPad(t, &f, "iPad")
	fresh.check("SELECT json_extract(value,'$.removed') FROM remembered WHERE source='location_person'", "1")
	fresh.check("SELECT count(*) FROM remembered WHERE source='setting'", "1")
	fold.check("SELECT count(*) FROM remembered WHERE source='setting'", "0")
}

func TestOwnerUpgradeKeepsAReadableSnapshot(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "owner.db")
	ddl, err := os.ReadFile("testdata/owner-before-submissions.sql")
	if err != nil {
		t.Fatal(err)
	}
	old, err := openServiceDB(path, string(ddl))
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Exec(`INSERT INTO owner_words(id,device_id,device_name,thread_id,text,spoken,written_at,pictures,about,about_name,topic_id,ask_hash,option,resends,revises,was) VALUES('m','old','Fold','scratch','kept',0,12,'','','','','','','','','')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db, err := openOwnerDB(path)
		if err != nil {
			t.Fatal(err)
		}
		w, err := openOwnerWords(db)
		if err != nil {
			t.Fatal(err)
		}
		m, err := w.read("m")
		if err != nil || m.request != "jevons-pad-old-m" || m.text != "kept" {
			t.Fatalf("converted %v, err=%v", m, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	copy, err := openServiceDB(filepath.Join(filepath.Dir(path), "owner.before-submissions"), string(ddl))
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if got := (&link{db: copy}).scalar(t, "SELECT text FROM owner_words"); got != "kept" {
		t.Fatal(got)
	}
}

func TestReplacementChecksEarlierAttempts(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a := pairPad(t, &f, "Fold")
	f.mode.Store("lost")
	a.say("one", "Once.", "")
	givenUp(t, f.server, "one")
	f.mode.Store("unreadable")
	a.say("two", "Once.", "one")
	a.check("SELECT refused!='' FROM owner_words WHERE id='two'", "1")
	f.mode.Store("up")
	a.say("three", "Once.", "two")
	if f.landed.Load() != 1 || f.attempts.Load() != 1 {
		t.Fatalf("history of first submission lost, copies %d attempts %d", f.landed.Load(), f.attempts.Load())
	}
	a.check("SELECT t3_message_id!='' FROM landing WHERE owner_message='three'", "1")
}

func TestPreUpgradeReceiptSurvivesPairing(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	const oldID = "message:mcp:earlier:thread-send:jevons-pad-old-origin"
	if err := f.server.remember(digest("old\x00origin"), receipt{ID: oldID, Body: "Saved."}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.ownerDB.Exec("DELETE FROM owner_import"); err != nil {
		t.Fatal(err)
	}
	serveAgain(t, &f)
	p := pairPad(t, &f, "Fold")
	p.say("origin", "Saved.", "")
	if f.attempts.Load() != 0 {
		t.Fatal("sent a message whose receipt survived")
	}
	p.check("SELECT t3_message_id FROM landing WHERE owner_message='origin'", oldID)
}

// The owner's conversation holds thousands of messages. Looking for a lost
// one stops at the time it was written, or no replacement can ever go.
func TestSendAgainInALongConversation(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a := pairPad(t, &f, "Fold")
	f.thread.Lock()
	for i := range 3000 {
		f.thread.items = append(f.thread.items, record{"position": i + 1, "type": "assistant_message", "updatedAt": time.Now().Add(-time.Hour).UTC()})
	}
	f.thread.Unlock()
	f.mode.Store("down")
	a.say("one", "Once.", "")
	// Unconfirmed, and still recent, so the look goes back only that far.
	if err := f.server.words.db.Exec("UPDATE owner_words SET refused=?, trying_since=0 WHERE id='one'", unconfirmedMessage); err != nil {
		t.Fatal(err)
	}
	f.mode.Store("up")
	a.say("two", "Once.", "one")
	if f.landed.Load() != 1 {
		t.Fatal("the replacement did not go")
	}
	f.thread.Lock()
	defer f.thread.Unlock()
	// The transcript itself reads back a few pages.
	if f.thread.olderReads > 5 {
		t.Fatalf("%d older pages read", f.thread.olderReads)
	}
}

// Words an exchange never finished with, or no longer on the pad that wrote
// them, go by themselves and then let the other pad's words through.
func TestAbandonedSubmissionLetsLaterOnesThrough(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	if err := f.server.words.keep(Device{ID: a.id}, []ownerWord{{id: "gone", thread: "scratch", text: "First.", writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	f.mode.Store("up")
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	b.say("next", "Second.", "")
	if f.landed.Load() != 2 || !strings.Contains(<-f.messages, "First.") || !strings.Contains(<-f.messages, "Second.") {
		t.Fatal("still held, or out of order")
	}
}

func TestAChangedMessageLetsLaterOnesThrough(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a := pairPad(t, &f, "Fold")
	if err := f.server.words.keep(Device{ID: a.id}, []ownerWord{{id: "one", thread: "scratch", text: "Before.", writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	a.say("one", "After.", "")
	a.say("two", "Second.", "")
	if f.landed.Load() != 1 {
		t.Fatal("a refused message still holds later ones")
	}
}

// The storage notice asks the owner to restore a database. It goes once the
// store takes their words again.
func TestStorageNoticeGoesWhenWritesWork(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	a := pairPad(t, &f, "Fold")
	const notice = "SELECT count(*) FROM topic WHERE title LIKE '%storage%'"
	f.server.storageProblem()
	waitUntil(t, "the notice", func() bool { a.sync("chat", a.chat); return a.chat.scalar(t, notice) == "1" })
	a.say("one", "Words.", "")
	waitUntil(t, "the notice to go", func() bool { a.sync("chat", a.chat); return a.chat.scalar(t, notice) == "0" })
}
