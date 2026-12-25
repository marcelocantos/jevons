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
)

type client struct {
	t                   *testing.T
	url, token, replica string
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
	req, err := p.exchange(nil)
	if p.source != nil {
		// First ask the sink to start a fresh handshake.
		req = nil
	}
	for range 16 {
		if err != nil {
			c.t.Fatal(err)
		}
		data := c.call("POST", "pipe/"+kind, req, 200)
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
	c.call("POST", "pipe/chat", nil, 401)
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
	c.call("POST", "pipe/chat", nil, 401)
	var result struct{ Token string }
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"LABTESTS"}`), 200), &result) != nil {
		t.Fatal("pairing failed")
	}
	c.token = result.Token
	c.call("POST", "pipe/device", nil, 503)
	c.call("POST", "pipe/chat", nil, 503)
	c.sync("device", clientLink(t, deviceDDL, true))
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	if !strings.Contains(chatPage(t, chat), "Riverside") {
		t.Fatal("lost conversation after recovery")
	}
}
