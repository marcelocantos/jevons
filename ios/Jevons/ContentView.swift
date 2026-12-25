// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI

/// The pad's screen: whatever the module bundle's view tree says, the
/// chat included. Swift adds nothing of its own,
/// except a last-resort screen for when there is no bundle to run.
struct ContentView: View {
    @EnvironmentObject var model: SceneModel

    var body: some View {
        Screen(chrome: model.runtime.chrome, health: model.runtime.health)
    }
}

private struct Screen: View {
    @EnvironmentObject var model: SceneModel
    @ObservedObject var chrome: ChromeLayer
    @ObservedObject var health: ModuleHealth
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        GeometryReader { geo in
            Group {
                if let root = chrome.tree.root {
                    NodeView(node: root, onAction: model.runtime.nodeAction)
                        .background(CoveredSelection())
                        // A tapped link in text: the bundle decides what it
                        // opens (app.on_link, links.luau); an older bundle
                        // leaves it to the system, which opens web links
                        // only (ViewTree.markdown). A hold is the link menu
                        // (linkmenu.luau).
                        .environment(\.openURL, OpenURLAction { url in
                            if LinkHold.swallows(url) { return .handled }
                            return model.runtime.deliver("on_link", [["url": url.absoluteString, "hold": false]])
                                ? .handled : .systemAction
                        })
                        .environment(\.holdLink, { url in
                            _ = model.runtime.deliver("on_link", [["url": url.absoluteString, "hold": true]])
                        })
                } else {
                    lastResort
                }
            }
            .onAppear { model.screen = (geo.size, geo.safeAreaInsets) }
            .onChange(of: geo.size) { _, size in model.screen = (size, geo.safeAreaInsets) }
            // app.on_appearance: the system setting, not the paper.
            .onChange(of: colorScheme) { _, scheme in model.appearanceChanged(scheme) }
        }
        // host.system_ui({status_bar = "hidden"}).
        .statusBarHidden(chrome.statusBarHidden)
    }

    /// What the pad shows with no Luau to run: first launch, or no cached
    /// bundle, before a daemon has been reached (the app carries no
    /// modules, 🎯T28.1.9). It is the one screen Swift draws itself, kept to
    /// what it takes to reach a daemon, with the same accessibility ids as
    /// the modules' recovery screens.
    private var lastResort: some View {
        LastResort(health: health)
    }
}

private struct LastResort: View {
    @EnvironmentObject var model: SceneModel
    @ObservedObject var health: ModuleHealth
    private let name = Bundle.main.object(forInfoDictionaryKey: "CFBundleDisplayName") as? String
        ?? Bundle.main.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "App"

    private var help: String {
        #if targetEnvironment(macCatalyst)
        return "Check that Tailscale is connected and Jevons is running on this Mac."
        #else
        return "Connect this device and your Mac to Tailscale. Check that Jevons is running on the Mac."
        #endif
    }

    var body: some View {
        VStack(spacing: 14) {
            Text(name).font(.title2.weight(.semibold)).accessibilityIdentifier("title")
            if health.failure != nil {
                Text("Jevons couldn’t load. Retry to download it again.")
                    .accessibilityIdentifier("serviceUnavailable")
            } else if model.connectionFailed {
                Text("Can't reach \(name)").font(.headline)
                    .accessibilityIdentifier("serviceUnavailable")
                Text(help)
                    .font(.callout)
            } else {
                ProgressView("Connecting to \(name)…")
            }
            Button("Retry") {
                #if JEVONS_MAC_LAB
                MacLab.output("retry clicked")
                #endif
                model.retryConnection()
            }
                .fixedSize(horizontal: false, vertical: true)
                .buttonStyle(.bordered)
                .accessibilityIdentifier("retryConnection")
                #if JEVONS_MAC_LAB
                .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { rect in
                    MacLab.frames["retryConnection"] = rect
                }
                #endif
        }
        .multilineTextAlignment(.center)
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}
