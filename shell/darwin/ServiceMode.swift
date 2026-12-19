// Service mode: the daemon runs through this user's LaunchAgent at the fixed
// service executable path so macOS privacy attribution and the updater keep
// one stable identity.
//
// `clawdline setup` installs the LaunchAgent and writes
// `<state dir>/service.json` (internal/adapters/install `ServiceFile`). When
// that file is present the shell never starts the daemon inside its own app
// bundle — two daemons would race for the port — and instead manages the
// LaunchAgent directly:
//
// - By default (`keep_running_in_background == false`), the LaunchAgent follows
//   the app's lifecycle: launching the app starts it if stopped, and quitting
//   the app stops it cleanly (`launchctl bootout`) so scheduled tasks and Bots
//   do not keep running behind a closed app.
// - When the person explicitly turns `keep_running_in_background` on, quitting
//   the app leaves the LaunchAgent running.
import CoreFoundation
import Darwin
import Foundation

struct LaunchctlResult {
    let status: Int32
    let output: String
    let timedOut: Bool

    init(status: Int32, output: String, timedOut: Bool = false) {
        self.status = status
        self.output = output
        self.timedOut = timedOut
    }
}

typealias LaunchctlRunner = ([String], TimeInterval) -> LaunchctlResult

enum StartServiceOutcome: Equatable {
    case running(String)
    case cancelled
    case failed(String)

    var description: String {
        switch self {
        case .running(let msg): return msg
        case .cancelled: return "cancelled before start because app is quitting"
        case .failed(let msg): return msg
        }
    }
}

enum StopServiceOutcome: Equatable {
    case stopped(String)
    case stillExiting(String)
    case failed(String)

    var description: String {
        switch self {
        case .stopped(let msg): return msg
        case .stillExiting(let msg): return msg
        case .failed(let msg): return msg
        }
    }
}

/// Run `/bin/launchctl` with a strict wall-clock timeout so a hung launchd
/// call can never freeze startup or quit indefinitely.
func defaultLaunchctlRunner(_ arguments: [String], timeout: TimeInterval = 8) -> LaunchctlResult {
    let task = Process()
    task.executableURL = URL(fileURLWithPath: "/bin/launchctl")
    task.arguments = arguments
    let pipe = Pipe()
    task.standardOutput = pipe
    task.standardError = pipe

    let lock = NSLock()
    var collected = Data()
    let readDone = DispatchSemaphore(value: 0)
    DispatchQueue.global(qos: .utility).async {
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        lock.lock()
        collected = data
        lock.unlock()
        readDone.signal()
    }

    let exited = DispatchSemaphore(value: 0)
    task.terminationHandler = { _ in exited.signal() }
    do {
        try task.run()
    } catch {
        try? pipe.fileHandleForWriting.close()
        return LaunchctlResult(status: -1, output: error.localizedDescription)
    }
    try? pipe.fileHandleForWriting.close()

    let bounded = max(0.1, timeout)
    if exited.wait(timeout: .now() + bounded) == .timedOut {
        task.terminate()
        if exited.wait(timeout: .now() + 0.5) == .timedOut {
            kill(task.processIdentifier, SIGKILL)
            _ = exited.wait(timeout: .now() + 0.5)
        }
        _ = readDone.wait(timeout: .now() + 0.2)
        lock.lock()
        let partial = String(data: collected, encoding: .utf8) ?? ""
        lock.unlock()
        return LaunchctlResult(status: -2, output: partial.isEmpty ? "launchctl timed out" : partial, timedOut: true)
    }
    _ = readDone.wait(timeout: .now() + 0.5)
    lock.lock()
    let output = String(data: collected, encoding: .utf8) ?? ""
    lock.unlock()
    return LaunchctlResult(status: task.terminationStatus, output: output)
}

func defaultProcessAlive(_ pid: Int32) -> Bool {
    guard pid > 0 else { return false }
    if kill(pid, 0) == 0 { return true }
    return errno == EPERM
}

/// Strictly distinguish true plist booleans (`CFBoolean`) from integers or
/// strings bridged as `NSNumber`.
private func strictPlistBool(_ value: Any?) -> Bool? {
    guard let value else { return nil }
    let cf = value as CFTypeRef
    guard CFGetTypeID(cf) == CFBooleanGetTypeID() else { return nil }
    return CFBooleanGetValue((cf as! CFBoolean))
}

struct ServiceMode {
    /// "launchd"; a service.json naming anything else is not this host's.
    let supervisor: String
    /// The LaunchAgent's label.
    let name: String
    /// The launchd domain, such as "gui/501".
    let domain: String
    let port: Int
    /// The plist setup wrote.
    let file: URL

    var target: String { "\(domain)/\(name)" }

    static var fileURL: URL { NextConfig.directory.appendingPathComponent("service.json") }

    /// The state directory's service.json, or nil when the daemon is not
    /// installed as a service.
    static func load() -> ServiceMode? {
        guard let data = try? Data(contentsOf: fileURL) else { return nil }
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let supervisor = obj["supervisor"] as? String, supervisor == "launchd",
              let name = obj["name"] as? String, !name.isEmpty,
              let port = obj["port"] as? Int, port > 0 else {
            shellLog("service mode: \(fileURL.path) is not a launchd service file; ignoring it")
            return nil
        }
        let domain: String
        if let rawDomain = obj["domain"] as? String, !rawDomain.isEmpty {
            domain = rawDomain
        } else {
            domain = "gui/\(getuid())"
        }
        let file: URL
        if let path = obj["file"] as? String, !path.isEmpty {
            file = URL(fileURLWithPath: path)
        } else {
            file = FileManager.default.homeDirectoryForCurrentUser
                .appendingPathComponent("Library/LaunchAgents/\(name).plist")
        }
        return ServiceMode(supervisor: supervisor, name: name, domain: domain, port: port, file: file)
    }

    private func plist() throws -> [String: Any] {
        let data = try Data(contentsOf: file)
        guard let obj = try PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any] else {
            throw NSError(domain: "ServiceMode", code: 2,
                          userInfo: [NSLocalizedDescriptionKey: "\(file.path) is not a plist dictionary"])
        }
        return obj
    }

    /// Whether the LaunchAgent starts at login. Returns nil when the plist is
    /// unreadable or has a non-boolean RunAtLoad value.
    func readRunsAtLoad() -> Bool? {
        guard let dict = try? plist() else { return nil }
        guard let raw = dict["RunAtLoad"] else { return false }
        return strictPlistBool(raw)
    }

    /// Convenience view of `readRunsAtLoad()` for menu state display.
    var runsAtLoad: Bool { readRunsAtLoad() ?? false }

    /// Synchronize the LaunchAgent plist with the app's background and login
    /// preferences. Only writes when the desired RunAtLoad / KeepAlive differs
    /// from disk or an existing key carries a non-boolean value.
    @discardableResult
    func syncPlist(keepRunningInBackground: Bool, launchAtLogin: Bool) throws -> Bool {
        let autostart = keepRunningInBackground && launchAtLogin
        var dict = try plist()

        let runAtLoadMatches: Bool
        if let rawRun = dict["RunAtLoad"] {
            runAtLoadMatches = strictPlistBool(rawRun) == autostart
        } else {
            runAtLoadMatches = (autostart == false)
        }

        let keepAliveMatches: Bool
        if autostart {
            keepAliveMatches = strictPlistBool(dict["KeepAlive"]) == true
        } else if let ka = dict["KeepAlive"] as? [String: Any],
                  ka.count == 1,
                  strictPlistBool(ka["Crashed"]) == true {
            keepAliveMatches = true
        } else {
            keepAliveMatches = false
        }

        if runAtLoadMatches && keepAliveMatches {
            return false
        }
        dict["RunAtLoad"] = autostart ? kCFBooleanTrue! : kCFBooleanFalse!
        dict["KeepAlive"] = autostart ? (kCFBooleanTrue! as Any) : (["Crashed": kCFBooleanTrue!] as Any)
        let data = try PropertyListSerialization.data(fromPropertyList: dict, format: .xml, options: 0)
        try data.write(to: file, options: .atomic)
        return true
    }

    /// Extract the running PID from `launchctl print <domain>/<label>`, or nil
    /// if the service is not currently running.
    static func parseRunningPID(from printOutput: String) -> Int32? {
        for rawLine in printOutput.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            if line.hasPrefix("pid = ") {
                let value = line.dropFirst("pid = ".count).trimmingCharacters(in: .whitespaces)
                if let pid = Int32(value), pid > 0 {
                    return pid
                }
            }
        }
        return nil
    }

    /// Whether a non-zero `launchctl print` / `bootout` result specifically
    /// reports that the service is not loaded in launchd (as opposed to an I/O
    /// error, permission error, or timeout).
    static func isServiceAbsent(_ result: LaunchctlResult) -> Bool {
        guard !result.timedOut else { return false }
        if result.status == 113 || result.status == 3 {
            return true
        }
        let lower = result.output.lowercased()
        return lower.contains("could not find service")
            || lower.contains("no such process")
            || lower.contains("not found")
    }

    /// Start the LaunchAgent if it is not already running, retrying within a
    /// bounded monotonic deadline when launchd is still retiring a previous
    /// bootout or an exiting PID.
    @discardableResult
    func ensureRunning(
        timeout: TimeInterval = 10,
        runner: LaunchctlRunner = defaultLaunchctlRunner,
        shouldCancel: () -> Bool = { false },
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) }
    ) -> StartServiceOutcome {
        let deadline = Date().addingTimeInterval(max(0.5, timeout))
        var lastError = "service could not be started"

        while true {
            if shouldCancel() { return .cancelled }
            let remaining = deadline.timeIntervalSinceNow
            if remaining <= 0 {
                return .failed(lastError)
            }
            let cmdTimeout = min(remaining, 4)

            let probe = runner(["print", target], cmdTimeout)
            if shouldCancel() { return .cancelled }

            if probe.status == 0 {
                if let pid = Self.parseRunningPID(from: probe.output) {
                    return .running("already running pid \(pid)")
                }
                let kick = runner(["kickstart", target], min(max(0.5, deadline.timeIntervalSinceNow), 4))
                if shouldCancel() { return .cancelled }
                if kick.status == 0 {
                    return .running("kickstarted loaded job \(target)")
                }
                lastError = "kickstart failed (\(kick.status)): \(kick.output.trimmingCharacters(in: .whitespacesAndNewlines))"
            } else if Self.isServiceAbsent(probe) {
                guard FileManager.default.fileExists(atPath: file.path) else {
                    return .failed("plist missing at \(file.path)")
                }
                let boot = runner(["bootstrap", domain, file.path], min(max(0.5, deadline.timeIntervalSinceNow), 4))
                if shouldCancel() { return .cancelled }
                if boot.status == 0 {
                    let afterBoot = runner(["print", target], min(max(0.5, deadline.timeIntervalSinceNow), 2))
                    if shouldCancel() { return .cancelled }
                    if afterBoot.status == 0, let pid = Self.parseRunningPID(from: afterBoot.output) {
                        return .running("bootstrapped pid \(pid)")
                    }
                    let kick = runner(["kickstart", target], min(max(0.5, deadline.timeIntervalSinceNow), 4))
                    if shouldCancel() { return .cancelled }
                    if kick.status == 0 {
                        return .running("bootstrapped and kickstarted \(target)")
                    }
                    lastError = "bootstrapped, kickstart failed (\(kick.status)): \(kick.output.trimmingCharacters(in: .whitespacesAndNewlines))"
                } else {
                    lastError = "bootstrap failed (\(boot.status)): \(boot.output.trimmingCharacters(in: .whitespacesAndNewlines))"
                }
            } else {
                lastError = "launchctl print failed (\(probe.status)): \(probe.output.trimmingCharacters(in: .whitespacesAndNewlines))"
            }

            let waitLeft = deadline.timeIntervalSinceNow
            if waitLeft <= 0 {
                return .failed(lastError)
            }
            sleep(min(0.3, waitLeft))
        }
    }

    /// Stop the LaunchAgent cleanly and wait until launchd removes it and the
    /// daemon PID exits, bounded by a single shared deadline.
    @discardableResult
    func stopService(
        grace: TimeInterval = 5,
        runner: LaunchctlRunner = defaultLaunchctlRunner,
        isProcessAlive: (Int32) -> Bool = defaultProcessAlive,
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) }
    ) -> StopServiceOutcome {
        let deadline = Date().addingTimeInterval(max(0.5, grace))
        var plistNote = ""
        do {
            _ = try syncPlist(keepRunningInBackground: false, launchAtLogin: false)
        } catch {
            plistNote = " (plist sync warning: \(error.localizedDescription))"
        }

        let probe = runner(["print", target], min(max(0.5, deadline.timeIntervalSinceNow), 2))
        if probe.status != 0 && Self.isServiceAbsent(probe) {
            return .stopped("\(target) was already stopped\(plistNote)")
        }
        let pid = probe.status == 0 ? Self.parseRunningPID(from: probe.output) : nil

        var bootout = runner(["bootout", target], min(max(0.5, deadline.timeIntervalSinceNow), 3))
        if bootout.status != 0 && !Self.isServiceAbsent(bootout) && FileManager.default.fileExists(atPath: file.path) {
            let fallback = runner(["bootout", domain, file.path], min(max(0.5, deadline.timeIntervalSinceNow), 2))
            if fallback.status == 0 || Self.isServiceAbsent(fallback) {
                bootout = fallback
            }
        }
        if bootout.status != 0 && !Self.isServiceAbsent(bootout) {
            let detail = bootout.output.trimmingCharacters(in: .whitespacesAndNewlines)
            return .failed("bootout \(target) failed (\(bootout.status)): \(detail)\(plistNote)")
        }

        if let pid {
            while isProcessAlive(pid) && Date() < deadline {
                sleep(0.05)
            }
            if isProcessAlive(pid) {
                return .stillExiting("bootout \(target) sent but pid \(pid) still exiting after \(Int(grace))s\(plistNote)")
            }
            return .stopped("stopped \(target) (pid \(pid) exited)\(plistNote)")
        }

        // Verify the job is no longer loaded in launchd.
        let verify = runner(["print", target], min(max(0.2, deadline.timeIntervalSinceNow), 1.5))
        if verify.status == 0 {
            if let remainingPID = Self.parseRunningPID(from: verify.output) {
                return .stillExiting("job \(target) still loaded with pid \(remainingPID)\(plistNote)")
            }
            return .failed("job \(target) remained loaded after bootout\(plistNote)")
        }
        if Self.isServiceAbsent(verify) {
            return .stopped("stopped \(target)\(plistNote)")
        }
        return .failed("could not confirm \(target) stopped (\(verify.status)): \(verify.output.trimmingCharacters(in: .whitespacesAndNewlines))\(plistNote)")
    }
}

/// Serializes startup and shutdown of one LaunchAgent so a slow startup can
/// never bootstrap or kickstart the daemon after quit has begun.
final class ServiceLifecycle {
    private let service: ServiceMode
    private let queue = DispatchQueue(label: "clawdline.shell.service-lifecycle")
    private let lock = NSLock()
    private var stopping = false

    init(_ service: ServiceMode) {
        self.service = service
    }

    var isStopping: Bool {
        lock.lock()
        defer { lock.unlock() }
        return stopping
    }

    func startAsync(
        timeout: TimeInterval = 10,
        runner: @escaping LaunchctlRunner = defaultLaunchctlRunner,
        completion: @escaping (StartServiceOutcome) -> Void
    ) {
        queue.async { [weak self] in
            guard let self else { return }
            let outcome = self.service.ensureRunning(
                timeout: timeout,
                runner: runner,
                shouldCancel: { self.isStopping }
            )
            completion(outcome)
        }
    }

    func stopBlocking(
        grace: TimeInterval = 5,
        runner: LaunchctlRunner = defaultLaunchctlRunner,
        isProcessAlive: (Int32) -> Bool = defaultProcessAlive,
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) }
    ) -> StopServiceOutcome {
        lock.lock()
        stopping = true
        lock.unlock()
        return queue.sync {
            service.stopService(
                grace: grace,
                runner: runner,
                isProcessAlive: isProcessAlive,
                sleep: sleep
            )
        }
    }
}

/// Read once at launch: whether this shell runs in service mode.
let serviceMode = ServiceMode.load()
