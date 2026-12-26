// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// A device replica is disposable. Keep only typed readings in the
// service's private owner database, never the original JSON.
func (l *session) keepPower() error {
	db := l.user.service.ownerDB
	if db == nil {
		return nil
	}
	for r := range l.device.db.Rows("SELECT at, value FROM pad_state WHERE key = 'power_sample' ORDER BY at DESC LIMIT 1") {
		if err := r.Err(); err != nil {
			return err
		}
		at := r.Int64(0)
		if at == l.powerAt {
			return nil
		}
		var v struct {
			Started, Elapsed, Charge, Off, Requests, Empty, Mic, Recogniser int64
			Charging, Screen                                                bool
			Transport                                                       string
		}
		if json.Unmarshal([]byte(r.Text(1)), &v) != nil || v.Elapsed < v.Started || v.Empty > v.Requests {
			return errors.New("invalid power reading")
		}
		switch v.Transport {
		case "wifi", "cellular", "ethernet", "other", "none":
		default:
			return errors.New("invalid power transport")
		}
		// The connection also belongs to the words and settings writers.
		// A sample must never nest a transaction in theirs or vice versa.
		service := l.user.service
		service.words.mu.Lock()
		defer service.words.mu.Unlock()
		id := l.user.dev.ID
		err := inTx(db, func(tx *sqlpipe.Tx) error {
			if err := tx.Exec(`INSERT INTO pad_power (device_id, at, started_ms, elapsed_ms, charge_uah, charging, screen_on, screen_off_ms,
                transport, requests, empty, mic_ms, recogniser_ms)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(device_id, at) DO NOTHING`, id, at, v.Started, v.Elapsed, v.Charge, v.Charging, v.Screen, v.Off,
				v.Transport, v.Requests, v.Empty, v.Mic, v.Recogniser); err != nil {
				return err
			}
			return tx.Exec("DELETE FROM pad_power WHERE at < ?", time.Now().Add(-7*24*time.Hour).UnixMilli())
		})
		if err == nil {
			l.powerAt = at
		}
		return err
	}
	return nil
}
