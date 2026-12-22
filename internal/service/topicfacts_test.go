// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/padmod"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Use the declaration in the shipped pad, including column order and defaults.
func topicDeviceDDL(t *testing.T) string {
	t.Helper()
	b, err := padmod.Load()
	if err != nil {
		t.Fatal(err)
	}
	ddl := deviceDDL
	for _, block := range strings.Split(b.Modules["facts"], "[[CREATE TABLE ")[1:] {
		decl, _, ok := strings.Cut(block, "]]")
		if !ok {
			t.Fatal("unterminated device table")
		}
		ddl += "CREATE TABLE " + decl + ";\n"
	}
	return ddl
}

type topicPad struct {
	*client
	dev, chat *link
	id        string
}

func twoPads(t *testing.T, f fakeT3) (topicPad, topicPad) {
	return pairTopicPads(t, f, topicDeviceDDL(t))
}

func pairTopicPads(t *testing.T, f fakeT3, secondSchema string) (topicPad, topicPad) {
	t.Helper()
	f.mode.Store("up")
	writeTopics(t, f.server, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}})
	pair := func(name, schema string) topicPad {
		code, err := f.server.registry.Issue()
		if err != nil {
			t.Fatal(err)
		}
		d, token, err := f.server.registry.redeem(code, name)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.server.registry.Set(d.ID, "on"); err != nil {
			t.Fatal(err)
		}
		p := topicPad{&client{t: t, url: f.c.url, token: token, replica: name}, clientLink(t, schema, true), clientLink(t, chatDDL, false), d.ID}
		p.sync("device", p.dev)
		p.sync("chat", p.chat)
		return p
	}
	return pair("Fold", topicDeviceDDL(t)), pair("Pippa", secondSchema)
}

func (p topicPad) check(sql, want string) {
	p.t.Helper()
	p.sync("chat", p.chat)
	if got := p.chat.scalar(p.t, sql); got != want {
		p.t.Fatalf("%s: %s = %q, want %q", p.replica, sql, got, want)
	}
}

const selectedSQL = "SELECT topic_id FROM topic_selected WHERE pk=1"

// A service update can leave both pads away. Inspect the files before
// pulling from either pad: the first pull itself used to hide the fault.
func TestTopicMastersFollowTheFileBeforePadsReconnect(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	lunch := lunchQuestion("Where?")
	walk := record{"id": "walk", "title": "Walk"}
	writeTopics(t, f.server, []record{{"id": "gone"}, walk, lunch})
	projectTopics(t, f.server)
	a.dev.write(t, "INSERT INTO topic_selection(topic_id,selected_at) VALUES('walk',100)")
	selectTopic(t, a.client, a.dev, "walk")
	b.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','1h',?,'')", time.Now().UnixMilli())
	b.sync("device", b.dev)
	const state = `SELECT t.id || ':' || t.pk || ':' || t.snoozed_until || ':' || p.topic_id || ':' || c.selected_at
		FROM topic AS t
		JOIN topic_selected AS p ON p.pk = 1
		JOIN topic_choice AS c ON c.topic_id = 'walk'
		WHERE t.id = 'lunch'`
	a.check(selectedSQL, "walk")
	before := a.chat.scalar(t, state)
	if !strings.HasSuffix(before, ":walk:100") || strings.Contains(before, ":0:walk:") {
		t.Fatal("missing selection, choice or snooze", before)
	}
	waitUntil(t, "the Fold's choice reaches Pippa", func() bool {
		b.sync("chat", b.chat)
		return len(b.chat.column(t, state)) == 1
	})
	b.check(state, before)

	other := pairPad(t, &f, "Other")
	if err := f.server.registry.Set(other.id, "off"); err != nil {
		t.Fatal(err)
	}
	const feed = "SELECT id || ':' || ord || ':' || title FROM topic ORDER BY ord"
	previous := strings.Join(other.chat.column(t, feed), ",")

	// The standalone service reads the Overseer's file outside its home.
	cfg := f.server.config
	cfg.Topics = filepath.Join(t.TempDir(), "topics.json")
	publish := func(topics ...record) {
		t.Helper()
		if err := save(cfg.Topics, record{"topics": topics}); err != nil {
			t.Fatal(err)
		}
	}
	publish(record{"id": "gone"}, walk, lunch)
	if err := save(filepath.Join(f.server.registry.Root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s := serveAgain(t, &f, &a, &b)
	lunch["title"] = "Picnic"
	publish(lunch, record{"id": "new", "title": "New"}, walk)
	const want = "lunch:0:Picnic,new:1:New,walk:2:Walk"
	// Read independent SQLite connections between commits, as a real
	// exchange does. A fixed SQLite timeout races a busy migration,
	// particularly under -race. The first exchange changes lock owners.
	readMaster := func(p topicPad) func(string) string {
		t.Helper()
		s.mu.Lock()
		defer s.mu.Unlock()
		db, err := sqlpipe.OpenDatabase(filepath.Join(s.registry.Root, "chat-"+digest(p.id)+".db"))
		if err != nil {
			t.Fatal(err)
		}
		m := &link{db: db}
		t.Cleanup(m.close)
		return func(query string) string {
			t.Helper()
			s.mu.Lock()
			if session := s.sessions[p.id]; session == nil {
				defer s.mu.Unlock()
			} else {
				s.mu.Unlock()
				session.mu.Lock()
				defer session.mu.Unlock()
			}
			return strings.Join(m.column(t, query), ",")
		}
	}
	masters := []func(string) string{readMaster(a), readMaster(b)}
	waitUntil(t, "both masters follow the edited file without a pad sync", func() bool {
		for _, m := range masters {
			if m(feed) != want {
				return false
			}
		}
		return true
	})
	for i, p := range []topicPad{a, b} {
		m := masters[i]
		if got := m(state); got != before {
			t.Errorf("%s lost shared state: %q, want %q", p.replica, got, before)
		}
	}
	// A grant can change without a topic edit or a pad reconnect.
	third := readMaster(other)
	if got := third(feed); got != previous {
		t.Fatalf("master without chat access changed from %q to %q", previous, got)
	}
	if err := s.registry.Set(other.id, "on"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the new chat grant gets the current file", func() bool {
		return third(feed) == want
	})
	// Just one pad comes back. The other must keep following the file.
	a.check(state, before)
	publish(lunch)
	waitUntil(t, "selected topic retired on both masters", func() bool {
		for _, m := range masters {
			if m("SELECT count(*) FROM topic_selected WHERE pk=1 AND topic_id=''") != "1" {
				return false
			}
		}
		return true
	})
	for _, m := range masters {
		if got := m(feed); got != "lunch:0:Picnic" {
			t.Fatal("after retiring walk:", got)
		}
	}
	a.sync("device", a.dev) // The old pick must not bring walk back.
	for _, p := range []topicPad{a, b} {
		p.check(selectedSQL, "")
		p.check("SELECT cleared_by FROM topic_selected", "agent")
		p.check("SELECT group_concat(id) FROM topic", "lunch")
		p.check("SELECT group_concat(id) FROM topics", "lunch")
	}
	// The clear that ended walk's selection is a place in the sequence of
	// choices, not the service's clock: the owner's pick of a live topic made
	// just after it, however much earlier than the service's own time it is
	// stamped, is taken (applet topics end and begin every few seconds).
	publish(lunch, record{"id": "fresh", "title": "Fresh"})
	waitUntil(t, "a new topic is listed", func() bool {
		for _, m := range masters {
			if m("SELECT count(*) FROM topic WHERE id='fresh'") != "1" {
				return false
			}
		}
		return true
	})
	walked, err := strconv.ParseInt(a.dev.scalar(t, "SELECT at FROM topic_pick WHERE pk=1"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	// One place after the pick it replaces: seconds before the service's own clock.
	a.dev.write(t, "UPDATE topic_pick SET topic_id='fresh', at=?", walked+2)
	a.sync("device", a.dev)
	for _, m := range masters {
		waitUntil(t, "the pick after the retirement is taken", func() bool {
			return m("SELECT topic_id FROM topic_selected WHERE pk=1") == "fresh"
		})
	}
}

func TestSharedPickAndClear(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	note := func(want string) {
		t.Helper()
		select {
		case got := <-f.messages:
			if !strings.Contains(got, want) {
				t.Fatalf("got %s, want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing note", want)
		}
	}
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	a.check(selectedSQL, "lunch")
	note("Fold selected topic")
	home := f.server.registry.Root
	f.server.Close()
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv := httptest.NewServer(s)
	defer srv.Close()
	a.url, b.url = srv.URL, srv.URL
	b.check(selectedSQL, "lunch")
	a.sync("device", a.dev)
	a.check(selectedSQL, "lunch")
	b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'',200,'tap')")
	b.sync("device", b.dev)
	a.check(selectedSQL, "")
	b.check(selectedSQL, "")
	note("Pippa cleared topic")
	a.sync("device", a.dev)
	a.check(selectedSQL, "")
	b.dev.write(t, "UPDATE topic_pick SET topic_id='lunch', at=300")
	b.sync("device", b.dev)
	a.check(selectedSQL, "lunch")
	note("Pippa selected topic")
	if err = save(filepath.Join(home, "topics.json"), record{"clear_selection_at": 400, "topics": []record{{"id": "lunch", "title": "Lunch"}}}); err != nil {
		t.Fatal(err)
	}
	// The agent's clear never ends a topic the owner chose by hand. Give the
	// service time to act on the file (it polls), then check nothing moved.
	if err = s.topics.poll(); err != nil {
		t.Fatal(err)
	}
	s.shareTopics()
	a.check(selectedSQL, "lunch")
	b.check(selectedSQL, "lunch")
	a.check("SELECT cleared_by FROM topic_selected", "")
	if got := f.landed.Load(); got != 3 {
		t.Fatalf("got %d selection notes", got)
	}
	// The owner's own clear still works, and the agent's older stamp cannot undo a later pick.
	b.dev.write(t, "UPDATE topic_pick SET topic_id='', at=450")
	b.sync("device", b.dev)
	a.check(selectedSQL, "")
	a.check("SELECT cleared_by FROM topic_selected", "owner")
	note("Pippa cleared topic")
	a.dev.write(t, "UPDATE topic_pick SET topic_id='lunch', at=500")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	note("Fold selected topic")
	// The chat's sequence number is not the measure: its T3 conversation
	// mirror catches up with the notes already landed at a time of its own.
	// What an unchanged file must not do is change anything else.
	facts := chatFacts(t, b.chat)
	if err = save(filepath.Join(home, "topics.json"), record{"clear_selection_at": 400, "topics": []record{{"id": "lunch", "title": "Lunch"}}}); err != nil {
		t.Fatal(err)
	}
	if err = s.topics.poll(); err != nil {
		t.Fatal(err)
	}
	s.shareTopics()
	b.check(selectedSQL, "lunch")
	if got := chatFacts(t, b.chat); got != facts {
		t.Fatalf("an unchanged file produced a fact:\n before %s\n after  %s", facts, got)
	}
	if f.landed.Load() != 5 {
		t.Fatal("an unchanged file produced another note")
	}
}

func TestEmptyFirstWishTablePreservesLegacySnooze(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	path := filepath.Join(t.TempDir(), "device.db")
	old, err := openLink(path, deviceDDL+ownerMessageDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	old.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/later',?,1)",
		encoded(record{"method": "POST", "path": "/v1/topics/snooze", "body": record{"id": "lunch", "option": "1h"}}))
	f.c.sync("device", old)
	old.close()
	const until = "SELECT CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'"
	a.check("SELECT CAST(snoozed_until>0 AS TEXT) FROM topic", "1")
	want := a.chat.scalar(t, until)
	b.check(until, want)

	// The same installation adopts the new bundle, with no wish yet.
	dev, err := openLink(path, topicDeviceDDL(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.close()
	f.c.sync("device", dev)
	f.c.sync("device", dev)
	a.check(until, want)
	b.check(until, want)

	// A real wake, and deletion of a previously observed wish, still work.
	at := time.Now().UnixMilli() + 1
	dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','',?,'')", at)
	f.c.sync("device", dev)
	a.check(until, "0")
	dev.write(t, "UPDATE snooze_wish SET choice='1h', at=?", at+1)
	f.c.sync("device", dev)
	b.check("SELECT CAST(snoozed_until>0 AS TEXT) FROM topic", "1")
	dev.write(t, "DELETE FROM snooze_wish")
	f.c.sync("device", dev)
	a.check(until, "0")
	b.check(until, "0")
}

func TestPadsShareTheDisplayedWakeTime(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	now := time.Now()
	target := strconv.FormatInt(now.AddDate(0, 0, 30).UnixMilli(), 10)
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch',?,?,'')", "until:"+target, now.UnixMilli())
	a.sync("device", a.dev)
	for _, p := range []topicPad{b, a} {
		p.check("SELECT CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'", target)
	}
}

func TestSharedAnswerAndSnooze(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='lunch'")
	now := time.Now().UnixMilli()
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','1h',?,?)", now, hash)
	a.sync("device", a.dev)
	for _, p := range []topicPad{b, a} {
		p.check("SELECT CAST(snoozed_until > 0 AS TEXT) FROM topic", "1")
	}
	b.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','',?,'')", now+1)
	b.sync("device", b.dev)
	a.sync("device", a.dev)
	for _, p := range []topicPad{a, b} {
		p.check("SELECT CAST(snoozed_until AS TEXT) FROM topic", "0")
	}
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('a1','scratch','By the river.',?,'lunch',?,'Park')", now+2, hash)
	a.sync("device", a.dev)
	b.check("SELECT answered_hash FROM topic", hash)
	a.sync("device", a.dev)
	a.check("SELECT answered_hash FROM topic", hash)
	a.check("SELECT owner_message FROM landing WHERE t3_message_id!=''", "a1")
	b.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('b1','scratch','By the river.',?,'lunch',?,'Park')", now+3, hash)
	b.sync("device", b.dev)
	b.check("SELECT t3_message_id FROM landing WHERE owner_message='b1'", a.chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='a1'"))
	if f.landed.Load() != 1 {
		t.Fatal("answer did not land exactly once")
	}
}

func TestOneThreadReaderAndExplicitSeen(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	// Pause the single poller. Pairing and eight syncs can take longer
	// than its polling interval on a loaded machine.
	f.mode.Store("slow read")
	release := sync.OnceFunc(func() { close(f.release) })
	defer release()
	select {
	case <-f.blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("no poll")
	}
	before := f.reads.Load()
	for range 4 {
		a.sync("chat", a.chat)
		b.sync("chat", b.chat)
	}
	if n := f.reads.Load(); n != before {
		t.Fatalf("chat sync started %d extra reads", n-before)
	}
	release()
	waitUntil(t, "next thread read with no pad sync", func() bool { return f.reads.Load() > before })
	a.dev.write(t, "INSERT INTO device_view VALUES(1,42,123456,1)")
	a.sync("device", a.dev)
	seen := Received(f.server.registry.Root, []string{a.id, b.id})
	if seen[a.id].Position != 42 || seen[b.id].Position != -1 {
		t.Fatalf("seen: %+v", seen)
	}
}

func TestSelectionReachesAgentAfterT3Recovers(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	f.mode.Store("down")
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	// No device sync after T3 recovers. The current choice still reaches it.
	waitUntil(t, "attempt while T3 was down", func() bool { return f.attempts.Load() > 0 })
	f.mode.Store("up")
	waitUntil(t, "selection note after T3 recovery", func() bool { return f.landed.Load() == 1 })
	a.dev.write(t, "UPDATE topic_pick SET at=200")
	a.sync("device", a.dev)
	b.check("SELECT cast(at AS TEXT) FROM topic_selected", "200")
	b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'',300,'tap')")
	b.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','1h',?,'')", time.Now().UnixMilli())
	b.sync("device", b.dev)
	a.check(selectedSQL, "")
	waitUntil(t, "snoozing the open topic clears it once", func() bool { return f.landed.Load() == 2 })
	if got := <-f.messages; got != "📐 Fold selected topic Lunch\n[topic lunch]" {
		t.Fatalf("first note: %s", got)
	}
	if got := <-f.messages; got != "📐 Pippa cleared topic Lunch\n[topic lunch]" {
		t.Fatalf("second note: %s", got)
	}
}

func TestUnlandedAnswerDoesNotSettle(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("down")
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('a1','scratch','By the river.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Park')", hash)
	a.sync("device", a.dev)
	b.check("SELECT answered_hash FROM topic", "")
	f.mode.Store("up")
	// Restart can check the outcome. Only another tap can send.
	serveAgain(t, &f, &b)
	b.check("SELECT answered_hash FROM topic", "")
	if f.landed.Load() != 0 {
		t.Fatal("sent without a tap")
	}
	b.tap("another", hash, "Park", "By the river.")
	b.check("SELECT answered_hash FROM topic", hash)
	if f.landed.Load() != 1 {
		t.Fatal("one tapped answer must land once")
	}
}

func TestEachQuestionOfATopicSettlesIndependently(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	writeTopics(t, f.server, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{
		{"id": "where", "ask": "Where?", "ask_hash": "place"},
		{"id": "when", "ask": "When?", "ask_hash": "time"},
	}}})
	waitUntil(t, "two questions", func() bool {
		a.sync("chat", a.chat)
		return strings.Contains(a.chat.scalar(t, "SELECT asks FROM topic"), "Where?")
	})
	place := a.chat.scalar(t, "SELECT json_extract(asks,'$[0].ask_hash') FROM topic")
	when := a.chat.scalar(t, "SELECT json_extract(asks,'$[1].ask_hash') FROM topic")
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('a1','scratch','By the river.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Park')", place)
	a.sync("device", a.dev)
	b.check("SELECT json_extract(asks,'$[0].answer') FROM topic", "Park")
	b.check("SELECT answered_hash FROM topic", "")
	b.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('b1','scratch','At noon.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Noon')", when)
	b.sync("device", b.dev)
	a.check("SELECT answered_hash FROM topic", a.chat.scalar(t, "SELECT ask_hash FROM topic"))
	if f.landed.Load() != 2 {
		t.Fatal("each question should have its own message")
	}
}

// The app can adopt the schema long after the service restarts. The old
// message remains an ordinary message even if its words match an option.
func TestTopicUpgradeOnAnOlderDevice(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	writeTopics(t, f.server, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?"}})
	path := filepath.Join(t.TempDir(), "device.db")
	open := func(ddl string) *link {
		dev, err := openLink(path, ddl, true)
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	old := open(deviceDDL + strings.Replace(ownerMessageDDL, "written_at INTEGER NOT NULL", "written_at INTEGER NOT NULL, draft_no INTEGER", 1))
	chat := clientLink(t, chatDDL, false)
	old.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,draft_no) VALUES('prior','scratch','Park',CAST(unixepoch('subsec')*1000 AS INTEGER),1)")
	f.c.sync("device", old)
	f.c.sync("chat", chat)
	old.close()
	if got := chat.scalar(t, "SELECT owner_message FROM landing WHERE t3_message_id!=''"); got != "prior" {
		t.Fatalf("old bundle send: %q", got)
	}
	hash := chat.scalar(t, "SELECT ask_hash FROM topic")
	dev := open(topicDeviceDDL(t))
	defer dev.close()
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT answered_hash FROM topic"); got != "" || f.landed.Load() != 1 {
		t.Fatal("the upgraded bundle reinterpreted the old message")
	}
	// The hash identifies a tapped question. Its label can be empty.
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash) VALUES('answer','scratch','Park',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?)", hash)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT answered_hash FROM topic"); got != hash || f.landed.Load() != 2 {
		t.Fatalf("answer after upgrade: hash %q, T3 messages %d", got, f.landed.Load())
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash) VALUES('stale','scratch','Park',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch','previous')")
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='stale'"); got == "" || f.landed.Load() != 2 {
		t.Fatal("a stale answer with no label reached T3 as ordinary text")
	}
}

// Pippa's previous bundle reconciles its own old record on restart. Even a
// delayed select or deselect cannot speak for the owner on the new service.
func TestOldBundleReconcileAfterRestart(t *testing.T) {
	f := newFakeT3(t)
	a, old := pairTopicPads(t, f, deviceDDL+ownerMessageDDL)
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	waitUntil(t, "Fold's selection note", func() bool { return f.landed.Load() == 1 })
	home := f.server.registry.Root
	f.server.Close()
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv := httptest.NewServer(s)
	defer srv.Close()
	a.url, old.url = srv.URL, srv.URL
	old.sync("chat", old.chat)
	before := old.chat.column(t, "SELECT topic_id FROM topic_selections")
	reconcile := func(key, path, id string) {
		old.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad',?,?,1)", "request/"+key,
			encoded(record{"method": "POST", "path": "/v1/topics/" + path, "body": record{"id": id, "order": 1}}))
		old.sync("device", old.dev)
		old.sync("chat", old.chat)
		if status, _ := ackOf(t, old.chat, key); status != "200" {
			t.Fatalf("legacy %s: %s", path, status)
		}
	}
	reconcile("restart", "deselect", "lunch")
	a.check(selectedSQL, "lunch")
	if len(before) != 1 || before[0] != "lunch" {
		t.Fatalf("old bundle saw stale selection %v", before)
	}
	old.check("SELECT topic_id FROM topic_selections", "")
	old.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/read',?,2)",
		encoded(record{"method": "GET", "path": "/v1/topics"}))
	old.sync("device", old.dev)
	old.sync("chat", old.chat)
	if status, body := ackOf(t, old.chat, "read"); status != "200" || !strings.Contains(body, `"selected":""`) {
		t.Fatalf("legacy topic read would restart reconciliation: %s %s", status, body)
	}
	reconcile("late", "select", "retired")
	a.check(selectedSQL, "lunch")
	old.check(selectedSQL, "lunch")
	if f.landed.Load() != 1 {
		t.Fatal("reconcile sent an extra note")
	}
}

func TestAutomaticOpenCannotBecomeShared(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'auto')")
	a.sync("device", a.dev)
	b.check(selectedSQL, "")
	for i, how := range []string{"idle", "answer", "invalid"} {
		a.dev.write(t, "UPDATE topic_pick SET at=?,how=?", 101+i, how)
		a.sync("device", a.dev)
		b.check(selectedSQL, "")
	}
	b.check("SELECT CAST(at AS TEXT) FROM topic_selected", "0")
	if f.attempts.Load() != 0 {
		t.Fatal("automatic selection was announced")
	}
}

func TestDifferentAnswerCannotClaimAnEarlierLanding(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	for i, p := range []topicPad{a, b} {
		words := []string{"Park", "Cafe"}[i]
		p.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES(?,'scratch',?,CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,?)", words, words, hash, words)
		p.sync("device", p.dev)
	}
	b.check("SELECT t3_message_id FROM landing WHERE owner_message='Cafe'", "")
	b.check("SELECT CAST(instr(lower(refused),'already answered')>0 AS TEXT) FROM landing WHERE owner_message='Cafe'", "1")
	if f.landed.Load() != 1 {
		t.Fatal("both answers reached T3")
	}
}

// Each T3 session serializes calls. Hold a background call open until a
// real owner message lands. Bound regressions below T3's 8s/12s deadlines.
func holdWatcher(t *testing.T, f fakeT3, mode string) {
	t.Helper()
	f.mode.Store(mode)
	timer := time.AfterFunc(2*time.Second, func() { close(f.release) })
	t.Cleanup(func() {
		if timer.Stop() {
			close(f.release)
		} else {
			t.Errorf("device sync or its next message waited on %s", mode)
		}
	})
}

func sendWhileBlocked(t *testing.T, f fakeT3, a topicPad) {
	t.Helper()
	select {
	case <-f.blocked:
	case <-f.release:
		t.Fatal("watcher did not reach T3")
	}
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('next','scratch','Next message',CAST(unixepoch('subsec')*1000 AS INTEGER))")
	a.sync("device", a.dev)
	a.check("SELECT owner_message FROM landing WHERE t3_message_id!=''", "next")
}

func TestSelectionNoteDoesNotBlockDeviceSync(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	holdWatcher(t, f, "slow note")
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	sendWhileBlocked(t, f, a)
}

func TestThreadReadDoesNotBlockSend(t *testing.T) {
	f := newFakeT3(t)
	a := topicPad{client: &f.c, dev: clientLink(t, topicDeviceDDL(t), true), chat: clientLink(t, chatDDL, false)}
	holdWatcher(t, f, "slow read")
	a.sync("device", a.dev)
	sendWhileBlocked(t, f, a)
}

func TestEditingTheSummaryPreservesTheQuestion(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','1h',?,?)", time.Now().UnixMilli(), hash)
	a.sync("device", a.dev)
	topic := record{"id": "lunch", "title": "Lunch", "summary": "Outside", "state": "waiting_on_owner", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}
	update := func() {
		writeTopics(t, f.server, []record{topic})
		if err := f.server.topics.poll(); err != nil {
			t.Fatal(err)
		}
		f.server.shareTopics()
	}
	update()
	b.check("SELECT summary FROM topic", "Outside")
	b.check("SELECT ask_hash FROM topic", hash)
	topic["title"] = "A picnic"
	update()
	b.check("SELECT title FROM topic", "A picnic")
	b.check("SELECT CAST(snoozed_until>0 AS TEXT) FROM topic", "1")
	b.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('a','scratch','By the river.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Park')", hash)
	b.sync("device", b.dev)
	a.check("SELECT answered_hash FROM topic", hash)
	topic["options"] = []record{{"label": "Cafe", "send": "Cafe."}}
	update()
	a.check("SELECT answered_hash FROM topic", "")
	b.check("SELECT CAST(snoozed_until AS TEXT) FROM topic", "0")
}

// Selection is owner input, never a side effect of rendering or sync.
// Check every writer, including compatibility code, in the ordinary gate.
func TestSelectionWriters(t *testing.T) {
	write := regexp.MustCompile(`(?i)\b(?:(?:insert|replace)(?:\s+or\s+\w+)?\s+into|update(?:\s+or\s+\w+)?|delete\s+from)\s+["\x60\[]?(topic_pick|topic_selected)\b`)
	call := regexp.MustCompile(`\bpick\s*\(([^)]*)\)`)
	how := regexp.MustCompile(`,\s*"(tap|answer)"\s*$`)
	writers := map[string]int{}
	for _, pattern := range []string{"*.go", "../padmod/bundle/*.luau"} {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			src := string(data)
			if strings.HasSuffix(path, ".go") {
				if calls := strings.Count(src, ".pickTopic("); calls > 0 {
					if path != "topics.go" || calls != 1 || !strings.Contains(src, "l.pickTopic(r)") {
						t.Errorf("only the device's topic_pick row can propose a selection: %s", path)
					}
				}
			}
			for _, match := range write.FindAllStringSubmatchIndex(src, -1) {
				table := strings.ToLower(src[match[2]:match[3]])
				writers[table]++
				file, start, end := "topics.go", "func (l *session) writeTopicRows(", "\n}"
				if table == "topic_pick" {
					file, start, end = "topics.luau", "local function pick(", "\nend"
				}
				before := src[:match[0]]
				if filepath.Base(path) != file || strings.LastIndex(before, start) <= strings.LastIndex(before, end) {
					t.Errorf("unexpected writer of %s in %s", table, path)
				}
			}
			if filepath.Base(path) == "topics.luau" {
				for _, match := range call.FindAllStringSubmatch(src, -1) {
					if !strings.HasPrefix(match[1], "t:") && !how.MatchString(match[1]) {
						t.Errorf("missing explicit owner action in %s", match[0])
					}
				}
			}
		}
	}
	if writers["topic_pick"] != 1 || writers["topic_selected"] != 1 {
		t.Errorf("want one writer for each selection fact, got %v", writers)
	}
}

func TestLabAnswerStaysOnTheCard(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	dev := clientLink(t, topicDeviceDDL(t), true)
	before := l.chat.scalar(t, "SELECT value FROM conversation")
	dev.write(t, `INSERT INTO owner_message (id, thread_id, text, written_at, topic_id, ask_hash)
		VALUES ('answer', ?, 'Meet under the bridge.',CAST(unixepoch('subsec')*1000 AS INTEGER), 'walk', 'walk-1')`, l.conversation())
	directSync(t, dev, l.device)
	if err := l.forwardOwnerMessages(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := l.chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='walk'"); got != "walk-1" {
		t.Fatalf("answered_hash %q", got)
	}
	if got := l.chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='answer'"); got == "" {
		t.Fatal("the answer never landed")
	}
	if got := l.chat.scalar(t, "SELECT value FROM conversation"); got != before {
		t.Fatalf("the answer changed the transcript: %s", got)
	}
	dev.write(t, `INSERT INTO owner_message (id, thread_id, text, written_at, topic_id, ask_hash)
		VALUES ('old', ?, 'Old choice',CAST(unixepoch('subsec')*1000 AS INTEGER), 'walk', 'earlier')`, l.conversation())
	directSync(t, dev, l.device)
	if err := l.forwardOwnerMessages(time.Now()); err != nil {
		t.Fatal(err)
	}
	if l.chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='old'") == "" ||
		l.chat.scalar(t, "SELECT value FROM conversation") != before {
		t.Fatal("a stale choice must be refused without entering the transcript")
	}
}

// The alert journey controls another session through the lab. Check that
// it changes the actual shared columns, including the identity of the ask.
func TestLabAlertFacts(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	control := func(line string) {
		t.Helper()
		if err := l.Control(line); err != nil {
			t.Fatal(err)
		}
	}
	control("answer walk")
	if got := l.chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='walk'"); got != "walk-1" {
		t.Fatalf("answered_hash %q", got)
	}
	control("ask walk Sunday | Where tomorrow?")
	hash := l.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='walk' AND answered_hash=''")
	if hash == "" || hash == "walk-1" {
		t.Fatalf("new question has hash %q", hash)
	}
	control("ask walk Monday | Where tomorrow?")
	control("snooze walk")
	if got := l.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='walk' AND snoozed_until>unixepoch()*1000"); got != hash {
		t.Fatalf("snoozed question changed identity from %q to %q", hash, got)
	}
}

func pairPad(t *testing.T, f *fakeT3, name string) topicPad {
	t.Helper()
	f.mode.Store("up")
	return pairPadAs(t, f, name)
}

// pairPadAs pairs with T3 as it is.
func pairPadAs(t *testing.T, f *fakeT3, name string) topicPad {
	t.Helper()
	code, err := f.server.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := f.server.registry.redeem(code, name)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.server.registry.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	p := topicPad{&client{t: t, url: f.c.url, token: token, replica: name}, clientLink(t, topicDeviceDDL(t), true), clientLink(t, chatDDL, false), d.ID}
	p.sync("device", p.dev)
	p.sync("chat", p.chat)
	return p
}

func serveAgain(t *testing.T, f *fakeT3, pads ...*topicPad) *Server {
	t.Helper()
	home := f.server.registry.Root
	f.server.Close()
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	f.server = s
	f.c.url = srv.URL
	for _, p := range pads {
		p.url = srv.URL
	}
	return s
}

func projectTopics(t *testing.T, s *Server) {
	t.Helper()
	if err := s.topics.poll(); err != nil {
		t.Fatal(err)
	}
	s.shareTopics()
}

func expectAnswered(t *testing.T, a, b topicPad, hash string) {
	t.Helper()
	for _, p := range []topicPad{a, b} {
		p.sync("chat", p.chat)
		if got := p.chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='lunch'"); got != hash {
			t.Fatalf("%s answered %q, want %q", p.replica, got, hash)
		}
	}
}

// A settled acknowledgement has no message id. A later tap is refused
// and nothing is sent. Treating a missing id as an open delivery fails
// this test.
func TestSettledAcknowledgementIsNotSentAgain(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='lunch'")
	body := encoded(record{"method": "POST", "path": "/v1/topics/answer", "body": record{"id": "lunch", "ask_hash": hash}})
	a.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/ack',?,1)", body)
	a.sync("device", a.dev)
	writeTopics(t, f.server, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}})
	projectTopics(t, f.server)
	expectAnswered(t, a, b, hash)
	for _, p := range []topicPad{a, b} {
		p.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES(?,'scratch','By the river.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Park')", "late-"+p.replica, hash)
		p.sync("device", p.dev)
		p.check("SELECT CAST(instr(lower(refused),'already answered')>0 AS TEXT) FROM landing WHERE owner_message='late-"+p.replica+"'", "1")
	}
	if f.landed.Load() != 0 {
		t.Fatal("a settled answer was sent")
	}
}

// An answer belongs to one question. Adding another question to the card
// must leave the first answered, and tapping the first again must not send.
func TestAddedSiblingKeepsTheAnsweredQuestion(t *testing.T) {
	f := newFakeT3(t)
	where := record{"id": "where", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}
	full := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{where}}
	migrateLunch(t, &f, full)
	s := serveAgain(t, &f)
	writeTopics(t, s, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{where}}})
	a := pairPad(t, &f, "Fold")
	projectTopics(t, s)
	a.sync("chat", a.chat)
	if got := a.chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='lunch'"); got == "" {
		t.Fatal("the original question was not answered after migration")
	}
	when := record{"id": "when", "ask": "When?", "options": []record{{"label": "Noon", "send": "At noon."}}}
	writeTopics(t, s, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{where, when}}})
	projectTopics(t, s)
	a.sync("chat", a.chat)
	asks := a.chat.scalar(t, "SELECT asks FROM topic WHERE id='lunch'")
	var parsed []record
	if err := json.Unmarshal([]byte(asks), &parsed); err != nil {
		t.Fatal(err)
	}
	var whereHash string
	var whereAnswered bool
	for _, q := range parsed {
		if q["id"] != "where" {
			continue
		}
		whereHash, _ = q["ask_hash"].(string)
		whereAnswered = q["answer"] != nil && q["answer"] != ""
	}
	if !whereAnswered {
		t.Fatalf("adding a question reopened the one already answered: %s", asks)
	}
	if got := a.chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='lunch'"); got != "" {
		t.Fatalf("the new question was closed with its sibling: %q", got)
	}
	before := f.landed.Load()
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('again','scratch','By the river.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Park')", whereHash)
	a.sync("device", a.dev)
	if got := f.landed.Load(); got != before {
		t.Fatalf("the answered question was sent again (%d)", got-before)
	}
}

// Two questions with the same words are still two questions. One tap
// answers the one that was tapped. The other stays open.
func TestSameWordingChildrenAnswerSeparately(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	opt := []record{{"label": "Park", "send": "By the river."}}
	writeTopics(t, f.server, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{
		{"id": "where", "ask": "Where?", "options": opt},
		{"id": "place", "ask": "Where?", "options": opt},
	}}})
	waitUntil(t, "two questions", func() bool {
		a.sync("chat", a.chat)
		return strings.Contains(a.chat.scalar(t, "SELECT asks FROM topic"), "place")
	})
	a.sync("chat", a.chat)
	var parsed []record
	if err := json.Unmarshal([]byte(a.chat.scalar(t, "SELECT asks FROM topic WHERE id='lunch'")), &parsed); err != nil {
		t.Fatal(err)
	}
	var whereHash string
	for _, q := range parsed {
		if q["id"] == "where" {
			whereHash, _ = q["ask_hash"].(string)
		}
	}
	if whereHash == "" {
		t.Fatal("the first question has no hash")
	}
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('a1','scratch','By the river.',CAST(unixepoch('subsec')*1000 AS INTEGER),'lunch',?,'Park')", whereHash)
	a.sync("device", a.dev)
	a.sync("chat", a.chat)
	if got := a.chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='lunch'"); got != "" {
		t.Fatalf("one tap hid the other question: answered %q", got)
	}
	if err := json.Unmarshal([]byte(a.chat.scalar(t, "SELECT asks FROM topic WHERE id='lunch'")), &parsed); err != nil {
		t.Fatal(err)
	}
	answered := 0
	for _, q := range parsed {
		if q["answer"] != nil && q["answer"] != "" {
			answered++
			if q["id"] != "where" {
				t.Fatalf("the tap answered %v", q["id"])
			}
		}
	}
	if answered != 1 {
		t.Fatalf("one tap answered %d questions", answered)
	}
}

// chatFacts is every row of every table of the chat replica but the T3
// conversation mirror, which follows T3 on its own time.
func chatFacts(t *testing.T, chat *link) string {
	t.Helper()
	var all []string
	for _, name := range chat.column(t, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '\\_%' ESCAPE '\\' AND name!='conversation' ORDER BY name") {
		var parts []string
		for _, c := range chat.column(t, "SELECT name FROM pragma_table_info('"+name+"')") {
			parts = append(parts, "'"+c+"',\""+c+"\"")
		}
		all = append(all, name+": "+strings.Join(chat.column(t, "SELECT json_object("+strings.Join(parts, ",")+") FROM \""+name+"\" ORDER BY 1"), "|"))
	}
	return strings.Join(all, "\n")
}
