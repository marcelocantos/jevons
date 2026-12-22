// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CryptoKit
import Foundation

// A process-only key. A persisted envelope cannot open the next process's
// view. The read key never crosses the native/Luau boundary.
struct LocationReader {
    private let secret = P256.KeyAgreement.PrivateKey()
    var publicKey: String { secret.publicKey.derRepresentation.base64EncodedString() }

    enum Failure: Error { case unavailable }

    func open(_ envelope: String, id: String, until: Int64, now: Int64) throws -> SymmetricKey {
        guard until > now, id.utf8.count == 22, id.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-" || $0 == "_") }),
              let data = Data(base64Encoded: envelope), data.count == 91 + 12 + 32 + 16 else { throw Failure.unavailable }
        let peer = try P256.KeyAgreement.PublicKey(derRepresentation: data.prefix(91))
        let shared = try secret.sharedSecretFromKeyAgreement(with: peer)
        let key = shared.hkdfDerivedSymmetricKey(using: SHA256.self, salt: Data(),
            sharedInfo: Data("jevons-live-location/v1/pad-reader".utf8), outputByteCount: 32)
        let sealed = try AES.GCM.SealedBox(combined: data.dropFirst(91))
        return SymmetricKey(data: try AES.GCM.open(sealed, using: key, authenticating: Data("\(id):\(until)".utf8)))
    }

    static func position(_ data: Data, key: SymmetricKey, id: String, until: Int64, now: Int64) throws -> [String: Any] {
        guard now < until, data.count == 189, data.first == 1 else { throw Failure.unavailable }
        let body = try AES.GCM.open(AES.GCM.SealedBox(combined: data.dropFirst()), using: key, authenticating: Data(id.utf8))
        struct Fix: Decodable {
            let s: String
            let at, until, seq, every: Int64
            let lat, lon, acc: Double
        }
        let p = try JSONDecoder().decode(Fix.self, from: body)
        guard p.s == "live", p.until == until, p.seq > 0, p.at > 0, p.at <= until, p.every > 0, p.acc >= 0,
              abs(p.lat) <= 90, abs(p.lon) <= 180 else { throw Failure.unavailable }
        return ["lat": p.lat, "lon": p.lon, "acc": p.acc, "at": p.at, "every": p.every, "seq": p.seq]
    }

    func read(id: String, until: Int64, envelope: String) async throws -> [String: Any] {
        func now() -> Int64 { Int64(Date().timeIntervalSince1970 * 1000) }
        let key = try open(envelope, id: id, until: until, now: now())
        #if targetEnvironment(simulator) && JEVONS_SIM_LAB
        guard let port = UInt16(ProcessInfo.processInfo.environment["LAB_RELAY_PORT"] ?? ""), port >= 49152 else {
            throw Failure.unavailable
        }
        let origin = "http://127.0.0.1:\(port)"
        #else
        let origin = "https://share-relay.open-share-host.workers.dev"
        #endif
        guard let url = URL(string: origin + "/b/" + id) else { throw Failure.unavailable }
        let config = URLSessionConfiguration.ephemeral
        config.urlCache = nil
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.timeoutIntervalForRequest = 8
        let session = URLSession(configuration: config, delegate: NoRedirect(), delegateQueue: nil)
        defer { session.invalidateAndCancel() }
        let (bytes, response) = try await session.bytes(from: url)
        if (response as? HTTPURLResponse)?.statusCode == 404 { return ["gone": true] }
        guard (response as? HTTPURLResponse)?.statusCode == 200 else { throw Failure.unavailable }
        var data = Data()
        for try await byte in bytes {
            guard data.count < 189 else { throw Failure.unavailable }
            data.append(byte)
        }
        return try Self.position(data, key: key, id: id, until: until, now: now())
    }

    private final class NoRedirect: NSObject, URLSessionTaskDelegate {
        func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
            completionHandler(nil)
        }
    }
}
