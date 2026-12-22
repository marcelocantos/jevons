// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestWipedPadLab is the private backend of android-wiped-journey: a whole
// service, with a T3 that is a fake, which the journey restarts and pairs
// with as often as it likes. It answers each line with one of JSON.
func TestWipedPadLab(t *testing.T) {
	if os.Getenv("JEVONS_WIPED_LAB") == "" {
		t.Skip("run make android-wiped-lab")
	}
	f := newFakeT3(t)
	log.SetOutput(os.Stderr) // the service's log, with the journey's
	f.mode.Store("up")
	f.thread.Lock()
	f.thread.items = append(f.thread.items, record{"position": 1, "type": "assistant_message", "status": "completed", "messageId": "hello", "itemId": "hello-item",
		"text": "What shall we do today?", "updatedAt": time.Now().UTC()})
	f.thread.Unlock()
	var current atomic.Pointer[Server]
	current.Store(f.server)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { current.Load().ServeHTTP(w, r) }))
	defer srv.Close()
	defer srv.CloseClientConnections() // release the pad’s outstanding chat read before shutdown
	fmt.Println("READY", srv.URL)
	sent := []string{}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		op, arg, _ := strings.Cut(in.Text(), " ")
		var answer any = "ok"
		switch op {
		case "t3":
			f.mode.Store(arg)
		case "restart":
			home := f.server.registry.Root
			f.server.Close()
			s, err := Open(home)
			if err != nil {
				t.Fatal(err)
			}
			f.server = s
			current.Store(s)
		case "code":
			code, err := f.server.registry.Issue()
			if err != nil {
				t.Fatal(err)
			}
			answer = code
		case "allow": // every device paired so far, as the owner does on the Mac
			err := f.server.registry.access(true, func(d *devices) error {
				for token, dev := range d.Paired {
					dev.Chat = true
					d.Paired[token] = dev
				}
				answer = len(d.Paired)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		case "status":
			for more := true; more; {
				select {
				case m := <-f.messages:
					sent = append(sent, m)
				default:
					more = false
				}
			}
			kept, remembered := []string{}, []string{}
			for r := range f.server.ownerDB.Rows("SELECT text FROM owner_words ORDER BY pk") {
				kept = append(kept, r.Text(0))
			}
			for r := range f.server.ownerDB.Rows("SELECT source || ' ' || key || ' ' || value FROM remembered ORDER BY pk") {
				remembered = append(remembered, r.Text(0))
			}
			answer = record{"kept": kept, "remembered": remembered, "sent": sent}
		}
		b, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println(string(b))
	}
}
