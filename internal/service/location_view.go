// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"log"
	"time"
)

// The phone wraps only the relay read key for each paired viewer's current
// process. No position, link or plaintext key passes through these tables.
func (l *session) takeLocationAccess(now time.Time) (bool, error) {
	if l.user != nil && !l.user.dev.Chat {
		return false, nil
	}
	device := l.deviceID()
	s := l.location
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	if l.hasDeviceColumns("location_reader", "public_key") {
		key := ""
		for r := range l.device.db.Rows("SELECT public_key FROM location_reader WHERE pk = 1") {
			if err := r.Err(); err != nil {
				return false, err
			}
			if raw, err := base64.StdEncoding.Strict().DecodeString(r.Text(0)); err == nil && len(raw) == 91 {
				parsed, err := x509.ParsePKIXPublicKey(raw)
				if pub, ok := parsed.(*ecdsa.PublicKey); err == nil && ok && pub.Curve == elliptic.P256() {
					key = r.Text(0)
				}
			}
		}
		if old := s.readers[device]; old != key {
			for _, grants := range s.grants {
				delete(grants, old)
			}
			delete(s.readers, device)
			if key != "" {
				s.readers[device] = key
			}
			changed = true
		}
	}
	if l.hasDeviceColumns("location_grant", "share_id", "reader", "envelope") {
		for r := range l.device.db.Rows("SELECT share_id, reader, envelope FROM location_grant") {
			if err := r.Err(); err != nil {
				return false, err
			}
			id, key, wrapped := r.Text(0), r.Text(1), r.Text(2)
			f := s.shares[id]
			if !f.Minted || f.Device != device || f.Until <= now.UnixMilli() || f.StoppedAt != 0 || len(wrapped) != base64.StdEncoding.EncodedLen(91+12+32+16) {
				continue
			}
			if _, err := base64.StdEncoding.Strict().DecodeString(wrapped); err != nil {
				continue
			}
			for viewer, current := range s.readers {
				if viewer != device && key == current && s.grants[id][key] != wrapped {
					if s.grants[id] == nil {
						s.grants[id] = map[string]string{}
					}
					s.grants[id][key] = wrapped
					changed = true
				}
			}
		}
	}
	if changed {
		s.version++
	}
	return changed, nil
}

func (l *session) writeLocationAccess(shares map[string]locationFact) error {
	if l.user != nil && !l.user.dev.Chat || !l.hasTable(l.chat, "location_viewer") {
		return nil
	}
	device := l.deviceID()
	s := l.location
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	viewers, access := map[string]string{}, map[string]string{}
	for id, f := range shares {
		if f.Minted && f.Until > now && f.StoppedAt == 0 {
			if f.Device == device {
				for viewer, key := range s.readers {
					if viewer != device {
						viewers[viewer] = key
					}
				}
			} else if grant := s.grants[id][s.readers[device]]; grant != "" {
				access[id] = grant
			}
		}
	}
	// Remove withdrawn capabilities without moving another row's identity.
	for _, set := range []struct {
		rows                map[string]string
		read, remove, write string
	}{
		{viewers, "SELECT device_id FROM location_viewer", "DELETE FROM location_viewer WHERE device_id = ?",
			"INSERT INTO location_viewer(device_id,public_key) VALUES(?,?) ON CONFLICT(device_id) DO UPDATE SET public_key=excluded.public_key WHERE public_key!=excluded.public_key"},
		{access, "SELECT share_id FROM location_access", "DELETE FROM location_access WHERE share_id = ?",
			"INSERT INTO location_access(share_id,envelope) VALUES(?,?) ON CONFLICT(share_id) DO UPDATE SET envelope=excluded.envelope WHERE envelope!=excluded.envelope"},
	} {
		var gone []string
		for r := range l.chat.db.Rows(set.read) {
			if err := r.Err(); err != nil {
				return err
			}
			if set.rows[r.Text(0)] == "" {
				gone = append(gone, r.Text(0))
			}
		}
		for _, id := range gone {
			if err := l.chat.db.Exec(set.remove, id); err != nil {
				return err
			}
		}
		for id, value := range set.rows {
			if err := l.chat.db.Exec(set.write, id, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// Read the complete current set under the same lock as note, including a
// share and its stop that first arrived in the same replica change.
func (s *sharedLocation) projectShares(feed *topicFeed) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := map[string]contextTopic{}
	for id, f := range s.shares {
		if f.Recipient == "" {
			continue
		}
		c := contextTopic{Title: "Live location", Badge: "Location", Purpose: "work", Action: "location:" + id, Raised: f.StartedAt, Kind: noticeState, Revision: "live"}
		name := "context:location/" + id
		if f.StoppedAt != 0 || f.Until <= time.Now().UnixMilli() {
			// A topic is for what needs the owner's attention. A share that
			// ran to its end, or that the owner stopped and the server
			// confirmed, needs none: its live topic simply goes.
			ended, ok := endedLocationTopic(f)
			if !ok {
				continue
			}
			name += "/ended"
			ended.Action = c.Action
			c = ended
		}
		items[name] = c
	}
	return feed.replaceContext("context:location/", true, items)
}

// endedLocationTopic is the topic for a share that has ended, and false when
// it ended without trouble. Only a problem, or a stop still waiting for the
// server to confirm (which clears itself), reaches the owner.
func endedLocationTopic(f locationFact) (contextTopic, bool) {
	c := contextTopic{Title: "Location sharing with " + f.Recipient + " ended", Badge: "Share ended", Purpose: "result", Raised: f.Until, Kind: noticeEvent}
	if f.StoppedAt <= 0 || f.StoppedAt >= f.Until {
		return c, false
	}
	c.Raised = f.StoppedAt
	switch {
	case f.StoppedBy == stoppedUnsent && f.Signal != nil:
		c.Title, c.Badge = "Location not shared with "+f.Recipient, "Not shared"
		c.Summary = f.Signal.Problem
	case f.Minted && !f.OffHost && f.StoppedBy != stoppedUnsent && f.Until > time.Now().UnixMilli():
		c.Title, c.Badge, c.Kind = "Stopping location sharing", "Stopping", noticeState
		c.Summary = "Stop requested. Waiting for the location server to confirm."
	case f.Signal != nil && f.Signal.Problem != "":
		c.Summary = "Signal could not deliver the link. " + f.Signal.Problem
	case f.Cause == "gone":
		c.Summary = "The location server ended the share."
	case f.Cause == "interrupted":
		c.Summary = "The phone stopped publishing after an interruption."
	default:
		return c, false
	}
	// Each end the card can say is its own: put away as stopping, it still
	// says that the link was never delivered.
	c.Revision = digest(c.Title + "\n" + c.Summary)
	return c, true
}

func (s *sharedLocation) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Only recognised causes from the device that stopped this share are shown.
func (s *sharedLocation) recordInterruption(id, cause, device string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.shares[id]
	if f.StoppedBy != device || f.StoppedAt == 0 || f.Cause != "" || (cause != "gone" && cause != "interrupted") {
		return false
	}
	f.Cause = cause
	s.shares[id] = f
	s.version++
	if s.path != "" {
		if err := save(s.path, s.shares); err != nil {
			log.Printf("location: could not save interruption: %v", err)
		}
	}
	return true
}

// The service alarm covers expiry and removal even when both pads sleep.
func (s *sharedLocation) nextDeadline(at int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.shares {
		next := f.Until
		if f.expired {
			next += locationKept.Milliseconds()
		}
		if at == 0 || next < at {
			at = next
		}
	}
	return at
}
