import AppKit
import WebKit

/// A Blob URL belongs to the originating WebView. Write the console's
/// standalone document to a private temporary file for the default browser.
@MainActor
final class ArtifactBrowser: NSObject, WKScriptMessageHandlerWithReply {
    static let name = "shellOpenArtifact"
    private static var folder: URL?
    private let trustedOrigin: URL

    init(trustedOrigin: URL) {
        self.trustedOrigin = trustedOrigin
    }

    func userContentController(_ controller: WKUserContentController,
                               didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        let origin = message.frameInfo.securityOrigin
        guard CloudPairingAccess.allows(mainFrame: message.frameInfo.isMainFrame,
            scheme: origin.`protocol`, host: origin.host, port: origin.port,
            page: message.webView?.url, trusted: trustedOrigin),
            let body = message.body as? [String: String], let html = body["html"],
            let browser = NSWorkspace.shared.urlForApplication(toOpen: cloudHome)
        else { replyHandler(false, nil); return }

        do {
            let directory = try Self.exportDirectory()
            let file = directory.appendingPathComponent(UUID().uuidString).appendingPathExtension("html")
            try Data(html.utf8).write(to: file, options: .atomic)
            NSWorkspace.shared.open([file], withApplicationAt: browser, configuration: .init()) { app, error in
                if error != nil || app == nil {
                    try? FileManager.default.removeItem(at: file)
                    replyHandler(false, nil)
                } else {
                    replyHandler(true, nil)
                }
            }
        } catch {
            replyHandler(false, nil)
        }
    }

    private static func exportDirectory() throws -> URL {
        if let folder { return folder }
        let files = FileManager.default
        let directory = files.temporaryDirectory.appendingPathComponent("clawdline-artifact-\(UUID())", isDirectory: true)
        try files.createDirectory(at: directory, withIntermediateDirectories: false,
                                  attributes: [.posixPermissions: 0o700])
        folder = directory
        return directory
    }

    static func clearExports() {
        guard let folder else { return }
        try? FileManager.default.removeItem(at: folder)
    }
}
