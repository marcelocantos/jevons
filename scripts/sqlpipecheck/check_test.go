// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestGoReviewSeeds(t *testing.T) {
	fset := token.NewFileSet()
	// The compiled standard library, listed once: type-checking it from source took 30 s.
	exports := map[string]string{}
	list, err := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}} {{.Export}}",
		"database/sql", "io/fs", "net/http", "os", "os/exec", "sync", "syscall").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(list), "\n") {
		name, file, _ := strings.Cut(line, " ")
		exports[name] = file
	}
	load := importer.ForCompiler(fset, "gc", func(name string) (io.ReadCloser, error) { return os.Open(exports[name]) })
	tests := []struct {
		name, file, code, kind string
	}{
		{"credential map update", credentialFile, `func reply() { resp := map[string]any{}; resp["settings"] = 1 }`, "credential-value"},
		{"mixed helper reply", "internal/service/helper.go", `type record map[string]any; func reply() record { return record{"grant": 1, "settings": 2} }`, "credential-value"},
		{"new credential reply struct", credentialFile, `type newReply struct { Grant string; Settings int }`, "credential-field"},
		{"package map", "newpkg/cache.go", `var cache = map[string]int{}`, "state-field"},
		{"named map", "internal/voice/cache.go", `type cache map[string]int; type Holder struct { cache cache }`, "state-field"},
		{"pointer to map", "internal/service/cache.go", `type Holder struct { cache *map[string]int }`, "state-field"},
		{"synchronized map", "internal/cmd/seed/cache.go", `import "sync"; type Holder struct { cache sync.Map }`, "state-field"},
		{"slice field", "internal/service/cache.go", `type Holder struct { cache []int }`, "state-field"},
		{"local type with state", "internal/service/cache.go", `func run() { type Holder struct { cache map[string]int } }`, "state-field"},
		{"function-local scratch map", "internal/service/cache.go", `func run() { out := map[string]int{}; _ = out }`, ""},
		{"tagged JSON reply map", "internal/service/http.go", "type response struct { Values map[string]int `json:\"values\"` }", ""},
		{"JSON tag that hides a field", "internal/service/cache.go", "type Holder struct { Cache map[string]int `json:\"-\"` }", "state-field"},
		{"JSON tag on an unexported field", "internal/service/cache.go", "type Holder struct { cache map[string]int `json:\"cache\"` }", "state-field"},
		{"JSON tag beside untagged state", "internal/service/cache.go", "import \"sync\"; type Holder struct { mu sync.Mutex; Cache map[string]int `json:\"cache\"` }", "state-field"},
		{"JSON tag without a name", "internal/service/http.go", "type response struct { Values []int `json:\",omitempty\"` }", ""},
		{"Go SQL table", "internal/service/sql.go", `const query = "CREATE TABLE pad_request (id INTEGER, payload TEXT)"`, "schema-table"},
		{"pipe not equals", "internal/service/http.go", `import "net/http"; func pipe(r *http.Request) bool { kind := r.PathValue("kind"); return kind != "sync" && kind != "rpc2" }`, "pipe-kind"},
		{"pipe inline", "internal/service/http.go", `import "net/http"; func pipe(r *http.Request) bool { return r.PathValue("kind") == "rpc2" }`, "pipe-kind"},
		{"pipe reversed", "internal/service/http.go", `import "net/http"; func pipe(r *http.Request) bool { mode := r.PathValue("kind"); return "rpc2" == mode }`, "pipe-kind"},
		{"pipe through helper", "internal/service/http.go", `import "net/http"; func pipe(r *http.Request) bool { return dispatch(r.PathValue("kind")) }; func dispatch(mode string) bool { switch mode { case "rpc2": return true }; return false }`, "pipe-kind"},
		{"route method value", "internal/service/http.go", `import "net/http"; func register(s *http.ServeMux) { h := s.HandleFunc; h("/v1/new", nil) }`, "route"},
		{"route path comparison", "internal/service/http.go", `import "net/http"; func serve(r *http.Request) bool { return r.URL.Path == "/v1/new" }`, "dispatch"},
		{"route outside v1", "internal/service/http.go", `import "net/http"; func serve(r *http.Request) bool { return r.URL.Path == "/new" }`, "dispatch"},
		{"file function value", "newpkg/io.go", `import system "os"; func seed() { w := system.WriteFile; _ = w }`, "file"},
		{"dot import", "newpkg/io.go", `import . "os"; var _ = WriteFile`, "file"},
		{"root method value", "internal/service/files.go", `import "os"; func seed(root *os.Root) { _ = root.WriteFile }`, "file"},
		{"truncate", "internal/service/files.go", `import "os"; var _ = os.Truncate`, "file"},
		{"hard link", "internal/service/files.go", `import "os"; var _ = os.Link`, "file"},
		{"symbolic link", "internal/service/files.go", `import "os"; var _ = os.Symlink`, "file"},
		{"filesystem read", "internal/service/files.go", `import ("io/fs"; "os"); func seed() { _, _ = fs.ReadFile(os.DirFS("somewhere"), "data") }`, "file"},
		{"SQLite command", "internal/service/files.go", `import "os/exec"; func seed() { _ = exec.Command("sqlite3", "fixture.db") }`, "command"},
		{"SQL import alias", "internal/service/files.go", `import db "database/sql"; var _ = db.Open`, "database"},
		{"HTTP listener", "internal/service/http.go", `import "net/http"; var _ = http.ListenAndServe`, "messaging"},
		{"listen config", "internal/service/http.go", `import "net"; var _ = (&net.ListenConfig{}).Listen`, "messaging"},
		{"syscall environment", "internal/service/env.go", `import "syscall"; var _ = syscall.Getenv`, "settings"},
		{"read-only Stat", "internal/service/files.go", `import "os"; func seed() { p := "fixture"; _, _ = os.Stat(p) }`, ""},
		{"shadowed package name", "internal/service/files.go", `func seed() { os := struct{WriteFile int}{}; _ = os.WriteFile }`, ""},
		{"plain sync kind", "internal/service/http.go", `import "net/http"; func pipe(r *http.Request) bool { return r.PathValue("kind") == "sync" }`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := parser.ParseFile(fset, tc.file, "package fixture\n"+tc.code, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			info := &types.Info{
				Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{},
				Types: map[ast.Expr]types.TypeAndValue{},
			}
			trees := []*ast.File{tree}
			cfg := types.Config{Importer: load}
			if _, err := cfg.Check("fixture", fset, trees, info); err != nil {
				t.Fatal(err)
			}
			found := inventory{}
			inspectGo(found, fset, tc.file, tree, info, pipeKinds(trees, info), nil)
			assertKind(t, found, tc.kind)
		})
	}
}

func assertKind(t *testing.T, found inventory, want string) {
	t.Helper()
	if want == "" && len(found) == 0 {
		return
	}
	for key := range found {
		if strings.Split(key, "\t")[1] == want {
			return
		}
	}
	t.Fatalf("wanted %q, got %v", want, found.entries())
}

func TestLuaModuleBindings(t *testing.T) {
	tests := []struct {
		name, code string
		want       []string
	}{
		{"protected facts", `local ok, f = pcall(require, "facts"); if ok then f.set_setting("x", 1) end`,
			[]string{`settings: facts . set_setting ("x")`}},
		{"protected exchange", `local ok, ex = pcall(require, "exchange"); if ok then ex.request({}) end`,
			[]string{`messaging: exchange . request ({ })`}},
		{"two writes", `local f = require("facts"); f.set_setting("x",1); f.set_setting("y",2)`,
			[]string{`settings: facts . set_setting ("x")`, `settings: facts . set_setting ("y")`}},
		{"protected host", `local ok, h = pcall(require, "host"); if ok then h.open(url) end`,
			[]string{"effect: host . open"}},
		{"scope and alias chain", `local ex = require("exchange"); local function other(ex) ex.request({}) end; local send = ex; send.request({})`,
			[]string{`messaging: exchange . request ({ })`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			found := inventory{}
			if err := inspectNative(found, "new.luau", tc.code, nil); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, entry := range found.entries() {
				parts := strings.Split(entry, "\t")
				got = append(got, parts[1]+": "+parts[4])
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNativeReviewSeeds(t *testing.T) {
	tests := []struct {
		name, file, code, kind string
	}{
		{"host alias", "new.luau", `local h = host; h.set_pref("x", true)`, "file"},
		{"host alias effect", "new.luau", `local h: any = host; pcall(h.open, url)`, "effect"},
		{"host direct effect", "new.luau", `host.open(url, done)`, "effect"},
		{"new host operation", "new.luau", `local h = host; h.new_side_channel(payload)`, "bridge"},
		{"shadowed host", "new.luau", `local function wrap(h) h.open(url) end`, ""},
		{"shadowed facts", "new.luau", `local function explain() local facts = {}; facts.place = 1; return facts end`, ""},
		{"pcall returns facts", "new.luau", `local ok, facts = pcall(require, "facts"); if ok then facts.set_setting("x", 1) end`, "settings"},
		{"facts parameter", "new.luau", `local function save(facts) facts.set_setting("x", 1) end`, "settings"},
		{"host parameter", "new.luau", `local function save(host) host.set_pref("x", 1) end`, "file"},
		{"reassigned facts", "new.luau", `local function save() local facts = {}; facts = provider(); facts.set_setting("x", 1) end`, "settings"},
		{"local table named host", "new.luau", `local function save() local host = {}; host.set_pref("x", 1) end`, ""},
		{"indexed host", "new.luau", `host["set_pref"]("x", 1)`, "bridge"},
		{"exchange alias", "new.luau", `local ex = require("exchange"); ex.request({})`, "messaging"},
		{"facts receiver alias", "new.luau", `local f = facts; f.set_setting("x", 1)`, "settings"},
		{"facts method value", "new.luau", `local set = facts.set_setting`, "bridge"},
		{"undeclared setting", "new.luau", `facts.setting("unknown")`, "settings"},
		{"declared setting", "new.luau", `local name = "theme"; facts.setting(name)`, ""},
		{"inline setting expression", "new.luau", `facts.setting("theme" .. suffix)`, "settings"},
		{"credential in Luau", "new.luau", `host.credential("dictation")`, "credential-reference"},
		{"module record", "new.luau", `local c = { a = 1 }`, "state-field"},
		{"annotated module table", "new.luau", `local c: T = {}`, "state-field"},
		{"module field", "new.luau", `M.cache = {}`, "state-field"},
		{"scratch table", "new.luau", `local function run() local out = {} return out end`, ""},
		{"after an if expression in a table", "new.luau", "local function f()\n\treturn { if a then b else c }\nend\nlocal x = {}", "state-field"},
		{"after an if expression in a concatenation", "new.luau", "local function f()\n\treturn \"x\" .. if a then b else c\nend\nlocal x = {}", "state-field"},
		{"table in a nested function after an if expression", "new.luau", "local function f()\n\tg(1 + if a then b else c)\nend\nlocal function h()\n\tlocal out = {}\n\treturn #out\nend", ""},
		{"assigned after its declaration", "new.luau", "local c\nc = {}", "state-field"},
		{"assigned inside a function", "new.luau", "local c\nlocal function f()\n\tc = {}\nend", "state-field"},
		{"shadowed inside a function", "new.luau", "local c = 1\nlocal function f()\n\tlocal c\n\tc = {}\n\treturn c\nend", ""},
		{"table.create", "new.luau", `local c = table.create(4)`, "state-field"},
		{"setmetatable", "new.luau", `local c = setmetatable({}, { __mode = "k" })`, "state-field"},
		{"several at once", "new.luau", `local n, c = 1, {}`, "state-field"},
		{"several at once, a scalar", "new.luau", `local n, c = 1, 2`, ""},
		{"cast table", "new.luau", `local c = ({} :: any)`, "state-field"},
		{"either of two tables", "new.luau", `local c = if wide then {} else nil`, "state-field"},
		{"default table", "new.luau", `local c = kept or {}`, "state-field"},
		{"table a local function makes", "new.luau", "local function make()\n\treturn {}\nend\nlocal c = make()", "state-field"},
		{"table made in place", "new.luau", `local c = (function() return {} end)()`, "state-field"},
		{"value a local function returns", "new.luau", "local function count()\n\tlocal out = {}\n\treturn #out\nend\nlocal c = count()", ""},
		{"const table", "new.luau", `const c = {}`, "state-field"},
		{"global table", "new.luau", `cache = {}`, "state-field"},
		{"global table from a function", "new.luau", "local function f()\n\tcache = {}\nend", "state-field"},
		{"module field by string", "new.luau", `local M = require("m") M["c"] = {}`, "state-field"},
		{"module field from a function", "new.luau", "local M = require(\"m\")\nfunction M.f()\n\tM.c = {}\nend", "state-field"},
		{"module field by rawset", "new.luau", `local M = require("m") rawset(M, "c", {})`, "state-field"},
		{"field of a function's table", "new.luau", "local function f(out)\n\tout.c = {}\nend", ""},
		{"host inside an interpolated string", "new.luau", "local x = `a {host.credential(\"x\")} b`", "credential-reference"},
		{"Luau DDL", "internal/webpad/luau/new.luau", `local sql = [[CREATE TABLE pad_rpc (id INTEGER, payload BLOB)]]`, "schema-table"},
		{"Java default preferences", "New.java", `PreferenceManager.getDefaultSharedPreferences(ctx)`, "file"},
		{"Java output", "New.java", `ctx.openFileOutput("fixture", x)`, "file"},
		{"Java writer", "New.java", `var out = new FileWriter(file);`, "file"},
		{"Java SQLite", "New.java", `SQLiteDatabase db = open();`, "database"},
		{"Java private map", "New.java", `class New { private final Map<String, Object> cache = new HashMap<>(); }`, "state-field"},
		{"Java local map", "New.java", `class New { void f() { Map<String, Object> out = new HashMap<>(); } }`, ""},
		{"Java websocket", "New.java", `x.newWebSocket(request, receiver)`, "messaging"},
		{"Java socket", "New.java", `var conn = new Socket(addr, port);`, "messaging"},
		{"OkHttp call", "New.java", `http.newCall(request).execute();`, "messaging"},
		{"Java URL stream", "New.java", `var in = new URL(address).openStream();`, "messaging"},
		{"Java socket channel", "New.java", `var ch = SocketChannel.open(address);`, "messaging"},
		{"Java print writer", "New.java", `var out = new PrintWriter(file);`, "file"},
		{"Java print stream", "New.java", `var out = new PrintStream("name");`, "file"},
		{"Java writer into memory", "New.java", `StringWriter text = new StringWriter(); e.printStackTrace(new PrintWriter(text));`, ""},
		{"Java file channel", "New.java", `var ch = FileChannel.open(path);`, "file"},
		{"Java resolver stream", "New.java", `var out = resolver.openOutputStream(uri);`, "file"},
		{"Java resolver query", "New.java", `ContentResolver resolver = c.getContentResolver(); resolver.query(uri, cols, null, null, null);`, "file"},
		{"Java resolver insert", "New.java", `resolver.insert(collection, entry);`, "file"},
		{"Java resolver update", "New.java", `void f(ContentResolver cr) { cr.update(row, whole, null, null); }`, "file"},
		{"Java resolver delete", "New.java", `ContentResolver r = ctx.getContentResolver(); r.delete(row, null, null);`, "file"},
		{"Java chained resolver query", "New.java", `var c = ctx.getContentResolver().query(uri, cols, null, null, null);`, "file"},
		{"Java resolver under another name", "New.java", `var cr = ctx.getContentResolver(); cr.query(uri);`, "file"},
		{"Kotlin resolver property", "New.kt", `context.contentResolver.delete(uri, null, null)`, "file"},
		{"Kotlin safe resolver call", "New.kt", `val cr = context?.contentResolver; cr?.query(uri, null, null, null, null)`, "file"},
		{"Java map update", "New.java", `void f(State s) { s.query(1); s.insert(2); s.update(3); s.delete(4); }`, ""},
		{"Java file rename", "New.java", `next.renameTo(file);`, "file"},
		{"Java file delete", "New.java", `file.delete();`, "file"},
		{"Kotlin file text", "New.kt", `File(dir, "x").writeText(body)`, "file"},
		{"ObjC file read", "new.mm", `NSData *d = [NSData dataWithContentsOfFile:path];`, "file"},
		{"ObjC file write", "new.mm", `[data writeToFile:path atomically:YES];`, "file"},
		{"ObjC request", "new.mm", `[session dataTaskWithRequest:request];`, "messaging"},
		{"C++ open", "new.cpp", `int fd = open(path, O_RDWR);`, "file"},
		{"C++ method named open", "new.cpp", `door->open(1); door.open(2);`, ""},
		{"Kotlin aliased preferences", "New.kt", `import android.content.SharedPreferences as Prefs`, "file"},
		{"C++ file", "new.cpp", `auto open = &fopen;`, "file"},
		{"C++ socket", "new.cpp", `auto dial = &::connect;`, "messaging"},
		{"ObjC++ preference", "new.mm", `[NSUserDefaults standardUserDefaults];`, "file"},
		{"relay file import alias", "relay/serve.mjs", `import { writeFile as save } from "node:fs/promises";`, "file"},
		{"relay network alias", "relay/worker.js", `const upstream = fetch;`, "messaging"},
		{"relay instance map", "relay/relay.js", `export class Shares { active = new Map(); }`, "state-field"},
		{"relay map after a regular expression", "relay/relay.js", `const re = /["{]/g; export class Shares { active = new Map(); }`, "state-field"},
		{"browser beacon", "internal/webpad/app/other.ts", `navigator.sendBeacon("/v1/x", body);`, "messaging"},
		{"relay local map", "relay/relay.js", `export function reply() { const out = new Map(); return out; }`, ""},
		{"browser persistent storage", "internal/webpad/app/other.ts", `const cache = window.localStorage;`, "file"},
		{"Python SQLite alias", "internal/other/task.py", `import sqlite3 as db`, "database"},
		{"Swift app storage", "new.swift", `@AppStorage("theme") var theme: String`, "file"},
		{"Swift file handle", "new.swift", `let f = try FileHandle(forWritingTo: url); try f.write(contentsOf: data)`, "file"},
		{"Swift createFile", "new.swift", `manager.createFile(atPath: path, contents: data)`, "file"},
		{"Swift network session", "new.swift", `let (body, _) = try await session.data(for: request)`, "messaging"},
		{"Swift session method value", "new.swift", `let client = URLSession.shared; let read = client.data`, "messaging"},
		{"Swift session bytes", "new.swift", `let (bytes, reply) = try await session.bytes(for: request)`, "messaging"},
		{"Swift session bytes from a URL", "new.swift", `let (bytes, reply) = try await session.bytes(from: url)`, "messaging"},
		{"Swift data from a URL", "new.swift", `let (body, _) = try await session.data(from: url)`, "messaging"},
		{"Swift bytes method value", "new.swift", `let client = URLSession.shared; let read = client.bytes`, "messaging"},
		{"Swift write to a path", "new.swift", `try text.write(toFile: path, atomically: true, encoding: .utf8)`, "file"},
		{"Swift output stream", "new.swift", `let out = OutputStream(toFileAtPath: path, append: true)`, "file"},
		{"Swift output stream to a URL", "new.swift", `let out = OutputStream(url: url, append: true)`, "file"},
		{"Swift output stream to memory", "new.swift", `let out = OutputStream(toMemory: ())`, ""},
		{"Swift read from a path", "new.swift", `let text = try String(contentsOfFile: path, encoding: .utf8)`, "file"},
		{"Swift local dictionary in a class function", "new.swift", `final class New { class func f() { let tmp: [String: Int] = [:] } }`, ""},
		{"Swift unrelated local dictionary", "new.swift", `final class New { func f() { let tmp: [String: Int] = [:] } }`, ""},
		{"Java callback accept", "New.java", `handler.accept(value);`, ""},
		{"Swift provider audio", "ios/Jevons/Device/DirectVoice.swift", `let ws = task.webSocketTask(with: grant.request(url))`, "messaging"},
		{"other Swift websocket", "ios/Jevons/Device/DirectVoice.swift", `let ws = task.webSocketTask(with: request)`, "messaging"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			found := inventory{}
			if err := inspectNative(found, tc.file, tc.code, map[string]bool{"theme": true}); err != nil {
				t.Fatal(err)
			}
			assertKind(t, found, tc.kind)
		})
	}
}

func TestSettingSubscriptionSeeds(t *testing.T) {
	const facts = `
		local function watch_settings()
			M.watch("SELECT name, value FROM setting", function(rows: { any })
				settings = decoded(rows)
			end)
		end
		watch_settings()
		settings = decoded(rows)
	`
	for _, tc := range []struct{ name, remove string }{
		{"intact", ""},
		{"missing refresh", "settings = decoded(rows)"},
		{"missing boot subscription", "\n\t\twatch_settings()"},
		{"different rows", "decoded(rows)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := facts
			if tc.remove != "" {
				content = strings.Replace(facts, tc.remove, "", 1)
			}
			_, err := settingsCatalogue(`local decl = { name = "theme", scope = "device" }`, content)
			if (err == nil) != (tc.remove == "") {
				t.Fatalf("unexpected watcher result: %v", err)
			}
		})
	}
}

func TestSQLReviewSeeds(t *testing.T) {
	for _, table := range []string{"pad_rpc", "pad_request", "opaque_work"} {
		t.Run(table, func(t *testing.T) {
			found := inventory{}
			inspectSQL(found, "internal/service/chat.sql", "CREATE TABLE "+table+" (id INTEGER, payload BLOB)", 1)
			assertKind(t, found, "schema-table")
		})
	}
	found := inventory{}
	inspectSQL(found, "internal/service/chat.sql", "CREATE TABLE reading (id INTEGER, temperature REAL)", 1)
	assertKind(t, found, "")
}

// A file the scanner cannot follow must stop the check, never count as clean.
func TestUnreadableSourceFails(t *testing.T) {
	for _, tc := range []struct{ file, code, want string }{
		{"new.luau", "local a = 1\nlocal function f(\nlocal b = {}", "new.luau:3: cannot parse"},
		{"new.luau", "if a then\nlocal b = {}", "new.luau:2: cannot parse"},
		{"new.luau", "local a = 'x", "new.luau:1: cannot parse"},
		{"new.swift", "class New {\nlet a = 1", "new.swift:1: this brace never closes"},
		{"new.js", "const a = 1;\n}", "new.js:2: closes a brace that is not open"},
		{"New.java", "var a = 1;\nvar b = \"x;\n", "New.java:2: unmatched \""},
	} {
		err := inspectNative(inventory{}, tc.file, tc.code, nil)
		if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%s: wanted %q, got %v", tc.code, tc.want, err)
		}
	}
}

// The scanner once lost its place in 10 of the product's own Luau files, and
// counted no module state after that point. A table added at the end of any of
// them must be seen.
func TestEveryLuauFileIsReadToItsEnd(t *testing.T) {
	t.Chdir("../..")
	files, err := sourceFiles()
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, file := range files {
		if !sourceFile(file) || !strings.HasSuffix(file, ".luau") {
			continue
		}
		data, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		// A module ends with its return, which nothing may follow.
		text := string(data)
		end := strings.LastIndex(text, "\nreturn ")
		if end < 0 {
			end = len(text)
		}
		found := inventory{}
		if err := inspectNative(found, file, text[:end]+"\nlocal zzprobe = {}"+text[end:], nil); err != nil {
			t.Error(err)
		} else if !slices.ContainsFunc(found.entries(), func(entry string) bool { return strings.Contains(entry, "local zzprobe") }) {
			t.Errorf("%s: a new module table is not seen", file)
		}
		read++
	}
	if read < 80 {
		t.Fatalf("read only %d Luau files", read)
	}
}

func TestLocations(t *testing.T) {
	found := inventory{}
	found.add("T1590", "file", "new.luau", "-", "host . pref", 100)
	before := []byte(strings.Join(found.entries(), "\n"))
	found.add("T1590", "file", "new.luau", "-", "host . pref", 20)
	found.add("T1590", "file", "new.luau", "-", "host . pref", 4)
	expected, err := baseline(before)
	if err != nil {
		t.Fatal(err)
	}
	diffs := found.differences(expected)
	if len(diffs) != 1 || !strings.Contains(diffs[0], "new.luau:4, new.luau:20, new.luau:100") {
		t.Fatal(diffs)
	}
}

// site gives the baseline line of a file call; two sites alike differ only in
// their occurrence.
func baselineSite(function, detail string) string {
	return "T1600\tfile\tinternal/service/a.go\t" + function + "\t" + detail
}

func tsv(sites ...string) []byte {
	seen := map[string]int{}
	var lines []string
	for _, line := range sites {
		seen[line]++
		lines = append(lines, line+"\t"+strconv.Itoa(seen[line]))
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func TestBaselineChanges(t *testing.T) {
	a, b, c, d := baselineSite("one", "os.Open(p)"), baselineSite("two", "os.Open(p)"), baselineSite("two", "os.Open(q)"), baselineSite("four", "os.Remove(q)")
	for _, tc := range []struct {
		name    string
		steps   [][]byte
		changes []change
		want    string // "" accepts
	}{
		{"unchanged", [][]byte{tsv(a, b), tsv(a, b)}, nil, ""},
		{"shrinks", [][]byte{tsv(a, b), tsv(a)}, nil, ""},
		{"grows", [][]byte{tsv(a), tsv(a, d)}, nil, "grew in step 1"},
		{"grows at a spelling already there", [][]byte{tsv(a), tsv(a, a)}, nil, "grew in step 1"},
		{"a later step does not hide growth", [][]byte{tsv(a), tsv(a, d), append([]byte("# header\n"), tsv(a, d)...)}, nil, "grew in step 1"},
		{"growth taken back", [][]byte{tsv(a), tsv(a, d), tsv(a)}, nil, ""},
		{"a removed site returns", [][]byte{tsv(a, b), tsv(a), tsv(a, b)}, nil, "grew in step 2"},
		{"rename without an entry", [][]byte{tsv(a), tsv(b)}, nil, "grew in step 1"},
		{"rename", [][]byte{tsv(a), tsv(b)}, []change{{a, b, "moved"}}, ""},
		{"rename that keeps the old line", [][]byte{tsv(a), tsv(a, b)}, []change{{a, b, "moved"}}, "grew in step 1"},
		{"rename uses one lost line", [][]byte{tsv(a, a), tsv(b, b)}, []change{{a, b, "moved"}}, "grew in step 1"},
		{"two renames use two", [][]byte{tsv(a, a), tsv(b, b)}, []change{{a, b, "moved"}, {a, b, "moved"}}, ""},
		{"one lost line does not pay for two", [][]byte{tsv(a, d), tsv(b, c, d)}, []change{{a, b, "moved"}, {a, c, "moved"}}, "grew in step 1"},
		{"renamed twice", [][]byte{tsv(a), tsv(b), tsv(c)}, []change{{a, b, "moved"}, {b, c, "reworded"}}, ""},
		{"renamed twice, landed once", [][]byte{tsv(a), tsv(c)}, []change{{a, b, "moved"}, {b, c, "reworded"}}, ""},
		{"renamed and back", [][]byte{tsv(a), tsv(b), tsv(a)}, []change{{a, b, "moved"}, {b, a, "moved back"}}, ""},
		{"renamed in a circle from nothing", [][]byte{tsv(d), tsv(a, d)}, []change{{a, b, "moved"}, {b, a, "moved back"}}, "grew in step 1"},
		{"admission", [][]byte{tsv(a), tsv(a, d)}, []change{{"", d, "why"}}, ""},
		{"admission of one, not two", [][]byte{tsv(a), tsv(a, d, d)}, []change{{"", d, "why"}}, "grew in step 1"},
		{"admission works once", [][]byte{tsv(a), tsv(a, d), tsv(a), tsv(a, d)}, []change{{"", d, "why"}}, "grew in step 3"},
		// A site that was admitted, went and came back needs one new entry.
		{"admitted site restored", [][]byte{tsv(a), tsv(a, d), tsv(a), tsv(a, d)}, []change{{"", d, "why"}, {"", d, "restored"}}, ""},
		{"restored twice needs three", [][]byte{tsv(a), tsv(a, d), tsv(a), tsv(a, d), tsv(a), tsv(a, d)}, []change{{"", d, "why"}, {"", d, "restored"}, {"", d, "again"}}, ""},
		{"restored twice, two entries", [][]byte{tsv(a), tsv(a, d), tsv(a), tsv(a, d), tsv(a), tsv(a, d)}, []change{{"", d, "why"}, {"", d, "restored"}}, "grew in step 5"},
		{"restored and gone again", [][]byte{tsv(a), tsv(a, d), tsv(a), tsv(a, d), tsv(a)}, []change{{"", d, "why"}}, "delete the entry"},
		{"one of two restored", [][]byte{tsv(a), tsv(a, d, d), tsv(a, d), tsv(a, d, d)}, []change{{"", d, "why"}, {"", d, "why"}, {"", d, "restored"}}, ""},
		{"a spare entry without a return", [][]byte{tsv(a), tsv(a, d, d), tsv(a, d)}, []change{{"", d, "why"}, {"", d, "why"}}, "delete the entry"},
		{"rename, revert, revert the revert", [][]byte{tsv(a), tsv(b), tsv(a), tsv(b)}, []change{{a, b, "moved"}, {"", b, "restored"}}, ""},
		{"rename reverted", [][]byte{tsv(a), tsv(b), tsv(a)}, []change{{"", a, "restored"}}, ""},
		{"admission without a reason", [][]byte{tsv(a), tsv(a, d)}, []change{{"", d, " "}}, "needs a reason"},
		{"admission of a site that is gone", [][]byte{tsv(a), tsv(a)}, []change{{"", d, "why"}}, "delete the entry"},
		{"admission with an occurrence", [][]byte{tsv(a), tsv(a, d)}, []change{{"", d + "\t1", "why"}}, "without its occurrence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var steps []revision
			for i, data := range tc.steps {
				steps = append(steps, revision{"step " + strconv.Itoa(i), data})
			}
			err := validateChanges(steps, nil, tc.changes, nil)
			if err == nil {
				err = checkGrowth(steps, tc.changes)
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("wanted %q, got %v", tc.want, err)
			}
		})
	}
}

// The message offers the entry to paste, with the line the site came from.
func TestGrowthMessageOffersTheRename(t *testing.T) {
	a, b, other := baselineSite("writePicture", "os.Rename(p)"), baselineSite("storePicture", "os.Rename(p)"), baselineSite("writePicture", "os.Open(p)")
	err := checkGrowth([]revision{{"census", tsv(a, other)}, {"this checkout", tsv(b, other)}}, nil)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("{%q,\n        %q,\n        \"\"},", a, b)) {
		t.Fatal(err)
	}
}

func TestStaleMessageNamesTheFile(t *testing.T) {
	a, d := baselineSite("one", "os.Open(p)"), baselineSite("four", "os.Remove(q)")
	entry := []change{{"", d, "why"}}
	gone := []revision{{"census", tsv(a)}, {"this checkout", tsv(a)}}
	for _, tc := range []struct {
		census, changes, recensus []change
		want                      string
	}{
		{entry, nil, nil, "census.go: delete"},
		{nil, entry, nil, "changes.go: delete"},
		{nil, nil, entry, "ownership_changes.go: delete"},
		{entry, entry, nil, "census.go or changes.go: delete"},
	} {
		if err := validateChanges(gone, tc.census, tc.changes, tc.recensus); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("wanted %q, got %v", tc.want, err)
		}
	}
}

// A line that occurs twice is offered twice at once, not one per run.
func TestGrowthMessageOffersEveryEntry(t *testing.T) {
	a, d := baselineSite("one", "os.Open(p)"), baselineSite("four", "os.Remove(q)")
	for name, steps := range map[string][][]byte{
		"two new":            {tsv(a), tsv(a, d, d)},
		"two returns unpaid": {tsv(a), tsv(a, d), tsv(a), tsv(a, d)},
	} {
		var history []revision
		for i, data := range steps {
			history = append(history, revision{"step " + strconv.Itoa(i), data})
		}
		err := checkGrowth(history, nil)
		entry := fmt.Sprintf("{%q,\n        %q,\n        \"\"},", "", d)
		if err == nil || strings.Count(err.Error(), entry) != 2 {
			t.Errorf("%s: wanted the entry twice, got %v", name, err)
		}
	}
}

// Every baseline-changing commit on jevons/live since the census is replayed,
// and a side branch is judged from its fork.
func TestHistoryOnLive(t *testing.T) {
	t.Chdir(t.TempDir())
	// The owner's Git settings (signing, hooks) have no place in this repository.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) string {
		t.Helper()
		out, err := git(append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.Mkdir("scripts", 0700); err != nil {
		t.Fatal(err)
	}
	commit := func(message string, data []byte) {
		t.Helper()
		if err := os.WriteFile(baselinePath, data, 0600); err != nil {
			t.Fatal(err)
		}
		run("add", baselinePath)
		run("commit", "-qm", message)
	}
	a, b, d := baselineSite("one", "os.Open(p)"), baselineSite("two", "os.Open(p)"), baselineSite("four", "os.Remove(q)")
	run("init", "-q", "-b", "jevons/live")
	commit("before the census", tsv(b))
	commit("census", tsv(a, b))
	census := run("rev-parse", "HEAD:"+baselinePath)
	check := func(current []byte, changes ...change) error {
		t.Helper()
		history, err := revisions(census, current)
		if err != nil {
			t.Fatal(err)
		}
		return checkGrowth(history, changes)
	}

	run("checkout", "-qb", "side")
	commit("growth on a side branch", tsv(a, b, d))
	commit("header", append([]byte("# header\n"), tsv(a, b, d)...))
	if check(tsv(a, b, d)) == nil {
		t.Error("a side branch hid growth behind a later commit")
	}
	if err := check(tsv(a, b, d), change{"", d, "why"}); err != nil {
		t.Error(err)
	}

	run("checkout", "-q", "jevons/live")
	run("merge", "-q", "--no-ff", "-m", "land it", "side")
	grown := run("rev-parse", "HEAD")
	commit("another header", append([]byte("# another\n"), tsv(a, b, d)...))
	if err := check(tsv(a, b, d)); err == nil || !strings.Contains(err.Error(), grown) {
		t.Errorf("wanted growth in merge %s, got %v", grown, err)
	}
	if err := check(tsv(a, b, d), change{"", d, "why"}); err != nil {
		t.Error(err)
	}
	if err := check(tsv(a, b)); err != nil {
		t.Error(err)
	}

	commit("the site goes", tsv(a))
	commit("and returns", tsv(a, b))
	if check(tsv(a, b)) == nil {
		t.Error("a removed site returned to jevons/live")
	}
	if _, err := revisions("no such census", tsv(a)); err == nil {
		t.Error("accepted a history without the census")
	}
}

// A published import has no merge base with jevons/live. Its own growth is
// still caught, and growth on jevons/live is still caught from there.
func TestUnrelatedHistoryReplaysItself(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) string {
		t.Helper()
		out, err := git(append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.Mkdir("scripts", 0700); err != nil {
		t.Fatal(err)
	}
	commit := func(message string, data []byte) {
		t.Helper()
		if err := os.WriteFile(baselinePath, data, 0600); err != nil {
			t.Fatal(err)
		}
		run("add", baselinePath)
		run("commit", "-qm", message)
	}
	a, d := baselineSite("one", "os.Open(p)"), baselineSite("four", "os.Remove(q)")
	run("init", "-q", "-b", "jevons/live")
	commit("live census", tsv(a))
	liveCensus := run("rev-parse", "HEAD:"+baselinePath)

	run("checkout", "--orphan", "public")
	if err := os.MkdirAll("scripts", 0700); err != nil {
		t.Fatal(err)
	}
	commit("public census", tsv(a))
	publicCensus := run("rev-parse", "HEAD:"+baselinePath)
	commit("public grows", tsv(a, d))
	history, err := revisions(publicCensus, tsv(a, d))
	if err != nil {
		t.Fatal(err)
	}
	if checkGrowth(history, nil) == nil {
		t.Error("published history hid its own growth")
	}
	if err := checkGrowth(history, []change{{"", d, "why"}}); err != nil {
		t.Error(err)
	}

	run("switch", "-q", "jevons/live")
	commit("live grows", tsv(a, d))
	history, err = revisions(liveCensus, tsv(a, d))
	if err != nil {
		t.Fatal(err)
	}
	if checkGrowth(history, nil) == nil {
		t.Error("live stopped catching growth once an unrelated branch existed")
	}
}

func TestUntrackedSourceDiscovery(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := git("init", "-q"); err != nil {
		t.Fatal(err)
	}
	const untracked = "untracked.kt"
	if err := os.WriteFile(untracked, []byte("import java.net.Socket"), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := sourceFiles()
	if err != nil || !slices.Contains(files, untracked) || !sourceFile(untracked) {
		t.Fatalf("untracked source missing: %v, %v", files, err)
	}
}

func TestCensusOwnership(t *testing.T) {
	raw := inventory{}
	// "Media" used to acquire the conversation target from the word answer.
	file := device + "/Media.swift"
	if err := inspectNative(raw, file, `struct Media { static let answer = FileManager.default }`, nil); err != nil {
		t.Fatal(err)
	}
	found, err := classify(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	if entries := found.entries(); len(entries) != 1 || !strings.HasPrefix(entries[0], "T1590\t") {
		t.Fatalf("media ownership = %v", entries)
	}

	for _, file := range []string{bundle + "/new.luau", bundle + "/mic_location_answer.luau"} {
		raw := inventory{}
		if err := inspectNative(raw, file, "local cache = {}", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := classify(raw, nil); err == nil || !strings.Contains(err.Error(), file+":1:") ||
			!strings.Contains(err.Error(), "add this site to the sqlpipe ownership table") {
			t.Fatalf("unassigned site in %s: %v", file, err)
		}
	}
}

func TestCensusExceptions(t *testing.T) {
	for _, tc := range []struct {
		category exceptionCategory
		site     site
	}{
		{pairingBootstrap, site{service + "/server.go", "route", "Open", "POST /v1/pad/pair s.pair"}},
		{nativeSecret, site{service + "/teslacar.go", "file", "loadCarKey", "os.Link(tmp.Name(), path)"}},
		{outsideAudio, site{device + "/DirectVoice.swift", "messaging", "-", "task . webSocketTask ( with : grant . request ( url )"}},
		{testHarness, site{service + "/http.go", "route", "NewLab", "GET /lab/wake inline"}},
		{testHarness, site{"ios/Jevons/SimLab.swift", "file", "-", `Data ( contentsOf : dir . appendingPathComponent ( "lab-mic.pcm" )`}},
		{compiledTable, site{bundle + "/theme.luau", "state-field", "-", "local NIGHT"}},
		{mediaResult, site{device + "/Media.swift", "state-field", "-", "var answer : [ String :"}},
		{t3Client, site{"internal/conversation/transport.go", "messaging", "(*Client).Upload", "http.Client.Do(req)"}},
		{learnedWordsSchema, site{service + "/recognition_learning.go", "schema-table", "-", "learned_term"}},
		{sqlpipeEngine, site{pad + "/PadReplica.swift", "database", "-", "sqlite3_open_v2 ( path"}},
	} {
		t.Run(string(tc.category)+"/"+tc.site.detail, func(t *testing.T) {
			rule := exceptions[tc.site]
			if rule.category != tc.category || rule.count != 1 {
				t.Fatalf("exception for %v = %v", tc.site, rule)
			}
			rules := map[site]exception{tc.site: rule}
			raw := inventory{}
			s := tc.site
			if _, err := classify(raw, rules); err == nil || !strings.Contains(err.Error(), "under-used sqlpipe exception") {
				t.Fatalf("removed site = %v", err)
			}
			raw.record(s.kind, s.file, s.symbol, s.detail, 10)
			if found, err := classify(raw, rules); err != nil || len(found) != 0 {
				t.Fatalf("allowed site = %v, %v", found, err)
			}
			// An earlier duplicate must be reported among the source lines.
			raw.record(s.kind, s.file, s.symbol, s.detail, 2)
			if _, err := classify(raw, rules); err == nil ||
				!strings.Contains(err.Error(), s.file+": over-used sqlpipe exception for "+s.detail) ||
				!strings.Contains(err.Error(), "expected 1, found 2 at lines [2 10]") {
				t.Fatalf("duplicate site = %v", err)
			}
		})
	}
}

func TestTimerExceptionCannotBeReused(t *testing.T) {
	file := bundle + "/applets.luau"
	rule := site{file, "effect", "later", "host . after ( 0 , fn )"}
	rules := map[site]exception{rule: exceptions[rule]}
	for _, tc := range []struct {
		code, missing string
		newLine       int
	}{
		{`local function later(fn) host.after(0, fn) end`, "", 0},
		{`local function other(fn) host.after(0, fn) end`, "under-used sqlpipe exception", 0},
		{`local function later(fn) host.after(0, other) end`, "under-used sqlpipe exception", 0},
		{"local function other(fn) host.after(0, fn) end\nlocal function later(fn) host.after(0, fn) end", "", 1},
	} {
		raw := inventory{}
		if err := inspectNative(raw, file, tc.code, nil); err != nil {
			t.Fatal(err)
		}
		found, err := classify(raw, rules)
		if tc.missing != "" {
			if err == nil || !strings.Contains(err.Error(), tc.missing) {
				t.Fatalf("%s: expected %s, got %v", tc.code, tc.missing, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		diffs := found.differences(nil)
		if tc.newLine == 0 && len(diffs) != 0 || tc.newLine != 0 &&
			(len(diffs) != 1 || !strings.Contains(diffs[0], fmt.Sprintf("%s:%d:", file, tc.newLine))) {
			t.Fatalf("%s: reported %v", tc.code, diffs)
		}
	}
}

func TestTurnSettingsAreCounted(t *testing.T) {
	const file = bundle + "/turn.luau"
	data, err := os.ReadFile(filepath.Join("../..", file))
	if err != nil {
		t.Fatal(err)
	}
	const write = "pcall(facts.set_setting, HANDS_FREE_FACT,"
	for _, extra := range []int{0, 1} {
		source := string(data)
		if extra == 1 {
			source = strings.Replace(source, write, "pcall(facts.set_setting, HANDS_FREE_FACT, \"off\")\n\t\t"+write, 1)
		}
		raw := inventory{}
		if err := inspectNative(raw, file, source, nil); err != nil {
			t.Fatal(err)
		}
		found, err := classify(raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		const key = "T1597\tbridge\t" + file + "\t-\tfacts . "
		if reads, writes := len(found[key+"setting"]), len(found[key+"set_setting"]); reads != 1 || writes != 1+extra {
			t.Fatalf("turn settings with %d additional writes: got %d reads and %d writes", extra, reads, writes)
		}
	}
}

// These fixtures retain the local imports and nested callbacks used by the pad.
func TestLuauMemberAliasCalls(t *testing.T) {
	for _, tc := range []struct {
		name, source, kind, detail string
		lines                      []int
	}{
		{"voice", "local request = require(\"exchange\").request\n" +
			"local function speak()\n request(\"POST\", \"/v1/speech\", body, function(ok) end)\n" +
			" request(\"POST\", \"/v1/speech/sample\", body, function(ok) end)\nend",
			"messaging", `exchange . request ("POST")`, []int{3, 4}},
		{"topic notice", "local request = require(\"exchange\").request\n" +
			"local function report()\n request(\"POST\", PERMISSION_PATH, { state = now }, function(ok) end)\nend",
			"messaging", `exchange . request ("POST")`, []int{3}},
		{"unused topics import", "local request = require(\"exchange\").request\nreturn {}",
			"bridge", "require exchange", []int{1}},
		{"exchange alias", "local ex = require(\"exchange\")\nlocal r = ex.request\nr(\"POST\")\nr(\"POST\")\npcall(r, \"POST\")",
			"messaging", `exchange . request ("POST")`, []int{3, 4, 5}},
		{"settings alias", "local f = (require(\"facts\"))\nlocal set = f.set_setting\nset(name, 1)\nset(name, 2)",
			"settings", "facts . set_setting (name)", []int{3, 4}},
		{"protected import", "local ok, f = pcall(require, \"facts\")\nlocal set = f.set_setting\nif ok then pcall(set, name, 1) end",
			"settings", "facts . set_setting (name)", []int{3}},
		{"cast import", "local f = require(\"facts\") :: any\nlocal set = f.set_setting\nset(name, 1)",
			"settings", "facts . set_setting (name)", []int{3}},
		{"cast member", "local set = ((require(\"facts\") :: any).set_setting)\npcall(\n (set :: any),\n name, 1)",
			"settings", "facts . set_setting (name)", []int{2}},
		{"shadowing", "local request = require(\"exchange\").request\nlocal function render(request)\nrequest(\"POST\")\nend\nrequest(\"POST\")",
			"messaging", `exchange . request ("POST")`, []int{5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const file = "seed.luau"
			found := inventory{}
			if err := inspectNative(found, file, tc.source, nil); err != nil {
				t.Fatal(err)
			}
			key := strings.Join([]string{"", tc.kind, file, "-", tc.detail}, "\t")
			if got := found[key]; !slices.Equal(got, tc.lines) {
				t.Fatalf("want %s at %v, got %v in %v", tc.detail, tc.lines, got, found)
			}
			if tc.name == "unused topics import" && len(found) != 1 {
				t.Fatalf("unused import created extra sites: %v", found)
			}
		})
	}
}
