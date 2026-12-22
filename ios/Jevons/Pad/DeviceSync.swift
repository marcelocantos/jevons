// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import CSqlpipe

/// Both device state and a microphone stream are device-owned masters.
/// A new convergence reconciles hashes after a lost acknowledgement.
@MainActor
final class OutgoingRows {
    private let db: OpaquePointer
    private let master: OpaquePointer
    private var live = false
    /// Goes up when the caller starts over, so that a round still out from before it ends without
    /// calling the rows live.
    private var epoch = 0

    init(path: String, ddl: String) throws {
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
        var m: OpaquePointer?
        do {
            try PadReplica.check(sqlpipe_master_new(handle, sqlpipe_master_config(), &m))
        } catch {
            sqlite3_close(handle)
            throw error
        }
        master = m!
    }

    deinit {
        sqlpipe_master_free(master)
        sqlite3_close(db)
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
        try DeviceSchema.apply(statements) { sql in try PadReplica.rows(db, sql, []) }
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
        let wasLive = live, round = epoch
        live = false
        let flushed = try messages()
        if wasLive && flushed.isEmpty {
            live = true
            return false
        }
        var body = wasLive ? SqlpipeWire.batch(flushed) : Data()
        for _ in 0..<24 {
            let response = try await client.pipe(kind, body, session: session)
            let incoming = SqlpipeWire.split(response.data)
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
    private let path: String
    private var rows: OutgoingRows
    /// The bundle's own tables (host.device_schema), applied on every open.
    private var tables = "", declared: [String] = []
    private var client: DaemonClient?
    private var session = PadReplica.newSession()
    private var task: Task<Void, Never>?
    private var dirty = false
    var synced: () -> Void = {}

    init(pad: String, directory: URL) throws {
        self.pad = pad
        var file = directory.appendingPathComponent("jevons-device.db")
        path = file.path
        rows = try OutgoingRows(path: file.path, ddl: Self.ddl)
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try file.setResourceValues(values)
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
    /// sqlpipe's master tracks the tables it found when it opened, so it
    /// opens again over the new ones, and the service's replica adopts them.
    func schema(_ statements: [String]) throws -> Bool {
        let changed = try rows.declare(statements)
        declared = DeviceSchema.merge(declared, statements)
        tables = DeviceSchema.tables(declared)
        guard changed else { return false }
        rows = try OutgoingRows(path: path, ddl: Self.ddl)
        schedule()
        return true
    }

    /// host.device_exec(sql, args): a write to this device's own facts.
    func exec(_ sql: String, _ args: [Any]) throws -> Int {
        _ = try rows.scoped(sql, args, "w" + tables)
        let n = rows.changes
        schedule()
        return n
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
                    if try await rows.send(to: client, kind: .device, session: session), pull { synced() }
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

    /// True when the database changed. `run` executes one statement.
    static func apply(_ statements: [String], run: (String) throws -> [[String: Any]]) throws -> Bool {
        var changed = false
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
            let body = ns.substring(from: m.range.location + m.range.length)
            let have = Set(try run("PRAGMA main.table_info(\(table))").compactMap { ($0["name"] as? String)?.lowercased() })
            if have.isEmpty {
                _ = try run("CREATE TABLE \(table) (" + body)
                changed = true
                continue
            }
            // The declared shape, read by SQLite itself from a scratch copy.
            let scratch = "_declared_" + table
            _ = try run("DROP TABLE IF EXISTS temp.\(scratch)")
            _ = try run("CREATE TEMP TABLE \(scratch) (" + body)
            defer { _ = try? run("DROP TABLE IF EXISTS temp.\(scratch)") }
            for col in try run("PRAGMA temp.table_info(\(scratch))") {
                guard let name = col["name"] as? String, !have.contains(name.lowercased()) else { continue }
                var add = "ALTER TABLE \(table) ADD COLUMN \(name)"
                if let type = col["type"] as? String, !type.isEmpty { add += " \(type)" }
                if (col["notnull"] as? Int64 ?? 0) != 0 { add += " NOT NULL" }
                if let dflt = col["dflt_value"] as? String { add += " DEFAULT \(dflt)" }
                _ = try run(add)
                changed = true
            }
        }
        return changed
    }
}
