// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The pad's one database (docs/sqlpipe-model.md, "Topology"), whose two channels keep to their own
// tables, and what a sqlpipe call that fails does to each: PadReplica, after a reset that fails, and
// OutgoingRows (DeviceSync.swift), after a flush that fails or a round overtaken by a reconnection.
// Their own code over the real sqlpipe, whose calls fail on demand (scripts/sqlpipe_faults.cpp). The
// daemon is a peer of the same library.

import CSqlpipe
import Foundation

/// The one thing DeviceSync.swift asks of the app's client.
@MainActor
final class DaemonClient {
    var background = false
    struct Failure: Error { let status: Int }
    enum Pipe: String { case sync, mic, words }
    let padToken: String? = "lab"
    var answer: (Data) async throws -> Data = { _ in Data(count: 4) }
    /// The tables the last request named as the pad's own.
    var named: String?
    func pipe(_ kind: Pipe, _ body: Data, session: String, held: Bool, tables: String?) async throws -> PadReplica.Answer {
        named = tables
        return (try await answer(body), false, nil)
    }
}

let nothing = Data(count: 4)
var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }
func texts(_ replica: PadReplica) throws -> [String] {
    try replica.query("SELECT text FROM message ORDER BY pk").compactMap { $0["text"] as? String }
}
let ddl = "CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT)"

/// The daemon as the chat replica meets it: a master.
final class ChatDaemon {
    private var db: OpaquePointer?, master: OpaquePointer?
    init(_ schema: String = ddl) throws {
        sqlite3_open(":memory:", &db)
        sqlite3_exec(db, schema, nil, nil, nil)
        try PadReplica.check(sqlpipe_master_new(db, sqlpipe_master_config(), &master))
    }
    func run(_ sql: String) { check("the daemon runs \(sql)", sqlite3_exec(db, sql, nil, nil, nil) == SQLITE_OK) }
    func write(_ text: String) { run("INSERT INTO message (text) VALUES ('\(text)')") }
    /// The reply to a request; an empty one asks for what changed.
    func answer(_ body: Data) throws -> Data {
        var out = sqlpipe_buf(), all: [Data] = []
        if body.isEmpty {
            try PadReplica.check(sqlpipe_master_flush(master, &out))
            all = SqlpipeWire.messages(out)
            sqlpipe_free_buf(out)
        }
        for message in SqlpipeWire.split(body) {
            out = sqlpipe_buf()
            try PadReplica.check(message.withUnsafeBytes {
                sqlpipe_master_handle_message(master, $0.bindMemory(to: UInt8.self).baseAddress, message.count, &out)
            })
            all += SqlpipeWire.messages(out)
            sqlpipe_free_buf(out)
        }
        return SqlpipeWire.batch(all)
    }
}

/// The daemon as the device's rows meet it: a replica that converges when asked with nothing.
@MainActor
final class DeviceDaemon {
    let rows: PadReplica
    init() throws { rows = try PadReplica(path: ":memory:", tables: []) }
    func answer(_ body: Data) throws -> Data {
        if body.isEmpty {
            rows.reset()
            return try rows.converge()
        }
        let reply = try rows.receive(body).reply
        return try reply ?? (rows.state == .initial ? rows.converge() : nothing)
    }
}

@MainActor
func replicas() async throws {
    let daemon = try ChatDaemon()
    let pad = try PadReplica(path: ":memory:", tables: [])
    func poll() async throws { _ = try await pad.pull { body, _ in (try daemon.answer(body), false, nil) } }
    daemon.write("first")
    try await poll()
    check("the replica is live to begin with", pad.isLive)

    daemon.write("the last change")
    _ = try daemon.answer(Data())  // the daemon has told it; the reply is lost on the way
    let before = pad.session
    sqlpipe_faults_resets = 2
    pad.reset()
    check("a replica whose reset failed is not live", !pad.isLive && pad.state == .error)
    check("a stream that did not start over is not a new one", pad.session == before)
    do {
        try await poll()
        check("a poll says why it cannot start over", false)
    } catch {
        check("a poll says why it cannot start over", "\(error)" == "injected reset failure")
    }
    try await poll()
    check("it converges once a reset succeeds", pad.isLive && pad.session != before)
    let held = try texts(pad)
    check("the change whose reply was lost arrived: \(held)", held == ["first", "the last change"])

    daemon.write("told late")
    let late = try daemon.answer(Data())
    sqlpipe_faults_resets = 1
    pad.reset()
    check("a replica that has not started over takes no reply", (try? pad.receive(late)) == nil)
    try await poll()
    check("and has it once it converges", try texts(pad).count == 3)
}

@MainActor
func outgoing() async throws {
    let daemon = try DeviceDaemon(), client = DaemonClient()
    client.answer = { try daemon.answer($0) }
    let rows = try OutgoingRows(path: ":memory:", ddl: ddl)
    func write(_ text: String) throws { try rows.exec("INSERT INTO message (text) VALUES (?)", [text]) }
    func send() async throws -> Bool { try await rows.send(to: client, kind: .mic, session: "lab") }
    try write("first")
    _ = try await send()
    check("a round with nothing new sends nothing", try await !send())

    try write("flushed into a failure")
    sqlpipe_faults_flushes = 1
    do {
        _ = try await send()
        check("a flush that fails is said", false)
    } catch {
        check("a flush that fails is said", "\(error)" == "injected flush failure")
    }
    _ = try await send()
    var held = try texts(daemon.rows)
    check("the row a failed flush took arrived: \(held)", held == ["first", "flushed into a failure"])

    // The app connects anew while a round is out; what that round was told belongs to the old connection.
    try write("in the old round")
    client.answer = { body in
        let reply = try daemon.answer(body)
        rows.reset()
        return reply
    }
    _ = try await send()
    var asked: [Data] = []
    client.answer = { asked.append($0); return try daemon.answer($0) }
    _ = try await send()
    check("a round overtaken by a reconnection does not call the rows live", asked.first == Data())
    held = try texts(daemon.rows)
    check("and every row is there: \(held)", held.count == 3)
}

/// The pad's one database as iOS keeps it (Android: OneDatabaseTest).
@MainActor
func oneDatabase() async throws {
    let directory = try scratch()
    defer { try? FileManager.default.removeItem(at: directory) }
    let old = directory.appendingPathComponent("jevons-chat.db")
    let names = "message,parked_draft_shared,topics"
    let daemon = try ChatDaemon("""
        CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
        CREATE TABLE topics (pk INTEGER PRIMARY KEY, title TEXT NOT NULL);
        CREATE TABLE parked_draft_shared (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
        INSERT INTO topics (title) VALUES ('Jevons');
        """)
    daemon.write("hello")
    daemon.write("there")
    let own = ["CREATE TABLE draft (pk INTEGER PRIMARY KEY, text TEXT NOT NULL)",
               "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL, value TEXT NOT NULL)",
               "CREATE TABLE parked_draft (pk INTEGER PRIMARY KEY, text TEXT NOT NULL)"]
    var device: DeviceSync! = try DeviceSync(pad: "lab", directory: directory)
    _ = try device.schema(own)
    _ = try device.exec("INSERT INTO draft (text) VALUES ('half a thought')", [])
    _ = try device.exec("INSERT INTO setting (name, value) VALUES ('left_handed', 'true')", [])
    _ = try device.exec("INSERT INTO parked_draft (text) VALUES ('for later')", [])
    device.log("host", ["a line"])
    func mine() throws -> [String] {
        try ["draft", "setting", "parked_draft"].flatMap { table in
            try device.query("SELECT * FROM \(table) ORDER BY pk", []).map { "\(table) \($0.sorted { $0.key < $1.key })" }
        }
    }
    let kept = try mine()
    check("the pad holds its own rows: \(kept)", kept.count == 3)
    func messages() throws -> [String] {
        try device.service.query("SELECT text FROM message ORDER BY pk", readOnly: true).compactMap { $0["text"] as? String }
    }
    var asked: [(empty: Bool, held: Bool)] = []
    /// One sync, against a daemon that names its tables as the service does.
    func sync(_ tables: String = names) async throws {
        asked = []
        _ = try await device.service.pull { body, held in
            asked.append((body.isEmpty, held))
            let telling = !held && (body.isEmpty || asked.count == 1)
            return (try daemon.answer(body), false, telling ? tables : nil)
        }
    }

    // The database the service's tables were in, as an app before this one left it.
    do {
        let before = try ChatDaemon("""
            CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
            CREATE TABLE parked_draft (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
            INSERT INTO parked_draft (text) VALUES ('as the service had it');
            """)
        before.write("hello")
        let replica = try PadReplica(path: old.path, tables: [])
        _ = try await replica.pull { body, _ in (try before.answer(body), false, nil) }
    }
    check("nothing is known of the service's tables yet", device.service.state == .initial && device.service.seq == 0)
    var steps = 0
    while device.service.importOld(old) { steps += 1 }
    check("a step for each table: \(steps)", steps == 1)
    check("the conversation is there before the service is reached", try messages() == ["hello"])
    check("the old database is gone", !FileManager.default.fileExists(atPath: old.path)
        && !FileManager.default.fileExists(atPath: old.path + "-wal"))
    check("none of the pad's own rows moved", try mine() == kept)

    try await sync()
    check("the service's tables came down", try messages() == ["hello", "there"] && device.service.isLive)
    check("beside the pad's own", try mine() == kept)
    daemon.write("again")
    try await sync()
    check("a pad that is level asks what is new, and may be kept waiting", asked[0].empty && asked[0].held
        && asked.dropFirst().allSatisfy { !$0.held })
    check("and is told", try messages() == ["hello", "there", "again"])

    // A table the bundle adds leaves the watches and the service's tables as they were.
    var watched: [[[String: Any]]] = []
    _ = device.watch("SELECT text FROM draft") { rows, why in
        check("the watch stands: \(why ?? "")", why == nil)
        if let rows { watched.append(rows) }
    }
    let session = device.service.session
    check("a new table is added", try device.schema(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, n INTEGER)"]))
    _ = try device.exec("UPDATE draft SET text = 'a whole one'", [])
    try await Task.sleep(for: .milliseconds(20))
    check("the watch hears of a write after it: \(watched.count)", watched.last?.first?["text"] as? String == "a whole one")
    check("the replica never stopped", device.service.isLive && device.service.session == session)

    // Up goes the pad's own, by name, and nothing of the service's.
    let client = DaemonClient(), mac = try DeviceDaemon()
    client.answer = { body in
        SqlpipeWire.sentAs(.replica, try mac.answer(body.isEmpty ? body : SqlpipeWire.sentBy(.master, body)))
    }
    device.connect(client)
    for _ in 0..<200 where (try? mac.rows.query("SELECT pk FROM extra")) == nil { try await Task.sleep(for: .milliseconds(10)) }
    check("the request names the pad's tables: \(client.named ?? "none")",
          client.named == "draft,extra,pad_log,pad_state,parked_draft,setting")
    check("they arrive", try mac.rows.query("SELECT text FROM draft").first?["text"] as? String == "a whole one")
    check("the service's do not go back", (try? mac.rows.query("SELECT text FROM message")) == nil)

    // Each side is read by its own call, and a module writes only the pad's.
    for hidden in ["draft", "setting", "pad_log", "_jevons_incoming", "sqlite_schema"] {
        check("chat_query reads \(hidden)", (try? device.service.query("SELECT * FROM \(hidden)", readOnly: true)) == nil)
    }
    check("device_query reads the service's", (try? device.query("SELECT text FROM message", [])) == nil)
    check("device_exec writes the service's", (try? device.exec("DELETE FROM message", [])) == nil)

    // A name of the pad's own is refused, and nothing changes; so is a table the service writes.
    let now = try mine()
    for bad in ["message,draft", "message,DRAFT", "message,_jevons_incoming", "", "message,,topics"] {
        device.service.reset()
        check("took \(bad)", (try? await sync(bad)) == nil)
    }
    check("the refused lists changed nothing", try mine() == now && messages() == ["hello", "there", "again"])
    check("a bundle declares the service's table", (try? device.schema(["CREATE TABLE message (pk INTEGER PRIMARY KEY)"])) == nil)

    // Thrown away and begun again, over a restart: the pad's own rows are untouched.
    try device.service.rebuild()
    check("nothing of the service's is left", (try? messages()) == nil && device.service.state == .initial)
    check("and all of the pad's is", try mine() == now)
    device = nil
    device = try DeviceSync(pad: "lab", directory: directory)
    _ = try device.schema(own)
    try await sync()
    check("it all comes again", try messages() == ["hello", "there", "again"] && mine() == now)
    device = nil
    device = try DeviceSync(pad: "lab", directory: directory)
    _ = try device.schema(own)
    check("and is there at the next start", try messages().count == 3 && mine() == now)
    try await sync()
    check("which converges from it", device.service.isLive)
}

/// TMPDIR first: FileManager's temporary folder is the system's whatever TMPDIR says, and the
/// gate's test sandbox (scripts/sandbox.py) lets a test write only its own.
func scratch() throws -> URL {
    let temporary = ProcessInfo.processInfo.environment["TMPDIR"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        ?? FileManager.default.temporaryDirectory
    let directory = temporary.appendingPathComponent("pad-schema-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
    return directory
}

/// The pad's SQL policy (PadSQL.h) as iOS runs it: a module's write runs sqlpipe's size-check
/// triggers, and no name a module writes passes for one (Android: PadTriggerPolicyTest).
@MainActor
func policy() throws {
    let rows = try OutgoingRows(path: ":memory:", ddl: ddl)
    let write = "w,message"
    _ = try rows.scoped("INSERT INTO message (text) VALUES (?)", ["a"], write)
    check("a module write runs sqlpipe's checks", rows.changes == 1)
    let big = Data(count: 64 << 20)
    for sql in ["INSERT INTO message (text) VALUES (?)", "UPDATE message SET text = ?"] {
        do {
            _ = try rows.scoped(sql, [big], write)
            check("a 64 MiB row is refused: \(sql)", false)
        } catch {
            check("\(sql): \(error)", "\(error)".contains("more than one message carries"))
        }
    }
    let call = "sqlpipe_row_fits('message', 1, 5, 'x')"
    var refused = ["SELECT typeof(1)", "PRAGMA main.schema_version", "SELECT \(call)"]
    for name in ["sqlpipe_fits_c", "SQLPIPE_FITS_C", "\"sqlpipe_fits_c\"", "[sqlpipe_fits_c]", "`sqlpipe_fits_c`"] {
        refused.append("WITH \(name) AS (SELECT \(call) AS v) SELECT v FROM \(name)")
    }
    for scope in [write, "r,message"] {
        for sql in refused {
            do {
                _ = try rows.scoped(sql, [], scope)
                check("\(scope) ran \(sql)", false)
            } catch {
                let why = "\(error)"
                check("\(sql): \(why)", why.contains("not authorized") || why.contains("prohibited"))
            }
        }
    }
}

/// A module's table declarations (PadSchema.h) as iOS runs them (Android: PadSchemaGuardTest).
@MainActor
func declarations() throws {
    let directory = try scratch()
    defer { try? FileManager.default.removeItem(at: directory) }
    var device = try DeviceSync(pad: "lab", directory: directory)
    let setting = "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT)"
    _ = try device.schema([setting])
    func refused(_ statements: [String]) throws {
        do {
            _ = try device.schema(statements)
            check("accepted: \(statements)", false)
        } catch {
            check("why: \(error)", "\(error)".hasPrefix("device_schema: "))
        }
        // The open database, and one opened afresh, both work, and nothing of it is there.
        let write = "INSERT OR REPLACE INTO setting (name, value) VALUES ('a', '1')"
        do {
            check("the open database works after \(statements)", try device.exec(write, []) == 1)
            device = try DeviceSync(pad: "lab", directory: directory)
            _ = try device.schema([setting])
            check("the database opens after \(statements)", try device.exec(write, []) == 1)
            check("nothing was added by \(statements)", (try? device.query("SELECT pk FROM extra", [])) == nil
                && (try? device.query("SELECT extra_at FROM setting", [])) == nil)
        } catch {
            check("after \(statements): \(error)", false)
        }
    }
    let calls = ["sqlpipe_row_fits('setting', 1, 5, 'x')", "hex(1)", "typeof(1)", "randomblob(8)", "zeroblob(1)",
                 "nobody_registered(1)"]
    let grown = "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT, "
    for call in calls {
        try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT, CHECK (\(call) IS NOT NULL OR c IS NULL))"])
        try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, c DEFAULT (\(call)))"])
        try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT, g AS (\(call)))"])
        try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT, g TEXT AS (\(call)) STORED)"])
        try refused([grown + "extra_at DEFAULT (\(call)))"])
    }
    try refused([grown + "extra_at \"TEXT DEFAULT (hex(1))\")"])
    try refused([grown + "extra_at \"TEXT CHECK (hex(extra_at) IS NOT NULL)\")"])
    // SQLite takes these, sqlpipe does not: only the trial sqlpipe open on the changed copy refuses them.
    try refused(["CREATE TABLE extra (a TEXT, b TEXT, PRIMARY KEY (a, b))"])
    try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT) WITHOUT ROWID"])
    try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY, rowid TEXT)"])
    // A reason cut to fit its buffer ends on a whole character.
    let long = "t" + String(repeating: "x", count: 483)
    do {
        _ = try device.schema(["CREATE TABLE \(long) (pk INTEGER PRIMARY KEY) " + String(repeating: "\u{1F600}", count: 8)])
        check("accepted a syntax error", false)
    } catch {
        check("the reason ends on a whole character: \(error)", "\(error)" == "device_schema: \(long): unknown table option: ")
    }
    try refused(["CREATE TABLE sqlpipe_mine (pk INTEGER PRIMARY KEY)"])
    try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY); DELETE FROM setting"])
    try refused(["CREATE TABLE extra (pk INTEGER PRIMARY KEY)",
                 grown + "must TEXT NOT NULL)"])

    let extra = "CREATE TABLE extra (pk INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK (length(kind) = 1), n INTEGER NOT NULL DEFAULT -1)"
    let more = grown + "at INTEGER NOT NULL DEFAULT 0, \"two words\" TEXT DEFAULT 'x')"
    check("plain declarations are applied", try device.schema([extra, more]))
    check("and only once", try !device.schema([extra, more]))
    check("and written", try device.exec("INSERT INTO extra (kind) VALUES ('a')", []) == 1)

    let facts = try String(contentsOfFile: "../internal/padmod/bundle/facts.luau", encoding: .utf8)
    let block = facts.components(separatedBy: "local TABLES = {")[1].components(separatedBy: "\n}")[0]
    let tables = block.components(separatedBy: "[[").dropFirst().compactMap { part -> String? in
        let statement = part.components(separatedBy: "]]")[0]
        return statement.hasPrefix("CREATE TABLE") ? statement : nil
    }
    check("the pad's tables are read: \(tables.count)", tables.count > 30)
    let rows = try OutgoingRows(path: directory.appendingPathComponent("facts.db").path, ddl: ddl)
    check("the pad's own tables are accepted", try rows.declare(tables))

    do {
        _ = try device.exec("INSERT INTO setting (name) VALUES ('sqlpipe_fits_x')", [])
        check("the reserved prefix is refused", false)
    } catch {
        check("the refusal names the prefix: \(error)", "\(error)".contains("a prefix reserved for sqlpipe"))
    }
    for sql in ["SELECT text FROM message; SELECT 1", "SELECT text FROM message; nonsense"] {
        check("a watch takes one query: \(sql)", (try? rows.subscribe(sql, scope: "r,message")) == nil)
    }
    check("a plain watch is taken", (try? rows.subscribe("SELECT text FROM message;", scope: "r,message")) != nil)
}

@MainActor
func run() async {
    do { try declarations() } catch { failures.append("declarations: \(error)") }
    do { try policy() } catch { failures.append("policy: \(error)") }
    do { try await oneDatabase() } catch { failures.append("oneDatabase: \(error)") }
    do { try await replicas() } catch { failures.append("replicas: \(error)") }
    do { try await outgoing() } catch { failures.append("outgoing: \(error)") }
    check("every error sqlpipe gave out was freed", sqlpipe_faults_unfreed == 0)
}
await run()
if !failures.isEmpty {
    print("Replica FAILED:\n  " + failures.joined(separator: "\n  "))
    exit(1)
}
print("Replica: ok")
