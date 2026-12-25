// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A field the pad reads that no service code writes is permanently empty, and
// nothing says so: topic logos, Markdown paths opening in Vellum and the focus
// bulb were all lost that way when topics moved here from Otherapp. This
// derives both sides from the source. The pad's side is every row.X, raw.X and
// source.X its topic readers use; the service's side is the columns of
// chat.sql, what writeFeedRows puts in each, and the keys the service's own
// code sets. Topic fields only: the message, settings and card tables that
// other pad modules read are not checked here.

// padFieldReaders are the functions of topics.luau that read the rows.
var padFieldReaders = []string{"feed_rows", "read_feed", "read_replica", "make_topic"}

// padFieldsWithoutServiceWriter are the fields no service code sets, each with
// why it is still right to read it. A field the Overseer writes on the topic
// in topics.json (the record call passes any field through) belongs here.
var padFieldsWithoutServiceWriter = map[string]string{
	"repo":           "the Overseer writes it in topics.json",
	"needs_presence": "the Overseer writes it in topics.json",
	"symbol":         "optional emoji the Overseer may write in topics.json",
	"push_key":       "optional, the Overseer may write it in topics.json to choose what re-alerts",
	"needs":          "optional capability gate the Overseer may write in topics.json; Otherapp's daemon also set it for secret cards, which now reach the pad in secret_card",
	"fallback":       "the words for a pad without needs, written with it",
	"secret":         "unused column: secret cards reach the pad in the secret_card table (secrets.luau)",
	"repo_icon":      "optional override of the icon's name; the pad uses repo",
}

// topicFieldKeys are the columns whose value comes from a differently named key.
var topicFieldKeys = map[string]string{
	"icon":          "repo_icon",
	"specialist_id": "specialist", "specialist_title": "specialist", "specialist_model": "specialist",
	"specialist_provider": "specialist", "specialist_binding": "specialist",
}

func TestPadReadsOnlyFieldsTheServiceWrites(t *testing.T) {
	luau, err := os.ReadFile("../padmod/bundle/topics.luau")
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := os.ReadFile("chat.sql")
	if err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	for _, name := range padFieldReaders {
		found := regexp.MustCompile(`(?ms)^local function ` + name + `\(.*?^end$`).Find(luau)
		if found == nil {
			t.Fatalf("topics.luau no longer has %s: name the functions that read the rows", name)
		}
		body.Write(found)
		body.WriteByte('\n')
	}
	code := regexp.MustCompile(`--[^\n]*`).ReplaceAllString(body.String(), "")
	// source.X is a column of topic_source; row.X and raw.X are a topic's.
	reads, sources, derived := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, m := range regexp.MustCompile(`\b(row|raw|source)\.([a-z_]+)\b( *=[^=])?`).FindAllStringSubmatch(code, -1) {
		switch {
		case m[3] != "":
			derived[m[2]] = true
		case m[1] == "source":
			sources[m[2]] = true
		default:
			reads[m[2]] = true
		}
	}
	columns := func(table string) map[string]bool {
		found := regexp.MustCompile(`(?ms)^CREATE TABLE ` + table + ` \(.*?^\);`).Find(ddl)
		out := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^  ([a-z_]+) [A-Z]`).FindAllSubmatch(found, -1) {
			out[string(m[1])] = true
		}
		return out
	}

	keys, fileFields := serviceWrites(t)
	// The source row's columns the service computes itself; the others come
	// from topicFile and need something to fill them.
	computed := []string{"configured", "version", "error", "snooze_options"}
	topic, source := columns("topic"), columns("topic_source")
	for field := range sources {
		if !source[field] {
			t.Errorf("the pad reads source.%s, which topic_source does not carry", field)
		} else if f := strings.ToUpper(field[:1]) + field[1:]; !slices.Contains(computed, field) && !fileFields[f] {
			t.Errorf("the pad reads source.%s, but no service code fills file.%s", field, f)
		}
	}
	used := map[string]bool{}
	for field := range reads {
		if !topic[field] {
			if !derived[field] {
				t.Errorf("the pad reads %q of a topic, which no column of topic carries", field)
			}
			continue
		}
		key := field
		if k := topicFieldKeys[field]; k != "" {
			key = k
		}
		if keys[key] {
			continue
		}
		used[key] = true
		if padFieldsWithoutServiceWriter[key] == "" {
			t.Errorf("the pad reads %q, but no service code writes %q: write it, stop reading it, or list why in padFieldsWithoutServiceWriter", field, key)
		}
	}
	for key, why := range padFieldsWithoutServiceWriter {
		if !used[key] {
			t.Errorf("padFieldsWithoutServiceWriter[%q] (%s) is out of date: the pad no longer reads it, or the service now writes it", key, why)
		}
	}
}

// serviceWrites is every string key the service's own code sets on a map
// (x["k"] = v, or a literal's "k": v) and every topicFile field it assigns.
// Tests and the labs' made-up topics are not writers.
func serviceWrites(t *testing.T) (keys, fileFields map[string]bool) {
	t.Helper()
	keys, fileFields = map[string]bool{}, map[string]bool{}
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	literal := func(e ast.Expr) (string, bool) {
		b, ok := e.(*ast.BasicLit)
		if !ok || b.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(b.Value)
		return s, err == nil
	}
	paths = slices.DeleteFunc(paths, func(p string) bool {
		return strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "lab.go") || strings.HasPrefix(p, "lab")
	})
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					switch lhs := lhs.(type) {
					case *ast.IndexExpr:
						if k, ok := literal(lhs.Index); ok {
							keys[k] = true
						}
					case *ast.SelectorExpr:
						if x, ok := lhs.X.(*ast.Ident); ok && x.Name == "file" {
							fileFields[lhs.Sel.Name] = true
						}
					}
				}
			case *ast.CompositeLit:
				// A record's keys, not those of a set or a lookup table.
				if !recordLiteral(n.Type) {
					return true
				}
				for _, e := range n.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						if k, ok := literal(kv.Key); ok {
							keys[k] = true
						}
					}
				}
			}
			return true
		})
	}
	return keys, fileFields
}

// recordLiteral says a composite literal of this type is a record: a record,
// a map[string]any, or one whose type is elided inside a list of them.
func recordLiteral(t ast.Expr) bool {
	switch t := t.(type) {
	case nil:
		return true
	case *ast.Ident:
		return t.Name == "record"
	case *ast.MapType:
		v, ok := t.Value.(*ast.Ident)
		return ok && v.Name == "any"
	}
	return false
}
