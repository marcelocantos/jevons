// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/padmod"
)

// bundleAccount is what a reader of the replicas can say about one pad.
// Served is the hash the service is publishing, At the publish it belongs
// to. A gap explains that publish only when its served_at is the same At.
type bundleAccount struct {
	Served, Running                   string
	Kind, Reason                      string
	Stage, Module, Error, GapHash     string
	At, GapAt, Until, LoadedAt, Count int64
}

// status is current, held, refused, behind, or unknown. Unknown is not
// fine: a missing running hash means the service cannot say. A gap for an
// older publish of the same hash does not explain the one being served.
func (a bundleAccount) status() string {
	if a.Served == "" || a.Running == "" {
		return "unknown"
	}
	if a.Served == a.Running {
		return "current"
	}
	if a.GapHash != a.Served || a.GapAt != a.At {
		return "behind"
	}
	switch a.Kind {
	case "held":
		if (a.Reason == "audio" || a.Reason == "pairing") && a.Until > time.Now().UnixMilli() {
			return "held"
		}
	case "timeout":
		return "timeout"
	case "refused":
		if a.Stage != "" && a.Error != "" {
			return "refused"
		}
	}
	return "behind"
}

// silent is the settled fault: the pad is on something else, or the
// service does not know what it is running, and nothing explains this publish.
func (a bundleAccount) silent() bool {
	switch a.status() {
	case "current", "held", "refused", "timeout":
		return false
	default:
		return a.Served != ""
	}
}

func (l *session) publishServedBundle(hash string, at int64) error {
	if l.chat == nil || hash == "" {
		return nil
	}
	return l.chat.db.Exec(`INSERT INTO served_bundle(pk,hash,at) VALUES(1,?,?)
		ON CONFLICT(pk) DO UPDATE SET hash=excluded.hash, at=excluded.at
		WHERE served_bundle.hash<>excluded.hash`, hash, at)
}

// publishPadDevice is the id and name this device is paired as, in its own
// chat database, so the pad can say it without keeping it (pad_device).
func (l *session) publishPadDevice() error {
	if l.chat == nil || l.user == nil || l.user.dev.ID == "" {
		return nil
	}
	return l.chat.db.Exec(`INSERT INTO pad_device(pk,id,name) VALUES(1,?,?)
		ON CONFLICT(pk) DO UPDATE SET id=excluded.id, name=excluded.name
		WHERE pad_device.id<>excluded.id OR pad_device.name<>excluded.name`, l.user.dev.ID, l.user.dev.Name)
}

func (l *session) bundleAccount() bundleAccount {
	var a bundleAccount
	if l.chat != nil {
		for r := range l.chat.db.Rows(`SELECT hash, at FROM served_bundle WHERE pk=1`) {
			if err := r.Err(); err != nil {
				log.Printf("could not read the served bundle: %v", err)
				return a
			}
			a.Served = r.Text(0)
			a.At = r.Int64(1)
		}
	}
	if l.device == nil || a.Served == "" {
		return a
	}
	// Never materialise an unbounded device value, or combine installations.
	const maxFactBytes = 32 << 10
	for r := range l.device.db.Rows(`WITH latest AS (
		SELECT pad_id, value FROM pad_state WHERE key='running_bundle'
		ORDER BY at DESC, pad_id LIMIT 1)
		SELECT CASE WHEN length(CAST(p.value AS BLOB))<=? THEN p.value END,
		       CASE WHEN length(CAST(g.value AS BLOB))<=? THEN g.value END, g.at
		FROM latest p LEFT JOIN pad_state g ON p.pad_id=g.pad_id AND g.key=?`,
		maxFactBytes, maxFactBytes, "bundle_gap/"+a.Served) {
		if err := r.Err(); err != nil {
			log.Printf("could not read the bundle a device runs: %v", err)
			return a
		}
		a.decode(r.Text(0), r.Text(1), r.Int64(2))
	}
	return a
}

const (
	audioHoldMS        = 300_000
	pairHoldMS         = 120_000
	maxModuleBytes     = 128
	maxDiagnosticBytes = 4096
)

func (a *bundleAccount) decode(running, gap string, written int64) {
	var b RunningBundle
	if json.Unmarshal([]byte(running), &b) != nil || !bundleHashOK(b.Hash) || b.LoadedAt <= 0 || b.LoadedAt > 253402300799999 {
		return
	}
	a.Running, a.LoadedAt = b.Hash, b.LoadedAt
	var g struct {
		Hash, Kind, Reason, Stage, Module, Error string
		ServedAt                                 int64 `json:"served_at"`
		Until, Count                             int64
	}
	if gap == "" || json.Unmarshal([]byte(gap), &g) != nil || g.ServedAt != a.At || (g.Hash != "" && g.Hash != a.Served) ||
		len(g.Module) > maxModuleBytes || len(g.Error) > maxDiagnosticBytes || g.Count < 0 || g.Count > 2147483647 {
		return
	}
	switch g.Kind {
	case "held":
		if g.Stage != "" || g.Module != "" || g.Error != "" || g.Count != 0 || g.Until <= 0 {
			return
		}
		limit := int64(audioHoldMS)
		if g.Reason == "pairing" {
			limit = pairHoldMS
		} else if g.Reason != "audio" {
			return
		}
		// Anchor to the original write, never renew a hold by reading it.
		if written <= 0 || written > time.Now().UnixMilli()+limit {
			return
		}
		g.Until = min(g.Until, max(written, a.At)+limit)
		if g.Until > time.Now().UnixMilli()+limit {
			return
		}
	case "refused", "timeout":
		switch g.Stage {
		// "frame" is the warm view after the first (Android PadSession.load).
		case "load", "init", "restore", "view", "frame":
		default:
			return
		}
		if g.Reason != "" || g.Until != 0 {
			return
		}
		if g.Kind == "timeout" {
			if g.Count < 1 || g.Error != "" || g.Module != "" {
				return
			}
		} else if g.Error == "" || g.Module == "" || strings.Trim(g.Module, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" || g.Count != 0 {
			return
		}
	default:
		return
	}
	a.GapHash, a.Kind, a.Reason, a.Module, a.Error = a.Served, g.Kind, g.Reason, g.Module, g.Error
	a.Stage, a.GapAt, a.Until, a.Count = g.Stage, g.ServedAt, g.Until, g.Count
}

func bundleHashOK(h string) bool {
	if len(h) != 64 && len(h) != 16 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil
}

// republish is a lab publish of the embedded bundle, one comment further on,
// so the hash changes. It does not start from the bundle now being served:
// that one may be the broken publish, and a later good publish must compile.
func republish(_ padmod.Bundle) (padmod.Bundle, error) {
	base, err := padmod.Load()
	if err != nil {
		return padmod.Bundle{}, err
	}
	modules := make(map[string]string, len(base.Modules))
	for name, source := range base.Modules {
		if name == "bundle_hash" {
			continue
		}
		modules[name] = source
	}
	modules["jevons"] += "\n-- republished " + strconv.FormatInt(time.Now().UnixNano(), 10) + "\n"
	return padmod.Seal(modules)
}

// republishBroken is a lab refusal: the served hash names these bytes, and
// the entry does not compile.
func republishBroken(b padmod.Bundle) (padmod.Bundle, error) {
	modules := make(map[string]string, len(b.Modules))
	for name, source := range b.Modules {
		if name == "bundle_hash" {
			continue
		}
		modules[name] = source
	}
	modules["jevons"] = "this is not luau\n"
	return padmod.Seal(modules)
}

// bundleLine is the service log's line for a pad's bundle state: short
// hashes, and what the service holds about why it is not current (kind,
// reason, stage, module, a bounded error, until), so "which module timed
// out" is in the log (notes/log-gaps-2026-12-18.md item 6).
func bundleLine(device, status string, a bundleAccount) string {
	short := func(h string) string {
		if len(h) > 8 {
			return h[:8]
		}
		if h == "" {
			return "none"
		}
		return h
	}
	line := fmt.Sprintf("device %s bundle is %s: running %s, served %s", device, status, short(a.Running), short(a.Served))
	for _, f := range [][2]string{{"kind", a.Kind}, {"reason", a.Reason}, {"stage", a.Stage}, {"module", a.Module}} {
		if f[1] != "" {
			line += " " + f[0] + "=" + f[1]
		}
	}
	if a.Count != 0 {
		line += fmt.Sprintf(" count=%d", a.Count)
	}
	if a.Until > 0 {
		line += " until=" + time.UnixMilli(a.Until).Format(time.TimeOnly)
	}
	if a.Error != "" {
		e := a.Error
		if len(e) > 200 {
			e = e[:200] + "…"
		}
		line += fmt.Sprintf(" error=%q", e)
	}
	return line
}
