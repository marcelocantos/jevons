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

//go:embed presence.sql
var presenceFactsDDL string

//go:embed hold.sql
var holdDDL string

//go:embed wake.sql
var wakeDDL string

// presenceDDL is the whole of the service's store (presence.db, factStore):
// what is true (presence, the cards and their requests) and what follows
// from it (holds). It keeps the name it had when presence was all the store
// held, because scripts/schema_rollback.py finds a build's DDL for
// presence.db by this name, in this build and in the ones before it.
var presenceDDL = presenceFactsDDL + "\n" + holdDDL + "\n" + wakeDDL

// A pad is given the presence rows and the holds, never the requests.
var chatDDL = geoDDL + "\n" + chatBaseDDL + "\n" + noticeDDL + "\n" + appletDDL + "\n" + presenceFactsDDL + "\n" + holdDDL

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
	// The pad's advertised version determines its share of each master flush.
	protocol uint32
	// carried is whether the latest exchange's reply held the data a pad
	// needs to be level with this database: a live changeset, or the last
	// part of a diff. A handshake round (hello, bucket hashes, a partial
	// diff) carries none, however it ends. It is read by the closed-app wake
	// (wake.go), which counts a pad as having the facts only once it has
	// taken in such a reply.
	carried bool
	// closed is set by close and never cleared: a link that has been closed
	// refuses every exchange and answers every query with an error, because
	// the sqlpipe handles it held are freed and a call on a freed handle is a
	// crash of the whole service, not an error (a request that held a revoked
	// device's session past its Close did exactly that, 2026-12-24).
	closed bool
}

// errLinkClosed is what a closed link answers.
var errLinkClosed = errors.New("the sync link is closed")

// closedDB is the database of a closed link: every call fails or finds nothing,
// and none reaches a freed handle.
type closedDB struct{}

func (closedDB) Exec(string, ...any) error { return errLinkClosed }
func (closedDB) Tx(func(*sqlpipe.Tx) error) error {
	return errLinkClosed
}
func (closedDB) Query(string, ...any) (sqlpipe.QueryResult, error) {
	return sqlpipe.QueryResult{}, errLinkClosed
}
func (closedDB) Rows(string, ...any) iter.Seq[*sqlpipe.Row] {
	return func(func(*sqlpipe.Row) bool) {}
}
func (closedDB) Close() error { return nil }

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
		// Installed pad masters speak protocol 9. Offer it on uploads until
		// those hosts are upgraded, including when the service starts a round.
		p.sink, err = sqlpipe.NewReplica(db, sqlpipe.ReplicaConfig{
			SchemaPolicy: sqlpipe.SchemaAdopt, ProtocolVersion: sqlpipe.PartialDiffProtocolVersion,
		})
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return p, nil
}
func (p *link) close() {
	if p == nil || p.closed {
		return
	}
	p.closed = true
	if p.source != nil {
		p.watch.interrupt()
		_ = p.source.Close()
		p.source = nil
	}
	if p.sink != nil {
		_ = p.sink.Close()
		p.sink = nil
	}
	if err := p.db.Close(); err != nil {
		// sqlite keeps a database open while a statement on it is.
		log.Printf("a sync database did not close: %v", err)
	}
	// Nothing reaches the closed database again: not by this field, and not
	// by watch.Database (dashboard checks closed).
	p.db = closedDB{}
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

// carriesData is whether a reply holds changes that bring a replica level:
// a live changeset, or a diff that is not partial.
func carriesData(out []sqlpipe.OutMessage) bool {
	carried := false
	for _, m := range out {
		switch msg := m.Msg.(type) {
		case sqlpipe.ChangesetMsg:
			carried = carried || (len(msg.Data) > 0 && (msg.Parts <= 1 || msg.Part+1 == msg.Parts))
		case sqlpipe.DiffReadyMsg:
			carried = !msg.Partial && msg.Withheld == 0
		case sqlpipe.ErrorMsg:
			carried = false
		}
	}
	return carried
}

func (p *link) exchange(in []byte) ([]byte, error) {
	p.carried = false
	if p.closed {
		return nil, errLinkClosed
	}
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
		out, err = sqlpipe.ShareForVersion(out, p.protocol)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			p.protocol = sqlpipe.SessionVersion(m, p.protocol)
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
		p.carried = carriesData(out)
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
	if p.closed {
		return errLinkClosed
	}
	if p.watch != nil && p.watch.background {
		return p.watch.Database.Tx(fn)
	}
	return p.db.Tx(fn)
}
