// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI
#if !targetEnvironment(macCatalyst)
import GoogleMaps
#endif

struct NativeMap: View {
    let node: NodeContent
    @Environment(\.frameCollector) private var measuring
    @Environment(\.scenePhase) private var phase

    var body: some View {
        #if !targetEnvironment(macCatalyst)
        if measuring != nil {
            Color.clear
        } else if phase == .active, MapSurface.available {
            MapSurface(node: node).clipped().privacySensitive()
        } else {
            Text(node.string("fallback") ?? "")
        }
        #else
        Text(node.string("fallback") ?? "")
        #endif
    }
}

#if !targetEnvironment(macCatalyst)
@MainActor
private struct MapSurface: UIViewRepresentable {
    let node: NodeContent
    static let available: Bool = {
        guard let url = Bundle.main.url(forResource: "MapsKey", withExtension: nil),
              let key = try? String(contentsOf: url, encoding: .utf8) else { return false }
        return GMSServices.provideAPIKey(key.trimmingCharacters(in: .whitespacesAndNewlines))
    }()

    func makeUIView(context: Context) -> GMSMapView {
        let map = GMSMapView(options: GMSMapViewOptions())
        map.settings.setAllGesturesEnabled(false)
        map.settings.compassButton = false
        map.isMyLocationEnabled = false
        return map
    }

    final class Coordinator {
        var spec: NSDictionary?
    }

    func makeCoordinator() -> Coordinator { Coordinator() }

    func updateUIView(_ map: GMSMapView, context: Context) {
        let spec = node.m as NSDictionary
        if context.coordinator.spec == spec { return }
        context.coordinator.spec = spec
        map.overrideUserInterfaceStyle = node.string("theme") == "dark" ? .dark : .light
        map.camera = GMSCameraPosition.camera(withLatitude: node.num("lat") ?? 0,
                                              longitude: node.num("lon") ?? 0, zoom: Float(node.num("zoom") ?? 16))
        map.clear()
        for case let m as [String: Any] in PadValue.list(node.m["markers"]) {
            guard let lat = PadValue.num(m["lat"]), let lon = PadValue.num(m["lon"]) else { continue }
            let marker = GMSMarker(position: CLLocationCoordinate2D(latitude: lat, longitude: lon))
            marker.isTappable = false
            marker.map = map
        }
    }

    static func dismantleUIView(_ map: GMSMapView, coordinator: Coordinator) {
        map.clear()
        coordinator.spec = nil
    }
}
#endif
