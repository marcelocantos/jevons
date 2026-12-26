// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import CSqlpipe

/// Both device state and a microphone stream are device-owned masters.
/// A new convergence reconciles hashes after a lost acknowledgement.
///
/// The pad's own database holds the service's tables too (PadChannels.h): its master publishes only
/// the pad's, and `service` is the replica that writes the others.
@MainActor
final class OutgoingRows {
    private let db: OpaquePointer
    /// nil only while the last try to make it again has failed (remaster).
    private var master: OpaquePointer?
    /// The tables the master publishes, for the service (X-Jevons-Tables); nil for a stream.
    private var own: String?
    /// Goes up when the master is made again: a round out from before then is over.
    private var masters = 0
    /// The module's subscriptions on this database (host.device_watch), made at the first one.
    private var watch: OpaquePointer?
    private var live = false
    /// Goes up when the caller starts over, so that a round still out from before it ends without
    /// calling the rows live.
    private var epoch = 0

    /// shared: this is the pad's own database, which holds the service's tables too.
    init(path: String, ddl: String, shared: Bool = false) throws {
        var ptr: OpaquePointer?
        guard sqlite3_open(path, &ptr) == SQLITE_OK, let handle = ptr,
              pad_configure(handle) != 0,
              sqlite3_exec(handle, "PRAGMA temp_store=MEMORY", nil, nil, nil) == SQLITE_OK,
              // A write-ahead log that a commit does not flush to the disk: these writes are
              // made inside a module's handler, on the main thread. It survives the app being
              // killed; a power cut can take the last moments, never part of a commit.
              sqlite3_exec(handle, "PRAGMA journal_mode=WAL", nil, nil, nil) == SQLITE_OK,
              sqlite3_exec(handle, "PRAGMA synchronous=NORMAL", nil, nil, nil) == SQLITE_OK,
              sqlite3_exec(handle, ddl, nil, nil, nil) == SQLITE_OK else {
            sqlite3_close(ptr)
            throw PadReplica.Failure(description: "cannot open pad database")
        }

        db = handle
        _ = sqldeep_register_sqlite(handle)
        do {
            if shared {
                try PadReplica.explained { pad_channels_ready(handle, $0) != 0 }
                try openMaster()
            } else {
                try PadReplica.check(sqlpipe_master_new(handle, sqlpipe_master_config(), &master))
            }
        } catch {
            sqlite3_close(handle)
            throw error
        }
    }

    deinit {
        if let watch { sqlpipe_query_watch_free(watch) }
        if let master { sqlpipe_master_free(master) }
        sqlite3_close(db)
    }

    private func openMaster() throws {
        try PadReplica.explained { pad_open_master(db, &master, $0) != 0 }
        own = try PadReplica.rows(db, """
            SELECT name FROM main.sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite~_%' ESCAPE '~'
            AND name NOT LIKE '~_%' ESCAPE '~' AND name NOT IN (SELECT name FROM main._jevons_incoming) ORDER BY name
            """, []).compactMap { $0["name"] as? String }.joined(separator: ",")
    }

    /// The master again, over the pad's tables as they are now: it follows those it found when it
    /// opened. The service's tables and the watches are on the same connection, and stay.
    func remaster() throws {
        live = false
        masters += 1
        try openMaster()
    }

    /// The service's tables in this database.
    func service(applied: @escaping () -> Void) throws -> PadReplica {
        try PadReplica(in: db, owner: self, applied: applied)
    }

    /// A subscription to a query over the database, kept by sqlpipe's query watch: its own session
    /// on this connection, so every write through it is seen, whoever made it. The statement is
    /// first prepared as any module read is, under the module's read scope: one the policy refuses is
    /// never subscribed. Returns sqlpipe's id for it and its rows now.
    func subscribe(_ sql: String, scope: String) throws -> WatchRows.Result {
        var why = [CChar](repeating: 0, count: 512)
        guard pad_watch_check(db, scope, sql, &why, why.count) != 0 else {
            throw PadReplica.Failure(description: "device_watch: " + String(cString: why))
        }
        if watch == nil {
            var w: OpaquePointer?
            try PadReplica.check(sqlpipe_query_watch_new(db, &w))
            watch = w
        }
        var out = sqlpipe_buf()
        defer { sqlpipe_free_buf(out) }
        try PadReplica.check(sqlpipe_query_watch_subscribe(watch, sql, &out))
        return try WatchRows.result(WatchRows.bytes(out))
    }

    func unsubscribe(_ id: UInt64) {
        guard let watch else { return }
        _ = try? PadReplica.check(sqlpipe_query_watch_unsubscribe(watch, id))
    }

    /// The subscriptions whose rows changed since the last call, and why any query failed.
    func told() throws -> WatchRows.Told {
        guard let watch else { return WatchRows.Told(results: [], failures: []) }
        var out = sqlpipe_buf()
        defer { sqlpipe_free_buf(out) }
        try PadReplica.check(sqlpipe_query_watch_notify(watch, &out))
        return try WatchRows.told(WatchRows.bytes(out))
    }

    /// Rows of one statement on this database (host.device_query/exec).
    func run(_ sql: String, _ args: [Any]) throws -> [[String: Any]] {
        try PadReplica.rows(db, sql, args)
    }

    func scoped(_ sql: String, _ args: [Any], _ scope: String) throws -> [[String: Any]] {
        try PadReplica.scoped(db, sql, args, scope)
    }

    /// Rows changed by the last statement.
    var changes: Int { Int(sqlite3_changes(db)) }

    /// The bundle's own tables (DeviceSchema); true when something changed.
    func declare(_ statements: [String]) throws -> Bool {
        try DeviceSchema.apply(statements, to: db)
    }

    func exec(_ sql: String, _ values: [String] = []) throws {
        var stmt: OpaquePointer?
        defer { sqlite3_finalize(stmt) }
        guard sqlite3_prepare_v2(db, sql, -1, &stmt, nil) == SQLITE_OK else {
            throw PadReplica.Failure(description: "pad statement failed")
        }
        for (i, text) in values.enumerated() {
            guard sqlite3_bind_text(stmt, Int32(i + 1), text, -1, unsafeBitCast(-1, to: sqlite3_destructor_type.self)) == SQLITE_OK
            else { throw PadReplica.Failure(description: "pad binding failed") }
        }
        guard sqlite3_step(stmt) == SQLITE_DONE else { throw PadReplica.Failure(description: "pad write failed") }
    }

    private func messages(_ wire: Data? = nil) throws -> [Data] {
        if master == nil { try openMaster() } // the last remaster could not
        // sqlpipe builds insert patchsets in its own attached :memory:
        // database. This synchronous call cannot interleave with a VM call.
        sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 1)
        defer { sqlite3_limit(db, SQLITE_LIMIT_ATTACHED, 0) }
        var out = sqlpipe_buf()
        defer { sqlpipe_free_buf(out) }
        if let wire {
            let result = wire.withUnsafeBytes { bytes in
                sqlpipe_master_handle_message(master, bytes.bindMemory(to: UInt8.self).baseAddress, bytes.count, &out)
            }
            try PadReplica.check(result)
        } else {
            try PadReplica.check(sqlpipe_master_flush(master, &out))
        }
        return SqlpipeWire.messages(out)
    }

    func send(to client: DaemonClient, kind: DaemonClient.Pipe, session: String) async throws -> Bool {
        // Live again only at the end of a round, or when there is nothing to send: whatever fails
        // before then, the flush included, may have lost changes, and only converging finds them.
        let wasLive = live, round = epoch, made = masters
        live = false
        let flushed = try messages()
        if wasLive && flushed.isEmpty {
            live = true
            return false
        }
        var body = wasLive ? SqlpipeWire.batch(flushed) : Data()
        for _ in 0..<24 {
            let answer: Data
            if let own {
                let sent = SqlpipeWire.sentAs(.master, body)
                let response = try await client.pipe(kind, sent, session: session, held: false, tables: own)
                answer = try SqlpipeWire.sentBy(.replica, response.data)
            } else {
                answer = try await client.pipe(kind, body, session: session, held: false, tables: nil).data
            }
            guard made == masters else {
                throw PadReplica.Failure(description: "the pad's tables changed during a sync")
            }
            let incoming = SqlpipeWire.split(answer)
            guard !incoming.isEmpty else { throw URLError(.badServerResponse) }
            let next = try incoming.flatMap { try messages($0) }
            if next.isEmpty {
                live = round == epoch
                return true
            }
            body = SqlpipeWire.batch(next)
        }
        throw URLError(.cannotParseResponse)
    }

    func reset() {
        live = false
        epoch += 1
    }
}

@MainActor
final class DeviceSync {
    private static let ddl = """
        CREATE TABLE IF NOT EXISTS pad_state (
          pk INTEGER PRIMARY KEY,
          pad_id TEXT NOT NULL,
          key TEXT NOT NULL,
          value TEXT NOT NULL,
          at INTEGER NOT NULL,
          UNIQUE (pad_id, key)
        );

        CREATE TABLE IF NOT EXISTS pad_log (
          pk INTEGER PRIMARY KEY,
          at INTEGER NOT NULL,
          source TEXT NOT NULL,
          line TEXT NOT NULL
        );
        """

    private let pad: String
    private let rows: OutgoingRows
    /// The service's tables, in the same database.
    private(set) var service: PadReplica!
    /// The bundle's own tables (host.device_schema).
    private var tables = "", declared: [String] = []
    private var client: DaemonClient?
    private var session = PadReplica.newSession()
    private var task: Task<Void, Never>?
    private var dirty = false
    var synced: () -> Void = {}

    init(pad: String, directory: URL) throws {
        self.pad = pad
        let file = directory.appendingPathComponent("jevons-device.db").path
        rows = try OutgoingRows(path: file, ddl: Self.ddl, shared: true)
        service = try rows.service { [weak self] in self?.told() }
        // Cover a new sidecar even when SQLite recreates it after this open.
        for path in [directory.path, file, file + "-wal", file + "-shm"] where FileManager.default.fileExists(atPath: path) {
            var url = URL(fileURLWithPath: path)
            var values = URLResourceValues()
            values.isExcludedFromBackup = true
            try url.setResourceValues(values)
        }
        if let commit = Bundle.main.object(forInfoDictionaryKey: "JevonsAppCommit") as? String {
            state("app", ["platform": "ios", "app_commit": commit])
        }
    }

    func connect(_ next: DaemonClient) {
        task?.cancel()
        task = nil
        session = PadReplica.newSession()
        client = next
        rows.reset()
        schedule()
    }

    /// host.device_schema(statements). Additive: a table or column the
    /// bundle declares and the database lacks is added; nothing is dropped.
    /// sqlpipe's master tracks the tables it found when it opened, so it is
    /// made again over the new ones, and the service's replica adopts them.
    func schema(_ statements: [String]) throws -> Bool {
        let changed = try rows.declare(statements)
        declared = DeviceSchema.merge(declared, statements)
        tables = DeviceSchema.tables(declared)
        guard changed else { return false }
        defer { schedule() }
        try rows.remaster()
        return true
    }

    /// host.device_exec(sql, args): a write to this device's own facts.
    func exec(_ sql: String, _ args: [Any]) throws -> Int {
        _ = try rows.scoped(sql, args, "w" + tables)
        let n = rows.changes
        schedule()
        if n > 0 { told() }
        return n
    }

    // MARK: Watches (host.device_watch)

    /// What a watch is told: the rows its query gives now, or nil and why it cannot be watched.
    typealias Watcher = ([[String: Any]]?, String?) -> Void
    private final class Watch {
        let sql: String
        let watcher: Watcher
        var id: UInt64?
        init(_ sql: String, _ watcher: @escaping Watcher) { self.sql = sql; self.watcher = watcher }
    }
    private var watches: [Int: Watch] = [:]
    private var watchTokens = 0

    /// Subscribes a module to a query over its own tables: the watcher is given the rows soon
    /// after (never inside this call), and again whenever a write through this database changes
    /// them, whoever made it. Returns the token unwatch takes.
    func watch(_ sql: String, _ watcher: @escaping Watcher) -> Int {
        watchTokens += 1
        let token = watchTokens
        let w = Watch(sql, watcher)
        watches[token] = w
        subscribe(token, w)
        return token
    }

    func unwatch(_ token: Int) {
        guard let w = watches.removeValue(forKey: token), let id = w.id else { return }
        rows.unsubscribe(id)
    }

    private func subscribe(_ token: Int, _ w: Watch) {
        do {
            let first = try rows.subscribe(w.sql, scope: "r" + tables)
            w.id = first.id
            Task { @MainActor [weak self] in
                if self?.watches[token] === w { w.watcher(first.rows, nil) }
            }
        } catch {
            watches[token] = nil
            let why = "\(error)"
            Task { @MainActor in w.watcher(nil, why) }
        }
    }

    /// After a write: the watchers whose rows it changed are given them.
    private func told() {
        // (With nobody watching too: sqlpipe's record of what was written is emptied here.)
        do {
            let told = try rows.told()
            for r in told.results {
                for (token, w) in watches where w.id == r.id {
                    Task { @MainActor [weak self] in
                        if self?.watches[token] === w { w.watcher(r.rows, nil) }
                    }
                }
            }
            for why in told.failures { HostLog.e("device", "a watched query failed: \(why)") }
        } catch {
            // Not silent: the module's reads still go to the rows, and the next write tells again.
            HostLog.e("device", "the watches could not be told of a write: \(error)")
        }
    }

    /// host.device_query(sql, args): rows of this device's own facts.
    func query(_ sql: String, _ args: [Any]) throws -> [[String: Any]] {
        try rows.scoped(sql, args, "r" + tables)
    }

    /// Writes the fact only when the JSON changed. An unchanged hold must not
    /// schedule another sync.
    @discardableResult
    func replaceIfChanged(_ key: String, _ json: String?) throws -> Bool {
        try rows.exec("BEGIN IMMEDIATE")
        var changed = false
        do {
            try rows.exec(BundleFollow.clearGaps, [pad, json == nil ? "" : key])
            changed = rows.changes > 0
            if let json {
                try rows.exec(BundleFollow.replace, [pad, key, json, String(BundleFollow.now)])
                changed = changed || rows.changes > 0
            }
            try rows.exec("COMMIT")
        } catch {
            try? rows.exec("ROLLBACK")
            throw error
        }
        guard changed else { return false }
        schedule(affectsChat: false)
        told()
        return true
    }

    func runningHash() throws -> String {
        let result = try rows.run("SELECT value FROM pad_state WHERE pad_id=? AND key='running_bundle'", [pad])
        guard let raw = result.first?["value"] as? String,
              let row = try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any] else { return "" }
        return row["hash"] as? String ?? ""
    }

    @discardableResult
    func state(_ key: String, _ value: [String: Any]?) -> Bool {
        do {
            if let value {
                let data = try JSONSerialization.data(withJSONObject: value)
                try rows.exec("""
                    INSERT INTO pad_state (pad_id,key,value,at) VALUES (?,?,?,?)
                    ON CONFLICT(pad_id,key) DO UPDATE SET value=excluded.value, at=excluded.at
                    """, [pad, key, String(decoding: data, as: UTF8.self), String(Int64(Date().timeIntervalSince1970 * 1000))])
            } else {
                try rows.exec("DELETE FROM pad_state WHERE pad_id=? AND key=?", [pad, key])
            }
            schedule()
            told()
            return true
        } catch {
            HostLog.w("device", "Cannot save pad state: \(error)")
            return false
        }
    }

    /// Lines kept in pad_log, newest first, and the most one line may take (Android: DeviceSync).
    static let keepLines = 2000, maxLine = 64 * 1024

    /// HostLog's lines, into pad_log in one transaction: they reach the service with the pad's
    /// other rows. A line it cannot keep is counted by HostLog and the count is written next.
    func log(_ source: String, _ lines: [String]) {
        let at = String(Int64(Date().timeIntervalSince1970 * 1000))
        do {
            try rows.exec("BEGIN IMMEDIATE")
            do {
                for line in lines {
                    let kept = line.utf8.count > Self.maxLine
                        ? HostLog.line(HostLog.warn, "pad_log", "oversized diagnostic omitted", nil) : line
                    try rows.exec("INSERT INTO pad_log (at,source,line) VALUES (?,?,?)", [at, source, kept])
                }
                try rows.exec("DELETE FROM pad_log WHERE pk <= (SELECT MAX(pk) FROM pad_log) - ?",
                              [String(Self.keepLines)])
                try rows.exec("COMMIT")
            } catch {
                try? rows.exec("ROLLBACK")
                throw error
            }
        } catch {
            HostLog.unwritten(lines.count)
            return
        }
        schedule(affectsChat: false)
        told() // (also empties the watch's record of the lines just written)
    }

    // Reporting a timeout must not cause another pull and another attempt.
    private var needsChat = false
    private func schedule(affectsChat: Bool = true) {
        needsChat = needsChat || affectsChat
        dirty = true
        guard task == nil, let client, client.padToken != nil else { return }
        task = Task {
            defer { if !Task.isCancelled { task = nil } }
            var delay = 1
            while dirty && !Task.isCancelled {
                dirty = false
                let pull = needsChat
                needsChat = false
                do {
                    if try await rows.send(to: client, kind: .sync, session: session), pull { synced() }
                    delay = 1
                } catch {
                    guard !Task.isCancelled else { return }
                    dirty = true
                    needsChat = needsChat || pull
                    if (error as? DaemonClient.Failure)?.status == 401 {
                        self.client = nil
                        return
                    }
                    try? await Task.sleep(for: .seconds(delay))
                    delay = min(client.background ? 300 : 30, delay * 2)
                }
            }
        }
    }
}


/// The bundle's own tables in the device database (host.device_schema).
/// The bundle declares each table with one CREATE TABLE statement. A table
/// the database lacks is created; a column it lacks is added. Nothing is
/// dropped or changed, so an older bundle keeps working against a newer
/// database, and the service's replica adopts the result. A new NOT NULL
/// column needs a DEFAULT, as SQLite requires. (Android: DeviceSchema.java.)
enum DeviceSchema {
    private static let create = try! NSRegularExpression(
        pattern: #"^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\("#,
        options: [.caseInsensitive])
    /// Tables the host owns; a bundle may not declare them.
    private static let reserved: Set<String> = ["pad_state", "pad_log", "served_bundle"]

    /// declared with statements added, a table named again taking its new statement: a later
    /// declaration only adds to what a module may read and write (Android: DeviceSchema.merge).
    static func merge(_ declared: [String], _ statements: [String]) -> [String] {
        var order: [String] = [], byTable: [String: String] = [:]
        for statement in declared + statements {
            let name = tables([statement]).lowercased()
            let key = name.isEmpty ? statement : name
            if byTable[key] == nil { order.append(key) }
            byTable[key] = statement
        }
        return order.compactMap { byTable[$0] }
    }

    static func tables(_ statements: [String]) -> String {
        statements.compactMap { statement -> String? in
            let ns = statement as NSString
            guard let m = create.firstMatch(in: statement, range: NSRange(location: 0, length: ns.length))
            else { return nil }
            return "," + ns.substring(with: m.range(at: 1))
        }.joined()
    }

    /// True when the database changed. What a table's expressions may call is checked before
    /// anything is written (PadSchema.h); a refused declaration changes nothing.
    static func apply(_ statements: [String], to db: OpaquePointer) throws -> Bool {
        var names: [String] = []
        for statement in statements {
            let ns = statement as NSString
            guard let m = create.firstMatch(in: statement, range: NSRange(location: 0, length: ns.length)) else {
                throw PadReplica.Failure(description: "device_schema: expected CREATE TABLE")
            }
            let table = ns.substring(with: m.range(at: 1))
            let lower = table.lowercased()
            if reserved.contains(lower) || lower.hasPrefix("_") || lower.hasPrefix("sqlite_") {
                throw PadReplica.Failure(description: "device_schema: \(table) is not the bundle's to declare")
            }
            names.append(table)
        }
        let tableCopies = names.map { strdup($0) }, statementCopies = statements.map { strdup($0) }
        defer { (tableCopies + statementCopies).forEach { free($0) } }
        var tablePointers: [UnsafePointer<CChar>?] = tableCopies.map { $0.map { UnsafePointer($0) } }
        var statementPointers: [UnsafePointer<CChar>?] = statementCopies.map { $0.map { UnsafePointer($0) } }
        var why = [CChar](repeating: 0, count: 512)
        let changed = pad_declare(db, Int32(statements.count), &tablePointers, &statementPointers, &why, why.count)
        guard changed >= 0 else { throw PadReplica.Failure(description: "device_schema: " + String(cString: why)) }
        return changed > 0
    }
}

/// sqlpipe's query results at the C boundary (sqlpipe_capi.h, sqlpipe_ffi.h), as the rows a module
/// is given: a QueryResult is [u64 id][u32 columns][string]...[u32 rows] and then each row's
/// values, a value a type byte (0 null, 1 integer, 2 real, 3 text, 4 blob) and its bytes; a string
/// is [u32 length][bytes]. A blob is left out of its row, as a null is: no module table holds one.
enum WatchRows {
    struct Result { let id: UInt64; let rows: [[String: Any]] }
    /// A notification: the results that changed, and why any query failed.
    struct Told { let results: [Result]; let failures: [String] }
    struct Short: Error, CustomStringConvertible { var description: String { "a query result was cut short" } }

    static func bytes(_ buf: sqlpipe_buf) -> [UInt8] {
        guard let p = buf.data, buf.len > 0 else { return [] }
        return [UInt8](UnsafeBufferPointer(start: p, count: Int(buf.len)))
    }

    static func result(_ b: [UInt8]) throws -> Result {
        var at = 0
        return try read(b, &at)
    }

    /// [u32 count][QueryResult]..., then, when a query failed, [u32 count]([u64 id][string])...
    static func told(_ b: [UInt8]) throws -> Told {
        guard b.count >= 4 else { return Told(results: [], failures: []) }
        var at = 0
        var results: [Result] = [], failures: [String] = []
        for _ in 0..<(try u32(b, &at)) { results.append(try read(b, &at)) }
        if b.count - at >= 4 {
            for _ in 0..<(try u32(b, &at)) {
                _ = try u64(b, &at)
                failures.append(try string(b, &at))
            }
        }
        return Told(results: results, failures: failures)
    }

    private static func read(_ b: [UInt8], _ at: inout Int) throws -> Result {
        let id = try u64(b, &at)
        var names: [String] = []
        for _ in 0..<(try u32(b, &at)) { names.append(try string(b, &at)) }
        var rows: [[String: Any]] = []
        for _ in 0..<(try u32(b, &at)) {
            var row: [String: Any] = [:]
            for name in names {
                guard at < b.count else { throw Short() }
                let kind = b[at]
                at += 1
                switch kind {
                case 1: row[name] = Int64(bitPattern: try u64(b, &at))
                case 2: row[name] = Double(bitPattern: try u64(b, &at))
                case 3: row[name] = try string(b, &at)
                case 4:
                    let n = Int(try u32(b, &at))
                    guard at + n <= b.count else { throw Short() }
                    at += n
                default: break
                }
            }
            rows.append(row)
        }
        return Result(id: id, rows: rows)
    }

    private static func u32(_ b: [UInt8], _ at: inout Int) throws -> UInt32 {
        guard at + 4 <= b.count else { throw Short() }
        defer { at += 4 }
        return UInt32(b[at]) | UInt32(b[at + 1]) << 8 | UInt32(b[at + 2]) << 16 | UInt32(b[at + 3]) << 24
    }

    private static func u64(_ b: [UInt8], _ at: inout Int) throws -> UInt64 {
        let low = UInt64(try u32(b, &at))
        return low | UInt64(try u32(b, &at)) << 32
    }

    private static func string(_ b: [UInt8], _ at: inout Int) throws -> String {
        let n = Int(try u32(b, &at))
        guard at + n <= b.count else { throw Short() }
        defer { at += n }
        return String(decoding: b[at..<at + n], as: UTF8.self)
    }
}
