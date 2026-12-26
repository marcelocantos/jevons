// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/marcelocantos/jevons/sqlpipecheck/luau"
)

type lexeme struct {
	text     string
	line     int
	column   int
	receiver byte
	scope    string
}

var quoted = "\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|`[^`]*`"
var nativeLex = regexp.MustCompile("(?s)" + quoted + "|/\\*.*?\\*/|//[^\\n]*|[a-zA-Z_][a-zA-Z0-9_]*|[^\\s]")
var pythonLex = regexp.MustCompile("(?s)\"\"\".*?\"\"\"|'''.*?'''|" + quoted + "|#[^\\n]*|[a-zA-Z_][a-zA-Z0-9_]*|[^\\s]")
var sqlComments = regexp.MustCompile("(?s)/\\*.*?\\*/|--[^\\n]*")

// A regular expression literal follows an operator or an opening bracket; a
// division follows a value.
var jsRegex = regexp.MustCompile("(?s)" + quoted + "|/\\*.*?\\*/|//[^\\n]*|(?:[(,=:[!&|?{};+]|=>|\\.\\.\\.|\\breturn)\\s*(/(?:\\\\.|\\[(?:\\\\.|[^\\]\\\\\\n])*\\]|[^/*\\\\\\[\\n])(?:\\\\.|\\[(?:\\\\.|[^\\]\\\\\\n])*\\]|[^/\\\\\\[\\n])*/)")

func blankRegexes(text string) string {
	out := []byte(text)
	for _, loc := range jsRegex.FindAllStringSubmatchIndex(text, -1) {
		if loc[2] >= 0 {
			for i := loc[2]; i < loc[3]; i++ {
				out[i] = ' '
			}
			out[loc[2]] = '0' // still a value to whatever follows it
		}
	}
	return string(out)
}

// A quote left on its own, or a brace without its partner, means the tokens
// have come adrift from the source and what follows would be miscounted.
func adrift(s tokenStream) error {
	var open []int
	for _, item := range s {
		switch item.text {
		case "{":
			open = append(open, item.line)
		case "}":
			if len(open) == 0 {
				return fmt.Errorf("%d: closes a brace that is not open", item.line)
			}
			open = open[:len(open)-1]
		case "\"", "'", "`":
			return fmt.Errorf("%d: unmatched %s", item.line, item.text)
		}
	}
	if len(open) != 0 {
		return fmt.Errorf("%d: this brace never closes", open[len(open)-1])
	}
	return nil
}

func blankComment(text string) string {
	return strings.Repeat("\n", strings.Count(text, "\n"))
}

// Luau is read by Luau's own parser. Its operators and numbers are split as
// the other languages' are, so one set of rules serves all of them.
func luaTokens(file, text string) (tokenStream, luau.File, error) {
	scanned, err := luau.Scan(text)
	if parse, ok := err.(*luau.ParseError); ok {
		return nil, scanned, fmt.Errorf("%s:%d: cannot parse, so its sites cannot be counted: %w", file, parse.Line, err)
	} else if err != nil {
		return nil, scanned, err
	}
	var tokens tokenStream
	for _, item := range scanned.Tokens {
		if item.Opaque {
			tokens = append(tokens, lexeme{text: item.Text, line: item.Line, column: item.Column})
			continue
		}
		for _, span := range nativeLex.FindAllStringIndex(item.Text, -1) {
			word := item.Text[span[0]:span[1]]
			pos := [2]int{item.Line, item.Column + span[0]}
			tokens = append(tokens, lexeme{text: word, line: item.Line, column: pos[1], receiver: scanned.Receivers[pos], scope: scanned.TimerScopes[pos]})
		}
	}
	return tokens, scanned, nil
}

func tokenize(text string, re *regexp.Regexp) []lexeme {
	var tokens []lexeme
	line, offset := 1, 0
	for _, loc := range re.FindAllStringIndex(text, -1) {
		line += strings.Count(text[offset:loc[0]], "\n")
		word := text[loc[0]:loc[1]]
		offset = loc[0]
		if re == nativeLex && (strings.HasPrefix(word, "//") || strings.HasPrefix(word, "/*")) ||
			re == pythonLex && strings.HasPrefix(word, "#") {
			continue
		}
		tokens = append(tokens, lexeme{text: word, line: line})
	}
	return tokens
}

// A padded lookahead lets rules inspect a complete token sequence even for a
// partial source file. Indices used for reporting are always real tokens.
type tokenStream []lexeme

func (s tokenStream) at(i int) string {
	if i < 0 || i >= len(s) {
		return ""
	}
	return s[i].text
}

func (s tokenStream) atPosition(line, column int) int {
	return sort.Search(len(s), func(i int) bool {
		return s[i].line > line || s[i].line == line && s[i].column >= column
	})
}

func (s tokenStream) has(i int, pattern ...string) bool {
	for j, word := range pattern {
		if s.at(i+j) != word {
			return false
		}
	}
	return true
}

func (s tokenStream) joined(start, end int) string {
	var words []string
	for i := start; i < min(end, len(s)); i++ {
		words = append(words, s[i].text)
	}
	return strings.Join(words, " ")
}

func stringToken(word string) string {
	if len(word) < 2 {
		return ""
	}
	switch word[0] {
	case '"':
		value, _ := strconv.Unquote(word)
		return value
	case '\'', '`', '}':
		// A closing brace starts the piece of a Luau string after {expr}.
		return word[1 : len(word)-1]
	case '[':
		if at := strings.IndexByte(word[1:], '['); at >= 0 && len(word) >= 2*(at+2) {
			return word[at+2 : len(word)-(at+2)]
		}
	}
	return ""
}

func firstArg(s tokenStream, start int) string {
	depth := 0
	for end := start; end < len(s); end++ {
		switch s.at(end) {
		case "(", "{", "[":
			depth++
		case ")", "}", "]":
			if depth == 0 {
				return s.joined(start, end)
			}
			depth--
		case ",":
			if depth == 0 {
				return s.joined(start, end)
			}
		}
	}
	return ""
}

var luaFileMethods = words("pref set_pref journal set_journal files")
var luaSettingMethods = words("setting setting_at set_setting")
var luaHostSecrets = words("credential credentials grant voice_grant token secret secrets keychain secure_store")
var luaReceivers = words("host facts exchange")
var luaModuleNames = map[byte]string{'h': "host", 'f': "facts", 'q': "exchange"}
var luaHostEffects = words("open after cancel play_audio media_session unpair")

// Drawing, input and replica primitives do not carry a separate fact.
// An unfamiliar host operation still gets a census row, including via aliases.
var luaHostPrimitives = words("app_icon can_open capture_keys capture_view chat_info chat_query clipboard clipboard_peek device_exec device_query device_schema device_unwatch device_watch draw_image event facts field haptic invalidate keyed_hash log measure measure_text next_frame now request_id screen set_clipboard tone watch")

// A timer's whole call distinguishes changes to the callback and arguments.
// Use only lexer tokens so wrap and comment edits leave the key alone.
func luaCall(s tokenStream, start, open int) string {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s.at(i) {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return s.joined(start, i+1)
			}
		}
	}
	return s.joined(start, open)
}

func inspectLua(found inventory, file string, s tokenStream, scanned luau.File, catalogue map[string]bool) {
	for _, item := range scanned.State {
		found.record("state-field", file, "-", item.Text, item.Line)
	}
	for _, item := range scanned.Imports {
		found.record("bridge", file, "-", "require "+luaModuleNames[item.Text[0]], item.Line)
	}
	for _, item := range scanned.MemberCalls {
		fields := strings.Fields(item.Text)
		word, member := luaModuleNames[fields[0][0]], fields[1]
		var arg, first string
		if len(fields) == 6 {
			line, _ := strconv.Atoi(fields[2])
			column, _ := strconv.Atoi(fields[3])
			endLine, _ := strconv.Atoi(fields[4])
			endColumn, _ := strconv.Atoi(fields[5])
			start := s.atPosition(line, column)
			first = s.at(start)
			arg = s.joined(start, s.atPosition(endLine, endColumn))
		}
		if kind, detail := luaInvocation(word, member, arg, first, scanned.Names, catalogue); kind != "" {
			found.record(kind, file, "-", detail, item.Line)
		}
	}
	for i, item := range s {
		word := item.text
		switch item.receiver {
		case 'x':
			continue
		case 'h', 'f', 'q':
			word = luaModuleNames[item.receiver]
		}
		if !luaReceivers[word] || s.at(i-1) == "." || s.at(i-1) == ":" {
			continue
		}
		dot := s.at(i+1) == "."
		member := s.at(i + 2)
		end := i + 1
		if dot {
			end = i + 3
		}
		// Testing for availability does not hand the capability to other code.
		if s.at(end) != "(" && (s.at(i-1) == "not" || s.at(end) == "and" || s.at(end) == "then" ||
			s.has(i-2, "type", "(") && s.at(end) == ")") {
			continue
		}
		// This is a read-only query over the chat replica. The bundle uses
		// pcall when an older replica may be missing a table.
		if word == "host" && dot && member == "chat_query" && s.has(i-2, "pcall", "(") && s.at(end) == "," {
			continue
		}

		kind, symbol, detail := "bridge", "-", word
		// An effect passed to pcall is still invoked.
		if word == "host" && dot && luaHostEffects[member] &&
			(s.at(end) == "(" || s.has(i-2, "pcall", "(") && s.at(end) == ",") {
			kind, detail = "effect", "host . "+member
			if item.scope != "" {
				symbol = item.scope
				if s.at(end) == "(" {
					detail += " " + luaCall(s, end, end)
				} else {
					detail += " via " + luaCall(s, i-2, i-1)
				}
			}
		} else if dot && s.at(i+3) == "(" {
			kind, detail = luaInvocation(word, member, firstArg(s, i+4), s.at(i+4), scanned.Names, catalogue)
			if kind == "" {
				continue
			}
		} else if dot {
			detail += " . " + member
		} else if s.at(i+1) == "[" {
			detail += " [" + s.at(i+2) + "]"
		} else if s.at(i+1) == "=" || s.at(i+1) == ")" && s.at(i-1) == "(" && s.at(i-2) == "function" {
			continue
		}
		found.record(kind, file, symbol, detail, item.line)
	}
}

func luaInvocation(word, member, arg, first string, names map[string]string, catalogue map[string]bool) (kind, detail string) {
	detail = word + " . " + member
	kind = "bridge"
	switch word {
	case "facts":
		if !luaSettingMethods[member] {
			return "", ""
		}
		name := names[arg]
		if arg == first {
			if literal := stringToken(arg); literal != "" {
				name = literal
			}
		}
		if catalogue[name] {
			return "", ""
		}
		kind = "settings"
	case "exchange":
		if member != "request" {
			return "", ""
		}
		kind = "messaging"
	case "host":
		switch {
		case luaHostEffects[member]:
			return "effect", detail
		case luaFileMethods[member]:
			kind = "file"
		case luaHostSecrets[member]:
			kind = "credential-reference"
		case member == "pad_state" && strings.Contains(stringToken(first), "request/"):
			kind = "messaging"
		case luaHostPrimitives[member]:
			return "", ""
		}
	}
	if kind != "bridge" {
		detail += " (" + arg + ")"
	}
	return kind, detail
}

var declaration = regexp.MustCompile(`\{ name = "([^"]+)" , scope = "([^"]*)"`)

func settingsCatalogue(settings, facts string) (map[string]bool, error) {
	catalogue := map[string]bool{}
	s, _, err := luaTokens("internal/padmod/bundle/settings.luau", settings)
	if err != nil {
		return nil, err
	}
	for _, entry := range declaration.FindAllStringSubmatch(s.joined(0, len(s)), -1) {
		if entry[2] != "global" && entry[2] != "device" {
			return nil, fmt.Errorf("internal/padmod/bundle/settings.luau: %q needs global or device scope", entry[1])
		}
		catalogue[entry[1]] = true
	}
	s, _, err = luaTokens("internal/padmod/bundle/facts.luau", facts)
	if err != nil {
		return nil, err
	}
	// Anchor the refresh to the callback passed to this watcher. A matching
	// assignment in the writer, or elsewhere in the file, is insufficient.
	for i := range s {
		if !s.has(i, "local", "function", "watch_settings", "(", ")", "M", ".", "watch", "(", "\"SELECT name, value FROM setting\"", ",", "function", "(") {
			continue
		}
		rows := s.at(i + 13)
		for j := i + 14; j < len(s) && s.at(j) != "end"; j++ {
			if s.has(j, "settings", "=", "decoded", "(", rows, ")") {
				for k := j + 6; k < len(s); k++ {
					if s.has(k, "end", ")", "end", "watch_settings", "(", ")") {
						return catalogue, nil
					}
				}
			}
		}
	}
	return nil, fmt.Errorf("internal/padmod/bundle/facts.luau: missing subscriber or refresh of the setting replica")
}

var nativeFiles = words("UserDefaults AppStorage FileManager FileHandle getSharedPreferences getDefaultSharedPreferences SharedPreferences PreferenceManager openFileOutput openFileInput FileInputStream FileOutputStream FileReader FileWriter RandomAccessFile Files FileChannel AsynchronousFileChannel AtomicFile EncryptedFile createTempFile createNewFile renameTo mkdir mkdirs listFiles deleteFile openInputStream openOutputStream openFileDescriptor openAssetFileDescriptor createFile fopen freopen fdopen fstream ifstream ofstream filesystem AVAudioFile NSKeyedArchiver NSUbiquitousKeyValueStore NSFileHandle NSFileManager NSUserDefaults")

// The ContentResolver calls that read or write what a provider holds. The names
// are common, so they count only on a resolver.
var resolverCalls = words("query insert bulkInsert update delete applyBatch")

// resolverNames gives the names a Java or Kotlin file holds a resolver under.
func resolverNames(s tokenStream) map[string]bool {
	names := words("resolver contentResolver")
	for i, item := range s {
		switch item.text {
		case "ContentResolver":
			if s.at(i-1) == ":" {
				names[s.at(i-2)] = true
			} else if identStart(s.at(i + 1)) {
				names[s.at(i+1)] = true
			}
		case "getContentResolver", "contentResolver":
			end := i + 1
			if s.has(end, "(", ")") {
				end += 2
			}
			if s.at(end) == "." || s.at(end) == "?" {
				continue
			}
			k := i - 1
			for s.at(k) == "." || s.at(k) == "?" || identStart(s.at(k)) {
				k--
			}
			if s.at(k) == "=" {
				names[s.at(k-1)] = true
			}
		}
	}
	return names
}

// resolverReceiver gives where the resolver starts whose method is at i, or -1.
func resolverReceiver(s tokenStream, i int, names map[string]bool) int {
	if s.at(i-1) != "." {
		return -1
	}
	j := i - 2
	for s.at(j) == "?" || s.at(j) == "!" {
		j--
	}
	if s.at(j) == ")" && s.at(j-1) == "(" && s.at(j-2) == "getContentResolver" {
		return j - 2
	}
	if names[s.at(j)] {
		return j
	}
	return -1
}

var nativeDB = words("SQLiteDatabase SQLiteOpenHelper RoomDatabase sqlite3_open sqlite3_open_v2 sqlite3_open16 sqlite3_exec NSPersistentContainer ModelContainer")
var nativeNetwork = words("Socket ServerSocket DatagramSocket newWebSocket newCall webSocketTask openConnection openStream HttpClient HttpURLConnection HttpsURLConnection SSLSocket SocketChannel ServerSocketChannel DatagramChannel MulticastSocket DownloadManager URLSession NSURLSession NSURLConnection CFSocketCreate curl_easy_init nw_connection_create NWConnection NWListener CFStreamCreatePairWithSocketToHost")
var sessionCalls = words("bytes data upload download dataTask uploadTask downloadTask streamTask dataTaskPublisher dataTaskWithRequest dataTaskWithURL uploadTaskWithRequest downloadTaskWithRequest downloadTaskWithURL")
var genericSessionCalls = words("bytes data") // names other types use too
var streamLabels = words("toFileAtPath fileAtPath url")
var writeLabels = words("to toFile toURL")
var kotlinFiles = words("readText readBytes readLines writeText writeBytes appendText appendBytes inputStream outputStream bufferedReader bufferedWriter printWriter")
var printers = words("PrintWriter PrintStream")
var memoryStreams = words("StringWriter ByteArrayOutputStream")
var posixFiles = words("open openat creat unlink rename mkstemp mkdir rmdir opendir")
var notTypeNames = words("func var let init subscript")
var cFamily = words(".c .cc .cpp .cxx .h .hpp .m .mm")
var jsFamily = words(".js .mjs .cjs .ts .jsx .tsx")
var posixNetwork = words("socket connect bind listen accept accept4 sendto recvfrom")
var nativeContainers = words("Map HashMap ConcurrentHashMap LinkedHashMap TreeMap SparseArray MutableMap mutableMapOf hashMapOf linkedMapOf Dictionary unordered_map")
var browserStorage = words("localStorage sessionStorage indexedDB caches cookieStore showSaveFilePicker showOpenFilePicker")
var browserNetwork = words("fetch WebSocket XMLHttpRequest EventSource sendBeacon WebTransport RTCPeerConnection")
var pythonFiles = words("open read_text read_bytes write_text write_bytes")
var scriptModules = map[string]string{
	"fs": "file", "dbm": "file", "shelve": "file",
	"net": "messaging", "http": "messaging", "https": "messaging", "http2": "messaging",
	"tls": "messaging", "dgram": "messaging", "socket": "messaging",
	"aiohttp": "messaging", "websockets": "messaging", "asyncssh": "messaging",
	"requests": "messaging", "httpx": "messaging", "urllib": "messaging",
	"sqlite": "database", "sqlite3": "database",
}

func firstByte(s string) byte {
	if len(s) == 0 {
		return 0
	}
	return s[0]
}

func inspectNative(found inventory, file, text string, catalogue map[string]bool) error {
	ext := filepath.Ext(file)
	lua := ext == ".luau" || ext == ".lua"
	js := jsFamily[ext]
	var s tokenStream
	var scanned luau.File
	var err error
	switch {
	case lua:
		s, scanned, err = luaTokens(file, text)
	case ext == ".py":
		s = tokenize(text, pythonLex)
	default:
		if js {
			text = blankRegexes(text)
		}
		s = tokenize(text, nativeLex)
		if at := adrift(s); at != nil {
			err = fmt.Errorf("%s:%w; the scanner lost its place, so its sites cannot be counted", file, at)
		}
	}
	if err != nil {
		return err
	}
	for _, item := range s {
		if str := stringToken(item.text); str != "" {
			inspectSQL(found, file, str, item.line)
		}
	}
	if lua {
		inspectLua(found, file, s, scanned, catalogue)
		return nil
	}
	urlSessions := words("URLSession.shared")
	if ext == ".swift" {
		for i, item := range s {
			if item.text == "URLSession" && (s.at(i-1) == "=" || s.at(i-1) == ":") {
				urlSessions[s.at(i-2)] = true
			}
		}
	}
	// A printer over an in-memory stream writes no file.
	inMemory := words("")
	for i, item := range s {
		if memoryStreams[item.text] && s.at(i+2) == "=" {
			inMemory[s.at(i+1)] = true
		}
	}
	var resolvers map[string]bool
	if ext == ".java" || ext == ".kt" || ext == ".kts" {
		resolvers = resolverNames(s)
	}
	posix := func(names map[string]bool, i int) bool {
		word, prev := s.at(i), s.at(i-1)
		called := s.at(i+1) == "(" || prev == "&" || prev == ":"
		return names[word] && called && (cFamily[ext] && prev != "." && !s.has(i-2, "-", ">") ||
			ext == ".swift" && s.has(i-2, "Darwin", "."))
	}
	var braces []bool // true marks a type body
	typeBody := false
	for i, item := range s {
		word := item.text
		prev, next := s.at(i-1), s.at(i+1)
		switch word {
		case "class", "interface", "record", "struct", "enum", "object", "extension":
			// Swift's `class func` declares a function, not a type.
			typeBody = identStart(next) && !notTypeNames[next]
		case "{":
			braces = append(braces, typeBody)
			typeBody = false
		case "}":
			if len(braces) > 0 {
				braces = braces[:len(braces)-1]
			}
			typeBody = false
		case ";":
			typeBody = false
		}
		kind, resolver := "", -1
		if resolvers != nil && resolverCalls[word] && next == "(" {
			resolver = resolverReceiver(s, i, resolvers)
		}
		switch {
		case js && browserStorage[word]:
			kind = "file"
		case js && browserNetwork[word]:
			kind = "messaging"
		case js && (prev == "from" || prev == "import" || s.has(i-2, "require", "(")):
			module := strings.TrimPrefix(stringToken(word), "node:")
			module, _, _ = strings.Cut(module, "/")
			kind = scriptModules[module]
		case ext == ".py" && (prev == "import" || prev == "from") && scriptModules[word] != "":
			kind = scriptModules[word]
		case ext == ".py" && pythonFiles[word] && (next == "(" || prev == "." || prev == "="):
			kind = "file"
		case js && (len(braces) == 0 || braces[len(braces)-1]) &&
			s.has(i+1, "=", "new") && nativeContainers[s.at(i+3)]:
			kind = "state-field"
		case resolver >= 0,
			nativeFiles[word],
			next == "(" && strings.HasPrefix(s.at(i+2), "contentsOf") && (s.at(i+3) == ":" && firstByte(word) >= 'A' && firstByte(word) <= 'Z'),
			word == "write" && next == "(" && writeLabels[s.at(i+2)] && s.at(i+3) == ":",
			(word == "OutputStream" || word == "InputStream") && next == "(" && streamLabels[s.at(i+2)],
			printers[word] && next == "(" && !inMemory[s.at(i+2)] && !(s.at(i+2) == "new" && memoryStreams[s.at(i+3)]),
			word == "ParcelFileDescriptor" && s.has(i+1, ".", "open", "("),
			(ext == ".java" || ext == ".kt") && word == "delete" && prev == "." && s.has(i+1, "(", ")"),
			(ext == ".kt" || ext == ".kts") && kotlinFiles[word] && prev == "." && next == "(",
			(ext == ".m" || ext == ".mm") && (strings.Contains(word, "ContentsOfFile") || strings.Contains(word, "ContentsOfURL") ||
				strings.HasPrefix(word, "writeToFile") || strings.HasPrefix(word, "writeToURL")),
			js && word == "cookie" && s.has(i-2, "document", "."),
			posix(posixFiles, i):
			kind = "file"
		case nativeDB[word]:
			kind = "database"
		case posix(posixNetwork, i):
			kind = "messaging"
		case nativeNetwork[word] && (prev == "." || prev == ":" || next == "(" || next == ";" || next == "::" || firstByte(word) >= 'A' && firstByte(word) <= 'Z'),
			sessionCalls[word] && (urlSessions[s.at(i-2)] && prev == "." || !js && (prev == "." || cFamily[ext]) &&
				(!genericSessionCalls[word] || next == "(" && (s.at(i+2) == "for" || s.at(i+2) == "from") && s.at(i+3) == ":")):
			kind = "messaging"
		case len(braces) > 0 && braces[len(braces)-1] &&
			(nativeContainers[word] && collectionField(s, i) ||
				(word == "let" || word == "var") && s.has(i+2, ":", "[") && s.at(i+5) == ":"):
			kind = "state-field"
		}
		if kind == "" {
			continue
		}
		start := i
		if resolver >= 0 {
			start = resolver
		} else if prev == "." {
			start = max(0, i-2)
		}
		detail := s.joined(start, i+1)
		if next == "(" {
			detail += " ( " + firstArg(s, i+2)
		} else if next == "." {
			detail += " . " + s.at(i+2)
		} else if kind == "state-field" {
			detail += " " + s.joined(i+1, i+6)
		}
		found.record(kind, file, "-", strings.TrimSpace(detail), item.line)
	}
	return nil
}

func collectionField(s tokenStream, i int) bool {
	if s.at(i-1) == ":" && (s.at(i-3) == "val" || s.at(i-3) == "var" || s.at(i-3) == "let") {
		return true
	}
	if s.at(i+1) != "<" {
		return false
	}
	depth := 0
	for j := i + 1; j < len(s); j++ {
		switch s.at(j) {
		case "<":
			depth++
		case ">":
			depth--
			if depth == 0 {
				return identStart(s.at(j+1)) && (s.at(j+2) == "=" || s.at(j+2) == ";" || s.at(j+2) == "{")
			}
		case ";", "{", "}":
			return false
		}
	}
	return false
}

func identStart(s string) bool {
	b := firstByte(s)
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
