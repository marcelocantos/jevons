// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import CSqlpipe

/// A read-only replica: the service's tables in the pad's own database
/// (docs/sqlpipe-model.md, "Topology"), or one listen's words in a database of their own. An
/// empty one is told the daemon's schema in the first converge's reply and adopts it, so a
/// daemon schema change needs no app release.
///
/// Main thread only, like the Luau runtime that calls it.
final class PadReplica {
    /// sqlpipe's Replica::State, by raw value.
    enum SyncState: UInt8 {
        case initial = 0, handshake, diffBuckets, diffRows, live, error

        var name: String {
            switch self {
            case .initial: return "init"
            case .handshake, .diffBuckets, .diffRows: return "syncing"
            case .live: return "live"
            case .error: return "error"
            }
        }
    }

    /// What one batch from the daemon did.
    struct Received {
        /// Messages for the daemon (handshake steps, acks), as a batch.
        var reply: Data?
        /// Rows changed (the local view needs updating).
        var changed: Bool
    }

    struct Failure: Error, CustomStringConvertible {
        var description: String
    }

    /// sqlpipe_replica_config.schema_policy: take the master's schema.
    static let schemaPolicyAdopt: UInt8 = 1

    /// This replica's sync session (X-Jevons-Replica). A new one
    /// after every reset, so the daemon never mixes two streams.
    private(set) var session = PadReplica.newSession()
    private var db: OpaquePointer?
    private var replica: OpaquePointer?
    /// A reset failed, so sqlpipe's replica is still as it was, live perhaps, though its place in the
    /// daemon's stream is not known. Until one succeeds, or the replica is opened again, it is in
    /// error here: a live one asks only for what changed, and would miss what was lost.
    private var unreset = false
    /// What keeps the pad's database open; nil when the database is this replica's own.
    private let owner: AnyObject?
    /// What a module's read of these tables is allowed (PadSQL.h).
    private var scope = "chat"
    /// Called after an answer was taken in, whatever it changed.
    private let applied: () -> Void

    /// The service's tables in the pad's own database, on its one connection (PadChannels.h).
    init(in db: OpaquePointer, owner: AnyObject, applied: @escaping () -> Void) throws {
        self.owner = owner
        self.applied = applied
        self.db = db
        try Self.explained { pad_open_replica(db, &replica, $0) != 0 }
        readScope()
    }

    init(path: String, tables: [String]) throws {
        owner = nil
        applied = {}
        var handle: OpaquePointer?
        guard sqlite3_open_v2(path, &handle, SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_NOMUTEX, nil) == SQLITE_OK,
              let handle else {
            let msg = handle.map { String(cString: sqlite3_errmsg($0)) } ?? "cannot open"
            sqlite3_close(handle)
            throw Failure(description: "replica \(path): \(msg)")
        }
        db = handle
        let pragma = path == ":memory:" ? "PRAGMA temp_store=MEMORY" : "PRAGMA journal_mode=WAL"
        guard pad_configure(handle) != 0, sqlite3_exec(handle, pragma, nil, nil, nil) == SQLITE_OK else {
            sqlite3_close(handle)
            throw Failure(description: "Could not initialise the replica")
        }
        _ = sqldeep_register_sqlite(handle)
        var cfg = sqlpipe_replica_config()
        // Adopt the daemon's schema (see above). sqlpipe refuses a
        // mismatch unless told to adopt.
        cfg.schema_policy = Self.schemaPolicyAdopt
        let names = tables.map { strdup($0) }
        defer { names.forEach { free($0) } }
        var filter: [UnsafePointer<CChar>?] = names.map { $0.map { UnsafePointer($0) } }
        var rep: OpaquePointer?
        let err: sqlpipe_error = filter.withUnsafeMutableBufferPointer { buf in
            cfg.table_filter = buf.baseAddress
            cfg.table_filter_count = buf.count
            return sqlpipe_replica_new(handle, cfg, &rep)
        }
        do { try Self.check(err) }
        catch {
            sqlite3_close(handle)
            throw error
        }
        replica = rep
    }

    deinit {
        if let replica { sqlpipe_replica_free(replica) }
        if owner == nil, let db { sqlite3_close(db) }
    }

    /// Runs one of PadChannels.h's calls, which say why they failed.
    static func explained(_ call: (pad_error) -> Bool) throws {
        var why = [CChar](repeating: 0, count: 512)
        let ok = why.withUnsafeMutableBufferPointer { call(pad_error(text: $0.baseAddress, size: $0.count)) }
        guard ok else { throw Failure(description: String(cString: why)) }
    }

    static func newSession() -> String { UUID().uuidString.lowercased() }

    var state: SyncState {
        if unreset { return .error }
        guard let replica else { return owner == nil ? .error : .initial }
        return SyncState(rawValue: sqlpipe_replica_state(replica)) ?? .error
    }

    var isLive: Bool { state == .live }

    var seq: Int64 { replica.map { sqlpipe_replica_current_seq($0) } ?? 0 }

    // MARK: Sync

    /// The first message of a (re)connect: this replica's bucket hashes,
    /// as a one-message batch.
    func converge() throws -> Data {
        guard let replica else { throw Failure(description: "replica closed") }
        if unreset { try startOver() }
        var buf = sqlpipe_buf()
        try Self.check(sqlpipe_replica_converge(replica, &buf))
        defer { sqlpipe_free_buf(buf) }
        guard let data = buf.data, buf.len > 1 else { throw Failure(description: "converge produced nothing") }
        // [serialized message][u8 delivery]
        return SqlpipeWire.batch([Data(bytes: data, count: Int(buf.len) - 1)])
    }

    /// Start a new convergence after a failed exchange. One that fails is tried again by the next
    /// converge, which says why it cannot.
    func reset() {
        do { try startOver() }
        catch { HostLog.w("replica", "the replica could not start over: \(error)") }
    }

    private func startOver() throws {
        guard let replica else { return }
        unreset = true
        try Self.check(sqlpipe_replica_reset(replica))
        unreset = false
        session = Self.newSession()
    }

    /// One answer: its messages, whether the daemon holds more, and its tables' names when it gave them.
    typealias Answer = (data: Data, more: Bool, tables: String?)

    /// Exchanges batches with the daemon until it has nothing more to say; true when rows changed.
    /// A replica that is level asks what is new, and that question alone may be held until there is
    /// news. One that does not know which tables these are asks for their names.
    @MainActor
    func pull(_ exchange: (_ body: Data, _ held: Bool) async throws -> Answer) async throws -> Bool {
        var body = isLive || replica == nil ? Data() : try converge()
        var held = isLive
        var changed = false
        for _ in 0..<24 {
            let response = try await exchange(body, held)
            // (An answer to a sync that was given up belongs to a stream that has started over.)
            try Task.checkCancellation()
            held = false
            defer { applied() }
            if let tables = response.tables, try follow(tables) {
                // Other tables than were asked about: what came with them answers the old question.
                body = try converge()
                continue
            }
            let received = try receive(response.data)
            changed = changed || received.changed
            if let reply = received.reply {
                body = reply
            } else if state == .initial {
                body = try converge()
            } else if response.more {
                body = Data()
            } else {
                guard isLive else { throw URLError(.cannotParseResponse) }
                return changed
            }
        }
        throw URLError(.cannotParseResponse)
    }

    // MARK: The service's tables in the pad's database (PadChannels.h)

    /// Takes the service's list of its tables. True when it is not the one held: the replica is
    /// then opened again over the new list, and must converge. A list the pad cannot take, one
    /// that names a table of its own above all, changes nothing.
    private func follow(_ tables: String) throws -> Bool {
        guard let db, owner != nil else { return false }
        var why = [CChar](repeating: 0, count: 512)
        let changed = pad_follow(db, &replica, tables, &why, why.count)
        guard changed >= 0 else { throw Failure(description: String(cString: why)) }
        if changed > 0 { opened() }
        return changed > 0
    }

    /// Converge from nothing: these tables are dropped, and no other row of the pad's is touched.
    func rebuild() throws {
        guard let db, owner != nil else { return }
        defer {
            opened()
            applied()
        }
        try Self.explained { pad_forget_incoming(db, &replica, $0.text, $0.size) != 0 }
    }

    /// Copies one table of the database these were in until 2026-12-25, and says whether to call
    /// again: a step for each, so that nothing on the main thread waits for the whole conversation.
    /// The old files go when all of it is in, or when it cannot be: the service gives it again.
    func importOld(_ old: URL) -> Bool {
        guard let db, owner != nil, FileManager.default.fileExists(atPath: old.path) else { return false }
        var why = [CChar](repeating: 0, count: 512)
        // (Rows are copied under a replica only before it is first opened.)
        let more = replica == nil || importing ? pad_import(db, old.path, &why, why.count) : 0
        importing = more > 0
        if importing {
            readScope()
            applied()
            return true
        }
        if more < 0 {
            HostLog.w("replica", "the old conversation could not be moved; the service gives it again: \(String(cString: why))")
        } else {
            HostLog.i("replica", "the conversation was moved into the pad's own database")
        }
        do { try Self.explained { pad_open_replica(db, &replica, $0) != 0 } }
        catch { HostLog.w("replica", "the moved conversation could not be opened: \(error)") }
        opened()
        for suffix in ["-wal", "-shm", "-journal", ""] {
            try? FileManager.default.removeItem(atPath: old.path + suffix)
        }
        return false
    }
    private var importing = false

    /// The replica was opened again, over other tables or none.
    private func opened() {
        unreset = false
        session = Self.newSession()
        readScope()
    }

    private func readScope() {
        guard let db, owner != nil, let text = pad_service_scope(db) else { return }
        scope = String(cString: text)
        sqlite3_free(text)
    }

    func receive(_ batch: Data) throws -> Received {
        guard let replica else {
            throw Failure(description: owner == nil ? "replica closed" : "the service did not say which tables it writes")
        }
        guard !unreset else { throw Failure(description: "the replica has not started over") }
        guard batch.count >= MemoryLayout<UInt32>.size, SqlpipeWire.count(batch) > 0 else {
            return Received(reply: nil, changed: false)
        }
        var out = sqlpipe_buf()
        let before = state
        let err = batch.withUnsafeBytes { raw in
            sqlpipe_replica_handle_messages(replica, raw.bindMemory(to: UInt8.self).baseAddress, batch.count, &out)
        }
        defer { sqlpipe_free_buf(out) }
        try Self.check(err)
        let r = SqlpipeWire.handleResult(out)
        return Received(reply: r.messages.isEmpty ? nil : SqlpipeWire.batch(r.messages),
                        changed: r.changes > 0 || (before != .live && state == .live))
    }

    // MARK: SQL

    /// Rows as column → value (Int64, Double, String, Data; NULL is absent).
    func query(_ sql: String, _ args: [Any] = [], readOnly: Bool = false) throws -> [[String: Any]] {
        guard let db else { throw Failure(description: "replica closed") }
        if readOnly { return try Self.scoped(db, sql, args, scope) }
        return try Self.rows(db, sql, args)
    }

    static func scoped(_ db: OpaquePointer, _ sql: String, _ args: [Any], _ scope: String) throws -> [[String: Any]] {
        try scope.withCString { name in
            var access = pad_access(names: name, prepared: 0, triggers: 0)
            return try withUnsafeMutablePointer(to: &access) { ptr in
                guard pad_scope(db, ptr) == SQLITE_OK else { throw Failure(description: "cannot set SQL scope") }
                defer { _ = pad_scope(db, nil) }
                return try rows(db, sql, args, readOnly: !scope.hasPrefix("w"), access: ptr)
            }
        }
    }

    /// Runs one statement on any open database (a replica, or the device
    /// master) and returns its rows as column → value.
    static func rows(_ db: OpaquePointer, _ sql: String, _ args: [Any], readOnly: Bool = false, access: UnsafeMutablePointer<pad_access>? = nil) throws -> [[String: Any]] {
        let stmt = try prepare(db, sql, args, access: access)
        defer { sqlite3_finalize(stmt) }
        if readOnly && sqlite3_stmt_readonly(stmt) == 0 {
            throw Failure(description: "chat replica queries must be read-only")
        }
        var rows: [[String: Any]] = []
        let n = sqlite3_column_count(stmt)
        while true {
            let rc = sqlite3_step(stmt)
            if rc == SQLITE_DONE { break }
            guard rc == SQLITE_ROW else { throw failure(db, "query") }
            var row: [String: Any] = [:]
            for i in 0..<n {
                let name = String(cString: sqlite3_column_name(stmt, i))
                switch sqlite3_column_type(stmt, i) {
                case SQLITE_INTEGER: row[name] = sqlite3_column_int64(stmt, i)
                case SQLITE_FLOAT: row[name] = sqlite3_column_double(stmt, i)
                case SQLITE_TEXT: row[name] = String(cString: sqlite3_column_text(stmt, i))
                case SQLITE_BLOB:
                    if let p = sqlite3_column_blob(stmt, i) {
                        row[name] = Data(bytes: p, count: Int(sqlite3_column_bytes(stmt, i)))
                    }
                default: break
                }
            }
            rows.append(row)
        }
        return rows
    }

    private static let transient = unsafeBitCast(-1, to: sqlite3_destructor_type.self)

    private static func prepare(_ db: OpaquePointer, _ sql: String, _ args: [Any],
                                access: UnsafeMutablePointer<pad_access>?) throws -> OpaquePointer {
        var stmt: OpaquePointer?
        let rc = if let access { pad_prepare(db, access, sql, &stmt, nil) } else { sqlite3_prepare_v2(db, sql, -1, &stmt, nil) }
        guard rc == SQLITE_OK, let stmt else {
            var failed = failure(db, "prepare")
            if let access { failed.description += String(cString: pad_why(access, rc)) }
            throw failed
        }
        for (i, a) in args.enumerated() {
            let at = Int32(i + 1)
            switch a {
            case let v as Bool: sqlite3_bind_int64(stmt, at, v ? 1 : 0)
            case let v as Int: sqlite3_bind_int64(stmt, at, Int64(v))
            case let v as Int64: sqlite3_bind_int64(stmt, at, v)
            case let v as Double:
                if v.rounded() == v, abs(v) < Double(Int64.max) {
                    sqlite3_bind_int64(stmt, at, Int64(v))
                } else {
                    sqlite3_bind_double(stmt, at, v)
                }
            case let v as NSNumber: sqlite3_bind_double(stmt, at, v.doubleValue)
            case let v as String: sqlite3_bind_text(stmt, at, v, -1, Self.transient)
            case let v as Data:
                _ = v.withUnsafeBytes { sqlite3_bind_blob(stmt, at, $0.baseAddress, Int32(v.count), Self.transient) }
            default: sqlite3_bind_null(stmt, at)
            }
        }
        return stmt
    }

    private static func failure(_ db: OpaquePointer, _ what: String) -> Failure {
        Failure(description: "replica \(what): " + String(cString: sqlite3_errmsg(db)))
    }

    private func failure(_ what: String) -> Failure {
        Failure(description: "replica \(what): " + (db.map { String(cString: sqlite3_errmsg($0)) } ?? "closed"))
    }

    static func check(_ err: sqlpipe_error) throws {
        guard err.code != 0 else { return }
        let msg = err.msg.map { String(cString: $0) } ?? "sqlpipe error \(err.code)"
        sqlpipe_free_error(err)
        throw Failure(description: msg)
    }
}

/// sqlpipe's byte formats at the C boundary (sqlpipe_capi.h).
enum SqlpipeWire {
    /// The ends of a channel, as the one address names a message's sender (sqlpipe's PeerMessage).
    enum Sender: UInt8 { case master = 0, replica = 1 }

    /// A batch as the one address takes it: each message [u32 len][sender][body]. Nothing stays
    /// nothing: that asks a question of its own.
    static func sentAs(_ sender: Sender, _ batch: Data) -> Data {
        guard !batch.isEmpty else { return batch }
        let messages = split(batch)
        var out = Data()
        appendU32(&out, UInt32(messages.count))
        for m in messages {
            appendU32(&out, UInt32(m.count - 4 + 1))
            out.append(sender.rawValue)
            out.append(m.dropFirst(4))
        }
        return out
    }

    /// The messages of an answer that `sender` sent, as a batch.
    static func sentBy(_ sender: Sender, _ answer: Data) throws -> Data {
        let all = split(answer)
        guard answer.count >= 4, all.count == count(answer), all.allSatisfy({ $0.count >= 6 }) else {
            throw URLError(.cannotParseResponse)
        }
        return batch(all.map { [UInt8]($0) }.filter { $0[4] == sender.rawValue }.map { m in
            var plain = Data()
            appendU32(&plain, UInt32(m.count - 4 - 1))
            plain.append(contentsOf: m[5...])
            return plain
        })
    }

    /// [u32 count][message]..., each message a serialized ([u32 len][body])
    /// sqlpipe message.
    static func batch(_ messages: [Data]) -> Data {
        var out = Data()
        appendU32(&out, UInt32(messages.count))
        for m in messages { out.append(m) }
        return out
    }

    /// The messages of a batch.
    static func split(_ batch: Data) -> [Data] {
        var out: [Data] = []
        let bytes = [UInt8](batch)
        guard bytes.count >= 4 else { return out }
        let n = readU32(bytes, 0)
        var at = 4
        for _ in 0..<n {
            guard at + 4 <= bytes.count else { break }
            let total = 4 + Int(readU32(bytes, at))
            guard at + total <= bytes.count else { break }
            out.append(Data(bytes[at..<(at + total)]))
            at += total
        }
        return out
    }

    static func count(_ batch: Data) -> Int {
        let bytes = [UInt8](batch.prefix(4))
        return bytes.count == 4 ? Int(readU32(bytes, 0)) : 0
    }

    /// Reads an encoded HandleResult: [u32 n]([message][u8 delivery])...
    /// [u32 changes]... — the messages, and how many rows changed.
    static func handleResult(_ buf: sqlpipe_buf) -> (messages: [Data], changes: Int) {
        guard let p = buf.data, buf.len >= 4 else { return ([], 0) }
        let bytes = [UInt8](UnsafeBufferPointer(start: p, count: Int(buf.len)))
        var at = 0
        let n = readU32(bytes, at)
        at += 4
        var messages: [Data] = []
        for _ in 0..<n {
            guard at + 4 <= bytes.count else { return (messages, 0) }
            let total = 4 + Int(readU32(bytes, at))
            guard at + total + 1 <= bytes.count else { return (messages, 0) }
            messages.append(Data(bytes[at..<(at + total)]))
            at += total + 1
        }
        guard at + 4 <= bytes.count else { return (messages, 0) }
        return (messages, Int(readU32(bytes, at)))
    }

    /// Reads an encoded message list: [u32 n]([message][u8 delivery])...
    static func messages(_ buf: sqlpipe_buf) -> [Data] {
        guard let p = buf.data, buf.len >= 4 else { return [] }
        let bytes = [UInt8](UnsafeBufferPointer(start: p, count: Int(buf.len)))
        var at = 4
        var out: [Data] = []
        for _ in 0..<readU32(bytes, 0) {
            guard at + 4 <= bytes.count else { break }
            let total = 4 + Int(readU32(bytes, at))
            guard at + total + 1 <= bytes.count else { break }
            out.append(Data(bytes[at..<(at + total)]))
            at += total + 1
        }
        return out
    }

    private static func readU32(_ b: [UInt8], _ at: Int) -> UInt32 {
        UInt32(b[at]) | UInt32(b[at + 1]) << 8 | UInt32(b[at + 2]) << 16 | UInt32(b[at + 3]) << 24
    }

    private static func appendU32(_ out: inout Data, _ v: UInt32) {
        out.append(contentsOf: [UInt8(v & 0xff), UInt8(v >> 8 & 0xff), UInt8(v >> 16 & 0xff), UInt8(v >> 24 & 0xff)])
    }
}
