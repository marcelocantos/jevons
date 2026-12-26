// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package luau reads Luau source with the vendored Luau lexer and parser, the
// ones the pad's own VM is built from, so scope and nesting are never guessed.
//
// Go's build cache does not watch the vendored C++ files. After a Luau upgrade
// that needs a rebuild, `go build -a` refreshes it; until then a file that uses
// syntax the older parser lacks fails with a parse error.
package luau

/*
#cgo CXXFLAGS: -std=c++17 -O1 -DNDEBUG -w
#cgo CXXFLAGS: -I${SRCDIR}/../../../vendor/github.com/luau-lang/luau/Ast/include
#cgo CXXFLAGS: -I${SRCDIR}/../../../vendor/github.com/luau-lang/luau/Common/include
#cgo CXXFLAGS: -I${SRCDIR}/../../../vendor/github.com/luau-lang/luau
#include <stdlib.h>
#include "scan.h"
*/
import "C"

import (
	"encoding/binary"
	"errors"
	"strings"
	"unsafe"
)

// Item is a token, or a place where state that outlives a call is made.
type Item struct {
	Text   string
	Line   int
	Column int
	// Opaque marks a string or a piece of an interpolated string.
	Opaque bool
}

// File is what the checker needs to know about one source file.
type File struct {
	// Tokens are the file's, without comments.
	Tokens []Item
	// State is each module-level local or global that is ever given a table,
	// and each assignment of a table to a named field of one.
	State []Item
	// Names holds the module-level locals declared as a string.
	Names map[string]string
	// Receivers marks module aliases and shadowed or alias-initializer tokens.
	Receivers map[[2]int]byte
	// Imports are recognized module loads without a tracked local binding.
	Imports []Item
	// MemberCalls mark invocations through a local bound to a module member.
	// Text holds the module tag, member name and optional first argument span.
	MemberCalls []Item
	// TimerScopes names the enclosing functions of a host timer use.
	TimerScopes map[[2]int]string
}

// Scan reads a file. One the parser rejects is a *ParseError.
func Scan(text string) (File, error) {
	file := File{Names: map[string]string{}, Receivers: map[[2]int]byte{}, TimerScopes: map[[2]int]string{}}
	source := C.CString(text)
	defer C.free(unsafe.Pointer(source))
	var size C.size_t
	out := C.sqlpipecheck_scan(source, C.size_t(len(text)), &size)
	defer C.free(unsafe.Pointer(out))
	data := unsafe.Slice((*byte)(unsafe.Pointer(out)), int(size))
	for len(data) > 0 {
		tag := data[0]
		line := int(binary.NativeEndian.Uint32(data[1:]))
		column := int(binary.NativeEndian.Uint32(data[5:]))
		end := 13 + int(binary.NativeEndian.Uint32(data[9:]))
		item := Item{Text: string(data[13:end]), Line: line, Column: column, Opaque: tag == 's'}
		data = data[end:]
		switch tag {
		case 'e':
			return file, &ParseError{line, errors.New(item.Text)}
		case 'x', 'h', 'f', 'q':
			file.Receivers[[2]int{line, column}] = tag
		case 'r':
			file.Imports = append(file.Imports, item)
		case 'a':
			file.MemberCalls = append(file.MemberCalls, item)
		case 'c':
			file.TimerScopes[[2]int{line, column}] = item.Text
		case 'm':
			file.State = append(file.State, item)
		case 'n':
			name, value, _ := strings.Cut(item.Text, "\x00")
			file.Names[name] = value
		default:
			file.Tokens = append(file.Tokens, item)
		}
	}
	return file, nil
}

type ParseError struct {
	Line int
	Err  error
}

func (e *ParseError) Error() string { return e.Err.Error() }
