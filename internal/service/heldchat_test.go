// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

func TestHeldChat(t *testing.T) {
	lab, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	lab.token = "synthetic"
	lab.apkDir = t.TempDir()
	server := httptest.NewServer(lab)
	defer server.Close()
	c := client{t: t, url: server.URL, token: lab.token, replica: "first"}
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	type response struct {
		status int
		body   []byte
		err    error
	}
	read := func(ctx context.Context, mode string) <-chan response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/v1/pipe/sync", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(tokenHeader, c.token)
		req.Header.Set(replicaHeader, c.replica)
		req.Header.Set(waitHeader, mode)
		req.Header.Set(clientHeader, "android")
		done := make(chan response, 1)
		go func() {
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				done <- response{err: err}
				return
			}
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			done <- response{res.StatusCode, data, err}
		}()
		return done
	}
	waiting := func(want bool) {
		t.Helper()
		waitUntil(t, "held read", func() bool {
			lab.mu.Lock()
			defer lab.mu.Unlock()
			return (lab.chat.watch.waiting != nil) == want
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	first := read(ctx, "background")
	waiting(true)
	lab.mu.Lock()
	count := lab.labPulls
	err = lab.chat.dashboard(func(tx *sqlpipe.Tx) error {
		return tx.Exec("INSERT INTO usage_limit_source(pk,revision,pending,problem,problem_since) VALUES(1,'new',0,'',0)")
	})
	if lab.chat.watch.waiting == nil || len(lab.chat.watch.waiting) != 0 {
		t.Error("chart woke background pad")
	}
	lab.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := lab.Control("ask walk Choice | A new question?"); err != nil {
		t.Fatal(err)
	}
	apply := func(done <-chan response) {
		t.Helper()
		r := <-done
		if r.status != 200 || r.err != nil || len(r.body) <= 4 {
			t.Fatalf("read: %d %v (%d bytes)", r.status, r.err, len(r.body))
		}
		out, err := chat.exchange(ofChannel(t, "chat", r.body))
		if err != nil {
			t.Fatal(err)
		}
		if got := c.pipe("chat", out, 200); len(got) != 4 {
			t.Fatal("unexpected change after acknowledgement")
		}
	}
	apply(first)
	if got := chat.scalar(t, "SELECT ask FROM topic WHERE id='walk'"); got != "A new question?" {
		t.Fatal(got)
	}
	if got := chat.scalar(t, "SELECT revision FROM usage_limit_source"); got != "new" {
		t.Fatal(got)
	}
	lab.mu.Lock()
	if lab.labPulls != count+1 {
		t.Error("wanted one ack only")
	}
	lab.mu.Unlock()

	// Network loss with an outstanding read. A later replica must find
	// the reply written while it had no connection.
	lost, disconnect := context.WithCancel(ctx)
	stranded := read(lost, "active")
	waiting(true)
	disconnect()
	if r := <-stranded; r.err == nil {
		t.Fatal("read survived cancellation")
	}
	waiting(false)
	file := filepath.Join(t.TempDir(), "reply")
	if err := os.WriteFile(file, []byte("while away"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := lab.Control("say " + file); err != nil {
		t.Fatal(err)
	}
	c.replica = "second"
	c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT text FROM message WHERE message_id='said'"); got != "while away" {
		t.Fatal(got)
	}

	// A new route can come up before the old socket reports loss. The
	// stale handler may not take the next change.
	old := read(ctx, "active")
	waiting(true)
	c.replica = "third"
	c.sync("chat", chat)
	if r := <-old; r.status != 410 {
		t.Fatalf("old read %d", r.status)
	}
	fresh := read(ctx, "active")
	waiting(true)
	if err := lab.Control("warning Low space"); err != nil {
		t.Fatal(err)
	}
	apply(fresh)
	if got := chat.scalar(t, "SELECT summary FROM topic WHERE id='notice:lab/disk'"); got != "Low space" {
		t.Fatal(got)
	}

	// Restart forgets the stream, even if the client missed the FIN.
	lab.mu.Lock()
	lab.chat.replica = ""
	lab.mu.Unlock()
	if r := <-read(ctx, "background"); r.status != 410 {
		t.Fatalf("forgotten read %d", r.status)
	}
	c.sync("chat", chat)
	now := read(ctx, "background")
	waiting(true)
	if err := lab.Control("answer walk"); err != nil {
		t.Fatal(err)
	}
	apply(now)
	if got := chat.scalar(t, "SELECT answered_hash FROM topic WHERE id='walk'"); got == "" {
		t.Fatal("stale alert")
	}

	// A publication on disk has no other incoming request to tell the
	// running service about it. It must reach an already waiting phone.
	next := read(ctx, "background")
	waiting(true)
	build := androidBuild{Rev: "abc123abc", Version: 2, Size: 20, SHA256: strings.Repeat("a", 64), Published: 1000}
	if err := save(filepath.Join(lab.apkDir, "current.json"), build); err != nil {
		t.Fatal(err)
	}
	apply(next)
	if got := chat.scalar(t, "SELECT rev FROM served_apk"); got != build.Rev {
		t.Fatal(got)
	}
}

func TestPowerSampleOutlivesReplica(t *testing.T) {
	f := newFakeT3(t)
	dev := clientLink(t, deviceDDL, true)
	sample := `{"started":3,"elapsed":1003,"mic":990,"recogniser":12,"off":990,"screen":false,"charging":false,"charge":4567000,"transport":"cellular","requests":7,"empty":1,"ignored":"not retained"}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','power_sample',?,?)", sample, time.Now().UnixMilli())
	f.c.sync("device", dev)
	dev.write(t, "DELETE FROM pad_state")
	f.c.sync("device", dev)
	rows, err := f.server.ownerDB.Query(`SELECT COUNT(*) FROM pad_power
        WHERE started_ms=3 AND elapsed_ms=1003 AND mic_ms=990 AND recogniser_ms=12
        AND screen_off_ms=990 AND screen_on=0 AND charging=0 AND charge_uah=4567000
        AND transport='cellular' AND requests=7 AND empty=1`)
	if err != nil || rows.Rows[0][0] != int64(1) {
		t.Fatalf("sample %v, %v", rows.Rows, err)
	}
}
