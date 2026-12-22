// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"

	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/trend"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The feed is shared by every session of the conversation. A device
// contributes only its own choices. No operation holding the feed lock
// acquires a session lock. Each session projects the latest revision.
type topicFeed struct {
	// problems are the topic file's standing problems, logged as they
	// appear and clear.
	problems problemLog
	mu       sync.Mutex
	server   *Server // nil in the lab
	path     string
	file     os.FileInfo
	source   topicFile
	state    topicState
	problem  string
	revision uint64

	// Only the selection watcher calls T3. A slow call must never
	// hold the feed lock or a pad's database lock.
	notify     chan struct{}
	lastChange selectionChange
	retry      sendRetry
	refused    bool
}

type topicFile struct {
	Topics       []record
	questions    map[string]questionSet
	Focus        string
	Icons, Links record
	// Read and ignored. The agent used to clear the owner's selection with
	// this stamp; a topic the owner chose by hand now stands until the owner
	// ends it or the topic is retired (pick.manual). Files that still carry
	// the field are fine.
	ClearAt int64 `json:"clear_selection_at"`
}

type pick struct {
	ID, Device, How, ClearedBy string
	At                         int64
}

// manual is a topic the owner chose by hand. Pads write only taps (and
// answer dismissals, which name no topic), so every selection with a topic
// is manual. It stands until the owner clears it or picks another, or the
// topic itself is retired (expire, resolveContext, a dismissed context
// topic). The agent's clear_selection_at never ends it.
func (p pick) manual() bool {
	return p.ID != "" && p.ClearedBy == ""
}

// retired is the stamp of the clear that ends this selection because its
// topic is gone. It is a place in the sequence of choices, one after the
// selection it ends, and never the service's wall clock: a hand pick of a
// live topic made after the one it replaces must always beat the clear, even
// if the pick reaches the service late or the pad's clock is behind. (Applet
// topics come and go every few seconds; a service-clock stamp declined the
// owner's pick of a new run because the old run had just ended, 2026-12-22.)
func (p pick) retired() int64 {
	return p.At + 1
}

type snooze struct {
	Device, Hash string
	At, Until    int64
	Dismissed    bool
}

type topicState struct {
	Builds    map[string]padBuild
	Trials    map[string]trial
	Context   map[string]contextTopic
	Imported  bool
	Selection pick
	Snoozes   map[string]snooze
	Change    selectionChange
}

// Only the most recent change of subject matters to the agent. Tapping
// the same subject on the other pad updates Selection but leaves Change
// alone, including the identity T3 uses to deduplicate a lost response.
type selectionChange struct {
	At                                int64
	Device, Name, From, To, MessageID string
}

func openTopicFeed(s *Server) (*topicFeed, error) {
	f := &topicFeed{server: s, notify: make(chan struct{}, 1), path: filepath.Join(s.registry.Root, "topic-state-"+digest(s.config.Thread)+".json")}
	if err := readPrivate(f.path, &f.state); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return f, nil
}

// Publish only after durable storage has accepted the change.
func (f *topicFeed) commit(next topicState) error {
	if next.Selection.ClearedBy == "agent" {
		next.Change = selectionChange{}
	}
	if f.path != "" {
		if err := save(f.path, next); err != nil {
			return err
		}
	}
	f.state = next
	f.revision++
	return nil
}

func askList(v any) []record {
	switch asks := v.(type) {
	case []record:
		return asks
	case []any:
		out := make([]record, 0, len(asks))
		for _, raw := range asks {
			if q, ok := raw.(record); ok {
				out = append(out, q)
			}
		}
		return out
	default:
		return nil
	}
}

func (f *topicFeed) poll() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.server
	path := s.config.Topics
	if path == "" {
		path = filepath.Join(s.registry.Root, "topics.json")
	}
	var fi os.FileInfo
	var err error
	if s.config.Topics != "" && (trend.Protected(path) || !trend.LocalDir(filepath.Dir(path))) {
		err = errors.New("shared topics must be in a local directory without symlinks")
	} else {
		fi, err = os.Lstat(path)
	}
	missing := os.IsNotExist(err)
	same := fi != nil && f.file != nil && os.SameFile(fi, f.file) && fi.ModTime() == f.file.ModTime() && fi.Size() == f.file.Size()
	if same && f.problem == "" || (missing && f.file == nil && f.revision > 0 && f.problem == "") {
		return f.expire()
	}
	var file topicFile
	if missing {
		err = nil
	} else if err == nil {
		if s.config.Topics != "" {
			err = readShared(path, &file)
		} else {
			err = readPrivate(path, &file)
		}
	}
	file.questions = make(map[string]questionSet)
	seen := map[string]bool{}
	f.problems.begin()
	for _, topic := range file.Topics {
		id, _ := topic["id"].(string)
		if id == "" || contextual(id) || seen[id] {
			err = errors.New("invalid topic id")
			break
		}
		seen[id] = true
		if err != nil {
			break
		}
		if err = checkQuestionLimits(topic); err != nil {
			break
		}
		if trialKey(topic) != "" {
			topic["state"] = "waiting_on_owner"
			if ask, _ := topic["ask"].(string); ask == "" {
				topic["ask"] = "Does it work?"
			}
			topic["options"] = []any{record{"label": "Yes, it works", "send": "Yes, it works"}, record{"label": "Still wrong", "send": "Still wrong"}}
			delete(topic, "asks")
		}
		for _, problem := range prepareTopicLinks(topic) {
			f.problems.seen(problem)
		}
		file.questions[id] = identifyQuestions(topic)
	}
	if err != nil {
		if f.problem != err.Error() {
			f.problem = err.Error()
			f.revision++
			return err
		}
		return nil
	}
	if err := CheckTopics(file.Topics); err != nil {
		// A missing result is for the clerk to fix. Keep the other topics visible.
		f.problems.seen(err.Error())
	}
	f.problems.settle(time.Now())
	if !seen[file.Focus] {
		file.Focus = ""
	}
	prev := f.source
	f.source = file
	if err = f.expire(); err != nil {
		f.source = prev
		return err
	}
	f.file = fi
	f.problem = ""
	f.revision++
	return nil
}

// A snooze belongs to the question set. Keep its timestamp after expiry so
// an old replica cannot put the question away again.
func (f *topicFeed) expire() error {
	now := time.Now().UnixMilli()
	next := f.state
	changed := false
	if len(next.Snoozes) == 0 && next.Selection.ID == "" {
		if changed {
			return f.commit(next)
		}
		return nil
	}
	hashes := map[string]string{}
	for _, t := range f.source.Topics {
		hashes[t["id"].(string)], _ = t["ask_hash"].(string)
	}
	for id, c := range next.Context {
		hashes[id] = c.Hash
	}
	cloned := false
	for id, w := range next.Snoozes {
		if w.Until > 0 && (w.Until <= now || hashes[id] != w.Hash) {
			if !cloned {
				cloned = true
				next.Snoozes = maps.Clone(next.Snoozes)
			}
			w.Until = 0
			next.Snoozes[id] = w
			changed = true
		}
	}
	if id := next.Selection.ID; id != "" && hashes[id] == "" {
		next.Selection = pick{At: next.Selection.retired(), ClearedBy: "agent"}
		changed = true
	}
	if changed {
		return f.commit(next)
	}
	return nil
}

const topicCadence = 250 * time.Millisecond

func (s *Server) watchTopics(ctx context.Context) {
	tick := time.NewTicker(topicCadence)
	defer tick.Stop()
	var projected uint64
	var registry os.FileInfo
	path := filepath.Join(s.registry.Root, "devices.json")
	for {
		if err := s.topics.poll(); err != nil {
			log.Printf("topics: %v", err)
		}
		s.shareTopics()

		// Registry writes replace the file atomically. A new chat grant
		// needs the current feed even when the topics haven't changed.
		s.topics.mu.Lock()
		rev := s.topics.revision
		s.topics.mu.Unlock()
		info, err := os.Lstat(path)
		switch {
		case os.IsNotExist(err):
			registry = nil
		case err != nil:
			log.Printf("topic devices: %v", err)
		case projected != rev || registry == nil || !os.SameFile(info, registry) || info.ModTime() != registry.ModTime():
			if err := s.projectOfflineTopics(); err != nil {
				log.Printf("topics for absent pads: %v", err)
			} else {
				projected, registry = rev, info
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// A pad that hasn't connected yet has a master but no session. Use the
// same projection without treating it as online or starting any T3 work.
// The first exchange takes s.mu too, so only one writer owns the file.
func (s *Server) projectOfflineTopics() error {
	devices, err := s.registry.Devices()
	if err != nil {
		return err
	}
	var failures []error
	for _, dev := range devices {
		if !dev.Chat {
			continue
		}
		s.mu.Lock()
		if s.sessions[dev.ID] == nil {
			chat, err := s.openChatMaster(dev.ID)
			if err == nil {
				l := session{chat: chat, feed: s.topics, user: &personal{service: s, dev: dev}}
				err = l.projectTopics()
				chat.close()
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", dev.ID, err))
			}
		}
		s.mu.Unlock()
	}
	return errors.Join(failures...)
}

func (s *Server) shareTopics() {
	for _, l := range s.openSessions() {
		l.mu.Lock()
		if !l.closed {
			if err := l.projectTopics(); err != nil {
				log.Printf("topics for %s: %v", l.user.dev.ID, err)
			}
		}
		l.mu.Unlock()
	}
	// Wake one watcher to read the current fact. No T3 work here, even
	// if this projection was triggered by a device sync.
	s.topics.mu.Lock()
	change := s.topics.state.Change
	s.topics.mu.Unlock()
	if change.At == 0 || change.MessageID != "" {
		return
	}
	select {
	case s.topics.notify <- struct{}{}:
	default:
	}
}

func (f *topicFeed) watchSelection(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	client := f.server.newT3Client()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			f.checkTrials(ctx, now)
		case <-f.notify:
			f.tellAgent(ctx, client)
		}
	}
}

// Only legacy actions and a first answer need the file freshness check
// between watcher ticks. A stale tap must never answer a new question.
func (l *session) loadTopics() error {
	if err := l.feed.poll(); err != nil {
		return err
	}
	l.feed.mu.Lock()
	problem := l.feed.problem
	l.feed.mu.Unlock()
	if problem != "" {
		return errors.New(problem)
	}
	return l.projectTopics()
}

func (l *session) projectTopics() error {
	f := l.feed
	if f == nil {
		return nil
	}
	// Project a changed outcome before reading the resulting warnings.
	if l.user != nil && l.user.service.words != nil {
		if err := l.copyOwnerWords(l.user.service.words); err != nil {
			return err
		}
	}
	f.mu.Lock()
	rev, file, state, problem := f.revision, f.source, f.state, f.problem
	f.mu.Unlock()
	if rev == l.topicRevision {
		return nil
	}
	file.Topics = withContext(file.Topics, state.Context)
	l.questions = file.questions
	l.known = map[string]string{}
	l.asking = map[string]bool{}
	l.topics = nil
	l.focus = file.Focus
	for _, raw := range file.Topics {
		if key := trialKey(raw); key != "" && !state.Trials[key].Visible {
			continue
		}
		t := maps.Clone(raw)
		id := t["id"].(string)
		hash, _ := t["ask_hash"].(string)
		if w := state.Snoozes[id]; w.Dismissed && w.Hash == hash {
			continue
		}
		if strings.HasPrefix(id, "context:pad/") && !strings.HasPrefix(id, padTopicPrefix(l.deviceID())) {
			t["action"] = ""
			if t["summary"] == "" {
				t["summary"] = "Open Jevons on that device to respond."
			}
		}
		l.known[id] = hash
		status, _ := t["state"].(string)
		l.asking[id] = status == "" || status == "waiting_on_owner"
		if f.server != nil && !contextual(id) {
			l.projectQuestion(t, id, hash)
			if trialKey(t) != "" && t["answered"] == true {
				delete(l.known, id)
				delete(l.asking, id)
				continue
			}
		}
		if !l.asking[id] || t["answered"] == true {
			delete(t, "ask")
			delete(t, "options")
			delete(t, "asks")
			if t["answered"] == true {
				t["state"] = "in_progress"
				t["answered_hash"] = hash
			}
		}
		if w := state.Snoozes[id]; w.At > 0 {
			t["snoozed_at"] = w.At
			if w.Until > 0 && w.Hash == hash {
				t["snoozed_until"] = w.Until
			}
		}
		l.topics = append(l.topics, t)
	}
	if err := l.writeTopicRows(file, state.Selection, problem); err != nil {
		return err
	}
	l.topicRevision = rev
	l.storeBrief()
	return nil
}

// Legacy pads only support durations. Current pads compute their calendar in local time.
var snoozeOptions = []record{{"id": "1h", "label": "One hour"}, {"id": "4h", "label": "Four hours"}}

func (l *session) writeTopicRows(file topicFile, selected pick, problem string) error {
	version := digest(encoded([]any{l.topics, l.focus, file.Icons, file.Links, problem, snoozeOptions}))
	err := l.chat.db.Tx(func(tx *sqlpipe.Tx) error {
		// A selection can change without changing a single topic.
		if version != l.topicVersion {
			if err := l.writeFeedRows(tx, file, version, problem); err != nil {
				return err
			}
		}
		// Previous bundles reconcile this private mirror on restart. Refresh
		// it on a shared choice, leaving a legacy reconcile local to its pad.
		if l.topicRevision == 0 || l.selectedTopic() != selected.ID {
			if err := tx.Exec(`INSERT INTO topic_selections(pk,device_id,topic_id) VALUES(1,?,?)
 ON CONFLICT(pk) DO UPDATE SET topic_id=excluded.topic_id WHERE topic_selections.topic_id!=excluded.topic_id`,
				l.deviceID(), selected.ID); err != nil {
				return err
			}
		}
		return tx.Exec(`INSERT INTO topic_selected(pk,topic_id,at,device_id,cleared_by,how) VALUES(1,?,?,?,?,?)
 ON CONFLICT(pk) DO UPDATE SET topic_id=excluded.topic_id,at=excluded.at,device_id=excluded.device_id,
 cleared_by=excluded.cleared_by,how=excluded.how
 WHERE topic_selected.at!=excluded.at OR topic_selected.device_id!=excluded.device_id OR topic_selected.topic_id!=excluded.topic_id`,
			selected.ID, selected.At, selected.Device, selected.ClearedBy, selected.How)
	})
	if err != nil {
		return err
	}
	l.topicVersion = version
	l.version++
	for r := range l.chat.db.Rows("SELECT topic_id FROM topic_selected WHERE pk=1") {
		if err := r.Err(); err != nil {
			return err
		}
		if l.user == nil {
			l.labSelected = r.Text(0)
		} else {
			l.user.state.Selected = r.Text(0)
		}
	}
	return nil
}

// Live masters kept retired row numbers in a service file. A disconnected
// replica can still have those rows. Import them once into the same table
// as the active identities, with the master's actual rows taking priority.
func (l *session) adoptTopicKeys(tx *sqlpipe.Tx) error {
	for row := range tx.Rows("SELECT 1 FROM topic_identity LIMIT 1") {
		return row.Err()
	}
	if err := tx.Exec("INSERT INTO topic_identity(pk,id) SELECT pk,id FROM topics"); err != nil {
		return err
	}
	if l.user == nil {
		return nil
	}
	path := filepath.Join(l.user.service.registry.Root, "topic-keys-"+digest(l.deviceID())+".json")
	var old struct{ Keys map[string]int64 }
	if err := readPrivate(path, &old); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return tx.Exec("INSERT OR IGNORE INTO topic_identity(pk,id) SELECT value,key FROM json_each(?)", encoded(old.Keys))
}

func (l *session) writeFeedRows(tx *sqlpipe.Tx, file topicFile, version, problem string) error {
	// Adopt the previous bundle's keys before retiring any topic.
	if l.topicVersion == "" {
		if err := l.adoptTopicKeys(tx); err != nil {
			return err
		}
	}
	ids := make([]string, 0, len(l.topics))
	var snoozed []record
	for i, t := range l.topics {
		str := func(key string) string { v, _ := t[key].(string); return v }
		id := str("id")
		ids = append(ids, id)
		if err := tx.Exec("INSERT INTO topic_identity(id) VALUES(?) ON CONFLICT(id) DO NOTHING", id); err != nil {
			return err
		}
		at, _ := t["snoozed_at"].(int64)
		until, _ := t["snoozed_until"].(int64)
		if until > 0 {
			snoozed = append(snoozed, record{"id": id, "title": str("title"), "when": time.UnixMilli(until).Format("Mon 3:04 PM")})
		}
		// A synthetic feed reaches the writer without going through poll.
		if l.feed == nil || l.feed.server == nil {
			logTopicProblems(t)
		}
		links := linksColumn(t)
		purpose := str("purpose")
		if purpose == "" {
			switch {
			case str("state") == "waiting_on_owner":
				purpose = "answer"
			case str("state") == "result_ready" || str("state") == "done":
				purpose = "result"
			case str("kind") == "theme":
				purpose = "theme"
			default:
				purpose = "work"
			}
		}
		ephemeral := 0
		if contextual(id) {
			ephemeral = 1
		}
		raised, _ := t["raised_at"].(int64)
		if err := tx.Exec(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,snoozed_at,kind,answer_problem,purpose,ephemeral,action,severity,raised_at)
 SELECT pk,id,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,? FROM topic_identity WHERE id=?
 ON CONFLICT(id) DO UPDATE SET ord=excluded.ord,badge=excluded.badge,title=excluded.title,state=excluded.state,
 summary=excluded.summary,ask=excluded.ask,ask_hash=excluded.ask_hash,options=excluded.options,detail=excluded.detail,
 answered_hash=excluded.answered_hash,snoozed_until=excluded.snoozed_until,icon=excluded.icon,links=excluded.links,
 asks=excluded.asks,thread=excluded.thread,repo=excluded.repo,push_key=excluded.push_key,needs=excluded.needs,
 fallback=excluded.fallback,secret=excluded.secret,snoozed_at=excluded.snoozed_at,kind=excluded.kind,answer_problem=excluded.answer_problem,purpose=excluded.purpose,ephemeral=excluded.ephemeral,action=excluded.action,severity=excluded.severity,raised_at=excluded.raised_at
 WHERE (topic.ord,topic.badge,topic.title,topic.state,topic.summary,
        topic.ask,topic.ask_hash,topic.options,topic.detail,topic.answered_hash,
        topic.snoozed_until,topic.icon,topic.links,topic.asks,topic.thread,
        topic.repo,topic.push_key,topic.needs,topic.fallback,topic.secret,
        topic.snoozed_at,topic.kind,topic.answer_problem,topic.purpose,topic.ephemeral,topic.action,topic.severity,topic.raised_at)
 IS NOT (excluded.ord,excluded.badge,excluded.title,excluded.state,excluded.summary,
        excluded.ask,excluded.ask_hash,excluded.options,excluded.detail,excluded.answered_hash,
        excluded.snoozed_until,excluded.icon,excluded.links,excluded.asks,excluded.thread,
        excluded.repo,excluded.push_key,excluded.needs,excluded.fallback,excluded.secret,
        excluded.snoozed_at,excluded.kind,excluded.answer_problem,excluded.purpose,excluded.ephemeral,excluded.action,excluded.severity,excluded.raised_at)`,
			i, str("badge"), str("title"), str("state"), str("summary"), str("ask"), str("ask_hash"), encoded(t["options"]), str("detail"),
			str("answered_hash"), until, str("repo_icon"), links, encoded(t["asks"]), str("thread"), str("repo"), str("push_key"),
			str("needs"), encoded(t["fallback"]), encoded(t["secret"]), at, str("kind"), str("answer_problem"), purpose, ephemeral, str("action"), str("severity"), raised, id); err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO topics(pk,id,ord,topic_json,links)
 SELECT pk,id,?,?,? FROM topic_identity WHERE id=?
 ON CONFLICT(id) DO UPDATE SET ord=excluded.ord,topic_json=excluded.topic_json,links=excluded.links
 WHERE topics.ord!=excluded.ord OR topics.topic_json!=excluded.topic_json OR topics.links!=excluded.links`, i, encoded(t), links, id); err != nil {
			return err
		}
	}
	for _, q := range []string{"DELETE FROM topic WHERE id NOT IN (SELECT value FROM json_each(?))", "DELETE FROM topics WHERE id NOT IN (SELECT value FROM json_each(?))"} {
		if err := tx.Exec(q, encoded(ids)); err != nil {
			return err
		}
	}
	if err := tx.Exec(`INSERT INTO topic_source(pk,configured,version,error,snooze_options,focus,icons,links)
 VALUES(1,1,?,?,?,?,?,?) ON CONFLICT(pk) DO UPDATE SET version=excluded.version,error=excluded.error,
 snooze_options=excluded.snooze_options,focus=excluded.focus,icons=excluded.icons,links=excluded.links
 WHERE topic_source.version!=excluded.version`, version, problem, encoded(snoozeOptions), l.focus, encoded(file.Icons), encoded(file.Links)); err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO topic_list(pk,configured,version,error,snoozed_json,snooze_options_json,focus)
 VALUES(1,1,?,?,?,?,?) ON CONFLICT(pk) DO UPDATE SET version=excluded.version,error=excluded.error,
 snoozed_json=excluded.snoozed_json,snooze_options_json=excluded.snooze_options_json,focus=excluded.focus
 WHERE topic_list.version!=excluded.version`, version, problem, encoded(snoozed), encoded(snoozeOptions), l.focus); err != nil {
		return err
	}
	return nil
}

func (l *session) deviceID() string {
	if l.user != nil {
		return l.user.dev.ID
	}
	if l.labPairing != "" {
		return l.labPairing
	}
	return "lab"
}

func (l *session) takeTopicFacts() error {
	if l.feed == nil {
		return nil
	}
	if l.hasDeviceColumns("pad_topic", "name", "title", "summary", "purpose") {
		if err := l.takePadTopics(); err != nil {
			return err
		}
	}
	if l.hasDeviceColumns("topic_pick", "pk", "topic_id", "at", "how") {
		for r := range l.device.db.Rows("SELECT topic_id, at, how FROM topic_pick WHERE pk=1") {
			if err := r.Err(); err != nil {
				return err
			}
			if err := l.pickTopic(r); err != nil {
				return err
			}
		}
	}
	if l.hasDeviceColumns("snooze_wish", "topic_id", "choice", "at", "ask_hash") {
		query := "SELECT topic_id, choice, at, ask_hash FROM snooze_wish"
		seen := map[string]int64{}
		for r := range l.device.db.Rows(query) {
			if err := r.Err(); err != nil {
				return err
			}
			id := r.Text(0)
			seen[id] = r.Int64(2)
			if err := l.snoozeTopic(id, r.Text(1), r.Int64(2), r.Text(3)); err != nil {
				return err
			}
		}
		if err := l.retractWishes(seen); err != nil {
			return err
		}
		l.observedWishes = seen
	} else {
		l.observedWishes = nil
	}
	return l.projectTopics()
}

// Only a wish seen on this replica and then removed can retract the
// corresponding snooze. An empty first read says nothing about legacy
// snoozes, or even about rows still arriving after a service restart.
func (l *session) retractWishes(seen map[string]int64) error {
	if len(l.observedWishes) == 0 {
		return nil
	}
	f := l.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	changed := false
	for id, at := range l.observedWishes {
		w := next.Snoozes[id]
		if _, present := seen[id]; present || w.Until == 0 || w.Device != l.deviceID() || w.At != at {
			continue
		}
		if !changed {
			next.Snoozes = maps.Clone(next.Snoozes)
			changed = true
		}
		w.Until = 0
		next.Snoozes[id] = w
	}
	if changed {
		if err := f.commit(next); err != nil {
			return err
		}
		l.topicChanged = true
	}
	return nil
}

// A pad owns only explicit taps and answer dismissals. Never promote
// automatic presentation, idle timers or a legacy reconcile to a choice.
func (l *session) pickTopic(r *sqlpipe.Row) error {
	p := pick{ID: r.Text(0), At: r.Int64(1), How: r.Text(2), Device: l.deviceID()}
	if p.Device == "" || !(p.How == "tap" || p.How == "answer" && p.ID == "") {
		return nil
	}
	f := l.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	old := next.Selection
	// A declined pick leaves the owner's tap standing on the pad only while
	// its topic is listed (own_choice in topics.luau). Say why once.
	refuse := func(why string) error {
		if l.refusedPick != p {
			l.refusedPick = p
			log.Printf("topic pick from %s: %q at %d declined: %s", p.Device, p.ID, p.At, why)
		}
		return nil
	}
	if p.At <= 0 {
		return nil
	}
	if p.At < old.At || p.At == old.At && (old.ClearedBy == "agent" || p.Device <= old.Device) {
		if p.At == old.At && p.ID == old.ID && p.Device == old.Device {
			return nil // already taken
		}
		return refuse(fmt.Sprintf("a later choice stands (%q at %d by %s)", old.ID, old.At, cmp.Or(old.Device, old.ClearedBy)))
	}
	if p.ID != "" {
		if w := next.Snoozes[p.ID]; w.Until > 0 || w.Dismissed {
			return refuse("the topic is snoozed")
		}
		found := false
		for _, topic := range f.source.Topics {
			if topic["id"] == p.ID {
				found = true
				break
			}
		}
		if _, exists := next.Context[p.ID]; !found && !exists {
			return refuse("no such topic")
		}
	} else {
		p.ClearedBy = "owner"
	}
	next.Selection = p
	if contextual(p.ID) || contextual(old.ID) && p.ID == "" {
		next.Change = selectionChange{}
	} else if l.user != nil && old.ID != p.ID {
		next.Change = selectionChange{At: p.At, Device: p.Device, Name: l.user.dev.Name, From: old.ID, To: p.ID}
	}
	if err := f.commit(next); err != nil {
		return err
	}
	l.topicChanged = true
	return nil
}

// A change has one T3 message identity across service restarts. If T3
// is down, the service's own watcher tells it the current subject when
// it recovers, even with both devices away.
func (f *topicFeed) tellAgent(ctx context.Context, client *conversation.Client) {
	f.mu.Lock()
	change := f.state.Change
	f.mu.Unlock()
	if change.At == 0 || change.MessageID != "" {
		return
	}
	if change != f.lastChange {
		f.lastChange, f.retry, f.refused = change, sendRetry{}, false
	}
	if f.refused || time.Now().Before(f.retry.at) {
		return
	}
	id, verb := change.To, "selected topic "
	if change.To == "" {
		id, verb = change.From, "cleared topic "
	}
	name := "jevons-pad-" + change.Device + "-pick-" + fmt.Sprint(change.At)
	if !validID(id) {
		// A note the agent cannot match to a card says nothing it can use.
		f.refused = true
		log.Printf("topic selection %s: invalid card id", name)
		return
	}
	body := padMarker + cardName(change.Name) + " " + verb + f.topicName(id) + "\n" + machineLine("topic", id)
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	result, err := client.Send(ctx, f.server.config.Thread, name, body)
	if err != nil {
		if refused, _ := t3Refused(err); refused {
			// A refusal is final for this change. A new choice has a new
			// identity, as does a fresh attempt after repairing access.
			f.refused = true
		} else {
			f.retry = f.retry.after()
		}
		log.Printf("topic selection %s failed (%T)", name, err)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state.Change != change {
		return
	}
	f.state.Change.MessageID = result.MessageID
	if err := save(f.path, f.state); err != nil {
		log.Printf("saving T3 identity for topic selection %s: %v", name, err)
	}
}

func (l *session) snoozeTopic(id, choice string, at int64, hash string) error {
	f := l.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	old := next.Snoozes[id]
	device := l.deviceID()
	if at < old.At || at == old.At && device <= old.Device {
		return nil
	}
	w := snooze{At: at, Device: device, Hash: l.known[id]}
	if choice != "" {
		if w.Hash == "" || hash != "" && hash != w.Hash {
			return nil
		}
		switch choice {
		case "dismiss":
			if !strings.HasPrefix(id, "context:send/") && !strings.HasPrefix(id, privateEndedPrefix) || hash != w.Hash {
				return nil
			}
			w.Dismissed = true
			if next.Selection.ID == id {
				next.Selection = pick{At: max(at, next.Selection.At+1), ClearedBy: "agent"}
			}
		case "1h", "4h", "24h": // duration choices from older pads
			duration, _ := time.ParseDuration(choice)
			w.Until = at + duration.Milliseconds()
		default:
			// The choosing pad knows the owner's zone, including any
			// daylight saving transition before the displayed wake time.
			stamp, ok := strings.CutPrefix(choice, "until:")
			until, err := strconv.ParseInt(stamp, 10, 64)
			const maxSnooze = 32 * 24 * time.Hour // one calendar month plus a clock change
			if !ok || err != nil || until <= at || until-at > maxSnooze.Milliseconds() {
				return nil
			}
			w.Until = until
		}
		if w.Until <= time.Now().UnixMilli() {
			w.Until = 0
		}
	}
	next.Snoozes = maps.Clone(next.Snoozes)
	if next.Snoozes == nil {
		next.Snoozes = map[string]snooze{}
	}
	next.Snoozes[id] = w
	if err := f.commit(next); err != nil {
		return err
	}
	l.topicChanged = true
	return nil
}

func (l *session) legacyTopic(a action) (int, any, error) {
	b := a.Body
	switch a.Path {
	case "/v1/topics/select", "/v1/topics/deselect":
		id := b.ID
		if a.Path == "/v1/topics/deselect" {
			id = ""
		}
		if err := l.chat.db.Exec("UPDATE topic_selections SET topic_id=? WHERE pk=1 AND topic_id!=?", id, id); err != nil {
			return 500, nil, err
		}
	default:
		if a.Path == "/v1/topics/wake" {
			b.Option = ""
		}
		if b.AskHash != "" && b.AskHash != l.known[b.ID] {
			return 409, "The question changed.", nil
		}
		if err := l.snoozeTopic(b.ID, b.Option, time.Now().UnixMilli(), b.AskHash); err != nil {
			return 500, nil, err
		}
	}
	return 200, record{"id": b.ID}, l.projectTopics()
}

// A named topic makes this an answer even if the token is missing.
// Never forward an unresolved tap as an ordinary message.
func (l *session) answerMetadata(a *action) error {
	if a.Path != "/v1/thread/send" || a.Body.Topic.ID != "" || l.device == nil || !l.hasDeviceColumns("owner_message", "id", "topic_id", "ask_hash", "option") {
		return nil
	}
	for r := range l.device.db.Rows("SELECT topic_id, ask_hash, option FROM owner_message WHERE id=? AND topic_id!=''", a.Body.Key) {
		if err := r.Err(); err != nil {
			return err
		}

		a.Body.Topic.ID = r.Text(0)
		a.Body.Topic.AskHash = r.Text(1)
		a.Body.Option = r.Text(2)
	}
	return nil
}

// A pad reads the conversation's answer, even if another device wrote it
// and is no longer connected. Only the synthetic lab has no answer book.
func (l *session) projectQuestion(t record, id, hash string) {
	s := l.feed.server
	asks := askList(t["asks"])
	if len(asks) == 0 {
		c := s.answered(questionID{Topic: id, Hash: hash})
		t["answer_problem"] = c.problem()
		if c.Settled {
			t["answered"] = true
		}
		return
	}
	rows := make([]record, 0, len(asks))
	complete := true
	for _, q := range asks {
		row := maps.Clone(q)
		token, _ := q["ask_hash"].(string)
		c := s.answered(l.questions[id].questions[token])
		row["answer_problem"] = c.problem()
		if c.Settled {
			row["answer"] = cmp.Or(c.Option, c.Body, "Answered")
		} else if decided, _ := q["decided"].(string); decided == "" {
			complete = false
		}
		rows = append(rows, row)
	}
	t["asks"] = rows
	t["answered"] = complete
}

// topicName is a card's short name for a line of the agent's thread: its
// badge, else its title, else its id.
func (l *session) topicName(id string) string {
	return topicNameIn(l.topics, id)
}

// topicName is the same for a note the service tells the agent on its own.
func (f *topicFeed) topicName(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return topicNameIn(f.source.Topics, id)
}

func topicNameIn(topics []record, id string) string {
	for _, t := range topics {
		if t["id"] == id {
			badge, _ := t["badge"].(string)
			title, _ := t["title"].(string)
			return cmp.Or(cardName(badge), cardName(title), id)
		}
	}
	return id
}

func (l *session) invalidateTopics() {
	l.feed.mu.Lock()
	l.feed.revision++
	l.feed.mu.Unlock()
	l.topicChanged = true
}
