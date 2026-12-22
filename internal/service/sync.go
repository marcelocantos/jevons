// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package service serves a private conversation to paired Jevons clients.
package service

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"iter"
	"log"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

//go:embed device.sql
var deviceDDL string

//go:embed chat.sql
var chatBaseDDL string

//go:embed notice.sql
var noticeDDL string

//go:embed applet.sql
var appletDDL string

//go:embed practice.sql
var geoDDL string

var chatDDL = geoDDL + "\n" + chatBaseDDL + "\n" + noticeDDL + "\n" + appletDDL

const micDDL = "CREATE TABLE mic (pk INTEGER PRIMARY KEY, value TEXT NOT NULL);"
const wordsDDL = "CREATE TABLE words (pk INTEGER PRIMARY KEY, value TEXT NOT NULL);"

// One link belongs to one authenticated installation. Its caller serializes
// writes and exchanges. Voice links are transient and never open a file.
type link struct {
	db      linkDB
	watch   *chatWatch
	replica string
	source  *sqlpipe.Master
	sink    *sqlpipe.Replica
}

// One writer per master. Independent readers (including a backup) can
// briefly delay a commit. Allow a second before failing, and
// install the busy handler before sqlift first reads the schema.
func openServiceDB(path, ddl string) (*sqlpipe.Database, error) {
	db, err := sqlpipe.OpenDatabase(path)
	if err != nil {
		return nil, err
	}
	if err = db.Exec("PRAGMA busy_timeout = 1000"); err == nil && ddl != "" {
		err = db.Migrate(ddl)
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func openLink(path, ddl string, source bool) (*link, error) {
	db, err := openServiceDB(path, ddl)
	if err != nil {
		return nil, err
	}
	p := &link{db: db}
	if source {
		p.source, err = sqlpipe.NewMaster(db, sqlpipe.MasterConfig{})
		p.watch = &chatWatch{Database: db}
		p.db = p.watch
	} else {
		// A replica takes the master's schema, every table included, so a
		// pad whose bundle declares a new table keeps syncing (a replica
		// that refused, or tracked a fixed list, stopped: 2026-12-14).
		p.sink, err = sqlpipe.NewReplica(db, sqlpipe.ReplicaConfig{SchemaPolicy: sqlpipe.SchemaAdopt})
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return p, nil
}
func (p *link) close() {
	if p == nil {
		return
	}
	if p.source != nil {
		p.watch.interrupt()
		_ = p.source.Close()
	}
	if p.sink != nil {
		_ = p.sink.Close()
	}
	if err := p.db.Close(); err != nil {
		// sqlite keeps a database open while a statement on it is.
		log.Printf("a sync database did not close: %v", err)
	}
}

func batch(out []sqlpipe.OutMessage) []byte {
	raw := binary.LittleEndian.AppendUint32(nil, uint32(len(out)))
	for _, m := range out {
		raw = append(raw, sqlpipe.Serialize(m.Msg)...)
	}
	return raw
}

func unpack(data []byte) ([]sqlpipe.Message, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if len(data) < 4 {
		return nil, errors.New("missing batch count")
	}
	count := binary.LittleEndian.Uint32(data)
	data = data[4:]
	var msgs []sqlpipe.Message
	for range count {
		if len(data) < 4 {
			return nil, errors.New("missing message size")
		}
		n := int(binary.LittleEndian.Uint32(data)) + 4
		if n > len(data) || n < 5 {
			return nil, errors.New("incomplete message")
		}
		msg, err := sqlpipe.Deserialize(data[:n])
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, msg)
		data = data[n:]
	}
	if len(data) != 0 {
		return nil, errors.New("trailing batch data")
	}
	return msgs, nil
}

func (p *link) exchange(in []byte) ([]byte, error) {
	msgs, err := unpack(in)
	if err != nil {
		return nil, err
	}
	var out []sqlpipe.OutMessage
	if p.source != nil {
		// A fresh convergence round includes every change already in the DB.
		out, err = p.source.Flush()
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.(type) {
			case sqlpipe.HelloMsg, sqlpipe.BucketHashesMsg:
				out = nil
			}
			reply, err := p.source.HandleMessage(m)
			if err != nil {
				return nil, err
			}
			out = append(out, reply...)
		}
		return batch(out), nil
	}
	if len(in) == 0 {
		if err := p.sink.Reset(); err != nil {
			return nil, fmt.Errorf("reset: %w", err)
		}
	}
	for _, m := range msgs {
		r, err := p.sink.HandleMessage(m)
		if err != nil {
			if reset := p.sink.Reset(); reset != nil {
				return nil, fmt.Errorf("reset after %v: %w", err, reset)
			}
			// The code alone: the words can quote the device's own schema.
			refused := &sqlpipe.Error{}
			errors.As(err, &refused)
			log.Printf("a device's message was refused (sqlpipe code %d), and it is asked to converge again", refused.Code)
			out = nil
			break
		}
		out = append(out, r.Messages...)
	}
	if st := p.sink.State(); st != sqlpipe.ReplicaLive && (len(out) == 0 || st == sqlpipe.ReplicaInit || st == sqlpipe.ReplicaError) {
		if st == sqlpipe.ReplicaError {
			if err := p.sink.Reset(); err != nil {
				return nil, fmt.Errorf("reset: %w", err)
			}
		}
		hello, err := p.sink.Converge()
		if err != nil {
			return nil, fmt.Errorf("reconnect: %w", err)
		}
		out = append(out, hello)
	}
	return batch(out), nil
}

// The Go binding has no commit subscription. Observe the two write entry
// points here, under the session lock. A signal only asks Flush to check
// for a real delta. No-op writes can never cause an empty network reply.
type linkDB interface {
	Exec(string, ...any) error
	Tx(func(*sqlpipe.Tx) error) error
	Query(string, ...any) (sqlpipe.QueryResult, error)
	Rows(string, ...any) iter.Seq[*sqlpipe.Row]
	Close() error
}

type chatWatch struct {
	*sqlpipe.Database
	waiting    chan struct{}
	background bool
}

func (d *chatWatch) interrupt() {
	if d.waiting != nil {
		close(d.waiting)
		d.waiting = nil
		d.background = false
	}
}

func (d *chatWatch) changed() {
	select {
	case d.waiting <- struct{}{}:
	default:
	}
}
func (d *chatWatch) Exec(sql string, args ...any) error {
	err := d.Database.Exec(sql, args...)
	d.changed()
	return err
}
func (d *chatWatch) Tx(fn func(*sqlpipe.Tx) error) error {
	err := d.Database.Tx(fn)
	if err == nil {
		d.changed()
	}
	return err
}

// Charts converge with the next change or renewal behind a closed
// window. Critical machine incidents are also topics, written separately.
func (p *link) dashboard(fn func(*sqlpipe.Tx) error) error {
	if p.watch != nil && p.watch.background {
		return p.watch.Database.Tx(fn)
	}
	return p.db.Tx(fn)
}
