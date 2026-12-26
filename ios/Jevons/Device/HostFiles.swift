// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import UniformTypeIdentifiers

/// File handles. The same contract as the Android host's
/// HostFiles.java.
///
/// A handle is an opaque string naming one file in the app's caches. Media
/// that used to cross the Luau VM as base64 can travel as a handle instead:
/// the bytes stay in the host, and the module passes the handle to whatever
/// takes it next (an upload, a share, a viewer). Handle files expire a day
/// after they were made.
enum HostFiles {
    static let handlePrefix = "file:"
    /// The most a module may read into the VM in one call.
    static let maxRead = 8 * 1024 * 1024
    static let lifetime: TimeInterval = 24 * 60 * 60

    private static var handles: URL {
        #if JEVONS_MAC_LAB
        let caches = MacLab.directory(.cachesDirectory)
        #else
        let caches = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
        #endif
        return caches.appendingPathComponent("handles")
    }

    // MARK: Handles

    /// The file a handle names, or nil when it names none.
    /// A handle names one regular file, never a directory or a symlink,
    /// inside its own folder.
    static func file(_ handle: Any?) -> URL? {
        guard let h = handle as? String, h.hasPrefix(handlePrefix) else { return nil }
        let id = String(h.dropFirst(handlePrefix.count))
        guard !id.isEmpty, id != ".", id != "..", !id.contains("/"), !id.contains("\\"), !id.contains(".."),
              !id.contains("\0") else { return nil }
        let dir = handles.appendingPathComponent(id)
        guard let inside = try? FileManager.default.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil),
              inside.count == 1 else { return nil }
        let url = inside[0]
        guard let values = try? url.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey]),
              values.isRegularFile == true, values.isSymbolicLink != true,
              url.deletingLastPathComponent().standardizedFileURL.path == dir.standardizedFileURL.path
        else { return nil }
        return url
    }

    /// A file name with nothing that could leave its folder or hide: no
    /// separators, no control characters, not "." or "..", not empty, and
    /// not starting with a dot; at most 200 characters.
    static func safeName(_ name: String) -> String {
        var out = String(name.unicodeScalars.map { c -> Character in
            if c == "/" || c == "\\" || c == ":" || c.properties.generalCategory == .control { return "_" }
            return Character(c)
        })
        while out.hasPrefix(".") { out.removeFirst() }
        if out.count > maxNameLength { out = String(out.suffix(maxNameLength)) }
        return out.isEmpty ? "file" : out
    }
    static let maxNameLength = 200
    /// The most a file copied or downloaded into a handle may be.
    static let maxFileBytes = 512 << 20

    /// A new, empty handle file with this name.
    static func create(named name: String) throws -> URL {
        let dir = handles.appendingPathComponent(UUID().uuidString.lowercased())
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir.appendingPathComponent(safeName(name))
    }

    static func size(_ url: URL) -> Int {
        ((try? FileManager.default.attributesOfItem(atPath: url.path))?[.size] as? NSNumber)?.intValue ?? 0
    }

    /// {file = handle, mime, size, filename}: what a module is given in
    /// place of {data, ...}.
    static func describe(_ url: URL, mime: String? = nil) -> [String: Any] {
        ["file": handlePrefix + url.deletingLastPathComponent().lastPathComponent,
         "mime": mime ?? Media.mime(forFile: url), "size": size(url), "filename": url.lastPathComponent]
    }

    static func stat(_ handle: Any?) -> [String: Any]? {
        file(handle).map { describe($0) }
    }

    static func release(_ handle: Any?) {
        guard let url = file(handle) else { return }
        try? FileManager.default.removeItem(at: url.deletingLastPathComponent())
    }

    static func make(_ data: Data, filename: String?, mime: String) throws -> [String: Any] {
        let url = try create(named: Media.filename(filename, mime: mime))
        try data.write(to: url)
        return describe(url, mime: mime)
    }

    /// A new handle file holding a copy of another file, at most
    /// maxFileBytes, and only a regular file.
    static func copy(_ source: URL) throws -> [String: Any] {
        let scoped = source.startAccessingSecurityScopedResource()
        defer { if scoped { source.stopAccessingSecurityScopedResource() } }
        let values = try source.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
        guard values.isRegularFile == true, values.isSymbolicLink != true else {
            throw CocoaError(.fileReadUnsupportedScheme, userInfo: [NSLocalizedDescriptionKey: "not a file"])
        }
        if let n = values.fileSize, n > maxFileBytes {
            throw CocoaError(.fileReadTooLarge, userInfo: [NSLocalizedDescriptionKey: "larger than \(maxFileBytes >> 20) MB"])
        }
        let url = try create(named: source.lastPathComponent)
        do {
            try FileManager.default.copyItem(at: source, to: url)
        } catch {
            try? FileManager.default.removeItem(at: url.deletingLastPathComponent())
            throw error
        }
        return describe(url)
    }

    /// host.file_read(handle, {offset?, length?}) -> {data = base64, eof}.
    static func read(_ handle: Any?, _ options: [String: Any]) -> [String: Any] {
        guard let url = file(handle), let h = try? FileHandle(forReadingFrom: url) else { return ["error": "no such file"] }
        defer { try? h.close() }
        let total = size(url)
        let offset = min(total, max(0, Int(PadValue.num(options["offset"]) ?? 0)))
        let length = min(maxRead, max(0, Int(PadValue.num(options["length"]) ?? Double(maxRead))))
        do {
            try h.seek(toOffset: UInt64(offset))
            let data = try h.read(upToCount: length) ?? Data()
            return ["data": data.base64EncodedString(), "eof": offset + data.count >= total]
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    /// Removes handle files older than a day. Called at launch.
    static func prune() {
        let cutoff = Date().addingTimeInterval(-lifetime)
        let dirs = (try? FileManager.default.contentsOfDirectory(at: handles, includingPropertiesForKeys: [.contentModificationDateKey])) ?? []
        for dir in dirs {
            let modified = (try? dir.resourceValues(forKeys: [.contentModificationDateKey]))?.contentModificationDate
            if let modified, modified < cutoff { try? FileManager.default.removeItem(at: dir) }
        }
    }

    /// A result on its way to a module that asked for handles: every media
    /// table in it ({data, mime, ...}) becomes {file, mime, size, ...}.
    static func toHandles(_ value: Any) -> Any {
        if let list = value as? [Any] { return list.map(toHandles) }
        guard let m = value as? [String: Any] else { return value }
        if let b64 = m["data"] as? String, let mime = m["mime"] as? String,
           let data = Data(base64Encoded: b64, options: .ignoreUnknownCharacters),
           let made = try? make(data, filename: m["filename"] as? String, mime: mime) {
            var out = m
            out["data"] = nil
            out.merge(made) { _, new in new }
            return out
        }
        return m.mapValues(toHandles)
    }

    /// An argument on its way to a call that takes media: every
    /// {file = handle} without data gains the file's bytes, so calls
    /// written for {data} take handles unchanged.
    static func inflate(_ value: Any) -> Any {
        if let list = value as? [Any] { return list.map(inflate) }
        guard let m = value as? [String: Any] else { return value }
        var out = m.mapValues(inflate)
        if m["data"] == nil, let url = file(m["file"]), size(url) <= Media.maxBytes, let data = try? Data(contentsOf: url) {
            out["data"] = data.base64EncodedString()
            if out["mime"] == nil { out["mime"] = Media.mime(forFile: url) }
            if out["filename"] == nil { out["filename"] = url.lastPathComponent }
        }
        return out
    }

    // MARK: Disk space

    static var space: [String: Any] {
        let values = try? URL(fileURLWithPath: NSHomeDirectory()).resourceValues(forKeys: [.volumeAvailableCapacityForImportantUsageKey, .volumeTotalCapacityKey])
        return ["free": Double(values?.volumeAvailableCapacityForImportantUsage ?? 0), "total": Double(values?.volumeTotalCapacity ?? 0)]
    }
}
