// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

const credentialFile = "internal/service/credential.go"

var auditedState = words("session.retiredListens session.listen listen.last listen.expire Server.pictureSlots")
var requiredTransport = words("(*session).pipe:l.sync (*session).sync:unpackBoth unpackBoth:sqlpipe.DeserializePeer (*Server).authorized:p.pipe")

func source(fset *token.FileSet, n ast.Node) string {
	var out bytes.Buffer
	if err := format.Node(&out, fset, n); err != nil {
		panic(err)
	}
	return out.String()
}

func goString(info *types.Info, expr ast.Expr) string {
	if value := info.Types[expr].Value; value != nil && value.Kind() == constant.String {
		return constant.StringVal(value)
	}
	if literal, ok := expr.(*ast.BasicLit); ok && literal.Kind == token.STRING {
		str, _ := strconv.Unquote(literal.Value)
		return str
	}
	return ""
}

func collection(t types.Type) bool {
	if t == nil {
		return false
	}
	seen := map[types.Type]bool{}
	for {
		t = types.Unalias(t)
		if seen[t] {
			return false
		}
		seen[t] = true
		if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil &&
			named.Obj().Pkg().Path() == "sync" && named.Obj().Name() == "Map" {
			return true
		}
		switch u := t.Underlying().(type) {
		case *types.Map, *types.Slice:
			return true
		case *types.Pointer:
			t = u.Elem()
		default:
			return false
		}
	}
}

var osFiles = words("Open OpenFile OpenRoot OpenInRoot Create NewFile ReadFile WriteFile ReadDir Rename Remove RemoveAll Mkdir MkdirAll CreateTemp MkdirTemp Readlink Truncate Link Symlink DirFS Chmod Chown Lchown Chtimes Chdir CopyFS")
var readonlyMetadata = words("Stat Lstat SameFile IsPathSeparator")
var httpNetwork = words("NewRequest NewRequestWithContext ListenAndServe ListenAndServeTLS Serve ServeTLS Get Head Post PostForm Do RoundTrip")
var diskMethods = words("Read ReadAt ReadDir ReadFrom Readdir Readdirnames Write WriteAt WriteString WriteTo Sync Close Seek Fd SyscallConn")
var netConstructors = words("Dial DialTimeout DialIP DialTCP DialUDP DialUnix DialUnixgram Listen ListenIP ListenTCP ListenUDP ListenUnix ListenUnixgram ListenPacket")
var auditedCommands = words("sqlite3 sqldeep open")
var multipleArgs = words("Rename Link Symlink Command CommandContext")

func goCapability(pkg, receiver, name string) string {
	switch pkg {
	case "os":
		switch {
		case name == "Getenv" || name == "LookupEnv" || name == "Environ" || name == "Setenv" || name == "Unsetenv" || name == "Clearenv":
			return "settings"
		case receiver == "Root" && !readonlyMetadata[name], receiver == "File" && diskMethods[name], osFiles[name]:
			return "file"
		}
	case "io/ioutil":
		if name != "ReadAll" && name != "Discard" && name != "NopCloser" {
			return "file"
		}
	case "io/fs":
		if !readonlyMetadata[name] && receiver == "" && name != "ValidPath" && name != "FormatFileInfo" && name != "FormatDirEntry" {
			return "file"
		}
	case "syscall", "golang.org/x/sys/unix":
		switch name {
		case "Getenv", "Setenv", "Unsetenv", "Environ", "Clearenv":
			return "settings"
		case "Socket", "Connect", "Bind", "Listen", "Accept", "Accept4", "Sendto", "Recvfrom":
			return "messaging"
		case "Open", "Openat", "Creat", "Read", "Write", "Readlink", "Unlink", "Truncate", "Ftruncate", "Link", "Symlink", "Rename", "Mkdir":
			return "file"
		}
	case "net/http":
		if name == "Handle" || name == "HandleFunc" {
			return "route"
		}
		if httpNetwork[name] {
			return "messaging"
		}
	case "net":
		if netConstructors[name] || name == "ListenConfig" || receiver == "Dialer" && name == "DialContext" || receiver == "ListenConfig" {
			return "messaging"
		}
	case "net/rpc", "github.com/coder/websocket", "github.com/gorilla/websocket", "golang.org/x/net/websocket":
		return "messaging"
	case "database/sql", "database/sql/driver":
		return "database"
	}
	return ""
}

func inspectGo(found inventory, fset *token.FileSet, file string, tree *ast.File, info *types.Info, kindObjects map[types.Object]bool, transport map[string]bool) {
	imports := map[string]string{}
	for _, imp := range tree.Imports {
		pkg, _ := strconv.Unquote(imp.Path.Value)
		name := path.Base(pkg)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = pkg
	}

	owner := "-"
	parents := []ast.Node{}
	isKind := func(expr ast.Expr) bool {
		switch x := ast.Unparen(expr).(type) {
		case *ast.Ident:
			return kindObjects[info.ObjectOf(x)]
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if ok && sel.Sel.Name == "PathValue" && len(x.Args) == 1 {
				return goString(info, x.Args[0]) == "kind"
			}
		}
		return false
	}
	credential := file == credentialFile
	add := func(kind, detail string, at token.Pos) {
		found.record(kind, file, owner, detail, fset.Position(at).Line)
	}
	field := func(t ast.Expr) bool {
		if typed := info.TypeOf(t); typed != nil {
			return collection(typed)
		}
		switch v := t.(type) {
		case *ast.MapType, *ast.ArrayType:
			return true
		case *ast.StarExpr:
			switch v.X.(type) {
			case *ast.MapType, *ast.ArrayType:
				return true
			}
		case *ast.SelectorExpr:
			return source(fset, v) == "sync.Map"
		}
		return false
	}

	ast.Inspect(tree, func(n ast.Node) bool {
		if n == nil {
			if _, ok := parents[len(parents)-1].(*ast.FuncDecl); ok {
				owner = "-"
			}
			parents = parents[:len(parents)-1]
			return true
		}
		var parent ast.Node
		if len(parents) != 0 {
			parent = parents[len(parents)-1]
		}
		parents = append(parents, n)

		switch x := n.(type) {
		case *ast.FuncDecl:
			owner = x.Name.Name
			if x.Recv != nil {
				owner = "(" + source(fset, x.Recv.List[0].Type) + ")." + owner
			}
		case *ast.ValueSpec:
			if _, global := parents[len(parents)-3].(*ast.File); global {
				for j, name := range x.Names {
					object := info.Defs[name]
					state := object != nil && collection(object.Type())
					if object == nil {
						state = x.Type != nil && field(x.Type)
						if j < len(x.Values) {
							if literal, ok := x.Values[j].(*ast.CompositeLit); ok && literal.Type != nil {
								state = state || field(literal.Type)
							}
						}
					}
					if state {
						add("state-field", name.Name, name.Pos())
					}
				}
			}
		case *ast.StructType:
			name := owner
			if decl, ok := parent.(*ast.TypeSpec); ok {
				name = decl.Name.Name
			}
			message := wireMessage(x)
			for _, f := range x.Fields.List {
				wireTag := jsonTag(f)
				credentialField := file == "internal/voice/grant.go" && name == "Grant" ||
					credential && (name == "credentialRequest" || wireTag != "" || owner == "sendGrant" || exportedField(f))
				if credentialField {
					add("credential-field", name+" "+fieldSource(fset, f), f.Pos())
				} else if (!message || wireTag == "") && field(f.Type) {
					add("state-field", name+" "+fieldSource(fset, f), f.Pos())
				}
				for _, id := range f.Names {
					if auditedState[name+"."+id.Name] && !field(f.Type) {
						add("state-field", name+" "+fieldSource(fset, f), f.Pos())
					}
				}
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				inspectSQL(found, file, goString(info, x), fset.Position(x.Pos()).Line)
			}
		case *ast.IndexExpr:
			if key := goString(info, x.Index); credential && key != "" {
				if !info.Types[x].Addressable() {
					add("credential-value", key, x.Index.Pos())
				}
			}
		case *ast.CompositeLit:
			mixed := false
			for _, expr := range x.Elts {
				if pair, ok := expr.(*ast.KeyValueExpr); ok && goString(info, pair.Key) == "grant" {
					mixed = len(x.Elts) > 1
				}
			}
			for _, expr := range x.Elts {
				if pair, ok := expr.(*ast.KeyValueExpr); ok {
					if key := goString(info, pair.Key); key != "" && (credential || mixed) {
						add("credential-value", key, pair.Key.Pos())
					}
				}
			}
		case *ast.BinaryExpr:
			left, right := goString(info, x.X), goString(info, x.Y)
			switch {
			case isKind(x.X) && right != "" && right != "sync":
				add("pipe-kind", right, x.Y.Pos())
			case isKind(x.Y) && left != "" && left != "sync":
				add("pipe-kind", left, x.X.Pos())
			case httpPath(left) || strings.HasPrefix(left, "/") && requestPath(info, x.Y):
				add("dispatch", left, x.X.Pos())
			case httpPath(right) || strings.HasPrefix(right, "/") && requestPath(info, x.X):
				add("dispatch", right, x.Y.Pos())
			}
		case *ast.SwitchStmt:
			for _, stmt := range x.Body.List {
				for _, expr := range stmt.(*ast.CaseClause).List {
					value := goString(info, expr)
					if x.Tag != nil && isKind(x.Tag) && value != "" && value != "sync" {
						add("pipe-kind", value, expr.Pos())
					} else if httpPath(value) || strings.HasPrefix(value, "/") && requestPath(info, x.Tag) {
						add("dispatch", value, expr.Pos())
					}
				}
			}
		case *ast.CallExpr:
			callee := source(fset, x.Fun)
			if transport != nil && requiredTransport[owner+":"+callee] && strings.HasPrefix(file, "internal/service/") {
				transport[owner+":"+callee] = true
			}
			if selector, ok := x.Fun.(*ast.SelectorExpr); ok {
				selection := info.Selections[selector]
				switch {
				case selection == nil:
				case selection.Recv().String() == "*github.com/marcelocantos/jevons/internal/service.terminalBook" &&
					(selector.Sel.Name == "browse" || selector.Sel.Name == "open"):
					add("effect", "terminalBook."+selector.Sel.Name, x.Pos())
				case selection.Recv().String() == "*github.com/marcelocantos/jevons/internal/service.playBook" && selector.Sel.Name == "launch":
					add("effect", "playBook.launch", x.Pos())
				// The MCP service injects a command runner as a function field.
				// Count the cv status operation, not every injected subprocess.
				case selection.Recv().String() == "github.com/marcelocantos/jevons/internal/cmd/jevons.mcpServices" &&
					selector.Sel.Name == "run" && len(x.Args) >= 4 &&
					goString(info, x.Args[2]) == "-status" && goString(info, x.Args[3]) == "-json":
					add("messaging", "mcpServices.run -status -json", x.Pos())
				}
			}
		case *ast.Ident:
			pkg, recv, name := "", "", x.Name
			if sel, ok := parent.(*ast.SelectorExpr); ok && sel.Sel != x {
				break
			}
			if obj, ok := info.Uses[x].(*types.Func); ok && obj.Pkg() != nil {
				pkg = obj.Pkg().Path()
				if sig := obj.Type().(*types.Signature); sig.Recv() != nil {
					if named, ok := types.Unalias(sig.Recv().Type()).(*types.Named); ok {
						recv = named.Obj().Name()
					} else if ptr, ok := types.Unalias(sig.Recv().Type()).(*types.Pointer); ok {
						if named, ok := types.Unalias(ptr.Elem()).(*types.Named); ok {
							recv = named.Obj().Name()
						}
					}
				}
			} else if obj, ok := info.Uses[x].(*types.TypeName); ok && obj.Pkg() != nil {
				if obj.Pkg().Path() == "net" && obj.Name() == "ListenConfig" {
					pkg = obj.Pkg().Path()
				}
			} else if sel, ok := parent.(*ast.SelectorExpr); ok && info.Uses[x] == nil {
				if name, ok := sel.X.(*ast.Ident); ok {
					pkg = imports[name.Name]
				}
			}
			var fun ast.Node = x
			caller := parent
			if selector, ok := parent.(*ast.SelectorExpr); ok {
				fun = selector
				caller = parents[len(parents)-3]
			}
			call, direct := caller.(*ast.CallExpr)
			direct = direct && ast.Unparen(call.Fun) == fun
			kind := goCapability(pkg, recv, name)
			if pkg == "os/exec" && (name == "Command" || name == "CommandContext" || name == "LookPath") {
				arg := 0
				if name == "CommandContext" {
					arg++
				}
				if !direct || arg >= len(call.Args) || goString(info, call.Args[arg]) == "" || auditedCommands[path.Base(goString(info, call.Args[arg]))] {
					kind = "command"
				}
			}
			switch {
			case pkg == "github.com/marcelocantos/jevons/internal/service" && name == "localRequest":
				add("messaging", name, fun.Pos())
				break
			case pkg == "github.com/marcelocantos/jevons/internal/service" && (name == "Revoke" || recv == "session" && name == "revokeDevice"):
				add("effect", name, fun.Pos())
				break

			}
			if kind == "" {
				break
			}
			if kind == "route" && direct && len(call.Args) == 2 {
				pattern := goString(info, call.Args[0])
				if pattern == "" {
					pattern = source(fset, call.Args[0])
				}
				handler := source(fset, call.Args[1])
				if _, inline := call.Args[1].(*ast.FuncLit); inline {
					handler = "inline"
				}
				detail := pattern + " " + handler
				switch detail {
				case "POST /v1/pipe/{kind} s.authorized", "POST /v1/pipe/{kind} l.pipe":
					if strings.HasPrefix(file, "internal/service/") {
						return true
					}
				}
				add(kind, detail, fun.Pos())
				break
			}
			detail := path.Base(pkg) + "."
			if recv != "" {
				detail += recv + "."
			}
			detail += name
			if direct {
				var args []string
				for _, arg := range call.Args {
					args = append(args, source(fset, arg))
					// Files with two path arguments need both in the key.
					if !multipleArgs[name] {
						break
					}
				}
				detail += "(" + strings.Join(args, ", ") + ")"
			}
			add(kind, detail, fun.Pos())
		}
		return true
	})
}

func httpPath(value string) bool {
	return strings.HasPrefix(value, "/v1/") || strings.Contains(value, " /v1/")
}

func requestPath(info *types.Info, expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Path" {
		return false
	}
	url, ok := sel.X.(*ast.SelectorExpr)
	if !ok || url.Sel.Name != "URL" {
		return false
	}
	t := info.TypeOf(url.X)
	return t != nil && t.String() == "*net/http.Request"
}

// Find values read from the {kind} route variable, including simple copies
// and arguments passed to helpers. Iterate because a helper can precede its
// caller or forward its parameter to another helper.
func pipeKinds(trees []*ast.File, info *types.Info) map[types.Object]bool {
	kinds := map[types.Object]bool{}
	args := map[types.Object][]types.Object{}
	for _, tree := range trees {
		for _, decl := range tree.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			for _, field := range f.Type.Params.List {
				if len(field.Names) == 0 {
					args[info.Defs[f.Name]] = append(args[info.Defs[f.Name]], nil)
				}
				for _, name := range field.Names {
					args[info.Defs[f.Name]] = append(args[info.Defs[f.Name]], info.Defs[name])
				}
			}
		}
	}
	kind := func(e ast.Expr) bool {
		switch x := ast.Unparen(e).(type) {
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			return ok && sel.Sel.Name == "PathValue" && len(x.Args) == 1 && goString(info, x.Args[0]) == "kind"
		case *ast.Ident:
			return kinds[info.ObjectOf(x)]
		}
		return false
	}
	for changed := true; changed; {
		changed = false
		mark := func(obj types.Object, expr ast.Expr) {
			if obj != nil && !kinds[obj] && kind(expr) {
				kinds[obj] = true
				changed = true
			}
		}
		for _, tree := range trees {
			ast.Inspect(tree, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					if len(x.Lhs) == len(x.Rhs) {
						for i, lhs := range x.Lhs {
							if id, ok := lhs.(*ast.Ident); ok {
								mark(info.ObjectOf(id), x.Rhs[i])
							}
						}
					}
				case *ast.ValueSpec:
					if len(x.Names) == len(x.Values) {
						for i, name := range x.Names {
							mark(info.Defs[name], x.Values[i])
						}
					}
				case *ast.CallExpr:
					var id *ast.Ident
					switch fun := ast.Unparen(x.Fun).(type) {
					case *ast.Ident:
						id = fun
					case *ast.SelectorExpr:
						id = fun.Sel
					}
					if id != nil {
						for i, param := range args[info.Uses[id]] {
							if i < len(x.Args) {
								mark(param, x.Args[i])
							}
						}
					}
				}
				return true
			})
		}
	}
	return kinds
}

func collectGo(found inventory, files []string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	pending := map[string]bool{}
	modules := map[string]bool{}
	for _, file := range files {
		if !sourceFile(file) || filepath.Ext(file) != ".go" {
			continue
		}
		if _, err := os.Stat(file); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		pending[file] = true
		for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				modules[dir] = true
				break
			} else if !os.IsNotExist(err) {
				return err
			}
			if dir == "." {
				break
			}
		}
	}
	transport := map[string]bool{}
	for module := range modules {
		cfg := &packages.Config{
			Dir: module, Mode: packages.LoadSyntax,
			Env: append(os.Environ(), "GOWORK=off"),
		}
		pkgs, err := packages.Load(cfg, "./...")
		if err != nil {
			return err
		}
		for _, pkg := range pkgs {
			for _, issue := range pkg.Errors {
				return fmt.Errorf("inspect Go package %s: %s", pkg.PkgPath, issue)
			}
			if pkg.TypesInfo == nil {
				return fmt.Errorf("missing type information for %s", pkg.PkgPath)
			}
			kinds := pipeKinds(pkg.Syntax, pkg.TypesInfo)
			for _, tree := range pkg.Syntax {
				file, err := filepath.Rel(root, pkg.Fset.Position(tree.Package).Filename)
				if err != nil {
					return err
				}
				if pending[file] {
					inspectGo(found, pkg.Fset, file, tree, pkg.TypesInfo, kinds, transport)
					delete(pending, file)
				}
			}
		}
	}
	// Keep platform-specific and orphan source files visible on every host.
	// Import selectors still have their package identity in these files.
	for file := range pending {
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		inspectGo(found, fset, file, tree, &types.Info{}, nil, transport)
	}
	for call := range requiredTransport {
		if !transport[call] {
			return fmt.Errorf("sqlpipe transport is missing %s", call)
		}
	}
	return nil
}

// The tag encoding/json acts on: it ignores an unexported field whatever its
// tag says, and leaves out one tagged "-".
func jsonTag(field *ast.Field) string {
	if field.Tag == nil || len(field.Names) != 0 && !exportedField(field) {
		return ""
	}
	text, _ := strconv.Unquote(field.Tag.Value)
	tag := reflect.StructTag(text).Get("json")
	if tag == "-" {
		return ""
	}
	return tag
}

// A struct is a message in flight when every field of it goes on the wire. One
// that also keeps something back is a holder, and its tagged fields are held.
func wireMessage(x *ast.StructType) bool {
	for _, field := range x.Fields.List {
		if jsonTag(field) == "" {
			return false
		}
	}
	return true
}

func exportedField(field *ast.Field) bool {
	for _, name := range field.Names {
		if name.IsExported() {
			return true
		}
	}
	return false
}

func fieldSource(fset *token.FileSet, field *ast.Field) string {
	copy := *field
	copy.Doc, copy.Comment = nil, nil
	return source(fset, &ast.StructType{Fields: &ast.FieldList{List: []*ast.Field{&copy}}})
}
