// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import ObjectiveC
import SwiftUI
import UIKit
import UIKit.UIGestureRecognizerSubclass

/// A node of a module's view tree.
///
/// This file is a bridge, not a design: it maps what the module describes
/// onto SwiftUI and decides nothing itself. Every node keeps its
/// raw fields; the renderer reads what its type needs, and the common
/// modifiers (frame, padding, background, …) apply to every type alike.
final class ViewNode: Identifiable, ObservableObject, Equatable {
    static func == (lhs: ViewNode, rhs: ViewNode) -> Bool { lhs === rhs }

    // Keep the latest complete bridge value for comparison and inspection.
    // SwiftUI observes only the local properties and child identities. A
    // changed descendant does not invalidate this container.
    private(set) var m: [String: Any]
    @Published private(set) var content: NodeContent
    var id: String { content.id }
    var type: String { content.type }
    var children: [ViewNode] { content.children }

    init(type: String, m: [String: Any], children: [ViewNode], index: Int) {
        self.m = m
        content = NodeContent(type: type, m: m, children: children, index: index)
    }

    static func parse(_ value: Any?, index: Int = 0, reusing old: ViewNode? = nil) -> ViewNode? {
        guard let raw = value as? NSDictionary else { return nil }
        if let old, raw.isEqual(old.m as NSDictionary) { return old }
        guard let m = value as? [String: Any], let type = m["type"] as? String else { return nil }
        guard let old, old.type == type, old.m["id"] as? String == m["id"] as? String else {
            return ViewNode(type: type, m: m, children: parseList(m["children"], reusing: nil), index: index)
        }
        let children = parseList(m["children"], reusing: old.children)
        let next = NodeContent(type: type, m: m, children: children, index: index, reusing: old.content)
        old.m = m
        if next != old.content { old.content = next }
        return old
    }

    fileprivate static func parseList(_ value: Any?, reusing old: [ViewNode]?) -> [ViewNode] {
        let values = PadValue.list(value)
        guard !values.isEmpty else { return [] }
        // Match named siblings across insertions, deletion and reordering.
        // Anonymous layout wrappers have only their structural slot. Never
        // let such a slot match a named widget, even with the same spelling.
        var named: [String: ViewNode] = [:]
        for child in old ?? [] {
            if let name = child.m["id"] as? String { named[name] = child }
        }
        return values.enumerated().compactMap { index, value in
            let previous: ViewNode?
            if let name = (value as? NSDictionary)?["id"] as? String {
                previous = named.removeValue(forKey: name)
            } else if let old, index < old.count, old[index].m["id"] == nil {
                previous = old[index]
            } else {
                previous = nil
            }
            return parse(value, index: index, reusing: previous)
        }
    }

}

/// The inputs to one body. A child in a named field follows the very
/// same rule as a child in a stack. Keep all non-view data (including
/// actions, presentation options and drawing operations) in the comparison.
struct NodeContent: Equatable {
    let type: String
    let id: String
    var actionID: String { id }
    let children: [ViewNode]
    let m: [String: Any]
    private var fields: [String: ViewNode] = [:]
    private var toolbars: [String: [ViewNode]] = [:]

    static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.children == rhs.children && lhs.fields == rhs.fields && lhs.toolbars == rhs.toolbars
            && (lhs.m as NSDictionary).isEqual(rhs.m as NSDictionary)
    }

    init(type: String, m: [String: Any], children: [ViewNode], index: Int, reusing old: Self? = nil) {
        self.type = type
        self.children = children
        id = m["id"] as? String ?? "\(type).\(index)"
        var local = m
        local["children"] = nil
        for key in ["content", "icon"] where m[key] is NSDictionary {
            if let node = ViewNode.parse(m[key], reusing: old?.fields[key]) {
                fields[key] = node
                local[key] = nil
            }
        }
        for key in ["sheet", "popover"] {
            guard var spec = m[key] as? [String: Any] else { continue }
            let prior = old?.m[key] as? NSDictionary
            let same = spec["id"] as? String == prior?["id"] as? String
            fields[key] = ViewNode.parse(spec.removeValue(forKey: "node"), reusing: same ? old?.fields[key] : nil)
            local[key] = spec
        }
        if type == "navigation" {
            for key in ["leading", "trailing"] {
                toolbars[key] = ViewNode.parseList(local.removeValue(forKey: key), reusing: old?.toolbars[key])
            }
        }
        self.m = local
    }

    func node(_ key: String) -> ViewNode? { fields[key] }
    func toolbar(_ key: String) -> [ViewNode] { toolbars[key] ?? [] }

    func string(_ k: String) -> String? { m[k] as? String }
    func num(_ k: String) -> Double? { PadValue.num(m[k]) }
    func cg(_ k: String) -> CGFloat? { PadValue.cg(m[k]) }
    func bool(_ k: String) -> Bool { PadValue.bool(m[k]) }
    /// The node says false outright (absent is not false).
    func isFalse(_ k: String) -> Bool { (m[k] as? NSNumber).map { !$0.boolValue } ?? false }

    /// A number, {top, leading, bottom, trailing} or {vertical, horizontal}.
    static func insets(_ v: Any?) -> EdgeInsets? {
        if let n = PadValue.cg(v) { return EdgeInsets(top: n, leading: n, bottom: n, trailing: n) }
        let a = PadValue.nums(v)
        if a.count == 4 { return EdgeInsets(top: a[0], leading: a[1], bottom: a[2], trailing: a[3]) }
        if a.count == 2 { return EdgeInsets(top: a[0], leading: a[1], bottom: a[0], trailing: a[1]) }
        return nil
    }

    /// A length, or "infinity" (fill the available space).
    func length(_ k: String) -> CGFloat? {
        if (m[k] as? String) == "infinity" { return .infinity }
        return cg(k)
    }
}

/// What the module's `view()` returns.
struct ChromeTree {
    /// The whole screen.
    var root: ViewNode?

    static let empty = ChromeTree()

    init() {}

    init(_ value: Any?, reusing old: ViewNode? = nil) {
        guard let m = value as? [String: Any] else { return }
        root = ViewNode.parse(m["root"], reusing: old)
    }

    static func alignment(_ s: String?) -> Alignment {
        switch s {
        case "topLeading": return .topLeading
        case "top": return .top
        case "topTrailing": return .topTrailing
        case "leading": return .leading
        case "center": return .center
        case "trailing": return .trailing
        case "bottom": return .bottom
        case "bottomTrailing": return .bottomTrailing
        case "bottomLeading": return .bottomLeading
        default: return .center
        }
    }
}

/// Renders a view node. Widgets report to `onAction(id, value)`.
/// The navigation bar's item geometry with its shared glass capsule
/// (iOS 26), measured on iPhone and iPad, portrait and landscape, both
/// hands: items sit in slots at least 36pt wide, centred, 16pt apart, the
/// outermost slot 14pt from the screen edge. With the capsule hidden, a
/// row in a single toolbar item reproduces it; the bar then leaves the
/// row 4pt nearer the edge on either side, which the insets put back.
enum ToolbarGlass {
    static let slotMinWidth: CGFloat = 36
    static let slotGap: CGFloat = 16
    static let leadingInset: CGFloat = 4
    static let trailingInset: CGFloat = 4
}

/// A runtime owns one route to its *current* action handler. Other callers
/// get a new route per closure, so swapping a handler always invalidates.
final class NodeAction {
    let send: (String, Any?) -> Void
    init(_ send: @escaping (String, Any?) -> Void) { self.send = send }
    func callAsFunction(_ id: String, _ value: Any?) { send(id, value) }
}

struct NodeView: View, Equatable {
    private nonisolated let identity: (ObjectIdentifier, ObjectIdentifier)

    nonisolated static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.identity == rhs.identity
    }

    init(node: ViewNode, onAction: NodeAction) {
        self.source = node
        self.onAction = onAction
        identity = (ObjectIdentifier(node), ObjectIdentifier(onAction))
    }

    init(node: ViewNode, onAction: @escaping (String, Any?) -> Void) {
        self.init(node: node, onAction: NodeAction(onAction))
    }

    @ObservedObject private var source: ViewNode
    private var node: NodeContent { source.content }
    let onAction: NodeAction
    /// Which text field of this node has the keyboard (host.field).
    @FocusState private var fieldFocus: String?
    /// Whether a secret field has the keyboard, which disables every other text field.
    @ObservedObject private var fields = FieldCommands.shared

    var body: some View {
        content
            .modifier(NodeModifiers(node: node, onAction: onAction))
    }

    private func children(_ nodes: [ViewNode]) -> some View {
        ForEach(nodes) { NodeView(node: $0, onAction: onAction) }
    }

    @ToolbarContentBuilder
    private func toolbarGroup(_ key: String, placement: ToolbarItemPlacement) -> some ToolbarContent {
        let items = node.toolbar(key)
        if #available(iOS 26.0, *), node.bool("hide_toolbar_group_background") {
            // Without the shared capsule the system spaces a group's items
            // differently on each side (and differently again by item
            // width), so per-item padding cannot put them back. One item
            // holding a row lays them out as the capsule did: each in a
            // slot at least `slotMinWidth` wide, centred, `slotGap` apart.
            if !items.isEmpty {
                ToolbarItem(placement: placement) {
                    HStack(spacing: ToolbarGlass.slotGap) {
                        ForEach(items) { item in
                            NodeView(node: item, onAction: onAction)
                                .frame(minWidth: ToolbarGlass.slotMinWidth)
                        }
                    }
                    .fixedSize()
                    .padding(key == "leading" ? .leading : .trailing,
                             key == "leading" ? ToolbarGlass.leadingInset : ToolbarGlass.trailingInset)
                }
                .sharedBackgroundVisibility(.hidden)
            }
        } else {
            ToolbarItemGroup(placement: placement) {
                ForEach(items) { NodeView(node: $0, onAction: onAction) }
            }
        }
    }

    @ViewBuilder
    private var content: some View {
        let n = node
        switch n.type {
        case "vstack":
            VStack(alignment: Self.hAlign(n.string("align")), spacing: n.cg("spacing")) { children(n.children) }
        case "hstack":
            if n.bool("animate_children") {
                AnimatedRow(node: n, onAction: onAction)
            } else {
                HStack(alignment: Self.vAlign(n.string("align")), spacing: n.cg("spacing")) { children(n.children) }
            }
        case "zstack":
            // A child that states its own `frame_align` sits where that says within the stack (as the
            // Android host places it by gravity); the rest sit by the stack's `align`.
            if n.children.contains(where: { $0.m["frame_align"] is String }) {
                PlacedStack(fallback: n.string("align")) {
                    ForEach(n.children) { child in
                        NodeView(node: child, onAction: onAction).layoutValue(key: PlacedStack.Place.self, value: child.m["frame_align"] as? String)
                    }
                }
            } else {
                ZStack(alignment: ChromeTree.alignment(n.string("align"))) { children(n.children) }
            }
        case "scroll":
            if n.string("anchor") == "bottom" {
                BottomAnchoredScroll(node: n, onAction: onAction)
            } else if (n.string("axis") ?? "vertical") == "vertical" && n.m["reveal_token"] != nil {
                RevealScroll(node: n, onAction: onAction)
            } else {
                ScrollView(Self.axes(n.string("axis")), showsIndicators: !n.bool("hide_indicators")) {
                    if n.string("axis") == "horizontal" {
                        HStack(spacing: n.cg("spacing")) { children(n.children) }
                    } else {
                        VStack(alignment: Self.hAlign(n.string("align")), spacing: n.cg("spacing")) { children(n.children) }
                    }
                }
                // `clip = false`: what it holds may draw outside it (a
                // chip dipping below its row as it changes place).
                .scrollClipDisabled(n.m["clip"] as? Bool == false)
            }
        case "grid":
            LazyVGrid(columns: Self.columns(n), spacing: n.cg("spacing")) { children(n.children) }
        case "form":
            if n.m["reveal_token"] != nil {
                RevealScroll(node: n, onAction: onAction)
            } else {
                Form { children(n.children) }
            }
        case "list":
            List { children(n.children) }
        case "section":
            Section {
                // `card_tint`: the rows washed with a translucent colour (a
                // part of a page a link named).
                children(n.children).listRowBackground(PadValue.color(n.m["card_tint"]).map { tint in
                    ZStack { Color(.secondarySystemGroupedBackground); tint }
                })
            } header: {
                if let h = n.string("header") { Text(h) }
            } footer: {
                if let f = n.string("footer") { Text(f) }
            }
        case "navigation":
            NavigationStack {
                VStack(spacing: 0) { children(n.children) }
                    .navigationTitle(n.string("title") ?? "")
                    .navigationBarTitleDisplayMode(n.string("title_mode") == "large" ? .large : .inline)
                    .toolbar {
                        toolbarGroup("leading", placement: .cancellationAction)
                        toolbarGroup("trailing", placement: .confirmationAction)
                    }
            }
        case "text":
            Self.text(n)
                .lineLimit(n.num("lines").map { Int($0) })
                .multilineTextAlignment(Self.textAlign(n.string("align")))
        case "label":
            if let icon = n.node("icon") {
                Label { Text(n.string("title") ?? "") } icon: { NodeView(node: icon, onAction: onAction) }
            } else {
                Label(n.string("title") ?? "", systemImage: n.string("icon") ?? "")
            }
        case "map":
            NativeMap(node: n)
        case "image":
            ImageNode(node: n)
        case "button":
            button(n)
        case "menu":
            menu(n)
        case "toggle":
            Toggle(n.string("title") ?? "", isOn: Binding(
                get: { n.bool("value") },
                set: { onAction(n.actionID, $0) }))
        case "slider":
            slider(n)
        case "stepper":
            Stepper(n.string("title") ?? "", value: Binding(
                get: { n.num("value") ?? 0 },
                set: { onAction(n.actionID, $0) }),
                in: (n.num("min") ?? -Double.infinity)...(n.num("max") ?? Double.infinity),
                step: n.num("step") ?? 1)
        case "text_field":
            textField(n)
        case "secret_field":
            secretField(n)
        case "picker":
            picker(n)
        case "color_picker":
            ColorPicker(n.string("title") ?? "", selection: Binding(
                get: { PadValue.color(n.m["value"]) ?? .black },
                set: { onAction(n.actionID, PadValue.hex($0)) }),
                supportsOpacity: n.bool("opacity"))
        case "progress":
            if let v = n.num("value") {
                ProgressView(n.string("title") ?? "", value: v, total: n.num("total") ?? 1)
            } else {
                ProgressView(n.string("title") ?? "")
            }
        case "link":
            // A node marked https_only carries an address an agent gave (secrets.luau).
            if let raw = n.string("url"), let u = URL(string: raw), Self.webLink(u),
               !n.bool("https_only") || SecretAnswer.safeLink(raw) {
                Link(n.string("title") ?? u.absoluteString, destination: u)
            } else if let title = n.string("title") {
                Text(title)
            }
        case "spacer":
            Spacer(minLength: n.cg("min"))
        case "divider":
            Divider()
        case "level_meter":
            LevelMeterNode(bars: Int(n.num("bars") ?? 7), inner: n.num("inner") ?? 12, dot: n.num("dot") ?? 4,
                           reach: n.num("reach") ?? 11.5, tint: PadValue.color(n.m["tint"]) ?? .accentColor,
                           over: n.num("over") ?? 1.5, full: n.num("full") ?? 0.45,
                           period: n.num("period") ?? 3, counting: n.bool("counting"))
        case "drawing":
            // A display list in the node's own coordinates (points).
            DrawingNode(ops: DisplayList.parse(n.m["ops"]))
                .modifier(Pointable(node: n, onAction: onAction))
        default:
            EmptyView()
        }
    }

    @ViewBuilder
    private func button(_ n: NodeContent) -> some View {
        let b = Button(role: n.string("role") == "destructive" ? .destructive : n.string("role") == "cancel" ? .cancel : nil) {
            // The owner's tap on an approval button, which alone lets an approval begin, and only
            // by what this activation runs (StepUp.tapped).
            let approval = n.bool("fingerprint")
            if approval { StepUp.tapped() }
            defer { if approval { StepUp.tapDone() } }
            onAction(n.actionID, nil)
        } label: {
            #if targetEnvironment(macCatalyst)
            buttonLabel(n)
                .lineLimit(nil)
                .fixedSize(horizontal: false, vertical: true)
            #else
            buttonLabel(n)
            #endif
        }
        #if targetEnvironment(macCatalyst)
        .fixedSize(horizontal: false, vertical: true)
        #endif
        switch n.string("style") {
        case "plain": b.buttonStyle(.plain)
        case "borderless": b.buttonStyle(.borderless)
        case "prominent": b.buttonStyle(.borderedProminent)
        case "bordered": b.buttonStyle(.bordered)
        default: b
        }
    }

    @ViewBuilder
    private func buttonLabel(_ n: NodeContent) -> some View {
        if let content = n.node("content") {
            NodeView(node: content, onAction: onAction)
        } else if let icon = n.node("icon") {
            if let title = n.string("title") {
                Label { Text(title) } icon: { NodeView(node: icon, onAction: onAction) }
            } else {
                NodeView(node: icon, onAction: onAction)
            }
        } else if let icon = n.string("icon") {
            if let title = n.string("title") {
                Label(title, systemImage: icon)
            } else {
                Image(systemName: icon).frame(width: n.cg("icon_size"), height: n.cg("icon_size"))
            }
        } else {
            Text(n.string("title") ?? "")
        }
    }

    @ViewBuilder
    private func menu(_ n: NodeContent) -> some View {
        let options = Self.options(n)
        let selected = n.string("selected")
        let m = Menu {
            ForEach(options, id: \.value) { option in
                Button {
                    onAction(n.actionID, option.value)
                } label: {
                    if option.value == selected {
                        Label(option.title, systemImage: "checkmark")
                    } else if let icon = option.icon {
                        Label(option.title, systemImage: icon)
                    } else {
                        Text(option.title)
                    }
                }
            }
        } label: {
            if let content = n.node("content") {
                NodeView(node: content, onAction: onAction)
            } else if let icon = n.node("icon") {
                NodeView(node: icon, onAction: onAction)
            } else if let icon = n.string("icon") {
                Image(systemName: icon).frame(width: n.cg("icon_size"), height: n.cg("icon_size"))
            } else {
                Text(n.string("title") ?? "")
            }
        }
        switch n.string("style") {
        case "bordered": m.buttonStyle(.bordered)
        case "borderless": m.buttonStyle(.borderless)
        case "prominent": m.buttonStyle(.borderedProminent)
        default: m
        }
    }

    @ViewBuilder
    private func slider(_ n: NodeContent) -> some View {
        let range = (n.num("min") ?? 0)...(n.num("max") ?? 1)
        let value = Binding(get: { n.num("value") ?? range.lowerBound }, set: { onAction(n.actionID, $0) })
        if let step = n.num("step") {
            Slider(value: value, in: range, step: step) { Text(n.string("title") ?? "") }
        } else {
            Slider(value: value, in: range) { Text(n.string("title") ?? "") }
        }
    }

    /// What iOS may fill into a field. `autofill = false` (a secret card's
    /// field, 🎯T176) offers no saved password: a SecureField otherwise
    /// invites password AutoFill whatever else is said, and only a content
    /// type turns that off; a one-time code is the type that suggests no
    /// password (a code the system received may still be offered, which is
    /// what such a card asks for). Otherwise the system decides.
    static func contentType(_ n: NodeContent) -> UITextContentType? {
        n.isFalse("autofill") ? .oneTimeCode : nil
    }

    /// An input for an agent's secret prompt (SecretAnswer). What is typed stays in
    /// SecretFields: the module hears only whether the field is filled, never the text, and
    /// the field offers no suggestions, autofill or keyboard learning.
    @ViewBuilder
    private func secretField(_ n: NodeContent) -> some View {
        let id = n.actionID
        let text = SecretFields.shared.binding(id) { filled in onAction(id, filled) }
        Group {
            if n.isFalse("secret") {
                TextField(n.string("placeholder") ?? "", text: text)
            } else {
                SecureField(n.string("placeholder") ?? "", text: text)
            }
        }
        // Return, for a field with one thing to do next (submit = true).
        .onSubmit { if n.bool("submit") { onAction(id + ".submit", nil) } }
        .textInputAutocapitalization(.never)
        .autocorrectionDisabled(true)
        .textContentType(.oneTimeCode)
        .background { CardFieldMarker() }
        .keyboardType(.asciiCapable)
        .font(.body.monospaced())
        .privacySensitive()
        .textFieldStyle(.roundedBorder)
        // No key leaves the card for another text field: while a secret field has the keyboard
        // every other text field is disabled (FieldCommands.keepsKeyboard), so Tab, Shift+Tab,
        // Return's next field, the arrows and the system's focus engine have nowhere to go.
        // Tab does nothing at all; Return ends editing and leaves no keyboard to type into.
        .onKeyPress(.tab) { .handled }
        // While it has the keyboard no module moves it (FieldCommands).
        .focused($fieldFocus, equals: id)
        .onChange(of: fieldFocus) { _, now in FieldCommands.shared.secret(id, focused: now == id) }
        .onDisappear { FieldCommands.shared.secret(id, focused: false) }
    }

    @ViewBuilder
    private func textField(_ n: NodeContent) -> some View {
        let text = Binding(get: { TypedText.shared.ahead(n.actionID) ?? n.string("value") ?? "" }, set: {
            // Nothing typed while a secret field has the keyboard is this field's: it reaches the
            // module only if the keyboard got here by a way SecretKeyboard has yet to undo.
            if FieldCommands.shared.keepsKeyboard { return }
            TypedText.shared.typed(n.actionID, $0)
            onAction(n.actionID, $0)
        })
        let field = Group {
            if n.bool("secure") {
                SecureField(n.string("placeholder") ?? "", text: text)
            } else if #available(iOS 18, macCatalyst 18, *), n.bool("events") {
                SelectionField(node: n, text: text, onAction: onAction)
            } else if n.bool("multiline"), let most = n.num("lines").map({ max(1, Int($0)) }) {
                // Grows with what is typed, up to `lines`, then scrolls.
                TextField(n.string("placeholder") ?? "", text: text, axis: .vertical)
                    .lineLimit(1...most)
            } else {
                TextField(n.string("placeholder") ?? "", text: text, axis: n.bool("multiline") ? .vertical : .horizontal)
            }
        }
        .onSubmit { onAction(n.actionID + ".submit", text.wrappedValue) }
        .keyboardType(Self.keyboard(n.string("keyboard")))
        .textInputAutocapitalization(n.bool("autocapitalize") ? .sentences : .never)
        .autocorrectionDisabled(!n.bool("autocorrect"))
        .textContentType(Self.contentType(n))
        // A finger on the message box is reported as "<id>.tap", alongside the field taking
        // focus: a module dictating into the box takes it as the owner wanting to edit (voice.luau).
        .simultaneousGesture(TapGesture().onEnded {
            if n.actionID == "chat.draft" || n.bool("events") { onAction(n.actionID + ".tap", nil) }
        })
        // The events a field reports when its node asks (events = true), and
        // host.field's focus and blur.
        .focused($fieldFocus, equals: n.actionID)
        .onChange(of: fieldFocus) { before, now in
            FieldCommands.shared.focused = now ?? (FieldCommands.shared.focused == n.actionID ? nil : FieldCommands.shared.focused)
            if let request = FieldCommands.shared.request, request.id == n.actionID, request.focus, now == n.actionID {
                FieldCommands.shared.done(request)
            }
            guard n.bool("events") else { return }
            if now == n.actionID { onAction(n.actionID + ".focus", nil) }
            if before == n.actionID, now != n.actionID { onAction(n.actionID + ".blur", nil) }
        }
        // Luau asks, and only an enabled field that is in the tree takes it.
        // A request that arrived while the field was disabled, or whose field
        // was replaced before it had the keyboard, waits for one that can; it
        // is dropped once the field has focus, so a rebuild does not focus again.
        .onReceive(FieldCommands.shared.asked) { request in
            takeFieldFocus(request, n)
        }
        .onAppear { takeFieldFocus(FieldCommands.shared.request, n) }
        .onChange(of: n.bool("disabled")) { _, disabled in
            if !disabled { takeFieldFocus(FieldCommands.shared.request, n) }
        }
        // The owner's touch while a secret field had the keyboard: taken once the field is enabled.
        .onChange(of: fields.keepsKeyboard) { _, held in
            if !held { takeFieldFocus(FieldCommands.shared.request, n) }
        }
        // `accepts`: the field takes images. While it is on screen, Paste is
        // offered for an image on the clipboard and reports "<id>.content"
        // (ContentReceiver). Registered again whenever the answer changes: the
        // chat's draft is on screen before the chat knows it may take images.
        // (Again when `content_tag` changes too: a paste is for what the field is for now.)
        .task(id: "\(Self.acceptsImages(n)) \(n.string("content_tag") ?? "")") {
            if Self.acceptsImages(n) {
                ContentReceiver.shared.register(n.actionID, maxPixels: n.cg("content_max_pixels") ?? 0, tag: n.string("content_tag"), report: onAction.send)
            } else {
                ContentReceiver.shared.unregister(n.actionID)
            }
        }
        .onDisappear { ContentReceiver.shared.unregister(n.actionID) }
        if n.string("style") == "plain" {
            field.textFieldStyle(.plain)
        } else {
            field.textFieldStyle(.roundedBorder)
        }
    }

    /// Applies one host.field focus or blur, and only to an enabled field.
    private func takeFieldFocus(_ request: FieldCommands.Request?, _ n: NodeContent) {
        guard let request, request.id == n.actionID, !n.bool("disabled"), !FieldCommands.shared.keepsKeyboard,
              FieldCommands.shared.request == request else { return }
        let wanted = request.focus ? n.actionID : nil
        if !request.focus || fieldFocus == wanted { FieldCommands.shared.done(request) }
        fieldFocus = wanted
    }

    /// Whether a text field's `accepts` names images ("image/*" or an image type).
    static func acceptsImages(_ n: NodeContent) -> Bool {
        #if JEVONS_MAC_LAB
        false // Do not offer Paste Image from the general pasteboard in the lab.
        #else
        ((n.m["accepts"] as? [Any]) ?? []).contains { ($0 as? String)?.hasPrefix("image/") == true }
        #endif
    }

    /// A text node's text. With `markdown = true`, inline Markdown (bold,
    /// italics, code, links) is rendered; text that does not parse is
    /// shown as written.
    static func text(_ n: NodeContent) -> Text {
        if let spans = n.m["spans"] as? [[String: Any]], !spans.isEmpty {
            return spans.reduce(Text("")) { text, span in
                var part = Text(span["text"] as? String ?? "")
                    .strikethrough(PadValue.bool(span["strike"]))
                if let color = PadValue.uiColor(span["color"]) {
                    part = part.foregroundColor(color)
                }
                return text + part
            }
        }
        let raw = n.string("text") ?? ""
        guard n.bool("markdown"), var styled = markdown(raw) else { return Text(raw) }
        // In light words, on a dark surface, a link has their colour (the
        // `tint` below) and is marked by its underline.
        if PadValue.lightWords(n.m["color"] ?? n.m["foreground"]) != nil {
            for run in styled.runs where run.link != nil { styled[run.range].underlineStyle = .single }
        }
        return Text(styled)
    }

    /// Inline Markdown only: block syntax (headings, lists, tables) stays
    /// as typed, and so do line breaks. Nil when it does not parse.
    static func markdown(_ raw: String) -> AttributedString? {
        let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        guard var styled = try? AttributedString(markdown: raw, options: options) else { return nil }
        // A link in text from a module or an agent opens only a web page
        //; any other scheme stays as its words.
        for run in styled.runs {
            if let url = run.link, !webLink(url) { styled[run.range].link = nil }
        }
        return styled
    }

    /// Whether a link may be opened from a view: http and https only.
    static func webLink(_ url: URL) -> Bool {
        guard let scheme = url.scheme?.lowercased() else { return false }
        return (scheme == "http" || scheme == "https") && url.host != nil
    }

    @ViewBuilder
    private func picker(_ n: NodeContent) -> some View {
        let options = Self.options(n)
        let p = Picker(n.string("title") ?? "", selection: Binding(
            get: { n.string("selected") ?? options.first?.value ?? "" },
            set: { onAction(n.actionID, $0) })) {
            ForEach(options, id: \.value) { o in
                if let icon = o.icon { Label(o.title, systemImage: icon).tag(o.value) } else { Text(o.title).tag(o.value) }
            }
        }
        switch n.string("style") {
        case "segmented": p.pickerStyle(.segmented)
        case "wheel": p.pickerStyle(.wheel)
        case "inline": p.pickerStyle(.inline)
        default: p.pickerStyle(.menu)
        }
    }

    // MARK: Field translation

    static func options(_ n: NodeContent) -> [(value: String, title: String, icon: String?)] {
        PadValue.list(n.m["options"]).compactMap {
            guard let o = $0 as? [String: Any], let v = o["value"] as? String else { return nil }
            return (v, (o["title"] as? String) ?? v, o["icon"] as? String)
        }
    }

    static func columns(_ n: NodeContent) -> [GridItem] {
        if let min = n.cg("min_column") {
            return [GridItem(.adaptive(minimum: min), spacing: n.cg("spacing"))]
        }
        let count = max(1, Int(n.num("columns") ?? 2))
        return Array(repeating: GridItem(.flexible(), spacing: n.cg("spacing")), count: count)
    }

    static func axes(_ s: String?) -> Axis.Set {
        switch s {
        case "horizontal": return .horizontal
        case "both": return [.horizontal, .vertical]
        default: return .vertical
        }
    }

    static func hAlign(_ s: String?) -> HorizontalAlignment {
        switch s {
        case "trailing", "right": return .trailing
        case "center": return .center
        default: return .leading
        }
    }

    static func vAlign(_ s: String?) -> VerticalAlignment {
        switch s {
        case "top": return .top
        case "bottom": return .bottom
        case "baseline": return .firstTextBaseline
        default: return .center
        }
    }

    static func textAlign(_ s: String?) -> TextAlignment {
        switch s {
        case "trailing", "right": return .trailing
        case "center": return .center
        default: return .leading
        }
    }

    static func keyboard(_ s: String?) -> UIKeyboardType {
        switch s {
        case "url": return .URL
        case "number": return .numberPad
        case "decimal": return .decimalPad
        case "email": return .emailAddress
        case "phone": return .phonePad
        default: return .default
        }
    }
}

/// Bridges an ordinary editor's range as UTF-8 offsets. Only native editing
/// reports a range. Applying the model's range does not send it back.
@available(iOS 18, macCatalyst 18, *)
private struct SelectionField: View {
    let node: NodeContent
    let text: Binding<String>
    let onAction: NodeAction
    @State private var selection: TextSelection?

    private struct Placement: Equatable {
        let text: String
        let bytes: Range<Int>
    }

    private var placement: Placement? {
        guard let spec = node.m["selection"] as? [String: Any], spec["unit"] as? String == "utf8",
              let a = PadValue.num(spec["start"]).flatMap({ Int(exactly: $0) }),
              let b = PadValue.num(spec["end"]).flatMap({ Int(exactly: $0) }),
              let value = node.string("value"), value == text.wrappedValue else { return nil }
        return Placement(text: value, bytes: min(a, b)..<max(a, b))
    }

    private func index(in value: String, at byte: Int) -> String.Index {
        let bytes = value.utf8
        var point = bytes.index(bytes.startIndex, offsetBy: min(max(0, byte), bytes.count))
        while point != bytes.startIndex {
            if let index = String.Index(point, within: value) { return index }
            point = bytes.index(before: point)
        }
        return value.startIndex
    }

    var body: some View {
        let binding = Binding(get: { selection }, set: { next in
            guard selection != next else { return }
            selection = next
            guard !FieldCommands.shared.keepsKeyboard, case let .selection(range)? = next?.indices else { return }
            let bytes = text.wrappedValue.utf8
            guard let start = range.lowerBound.samePosition(in: bytes),
                  let end = range.upperBound.samePosition(in: bytes),
                  start >= bytes.startIndex, end <= bytes.endIndex else { return }
            onAction(node.actionID + ".selection", [
                "start": bytes.distance(from: bytes.startIndex, to: start),
                "end": bytes.distance(from: bytes.startIndex, to: end),
                "unit": "utf8",
            ] as [String: Any])
        })
        let field = TextField(node.string("placeholder") ?? "", text: text, selection: binding,
                              axis: node.bool("multiline") ? .vertical : .horizontal)
            .onChange(of: placement, initial: true) { _, next in
                guard let next else { return }
                let start = index(in: next.text, at: next.bytes.lowerBound)
                let end = index(in: next.text, at: next.bytes.upperBound)
                selection = TextSelection(range: start..<end)
            }
        if node.bool("multiline"), let lines = node.num("lines") {
            field.lineLimit(1...max(1, Int(lines)))
        } else {
            field
        }
    }
}

/// The modifiers every node takes, in a fixed order: font and colours,
/// padding, frame, background/border/clip, shadow, transforms, state,
/// gestures, accessibility, presentations.
private struct NodeModifiers: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction
    /// Set only while a tree is being measured (host.measure).
    @Environment(\.frameCollector) private var frames
    /// How far the scroll this node is in has slid its `pan_move` nodes to the left.
    @Environment(\.panX) private var panX
    @Environment(\.panEase) private var panEase
    @ObservedObject private var fields = FieldCommands.shared

    /// A text field while a secret field has the keyboard: not enabled, so no key moves the keyboard
    /// onto it and what is typed next cannot reach it. Only a touch on it does.
    private var heldOff: Bool { node.type == "text_field" && fields.keepsKeyboard }

    /// What the node sets; else, for Markdown in light words (the owner's
    /// blue bubble), their colour: a link is drawn in the tint, and the
    /// system's blue would not show.
    private static func tint(_ n: NodeContent) -> Color? {
        if let set = PadValue.uiColor(n.m["tint"]) { return set }
        guard n.bool("markdown") else { return nil }
        return PadValue.lightWords(n.m["color"] ?? n.m["foreground"])
    }

    func body(content: Content) -> some View {
        let n = node
        let shape = RoundedRectangle(cornerRadius: n.cg("corner") ?? 0, style: .continuous)
        content
            // Only what the node sets: an unset font or colour inherits.
            .ifSome(Self.font(n)) { $0.font($1) }
            .ifSome(PadValue.uiColor(n.m["color"] ?? n.m["foreground"])) { $0.foregroundStyle($1) }
            .ifSome(Self.tint(n)) { $0.tint($1) }
            .padding(NodeContent.insets(n.m["padding"]) ?? EdgeInsets())
            .frame(width: n.cg("width"), height: n.cg("height"))
            .frame(minWidth: n.cg("min_width"), maxWidth: n.length("max_width"),
                   minHeight: n.cg("min_height"), maxHeight: n.length("max_height"),
                   alignment: ChromeTree.alignment(n.string("frame_align") ?? Self.legacyFrameAlign(n)))
            #if JEVONS_MAC_LAB
            .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { rect in
                guard frames == nil else { return }
                if n.type == "button" { MacLab.frames[n.actionID] = rect }
                if n.m["id"] as? String == "chat.toend.count" { MacLab.frames["chat.toend.count"] = rect }
                if n.bool("selectable"), let text = n.string("text") { MacLab.frames[text] = rect }
            }
            #endif
            // While a tree is measured, every node with an id says where it
            // was laid out (host.measure's `children`); otherwise nothing.
            .background {
                if let frames, let id = n.m["id"] as? String {
                    GeometryReader { proxy in
                        let _ = frames.record(id, proxy.frame(in: .named(FrameCollector.space)))
                        Color.clear
                    }
                }
            }
            .background { Self.background(n.m["background"], shape) }
            .overlay {
                if let b = n.m["border"] as? [String: Any] {
                    shape.strokeBorder(PadValue.uiColor(b["color"]) ?? .secondary, lineWidth: PadValue.cg(b["width"]) ?? 1)
                }
            }
            .ifSome(n.bool("clip") ? shape : nil) { $0.clipShape($1) }
            .shadow(color: Self.shadowColor(n.m["shadow"]), radius: Self.shadowRadius(n.m["shadow"]),
                    x: PadValue.cg((n.m["shadow"] as? [String: Any])?["x"]) ?? 0,
                    y: PadValue.cg((n.m["shadow"] as? [String: Any])?["y"]) ?? (Self.shadowRadius(n.m["shadow"]) > 0 ? 1 : 0))
            .opacity(n.num("opacity") ?? 1)
            .scaleEffect(n.cg("scale") ?? 1)
            .rotationEffect(.radians(n.num("rotate") ?? 0))
            .offset(x: ((n.m["offset"] as? [String: Any]).flatMap { PadValue.cg($0["x"]) } ?? 0) - (n.bool("pan_move") ? panX : 0),
                    y: (n.m["offset"] as? [String: Any]).flatMap { PadValue.cg($0["y"]) } ?? 0)
            // A node that follows a sideways drag eases back when the finger lifts.
            .ifSome(n.bool("pan_move") ? true : nil) { v, _ in v.animation(panEase ? .easeOut(duration: 0.22) : nil, value: panX) }
            .zIndex(n.num("z") ?? 0)
            .ifSome(n.num("min_scale")) { $0.minimumScaleFactor($1) }
            .ifSome(Self.truncation(n.string("truncation"))) { $0.truncationMode($1) }
            .ifSome(n.bool("selectable") ? true : nil) { v, _ in v.textSelection(.enabled) }
            .modifier(SelectionPress(node: n, onAction: onAction))
            .modifier(SwipeReporter(node: n, onAction: onAction))
            .ifSome(Self.safeAreaRegions(n.string("ignore_safe_area"))) { $0.ignoresSafeArea($1) }
            // Changes to `animate_key` animate (e.g. a toast appearing).
            .ifSome(n.m["animate_key"].map { "\($0)" }) { $0.animation(.easeInOut(duration: 0.2), value: $1) }
            .disabled(n.bool("disabled") || heldOff)
            .opacity(n.bool("hidden") ? 0 : 1)
            // A disabled text field does not receive its own tap. The overlay sits
            // outside .disabled, so a tap on the composer while it cannot take input
            // is still reported. It sits inside the hit-testing guard: a hidden or
            // passthrough node does not take that tap. Luau decides what it means.
            .overlay {
                if n.type == "text_field" && (n.bool("disabled") || heldOff)
                    && (n.actionID == "chat.draft" || n.bool("events") || heldOff) {
                    Color.clear.contentShape(Rectangle()).onTapGesture {
                        if heldOff && !n.bool("disabled") { FieldCommands.shared.ownerTouched(n.actionID) }
                        if n.actionID == "chat.draft" || n.bool("events") { onAction(n.actionID + ".tap", nil) }
                    }
                }
            }
            .allowsHitTesting(!n.bool("hidden") && !n.bool("passthrough"))
            .modifier(Tappable(node: n, onAction: onAction))
            .modifier(Accessible(node: n))
            .modifier(Presentations(node: n, onAction: onAction))
    }

    static func truncation(_ s: String?) -> Text.TruncationMode? {
        switch s {
        case "head": return .head
        case "middle": return .middle
        case "tail": return .tail
        default: return nil
        }
    }

    static func safeAreaRegions(_ s: String?) -> SafeAreaRegions? {
        switch s {
        case "all": return .all
        case "keyboard": return .keyboard
        case "container": return .container
        default: return nil
        }
    }

    /// Older modules set a text's frame alignment through `align`.
    private static func legacyFrameAlign(_ n: NodeContent) -> String? {
        guard n.type == "text" else { return nil }
        switch n.string("align") {
        case "trailing", "right": return "trailing"
        case "center": return "center"
        default: return "leading"
        }
    }

    /// `font` is a text style name, or {style, size, weight, design, italic};
    /// `weight`, `mono` and `design` may also sit on the node itself.
    static func font(_ n: NodeContent) -> Font? {
        let spec = n.m["font"] as? [String: Any]
        let style = (n.m["font"] as? String) ?? (spec?["style"] as? String)
        let size = PadValue.cg(spec?["size"]) ?? n.cg("font_size")
        let weight = (spec?["weight"] as? String) ?? n.string("weight")
        let design = (spec?["design"] as? String) ?? n.string("design") ?? (n.bool("mono") ? "mono" : nil)
        guard style != nil || size != nil || weight != nil || design != nil else { return nil }
        var f: Font
        if let size {
            f = .system(size: size, design: Self.design(design))
        } else {
            switch style {
            case "largeTitle": f = .largeTitle
            case "title": f = .title
            case "title2": f = .title2
            case "title3": f = .title3
            case "headline": f = .headline
            case "subheadline": f = .subheadline
            case "callout": f = .callout
            case "caption": f = .caption
            case "caption2": f = .caption2
            case "footnote": f = .footnote
            default: f = .body
            }
            if design == "mono" { f = f.monospaced() }
        }
        switch weight {
        case "ultralight": f = f.weight(.ultraLight)
        case "thin": f = f.weight(.thin)
        case "light": f = f.weight(.light)
        case "medium": f = f.weight(.medium)
        case "semibold": f = f.weight(.semibold)
        case "bold": f = f.weight(.bold)
        case "heavy": f = f.weight(.heavy)
        case "black": f = f.weight(.black)
        default: break
        }
        if PadValue.bool(spec?["italic"]) { f = f.italic() }
        return f
    }

    static func design(_ s: String?) -> Font.Design {
        switch s {
        case "mono": return .monospaced
        case "rounded": return .rounded
        case "serif": return .serif
        default: return .default
        }
    }

    @ViewBuilder
    static func background(_ v: Any?, _ shape: RoundedRectangle) -> some View {
        switch v as? String {
        case "material": shape.fill(.regularMaterial)
        case "thin": shape.fill(.ultraThinMaterial)
        case "thick": shape.fill(.thickMaterial)
        case "bar": shape.fill(.bar)
        case let s?: shape.fill(PadValue.uiColor(s) ?? .clear)
        case nil:
            if let paint = DisplayList.paint(v), case .linear(let g, let a, let b) = paint {
                // Gradient endpoints in unit coordinates of the node.
                shape.fill(LinearGradient(gradient: g, startPoint: UnitPoint(x: a.x, y: a.y), endPoint: UnitPoint(x: b.x, y: b.y)))
            } else {
                Color.clear
            }
        }
    }

    static func shadowRadius(_ v: Any?) -> CGFloat {
        PadValue.cg(v) ?? PadValue.cg((v as? [String: Any])?["radius"]) ?? 0
    }

    static func shadowColor(_ v: Any?) -> Color {
        // A zero-radius black shadow is still painted beneath every
        // anti-aliased edge. An unshadowed node must not darken its corners.
        guard v != nil else { return .clear }
        return PadValue.color((v as? [String: Any])?["color"]) ?? Color(.sRGBLinear, white: 0, opacity: 0.33)
    }
}

private var selectionPressKey: UInt8 = 0

/// What a hold on a link in text does (the module's link menu, app.on_link
/// with hold). The system's own tap that may follow the lift is swallowed
/// (LinkHold.tapped).
struct LinkHoldKey: EnvironmentKey { static let defaultValue: ((URL) -> Void)? = nil }

extension EnvironmentValues {
    var holdLink: ((URL) -> Void)? {
        get { self[LinkHoldKey.self] }
        set { self[LinkHoldKey.self] = newValue }
    }
}

enum LinkHold {
    /// The address held, and when: its tap on lift is not a tap.
    @MainActor static var last: (url: URL, at: Date)?
    @MainActor static func swallows(_ url: URL) -> Bool {
        guard let held = last, held.url == url, Date().timeIntervalSince(held.at) < 1.5 else { return false }
        last = nil
        return true
    }
}

/// `selection_press`: a long press is reported and not taken, so the
/// system's selection handles and Copy still appear. A button's
/// `on_long_press` is a different gesture and does consume the touch.
///
/// The same recognizer finds a hold on a link of Markdown text (LinkHit), which
/// goes to the link menu instead of the rail.
///
/// The recognizer sits on the window and recognizes beside the system's
/// selection. SwiftUI's long-press gesture does not fire again while those
/// handles are up, so a second hold never reopened the rail.
private struct SelectionPress: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction
    @Environment(\.holdLink) private var holdLink

    private var holdsLinks: Bool {
        holdLink != nil && node.bool("markdown") && (node.string("text")?.contains("](") ?? false)
    }

    func body(content: Content) -> some View {
        if node.bool("selection_press") || holdsLinks {
            content.background(SelectionCatcherHost { gesture, point, size in
                if holdsLinks, let url = link(at: point, in: size) {
                    LinkHold.last = (url, Date())
                    holdLink?(url)
                } else if node.bool("selection_press") {
                    onAction(node.actionID + ".long_press", [
                        "phase": "recognized",
                        "gesture": gesture,
                    ])
                }
            })
        } else {
            content
        }
    }

    /// The link under a point of the node's box: its words lie inside the
    /// node's padding, from the leading edge.
    private func link(at point: CGPoint, in size: CGSize) -> URL? {
        guard let raw = node.string("text"), let styled = NodeView.markdown(raw) else { return nil }
        let pad = NodeContent.insets(node.m["padding"]) ?? EdgeInsets()
        let spec = node.m["font"] as? [String: Any]
        let points = PadValue.cg(spec?["size"]) ?? node.cg("font_size")
        let body = UIFont.preferredFont(forTextStyle: .body)
        let weight: UIFont.Weight = switch spec?["weight"] as? String {
        case "medium": .medium
        case "semibold": .semibold
        case "bold": .bold
        default: .regular
        }
        let font = points.map { UIFont.systemFont(ofSize: $0, weight: weight) } ?? body
        // (A point of slack: SwiftUI rounds the box to the words.)
        return LinkHit.url(in: styled, font: font, width: size.width - pad.leading - pad.trailing + 1,
                           at: CGPoint(x: point.x - pad.leading, y: point.y - pad.top))
    }
}

private struct SelectionCatcherHost: UIViewRepresentable {
    let onRecognized: (Int, CGPoint, CGSize) -> Void

    func makeUIView(context: Context) -> SelectionCatcher {
        let view = SelectionCatcher()
        view.isUserInteractionEnabled = false
        view.backgroundColor = .clear
        view.isAccessibilityElement = false
        view.onRecognized = onRecognized
        return view
    }

    func updateUIView(_ view: SelectionCatcher, context: Context) {
        view.onRecognized = onRecognized
        view.install()
    }
}

/// One long-press recognizer for a window, shared by the selectable
/// texts in it. The system's selection text is not a descendant of the
/// SwiftUI background the words were drawn in, so a recognizer on that
/// background never sees the touch. The window does. A touch reports the
/// text whose frame contains it. It never cancels or delays that touch,
/// and the system's selection cannot prevent it, so a hold still reports
/// while the handles are up.
private final class SelectionLongPress: UILongPressGestureRecognizer, UIGestureRecognizerDelegate {
    struct Member {
        weak var view: SelectionCatcher?
    }

    var members: [Member] = []
    private let target = SelectionPressTarget()

    static func shared(on host: UIView) -> SelectionLongPress {
        if let press = objc_getAssociatedObject(host, &selectionPressKey) as? SelectionLongPress {
            return press
        }
        let press = SelectionLongPress()
        press.minimumPressDuration = 0.5
        press.cancelsTouchesInView = false
        press.delaysTouchesBegan = false
        press.delaysTouchesEnded = false
        press.delegate = press
        press.target.press = press
        press.addTarget(press.target, action: #selector(SelectionPressTarget.fired))
        host.addGestureRecognizer(press)
        objc_setAssociatedObject(host, &selectionPressKey, press, .OBJC_ASSOCIATION_RETAIN_NONATOMIC)
        return press
    }

    func add(_ catcher: SelectionCatcher) {
        members.removeAll { $0.view == nil || $0.view === catcher }
        members.append(Member(view: catcher))
    }

    func remove(_ catcher: SelectionCatcher) {
        members.removeAll { $0.view == nil || $0.view === catcher }
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
        true
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRequireFailureOf other: UIGestureRecognizer) -> Bool {
        false
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldBeRequiredToFailBy other: UIGestureRecognizer) -> Bool {
        false
    }

    override func canPrevent(_ prevented: UIGestureRecognizer) -> Bool { false }
    override func canBePrevented(by preventing: UIGestureRecognizer) -> Bool { false }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        containing(touch.location(in: view)) != nil
    }

    private func containing(_ point: CGPoint) -> SelectionCatcher? {
        guard let host = view else { return nil }
        for member in members {
            guard let catcher = member.view, catcher.window === host else { continue }
            if catcher.convert(catcher.bounds, to: host).contains(point) {
                return catcher
            }
        }
        return nil
    }

    fileprivate func began() {
        guard state == .began, let catcher = containing(location(in: view)) else { return }
        catcher.onRecognized?(HostSurface.pointerGesture(), catcher.convert(location(in: view), from: view), catcher.bounds.size)
    }
}

private final class SelectionPressTarget: NSObject {
    weak var press: SelectionLongPress?
    @objc func fired() { press?.began() }
}

private final class SelectionCatcher: UIView {
    var onRecognized: ((Int, CGPoint, CGSize) -> Void)?
    private weak var host: UIView?

    func install() {
        guard let host = window else { return }
        if self.host !== host {
            unregister()
            self.host = host
        }
        SelectionLongPress.shared(on: host).add(self)
    }

    func unregister() {
        if let host, let press = objc_getAssociatedObject(host, &selectionPressKey) as? SelectionLongPress {
            press.remove(self)
        }
        host = nil
    }

    override func willMove(toWindow newWindow: UIWindow?) {
        if newWindow == nil { unregister() }
        super.willMove(toWindow: newWindow)
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil { install() }
    }
}

/// Ends a text selection whose words are under something else, as Android
/// does when the emoji picker covers them. A rail beside the text does not
/// cover its centre, and the selection stays. The composer is editable, so
/// it is left alone. Handles drawn inside the text are not another view
/// over it.
struct CoveredSelection: UIViewRepresentable {
    func makeUIView(context: Context) -> CoveredSelectionProbe {
        let view = CoveredSelectionProbe()
        view.isUserInteractionEnabled = false
        view.backgroundColor = .clear
        view.isAccessibilityElement = false
        return view
    }

    func updateUIView(_ uiView: CoveredSelectionProbe, context: Context) {
        uiView.schedule()
    }
}

final class CoveredSelectionProbe: UIView {
    func schedule() {
        DispatchQueue.main.async { [weak self] in self?.releaseCovered() }
    }

    private func releaseCovered() {
        for scene in UIApplication.shared.connectedScenes {
            guard let windowScene = scene as? UIWindowScene else { continue }
            for window in windowScene.windows { release(in: window) }
        }
    }

    private func release(in view: UIView) {
        if let text = view as? UITextView {
            if !text.isEditable { clearIfCovered(text, text) }
        } else if view is UITextField {
            // The composer. Its caret is not a selection to end.
        } else if let input = view as? UITextInput {
            clearIfCovered(view, input)
        }
        for child in view.subviews { release(in: child) }
    }

    private func clearIfCovered(_ view: UIView, _ input: UITextInput) {
        guard let range = input.selectedTextRange, input.compare(range.start, to: range.end) != .orderedSame else { return }
        guard let window = view.window else { return }
        let rect = input.firstRect(for: range)
        if rect.isNull || rect.isInfinite || rect.isEmpty { return }
        let mid = CGPoint(x: rect.midX, y: rect.midY)
        guard let hit = window.hitTest(view.convert(mid, to: window), with: nil) else { return }
        if hit == view || hit.isDescendant(of: view) || view.isDescendant(of: hit) { return }
        input.selectedTextRange = nil
    }
}

/// `on_tap = true`: a tap on the node fires its id. `on_long_press =
/// true`: holding it fires "<id>.long_press" instead (a button's own tap
/// then does not fire), after `long_press_duration` seconds (0.5).
private struct Tappable: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction
    func body(content: Content) -> some View {
        let control = node.bool("on_tap")
            ? AnyView(content.contentShape(Rectangle()).onTapGesture { onAction(node.actionID, nil) })
            : AnyView(content)
        let tapped = node.bool("on_press")
            ? AnyView(control.background(PressRegion { onAction(node.actionID + ".press", $0) }))
            : control
        if node.bool("on_long_press") {
            tapped.highPriorityGesture(LongPressGesture(minimumDuration: node.num("long_press_duration") ?? 0.5).onEnded { _ in
                onAction(node.actionID + ".long_press", nil)
            })
        } else {
            tapped
        }
    }
}

private struct PressRegion: UIViewRepresentable {
    let onPress: (Bool) -> Void

    func makeUIView(context: Context) -> PressRegionView {
        let view = PressRegionView()
        view.isUserInteractionEnabled = false
        view.onPress = onPress
        return view
    }

    func updateUIView(_ view: PressRegionView, context: Context) {
        view.onPress = onPress
        HostSurface.watchPresses(in: view)
    }
}

/// Accessibility id and label, only when given: SwiftUI pushes ids down
/// onto descendants, so a blanket one would overwrite children's own.
private struct Accessible: ViewModifier {
    let node: NodeContent
    func body(content: Content) -> some View {
        let label = node.string("label") ?? (node.type == "button" ? node.string("title") ?? node.string("id") : nil)
        switch (node.string("id"), label) {
        case let (id?, label?): content.accessibilityIdentifier(id).accessibilityLabel(label)
        case let (id?, nil): content.accessibilityIdentifier(id)
        case let (nil, label?): content.accessibilityLabel(label)
        case (nil, nil): content
        }
    }
}

/// Sheets, popovers and alerts are shown while the module includes them
/// and dismissed by leaving them out. A dismissal by the user (swipe,
/// tap outside) fires "<id>.dismiss".
private struct Presentations: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction

    func body(content: Content) -> some View {
        let sheet = node.m["sheet"] as? [String: Any]
        let popover = node.m["popover"] as? [String: Any]
        let alert = node.m["alert"] as? [String: Any]
        content
            .sheet(isPresented: shown(sheet)) {
                if let n = node.node("sheet") {
                    NodeView(node: n, onAction: onAction)
                        .interactiveDismissDisabled(PadValue.bool(sheet?["modal"]))
                        .modifier(PresentationFrame(width: PadValue.cg(sheet?["width"]), height: PadValue.cg(sheet?["height"])))
                        .ifSome(PadValue.cg(sheet?["height"])) { view, height in
                            view.presentationDetents([.height(height)])
                        }
                }
            }
            .popover(isPresented: shown(popover)) {
                if let n = node.node("popover") { NodeView(node: n, onAction: onAction) }
            }
            .alert(alert?["title"] as? String ?? "", isPresented: shown(alert)) {
                ForEach(Array(PadValue.list(alert?["buttons"]).enumerated()), id: \.offset) { _, raw in
                    if let b = raw as? [String: Any], let id = b["id"] as? String {
                        Button(b["title"] as? String ?? id,
                               role: b["role"] as? String == "destructive" ? .destructive : b["role"] as? String == "cancel" ? .cancel : nil) {
                            onAction(id, nil)
                        }
                    }
                }
            } message: {
                if let msg = alert?["message"] as? String { Text(msg) }
            }
    }

    private func shown(_ spec: [String: Any]?) -> Binding<Bool> {
        Binding(get: { spec != nil }, set: { visible in
            if !visible, let id = spec?["id"] as? String { onAction(id + ".dismiss", nil) }
        })
    }
}

/// How the children of a container that sets `animate_children` change
/// place. Hosts share the rule: of two orders of the same
/// children, the one that travelled is the child whose removal leaves
/// the two orders equal; it dips out of the row on its way, and the
/// others slide to make room.
enum ChildMotion {
    /// How long a change of place takes, in seconds.
    static let duration = 0.3
    /// How far below its row the travelling child dips, in points.
    static let dipDepth: CGFloat = 14
    /// How small a child that arrives starts, and one that leaves ends.
    static let arrivalScale: CGFloat = 0.8

    /// The id of the one child that travelled between two orders, or nil
    /// when none did or several did.
    static func traveller(from old: [String], to new: [String]) -> String? {
        let kept = Set(old).intersection(new)
        let before = old.filter(kept.contains), after = new.filter(kept.contains)
        guard before != after else { return nil }
        var best: (id: String, distance: Int)?
        for id in kept {
            guard before.filter({ $0 != id }) == after.filter({ $0 != id }),
                  let from = before.firstIndex(of: id), let to = after.firstIndex(of: id) else { continue }
            let distance = abs(from - to)
            if distance > (best?.distance ?? 0) { best = (id, distance) }
        }
        return best?.id
    }
}

/// Moves a view down and back up over one trip: `trips` counts the
/// trips it has made, and animating it from one whole number to the next
/// carries the view through one arc.
private struct Dip: GeometryEffect {
    var trips: CGFloat
    let depth: CGFloat

    var animatableData: CGFloat {
        get { trips }
        set { trips = newValue }
    }

    func effectValue(size: CGSize) -> ProjectionTransform {
        ProjectionTransform(CGAffineTransform(translationX: 0, y: depth * abs(sin(.pi * trips))))
    }
}

/// An `hstack` with `animate_children = true`: its children are known by
/// their ids, and a change of order, an arrival or a departure is eased
/// instead of jumping. With Reduce Motion on, the row cross-fades.
private struct AnimatedRow: View {
    let node: NodeContent
    let onAction: NodeAction
    @State private var order: [String] = []
    /// How many trips each child has made (Dip).
    @State private var trips: [String: Int] = [:]
    /// The child travelling now, which draws above the others.
    @State private var travelling: String?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let n = node
        let ids = n.children.map(\.id)
        HStack(alignment: NodeView.vAlign(n.string("align")), spacing: n.cg("spacing")) {
            ForEach(n.children) { child in
                NodeView(node: child, onAction: onAction)
                    .modifier(Dip(trips: CGFloat(trips[child.id] ?? 0), depth: reduceMotion ? 0 : ChildMotion.dipDepth))
                    .zIndex(child.id == travelling ? 1 : 0)
                    .transition(reduceMotion ? .opacity : .scale(scale: ChildMotion.arrivalScale).combined(with: .opacity))
            }
        }
        // Reduce Motion: a new order is a new row, which fades in over the old.
        .id(reduceMotion ? ids.joined(separator: "\u{1F}") : "")
        .transition(.opacity)
        .animation(.easeInOut(duration: ChildMotion.duration), value: ids)
        .onAppear { order = ids }
        .onChange(of: ids) {
            let moved = reduceMotion ? nil : ChildMotion.traveller(from: order, to: ids)
            order = ids
            travelling = moved
            guard let moved else { return }
            withAnimation(.easeInOut(duration: ChildMotion.duration)) {
                trips[moved, default: 0] += 1
            }
        }
    }
}

/// A vertical `scroll` or `form` that may be asked to bring one of its rows into view:
/// `reveal` is the row's id and `reveal_token` a number that changes with each
/// ask (the topic strip, when the snoozed topics are listed below its last
/// visible row). The view animates until the row is at its top, or as far as
/// the content allows (a short list ends at the bottom). A token met for the
/// first time is taken as shown: a rebuilt screen does not scroll again.
private struct RevealScroll: View {
    let node: NodeContent
    let onAction: NodeAction
    /// How long the scroll to the revealed row takes.
    private static let duration = 0.3
    /// How long the rows take to be laid out after the token changes.
    private static let layoutWait = 0.1
    /// The token each scroll last showed, by id, and the views on screen. A modifier that comes
    /// and goes with the node (clip, when the list is opened) replaces this view with a new
    /// one, and the old one is told of the change too: the new one must be the one that scrolls.
    private static var shown: [String: Double] = [:]
    private static var live: Set<UUID> = []
    @State private var uid = UUID()

    private func ask(_ proxy: ScrollViewProxy) {
        let n = node
        guard let id = n.string("id"), let token = n.num("reveal_token"), Self.shown[id] != token else { return }
        DispatchQueue.main.asyncAfter(deadline: .now() + Self.layoutWait) {
            guard Self.live.contains(uid), Self.shown[id] != token else { return }
            Self.shown[id] = token
            guard let target = n.string("reveal"), !target.isEmpty else { return }
            withAnimation(.easeInOut(duration: Self.duration)) {
                proxy.scrollTo(target, anchor: .top)
            }
        }
    }

    @ViewBuilder private var content: some View {
        let n = node
        if n.type == "form" {
            Form { ForEach(n.children) { NodeView(node: $0, onAction: onAction) } }
        } else {
            ScrollView(.vertical, showsIndicators: !n.bool("hide_indicators")) {
                VStack(alignment: NodeView.hAlign(n.string("align")), spacing: n.cg("spacing")) {
                    ForEach(n.children) { NodeView(node: $0, onAction: onAction) }
                }
            }
            .scrollClipDisabled(n.m["clip"] as? Bool == false)
        }
    }

    var body: some View {
        let n = node
        ScrollViewReader { proxy in
            content
            .onAppear {
                Self.live.insert(uid)
                // A token met first is taken as shown.
                if let id = n.string("id"), let token = n.num("reveal_token"), Self.shown[id] == nil {
                    Self.shown[id] = token
                } else {
                    ask(proxy)
                }
            }
            .onDisappear { Self.live.remove(uid) }
            .onChange(of: n.num("reveal_token")) { _, _ in ask(proxy) }
        }
    }
}

/// `on_end = true` reports `<id>.end` {at_end: the bottom of the content is in view, following:
/// what comes next will be scrolled to} when either changes (and once on first showing, and for a
/// new `on_end_token`); a change of `to_end_token` eases to the bottom of the content.
/// `end_row` names the newest message's row: the end that is followed never takes that row's top
/// off the top of the view (FollowBottom). With `end_row_pulls` it is followed even by a reader
/// part way down the newest message before it.
/// `on_place = true` reports `<id>.place` where the reader stands once it has stayed so for
/// `placeSettle` seconds: {row: the row at the top of the view, offset: points from the top of the
/// view down to that row's top}, or {at_end: true}, at once, where what comes next is followed.
/// `place = {row, offset, token}` is an ask to put that row there, carried out once for each token
/// (a rebuilt screen does not scroll again) as soon as the rows are laid out. The host only
/// scrolls: with no such row nothing moves. Either way the module is then told where the reader
/// stands. The same contract as Android's EndFollower.bindPlace.
/// A vertical `scroll` with `anchor = "bottom"`: it opens at the end and
/// follows content added there, as a transcript does, but only while the
/// owner is already within about 24 points of the end. Scrolling up to
/// read leaves it there, whatever arrives, until they scroll back down:
/// the row they are reading keeps its place on screen, by its id
/// (ReaderAnchor), whatever is added, grows, folds or goes around it.
private struct BottomAnchoredScroll: View {
    let node: NodeContent
    let onAction: NodeAction
    /// Marks the end of the content, the target of every scroll.
    private static let end = "scroll.end"
    private static let space = "scroll.space"
    private static let content = "scroll.content"
    /// A row's id as a scroll target (never the end marker's).
    private static func row(_ id: String) -> String { "scroll.row." + id }

    /// Geometry and reports change during layout and must not invalidate the layout that supplied them.
    @State private var places = Places()
    /// The `place` token each scroll last carried out, by id: a rebuilt view does not scroll again.
    private static var placed: [String: Double] = [:]
    /// How long the reader's place must stay as it is before the module is told of it.
    private static let placeSettle = 0.5

    private struct Said: Equatable { var atEnd: Bool, following: Bool }
    private struct Place: Equatable { var atEnd = false, row = "", offset = 0 }
    private final class Places {
        var follow = FollowBottom()
        var reader = ReaderAnchor()
        var endSaid: Said?
        var toEndShown: Double?
        var metrics: Metrics?
        /// The viewport's edges on the screen at the last measurement.
        var edges: (top: CGFloat, bottom: CGFloat)?
        var now: Place?
        var said: Place?
        var due: DispatchWorkItem?
    }

    /// `on_place`: notes where the reader stands now, and tells the module once that has held
    /// (at once at the end, or when `now` says so: a place carried out, a module that took over).
    private func notePlace(now: Bool = false) {
        guard node.bool("on_place") else { return }
        let place: Place?
        if places.follow.following {
            place = Place(atEnd: true)
        } else if let r = places.reader.reading {
            place = Place(row: r.id, offset: Int(r.offset.rounded()))
        } else {
            place = nil
        }
        places.now = place
        places.due?.cancel()
        places.due = nil
        guard let place, place != places.said else { return }
        let action = node.actionID + ".place"
        let send = { [places, onAction, conversation = node.string("scroll_context")] in
            guard let p = places.now, p != places.said else { return }
            places.said = p
            var value: [String: Any] = p.atEnd ? ["at_end": true] : ["row": p.row, "offset": Double(p.offset)]
            value["conversation"] = conversation
            onAction(action, value)
        }
        if now || place.atEnd {
            send()
        } else {
            let item = DispatchWorkItem(block: send)
            places.due = item
            DispatchQueue.main.asyncAfter(deadline: .now() + Self.placeSettle, execute: item)
        }
    }

    /// `place`: the ask still to be carried out, or nil.
    private func placeAsked() -> (row: String, offset: CGFloat, token: Double)? {
        guard let ask = node.m["place"] as? [String: Any], let token = PadValue.num(ask["token"]),
              Self.placed[node.id] != token, let row = ask["row"] as? String else { return nil }
        return (row, PadValue.cg(ask["offset"]) ?? 0, token)
    }

    /// Where the transcript goes for a measurement: the end followed, the row being read held,
    /// or a place the module asked for.
    private func settle(_ m: Metrics, _ proxy: ScrollViewProxy) {
        let n = node
        guard m.conversation == n.string("scroll_context") else { return }
        if places.metrics?.conversation != m.conversation {
            places.reader.useConversation(m.conversation)
            places.said = nil
            places.edges = nil
        }
        places.metrics = m
        let rows = m.rows.sorted { $0.top < $1.top }
        // An ask for a place is carried out once the rows are laid out, instead of the end.
        var placedNow = false
        if let ask = placeAsked(), !rows.isEmpty {
            Self.placed[n.id] = ask.token
            placedNow = true
            if rows.contains(where: { $0.id == ask.row }) {
                places.follow.leave()
                places.reader.place(id: ask.row, offset: ask.offset)
            }
        }
        let newest = n.string("end_row").flatMap { id in rows.first { $0.id == id } }
        let gap = n.cg("spacing") ?? 0
        // (How far the content is scrolled: its height less where its end is in the view.)
        let scrollY = m.contentHeight - m.contentEnd
        let target = places.follow.update(contentHeight: m.contentHeight, scrollY: scrollY, viewport: m.viewport,
            newest: newest.map { .init(id: $0.id, top: $0.top, pulls: n.bool("end_row_pulls")) }, gap: gap)
        // What is above the transcript grew or went: the row being read stays put on the screen.
        if let edges = places.edges {
            places.reader.pushed(ReaderAnchor.topPushed(from: edges.top, edges.bottom, to: m.viewportTop, m.viewportTop + m.viewport))
        }
        places.edges = (m.viewportTop, m.viewportTop + m.viewport)
        // Starting on iOS 18 the host can keep SwiftUI from adjusting the
        // offset too. On 17 only restore the row that was actually held.
        let replaceRemovedRow: Bool
        if #available(iOS 18, macCatalyst 18, *) { replaceRemovedRow = true } else { replaceRemovedRow = false }
        let move = places.reader.update(rows: rows, contentHeight: m.contentHeight,
            scrollY: scrollY, viewport: m.viewport, atEnd: places.follow.following, replaceRemovedRow: replaceRemovedRow)
        var transaction = Transaction()
        transaction.disablesAnimations = true
        if let target {
            withTransaction(transaction) {
                if let newest, target < m.contentHeight - m.viewport - 0.5 {
                    let aim = ReaderAnchor.Move.to(target, through: newest, rows: rows,
                        contentHeight: m.contentHeight, viewport: m.viewport)
                    proxy.scrollTo(aim.id.map(Self.row) ?? Self.end, anchor: UnitPoint(x: 0.5, y: aim.anchor))
                } else {
                    proxy.scrollTo(Self.end, anchor: .bottom)
                }
            }
        } else if let move {
            withTransaction(transaction) {
                proxy.scrollTo(move.id.map(Self.row) ?? Self.end, anchor: UnitPoint(x: 0.5, y: move.anchor))
            }
        }
        report()
        notePlace(now: placedNow)
    }

    /// `on_end`: the module is told when either changes.
    private func report() {
        let now = Said(atEnd: places.follow.bottomShown, following: places.follow.following)
        guard node.bool("on_end"), places.endSaid != now else { return }
        places.endSaid = now
        onAction(node.actionID + ".end", ["at_end": now.atEnd, "following": now.following])
    }

    /// The content's height and the bottom of the content in the scroll
    /// view's own coordinates, and the viewport's height.
    private struct Metrics: Equatable {
        var contentHeight: CGFloat = 0
        var contentEnd: CGFloat = 0
        var viewport: CGFloat = 0
        var conversation: String?
        /// The viewport's top edge on the screen.
        var viewportTop: CGFloat = 0
        /// Each row's place in the content (not on the screen: it changes
        /// only when the layout does, not as the reader scrolls).
        var rows: [ReaderAnchor.Row] = []
    }
    private struct MetricsKey: PreferenceKey {
        static var defaultValue = Metrics()
        static func reduce(value: inout Metrics, nextValue: () -> Metrics) {
            let next = nextValue()
            if next.contentHeight != 0 {
                value.contentHeight = next.contentHeight
                value.contentEnd = next.contentEnd
                value.conversation = next.conversation
            }
            if next.viewport != 0 { value.viewport = next.viewport; value.viewportTop = next.viewportTop }
            value.rows.append(contentsOf: next.rows)
        }
    }

    var body: some View {
        let n = node
        ScrollViewReader { proxy in
            ScrollView(.vertical, showsIndicators: !n.bool("hide_indicators")) {
                VStack(alignment: NodeView.hAlign(n.string("align")), spacing: n.cg("spacing")) {
                    ForEach(n.children) { child in
                        NodeView(node: child, onAction: onAction)
                            .id(Self.row(child.id))
                            .background(GeometryReader { g in
                                let frame = g.frame(in: .named(Self.content))
                                Color.clear.preference(key: MetricsKey.self, value: Metrics(
                                    rows: [.init(id: child.id, top: frame.minY, height: frame.height)]))
                            })
                    }
                    Color.clear.frame(height: ReaderAnchor.endMarkerHeight).id(Self.end)
                }
                .coordinateSpace(name: Self.content)
                .background(GeometryReader { g in
                    Color.clear.preference(key: MetricsKey.self, value: Metrics(
                        contentHeight: g.size.height, contentEnd: g.frame(in: .named(Self.space)).maxY,
                        conversation: n.string("scroll_context")))
                })
            }
            .coordinateSpace(name: Self.space)
            .background(GeometryReader { g in
                Color.clear.preference(key: MetricsKey.self, value: Metrics(
                    viewport: g.size.height, viewportTop: g.frame(in: .global).minY))
            })
            .defaultScrollAnchor(.bottom)
            .transaction {
                // Only the content bottom follows the system's inset changes.
                // A reader's row or the top of a tall reply has its own anchor.
                if #available(iOS 18, macCatalyst 18, *), !places.follow.adjustsToContentBottom {
                    $0.scrollContentOffsetAdjustmentBehavior = .disabled
                }
            }
            .environment(\.panX, CGFloat(n.num("pan_x") ?? 0))
            .environment(\.panEase, n.bool("pan_ease"))
            .modifier(PanReporter(node: n, onAction: onAction))
            .onPreferenceChange(MetricsKey.self) { m in
                guard m.viewport > 0 else { return }
                settle(m, proxy)
            }
            // A `place` asked of a transcript already laid out: nothing changes size, so it is
            // carried out from the last measurement.
            .onChange(of: (n.m["place"] as? [String: Any]).flatMap { PadValue.num($0["token"]) }) { _, _ in
                if let m = places.metrics, placeAsked() != nil { settle(m, proxy) }
            }
            // A new `on_end_token` is a module that has not been told (a bundle that took over).
            .onChange(of: n.num("on_end_token")) { _, _ in
                places.endSaid = nil
                report()
                places.said = nil
                notePlace(now: true)
            }
            // `to_end_token`: each change is an ask to ease to the end. A token met first is
            // taken as shown, so a rebuilt screen does not scroll again.
            .onAppear { places.toEndShown = n.num("to_end_token") }
            .onChange(of: n.num("to_end_token")) { _, token in
                guard let token, places.toEndShown != token else { return }
                places.toEndShown = token
                places.follow.easeToBottom()
                withAnimation(.easeInOut(duration: 0.3)) {
                    proxy.scrollTo(Self.end, anchor: .bottom)
                }
            }
        }
        #if targetEnvironment(simulator) && JEVONS_SIM_LAB
        .modifier(SimLabAssistantInset(isTranscript: n.id == "chatTranscript"))
        #endif
    }
}

/// An image node: SF Symbol, URL/daemon path, or base64 data.
private struct ImageNode: View {
    let node: NodeContent
    @ObservedObject private var images = ImageCache.shared

    var body: some View {
        let _ = images.generation
        if let name = node.string("symbol") {
            Image(systemName: name).resizable().aspectRatio(contentMode: mode).modifier(Rendering(node: node))
        } else if let src = ImageSource(node.m), let ui = images.image(src) {
            Image(uiImage: ui).resizable().aspectRatio(contentMode: mode)
        } else {
            Color.clear
        }
    }

    private var mode: ContentMode { node.string("fit") == "fill" ? .fill : .fit }

    /// Symbols: "multicolor"/"hierarchical"/"palette" rendering.
    private struct Rendering: ViewModifier {
        let node: NodeContent
        func body(content: Content) -> some View {
            switch node.string("rendering") {
            case "multicolor": content.symbolRenderingMode(.multicolor)
            case "hierarchical": content.symbolRenderingMode(.hierarchical)
            case "palette": content.symbolRenderingMode(.palette)
            default: content
            }
        }
    }
}

/// A generic normalized pointer surface. Interaction policy stays in Luau.
private struct PresentationFrame: ViewModifier {
    let width: CGFloat?
    let height: CGFloat?
    func body(content: Content) -> some View {
        if #available(iOS 18.0, *), width != nil || height != nil {
            content.frame(width: width, height: height).presentationSizing(.fitted)
        } else { content }
    }
}

private struct Pointable: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction
    /// A drag is under way: the next report is a move, not a start.
    @State private var dragging = false

    func body(content: Content) -> some View {
        if node.bool("on_pointer"), node.bool("multi_touch") {
            content.overlay {
                FingerPad { points, phase, last in
                    onAction(node.actionID, ["x": last.x, "y": last.y, "phase": phase,
                                             "touches": points.map { ["x": $0.x, "y": $0.y] }])
                }
            }
        } else if node.bool("on_pointer") {
            content.overlay {
                GeometryReader { geometry in
                    // phase says where in the drag a report is, so a module
                    // that follows the pointer's travel (a marble) knows a
                    // new drag from a continued one.
                    let report = { (at: CGPoint, phase: String) in
                        onAction(node.actionID, ["x": at.x / max(1, geometry.size.width),
                                                 "y": at.y / max(1, geometry.size.height),
                                                 "phase": phase])
                    }
                    Color.clear.contentShape(Rectangle())
                        .gesture(DragGesture(minimumDistance: 0)
                            .onChanged { value in
                                report(value.location, dragging ? "moved" : "began")
                                dragging = true
                            }
                            .onEnded { value in
                                report(value.location, "ended")
                                dragging = false
                            })
                }
            }
        } else { content }
    }
}

/// `multi_touch = true` on an `on_pointer` node: every finger down on it,
/// first down first, from 0 to 1 across it. A finger that lifts while others
/// stay is a "moved" without it; the drag ends with none. It holds its touches
/// from the start, so a sheet or a scroll under it does not take the drag.
private struct FingerPad: UIViewRepresentable {
    let report: (_ points: [CGPoint], _ phase: String, _ last: CGPoint) -> Void

    func makeUIView(context: Context) -> Pad { Pad() }
    func updateUIView(_ pad: Pad, context: Context) { pad.fingers.report = report }

    final class Pad: UIView {
        let fingers = Fingers(target: nil, action: nil)
        init() {
            super.init(frame: .zero)
            isMultipleTouchEnabled = true
            addGestureRecognizer(fingers)
        }
        required init?(coder: NSCoder) { nil }
    }

    final class Fingers: UIGestureRecognizer {
        var report: (([CGPoint], String, CGPoint) -> Void)?
        private var down: [UITouch] = []
        private var last = CGPoint.zero

        private func at(_ touch: UITouch) -> CGPoint {
            guard let view else { return .zero }
            let p = touch.location(in: view)
            return CGPoint(x: p.x / max(1, view.bounds.width), y: p.y / max(1, view.bounds.height))
        }
        private func say(_ phase: String) {
            if let first = down.first { last = at(first) }
            report?(down.map(at), phase, last)
        }
        override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
            let starts = down.isEmpty
            down += touches
            state = starts ? .began : .changed
            say(starts ? "began" : "moved")
        }
        override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) {
            state = .changed
            say("moved")
        }
        private func lift(_ touches: Set<UITouch>, _ over: UIGestureRecognizer.State) {
            if let first = down.first { last = at(first) }
            down.removeAll(where: touches.contains)
            if down.isEmpty {
                state = over
                report?([], "ended", last)
            } else {
                state = .changed
                say("moved")
            }
        }
        override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) { lift(touches, .ended) }
        override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) { lift(touches, .cancelled) }
        override func reset() {
            if !down.isEmpty {
                down = []
                report?([], "ended", last)
            }
        }
    }
}

/// A level_meter node: a ring about its middle (Orbit). A bar enters at 12
/// o'clock and glides clockwise round in `period` seconds: a dot when silent,
/// else a spike that grows outwards only. It redraws only itself. With Reduce
/// Motion it moves only as levels arrive.
private struct LevelMeterNode: View {
    let bars: Int
    let inner: Double, dot: Double, reach: Double
    let tint: Color
    let over: Double, full: Double
    let period: Double
    let counting: Bool
    @ObservedObject private var loudness = Loudness.shared
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        TimelineView(.animation(paused: reduceMotion)) { _ in
            let now = ProcessInfo.processInfo.systemUptime
            let ring = loudness.orbit.at(now, period: period, count: bars, counting: counting,
                                         quiet: loudness.quiet(over), full: full)
            Canvas { ctx, size in
                for bar in ring {
                    // The square root lifts quiet speech clear of the dot.
                    let long = dot + bar.height.squareRoot() * (reach - dot)
                    var spike = ctx
                    spike.translateBy(x: size.width / 2, y: size.height / 2)
                    spike.rotate(by: .radians((now - bar.born) / period * 2 * .pi))
                    spike.fill(Path(roundedRect: CGRect(x: -dot / 2, y: -inner - long, width: dot, height: long), cornerRadius: dot / 2),
                               with: .color(tint))
                }
            }
        }
        // What it shows is said by the microphone button under it.
        .accessibilityHidden(true)
    }
}

/// A display list drawn in the node's own coordinates.
/// A stack in depth whose children each sit at their own alignment (`frame_align`), else the stack's.
/// SwiftUI's ZStack takes one alignment for all of them, and a frame's alignment on a child that is
/// no larger than itself moves nothing: a badge asked to sit at a button's top-right corner sat in
/// its middle, over the icon. Like ZStack, the stack is as large as its largest child.
private struct PlacedStack: Layout {
    struct Place: LayoutValueKey { static let defaultValue: String? = nil }
    let fallback: String?

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        var size = CGSize.zero
        for view in subviews {
            let fit = view.sizeThatFits(proposal)
            size = CGSize(width: max(size.width, fit.width), height: max(size.height, fit.height))
        }
        return size
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let room = ProposedViewSize(bounds.size)
        for view in subviews {
            let fit = view.sizeThatFits(room)
            let (x, y) = Self.fractions(view[Place.self] ?? fallback)
            view.place(at: CGPoint(x: bounds.minX + (bounds.width - fit.width) * x, y: bounds.minY + (bounds.height - fit.height) * y),
                       anchor: .topLeading, proposal: room)
        }
    }

    /// How far along the free room a child sits, across and down, for the names ChromeTree.alignment knows.
    private static func fractions(_ name: String?) -> (CGFloat, CGFloat) {
        switch name {
        case "topLeading": return (0, 0)
        case "top": return (0.5, 0)
        case "topTrailing": return (1, 0)
        case "leading": return (0, 0.5)
        case "trailing": return (1, 0.5)
        case "bottomLeading": return (0, 1)
        case "bottom": return (0.5, 1)
        case "bottomTrailing": return (1, 1)
        default: return (0.5, 0.5)
        }
    }
}

private struct DrawingNode: View {
    let ops: [DrawOp]
    @ObservedObject private var images = ImageCache.shared

    var body: some View {
        let _ = images.generation
        Canvas { ctx, _ in DisplayList.draw(ops, in: &ctx) }
    }
}

extension View {
    /// Applies `apply` only when there is a value.
    @ViewBuilder
    func ifSome<T, V: View>(_ value: T?, _ apply: (Self, T) -> V) -> some View {
        if let value { apply(self, value) } else { self }
    }
}

/// Collects where nodes with ids were laid out while a tree is measured
/// off screen (host.measure, 🎯T157).
final class FrameCollector {
    static let space = "host.measure"
    private(set) var frames: [String: CGRect] = [:]

    func record(_ id: String, _ frame: CGRect) {
        frames[id] = frame
    }
}

private struct PanXKey: EnvironmentKey { static let defaultValue: CGFloat = 0 }
private struct PanEaseKey: EnvironmentKey { static let defaultValue = false }
extension EnvironmentValues {
    var panX: CGFloat {
        get { self[PanXKey.self] }
        set { self[PanXKey.self] = newValue }
    }
    var panEase: Bool {
        get { self[PanEaseKey.self] }
        set { self[PanEaseKey.self] = newValue }
    }
}

/// `on_pan = true` on a scroll: a clearly sideways drag to the left on it is reported as the
/// scroll's own action, {dx: points the finger is left of where it went down, phase: "began" |
/// "moved" | "ended"}. What it means is the module's. A drag that is not clearly sideways is
/// the scroll's, as are taps and long presses on what it holds.
private struct PanReporter: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction
    /// How far a finger must go before it is a drag at all, and the slop PanTracker judges it by.
    private static let slop: CGFloat = 10

    @State private var tracker = PanTracker(slop: PanReporter.slop)
    /// True while a finger is down: when it goes, however it went, an ended drag is reported.
    @GestureState private var touching = false

    func body(content: Content) -> some View {
        if node.bool("on_pan") {
            content
                // A drag decided as the module's does not scroll as well. Undecided, the scroll keeps it.
                .scrollDisabled(tracker.holdsScroll)
                .simultaneousGesture(DragGesture(minimumDistance: Self.slop)
                    .updating($touching) { _, state, _ in state = true }
                    .onChanged { value in
                        if let said = tracker.drag(across: value.translation.width, along: value.translation.height) {
                            report(said)
                        }
                    }
                    .onEnded { _ in finish() })
                // A cancelled touch ends no gesture, but it ends the touch.
                .onChange(of: touching) { _, now in
                    if !now { finish() }
                }
                // The transcript rebuilt in the middle of a drag takes its state and its gesture with
                // it: the module is told the drag ended, so the bubbles do not stay slid.
                .onDisappear { finish() }
        } else { content }
    }

    private func finish() {
        if let said = tracker.end() { report(said) }
    }

    private func report(_ said: PanTracker.Report) {
        let phase = said == .began ? "began" : said == .moved ? "moved" : "ended"
        onAction(node.actionID, ["dx": Double(tracker.left), "phase": phase])
    }
}

/// `on_swipe = {dir, min_dx, max_ms, ratio}` on a stack: one finger that goes at least `min_dx`
/// points sideways, within `max_ms` of the drag beginning and with no more than 1/`ratio` of that up
/// or down, is reported as the stack's own action "<id>.swipe", {dir: "left" | "right", dx, dy, ms}.
/// What it means, and how it looks, is the module's (Android's SwipeWatch makes the same decision
/// as the finger moves; here it is made as the finger lifts, and the drag is not taken from what is
/// under it, so taps, long presses and the caret are as they were).
private struct SwipeReporter: ViewModifier {
    let node: NodeContent
    let onAction: NodeAction

    @State private var began: Date?

    func body(content: Content) -> some View {
        if let ask = node.m["on_swipe"] as? [String: Any], !node.id.isEmpty {
            let minDx = PadValue.cg(ask["min_dx"]) ?? 200
            let maxMs = PadValue.num(ask["max_ms"]) ?? 300
            let ratio = PadValue.cg(ask["ratio"]) ?? 3
            let allowed = ask["dir"] as? String ?? "both"
            content.simultaneousGesture(DragGesture(minimumDistance: 10)
                .onChanged { _ in if began == nil { began = Date() } }
                .onEnded { value in
                    defer { began = nil }
                    let ms = (began.map { Date().timeIntervalSince($0) } ?? 0) * 1000
                    let dx = value.translation.width, dy = value.translation.height
                    guard ms <= maxMs, abs(dx) >= minDx, abs(dx) >= ratio * abs(dy) else { return }
                    let dir = dx > 0 ? "right" : "left"
                    guard allowed == "both" || allowed == dir else { return }
                    onAction(node.actionID + ".swipe", ["dir": dir, "dx": Double(abs(dx)), "dy": Double(abs(dy)), "ms": ms])
                })
        } else { content }
    }
}

private struct FrameCollectorKey: EnvironmentKey {
    static let defaultValue: FrameCollector? = nil
}

extension EnvironmentValues {
    var frameCollector: FrameCollector? {
        get { self[FrameCollectorKey.self] }
        set { self[FrameCollectorKey.self] = newValue }
    }
}

/// host.measure and host.frame: sizes from the real layout, never estimates.
@MainActor
enum NodeMeasure {
    /// Node types that are one view for the whole app.
    static let notMeasurable: Set<String> = ["canvas", "navigation"]

    private static func measurable(_ n: ViewNode, depth: Int = 0) -> Bool {
        guard depth <= 32, !notMeasurable.contains(n.type) else { return false }
        return n.children.allSatisfy { measurable($0, depth: depth + 1) }
    }

    private static var measuring: UIWindow?
    /// How far off the screen's corner the measuring window sits, in points.
    private static let offscreen: CGFloat = 20_000

    private static func hasNamedChild(_ n: ViewNode) -> Bool {
        n.children.contains { $0.m["id"] is String || hasNamedChild($0) }
    }

    /// host.measure(node, constraints): {width, height, children = {[id] =
    /// {x, y, width, height}}} in points, from SwiftUI's own layout of the
    /// same NodeView that is drawn. A list of nodes answers a list.
    /// constraints: {max_width?, max_height?} (the room there is) or
    /// {width?, height?} (the size it is given).
    static func measure(_ spec: Any?, _ constraints: [String: Any], model: SceneModel?) -> Any? {
        if let list = spec as? [Any] {
            return list.map { one($0 as? [String: Any] ?? [:], constraints, model) }
        }
        return one((spec as? [String: Any]) ?? [:], constraints, model)
    }

    private static func one(_ spec: [String: Any], _ c: [String: Any], _ model: SceneModel?) -> [String: Any] {
        guard let node = ViewNode.parse(spec) else { return ["error": "measure needs a node with a type"] }
        guard measurable(node) else { return ["error": "a \(node.type) cannot be measured"] }
        let collector = FrameCollector()
        let view = NodeView(node: node) { _, _ in }
            .coordinateSpace(name: FrameCollector.space)
            .environment(\.frameCollector, collector)
        let hosting: UIHostingController<AnyView> = UIHostingController(
            rootView: model.map { AnyView(view.environmentObject($0)) } ?? AnyView(view))
        hosting.safeAreaRegions = []
        let room = CGSize(width: PadValue.cg(c["width"]) ?? PadValue.cg(c["max_width"]) ?? .greatestFiniteMagnitude,
                          height: PadValue.cg(c["height"]) ?? PadValue.cg(c["max_height"]) ?? .greatestFiniteMagnitude)
        var size = hosting.sizeThatFits(in: room)
        if let exact = PadValue.cg(c["width"]) { size.width = exact }
        if let exact = PadValue.cg(c["height"]) { size.height = exact }
        // Named children report their frames only in a real layout pass, and
        // SwiftUI runs one only in a window: one kept off the screen's edge,
        // never key, shown for the length of this call.
        if hasNamedChild(node), let scene = Presenter.activeScene {
            let window = measuring ?? UIWindow(windowScene: scene)
            measuring = window
            window.windowLevel = .normal - 1
            window.isUserInteractionEnabled = false
            window.frame = CGRect(origin: CGPoint(x: -offscreen, y: -offscreen), size: size)
            window.rootViewController = hosting
            window.isHidden = false
            window.layoutIfNeeded()
            hosting.view.layoutIfNeeded()
            CATransaction.flush()
            window.isHidden = true
            window.rootViewController = nil
        }
        var result: [String: Any] = ["width": size.width, "height": size.height]
        var children: [String: Any] = [:]
        for (id, f) in collector.frames where id != (spec["id"] as? String) {
            children[id] = ["x": f.minX, "y": f.minY, "width": f.width, "height": f.height]
        }
        if !children.isEmpty { result["children"] = children }
        return result
    }
}
