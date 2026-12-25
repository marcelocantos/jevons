// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Alert wakes on iOS (docs/design/wake.md, "Alert wakes"). A high wake to an
// iPad is a visible alert so that iOS delivers it even to an app the owner
// swiped away. What passes through Apple is a fixed line and ref, an opaque
// name for the alert that changed. The app's notification extension asks
// the service for that alert over the pad's own authenticated path and
// shows it in the words the bundle's topicpush.luau gives it.

// wakeRefKeyBytes is the size of the key refs are made with.
const wakeRefKeyBytes = 32

var wakeRefPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// wakeAlertModule is the bundle module that says what an alert shows. It is
// pure (no require, no host), so the extension runs it on its own.
const wakeAlertModule = "topicpush"

// lead is the alert a high wake is about: of those that are new or changed
// since the device was last woken, the most recently raised (alertFacts
// values end "@raised_at"); the smallest id among equals. "" when nothing
// is new.
func (b *wakeBook) lead(id string, alerts map[string]string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var before map[string]string
	if snap := b.devices[id]; snap != nil {
		before = snap.Alerts
	}
	best, bestAt := "", int64(-1)
	for k, v := range alerts {
		if before[k] == v {
			continue
		}
		at := int64(0)
		if i := strings.LastIndexByte(v, '@'); i >= 0 {
			at, _ = strconv.ParseInt(v[i+1:], 10, 64)
		}
		if at > bestAt || at == bestAt && k < best {
			best, bestAt = k, at
		}
	}
	return best
}

// ref is the opaque name of device id's alert alertID: the same for the
// same topic, so a later alert for it replaces the one showing (it is also
// the collapse id), and meaningless to anyone without refKey. "" when there
// is no alert, or no key can be made.
func (b *wakeBook) ref(id, alertID string) string {
	if alertID == "" {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.refKey) != wakeRefKeyBytes {
		key := make([]byte, wakeRefKeyBytes)
		if _, err := rand.Read(key); err != nil {
			return ""
		}
		b.refKey = key
	}
	return refWith(b.refKey, id, alertID)
}

func refWith(key []byte, id, alertID string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "\n" + alertID))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// refKeyCopy is the key refs are read back with; nil before the first ref.
func (b *wakeBook) refKeyCopy() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.refKey) != wakeRefKeyBytes {
		return nil
	}
	return append([]byte(nil), b.refKey...)
}

// alertRow finds the topic row whose ref, for device id, is ref, in the
// device's chat database, with its JSON columns decoded: what topicpush.alert
// takes. Any row, not only one that still needs the owner: an alert answered
// while its push was on the way is still shown in its own words, and the
// app's bundle takes it down when it next runs. nil when no row has it.
func alertRow(db linkDB, key []byte, id, ref string) (record, error) {
	if key == nil {
		return nil, nil
	}
	rows, err := db.Query(`SELECT id, title, badge, state, summary, ask, ask_hash, answered_hash, snoozed_until,
		options, asks, needs, fallback, severity, raised_at FROM topic`)
	if err != nil {
		return nil, err
	}
	names := []string{"id", "title", "badge", "state", "summary", "ask", "ask_hash", "answered_hash", "snoozed_until",
		"options", "asks", "needs", "fallback", "severity", "raised_at"}
	decoded := map[string]bool{"options": true, "asks": true, "fallback": true}
	for _, r := range rows.Rows {
		topic, _ := r[0].(string)
		if topic == "" || !hmac.Equal([]byte(refWith(key, id, topic)), []byte(ref)) {
			continue
		}
		out := record{}
		for i, name := range names {
			v := r[i]
			if text, ok := v.(string); ok && decoded[name] {
				var value any
				if text == "" || json.Unmarshal([]byte(text), &value) != nil {
					continue
				}
				v = value
			}
			out[name] = v
		}
		return out, nil
	}
	return nil, nil
}

// alert answers the extension: GET /v1/pad/alert?ref=<ref>, with the pad's
// token. {row, module}: the topic row the ref names, and the bundle's
// topicpush source the extension shows it with (the same one this service
// serves the pad, so the words are the bundle's). 404 when no row has the
// ref (the topic is gone); the extension then leaves the fixed line.
func (s *Server) alert(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	ref := r.URL.Query().Get("ref")
	if !dev.Chat {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !wakeRefPattern.MatchString(ref) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := s.wake.refKeyCopy()
	var row record
	if !s.readDeviceChat(dev, func(db linkDB, _ *session) error {
		var err error
		row, err = alertRow(db, key, dev.ID, ref)
		return err
	}) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if row == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	sendJSON(w, record{"row": row, "module": s.bundle.Modules[wakeAlertModule]})
}

// labAlert is alert for the lab's one device.
func (l *session) labAlert(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.allow(w, r) {
		return
	}
	ref := r.URL.Query().Get("ref")
	if !wakeRefPattern.MatchString(ref) || l.labWake == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	row, err := alertRow(l.chat.db, l.labWake.refKeyCopy(), "lab", ref)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if row == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	sendJSON(w, record{"row": row, "module": l.bundle.Modules[wakeAlertModule]})
}
