// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import AppKit
import Carbon.HIToolbox

// Mac Catalyst cannot compile AppKit code. The signed test build loads
// these two functions to dispatch to its own window and menu. No global
// events, cursor movement, clipboard access or accessibility permission.
@MainActor
private var window: NSWindow? {
    NSApp.windows.first { $0.isVisible && $0.canBecomeMain && $0.level == .normal }
}

@MainActor
@_cdecl("labKey")
public func labKey(_ character: UInt16) -> Bool {
    guard let window, let scalar = Unicode.Scalar(character) else { return false }
    let chars = String(scalar)
    let code: Int
    switch chars {
    case "l": code = kVK_ANSI_L
    case ",": code = kVK_ANSI_Comma
    case "\r": code = kVK_Return
    case "\u{1b}": code = kVK_Escape
    default: return false
    }
    guard let event = NSEvent.keyEvent(with: .keyDown, location: .zero,
            modifierFlags: code == kVK_Escape ? [] : .command,
            timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
            context: nil, characters: chars, charactersIgnoringModifiers: chars,
            isARepeat: false, keyCode: UInt16(code)) else { return false }
    return NSApp.mainMenu?.performKeyEquivalent(with: event) == true
}

@MainActor
@_cdecl("labClick")
public func labClick(_ x: Double, _ y: Double, _ count: Int) -> Bool {
    guard let window else { return false }
    let location = CGPoint(x: x, y: window.frame.height - y)
    guard let view = window.contentView?.hitTest(location) else { return false }
    // Zero requests one hold. Let Catalyst recognise the gesture before
    // lifting on the same view, even if the button changed under it.
    for clicks in 1...max(1, count) {
        for type in [NSEvent.EventType.leftMouseDown, .leftMouseUp] {
            guard let event = NSEvent.mouseEvent(with: type, location: location, modifierFlags: [],
                    timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
                    context: nil, eventNumber: 0, clickCount: clicks, pressure: 1) else { return false }
            if type == .leftMouseDown { view.mouseDown(with: event) }
            else if count == 0 {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.75) { view.mouseUp(with: event) }
            } else { view.mouseUp(with: event) }
        }
    }
    return true
}

/// One real key press, down and up, sent through the app's own event queue: what a hardware
/// keyboard does, as far as this process can tell. The key goes where AppKit and UIKit send it
/// (menus, the key window's first responder). Shift is the only modifier.
/// The event is made from a CGEvent, which is what a keyboard's event is; an NSEvent made by
/// hand has none, and Catalyst's key handling stops on it. Nothing is posted to the system.
@MainActor
@_cdecl("labRawKey")
public func labRawKey(_ code: UInt16, _ characters: UnsafePointer<CChar>, _ shift: Bool) -> Bool {
    guard window != nil else { return false }
    let chars = Array(String(cString: characters).utf16)
    for down in [true, false] {
        guard let cg = CGEvent(keyboardEventSource: CGEventSource(stateID: .privateState), virtualKey: CGKeyCode(code), keyDown: down)
        else { return false }
        cg.flags = shift ? .maskShift : []
        chars.withUnsafeBufferPointer { cg.keyboardSetUnicodeString(stringLength: chars.count, unicodeString: $0.baseAddress) }
        guard let event = NSEvent(cgEvent: cg) else { return false }
        NSApp.sendEvent(event)
    }
    return true
}
