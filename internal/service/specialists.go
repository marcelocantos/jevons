// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const specialistUnavailable = "This specialist conversation is no longer available. Check the topic before sending."
const specialistHandedBack = "The owner handed back this specialist. Clear the binding or explicitly rebind it."
const specialistIsOverseer = "This topic names the Overseer as its own specialist. Choose a different T3 thread."

type specialistBinding struct {
	ID, Title, Model, Provider, Key string
}

func (b specialistBinding) link(environment string) string {
	return "t3-thread://v2/" + environment + "/" + b.ID
}

// Only the trusted topics file grants access. The topic and revision name
// the grant, so an old send or Hand back cannot act on a replacement grant.
func specialistStatus(topic record, overseer string, handedBack map[string]bool, ready bool) (specialistBinding, string) {
	raw, ok := topic["thread"].(map[string]any)
	if !ok {
		return specialistBinding{}, ""
	}
	id, title, model := textOf(raw["id"]), textOf(raw["title"]), textOf(raw["model"])
	if id != "" && id == overseer {
		return specialistBinding{}, specialistIsOverseer
	}
	revision := textOf(raw["revision"])
	if len(id) > 256 || !validID(id) || !validID(revision) || strings.TrimSpace(title) == "" || strings.TrimSpace(model) == "" {
		return specialistBinding{}, "This specialist binding is invalid. Check the topic."
	}
	key := digest(textOf(topic["id"]) + "\x00" + id + "\x00" + revision)
	if handedBack[key] {
		return specialistBinding{}, specialistHandedBack
	}
	if topic["state"] == "done" {
		return specialistBinding{}, ""
	}
	if !ready {
		return specialistBinding{}, specialistUnavailable
	}
	return specialistBinding{ID: id, Title: title, Model: model, Provider: textOf(raw["provider"]), Key: key}, ""
}

func (f *topicFeed) loadSpecialistHandbacks(legacy map[string]bool) error {
	db := f.server.ownerDB
	if len(legacy) > 0 && f.server.words.present() {
		if err := inTx(db, func(tx *sqlpipe.Tx) error {
			for binding, revoked := range legacy {
				if revoked {
					if err := tx.Exec("INSERT INTO specialist_handback(binding) VALUES (?) ON CONFLICT(binding) DO NOTHING", binding); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	f.handedBack = map[string]bool{}
	for r := range db.Rows("SELECT binding FROM specialist_handback") {
		if err := r.Err(); err != nil {
			return err
		}
		f.handedBack[r.Text(0)] = true
	}
	return nil
}

// The caller holds the feed lock.
func (f *topicFeed) specialistReady() bool {
	return f.problem == "" && f.server.words != nil && f.server.words.present()
}

// The caller holds the feed lock.
func (f *topicFeed) specialistForTopic(topic string) bool {
	if f.server == nil {
		return false
	}
	for _, row := range f.source.Topics {
		if row["id"] == topic {
			b, _ := specialistStatus(row, f.server.config.Thread, f.handedBack, f.specialistReady())
			return b.ID != ""
		}
	}
	return false
}

func (s *Server) padThreadAllowed(thread, binding string) bool {
	if thread == s.config.Thread {
		return thread != "" && binding == ""
	}
	f := s.topics
	if f == nil || binding == "" || f.poll() != nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.specialistAllowed(thread, binding)
}

// Speech requests already name the thread and item. Check that at least
// one current topic still grants that thread before using a replica row.
func (s *Server) specialistThreadActive(thread string) bool {
	f := s.topics
	if thread == "" || f == nil || f.poll() != nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.specialistReady() {
		return false
	}
	for _, topic := range f.source.Topics {
		if b, _ := specialistStatus(topic, s.config.Thread, f.handedBack, true); b.ID == thread {
			return true
		}
	}
	return false
}

// The caller holds the feed lock. A failed file read invalidates grants
// even when the last good file is still being displayed on the pads.
func (f *topicFeed) specialistAllowed(thread, binding string) bool {
	if !f.specialistReady() {
		return false
	}
	for _, topic := range f.source.Topics {
		if b, _ := specialistStatus(topic, f.server.config.Thread, f.handedBack, true); b.ID == thread && b.Key == binding {
			return true
		}
	}
	return false
}

func (s *Server) watchSpecialists(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	clients := map[string]*conversation.Client{}
	defer tick.Stop()
	for {
		s.readSpecialists(ctx, clients)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) readSpecialists(ctx context.Context, clients map[string]*conversation.Client) {
	f := s.topics
	f.mu.Lock()
	bindings := map[string]specialistBinding{}
	if f.specialistReady() {
		for _, topic := range f.source.Topics {
			if b, _ := specialistStatus(topic, s.config.Thread, f.handedBack, true); b.ID != "" {
				bindings[b.ID] = b
			}
		}
	}
	f.mu.Unlock()
	var reads sync.WaitGroup
	for id, b := range bindings {
		client := clients[id]
		if client == nil {
			client = s.newT3Client()
			clients[id] = client
		}
		reads.Go(func() {
			call, cancel := context.WithTimeout(ctx, time.Duration(watcherReadFor.Load()))
			defer cancel()
			page, err := client.Read(call, id)
			if ctx.Err() != nil {
				return
			}
			problem := ""
			var view *threadView
			if err != nil {
				problem = "Couldn’t read this specialist in T3."
			} else {
				var before *threadView
				if cached, ok := s.specialistPages.Load(id); ok {
					before = cached.(*threadView)
				}
				view = before.extend(page)
				if !view.Whole {
					s.fill(call, client, view, before != nil && !before.Whole)
				}
			}
			// Drop a read that finished after its grant ended.
			if !s.padThreadAllowed(id, b.Key) {
				return
			}
			if view != nil {
				s.specialistPages.Store(id, view)
				s.observeSubmissions(page)
			}
			for l := range s.eachOpenSession() {
				if l.closed {
					continue
				}
				f.mu.Lock()
				valid := f.specialistAllowed(id, b.Key)
				f.mu.Unlock()
				if !valid {
					continue
				}
				if err := l.writeSpecialist(id, view, problem); err != nil {
					log.Printf("writing specialist conversation: %v", err)
				}
			}
		})
	}
	reads.Wait()
	for id := range clients {
		if _, ok := bindings[id]; !ok {
			delete(clients, id)
		}
	}
	s.specialistPages.Range(func(id, _ any) bool {
		if _, ok := bindings[id.(string)]; !ok {
			s.specialistPages.Delete(id)
		}
		return true
	})
}

func (l *session) writeSpecialist(id string, view *threadView, problem string) error {
	if view == nil {
		return l.chat.db.Exec(`INSERT INTO specialist_thread(id, problem) VALUES(?, ?)
			ON CONFLICT(id) DO UPDATE SET problem=excluded.problem WHERE problem IS NOT excluded.problem`, id, problem)
	}
	activity := view.Thread.UpdatedAt
	for _, item := range view.Items {
		if item.UpdatedAt.After(activity) {
			activity = item.UpdatedAt
		}
	}
	run := view.Thread.ActiveRunID
	rows, _, _, _, _ := l.pageRecords(view)
	if err := l.chat.db.Exec("UPDATE specialist_thread SET problem='' WHERE id=? AND problem=?",
		id, "Couldn’t read this specialist in T3."); err != nil {
		return err
	}
	cache := l.specialistWrites[id]
	if cache == nil {
		if l.specialistWrites == nil {
			l.specialistWrites = map[string]*threadWrite{}
		}
		cache = &threadWrite{}
		l.specialistWrites[id] = cache
	}
	return l.writeThreadFacts(cache, threadFacts{ID: id, ActiveRun: run, Running: run != "",
		LastActivity: activity, Specialist: true}, rows)
}

func (l *session) takeSpecialistChoices() error {
	if l.user == nil || l.feed == nil || !l.hasTable(l.device, "specialist_choice") {
		return nil
	}
	type choice struct{ thread, binding, run string }
	var choices []choice
	for r := range l.device.db.Rows("SELECT thread_id, binding, run_id FROM specialist_choice") {
		if err := r.Err(); err != nil {
			return err
		}
		choices = append(choices, choice{r.Text(0), r.Text(1), r.Text(2)})
	}
	s, f := l.user.service, l.feed
	for _, c := range choices {
		if !s.padThreadAllowed(c.thread, c.binding) || c.binding == "" {
			f.mu.Lock()
			handedBack := c.run == "" && f.handedBack[c.binding]
			f.mu.Unlock()
			if !handedBack {
				l.logRefusedSpecialistChoice(c.thread, c.binding, c.run)
			}
			continue
		}
		if c.run == "" {
			if err := l.handBackSpecialist(c.thread, c.binding); err != nil {
				return err
			}
			continue
		}
		// Never stop "whatever is running now". The choice names the run
		// shown on the card, and the server sends that exact run to T3.
		value, known := s.specialistPages.Load(c.thread)
		if !known || !validID(c.run) || value.(*threadView).Thread.ActiveRunID != c.run {
			l.logRefusedSpecialistChoice(c.thread, c.binding, c.run)
			continue
		}
		// Persist the owner's decision ahead of network I/O. A reconnect
		// or a second pad observing the same run cannot issue it again.
		f.mu.Lock()
		if !f.specialistAllowed(c.thread, c.binding) {
			f.mu.Unlock()
			l.logRefusedSpecialistChoice(c.thread, c.binding, c.run)
			continue
		}
		fresh, err := s.keepSpecialistStop(c.thread, c.run)
		f.mu.Unlock()
		if err != nil {
			return err
		}
		if !fresh {
			continue
		}
		var callErr error
		l.withT3(func(client *conversation.Client) {
			if !s.padThreadAllowed(c.thread, c.binding) {
				callErr = conversation.ErrThreadUnavailable
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			callErr = client.CallToolChecked(ctx, "t3_thread_interrupt",
				record{"threadId": c.thread, "runId": c.run, "stop": true}, nil,
				func() bool { return s.padThreadAllowed(c.thread, c.binding) })
		})
		if errors.Is(callErr, conversation.ErrThreadUnavailable) {
			l.logRefusedSpecialistChoice(c.thread, c.binding, c.run)
		} else if callErr != nil {
			log.Printf("specialist stop %s unconfirmed (%s)", digest(c.run), sendErrClass(callErr))
			if err := l.chat.db.Exec("UPDATE specialist_thread SET problem=? WHERE id=? AND active_run=?",
				"Couldn’t confirm the stop. Check the turn in T3 Code.", c.thread, c.run); err != nil {
				return err
			}
		}
	}
	return nil
}

// Remember refusals per session so a retained pad choice doesn't flood the log.
func (l *session) logRefusedSpecialistChoice(thread, binding, run string) {
	key := digest(thread + "\x00" + binding + "\x00" + run)
	if l.refusedSpecialistChoices == nil {
		l.refusedSpecialistChoices = map[string]bool{}
	}
	if l.refusedSpecialistChoices[key] {
		return
	}
	l.refusedSpecialistChoices[key] = true
	action := "hand back"
	if run != "" {
		action = "stop"
	}
	log.Printf("device %s refused specialist %s for conversation %s", l.deviceID(), action, digest(thread))
}

func (l *session) handBackSpecialist(thread, binding string) error {
	f := l.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.handedBack[binding] {
		return nil
	}
	if !f.specialistAllowed(thread, binding) {
		l.logRefusedSpecialistChoice(thread, binding, "")
		return nil
	}
	clearSelection := false
	for _, topic := range f.source.Topics {
		if topic["id"] == f.state.Selection.ID {
			b, _ := specialistStatus(topic, f.server.config.Thread, f.handedBack, true)
			clearSelection = b.Key == binding
			break
		}
	}
	if err := f.server.ownerDB.Exec("INSERT INTO specialist_handback(binding) VALUES (?)", binding); err != nil {
		return err
	}
	// The snapshot used by projections is immutable. Publish immediately,
	// including if saving the unrelated selection below fails.
	f.handedBack = maps.Clone(f.handedBack)
	f.handedBack[binding] = true
	f.revision++
	l.topicChanged = true
	if clearSelection {
		next := f.state
		next.Selection = pick{At: max(time.Now().UnixMilli(), next.Selection.At), ClearedBy: "agent"}
		return f.commit(next)
	}
	return nil
}

func (s *Server) keepSpecialistStop(thread, run string) (bool, error) {
	for r := range s.ownerDB.Rows(`INSERT INTO specialist_stopped_run(thread_id, run_id) VALUES (?, ?)
		ON CONFLICT(thread_id, run_id) DO NOTHING RETURNING pk`, thread, run) {
		return r.Err() == nil, r.Err()
	}
	return false, nil
}
