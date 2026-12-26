// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

type client struct {
	t                   *testing.T
	url, token, replica string
	// tables is what the next request says the pad writes (pipe).
	tables string
	// two: the service is from before the one address (2026-12-25), and has one for each channel.
	two bool
}

// The tests' pads keep the two channels in a database each, so they say what
// they have to say as a link does, with no sender named. channelBatch names
// the sender, as the one address wants; ofChannel takes one channel's
// messages out of its answer.
func channelBatch(t *testing.T, kind string, body []byte) []byte {
	t.Helper()
	if len(body) == 0 {
		return nil // start over
	}
	msgs, err := unpack(body)
	if err != nil {
		t.Fatal(err)
	}
	role := sqlpipe.RoleAsReplica
	if kind == "device" {
		role = sqlpipe.RoleAsMaster
	}
	var out []sqlpipe.OutMessage
	for _, m := range msgs {
		out = append(out, sqlpipe.OutMessage{Msg: m})
	}
	return packFrom(nil, role, out)
}
func ofChannel(t *testing.T, kind string, reply []byte) []byte {
	t.Helper()
	fromMaster, fromReplica, err := unpackBoth(reply)
	if err != nil {
		t.Fatal(err)
	}
	mine, other := fromMaster, fromReplica
	if kind == "device" {
		mine, other = fromReplica, fromMaster
	}
	if len(other) != 0 {
		t.Fatalf("an exchange about the %s channel was answered on the other", kind)
	}
	var out []sqlpipe.OutMessage
	for _, m := range mine {
		out = append(out, sqlpipe.OutMessage{Msg: m})
	}
	return batch(out)
}

// pipe is one exchange about the tables the pad writes ("device") or the ones
// the service does ("chat").
func (c *client) pipe(kind string, body []byte, status int) []byte {
	c.t.Helper()
	if c.two {
		return c.call("POST", "pipe/"+kind, body, status)
	}
	about := *c
	switch {
	case kind == "chat":
		about.tables = ""
	case about.tables == "":
		about.tables = "pad_log,pad_state"
	}
	reply := about.call("POST", "pipe/sync", channelBatch(c.t, kind, body), status)
	if status != 200 {
		return nil
	}
	return ofChannel(c.t, kind, reply)
}

func (c *client) call(method, path string, data []byte, status int) []byte {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url+"/v1/"+path, bytes.NewReader(data))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set(tokenHeader, c.token)
	// As the native clients send them.
	req.Header.Set(clientHeader, "test")
	req.Header.Set("Content-Type", "application/json")
	replica := c.replica
	if replica == "" {
		replica = "lab-1"
	}
	req.Header.Set(replicaHeader, replica)
	if c.tables != "" {
		req.Header.Set(tablesHeader, c.tables)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		c.t.Fatalf("%s status %d, want %d, error %v", path, res.StatusCode, status, err)
	}
	return b
}
func (c *client) sync(kind string, p *link) {
	c.t.Helper()
	if kind == "mic" || kind == "words" {
		c.syncVoice(kind, p)
		return
	}
	if p.source != nil {
		c.tables = strings.Join(p.tables, ",")
		defer func() { c.tables = "" }()
	}
	req, err := p.exchange(nil)
	if p.source != nil {
		// First ask the sink to start a fresh handshake.
		req = nil
	}
	for range 16 {
		if err != nil {
			c.t.Fatal(err)
		}
		data := c.pipe(kind, req, 200)
		req, err = p.exchange(data)
		if err != nil {
			c.t.Fatal(err)
		}
		if len(req) == 4 && len(data) == 4 {
			return
		}
	}
	c.t.Fatal("no convergence on", kind)
}

// syncVoice is sync for a listen, which has an address for each of its two
// databases.
func (c *client) syncVoice(kind string, p *link) {
	c.t.Helper()
	req, err := p.exchange(nil)
	if p.source != nil {
		req = nil
	}
	for range 16 {
		if err != nil {
			c.t.Fatal(err)
		}
		data := c.call("POST", "pipe/"+kind, req, 200)
		if req, err = p.exchange(data); err != nil {
			c.t.Fatal(err)
		}
		if len(req) == 4 && len(data) == 4 {
			return
		}
	}
	c.t.Fatal("no convergence on", kind)
}
func (t *link) scalar(test *testing.T, q string) string {
	test.Helper()
	for row := range t.db.Rows(q) {
		if err := row.Err(); err != nil {
			test.Fatal(err)
		}
		return row.Text(0)
	}
	test.Fatal("missing row", q)
	return ""
}
func clientLink(t *testing.T, ddl string, master bool) *link {
	p, err := openLink(":memory:", ddl, master)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p
}
func (p *link) write(t *testing.T, q string, args ...any) {
	t.Helper()
	if err := p.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func TestIsolatedJourney(t *testing.T) {
	l, err := NewLab("ABCDEFGH", true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := httptest.NewServer(l)
	defer srv.Close()
	c := client{t: t, url: srv.URL}
	c.call("GET", "pad/bundle", nil, 503)
	var bundle struct {
		Hash, Entry string
		Modules     map[string]string
	}
	if json.Unmarshal(c.call("GET", "pad/bundle", nil, 200), &bundle) != nil || bundle.Modules[bundle.Entry] == "" {
		t.Fatal("no entry module")
	}
	c.call("GET", "pad/bundle?since="+bundle.Hash, nil, 204)
	c.call("GET", "status", nil, 401)
	c.pipe("chat", nil, 401)
	pair := []byte(`{"pad":"client","name":"Lab","code":"ABCD-EFGH"}`)
	var result struct{ Token string }
	if json.Unmarshal(c.call("POST", "pad/pair", pair, 200), &result) != nil || result.Token == "" {
		t.Fatal("pairing failed")
	}
	c.call("POST", "pad/pair", pair, 403)
	c.token = result.Token
	c.call("GET", "status", nil, 200)
	chat := clientLink(t, chatDDL, false)
	device := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	c.sync("chat", chat)
	if !strings.Contains(chatPage(t, chat), "Riverside") {
		t.Fatal("missing seed")
	}
	// The lab turns the first send away (503): the message is not refused for
	// it, and lands once, however many exchanges follow.
	device.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('once','mac-lab','Please keep both routes',?)", time.Now().UnixMilli())
	for i, expected := range []string{"landed", "landed", "landed"} {
		c.sync("device", device)
		c.sync("chat", chat)
		got := chat.scalar(t, "SELECT CASE WHEN t3_message_id != '' THEN 'landed' WHEN refused != '' THEN 'refused' ELSE 'waiting' END FROM landing WHERE owner_message='once'")
		if got != expected {
			t.Fatalf("exchange %d: %s, expected %s", i, got, expected)
		}
	}
	if strings.Count(chatPage(t, chat), "Please keep both routes") != 1 {
		t.Fatal("duplicate send")
	}
	mic := clientLink(t, micDDL, true)
	words := clientLink(t, wordsDDL, false)
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?),(2,?)", `{"type":"start"}`, encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(make([]byte, 3200))}))
	c.sync("mic", mic)
	c.sync("words", words)
	if !strings.Contains(words.scalar(t, "SELECT value FROM words"), "Hello") {
		t.Fatal("missing partial")
	}
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(3,?)", `{"type":"stop"}`)
	c.sync("mic", mic)
	c.sync("words", words)
	if !strings.Contains(words.scalar(t, "SELECT value FROM words WHERE pk=2"), "Hello Jevons.") || !strings.Contains(words.scalar(t, "SELECT value FROM words WHERE pk=3"), "stopped") {
		t.Fatal("no final transcript")
	}
}

// A device's new listen replaces the one before at once, even one never
// ended (the pad stopped it, then left it without a cancel): the owner's
// hands-free is never refused while the old one goes stale. The listen it
// replaced is refused from then on and cannot take the slot back.
func TestNewListenReplacesAnUnendedOne(t *testing.T) {
	l, err := NewLab("ABCDEFGH", true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := httptest.NewServer(l)
	defer srv.Close()
	c := client{t: t, url: srv.URL}
	var result struct{ Token string }
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"pad":"client","name":"Lab","code":"ABCD-EFGH"}`), 200), &result) != nil || result.Token == "" {
		t.Fatal("pairing failed")
	}
	c.token = result.Token
	audio := encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(make([]byte, 3200))})
	listen := func(id string) (*link, *link) {
		c.replica = id
		mic, words := clientLink(t, micDDL, true), clientLink(t, wordsDDL, false)
		mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?),(2,?)", `{"type":"start"}`, audio)
		c.sync("mic", mic)
		c.sync("words", words)
		return mic, words
	}
	// The first listen is stopped and then dropped: no end reaches it.
	oldMic, _ := listen("old")
	oldMic.write(t, "INSERT INTO mic(pk,value) VALUES(3,?)", `{"type":"audio","data":"AAAA"}`)
	mic, words := listen("new")
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(3,?)", `{"type":"stop"}`)
	c.sync("mic", mic)
	c.sync("words", words)
	if !strings.Contains(words.scalar(t, "SELECT value FROM words WHERE pk=3"), "stopped") {
		t.Fatal("the new listen did not finish")
	}
	c.replica = "old"
	c.call("POST", "pipe/mic", nil, 410)
	c.call("POST", "pipe/words", nil, 410)
	// The new listen still holds the slot.
	c.replica = "new"
	c.call("POST", "pipe/words", nil, 200)
}

func TestInitialSyncCanRecover(t *testing.T) {
	l, err := NewLab("LABTESTS", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := httptest.NewServer(InterruptFirstSync(l))
	defer srv.Close()
	c := client{t: t, url: srv.URL}
	c.pipe("chat", nil, 401)
	var result struct{ Token string }
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"LABTESTS"}`), 200), &result) != nil {
		t.Fatal("pairing failed")
	}
	c.token = result.Token
	c.pipe("device", nil, 503)
	c.pipe("chat", nil, 503)
	c.sync("device", clientLink(t, deviceDDL, true))
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	if !strings.Contains(chatPage(t, chat), "Riverside") {
		t.Fatal("lost conversation after recovery")
	}
}
