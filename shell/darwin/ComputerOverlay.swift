// A floating panel that follows computer control while the person works in
// another app: it asks before a run starts (approval mode) and, once an agent
// holds the computer, shows what that agent last saw with an emergency stop
// (mini-screen mode).
//
// The panel is excluded from screen capture (`sharingType = .none`), so the
// driver's own screenshots never contain it. It never activates the app, so
// showing it does not take focus away from whatever the person is typing in.
import AppKit
import Foundation

// MARK: - Wire shapes (GET /v1/computer/status, GET /v1/computer/preview)

struct ComputerActor: Decodable, Equatable {
    let kind: String?
    let id: String?
    let display_name: String?
    let name: String?
}

struct ComputerHolder: Decodable, Equatable {
    // /v1/computer/status returns holder as a flat Actor object; keep optional
    // nested actor for backwards compatibility.
    let kind: String?
    let id: String?
    let display_name: String?
    let name: String?
    let actor: ComputerActor?
    let lock_epoch: Int?

    var resolvedName: String? {
        for candidate in [display_name, name, actor?.display_name, actor?.name, id, actor?.id] {
            if let s = candidate, !s.isEmpty { return s }
        }
        return nil
    }
}

struct ComputerPendingApproval: Decodable, Equatable {
    let id: String
    let actor_kind: String?
    let actor_id: String?
    let actor_name: String?
    let tool: String?
    let app: String?
    let window_id: String?
    let created_at: String?
    let expires_at: String?
}

struct ComputerLastView: Decodable, Equatable {
    let seq: Int
    let op: String?
    let app: String?
    let actor_name: String?
}

struct ComputerHuman: Decodable, Equatable {
    let device_id: String?
    let panel_id: String?
    let control_epoch: Int?
}

struct ComputerStatus: Decodable {
    let ok: Bool?
    let enabled: Bool?
    let stopped: Bool?
    let holder: ComputerHolder?
    let human: ComputerHuman?
    let waiters: Int?
    let pending_approval: ComputerPendingApproval?
    let approved_until: String?
    let last_view: ComputerLastView?
}

struct ComputerPreview: Decodable {
    let ok: Bool?
    let available: Bool?
    let seq: Int?
    let image_base64: String?
    let op: String?
    let app: String?
    let actor_name: String?
}

enum ComputerApprovalDecision: String {
    case once
    case fifteenMinutes = "15m"
    case deny
}

/// What the panel shows, decided from one status reading alone.
enum ComputerOverlayMode: Equatable {
    case hidden
    case approval(ComputerPendingApproval)
    case watching(name: String)

    static func from(_ status: ComputerStatus?) -> ComputerOverlayMode {
        guard let status else { return .hidden }
        if let pending = status.pending_approval { return .approval(pending) }
        if status.stopped == true { return .hidden }
        if let holder = status.holder {
            let name = holder.resolvedName ?? status.last_view?.actor_name ?? "Agent"
            return .watching(name: name)
        }
        return .hidden
    }
}

// MARK: - Requests

/// Builds the local daemon requests. Kept apart from the panel so the headers
/// the gate requires are in one place.
struct ComputerOverlayClient {
    /// One request may not outlive a few polls.
    static let requestTimeoutSeconds: TimeInterval = 5

    let home: URL
    let token: () -> String?

    var origin: String? {
        guard let scheme = home.scheme, let host = home.host else { return nil }
        if let port = home.port { return "\(scheme)://\(host):\(port)" }
        return "\(scheme)://\(host)"
    }

    func request(_ path: String, method: String = "GET", body: [String: Any]? = nil) -> URLRequest? {
        guard let token = token(),
              let url = URL(string: path, relativeTo: home)?.absoluteURL else { return nil }
        var request = URLRequest(url: url)
        request.httpMethod = method
        request.timeoutInterval = Self.requestTimeoutSeconds
        // The cookie is set by hand, so the session's cookie store must not
        // replace it.
        request.httpShouldHandleCookies = false
        request.setValue("clawdline-next=\(token)", forHTTPHeaderField: "Cookie")
        if method != "GET" {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            if let origin { request.setValue(origin, forHTTPHeaderField: "Origin") }
            request.setValue("same-origin", forHTTPHeaderField: "Sec-Fetch-Site")
            request.httpBody = try? JSONSerialization.data(withJSONObject: body ?? [:])
        }
        return request
    }
}

// MARK: - Panel

final class ComputerOverlayPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
}

/// Subtle corner grip hinting the panel is resizable, without stealing native resize hit-testing.
private final class ResizeGripView: NSView {
    override func hitTest(_ point: NSPoint) -> NSView? { nil }

    override func draw(_ dirtyRect: NSRect) {
        NSColor.tertiaryLabelColor.setStroke()
        let path = NSBezierPath()
        path.lineWidth = 1.2
        path.lineCapStyle = .round
        for offset: CGFloat in [4, 8, 12] {
            path.move(to: NSPoint(x: bounds.maxX - offset, y: bounds.minY + 2))
            path.line(to: NSPoint(x: bounds.maxX - 2, y: bounds.minY + offset))
        }
        path.stroke()
    }
}

final class ComputerOverlay {
    static let shared = ComputerOverlay()

    static let activeInterval: TimeInterval = 1.0
    static let idleInterval: TimeInterval = 4.0
    static let deniedInterval: TimeInterval = 60.0
    static let panelWidth: CGFloat = 340
    static let defaultWatchSize = NSSize(width: 340, height: 290)
    static let minWatchSize = NSSize(width: 260, height: 220)
    static let maxWatchSize = NSSize(width: 960, height: 740)

    private var client: ComputerOverlayClient?
    private var openConsole: (() -> Void)?
    private let session: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.httpCookieStorage = nil
        config.httpShouldSetCookies = false
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        return URLSession(configuration: config)
    }()

    private var running = false
    private var pollInFlight = false
    private var previewInFlight = false
    private var pollTimer: Timer?
    private var countdownTimer: Timer?

    private var status: ComputerStatus?
    private var mode: ComputerOverlayMode = .hidden
    private var shownApprovalID: String?
    private var lastFetchedSeq = 0
    private var image: NSImage?
    private var caption = ""
    private var collapsed = false
    private var decisionInFlight = false
    private var stopInFlight = false
    private var userMoved = false
    private var isApplyingLayout = false
    private var expandedSize = ComputerOverlay.defaultWatchSize

    private var panel: ComputerOverlayPanel?
    private var card: NSVisualEffectView?
    private var resizeGrip: ResizeGripView?

    // Approval views
    private let approvalTitle = ComputerOverlay.label(size: 13, weight: .semibold)
    private let approvalWho = ComputerOverlay.label(size: 12)
    private let approvalWhat = ComputerOverlay.label(size: 12)
    private let approvalExpires = ComputerOverlay.label(size: 11, secondary: true)
    private lazy var allowOnceButton = button(#selector(allowOnce), prominent: true)
    private lazy var allow15Button = button(#selector(allowFifteen))
    private lazy var denyButton = button(#selector(deny))

    // Watching views
    private let dot = NSView()
    private let watchTitle = ComputerOverlay.label(size: 12, weight: .semibold)
    private lazy var collapseButton = button(#selector(toggleCollapsed))
    private let preview = NSImageView()
    private let placeholder = ComputerOverlay.label(size: 11, secondary: true)
    private let captionLabel = ComputerOverlay.label(size: 10, secondary: true)
    private lazy var stopButton = button(#selector(emergencyStop))
    private lazy var takeOverButton = button(#selector(takeOver))
    private let stopFeedback = ComputerOverlay.label(size: 11, secondary: true)

    private var approvalStack: NSStackView?
    private var watchStack: NSStackView?
    private var watchBody: NSStackView?

    private init() {}

    // MARK: Lifecycle

    func start(home: URL, openConsole: @escaping () -> Void) {
        guard !running else { return }
        running = true
        client = ComputerOverlayClient(home: home, token: LocalToken.read)
        self.openConsole = openConsole
        schedule(after: 0.5)
    }

    func stop() {
        running = false
        pollTimer?.invalidate()
        pollTimer = nil
        countdownTimer?.invalidate()
        countdownTimer = nil
        panel?.orderOut(nil)
    }

    func languageChanged() {
        guard panel != nil else { return }
        applyCopy()
        render()
    }

    // MARK: Polling

    private func schedule(after interval: TimeInterval) {
        pollTimer?.invalidate()
        guard running else { return }
        pollTimer = Timer.scheduledTimer(withTimeInterval: interval, repeats: false) { [weak self] _ in
            self?.poll()
        }
    }

    private static func isFutureISO8601(_ raw: String?) -> Bool {
        guard let raw, !raw.isEmpty else { return false }
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = fractional.date(from: raw) {
            return date.timeIntervalSinceNow > 0
        }
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        if let date = plain.date(from: raw) {
            return date.timeIntervalSinceNow > 0
        }
        return false
    }

    private var nextInterval: TimeInterval {
        if mode != .hidden { return Self.activeInterval }
        guard let status else { return Self.idleInterval }
        if status.holder != nil || status.pending_approval != nil || status.human != nil ||
            (status.waiters ?? 0) > 0 || Self.isFutureISO8601(status.approved_until) {
            return Self.activeInterval
        }
        return Self.idleInterval
    }

    private func poll() {
        guard running, !pollInFlight else { return }
        guard let request = client?.request("v1/computer/status") else {
            apply(nil)
            schedule(after: Self.idleInterval)
            return
        }
        pollInFlight = true
        session.dataTask(with: request) { [weak self] data, response, _ in
            let code = (response as? HTTPURLResponse)?.statusCode ?? -1
            let decoded = code == 200 ? data.flatMap { try? JSONDecoder().decode(ComputerStatus.self, from: $0) } : nil
            DispatchQueue.main.async {
                guard let self else { return }
                self.pollInFlight = false
                self.apply(decoded)
                let delay: TimeInterval
                if decoded != nil {
                    delay = self.nextInterval
                } else if code == 401 || code == 403 || code == 404 {
                    delay = Self.deniedInterval
                } else {
                    delay = Self.idleInterval
                }
                self.schedule(after: delay)
            }
        }.resume()
    }

    private func apply(_ next: ComputerStatus?) {
        status = next
        let newMode = ComputerOverlayMode.from(next)
        if next?.holder == nil {
            image = nil
            caption = ""
            lastFetchedSeq = 0
        }
        if case .approval(let pending) = newMode {
            if pending.id != shownApprovalID {
                shownApprovalID = pending.id
                decisionInFlight = false
            }
        } else {
            shownApprovalID = nil
            decisionInFlight = false
        }
        if case .watching = newMode {} else { stopInFlight = false }
        let changed = newMode != mode
        mode = newMode
        if changed { render() } else { refreshDynamic() }
        maybeFetchPreview()
    }

    private func maybeFetchPreview() {
        guard case .watching = mode, !collapsed, !previewInFlight,
              let seq = status?.last_view?.seq, seq > lastFetchedSeq,
              let request = client?.request("v1/computer/preview") else { return }
        previewInFlight = true
        session.dataTask(with: request) { [weak self] data, response, _ in
            let code = (response as? HTTPURLResponse)?.statusCode ?? -1
            let decoded = code == 200 ? data.flatMap { try? JSONDecoder().decode(ComputerPreview.self, from: $0) } : nil
            var picture: NSImage?
            if let encoded = decoded?.image_base64, decoded?.available != false,
               let bytes = Data(base64Encoded: encoded, options: .ignoreUnknownCharacters) {
                picture = NSImage(data: bytes)
            }
            DispatchQueue.main.async {
                guard let self else { return }
                self.previewInFlight = false
                guard case .watching = self.mode, self.status?.holder != nil else { return }
                if let picture, let decoded {
                    self.image = picture
                    self.lastFetchedSeq = max(decoded.seq ?? seq, seq)
                    self.caption = [decoded.op, decoded.app].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
                    self.refreshDynamic()
                } else if decoded?.available == false {
                    self.lastFetchedSeq = seq
                }
            }
        }.resume()
    }

    // MARK: Actions

    @objc private func allowOnce() { decide(.once) }
    @objc private func allowFifteen() { decide(.fifteenMinutes) }
    @objc private func deny() { decide(.deny) }

    private func decide(_ decision: ComputerApprovalDecision) {
        guard case .approval(let pending) = mode, !decisionInFlight,
              let request = client?.request("v1/computer/approval", method: "POST",
                                            body: ["id": pending.id, "decision": decision.rawValue]) else { return }
        decisionInFlight = true
        refreshDynamic()
        session.dataTask(with: request) { [weak self] _, response, error in
            let code = (response as? HTTPURLResponse)?.statusCode ?? -1
            DispatchQueue.main.async {
                guard let self else { return }
                if error != nil || code != 200 {
                    shellLog("computer-overlay: approval \(decision.rawValue) was not accepted (\(code))")
                    self.decisionInFlight = false
                    self.refreshDynamic()
                }
                self.schedule(after: 0.1)
            }
        }.resume()
    }

    @objc private func emergencyStop() {
        guard !stopInFlight, let request = client?.request("v1/computer/stop", method: "POST", body: [:]) else { return }
        stopInFlight = true
        image = nil
        caption = ""
        lastFetchedSeq = 0
        refreshDynamic()
        session.dataTask(with: request) { [weak self] _, response, error in
            let code = (response as? HTTPURLResponse)?.statusCode ?? -1
            DispatchQueue.main.async {
                guard let self else { return }
                if error != nil || code != 200 {
                    shellLog("computer-overlay: emergency stop was not accepted (\(code))")
                    self.stopInFlight = false
                    self.stopFeedback.stringValue = L.t.computerStopFailed
                    self.stopFeedback.isHidden = false
                }
                self.schedule(after: 0.1)
            }
        }.resume()
    }

    @objc private func takeOver() { openConsole?() }

    @objc private func toggleCollapsed() {
        collapsed.toggle()
        render()
        maybeFetchPreview()
    }

    // MARK: Rendering

    private func render() {
        switch mode {
        case .hidden:
            countdownTimer?.invalidate()
            countdownTimer = nil
            guard let panel, panel.isVisible else { return }
            NSAnimationContext.runAnimationGroup({ context in
                context.duration = 0.18
                panel.animator().alphaValue = 0
            }, completionHandler: { [weak self] in
                guard let self, self.mode == .hidden else { return }
                panel.orderOut(nil)
                panel.alphaValue = 1
            })
        case .approval, .watching:
            ensurePanel()
            let approving: Bool
            if case .approval = mode { approving = true } else { approving = false }
            approvalStack?.isHidden = !approving
            watchStack?.isHidden = approving
            watchBody?.isHidden = collapsed
            stopFeedback.isHidden = true
            refreshDynamic()
            if approving {
                if countdownTimer == nil {
                    countdownTimer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
                        self?.refreshDynamic()
                    }
                }
            } else {
                countdownTimer?.invalidate()
                countdownTimer = nil
            }
            layoutAndShow()
        }
    }

    private func refreshDynamic() {
        guard panel != nil else { return }
        switch mode {
        case .hidden:
            return
        case .approval(let pending):
            let who = pending.actor_name ?? pending.actor_id ?? "Agent"
            let kind = pending.actor_kind == "bot" ? L.t.computerActorBot : L.t.computerActorSession
            approvalWho.stringValue = L.t.computerApprovalWho(who, kind)
            let target = [pending.tool, pending.app].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
            approvalWhat.stringValue = L.t.computerApprovalWhat(target.isEmpty ? "—" : target)
            if let seconds = Self.secondsLeft(pending.expires_at) {
                approvalExpires.stringValue = L.t.computerApprovalExpires(seconds)
                approvalExpires.isHidden = false
            } else {
                approvalExpires.isHidden = true
            }
            for button in [allowOnceButton, allow15Button, denyButton] { button.isEnabled = !decisionInFlight }
        case .watching(let name):
            watchTitle.stringValue = L.t.computerWatching(name)
            collapseButton.title = collapsed ? "▴" : "▾"
            collapseButton.toolTip = collapsed ? L.t.computerExpand : L.t.computerCollapse
            preview.image = image
            placeholder.isHidden = image != nil
            captionLabel.stringValue = caption
            captionLabel.isHidden = caption.isEmpty || image == nil
            stopButton.isEnabled = !stopInFlight
            stopButton.title = stopInFlight ? L.t.computerStopping : L.t.computerStop
        }
    }

    static func secondsLeft(_ stamp: String?, now: Date = Date()) -> Int? {
        guard let stamp, !stamp.isEmpty else { return nil }
        let precise = ISO8601DateFormatter()
        precise.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let plain = ISO8601DateFormatter()
        guard let date = precise.date(from: stamp) ?? plain.date(from: stamp) else { return nil }
        return max(0, Int(date.timeIntervalSince(now).rounded(.up)))
    }

    private func layoutAndShow() {
        guard let panel, let card else { return }
        let resizableWatch: Bool
        if case .watching = mode, !collapsed { resizableWatch = true } else { resizableWatch = false }
        resizeGrip?.isHidden = !resizableWatch

        let screen = NSScreen.main?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1280, height: 800)
        let size: NSSize
        if resizableWatch {
            let maxW = min(Self.maxWatchSize.width, max(Self.minWatchSize.width, screen.width - 32))
            let maxH = min(Self.maxWatchSize.height, max(Self.minWatchSize.height, screen.height - 32))
            let clamped = NSSize(
                width: min(max(expandedSize.width, Self.minWatchSize.width), maxW),
                height: min(max(expandedSize.height, Self.minWatchSize.height), maxH)
            )
            expandedSize = clamped
            size = clamped
            panel.minSize = Self.minWatchSize
            panel.maxSize = NSSize(width: maxW, height: maxH)
        } else {
            card.layoutSubtreeIfNeeded()
            let fitting = card.fittingSize
            let targetWidth = Self.panelWidth
            let targetHeight = max(44, fitting.height)
            size = NSSize(width: targetWidth, height: targetHeight)
            panel.minSize = size
            panel.maxSize = size
        }

        var frame = panel.frame
        if !panel.isVisible || !userMoved {
            frame.origin = NSPoint(x: screen.maxX - size.width - 16, y: screen.minY + 16)
        } else {
            // Keep the top-right anchor when toggling between collapsed/expanded so the panel stays on screen.
            frame.origin.y += frame.height - size.height
            frame.origin.x = min(max(screen.minX + 8, frame.origin.x), max(screen.minX + 8, screen.maxX - size.width - 8))
            frame.origin.y = min(max(screen.minY + 8, frame.origin.y), max(screen.minY + 8, screen.maxY - size.height - 8))
        }
        frame.size = size
        isApplyingLayout = true
        panel.setFrame(frame, display: true, animate: panel.isVisible)
        isApplyingLayout = false
        if !panel.isVisible {
            panel.alphaValue = 0
            panel.orderFrontRegardless()
            NSAnimationContext.runAnimationGroup { context in
                context.duration = 0.18
                panel.animator().alphaValue = 1
            }
        } else {
            panel.alphaValue = 1
            panel.orderFrontRegardless()
        }
    }

    private func ensurePanel() {
        guard panel == nil else { return }
        let panel = ComputerOverlayPanel(
            contentRect: NSRect(x: 0, y: 0, width: Self.defaultWatchSize.width, height: Self.defaultWatchSize.height),
            styleMask: [.nonactivatingPanel, .borderless, .resizable, .fullSizeContentView],
            backing: .buffered, defer: false)
        panel.level = .floating
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        panel.sharingType = .none
        panel.isMovableByWindowBackground = true
        panel.hidesOnDeactivate = false
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.becomesKeyOnlyIfNeeded = true
        panel.isReleasedWhenClosed = false
        panel.minSize = Self.minWatchSize
        panel.maxSize = Self.maxWatchSize

        let card = NSVisualEffectView()
        card.material = .hudWindow
        card.appearance = NSAppearance(named: .darkAqua)
        card.blendingMode = .behindWindow
        card.state = .active
        card.wantsLayer = true
        card.layer?.cornerRadius = 14
        card.layer?.masksToBounds = true
        card.translatesAutoresizingMaskIntoConstraints = false

        // Approval
        let actions = NSStackView(views: [denyButton, allow15Button, allowOnceButton])
        actions.orientation = .horizontal
        actions.distribution = .fillEqually
        actions.spacing = 6
        let approval = NSStackView(views: [approvalTitle, approvalWho, approvalWhat, approvalExpires, actions])
        approval.orientation = .vertical
        approval.alignment = .leading
        approval.spacing = 6
        approval.setCustomSpacing(10, after: approvalExpires)
        actions.widthAnchor.constraint(equalTo: approval.widthAnchor).isActive = true

        // Watching
        dot.wantsLayer = true
        dot.layer?.backgroundColor = NSColor.systemGreen.cgColor
        dot.layer?.cornerRadius = 4
        dot.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([dot.widthAnchor.constraint(equalToConstant: 8),
                                     dot.heightAnchor.constraint(equalToConstant: 8)])
        collapseButton.bezelStyle = .inline
        collapseButton.isBordered = false
        watchTitle.lineBreakMode = .byTruncatingTail
        watchTitle.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let header = NSStackView(views: [dot, watchTitle, collapseButton])
        header.orientation = .horizontal
        header.spacing = 6
        header.alignment = .centerY
        header.setContentHuggingPriority(.required, for: .vertical)

        let surface = NSView()
        surface.wantsLayer = true
        surface.layer?.backgroundColor = NSColor(white: 0.08, alpha: 1).cgColor
        surface.layer?.cornerRadius = 8
        surface.layer?.masksToBounds = true
        surface.translatesAutoresizingMaskIntoConstraints = false
        surface.setContentHuggingPriority(.defaultLow, for: .vertical)
        surface.setContentCompressionResistancePriority(.defaultLow, for: .vertical)
        preview.imageScaling = .scaleProportionallyUpOrDown
        preview.translatesAutoresizingMaskIntoConstraints = false
        preview.setContentHuggingPriority(.defaultLow, for: .horizontal)
        preview.setContentHuggingPriority(.defaultLow, for: .vertical)
        preview.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        preview.setContentCompressionResistancePriority(.defaultLow, for: .vertical)
        placeholder.alignment = .center
        placeholder.translatesAutoresizingMaskIntoConstraints = false
        surface.addSubview(preview)
        surface.addSubview(placeholder)
        NSLayoutConstraint.activate([
            surface.heightAnchor.constraint(greaterThanOrEqualToConstant: 120),
            preview.leadingAnchor.constraint(equalTo: surface.leadingAnchor),
            preview.trailingAnchor.constraint(equalTo: surface.trailingAnchor),
            preview.topAnchor.constraint(equalTo: surface.topAnchor),
            preview.bottomAnchor.constraint(equalTo: surface.bottomAnchor),
            placeholder.centerXAnchor.constraint(equalTo: surface.centerXAnchor),
            placeholder.centerYAnchor.constraint(equalTo: surface.centerYAnchor),
            placeholder.widthAnchor.constraint(lessThanOrEqualTo: surface.widthAnchor, constant: -16),
        ])
        captionLabel.lineBreakMode = .byTruncatingTail
        captionLabel.setContentHuggingPriority(.required, for: .vertical)
        stopButton.contentTintColor = .white
        stopButton.bezelColor = .systemRed
        stopButton.keyEquivalent = ""
        let footer = NSStackView(views: [stopButton, takeOverButton])
        footer.orientation = .horizontal
        footer.distribution = .fillEqually
        footer.spacing = 6
        footer.setContentHuggingPriority(.required, for: .vertical)
        let body = NSStackView(views: [surface, captionLabel, footer, stopFeedback])
        body.orientation = .vertical
        body.alignment = .leading
        body.spacing = 6
        body.setContentHuggingPriority(.defaultLow, for: .vertical)
        surface.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        footer.widthAnchor.constraint(equalTo: body.widthAnchor).isActive = true
        let watch = NSStackView(views: [header, body])
        watch.orientation = .vertical
        watch.alignment = .leading
        watch.spacing = 8
        header.widthAnchor.constraint(equalTo: watch.widthAnchor).isActive = true
        body.widthAnchor.constraint(equalTo: watch.widthAnchor).isActive = true

        let root = NSStackView(views: [approval, watch])
        root.orientation = .vertical
        root.alignment = .leading
        root.translatesAutoresizingMaskIntoConstraints = false
        card.addSubview(root)

        let grip = ResizeGripView()
        grip.translatesAutoresizingMaskIntoConstraints = false
        card.addSubview(grip)

        NSLayoutConstraint.activate([
            root.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 12),
            root.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -12),
            root.topAnchor.constraint(equalTo: card.topAnchor, constant: 12),
            root.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -12),
            approval.widthAnchor.constraint(equalTo: root.widthAnchor),
            watch.widthAnchor.constraint(equalTo: root.widthAnchor),
            grip.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -4),
            grip.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -4),
            grip.widthAnchor.constraint(equalToConstant: 14),
            grip.heightAnchor.constraint(equalToConstant: 14),
        ])

        let container = NSView()
        container.addSubview(card)
        NSLayoutConstraint.activate([
            card.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            card.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            card.topAnchor.constraint(equalTo: container.topAnchor),
            card.bottomAnchor.constraint(equalTo: container.bottomAnchor),
        ])
        panel.contentView = container

        NotificationCenter.default.addObserver(forName: NSWindow.didMoveNotification, object: panel,
                                               queue: .main) { [weak self] _ in
            guard let self, !self.isApplyingLayout else { return }
            if NSEvent.pressedMouseButtons != 0 { self.userMoved = true }
        }
        NotificationCenter.default.addObserver(forName: NSWindow.didResizeNotification, object: panel,
                                               queue: .main) { [weak self] _ in
            guard let self, !self.isApplyingLayout, !self.collapsed, case .watching = self.mode else { return }
            let current = panel.frame.size
            if current.width >= Self.minWatchSize.width && current.height >= Self.minWatchSize.height {
                self.expandedSize = current
            }
        }

        self.panel = panel
        self.card = card
        self.resizeGrip = grip
        approvalStack = approval
        watchStack = watch
        watchBody = body
        applyCopy()
    }

    private func applyCopy() {
        approvalTitle.stringValue = L.t.computerApprovalTitle
        allowOnceButton.title = L.t.computerAllowOnce
        allow15Button.title = L.t.computerAllowFifteen
        denyButton.title = L.t.computerDeny
        placeholder.stringValue = L.t.computerWaitingCapture
        stopButton.title = stopInFlight ? L.t.computerStopping : L.t.computerStop
        takeOverButton.title = L.t.computerTakeOver
    }

    private func button(_ action: Selector, prominent: Bool = false) -> NSButton {
        let button = NSButton(title: "", target: self, action: action)
        button.bezelStyle = .rounded
        button.controlSize = .regular
        if prominent { button.bezelColor = .controlAccentColor }
        button.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        return button
    }

    private static func label(size: CGFloat, weight: NSFont.Weight = .regular, secondary: Bool = false) -> NSTextField {
        let label = NSTextField(labelWithString: "")
        label.font = .systemFont(ofSize: size, weight: weight)
        label.textColor = secondary ? .secondaryLabelColor : .labelColor
        label.lineBreakMode = .byWordWrapping
        label.maximumNumberOfLines = 3
        label.preferredMaxLayoutWidth = ComputerOverlay.panelWidth - 24
        return label
    }
}
