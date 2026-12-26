// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// The only HTTP operations are the three bootstrap calls, sqlpipe batches
/// a direct voice session's credential (DirectVoice) and the answer to an
/// agent's secret prompt (SecretAnswer), neither of which goes through
/// sqlpipe. Every other operation originates in the device outbox.
@MainActor
final class DaemonClient {
    static let origin: URL = {
        #if JEVONS_MAC_LAB
        return MacLab.origin
        #elseif targetEnvironment(simulator) && JEVONS_SIM_LAB
        return SimLab.origin
        #else
        guard let value = Bundle.main.object(forInfoDictionaryKey: "JevonsOrigin") as? String,
              let base = URL(string: value), base.scheme == "https", base.host != nil else {
            fatalError("Missing Jevons service address")
        }
        HostLog.secretURL(base)
        return base
        #endif
    }()

    static let session = URLSession(configuration: .ephemeral, delegate: RefusesRedirects(), delegateQueue: nil)
    let padToken: String?
    init(_ token: String?) { padToken = token }
    struct Failure: Error { let status: Int }
    /// sync: the pad's database, both ways; mic and words: one listen's.
    enum Pipe: String { case sync, mic, words }

    private func exchange(_ path: String, query: [URLQueryItem] = [], data: Data? = nil,
                          replica: String? = nil, anyStatus: Bool = false,
                          timeout: TimeInterval = 15, wait: String? = nil, tables: String? = nil) async throws -> (Data, HTTPURLResponse) {
        var url = Self.origin.appendingPathComponent(path)
        if !query.isEmpty { url.append(queryItems: query) }
        var request = URLRequest(url: url, timeoutInterval: timeout)
        // The service refuses pairing requests a web page could forge; this
        // header marks the native client.
        request.setValue("ios", forHTTPHeaderField: "X-Jevons-Client")
        if let padToken { request.setValue(padToken, forHTTPHeaderField: PadToken.header) }
        if let replica { request.setValue(replica, forHTTPHeaderField: "X-Jevons-Replica") }
        if let wait { request.setValue(wait, forHTTPHeaderField: "X-Jevons-Wait") }
        if let tables { request.setValue(tables, forHTTPHeaderField: Self.tablesHeader) }
        if let data {
            request.httpMethod = "POST"
            request.httpBody = data
            request.setValue(replica == nil ? "application/json" : "application/octet-stream", forHTTPHeaderField: "Content-Type")
        }
        let (reply, response) = try await replica == nil
            ? Self.bounded(Self.session, request, limit: path == "v1/pad/bundle" ? PadBundle.maxBytes : Self.bootstrapLimit)
            : Self.session.data(for: request)
        try Task.checkCancellation()
        guard let http = response as? HTTPURLResponse else { throw URLError(.badServerResponse) }
        guard anyStatus || (200..<300).contains(http.statusCode) else { throw Failure(status: http.statusCode) }
        return (reply, http)
    }

    private static let bootstrapLimit = 256 << 10

    // Stream away from the main actor. Content-Length alone cannot bound a
    // compressed response or a response without a declared length.
    nonisolated private static func bounded(_ session: URLSession, _ request: URLRequest, limit: Int) async throws -> (Data, URLResponse) {
        let (bytes, response) = try await session.bytes(for: request)
        guard response.expectedContentLength <= limit else {
            bytes.task.cancel()
            throw URLError(.dataLengthExceedsMaximum)
        }
        var data = Data()
        for try await byte in bytes {
            if data.count == limit {
                bytes.task.cancel()
                throw URLError(.dataLengthExceedsMaximum)
            }
            data.append(byte)
        }
        return (data, response)
    }

    /// The most a voice credential answer may be.
    static let maxCredentialBytes = 64 << 10
    /// Each voice call's limit: every one is on a path someone waits on.
    static let credentialTimeout: TimeInterval = 5, reportTimeout: TimeInterval = 2.5

    /// A direct voice session's credential (internal/service/credential.go):
    /// the status and body whatever the status, for DirectVoice alone to read.
    func voiceCredential(_ ask: [String: Any]) async throws -> (status: Int, body: Data) {
        let (data, response) = try await exchange("v1/voice/credential", data: JSONSerialization.data(withJSONObject: ask), anyStatus: true,
                                                timeout: Self.credentialTimeout)
        guard data.count <= Self.maxCredentialBytes else { throw URLError(.dataLengthExceedsMaximum) }
        return (response.statusCode, data)
    }

    /// The answer to an agent's secret prompt (SecretAnswer): the status and the service's
    /// reply whatever the status. The body holds the values; nothing here keeps or logs it.
    func secretAnswer(_ body: Data) async throws -> (status: Int, reply: Data) {
        let (data, response) = try await exchange(SecretAnswer.path, data: body, anyStatus: true, timeout: SecretAnswer.timeout)
        guard data.count <= SecretAnswer.maxReplyBytes else { throw URLError(.dataLengthExceedsMaximum) }
        return (response.statusCode, data)
    }

    /// This host's account of a recognition grant it used (DirectVoice.report): the status only.
    func voiceDictation(_ report: [String: Any]) async throws -> Int {
        let (_, response) = try await exchange("v1/voice/dictation", data: JSONSerialization.data(withJSONObject: report), anyStatus: true,
                                         timeout: Self.reportTimeout)
        return response.statusCode
    }

    /// A staged picture (GET /v1/thread/attachment). The path is the op's url, query included.
    func image(_ path: String) async throws -> Data {
        guard path.hasPrefix("/v1/thread/attachment?"), !path.contains(".."), !path.contains("\\"),
              var parts = URLComponents(url: Self.origin, resolvingAgainstBaseURL: false) else {
            throw URLError(.badURL)
        }
        let halves = path.split(separator: "?", maxSplits: 1, omittingEmptySubsequences: false)
        parts.path = String(halves[0])
        parts.query = halves.count == 2 ? String(halves[1]) : nil
        guard let url = parts.url else { throw URLError(.badURL) }
        var request = URLRequest(url: url, timeoutInterval: 15)
        request.setValue("ios", forHTTPHeaderField: "X-Jevons-Client")
        if let padToken { request.setValue(padToken, forHTTPHeaderField: PadToken.header) }
        let (data, response) = try await Self.bounded(Self.session, request, limit: Media.sendImageBytes)
        guard let http = response as? HTTPURLResponse, (200..<300).contains(http.statusCode),
              http.mimeType?.hasPrefix("image/") == true, !data.isEmpty else {
            throw URLError(.badServerResponse)
        }
        return data
    }

    func bundle() async throws -> PadBundle.Envelope? {
        let (data, response) = try await exchange("v1/pad/bundle")
        if response.statusCode == 204 { return nil }
        let bundle = try await Task.detached { try PadBundle.decode(PadBundle.Envelope.self, from: data) }.value
        guard bundle.entry == "jevons", bundle.modules["jevons"] != nil else { throw URLError(.cannotParseResponse) }
        return bundle
    }

    func status() async throws -> [String: Any] {
        let (data, _) = try await exchange("v1/status")
        guard let status = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw URLError(.cannotParseResponse)
        }
        return status
    }

    /// Trades a pairing code (none: this device's place on the tailnet) for the pad's token. The
    /// reply is read into an Outcome here and goes no further whole.
    func pair(_ code: String, pad: String, name: String) async -> Pairing.Outcome {
        guard let body = Pairing.body(code: code, pad: pad, name: name),
              let (data, response) = try? await exchange(code.isEmpty ? Pairing.tailnetPath : Pairing.codePath, data: body,
                                                         anyStatus: true, timeout: Pairing.timeout) else { return .unreachable }
        return Pairing.Outcome(status: response.statusCode, reply: data, code: code, redact: HostLog.redact)
    }

    var background = false

    /// Names the tables its sender writes: the pad's own, or the service's.
    private static let tablesHeader = "X-Jevons-Tables"

    /// held: the answer may wait until there is news. tables: the pad's own, when this is about them.
    func pipe(_ kind: Pipe, _ body: Data, session: String, held: Bool, tables: String?) async throws -> PadReplica.Answer {
        let wait = held ? (background ? "background" : "active") : nil
        let (data, response) = try await exchange("v1/pipe/" + kind.rawValue, data: body, replica: session,
                                                  timeout: wait == nil ? 15 : 110, wait: wait, tables: tables)
        // Bound polling against a service rolled back to before held reads.
        if wait != nil && response.value(forHTTPHeaderField: "X-Jevons-Wait") == nil && data.count == 4 {
            try await Task.sleep(for: .seconds(5))
        }
        guard data.count >= MemoryLayout<UInt32>.size else { throw URLError(.cannotParseResponse) }
        return (data, response.value(forHTTPHeaderField: "X-Jevons-Pipe-More") == "1",
                response.value(forHTTPHeaderField: Self.tablesHeader))
    }

    /// `session` is read for each request: a converge can start a new one.
    func pull(_ replica: PadReplica, kind: Pipe, session: @autoclosure () -> String) async throws -> Bool {
        try await replica.pull { body, held in
            guard kind == .sync else { return try await self.pipe(kind, body, session: session(), held: false, tables: nil) }
            let sent = SqlpipeWire.sentAs(.replica, body)
            let answer = try await self.pipe(kind, sent, session: session(), held: held, tables: nil)
            return (try SqlpipeWire.sentBy(.master, answer.data), answer.more, answer.tables)
        }
    }
}

final class RefusesRedirects: NSObject, URLSessionTaskDelegate {
    func urlSession(
        _ session: URLSession, task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        completionHandler(nil)
    }
}
