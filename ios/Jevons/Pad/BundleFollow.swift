// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CryptoKit
import Foundation

/// A decoded envelope is never an input to the VM. Only the installed resources
/// and a manifest checked against the expected publication can construct one.
struct PadBundle: Equatable {
    struct Envelope: Codable {
        let hash: String
        let entry: String
        var modules: [String: String]
    }
    let hash: String
    let modules: [String: String]
    let entry = "jevons"

    init?(_ body: Envelope, expected: String) {
        guard BundleFollow.valid(expected), body.entry == "jevons", body.modules["jevons"] != nil,
              body.hash == expected, BundleFollow.digest(body.modules) == expected else { return nil }
        hash = expected
        var source = body.modules
        source["bundle_hash"] = "return \"\(expected)\""
        modules = source
    }

    static let maxBytes = 4 << 20

    static func read(_ file: URL, limit: Int = maxBytes) throws -> Data {
        let handle = try FileHandle(forReadingFrom: file)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: limit + 1) ?? Data()
        guard data.count <= limit else { throw CocoaError(.fileReadTooLarge) }
        return data
    }

    // JSONDecoder merges repeated keys and canonically equivalent strings.
    // Inspect literal ASCII keys before decoding this two-level, string-only format.
    static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        guard data.count <= maxBytes, String(data: data, encoding: .utf8) != nil else {
            throw CocoaError(.fileReadCorruptFile)
        }
        let bytes = [UInt8](data)
        var keys = [Set<String>]()
        var i = 0
        while i < bytes.count {
            switch bytes[i] {
            case 123 where keys.count < 2: keys.append([])
            case 125 where !keys.isEmpty: keys.removeLast()
            case 34:
                i += 1
                let begin = i
                while i < bytes.count && bytes[i] != 34 {
                    if bytes[i] == 92 { i += 1 }
                    i += 1
                }
                var next = i + 1
                while next < bytes.count && [9,10,13,32].contains(bytes[next]) { next += 1 }
                if next < bytes.count && bytes[next] == 58 {
                    let name = String(decoding: bytes[begin..<i], as: UTF8.self)
                    guard BundleFollow.validName(name), !keys.isEmpty,
                          keys[keys.count-1].insert(name).inserted else { throw CocoaError(.fileReadCorruptFile) }
                }
            case 9,10,13,32,44,58: break
            default: throw CocoaError(.fileReadCorruptFile)
            }
            i += 1
        }
        return try JSONDecoder().decode(type, from: data)
    }

    static func packaged() throws -> PadBundle {
        var sources: [String: String] = [:]
        var remaining = maxBytes
        for url in Bundle.main.urls(forResourcesWithExtension: "luau", subdirectory: "bundle") ?? [] {
            let data = try read(url, limit: remaining)
            remaining -= data.count
            guard let source = String(data: data, encoding: .utf8) else { throw CocoaError(.fileReadCorruptFile) }
            sources[url.deletingPathExtension().lastPathComponent] = source
        }
        let hash = BundleFollow.digest(sources)
        guard let result = PadBundle(Envelope(hash: hash, entry: "jevons", modules: sources), expected: hash)
        else { throw CocoaError(.fileReadCorruptFile) }
        return result
    }

    private static func directory() throws -> URL {
        #if JEVONS_MAC_LAB
        let base = MacLab.directory(.applicationSupportDirectory)
        #else
        let base = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                              appropriateFor: nil, create: true)
        #endif
        var dir = base.appendingPathComponent("bundles", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try dir.setResourceValues(values)
        return dir
    }

    static func discardCache() {
        if let dir = try? directory() { try? FileManager.default.removeItem(at: dir) }
    }

    static func cached(_ expected: String) -> PadBundle? {
        guard BundleFollow.valid(expected),
              let data = try? read(directory().appendingPathComponent(expected)),
              let body = try? decode(Envelope.self, from: data) else { return nil }
        return PadBundle(body, expected: expected)
    }

    func cache() throws {
        let dir = try Self.directory()
        let data = try JSONEncoder().encode(Envelope(hash: hash, entry: entry, modules: modules))
        try data.write(to: dir.appendingPathComponent(hash), options: .atomic)
    }

    func pruneCache(keeping running: String) {
        guard let dir = try? Self.directory(), let files = try? FileManager.default.contentsOfDirectory(atPath: dir.path)
        else { return }
        for name in files where BundleFollow.valid(name) && name != running && name != hash {
            try? FileManager.default.removeItem(at: dir.appendingPathComponent(name))
        }
    }
}

struct BundleFact: Equatable, Encodable {
    var hash: String
    var kind: String
    var reason: String
    var stage: String
    var module: String
    var error: String
    var servedAt: Int64
    var until: Int64
    var count = 0

    func json() throws -> String {
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        encoder.keyEncodingStrategy = .convertToSnakeCase
        return String(decoding: try encoder.encode(self), as: UTF8.self)
    }
}

/// Only a completed write (including an unchanged row) confirms a fact.
struct BundleRecords {
    typealias Store = (String, String?) throws -> Bool
    var written: BundleFact?
    private var running: String?
    private var previousFailure: BundleFact?

    // One failed attempt may be a transient host error. A verdict requires
    // the same verified publication to fail twice at the same place.
    mutating func failure(_ bundle: PadBundle, at: Int64, stage: String, module: String?, error: String) -> BundleFact? {
        let prior = previousFailure
        previousFailure = nil
        guard !stage.isEmpty, stage != "save", !error.isEmpty else { return nil }
        if BundleFollow.timedOut(error) {
            let same = prior?.hash == bundle.hash && prior?.servedAt == at && prior?.kind == "timeout"
            let count = same ? min(Int(Int32.max), (prior?.count ?? 0) + 1) : 1
            previousFailure = BundleFact(hash: bundle.hash, kind: "timeout", reason: "", stage: stage,
                module: "", error: "", servedAt: at, until: 0, count: count)
            return previousFailure
        }
        var excerpt = error.utf8.prefix(4096)
        while String(bytes: excerpt, encoding: .utf8) == nil { excerpt = excerpt.dropLast() }
        let name = module.flatMap { $0.utf8.count <= 128 && BundleFollow.validName($0) ? $0 : nil }
        let fact = BundleFact(hash: bundle.hash, kind: "refused", reason: "", stage: stage,
            module: name ?? bundle.entry, error: String(decoding: excerpt, as: UTF8.self), servedAt: at, until: 0)
        previousFailure = fact
        return prior == fact ? fact : nil
    }
    var reported: Bool { running == nil }

    mutating func accepted(_ hash: String, now: Int64) {
        previousFailure = nil
        written = nil
        running = #"{"hash":"\#(hash)","loaded_at":\#(now)}"#
    }

    mutating func report(_ store: Store) throws {
        if let running {
            _ = try store("running_bundle", running)
            self.running = nil
        }
    }

    mutating func record(_ fact: BundleFact, _ store: Store) throws {
        _ = try store("bundle_gap/" + fact.hash, fact.json())
        written = fact
    }
}

struct BundleHold {
    var reason = ""
    var until: Int64 = 0
    var wallUntil: Int64 = 0

    mutating func observe(_ operation: String, began: Int64, wallOffset: Int64) {
        guard operation == "audio" || operation == "pairing" else {
            self = BundleHold()
            return
        }
        let end = began + (operation == "audio" ? BundleFollow.audioHoldMs : BundleFollow.pairHoldMs)
        if until == 0 || end < until {
            until = end
            wallUntil = end + wallOffset
        }
        reason = operation
    }
}

enum BundleFollow {
    static let audioHoldMs: Int64 = 300_000
    static let pairHoldMs: Int64 = 15_000
    // This clock advances through sleep and is independent of wall-clock edits.
    static var elapsed: Int64 { Int64(clock_gettime_nsec_np(CLOCK_MONOTONIC_RAW) / 1_000_000) }
    static var now: Int64 { Int64(Date().timeIntervalSince1970 * 1000) }

    static func valid(_ hash: String) -> Bool {
        hash.utf8.count == 64 && hash.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }

    enum Decision: Equatable {
        case none, fetch, load, write(BundleFact)
    }

    static func decide(served: String, at: Int64, running: String, fetching: String,
                       candidate: PadBundle?, hold: BundleHold, now: Int64, written: BundleFact?) -> Decision {
        if served.isEmpty || served == running { return .none }
        if let written, written.hash == served, written.servedAt == at, written.kind == "refused" { return .none }
        if hold.until > now {
            let fact = BundleFact(hash: served, kind: "held", reason: hold.reason, stage: "", module: "",
                                  error: "", servedAt: at, until: hold.wallUntil)
            return fact == written ? .none : .write(fact)
        }
        if candidate?.hash == served { return .load }
        return fetching == served ? .none : .fetch
    }

    static func timedOut(_ message: String?) -> Bool {
        message?.contains("time limit exceeded (") == true
    }

    static let clearGaps = "DELETE FROM pad_state WHERE pad_id=? AND key GLOB 'bundle_gap/*' AND key<>?"
    static let replace = """
        INSERT INTO pad_state (pad_id,key,value,at) VALUES (?,?,?,?)
        ON CONFLICT(pad_id,key) DO UPDATE SET value=excluded.value, at=excluded.at
        WHERE pad_state.value IS NOT excluded.value
        """

    static func validName(_ name: String) -> Bool {
        !name.isEmpty && name.utf8.allSatisfy { (97...122).contains($0) || (48...57).contains($0) || $0 == 95 }
    }

    static func digest(_ modules: [String: String]) -> String {
        var clean: [String: String] = [:]
        for (name, source) in modules where name != "bundle_hash" {
            guard validName(name) else { return "" }
            clean[name] = source
        }
        let data = Data(canonical(clean).utf8)
        return SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }

    static func canonical(_ modules: [String: String]) -> String {
        var out = "{"
        var first = true
        for key in modules.keys.sorted() {
            if !first { out += "," }
            first = false
            out += quote(key) + ":" + quote(modules[key] ?? "")
        }
        return out + "}"
    }

    static func quote(_ s: String) -> String {
        var o = "\""
        for ch in s.unicodeScalars {
            switch ch {
            case "\"": o += "\\\""
            case "\\": o += "\\\\"
            case "\u{0008}": o += "\\b"
            case "\u{000c}": o += "\\f"
            case "\n": o += "\\n"
            case "\r": o += "\\r"
            case "\t": o += "\\t"
            case "&": o += "\\u0026"
            case "<": o += "\\u003c"
            case ">": o += "\\u003e"
            default:
                if ch.value < 0x20 || ch.value == 0x2028 || ch.value == 0x2029 {
                    o += String(format: "\\u%04x", ch.value)
                } else {
                    o.append(Character(ch))
                }
            }
        }
        return o + "\""
    }
}
