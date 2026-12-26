// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI
import UIKit

/// One drawable thing from a module's display list,
/// parsed once into a ready-to-draw path so redraws do no parsing.
struct DrawOp {
    enum Kind {
        /// A path, stroked and/or filled.
        case shape(Path)
        /// Freehand ink: runs of segments that share a width, so a long
        /// stroke is a handful of path strokes rather than one per sample.
        case runs([(path: Path, width: CGFloat)])
        case text(TextOp)
        case image(ImageOp)
        /// Nested ops under a transform and an optional clip. With
        /// `screenUnits`, the ops are measured in screen points from the
        /// group's own origin, whatever the zoom (`units = "screen"`).
        case group([DrawOp], transform: CGAffineTransform, clip: Path?, screenUnits: Bool)
    }

    struct ImageOp {
        var rect: CGRect
        var source: ImageSource
        /// "fit" (letterbox), "fill" (crop) or "stretch".
        var fit: String
        var corner: CGFloat
        /// The part of the image shown, in its unit coordinates (0…1);
        /// that part fills `rect`. nil = the whole image, placed by `fit`.
        var crop: CGRect?
    }

    /// Solid colour or gradient.
    enum Paint {
        case color(Color)
        case linear(Gradient, start: CGPoint, end: CGPoint)
        case radial(Gradient, center: CGPoint, start: CGFloat, end: CGFloat)

        var shading: GraphicsContext.Shading {
            switch self {
            case .color(let c): return .color(c)
            case .linear(let g, let a, let b): return .linearGradient(g, startPoint: a, endPoint: b)
            case .radial(let g, let c, let r0, let r1): return .radialGradient(g, center: c, startRadius: r0, endRadius: r1)
            }
        }

        var color: Color? {
            if case .color(let c) = self { return c }
            return nil
        }
    }

    struct TextOp {
        var text: String
        var origin: CGPoint
        var box: CGSize?
        var size: CGFloat
        var font: String
        var weight: String
        var align: String
        var valign: String
    }

    var kind: Kind
    var stroke: Paint?
    var width: CGFloat = 1
    var fill: Paint?
    var cap: CGLineCap = .round
    var join: CGLineJoin = .round
    var dash: [CGFloat] = []
    var alpha: Double = 1
    var blend: GraphicsContext.BlendMode = .normal
    var shadow: (color: Color, radius: CGFloat, x: CGFloat, y: CGFloat)?
}

enum DisplayList {
    /// Parses a display list. Unknown or malformed ops are skipped: one
    /// bad entry from a module costs that entry, not the whole object.
    static func parse(_ value: Any?) -> [DrawOp] {
        items(value).compactMap { op($0) }
    }

    /// Objects a display list said it depends on (connectors read the
    /// objects they join).
    static func deps(_ value: Any?) -> [String] {
        // A Luau table with both list items and a `deps` field arrives as
        // a dictionary keyed "1", "2", … plus "deps".
        guard let d = value as? [String: Any] else { return [] }
        return PadValue.list(d["deps"]).compactMap { $0 as? String }
    }

    /// Normalises a list that may have arrived as a dictionary because it
    /// also carried named fields (see `deps`).
    static func items(_ value: Any?) -> [Any] {
        if let a = value as? [Any] { return a }
        guard let d = value as? [String: Any] else { return [] }
        return d.keys.compactMap { Int($0) }.sorted().compactMap { d[String($0)] }
    }

    static func op(_ raw: Any) -> DrawOp? {
        guard let m = raw as? [String: Any], let name = m["op"] as? String else { return nil }
        let n = { (k: String) -> CGFloat? in PadValue.cg(m[k]) }
        var kind: DrawOp.Kind
        switch name {
        case "rect":
            guard let x = n("x"), let y = n("y"), let w = n("w"), let h = n("h") else { return nil }
            let r = n("r") ?? 0
            let rect = CGRect(x: x, y: y, width: w, height: h)
            kind = .shape(r > 0 ? Path(roundedRect: rect, cornerRadius: r) : Path(rect))
        case "ellipse":
            guard let x = n("x"), let y = n("y"), let w = n("w"), let h = n("h") else { return nil }
            kind = .shape(Path(ellipseIn: CGRect(x: x, y: y, width: w, height: h)))
        case "circle":
            guard let x = n("x"), let y = n("y"), let r = n("r") else { return nil }
            kind = .shape(Path(ellipseIn: CGRect(x: x - r, y: y - r, width: 2 * r, height: 2 * r)))
        case "line":
            guard let x1 = n("x1"), let y1 = n("y1"), let x2 = n("x2"), let y2 = n("y2") else { return nil }
            var p = Path()
            p.move(to: CGPoint(x: x1, y: y1))
            p.addLine(to: CGPoint(x: x2, y: y2))
            kind = .shape(p)
        case "path":
            guard let p = pathData(m["d"]) else { return nil }
            kind = .shape(p)
        case "polyline":
            let flat = PadValue.nums(m["pts"])
            guard flat.count >= 4 else { return nil }
            let pts = stride(from: 0, to: flat.count - 1, by: 2).map { CGPoint(x: flat[$0], y: flat[$0 + 1]) }
            let widths = PadValue.nums(m["widths"])
            if widths.count == pts.count - 1 {
                kind = .runs(runs(pts, widths))
            } else {
                var p = Path()
                p.addLines(pts)
                kind = .shape(p)
            }
        case "text":
            guard let x = n("x"), let y = n("y") else { return nil }
            let box: CGSize? = (n("w") != nil && n("h") != nil) ? CGSize(width: n("w")!, height: n("h")!) : nil
            kind = .text(DrawOp.TextOp(
                text: (m["text"] as? String) ?? "",
                origin: CGPoint(x: x, y: y),
                box: box,
                size: n("size") ?? 16,
                font: (m["font"] as? String) ?? "default",
                weight: (m["weight"] as? String) ?? "regular",
                align: (m["align"] as? String) ?? "left",
                valign: (m["valign"] as? String) ?? "top"))
        case "image":
            guard let x = n("x"), let y = n("y"), let w = n("w"), let h = n("h"),
                  let src = ImageSource(m) else { return nil }
            var crop: CGRect?
            if let c = m["crop"] as? [String: Any], let cx = PadValue.cg(c["x"]), let cy = PadValue.cg(c["y"]),
               let cw = PadValue.cg(c["w"]), let ch = PadValue.cg(c["h"]), cw > 0, ch > 0 {
                crop = CGRect(x: cx, y: cy, width: cw, height: ch)
            }
            kind = .image(DrawOp.ImageOp(
                rect: CGRect(x: x, y: y, width: w, height: h), source: src,
                fit: (m["fit"] as? String) ?? "fit", corner: n("r") ?? 0, crop: crop))
        case "group":
            kind = .group(parse(m["ops"]), transform: transform(m), clip: clip(m["clip"]),
                          screenUnits: (m["units"] as? String) == "screen")
        default:
            return nil
        }
        var op = DrawOp(kind: kind)
        if case .text = kind {
            op.fill = .color(PadValue.color(m["color"]) ?? .primary)
        } else {
            op.stroke = paint(m["stroke"])
            op.fill = paint(m["fill"])
        }
        op.blend = blendMode(m["blend"] as? String)
        op.width = n("width") ?? 1
        op.alpha = PadValue.num(m["alpha"]) ?? 1
        op.dash = PadValue.nums(m["dash"])
        switch m["cap"] as? String {
        case "butt": op.cap = .butt
        case "square": op.cap = .square
        default: op.cap = .round
        }
        switch m["join"] as? String {
        case "miter": op.join = .miter
        case "bevel": op.join = .bevel
        default: op.join = .round
        }
        if let s = m["shadow"] as? [String: Any], let c = PadValue.color(s["color"]) {
            op.shadow = (c, PadValue.cg(s["radius"]) ?? 4, PadValue.cg(s["x"]) ?? 0, PadValue.cg(s["y"]) ?? 0)
        }
        return op
    }

    /// "#RRGGBB[AA]", or a gradient:
    /// {linear = {x1, y1, x2, y2}, stops = {...}} /
    /// {radial = {x, y, r0, r1}, stops = {...}}, where stops is a list of
    /// colours (evenly spaced) or of {offset, color}.
    static func paint(_ v: Any?) -> DrawOp.Paint? {
        if let c = PadValue.color(v) { return .color(c) }
        guard let m = v as? [String: Any] else { return nil }
        var stops: [Gradient.Stop] = []
        let raw = PadValue.list(m["stops"])
        for (i, s) in raw.enumerated() {
            if let c = PadValue.color(s) {
                stops.append(.init(color: c, location: raw.count > 1 ? CGFloat(i) / CGFloat(raw.count - 1) : 0))
            } else if let pair = s as? [Any], pair.count == 2, let at = PadValue.cg(pair[0]), let c = PadValue.color(pair[1]) {
                stops.append(.init(color: c, location: at))
            } else if let d = s as? [String: Any], let at = PadValue.cg(d["offset"]), let c = PadValue.color(d["color"]) {
                stops.append(.init(color: c, location: at))
            }
        }
        guard !stops.isEmpty else { return nil }
        let g = Gradient(stops: stops)
        let num = { (d: [String: Any], k: String) -> CGFloat in PadValue.cg(d[k]) ?? 0 }
        if let l = m["linear"] as? [String: Any] {
            return .linear(g, start: CGPoint(x: num(l, "x1"), y: num(l, "y1")), end: CGPoint(x: num(l, "x2"), y: num(l, "y2")))
        }
        if let r = m["radial"] as? [String: Any] {
            return .radial(g, center: CGPoint(x: num(r, "x"), y: num(r, "y")), start: num(r, "r0"), end: num(r, "r1"))
        }
        return nil
    }

    /// translate = {x, y}, then rotate (radians) and scale (n or {x, y}),
    /// both about origin = {x, y}.
    static func transform(_ m: [String: Any]) -> CGAffineTransform {
        var t = CGAffineTransform.identity
        if let tr = m["translate"] as? [String: Any] {
            t = t.translatedBy(x: PadValue.cg(tr["x"]) ?? 0, y: PadValue.cg(tr["y"]) ?? 0)
        }
        let o = m["origin"] as? [String: Any]
        let ox = PadValue.cg(o?["x"]) ?? 0, oy = PadValue.cg(o?["y"]) ?? 0
        t = t.translatedBy(x: ox, y: oy)
        if let r = PadValue.cg(m["rotate"]) { t = t.rotated(by: r) }
        if let k = PadValue.cg(m["scale"]) {
            t = t.scaledBy(x: k, y: k)
        } else if let k = m["scale"] as? [String: Any] {
            t = t.scaledBy(x: PadValue.cg(k["x"]) ?? 1, y: PadValue.cg(k["y"]) ?? 1)
        }
        return t.translatedBy(x: -ox, y: -oy)
    }

    /// {x, y, w, h, r?} or path data.
    static func clip(_ v: Any?) -> Path? {
        if let m = v as? [String: Any], let x = PadValue.cg(m["x"]), let y = PadValue.cg(m["y"]),
           let w = PadValue.cg(m["w"]), let h = PadValue.cg(m["h"]) {
            let rect = CGRect(x: x, y: y, width: w, height: h)
            let r = PadValue.cg(m["r"]) ?? 0
            return r > 0 ? Path(roundedRect: rect, cornerRadius: r) : Path(rect)
        }
        return v is [Any] ? pathData(v) : nil
    }

    static func blendMode(_ s: String?) -> GraphicsContext.BlendMode {
        switch s {
        case "multiply": return .multiply
        case "screen": return .screen
        case "overlay": return .overlay
        case "darken": return .darken
        case "lighten": return .lighten
        case "color_dodge": return .colorDodge
        case "color_burn": return .colorBurn
        case "soft_light": return .softLight
        case "hard_light": return .hardLight
        case "difference": return .difference
        case "exclusion": return .exclusion
        case "hue": return .hue
        case "saturation": return .saturation
        case "color": return .color
        case "luminosity": return .luminosity
        case "clear": return .clear
        case "copy": return .copy
        case "source_in": return .sourceIn
        case "source_out": return .sourceOut
        case "source_atop": return .sourceAtop
        case "destination_over": return .destinationOver
        case "destination_in": return .destinationIn
        case "destination_out": return .destinationOut
        case "destination_atop": return .destinationAtop
        case "xor": return .xor
        case "plus_darker": return .plusDarker
        case "plus_lighter": return .plusLighter
        default: return .normal
        }
    }

    /// SVG-like path data as a flat list: "M", x, y, "L", x, y, "Q", …, "Z".
    static func pathData(_ value: Any?) -> Path? {
        let d = PadValue.list(value)
        var p = Path()
        var i = 0
        func take(_ count: Int) -> [CGFloat]? {
            guard i + count <= d.count else { return nil }
            let vals = d[i..<(i + count)].compactMap(PadValue.cg)
            guard vals.count == count else { return nil }
            i += count
            return vals
        }
        while i < d.count {
            guard let cmd = d[i] as? String else { return nil }
            i += 1
            switch cmd {
            case "M":
                guard let v = take(2) else { return nil }
                p.move(to: CGPoint(x: v[0], y: v[1]))
            case "L":
                guard let v = take(2) else { return nil }
                p.addLine(to: CGPoint(x: v[0], y: v[1]))
            case "Q":
                guard let v = take(4) else { return nil }
                p.addQuadCurve(to: CGPoint(x: v[2], y: v[3]), control: CGPoint(x: v[0], y: v[1]))
            case "C":
                guard let v = take(6) else { return nil }
                p.addCurve(to: CGPoint(x: v[4], y: v[5]),
                           control1: CGPoint(x: v[0], y: v[1]),
                           control2: CGPoint(x: v[2], y: v[3]))
            case "Z":
                p.closeSubpath()
            default:
                return nil
            }
        }
        return p
    }

    /// Widths are quantised so neighbouring segments share a path.
    static let widthQuantum: CGFloat = 0.25

    static func runs(_ pts: [CGPoint], _ widths: [CGFloat]) -> [(path: Path, width: CGFloat)] {
        var out: [(path: Path, width: CGFloat)] = []
        var current = Path()
        var currentWidth: CGFloat = -1
        for i in 1..<pts.count {
            let w = (widths[i - 1] / widthQuantum).rounded() * widthQuantum
            if w != currentWidth {
                if currentWidth > 0 { out.append((current, currentWidth)) }
                current = Path()
                current.move(to: pts[i - 1])
                currentWidth = w
            }
            current.addLine(to: pts[i])
        }
        if currentWidth > 0 { out.append((current, currentWidth)) }
        return out
    }

    /// Where the whole image is drawn so that its crop (or, without one,
    /// its fit) lands in the op's rect.
    static func imageRect(_ natural: CGSize, _ im: DrawOp.ImageOp) -> CGRect {
        guard let c = im.crop else { return ImageCache.placement(natural, in: im.rect, fit: im.fit) }
        let w = im.rect.width / c.width, h = im.rect.height / c.height
        return CGRect(x: im.rect.minX - c.minX * w, y: im.rect.minY - c.minY * h, width: w, height: h)
    }

    /// The size text takes when drawn with the same font a text op uses:
    /// {size, font = "rounded"|"mono"|"default", weight, width = wrap width}.
    /// host.measure_text: {width, height, lines, baseline} of a text op of
    /// this style, from the font the op is drawn with.
    static func measureText(_ text: String, _ m: [String: Any]) -> [String: Any] {
        let box = measure(text, m)
        let font = uiFont(m)
        return ["width": box.width, "height": box.height,
                "lines": max(1, Int((box.height / font.lineHeight).rounded())), "baseline": ceil(font.ascender)]
    }

    static func measure(_ text: String, _ m: [String: Any]) -> CGSize {
        let font = uiFont(m)
        let wrap = (PadValue.cg(m["width"]).flatMap { $0 > 0 ? $0 : nil }) ?? .greatestFiniteMagnitude
        let r = (text as NSString).boundingRect(
            with: CGSize(width: wrap, height: .greatestFiniteMagnitude),
            options: [.usesLineFragmentOrigin, .usesFontLeading], attributes: [.font: font], context: nil)
        return CGSize(width: ceil(r.width), height: ceil(r.height))
    }

    /// The font a text op of this style is drawn in.
    static func uiFont(_ m: [String: Any]) -> UIFont {
        let size = PadValue.cg(m["size"]) ?? 16
        let weight: UIFont.Weight
        switch m["weight"] as? String {
        case "bold": weight = .bold
        case "semibold": weight = .semibold
        case "medium": weight = .medium
        default: weight = .regular
        }
        var font = UIFont.systemFont(ofSize: size, weight: weight)
        let design: UIFontDescriptor.SystemDesign? = switch m["font"] as? String {
        case "rounded": .rounded
        case "mono": .monospaced
        default: nil
        }
        if let design, let d = font.fontDescriptor.withDesign(design) {
            font = UIFont(descriptor: d, size: size)
        }
        return font
    }

    static func font(_ t: DrawOp.TextOp) -> Font {
        let weight: Font.Weight
        switch t.weight {
        case "bold": weight = .bold
        case "semibold": weight = .semibold
        case "medium": weight = .medium
        default: weight = .regular
        }
        switch t.font {
        case "rounded": return .system(size: t.size, weight: weight, design: .rounded)
        case "mono": return .system(size: t.size, weight: weight, design: .monospaced)
        default: return .system(size: t.size, weight: weight)
        }
    }

    /// How many screen points one unit spans under t: the length of a
    /// unit step through it. The camera scales uniformly, so either axis
    /// gives the same answer.
    static func screenScale(of t: CGAffineTransform) -> CGFloat {
        hypot(t.a, t.b)
    }

    static func draw(_ ops: [DrawOp], in ctx: inout GraphicsContext) {
        for op in ops {
            if let shadow = op.shadow {
                ctx.drawLayer { layer in
                    layer.addFilter(.shadow(color: shadow.color, radius: shadow.radius, x: shadow.x, y: shadow.y))
                    drawOne(op, in: &layer)
                }
            } else {
                drawOne(op, in: &ctx)
            }
        }
    }

    private static func drawOne(_ op: DrawOp, in ctx: inout GraphicsContext) {
        let (opacity, blend) = (ctx.opacity, ctx.blendMode)
        ctx.opacity = opacity * op.alpha
        ctx.blendMode = op.blend
        defer { (ctx.opacity, ctx.blendMode) = (opacity, blend) }
        switch op.kind {
        case .shape(let path):
            if let fill = op.fill { ctx.fill(path, with: fill.shading) }
            if let stroke = op.stroke {
                ctx.stroke(path, with: stroke.shading,
                           style: StrokeStyle(lineWidth: op.width, lineCap: op.cap, lineJoin: op.join, dash: op.dash))
            }
        case .runs(let runs):
            guard let stroke = op.stroke else { return }
            for run in runs {
                ctx.stroke(run.path, with: stroke.shading,
                           style: StrokeStyle(lineWidth: run.width, lineCap: op.cap, lineJoin: op.join))
            }
        case .image(let im):
            guard let ui = ImageCache.shared.image(im.source) else { return }
            var inner = ctx
            if im.corner > 0 || im.fit == "fill" || im.crop != nil {
                inner.clip(to: Path(roundedRect: im.rect, cornerRadius: im.corner))
            }
            inner.draw(Image(uiImage: ui), in: Self.imageRect(ui.size, im))
        case .group(let children, let transform, let clip, let screenUnits):
            var inner = ctx
            inner.concatenate(transform)
            if screenUnits {
                // Undo whatever scale the camera and enclosing groups put
                // on the group's origin, keeping their rotation, so a
                // handle is the same size on screen at any zoom.
                let k = screenScale(of: inner.transform)
                if k > 0 { inner.scaleBy(x: 1 / k, y: 1 / k) }
            }
            if let clip { inner.clip(to: clip) }
            draw(children, in: &inner)
        case .text(let t):
            let resolved = ctx.resolve(Text(t.text).font(font(t)).foregroundColor(op.fill?.color ?? .primary))
            let limit = t.box ?? CGSize(width: 10_000, height: 10_000)
            let size = resolved.measure(in: limit)
            var origin = t.origin
            if let box = t.box {
                switch t.align {
                case "center": origin.x += (box.width - size.width) / 2
                case "right", "trailing": origin.x += box.width - size.width
                default: break
                }
                switch t.valign {
                case "center": origin.y += (box.height - size.height) / 2
                case "bottom": origin.y += box.height - size.height
                default: break
                }
            }
            ctx.draw(resolved, in: CGRect(origin: origin, size: size))
        }
    }
}

/// host.draw_image: a display list as a PNG, drawn by the code that draws a
/// `drawing` node, with nothing of the screen in it.
@MainActor
enum DrawnImage {
    /// The most pixels a drawn picture may have.
    static let mostPixels: CGFloat = 24e6
    /// How long a drawing waits for the pictures in it, and between looks.
    static let wait: Duration = .seconds(15), look: Duration = .milliseconds(60)

    /// Whether every picture these ops draw is here; one that is not is asked for.
    static func ready(_ ops: [DrawOp]) -> Bool {
        var all = true
        for op in ops {
            switch op.kind {
            case .image(let im): if ImageCache.shared.image(im.source) == nil { all = false }
            case .group(let children, _, _, _): if !ready(children) { all = false }
            default: break
            }
        }
        return all
    }

    static func make(_ spec: [String: Any]) async -> [String: Any] {
        guard let w = PadValue.cg(spec["width"]), let h = PadValue.cg(spec["height"]), w > 0, h > 0 else {
            return ["error": "nothing to draw"]
        }
        let ops = DisplayList.parse(spec["ops"])
        let until = ContinuousClock.now + wait
        while !ready(ops) {
            if ContinuousClock.now > until { return ["error": "a picture in it did not load"] }
            try? await Task.sleep(for: look)
        }
        let background = PadValue.color(spec["background"]) ?? .clear
        let scheme: ColorScheme = UITraitCollection.current.userInterfaceStyle == .dark ? .dark : .light
        let renderer = ImageRenderer(content: Canvas { ctx, _ in DisplayList.draw(ops, in: &ctx) }
            .frame(width: w, height: h)
            .background(background)
            .environment(\.colorScheme, scheme))
        renderer.scale = min(max(PadValue.cg(spec["scale"]) ?? 2, 0.1), (mostPixels / (w * h)).squareRoot())
        guard let image = renderer.uiImage else { return ["error": "it could not be drawn"] }
        do {
            return ["image": try Media.image(image, maxPixels: 0, png: true, filename: spec["filename"] as? String ?? "jevons.png")]
        } catch let e as MediaError {
            return e.answer
        } catch {
            return ["error": error.localizedDescription]
        }
    }
}
