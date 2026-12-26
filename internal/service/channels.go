// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// One database per paired device, and in it two channels
// (docs/sqlpipe-model.md, "Topology"): the service's tables go down to the pad
// (a Master, sequence key "seq"), and the pad's tables come up from it (a
// Replica, upSeqKey). The two sides never write one table, so each channel
// names its tables, and the pad's are the ones it says it writes (claim).

// tablesHeader lists the tables its sender writes, separated by commas. A pad
// sends it with everything it says about its own tables; the service answers
// the start of the down channel with its own.
const tablesHeader = "X-Jevons-Tables"

const upSeqKey = "up_seq"

// renamedTables were the service's own until 2026-12-25. Each had the name of
// a table the pad writes, which one database cannot hold twice. Their rows are
// projections, written again from the service's own files.
var renamedTables = []string{"command_note", "parked_draft"}

const maxClaimedTables = 512

var claimable = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

var errClaim = errors.New("this device cannot write the tables it names")

// openChat opens a device's database, making it if it is not there, with the
// service's channel on it. deviceLink adds the device's.
func openChat(path string) (*link, error) {
	db, err := openServiceDB(path, "")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*link, error) {
		_ = db.Close()
		return nil, err
	}
	// A device's rows (its drafts, where it is) are dropped from this file,
	// and dropped means gone.
	if err := db.Exec("PRAGMA secure_delete = ON"); err != nil {
		return fail(err)
	}
	if err := dropDeviceTables(db); err != nil {
		return fail(err)
	}
	if err := db.Migrate(chatDDL + "\n" + deviceDDL); err != nil {
		return fail(err)
	}
	if err := db.Exec("INSERT OR IGNORE INTO _device_table (name) VALUES ('pad_state'), ('pad_log')"); err != nil {
		return fail(err)
	}
	p, err := newSource(db)
	if err != nil {
		return fail(err)
	}
	p.twoWay = true
	return p, nil
}

func newSource(db *sqlpipe.Database) (*link, error) {
	published, err := publishedTables(db)
	if err != nil {
		return nil, err
	}
	source, err := sqlpipe.NewMaster(db, sqlpipe.MasterConfig{TableFilter: tableFilter(published)})
	if err != nil {
		return nil, err
	}
	watch := &chatWatch{Database: db}
	return &link{db: watch, watch: watch, source: source, tables: published}, nil
}

// deviceLink is the other channel of the same database: the device's own
// tables, once it has said which they are. Closing it leaves the database open.
func (p *link) deviceLink() *link {
	return &link{db: p.watch.Database, up: p.watch.Database, published: p.tables}
}

func tableFilter(names []string) *sqlpipe.TableFilter {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return &sqlpipe.TableFilter{Tables: set}
}

func columnOf(db *sqlpipe.Database, query string, args ...any) ([]string, error) {
	var out []string
	for r := range db.Rows(query, args...) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		out = append(out, r.Text(0))
	}
	return out, nil
}

func hasTableNamed(db *sqlpipe.Database, name string) (bool, error) {
	found, err := columnOf(db, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", name)
	return len(found) > 0, err
}

// publishedTables is every table this side writes: all but sqlite's, sqlpipe's
// and the ones kept to this file, and the device's.
func publishedTables(db *sqlpipe.Database) ([]string, error) {
	shared, err := hasTableNamed(db, "_device_table")
	if err != nil {
		return nil, err
	}
	query := `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite~_%' ESCAPE '~' AND name NOT LIKE '~_%' ESCAPE '~'`
	if shared {
		query += " AND name NOT IN (SELECT name FROM _device_table)"
	}
	return columnOf(db, query+" ORDER BY name")
}

// dropDeviceTables takes the device's rows out of its file, with what sqlpipe
// recorded about them, so the next claim starts from nothing.
func dropDeviceTables(db *sqlpipe.Database) error {
	names := slices.Clone(renamedTables)
	shared, err := hasTableNamed(db, "_device_table")
	if err != nil {
		return err
	}
	if shared {
		claimed, err := columnOf(db, "SELECT name FROM _device_table")
		if err != nil {
			return err
		}
		names = append(names, claimed...)
	}
	return dropCopies(db, names, true)
}

// dropCopies drops tables another side writes. forget has the whole channel
// begin again. sqlift records the schema it left and refuses one changed
// behind its back; with no record it takes the file as it finds it.
func dropCopies(db *sqlpipe.Database, names []string, forget bool) error {
	return inTx(db, func(tx *sqlpipe.Tx) error {
		meta, err := hasTableNamed(db, "_sqlpipe_meta")
		if err != nil {
			return err
		}
		state, err := hasTableNamed(db, "_sqlift_state")
		if err != nil {
			return err
		}
		dropped := false
		for _, name := range names {
			had, err := hasTableNamed(db, name)
			if err != nil {
				return err
			}
			if had {
				dropped = true
				if err := tx.Exec("DROP TABLE " + quoteName(name)); err != nil {
					return err
				}
			}
			if meta {
				if err := tx.Exec("DELETE FROM _sqlpipe_meta WHERE key = ?", "adopted:"+name); err != nil {
					return err
				}
			}
		}
		if dropped && state {
			if err := tx.Exec("DELETE FROM _sqlift_state WHERE key = 'schema_hash'"); err != nil {
				return err
			}
		}
		if forget && meta {
			return tx.Exec("DELETE FROM _sqlpipe_meta WHERE key = ? OR key LIKE ? ESCAPE '~'", upSeqKey, strings.ReplaceAll(upSeqKey, "_", "~_")+"~_%")
		}
		return nil
	})
}

func quoteName(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// tableNames reads tablesHeader.
func tableNames(list string) []string {
	names := strings.Split(list, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	slices.Sort(names)
	return names
}

// claim opens the device's channel over the tables it says it writes, or keeps
// the one that is open over the same. A name the service writes is refused: the
// device's rows would be taken for the service's.
func (p *link) claim(names []string) error {
	if p.closed {
		return errLinkClosed
	}
	if p.sink != nil && slices.Equal(names, p.tables) {
		return nil
	}
	if len(names) > maxClaimedTables {
		return fmt.Errorf("%w: %d of them", errClaim, len(names))
	}
	ours := map[string]bool{}
	for _, name := range p.published {
		ours[strings.ToLower(name)] = true
	}
	for _, name := range names {
		folded := strings.ToLower(name)
		switch {
		case !claimable.MatchString(name), strings.HasPrefix(folded, "sqlite_"), strings.HasPrefix(folded, "sqlpipe_"):
			return fmt.Errorf("%w: a name that no device table has", errClaim)
		case ours[folded]:
			return fmt.Errorf("%w: %s is the service's or named twice", errClaim, name)
		}
		ours[folded] = true
	}
	held, err := columnOf(p.up, "SELECT name FROM _device_table")
	if err != nil {
		return err
	}
	p.dropSink()
	if err := dropCopies(p.up, slices.DeleteFunc(held, func(name string) bool { return slices.Contains(names, name) }), false); err != nil {
		return err
	}
	if err := inTx(p.up, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec("DELETE FROM _device_table"); err != nil {
			return err
		}
		for _, name := range names {
			if err := tx.Exec("INSERT INTO _device_table (name) VALUES (?)", name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if p.sink, err = newSink(p.up, upSeqKey, tableFilter(names)); err != nil {
		return err
	}
	p.tables = names
	return nil
}

// refuseCode ends a device's channel that brought SQL that runs by itself. A
// trigger on a device's table would run on this connection, which holds the
// service's own tables too.
func (p *link) refuseCode() error {
	if p.up == nil {
		return nil
	}
	found, err := columnOf(p.up, "SELECT name FROM sqlite_master WHERE type IN ('trigger', 'view') LIMIT 1")
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return nil
	}
	p.dropSink()
	if err := dropDeviceTables(p.up); err != nil {
		return err
	}
	return fmt.Errorf("%w: they carry triggers", errClaim)
}

func (p *link) dropSink() {
	if p.sink != nil {
		_ = p.sink.Close()
		p.sink = nil
	}
	p.tables = nil
}

// packFrom is a batch on the one address: a count, then sqlpipe's peer
// messages, each naming the channel end that sent it.
func packFrom(raw []byte, role sqlpipe.SenderRole, out []sqlpipe.OutMessage) []byte {
	if len(raw) == 0 {
		raw = make([]byte, 4)
	}
	binary.LittleEndian.PutUint32(raw, binary.LittleEndian.Uint32(raw)+uint32(len(out)))
	for _, m := range out {
		raw = append(raw, sqlpipe.SerializePeer(sqlpipe.PeerMessage{SenderRole: role, Payload: m.Msg})...)
	}
	return raw
}

// unpackBoth splits a batch into what the other side says of its own tables
// (up) and what it says of the ones it copies (down).
func unpackBoth(data []byte) (up, down []sqlpipe.Message, err error) {
	parts, err := split(data)
	if err != nil {
		return nil, nil, err
	}
	for _, part := range parts {
		m, err := sqlpipe.DeserializePeer(part)
		if err != nil {
			return nil, nil, err
		}
		switch m.SenderRole {
		case sqlpipe.RoleAsMaster:
			up = append(up, m.Payload)
		case sqlpipe.RoleAsReplica:
			down = append(down, m.Payload)
		default:
			return nil, nil, errors.New("a message from neither end of a channel")
		}
	}
	return up, down, nil
}

// refusedClaim says a claim was refused, without the names: a device chose them.
func (l *session) refusedClaim(err error) {
	if errors.Is(err, errClaim) {
		l.logOnce("claim", "device %s: %v; none of its own rows are taken", l.deviceID(), errClaim)
		return
	}
	log.Printf("device %s: its tables could not be taken: %v", l.deviceID(), err)
}
