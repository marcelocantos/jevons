// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreGraphics
import UIKit
import SwiftUI

/// Reading values that came back from Luau. Modules hand the host loosely
/// typed tables (NSDictionary/NSArray of NSNumber/NSString); these
/// helpers turn a missing or mistyped field into nil instead of a crash,
/// because a module is code an agent may have just written.
enum PadValue {
    static func dict(_ v: Any?) -> [String: Any]? {
        v as? [String: Any]
    }

    /// A list; an empty Luau table arrives as an empty dictionary.
    static func list(_ v: Any?) -> [Any] {
        if let a = v as? [Any] { return a }
        return []
    }

    static func num(_ v: Any?) -> Double? {
        switch v {
        case let n as NSNumber:
            return n.doubleValue
        case let d as Double:
            return d
        case let i as Int:
            return Double(i)
        default:
            return nil
        }
    }

    static func cg(_ v: Any?) -> CGFloat? {
        num(v).map { CGFloat($0) }
    }

    static func str(_ v: Any?) -> String? {
        v as? String
    }

    static func bool(_ v: Any?) -> Bool {
        (v as? NSNumber)?.boolValue ?? false
    }

    static func nums(_ v: Any?) -> [CGFloat] {
        list(v).compactMap(cg)
    }

    /// "#RRGGBB" or "#RRGGBBAA".
    static func color(_ v: Any?) -> Color? {
        guard let s = v as? String else { return nil }
        return color(hex: s)
    }

    static func color(hex s: String) -> Color? {
        var hex = s.trimmingCharacters(in: .whitespaces)
        guard hex.hasPrefix("#") else { return nil }
        hex.removeFirst()
        guard hex.count == 6 || hex.count == 8, let value = UInt64(hex, radix: 16) else { return nil }
        let hasAlpha = hex.count == 8
        let r = Double((value >> (hasAlpha ? 24 : 16)) & 0xFF) / 255
        let g = Double((value >> (hasAlpha ? 16 : 8)) & 0xFF) / 255
        let b = Double((value >> (hasAlpha ? 8 : 0)) & 0xFF) / 255
        let a = hasAlpha ? Double(value & 0xFF) / 255 : 1
        return Color(.sRGB, red: r, green: g, blue: b, opacity: a)
    }

    /// Chrome colours: semantic names, or hex.
    /// "#RRGGBBAA" for a colour a widget hands back (colour pickers).
    static func hex(_ c: Color) -> String {
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        UIColor(c).getRed(&r, green: &g, blue: &b, alpha: &a)
        let v = [r, g, b, a].map { Int((min(1, max(0, $0)) * 255).rounded()) }
        return String(format: "#%02X%02X%02X%02X", v[0], v[1], v[2], v[3])
    }

    /// The colour of words light enough to need a dark surface under them:
    /// white, or a light hex. Not "primary", which follows the appearance.
    static func lightWords(_ v: Any?) -> Color? {
        guard let s = v as? String, let c = s == "white" ? .white : color(hex: s) else { return nil }
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        UIColor(c).getRed(&r, green: &g, blue: &b, alpha: &a)
        return 0.299 * r + 0.587 * g + 0.114 * b > 0.75 ? c : nil
    }

    static func uiColor(_ v: Any?) -> Color? {
        switch v as? String {
        case "primary": return .primary
        case "secondary": return .secondary
        case "tertiary": return Color(.tertiaryLabel)
        case "accent": return .accentColor
        case "orange": return .orange
        case "red": return .red
        case "green": return .green
        case "white": return .white
        case "black": return .black
        case "blue": return .blue
        case "yellow": return .yellow
        case "purple": return .purple
        case "pink": return .pink
        case "gray", "grey": return .gray
        case "clear": return .clear
        case "background": return Color(.systemBackground)
        case "secondary_background": return Color(.secondarySystemBackground)
        case "grouped_background": return Color(.systemGroupedBackground)
        case "separator": return Color(.separator)
        default: return color(v)
        }
    }
}
