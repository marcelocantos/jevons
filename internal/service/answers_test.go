// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"testing"
	"time"
)

func lunchQuestion(ask string) record {
	return record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": ask, "options": []record{
		{"label": "Park", "send": "By the river."}, {"label": "Cafe", "send": "On Main Street."},
	}}
}

func showLunch(t *testing.T, f fakeT3, p topicPad, card record) string {
	t.Helper()
	writeTopics(t, f.server, []record{card})
	projectTopics(t, f.server)
	p.sync("chat", p.chat)
	return p.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='lunch'")
}

func (p topicPad) tap(id, hash, label, text string) {
	p.t.Helper()
	p.dev.write(p.t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES(?,'scratch',?,?,'lunch',?,?)", id, text, time.Now().UnixMilli(), hash, label)
	p.sync("device", p.dev)
}

func (p topicPad) oldTap(key, hash string) string {
	p.t.Helper()
	return p.replay(key, hash, "By the river.")
}

// replay answers as a pad does, by an owner_message row with the answer's
// columns and no option named (key is its id; a row already there is the
// same answer again), and says what became of it, as the request path once
// did: "200" landed, "409" refused, "" not decided yet.
func (p topicPad) replay(key, hash, text string) string {
	p.t.Helper()
	p.dev.write(p.t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash) VALUES(?,'scratch',?,?,'lunch',?) ON CONFLICT(id) DO NOTHING", key, text, time.Now().UnixMilli(), hash)
	p.sync("device", p.dev)
	p.sync("chat", p.chat)
	quoted := "'" + strings.ReplaceAll(key, "'", "''") + "'"
	landed := p.chat.column(p.t, "SELECT t3_message_id != '' FROM landing WHERE owner_message="+quoted)
	refused := p.chat.column(p.t, "SELECT refused != '' FROM landing WHERE owner_message="+quoted)
	switch {
	case len(landed) == 1 && landed[0] == "1":
		return "200"
	case len(refused) == 1 && refused[0] == "1":
		return "409"
	}
	return ""
}

func TestOneAnswerAcrossPads(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	// The first response disappears after the backend has accepted the tap.
	f.mode.Store("lost")
	a.tap("first", hash, "Park", "By the river.")
	if f.landed.Load() != 1 {
		t.Fatal("first send did not reach T3")
	}
	f.mode.Store("up")
	b.tap("other", hash, "Park", "By the river.")
	if f.landed.Load() != 1 {
		t.Fatal("second device delivered another message")
	}
	b.check("SELECT answered_hash FROM topic", hash)
}

func TestCommandDoneAcrossPadsAndRestart(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	cfg := f.server.config
	cfg.TerminalDevices = []string{a.id, b.id}
	if err := save(filepath.Join(f.server.registry.Root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	serveAgain(t, &f, &a, &b)
	card := lunchQuestion("Where?")
	card["detail"] = "```sh run\nprintf ready\n```\n\n```sh run\nprintf ready\n```"
	showLunch(t, f, a, card)
	token := a.chat.scalar(t, "SELECT completion_ref FROM terminal_block WHERE n=1")
	words := "Done: `printf ready`"
	if got := a.replay("done", token, words); got != "200" {
		t.Fatalf("Done landed as %q", got)
	}
	a.check("SELECT done FROM terminal_block WHERE n=1", "1")
	b.check("SELECT done FROM terminal_block WHERE n=1", "1")
	b.check("SELECT done FROM terminal_block WHERE n=2", "0")
	if got := b.replay("another-pad", token, words); got != "200" {
		t.Fatalf("second tap landed as %q", got)
	}
	card["detail"] = "```text\noutput\n```\n\n" + card["detail"].(string)
	showLunch(t, f, a, card)
	a.check("SELECT done FROM terminal_block WHERE n=2", "1")
	b.check("SELECT done FROM terminal_block WHERE n=2", "1")
	b.check("SELECT done FROM terminal_block WHERE n=3", "0")
	s := serveAgain(t, &f, &a, &b)
	projectTopics(t, s)
	a.check("SELECT done FROM terminal_block WHERE n=2", "1")
	a.check("SELECT answered_hash FROM topic WHERE id='lunch'", "")
	if got := a.replay("after-restart", token, words); got != "200" {
		t.Fatalf("tap after restart landed as %q", got)
	}
	if got := f.landed.Load(); got != 1 {
		t.Fatalf("Done sent %d messages, want one", got)
	}
	select {
	case msg := <-f.messages:
		if !strings.Contains(msg, "[topic lunch]") || !strings.Contains(msg, words) {
			t.Fatalf("unexpected Done message %q", msg)
		}
	default:
		t.Fatal("missing Done message")
	}
}

func TestReplayedChildKeepsItsIdentity(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	child := lunchQuestion("Where?")
	child["id"] = "where"
	card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{child}}
	showLunch(t, f, a, card)
	h := a.chat.scalar(t, "SELECT json_extract(asks,'$[0].ask_hash') FROM topic")
	for range 2 {
		if got := a.oldTap("original", h); got != "200" {
			t.Fatal(got)
		}
	}
	child["detail"] = "Updated"
	showLunch(t, f, b, card)
	b.tap("late", h, "Park", "By the river.")
	if f.landed.Load() != 1 {
		t.Fatal("replaying a receipt reopened a child")
	}
	b.check("SELECT answered_hash!='' FROM topic", "1")
}

func TestAnswerWithoutOriginatingPad(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("lost")
	a.tap("a", h, "Park", "By the river.")
	if f.landed.Load() != 1 {
		t.Fatal("no backend delivery")
	}
	writeTopics(t, f.server, []record{})
	f.mode.Store("up")
	s := serveAgain(t, &f, &b)
	b.sync("device", b.dev)
	showLunch(t, f, b, record{"id": "lunch", "title": "Lunch", "state": "in_progress"})
	writeTopics(t, s, []record{{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}})
	projectTopics(t, s)
	b.check("SELECT answered_hash FROM topic", h)
	if f.landed.Load() != 1 {
		t.Fatal("recovery sent twice")
	}
}

func TestQuestionIdentityAtEveryDepth(t *testing.T) {
	for _, kind := range []string{"nested detail", "supplied hash", "nested wording"} {
		t.Run(kind, func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			q := lunchQuestion("Where?")
			q["id"] = "where"
			next := record{"ask": "Which bank?", "detail": "Shade", "options": []record{{"label": "East", "send": "East."}}}
			q["options"] = []record{{"label": "Park", "then": []record{next}}}
			if kind == "supplied hash" {
				q["ask_hash"] = "place"
			}
			card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{q}}
			showLunch(t, f, a, card)
			h := a.chat.scalar(t, "SELECT json_extract(asks,'$[0].ask_hash') FROM topic")
			a.tap("one", h, "East", "Where?: Park, East.")
			switch kind {
			case "nested detail":
				next["detail"] = "Sun"
			case "supplied hash":
				q["ask"] = "Which place?"
			case "nested wording":
				next["ask"] = "Which side?"
			}
			showLunch(t, f, b, card)
			if kind == "nested detail" {
				b.check("SELECT answered_hash!='' FROM topic", "1")
			} else {
				b.check("SELECT answered_hash FROM topic", "")
			}
		})
	}
}

func TestHistoryProvesEditedQuestion(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	card := lunchQuestion("Where?")
	migrateLunch(t, &f, card)
	// Only the original journal and historical feed survive this upgrade.
	writeTopics(t, f.server, []record{})
	serveAgain(t, &f, &a, &b)
	card["title"] = "Supper"
	h := showLunch(t, f, a, card)
	b.tap("again", h, "Park", "By the river.")
	if f.landed.Load() != 0 {
		t.Fatal("the migrated question was sent again")
	}
	expectAnswered(t, a, b, h)
}

func TestUnrecordableAnswerIsRefused(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	label := strings.Repeat("&", 180000)
	q := lunchQuestion("Where?")
	q["options"] = []record{{"label": label, "send": "East."}}
	h := showLunch(t, f, a, q)
	a.tap("large", h, label, "East.")
	a.check("SELECT instr(refused,'too long')>0 FROM landing WHERE owner_message='large'", "1")
	b.check("SELECT answered_hash FROM topic", "")
	if f.attempts.Load() != 0 {
		t.Fatal("unrecordable answer reached T3")
	}
}

func TestEarlierPadCanAnswerUnchangedQuestion(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	card := lunchQuestion("Where?")
	h := showLunch(t, f, a, card)
	old := digest(encoded(card))
	if got := a.oldTap("one", old); got != "200" {
		t.Fatal("unchanged question refused", got)
	}
	expectAnswered(t, a, b, h)
	newer := lunchQuestion("When?")
	showLunch(t, f, b, newer)
	if got := b.oldTap("two", digest(encoded(lunchQuestion("Which?")))); got != "409" {
		t.Fatal("stale choice allowed", got)
	}
	b.check("SELECT answered_hash FROM topic", "")
	if f.landed.Load() != 1 {
		t.Fatal("wrong send count")
	}
}

func TestNewQuestionHasNoEarlierAnswer(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	a.tap("first", a.chat.scalar(t, "SELECT ask_hash FROM topic"), "Park", "By the river.")
	serveAgain(t, &f, &a, &b)
	q := lunchQuestion("Where tomorrow?")
	q["detail"] = "Tomorrow"
	h := showLunch(t, f, b, q)
	b.check("SELECT detail FROM topic", "Tomorrow")
	b.tap("other", h, "Cafe", "On Main Street.")
	if f.landed.Load() != 2 {
		t.Fatal("new question was closed")
	}
	<-f.messages
	if msg := <-f.messages; strings.Contains(msg, "earlier message") {
		t.Fatal("new answer referred to an unrelated answer")
	}
}

func TestSnoozeCoversChildQuestions(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	q := lunchQuestion("Where?")
	q["id"] = "where"
	card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{q}}
	h := showLunch(t, f, a, card)
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','1h',?,?)", time.Now().UnixMilli(), h)
	a.sync("device", a.dev)
	q["detail"] = "Moving"
	showLunch(t, f, b, card)
	b.check("SELECT snoozed_until>0 FROM topic", "1")
	q["ask"] = "Where tomorrow?"
	showLunch(t, f, b, card)
	b.check("SELECT snoozed_until FROM topic", "0")
}

func TestSimultaneousAnswers(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	for i := range 32 {
		h := showLunch(t, f, a, lunchQuestion(fmt.Sprintf("Where %d?", i)))
		b.check("SELECT ask_hash FROM topic", h)
		start := make(chan struct{})
		done := make(chan struct{}, 2)
		for j, p := range []topicPad{a, b} {
			go func() {
				defer func() { done <- struct{}{} }()
				<-start
				id := fmt.Sprintf("%d-%d", i, j) // (a message has an id of its own, whichever pad wrote it)
				if i%2 == 1 && j == 1 {
					p.tap(id, h, "Cafe", "On Main Street.")
				} else {
					p.tap(id, h, "Park", "By the river.")
				}
			}()
		}
		close(start)
		<-done
		<-done
		// Each pad's exchange sends its own tap, but only once every earlier
		// unsettled word on the thread is decided (submission.go, behind), and
		// the other pad's tap, or the last round's loser, can be that word. So
		// both exchanges can end with neither tap sent, which the next
		// exchanges then do: one send, not none and not two. Exchange until it
		// is there, then once more for a second that must not come.
		for tries := 0; int(f.landed.Load()) < i+1 && tries < 50; tries++ {
			a.sync("device", a.dev)
			b.sync("device", b.dev)
		}
		a.sync("device", a.dev)
		b.sync("device", b.dev)
		if int(f.landed.Load()) != i+1 {
			t.Fatalf("round %d: %d deliveries", i, f.landed.Load())
		}
		expectAnswered(t, a, b, h)
		x := a.chat.scalar(t, "SELECT t3_message_id FROM landing ORDER BY pk DESC LIMIT 1")
		y := b.chat.scalar(t, "SELECT t3_message_id FROM landing ORDER BY pk DESC LIMIT 1")
		if i%2 == 0 && (x == "" || x != y) || i%2 == 1 && (x == "") == (y == "") {
			t.Fatalf("round %d: %q and %q", i, x, y)
		}
	}
}

// The oracle is the generated question number, independent of service hashes.
func TestAnswerSequences(t *testing.T) {
	for seed := range 8 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			rng := rand.New(rand.NewPCG(1479, uint64(seed)))
			answered := map[int]bool{}
			var n, edit int
			var previous, token, words string
			var origin topicPad
			for step := range 24 {
				p := []topicPad{a, b}[rng.IntN(2)]
				op := rng.IntN(6)
				switch op {
				case 0:
					n = rng.IntN(6)
				case 1:
					edit++
				case 2:
					writeTopics(t, f.server, []record{})
					serveAgain(t, &f, &a, &b)
				case 3:
					if previous != "" {
						if status := origin.replay(previous, token, words); status != "200" {
							t.Fatalf("step %d: original answer returned %s", step, status)
						}
					}
				}
				card := lunchQuestion(fmt.Sprintf("Which stop %d?", n))
				card["detail"] = fmt.Sprint(edit)
				card["summary"] = fmt.Sprint(step)
				card["options"] = []record{{"label": "Park", "send": fmt.Sprint("stop ", n)}}
				h := showLunch(t, f, p, card)
				if (p.chat.scalar(t, "SELECT answered_hash FROM topic") != "") != answered[n] {
					t.Fatalf("step %d, question %d: wrong projection", step, n)
				}
				if op >= 4 {
					id := fmt.Sprint(step)
					p.tap(id, h, "Park", fmt.Sprint("stop ", n))
					previous, token, words, origin = id, h, fmt.Sprint("stop ", n), p
					if !answered[n] {
						select {
						case msg := <-f.messages:
							if !strings.HasSuffix(strings.TrimSuffix(stripRef(msg), "\n[topic lunch]"), fmt.Sprint("stop ", n)) {
								t.Fatalf("step %d: unexpected send %s", step, msg)
							}
						default:
							t.Fatalf("step %d: missing answer", step)
						}
					}
					answered[n] = true
				}
				if int(f.landed.Load()) != len(answered) {
					t.Fatalf("step %d: delivered %d, expected %d", step, f.landed.Load(), len(answered))
				}
			}
		})
	}
}

func migrateLunch(t *testing.T, f *fakeT3, card record) {
	t.Helper()
	path := f.server.choicesPath()
	f.server.Close()
	if err := (journal{path}).append(legacyChoice{Topic: "lunch", Hash: wholeCardToken(card), ID: "original", Body: "By the river.", Settled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := MigrateAnswers(path, strings.NewReader(encoded(topicFile{Topics: []record{card}}))); err != nil {
		t.Fatal(err)
	}
}

func TestAnswerStorageFailures(t *testing.T) {
	for _, fail := range []int32{1, 2} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
			column := "question"
			condition := "NEW.question!=''"
			if fail == 2 {
				column = "t3_message_id"
				condition = "NEW.t3_message_id!=''"
			}
			if err := f.server.ownerDB.Exec("CREATE TEMP TRIGGER disk_full BEFORE UPDATE OF " + column + " ON owner_words WHEN NEW.id='original' AND " + condition + " BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
				t.Fatal(err)
			}
			a.tap("original", h, "Park", "By the river.")
			if fail == 1 {
				a.check("SELECT instr(refused,'storage')>0 FROM landing WHERE owner_message='original'", "1")
				if f.attempts.Load() != 0 {
					t.Fatal("sent before recording the answer")
				}
				b.tap("fresh", h, "Park", "By the river.")
			} else {
				a.check("SELECT t3_message_id FROM landing WHERE owner_message='original'", "")
			}
			serveAgain(t, &f, &b)
			b.sync("device", b.dev)
			b.check("SELECT answered_hash FROM topic", h)
			b.tap("again", h, "Park", "By the river.")
			if fail == 2 {
				b.check("SELECT t3_message_id FROM landing WHERE owner_message='again'", "message:mcp:client%3Alab:thread-send:jevons-pad-"+a.id+"-original")
			}
			if f.landed.Load() != 1 || f.attempts.Load() != 1 {
				t.Fatalf("attempts %d, messages %d", f.attempts.Load(), f.landed.Load())
			}
		})
	}
}

func TestMigrationNeedsUniqueHistoricalProof(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprint(reverse), func(t *testing.T) {
			f := newFakeT3(t)
			source, target := f.server.choicesPath(), f.server.answersPath()
			f.server.Close()
			where, when := lunchQuestion("Where?"), lunchQuestion("When?")
			where["id"], when["id"] = "where", "when"
			card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "detail": strings.Repeat("&", 800000), "asks": []record{where, when}}
			hash := wholeCardToken(card)
			stripped := record{"id": "lunch", "title": "Lunch", "ask_hash": hash}
			history := []record{stripped, card}
			if reverse {
				history[0], history[1] = history[1], history[0]
			}
			full := encoded(topicFile{Topics: history})
			known := legacyChoice{Topic: "lunch", Hash: hash, Body: "Where?: By the river.", ID: "original", Settled: true}
			unknown := legacyChoice{Topic: "lunch", Hash: "missing", Body: known.Body, ID: "unknown", Settled: true}
			delete(card, "detail")
			ambiguous := legacyChoice{Topic: "lunch", Hash: wholeCardToken(card), Body: "By the river.", ID: "which", Settled: true}
			full += encoded(topicFile{Topics: []record{card}})
			for _, c := range []legacyChoice{known, unknown, ambiguous} {
				if err := (journal{source}).append(c); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Open(f.server.registry.Root); err == nil || !strings.Contains(err.Error(), "migrate-answers") {
				t.Fatal("started without migrating", err)
			}
			journalAppendHook = func() error { return errors.New("no space") }
			defer func() { journalAppendHook = nil }()
			_, err = MigrateAnswers(source, strings.NewReader(full))
			journalAppendHook = nil
			if err == nil {
				t.Fatal("ignored write error")
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatal("published partial answers")
			}
			report, err := MigrateAnswers(source, strings.NewReader(full))
			if err != nil || len(report) != 3 || report[0].Child != "where" || report[1].Archived == "" || report[2].Archived == "" {
				t.Fatal(report, err)
			}
			if _, err := MigrateAnswers(source, strings.NewReader("")); !os.IsExist(err) {
				t.Fatal("replaced a migrated journal", err)
			}
			if after, err := os.ReadFile(source); err != nil || string(before) != string(after) {
				t.Fatal("changed the archive", err)
			}
			if st, err := os.Stat(target); err != nil || st.Size() > journalRecordMax {
				t.Fatal("kept the whole card", err)
			}
			s := serveAgain(t, &f)
			a := pairPad(t, &f, "Fold")
			b := pairPad(t, &f, "Pippa")
			where["detail"] = "Updated"
			showLunch(t, f, a, card)
			for _, p := range []topicPad{a, b} {
				p.check("SELECT json_extract(asks,'$[0].answer') FROM topic", known.Body)
				p.check("SELECT json_extract(asks,'$[1].answer') IS NULL FROM topic", "1")
				p.tap("again", hash, "Park", known.Body)
			}
			if len(s.answers.facts) != 1 || f.attempts.Load() != 0 {
				t.Fatal("archived or resent a question", len(s.answers.facts), f.attempts.Load())
			}
		})
	}
}

func TestReadFindsAnswerAfterLostResponse(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("lost")
	a.tap("original", h, "Park", "By the river.")
	a.check("SELECT instr(refused,'unconfirmed')>0 FROM landing WHERE owner_message='original'", "1")
	f.mode.Store("visible")
	// Only Pippa is looking. The ordinary T3 read now includes the message.
	waitUntil(t, "answer visible on the other pad", func() bool {
		b.sync("chat", b.chat)
		return b.chat.scalar(t, "SELECT answered_hash FROM topic") == h
	})
	a.check("SELECT t3_message_id FROM landing WHERE owner_message='original'", "message:mcp:client%3Alab:thread-send:jevons-pad-"+a.id+"-original")
	if f.attempts.Load() != 1 {
		t.Fatal("reading sent again")
	}
}

func TestRefusalCanBeCorrected(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("refuse")
	a.tap("original", h, "Park", "By the river.")
	a.check("SELECT instr(refused,'access')>0 FROM landing WHERE owner_message='original'", "1")
	f.mode.Store("up")
	serveAgain(t, &f, &a, &b)
	if f.attempts.Load() != 1 {
		t.Fatal("resubmitted a refusal at startup")
	}
	b.tap("corrected", h, "Park", "By the river.")
	expectAnswered(t, a, b, h)
	id := b.chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='corrected'")
	if id != "message:mcp:client%3Alab:thread-send:jevons-pad-"+b.id+"-corrected" {
		t.Fatal("correction must use the new submission key", id)
	}
	a.check("SELECT t3_message_id FROM landing WHERE owner_message='original'", id)
	m, err := f.server.words.read("original")
	if err != nil {
		t.Fatal(err)
	}
	if known := m.what.T3; known != id {
		t.Fatalf("the next pairing would be told the answer was refused: %q", known)
	}
	if f.landed.Load() != 1 {
		t.Fatal("could not correct refusal")
	}
}

func TestEarlierPadIdentifiesOneChildAndItsFollowups(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	option := record{"label": "Park", "send": "The park.", "then": []record{
		{"ask": "What time?", "label": "Time", "options": []record{{"label": "Noon", "send": "At noon."}}},
		{"ask": "Which side?", "options": []record{{"label": "East"}}},
	}}
	child := record{"id": "where", "ask": "Where?", "options": []record{option}}
	other := record{"id": "other", "ask": "Where else?", "options": []record{option}}
	card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{child, other}}
	showLunch(t, f, a, card)
	whole := digest(encoded(card))
	const steps = "The park. › Time: At noon. › East"
	if got := a.replay("one", whole, "Where?: "+steps); got != "200" {
		t.Fatal("refused the complete path", got)
	}
	b.check("SELECT json_extract(asks,'$[0].answer') IS NOT NULL FROM topic", "1")
	b.check("SELECT json_extract(asks,'$[1].answer') IS NULL FROM topic", "1")
	if got := b.replay("bad", whole, "Where else?: The park."); got != "409" {
		t.Fatal("accepted an incomplete path", got)
	}
	if got := b.replay("two", whole, "Where else?: "+steps); got != "200" {
		t.Fatal("lost the sibling", got)
	}
	if f.landed.Load() != 2 {
		t.Fatal("wrong number of answered questions")
	}
}

func TestSnoozeIsASetOfQuestions(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	where, when := lunchQuestion("Where?"), lunchQuestion("When?")
	where["id"], when["id"] = "where", "when"
	card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{where, when}}
	h := showLunch(t, f, a, card)
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','1h',?,?)", time.Now().UnixMilli(), h)
	a.sync("device", a.dev)
	card["asks"] = []record{when, where}
	showLunch(t, f, b, card)
	b.check("SELECT snoozed_until>0 FROM topic", "1")
	who := lunchQuestion("Who?")
	who["id"] = "who"
	card["asks"] = []record{who, when, where}
	showLunch(t, f, b, card)
	b.check("SELECT snoozed_until FROM topic", "0")
}

func TestRecoveryAcrossPairings(t *testing.T) {
	for _, mode := range []string{"up", "unreadable", "broken history", "missing cursor"} {
		t.Run(mode, func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
			f.mode.Store("lost")
			a.tap("original", h, "Park", "By the river.")
			f.server.Close()
			f.thread.pairAgain(230)
			f.mode.Store(mode)
			serveAgain(t, &f, &b)
			b.sync("device", b.dev)
			if f.landed.Load() != 1 || f.attempts.Load() != 1 {
				t.Fatalf("re-pair sent again: %d attempts, %d messages", f.attempts.Load(), f.landed.Load())
			}
			if mode != "up" {
				b.check("SELECT answered_hash FROM topic", "")
				b.check("SELECT answer_problem!='' FROM topic", "1")
				b.tap("check", h, "Park", "By the river.")
				b.check("SELECT instr(refused,'unconfirmed')>0 FROM landing WHERE owner_message='check'", "1")
				if f.attempts.Load() != 1 {
					t.Fatal("tap sent without complete history")
				}
				f.mode.Store("up")
				b.tap("again", h, "Park", "By the river.")
			}
			b.check("SELECT answered_hash FROM topic", h)
			b.check("SELECT answer_problem FROM topic", "")
			f.thread.Lock()
			defer f.thread.Unlock()
			if f.thread.olderReads < 2 || f.attempts.Load() != 1 {
				t.Fatal("did not settle from earlier pages")
			}
		})
	}
}

func TestUnsentAnswerAfterPairing(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("down")
	a.tap("original", h, "Park", "By the river.")
	f.server.Close()
	f.thread.pairAgain(120)
	f.mode.Store("unreadable")
	serveAgain(t, &f, &b)
	if f.attempts.Load() != 1 {
		t.Fatal("sent without reading")
	}
	f.mode.Store("up")
	b.tap("check", h, "Park", "By the river.")
	b.check("SELECT answered_hash FROM topic", h)
	if f.landed.Load() != 1 {
		t.Fatal("unsent answer stranded")
	}
}

func TestStoredRefusalCanBeCorrected(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("stored refusal")
	a.tap("original", h, "Park", "By the river.")
	a.check("SELECT instr(refused,'access')>0 FROM landing WHERE owner_message='original'", "1")
	f.mode.Store("up")
	serveAgain(t, &f, &a, &b)
	f.mode.Store("lost")
	b.tap("corrected", h, "Park", "By the river.")
	if f.landed.Load() != 1 {
		t.Fatal("T3 replayed the stored rejection")
	}
	f.server.Close()
	f.thread.pairAgain(120)
	f.mode.Store("up")
	serveAgain(t, &f, &a, &b)
	expectAnswered(t, a, b, h)
	b.check("SELECT t3_message_id!='' FROM landing WHERE owner_message='corrected'", "1")
	a.tap("another", h, "Park", "By the river.")
	if f.attempts.Load() != 2 {
		t.Fatal("resubmitted correction")
	}
}

func TestQuestionOrderAtEveryDepth(t *testing.T) {
	for _, part := range []string{"options", "followups", "nested options"} {
		t.Run(part, func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			child := lunchQuestion("Where?")
			child["id"] = "where"
			first := lunchQuestion("Which bank?")
			followups := []record{first, lunchQuestion("Which exit?")}
			options := askList(child["options"])
			options[1]["then"] = followups
			card := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "asks": []record{child}}
			h := showLunch(t, f, a, card)
			a.tap("one", a.chat.scalar(t, "SELECT json_extract(asks,'$[0].ask_hash') FROM topic"), "Park", "By the river.")
			switch part {
			case "options":
				slices.Reverse(options)
			case "followups":
				slices.Reverse(followups)
			case "nested options":
				slices.Reverse(askList(first["options"]))
			}
			showLunch(t, f, b, card)
			b.check("SELECT answered_hash FROM topic", h)
			b.tap("two", b.chat.scalar(t, "SELECT json_extract(asks,'$[0].ask_hash') FROM topic"), "Park", "By the river.")
			if f.landed.Load() != 1 {
				t.Fatal("option reorder sent twice")
			}
		})
	}
}

func TestQuestionTextNormalization(t *testing.T) {
	for _, part := range []string{"edges", "line endings", "NFC", "label", "send", "nested"} {
		t.Run(part, func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			card := lunchQuestion("Café\nWhere?")
			o := askList(card["options"])[1]
			nested := lunchQuestion("Café")
			o["then"] = []record{nested}
			h := showLunch(t, f, a, card)
			a.tap("one", h, "Park", "By the river.")
			switch part {
			case "edges":
				card["ask"] = " Café\nWhere?\t"
			case "line endings":
				card["ask"] = "Café\r\nWhere?"
			case "NFC":
				card["ask"] = "Cafe\u0301\nWhere?"
			case "label":
				o["label"] = " Cafe "
			case "send":
				o["send"] = "On Main Street.\r\n"
			case "nested":
				nested["ask"] = "Cafe\u0301"
			}
			showLunch(t, f, b, card)
			b.check("SELECT answered_hash FROM topic", h)
			card["ask"] = "Café\n Where?"
			showLunch(t, f, b, card)
			b.check("SELECT answered_hash FROM topic", "")
		})
	}
}

func TestPublishedOptionLimits(t *testing.T) {
	for _, level := range []string{"card", "child", "nested"} {
		t.Run(level, func(t *testing.T) {
			f := newFakeT3(t)
			a, _ := twoPads(t, f)
			card := lunchQuestion("Where?")
			q, limit := card, 4
			if level != "card" {
				delete(card, "options")
				q, limit = lunchQuestion("Which?"), 6
				q["id"] = "where"
				card["asks"] = []record{q}
				if level == "nested" {
					next := lunchQuestion("Which street?")
					askList(q["options"])[0]["then"] = []record{next}
					q = next
				}
			}
			var opts []record
			for i := range limit + 1 {
				opts = append(opts, record{"label": fmt.Sprint(i), "send": fmt.Sprint(i)})
			}
			path := filepath.Join(f.server.registry.Root, "topics.json")
			q["options"] = opts[:limit]
			h := showLunch(t, f, a, card)
			if err := CheckTopicFile(path); err != nil {
				t.Fatal(err)
			}
			q["options"] = opts
			writeTopics(t, f.server, []record{card})
			err := CheckTopicFile(path)
			if err == nil || !strings.Contains(err.Error(), "lunch") || !strings.Contains(err.Error(), fmt.Sprintf("%d options", limit+1)) {
				t.Errorf("publisher got %v", err)
			}
			_ = f.server.topics.poll()
			f.server.shareTopics()
			a.check("SELECT instr(error,'options')>0 FROM topic_source", "1")
			a.check("SELECT ask_hash FROM topic", h)
		})
	}
}

func TestPublishedFollowupDepth(t *testing.T) {
	card := lunchQuestion("Where?")
	delete(card, "options")
	child := lunchQuestion("Which?")
	child["id"] = "where"
	card["asks"] = []record{child}
	for depth := 1; depth <= 5; depth++ {
		err := checkQuestionLimits(card)
		if depth <= 4 && err != nil || depth == 5 && err == nil {
			t.Fatalf("depth %d: %v", depth, err)
		}
		next := lunchQuestion("Next?")
		askList(child["options"])[0]["then"] = []record{next}
		child = next
	}
}

func TestLiveThemeTokenStillWorks(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	card := lunchQuestion("Where?")
	old := digest(encoded(card))
	card["kind"] = "theme"
	h := showLunch(t, f, a, card)
	if got := a.oldTap("one", old); got != "200" {
		t.Fatal("the live pad's theme token was refused", got)
	}
	expectAnswered(t, a, b, h)
}

// Wait for an event, never for an estimated network duration. Only a hung
// test can open the barrier early, and that fails the test.
func parkedExchange(t *testing.T, f fakeT3, mode string, first func()) func() {
	t.Helper()
	f.mode.Store(mode)
	done := make(chan struct{})
	go func() { defer close(done); first() }()
	release := sync.OnceFunc(func() { close(f.release); <-done })
	t.Cleanup(release)
	select {
	case <-f.blocked:
	case <-done:
		t.Fatal("the first exchange did not wait on T3")
	case <-time.After(patience):
		t.Fatal("the first exchange did not reach T3")
	}
	return release
}

func finishWhileParked(t *testing.T, release func(), other func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); other() }()
	select {
	case <-done:
	case <-time.After(patience):
		release()
		<-done
		t.Fatal("the second pad's exchange was blocked until T3 was released")
	}
}

func TestIndependentPadWhileAnswerIsChecked(t *testing.T) {
	for _, what := range []string{"pick", "different question", "same question"} {
		t.Run(what, func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			lunch := lunchQuestion("Lunch?")
			dinner := lunchQuestion("Dinner?")
			dinner["id"] = "dinner"
			writeTopics(t, f.server, []record{lunch, dinner})
			projectTopics(t, f.server)
			a.sync("chat", a.chat)
			b.sync("chat", b.chat)
			h := a.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='lunch'")
			other := b.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='dinner'")
			f.mode.Store("down")
			a.tap("original", h, "Park", "By the river.")
			release := parkedExchange(t, f, "park history", func() { a.tap("check", h, "Park", "By the river.") })
			switch what {
			case "pick":
				b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'dinner',100,'tap')")
				finishWhileParked(t, release, func() { b.sync("device", b.dev) })
				a.check(selectedSQL, "dinner")
			case "different question":
				b.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES('other','scratch','On Main Street.',CAST(unixepoch('subsec')*1000 AS INTEGER),'dinner',?,'Cafe')", other)
				done := make(chan struct{})
				go func() { defer close(done); b.sync("device", b.dev) }()
				waitUntil(t, "second answer saved", func() bool { return f.server.words.has("other") })
				if f.landed.Load() != 0 {
					t.Fatal("second answer overtook first")
				}
				release()
				<-done
				a.check("SELECT answered_hash FROM topic WHERE id='dinner'", other)
				b.check("SELECT answered_hash FROM topic WHERE id='dinner'", other)
			case "same question":
				// The pick precedes forwarding in this device exchange. Once
				// it has been taken and the session is free, the second tap
				// must be waiting on the question, with no result of its own.
				b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'dinner',100,'tap')")
				done := make(chan struct{})
				go func() { defer close(done); b.tap("second", h, "Park", "By the river.") }()
				defer func() { release(); <-done }()
				f.server.mu.Lock()
				l := f.server.sessions[b.id]
				f.server.mu.Unlock()
				waitUntil(t, "the same-question waiter should leave its session free", func() bool {
					if !l.mu.TryLock() {
						return false
					}
					defer l.mu.Unlock()
					return l.selectedTopic() == "dinner"
				})
				select {
				case <-done:
					t.Fatal("same question returned before the original")
				default:
				}
				b.check("SELECT count(*) FROM landing WHERE owner_message='second'", "0")
				release()
				<-done
				a.sync("chat", a.chat)
				id := a.chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='check'")
				if id == "" {
					t.Fatal("missing T3 result")
				}
				b.check("SELECT t3_message_id FROM landing WHERE owner_message='second'", id)
				// The selection note runs independently and may still be
				// pending. Count only messages answering this question.
				f.thread.Lock()
				answers := 0
				for _, item := range f.thread.items {
					if body, _ := item["text"].(string); strings.HasSuffix(strings.TrimSuffix(stripRef(body), "\n[topic lunch]"), "By the river.") {
						answers++
					}
				}
				f.thread.Unlock()
				if answers != 1 {
					t.Fatalf("same question produced %d answers", answers)
				}
			}
			release()
			for _, p := range []topicPad{a, b} {
				p.check("SELECT answered_hash FROM topic WHERE id='lunch'", h)
			}
		})
	}
}

func TestPadExchangeWhileAllT3CallsParked(t *testing.T) {
	for _, kind := range []string{"answer", "ordinary message"} {
		t.Run(kind, func(t *testing.T) {
			f := newFakeT3(t)
			a, b := twoPads(t, f)
			h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
			release := parkedExchange(t, f, "park all on send", func() {
				if kind == "answer" {
					a.tap("first", h, "Park", "By the river.")
					return
				}
				a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('first','scratch','Hello',CAST(unixepoch('subsec')*1000 AS INTEGER))")
				a.sync("device", a.dev)
			})
			b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
			finishWhileParked(t, release, func() { b.sync("device", b.dev) })
			a.check(selectedSQL, "lunch")
			release()
			a.check("SELECT t3_message_id!='' FROM landing WHERE owner_message='first'", "1")
		})
	}
}

func TestDifferentAnswerWhileSendParked(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	release := parkedExchange(t, f, "park send", func() { a.tap("first", h, "Park", "By the river.") })
	writeTopics(t, f.server, []record{lunchQuestion("Where tomorrow?")})
	if err := f.server.topics.poll(); err != nil {
		t.Fatal(err)
	}
	// The first answer still belongs to the original question.
	b.sync("device", b.dev)
	b.sync("chat", b.chat)
	next := b.chat.scalar(t, "SELECT ask_hash FROM topic")
	if next == h {
		t.Fatal("new question did not arrive")
	}
	done := make(chan struct{})
	go func() { defer close(done); b.tap("tomorrow", next, "Park", "By the river.") }()
	waitUntil(t, "second answer saved while first is parked", func() bool { return f.server.words.has("tomorrow") })
	if f.landed.Load() != 0 {
		t.Fatal("second answer overtook first")
	}
	release()
	<-done
	if f.landed.Load() != 2 {
		t.Fatal("expected one message per question")
	}
}
