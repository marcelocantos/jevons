// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

func TestSelectCreateKeyStaysOnItsOrigin(t *testing.T) {
	called := false
	production := func() (string, error) {
		called = true
		return "production-key", nil
	}
	if _, err := selectCreateKey("http://127.0.0.1:8787", false, "", production); err == nil || called {
		t.Fatal("a loopback relay read the production create key")
	}
	called = false
	if _, err := selectCreateKey("https://relay.test", false, "", production); err == nil || called {
		t.Fatal("a lab relay read the production create key")
	}
	got, err := selectCreateKey("http://127.0.0.1:8787", true, "lab-key", production)
	if err != nil || got != "lab-key" || called {
		t.Fatal("a piped lab key was not used as given")
	}
	called = false
	got, err = selectCreateKey(liveloc.ProductionOrigin, false, "", production)
	if err != nil || !called || got != "production-key" {
		t.Fatal("the production origin did not use its create key")
	}
	called = false
	got, err = selectCreateKey(liveloc.ProductionOrigin, true, "override", production)
	if err != nil || got != "override" || called {
		t.Fatal("an explicit piped key was not left as given")
	}
}
