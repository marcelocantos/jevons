// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What a sqlpipe call that fails does to the pad's two sync directions: PadReplica, after a reset that
// fails, and OutgoingRows (DeviceSync.swift), after a flush that fails or a round overtaken by a
// reconnection. Their own code over the real sqlpipe, whose calls fail on demand
// (scripts/sqlpipe_faults.cpp). The daemon is a peer of the same library.

import CSqlpipe
import Foundation

/// The one thing DeviceSync.swift asks of the app's client.
@MainActor
final class DaemonClient {
    var background = false
    struct Failure: Error { let status: Int }
    enum Pipe: String { case device, chat, mic, words }
    let padToken: String? = "lab"
    var answer: (Data) async throws -> Data = { _ in Data(count: 4) }
    func pipe(_ kind: Pipe, _ body: Data, session: String) async throws -> (data: Data, more: Bool) {
        (try await answer(body), false)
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
    init() throws {
        sqlite3_open(":memory:", &db)
        sqlite3_exec(db, ddl, nil, nil, nil)
        try PadReplica.check(sqlpipe_master_new(db, sqlpipe_master_config(), &master))
    }
    func write(_ text: String) { sqlite3_exec(db, "INSERT INTO message (text) VALUES ('\(text)')", nil, nil, nil) }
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
    func poll() async throws { _ = try await pad.pull { (try daemon.answer($0), false) } }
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
    func send() async throws -> Bool { try await rows.send(to: client, kind: .device, session: "lab") }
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

@MainActor
func run() async {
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
