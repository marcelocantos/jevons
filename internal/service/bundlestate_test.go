// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestConnectedPadOnAStaleBundleWithoutAReasonFailsTheCheck(t *testing.T) {
	l := labBundles(t)
	served := l.bundleAccount()
	if len(served.Served) != 64 {
		t.Fatalf("served hash %q", served.Served)
	}
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','running_bundle',?,1)",
		`{"hash":"aaaaaaaaaaaaaaaa","loaded_at":1800000000000}`)
	if got := l.bundleAccount(); got.status() != "behind" || !got.silent() {
		t.Fatalf("stale with no fact: %+v", got)
	}
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,2)",
		"bundle_gap/"+served.Served, `{"kind":"held","reason":"audio","module":"","error":"","served_at":1,"until":9}`)
	if got := l.bundleAccount(); got.status() != "behind" {
		t.Fatalf("a hold for a different publish explained this one: %+v", got)
	}
	body := `{"kind":"held","reason":"audio","module":"","error":"","served_at":` + strconv.FormatInt(served.At, 10) + `,"until":` + strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10) + `}`
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,3) ON CONFLICT(pad_id,key) DO UPDATE SET value=excluded.value, at=excluded.at",
		"bundle_gap/"+served.Served, body)
	got := l.bundleAccount()
	if got.silent() || got.status() != "held" || got.Reason != "audio" {
		t.Fatalf("held account %+v", got)
	}
}

func TestAMissingRunningHashIsUnknown(t *testing.T) {
	l := labBundles(t)
	got := l.bundleAccount()
	if got.Served == "" || got.status() != "unknown" || !got.silent() {
		t.Fatalf("missing running hash must be unknown, not fine: %+v", got)
	}
}

func TestAnOldHoldDoesNotExplainTheSameHashServedAgain(t *testing.T) {
	l := labBundles(t)
	first := l.bundleAccount()
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','running_bundle',?,1)",
		`{"hash":"bbbbbbbbbbbbbbbb","loaded_at":1}`)
	body := `{"kind":"held","reason":"pairing","served_at":` + strconv.FormatInt(first.At, 10) + `,"until":` + strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10) + `}`
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,2)",
		"bundle_gap/"+first.Served, body)
	if err := l.Control("publish"); err != nil {
		t.Fatal(err)
	}
	if err := l.publishServedBundle(first.Served, first.At+1); err != nil {
		t.Fatal(err)
	}
	got := l.bundleAccount()
	if got.Served != first.Served || got.At == first.At {
		t.Fatalf("republish of the same hash did not start a new publish: %+v", got)
	}
	if got.status() != "behind" || !got.silent() {
		t.Fatalf("the hold from the earlier publish explained the new one: %+v", got)
	}
}

func TestRefusedBundleIsReadableFromTheService(t *testing.T) {
	l := labBundles(t)
	served := l.bundleAccount()
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','running_bundle',?,1)",
		`{"hash":"dddddddddddddddd","loaded_at":1800000000000}`)
	body := `{"kind":"refused","stage":"load","reason":"","module":"topics","error":"topics:4: unexpected symbol","served_at":` + strconv.FormatInt(served.At, 10) + `,"until":0}`
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,2)",
		"bundle_gap/"+served.Served, body)
	got := l.bundleAccount()
	if got.status() != "refused" || got.silent() {
		t.Fatal("a refused bundle is a fact, not a silent stale pad")
	}
	if got.Module != "topics" || got.Error != "topics:4: unexpected symbol" {
		t.Fatalf("service read %+v", got)
	}
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,3) ON CONFLICT(pad_id,key) DO UPDATE SET value=excluded.value",
		"bundle_gap/"+served.Served, `{"kind":"refused","module":"","error":"","served_at":`+strconv.FormatInt(served.At, 10)+`}`)
	if got := l.bundleAccount(); got.status() != "behind" {
		t.Fatalf("a refusal with no module and no error counted: %+v", got)
	}
}

func TestExpiredHoldAndIncompleteRefusalDoNotExplainAnOldBundle(t *testing.T) {
	l := labBundles(t)
	a := l.bundleAccount()
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','running_bundle',?,1)", `{"hash":"old"}`)
	for _, gap := range []record{
		{"kind": "held", "reason": "audio", "until": time.Now().UnixMilli() - 1},
		{"kind": "refused", "error": "disconnected"},
		{"kind": "refused", "stage": "init", "module": "chat"},
	} {
		gap["served_at"] = a.At
		l.device.write(t, "INSERT OR REPLACE INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,2)", "bundle_gap/"+a.Served, encoded(gap))
		if got := l.bundleAccount(); !got.silent() {
			t.Errorf("accepted %+v as %s", gap, got.status())
		}
	}
}

func TestSamePublicationWritesNothing(t *testing.T) {
	l := labBundles(t)
	a := l.bundleAccount()
	if _, err := l.chat.source.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := l.publishServedBundle(a.Served, a.At+1); err != nil {
		t.Fatal(err)
	}
	if writes, err := l.chat.source.Flush(); err != nil || len(writes) != 0 || l.bundleAccount().At != a.At {
		t.Fatalf("publication changed: %d writes, %v", len(writes), err)
	}
}

func TestLabPublishReplacesTheServedBundle(t *testing.T) {
	l := labBundles(t)
	first := l.bundleAccount().Served
	if err := l.Control("publish"); err != nil {
		t.Fatal(err)
	}
	next := l.bundleAccount()
	if next.Served == "" || next.Served == first || len(next.Served) != 64 || next.At == 0 {
		t.Fatalf("publish served %q at %d, was %q", next.Served, next.At, first)
	}
	if l.bundle.Hash != next.Served {
		t.Fatalf("download hash %s, served row %s", l.bundle.Hash, next.Served)
	}
}

func labBundles(t *testing.T) *session {
	t.Helper()
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Close)
	return l
}

func TestBundleFactsHaveOneValidatedProjection(t *testing.T) {
	l := labBundles(t)
	l.user = &personal{service: &Server{registry: Registry{Root: t.TempDir()}}, dev: Device{ID: "lab"}}
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)
	write := func(id, hash string, at int64) {
		l.device.write(t, "INSERT OR REPLACE INTO pad_state(pad_id,key,value,at) VALUES(?,'running_bundle',?,?)", id, encoded(RunningBundle{hash, at}), at)
	}
	write("lab", strings.Repeat("z", 65536), 1)
	l.observeBundle()
	l.observeBundle()
	if l.bundleAccount().status() != "unknown" || logs.Len() > 500 || strings.Count(logs.String(), "bundle is") != 1 {
		t.Errorf("unvalidated or repeated diagnostic (%d bytes)", logs.Len())
	}
	h := strings.Repeat("a", 64)
	write("new", h, 5)
	write("older", l.bundle.Hash, 2)
	l.observeBundle()
	if l.bundleAccount().Running != h || l.user.state.Running.Hash != h {
		t.Error("disagreed on newest pad")
	}
	write("new", h, 6)
	l.observeBundle()
	if l.user.state.Running.LoadedAt != 5 {
		t.Error("persisted timestamp alone")
	}
}
func TestBundleFactBounds(t *testing.T) {
	l := labBundles(t)
	a := l.bundleAccount()
	l.device.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','running_bundle',?,1)", encoded(RunningBundle{"aaaaaaaaaaaaaaaa", 1}))
	gap := func(g record) bundleAccount {
		g["served_at"] = a.At
		l.device.write(t, "INSERT OR REPLACE INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,?)", "bundle_gap/"+a.Served, encoded(g), a.At)
		return l.bundleAccount()
	}
	for reason, limit := range map[string]int64{"audio": 300000, "pairing": 120000} {
		g := gap(record{"kind": "held", "reason": reason, "until": a.At + 3600000})
		if g.Until != a.At+limit {
			t.Errorf("%s expiry %d after start", reason, g.Until-a.At)
		}
	}
	if gap(record{"kind": "refused", "stage": "view", "module": "chat", "error": strings.Repeat("x", 8192)}).status() == "refused" {
		t.Error("accepted overlong diagnostic")
	}
	if gap(record{"kind": "timeout", "stage": "view", "count": 2}).status() != "timeout" {
		t.Error("startup timeout invisible")
	}
}

// The log says which stage and module ran out of time, with short hashes
// (notes/log-gaps-2026-12-18.md item 6).
func TestBundleLineSaysWhyNotCurrent(t *testing.T) {
	a := bundleAccount{Running: "0123456789abcdef", Served: "fedcba9876543210", Kind: "timeout", Stage: "load", Module: "voice", Count: 2, Error: strings.Repeat("x", 300)}
	got := bundleLine("dev1", a.status(), a)
	for _, want := range []string{"device dev1 bundle is ", "running 01234567, served fedcba98", "kind=timeout", "stage=load", "module=voice", "count=2", `error="xxx`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "0123456789") || len(got) > 400 {
		t.Fatalf("full hashes or an unbounded error in %q", got)
	}
}
