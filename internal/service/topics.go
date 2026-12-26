// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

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
	problems   problemLog
	mu         sync.Mutex
	server     *Server // nil in the lab
	path       string
	file       os.FileInfo
	source     topicFile
	state      topicState
	handedBack map[string]bool // snapshot of the owner database, replaced after a committed hand-back
	problem    string
	revision   uint64

	// Only the selection watcher calls T3. A slow call must never
	// hold the feed lock or a pad's database lock.
	notify chan struct{}
	// selectionPass lets a test wait for a send decision by the watcher.
	selectionPass chan chan struct{}
	lastChange    selectionChange
	retry         sendRetry
	refused       bool

	// overseerWake is the earliest snooze_until still ahead in the file.
	overseerWake int64

	// repoIcons are the logos of the repos the topics name (repoicons.go).
	repoIcons repoIconBook
	// vellum is where the pads open Markdown paths (vellumlinks.go).
	vellum vellumBook
	// store is the service's store (presence.go, holds.go): the feed writes
	// the board to it (publish), and gives every pad the holds and the
	// presence rows it then reads there. storeChanges counts the changes of
	// what a pad is given, so the feed projects again for them; a store
	// subscriber bumps it without this feed's lock. published is the
	// revision the store has, plus one. loaded is whether the topic file
	// has been read since the service started. storeFailed is the standing
	// fault of the store not answering.
	store        *factStore
	storeChanges atomic.Uint64
	published    uint64
	loaded       bool
	storeFailed  fault
	// apps is whose account each outside app's links open in (applinks.go),
	// from the configuration; set as the feed is made and never changed.
	apps map[string]appAccount
}

type topicFile struct {
	Topics    []record
	questions map[string]questionSet
	// Focus is the topic the agent marked as under discussion ("focus": true
	// on the topic, topicfocus.go). Not read from the file itself.
	Focus string `json:"-"`
	// TopFocus is a "focus" at the top of the file, where nothing reads it:
	// caught so that it is refused out loud.
	TopFocus     json.RawMessage `json:"focus"`
	Icons, Links record
	// Read and ignored. The agent used to clear the owner's selection with
	// this stamp; a topic the owner chose by hand now stands until the owner
	// ends it or the topic is retired (pick.manual). Files that still carry
	// the field are fine.
	ClearAt int64 `json:"clear_selection_at"`
	// MessageTopics are the agent's corrections of what a message of the
	// owner's was about, by the message's ref (its `[id …]`) or T3 id: a
	// topic id, or null for no topic (messagetopic.go).
	MessageTopics map[string]*string `json:"message_topics"`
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
	// Woke is the Overseer's snooze_until (milliseconds) that the owner
	// ended by waking the topic. The Overseer's snooze with that exact time
	// stays ended; a different time is a new fact and snoozes again.
	Woke int64
	// Depends is what the owner snoozed the topic to wait for, in place of
	// a time. WokeOn are the Overseer's dependencies the owner ended by
	// waking the topic; a different one snoozes again.
	Depends, WokeOn []dependency `json:",omitempty"`
	// Gone are the tokens of the events the owner dismissed under this id
	// (eventHash), the latest goneKept of them. An event is one thing that
	// happened: once dismissed it stays so, also if its tool clears it and
	// raises it again, or raises another under the same key in between.
	Gone []string `json:",omitempty"`
}

const goneKept = 16

// overseerSnooze is the wake time the Overseer put on a topic in the topic
// file ("snooze_until", an RFC 3339 time with offset), in wall-clock
// milliseconds, or 0 when it has none or cannot be read.
func overseerSnooze(topic record) int64 {
	text, _ := topic["snooze_until"].(string)
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return 0
	}
	return at.UnixMilli()
}

// Before VisibleSince was stored, Checked is the most recent observation
// of the installed build. Give it a full day from that observation.
func trialParkTime(a trial) int64 {
	return cmp.Or(a.VisibleSince, a.Checked).Add(24 * time.Hour).UnixMilli()
}

// An automatic park is only a suggestion. Apply it at projection, where
// both pads' picks and wakes are known. Keep it out of wakeAt: even a tap
// arriving after the sweep must still be able to open the card.
//
// A park of finished work carries "expires": the card is snoozed until
// then (until is that time) and after it is gone, off every pad for good.
// The time is a fact on the card in the topic file, so a restart changes
// nothing. Whatever lifts the park (the owner's pick, snooze or Wake, an
// edit of the card) lifts the expiry with it.
func autoPark(t record, state topicState, now int64) (until int64, reason string, gone bool) {
	park, ok := t["auto_park"].(record)
	id, _ := t["id"].(string)
	if !ok || id == state.Selection.ID || t["kind"] == "theme" || t["snooze_until"] != nil || len(overseerDependencies(t)) > 0 {
		return 0, "", false
	}
	// The owner's snooze (including its expiry) or Wake after this
	// revision wins for the rest of the revision.
	updated, _ := t["updated"].(string)
	start, err := time.Parse(time.RFC3339, updated)
	w := state.Snoozes[id]
	if err != nil || w.At >= start.UnixMilli() {
		return 0, "", false
	}
	stamp, _ := park["until"].(string)
	end, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return 0, "", false
	}
	until = end.UnixMilli()
	reason, _ = park["reason"].(string)
	switch reason {
	case "No update for a day", "Worker reported":
		if t["state"] != "in_progress" {
			return 0, "", false
		}
		// Only finished work goes. An unreadable time means it stays.
		stamp, _ := park["expires"].(string)
		if expires, err := time.Parse(time.RFC3339, stamp); err == nil {
			until = expires.UnixMilli()
			// A snooze of the owner's own still running is theirs to end.
			if until <= now && w.Until <= now && len(w.Depends) == 0 {
				return 0, reason, true
			}
		}
	case "Trial unchanged for a day":
		trial, exists := state.Trials[trialKey(t)]
		if !exists || !trial.Visible || trialParkTime(trial) > now {
			return 0, "", false
		}
	default:
		return 0, "", false
	}
	if until <= now {
		return 0, "", false
	}
	return until, reason, false
}

// present are the topics without those that are gone (autoPark). The topic
// under discussion stays. A topic that is gone is gone for every reader:
// nothing shows it, and a topic waiting for it stops waiting.
func (file topicFile) present(topics []record, state topicState, now int64) []record {
	return slices.DeleteFunc(slices.Clone(topics), func(t record) bool {
		_, _, gone := autoPark(t, state, now)
		return gone && t["id"] != file.Focus
	})
}

// timedWake is when the topic's snoozes by time end, or 0 when none holds
// at now. The owner's own snooze (set on a pad) and the Overseer's
// snooze_until are separate facts; the later one holds, except that the
// owner waking the topic ends the Overseer's (Woke). An Overseer's time
// with a dependency beside it is not a snooze of its own: it is the
// deadline of that request (wakeRequests), so the card comes back at the
// first of the two. What a topic waits for other than a time is a hold
// (holds.go), and is not read here.
func (w snooze) timedWake(topic record, hash string, now int64) int64 {
	var until int64
	if w.Hash == hash && w.Until > now {
		until = w.Until
	}
	if over := overseerSnooze(topic); over > now && over != w.Woke && len(overseerDependencies(topic)) == 0 {
		until = max(until, over)
	}
	return until
}

type topicState struct {
	Builds    map[string]padBuild
	Trials    map[string]trial
	Context   map[string]contextTopic
	Imported  bool
	Selection pick
	Snoozes   map[string]snooze
	Change    selectionChange
	// Followed is the newest owner message and the agent's correction of its
	// topic, as "<T3 id>|<topic>", that the selection has been through
	// (followCorrection): it moves once per correction, never again.
	Followed string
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
	var misnamed []string
	f.apps, misnamed = appAccounts(s.config.AppAccounts)
	for _, problem := range misnamed {
		log.Printf("app links: %s", problem)
	}
	var saved struct {
		topicState
		HandedBack map[string]bool // older scratch builds saved these with the selection
	}
	if err := readPrivate(f.path, &saved); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	f.state = saved.topicState
	if err := f.loadSpecialistHandbacks(saved.HandedBack); err != nil {
		return nil, err
	}
	if f.state.held(time.Now()) {
		if err := save(f.path, f.state); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// held holds the selection's time and each snooze's to the clock (heldTime):
// a pad carries these on, and one stored far ahead by an earlier service
// would stand over every choice until the clock reached it. It says whether
// any changed.
func (t *topicState) held(now time.Time) bool {
	changed := heldTime(&t.Selection.At, now)
	for id, w := range t.Snoozes {
		if heldTime(&w.At, now) {
			t.Snoozes[id] = w
			changed = true
		}
	}
	return changed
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

// shown is what a pad's projection is stamped with: it moves when the feed
// changes or when what the store gives a pad does. The caller holds the
// feed's lock.
func (f *topicFeed) shown() uint64 { return f.revision + f.storeChanges.Load() }

// publishLogged writes the board to the store (publish) and reads back what
// a pad is given. A store that cannot be written or read is logged once and
// holds nothing: every card is shown. The caller holds the feed's lock.
func (f *topicFeed) publishLogged() given {
	if f.store == nil {
		return given{Revision: f.shown()}
	}
	err := f.publish()
	f.store.mu.Lock()
	g, readErr := f.store.givenLocked()
	g.Revision = f.shown()
	f.store.mu.Unlock()
	if err = errors.Join(err, readErr); err != nil {
		faultOnce(&f.storeFailed, "holds: the service's store is not answering as it should, so a card may not be held by it: %v", err)
	} else {
		faultCleared(&f.storeFailed, "holds: the service's store answers again")
	}
	return g
}

// publishNow is publishLogged for a caller without the feed's lock.
func (f *topicFeed) publishNow() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.publishLogged()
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
	if s == nil {
		// A lab session's feed: its topics are set in place, with no file.
		return nil
	}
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
			// A card of several checks keeps them; any other trial asks the
			// one question.
			if !hasChecks(topic) {
				if ask, _ := topic["ask"].(string); ask == "" {
					topic["ask"] = "Does it work?"
				}
				topic["options"] = []any{record{"label": "Yes, it works", "send": "Yes, it works"}, record{"label": "Still wrong", "send": "Still wrong"}}
				delete(topic, "asks")
			}
		}
		markChecks(topic)
		offerAssumed(topic)
		for _, problem := range prepareTopicLinks(topic) {
			f.problems.seen(problem)
		}
		file.questions[id] = identifyQuestions(topic)
	}
	if err == nil {
		// The apps a link may start (links.launch), kept where well formed.
		for _, problem := range launchApps(file.Links, file.Topics) {
			f.problems.seen(problem)
		}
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
	var focusProblems []string
	file.Focus, focusProblems = topicFocus(file.Topics, file.TopFocus)
	for _, problem := range focusProblems {
		f.problems.seen(problem)
	}
	f.problems.settle(time.Now())
	prev := f.source
	f.source = file
	if err = f.expire(); err != nil {
		f.source = prev
		return err
	}
	f.file = fi
	f.problem = ""
	f.loaded = true
	f.revision++
	return nil
}

// A snooze belongs to the question set. Keep its timestamp after expiry so
// an old replica cannot put the question away again.
func (f *topicFeed) expire() error {
	now := time.Now().UnixMilli()
	next := f.state
	changed := false
	// The Overseer's snooze_until ends by the clock alone: no fact changes,
	// so reproject the topics when the earliest one passes.
	if f.overseerWake > 0 && now >= f.overseerWake {
		f.revision++
	}
	f.overseerWake = 0
	schedule := func(at int64) {
		if at > now && (f.overseerWake == 0 || at < f.overseerWake) {
			f.overseerWake = at
		}
	}
	for _, t := range f.source.Topics {
		schedule(overseerSnooze(t))
		if t["auto_park"] != nil {
			// An expiring park ends at its expiry, so that is scheduled too.
			until, _, _ := autoPark(t, next, now)
			schedule(until)
			if trial := next.Trials[trialKey(t)]; trial.Visible {
				schedule(trialParkTime(trial))
			}
		}
	}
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
	// A dependency belongs to the question it was snoozed under, like a
	// time. One that has been met is forgotten where the store says so
	// (publish, forgetMet). An empty list is a file not yet read, and says
	// nothing about any question.
	for id, w := range next.Snoozes {
		// A dismissal is of one occurrence: a card asking something new, or
		// raised again, is not dismissed. (A card not listed now says nothing.)
		if w.Dismissed && hashes[id] != "" && hashes[id] != w.Hash {
			if !cloned {
				cloned = true
				next.Snoozes = maps.Clone(next.Snoozes)
			}
			w.Dismissed = false
			next.Snoozes[id] = w
			changed = true
		}
		timed := w.Until > 0 && (w.Until <= now || hashes[id] != w.Hash)
		met := len(w.Depends) > 0 && len(f.source.Topics) > 0 && hashes[id] != w.Hash
		if !timed && !met {
			continue
		}
		if !cloned {
			cloned = true
			next.Snoozes = maps.Clone(next.Snoozes)
		}
		if timed {
			w.Until = 0
		}
		if met {
			w.Depends = nil
		}
		next.Snoozes[id] = w
		changed = true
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

// topicPass is one watcher's place in the topics loop: which revision it has
// projected, and the registry file that projection read.
type topicPass struct {
	projected uint64
	registry  os.FileInfo
}

func (s *Server) watchTopics(ctx context.Context) {
	tick := time.NewTicker(topicCadence)
	defer tick.Stop()
	var pass topicPass
	for {
		s.maintainTopics(ctx, &pass)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// maintainTopics is one pass of watchTopics. A test calls it directly so a
// fault is met several times without waiting out the cadence.
func (s *Server) maintainTopics(ctx context.Context, pass *topicPass) {
	if err := s.store.expirePresence(); err != nil {
		faultOnce(&s.presenceExpiryFailed, "presence: expiring old observations: %v", err)
	} else {
		faultCleared(&s.presenceExpiryFailed, "presence: old observations expire again")
	}
	if err := s.topics.poll(); err != nil {
		log.Printf("topics: %v", err)
	}
	s.topics.lookForRepoIcons(ctx)
	s.topics.lookForVellumReader()
	// The board reaches the store whether or not a pad is there to be
	// given the answer.
	s.topics.publishNow()
	s.shareTopics()

	// Registry writes replace the file atomically. A new chat grant
	// needs the current feed even when the topics haven't changed.
	s.topics.mu.Lock()
	rev := s.topics.shown()
	s.topics.mu.Unlock()
	path := filepath.Join(s.registry.Root, "devices.json")
	info, err := os.Lstat(path)
	if err == nil || os.IsNotExist(err) {
		faultCleared(&s.topicDevicesFailed, "topic devices: the registry file can be looked at again")
	}
	switch {
	case os.IsNotExist(err):
		pass.registry = nil
	case err != nil:
		faultOnce(&s.topicDevicesFailed, "topic devices: %v", err)
	case pass.projected != rev || pass.registry == nil || !os.SameFile(info, pass.registry) || info.ModTime() != pass.registry.ModTime():
		if err := s.projectOfflineTopics(); err != nil {
			faultOnce(&s.topicsFailed, "topics for absent pads: %v", err)
		} else {
			faultCleared(&s.topicsFailed, "topics for absent pads: projected again")
			pass.projected, pass.registry = rev, info
		}
	}
}

// A pad that hasn't connected yet has a master but no session. Use the
// same projection without treating it as online or starting any T3 work.
// The first exchange takes s.mu too, so only one writer owns the file.
func (s *Server) projectOfflineTopics() error {
	devices, err := s.chatDevices()
	if err != nil {
		return err
	}
	var failures []error
	for _, dev := range devices {
		if !dev.Chat {
			continue
		}
		s.mu.Lock()
		// The list above was read before this lock: a device revoked since
		// is not given its file again.
		if !s.hasSession(dev.ID) {
			chat, err := s.openPairedChatMaster(dev.ID)
			if errors.Is(err, errRevoked) {
				s.mu.Unlock()
				continue
			}
			if err == nil {
				l := session{chat: chat, feed: s.topics, user: &personal{service: s, dev: dev}, topicArt: s.topicArt}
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
	for l := range s.eachOpenSession() { // l.mu held, session open
		if !l.closed {
			if err := l.projectTopics(); err != nil {
				log.Printf("topics for %s: %v", l.user.dev.ID, err)
			}
		}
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
		case done := <-f.selectionPass:
			f.tellAgent(ctx, client)
			close(done)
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
	// The store answers for the feed as it stands before a pad is given
	// either: a card and what holds it are written together.
	stored := f.publishLogged()
	rev, file, state, problem, logos := stored.Revision, f.source, f.state, f.problem, f.repoIcons.icons
	reader, handedBack, apps := f.vellum.reader, f.handedBack, f.apps
	f.mu.Unlock()
	if rev == l.topicRevision {
		return nil
	}
	now := time.Now().UnixMilli()
	held := stored.asleep(now)
	file.Topics = withContext(file.present(file.Topics, state, time.Now().UnixMilli()), state.Context)
	// The repos' logos, beside any pictures the file itself carries.
	if len(logos) > 0 {
		all := maps.Clone(logos)
		maps.Copy(all, file.Icons)
		file.Icons = all
	}
	if reader != nil || len(apps) > 0 {
		links := maps.Clone(file.Links)
		if links == nil {
			links = record{}
		}
		if reader != nil {
			links["vellum"] = reader
		}
		if len(apps) > 0 {
			links["apps"] = apps
		}
		file.Links = links
	}
	l.questions = maps.Clone(file.questions)
	if l.questions == nil {
		l.questions = map[string]questionSet{}
	}
	l.known = map[string]string{}
	l.asking = map[string]bool{}
	l.topics = nil
	l.focus = file.Focus
	s := f.server
	specialistReady := s != nil && problem == "" && s.words != nil && s.words.present()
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
		if s != nil && raw["thread"] != nil {
			binding, issue := specialistStatus(raw, s.config.Thread, handedBack, specialistReady)
			t["specialist_problem"] = issue
			if binding.ID != "" {
				t["specialist"] = binding
				t["specialist_link"] = binding.link(f.server.config.Connection.EnvironmentID)
			}
		}
		l.asking[id] = status == "" || status == "waiting_on_owner"
		asksCall := strings.HasPrefix(id, callTopicPrefix) && t["ask"] != nil
		if asksCall {
			// The card's one question is named by the card's own token, which
			// its dismissal and snooze are of too.
			q := questionID{Topic: id, Hash: hash}
			l.questions[id] = questionSet{whole: hash, questions: map[string]questionID{hash: q}, words: map[questionID]record{q: t}}
		}
		if f.server != nil && (!contextual(id) || asksCall) {
			l.projectQuestion(t, id, hash)
			// A check that failed keeps its card, as "Still wrong" does on a
			// card with one question: the owner is about to say what is wrong.
			if trialKey(t) != "" && t["answered"] == true && !checkFailed(t) {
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
		w := state.Snoozes[id]
		if w.At > 0 {
			t["snoozed_at"] = w.At
		}
		delete(t, "expires_at")
		// A card whose request cannot be answered stays up and says so.
		t["wake_problem"] = stored.Problems[id]
		// Asleep by a time is said on the row; asleep by a hold is said by
		// the hold rows the pad is given with it (writeHolds).
		if until := w.timedWake(t, hash, now); until > 0 {
			t["snoozed_until"] = until
		} else if held[id] {
			delete(t, "snoozed_until")
		} else if until, reason, _ := autoPark(raw, state, now); until > 0 && id != file.Focus {
			t["snoozed_until"] = until
			t["title"] = fmt.Sprint(t["title"], " — ", reason)
			if park, _ := raw["auto_park"].(record); park["expires"] != nil {
				// The pad says when it goes, so its going is no surprise.
				t["expires_at"] = until
			}
		}
		l.topics = append(l.topics, t)
	}
	if l.user != nil {
		var experts []string
		for _, topic := range l.topics {
			if binding, ok := topic["specialist"].(specialistBinding); ok {
				experts = append(experts, binding.ID)
			}
		}
		if len(experts) > 0 {
			if err := s.remembered.assignExpertVoices(experts); err != nil {
				return err
			}
			if err := l.writeRemembered(); err != nil {
				return err
			}
		}
	}
	l.stored = stored
	if err := l.writeTopicRows(file, state.Selection, problem); err != nil {
		return err
	}
	if err := l.writeTopicArt(); err != nil {
		return err
	}
	if err := l.writeTopicDrawings(); err != nil {
		return err
	}
	if err := l.noteCardImages(l.topics, state.Selection.ID); err != nil {
		return err
	}
	l.topicFixes, l.topicNames = file.MessageTopics, map[string]string{}
	for _, t := range file.Topics {
		id, _ := t["id"].(string)
		name, _ := t["badge"].(string)
		if name == "" {
			name, _ = t["title"].(string)
		}
		l.topicNames[id] = cardName(name)
	}
	if err := l.writeMessageTopics(); err != nil {
		return err
	}
	for id := range l.specialistWrites {
		kept := false
		for _, topic := range l.topics {
			if b, ok := topic["specialist"].(specialistBinding); ok && b.ID == id {
				kept = true
				break
			}
		}
		if !kept {
			delete(l.specialistWrites, id)
		}
	}
	l.topicRevision = rev
	l.storeBrief()
	return nil
}

// Legacy pads only support durations. Current pads compute their calendar in local time.
var snoozeOptions = []record{{"id": "1h", "label": "One hour"}, {"id": "4h", "label": "Four hours"}}

func (l *session) writeTopicRows(file topicFile, selected pick, problem string) error {
	// What holds a card, and why one is back, are part of the version: the
	// strip changes with them, though no topic row does. So is where the
	// owner is, which a pad is given with them.
	version := digest(encoded([]any{l.topics, l.focus, file.Icons, file.Links, problem, snoozeOptions, l.stored.Contexts, l.stored.Facts, l.stored.Holds, l.stored.Lifted}))
	err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		// A selection can change without changing a single topic.
		if version != l.topicVersion {
			// Before the version, which is what a pad reads again for.
			if err := writePresence(tx, l.stored.presenceRows); err != nil {
				return err
			}
			if err := writeHolds(tx, l.stored); err != nil {
				return err
			}
			if err := l.writeFeedRows(tx, file, version, problem); err != nil {
				return err
			}
		}
		// A command answer can change without changing its card.
		if err := l.writeTerminalBlocks(tx); err != nil {
			return err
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
	for i, t := range l.topics {
		str := func(key string) string { v, _ := t[key].(string); return v }
		id := str("id")
		ids = append(ids, id)
		if err := tx.Exec("INSERT INTO topic_identity(id) VALUES(?) ON CONFLICT(id) DO NOTHING", id); err != nil {
			return err
		}
		at, _ := t["snoozed_at"].(int64)
		until, _ := t["snoozed_until"].(int64)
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
		// (A call's question is a card like the Overseer's own, buttons and all.)
		if contextual(id) && !strings.HasPrefix(id, callTopicPrefix) {
			ephemeral = 1
		}
		raised, _ := t["raised_at"].(int64)
		expires, _ := t["expires_at"].(int64)
		// waits_on is no longer written: what a card waits for is its hold
		// rows (hold.sql). The column stays for replicas that have it.
		waits := ""
		binding, _ := t["specialist"].(specialistBinding)
		if err := tx.Exec(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,snoozed_at,kind,answer_problem,purpose,ephemeral,action,severity,raised_at,symbol,waits_on,expires_at,needs_presence,specialist_id,specialist_title,specialist_model,specialist_provider,specialist_binding,specialist_link,specialist_problem,wake_problem,notice_kind,revision)
 SELECT pk,id,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,? FROM topic_identity WHERE id=?
 ON CONFLICT(id) DO UPDATE SET ord=excluded.ord,badge=excluded.badge,title=excluded.title,state=excluded.state,
 summary=excluded.summary,ask=excluded.ask,ask_hash=excluded.ask_hash,options=excluded.options,detail=excluded.detail,
 answered_hash=excluded.answered_hash,snoozed_until=excluded.snoozed_until,icon=excluded.icon,links=excluded.links,
 asks=excluded.asks,thread=excluded.thread,repo=excluded.repo,push_key=excluded.push_key,needs=excluded.needs,
 fallback=excluded.fallback,secret=excluded.secret,snoozed_at=excluded.snoozed_at,kind=excluded.kind,answer_problem=excluded.answer_problem,purpose=excluded.purpose,ephemeral=excluded.ephemeral,action=excluded.action,severity=excluded.severity,raised_at=excluded.raised_at,symbol=excluded.symbol,waits_on=excluded.waits_on,expires_at=excluded.expires_at,needs_presence=excluded.needs_presence,
 specialist_id=excluded.specialist_id,specialist_title=excluded.specialist_title,specialist_model=excluded.specialist_model,
 specialist_provider=excluded.specialist_provider,specialist_binding=excluded.specialist_binding,specialist_link=excluded.specialist_link,specialist_problem=excluded.specialist_problem,wake_problem=excluded.wake_problem,notice_kind=excluded.notice_kind,revision=excluded.revision
 WHERE (topic.ord,topic.badge,topic.title,topic.state,topic.summary,
        topic.ask,topic.ask_hash,topic.options,topic.detail,topic.answered_hash,
        topic.snoozed_until,topic.icon,topic.links,topic.asks,topic.thread,
        topic.repo,topic.push_key,topic.needs,topic.fallback,topic.secret,
        topic.snoozed_at,topic.kind,topic.answer_problem,topic.purpose,topic.ephemeral,topic.action,topic.severity,topic.raised_at,topic.symbol,topic.waits_on,topic.expires_at,topic.needs_presence,
        topic.specialist_id,topic.specialist_title,topic.specialist_model,topic.specialist_provider,topic.specialist_binding,topic.specialist_link,topic.specialist_problem,topic.wake_problem,topic.notice_kind,topic.revision)
 IS NOT (excluded.ord,excluded.badge,excluded.title,excluded.state,excluded.summary,
        excluded.ask,excluded.ask_hash,excluded.options,excluded.detail,excluded.answered_hash,
        excluded.snoozed_until,excluded.icon,excluded.links,excluded.asks,excluded.thread,
        excluded.repo,excluded.push_key,excluded.needs,excluded.fallback,excluded.secret,
        excluded.snoozed_at,excluded.kind,excluded.answer_problem,excluded.purpose,excluded.ephemeral,excluded.action,excluded.severity,excluded.raised_at,excluded.symbol,excluded.waits_on,excluded.expires_at,excluded.needs_presence,
        excluded.specialist_id,excluded.specialist_title,excluded.specialist_model,excluded.specialist_provider,excluded.specialist_binding,excluded.specialist_link,excluded.specialist_problem,excluded.wake_problem,excluded.notice_kind,excluded.revision)`,
			i, str("badge"), str("title"), str("state"), str("summary"), str("ask"), str("ask_hash"), encoded(t["options"]), str("detail"),
			str("answered_hash"), until, str("repo_icon"), links, encoded(t["asks"]), str("thread"), str("repo"), str("push_key"),
			str("needs"), encoded(t["fallback"]), encoded(t["secret"]), at, str("kind"), str("answer_problem"), purpose, ephemeral, str("action"), str("severity"), raised, str("symbol"), waits, expires, str(needsPresence), binding.ID, binding.Title, binding.Model, binding.Provider, binding.Key, str("specialist_link"), str("specialist_problem"), str("wake_problem"), str("notice_kind"), str("revision"), id); err != nil {
			return err
		}
	}
	// Delete transcripts whose last granting card went away.
	for _, sql := range []string{
		"DELETE FROM message WHERE thread_id IN (SELECT id FROM specialist_thread WHERE id NOT IN (SELECT specialist_id FROM topic WHERE id IN (SELECT value FROM json_each(?))))",
		"DELETE FROM speech_outcome WHERE thread_id IN (SELECT id FROM specialist_thread WHERE id NOT IN (SELECT specialist_id FROM topic WHERE id IN (SELECT value FROM json_each(?))))",
		"DELETE FROM specialist_thread WHERE id NOT IN (SELECT specialist_id FROM topic WHERE id IN (SELECT value FROM json_each(?)))",
	} {
		if err := tx.Exec(sql, encoded(ids)); err != nil {
			return err
		}
	}
	if err := tx.Exec("DELETE FROM topic WHERE id NOT IN (SELECT value FROM json_each(?))", encoded(ids)); err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO topic_source(pk,configured,version,error,snooze_options,focus,icons,links)
 VALUES(1,1,?,?,?,?,?,?) ON CONFLICT(pk) DO UPDATE SET version=excluded.version,error=excluded.error,
 snooze_options=excluded.snooze_options,focus=excluded.focus,icons=excluded.icons,links=excluded.links
 WHERE topic_source.version!=excluded.version`, version, problem, encoded(snoozeOptions), l.focus, encoded(file.Icons), encoded(file.Links)); err != nil {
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
	if err := l.takeCarSample(); err != nil {
		return err
	}
	if err := l.takeCarPlanTry(); err != nil {
		return err
	}
	// A pick or a wish dated ahead of the clock is not taken (aheadOfClock), and
	// that stays so. Taken, it would stand over every choice any device made
	// until the clock reached it: a pick is a later-wins choice among the
	// owner's devices, and a wish of "1h" ends at its own time plus the hour.
	// Left, the pad whose clock is wrong is the one that is not heard, and it
	// is heard again as soon as it writes with its clock put right: the pad
	// carries no time of its own that is ahead of what it can vouch for, and
	// withdraws the row (clock.luau, "Whose time it is"; topics.luau,
	// withdraw_strays). A pad whose clock is slow is heard as ever: it dates
	// a choice one past the latest time the service has shown it, which the
	// service's clock has already passed. The line this logs names the row.
	now := time.Now()
	if l.hasDeviceColumns("topic_pick", "pk", "topic_id", "at", "how") {
		for r := range l.device.db.Rows("SELECT topic_id, at, how FROM topic_pick WHERE pk=1") {
			if err := r.Err(); err != nil {
				return err
			}
			if l.aheadOfClock("topic pick", r.Text(0), r.Int64(1), now) {
				continue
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
			if l.aheadOfClock("snooze wish", id, r.Int64(2), now) {
				continue
			}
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
		if _, present := seen[id]; present || w.Until == 0 && len(w.Depends) == 0 || w.Device != l.deviceID() || w.At != at {
			continue
		}
		if !changed {
			next.Snoozes = maps.Clone(next.Snoozes)
			changed = true
		}
		w.Until, w.Depends = 0, nil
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
			log.Printf("topic pick from %s: %s at %d declined: %s", p.Device, logText(p.ID), p.At, why)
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
				if f.asleep(topic, l.known[p.ID], time.Now().UnixMilli()) {
					return refuse("the topic is snoozed")
				}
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
	} else if f.specialistForTopic(p.ID) || p.ID == "" && f.specialistForTopic(old.ID) {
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
	ctx, cancel := context.WithTimeout(ctx, time.Duration(selectionNoteFor.Load()))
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
	w := snooze{At: at, Device: device, Hash: l.known[id], Woke: old.Woke, WokeOn: old.WokeOn, Gone: old.Gone}
	if choice == "" {
		// Waking ends the Overseer's snooze too, whatever its time.
		for _, topic := range f.source.Topics {
			if topic["id"] == id {
				w.Woke, w.WokeOn = overseerSnooze(topic), overseerDependencies(topic)
			}
		}
	}
	if choice != "" {
		if w.Hash == "" || hash != "" && hash != w.Hash {
			return nil
		}
		switch choice {
		case "dismiss":
			// Every card can be put away from the card itself (the owner,
			// 2026-12-25: "I have no way to dismiss it without talking to
			// you"). One takes more than a tap: a warning that who approves
			// changed is dismissed with a fingerprint (stepup.go, dismiss).
			if strings.HasPrefix(id, stepUpWarningPrefix) || hash != w.Hash {
				return nil
			}
			w.Dismissed = true
			if f.server != nil && strings.HasPrefix(id, callTopicPrefix) {
				f.server.callsPending.Store(true) // its call settles (sweepCalls)
			}
			if next.Context[id].Kind == noticeEvent && !slices.Contains(w.Gone, w.Hash) {
				w.Gone = append(slices.Clone(w.Gone), w.Hash)
				w.Gone = w.Gone[max(0, len(w.Gone)-goneKept):]
			}
			if next.Selection.ID == id {
				next.Selection = pick{At: max(at, next.Selection.At+1), ClearedBy: "agent"}
			}
		case "1h", "4h", "24h": // duration choices from older pads
			duration, _ := time.ParseDuration(choice)
			w.Until = at + duration.Milliseconds()
		default:
			if on, ok := strings.CutPrefix(choice, afterWish); ok {
				// A topic already resolved, or one which waits for this
				// one, is nothing to wait for: the kind's own question
				// says so, asked of the facts as they stand.
				d := dependency{Topic: on, Kind: snoozeUntilResolved}
				if f.store != nil {
					f.publishLogged()
					holds, why, err := f.store.wouldHold(d.Kind, id, on)
					if err != nil {
						return err
					}
					if !holds {
						log.Printf("snooze from %s: %s cannot wait for %s: %s", device, logText(id), logText(on), why)
						return nil
					}
				}
				w.Depends = []dependency{d}
				break
			}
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
