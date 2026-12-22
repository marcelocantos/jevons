// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestOutboundGuardsAreMutated derives the guards on the way to a provider
// from the code. A function whose doc says "Outbound." is on that path.
// Every && and || clause in its conditions is a guard, named by a
// `guard:` comment on its line, or explicitly `not-guard:` with a reason.
// The mutation run fails here when a clause has neither, and when a named
// guard has no entry in scripts/context_mutations.py. A list written from
// memory cannot miss a condition that is in the code.
func TestOutboundGuardsAreMutated(t *testing.T) {
	files := []string{
		"recognition.go",
		"server.go",
		"messages.go",
		"recognition_learning.go",
		"../voice/brief.go",
		"../voice/soniox.go",
	}
	var guards []string
	seen := map[string]string{}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		// Also include marked projections outside whole outbound functions,
		// such as the attachment flag on a conversation row.
		for _, group := range file.Comments {
			for _, match := range guardName.FindAllStringSubmatch(group.Text(), -1) {
				guards = append(guards, match[1])
			}
		}
		lines := strings.Split(string(src), "\n")
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Doc == nil || !strings.Contains(fn.Doc.Text(), "Outbound.") {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				var cond ast.Expr
				switch x := n.(type) {
				case *ast.IfStmt:
					cond = x.Cond
				case *ast.ForStmt:
					cond = x.Cond
				case *ast.ReturnStmt:
					for _, r := range x.Results {
						if decision(r) {
							guards = append(guards, checkCond(t, fset, lines, path, r, seen)...)
						}
					}
					return true
				default:
					return true
				}
				if cond != nil {
					guards = append(guards, checkCond(t, fset, lines, path, cond, seen)...)
				}
				return true
			})
		}
	}
	text, err := os.ReadFile("../../scripts/context_mutations.py")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, m := range regexp.MustCompile(`\("([a-z0-9-]+)"`).FindAllStringSubmatch(string(text), -1) {
		names[m[1]] = true
	}
	for _, name := range guards {
		if !names[name] {
			t.Errorf("guard %s has no mutation", name)
		}
	}
	if len(guards) == 0 {
		t.Fatal("no outbound guards were derived")
	}
}

func decision(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BinaryExpr:
		switch x.Op {
		case token.LAND, token.LOR, token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
			return true
		default:
			return false
		}
	case *ast.UnaryExpr:
		return x.Op == token.NOT
	case *ast.ParenExpr:
		return decision(x.X)
	default:
		return false
	}
}

func checkCond(t *testing.T, fset *token.FileSet, lines []string, path string, cond ast.Expr, seen map[string]string) []string {
	t.Helper()
	byLine := map[int]int{}
	var order []int
	for _, clause := range clauses(cond) {
		line := fset.Position(clause.Pos()).Line
		if _, ok := byLine[line]; !ok {
			order = append(order, line)
		}
		byLine[line]++
	}
	var got []string
	for _, line := range order {
		guards, exempt := notes(lines, line)
		if exempt && len(guards) == 0 {
			continue
		}
		if len(guards) != byLine[line] {
			t.Errorf("%s:%d: %d conditions, notes %q", path, line, byLine[line], notesText(lines, line))
			continue
		}
		for _, name := range guards {
			if where, ok := seen[name]; ok {
				t.Errorf("guard %s is on %s:%d and %s", name, path, line, where)
			}
			seen[name] = path + ":" + strconv.Itoa(line)
			got = append(got, name)
		}
	}
	return got
}

func clauses(e ast.Expr) []ast.Expr {
	if p, ok := e.(*ast.ParenExpr); ok {
		return clauses(p.X)
	}
	if b, ok := e.(*ast.BinaryExpr); ok && (b.Op == token.LAND || b.Op == token.LOR) {
		return append(clauses(b.X), clauses(b.Y)...)
	}
	return []ast.Expr{e}
}

var (
	guardName = regexp.MustCompile(`guard:([a-z0-9-]+)`)
	notGuard  = regexp.MustCompile(`not-guard:\s+\S`)
)

func notes(lines []string, line int) (guards []string, exempt bool) {
	text := notesText(lines, line)
	for _, m := range guardName.FindAllStringSubmatch(text, -1) {
		guards = append(guards, m[1])
	}
	return guards, notGuard.MatchString(text)
}

func notesText(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	text := commentOf(lines[line-1])
	if line >= 2 && strings.HasPrefix(strings.TrimSpace(lines[line-2]), "//") {
		text = commentOf(lines[line-2]) + " " + text
	}
	return text
}

func commentOf(line string) string {
	if i := strings.Index(line, "//"); i >= 0 {
		return line[i:]
	}
	return ""
}
