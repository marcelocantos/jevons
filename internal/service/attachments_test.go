// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// A 1×1 PNG. The pad sends the base64 the host produced.
const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestAttachmentStaysAndCanBeDrawn(t *testing.T) {
	l, err := NewLab("ATTACHOK", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := httptest.NewServer(l)
	defer srv.Close()
	c := client{t: t, url: srv.URL}
	var paired struct{ Token string }
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"ATTACHOK","name":"Lab"}`), 200), &paired) != nil || paired.Token == "" {
		t.Fatal("pairing failed")
	}
	c.token = paired.Token
	device := clientLink(t, deviceDDL, true)
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `"}}`
	device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('client','request/img',?,1)", body)
	c.sync("device", device)
	c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT CAST(status AS TEXT) FROM ack WHERE id='img'"); got != "200" {
		t.Fatalf("upload status %s", got)
	}
	result := chat.scalar(t, "SELECT result FROM ack WHERE id='img'")
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(result), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatalf("no handle in %s", result)
	}
	got := c.call("GET", "thread/attachment?handle="+stored.Handle+"&thumb=1", nil, 200)
	raw, _ := base64.StdEncoding.DecodeString(tinyPNG)
	if string(got) != string(raw) {
		t.Fatalf("thumb was %d bytes, want the staged image", len(got))
	}
	device.write(t, "DELETE FROM pad_state")
	device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('client','request/gone',?,2)",
		`{"method":"POST","path":"/v1/thread/attachment/discard","body":{"handle":"`+stored.Handle+`"}}`)
	c.sync("device", device)
	c.sync("chat", chat)
	if chat.scalar(t, "SELECT CAST(status AS TEXT) FROM ack WHERE id='gone'") != "200" {
		t.Fatal("discard was not accepted")
	}
	c.call("GET", "thread/attachment?handle="+stored.Handle, nil, 404)

	// Not an image, and not reported as the device lacking a source.
	device.write(t, "DELETE FROM pad_state")
	device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('client','request/bad',?,3)",
		`{"method":"POST","path":"/v1/thread/attachment","body":{"data":"aGVsbG8="}}`)
	c.sync("device", device)
	c.sync("chat", chat)
	why := chat.scalar(t, "SELECT result FROM ack WHERE id='bad'")
	if strings.Contains(why, "unavailable") {
		t.Fatalf("a bad upload was called unavailable: %s", why)
	}
}
