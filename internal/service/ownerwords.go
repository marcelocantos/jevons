// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	_ "embed"
	"errors"
	"iter"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

//go:embed owner.sql
var baseOwnerDDL string

// The rollback reader resolves each schema in its declaring file.
//
//go:embed practice.sql
var ownerPracticeDDL string

var ownerDDL = baseOwnerDDL + "\n" + ownerPracticeDDL

// Anything received from a device is ephemeral (the owner, 2026-12-21): a
// pad can be wiped, and the service's copy of its database is in memory.
// What the owner wrote is therefore written to a table of the service's own
// (owner_words) as it arrives, before T3 is asked to take it, and what
// became of it beside it. A recovered submission needs a new tap.
type ownerWords struct {
	mu          sync.Mutex
	db          *sqlpipe.Database
	version     int
	unavailable bool
	path        string
	original    os.FileInfo
	report      func()
	troubled    atomic.Bool // the storage notice is up
	works       func()      // takes it down
}

// wrote follows every write that committed. The caller holds mu.
func (w *ownerWords) wrote() {
	w.version++
	if w.works != nil && w.troubled.Swap(false) {
		go w.works()
	}
}

type ownerWord struct {
	id, thread, text, pictures string
	request, uploads, binding  string
	lateT3                     string
	attempted, accepted        int64
	// awaited: the message this one rewords is not in T3 yet. passed: a
	// later message has landed since T3 failed to take this one.
	withdrawn, awaited, passed bool
	about, aboutName           string
	topic, askHash, option     string
	resends, revises, was      string
	spoken, replaced           bool
	speaker                    *bool
	writtenAt, since           int64
	pk                         int64 // on the device; 0 when it is gone from there
	what                       landing
}

const landedWordsKept = 24 * time.Hour

// ownerStore is the row in trust.db that says owner.db was made: once it was,
// one that is missing is lost, and is not started again as an empty one.
const ownerStore = "owner.db"

// openOwnerDB opens the owner's own database. trust (nil in a test) is where
// it is written down that there is one.
func openOwnerDB(path string, trust *trustStore) (*sqlpipe.Database, error) {
	if path != ":memory:" {
		// Looked at before it is opened: opening makes the file.
		if info, err := os.Stat(path); errors.Is(err, os.ErrNotExist) || err == nil && info.Size() == 0 {
			made, err := trust.made(ownerStore)
			if err != nil {
				return nil, err
			}
			// A service from before that row left a file beside it.
			if _, seen := os.Stat(path + ".created"); made || seen == nil {
				return nil, errMissingOwner
			} else if !errors.Is(seen, os.ErrNotExist) {
				return nil, seen
			}
		} else if err != nil {
			return nil, err
		}
	}
	db, err := openServiceDB(path, "")
	if err != nil {
		return nil, err
	}
	if err := func() error {
		if path == ":memory:" {
			return db.Migrate(ownerDDL)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
		if err := db.Migrate(ownerDDL); err != nil {
			return err
		}
		return trust.make(ownerStore)
	}(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

var errMissingOwner = errors.New("owner storage missing")

func openOwnerWords(db *sqlpipe.Database) (*ownerWords, error) {
	w := &ownerWords{db: db, version: 1}
	if err := db.Exec(`UPDATE owner_words SET accepted_at = written_at,
 request_id = 'jevons-pad-' || device_id || '-' || id, attempted_at = written_at
 WHERE request_id = ''`); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *ownerWords) has(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	held, err := w.held(w.db.Rows, id)
	if err != nil {
		log.Printf("owner words: %v", err)
	}
	return held
}

// held says the words are here, by rows: the database's or a transaction's.
func (w *ownerWords) held(rows func(string, ...any) iter.Seq[*sqlpipe.Row], id string) (bool, error) {
	for r := range rows("SELECT 1 FROM owner_words WHERE id = ?", id) {
		return r.Err() == nil, r.Err()
	}
	return false, nil
}

// keep writes the words a device has said, all or none.
func (w *ownerWords) keep(dev Device, words []ownerWord) error {
	if len(words) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.present() {
		return errMissingOwner
	}
	err := inTx(w.db, func(tx *sqlpipe.Tx) error {
		for _, m := range words {
			if held, err := w.held(tx.Rows, m.id); err != nil {
				return err
			} else if held {
				continue
			}
			if m.resends != "" {
				// One durable winner, even if two pads chose before either saw it.
				winner := false
				for r := range tx.Rows(`SELECT thread_id,text,pictures,revises,was,topic_id,ask_hash,option,binding,refused FROM owner_words
 WHERE id=? AND refused!='' AND successor='' AND replaced=0 AND withdrawn=0 AND t3_message_id=''`, m.resends) {
					if err := r.Err(); err != nil {
						return err
					}
					sameGrant := m.binding == r.Text(8)
					rebound := m.binding != "" && r.Text(8) != "" && r.Text(9) == specialistUnavailable
					winner = m.thread == r.Text(0) && m.text == r.Text(1) && m.pictures == r.Text(2) && (sameGrant || rebound)
					m.revises, m.was, m.topic, m.askHash, m.option = r.Text(3), r.Text(4), r.Text(5), r.Text(6), r.Text(7)
				}
				if !winner {
					m.replaced = true
					m.what.Refused = "Another choice has already taken its place."
				} else if err := tx.Exec("UPDATE owner_words SET replaced=1,successor=? WHERE id=?", m.id, m.resends); err != nil {
					return err
				}
			}
			if m.withdrawn {
				m.replaced = true
				m.what.Refused = "Withdrawn"
			}
			var speaker any
			if m.speaker != nil {
				speaker = *m.speaker
			}
			if err := tx.Exec(`INSERT INTO owner_words (id, device_id, device_name, thread_id, text, spoken, speaker, written_at,
					pictures, about, about_name, topic_id, ask_hash, option, resends, revises, was, replaced, refused, accepted_at, request_id, t3_message_id, landed_at, withdrawn, binding)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
				m.id, dev.ID, dev.Name, m.thread, m.text, m.spoken, speaker, m.writtenAt,
				m.pictures, m.about, m.aboutName, m.topic, m.askHash, m.option, m.resends, m.revises, m.was, m.replaced, m.what.Refused, time.Now().UnixMilli(), padRequestID(dev.ID, m.id), m.what.T3, m.what.At, m.withdrawn, m.binding); err != nil {
				return err
			}

		}
		return nil
	})
	if err != nil {
		return err
	}
	w.wrote()
	return nil
}

// settle writes what became of a message. One that landed stays landed.
func (w *ownerWords) settle(id string, what landing) error {
	if what.At == 0 && what.T3 != "" {
		what.At = time.Now().UnixMilli()
	}
	return w.change(id, `UPDATE owner_words SET t3_message_id=?,landed_at=?,refused=?,trying_since=0 WHERE id=? AND t3_message_id='' AND replaced=0 AND withdrawn=0`, what.T3, what.At, what.Refused, id)
}

func (w *ownerWords) trying(id string, since int64) error {
	return w.change(id, "UPDATE owner_words SET trying_since=? WHERE id=? AND trying_since!=?", since, id, since)
}

func (w *ownerWords) withdraw(id string) error {
	return w.change(id, "UPDATE owner_words SET withdrawn=1,replaced=1,refused='Withdrawn',trying_since=0 WHERE id=? AND t3_message_id=''", id)
}

func (w *ownerWords) change(id, sql string, args ...any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.present() {
		return errMissingOwner
	}
	if held, err := w.held(w.db.Rows, id); err != nil {
		return err
	} else if !held {
		return errors.New("unknown submission")
	}
	if err := w.db.Exec(sql, args...); err != nil {
		if w.report != nil {
			w.report()
		}
		return err
	}
	w.wrote()
	return nil
}

// waiting is whether any of one device's words have no outcome; an empty
// device means any device's.
func (w *ownerWords) waiting(device string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for r := range w.db.Rows("SELECT 1 FROM owner_words WHERE (? = '' OR device_id = ?) AND replaced=0 AND t3_message_id = '' AND refused = '' LIMIT 1", device, device) {
		return true, r.Err()
	}
	return false, nil
}

// hold ends the wait of what cannot be sent again by name (redeliver.go)
// when its device's exchange is lost; a later sync of the same facts is not
// another tap. What can be stays waiting and goes out by itself. An empty
// device means every pad at startup.
func (w *ownerWords) hold(device string, paired time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	var held []string
	for r := range w.db.Rows(`UPDATE owner_words SET refused = ?, trying_since = 0
 WHERE t3_message_id = '' AND refused = '' AND (? = '' OR device_id = ?)
 AND NOT (replaced=0 AND withdrawn=0 AND pictures='' AND topic_id='' AND revises='' AND accepted_at>?
 AND (attempted_at=0 AND abs(accepted_at-written_at)<? OR attempted_at>0 AND attempted_at>=?)) RETURNING id`,
		unconfirmedMessage, device, device, now.Add(-deliverWithin).UnixMilli(), forwardLimit.Milliseconds(), paired.UnixMilli()) {
		if err := r.Err(); err != nil {
			return err
		}
		held = append(held, r.Text(0))
	}
	for _, id := range held {
		log.Printf("submission %s unconfirmed: its device went away", digest(id))
	}
	w.version++
	return nil
}

const notTakenYet = "T3 has not taken it yet; trying again."

// waitingProblem is what a pad is told of a message still on its way.
func waitingProblem(since int64, passed bool, why string) string {
	switch {
	case since == 0:
		return ""
	case passed:
		return "Not sent yet: " + cmp.Or(why, "T3 has not taken it") + ". Later messages went ahead. The Mac keeps trying."
	case why != "":
		return "Not sent yet: " + why + ". The Mac keeps trying."
	}
	return notTakenYet
}

// passedOver marks what T3 has failed to take and id, written after it,
// has now overtaken: it holds nothing back from here on.
func (w *ownerWords) passedOver(id string) error {
	return w.change(id, `UPDATE owner_words SET passed=1 WHERE passed=0 AND t3_message_id='' AND refused='' AND replaced=0 AND withdrawn=0
 AND trying_since!=0 AND (thread_id,1)=(SELECT thread_id,1 FROM owner_words WHERE id=?1) AND pk<(SELECT pk FROM owner_words WHERE id=?1)`, id)
}

func (w *ownerWords) why(id, why string) error {
	return w.change(id, "UPDATE owner_words SET waiting_why=? WHERE id=? AND waiting_why!=?", why, id, why)
}

// problem is what a pad is told of id now.
func (w *ownerWords) problem(id string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for r := range w.db.Rows("SELECT trying_since,passed,waiting_why FROM owner_words WHERE id=?", id) {
		if err := r.Err(); err != nil {
			return "", err
		}
		return waitingProblem(r.Int64(0), r.Int64(1) != 0, r.Text(2)), nil
	}
	return "", nil
}

// writeOwnerWords writes the words T3 may not have to this pad's chat
// database when it holds an older version. The caller holds l.mu.
func (l *session) writeOwnerWords() error {
	if l.user == nil || l.user.service.words == nil || l.chat == nil {
		return nil
	}
	if err := l.copyOwnerWords(l.user.service.words); err != nil {
		return err
	}
	// Projecting a recovered answer can settle a landing and acquire
	// the words lock again. Only hold the session lock here.
	return l.projectTopics()
}

// unsentName is the title and badge of the card for a message that was not
// sent: its own first words and when it was written, so that two of them are
// two on the strip.
func unsentName(text string, at int64) (title, badge string) {
	words := strings.Join(strings.Fields(noticeShownOnly(text)), " ")
	first := func(n int) string {
		if r := []rune(words); len(r) > n {
			return strings.TrimSpace(string(r[:n])) + "…"
		}
		return words
	}
	title, badge = "Message not sent, "+time.UnixMilli(at).In(time.Local).Format("3:04 pm"), "Not sent"
	if words != "" {
		title, badge = title+": “"+first(60)+"”", badge+": “"+first(20)+"”"
	}
	return title, badge
}

func (l *session) copyOwnerWords(w *ownerWords) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.version == l.wordsWritten {
		return nil
	}
	type row struct {
		pk   int64
		args []any
	}
	var rows []row
	var pks []int64
	failed := map[string]contextTopic{}
	// Replacements are new submissions of the same words. Keep one
	// warning through a retry, until the replacement lands or is dismissed.
	roots := map[string]string{}
	for r := range w.db.Rows(`SELECT pk, id, device_id, thread_id, text, spoken, written_at, pictures, about, about_name, replaced,
			t3_message_id, landed_at, refused, trying_since, resends, passed, waiting_why FROM owner_words WHERE (t3_message_id = '' OR landed_at >= ?) AND (topic_id = '' AND revises = '' OR refused != '') ORDER BY pk`, time.Now().Add(-landedWordsKept).UnixMilli()) {
		if err := r.Err(); err != nil {
			return err
		}
		id, prior := r.Text(1), r.Text(15)
		root := cmp.Or(roots[prior], prior, id)
		roots[id] = root
		if r.Text(11) == "" && r.Int64(10) == 0 && r.Text(3) == l.user.service.config.Thread {
			key := "context:send/" + digest(root)
			if r.Text(13) != "" {
				// Each refusal is a state of its own: put away once, the card is
				// back when a retry is refused too. While a retry is under way it
				// is still about the refusal before it.
				title, badge := unsentName(r.Text(4), r.Int64(6))
				failed[key] = contextTopic{Title: title, Badge: badge, Purpose: "warning", Action: "message:" + id, Raised: r.Int64(6), Kind: noticeState, Revision: id}
			} else if prior != "" {
				failed[key] = contextTopic{Title: "Sending again", Badge: "Sending", Purpose: "work", Action: "message:" + id, Raised: r.Int64(6), Kind: noticeState, Revision: prior}
			}
		}
		problem := waitingProblem(r.Int64(14), r.Int64(16) != 0, r.Text(17))
		pks = append(pks, r.Int64(0))
		rows = append(rows, row{r.Int64(0), []any{r.Int64(0), r.Text(1), r.Text(2), r.Text(3), r.Text(4), r.Int64(5), r.Int64(6),
			r.Text(7), r.Text(8), r.Text(9), r.Int64(10), r.Text(11), r.Int64(12), r.Text(13), problem}})
	}
	// A landing with a T3 message never changes; look up only the others.
	open := []string{}
	for r := range l.chat.db.Rows("SELECT owner_message FROM landing WHERE t3_message_id=''") {
		if err := r.Err(); err != nil {
			return err
		}
		open = append(open, r.Text(0))
	}
	err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		// Two simultaneous Send again taps can have different local ids.
		// Each landing projects the outcome of the single chosen successor.
		for r := range w.db.Rows(`SELECT m.id,chosen.t3_message_id,chosen.landed_at,chosen.refused,chosen.trying_since,chosen.passed,chosen.waiting_why
 FROM owner_words AS m LEFT JOIN owner_words AS prior
 ON prior.id=m.resends AND m.replaced=1 AND m.withdrawn=0
 AND (prior.thread_id,prior.text,prior.pictures)=(m.thread_id,m.text,m.pictures)
 JOIN owner_words AS chosen ON chosen.id=coalesce(nullif(prior.successor,''),m.id)
 WHERE m.id IN (SELECT value FROM json_each(?)) AND (chosen.t3_message_id!='' OR chosen.refused!='' OR chosen.trying_since!=0)`, encoded(open)) {
			if err := r.Err(); err != nil {
				return err
			}
			since := r.Int64(4)
			if r.Text(1) != "" || r.Text(3) != "" {
				since = 0
			}
			problem := waitingProblem(since, r.Int64(5) != 0, r.Text(6))
			if err := tx.Exec("UPDATE landing SET t3_message_id=?,landed_at=?,refused=?,trying_since=?,problem=? WHERE owner_message=? AND (t3_message_id,landed_at,refused,trying_since,problem) IS NOT (?,?,?,?,?)", r.Text(1), r.Int64(2), r.Text(3), since, problem, r.Text(0), r.Text(1), r.Int64(2), r.Text(3), since, problem); err != nil {
				return err
			}
		}
		if err := tx.Exec("DELETE FROM owner_words WHERE pk NOT IN (SELECT value FROM json_each(?))", encoded(append([]int64{}, pks...))); err != nil {
			return err
		}
		for _, r := range rows {
			if err := tx.Exec(`INSERT INTO owner_words (pk, id, device_id, thread_id, text, spoken, written_at, pictures, about, about_name, replaced,
					t3_message_id, landed_at, refused, problem)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET (id, device_id, thread_id, text, spoken, written_at, pictures, about, about_name, replaced,
						t3_message_id, landed_at, refused, problem)
					= (excluded.id, excluded.device_id, excluded.thread_id, excluded.text, excluded.spoken, excluded.written_at, excluded.pictures,
						excluded.about, excluded.about_name, excluded.replaced, excluded.t3_message_id, excluded.landed_at, excluded.refused, excluded.problem)
				WHERE (owner_words.id, owner_words.replaced, owner_words.t3_message_id, owner_words.refused, owner_words.problem)
					IS NOT (excluded.id, excluded.replaced, excluded.t3_message_id, excluded.refused, excluded.problem)`, r.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		if l.feed != nil {
			if err := l.feed.replaceContext("context:send/", true, failed); err != nil {
				return err
			}
		}
		l.wordsWritten = w.version
	}
	return err
}

// shareOwnerWords writes them to every open session's database.
func (s *Server) shareOwnerWords() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		if !l.closed {
			if err := l.writeOwnerWords(); err != nil {
				s.storageProblem()
			}
		}
	}
}
