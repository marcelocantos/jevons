// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/marcelocantos/jevons/internal/testsandbox"
)

// An older build cannot open a database a newer one has added a table or a column to, which
// broke chat after a rollback while the service looked healthy. scripts/schema_rollback.py takes
// out what the older build does not know; here sqlpipe itself says whether it then opens.
// Every database is a scratch one.
func TestARolledBackBuildOpensTheDatabasesOnceTheNewerSchemaIsTakenOut(t *testing.T) {
	testsandbox.Require(t)
	secretCard := regexp.MustCompile(`(?s)CREATE TABLE secret_card \(.*?\n\);`)
	olderChat := secretCard.ReplaceAllString(chatBaseDDL, "")
	const ack = "result TEXT NOT NULL);"
	newerChat := strings.Replace(chatBaseDDL, ack, "result TEXT NOT NULL, added TEXT NOT NULL DEFAULT '');", 1)
	if olderChat == chatBaseDDL || newerChat == chatBaseDDL {
		t.Fatal("chat.sql no longer has the statements this test takes apart")
	}

	home, tree := t.TempDir(), t.TempDir()
	files := map[string]string{"chat.sql": olderChat, "notice.sql": noticeDDL, "applet.sql": appletDDL, "practice.sql": geoDDL, "presence.sql": presenceFactsDDL, "hold.sql": holdDDL, "wake.sql": wakeDDL, "setting.sql": settingDDL, "commentary.sql": commentaryDDL, "trust.sql": trustDDL}
	for _, name := range []string{"sync.go", "recognition_learning.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(source)
	}
	for name, text := range files {
		path := filepath.Join(tree, "internal", "service", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The newer build's databases, opened twice as a service that has restarted has them.
	chat := filepath.Join(home, "chat-scratch.db")
	learned := filepath.Join(home, "recognition.db")
	older := strings.Replace(chatDDL, chatBaseDDL, olderChat, 1)
	newer := strings.Replace(chatDDL, chatBaseDDL, newerChat, 1)
	for range 2 {
		p, err := openLink(chat, newer, true)
		if err != nil {
			t.Fatal(err)
		}
		p.write(t, "INSERT OR REPLACE INTO ack(pk,id,status,result,added) VALUES(1,'kept',200,'a result','new')")
		p.write(t, "INSERT OR REPLACE INTO secret_card(pk,thread_id,item_id,thread_title,label,reason,url,delivery,fields,status,at) VALUES(1,'t','i','','a card','','','reference','[]','pending',1)")
		p.write(t, "INSERT OR REPLACE INTO applet(pk,name,title,source,hash,updated_at) VALUES(1,'beeper','Beeper','return {}','h',1)")
		p.close()
		r, err := openLink(learned, learnedDDL+"\nCREATE TABLE later_word (pk INTEGER PRIMARY KEY, word TEXT);", true)
		if err != nil {
			t.Fatal(err)
		}
		r.close()
	}
	if p, err := openLink(chat, older, true); err == nil {
		p.close()
		t.Fatal("the older schema opens the newer database, so there is nothing to take out")
	}

	out, err := exec.Command("python3", "-B", "../../scripts/schema_rollback.py", "--home", home, "--tree", tree, "--apply").CombinedOutput()
	if err != nil {
		t.Fatalf("schema_rollback: %v\n%s", err, out)
	}
	for _, want := range []string{"table secret_card (1 rows)", "column ack.added", "recognition.db: table later_word"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("schema_rollback did not say %q:\n%s", want, out)
		}
	}

	if strings.Contains(string(out), "applet") {
		t.Fatalf("both builds have applets, and going back would touch them:\n%s", out)
	}

	p, err := openLink(chat, older, true)
	if err != nil {
		t.Fatalf("the older build still cannot open its chat database: %v", err)
	}
	if n := countRows(t, p, "SELECT count(*) FROM applet WHERE name='beeper'"); n != 1 {
		t.Fatalf("the applet both builds know was not kept, %d rows", n)
	}
	pad := clientLink(t, older, false)
	directSync(t, p, pad)
	count := 0
	for r := range pad.db.Rows("SELECT count(*) FROM ack WHERE id='kept' AND result='a result'") {
		count = int(r.Int64(0))
	}
	p.close()
	if count != 1 {
		t.Fatalf("the row the older build knows reached the pad %d times, want 1", count)
	}
	// Twice: what it recorded on the first open does not stop the second.
	for range 2 {
		p, err = openLink(chat, older, true)
		if err != nil {
			t.Fatal(err)
		}
		p.close()
	}
	r, err := openLink(learned, learnedDDL, true)
	if err != nil {
		t.Fatalf("the older build still cannot open recognition.db: %v", err)
	}
	r.close()
	// Installing the newer build again opens it too, with the tables empty and the column at its default.
	p, err = openLink(chat, newer, true)
	if err != nil {
		t.Fatalf("going forward again: %v", err)
	}
	if n := countRows(t, p, "SELECT count(*) FROM secret_card"); n != 0 {
		t.Fatalf("the secret card came back by itself, %d rows", n)
	}
	p.close()

	// What the older build wrote since is not in the copy, which is why putting it back is asked for and
	// never done by itself. Restoring brings the card and the column's value back whole, and the newer
	// build opens the result.
	folders, _ := filepath.Glob(filepath.Join(home, "schema-backups", "*"))
	if len(folders) != 1 {
		t.Fatalf("want one folder of copies, have %v", folders)
	}
	said, err := exec.Command("python3", "-B", "../../scripts/schema_rollback.py", "--home", home, "--restore", folders[0], "--apply").CombinedOutput()
	if err != nil {
		t.Fatalf("restore: %v\n%s", err, said)
	}
	if !strings.Contains(string(said), "would be lost by restoring") {
		t.Fatalf("restore did not say what it would lose:\n%s", said)
	}
	p, err = openLink(chat, newer, true)
	if err != nil {
		t.Fatalf("the newer build cannot open the restored database: %v", err)
	}
	defer p.close()
	if n := countRows(t, p, "SELECT count(*) FROM secret_card WHERE label = 'a card'"); n != 1 {
		t.Fatalf("the secret card did not survive the round trip, %d rows", n)
	}
	if n := countRows(t, p, "SELECT count(*) FROM ack WHERE id = 'kept' AND added = 'new' AND result = 'a result'"); n != 1 {
		t.Fatalf("the added column's value did not survive the round trip, %d rows", n)
	}
}

// The rollback tool reads each build's DDL from its source. Every database this service makes, held
// against this service's own source, has nothing to take out and none the tool does not know: a
// table or a database added here and missed there would be dropped, or passed over, by a rollback.
func TestTheRollbackToolKnowsEveryDatabaseThisServiceMakes(t *testing.T) {
	testsandbox.Require(t)
	home := shortDir(t)
	s := openServerIn(t, home)
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	s.openFor(t, "fold")
	made, err := filepath.Glob(filepath.Join(home, "*.db"))
	if err != nil || len(made) != 6 {
		t.Fatalf("the service made %v (%v), want a chat, an applet, a recognition, an owner, a presence and a trust database", made, err)
	}
	out, err := exec.Command("python3", "-B", "../../scripts/schema_rollback.py", "--home", home, "--tree", "../..").CombinedOutput()
	if err != nil {
		t.Fatalf("schema_rollback: %v\n%s", err, out)
	}
	if got := string(out); got != "nothing the older build does not know\n" {
		t.Fatalf("against the build that made them, the tool says:\n%s", got)
	}
}

// A pad that went on syncing after the copy was taken holds a later sequence than the copy has. Put
// back as it was, the service's new rows are numbers that pad has already seen: it skips them, says
// it is live, and shows none of them.
func TestARestoredDatabaseReachesAPadThatHadSeenMore(t *testing.T) {
	testsandbox.Require(t)
	home := t.TempDir()
	path, folder := filepath.Join(home, "chat-scratch.db"), filepath.Join(home, "schema-backups", "copy")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	open := func() *link {
		p, err := openLink(path, chatDDL, true)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	add := func(p *link, id string) {
		p.write(t, "INSERT INTO ack(id,status,result) VALUES(?,200,'')", id)
	}
	pad := clientLink(t, chatDDL, false)
	p := open()
	add(p, "before the copy")
	directSync(t, p, pad)
	p.close()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, filepath.Base(path)), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	p = open()
	directSync(t, p, pad)
	// Live, as a pad polls: what changed, and no convergence.
	poll := func(p *link) {
		t.Helper()
		data, err := p.exchange(nil)
		for range 16 {
			if err != nil {
				t.Fatal(err)
			}
			if len(data) <= 4 {
				return
			}
			if data, err = pad.exchange(data); err == nil && len(data) > 4 {
				data, err = p.exchange(data)
			}
		}
		t.Fatal("the pad did not settle")
	}
	restore := func(options ...string) (string, error) {
		args := append([]string{"-B", "../../scripts/schema_rollback.py", "--home", home, "--restore", folder, "--apply"}, options...)
		out, err := exec.Command("python3", args...).CombinedOutput()
		return string(out), err
	}
	const lost, unknown = "after the live database is lost", "after it is lost with the record of the restores"
	// Put back twice: after the first, the pad has seen that restore's numbers too. Then with the live
	// database gone, first bounded by what the earlier restores wrote down, then twice by nothing at all.
	for _, restored := range []string{"after the restore", "after the second restore", lost, unknown, unknown + " again"} {
		for range 5 {
			add(p, strings.Repeat("x", 1+countRows(t, p, "SELECT count(*) FROM ack")))
			poll(p)
		}
		p.close()
		var options []string
		lostBoth := strings.HasPrefix(restored, unknown)
		if restored == lost || lostBoth {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if lostBoth {
			for _, dir := range []string{home, filepath.Dir(folder)} {
				if err := os.Remove(filepath.Join(dir, "restored-sequences.json")); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := restore(); err == nil || !strings.Contains(out, "--sequence-unknown") {
				t.Fatalf("restored with nothing to say how far the pad has got: %v\n%s", err, out)
			}
			options = []string{"--sequence-unknown"}
		}
		if out, err := restore(options...); err != nil {
			t.Fatalf("restore: %v\n%s", err, out)
		}
		p = open()
		add(p, restored)
		poll(p)
		if n := countRows(t, pad, "SELECT count(*) FROM ack WHERE id IN ('before the copy', ?)", restored); n != 2 {
			t.Fatalf("%s, the pad holds %d of the service's 2 rows", restored, n)
		}
		if n := countRows(t, pad, "SELECT count(*) FROM ack"); n != 2 {
			t.Fatalf("%s, the pad holds %d rows, the service 2", restored, n)
		}
	}
	p.close()
}

// shortDir is a private folder whose path leaves room for the notice socket's name: macOS allows a
// socket 103 bytes, and t.TempDir holds the test's own name.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "jevons-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// countRows reads one number from a link's own database.
func countRows(t *testing.T, p *link, query string, args ...any) int {
	t.Helper()
	n := 0
	for r := range p.db.Rows(query, args...) {
		n = int(r.Int64(0))
	}
	return n
}
