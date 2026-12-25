// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import LocalAuthentication
import os
import Security
import UIKit

/// Step-up (docs/design/step-up.md): the owner's Touch ID or Face ID on one especially unsafe
/// action. The host adds two things and nothing else. `host.step_up_key(cb)` answers this
/// device's step-up public key, made on first use. `host.step_up_sign(challenge, cb)` asks for
/// the biometric and, on a match, signs the challenge.
///
/// The key is a P-256 key made in the Secure Enclave, which never leaves it, usable only
/// while the device is unlocked and only after a biometric match by a finger or face that
/// was enrolled when the key was made (`biometryCurrentSet`): enrolling another invalidates
/// it, and the passcode cannot stand in. Luau never holds it; nothing of it is stored but
/// the keychain's own reference to the enclave key.
///
/// The key signs nothing but a step-up challenge (StepUpChallenge.parse). `sign` is the one way
/// any approval on this device reaches the biometric: it shows the host's own sheet
/// (StepUpSheet) with the heading, summary and detail read out of the very bytes that are
/// signed, and the biometric comes by itself over it after a pause, with no Confirm between
/// (StepUpGate).
/// The sheet stays up behind the biometric, and the biometric goes with it: a sheet that
/// leaves, or a scene that goes behind, cancels it.
enum StepUp {
    private static let tag = Data("com.canticode.jevons.step-up.1".utf8)
    /// The DER SubjectPublicKeyInfo header of a P-256 key, before its 65-byte X9.63 point.
    private static let spkiHeader = Data([
        0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x02, 0x01,
        0x06, 0x08, 0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
    ])
    /// One prompt at a time.
    @MainActor private static var asking = false { didSet { let now = asking; showingFlag.withLock { $0 = now } } }
    private static let showingFlag = OSAllocatedUnfairLock(initialState: false)
    /// Whether an approval is up, from any thread: nothing of this app's alerts over it.
    static var showing: Bool { showingFlag.withLock { $0 } }
    @MainActor private static var touches = StepUpTouches()
    private static var uptime: Int64 { Int64(ProcessInfo.processInfo.systemUptime * 1000) }

    /// An approval button was activated (ViewTree): the owner's tap, by finger, VoiceOver,
    /// Switch Control, a keyboard or a pointer. A module cannot activate one. Followed by
    /// `tapDone` once what the activation runs has run. None counts while an approval is up.
    @MainActor static func tapped() {
        if !asking { touches.tap() }
    }
    /// The approval button's activation has been handled.
    @MainActor static func tapDone() { touches.tapDone() }
    /// The tap for an approval being asked for now, spent by asking: what `sign` is given. Call
    /// as host.step_up_sign is called, inside the activation that made the call, not after it.
    @MainActor static func claim() -> Int64? { touches.begin(now: uptime) }

    private static func problem(_ code: String) -> [String: Any] {
        let words: String
        switch code {
        case "no_biometric": words = "No fingerprint or face is set up on this device."
        case "rekeyed": words = "This device's fingerprints or face changed, so it made a new key. The new key has to be trusted before this device can approve again."
        case "invalid": words = "That is not a request this device can approve."
        case "clock": words = "That request ends too far ahead of this device's clock. Check this device's clock (it may be slow) and try again."
        case "lapsed": words = "That request has lapsed."
        case "busy": words = "Another approval is waiting for you."
        case "lockout": words = "Too many attempts. Unlock the device and try again."
        case "failed": words = "The approval did not finish. Try again."
        case "untapped": words = "Tap the button again to approve."
        default: words = "This device cannot approve with a fingerprint or face."
        }
        return ["problem": words, "code": code]
    }

    /// Why this device cannot approve with a biometric now: a code, or nil when it can.
    private static func unable() -> String? {
        var error: NSError?
        if LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &error) { return nil }
        switch (error as? LAError)?.code {
        case .biometryNotEnrolled, .passcodeNotSet: return "no_biometric"
        case .biometryLockout: return "lockout"
        default: return "unavailable"
        }
    }

    private static func query(_ context: LAContext? = nil) -> [String: Any] {
        var q: [String: Any] = [
            kSecClass as String: kSecClassKey, kSecAttrApplicationTag as String: tag,
            kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom, kSecReturnRef as String: true,
        ]
        if let context { q[kSecUseAuthenticationContext as String] = context }
        return q
    }

    private static func find(_ context: LAContext? = nil) -> SecKey? {
        var item: CFTypeRef?
        guard SecItemCopyMatching(query(context) as CFDictionary, &item) == errSecSuccess, let item else { return nil }
        return (item as! SecKey)
    }

    private static func generate() -> SecKey? {
        guard let access = SecAccessControlCreateWithFlags(nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
                                                           [.privateKeyUsage, .biometryCurrentSet], nil) else { return nil }
        var attributes: [String: Any] = [
            kSecAttrKeyType as String: kSecAttrKeyTypeECSECPrimeRandom, kSecAttrKeySizeInBits as String: 256,
            kSecPrivateKeyAttrs as String: [
                kSecAttrIsPermanent as String: true, kSecAttrApplicationTag as String: tag, kSecAttrAccessControl as String: access,
            ] as [String: Any],
        ]
        #if !targetEnvironment(simulator)
        // A simulator has no Secure Enclave: there, and only there, the key is the keychain's.
        attributes[kSecAttrTokenID as String] = kSecAttrTokenIDSecureEnclave
        #endif
        return SecKeyCreateRandomKey(attributes as CFDictionary, nil)
    }

    private static func forget() {
        SecItemDelete([kSecClass as String: kSecClassKey, kSecAttrApplicationTag as String: tag] as CFDictionary)
    }

    /// host.step_up_key: this device's step-up key, or {problem, code}. `asked` is the host's own
    /// reading of the service's row (PadRuntime), never a bundle's word. The answer is the
    /// host's fact for the service, which the host writes itself (pad_state, step_up_key):
    /// {public_key} base64 of the key's DER SubjectPublicKeyInfo, {challenge} what the service
    /// asked, {platform}, and an empty {attestation}.
    ///
    /// iOS gives no proof of a Secure Enclave key that the service could check (App Attest
    /// proves the app, not this key or what it takes to use it). So the service never takes
    /// this key on trust: it waits for the fingerprint of a device that already approves
    /// (docs/design/step-up.md, "Enrolment").
    static func key(asked: String) -> [String: Any] {
        let scalars = Array(asked.unicodeScalars)
        guard (16...64).contains(scalars.count), scalars.allSatisfy({
            ("a"..."z").contains($0) || ("A"..."Z").contains($0) || ("0"..."9").contains($0) || $0 == "-" || $0 == "_"
        }) else { return problem("invalid") }
        if let code = unable() { return problem(code) }
        guard let key = find() ?? generate(), let pub = SecKeyCopyPublicKey(key),
              let point = SecKeyCopyExternalRepresentation(pub, nil) as Data?, point.count == 65 else {
            return problem("unavailable")
        }
        return ["public_key": (spkiHeader + point).base64EncodedString(), "challenge": asked, "attestation": [String](), "platform": "ios"]
    }

    /// The name of this device's step-up key (the SHA-256 of its DER SubjectPublicKeyInfo,
    /// hex), or nil when it has none.
    static func keyName() -> String? {
        guard let key = find(), let pub = SecKeyCopyPublicKey(key), let point = SecKeyCopyExternalRepresentation(pub, nil) as Data?, point.count == 65 else { return nil }
        return StepUpChallenge.keyName(der: spkiHeader + point)
    }

    /// host.step_up_show_key: shows the name of this device's key in the host's own alert.
    /// It is what the owner compares with the key a program on the Mac says it is about to
    /// trust, so it comes from the key in this device's enclave and from nowhere a bundle or
    /// the Mac can write. The bundle hands it nothing and is told nothing.
    @MainActor static func showKey() {
        guard let presenter = Presenter.top else { return }
        let name = keyName()
        let alert = UIAlertController(title: "This device's fingerprint key",
                                      message: name.map { StepUpChallenge.groups($0) + "\n\nCompare all sixteen groups with the key marked NEW for this device on the approving device's screen, before its fingerprint, and at the Mac. If any differs, cancel there." }
                                          ?? "This device has no fingerprint key yet.",
                                      preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "Done", style: .default))
        presenter.present(alert, animated: true)
    }

    /// host.step_up_sign: shows the host's own sheet of what the challenge says (its summary
    /// and every line of its detail), asks for the biometric over it, and answers {signature}
    /// (base64 of the DER ECDSA signature over the challenge's bytes), {cancelled = true}, or
    /// {problem, code}. `shown` is the text of the detail's lines: a challenge whose digest is
    /// not of exactly that text is not signed, and neither is one with a line this host cannot
    /// show whole.
    /// `notBefore` is what `claim` answered as the call was made.
    @MainActor static func sign(_ text: String, shown: String, notBefore: Int64?) async -> [String: Any] {
        guard let challenge = StepUpChallenge.parse(text), challenge.lines(shown: shown) != nil else { return problem("invalid") }
        let now = Int64(Date().timeIntervalSince1970 * 1000)
        if challenge.expires <= now { return problem("lapsed") }
        // One that ends further ahead than its action's life was not made by a tap here, or this
        // clock is slow: not drawn, not signed.
        if !challenge.timely(now: now) { return problem(challenge.tooFarAhead(now: now) ? "clock" : "invalid") }
        if let code = unable() { return problem(code) }
        if asking { return problem("busy") }
        // Nothing is shown and nothing asked: a prompt never comes to an owner who did not ask.
        guard let notBefore else { return problem("untapped") }
        asking = true
        defer {
            asking = false
            touches.end(at: uptime)
        }
        guard find() != nil else {
            // The key is gone: a finger or face was added, which invalidates it. A new one is
            // made now, which the service enrols only once another device has approved it.
            forget()
            _ = generate()
            return problem("rekeyed")
        }
        // The host's own sheet, with the words about to be signed; the biometric comes over it
        // by itself (StepUpGate).
        guard let said = challenge.confirmation(shown: shown), let pictures = StepUpSheet.pictures(said) else { return problem("invalid") }
        guard let presenter = Presenter.top else { return problem("unavailable") }
        let (answer, sheet) = await StepUpSheet.ask(said, pictures: pictures, notBefore: notBefore, from: presenter)
        switch answer {
        case .proceed: break
        case .cancelled: return ["cancelled": true]
        case .lapsed: return problem("lapsed")
        }
        // The sheet is still up, behind the biometric: it goes when that has answered.
        guard let sheet else { return ["cancelled": true] }
        let result = await biometric(challenge, under: sheet)
        await sheet.close()
        return result
    }

    /// The biometric and the signature, once the sheet has shown all of what is signed. The sheet
    /// holds the biometric's context while it is up: if the sheet leaves or its scene goes behind
    /// before the biometric has answered, the context is invalidated and nothing is signed.
    @MainActor private static func biometric(_ challenge: StepUpChallenge, under sheet: StepUpSheet) async -> [String: Any] {
        if !challenge.timely(now: Int64(Date().timeIntervalSince1970 * 1000)) { return problem("lapsed") }
        let context = LAContext()
        context.localizedCancelTitle = "Cancel"
        // No passcode in the biometric's place.
        context.localizedFallbackTitle = ""
        guard sheet.guarding(context) else { return ["cancelled": true] }
        do {
            // The words are the challenge's own, out of the bytes about to be signed.
            try await context.evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics,
                                             localizedReason: (StepUpChallenge.heading(challenge.action) ?? "") + ". " + challenge.summary)
        } catch let error as LAError {
            switch error.code {
            case .userCancel, .appCancel, .systemCancel, .userFallback: return ["cancelled": true]
            case .biometryLockout: return problem("lockout")
            case .biometryNotEnrolled: return problem("no_biometric")
            default: return problem("failed")
            }
        } catch {
            return problem("failed")
        }
        defer { context.invalidate() }
        // The sheet went while the biometric was up (it answers from a context that was
        // invalidated too late to stop it): nothing is signed, and the key is not touched, so a
        // refusal from a dead context is never read as a dead key.
        if sheet.left { return ["cancelled": true] }
        guard let key = find(context) else { return problem("failed") }
        var error: Unmanaged<CFError>?
        guard let signature = SecKeyCreateSignature(key, .ecdsaSignatureMessageX962SHA256, challenge.bytes as CFData, &error) as Data? else {
            let code = (error?.takeRetainedValue()).map { CFErrorGetCode($0) } ?? 0
            if code == Int(errSecAuthFailed) || code == Int(errSecItemNotFound) {
                forget()
                _ = generate()
                return problem("rekeyed")
            }
            return problem("failed")
        }
        return ["signature": signature.base64EncodedString()]
    }
}

/// The host's sheet for a step-up challenge: what is about to be signed, in the host's
/// own drawing, with Confirm and Cancel. It is up before any biometric is asked for and stays
/// up behind it, so the owner has the words in front of them on Face ID as on Touch ID. The bundle draws none of it
/// and cannot dismiss or cover it: it is a modal sheet of the app's own window, and while it is
/// up the host presents nothing else the bundle asks for (ExclusivePresentation, Presenter.top):
/// a photo picker, share sheet or file dialog asked for then is refused, not put over it.
@MainActor final class StepUpSheet: UIViewController, UIAdaptivePresentationControllerDelegate, UIScrollViewDelegate, ExclusivePresentation {
    enum Answer { case proceed, cancelled, lapsed }

    private let said: StepUpConfirmation
    /// Each line's picture, decoded before the sheet is shown; nil for a line of words.
    private let pictures: [UIImage?]
    /// The earliest the biometric may come, uptime milliseconds (StepUpTouches).
    private let notBefore: Int64
    private var done: ((Answer) -> Void)?
    private var appeared = false
    private let hint = UILabel()
    private let scroll = UIScrollView()
    private var lapse: Timer?
    private let cancel = UIButton(configuration: .gray())
    private var gate = StepUpGate()
    private var waiting: DispatchWorkItem?
    private var activity: [NSObjectProtocol] = []
    /// The biometric's context, while it is up over this sheet; and whether the sheet has left
    /// the screen or its scene gone behind, which ends the approval whatever stage it is at.
    private var underPrompt: LAContext?
    private(set) var left = false
    private var behind: NSObjectProtocol?

    private static var now: Int64 { Int64(Date().timeIntervalSince1970 * 1000) }

    /// Each line's picture, or nil when one of them is not a picture this device can draw:
    /// then there is no sheet, and nothing is signed.
    static func pictures(_ said: StepUpConfirmation) -> [UIImage?]? {
        var out: [UIImage?] = []
        for line in said.lines {
            if line.image.isEmpty {
                out.append(nil)
            } else if let image = UIImage(data: line.image), image.size.width >= 1, image.size.height >= 1 {
                out.append(image)
            } else {
                return nil
            }
        }
        return out
    }

    /// Shows the sheet and answers when it is time for the biometric, or the approval is over.
    /// On cancelled and lapsed it has left the screen. On proceed it is still up, and is handed
    /// back: the biometric comes over the words, and the caller closes it when that has answered.
    static func ask(_ said: StepUpConfirmation, pictures: [UIImage?], notBefore: Int64, from presenter: UIViewController) async -> (Answer, StepUpSheet?) {
        await withCheckedContinuation { (waiting: CheckedContinuation<(Answer, StepUpSheet?), Never>) in
            let sheet = StepUpSheet(said, pictures, notBefore)
            sheet.done = { [weak sheet] in waiting.resume(returning: ($0, $0 == .proceed ? sheet : nil)) }
            presenter.present(sheet, animated: true)
        }
    }

    /// Holds the biometric's context while it is up over the sheet, to invalidate it if the sheet
    /// leaves first. False, with the context invalidated, when the sheet has already left.
    func guarding(_ context: LAContext) -> Bool {
        if left {
            context.invalidate()
            return false
        }
        underPrompt = context
        return true
    }

    /// The sheet is no longer what the owner sees (it left, or its scene went behind): a
    /// biometric up over it is cancelled, and one not asked for yet never is.
    private func leave() {
        guard !left else { return }
        left = true
        if let behind { NotificationCenter.default.removeObserver(behind) }
        behind = nil
        activity.forEach { NotificationCenter.default.removeObserver($0) }
        activity = []
        waiting?.cancel()
        underPrompt?.invalidate()
        underPrompt = nil
    }

    /// Takes down a sheet that was left up for the biometric.
    func close() async {
        leave()
        guard presentingViewController != nil, !isBeingDismissed else { return }
        await withCheckedContinuation { (gone: CheckedContinuation<Void, Never>) in
            dismiss(animated: true) { gone.resume() }
        }
    }

    private init(_ said: StepUpConfirmation, _ pictures: [UIImage?], _ notBefore: Int64) {
        self.said = said
        self.pictures = pictures
        self.notBefore = notBefore
        super.init(nibName: nil, bundle: nil)
        modalPresentationStyle = .pageSheet
        // Not swiped away by accident: Cancel says so.
        isModalInPresentation = true
    }

    @available(*, unavailable) required init?(coder: NSCoder) { fatalError("not from a nib") }

    private func label(_ text: String, _ style: UIFont.TextStyle, weight: UIFont.Weight = .regular, mono: Bool = false, secondary: Bool = false) -> UILabel {
        let l = UILabel()
        l.text = text
        l.numberOfLines = 0
        let size = UIFont.preferredFont(forTextStyle: style).pointSize
        l.font = mono ? .monospacedSystemFont(ofSize: size, weight: weight) : .systemFont(ofSize: size, weight: weight)
        l.adjustsFontForContentSizeCategory = true
        l.textColor = secondary ? .secondaryLabel : .label
        return l
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        let words = UIStackView()
        words.axis = .vertical
        words.spacing = 8
        let heading = label(said.heading, .title2, weight: .bold)
        heading.accessibilityIdentifier = "stepup.sheet.heading"
        words.addArrangedSubview(heading)
        words.setCustomSpacing(16, after: heading)
        words.addArrangedSubview(label("What you approve", .footnote, weight: .semibold, secondary: true))
        let summary = label(said.summary, .body, mono: true)
        summary.accessibilityIdentifier = "stepup.sheet.summary"
        words.addArrangedSubview(summary)
        words.setCustomSpacing(16, after: summary)
        for (line, picture) in zip(said.lines, pictures) {
            words.addArrangedSubview(label(line.label, .footnote, weight: .semibold, secondary: true))
            let shown: UIView
            if let picture {
                // A picture that is sent: drawn whole, at its own shape, from the signed bytes.
                let image = UIImageView(image: picture)
                image.contentMode = .scaleAspectFit
                image.isAccessibilityElement = true
                image.accessibilityLabel = line.label
                image.translatesAutoresizingMaskIntoConstraints = false
                let shape = image.heightAnchor.constraint(equalTo: image.widthAnchor, multiplier: picture.size.height / max(picture.size.width, 1))
                shape.priority = .defaultHigh
                shape.isActive = true
                shown = image
            } else if !line.block.isEmpty {
                // Words that are sent or run, as they are: every character, wrapped, never cut.
                let block = label(line.block, .footnote, mono: true)
                let box = UIView()
                box.backgroundColor = .secondarySystemBackground
                box.layer.cornerRadius = 8
                block.translatesAutoresizingMaskIntoConstraints = false
                box.addSubview(block)
                NSLayoutConstraint.activate([
                    block.topAnchor.constraint(equalTo: box.topAnchor, constant: 8), block.bottomAnchor.constraint(equalTo: box.bottomAnchor, constant: -8),
                    block.leadingAnchor.constraint(equalTo: box.leadingAnchor, constant: 10), block.trailingAnchor.constraint(equalTo: box.trailingAnchor, constant: -10),
                ])
                shown = box
            } else {
                shown = label(line.text, .callout, mono: true)
            }
            words.addArrangedSubview(shown)
            words.setCustomSpacing(12, after: shown)
        }
        scroll.alwaysBounceVertical = false
        scroll.delegate = self
        scroll.addSubview(words)
        // What happens next, so that the pause before the biometric is not a dead sheet: nothing
        // on this sheet approves. Two lines' room whatever it says, so that saying it never moves
        // the words.
        hint.numberOfLines = 2
        hint.font = .preferredFont(forTextStyle: .footnote)
        hint.textAlignment = .center
        hint.textColor = .label
        cancel.configuration?.title = "Cancel"
        cancel.configuration?.buttonSize = .large
        cancel.accessibilityIdentifier = "stepup.sheet.cancel"
        cancel.addAction(UIAction { [weak self] _ in self?.finish(.cancelled) }, for: .touchUpInside)
        let buttons = UIStackView(arrangedSubviews: [hint, cancel])
        buttons.axis = .vertical
        buttons.spacing = 10
        for v in [scroll, buttons, words] as [UIView] { v.translatesAutoresizingMaskIntoConstraints = false }
        view.addSubview(scroll)
        view.addSubview(buttons)
        let guide = view.safeAreaLayoutGuide
        NSLayoutConstraint.activate([
            scroll.topAnchor.constraint(equalTo: guide.topAnchor, constant: 24),
            scroll.leadingAnchor.constraint(equalTo: guide.leadingAnchor, constant: 20),
            scroll.trailingAnchor.constraint(equalTo: guide.trailingAnchor, constant: -20),
            scroll.bottomAnchor.constraint(equalTo: buttons.topAnchor, constant: -16),
            words.topAnchor.constraint(equalTo: scroll.contentLayoutGuide.topAnchor),
            words.bottomAnchor.constraint(equalTo: scroll.contentLayoutGuide.bottomAnchor),
            words.leadingAnchor.constraint(equalTo: scroll.contentLayoutGuide.leadingAnchor),
            words.trailingAnchor.constraint(equalTo: scroll.contentLayoutGuide.trailingAnchor),
            words.widthAnchor.constraint(equalTo: scroll.frameLayoutGuide.widthAnchor),
            buttons.leadingAnchor.constraint(equalTo: guide.leadingAnchor, constant: 20),
            buttons.trailingAnchor.constraint(equalTo: guide.trailingAnchor, constant: -20),
            buttons.bottomAnchor.constraint(equalTo: guide.bottomAnchor, constant: -16),
        ])
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        guard !appeared else { return }
        appeared = true
        let center = NotificationCenter.default
        let scene = view.window?.windowScene
        // The scene going behind (Home, the app switcher, the device locked) ends the approval,
        // before the biometric or under it.
        behind = center.addObserver(forName: UIScene.didEnterBackgroundNotification, object: scene, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                self.leave()
                self.finish(.cancelled)
            }
        }
        // Something over the app (Control Center, a call, another window) ends it too, when the
        // biometric has not been asked for. Its own prompt makes the scene inactive and does not.
        for (name, has) in [(UIScene.didActivateNotification, true), (UIScene.willDeactivateNotification, false)] {
            activity.append(center.addObserver(forName: name, object: scene, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated { self?.front(has) }
            })
        }
        front(scene?.activationState == .foregroundActive)
        // A sheet left up past the lapse closes with nothing signed.
        let left = max(0, Double(said.expires - Self.now) / 1000)
        lapse = Timer.scheduledTimer(withTimeInterval: left, repeats: false) { [weak self] _ in
            MainActor.assumeIsolated { self?.finish(.lapsed) }
        }
        seen()
    }

    private func front(_ has: Bool) {
        waiting?.cancel()
        if gate.front(has) { wait() }
        if gate.broken && !gate.asked { finish(.cancelled) }
    }

    /// Times the pause the gate owes, and no sooner than notBefore.
    private func wait() {
        waiting?.cancel()
        let quiet = notBefore - Int64(ProcessInfo.processInfo.systemUptime * 1000)
        let work = DispatchWorkItem { [weak self] in
            MainActor.assumeIsolated {
                self?.gate.settle()
                self?.proceed()
            }
        }
        waiting = work
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(Int(max(quiet, StepUpConfirmation.settle))), execute: work)
    }

    private func say() {
        hint.text = gate.tall && !gate.read ? "Scroll to the end to approve.\n " : gate.read ? "Asking you to approve\u{2026}\n " : " \n "
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        seen()
    }

    func scrollViewDidScroll(_ scrollView: UIScrollView) { seen() }

    /// Whether the owner has scrolled to the end of what is drawn (or all of it fits), as it is
    /// laid out now: words that grow taller before the prompt are not approved unseen.
    private func seen() {
        guard appeared else { return }
        let inset = scroll.adjustedContentInset
        let viewport = Double(scroll.bounds.height - inset.top - inset.bottom), content = Double(scroll.contentSize.height)
        if gate.layout(offset: Double(scroll.contentOffset.y + inset.top), viewport: viewport, content: content) { wait() }
        say()
        proceed()
    }

    private func proceed() {
        guard done != nil, gate.ask() else { return }
        finish(Self.now >= said.expires ? .lapsed : .proceed)
    }

    /// Answers once. A sheet that is cancelled or has lapsed answers after it has left. One that
    /// proceeds stays up, with nothing on it to tap: the biometric comes up over the words.
    private func finish(_ answer: Answer) {
        guard let done else { return }
        self.done = nil
        lapse?.invalidate()
        waiting?.cancel()
        if answer == .proceed {
            // Nothing on it to tap from here: the biometric's own Cancel is the way out.
            cancel.isEnabled = false
            done(answer)
        } else if presentingViewController != nil {
            dismiss(animated: true) { done(answer) }
        } else {
            done(answer)
        }
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        // Taken down by something else (the window went): that is a Cancel, never an approval,
        // and a biometric already up over it is cancelled with it.
        if isBeingDismissed || presentingViewController == nil {
            leave()
            finish(.cancelled)
        }
    }
}
