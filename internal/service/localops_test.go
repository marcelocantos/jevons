// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// LocalOps is the socket's own list: one entry for each part a request can
// carry, and for each the cases its handler takes, read from the handler's
// source. A new part or a new op cannot be added to the socket without the
// list saying so, and so without the jevons command's tool ratchet seeing it.
func TestLocalOpsAreWhatTheSocketAccepts(t *testing.T) {
	var parts []string
	rt := reflect.TypeFor[LocalRequest]()
	for i := range rt.NumField() {
		parts = append(parts, rt.Field(i).Name)
	}
	var listed []string
	for k := range LocalOps {
		listed = append(listed, k)
	}
	slices.Sort(parts)
	slices.Sort(listed)
	if !slices.Equal(parts, listed) {
		t.Fatalf("LocalRequest's parts %v, LocalOps lists %v", parts, listed)
	}
	// Each part's handler, by the function that switches on its Op.
	handlers := map[string]string{
		"Location": "Server.controlLocation", "Applet": "AppletCommand.validate", "StepUp": "stepUpBook.command",
		"Open": "Server.controlOpen", "OwnerCall": "Server.controlOwnerCall", "Outbound": "outboundBook.command",
	}
	cases := map[string][]string{}
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Body == nil {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			id, _ := recv.(*ast.Ident)
			if id == nil {
				continue
			}
			key := id.Name + "." + fn.Name.Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sw, ok := n.(*ast.SwitchStmt)
				if !ok {
					return true
				}
				if sel, ok := sw.Tag.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Op" {
					return true
				}
				for _, s := range sw.Body.List {
					for _, e := range s.(*ast.CaseClause).List {
						if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, _ := strconv.Unquote(lit.Value)
							if !slices.Contains(cases[key], v) {
								cases[key] = append(cases[key], v)
							}
						}
					}
				}
				return true
			})
		}
	}
	cases["Server.controlState"] = nil
	for v := range stateViews {
		cases["Server.controlState"] = append(cases["Server.controlState"], v)
	}
	handlers["State"] = "Server.controlState"
	for part, fn := range handlers {
		got, want := slices.Sorted(slices.Values(cases[fn])), slices.Sorted(slices.Values(LocalOps[part]))
		if len(got) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s (%s) takes %v, LocalOps lists %v", part, fn, got, want)
		}
	}
	// The notice change has no switch: raise and clear are what it takes.
	for _, op := range []string{"raise", "clear", "other"} {
		err := NoticeChange{Op: op, Source: "probe", Key: "k", Title: map[bool]string{true: "", false: "T"}[op == "clear"], Severity: map[bool]string{true: "", false: "info"}[op == "clear"]}.validate()
		if (err == nil) != slices.Contains(LocalOps["NoticeChange"], op) {
			t.Errorf("notice op %s: %v", op, err)
		}
	}
}

// A state view is the pad's replica in named columns, and never where anyone
// is: no location table is read, the topics about it are left out, and a
// text that holds coordinates or a live location link shows neither.
func TestStateViewsNeverShowWhereAnyoneIs(t *testing.T) {
	srv, root := locationServer(t)
	if _, err := State(root, StateCommand{Op: "messages", Device: "nobody"}); err == nil {
		t.Fatal("a pad that is not paired was answered")
	}
	fold := srv.openFor(t, "fold")
	fold.mu.Lock()
	fold.chat.write(t, `INSERT INTO message (thread_id, item_id, position, sender, at, text) VALUES
		('scratch', 'a', 1, 'user', '1', 'Meet at -33.86785, 151.20732 please'),
		('scratch', 'b', 2, 'assistant', '2', 'Here: `+signalRelay+`/s/abc#key and then home'),
		('scratch', 'c', 3, 'user', '3', 'Or [Harry''s](https://maps.app.goo.gl/abc), or ring 0491 570 156'),
		('private-specialist', 'd', 4, 'owner', '4', 'specialist-only words')`)
	fold.chat.write(t, `INSERT INTO location_request (request_id, device_id, recipient, duration_ms, requested_at, deadline, state)
		VALUES ('r', 'fold', 'self', 1, 1, 1, 'sharing')`)
	fold.chat.write(t, `INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret)
		VALUES ('context:location/r', 1, '', 'Sharing your location', 'open', 'until 5', '', '', '', '', '', 0, '', '', '', '', '', '', '', '', ''),
		       ('context:stepup/APPROVALID', 3, '', 'Approve a publish', 'open', 'waits', '', '', '', '', '', 0, '', '', '', '', '', '', '', '', ''),
		       ('context:outbound/mmessageid', 4, '', 'Message to send', 'open', 'waits', '', '', '', '', '', 0, '', '', '', '', '', '', '', '', ''),
		       ('t1', 2, '', 'A topic', 'open', 'sum', '', '', '', 'detail', '', 0, '', '', '', '', '', '', '', '', 'hush')`)
	fold.mu.Unlock()

	all := ""
	for _, view := range LocalOps["State"] {
		v, err := State(root, StateCommand{Op: view, Device: "fold"})
		if err != nil {
			t.Fatalf("%s: %v", view, err)
		}
		for _, r := range v.Rows {
			for k, x := range r {
				all += view + "." + k + "=" + strings.TrimSpace(strings.ReplaceAll(strings.ToLower(toText(x)), "\n", " ")) + "\n"
			}
		}
	}
	for _, never := range []string{"-33.86", "151.20", "share-relay", "#key", "sharing your location", "hush", "secret", "self", "approvalid", "mmessageid", "harry", "goo.gl", "570 156", "specialist-only words"} {
		if strings.Contains(all, never) {
			t.Errorf("a view shows %q:\n%s", never, all)
		}
	}
	for _, shown := range []string{"messages.text=meet at [a place] please", "[a live location link] and then home", "topics.title=a topic"} {
		if !strings.Contains(all, shown) {
			t.Errorf("no %q in:\n%s", shown, all)
		}
	}
	m, _ := State(root, StateCommand{Op: "messages", Device: "fold", Limit: 1})
	if len(m.Rows) != 1 || !m.Cut || m.Rows[0]["item_id"] != "c" {
		t.Fatalf("the newest message, cut: %+v", m)
	}
	if _, err := State(root, StateCommand{Op: "location_request", Device: "fold"}); err == nil || !strings.Contains(err.Error(), "expected a view") {
		t.Fatalf("a table by name: %v", err)
	}
}

func toText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return strconv.Quote(reflect.ValueOf(v).String())
}
