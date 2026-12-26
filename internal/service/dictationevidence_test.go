// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A pad's dictation evidence as the bundle writes it (facts.luau), read by
// the service with its own owner.db.
type evidencePad struct {
	l     *session
	owner *dictationEvidence
}

func openEvidence(t *testing.T) *dictationEvidence {
	t.Helper()
	db, err := openOwnerDB(filepath.Join(t.TempDir(), "owner.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &dictationEvidence{db: db, mu: &sync.Mutex{}}
}

func newEvidencePad(t *testing.T, e *dictationEvidence, name string) evidencePad {
	t.Helper()
	s := &Server{evidence: e}
	return evidencePad{owner: e, l: &session{device: clientLink(t, topicDeviceDDL(t), true),
		user: &personal{service: s, dev: Device{ID: name}}, deviceColumns: map[string]map[string]bool{}}}
}

// says is one dictation that went into one message, as the pad writes it.
func (p evidencePad) says(t *testing.T, dictation, message, raw, composed, sent string, at int64) {
	t.Helper()
	p.l.device.write(t, `INSERT INTO dictation (id, thread_id, started_at, route, outcome, raw, raw_final, composed, model, cleanup, tokens)
		VALUES (?, 'scratch', ?, 'direct', 'stopped', ?, 1, ?, 'soniox stt-rt-v6', 1, '{"spans":[],"doubts":[]}')
		ON CONFLICT(id) DO NOTHING`, dictation, at-2000, raw, composed)
	if sent != "" {
		p.l.device.write(t, `INSERT INTO owner_message (id, thread_id, text, written_at) VALUES (?, 'scratch', ?, ?)
			ON CONFLICT(id) DO NOTHING`, message, sent, at)
	}
	p.l.device.write(t, `INSERT INTO dictation_message (dictation_id, message_id, ordinal, span_from, span_to, at)
		VALUES (?, ?, (SELECT count(*) + 1 FROM dictation_message WHERE message_id = ?), 0, ?, ?)`, dictation, message, message, len(composed), at)
}

func (p evidencePad) take(t *testing.T) {
	t.Helper()
	if err := p.l.takeDictationEvidence(); err != nil {
		t.Fatal(err)
	}
}

func (e *dictationEvidence) rows(t *testing.T, q string, args ...any) []string {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for r := range e.db.Rows(q, args...) {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		out = append(out, r.Text(0))
	}
	return out
}

const evidenceLine = `SELECT dictation_id || '|' || message_id || '|' || ordinal || '|' || model || '|' || cleanup || '|' || raw_final
 || '|' || changed || '|' || raw || '|' || composed || '|' || sent || '|' || withheld FROM dictation_evidence ORDER BY pk`

// What the recogniser wrote, what the dictation left and what was sent are
// kept on the Mac for every message that names a dictation: the ones the
// owner changed, and the ones they did not, which are the controls.
func TestDictationEvidenceIsKeptWithItsControls(t *testing.T) {
	e := openEvidence(t)
	pad := newEvidencePad(t, e, "fold")
	now := time.Now().UnixMilli()
	pad.says(t, "d1", "m1", "I need uh hammer", "I need a hammer", "I need a hammer", now)
	pad.says(t, "d2", "m2", "Ask Solo Mun today", "Ask Solo Mun today", "Ask Solomon today", now)
	// One message from two dictations.
	pad.says(t, "d3", "m3", "First part.", "First part.", "First part. Second part.", now)
	pad.says(t, "d4", "m3", "Second part.", "Second part.", "", now)
	// A dictation whose words in the draft were not kept is read by what it heard.
	pad.says(t, "d5", "m5", "Turn it of", "", "Turn it off", now)
	pad.take(t)
	want := []string{
		"d1|m1|1|soniox stt-rt-v6|1|1|0|I need uh hammer|I need a hammer|I need a hammer|",
		"d2|m2|1|soniox stt-rt-v6|1|1|1|Ask Solo Mun today|Ask Solo Mun today|Ask Solomon today|",
		"d3|m3|1|soniox stt-rt-v6|1|1|0|First part.|First part.|First part. Second part.|",
		"d4|m3|2|soniox stt-rt-v6|1|1|0|Second part.|Second part.|First part. Second part.|",
		"d5|m5|1|soniox stt-rt-v6|1|1|1|Turn it of||Turn it off|",
	}
	if got := e.rows(t, evidenceLine); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("kept\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Read again, and by a session that starts over (the service restarted):
	// each row is there once.
	pad.take(t)
	pad.l.evidenceSeen = 0
	pad.take(t)
	if got := e.rows(t, "SELECT count(*) FROM dictation_evidence"); got[0] != "5" {
		t.Fatalf("%s rows after reading the same rows again", got[0])
	}
	// The same ids from another device are that device's own.
	other := newEvidencePad(t, e, "ipad")
	other.says(t, "d1", "m1", "Another device", "Another device", "Another device", now)
	other.take(t)
	if got := e.rows(t, "SELECT device_id FROM dictation_evidence WHERE dictation_id = 'd1' ORDER BY device_id"); strings.Join(got, ",") != "fold,ipad" {
		t.Fatalf("d1 is kept for %v", got)
	}
}

// The pad is wiped (its words go after 72 hours anyway, and the service's
// copy of its database is in memory): what was kept is still in owner.db
// when it is opened again.
func TestDictationEvidenceOutlastsThePad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owner.db")
	db, err := openOwnerDB(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := &dictationEvidence{db: db, mu: &sync.Mutex{}}
	pad := newEvidencePad(t, e, "fold")
	pad.says(t, "d1", "m1", "I need uh hammer", "I need a hammer", "I need a hammer", time.Now().UnixMilli())
	pad.take(t)
	// A dictation whose words have already left the pad has nothing to keep.
	pad.l.device.write(t, "UPDATE dictation SET raw = NULL, composed = NULL, tokens = NULL")
	pad.says(t, "d1", "m9", "", "", "Typed later", time.Now().UnixMilli())
	pad.take(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openOwnerDB(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	again := &dictationEvidence{db: db, mu: &sync.Mutex{}}
	if got := again.rows(t, "SELECT message_id || ':' || raw FROM dictation_evidence"); strings.Join(got, ",") != "m1:I need uh hammer" {
		t.Fatalf("after the pad is gone and the database reopened: %v", got)
	}
}

// Words that could be a secret are never kept, here as on the pad: the
// row stands without them, so the counts still add up.
func TestDictationEvidenceWithholdsWhatMayBeSecret(t *testing.T) {
	e := openEvidence(t)
	pad := newEvidencePad(t, e, "fold")
	now := time.Now().UnixMilli()
	for i, text := range []string{
		"my card ends 4 4 1 2",
		"the code is 9931",
		"mail lee@example.com about it",
		"export API_TOKEN=sk-live-0123456789abcdef0123456789abcdef",
		"run `rm` there",
		strings.Repeat("a long dictation ", 600),
	} {
		id := string(rune('a' + i))
		// In what was heard, in what was left, and in what was sent.
		pad.says(t, "r"+id, "mr"+id, text, "ordinary words", "ordinary words", now)
		pad.says(t, "c"+id, "mc"+id, "ordinary words", text, "ordinary words", now)
		pad.says(t, "s"+id, "ms"+id, "ordinary words", "ordinary words", text, now)
	}
	pad.says(t, "ok", "mok", "T3 took 2 hours", "T3 took 2 hours", "T3 took 2 hours", now)
	pad.take(t)
	if got := e.rows(t, "SELECT dictation_id FROM dictation_evidence WHERE withheld = '' ORDER BY pk"); strings.Join(got, ",") != "ok" {
		t.Fatalf("kept with their words: %v", got)
	}
	if got := e.rows(t, "SELECT count(*) FROM dictation_evidence WHERE withheld != '' AND raw || composed || sent || tokens = ''"); got[0] != "18" {
		t.Fatalf("%s rows stand without their words, want 18", got[0])
	}
	if got := e.rows(t, "SELECT DISTINCT withheld FROM dictation_evidence WHERE dictation_id LIKE '_f'"); strings.Join(got, ",") != "long" {
		t.Fatalf("a dictation too long to keep is %v", got)
	}
}

// The words are kept thirty days, by the earlier of the two clocks, and the
// table never grows past its cap.
func TestDictationEvidenceWordsExpire(t *testing.T) {
	e := openEvidence(t)
	pad := newEvidencePad(t, e, "fold")
	now := time.Now()
	old := now.Add(-dictationEvidenceKeep - time.Hour).UnixMilli()
	pad.says(t, "old", "m1", "I need uh hammer", "I need a hammer", "I need the hammer", old)
	pad.says(t, "new", "m2", "It is here", "It is here", "It is here", now.Add(-time.Hour).UnixMilli())
	// A device whose clock is a year ahead does not keep its words a year longer.
	pad.says(t, "ahead", "m3", "Clock ahead", "Clock ahead", "Clock ahead", now.Add(365*24*time.Hour).UnixMilli())
	pad.take(t)
	e.pruned = time.Time{}
	if err := e.prune(now); err != nil {
		t.Fatal(err)
	}
	got := e.rows(t, "SELECT dictation_id || ':' || withheld || ':' || changed || ':' || raw || sent FROM dictation_evidence ORDER BY pk")
	if strings.Join(got, ",") != "old:expired:1:,new::0:It is hereIt is here,ahead::0:Clock aheadClock ahead" {
		t.Fatalf("after thirty days: %v", got)
	}
	e.pruned = time.Time{}
	if err := e.prune(now.Add(dictationEvidenceKeep + time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := e.rows(t, "SELECT count(*) FROM dictation_evidence WHERE raw || composed || sent || tokens != ''"); got[0] != "0" {
		t.Fatalf("%s rows still have words thirty days on", got[0])
	}
	// Pruning is not done at every exchange.
	if err := e.prune(now.Add(dictationEvidenceKeep + 2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !e.pruned.Equal(now.Add(dictationEvidenceKeep + time.Minute)) {
		t.Fatal("pruned again within the hour")
	}
	// The cap: the oldest rows go.
	e.mu.Lock()
	err := e.db.Exec(`INSERT INTO dictation_evidence (pk, device_id, dictation_id, message_id, ordinal, span_from, span_to, started_at, sent_at,
		route, model, cleanup, raw_final, changed, raw, composed, sent, tokens) VALUES (?, 'fold', 'cap', 'cap', 1, 0, 0, 0, ?, '', '', 0, 0, 0, '', '', '', '')`,
		maxDictationEvidence+2, now.UnixMilli())
	e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	e.pruned = time.Time{}
	if err := e.prune(now); err != nil {
		t.Fatal(err)
	}
	if got := e.rows(t, "SELECT dictation_id FROM dictation_evidence ORDER BY pk"); strings.Join(got, ",") != "ahead,cap" {
		t.Fatalf("over the cap, kept %v", got)
	}
}

// A pad on an earlier bundle has none of these columns: nothing is read,
// and nothing fails.
func TestDictationEvidenceFromAnEarlierBundle(t *testing.T) {
	e := openEvidence(t)
	s := &Server{evidence: e}
	l := &session{device: clientLink(t, `CREATE TABLE dictation (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, started_at INTEGER NOT NULL);`, true),
		user: &personal{service: s, dev: Device{ID: "old"}}, deviceColumns: map[string]map[string]bool{}}
	if err := l.takeDictationEvidence(); err != nil {
		t.Fatal(err)
	}
	if got := e.rows(t, "SELECT count(*) FROM dictation_evidence"); got[0] != "0" {
		t.Fatal("rows from a pad that writes none")
	}
}
