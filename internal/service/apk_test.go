// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPKPublication(t *testing.T) {
	s := openServer(t)
	c, _, _ := pairedClient(t, s)
	dir := filepath.Join(s.registry.Root, "builds", "android")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const data = "the second apk"
	b := androidBuild{Rev: "abbacabba", Version: 42, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), Published: 1200}
	if err := os.WriteFile(filepath.Join(dir, "jevons-debug-"+b.Rev+".apk"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "current.json")
	if err := save(path, b); err != nil {
		t.Fatal(err)
	}
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT sha256 FROM served_apk"); got != b.SHA256 {
		t.Fatal(got)
	}
	route := "pad/apk/" + b.SHA256
	other := *c
	other.token = ""
	other.call("GET", route, nil, 401)
	other.token = "unknown"
	other.call("GET", route, nil, 401)
	c.call("GET", "pad/apk/"+strings.Repeat("0", 64), nil, 404)
	req, err := http.NewRequest("GET", c.url+"/v1/"+route, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(tokenHeader, c.token)
	req.Header.Set("Range", "bytes=4-")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 206 || string(body) != data[4:] {
		t.Fatal(res.StatusCode, err)
	}
	if got := c.call("GET", route, nil, 200); string(got) != data {
		t.Fatal("wrong APK bytes")
	}
	file := filepath.Join(dir, "jevons-debug-"+b.Rev+".apk")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(s.registry.Root, "jevons.json"), file); err != nil {
		t.Fatal(err)
	}
	c.call("GET", route, nil, 404)
	b.Rev = "../secret"
	if err := save(path, b); err != nil {
		t.Fatal(err)
	}
	c.call("GET", route, nil, 404)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT count(*) FROM served_apk"); got != "0" {
		t.Fatal(got)
	}
}
