// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A conversation's history outgrows any whole-file cap. The service must
// still open, each send must add one line rather than rewrite the history,
// and an earlier build's files must carry over untouched.
func TestHistoryOutgrowsTheFileCapAndStillOpens(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	legacyMessages := filepath.Join(root, "messages-"+digest("scratch")+".json")
	legacyChoices := filepath.Join(root, "choices-"+digest("scratch")+".json")
	if err := save(legacyMessages, map[string]receipt{"k1": {ID: "m1", Body: "one"}, "k2": {ID: "m2", Body: "two", EditOf: "m1", Was: "one"}}); err != nil {
		t.Fatal(err)
	}
	lunchForHistory := record{"id": "routes", "ask": "Which route?"}
	otherForHistory := record{"id": "lunch", "ask": "Where?"}
	if err := save(legacyChoices, []legacyChoice{{Topic: "routes", Hash: wholeCardToken(lunchForHistory), ID: "m2", Body: "two", Settled: true}, {Topic: "lunch", Hash: wholeCardToken(otherForHistory), Settled: true}}); err != nil {
		t.Fatal(err)
	}
	before := map[string][]byte{}
	for _, p := range []string{legacyMessages, legacyChoices} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		before[p] = b
	}

	if _, err := MigrateAnswers(legacyChoices, strings.NewReader(encoded(topicFile{Topics: []record{lunchForHistory, otherForHistory}}))); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.receipts) != 2 || s.byID["m2"].EditOf != "m1" || s.byID["m2"].Was != "one" {
		t.Fatal("earlier receipts not carried over", s.receipts)
	}
	if len(s.answers.facts) != 2 || s.answered(identity("routes", lunchForHistory, false)).ID != "m2" {
		t.Fatal("earlier answers not carried over")
	}
	history := s.historyPath()
	long := strings.Repeat("x", 65536)
	for i := 0; i < 80; i++ {
		fi, err := os.Stat(history)
		if err != nil {
			t.Fatal(err)
		}
		rec, _ := json.Marshal(receiptRecord{fmt.Sprint("long", i), receipt{ID: fmt.Sprint("ml", i), Body: long}})
		if err := s.remember(fmt.Sprint("long", i), receipt{ID: fmt.Sprint("ml", i), Body: long}); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(history)
		if err != nil {
			t.Fatal(err)
		}
		if after.Size()-fi.Size() != int64(len(rec)+1) || !os.SameFile(fi, after) {
			t.Fatal("a send rewrote the history instead of adding one record", fi.Size(), after.Size())
		}
	}
	q := questionID{Topic: "routes", Hash: "h3"}
	a := answer{questionID: q, Device: "fold", Name: "Fold", Body: "nine", Message: "a9"}
	if err := (journal{s.answersPath()}).append(a); err != nil {
		t.Fatal(err)
	}
	a.ID, a.Settled = "m9", true
	if err := (journal{s.answersPath()}).append(a); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if fi, _ := os.Stat(history); fi.Size() <= privateFileMax {
		t.Fatal("history did not pass the whole-file cap", fi.Size())
	}
	for p, b := range before {
		now, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(now, b) {
			t.Fatal("earlier file changed", p, err)
		}
	}

	s, err = Open(root)
	if err != nil {
		t.Fatal("service no longer opens with a long history:", err)
	}
	if len(s.receipts) != 82 || s.byID["ml79"].Body != long {
		t.Fatal("long history lost receipts", len(s.receipts))
	}
	if c := s.answered(q); len(s.answers.facts) != 3 || c.ID != "m9" || !c.Settled {
		t.Fatal("answer journal did not fold to the latest state", c)
	}
	s.Close()

	// A crash part-way through a write leaves a line without its newline.
	// The service drops it, opens, and the next send lands on a clean line.
	good, _ := os.Stat(history)
	f, err := os.OpenFile(history, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"Key":"torn","ID":"mt","Bo`)
	f.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal("torn tail stopped the service:", err)
	}
	if fi, _ := os.Stat(history); fi.Size() != good.Size() {
		t.Fatal("torn tail not removed", fi.Size(), good.Size())
	}
	if err := s.remember("after", receipt{ID: "ma", Body: "after"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if got, err := readReceipts(history); err != nil || got["after"].ID != "ma" || len(got) != 83 {
		t.Fatal("send after a torn tail was not kept", len(got), err)
	}

	// Damage in the middle is not a crash artefact: the service refuses to
	// open and says where, rather than dropping history silently.
	f, err = os.OpenFile(history, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("not json\n")
	f.Close()
	if s, err = Open(root); err == nil || !strings.Contains(err.Error(), "unreadable record") {
		if s != nil {
			s.Close()
		}
		t.Fatal("damaged history opened silently", err)
	}
}

// Spoken output is capped per day as well as per month, as the live service is.
func TestSpeechDailyCap(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	s := &Server{registry: Registry{Root: root}, config: Config{MonthlyCharacters: 100, DailyCharacters: 10}}
	if !s.reserve(0, 8) || s.reserve(0, 5) || !s.reserve(0, 2) || s.reserve(0, 1) {
		t.Fatal("the daily cap did not hold at 10 characters")
	}
	s.config.DailyCharacters = 0
	if !s.reserve(0, 50) || s.reserve(0, 41) {
		t.Fatal("without a daily cap only the monthly cap applies")
	}
}

// Build a receipt file from the release before owner storage.
func (s *Server) remember(key string, sent receipt) error {
	s.history.Lock()
	defer s.history.Unlock()
	if err := (journal{s.historyPath()}).append(receiptRecord{key, sent}); err != nil {
		return err
	}
	s.receipts[key] = sent
	s.byID[sent.ID] = sent
	return nil
}
