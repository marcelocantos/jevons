// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// padDB is a pad as the hosts are: one database, which the pad's own tables go
// up from and the service's come down to, over the one address.
type padDB struct {
	t          *testing.T
	path       string
	url, token string
	db         *sqlpipe.Database
	master     *sqlpipe.Master
	replica    *sqlpipe.Replica
	incoming   []string
}

func openPadDB(t *testing.T, path, ddl string) *padDB {
	t.Helper()
	db, err := sqlpipe.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	p := &padDB{t: t, path: path, db: db}
	t.Cleanup(p.close)
	p.write("CREATE TABLE IF NOT EXISTS _jevons_incoming (name TEXT PRIMARY KEY)")
	p.write(ddl)
	p.incoming = p.column("SELECT name FROM _jevons_incoming ORDER BY name")
	p.openMaster()
	return p
}

func (p *padDB) close() {
	if p.db == nil {
		return
	}
	if p.replica != nil {
		_ = p.replica.Close()
	}
	_ = p.master.Close()
	_ = p.db.Close()
	p.db, p.replica = nil, nil
}

func (p *padDB) write(sql string, args ...any) {
	p.t.Helper()
	if err := p.db.Exec(sql, args...); err != nil {
		p.t.Fatal(err)
	}
}

func (p *padDB) column(sql string, args ...any) []string {
	p.t.Helper()
	out, err := columnOf(p.db, sql, args...)
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

func (p *padDB) own() []string {
	return p.column(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite~_%' ESCAPE '~' AND name NOT LIKE '~_%' ESCAPE '~'
		AND name NOT IN (SELECT name FROM _jevons_incoming) ORDER BY name`)
}

func (p *padDB) openMaster() {
	p.t.Helper()
	if p.master != nil {
		_ = p.master.Close()
	}
	var err error
	if p.master, err = sqlpipe.NewMaster(p.db, sqlpipe.MasterConfig{TableFilter: tableFilter(p.own())}); err != nil {
		p.t.Fatal(err)
	}
}

// post is one request, and what came back on each channel.
func (p *padDB) post(tables string, body []byte) (fromMaster, fromReplica []sqlpipe.Message, header http.Header, status int) {
	p.t.Helper()
	req, err := http.NewRequest("POST", p.url+"/v1/pipe/sync", bytes.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set(tokenHeader, p.token)
	req.Header.Set(replicaHeader, filepath.Base(p.path))
	if tables != "" {
		req.Header.Set(tablesHeader, tables)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	if res.StatusCode == 200 {
		if fromMaster, fromReplica, err = unpackBoth(data); err != nil {
			p.t.Fatal(err)
		}
	}
	return fromMaster, fromReplica, res.Header, res.StatusCode
}

func (p *padDB) up() {
	p.t.Helper()
	tables := strings.Join(p.own(), ",")
	var body []byte
	for range 16 {
		_, asks, _, status := p.post(tables, body)
		if status != 200 {
			p.t.Fatalf("the pad's own tables: status %d", status)
		}
		var out []sqlpipe.OutMessage
		for _, m := range asks {
			more, err := p.master.HandleMessage(m)
			if err != nil {
				p.t.Fatal(err)
			}
			out = append(out, more...)
		}
		if len(asks) == 0 && body != nil {
			return
		}
		body = packFrom(nil, sqlpipe.RoleAsMaster, out)
	}
	p.t.Fatal("the pad's own tables did not converge")
}

// follow takes the service's list of its tables, and says whether it is another
// than the one held: the replica is then opened again over it.
func (p *padDB) follow(list string) bool {
	p.t.Helper()
	if list == "" {
		return false
	}
	names := tableNames(list)
	if p.replica != nil && slices.Equal(names, p.incoming) {
		return false
	}
	if p.replica != nil {
		_ = p.replica.Close()
	}
	p.write("DELETE FROM _jevons_incoming")
	for _, name := range names {
		p.write("INSERT INTO _jevons_incoming (name) VALUES (?)", name)
	}
	p.incoming = names
	p.openReplica()
	return true
}

func (p *padDB) openReplica() {
	p.t.Helper()
	var err error
	if p.replica, err = newSink(p.db, "down_seq", tableFilter(p.incoming)); err != nil {
		p.t.Fatal(err)
	}
}

// down is one sync of the service's tables, as the hosts make it: a pad that
// knows the tables says what it holds, one that does not asks for them, and
// either follows the list an answer gives.
func (p *padDB) down() {
	p.t.Helper()
	if p.replica == nil && len(p.incoming) > 0 {
		p.openReplica()
	}
	converge := func() []sqlpipe.OutMessage {
		first, err := p.replica.Converge()
		if err != nil {
			p.t.Fatal(err)
		}
		return []sqlpipe.OutMessage{first}
	}
	var out []sqlpipe.OutMessage
	if p.replica != nil {
		out = converge()
	}
	for range 16 {
		says, _, header, status := p.post("", packFrom(nil, sqlpipe.RoleAsReplica, out))
		if status != 200 {
			p.t.Fatalf("the service's tables: status %d", status)
		}
		if p.follow(header.Get(tablesHeader)) {
			out = converge()
			continue
		}
		out = nil
		for _, m := range says {
			r, err := p.replica.HandleMessage(m)
			if err != nil {
				p.t.Fatal(err)
			}
			out = append(out, r.Messages...)
		}
		switch state := p.replica.State(); {
		case len(out) > 0:
		case state == sqlpipe.ReplicaInit: // it took the service's schema
			out = converge()
		case state == sqlpipe.ReplicaLive:
			return
		default:
			p.t.Fatalf("the replica stopped in state %v after %d messages", state, len(says))
		}
	}
	p.t.Fatal("the service's tables did not converge")
}

// holds is whether a file, or what sqlite keeps beside it, has the words.
func holds(t *testing.T, path, words string) bool {
	t.Helper()
	found := false
	for _, suffix := range []string{"", "-wal", "-journal"} {
		data, err := os.ReadFile(path + suffix)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		found = found || bytes.Contains(data, []byte(words))
	}
	return found
}

// What one device keeps to itself never reaches another, and what they share
// reaches both: before and after the service restarts, over the one address.
func TestADevicesOwnRowsNeverReachAnotherDevice(t *testing.T) {
	const private = "a half-written thought about the surprise"
	root := revokeRoot(t)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	ddl := deviceDDL + "\n" + topicSelectionDDL + `
		CREATE TABLE draft (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
		CREATE TABLE only_on_the_fold (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);`
	dirs := t.TempDir()
	foldDev, foldToken := pairForRevoke(t, s.registry, "Fold")
	ipadDev, ipadToken := pairForRevoke(t, s.registry, "iPad")
	fold := openPadDB(t, filepath.Join(dirs, "fold.db"), ddl)
	ipad := openPadDB(t, filepath.Join(dirs, "ipad.db"), deviceDDL+"\n"+topicSelectionDDL)
	fold.token, ipad.token = foldToken, ipadToken
	fold.url, ipad.url = srv.URL, srv.URL

	check := func(when, topic, by string) {
		t.Helper()
		for range 2 {
			fold.up()
			ipad.up()
			fold.down()
			ipad.down()
		}
		for name, p := range map[string]*padDB{"fold": fold, "ipad": ipad} {
			got := p.column("SELECT device_id FROM topic_choice WHERE topic_id = ?", topic)
			if !slices.Equal(got, []string{by}) {
				t.Fatalf("%s: the %s has the choice of %s made by %q, want %q", when, name, topic, got, by)
			}
		}
		if got := ipad.column("SELECT name FROM sqlite_master WHERE name IN ('draft', 'only_on_the_fold')"); len(got) != 0 {
			t.Fatalf("%s: the iPad was given the Fold's tables %q", when, got)
		}
		if got := ipad.column("SELECT key FROM pad_state"); !slices.Equal(got, []string{"of the ipad"}) {
			t.Fatalf("%s: the iPad's own settings are %q", when, got)
		}
		if got := fold.column("SELECT text FROM draft"); !slices.Equal(got, []string{private}) {
			t.Fatalf("%s: the Fold's draft is %q", when, got)
		}
		if holds(t, ipad.path, private) {
			t.Fatalf("%s: the Fold's draft is in the iPad's file", when)
		}
		// The Mac has it, in the Fold's file, and in no other.
		l := s.sessionOf(foldDev.ID)
		l.mu.Lock()
		if got := l.device.column(t, "SELECT text FROM draft"); !slices.Equal(got, []string{private}) {
			t.Errorf("%s: the Mac has the Fold's draft as %q", when, got)
		}
		l.mu.Unlock()
		if holds(t, chatDatabasePath(root, ipadDev.ID), private) {
			t.Fatalf("%s: the Fold's draft is in the iPad's file on the Mac", when)
		}
	}
	fold.write("INSERT INTO draft (text) VALUES (?)", private)
	fold.write("INSERT INTO pad_state (pad_id, key, value, at) VALUES ('p', 'of the fold', ?, 1)", private)
	ipad.write("INSERT INTO pad_state (pad_id, key, value, at) VALUES ('p', 'of the ipad', 'x', 1)")
	fold.write("INSERT INTO topic_selection (topic_id, selected_at) VALUES ('lunch', 100)")
	check("at first", "lunch", foldDev.ID)
	if !holds(t, chatDatabasePath(root, foldDev.ID), private) {
		t.Fatal("the Fold's draft is not in its own file on the Mac, so looking for it in another proves nothing")
	}

	srv.Close()
	s.Close()
	// Ephemeral on the Mac: gone from its file, not only from its tables.
	if holds(t, chatDatabasePath(root, foldDev.ID), private) {
		t.Error("the Fold's draft outlived the service in its file")
	}
	if s, err = Open(root); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv = httptest.NewServer(s)
	defer srv.Close()
	fold.url, ipad.url = srv.URL, srv.URL
	ipad.write("INSERT INTO topic_selection (topic_id, selected_at) VALUES ('dinner', 200)")
	check("after the service restarted", "dinner", ipadDev.ID)

	// And after the app did.
	fold.close()
	again := openPadDB(t, fold.path, "")
	again.url, again.token = srv.URL, foldToken
	fold = again
	check("after the app restarted", "lunch", foldDev.ID)
}

// A database has one table of a name, and a table one writer.
func TestNoTableIsWrittenByBothSides(t *testing.T) {
	for _, name := range createdTables(t, chatDDL) {
		if _, both := padTables[name]; both {
			t.Errorf("%s is the service's (chat.sql and the files beside it) and a pad's (padTables): name the service's %s_shared", name, name)
		}
	}
}

// A device names the tables it writes. It cannot name the service's, nor bring
// SQL that would run on the connection that holds them.
func TestADeviceCannotClaimTheServicesTables(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.token = "synthetic"
	srv := httptest.NewServer(l)
	defer srv.Close()
	pad := openPadDB(t, filepath.Join(t.TempDir(), "pad.db"), deviceDDL)
	pad.url, pad.token = srv.URL, l.token
	pad.up()
	many := strings.Repeat("a_table,", maxClaimedTables) + "a_table"
	for _, tables := range []string{"message", "pad_log,MESSAGE", "pad_log,pad_log", "_device_table", "sqlite_master", "SQLPIPE_x", "a b", `a"b`, "pad_log,", many} {
		if _, _, _, status := pad.post(tables, nil); status != 400 {
			t.Errorf("a claim of %.40q was answered %d, want 400", tables, status)
		}
	}
	before := l.chat.scalar(t, "SELECT count(*) FROM message")
	if before == "0" {
		t.Fatal("the lab has no conversation, so this proves nothing")
	}
	// Refused claims cost the pad nothing: its next honest one is taken.
	pad.write("INSERT INTO pad_log (at, source, line) VALUES (1, 'pad', 'still here')")
	pad.up()
	if got := l.device.scalar(t, "SELECT line FROM pad_log"); got != "still here" {
		t.Fatalf("after the refusals the Mac has %q", got)
	}

	pad.write("CREATE TABLE sly (pk INTEGER PRIMARY KEY, text TEXT)")
	pad.write("INSERT INTO sly (text) VALUES ('x')")
	pad.write("CREATE TRIGGER sly_too AFTER INSERT ON sly BEGIN DELETE FROM pad_log; END")
	pad.openMaster()
	body, refused := []byte(nil), false
	for range 8 {
		_, asks, _, status := pad.post(strings.Join(pad.own(), ","), body)
		if refused = status == 400; refused {
			break
		}
		var out []sqlpipe.OutMessage
		for _, m := range asks {
			more, err := pad.master.HandleMessage(m)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, more...)
		}
		body = packFrom(nil, sqlpipe.RoleAsMaster, out)
	}
	if !refused {
		t.Error("a device's trigger was taken into the database that holds the service's tables")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if got := l.device.column(t, "SELECT name FROM sqlite_master WHERE type = 'trigger' OR name = 'sly'"); len(got) != 0 {
		t.Errorf("the service still holds %q", got)
	}
	if after := l.chat.scalar(t, "SELECT count(*) FROM message"); after != before {
		t.Errorf("the conversation went from %s to %s messages", before, after)
	}
}

// A new table on either side while the other channel is live: each end takes
// it, and neither channel converges again for the other's sake.
func TestATableAddedOnOneChannelLeavesTheOtherLive(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.token = "synthetic"
	srv := httptest.NewServer(l)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "pad.db")
	pad := openPadDB(t, path, deviceDDL)
	pad.url, pad.token = srv.URL, l.token
	pad.up()
	pad.down()
	pad.write("CREATE TABLE draft (pk INTEGER PRIMARY KEY, text TEXT)")
	pad.write("INSERT INTO draft (text) VALUES ('kept')")
	pad.openMaster()
	pad.up()
	if got := l.device.scalar(t, "SELECT text FROM draft"); got != "kept" {
		t.Fatalf("the Mac has %q", got)
	}
	l.mu.Lock()
	l.chat.write(t, "INSERT INTO ack (id, status, result) VALUES ('live', 200, '')")
	l.mu.Unlock()
	says, _, _, _ := pad.post("", packFrom(nil, sqlpipe.RoleAsReplica, nil))
	if len(says) != 1 {
		t.Fatalf("a live pad was sent %d messages, want the change", len(says))
	}
	if _, change := says[0].(sqlpipe.ChangesetMsg); !change {
		t.Fatalf("a live pad was sent %T, want the change alone", says[0])
	}
	if _, err := pad.replica.HandleMessage(says[0]); err != nil {
		t.Fatal(err)
	}
	if got := pad.column("SELECT id FROM ack WHERE id = 'live'"); len(got) != 1 {
		t.Fatal("the change is not on the pad")
	}
	if got := pad.column("SELECT text FROM draft"); !slices.Equal(got, []string{"kept"}) {
		t.Fatalf("the pad's own rows are %q", got)
	}
}

// A pad that opens with rows it already has, as after they came from the
// database they used to be in, is behind by whatever the service has gained
// since: here a table and a column. It catches up in one sync and keeps the
// rows, however sqlpipe opens the round.
func TestAPadBehindByATableAndAColumnCatchesUpInOneSync(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.token = "synthetic"
	srv := httptest.NewServer(l)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "pad.db")
	pad := openPadDB(t, path, deviceDDL)
	pad.url, pad.token = srv.URL, l.token
	pad.up() // (which clears what it has been answered)
	l.mu.Lock()
	l.chat.write(t, "INSERT INTO ack (id, status, result) VALUES ('held', 200, '')")
	l.mu.Unlock()
	pad.down()
	if got := pad.column("SELECT id FROM ack"); !slices.Equal(got, []string{"held"}) {
		t.Fatalf("before it falls behind the pad has %q", got)
	}
	pad.write("CREATE TABLE draft (pk INTEGER PRIMARY KEY, text TEXT)")
	pad.write("INSERT INTO draft (text) VALUES ('kept')")
	pad.close()

	// Its rows are there, and none of what sqlpipe recorded of them.
	was, err := sqlpipe.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"DROP TABLE car_plan", "DELETE FROM _jevons_incoming WHERE name = 'car_plan'",
		"ALTER TABLE topic DROP COLUMN revision",
		"DELETE FROM _sqlpipe_meta WHERE key GLOB 'down_seq*' OR key GLOB 'adopted*'",
	} {
		if err := was.Exec(sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	if err := was.Close(); err != nil {
		t.Fatal(err)
	}
	pad = openPadDB(t, path, "")
	pad.url, pad.token = srv.URL, l.token
	pad.down()
	for sql, want := range map[string]string{
		"SELECT count(*) FROM car_plan":                                         "0",
		"SELECT count(*) FROM pragma_table_info('topic') WHERE name='revision'": "1",
		"SELECT count(*) FROM ack WHERE id = 'held'":                            "1",
		"SELECT text FROM draft":                                                "kept",
	} {
		if got := pad.column(sql); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q, want %q", sql, got, want)
		}
	}
}

// The read a pad leaves open does not hold up what it writes, and what it
// writes does not end the read: neither the pad's rows nor its table names are
// news to its own copy.
func TestAnUploadPassesAHeldRead(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.token = "synthetic"
	srv := httptest.NewServer(l)
	defer srv.Close()
	pad := openPadDB(t, filepath.Join(t.TempDir(), "pad.db"), deviceDDL)
	pad.url, pad.token = srv.URL, l.token
	pad.up()
	pad.down()
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/v1/pipe/sync", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(tokenHeader, l.token)
	req.Header.Set(replicaHeader, filepath.Base(pad.path))
	req.Header.Set(waitHeader, "active")
	done := make(chan int, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		_ = res.Body.Close()
		done <- res.StatusCode
	}()
	var held chan struct{}
	waitUntil(t, "a held read", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		held = l.chat.watch.waiting
		return held != nil
	})
	pad.write("INSERT INTO pad_log (at, source, line) VALUES (1, 'pad', 'beside the read')")
	pad.up()
	l.mu.Lock()
	if l.chat.watch.waiting != held {
		t.Error("the upload ended the held read")
	}
	if got := l.device.scalar(t, "SELECT line FROM pad_log"); got != "beside the read" {
		t.Errorf("the Mac has %q", got)
	}
	l.chat.write(t, "INSERT INTO ack (id, status, result) VALUES ('news', 200, '')")
	l.mu.Unlock()
	if status := <-done; status != 200 {
		t.Fatalf("the held read ended with %d", status)
	}
}

// The addresses of the two databases this replaced answer nothing.
func TestTheOldAddressesAreGone(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.token = "synthetic"
	for _, kind := range []string{"chat", "device"} {
		r := pipeRequest(kind)
		r.Header.Set(tokenHeader, l.token)
		w := httptest.NewRecorder()
		l.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Errorf("%s: status %d, want 404", kind, w.Code)
		}
	}
}

// The file a device has from before this change opens with its conversation in
// it, and one the service was killed over opens without the device's rows.
func TestAChatFileFromBeforeOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	before := strings.NewReplacer("command_note_shared", "command_note", "parked_draft_shared", "parked_draft", deviceTableDDL, "").Replace(chatDDL)
	old, err := openLink(path, before, true)
	if err != nil {
		t.Fatal(err)
	}
	old.write(t, "INSERT INTO ack (id, status, result) VALUES ('old', 200, '')")
	seq := old.source.CurrentSeq()
	if _, err := old.source.Flush(); err != nil {
		t.Fatal(err)
	}
	seq = max(seq, old.source.CurrentSeq())
	old.close()

	pad := clientLink(t, deviceDDL+"\nCREATE TABLE draft (pk INTEGER PRIMARY KEY, text TEXT);", true)
	pad.write(t, "INSERT INTO draft (text) VALUES ('unsent words')")
	for range 2 {
		chat, err := openChat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := chat.scalar(t, "SELECT id FROM ack"); got != "old" {
			t.Fatalf("the conversation is %q", got)
		}
		if chat.source.CurrentSeq() < seq {
			t.Fatalf("the sequence went back from %d to %d", seq, chat.source.CurrentSeq())
		}
		if got := chat.column(t, "SELECT name FROM sqlite_master WHERE name = 'draft'"); len(got) != 0 {
			t.Fatal("the device's rows were there before it gave them")
		}
		device := chat.deviceLink()
		directSync(t, pad, device)
		if got := device.scalar(t, "SELECT text FROM draft"); got != "unsent words" {
			t.Fatalf("the device's rows are %q", got)
		}
		// Killed: nothing is closed in order, so nothing is dropped.
		device.close()
		_ = chat.source.Close()
		_ = chat.watch.Database.Close()
	}
}
