// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const commentaryOverseer = "mcp:" + overseerCaller

const commentarySources = "SELECT bundle, thread, missing_thread, arrived FROM commentary_source ORDER BY bundle"

type CommentaryRouteCommand struct {
	Op, AppID, Flavour, ThreadID, Caller string
}

type CommentaryRoute struct {
	AppID    string `json:"app_id"`
	Flavour  string `json:"flavour"`
	ThreadID string `json:"thread_id"`
	Missing  bool   `json:"missing,omitempty"`
}

type commentaryRouteFact struct {
	thread, missing   string
	explicit, arrived bool
}

func commentaryRouteFacts(rows []record) map[string]commentaryRouteFact {
	facts := make(map[string]commentaryRouteFact, len(rows))
	for _, row := range rows {
		facts[rowText(row, "bundle")] = commentaryRouteFact{
			thread: rowText(row, "thread"), missing: rowText(row, "missing_thread"), explicit: row["thread"] != nil, arrived: rowInt(row, "arrived") != 0,
		}
	}
	return facts
}

func commentaryIdentity(bundle string) (app, flavour string) {
	if app, dev := strings.CutSuffix(bundle, ".dev"); dev {
		return app, "dev"
	}
	return bundle, "release"
}

func ControlCommentaryRoutes(root string, c CommentaryRouteCommand) ([]CommentaryRoute, error) {
	if !CanCallOwner(c.Caller) {
		return nil, errors.New("only the Jevons Overseer can manage commentary routes")
	}
	if err := privateRoot(root); err != nil {
		return nil, err
	}
	var cfg Config
	if err := readPrivate(filepath.Join(root, "jevons.json"), &cfg); err != nil {
		return nil, err
	}
	path := filepath.Join(root, "presence.db")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	// The presence store holds facts local to this Mac. This short-lived
	// connection updates only commentary_source. The commentator sees
	// the committed rows on its next lease pass.
	db, err := openServiceDB(path, "")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	switch c.Op {
	case "bind", "unbind":
		bundle := c.AppID
		if c.Flavour == "dev" {
			bundle += ".dev"
		}
		if c.AppID == "" || noticeKey(bundle) != bundle || strings.HasSuffix(c.AppID, ".dev") ||
			(c.Flavour != "dev" && c.Flavour != "release") {
			return nil, errors.New("supply an app id and a build flavour (dev or release)")
		}
		if (c.Op == "bind" && (!validID(c.ThreadID) || len(c.ThreadID) > commentaryIDMax)) ||
			(c.Op == "unbind" && c.ThreadID != "") {
			return nil, errors.New("supply a T3 thread id for bind only")
		}
		// An empty thread overrides a legacy config entry. NULL means that
		// a source has merely been seen, and can still use its config entry.
		if err := inTx(db, func(tx *sqlpipe.Tx) error {
			return tx.Exec(`INSERT INTO commentary_source(bundle, thread) VALUES (?, ?)
			ON CONFLICT(bundle) DO UPDATE SET thread=excluded.thread, missing_thread='',
				arrived=CASE WHEN coalesce(commentary_source.thread, ?) = excluded.thread
					AND commentary_source.missing_thread = '' THEN commentary_source.arrived ELSE 0 END
			WHERE commentary_source.thread IS NULL OR commentary_source.thread != excluded.thread
				OR commentary_source.missing_thread != ''`, bundle, c.ThreadID, cfg.Commentary.Threads[bundle])
		}); err != nil {
			return nil, err
		}
	case "list":
	default:
		return nil, errors.New("use list, bind or unbind")
	}
	return readCommentaryRoutes(db, cfg.Commentary.Threads)
}

func (p *factStore) writeCommentarySource(statement string, args ...any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	if err := inTx(p.db, func(tx *sqlpipe.Tx) error { return tx.Exec(statement, args...) }); err != nil {
		return err
	}
	return p.tell()
}

func readCommentaryRoutes(db *sqlpipe.Database, legacy map[string]string) ([]CommentaryRoute, error) {
	rows, err := query(db, commentarySources)
	if err != nil {
		return nil, err
	}
	threads := make(map[string]string, len(rows)+len(legacy))
	maps.Copy(threads, legacy)
	facts := commentaryRouteFacts(rows)
	for bundle, fact := range facts {
		if _, exists := threads[bundle]; fact.explicit || !exists {
			threads[bundle] = fact.thread
		}
	}
	routes := make([]CommentaryRoute, 0, len(threads))
	for _, bundle := range slices.Sorted(maps.Keys(threads)) {
		app, flavour := commentaryIdentity(bundle)
		routes = append(routes, CommentaryRoute{AppID: app, Flavour: flavour, ThreadID: threads[bundle],
			Missing: threads[bundle] != "" && threads[bundle] == facts[bundle].missing})
	}
	return routes, nil
}

func (c *commentator) followCommentaryRoutes(p *factStore) error {
	c.discoverSource = func(bundle, day string) error {
		return p.writeCommentarySource(`INSERT INTO commentary_source(bundle, discovered_day)
			SELECT ?, ?
			WHERE (SELECT count(*) FROM commentary_source WHERE thread IS NULL) < ?
				AND (SELECT count(*) FROM commentary_source WHERE discovered_day = ?) < ?
			ON CONFLICT(bundle) DO NOTHING`, bundle, day, commentaryUnboundSources, day, commentarySourcesPerDay)
	}
	c.markMissing = func(bundle, thread string) error {
		return p.writeCommentarySource(`INSERT INTO commentary_source(bundle, missing_thread) VALUES (?, ?)
			ON CONFLICT(bundle) DO UPDATE SET missing_thread=excluded.missing_thread, arrived=0
			WHERE coalesce(commentary_source.thread, ?) = excluded.missing_thread
				AND commentary_source.missing_thread != excluded.missing_thread`, bundle, thread, c.threads[bundle])
	}
	c.markArrived = func(bundle, missing string) error {
		return p.writeCommentarySource(`UPDATE commentary_source SET arrived=1
			WHERE bundle = ? AND missing_thread = ? AND coalesce(thread, ?) = ?`, bundle, missing, c.threads[bundle], missing)
	}
	c.saveArrivalBudget = func(b commentaryArrivalBudget) error {
		return p.writeCommentarySource(`INSERT INTO commentary_arrival_budget(pk, utc_day, used, last_ms)
			VALUES (1, ?, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET utc_day=excluded.utc_day, used=excluded.used, last_ms=excluded.last_ms`,
			b.day, b.used, b.last.UnixMilli())
	}
	p.mu.Lock()
	budget, err := query(p.db, "SELECT utc_day, used, last_ms FROM commentary_arrival_budget WHERE pk = 1")
	p.mu.Unlock()
	if err != nil {
		return err
	}
	if len(budget) != 0 {
		c.arrivalBudget = commentaryArrivalBudget{
			day: rowText(budget[0], "utc_day"), used: rowInt(budget[0], "used"),
			last: time.UnixMilli(rowInt(budget[0], "last_ms")),
		}
	}
	// A local QueryWatch sees this handle's transactions. Refresh after
	// a foreign commit as well, since the MCP tool has its own handle.
	var version int64 = -1
	c.refreshRoutes = func() error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.db == nil {
			return errStoreClosed
		}
		current, err := p.db.Query("PRAGMA data_version")
		if err != nil {
			return err
		}
		next := current.Rows[0][0].(int64)
		if next == version {
			return nil
		}
		rows, err := query(p.db, commentarySources)
		if err != nil {
			return err
		}
		facts := commentaryRouteFacts(rows)
		c.routeFacts.Store(&facts)
		version = next
		return nil
	}
	return p.subscribe(commentarySources, func(_ *sqlpipe.Database, rows []record) error {
		facts := commentaryRouteFacts(rows)
		c.routeFacts.Store(&facts)
		return nil
	})
}

func (s *Server) clearUnroutedCommentaryNotices() error {
	s.topics.mu.Lock()
	var keys []string
	for id, topic := range s.topics.state.Context {
		if key, commentary := strings.CutPrefix(id, "notice:commentary/"); commentary && topic.Revision == "unrouted" {
			keys = append(keys, key)
		}
	}
	s.topics.mu.Unlock()
	for _, key := range keys {
		if err := s.changeNotice(NoticeChange{Op: "clear", Source: "commentary", Key: key}); err != nil {
			return err
		}
	}
	return nil
}

func validCommentaryBundle(bundle string) bool {
	app, _ := commentaryIdentity(bundle)
	return app != "" && noticeKey(bundle) == bundle
}

func (c *commentator) sourceFact(bundle string) (commentaryRouteFact, bool) {
	if facts := c.routeFacts.Load(); facts != nil {
		fact, ok := (*facts)[bundle]
		return fact, ok
	}
	return commentaryRouteFact{}, false
}

func (c *commentator) route(bundle string) (thread, missing string) {
	thread = c.threads[bundle]
	fact, _ := c.sourceFact(bundle)
	if fact.explicit {
		thread = fact.thread
	}
	if thread == fact.missing {
		return "", fact.missing
	}
	return thread, ""
}

func (c *commentator) ownerThread(r *commentaryRun) string {
	thread, _ := c.route(r.bundle)
	return thread
}

func (c *commentator) arrivalSent(bundle string) bool {
	fact, _ := c.sourceFact(bundle)
	return fact.arrived
}

const (
	commentaryUnboundSources  = 32
	commentarySourcesPerDay   = 8
	commentaryArrivalsPerDay  = 4
	commentaryArrivalInterval = 15 * time.Minute
)

type commentaryArrivalBudget struct {
	day  string
	used int64
	last time.Time
}

func (b commentaryArrivalBudget) exhausted(day string) bool {
	return day < b.day || day == b.day && b.used >= commentaryArrivalsPerDay
}

func (c *commentator) discoverOrphan(bundle string, now time.Time) bool {
	if _, known := c.sourceFact(bundle); known {
		return true
	}
	day := now.UTC().Format(time.DateOnly)
	if c.arrivalBudget.exhausted(day) {
		c.commentaryLimitNotice(day)
		return false
	}
	if c.discoverSource == nil {
		return false
	}
	if err := c.discoverSource(bundle, day); err != nil {
		log.Printf("commentary: source %q could not be recorded: %v", bundle, err)
		return false
	}
	if _, known := c.sourceFact(bundle); known {
		return true
	}
	c.commentaryLimitNotice(day)
	return false
}

func (c *commentator) commentaryLimitNotice(day string) {
	if c.limitNoticeDay == day || c.notify == nil {
		return
	}
	c.limitNoticeDay = day
	c.notify(NoticeChange{Op: "raise", Source: "commentary", Key: "unbound/source-limit",
		Severity: "warning", Kind: noticeState, Revision: day,
		Title: "Unbound commentary reached its limit",
		Body:  "Jevons pauses new commentary arrivals when the daily limits or the unbound source list are full. Bind a trusted app to its thread in commentary_routes to resume its notes."})
}
