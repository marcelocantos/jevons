// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// NoticeChange is the complete assertion a local tool makes about one key.
// Only the service supplies times. An omitted optional field replaces its old value.
type NoticeChange struct {
	Op, Source, Key, Title, Body, Action, Severity string
}

var sourceSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

func (n NoticeChange) validate() error {
	if !sourceSlug.MatchString(n.Source) || n.Source == "loadmon" {
		return errors.New("expected a lowercase source slug (loadmon is reserved)")
	}
	if !utf8.ValidString(n.Key) || n.Key == "" || len(n.Key) > 256 || strings.TrimSpace(n.Key) != n.Key || strings.IndexFunc(n.Key, unicode.IsControl) >= 0 {
		return errors.New("expected a stable key of 1 to 256 bytes")
	}
	if n.Op == "clear" && n.Title+n.Body+n.Severity+n.Action == "" {
		return nil
	}
	if n.Op != "raise" {
		return errors.New("use raise, or clear with only source and key")
	}
	if !utf8.ValidString(n.Title) || strings.TrimSpace(n.Title) == "" || len(n.Title) > 256 || strings.IndexFunc(n.Title, unicode.IsControl) >= 0 {
		return errors.New("expected a one-line title of 1 to 256 bytes")
	}
	if !utf8.ValidString(n.Body) || len(n.Body) > 4096 || strings.ContainsRune(n.Body, 0) {
		return errors.New("body must fit in 4096 bytes without NUL")
	}
	switch n.Severity {
	case "info", "warning", "critical":
	default:
		return errors.New("severity must be info, warning or critical")
	}
	if n.Action != "" {
		u, err := url.Parse(n.Action)
		if err != nil || !utf8.ValidString(n.Action) || !strings.HasPrefix(n.Action, "https://") || u.Hostname() == "" || u.User != nil || len(n.Action) > 2048 || strings.ContainsAny(n.Action, " \\") {
			return errors.New("action must be an HTTPS link without user information (2048 bytes maximum)")
		}
	}
	return nil
}

// Producers still use the same local socket. A source owns one stable key.
func (s *Server) changeNotice(n NoticeChange) error {
	if err := n.validate(); err != nil {
		return err
	}
	id := "notice:" + n.Source + "/" + n.Key
	var items map[string]contextTopic
	if n.Op == "raise" {
		items = map[string]contextTopic{id: toolTopic(n, time.Now().UnixMilli())}
	}
	if err := s.topics.replaceContext(id, false, items); err != nil {
		return err
	}
	s.shareTopics()
	return nil
}

func toolTopic(n NoticeChange, at int64) contextTopic {
	purpose := "warning"
	if n.Severity == "info" {
		purpose = "result"
	}
	return contextTopic{Title: n.Source + " · " + n.Title, Badge: n.Title, Summary: n.Body, Action: n.Action, Severity: n.Severity, Purpose: purpose, Raised: at}
}

// Import once, even when there was no previous writer. Never resurrect
// a cleared topic from an old database on the next start.
func (s *Server) importTopics(root string) error {
	f := s.topics
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state.Imported {
		return nil
	}
	path := filepath.Join(root, "notices.db")
	next := f.state
	if _, err := os.Stat(path); err == nil {
		db, err := openServiceDB(path, noticeDDL)
		if err != nil {
			return err
		}
		defer db.Close()
		next.Context = cloneContext(next.Context)
		for r := range db.Rows("SELECT source, notice_key, title, body, action, severity, raised_at FROM notice WHERE cleared_at IS NULL") {
			if err := r.Err(); err != nil {
				return err
			}
			n := NoticeChange{Op: "raise", Source: r.Text(0), Key: r.Text(1), Title: r.Text(2), Body: r.Text(3), Action: r.Text(4), Severity: r.Text(5)}
			if err := n.validate(); err != nil {
				return err
			}
			id := "notice:" + n.Source + "/" + n.Key
			item := toolTopic(n, r.Int64(6))
			item.Hash = digest(id)
			next.Context[id] = item
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	next.Imported = true
	return f.commit(next)
}
